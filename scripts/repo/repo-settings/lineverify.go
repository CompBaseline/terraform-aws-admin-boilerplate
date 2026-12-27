package main

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"scripts/lib/ghactions"
	"scripts/lib/lineshape"
	"scripts/lib/xerrors"
)

// lineSource は、出所の検査が線の commit に成功を求める run の1種類。workflow のファイル・起動のイベント・成功を決める job と、
// 成功が無いときの誤りを持つ。
type lineSource struct {
	workflow, event, job string
	missing              error
}

func (s lineSource) path() string { return workflowsDir + "/" + s.workflow }

// contract は、s の探し方を `<種類> <workflow> <値>` の行で返します。
func (s lineSource) contract() []string {
	return []string{"event " + s.workflow + " " + s.event, "job " + s.workflow + " " + s.job}
}

const (
	eventPush     = "push"
	eventDispatch = "workflow_dispatch"
	// contextRemovedTreeGate は、取り除きの検証（ADR-0603 決定31）の成功を決める job。
	contextRemovedTreeGate = "removed-tree-gate"
)

var (
	errLineVerify    = xerrors.New("head の commit に、線への push で起動した線の検証の成功がありません（ADR-0603 決定31・37）")
	errRemovalVerify = xerrors.New("head の commit に、線を選んで手動で起動した取り除きの検証の成功がありません（ADR-0603 決定31）")
)

// 線の検証（ADR-0603 決定37）の成功を決める job は、ruleset が required とする context と同じ名前の [contextLineGate] である。
var (
	bundledSource = lineSource{workflow: lineshape.VerifyWorkflow, event: eventPush, job: contextLineGate, missing: errLineVerify}
	gateSource    = lineSource{workflow: lineshape.GateWorkflow, event: eventPush, job: contextLineGate, missing: errLineVerify}
	removalSource = lineSource{workflow: lineshape.RemovalWorkflow, event: eventDispatch, job: contextRemovedTreeGate, missing: errRemovalVerify}
)

// sourcesOf は、形 s の木の commit に成功を求める run の種類を返します。どの形でもなければ [lineshape.ErrShape]。
func sourcesOf(s lineshape.Shape) ([]lineSource, error) {
	switch s {
	case lineshape.Bundled:
		return []lineSource{bundledSource}, nil
	case lineshape.Separate:
		return []lineSource{gateSource, removalSource}, nil
	case lineshape.Stripped:
		return []lineSource{gateSource}, nil
	default:
		return nil, xerrors.Wrapf(lineshape.ErrShape, "形 %d", s)
	}
}

// headShape は、root の clone の git の object から、commit sha の木の形を読みます。
func headShape(run func(dir string, args ...string) (string, error), root, sha string) (lineshape.Shape, error) {
	return lineshape.Of(func(args ...string) (string, error) { return run(root, args...) }, sha)
}

// lineVerifyContract は、取り除きの検証を別に持たない木について、出所の検査が GitHub で探す線の検証の形を、`<種類> <workflow>
// <値>` の行で返します（ADR-0603 決定50 の互換の検査が読む）。値は [verifySource] が照らすものから取り、探し方と別に持たない。
func lineVerifyContract() []string { return bundledSource.contract() }

// removalContract は、取り除きの検証を別に持つ木について、[lineVerifyContract] と同じ形の行を返します。
func removalContract() []string {
	return append(gateSource.contract(), removalSource.contract()...)
}

// lineVerifyBudget は、線の検証の run を読む GitHub の REST への要求全体の上限。出所の検査の job の timeout-minutes より短くする。
const lineVerifyBudget = 4 * time.Minute

// lineVerifier は、形 shape の木の commit sha に求める run（[sourcesOf]）が、線 line について在り、成功しているかを確かめる。
// テストが差し替える継ぎ目である。
type lineVerifier func(line, sha string, shape lineshape.Shape) error

// githubLineVerifier は、c の REST の根と token で、repo の線の検証の run を読む [lineVerifier] を返します。repo か token が
// 無ければ、問い合わせずに errNoRepo か errNoToken を返す。
func githubLineVerifier(c githubClient, repo string) lineVerifier {
	return func(line, sha string, shape lineshape.Shape) error {
		if repo == "" {
			return errNoRepo
		}
		a, err := newPromotionAPI(c, repo)
		if err != nil {
			return err
		}
		return verifyLine(a, line, sha, shape)
	}
}

// verifyLine は、形 shape の木の commit sha について、求める run の種類（[sourcesOf]）のどれにも成功が在ることを確かめます。
// 足りない種類は、まとめて報告する。読めないものが在れば、ほかの種類の結果によらず [ghactions.ErrAPI]。
func verifyLine(a ghactions.API, line, sha string, shape lineshape.Shape) error {
	sources, err := sourcesOf(shape)
	if err != nil {
		return err
	}
	var missing []error
	for _, s := range sources {
		err := verifySource(a, s, line, sha)
		if err != nil && !xerrors.Is(err, s.missing) {
			return err
		}
		missing = append(missing, err)
	}
	return xerrors.Join(missing...)
}

// verifySource は、sha に、s の workflow の run が在り、そのどれかについて、読み直した記録の起動のイベントが s のもの・ブランチが
// line・head が sha・workflow のファイルが s のもので、attempt が一覧と同じ（最新）で、その attempt が完了して success であり、
// 同じ attempt の s の job が success であることを確かめます。check の名前は見ない —— 名前は、head の木の workflow の同じ名前の
// job でも満たせる（ADR-0603 決定31・38）。
//
// run が無いか、どれも成功と数えられなければ s.missing。一覧か、どれか1つの run の記録を読み切れなければ、ほかの run が
// 成功していても [ghactions.ErrAPI]（すべての run を読んでから決める）。
func verifySource(a ghactions.API, s lineSource, line, sha string) error {
	runs, err := ghactions.Runs(a, s.workflow, url.Values{"event": {s.event}, "branch": {line}, "head_sha": {sha}})
	if err != nil {
		return err
	}
	hint := ""
	if s.event == eventDispatch {
		hint = fmt.Sprintf("。%s が線 %s の先頭に在るうちに、`gh workflow run %s --ref %s` で起動してください", sha[:7], line, s.workflow, line)
	}
	if len(runs) == 0 {
		return xerrors.Wrapf(s.missing, "%s の %s で起動した %s の run が %s にありません%s", line, s.event, s.path(), sha, hint)
	}
	reasons := make([]string, 0, len(runs))
	succeeded := false
	for _, listed := range runs {
		reason, err := lineRunFailure(a, s, listed, line, sha)
		if err != nil {
			return err
		}
		if reason == "" {
			succeeded = true
			continue
		}
		reasons = append(reasons, reason)
	}
	if succeeded {
		return nil
	}
	return xerrors.Wrapf(s.missing, "%s%s", strings.Join(reasons, "; "), hint)
}

// lineRunFailure は、s の一覧の run を読み直し、成功と数えられなければその理由を、数えられれば空を返します。job の結果を読んだ後に
// run をもう一度読み、attempt・status・conclusion が変わっていれば（確かめの間に再実行が始まった）成功と数えない。
func lineRunFailure(a ghactions.API, s lineSource, listed ghactions.Run, line, sha string) (string, error) {
	r, err := readRunDetail(a, listed.ID)
	if err != nil {
		return "", err
	}
	switch {
	case r.Event != s.event || r.HeadBranch != line || r.HeadSHA != sha || r.Path != s.path():
		return fmt.Sprintf("run %d は %s の %s で起動した %s ではありません（event %q・branch %q・head %q・path %q）",
			r.ID, line, s.event, s.path(), r.Event, r.HeadBranch, r.HeadSHA, r.Path), nil
	case r.RunAttempt != listed.RunAttempt:
		return fmt.Sprintf("run %d の attempt が、一覧の %d から %d へ変わりました", r.ID, listed.RunAttempt, r.RunAttempt), nil
	case r.Status != "completed" || r.Conclusion != "success":
		return fmt.Sprintf("run %d の attempt %d は status %q・conclusion %q です", r.ID, r.RunAttempt, r.Status, r.Conclusion), nil
	}
	jobs, err := ghactions.AttemptJobs(a, r.ID, r.RunAttempt, []string{s.job})
	if err != nil {
		return "", err
	}
	if got := jobs[s.job]; got != ghactions.JobSuccess {
		return fmt.Sprintf("run %d の attempt %d の job %s は %s です", r.ID, r.RunAttempt, s.job, got), nil
	}
	again, err := readRunDetail(a, r.ID)
	if err != nil {
		return "", err
	}
	if again.RunAttempt != r.RunAttempt || again.Status != r.Status || again.Conclusion != r.Conclusion {
		return fmt.Sprintf("run %d が確かめの間に変わりました（attempt %d→%d・status %q→%q・conclusion %q→%q）",
			r.ID, r.RunAttempt, again.RunAttempt, r.Status, again.Status, r.Conclusion, again.Conclusion), nil
	}
	return "", nil
}

// readRunDetail は、run id を読み直します。id が問いと違う、event・head_branch・head_sha・path・status が無いか空、
// run_attempt が無いか1未満、completed なのに conclusion が無いか空、のどれかなら [ghactions.ErrAPI] —— 欠けた記録を
// 「問いと合わない run」と読むと、ほかの run の成功で通ってしまい、読めなかったことが消える。
func readRunDetail(a ghactions.API, id int64) (ghactions.Run, error) {
	var d struct {
		ID         *int64  `json:"id"`
		RunAttempt *int    `json:"run_attempt"`
		HeadSHA    *string `json:"head_sha"`
		HeadBranch *string `json:"head_branch"`
		Event      *string `json:"event"`
		Path       *string `json:"path"`
		Status     *string `json:"status"`
		Conclusion *string `json:"conclusion"`
	}
	if err := a.One(fmt.Sprintf("/actions/runs/%d", id), &d); err != nil {
		return ghactions.Run{}, err
	}
	present := func(s *string) bool { return s != nil && *s != "" }
	switch {
	case d.ID == nil || *d.ID != id:
		return ghactions.Run{}, xerrors.Wrapf(ghactions.ErrAPI, "run %d を問うて別の run が返りました", id)
	case d.RunAttempt == nil || *d.RunAttempt < 1 || !present(d.HeadSHA) || !present(d.HeadBranch) || !present(d.Event) ||
		!present(d.Path) || !present(d.Status) || (*d.Status == "completed" && !present(d.Conclusion)):
		return ghactions.Run{}, xerrors.Wrapf(ghactions.ErrAPI, "run %d の記録が欠けています", id)
	}
	r := ghactions.Run{ID: id, RunAttempt: *d.RunAttempt, HeadSHA: *d.HeadSHA, HeadBranch: *d.HeadBranch, Event: *d.Event, Path: *d.Path, Status: *d.Status}
	if d.Conclusion != nil {
		r.Conclusion = *d.Conclusion
	}
	return r, nil
}
