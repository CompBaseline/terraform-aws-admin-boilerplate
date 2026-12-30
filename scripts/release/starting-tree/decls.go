package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"scripts/lib/bringup"
	"scripts/lib/cientry"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

const (
	branchesFile     = ".github/settings/branches.json"
	checksFile       = ".github/settings/checks.json"
	environmentsFile = ".github/settings/environments.json"
	rulesetDir       = ".github/settings/rulesets/"
	policyDeclFile   = "conftest/plan/decl.json"
	rootDeclKey      = "root_decl"
	managementEnv    = "admin"
	promotionEnv     = "prd"
)

// environmentKinds は、env ごとに置く GitHub の environment の名前の、env の後ろに付く部分です。
var environmentKinds = []string{
	"plan", "apply", "apply-identity", "unlock", "unlock-identity", "ops-plan", "ops-apply", "ops-approve", "ops-verify",
}

// deployBranches は、メンバーの env のデプロイブランチの名前を返します。env ごとにちょうど1つでなければ errShape。
func deployBranches(t *tree, members []string) ([]string, error) {
	raw, err := t.read(branchesFile)
	if err != nil {
		return nil, err
	}

	var decl struct {
		Deploy []struct {
			Branch string `json:"branch"`
			Env    string `json:"env"`
		} `json:"deploy"`
	}
	if err := json.Unmarshal([]byte(raw), &decl); err != nil {
		return nil, xerrors.Join(errShape, err)
	}

	var out []string

	used := map[string]bool{}
	for _, d := range decl.Deploy {
		if used[d.Branch] {
			return nil, xerrors.Wrapf(errShape, "%s: branch %s の行が2つ以上在ります", branchesFile, d.Branch)
		}

		used[d.Branch] = true
	}

	for _, env := range members {
		n := 0

		for _, d := range decl.Deploy {
			if d.Env == env && d.Branch != "" {
				out = append(out, d.Branch)
				n++
			}
		}

		if n != 1 {
			return nil, xerrors.Wrapf(errShape, "%s: env %s の行が %d 個です", branchesFile, env, n)
		}
	}

	return out, nil
}

func dropRoots(t *tree, members []string) error {
	for _, env := range members {
		if err := t.removeDir("env/" + env); err != nil {
			return err
		}
	}

	return nil
}

func dropRulesets(t *tree, branches []string) error {
	for _, b := range branches {
		if err := t.remove(rulesetDir + b + ".json"); err != nil {
			return err
		}
	}

	return nil
}

func editDeclarations(t *tree, scope scope) error {
	members := scope.gone

	for _, e := range []struct {
		file string
		f    func(string) (string, error)
	}{
		{branchesFile, func(s string) (string, error) { return editBranches(s, scope) }},
		{checksFile, func(s string) (string, error) {
			return dropByField(s, "plan_env", members, "checks")
		}},
		{environmentsFile, func(s string) (string, error) { return editEnvironments(s, scope) }},
		{policyDeclFile, func(s string) (string, error) { return editMockRoots(s, members) }},
		{pendingenvs.DeclFile, func(s string) (string, error) { return editRootDecl(s, members) }},
	} {
		if err := t.edit(e.file, func(s string) (string, error) {
			out, err := e.f(s)
			if err != nil {
				return "", err
			}

			return valid(out)
		}); err != nil {
			return err
		}
	}

	return nil
}

// editEnvironments は、外す env の environment の行を外し、残すメンバーの env が無ければ、管理アカウントの env を立ち上げ中として名指します
// （メンバーを足し始める前に外す名指しなので、メンバーの在る木には無い）。外した env の environment の名前の行が残れば errShape です。merge を承認とする
// env の承認の environment は、行が無いのが正しいので、外す側では数えません。
func editEnvironments(src string, s scope) (string, error) {
	members := s.gone

	out, err := dropByField(src, "name", environmentNames(members))
	if err != nil {
		return "", err
	}

	// struct で受けると、大文字と小文字だけが違う鍵も name に読む。
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return "", xerrors.Join(errShape, err)
	}

	for _, r := range rows {
		name, _, err := stringField(string(r), "name")
		if err != nil {
			return "", err
		}

		for _, k := range environmentKinds {
			if env, ok := strings.CutSuffix(name, "-"+k); ok && slices.Contains(members, env) {
				return "", xerrors.Wrapf(errShape, "%s の行が在ります。%s は merge を承認とするので、持たないはずです", name, env)
			}
		}
	}

	if len(s.kept) != 0 {
		return out, nil
	}

	return nameBringingUp(out)
}

// nameBringingUp は、environment の宣言 src で、管理アカウントの env を立ち上げ中として名指します（ADR-0603 決定49）。承認者を置く environment の行ごとに、
// [bringup.ReviewersKey] を足す。行がちょうど1つでない、どこかの行に既に名指しが在る、のどちらも errShape。
func nameBringingUp(src string) (string, error) {
	named, err := bringup.NamedEnv([]byte(src))
	if err != nil {
		return "", xerrors.Join(errShape, err)
	}

	if named != "" {
		return "", xerrors.Wrapf(errShape, "%s が既に env %s を名指しています", bringup.ReviewersKey, named)
	}

	for _, name := range bringup.ApproverEnvironments(managementEnv) {
		if src, err = nameRow(src, name); err != nil {
			return "", err
		}
	}

	return src, nil
}

// nameRow は、environment の宣言 src の、name の行の最後に [bringup.ReviewersKey] を足します。
func nameRow(src, name string) (string, error) {
	rows, _, err := children(src)
	if err != nil {
		return "", err
	}

	var hits []span

	for _, r := range rows {
		v, ok, err := stringField(src[r.value:r.end], "name")
		if err != nil {
			return "", err
		}

		if ok && v == name {
			hits = append(hits, r)
		}
	}

	if len(hits) != 1 {
		return "", xerrors.Wrapf(errShape, "name が %s の行が %d 個です", name, len(hits))
	}

	r := hits[0]

	row, err := appendMember(src[r.value:r.end], fmt.Sprintf("%q: [%q]", bringup.ReviewersKey, bringup.Reviewer))
	if err != nil {
		return "", err
	}

	return src[:r.value] + row + src[r.end:], nil
}

func environmentNames(members []string) []string {
	out := make([]string, 0, len(environmentKinds)*len(members))

	for _, env := range members {
		for _, k := range environmentKinds {
			if k == "ops-approve" && cientry.OpsMergeApproved(env) {
				continue
			}

			out = append(out, env+"-"+k)
		}
	}

	return out
}

// dropByField は、path の指す array か object から、field の値が values のどれかである行を外します。values のそれぞれに当たる行が、ちょうど
// 1つでなければ errShape です。
func dropByField(src, field string, values []string, path ...string) (string, error) {
	hits := map[string]int{}

	out, _, err := dropChildren(src, func(_, value string) (bool, error) {
		v, ok, err := stringField(value, field)
		if err != nil || !ok || !slices.Contains(values, v) {
			return false, err
		}

		hits[v]++

		return true, nil
	}, path...)
	if err != nil {
		return "", err
	}

	for _, v := range values {
		if hits[v] != 1 {
			return "", xerrors.Wrapf(errShape, "%s が %s の行が %d 個です", field, v, hits[v])
		}
	}

	return out, nil
}

func stringField(value, field string) (string, bool, error) {
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &row); err != nil {
		return "", false, xerrors.Join(errShape, err)
	}

	raw, ok := row[field]
	if !ok {
		return "", false, nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false, xerrors.Join(errShape, err)
	}

	return s, true, nil
}

// editBranches は、外す env の行を外し、昇格の起点（release_base）の prd も外すときは、起点を管理アカウントの行へ移します。
func editBranches(src string, s scope) (string, error) {
	out, err := dropByField(src, "env", s.gone, "deploy")
	if err != nil {
		return "", err
	}

	rows, _, err := children(out, "deploy")
	if err != nil {
		return "", err
	}

	admin := span{}
	left := make([]string, 0, len(rows))

	for _, r := range rows {
		row := out[r.value:r.end]

		env, _, err := stringField(row, "env")
		if err != nil {
			return "", err
		}

		// 起点の行は1つだけで、prd が在ればその行。
		if strings.Contains(row, `"release_base"`) != (env == promotionEnv) {
			return "", xerrors.Wrapf(errShape, "起点（release_base）が %s の行ではありません", promotionEnv)
		}

		if env == keptEnv {
			admin = r
		}

		left = append(left, env)
	}

	want := s.envs()
	slices.Sort(want)
	slices.Sort(left)

	if !slices.Equal(left, want) {
		return "", xerrors.Wrapf(errShape, "残る行の env が %s です（残すのは %s）", strings.Join(left, ", "), strings.Join(want, ", "))
	}

	if slices.Contains(want, promotionEnv) {
		return out, nil
	}

	row, err := appendMember(out[admin.value:admin.end], `"release_base": true`)
	if err != nil {
		return "", err
	}

	return out[:admin.value] + row + out[admin.end:], nil
}

// editMockRoots は、env の Policy に掛ける mock の plan の一覧から、メンバーの env の root を外します。identity root は env ごとにちょうど1つ在るはずのもの。
func editMockRoots(src string, members []string) (string, error) {
	path := []string{"policy_plan", "env_mock_roots"}
	workload, identity := map[string]bool{}, make([]string, 0, len(members))

	for _, env := range members {
		workload["env/"+env] = true
		identity = append(identity, "env/"+env+"/identity")
	}

	// workload root は、mock の plan を持たない env が在ってよい。
	out, _, err := dropChildren(src, func(_, value string) (bool, error) {
		dir, _, err := stringField(value, "dir")

		return workload[dir], err
	}, path...)
	if err != nil {
		return "", err
	}

	return dropByField(out, "dir", identity, path...)
}

// editRootDecl は、メンバーの env をすべて pending_envs に載せ、account-baseline を呼ばない env に管理アカウントを足します。
func editRootDecl(src string, members []string) (string, error) {
	quoted := make([]string, 0, len(members))
	for _, env := range members {
		quoted = append(quoted, fmt.Sprintf("%q", env))
	}

	out, err := appendMember(src, `"pending_envs": [`+strings.Join(quoted, ", ")+`]`, rootDeclKey)
	if err != nil {
		return "", err
	}

	path := []string{rootDeclKey, "required_callers", baselineUsecase, "except"}

	except, _, err := children(out, path...)
	if err != nil {
		return "", err
	}

	if len(except) != 0 {
		return "", xerrors.Wrapf(errShape, "%s が空ではありません", strings.Join(path, "."))
	}

	return replaceValue(out, fmt.Sprintf("[%q]", keptEnv), path...)
}
