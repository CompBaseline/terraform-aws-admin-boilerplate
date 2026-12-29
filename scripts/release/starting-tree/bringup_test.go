package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const bringUp = "bring-up-values"

// startingRepo は、開始の木を作って index に載せたリポジトリと、その木の ID を返す。
func startingRepo(t *testing.T) (string, string) {
	t.Helper()

	root := repo(t, completeFiles())
	require.NoError(t, run([]string{"apply"}, root, runGit(root), &bytes.Buffer{}))

	return root, stagedTree(t, root)
}

func stagedTree(t *testing.T, root string) string {
	t.Helper()

	_, err := runGit(root)("add", "-A")
	require.NoError(t, err)

	id, err := runGit(root)("write-tree")
	require.NoError(t, err)

	return id
}

// unstaged は、index と違うファイルごとの、足した行と消した行の数を返す。
func unstaged(t *testing.T, root string) string {
	t.Helper()

	out, err := runGit(root)("diff", "--numstat")
	require.NoError(t, err)

	return out
}

func readFile(t *testing.T, root, name string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // テストの木
	require.NoError(t, err)

	return string(raw)
}

func rewrite(t *testing.T, root, name, before, after string) {
	t.Helper()

	src := readFile(t, root, name)
	require.Equal(t, 1, strings.Count(src, before), name)
	require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(strings.Replace(src, before, after, 1)), 0o600)) //nolint:gosec // テストの木
}

func Test_runBringUp(t *testing.T) {
	t.Parallel()

	t.Run("開始の木の3つの値だけを替え、restore で元の木に戻る", func(t *testing.T) {
		t.Parallel()

		root, before := startingRepo(t)

		var out bytes.Buffer
		require.NoError(t, run([]string{bringUp}, root, runGit(root), &out))

		assert.Equal(t, "1\t1\t"+policyDeclFile+"\n2\t2\t"+adminIdentity+"\n", unstaged(t, root))

		identity := readFile(t, root, adminIdentity)
		assert.Contains(t, identity, `bootstrap_executor_user_name = "bootstrap-executor"`)
		assert.Contains(t, identity, "identity_center_enabled = false")
		assert.Contains(t, readFile(t, root, policyDeclFile), `"bootstrap_executor_user_name": "bootstrap-executor"`)
		assert.Contains(t, out.String(), restore)

		_, err := runGit(root)("restore", "--worktree", "--", ".")
		require.NoError(t, err)
		assert.Equal(t, before, stagedTree(t, root))
	})

	t.Run("完成の木では errState で、何も書かない", func(t *testing.T) {
		t.Parallel()

		root := repo(t, completeFiles())
		require.ErrorIs(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}), errState)
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("index に載せていない変更が在れば errDirty で、2回続けて入れられない", func(t *testing.T) {
		t.Parallel()

		root, _ := startingRepo(t)
		require.NoError(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}))

		first := changedFiles(t, root)
		require.ErrorIs(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}), errDirty)
		assert.Equal(t, first, changedFiles(t, root))
	})

	for name, c := range map[string]struct{ file, before, after string }{
		"Identity Center が既に無効":    {adminIdentity, "identity_center_enabled = true", "identity_center_enabled = false"},
		"Identity Center の値が無い":    {adminIdentity, "identity_center_enabled = true", ""},
		"root の実行者が null でない":      {adminIdentity, "user_name = null", `user_name = "x"`},
		"Policy の宣言が null でない":     {policyDeclFile, `user_name": null`, `user_name": "x"`},
		"Policy の宣言が無い":            {policyDeclFile, `"bootstrap_executor_user_name": null,`, ""},
		"Policy の宣言を JSON として読めない": {policyDeclFile, `"policy_plan": {`, `"policy_plan": [`},
	} {
		t.Run(name+"なら errShape で、どのファイルにも書かない", func(t *testing.T) {
			t.Parallel()

			root, _ := startingRepo(t)
			rewrite(t, root, c.file, c.before, c.after)
			stagedTree(t, root)

			require.ErrorIs(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}), errShape)
			assert.Empty(t, unstaged(t, root))
		})
	}

	t.Run("余分な引数は使い方の誤り", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, run([]string{bringUp, "x"}, t.TempDir(), nil, &bytes.Buffer{}), errUsage)
	})
}
