package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

	for name, body := range map[string]string{
		"行が無い":           `{"deploy": []}`,
		"行が2つ在る":         `{"deploy": [{"branch": "a", "env": "dev"}, {"branch": "b", "env": "dev"}]}`,
		"ブランチが空":         `{"deploy": [{"branch": "", "env": "dev"}]}`,
		"残る env と同じブランチ": `{"deploy": [{"branch": "admin", "env": "admin"}, {"branch": "admin", "env": "dev"}]}`,
		"読めない":           `{`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := deployBranches(opened(t, map[string]string{branchesFile: body}), []string{"dev"})
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("宣言のファイルが無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := deployBranches(opened(t, map[string]string{"a": ""}), []string{"dev"})
		require.ErrorIs(t, err, errShape)
	})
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
		require.NoError(t, editDeclarations(tr, pendingenvs.Members()))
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
			require.ErrorIs(t, editDeclarations(opened(t, files), pendingenvs.Members()), errShape)
		})
	}

	t.Run("宣言の1つを読めなければ errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files[policyDeclFile] = "[]"
		require.ErrorIs(t, editDeclarations(opened(t, files), pendingenvs.Members()), errShape)
	})
}

func Test_editEnvironments(t *testing.T) {
	t.Parallel()

	t.Run("merge を承認とする env に承認の environment の行が在れば、何行でも errShape", func(t *testing.T) {
		t.Parallel()

		const row = `  { "name": "dev-ops-approve" },` + "\n"

		src := completeFiles()[environmentsFile]
		_, err := editEnvironments(src, pendingenvs.Members())
		require.NoError(t, err)

		for _, n := range []int{1, 2} {
			_, err := editEnvironments(strings.Replace(src, "[\n", "[\n"+strings.Repeat(row, n), 1), pendingenvs.Members())
			require.ErrorIs(t, err, errShape)
			assert.ErrorContains(t, err, "dev-ops-approve")
		}
	})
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
		got, err := editBranches(completeFiles()[branchesFile], pendingenvs.Members())
		require.NoError(t, err)
		assert.JSONEq(t, `{"deploy": [{"branch": "admin", "env": "admin", "release_base": true}], "revert": "revert/"}`, got)
	})

	for name, src := range map[string]string{
		"知らない env の行が残る":     `{"deploy": [{"env": "admin"}, {"env": "qa"}]}`,
		"残る行が管理アカウントでない":     `{"deploy": [{"env": "qa"}]}`,
		"管理アカウントが既に起点になっている": `{"deploy": [{"env": "admin", "release_base": true}]}`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := editBranches(src, pendingenvs.Members())
			require.ErrorIs(t, err, errShape)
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
		got, err := editRootDecl(completeFiles()[pendingenvs.DeclFile], []string{"dev", "stg"})
		require.NoError(t, err)
		assert.JSONEq(t, `{"root_decl": {
			"required_callers": {"account-baseline": {"except": ["admin"]}, "finops": {"except": []}},
			"management_env": "admin", "pending_envs": ["dev", "stg"]}}`, got)
	})

	t.Run("except が既に在れば errShape", func(t *testing.T) {
		t.Parallel()
		_, err := editRootDecl(strings.Replace(completeFiles()[pendingenvs.DeclFile], `"except": []`, `"except": ["dev"]`, 1), []string{"dev"})
		require.ErrorIs(t, err, errShape)
	})

	for name, src := range map[string]string{
		"root_decl が空":  `{"root_decl": {}}`,
		"except が一覧でない": `{"root_decl": {"a": 1, "required_callers": {"account-baseline": {"except": false}}}}`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := editRootDecl(src, []string{"dev"})
			require.ErrorIs(t, err, errShape)
		})
	}
}
