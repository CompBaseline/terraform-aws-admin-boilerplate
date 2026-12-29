package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

const (
	lineRunTries    = 13
	lineRunInterval = 10 * time.Second
	// lineRunRecovery は、docs/setup/bootstrap.md の 0-2 と同じ文にする。
	lineRunRecovery = "リポジトリの Settings > Actions で Actions を許し、止まっている workflow を有効にする。git commit --allow-empty で空の commit を打ち、make setup-repo を打ち直す"
)

var (
	errSetupNotReady = xerrors.New("初期化を始められません。GitHub の設定は何も変えていません")
	errNoLineRun     = xerrors.New("線の先頭の commit に、線の検証の push の run がありません。線はまだ保護されていません")
	errEarlyEnable   = xerrors.New("environment の実態が宣言どおりでないので、workflow を1つも有効にしていません。make setup-repo の途中なら、打ち直してください。それでも残る違いは、このリポジトリの environment の画面で直してから、もう一度打ち直してください")
	errUnsettled     = xerrors.New("environment の実態が、宣言どおりではありません。何も消していません")
)

// setupReady は、make setup-repo の最初の書き込みの前に、宣言のデプロイブランチが立ち上げ中の env の1本だけで、それがまだ無く、
// その名前の残り（merge 済みの Pull Request、run、ruleset）も無いことを確かめます。満たさないものを全部出して errSetupNotReady。
// 読み切れないものか、承認者にできない所有者なら、その誤りを返す。
func setupReady(ctx context.Context, root string, c githubClient, repo string, out io.Writer) error {
	want, err := loadDesired(root)
	if err != nil {
		return err
	}
	b, err := readBranches(root)
	if err != nil {
		return err
	}
	if want.BringingUp == nil {
		return xerrors.Wrapf(errSetupNotReady, "%s が、立ち上げ中の env を %s で名指していません。make setup-starting-tree で開始の木を作り、commit を先に打ってください",
			environmentsFile, bringup.ReviewersKey)
	}
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return err
	}
	if _, err := fetchOwner(ctx, c, repo); err != nil {
		return err
	}
	branch := want.BringingUp.Branch
	var problems []string
	for _, d := range b.Deploy {
		if d.Branch != branch {
			problems = append(problems, fmt.Sprintf("%s が、立ち上げ中でないデプロイブランチ %s を持っています。初期化は、開始の木からだけ始めます", branchesFile, d.Branch))
		}
	}
	for _, read := range []func() ([]string, error){
		func() ([]string, error) { return leftovers(a, branch) },
		func() ([]string, error) { return targetingRulesets(ctx, c, repo, branch) },
	} {
		found, err := read()
		if err != nil {
			return err
		}
		problems = append(problems, found...)
	}
	if err := reportProblems(problems, errSetupNotReady, out); err != nil {
		return err
	}
	fmt.Fprintf(out, "✅ %s は、初期化を始められる状態です\n", repo)
	return nil
}

// reportProblems は、problems を1行ずつ出し、1件でも在れば sentinel を返します。
func reportProblems(problems []string, sentinel error, out io.Writer) error {
	for _, p := range problems {
		fmt.Fprintf(out, "❌ %s\n", p)
	}
	if len(problems) > 0 {
		return xerrors.Wrapf(sentinel, "%d 件", len(problems))
	}
	return nil
}

// lineRunStarted は、root の clone の HEAD がデフォルトブランチの先頭で、その commit に、線の検証の push の run が在ることを、wait を
// 挟んで [lineRunTries] 回まで確かめます。成功は求めない。現れなければ、有効でない workflow の名前と戻し方を出して errNoLineRun。
func lineRunStarted(ctx context.Context, root string, c githubClient, repo string, wait func(time.Duration), ops gitOps, out io.Writer) error {
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return err
	}
	src, source, err := lineRunSubject(root, a, ops)
	if err != nil {
		return err
	}
	for try := range lineRunTries {
		if try > 0 {
			wait(lineRunInterval)
		}
		id, found, err := lineRunOf(a, src, source)
		if err != nil {
			return err
		}
		if found {
			fmt.Fprintf(out, "✅ %s の先頭 %s に、%s の run %d が在ります\n", src.line, src.sha, source.path(), id)
			return nil
		}
	}
	if err := printStopped(ctx, c, repo, out); err != nil {
		return err
	}
	return xerrors.Wrapf(errNoLineRun, "%s の %s に %s の run がありません", src.line, src.sha, source.path())
}

// lineRunSubject は、デフォルトブランチとその先頭の commit と、そこで求める run の種類を返します。root の clone の HEAD がその先頭で
// なければ errNoLineRun。
func lineRunSubject(root string, a ghactions.API, ops gitOps) (createSource, lineSource, error) {
	src, err := readCreateSource(a)
	if err != nil {
		return createSource{}, lineSource{}, err
	}
	head, err := ops.run(root, "rev-parse", "HEAD")
	if err != nil {
		return createSource{}, lineSource{}, err
	}
	if head = strings.TrimSpace(head); head != src.sha {
		return createSource{}, lineSource{}, xerrors.Wrapf(errNoLineRun, "デフォルトブランチ %s の先頭 %s が、手元の HEAD %s と違います。make setup-repo を打ち直してください", src.line, src.sha, head)
	}
	source, err := pushSource(ops, root, src.sha)
	return src, source, err
}

// lineRunOf は、src の commit に在る source の run の1つの ID を返します。求めた線の push の run でない行が一覧に在れば
// [ghactions.ErrAPI]。
func lineRunOf(a ghactions.API, src createSource, source lineSource) (int64, bool, error) {
	runs, err := ghactions.Runs(a, source.workflow, url.Values{"event": {eventPush}, "branch": {src.line}, "head_sha": {src.sha}})
	if err != nil {
		return 0, false, err
	}
	for _, r := range runs {
		if r.Event != eventPush || r.HeadBranch != src.line || r.HeadSHA != src.sha {
			return 0, false, xerrors.Wrapf(ghactions.ErrAPI, "run %d は、求めた %s の %s の push の run ではありません（event %q・branch %q・head %q）", r.ID, src.line, src.sha, r.Event, r.HeadBranch, r.HeadSHA)
		}
	}
	if len(runs) == 0 {
		return 0, false, nil
	}
	return runs[0].ID, true, nil
}

// requireLineRun は、立ち上げ中の env が名指され、リリース線の ruleset がまだ無い間だけ、線の検証の push の run が在ることを、書き込みの
// 前に1回読んで確かめます。先に ruleset を当てると、run を起こす push ができなくなる。
func requireLineRun(root string, c githubClient, repo string, want desired, d diff, ops gitOps) error {
	if want.BringingUp == nil || !slices.ContainsFunc(d.Rulesets, func(r rulesetDiff) bool { return r.Name == branchdecl.RoleRelease && r.Missing }) {
		return nil
	}
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return err
	}
	src, source, err := lineRunSubject(root, a, ops)
	if err != nil {
		return err
	}
	_, found, err := lineRunOf(a, src, source)
	if err != nil {
		return err
	}
	if !found {
		return xerrors.Wrapf(errNoLineRun, "%s の %s に %s の run がありません。戻し方: %s", src.line, src.sha, source.path(), lineRunRecovery)
	}
	return nil
}

// requireEnvironments は、立ち上げ中の env が名指されている間だけ、environment の実態が宣言どおりであることを確かめます。無い
// environment を使う workflow が走ると、GitHub が保護の無いものを作る。
func requireEnvironments(ctx context.Context, root string, c githubClient, repo string, out io.Writer) error {
	src, err := os.ReadFile(filepath.Join(root, environmentsFile)) //nolint:gosec // root からの固定の位置
	if err != nil {
		return xerrors.Wrapf(err, readFailedFormat, environmentsFile)
	}
	named, err := bringup.NamedEnv(src)
	if err != nil {
		return xerrors.Wrap(err, environmentsFile)
	}
	if named == "" {
		return nil
	}
	want, got, d, err := observe(ctx, root, c, repo)
	if err != nil {
		return err
	}
	withheld, err := patternsWithoutBranch(c, repo, want, got)
	if err != nil {
		return err
	}
	if err := reportProblems(slices.Concat(environmentFindings(got, d, out), withheld), errEarlyEnable, out); err != nil {
		return xerrors.Wrap(err, repo)
	}
	return nil
}

// printStopped は、有効でない workflow の名前と、線の検証の run を起こす戻し方を出します。
func printStopped(ctx context.Context, c githubClient, repo string, out io.Writer) error {
	workflows, err := listWorkflows(ctx, c, repo)
	if err != nil {
		return err
	}
	var stopped []string
	for _, w := range workflows {
		if w.State != "active" {
			stopped = append(stopped, w.Name+"（"+w.State+"）")
		}
	}
	if len(stopped) > 0 {
		fmt.Fprintf(out, "🟡 有効でない workflow: %s\n", strings.Join(stopped, ", "))
	}
	fmt.Fprintln(out, "戻し方: "+lineRunRecovery)
	return nil
}

// pushSource は、commit sha の木について、線への push で起動する検証の run の種類を返します。
func pushSource(ops gitOps, root, sha string) (lineSource, error) {
	shape, err := headShape(ops.run, root, sha)
	if err != nil {
		return lineSource{}, err
	}
	sources, err := sourcesOf(shape)
	if err != nil {
		return lineSource{}, err
	}
	i := slices.IndexFunc(sources, func(s lineSource) bool { return s.event == eventPush })
	if i < 0 {
		return lineSource{}, xerrors.Wrapf(errNoLineRun, "push で起動する線の検証が、%s の木にありません", sha)
	}
	return sources[i], nil
}

// setupSettled は、初期化の途中の workflow が作ったものを含めて、environment の実態が宣言どおりで、立ち上げ中の env のデプロイ
// ブランチがまだ無いことを確かめます。宣言に無い environment は、使えるブランチを絞っていなければ errUnsettled、絞っていれば名前を
// 出すだけ。どれも消さない。
func setupSettled(ctx context.Context, root string, c githubClient, repo string, out io.Writer) error {
	want, got, d, err := observe(ctx, root, c, repo)
	if err != nil {
		return err
	}
	problems := environmentFindings(got, d, out)
	if want.BringingUp != nil {
		found, err := earlyBranchProblems(c, repo, want, got)
		if err != nil {
			return err
		}
		problems = append(problems, found...)
	}
	if err := reportProblems(problems, errUnsettled, out); err != nil {
		return err
	}
	fmt.Fprintln(out, "✅ environment の実態は、宣言どおりです")
	return nil
}

// environmentFindings は、宣言と違う environment と、宣言に無く、使えるブランチを絞っていない environment を返します。宣言に無くても、
// 絞っているものは、名前を出すだけ。
func environmentFindings(got live, d diff, out io.Writer) []string {
	var problems []string
	for _, e := range d.Envs {
		for _, f := range e.Findings {
			problems = append(problems, environmentLabel+e.Name+": "+f)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(got.Envs)) {
		if !slices.Contains(d.Extra, name) {
			continue
		}
		if p := got.Envs[name].Policy; p == nil || *p == (branchPolicy{}) {
			problems = append(problems, environmentLabel+name+": 宣言に無く、どのブランチからも使えます。中身を見て、要らなければ消してください")
			continue
		}
		fmt.Fprintf(out, "🟡 %s%s: 宣言に無い environment です\n", environmentLabel, name)
	}
	return problems
}

// earlyBranchProblems は、立ち上げ中の env のデプロイブランチが既に在るか、無いのに plan の environment が許していることを返します。
func earlyBranchProblems(c githubClient, repo string, want desired, got live) ([]string, error) {
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return nil, err
	}
	present, err := branchPresent(a, want.BringingUp.Branch)
	if err != nil {
		return nil, err
	}
	if present {
		return []string{"ブランチ " + want.BringingUp.Branch + " が、初期化の間に作られました"}, nil
	}
	return patternsWithoutBranch(c, repo, want, got)
}
