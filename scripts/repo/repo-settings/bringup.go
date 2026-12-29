package main

import (
	"os"
	"path/filepath"
	"slices"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/checksdecl"
	"scripts/lib/cientry"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

var errPlanRow = xerrors.New("env の plan を、線の Pull Request が必須としません")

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
// 確かめます（ADR-0603 決定12）。unplaced（[unplacedMarked]）だけは、逆に、plan の検査が無いことを求める —— plan の role が
// まだ無く、成功しえない。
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
// root が呼びうる usecases/・modules/ の全部を覆うこと —— 欠けると、共有のコードだけの変更が、plan を選ばれずに線へ入る。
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
		if len(c.Paths) > 0 && !checksdecl.Covered(c.Paths, checksdecl.PathInput(in)) {
			return fail("の paths が %s の下の全部を覆いません", in)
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

// rejectBringingUpReviewers は、足している間だけの承認者の宣言（[bringup.ReviewersKey]）を拒みます。適用と実態との突合がこの鍵を
// 扱わないので、通すと、宣言だけが在って効かない承認者になる。
func rejectBringingUpReviewers(path string) error {
	src, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return xerrors.Wrapf(err, readFailedFormat, path)
	}
	named, err := bringup.NamedEnv(src)
	if err != nil {
		return xerrors.Wrapf(errDeclaration, "%s: %v", path, err)
	}
	if named != "" {
		return xerrors.Wrapf(errDeclaration, "%s: %s（env %s）を適用する道具がありません。外してください", path, bringup.ReviewersKey, named)
	}
	return nil
}
