package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

// managementEnv は、いつも在る env です。ほかの env（pendingenvs.Members）は、立ち上げの途中の木では root が無いことがあります。
const managementEnv = "admin"

// envSet は、木から求めた env の組です。placed は root の在る env、unplaced は立ち上げの途中で root のまだ無い env です。
type envSet struct {
	placed, unplaced []string
}

// readEnvSet は、root の下の宣言 pending_envs と env の root の有無から envSet を求めます。読めないか、env の root が片方だけ
// 在れば errRead です。
func readEnvSet(root string) (envSet, error) {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, root)
	if err != nil {
		return envSet{}, xerrors.Wrapf(errRead, "%v", err)
	}

	return envSet{placed: append([]string{managementEnv}, envs.Placed(pendingenvs.Members())...), unplaced: envs.Unplaced}, nil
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
	var bad []string
	for _, name := range slices.Sorted(maps.Keys(roots)) {
		dir := roots[name].Dir
		if dir != want[name] && dir != workload[name] {
			bad = append(bad, "env_mock_roots の "+name+"（"+dir+" は、root の在る env の root ではない）")
		}
	}
	names := slices.Sorted(maps.Keys(want))
	for _, name := range names {
		if _, ok := roots[name]; !ok {
			bad = append(bad, "env_mock_roots に無い "+name)
		}
	}
	for _, key := range identityRootDecls() {
		declared, err := declaredRoots(decl, key)
		if err != nil {
			return err
		}
		for _, name := range names {
			if !slices.Contains(declared, name) {
				bad = append(bad, key+" の roots に無い "+name)
			}
		}
		for _, name := range declared {
			unplaced := slices.ContainsFunc(envs.unplaced, func(e string) bool { return identityRoot(e) == name })
			if !unplaced && want[name] == "" {
				bad = append(bad, key+" の roots の "+name+"（identity root の在る env ではない）")
			}
		}
	}
	if len(bad) > 0 {
		return xerrors.Wrapf(errFailed, "env の root と Policy の宣言が食い違っています: %s", strings.Join(bad, "、"))
	}

	return nil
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

// readCheckedEnvRoots は、宣言 decl の env_mock_roots を readEnvMockRoots で読み、base の下の env の root と checkEnvRoots で
// 照らして、envSet とともに返します。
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
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok {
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

// writeEnvData は、root の無い env の名前を、Policy が data.policy_env.unplaced_envs として読む形で、配置 dir に書きます。
func writeEnvData(dir string, unplaced []string) error {
	raw, err := json.Marshal(map[string]any{"policy_env": map[string]any{"unplaced_envs": append([]string{}, unplaced...)}})
	if err != nil {
		return xerrors.Wrapf(err, writingFormat, layoutEnvFile)
	}

	return writeText(filepath.Join(dir, layoutEnvFile), string(raw)+"\n")
}
