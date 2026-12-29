package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stageTree は、admin と members の env の root を置き、残りの env を pending_envs に名指す木を建てる。
func stageTree(t *testing.T, members ...string) string {
	t.Helper()
	files := map[string]string{"env/admin/main.tf": "", "env/admin/identity/main.tf": ""}
	for _, e := range members {
		files["env/"+e+"/main.tf"], files["env/"+e+"/identity/main.tf"] = "", ""
	}
	decl := map[string]any{"management_env": "admin", "usecases": map[string]string{"state-backend": "bootstrap", "deployment-identity": "bootstrap"}}
	if pending := slices.DeleteFunc([]string{"security", "log-archive", "dev", "stg", "prd"}, func(e string) bool { return slices.Contains(members, e) }); len(pending) > 0 {
		decl["pending_envs"] = pending
	}
	raw, err := json.Marshal(map[string]any{"root_decl": decl})
	require.NoError(t, err)
	files["conftest/hcl/root/decl.json"] = string(raw)

	return tree(t, files)
}

var allEnvs = []string{"admin", "security", "log-archive", "dev", "stg", "prd"}

func identityRootsOf(envs ...string) []string {
	var out []string
	for _, e := range envs {
		out = append(out, "env-"+e+"-identity")
	}

	return out
}

// planDecl は、mock の root を env_mock_roots に、reads と wildcard を2つの宣言の roots に持つ Policy の宣言を返す。
func planDecl(t *testing.T, mock map[string]string, reads, wildcard []string) []byte {
	t.Helper()
	roots := map[string]any{}
	for name, dir := range mock {
		roots[name] = map[string]any{"dir": dir, "namespaces": []string{"plan.env_x"}}
	}
	raw, err := json.Marshal(map[string]any{"policy_plan": map[string]any{
		"env_mock_roots":                      roots,
		"deployment_identity_plan_reads":      map[string]any{"roots": reads},
		"deployment_identity_wildcard_allows": map[string]any{"roots": wildcard},
	}})
	require.NoError(t, err)

	return raw
}

// mockRoots は、envs の identity root と、security・log-archive が在ればその workload root を返す。
func mockRoots(envs ...string) map[string]string {
	out := map[string]string{}
	for _, e := range envs {
		out["env-"+e+"-identity"] = "env/" + e + "/identity"
		if e == "security" || e == "log-archive" {
			out["env-"+e] = "env/" + e
		}
	}

	return out
}

func Test_readCheckedEnvRoots(t *testing.T) {
	t.Parallel()

	for name, members := range map[string][]string{
		"admin だけ":                       nil,
		"admin と log-archive":            {"log-archive"},
		"admin と log-archive と security": {"log-archive", "security"},
		"完成の木":                           {"security", "log-archive", "dev", "stg", "prd"},
	} {
		t.Run(name+"を置いた木で、全部の env を並べた宣言が通り、root の無い env を返す", func(t *testing.T) {
			t.Parallel()
			placed := append([]string{"admin"}, members...)
			roots, envs, err := readCheckedEnvRoots(stageTree(t, members...), planDecl(t, mockRoots(placed...), identityRootsOf(allEnvs...), identityRootsOf(allEnvs...)))
			require.NoError(t, err)
			assert.ElementsMatch(t, slices.Collect(maps.Keys(mockRoots(placed...))), slices.Collect(maps.Keys(roots)))
			assert.ElementsMatch(t, placed, envs.placed)
			assert.ElementsMatch(t, slices.DeleteFunc(slices.Clone(allEnvs), func(e string) bool { return slices.Contains(placed, e) }), envs.unplaced)
		})
	}

	complete := []string{"security", "log-archive", "dev", "stg", "prd"}
	without := func(m map[string]string, name string) map[string]string {
		delete(m, name)

		return m
	}
	with := func(m map[string]string, name, dir string) map[string]string {
		m[name] = dir

		return m
	}
	all, noPrd := identityRootsOf(allEnvs...), identityRootsOf("admin", "security", "log-archive", "dev", "stg")
	for name, c := range map[string]struct {
		members         []string
		mock            map[string]string
		reads, wildcard []string
		want            []string
	}{
		"木に在る identity root を、すべての宣言から揃って落とした": {complete, without(mockRoots(allEnvs...), "env-prd-identity"), noPrd, noPrd, []string{
			"env_mock_roots に無い env-prd-identity", "deployment_identity_plan_reads の roots に無い env-prd-identity", "deployment_identity_wildcard_allows の roots に無い env-prd-identity",
		}},
		"env_mock_roots だけから落とした":                           {complete, without(mockRoots(allEnvs...), "env-prd-identity"), all, all, []string{"env_mock_roots に無い env-prd-identity"}},
		"plan_reads だけから落とした":                               {complete, mockRoots(allEnvs...), noPrd, all, []string{"deployment_identity_plan_reads の roots に無い env-prd-identity"}},
		"wildcard_allows だけから落とした":                          {complete, mockRoots(allEnvs...), all, noPrd, []string{"deployment_identity_wildcard_allows の roots に無い env-prd-identity"}},
		"root の無い env の root を env_mock_roots が持つ":          {nil, mockRoots("admin", "dev"), all, all, []string{"env_mock_roots の env-dev-identity（env/dev/identity"}},
		"名前と dir が食い違う":                                     {complete, with(mockRoots(allEnvs...), "env-dev-identity", "env/stg/identity"), all, all, []string{"env_mock_roots の env-dev-identity（env/stg/identity"}},
		"workload root の名前と dir が食い違う":                      {complete, with(mockRoots(allEnvs...), "env-security", "env/log-archive"), all, all, []string{"env_mock_roots の env-security（env/log-archive"}},
		"root の無い env の workload root を env_mock_roots が持つ": {nil, with(mockRoots("admin"), "env-security", "env/security"), all, all, []string{"env_mock_roots の env-security（env/security"}},
		"知らない env の root を wildcard_allows が持つ":             {nil, mockRoots("admin"), all, append(identityRootsOf("qa"), all...), []string{"deployment_identity_wildcard_allows の roots の env-qa-identity"}},
		"知らない env の root を宣言が持つ":                            {nil, mockRoots("admin"), append(identityRootsOf("qa"), all...), all, []string{"deployment_identity_plan_reads の roots の env-qa-identity"}},
	} {
		t.Run(name+"なら、名指して errFailed", func(t *testing.T) {
			t.Parallel()
			_, _, err := readCheckedEnvRoots(stageTree(t, c.members...), planDecl(t, c.mock, c.reads, c.wildcard))
			require.ErrorIs(t, err, errFailed)
			for _, want := range c.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}

	t.Run("引き渡し中の env は、pending_envs に残っていても両方の root が在れば照らす", func(t *testing.T) {
		t.Parallel()
		root := stageTree(t, "dev")
		require.NoError(t, writeText(filepath.Join(root, "conftest", "hcl", "root", "decl.json"), `{"root_decl":{"management_env":"admin","usecases":{"state-backend":"bootstrap","deployment-identity":"bootstrap"},"pending_envs":["security","log-archive","dev","stg","prd"]}}`))
		require.NoError(t, writeText(filepath.Join(root, "env", "admin", "identity", "bootstrap_dev.tf"), "module \"state_backend_dev\" {}\n"))
		_, envs, err := readCheckedEnvRoots(root, planDecl(t, mockRoots("admin", "dev"), all, all))
		require.NoError(t, err)
		assert.Equal(t, envSet{placed: []string{"admin", "dev"}, unplaced: []string{"security", "log-archive", "stg", "prd"}, unprovisioned: []string{"dev"}}, envs)

		_, _, err = readCheckedEnvRoots(root, planDecl(t, mockRoots("admin"), all, all))
		require.ErrorIs(t, err, errFailed)
		assert.Contains(t, err.Error(), "env_mock_roots に無い env-dev-identity")
	})

	t.Run("env_mock_roots を読めなければ errRead", func(t *testing.T) {
		t.Parallel()
		_, _, err := readCheckedEnvRoots(stageTree(t), []byte(`{"policy_plan":{"env_mock_roots":[]}}`))
		require.ErrorIs(t, err, errRead)
	})

	t.Run("宣言 pending_envs を読めなければ errRead", func(t *testing.T) {
		t.Parallel()
		root := stageTree(t)
		require.NoError(t, os.Remove(filepath.Join(root, "conftest", "hcl", "root", "decl.json")))
		_, _, err := readCheckedEnvRoots(root, planDecl(t, mockRoots("admin"), all, all))
		require.ErrorIs(t, err, errRead)
	})

	t.Run("roots が文字列の配列でなければ errRead", func(t *testing.T) {
		t.Parallel()
		_, _, err := readCheckedEnvRoots(stageTree(t), []byte(`{"policy_plan":{"env_mock_roots":{"env-admin-identity":{"dir":"env/admin/identity","namespaces":["plan.env_x"]}},"deployment_identity_plan_reads":{"roots":"x"}}}`))
		require.ErrorIs(t, err, errRead)
	})

	t.Run("宣言が無ければ、木の root を欠くものとして errFailed", func(t *testing.T) {
		t.Parallel()
		_, _, err := readCheckedEnvRoots(stageTree(t), []byte(`{"policy_plan":{"env_mock_roots":{"env-admin-identity":{"dir":"env/admin/identity","namespaces":["plan.env_x"]}}}}`))
		require.ErrorIs(t, err, errFailed)
	})
}

func Test_checkEnvInputs(t *testing.T) {
	t.Parallel()

	roots := map[string]envMockRoot{"env-admin-identity": {}, "env-dev-identity": {}}

	t.Run("宣言の root とちょうど同じなら通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkEnvInputs(tree(t, map[string]string{"env-admin-identity.json": "", "env-dev-identity.json": "", "README.md": ""}), roots))
	})

	for name, files := range map[string]map[string]string{
		"欠ける": {"env-admin-identity.json": ""},
		"同じ数のまま別の root に入れ替わる": {"env-admin-identity.json": "", "env-prd-identity.json": ""},
		"同じ名前のディレクトリに入れ替わる":    {"env-admin-identity.json": "", "env-dev-identity.json/x": ""},
		"余る": {"env-admin-identity.json": "", "env-dev-identity.json": "", "env-prd-identity.json": ""},
	} {
		t.Run("入力が"+name+"なら errFailed", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkEnvInputs(tree(t, files), roots), errFailed)
		})
	}

	t.Run("0件なら errNoInput", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkEnvInputs(t.TempDir(), roots), errNoInput)
	})

	t.Run("置き場が無ければ errRead", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkEnvInputs(filepath.Join(t.TempDir(), "none"), roots), errRead)
	})
}

func Test_declaredRoots(t *testing.T) {
	t.Parallel()

	for _, key := range identityRootDecls() {
		t.Run(key+" の roots を返し、宣言が無ければ空", func(t *testing.T) {
			t.Parallel()
			got, err := declaredRoots([]byte(`{"policy_plan":{"`+key+`":{"roots":["a","b"]}}}`), key)
			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b"}, got)
			got, err = declaredRoots([]byte(`{"policy_plan":{}}`), key)
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run(key+" の roots が文字列の配列でなければ errRead", func(t *testing.T) {
			t.Parallel()
			_, err := declaredRoots([]byte(`{"policy_plan":{"`+key+`":{"roots":"x"}}}`), key)
			require.ErrorIs(t, err, errRead)
		})
	}

	t.Run("宣言が JSON でなければ errRead", func(t *testing.T) {
		t.Parallel()
		_, err := declaredRoots([]byte("{"), "deployment_identity_plan_reads")
		require.ErrorIs(t, err, errRead)
	})
}

func Test_writeEnvData(t *testing.T) {
	t.Parallel()

	t.Run("書けなければ落ちる", func(t *testing.T) {
		t.Parallel()
		dir := tree(t, map[string]string{"env.json/x": ""})
		require.Error(t, writeEnvData(dir, envSet{}))
	})

	t.Run("0件でも空の配列を書く", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, writeEnvData(dir, envSet{}))
		assert.JSONEq(t, `{"policy_env":{"unplaced_envs":[],"unprovisioned_envs":[]}}`, readText(t, filepath.Join(dir, "env.json")))
	})
}

func Test_readEnvSet(t *testing.T) {
	t.Parallel()

	t.Run("root の無い env を分け、admin を root の在る env の先頭に置く", func(t *testing.T) {
		t.Parallel()
		envs, err := readEnvSet(stageTree(t, "log-archive"))
		require.NoError(t, err)
		assert.Equal(t, envSet{placed: []string{"admin", "log-archive"}, unplaced: []string{"security", "dev", "stg", "prd"}, unprovisioned: []string{}}, envs)
	})

	t.Run("env の root が片方だけ在れば errRead", func(t *testing.T) {
		t.Parallel()
		root := stageTree(t)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "env", "dev"), 0o750))
		require.NoError(t, writeText(filepath.Join(root, "env", "dev", "main.tf"), ""))
		envs, err := readEnvSet(root)
		require.ErrorIs(t, err, errRead)
		assert.Empty(t, envs)
	})

	t.Run("removed が残る env は、pending_envs に無くても払い出しの始まっていない env", func(t *testing.T) {
		t.Parallel()
		root := stageTree(t, "security", "log-archive", "dev", "stg", "prd")
		require.NoError(t, writeText(filepath.Join(root, "env", "admin", "identity", "removed_prd.tf"), "removed {\n  from = module.state_backend_prd\n  lifecycle {\n    destroy = false\n  }\n}\n"))
		envs, err := readEnvSet(root)
		require.NoError(t, err)
		assert.Empty(t, envs.unplaced)
		assert.Equal(t, []string{"prd"}, envs.unprovisioned)
	})

	for name, c := range map[string]struct{ path, body string }{
		"管理アカウントの identity root を HCL として読めなければ": {"env/admin/identity/main.tf", "module {\n"},
		"宣言が管理アカウントの env を持たなければ":                {"conftest/hcl/root/decl.json", `{"root_decl":{"usecases":{"state-backend":"bootstrap"}}}`},
	} {
		t.Run(name+" errRead", func(t *testing.T) {
			t.Parallel()
			root := stageTree(t, "security", "log-archive", "dev", "stg", "prd")
			require.NoError(t, writeText(filepath.Join(root, filepath.FromSlash(c.path)), c.body))
			_, err := readEnvSet(root)
			require.ErrorIs(t, err, errRead)
		})
	}

	t.Run("宣言が無ければ errRead", func(t *testing.T) {
		t.Parallel()
		_, err := readEnvSet(t.TempDir())
		require.ErrorIs(t, err, errRead)
	})
}

func Test_identityRoot(t *testing.T) {
	t.Parallel()

	t.Run("env の名前から、宣言が使う identity root の名前を組む", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "env-log-archive-identity", identityRoot("log-archive"))
	})
}

func Test_identityRootDecls(t *testing.T) {
	t.Parallel()

	t.Run("identity root を並べる宣言の2つを返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"deployment_identity_plan_reads", "deployment_identity_wildcard_allows"}, identityRootDecls())
	})
}

func Test_mockRootDiffs(t *testing.T) {
	t.Parallel()

	identity := map[string]string{"env-admin-identity": "env/admin/identity"}
	workload := map[string]string{"env-admin": "env/admin"}

	for name, c := range map[string]struct {
		roots map[string]envMockRoot
		want  []string
	}{
		"identity root と workload root がそろえば空": {map[string]envMockRoot{"env-admin-identity": {Dir: "env/admin/identity"}, "env-admin": {Dir: "env/admin"}}, nil},
		"identity root を欠けば名指す":                {map[string]envMockRoot{"env-admin": {Dir: "env/admin"}}, []string{"env_mock_roots に無い env-admin-identity"}},
		"名前とディレクトリが別の root なら名指す": {map[string]envMockRoot{"env-admin-identity": {Dir: "env/admin"}}, []string{
			"env_mock_roots の env-admin-identity（env/admin は、root の在る env の root ではない）",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, mockRootDiffs(c.roots, identity, workload))
		})
	}
}

func Test_declaredRootDiffs(t *testing.T) {
	t.Parallel()

	identity := map[string]string{"env-admin-identity": "env/admin/identity"}

	for name, c := range map[string]struct{ declared, want []string }{
		"root の無い env の root は、持っていても持たなくても空": {[]string{"env-admin-identity", "env-dev-identity"}, nil},
		"root の在る env の root を欠けば名指す":         {[]string{"env-dev-identity"}, []string{"k の roots に無い env-admin-identity"}},
		"どの env の root でもなければ名指す":             {[]string{"env-admin-identity", "env-qa-identity"}, []string{"k の roots の env-qa-identity（identity root の在る env ではない）"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, declaredRootDiffs("k", c.declared, identity, []string{"dev"}))
		})
	}
}

func Test_checkEnvRoots(t *testing.T) {
	t.Parallel()

	placed := envSet{placed: []string{"admin"}, unplaced: []string{"dev"}}
	mock := map[string]envMockRoot{"env-admin-identity": {Dir: "env/admin/identity"}}

	t.Run("root の無い env の root を2つの宣言が持ったままでも通す", func(t *testing.T) {
		t.Parallel()
		both := identityRootsOf("admin", "dev")
		require.NoError(t, checkEnvRoots(planDecl(t, nil, both, both), mock, placed))
	})

	t.Run("食い違いが複数在れば、すべて名指して errFailed", func(t *testing.T) {
		t.Parallel()
		err := checkEnvRoots(planDecl(t, nil, nil, identityRootsOf("admin", "qa")), nil, placed)
		require.ErrorIs(t, err, errFailed)
		for _, want := range []string{
			"env_mock_roots に無い env-admin-identity",
			"deployment_identity_plan_reads の roots に無い env-admin-identity",
			"deployment_identity_wildcard_allows の roots の env-qa-identity",
		} {
			assert.Contains(t, err.Error(), want)
		}
	})

	t.Run("宣言を解釈できなければ errRead", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkEnvRoots([]byte("{"), mock, placed), errRead)
	})
}
