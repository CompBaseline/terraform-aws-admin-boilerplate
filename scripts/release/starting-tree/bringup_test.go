package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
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

		contents := func() []string {
			return []string{readFile(t, root, adminIdentity), readFile(t, root, policyDeclFile)}
		}

		first := contents()
		require.ErrorIs(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}), errDirty)
		assert.Equal(t, first, contents())
	})

	t.Run("段を決められなければ、何も書かずにその誤りを返す", func(t *testing.T) {
		t.Parallel()

		root, _ := startingRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, pendingenvs.DeclFile), []byte("{"), 0o600)) //nolint:gosec // テストの木
		stagedTree(t, root)

		require.ErrorIs(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}), pendingenvs.ErrDecl)
		assert.Empty(t, unstaged(t, root))
	})

	t.Run("メンバーの env のファイルが残っていれば errState で、何も書かない", func(t *testing.T) {
		t.Parallel()

		root, _ := startingRepo(t)
		left := filepath.Join(root, "env/dev/README.md")
		require.NoError(t, os.MkdirAll(filepath.Dir(left), 0o750))
		require.NoError(t, os.WriteFile(left, []byte("x"), 0o600))
		stagedTree(t, root)

		require.ErrorIs(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}), errState)
		assert.Empty(t, unstaged(t, root))
	})

	t.Run("Policy の宣言のファイルが無ければ errShape で、root にも書かない", func(t *testing.T) {
		t.Parallel()

		root, _ := startingRepo(t)
		require.NoError(t, os.Remove(filepath.Join(root, policyDeclFile)))
		stagedTree(t, root)

		require.ErrorIs(t, run([]string{bringUp}, root, runGit(root), &bytes.Buffer{}), errShape)
		assert.Empty(t, unstaged(t, root))
	})

	t.Run("追跡するファイルの一覧が0件なら errShape、取れなければその誤りで、何も書かない", func(t *testing.T) {
		t.Parallel()

		root, _ := startingRepo(t)
		git := runGit(root)
		broken := xerrors.New("git が落ちた")

		for want, listed := range map[error]func() (string, error){
			errShape: func() (string, error) { return "", nil },
			broken:   func() (string, error) { return "", broken },
		} {
			fake := func(args ...string) (string, error) {
				if len(args) == 2 && args[0] == lsFiles {
					return listed()
				}

				return git(args...)
			}

			require.ErrorIs(t, run([]string{bringUp}, root, fake, &bytes.Buffer{}), want)
			assert.Empty(t, unstaged(t, root))
		}
	})

	t.Run("書き込めなければ、errWrite と戻し方を返し、どちらのファイルも変えない", func(t *testing.T) {
		t.Parallel()

		root, _ := startingRepo(t)
		dir := filepath.Join(root, filepath.Dir(policyDeclFile))
		require.NoError(t, os.Chmod(dir, 0o500))       //nolint:gosec // 書けないディレクトリを作る
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // 片付けられるように戻す

		err := run([]string{bringUp}, root, runGit(root), &bytes.Buffer{})
		require.ErrorIs(t, err, errWrite)
		require.ErrorContains(t, err, restore)
		assert.Empty(t, unstaged(t, root))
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

func Test_bringUpLocals(t *testing.T) {
	t.Parallel()

	const src = "locals {\n  identity_center_enabled = true # 残す\n  bootstrap_executor_user_name = null\n}\n"

	t.Run("2つの値だけを替える", func(t *testing.T) {
		t.Parallel()

		got, err := bringUpLocals(src)
		require.NoError(t, err)
		assert.Equal(t, "locals {\n  identity_center_enabled = false # 残す\n  bootstrap_executor_user_name = \"bootstrap-executor\"\n}\n", got)
	})

	t.Run("2つ目の値を替えられなければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := bringUpLocals("locals {\n  identity_center_enabled = true\n}\n")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_declareExecutor(t *testing.T) {
	t.Parallel()

	t.Run("policy_plan の直下の値だけを替える", func(t *testing.T) {
		t.Parallel()

		got, err := declareExecutor(`{"x": {"bootstrap_executor_user_name": null}, "policy_plan": {"a": 1, "bootstrap_executor_user_name": null}}`)
		require.NoError(t, err)
		assert.Equal(t, `{"x": {"bootstrap_executor_user_name": null}, "policy_plan": {"a": 1, "bootstrap_executor_user_name": "bootstrap-executor"}}`, got)
	})

	for name, src := range map[string]string{
		"鍵が2つ":        `{"policy_plan": {"bootstrap_executor_user_name": null, "bootstrap_executor_user_name": null}}`,
		"鍵が無い":        `{"policy_plan": {"a": null}}`,
		"値が null でない": `{"policy_plan": {"bootstrap_executor_user_name": "x"}}`,
		"後ろに余分な値":     `{"policy_plan": {"bootstrap_executor_user_name": null}} {}`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := declareExecutor(src)
			require.ErrorIs(t, err, errShape)
		})
	}
}
