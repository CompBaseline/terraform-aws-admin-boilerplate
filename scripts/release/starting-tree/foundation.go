package main

import (
	"encoding/json"
	"errors"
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
const (
	stageTwoFirst   = "。段2 を先に終えてください"
	missingStageTwo = " がありません" + stageTwoFirst
)

// foundationChecks は、段3 の前の検査です。段1・段2 の前には無いはずの、立ち上げの間だけのものが、env の分だけ揃っていることを求めます。
func foundationChecks() []func(*tree, string) ([]string, error) {
	return []func(*tree, string) ([]string, error){
		identityValueProblems, temporaryProblems, importProblems, placedInstanceProblems, policyProblems, markedBranchProblems,
		namedEnvironmentProblems, unplacedRootProblems, openedProblems, memberProviderProblems, trustProblems,
	}
}

// temporaryCounts は、管理アカウントの identity root に在る、立ち上げの間だけのものを数えます。
func temporaryCounts(t *tree) (map[string]int, error) {
	got := map[string]int{}

	err := eachBlock(t, []string{path.Clean(adminIdentityDir)}, func(_ string, b *hclsyntax.Block) {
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
	})

	return got, err
}

// temporaryProblems は、管理アカウントの identity root の、立ち上げの間だけのものが、env の分だけ1つずつ在ることを確かめます。
func temporaryProblems(t *tree, env string) ([]string, error) {
	want := append(temporaryModules(env), "provider の alias "+env, "data."+bootstrapSessionData)
	for _, name := range bootstrapLocals {
		want = append(want, "local."+name)
	}

	got, err := temporaryCounts(t)
	if err != nil {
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
			bad = append(bad, f+missingStageTwo)
		}
	}

	return bad, nil
}

// placedInstanceKeys は、段2 の書く行の鍵です。creating は含めない。
var placedInstanceKeys = []string{"deployment_identity", "env", "name", "state_backend"}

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

	seen := map[string]int{}
	modules := temporaryModules(env)
	want := planInstance{Name: env, Env: env, StateBackend: modules[0] + ".", DeploymentIdentity: modules[1] + "."}

	for _, k := range kids {
		if k.key == exampleInstances {
			continue
		}

		seen[k.key]++

		var (
			rows []planInstance
			keys []map[string]json.RawMessage
		)

		if err := errors.Join(json.Unmarshal([]byte(src[k.value:k.end]), &rows), json.Unmarshal([]byte(src[k.value:k.end]), &keys)); err != nil {
			return nil, xerrors.Wrapf(errShape, "%s の state_backend.instances の %s: %v", policyDeclFile, k.key, err)
		}

		// 段2 の書かない鍵（deployment_identity_root など）は、Policy の見る相手を変える。Go は鍵の大文字と小文字を分けずに読む。
		marked := len(keys) == 1 && keys[0]["creating"] != nil
		if marked {
			rows[0].Creating = nil
			delete(keys[0], "creating")
		}

		switch {
		case k.key != realPlanRoot && k.key != mockPlanRoot, len(rows) != 1, rows[0] != want, !slices.Equal(slices.Sorted(maps.Keys(keys[0])), placedInstanceKeys):
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances の %s が、段2 の置いた %s の1行だけではありません", policyDeclFile, k.key, env))
		case marked:
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances の %s に creating が残っています。段2 の apply の後に creating を外す Pull Request を、先に当ててください", policyDeclFile, k.key))
		}
	}

	for _, root := range []string{realPlanRoot, mockPlanRoot} {
		if seen[root] != 1 {
			bad = append(bad, fmt.Sprintf("%s の state_backend.instances の %s が %d 個です%s", policyDeclFile, root, seen[root], stageTwoFirst))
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
		bad = append(bad, f+missingStageTwo)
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

	approvers := bringup.ApproverEnvironments(env)

	for i, r := range rows {
		keys, _, err := childrenAt(src, r.value)
		if err != nil {
			return nil, err
		}

		if slices.ContainsFunc(keys, func(k span) bool { return k.key == bringup.ReviewersKey }) != slices.Contains(approvers, ids[i]) {
			bad = append(bad, fmt.Sprintf("%s の %s の行の %s の有無が、立ち上げの間の承認者の組と違います", environmentsFile, ids[i], bringup.ReviewersKey))
		}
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
		bad = append(bad, workflowDir+gateFile(env)+missingStageTwo)
	}

	more, err := placedFragments(t, env, slices.DeleteFunc(workflowFiles(env), func(f string) bool { return f == workflowDir+gateFile(env) }))

	return append(bad, more...), err
}

// memberProviderProblems は、env のアカウントへ入る provider とその仕組みが、段2 の置いた形のままであることを確かめます。引き受ける role は local を
// たどって決まるので、provider の行だけを見ても、別のアカウントへ入る変更は分かりません。
func memberProviderProblems(t *tree, env string) ([]string, error) {
	src, err := t.read(adminProvidersFile)
	if err != nil {
		return nil, err
	}

	project, region, err := adminNames(t)
	if err != nil {
		return nil, err
	}

	placed, err := codeTokens(src)
	if err != nil {
		return nil, err
	}

	want, err := codeTokens(fill(memberProviderText, map[string]string{"e": env, "p": project, "r": region}))
	if err != nil {
		return nil, err
	}

	if !containsTokens(placed, want) {
		return []string{fmt.Sprintf("%s の、%s のアカウントへ入る provider とその local が、段2 の置いた形ではありません", adminProvidersFile, env)}, nil
	}

	return nil, nil
}

// containsTokens は、all の中に、part と同じ字句の並びが在るかを返します。
func containsTokens(all, part hclsyntax.Tokens) bool {
	same := func(a, b hclsyntax.Token) bool { return a.Type == b.Type && string(a.Bytes) == string(b.Bytes) }

	for i := range len(all) - len(part) + 1 {
		if slices.EqualFunc(all[i:i+len(part)], part, same) {
			return true
		}
	}

	return false
}

// trustProblems は、一時の module が env の provider を使い、一時の deployment-identity が信頼する管理のリポジトリが、管理アカウントの
// ものと同じであることを確かめます。取り込みは address だけを照らすので、違っていても、別のアカウントの土台か、別のリポジトリを信頼する role が残った
// まま進みます。一時の module と、それが読む local は、どの .tf に在ってもよい。
func trustProblems(t *tree, env string) ([]string, error) {
	var all strings.Builder

	for _, f := range t.files(func(f string) bool { return strings.HasSuffix(f, ".tf") && path.Dir(f) == path.Clean(adminIdentityDir) }) {
		src, err := t.read(f)
		if err != nil {
			return nil, err
		}

		all.WriteString(src + "\n")
	}

	r, err := readSource(all.String())
	if err != nil {
		return nil, err
	}

	main, err := t.read(adminIdentity)
	if err != nil {
		return nil, err
	}

	admin, err := readSource(main)
	if err != nil {
		return nil, err
	}

	// 管理アカウントの値は、段3 が写すときと同じく main.tf だけから取る。
	want, err := admin.repository(deploymentIdentity)
	if err != nil {
		return nil, err
	}

	var bad []string

	modules := temporaryModules(env)

	for _, b := range r.body.Blocks {
		if b.Type != "module" || len(b.Labels) != 1 {
			continue
		}

		at := slices.Index(modules, "module."+b.Labels[0])
		if at < 0 {
			continue
		}

		if squeezed(r.attr(b.Body, "providers")) != "{aws=aws."+env+"}" {
			bad = append(bad, fmt.Sprintf("%s の module.%s が、%s のアカウントの provider を使っていません", adminIdentityDir, b.Labels[0], env))
		}

		if at != 1 {
			continue
		}

		got, err := r.repository(b.Labels[0])
		if err != nil {
			return nil, err
		}

		if squeezed(got) != squeezed(want) {
			bad = append(bad, fmt.Sprintf("%s の module.%s の github が、管理アカウントのものと違います", adminIdentityDir, b.Labels[0]))
		}
	}

	return bad, nil
}

// attr は、body の項目 name の式の字面を返します。無ければ空。
func (r rootSource) attr(body *hclsyntax.Body, name string) string {
	if a := body.Attributes[name]; a != nil {
		return r.text(a.Expr)
	}

	return ""
}

// squeezed は、空白と改行をすべて除きます。
func squeezed(s string) string { return strings.Join(strings.Fields(s), "") }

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
