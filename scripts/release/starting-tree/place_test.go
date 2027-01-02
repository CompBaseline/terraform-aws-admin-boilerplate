package main

import (
	_ "embed"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

//go:embed testdata/place-complete.txt
var placeComplete string

func branchesWithout(t *testing.T, gone ...string) string {
	t.Helper()

	got, err := editBranches(placeComplete, removing(gone...))
	require.NoError(t, err)

	return got
}

func Test_placeRows(t *testing.T) {
	t.Parallel()

	t.Run("行を差し込む", func(t *testing.T) {
		t.Parallel()

		got, err := placeRows(`[{"n": "a"}, {"n": "c"}]`, `[{"n": "a"}, {"n": "b"}, {"n": "c"}]`, "n", []string{"b"})
		require.NoError(t, err)
		assert.Equal(t, `[{"n": "a"}, {"n": "b"}, {"n": "c"}]`, got)
	})

	t.Run("差し込めなければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeRows(`[{"n": "a"}]`, `[{"n": "a"}]`, "n", []string{"b"})
		require.ErrorIs(t, err, errShape)
	})
}

func Test_undone(t *testing.T) {
	t.Parallel()

	const after = `[{"n": "a"}, {"n": "b"}]`

	t.Run("外して元に戻れば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, undone(`[{"n": "a"}]`, after, "n", []string{"b"}))
	})

	for name, before := range map[string]string{"ほかの行が変わっている": `[{"n": "a", "x": 1}]`, "空白だけが変わっている": `[ {"n": "a"}]`} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, undone(before, after, "n", []string{"b"}), errShape)
		})
	}

	t.Run("外す行が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, undone(after, after, "n", []string{"c"}), errShape)
	})
}

func Test_placeBranch(t *testing.T) {
	t.Parallel()

	t.Run("本番でない env は、印を付けて戻し、起点を動かさない", func(t *testing.T) {
		t.Parallel()

		got, err := placeBranch(branchesWithout(t, pendingenvs.Members()...), placeComplete, "log-archive")
		require.NoError(t, err)
		assert.JSONEq(t, `{"deploy": [
			{"branch": "admin", "env": "admin", "from": ["release/"], "release_base": true},
			{"branch": "log-archive", "env": "log-archive", "from": ["release/"], "bringing_up": true}
		], "revert": "revert/"}`, got)
	})

	t.Run("admin が基点なら本番を戻しても移さない", func(t *testing.T) {
		t.Parallel()

		complete := strings.Replace(placeComplete, `, "release_base": true`, "", 1)
		complete = strings.Replace(complete, `"env": "admin", "from": ["release/"]`, `"env": "admin", "from": ["release/"], "release_base": true`, 1)
		got, err := placeBranch(branchesWithout(t, "prd"), complete, "prd")
		require.NoError(t, err)
		want := strings.Replace(complete, `"after": ["develop", "staging"]`, `"after": ["develop", "staging"], "bringing_up": true`, 1)
		assert.JSONEq(t, want, got)
	})

	t.Run("本番の env は、起点を管理アカウントから移す", func(t *testing.T) {
		t.Parallel()

		got, err := placeBranch(branchesWithout(t, "security", "prd"), placeComplete, "prd")
		require.NoError(t, err)

		want := branchesWithout(t, "security")
		assert.Equal(t, strings.Replace(want, `"after": ["develop", "staging"]`, `"after": ["develop", "staging"], "bringing_up": true`, 1), got)
	})

	t.Run("先行の env が在っても、完成の木と名前が違えば errShape", func(t *testing.T) {
		t.Parallel()

		src := strings.Replace(branchesWithout(t, "prd"), `"branch": "staging"`, `"branch": "stage"`, 1)
		_, err := placeBranch(src, placeComplete, "prd")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("管理アカウントが起点でない木に本番を足せば errShape", func(t *testing.T) {
		t.Parallel()

		src := strings.Replace(branchesWithout(t, "prd"), `, "release_base": true`, "", 1)
		_, err := placeBranch(src, placeComplete, "prd")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("既に在る env は errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeBranch(placeComplete, placeComplete, "dev")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("完成の木の行に、想定に無い起点が在れば errShape", func(t *testing.T) {
		t.Parallel()

		complete := strings.Replace(placeComplete, `"env": "dev"`, `"env": "dev", "release_base": true`, 1)
		_, err := placeBranch(branchesWithout(t, "dev"), complete, "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_baseKeys(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		row, env string
		ok       bool
	}{
		"本番に両方が在る":      {`{"release_base": true, "after": []}`, "prd", true},
		"本番に先行が無い":      {`{"release_base": true}`, "prd", false},
		"本番に先行だけが在る":    {`{"after": []}`, "prd", true},
		"ほかの env に無い":   {`{"env": "dev"}`, "dev", true},
		"ほかの env に起点":   {`{"release_base": true}`, "dev", false},
		"ほかの env に先行":   {`{"after": []}`, "dev", false},
		"行が object でない": {`1`, "dev", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := baseKeys(c.row, c.env)
			if c.ok {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_dropBase(t *testing.T) {
	t.Parallel()

	t.Run("起点の印だけを外す", func(t *testing.T) {
		t.Parallel()

		got, err := dropBase(`{ "env": "admin", "release_base": true }`)
		require.NoError(t, err)
		assert.Equal(t, `{ "env": "admin" }`, got)
	})

	for name, row := range map[string]string{"印が無い": `{ "env": "admin" }`, "印が2つ在る": `{ "release_base": true, "release_base": true }`, "読めない": `{`} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := dropBase(row)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_checkAfter(t *testing.T) {
	t.Parallel()

	t.Run("並びが違っても、同じ組なら通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkAfter(strings.Replace(placeComplete, `["develop", "staging"]`, `["staging", "develop"]`, 1)))
	})

	for name, src := range map[string]string{
		"先行が片方だけ":        strings.Replace(placeComplete, `["develop", "staging"]`, `["develop"]`, 1),
		"先行の env の行が無い":  strings.Replace(placeComplete, `"env": "stg"`, `"env": "x"`, 1),
		"どちらの env の行も無い": `{"deploy": [{"env": "prd", "branch": "production"}]}`,
		"読めない":           `{`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkAfter(src), errShape)
		})
	}
}

func Test_placeEnvironments(t *testing.T) {
	t.Parallel()

	complete := completeFiles()[environmentsFile]

	// dev は merge を承認とするので、承認の environment を持たない。
	for _, env := range []string{"log-archive", "dev", "prd"} {
		t.Run(env+" の行を戻し、その env だけを名指す", func(t *testing.T) {
			t.Parallel()

			src, err := dropByField(complete, "name", environmentNames([]string{env}))
			require.NoError(t, err)

			got, err := placeEnvironments(src, complete, env)
			require.NoError(t, err)

			named := namedRows(t, got)
			assert.Contains(t, named, env+"-apply")
			assert.NotContains(t, named, env+"-plan")

			for _, name := range named {
				assert.True(t, strings.HasPrefix(name, env+"-"), name)
			}

			assert.Equal(t, complete, strings.ReplaceAll(got, `, "bringing_up_reviewers": ["repository-owner"]`, ""))
		})
	}

	t.Run("ほかの env を名指している木は errShape", func(t *testing.T) {
		t.Parallel()

		src, err := editEnvironments(complete, removing(pendingenvs.Members()...))
		require.NoError(t, err)

		_, err = placeEnvironments(src, complete, "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_editRow(t *testing.T) {
	t.Parallel()

	same := func(string) (string, error) { return `{"n": "z"}`, nil }

	t.Run("名指した行だけを書き換える", func(t *testing.T) {
		t.Parallel()

		got, err := editRow(`{"r": [{"n": "a"}, {"n": "b"}]}`, "n", "a", same, "r")
		require.NoError(t, err)
		assert.Equal(t, `{"r": [{"n": "z"}, {"n": "b"}]}`, got)
	})

	for name, src := range map[string]string{"行が無い": `[{"n": "b"}]`, "行が2つ在る": `[{"n": "a"}, {"n": "a"}]`, "読めない": `[`} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := editRow(src, "n", "a", same)
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("書き換えの誤りを返す", func(t *testing.T) {
		t.Parallel()

		_, err := editRow(`[{"n": "a"}]`, "n", "a", func(string) (string, error) { return "", errShape })
		require.ErrorIs(t, err, errShape)
	})
}
