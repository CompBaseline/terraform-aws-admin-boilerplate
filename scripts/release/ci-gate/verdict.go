package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"scripts/lib/checksdecl"
	"scripts/lib/checktriggers"
	"scripts/lib/xerrors"
)

// historyLag は、Pull Request の更新から、base の変更が履歴に出ていないことを疑う間。gate は起動した base の変更を payload で
// 知るが、確認のコマンドは知らないので、更新の直後は決めない。
const historyLag = 30 * time.Second

var (
	errPullState   = xerrors.New("この Pull Request は merge できる状態ではありません")
	errAutoMerge   = xerrors.New("auto-merge が有効です。無効にしてから確かめ直してください")
	errNotLine     = xerrors.New("線を宛先とする Pull Request だけを確かめます。デプロイブランチへは昇格の手順を使ってください")
	errToolDiffers = xerrors.New("手元の判定の道具が、宛先の先端のものと違います。宛先の先端の木で打ち直してください")
	errStaleMerge  = xerrors.New("GitHub の merge の結果が、いまの宛先の先端のものではありません。少し待って打ち直しても変わらなければ、base を取り込んでください")
	errUnfinished  = xerrors.New("走るべき検査が完了していません")
	errNoRun       = xerrors.New("走るべき検査の run がありません。作られるのを待つか、push するか、Pull Request を閉じて開き直してください")
	errNotGrouped  = xerrors.New("検査をまとめて起動した run が、いま走るべき検査を走らせていません。宛先が進んで走るべき検査が増えています。base を取り込んでください")
	errUnsettled   = xerrors.New("Pull Request か検査の run が動いた直後なので、まだ決めません。少し待って打ち直してください")
	errUnreadTitle = xerrors.New("どの Pull Request の run かを題から読めない、より新しい run があります")
	errMoved       = xerrors.New("読んでいる間に Pull Request か検査の run が変わりました。打ち直してください")
)

type snapshot struct {
	info    pullInfo
	changed time.Time // 最後の base の変更。無ければ零
	tip     string
}

// readSnapshot は、番号 number の Pull Request のいまの状態を読む。head と base を2つの API から読み、食い違えば errMoved。
func readSnapshot(ctx context.Context, api runsAPI, number int) (snapshot, error) {
	info, err := api.info(ctx, number)
	if err != nil {
		return snapshot{}, err
	}
	s, err := api.pull(ctx, number)
	if err != nil {
		return snapshot{}, err
	}
	if s.headSHA != info.headSHA || s.base != info.base {
		return snapshot{}, xerrors.Wrapf(errMoved, "head %s → %s、base %s → %s", info.headSHA, s.headSHA, info.base, s.base)
	}
	tip, err := api.tip(ctx, info.base)
	if err != nil {
		return snapshot{}, err
	}
	return snapshot{info: info, changed: s.lastChange(), tip: tip}, nil
}

// checkPull は、検査の結果によらず merge してはならない状態を誤りにする。
func checkPull(info pullInfo) error {
	switch {
	case info.state != "open":
		return xerrors.Wrapf(errPullState, "状態が %s です", info.state)
	case info.mergeable == nil:
		return xerrors.Wrap(errPullState, "競合の有無を GitHub が計算中です。少し待って打ち直してください")
	case !*info.mergeable:
		return xerrors.Wrap(errPullState, "base と競合しています")
	case info.autoMerge:
		return errAutoMerge
	}
	return nil
}

// sample:begin
// checkRepo は、リポジトリの設定が auto-merge を許していれば誤りにする。gate が結果を読まずに成功すると、auto-merge はその時点で
// merge する。許しているだけでも、確認の後に誰かが有効にできる。
func checkRepo(ctx context.Context, api runsAPI) error {
	allowed, err := api.autoMerge(ctx)
	if err != nil {
		return err
	}
	if allowed {
		return xerrors.Wrap(errAutoMerge, "リポジトリの設定が auto-merge を許しています")
	}
	return nil
}

// sample:end

// runVerdict は、番号 number の Pull Request を merge してよいかを、poll と同じ規則で選んだ検査から判定する。完了を待たず、GitHub へ
// 書き込まない。合格なら、head を固定した merge のコマンドを out へ書く。
func runVerdict(number int, g gitReader, api runsAPI, repo string, out io.Writer) error {
	ctx := context.Background()
	s, err := readSnapshot(ctx, api, number)
	if err != nil {
		return err
	}
	if err := checkPull(s.info); err != nil {
		return err
	}
	// sample:begin
	if err := checkRepo(ctx, api); err != nil {
		return err
	}
	// sample:end
	p, err := planVerdict(g, s)
	if err != nil {
		return err
	}
	removed, err := judgeRemoved(p.removed)
	notes := append(slices.Concat(p.notes, removed), fmt.Sprintf("head %s、宛先 %s（%s）", s.info.headSHA, s.info.base, s.tip))
	if err != nil {
		return reportWith("", verdictTitle, nil, err, nil, out, notes...)
	}
	exps := expectations(p.judged, p.should)
	rows, seen, verdict := judgeOnce(ctx, api, s, exps)
	if verdict == nil {
		verdict = groupedChecksRan(ctx, api.jobs, p, seen)
	}
	if verdict == nil {
		verdict = confirm(ctx, api, s, exps, seen)
	}
	addFailedJobs(ctx, api.jobs, rows, out)
	if err := reportWith("", verdictTitle, rows, verdict, nil, out, notes...); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nmerge のコマンド（この head だけを merge します）:\n\n  gh pr merge %d --repo %s --merge --match-head-commit %s\n", number, repo, s.info.headSHA)
	return nil
}

const verdictTitle = "ci-verdict"

// planVerdict は、GitHub の merge の結果が宛先の先端と head からできているときに、その木で走るべき検査を決める。
func planVerdict(g gitReader, s snapshot) (prPlan, error) {
	if s.info.merge == "" {
		return prPlan{}, xerrors.Wrap(errStaleMerge, "merge の結果がありません")
	}
	if err := g.fetch(s.tip, s.info.merge); err != nil {
		return prPlan{}, err
	}
	d, b, err := readDecls(g, s.tip)
	if err != nil {
		return prPlan{}, err
	}
	if !b.IsLine(s.info.base) {
		return prPlan{}, xerrors.Wrapf(errNotLine, "宛先 %s", s.info.base)
	}
	if err := sameTools(g, s.tip); err != nil {
		return prPlan{}, err
	}
	base, err := prBase(g, s.info.merge, s.info.headSHA)
	if xerrors.Is(err, errMerge) || (err == nil && base != s.tip) {
		return prPlan{}, xerrors.Wrapf(errStaleMerge, "merge の結果 %s、宛先の先端 %s、head %s", s.info.merge, s.tip, s.info.headSHA)
	}
	if err != nil {
		return prPlan{}, err
	}
	return planPR(options{declRev: base, base: base, merge: s.info.merge, head: s.info.headSHA, baseRef: s.info.base}, g, d, b)
}

// sameTools は、手元の判定の道具（toolPaths）が rev のものと同じであることを確かめる。違う道具で打てば、Pull Request の側が
// 自分の判定を変えられる。
func sameTools(g gitReader, rev string) error {
	files, err := g.toolDiff(rev)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	const show = 5
	names := strings.Join(files[:min(show, len(files))], ", ")
	return xerrors.Wrapf(errToolDiffers, "%d 件（%s）", len(files), names)
}

func (s snapshot) ownPull() ownPull {
	return ownPull{number: s.info.number, headSHA: s.info.headSHA, headRef: s.info.headRef, headRepo: s.info.headRepo, base: s.info.base}
}

// judgeOnce は、検査 exps の run を1回読んで判定する。表の行と、判定に使った、合否に数える run を返す。いまの時刻は GitHub の
// 時計で読む —— 手元の時計が進んでいれば、作られた直後の run を落ち着いたものと数える。
func judgeOnce(ctx context.Context, api runsAPI, s snapshot, exps []expectation) ([]row, map[string]wfRun, error) {
	latest, err := readLatest(ctx, api, s, exps)
	if err != nil {
		return nil, nil, err
	}
	now := s.info.readAt
	// 起動をちょうど notStarted だけ前とみなす。無い run を待たずに未起動とし、在る run を起動の遅れとしない。
	rows, _, err := evaluate(exps, latest, now.Add(-notStarted), now)
	if xerrors.Is(err, checksdecl.ErrNoChecks) {
		return rows, nil, err
	}
	if err := onceVerdict(rows); err != nil {
		return rows, nil, err
	}
	counted := countedRuns(exps, latest)
	return rows, counted, settledAt(s, counted, now)
}

// groupedChecksRan は、走るべき検査のうち、ほかの検査とまとめて起動するもの（[checktriggers.GroupWorkflow]）が、run の中で
// 実際に走ったことを確かめる。まとめる workflow は選ばれなかった検査を起動せずに成功するので、宛先が進んで走るべき検査が増えた
// 後も、増える前の run の結論は成功のままである。
func groupedChecksRan(ctx context.Context, list jobsLister, p prPlan, seen map[string]wfRun) error {
	jobs := map[int64][]runJob{}
	for _, c := range p.judged.Checks {
		file := checktriggers.GroupWorkflow(c)
		if file == "" || !c.IsRequired() || !slices.Contains(p.should, c.Name) {
			continue
		}
		r := seen[".github/workflows/"+file]
		if _, ok := jobs[r.ID]; !ok {
			got, err := allJobs(ctx, list, r)
			if err != nil {
				return err
			}
			jobs[r.ID] = got
		}
		if !slices.ContainsFunc(jobs[r.ID], func(j runJob) bool { return provesCheck(j, c.Name) }) {
			return xerrors.Wrapf(errNotGrouped, "%s（%s の run %d）", c.Name, file, r.ID)
		}
	}
	return nil
}

// allJobs は、run r の全試行の job を返す。失敗した job だけを再実行すると、成功済みの job は前の試行の一覧にだけ在りうる。試行は
// どれも同じ commit で走り、失敗が残れば run の結論が成功にならない。
func allJobs(ctx context.Context, list jobsLister, r wfRun) ([]runJob, error) {
	var out []runJob
	for attempt := 1; attempt <= r.RunAttempt; attempt++ {
		got, total, err := list(ctx, r.ID, attempt)
		if err != nil {
			return nil, err
		}
		if total != len(got) {
			return nil, xerrors.Wrapf(errRunsAPI, "run %d の job %d 件のうち %d 件しか読めません", r.ID, total, len(got))
		}
		out = append(out, got...)
	}
	return out, nil
}

// provesCheck は、job j が、検査 check の呼び出しの中で成功した job かを返す。結果を Pull Request へ書くだけの job は数えない。
func provesCheck(j runJob, check string) bool {
	rest, ok := strings.CutPrefix(j.Name, checksdecl.CallerPrefix+check+" / ")
	return ok && j.Conclusion == "success" && rest != "comment" && !strings.HasSuffix(rest, " / comment")
}

func countedRuns(exps []expectation, latest map[string]wfRun) map[string]wfRun {
	out := map[string]wfRun{}
	for _, e := range exps {
		if r, ok := latest[e.path]; ok && e.required {
			out[e.path] = r
		}
	}
	return out
}

// readLatest は、検査 exps の workflow ごとの最も新しい run を読む。合否に数える検査に、題からどの Pull Request のものか
// 読めない run が、選んだ run より新しく在れば errUnreadTitle —— 除いて選ぶと、古い成功が残る。
func readLatest(ctx context.Context, api runsAPI, s snapshot, exps []expectation) (map[string]wfRun, error) {
	q := runsQuery{headSHA: s.info.headSHA, event: "pull_request"}
	all, _, err := api.list(ctx, q)
	if err != nil {
		return nil, err
	}
	required := map[string]bool{}
	for _, e := range exps {
		required[e.path] = required[e.path] || e.required
	}
	own := s.ownPull()
	latest := latestRuns(own.runsAfter(all, s.changed), q, time.Time{})
	for p := range latest {
		if _, ok := required[p]; !ok {
			delete(latest, p)
		}
	}
	for _, r := range all {
		if _, _, ok := checktriggers.ParseTitle(r.DisplayTitle); !ok && required[r.Path] && own.sameHead(r) && r.ID > latest[r.Path].ID {
			return nil, xerrors.Wrapf(errUnreadTitle, "%s の run %d", r.Path, r.ID)
		}
	}
	return latest, nil
}

// onceVerdict は、表の行のうち合否に数えるものの状態から、待たない判定を返す。失敗、run が無い、未完了の順に名指す。
func onceVerdict(rows []row) error {
	names := map[runState][]string{}
	for _, r := range rows {
		if r.Required {
			names[r.State] = append(names[r.State], r.Name)
		}
	}
	for _, c := range []struct {
		state runState
		err   error
	}{{stateFailed, errFailed}, {stateNotMade, errNoRun}, {statePending, errUnfinished}} {
		if n := names[c.state]; len(n) > 0 {
			return xerrors.Wrapf(c.err, "%s", checksdecl.JoinNames(n))
		}
	}
	return nil
}

// settledAt は、now が、最も新しい run の作成から settleTime、Pull Request の更新から historyLag を過ぎていることを確かめる。
func settledAt(s snapshot, latest map[string]wfRun, now time.Time) error {
	for _, r := range latest {
		if now.Sub(r.CreatedAt) < settleTime {
			return xerrors.Wrapf(errUnsettled, "%s の run の作成から %s たっていません", r.Path, settleTime)
		}
	}
	if now.Sub(s.info.updatedAt) < historyLag {
		return xerrors.Wrapf(errUnsettled, "Pull Request の更新から %s たっていません", historyLag)
	}
	return nil
}

// confirm は、合格の前に読み直し、判定に使った s と seen から変わっていないことを確かめる。Pull Request と宛先は、run の一覧の
// 前後で読む —— 一覧を読む間に宛先が進めば、走るべき検査が増えていることがある。
func confirm(ctx context.Context, api runsAPI, s snapshot, exps []expectation, seen map[string]wfRun) error {
	if err := sameSnapshot(ctx, api, s); err != nil {
		return err
	}
	latest, err := readLatest(ctx, api, s, exps)
	if err != nil {
		return err
	}
	latest = countedRuns(exps, latest)
	if len(latest) != len(seen) {
		return xerrors.Wrapf(errMoved, "検査の run %d 件 → %d 件", len(seen), len(latest))
	}
	for p, r := range latest {
		if was := seen[p]; r.ID != was.ID || r.RunAttempt != was.RunAttempt || r.Status != was.Status || r.Conclusion != was.Conclusion {
			return xerrors.Wrapf(errMoved, "%s: %s → %s", p, runResult(was, true), runResult(r, true))
		}
	}
	return sameSnapshot(ctx, api, s)
}

// sameSnapshot は、Pull Request と宛先を読み直し、merge できる状態のまま s から変わっていないことを確かめる。
func sameSnapshot(ctx context.Context, api runsAPI, s snapshot) error {
	now, err := readSnapshot(ctx, api, s.info.number)
	if err != nil {
		return err
	}
	if err := checkPull(now.info); err != nil {
		return err
	}
	// sample:begin
	if err := checkRepo(ctx, api); err != nil {
		return err
	}
	// sample:end
	if now.id() != s.id() {
		return xerrors.Wrapf(errMoved, "%s → %s", s.id(), now.id())
	}
	return nil
}

// id は、判定の前提になる値をすべて並べた文字列。
func (s snapshot) id() string {
	return fmt.Sprintf("head %s・宛先 %s（%s）・merge の結果 %s・更新 %s・base の変更 %s",
		s.info.headSHA, s.info.base, s.tip, s.info.merge, s.info.updatedAt.UTC().Format(time.RFC3339), s.changed.UTC().Format(time.RFC3339))
}
