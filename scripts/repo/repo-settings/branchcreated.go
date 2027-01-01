package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

var (
	errNotConfirmed = xerrors.New("作成したデプロイブランチが、ADR-0026 決定35 の条件を満たしません")
	errUnobserved   = xerrors.New("ruleset に観測できない欄が在ります。管理者の資格情報で確かめてください")
	errNoApplyFile  = xerrors.New("env の apply の workflow をちょうど1件に決められません")
)

// createdFacts は、作成したデプロイブランチについて GitHub と木から読んだ事実。どれも読み切れたものだけを持つ。
type createdFacts struct {
	life branchLife
	tip  string
	// ruleset は、宣言の ruleset と実態の違い。
	ruleset []string
	// line は、作成した commit が線の検証（と、在れば取り除きの検証）を満たさない理由。満たせば nil。
	line      error
	runs      lifeRuns
	applyFile string
	// pulls は、この名前のブランチを base とする、merge 済みの Pull Request の番号。
	pulls []int
}

// promoted は、この名前のブランチへ Pull Request が merge されたことが在るかを返します。
func (f createdFacts) promoted() bool { return f.life.promoted || len(f.pulls) > 0 }

// problems は、ADR-0026 決定35 が ruleset の適用の後に求める条件のうち、満たさないものを返します。昇格の merge を受けていれば、
// 作成の確かめの対象でないので、それだけを返す。
func (f createdFacts) problems() []string {
	if f.promoted() {
		return []string{"既に Pull Request の merge を受けています。これは立ち上げの作成の確かめで、昇格の後は使えません"}
	}
	var out []string
	for _, r := range f.ruleset {
		out = append(out, "ruleset: "+r)
	}
	for _, u := range f.life.updates {
		out = append(out, fmt.Sprintf("作成の後に更新が在ります: %s %s（%s → %s）", u.At.UTC().Format("2006-01-02T15:04:05Z"), u.Type, u.Before[:7], u.After[:7]))
	}
	if f.tip != f.life.created.After {
		out = append(out, fmt.Sprintf("先頭 %s が、作成した commit %s ではありません", f.tip, f.life.created.After))
	}
	if f.line != nil {
		out = append(out, fmt.Sprintf("作成した commit が、昇格の head の条件を満たしません: %v", f.line))
	}
	applies := 0
	for _, r := range f.runs.created {
		if r.Path == f.applyFile {
			applies++
		}
	}
	if applies != 1 {
		out = append(out, fmt.Sprintf("作成が起動した apply（%s）の run が %d 件です（1件を期待）", f.applyFile, applies))
	}
	return out
}

// checkCreatedBranch は、d のデプロイブランチが、作成し、ruleset を適用した後の条件（ADR-0026 決定35）を満たすことを、読み取りだけで
// 確かめます。満たさなければ、満たさない条件のすべてと、作り直してよいかを出して errNotConfirmed。読み切れないものが在れば、
// 満たさないとは言わずに、何も消さないよう出して、その誤りを返す。
//
// 線の検証は root の clone の git の object も読むので、呼び手は先に fetch しておく。
func checkCreatedBranch(ctx context.Context, root string, c githubClient, repo string, d branchdecl.DeployBranch, ops gitOps, out io.Writer) error {
	sha, err := confirmCreated(ctx, root, c, repo, d, ops, out)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "✅ %s: %s は %s から作られたままで、ruleset は宣言どおり、apply の run は1件です。次は make setup-environments-apply\n",
		toolName, d.Branch, sha)
	return nil
}

// confirmCreated は [checkCreatedBranch] の確かめで、通れば作成した commit を返し、何も出しません。
func confirmCreated(ctx context.Context, root string, c githubClient, repo string, d branchdecl.DeployBranch, ops gitOps, out io.Writer) (string, error) {
	f, err := readCreatedFacts(ctx, root, c, repo, d, ops)
	if err != nil {
		if !errors.Is(err, errNoBranchRecord) {
			fmt.Fprintf(out, "読み切れないものが在るので、%s を作り直してよいかは決められません。ruleset もブランチも消さないでください\n", d.Branch)
		}
		return "", err
	}
	problems := f.problems()
	if len(problems) == 0 {
		return f.tip, nil
	}
	for _, p := range problems {
		fmt.Fprintf(out, "❌ %s\n", p)
	}
	writeRecreate(out, d.Branch, f)
	return "", xerrors.Wrapf(errNotConfirmed, "%s: %d 件", d.Branch, len(problems))
}

// writeRecreate は、作り直してよいかと、作り直す前に管理者が消すものを出します。昇格の merge を受けたブランチは作り直せない。
func writeRecreate(out io.Writer, branch string, f createdFacts) {
	if f.promoted() {
		fmt.Fprintf(out, "%s は昇格の merge を受けているので、作り直してはいけません（ADR-0026 決定35）。ruleset も外さないでください\n", branch)
		return
	}
	fmt.Fprintf(out, "まだ昇格の merge を受けていません。直せなければ、立ち上げの承認者を付けたまま、次の順に消して作り直します: ruleset %s、ブランチ %s、run %s\n",
		branch, branch, strings.Join(runNumbers(f.runs), "・"))
}

func runNumbers(s lifeRuns) []string {
	all := slices.Concat(s.created, s.promoted, s.stray)
	ids := make([]int64, 0, len(all))
	for _, r := range all {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strconv.FormatInt(id, 10))
	}
	return out
}

// readCreatedFacts は、d のブランチの事実を読みます。昇格の merge を受けていれば、そこで止めて、残りを読まない。
func readCreatedFacts(ctx context.Context, root string, c githubClient, repo string, d branchdecl.DeployBranch, ops gitOps) (createdFacts, error) {
	var f createdFacts
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return f, err
	}
	if f.life, err = readLife(a, d.Branch); err != nil {
		return f, err
	}
	if f.pulls, err = ghactions.MergedPulls(a, d.Branch); err != nil || f.promoted() {
		return f, err
	}
	if f.ruleset, err = rulesetProblems(ctx, root, c, repo, d.Branch); err != nil {
		return f, err
	}
	// ruleset の実態を読んだ後に読み直す。前に読んだ記録では、その間の、保護の無い更新を見落とす。
	if f.life, err = readLife(a, d.Branch); err != nil {
		return f, err
	}
	def, err := defaultBranchOf(a)
	if err != nil {
		return f, err
	}
	if f.line, err = lineProblem(root, a, d, def, f.life.created.After, ops); err != nil {
		return f, err
	}
	if f.applyFile, err = applyFileAt(ops.run, root, f.life.created.After, d.Env); err != nil {
		return f, err
	}
	runs, err := ghactions.BranchRuns(a, d.Branch)
	if err != nil {
		return f, err
	}
	f.runs = splitRuns(f.life, runs)
	// 先頭は最後に読む。ほかを読む間の更新は、activity に現れなくても、作成した commit との違いとして出る。
	if f.tip, err = ghactions.Tip(a, d.Branch); err != nil {
		return f, err
	}
	// 読む間に最初の昇格が merge されると、先頭が違う理由は昇格で、作り直しを案内してはいけない。
	f.pulls, err = ghactions.MergedPulls(a, d.Branch)
	return f, err
}

// applyFileAt は、[applyFileOf] を commit sha の木で求めます。手元の木では、その後の改名で、作成の run と名前が合わない。
func applyFileAt(run func(dir string, args ...string) (string, error), root, sha, env string) (string, error) {
	tree, cleanup, err := commitRoot(run, root, sha, trustedFiles)
	if err != nil {
		return "", err
	}
	defer cleanup()
	return applyFileOf(tree, env)
}

func readLife(a ghactions.API, branch string) (branchLife, error) {
	all, err := ghactions.Activities(a, branch)
	if err != nil {
		return branchLife{}, err
	}
	return lifeOf(branch, all)
}

// applyFileOf は、root の木で、env の apply の environment を使う workflow のファイルを返します。env のものがちょうど1件でなければ errNoApplyFile。
func applyFileOf(root, env string) (string, error) {
	b, err := readBranches(root)
	if err != nil {
		return "", err
	}
	edits, err := renderApplyTriggers(root, b)
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range edits {
		envs, err := applyEnvs(e.current)
		if err != nil {
			return "", err
		}
		if slices.Contains(envs, env) {
			found = append(found, e.path)
		}
	}
	if len(found) != 1 {
		return "", xerrors.Wrapf(errNoApplyFile, "env %s: %d 件 %q", env, len(found), found)
	}
	return found[0], nil
}

// rulesetProblems は、名前が branch の宣言の ruleset と、実態の違いを返します。通常の突合が例外として分ける承認者数の違い
// （ADR-0026 決定7）も違いに数える —— ここで確かめた ruleset を根拠に、branch が plan の environment に入る。読み取りの権限で
// 観測できない欄が在れば errUnobserved。
func rulesetProblems(ctx context.Context, root string, c githubClient, repo, branch string) ([]string, error) {
	want, err := loadDesired(root)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(want.Rulesets, func(r desiredRuleset) bool { return r.Name == branch })
	if i < 0 {
		return nil, xerrors.Wrapf(errMissingRuleset, "%s", branch)
	}
	one := want.Rulesets[i : i+1]
	bodies, _, err := fetchRulesets(ctx, c, repo, []string{branch})
	if err != nil {
		return nil, err
	}
	d := computeDiff(desired{Rulesets: one}, live{Rulesets: bodies})
	if len(d.Unobserved) > 0 {
		return nil, xerrors.Wrapf(errUnobserved, "%s", strings.Join(d.Unobserved, "・"))
	}
	return slices.Concat(d.findings(), d.exceptions()), nil
}

// lineProblem は、commit sha が、デフォルトブランチ def の線で、昇格の head に求める検証（ADR-0026 決定31）を満たさない理由を返します。
// 読めないものが在れば、理由ではなく誤りを返す。
func lineProblem(root string, a ghactions.API, d branchdecl.DeployBranch, def, sha string, ops gitOps) (error, error) {
	if !d.FromLine(def) {
		return xerrors.Wrapf(errSource, "デフォルトブランチ %s は %s へ変更を運ぶ線ではありません（from: %s）", def, d.Branch, strings.Join(d.From, ", ")), nil
	}
	shape, err := headShape(ops.run, root, sha)
	if err != nil {
		return nil, err
	}
	err = verifyLine(a, def, sha, shape)
	if err != nil && xerrors.Is(err, ghactions.ErrAPI) {
		return nil, err
	}
	return err, nil
}

func defaultBranchOf(a ghactions.API) (string, error) {
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := a.One("", &meta); err != nil {
		return "", err
	}
	if meta.DefaultBranch == "" {
		return "", xerrors.Wrapf(ghactions.ErrAPI, "%s のデフォルトブランチを読めません", a.Base)
	}
	return meta.DefaultBranch, nil
}
