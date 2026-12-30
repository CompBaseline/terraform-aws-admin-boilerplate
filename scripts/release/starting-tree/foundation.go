package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/bringup"
	"scripts/lib/xerrors"
)

// stageTwoFirst は、段2 の変更が揃っていないときの所見の終わりに付ける案内です。
const stageTwoFirst = "。段2 を先に終えてください"

// foundationChecks は、段3 の前の検査です。段1・段2 の前には無いはずの、立ち上げの間だけのものが、env の分だけ揃っていることを求めます。
func foundationChecks() []func(*tree, string) ([]string, error) {
	return []func(*tree, string) ([]string, error){
		identityValueProblems, temporaryProblems, importProblems, placedInstanceProblems, policyProblems, markedBranchProblems,
		namedEnvironmentProblems, unplacedRootProblems, openedProblems, trustProblems,
	}
}

// temporaryProblems は、管理アカウントの identity root の、立ち上げの間だけのものが、env の分だけ1つずつ在ることを確かめます。
func temporaryProblems(t *tree, env string) ([]string, error) {
	want := append(temporaryModules(env), "provider の alias "+env, "data."+bootstrapSessionData)
	for _, name := range bootstrapLocals {
		want = append(want, "local."+name)
	}

	got := map[string]int{}

	if err := eachBlock(t, []string{path.Clean(adminIdentityDir)}, func(_ string, b *hclsyntax.Block) {
		if left := leftover(b); left != "" {
			got[left]++
		}

		if b.Type == "data" && len(b.Labels) == 2 && b.Labels[0] == bootstrapSessionData {
			got["data."+bootstrapSessionData]++
		}

		for _, name := range bootstrapLocals {
			if b.Type == "locals" && b.Body.Attributes[name] != nil {
				got["local."+name]++
			}
		}
	}); err != nil {
		return nil, err
	}

	var bad []string

	for _, w := range want {
		if got[w] != 1 {
			bad = append(bad, fmt.Sprintf("%s の %s が %d 個です%s", adminIdentityDir, w, got[w], stageTwoFirst))
		}

		delete(got, w)
	}

	for _, left := range slices.Sorted(maps.Keys(got)) {
		bad = append(bad, fmt.Sprintf("%s に、%s の立ち上げのものでない %s が在ります", adminIdentityDir, env, left))
	}

	for _, f := range []string{bootstrapProvidersTest, bootstrappingPlanFile} {
		if !t.has(f) {
			bad = append(bad, f+" がありません"+stageTwoFirst)
		}
	}

	return bad, nil
}

// placedInstanceProblems は、Policy に一時の module を見せる env の行が、本物の plan と mock の plan に1つずつ在り、作成の plan の印
// （creating）が外れていることを確かめます。
func placedInstanceProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(policyDeclFile)
	if err != nil {
		return nil, err
	}

	kids, _, err := children(src, "policy_plan", "state_backend", "instances")
	if err != nil {
		return nil, err
	}

	var bad []string

	seen := map[string]bool{}

	for _, k := range kids {
		if k.key == exampleInstances {
			continue
		}

		seen[k.key] = true

		var rows []planInstance
		if err := json.Unmarshal([]byte(src[k.value:k.end]), &rows); err != nil {
			return nil, xerrors.Wrapf(errShape, "%s の state_backend.instances の %s: %v", policyDeclFile, k.key, err)
		}

		switch {
		case k.key != realPlanRoot && k.key != mockPlanRoot, len(rows) != 1, rows[0].Env != env:
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances の %s が、%s の1行だけではありません", policyDeclFile, k.key, env))
		case rows[0].Creating != nil:
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances の %s に creating が残っています。段2 の apply の後に creating を外す Pull Request を、先に当ててください", policyDeclFile, k.key))
		}
	}

	for _, root := range []string{realPlanRoot, mockPlanRoot} {
		if !seen[root] {
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances に %s がありません%s", policyDeclFile, root, stageTwoFirst))
		}
	}

	return bad, nil
}

// markedBranchProblems は、env のデプロイブランチの行だけが立ち上げ中の印を持ち、その ruleset が在ることを確かめます。
func markedBranchProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(branchesFile)
	if err != nil {
		return nil, err
	}

	rows, _, err := children(src, "deploy")
	if err != nil {
		return nil, err
	}

	ids, err := rowIDs(src, "env", rows)
	if err != nil {
		return nil, err
	}

	if count(ids, env) != 1 {
		return []string{fmt.Sprintf("%s の %s の行が %d 個です%s", branchesFile, env, count(ids, env), stageTwoFirst)}, nil
	}

	var bad []string

	for i, r := range rows {
		keys, _, err := children(src[r.value:r.end])
		if err != nil {
			return nil, err
		}

		mark := slices.IndexFunc(keys, func(k span) bool { return k.key == bringingUpKey })
		on := mark >= 0 && src[r.value+keys[mark].value:r.value+keys[mark].end] == "true"

		if ids[i] == env && !on {
			bad = append(bad, fmt.Sprintf("%s の %s の行に %s: true がありません", branchesFile, env, bringingUpKey))
		} else if ids[i] != env && mark >= 0 {
			bad = append(bad, fmt.Sprintf("%s の %s の行に %s が残っています", branchesFile, ids[i], bringingUpKey))
		}
	}

	names, err := branchNames(src, []string{env})
	if err != nil {
		return nil, err
	}

	if f := rulesetDir + names[0] + ".json"; !t.has(f) {
		bad = append(bad, f+" がありません"+stageTwoFirst)
	}

	return bad, nil
}

// namedEnvironmentProblems は、env の environment の行が揃い、立ち上げ中として env が名指されていることを確かめます。
func namedEnvironmentProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(environmentsFile)
	if err != nil {
		return nil, err
	}

	named, err := bringup.NamedEnv([]byte(src))
	if err != nil {
		return nil, err
	}

	var bad []string

	if named != env {
		bad = append(bad, fmt.Sprintf("%s の %s が名指すのは %q で、%s ではありません", environmentsFile, bringup.ReviewersKey, named, env))
	}

	rows, _, err := children(src)
	if err != nil {
		return nil, err
	}

	ids, err := rowIDs(src, "name", rows)
	if err != nil {
		return nil, err
	}

	for _, name := range environmentNames([]string{env}) {
		if n := count(ids, name); n != 1 {
			bad = append(bad, fmt.Sprintf("%s の %s の行が %d 個です%s", environmentsFile, name, n, stageTwoFirst))
		}
	}

	return bad, nil
}

// unplacedRootProblems は、env の段3 のものが、もう在れば返します。
func unplacedRootProblems(t *tree, env string) ([]string, error) {
	var bad []string

	for _, f := range t.files(func(f string) bool { return strings.HasPrefix(f, "env/"+env+"/") }) {
		bad = append(bad, f+" が既に在ります")
	}

	if !t.has(workflowDir + gateFile(env)) {
		bad = append(bad, workflowDir+gateFile(env)+" がありません"+stageTwoFirst)
	}

	more, err := placedFragments(t, env, slices.DeleteFunc(workflowFiles(env), func(f string) bool { return f == workflowDir+gateFile(env) }))

	return append(bad, more...), err
}

// trustProblems は、一時の deployment-identity が信頼する管理のリポジトリが、管理アカウントのものと同じであることを確かめます。取り込みは
// address だけを照らすので、違っていても、別のリポジトリを信頼する role が残ったまま進みます。
func trustProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(adminIdentity)
	if err != nil {
		return nil, err
	}

	r, err := readSource(src)
	if err != nil {
		return nil, err
	}

	want, err := r.repository(deploymentIdentity)
	if err != nil {
		return nil, err
	}

	name := strings.TrimPrefix(temporaryModules(env)[1], "module.")
	if !slices.ContainsFunc(r.body.Blocks, func(b *hclsyntax.Block) bool { return b.Type == "module" && slices.Equal(b.Labels, []string{name}) }) {
		return nil, nil // 無いことは temporaryProblems が返す
	}

	got, err := r.repository(name)
	if err != nil {
		return nil, err
	}

	if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(want), " ") {
		return []string{fmt.Sprintf("%s の module.%s の github が、管理アカウントのものと違います", adminIdentity, name)}, nil
	}

	return nil, nil
}

// repository は、module name の引数 github の字面です。
func (r rootSource) repository(name string) (string, error) {
	b, err := one(r.body.Blocks, "module."+name, func(b *hclsyntax.Block) bool { return b.Type == "module" && slices.Equal(b.Labels, []string{name}) })
	if err != nil {
		return "", err
	}

	a := b.Body.Attributes["github"]
	if a == nil {
		return "", xerrors.Wrapf(errShape, "module.%s に github がありません", name)
	}

	return r.constant(a.Expr)
}
