package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/bootstrapclose"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

// managementEnv は、いつも在る env です。ほかの env（pendingenvs.Members）は、立ち上げの途中の木では root が無いことがあります。
const managementEnv = "admin"

// envSet の placed は root の在る env、unplaced は pending_envs が名指し、root のどちらも無い env です。
// unprovisioned は、root が在って、サービス基盤のリポジトリへの払い出しが始まっていない env です。
type envSet struct {
	placed, unplaced, unprovisioned []string
}

// readEnvSet は、root の下の宣言 pending_envs と env の root の有無から envSet を求めます。読めないか、env の root が片方だけ
// 在れば errRead です。払い出しの始まりは管理アカウントの identity root から読み、読めなければこれも errRead です。
func readEnvSet(root string) (envSet, error) {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, root)
	if err != nil {
		return envSet{}, xerrors.Wrapf(errRead, "%v", err)
	}

	raw, err := os.ReadFile(filepath.Clean(filepath.Join(root, filepath.FromSlash(bootstrapclose.DeclFile))))
	if err != nil {
		return envSet{}, xerrors.Wrapf(errRead, "%v", err)
	}
	d, err := bootstrapclose.ParseDecl(raw)
	if err != nil {
		return envSet{}, xerrors.Wrapf(errRead, "%v", err)
	}
	unprovisioned, err := bootstrapclose.NotStarted(os.DirFS(root), d)
	if err != nil {
		return envSet{}, xerrors.Wrapf(errRead, "%v", err)
	}

	return envSet{
		placed:   append([]string{managementEnv}, envs.Placed(pendingenvs.Members())...),
		unplaced: envs.Unplaced, unprovisioned: unprovisioned,
	}, nil
}

func identityRoot(env string) string { return "env-" + env + "-identity" }

// identityRootDecls は、identity root を並べる Policy の宣言（policy_plan の鍵）です。
func identityRootDecls() []string {
	return []string{"deployment_identity_plan_reads", "deployment_identity_wildcard_allows"}
}

// checkEnvRoots は、root の在る env の identity root の集合を、宣言の env_mock_roots（roots）と、identityRootDecls の各宣言の
// roots のそれぞれと両方向に照らします。宣言どうしが揃って同じ root を落としても、木に在れば落ちます。env_mock_roots の identity root
// でない要素は、root の在る env の workload root（env-<env>、env/<env>）だけを受けます。identityRootDecls の宣言は、root の無い
// env の root を持ったままでよい。食い違いは、すべて名指して errFailed です。
func checkEnvRoots(decl []byte, roots map[string]envMockRoot, envs envSet) error {
	want, workload := map[string]string{}, map[string]string{}
	for _, e := range envs.placed {
		want[identityRoot(e)] = "env/" + e + "/identity"
		workload["env-"+e] = "env/" + e
	}
	bad := mockRootDiffs(roots, want, workload)
	for _, key := range identityRootDecls() {
		declared, err := declaredRoots(decl, key)
		if err != nil {
			return err
		}
		bad = append(bad, declaredRootDiffs(key, declared, want, envs.unplaced)...)
	}
	if len(bad) > 0 {
		return xerrors.Wrapf(errFailed, "env の root と Policy の宣言が食い違っています: %s", strings.Join(bad, "、"))
	}

	return nil
}

// mockRootDiffs は、env_mock_roots（roots）が、identity（identity root の名前からディレクトリへの対応）か workload（同じく workload root）の
// root でないものを持つことと、identity の root を欠くことを、名指して返します。
func mockRootDiffs(roots map[string]envMockRoot, identity, workload map[string]string) []string {
	var bad []string
	for _, name := range slices.Sorted(maps.Keys(roots)) {
		dir := roots[name].Dir
		if dir != identity[name] && dir != workload[name] {
			bad = append(bad, "env_mock_roots の "+name+"（"+dir+" は、root の在る env の root ではない）")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(identity)) {
		if _, ok := roots[name]; !ok {
			bad = append(bad, "env_mock_roots に無い "+name)
		}
	}

	return bad
}

// declaredRootDiffs は、宣言 key の roots（declared）が identity の root を欠くことと、identity にも root の無い env（unplaced）にも当たらない
// root を持つことを、名指して返します。
func declaredRootDiffs(key string, declared []string, identity map[string]string, unplaced []string) []string {
	var bad []string
	for _, name := range slices.Sorted(maps.Keys(identity)) {
		if !slices.Contains(declared, name) {
			bad = append(bad, key+" の roots に無い "+name)
		}
	}
	for _, name := range declared {
		pending := slices.ContainsFunc(unplaced, func(e string) bool { return identityRoot(e) == name })
		if !pending && identity[name] == "" {
			bad = append(bad, key+" の roots の "+name+"（identity root の在る env ではない）")
		}
	}

	return bad
}

func declaredRoots(decl []byte, key string) ([]string, error) {
	var d struct {
		PolicyPlan map[string]json.RawMessage `json:"policy_plan"`
	}
	if err := json.Unmarshal(decl, &d); err != nil {
		return nil, xerrors.Wrapf(errRead, "Policy の宣言を解釈できません: %v", err)
	}
	var v struct {
		Roots []string `json:"roots"`
	}
	if raw, ok := d.PolicyPlan[key]; ok {
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, xerrors.Wrapf(errRead, "宣言 policy_plan.%s を解釈できません: %v", key, err)
		}
	}

	return v.Roots, nil
}

// readCheckedEnvRoots は、宣言の env_mock_roots と envSet を、base の木と照らしたうえで返します。
func readCheckedEnvRoots(base string, decl []byte) (map[string]envMockRoot, envSet, error) {
	roots, err := readEnvMockRoots(decl)
	if err != nil {
		return nil, envSet{}, err
	}
	envs, err := readEnvSet(base)
	if err != nil {
		return nil, envSet{}, err
	}

	return roots, envs, checkEnvRoots(decl, roots, envs)
}

// checkEnvInputs は、入力の置き場 dir の .json の名前が、宣言の env の root とちょうど同じかを返します。食い違いは errFailed、0件は errNoInput です。
func checkEnvInputs(dir string, roots map[string]envMockRoot) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return xerrors.Wrapf(errRead, subjectCauseFormat, dir, err)
	}
	var got []string
	for _, e := range entries {
		// copyInputs はディレクトリを写さない。
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && !e.IsDir() {
			got = append(got, name)
		}
	}
	if len(got) == 0 {
		return xerrors.Wrapf(errNoInput, "%s に Policy の入力が0件です", dir)
	}
	slices.Sort(got)
	if want := slices.Sorted(maps.Keys(roots)); !slices.Equal(got, want) {
		return xerrors.Wrapf(errFailed, "env の root の入力 %v が、宣言 env_mock_roots の root %v と違います", got, want)
	}

	return nil
}

// writeEnvData は、root の無い env と払い出しの始まっていない env の名前を、Policy が data.policy_env の unplaced_envs と
// unprovisioned_envs として読む形で、配置 dir に書きます。
func writeEnvData(dir string, envs envSet) error {
	raw, err := json.Marshal(map[string]any{"policy_env": map[string]any{
		"unplaced_envs": append([]string{}, envs.unplaced...), "unprovisioned_envs": append([]string{}, envs.unprovisioned...),
	}})
	if err != nil {
		return xerrors.Wrapf(err, writingFormat, layoutEnvFile)
	}

	return writeText(filepath.Join(dir, layoutEnvFile), string(raw)+"\n")
}
