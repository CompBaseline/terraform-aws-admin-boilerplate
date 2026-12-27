package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"scripts/lib/checktriggers"
	"scripts/lib/xerrors"
)

// errPullMoved は、gate が起動した後に、Pull Request の head か base が変わったことを表す。
var errPullMoved = xerrors.New("Pull Request の head か base が、gate の起動の後に変わりました")

// errBaseChange は、gate を起動した base の変更が、notStarted のうちに Pull Request の履歴に出ないことを表す。
var errBaseChange = xerrors.New("gate を起動した base の変更が Pull Request の履歴に出ません")

// changeTolerance は、履歴の変更の時刻が、payload の Pull Request の更新の時刻より前でも同じ変更とみなす幅。
const changeTolerance = time.Minute

// ownPull は、gate を起動した Pull Request。headRepo は head のリポジトリの ID（消えていれば零）。baseFrom は、base の変更で
// 起動したときの前の base（ほかのイベントでは空）で、updatedAt はそのときの Pull Request の更新の時刻。gateCreated は、gate の run の作成の時刻。
type ownPull struct {
	number   int
	headSHA  string
	headRef  string
	headRepo int64
	base     string

	baseFrom    string
	updatedAt   time.Time
	gateCreated time.Time
}

// readOwnPull は、イベントの payload のファイル path（GITHUB_EVENT_PATH）から、gate を起動した Pull Request を読む。
// head のブランチ名は fork の側が決める字面なので、シェルを通さずに payload から読む。payload の head が head と違うか、要る値が
// 無ければ使い方の誤り。head のリポジトリだけは、fork が消えると無くなるので、無くても誤りにしない。
func readOwnPull(path, head, baseRef string) (ownPull, error) {
	if path == "" {
		return ownPull{}, xerrors.Wrap(errUsage, "poll には GITHUB_EVENT_PATH が要ります")
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return ownPull{}, xerrors.Wrapf(errUsage, "GITHUB_EVENT_PATH: %v", err)
	}
	var e struct {
		PullRequest struct {
			Number    int       `json:"number"`
			UpdatedAt time.Time `json:"updated_at"`
			Head      struct {
				SHA  string  `json:"sha"`
				Ref  string  `json:"ref"`
				Repo repoRef `json:"repo"`
			} `json:"head"`
		} `json:"pull_request"`
		Changes struct {
			Base *struct {
				Ref struct {
					From string `json:"from"`
				} `json:"ref"`
			} `json:"base"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return ownPull{}, xerrors.Wrapf(errUsage, "GITHUB_EVENT_PATH: %v", err)
	}
	h := e.PullRequest.Head
	if e.PullRequest.Number <= 0 || h.Ref == "" || h.SHA != head {
		return ownPull{}, xerrors.Wrapf(errUsage, "GITHUB_EVENT_PATH の Pull Request（番号 %d、head %q）が head %s のものでないか、要る値がありません", e.PullRequest.Number, h.SHA, head)
	}
	own := ownPull{number: e.PullRequest.Number, headSHA: h.SHA, headRef: h.Ref, headRepo: h.Repo.ID, base: baseRef}
	if b := e.Changes.Base; b != nil {
		own.baseFrom, own.updatedAt = b.Ref.From, e.PullRequest.UpdatedAt
		if own.baseFrom == "" || own.updatedAt.IsZero() {
			return ownPull{}, xerrors.Wrap(errUsage, "GITHUB_EVENT_PATH の base の変更に、前の base か更新の時刻がありません")
		}
	}
	return own, nil
}

// baseChange は、Pull Request の履歴に在る、手動か自動の base の変更1つ。
type baseChange struct {
	At   time.Time `json:"createdAt"`
	From string    `json:"from"`
	To   string    `json:"to"`
}

type pullState struct {
	headSHA string
	base    string
	changes []baseChange
}

// lastChange は、最後に base が変わった時刻を返す。変わったことが無ければ零。
func (s pullState) lastChange() time.Time {
	var last time.Time
	for _, c := range s.changes {
		if c.At.After(last) {
			last = c.At
		}
	}
	return last
}

type pullReader func(ctx context.Context, number int) (pullState, error)

// pullQuery は、起動の契機の照合と最後の base の変更の判定に使う、新しい方から100件の base の変更を取る。
const pullQuery = `query($owner: String!, $name: String!, $number: Int!) {
	repository(owner: $owner, name: $name) {
		pullRequest(number: $number) {
			headRefOid
			baseRefName
			timelineItems(last: 100, itemTypes: [BASE_REF_CHANGED_EVENT, AUTOMATIC_BASE_CHANGE_SUCCEEDED_EVENT]) {
				nodes {
					... on BaseRefChangedEvent { createdAt from: previousRefName to: currentRefName }
					... on AutomaticBaseChangeSucceededEvent { createdAt from: oldBase to: newBase }
				}
			}
		}
	}
}`

// ghPull は、GraphQL の RATE_LIMITED を rateLimitedError、ほかの GraphQL の誤りを一時的な失敗、要る値を欠く応答を errRunsAPI
// にする。
func ghPull(ctx context.Context, client *http.Client, u, repo, token string, number int) (pullState, error) {
	owner, name, _ := strings.Cut(repo, "/")
	query, err := json.Marshal(map[string]any{"query": pullQuery, "variables": map[string]any{"owner": owner, "name": name, "number": number}})
	if err != nil {
		return pullState{}, xerrors.Wrapf(errRunsAPI, "Pull Request %d: %v", number, err)
	}
	body, rate, err := ghSend(ctx, client, http.MethodPost, u, token, query)
	if err != nil {
		return pullState{}, err
	}
	var res struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					HeadRefOid    string `json:"headRefOid"`
					BaseRefName   string `json:"baseRefName"`
					TimelineItems struct {
						Nodes *[]baseChange `json:"nodes"`
					} `json:"timelineItems"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return pullState{}, xerrors.Wrapf(errRunsAPI, "Pull Request %d: %v", number, err)
	}
	for _, e := range res.Errors {
		if e.Type == "RATE_LIMITED" {
			return pullState{}, rateLimitedError{retryAfter: time.Minute, reset: rate.reset}
		}
	}
	if len(res.Errors) > 0 {
		e := res.Errors[0]
		return pullState{}, transient(xerrors.Wrapf(errRunsAPI, "Pull Request %d: %s %s", number, e.Type, e.Message))
	}
	p := res.Data.Repository.PullRequest
	if p.HeadRefOid == "" || p.BaseRefName == "" || p.TimelineItems.Nodes == nil {
		return pullState{}, xerrors.Wrapf(errRunsAPI, "Pull Request %d に headRefOid・baseRefName・timelineItems のどれかがありません", number)
	}
	for _, c := range *p.TimelineItems.Nodes {
		if c.At.IsZero() || c.From == "" || c.To == "" {
			return pullState{}, xerrors.Wrapf(errRunsAPI, "Pull Request %d の base の変更に createdAt・前の base・後の base のどれかがありません", number)
		}
	}
	return pullState{headSHA: p.HeadRefOid, base: p.BaseRefName, changes: *p.TimelineItems.Nodes}, nil
}

// recorded は、own の gate を起動した base の変更が s の履歴に在るかを返す。ほかのイベントで起動した gate では常に真。
func (own ownPull) recorded(s pullState) bool {
	if own.baseFrom == "" {
		return true
	}
	return slices.ContainsFunc(s.changes, func(c baseChange) bool {
		return c.From == own.baseFrom && c.To == own.base && !c.At.Before(own.updatedAt.Add(-changeTolerance))
	})
}

// settledPull は、own の gate を起動した base の変更が履歴に出るまで待って、Pull Request の状態を返す。出る前の履歴で run を
// 選ぶと、変更の前の成功を数える。start から notStarted たっても出なければ errBaseChange。
func settledPull(ctx context.Context, c clock, read pullReader, own ownPull, w window, out io.Writer) (pullState, error) {
	for {
		s, err := readPull(ctx, c, read, own, w, out)
		if err != nil || own.recorded(s) {
			return s, err
		}
		if c.now().Sub(w.start) >= notStarted {
			return pullState{}, xerrors.Wrapf(errBaseChange, "%s → %s（gate の起動から %s）", own.baseFrom, own.base, notStarted)
		}
		if err := c.sleep(ctx, pollInterval); err != nil {
			return pullState{}, err
		}
	}
}

func readPull(ctx context.Context, c clock, read pullReader, own ownPull, w window, out io.Writer) (pullState, error) {
	return readWithRetry(ctx, c, w.deadline, out, "Pull Request の状態", func(ctx context.Context) (pullState, error) { return read(ctx, own.number) })
}

// unchanged は、いまの状態 s の head と base が own と同じで、gate の run の作成より後に base が変わっておらず、最後の
// base の変更が run を選ぶのに使った counted のままであることを確かめ、違えば errPullMoved を返す。base を変えて戻すと、名前
// だけでは変わったことが分からない。作成より前の変更も、履歴に遅れて出ることがある。
func (own ownPull) unchanged(s pullState, counted time.Time) error {
	if s.headSHA != own.headSHA || s.base != own.base {
		return xerrors.Wrapf(errPullMoved, "head %s → %s、base %s → %s", own.headSHA, s.headSHA, own.base, s.base)
	}
	if last := s.lastChange(); last.After(own.gateCreated) || !last.Equal(counted) {
		return xerrors.Wrapf(errPullMoved, "base の変更 %s", last.UTC().Format(time.RFC3339))
	}
	return nil
}

// ownRuns は、list の返す run のうち、own が起動し、最後の base の変更 changed より後に作られたものだけを返す runsLister を返す
// （ADR-0603 決定17）。
func ownRuns(list runsLister, own ownPull, changed time.Time) runsLister {
	return func(ctx context.Context, q runsQuery) ([]wfRun, rateInfo, error) {
		runs, rate, err := list(ctx, q)
		if err != nil {
			return nil, rate, err
		}
		return own.runsAfter(runs, changed), rate, nil
	}
}

// runsAfter は、runs のうち、own が起動し、最後の base の変更 changed より後に作られたものを返す。
func (own ownPull) runsAfter(runs []wfRun, changed time.Time) []wfRun {
	var out []wfRun
	for _, r := range runs {
		if own.started(r) && r.CreatedAt.After(changed) {
			out = append(out, r)
		}
	}
	return out
}

// pullInfo は、確認のコマンドが REST から読む Pull Request の値。mergeable が nil なら、GitHub が競合の有無を計算中。
type pullInfo struct {
	number    int
	state     string
	mergeable *bool
	autoMerge bool
	updatedAt time.Time
	readAt    time.Time // GitHub の時計で、この値を読んだ時刻
	merge     string    // GitHub が作った merge の結果の commit。無ければ空
	headSHA   string
	headRef   string
	headRepo  int64
	base      string
}

// infoReader は、番号の Pull Request の pullInfo を返す。
type infoReader func(ctx context.Context, number int) (pullInfo, error)

// ghPullInfo は、root（/repos/<owner>/<name>）の Pull Request number を読む。要る値を欠く応答は errRunsAPI。head のリポジトリだけは、
// fork が消えると無くなるので、無くても誤りにしない。
func ghPullInfo(ctx context.Context, client *http.Client, root, token string, number int) (pullInfo, error) {
	body, rate, err := ghGet(ctx, client, root+"/pulls/"+strconv.Itoa(number), token)
	if err != nil {
		return pullInfo{}, err
	}
	var p struct {
		Number    int             `json:"number"`
		State     string          `json:"state"`
		Mergeable *bool           `json:"mergeable"`
		AutoMerge json.RawMessage `json:"auto_merge"`
		UpdatedAt time.Time       `json:"updated_at"`
		Merge     string          `json:"merge_commit_sha"`
		Head      struct {
			SHA  string  `json:"sha"`
			Ref  string  `json:"ref"`
			Repo repoRef `json:"repo"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return pullInfo{}, xerrors.Wrapf(errRunsAPI, "Pull Request %d: %v", number, err)
	}
	if p.Number != number || p.State == "" || p.UpdatedAt.IsZero() || rate.at.IsZero() || p.Head.SHA == "" || p.Head.Ref == "" || p.Base.Ref == "" || p.AutoMerge == nil {
		return pullInfo{}, xerrors.Wrapf(errRunsAPI, "Pull Request %d の応答に、番号・状態・auto-merge・更新と応答の時刻・head・base のどれかがありません", number)
	}
	return pullInfo{
		number: p.Number, state: p.State, mergeable: p.Mergeable, autoMerge: string(p.AutoMerge) != "null", updatedAt: p.UpdatedAt, readAt: rate.at, merge: p.Merge,
		headSHA: p.Head.SHA, headRef: p.Head.Ref, headRepo: p.Head.Repo.ID, base: p.Base.Ref,
	}, nil
}

// ghTip は、root のリポジトリの、ブランチ branch の先端の commit を返す。
func ghTip(ctx context.Context, client *http.Client, root, token, branch string) (string, error) {
	body, _, err := ghGet(ctx, client, root+"/git/ref/heads/"+(&url.URL{Path: branch}).EscapedPath(), token)
	if err != nil {
		return "", err
	}
	var r struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", xerrors.Wrapf(errRunsAPI, "ブランチ %s: %v", branch, err)
	}
	if r.Object.SHA == "" {
		return "", xerrors.Wrapf(errRunsAPI, "ブランチ %s の応答に commit がありません", branch)
	}
	return r.Object.SHA, nil
}

// sample:begin
// ghAutoMerge は、root のリポジトリの設定が auto-merge を許すかを読む。書き込みの権限の無い token の応答は値を持たないので
// errRunsAPI にする。
func ghAutoMerge(ctx context.Context, client *http.Client, root, token string) (bool, error) {
	body, _, err := ghGet(ctx, client, root, token)
	if err != nil {
		return false, err
	}
	var r struct {
		Allow *bool `json:"allow_auto_merge"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return false, xerrors.Wrapf(errRunsAPI, "リポジトリの設定: %v", err)
	}
	if r.Allow == nil {
		return false, xerrors.Wrap(errRunsAPI, "リポジトリの応答に allow_auto_merge がありません。書き込みの権限を持つ資格情報で打ってください")
	}
	return *r.Allow, nil
}

// sample:end

// started は、run r の題が own の番号といまの base を示すかを返す。題は Pull Request の側の workflow が決めるので、head の
// リポジトリかブランチが own と違うと分かる run は、題が合っても own のものにしない。
func (own ownPull) started(r wfRun) bool {
	number, base, ok := checktriggers.ParseTitle(r.DisplayTitle)
	return ok && number == own.number && base == own.base && own.sameHead(r)
}

// sameHead は、run r の head のリポジトリとブランチが own のものと違わないかを返す。run か own に無い値は違いとしない。
func (own ownPull) sameHead(r wfRun) bool {
	otherRepo := own.headRepo != 0 && r.HeadRepository.ID != 0 && r.HeadRepository.ID != own.headRepo
	otherBranch := r.HeadBranch != "" && r.HeadBranch != own.headRef
	return !otherRepo && !otherBranch
}
