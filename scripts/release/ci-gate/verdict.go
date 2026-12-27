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
	errUnsettled   = xerrors.New("Pull Request か検査の run が動いた直後なので、まだ決めません。少し待って打ち直してください")
	errUnreadTitle = xerrors.New("どの Pull Request の run かを題から読めない、より新しい run があります")
	errMoved       = xerrors.New("読んでいる間に Pull Request か検査の run が変わりました。打ち直してください")
)

// snapshot は、ある時点の Pull Request と、宛先の先端 tip、GitHub が作った merge の結果 merge。
type snapshot struct {
	info    pullInfo
	changed time.Time // 最後の base の変更。無ければ零
	tip     string
	merge   string
}

// readSnapshot は、番号 number の Pull Request のいまの状態を読む。head と base を2つの API から読み、食い違えば errMoved。
func readSnapshot(ctx context.Context, g gitReader, api runsAPI, number int) (snapshot, error) {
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
	tip, merge, err := g.tips(info.base, number)
	if err != nil {
		return snapshot{}, err
	}
	return snapshot{info: info, changed: s.lastChange(), tip: tip, merge: merge}, nil
}

// checkPull は、検査の結果によらず merge してはならない状態を誤りにする。
func checkPull(ctx context.Context, api runsAPI, info pullInfo) error {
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
	// sample:begin
	// gate が結果を読まずに成功すると、auto-merge はその時点で merge する。リポジトリで許しているだけでも、確認の後に
	// 誰かが有効にできる。
	allowed, err := api.autoMerge(ctx)
	if err != nil {
		return err
	}
	if allowed {
		return xerrors.Wrap(errAutoMerge, "リポジトリの設定が auto-merge を許しています")
	}
	// sample:end
	return nil
}

// runVerdict は、verdict のサブコマンドの判定を行う。番号 o.pr の Pull Request が、いまの head と base のまま merge してよいかを、
// poll と同じ規則で決めた検査の run を1回読んで答える。待たず、書き込みをしない。
func runVerdict(o options, g gitReader, api runsAPI, repo string, c clock, out io.Writer) error {
	if o.pr <= 0 {
		return xerrors.Wrap(errUsage, "verdict には、Pull Request の番号 --pr が要ります")
	}
	ctx := context.Background()
	s, err := readSnapshot(ctx, g, api, o.pr)
	if err != nil {
		return err
	}
	if err := checkPull(ctx, api, s.info); err != nil {
		return err
	}
	p, err := planVerdict(o, g, s)
	if err != nil {
		return err
	}
	removed, err := judgeRemoved(p.removed)
	notes := append(slices.Concat(p.notes, removed), fmt.Sprintf("head %s、宛先 %s（%s）", s.info.headSHA, s.info.base, s.tip))
	if err != nil {
		return reportWith(o.summary, verdictTitle, nil, err, nil, out, notes...)
	}
	exps := expectations(p.judged, p.should)
	rows, seen, verdict := judgeOnce(ctx, api, s, exps, c.now())
	if verdict == nil {
		verdict = confirm(ctx, g, api, s, exps, seen)
	}
	addFailedJobs(ctx, api.jobs, rows, out)
	if err := reportWith(o.summary, verdictTitle, rows, verdict, nil, out, notes...); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nmerge のコマンド（この head だけを merge します）:\n\n  gh pr merge %d --repo %s --merge --match-head-commit %s\n", o.pr, repo, s.info.headSHA)
	return nil
}

const verdictTitle = "ci-verdict"

// planVerdict は、宛先の先端と merge の結果を取り寄せ、手元の道具が宛先の先端のものであることを確かめて、走るべき検査を決める。
func planVerdict(o options, g gitReader, s snapshot) (prPlan, error) {
	if err := g.fetch(s.tip, s.merge); err != nil {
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
	base, err := prBase(g, s.merge, s.info.headSHA)
	if xerrors.Is(err, errMerge) || (err == nil && base != s.tip) {
		return prPlan{}, xerrors.Wrapf(errStaleMerge, "merge の結果 %s、宛先の先端 %s、head %s", s.merge, s.tip, s.info.headSHA)
	}
	if err != nil {
		return prPlan{}, err
	}
	o.declRev, o.base, o.merge, o.head, o.baseRef = base, base, s.merge, s.info.headSHA, s.info.base
	return planPR(o, g, d, b)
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

// ownPull は、s の Pull Request を、run を選ぶための形にする。
func (s snapshot) ownPull() ownPull {
	return ownPull{number: s.info.number, headSHA: s.info.headSHA, headRef: s.info.headRef, headRepo: s.info.headRepo, base: s.info.base}
}

// judgeOnce は、検査 exps の run を1回読んで、now の時点で判定する。表の行と、判定に使った run を返す。
func judgeOnce(ctx context.Context, api runsAPI, s snapshot, exps []expectation, now time.Time) ([]row, map[string]wfRun, error) {
	latest, err := readLatest(ctx, api, s, exps)
	if err != nil {
		return nil, nil, err
	}
	// 起動をちょうど notStarted だけ前とみなす。無い run を待たずに未起動とし、在る run を起動の遅れとしない。
	rows, _, err := evaluate(exps, latest, now.Add(-notStarted), now)
	if xerrors.Is(err, checksdecl.ErrNoChecks) {
		return rows, latest, err
	}
	if err := onceVerdict(rows); err != nil {
		return rows, latest, err
	}
	return rows, latest, settledAt(s, latest, now)
}

// readLatest は、検査 exps の workflow ごとの最も新しい run を読む。題からどの Pull Request のものか読めない run が、選んだ run より
// 新しければ errUnreadTitle —— 除いて選ぶと、古い成功が残る。
func readLatest(ctx context.Context, api runsAPI, s snapshot, exps []expectation) (map[string]wfRun, error) {
	q := runsQuery{headSHA: s.info.headSHA, event: "pull_request"}
	all, _, err := api.list(ctx, q)
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for _, e := range exps {
		paths[e.path] = true
	}
	latest := latestRuns(s.ownPull().runsAfter(all, s.changed), q, time.Time{})
	for p := range latest {
		if !paths[p] {
			delete(latest, p)
		}
	}
	for _, r := range all {
		if _, _, ok := checktriggers.ParseTitle(r.DisplayTitle); !ok && paths[r.Path] && r.ID > latest[r.Path].ID {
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

// confirm は、合格の前に Pull Request と run を読み直し、判定に使った s と seen から変わっていないことを確かめる。頁を読む間の
// 再実行は、run の総数と ID を変えない。
func confirm(ctx context.Context, g gitReader, api runsAPI, s snapshot, exps []expectation, seen map[string]wfRun) error {
	latest, err := readLatest(ctx, api, s, exps)
	if err != nil {
		return err
	}
	if len(latest) != len(seen) {
		return xerrors.Wrapf(errMoved, "検査の run %d 件 → %d 件", len(seen), len(latest))
	}
	for p, r := range latest {
		if was := seen[p]; r.ID != was.ID || r.RunAttempt != was.RunAttempt || r.Status != was.Status || r.Conclusion != was.Conclusion {
			return xerrors.Wrapf(errMoved, "%s: %s → %s", p, runResult(was, true), runResult(r, true))
		}
	}
	now, err := readSnapshot(ctx, g, api, s.info.number)
	if err != nil {
		return err
	}
	if err := checkPull(ctx, api, now.info); err != nil {
		return err
	}
	if now.info.headSHA != s.info.headSHA || now.info.base != s.info.base || now.tip != s.tip || !now.changed.Equal(s.changed) {
		return xerrors.Wrapf(errMoved, "head %s → %s、宛先 %s（%s） → %s（%s）", s.info.headSHA, now.info.headSHA, s.info.base, s.tip, now.info.base, now.tip)
	}
	return nil
}
