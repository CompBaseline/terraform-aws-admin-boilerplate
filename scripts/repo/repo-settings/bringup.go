package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/bootstrapclose"
	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/checksdecl"
	"scripts/lib/cientry"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

var (
	errPlanRow       = xerrors.New("env の plan を、線の Pull Request が必須としません")
	errNotBringingUp = xerrors.New("立ち上げ中の env ではありません（ADR-0603 決定49）")
	errApprovers     = xerrors.New("立ち上げの承認者が揃っていません（make setup-environments-apply）")
)

// unplacedMarked は、足している途中の印（bringing_up）が付き、木に root がどちらも無い env を返します。無ければ空。ADR-0603 決定12
// の例外と、deployment-identity の root をまだ求めないことは、この env だけに当たる。
func unplacedMarked(root string, b branches) (string, error) {
	d, ok := b.BringingUp()
	if !ok {
		return "", nil
	}
	n, err := pendingenvs.PlacedRoots(os.ReadDir, root, d.Env)
	if err != nil {
		return "", xerrors.Wrapf(err, "env %s の root の有無", d.Env)
	}
	if n > 0 {
		return "", nil
	}
	return d.Env, nil
}

// checkPlanRows は、デプロイブランチの env ごとに、checks.json がその env の plan を線の Pull Request で必須とすることを
// 確かめます（ADR-0603 決定12）。unplaced（[unplacedMarked]）だけは、逆に、plan の検査が無いことを求める。
func checkPlanRows(b branches, checks checksdecl.Decl, unplaced string) error {
	for _, d := range b.Deploy {
		var rows []checksdecl.Check
		for _, c := range checks.Checks {
			if c.PlanEnv == d.Env {
				rows = append(rows, c)
			}
		}
		switch {
		case d.Env == unplaced && len(rows) == 0:
			continue
		case d.Env == unplaced:
			return xerrors.Wrapf(errPlanRow, "env %s は足している途中で root が無いので、%s に plan_env %q の検査を置けません。root を足す変更で置いてください", d.Env, checksdecl.File, d.Env)
		case len(rows) != 1:
			return xerrors.Wrapf(errPlanRow, "%s に plan_env %q の検査が %d 件あります（1件を期待）", checksdecl.File, d.Env, len(rows))
		}
		if err := checkPlanRow(b, d, rows[0]); err != nil {
			return err
		}
	}
	return nil
}

// checkPlanRow は、検査 c が、d の env の2つの root の plan を、d へ変更を運ぶどの線でも必須とすることを確かめます。paths は、root と、
// root が呼びうる usecases/・modules/ の、検査が読む拡張子の全部を覆うこと —— 欠けると、共有のコードだけの変更が、plan を選ばれずに線へ入る。
func checkPlanRow(b branches, d branchdecl.DeployBranch, c checksdecl.Check) error {
	fail := func(format string, args ...any) error {
		return xerrors.Wrapf(errPlanRow, "%s の %s "+format, append([]any{checksdecl.File, c.Name}, args...)...)
	}
	if c.Required == nil || !*c.Required {
		return fail("の required が true ではありません")
	}
	if want := planContextNames(d.Env); !slices.Equal(c.Contexts, want) {
		return fail("の contexts は %q でなければなりません", want)
	}
	dir := envDir + "/" + d.Env + "/"
	for _, in := range []string{dir, "usecases/", "modules/"} {
		if len(c.Paths) > 0 && !checksdecl.CoversTerraform(c.Paths, in) {
			return fail("の paths が %s の下の、検査が読む拡張子の全部を覆いません", in)
		}
	}
	for _, line := range d.From {
		base := line + branchdecl.Version{}.String()
		ok, err := c.Selected(checksdecl.Change{Files: []string{dir + "main.tf"}}, base, b)
		if err != nil {
			return xerrors.Wrapf(err, "%s の %s", checksdecl.File, c.Name)
		}
		if !ok {
			return fail("が、線 %s への Pull Request で %s の変更に選ばれません", line, dir)
		}
	}
	return nil
}

func planContextNames(env string) []string {
	return []string{"plan-" + env + "-" + string(cientry.RootIdentity), "plan-" + env + "-" + string(cientry.RootWorkload)}
}

// checkBringingUpReviewers は、path の宣言が立ち上げ中の env を名指すなら、その承認者の鍵（[bringup.ReviewersKey]）が、承認者を置く
// environment（[bringup.ApproverEnvironments]）のちょうど全部に在ることを確かめ、名指された env を返します。名指しが無ければ空。
func checkBringingUpReviewers(path string, envs []environment) (string, error) {
	src, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", xerrors.Wrapf(err, readFailedFormat, path)
	}
	named, err := bringup.NamedEnv(src)
	if err != nil {
		return "", xerrors.Wrapf(errDeclaration, "%s: %v", path, err)
	}
	if named == "" {
		return "", nil
	}
	want := bringup.ApproverEnvironments(named)
	var problems []string
	for _, e := range envs {
		has, wanted := e.BringingUpReviewers != nil, slices.Contains(want, e.Name)
		switch {
		case has && !wanted:
			problems = append(problems, e.Name+" には書けません")
		case !has && wanted:
			problems = append(problems, e.Name+" にありません")
		}
		want = slices.DeleteFunc(want, func(name string) bool { return name == e.Name })
	}
	for _, name := range want {
		problems = append(problems, environmentLabel+name+" の宣言がありません")
	}
	if len(problems) > 0 {
		return "", xerrors.Wrapf(errDeclaration, "%s: env %s の %s が揃っていません: %s", path, named, bringup.ReviewersKey, strings.Join(problems, "; "))
	}
	return named, nil
}

// checkNamedMark は、足している途中の印（bringing_up）の付いた env が在るなら、それを named が名指すことを確かめます。逆は求めない ——
// admin は印を持てず、印を外した後も承認者は残る（ADR-0603 決定49・50）。
func checkNamedMark(b branches, named string) error {
	if d, ok := b.BringingUp(); ok && d.Env != named {
		return xerrors.Wrapf(errDeclaration, "足している途中の印の付いた env %s を、%s の %s が名指していません（名指し: %q）", d.Env, environmentsFile, bringup.ReviewersKey, named)
	}
	return nil
}

// checkNamedPending は、named と足している途中の印の env が、立ち上げの終わっていない env の宣言（pending_envs）に在ることを確かめます。
// 閉じた env に残った承認者は、誰も気付かないまま、その env の昇格を止め続ける。管理アカウントの env は pending_envs に載らないので、
// 名指しだけを許す。
func checkNamedPending(root string, b branches, named string) error {
	marked := ""
	if d, ok := b.BringingUp(); ok {
		marked = d.Env
	}
	if named == "" && marked == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(root, bootstrapclose.DeclFile)))
	if err != nil {
		return xerrors.Wrapf(err, readFailedFormat, bootstrapclose.DeclFile)
	}
	decl, err := bootstrapclose.ParseDecl(raw)
	if err != nil {
		return err
	}
	pending, err := pendingenvs.Read(os.ReadFile, os.ReadDir, root)
	if err != nil {
		return err
	}
	if marked != "" && !slices.Contains(pending.Pending, marked) {
		return xerrors.Wrapf(errDeclaration, "%s の足している途中の印の付いた env %s が、%s の pending_envs にありません", branchesFile, marked, bootstrapclose.DeclFile)
	}
	if named != "" && named != decl.ManagementEnv && !slices.Contains(pending.Pending, named) {
		return xerrors.Wrapf(errDeclaration, "%s の %s が名指す env %s が、%s の pending_envs にありません。承認者を外す変更を先に merge し、その後で pending_envs から外してください（外してよい条件は ADR-0603 決定49。確かめるのは make bringing-up-removable-check）",
			environmentsFile, bringup.ReviewersKey, named, bootstrapclose.DeclFile)
	}
	return nil
}

// checkApprovers は、宣言が名指す立ち上げ中の env について、承認者を置く environment の実態が宣言どおりであることを、読み取りだけで
// 確かめます。role もブランチも要らない —— 承認者は、そのどちらよりも前に置く（ADR-0603 決定49）。
func checkApprovers(ctx context.Context, root string, c githubClient, repo string, out io.Writer) error {
	want, err := loadDesired(root)
	if err != nil {
		return err
	}
	if want.BringingUp == nil {
		return xerrors.Wrapf(errNotBringingUp, "%s に %s がありません", environmentsFile, bringup.ReviewersKey)
	}
	if want.OwnerID, err = fetchOwner(ctx, c, repo); err != nil {
		return err
	}
	envs, err := fetchEnvironments(ctx, c, repo)
	if err != nil {
		return err
	}
	problems := approverProblems(want, envs)
	for _, p := range problems {
		fmt.Fprintf(out, "❌ %s\n", p)
	}
	if len(problems) > 0 {
		return xerrors.Wrapf(errApprovers, "env %s: %d 件", want.BringingUp.Env, len(problems))
	}
	names := bringup.ApproverEnvironments(want.BringingUp.Env)
	fmt.Fprintf(out, "✅ %s: 立ち上げ中の env %s の environment %d 件（%s）の承認者は、リポジトリの所有者だけです\n",
		toolName, want.BringingUp.Env, len(names), strings.Join(names, "・"))
	return nil
}

// approverProblems は、立ち上げ中の env の、承認者を置く environment の、宣言と実態 got の違いを返します。
func approverProblems(want desired, got map[string]liveEnv) []string {
	names := bringup.ApproverEnvironments(want.BringingUp.Env)
	var out []string
	for _, e := range want.Envs {
		if !slices.Contains(names, e.Name) {
			continue
		}
		for _, f := range diffEnv(e, got, want.OwnerID).Findings {
			out = append(out, environmentLabel+e.Name+": "+f)
		}
	}
	return out
}
