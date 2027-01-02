package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/bringup"
	"scripts/lib/pendingenvs"
)

func Test_deployBranches(t *testing.T) {
	t.Parallel()

	t.Run("env の順にブランチの名前を返す", func(t *testing.T) {
		t.Parallel()
		got, err := deployBranches(opened(t, completeFiles()), []string{"dev", "prd"})
		require.NoError(t, err)
		assert.Equal(t, []string{"develop", "production"}, got)
	})

	t.Run("宣言のファイルが無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := deployBranches(opened(t, map[string]string{"a": ""}), []string{"dev"})
		require.ErrorIs(t, err, errShape)
	})
}

func Test_branchNames(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"行が無い":           `{"deploy": []}`,
		"行が2つ在る":         `{"deploy": [{"branch": "a", "env": "dev"}, {"branch": "b", "env": "dev"}]}`,
		"ブランチが空":         `{"deploy": [{"branch": "", "env": "dev"}]}`,
		"残る env と同じブランチ": `{"deploy": [{"branch": "admin", "env": "admin"}, {"branch": "admin", "env": "dev"}]}`,
		"読めない":           `{`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := branchNames(body, []string{"dev"})
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_dropRoots(t *testing.T) {
	t.Parallel()

	t.Run("名指した env の root だけを消す", func(t *testing.T) {
		t.Parallel()
		tr := opened(t, completeFiles())
		require.NoError(t, dropRoots(tr, []string{"dev"}))
		assert.Equal(t, map[string]bool{"env/dev/main.tf": true, "env/dev/identity/main.tf": true}, tr.removed)
	})

	t.Run("root が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, dropRoots(opened(t, completeFiles()), []string{"qa"}), errShape)
	})
}

func Test_dropRulesets(t *testing.T) {
	t.Parallel()

	t.Run("ブランチの名前の ruleset を消し、無ければ errShape", func(t *testing.T) {
		t.Parallel()
		tr := opened(t, completeFiles())
		require.NoError(t, dropRulesets(tr, []string{"develop"}))
		assert.Equal(t, map[string]bool{rulesetDir + "develop.json": true}, tr.removed)
		require.ErrorIs(t, dropRulesets(tr, []string{"dev"}), errShape)
	})
}

func Test_editDeclarations(t *testing.T) {
	t.Parallel()

	t.Run("env を指す行だけを外し、env の名前を含む別の行は残す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, editDeclarations(tr, removing(pendingenvs.Members()...)))
		assert.Contains(t, tr.edits[environmentsFile], `"security-notify"`)
		assert.NotContains(t, tr.edits[environmentsFile], `"security-plan"`)
		assert.Contains(t, tr.edits[checksFile], `"go-test"`)
		assert.NotContains(t, tr.edits[checksFile], "terraform-plan-prd")
	})

	for name, row := range map[string]string{
		"在るはずの無い承認の environment の行":     `{ "name": "dev-ops-approve" }`,
		"その行に、大文字と小文字だけが違う鍵で別の名前を足したもの": `{ "name": "dev-ops-approve", "Name": "security-notify" }`,
	} {
		t.Run(name+"が在れば errShape", func(t *testing.T) {
			t.Parallel()

			files := completeFiles()
			files[environmentsFile] = strings.Replace(files[environmentsFile], "[\n", "[\n  "+row+",\n", 1)
			require.ErrorIs(t, editDeclarations(opened(t, files), removing(pendingenvs.Members()...)), errShape)
		})
	}

	t.Run("宣言の1つを読めなければ errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files[policyDeclFile] = "[]"
		require.ErrorIs(t, editDeclarations(opened(t, files), removing(pendingenvs.Members()...)), errShape)
	})
}

func Test_editEnvironments(t *testing.T) {
	t.Parallel()

	t.Run("merge を承認とする env に承認の environment の行が在れば、何行でも errShape", func(t *testing.T) {
		t.Parallel()

		const row = `  { "name": "dev-ops-approve" },` + "\n"

		src := completeFiles()[environmentsFile]
		_, err := editEnvironments(src, removing(pendingenvs.Members()...))
		require.NoError(t, err)

		for _, n := range []int{1, 2} {
			_, err := editEnvironments(strings.Replace(src, "[\n", "[\n"+strings.Repeat(row, n), 1), removing(pendingenvs.Members()...))
			require.ErrorIs(t, err, errShape)
			assert.ErrorContains(t, err, "dev-ops-approve")
		}
	})

	t.Run("メンバーの env が残れば、管理アカウントの env を名指さない", func(t *testing.T) {
		t.Parallel()
		got, err := editEnvironments(completeFiles()[environmentsFile], removing("security", "dev", "stg", "prd"))
		require.NoError(t, err)
		assert.NotContains(t, got, bringup.ReviewersKey)
		assert.Contains(t, got, `"log-archive-apply"`)
		assert.NotContains(t, got, `"dev-apply"`)
	})
}

func namedRows(t *testing.T, src string) []string {
	t.Helper()

	var rows []map[string]any
	require.NoError(t, json.Unmarshal([]byte(src), &rows))

	var out []string

	for _, r := range rows {
		if v, ok := r["bringing_up_reviewers"]; ok {
			assert.Equal(t, []any{"repository-owner"}, v)

			name, _ := r["name"].(string)
			out = append(out, name)
		}
	}

	return out
}

func Test_nameBringingUp(t *testing.T) {
	t.Parallel()

	want := []string{
		"admin-apply", "admin-apply-identity", "admin-unlock", "admin-unlock-identity", "admin-ops-plan", "admin-ops-apply", "admin-ops-verify",
	}

	t.Run("承認者を置く environment の全部に付き、plan と承認の environment には付かない", func(t *testing.T) {
		t.Parallel()
		got, err := nameBringingUp(completeFiles()[environmentsFile], managementEnv)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, namedRows(t, got))
	})

	t.Run("editEnvironments が、メンバーの行を外した宣言に付ける", func(t *testing.T) {
		t.Parallel()
		got, err := editEnvironments(completeFiles()[environmentsFile], removing(pendingenvs.Members()...))
		require.NoError(t, err)
		assert.ElementsMatch(t, want, namedRows(t, got))
	})

	t.Run("env の行が欠ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := nameBringingUp(`[{"name": "admin-apply"}]`, managementEnv)
		require.ErrorIs(t, err, errShape)
	})

	full := func(apply string) string {
		rows := []string{apply}
		for _, name := range want[1:] {
			rows = append(rows, `{"name": "`+name+`"}`)
		}

		return "[" + strings.Join(rows, ",\n") + "]"
	}

	t.Run("常設の承認者は、そのまま残す", func(t *testing.T) {
		t.Parallel()
		got, err := nameBringingUp(full(`{"name": "admin-apply", "reviewers": ["repository-owner"]}`), managementEnv)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, namedRows(t, got))
		assert.Equal(t, 1, strings.Count(got, `"reviewers": ["repository-owner"]`))
	})

	for name, c := range map[string]struct{ row, want string }{
		"同じ env の名指し": {`{"name": "admin-apply", "bringing_up_reviewers": ["repository-owner"]}`, "既に env admin を名指しています"},
		"別の env の名指し": {`{"name": "admin-apply"}, {"name": "dev-apply", "bringing_up_reviewers": ["repository-owner"]}`, "既に env dev を名指しています"},
		"読めない形の名指し":   {`{"name": "admin-apply", "bringing_up_reviewers": null}`, bringup.ErrDecl.Error()},
		"鍵の重なる行の名指し":  {`{"name": "admin-apply", "bringing_up_reviewers": [], "bringing_up_reviewers": ["repository-owner"]}`, bringup.ErrDecl.Error()},
	} {
		t.Run("ほかの行が揃っていても、"+name+"が既に在れば errShape", func(t *testing.T) {
			t.Parallel()
			_, err := nameBringingUp(full(c.row), managementEnv)
			require.ErrorIs(t, err, errShape)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func Test_nameRow(t *testing.T) {
	t.Parallel()

	t.Run("行の最後に鍵を足し、ほかの字面は変えない", func(t *testing.T) {
		t.Parallel()
		got, err := nameRow("[\n  { \"name\": \"a\", \"x\": [1] },\n  { \"name\": \"b\" }\n]\n", "a")
		require.NoError(t, err)
		assert.Equal(t, "[\n  { \"name\": \"a\", \"x\": [1], \"bringing_up_reviewers\": [\"repository-owner\"] },\n  { \"name\": \"b\" }\n]\n", got)
	})

	for name, src := range map[string]string{
		"0個":           `[{"name": "b"}]`,
		"2個":           `[{"name": "a"}, {"name": "a"}]`,
		"object でない":   `[1]`,
		"array でない":    `1`,
		"name が文字列でない": `[{"name": 1}]`,
	} {
		t.Run("行が"+name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := nameRow(src, "a")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_environmentNames(t *testing.T) {
	t.Parallel()

	t.Run("env ごとに全部の種類の名前を組み、merge を承認とする env の承認の environment だけを除く", func(t *testing.T) {
		t.Parallel()
		got := environmentNames([]string{"dev", "stg"})
		assert.Len(t, got, 2*len(environmentKinds)-1)
		assert.NotContains(t, got, "dev-ops-approve")
		assert.Contains(t, got, "stg-ops-approve")
		assert.Contains(t, got, "stg-ops-verify")
	})
}

func Test_dropByField(t *testing.T) {
	t.Parallel()

	t.Run("欄の値が一致する行だけを外し、欄の無い行は残す", func(t *testing.T) {
		t.Parallel()
		got, err := dropByField(`[{"n": "dev"}, {"n": "develop"}, {"m": "dev"}]`, "n", []string{"dev"})
		require.NoError(t, err)
		assert.JSONEq(t, `[{"n": "develop"}, {"m": "dev"}]`, got)
	})

	for name, src := range map[string]string{
		"当たる行の無い値が在る": `[{"n": "dev"}]`,
		"同じ値の行が2つ在る":  `[{"n": "dev"}, {"n": "stg"}, {"n": "stg"}]`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := dropByField(src, "n", []string{"dev", "stg"})
			require.ErrorIs(t, err, errShape)
			assert.ErrorContains(t, err, "stg の行が")
		})
	}

	t.Run("行が object でなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := dropByField(`[1]`, "n", nil)
		require.ErrorIs(t, err, errShape)
	})

	t.Run("欄の無い行を、空の値の行と取り違えない", func(t *testing.T) {
		t.Parallel()
		got, err := dropByField(`[{"n": ""}, {}]`, "n", []string{""})
		require.NoError(t, err)
		assert.JSONEq(t, `[{}]`, got)
	})
}

func Test_stringField(t *testing.T) {
	t.Parallel()

	t.Run("在る・無い・文字列でないを分ける", func(t *testing.T) {
		t.Parallel()

		got, ok, err := stringField(`{"a": "x"}`, "a")
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, "x", got)

		_, ok, err = stringField(`{"a": "x"}`, "b")
		require.NoError(t, err)
		assert.False(t, ok)

		_, _, err = stringField(`{"a": 1}`, "a")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_editBranches(t *testing.T) {
	t.Parallel()

	t.Run("管理アカウントの行だけを残し、昇格の起点にする", func(t *testing.T) {
		t.Parallel()
		got, err := editBranches(completeFiles()[branchesFile], removing(pendingenvs.Members()...))
		require.NoError(t, err)
		assert.JSONEq(t, `{"deploy": [{"branch": "admin", "env": "admin", "release_base": true}], "revert": "revert/"}`, got)
	})

	t.Run("admin が基点なら prd の有無で移さない", func(t *testing.T) {
		t.Parallel()
		src := strings.Replace(completeFiles()[branchesFile], `, "release_base": true`, "", 1)
		src = strings.Replace(src, `"env": "admin"`, `"env": "admin", "release_base": true`, 1)
		got, err := editBranches(src, removing("security", "log-archive", "dev", "stg"))
		require.NoError(t, err)
		assert.JSONEq(t, `{"deploy": [{"branch": "admin", "env": "admin", "release_base": true}, {"branch": "production", "env": "prd"}], "revert": "revert/"}`, got)
	})
	t.Run("prd が残れば、起点を移さない", func(t *testing.T) {
		t.Parallel()
		got, err := editBranches(completeFiles()[branchesFile], removing("security", "log-archive", "dev", "stg"))
		require.NoError(t, err)
		assert.JSONEq(t, `{"deploy": [{"branch": "admin", "env": "admin"}, {"branch": "production", "env": "prd", "release_base": true}], "revert": "revert/"}`, got)
	})

	t.Run("prd を外し、ほかの env が残れば、管理アカウントだけを起点にする", func(t *testing.T) {
		t.Parallel()
		got, err := editBranches(completeFiles()[branchesFile], removing("security", "dev", "stg", "prd"))
		require.NoError(t, err)
		assert.JSONEq(t, `{"deploy": [{"branch": "admin", "env": "admin", "release_base": true}, {"branch": "log-archive", "env": "log-archive"}], "revert": "revert/"}`, got)
	})

	for name, src := range map[string]string{
		"知らない env の行が残る": `{"deploy": [{"env": "admin"}, {"env": "qa"}]}`,
		"残る行が管理アカウントでない": `{"deploy": [{"env": "qa"}]}`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := editBranches(src, removing(pendingenvs.Members()...))
			require.ErrorIs(t, err, errShape)
		})
	}

	for name, c := range map[string]struct{ from, to, want string }{
		"残す prd に起点が無い":   {`, "release_base": true`, "", "起点（release_base）"},
		"管理アカウントにも起点が在る":  {`"env": "admin"`, `"env": "admin", "release_base": true`, "起点（release_base）"},
		"残す指定に無い env が残る": {`"deploy": [`, `"deploy": [{ "branch": "qa", "env": "qa" },`, "残る行の env"},
		"残す env の行が欠ける":   {`"env": "admin"`, `"env": "x"`, "残る行の env"},
	} {
		t.Run(name+"なら、外す行がそろっていても errShape", func(t *testing.T) {
			t.Parallel()

			src := completeFiles()[branchesFile]
			require.Equal(t, 1, strings.Count(src, c.from))
			_, err := editBranches(strings.Replace(src, c.from, c.to, 1), removing("security", "log-archive", "dev", "stg"))
			require.ErrorIs(t, err, errShape)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func Test_editMockRoots(t *testing.T) {
	t.Parallel()

	t.Run("dir で選び、workload root の行も外す", func(t *testing.T) {
		t.Parallel()
		got, err := editMockRoots(`{"policy_plan": {"env_mock_roots": {"a": {"dir": "env/admin/identity"}, "b": {"dir": "env/dev"}, "c": {"dir": "env/dev/identity"}}}}`, []string{"dev"})
		require.NoError(t, err)
		assert.JSONEq(t, `{"policy_plan": {"env_mock_roots": {"a": {"dir": "env/admin/identity"}}}}`, got)
	})

	t.Run("identity root の行が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := editMockRoots(`{"policy_plan": {"env_mock_roots": {"a": {"dir": "env/admin/identity"}, "b": {"dir": "env/dev"}}}}`, []string{"dev"})
		require.ErrorIs(t, err, errShape)
	})
}

func Test_editRootDecl(t *testing.T) {
	t.Parallel()

	t.Run("pending_envs を足し、account-baseline の except だけに管理アカウントを入れる", func(t *testing.T) {
		t.Parallel()
		got, err := editRootDecl(completeFiles()[pendingenvs.DeclFile], scope{gone: []string{"dev", "stg"}, kept: []string{"log-archive"}})
		require.NoError(t, err)
		assert.JSONEq(t, `{"root_decl": {
			"required_callers": {"account-baseline": {"except": ["admin"]}, "finops": {"except": []}},
			"management_env": "admin", "pending_envs": ["dev", "stg"]}}`, got)
	})

	t.Run("管理アカウントが account-baseline を呼ぶ木なら、except を変えない", func(t *testing.T) {
		t.Parallel()
		got, err := editRootDecl(completeFiles()[pendingenvs.DeclFile], scope{gone: []string{"dev"}, kept: []string{"log-archive", "security"}})
		require.NoError(t, err)
		assert.JSONEq(t, `{"root_decl": {
			"required_callers": {"account-baseline": {"except": []}, "finops": {"except": []}},
			"management_env": "admin", "pending_envs": ["dev"]}}`, got)
	})

	t.Run("except が既に在れば errShape", func(t *testing.T) {
		t.Parallel()
		_, err := editRootDecl(strings.Replace(completeFiles()[pendingenvs.DeclFile], `"except": []`, `"except": ["dev"]`, 1), scope{gone: []string{"dev"}})
		require.ErrorIs(t, err, errShape)
	})

	for name, src := range map[string]string{
		"root_decl が空":  `{"root_decl": {}}`,
		"except が一覧でない": `{"root_decl": {"a": 1, "required_callers": {"account-baseline": {"except": false}}}}`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := editRootDecl(src, scope{gone: []string{"dev"}})
			require.ErrorIs(t, err, errShape)
		})
	}
}
