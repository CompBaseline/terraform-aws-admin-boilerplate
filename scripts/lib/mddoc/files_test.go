package mddoc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/gitenv"
	"scripts/lib/testenv"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
}

// treeWith は、ファイル rel を1つ持つ木を作り、root を返します。
func treeWith(t *testing.T, rel string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, rel, "x\n")

	return root
}

// gitInit は root を git のリポジトリにし、tracked を追跡させます。
func gitInit(t *testing.T, root string, tracked ...string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, append([]string{"add"}, tracked...)} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = root
		cmd.Env = cleanEnv()
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
}

// cleanEnv は、GIT_ で始まる変数を外した env を返します。
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}

	return env
}

// Test_TrackedFiles は、t.Setenv を使うケースを持つので並行にしない。
func Test_TrackedFiles(t *testing.T) {
	t.Run("git のリポジトリでなければ、git の終了のエラーを包んで返す", func(t *testing.T) {
		t.Parallel()
		_, err := TrackedFiles(t.TempDir())
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		assert.Contains(t, err.Error(), "git ls-files")
	})

	t.Run("外側のgit環境", func(t *testing.T) {
		t.Run("外側の GIT_DIR と GIT_INDEX_FILE があっても、root の追跡ファイルを返す", func(t *testing.T) {
			root := treeWith(t, "a.md")
			gitInit(t, root, "a.md")
			outer := treeWith(t, "outer.md")
			gitInit(t, outer, "outer.md")
			t.Setenv("GIT_DIR", filepath.Join(outer, ".git"))
			t.Setenv("GIT_INDEX_FILE", filepath.Join(outer, ".git", "index"))
			got, err := TrackedFiles(root)
			require.NoError(t, err)
			assert.Equal(t, []string{"a.md"}, got)
		})

		t.Run("外す変数の一覧を git から得られなければ、継いだ env へ戻らず gitenv.ErrNames", func(t *testing.T) {
			root := treeWith(t, "a.md")
			gitInit(t, root, "a.md")
			t.Setenv("PATH", t.TempDir())
			_, err := TrackedFiles(root)
			require.ErrorIs(t, err, gitenv.ErrNames)
		})
	})
}

func Test_ReadRegular(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, "a/b.md", "x")
	got, err := ReadRegular(root, "a/b.md")
	require.NoError(t, err)
	assert.Equal(t, "x", string(got))

	require.NoError(t, os.Symlink(filepath.Join(root, "a", "b.md"), filepath.Join(root, "link.md")))
	outside := filepath.Join(t.TempDir(), "o.md")
	require.NoError(t, os.WriteFile(outside, []byte("o"), 0o600))
	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(root, "out")))
	for name, rel := range map[string]string{
		"無い":                "none.md",
		"ディレクトリ":            "a",
		"symlink":           "link.md",
		"木の外へ出る symlink の下": "out/o.md",
		"木の外を指す ..":         "../x.md",
	} {
		_, err := ReadRegular(root, rel)
		require.ErrorIs(t, err, ErrRead, name)
	}

	write(t, root, "locked.md", "x")
	locked := filepath.Join(root, "locked.md")
	testenv.RequireNonRoot(t, "読めないファイルを root は読めてしまう")
	require.NoError(t, os.Chmod(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o600) })
	_, err = ReadRegular(root, "locked.md")
	require.ErrorIs(t, err, ErrRead, "在るが読めない")
}

func Test_StatRegular(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, "a/b.md", "x")
	require.NoError(t, StatRegular(root, "a/b.md"))

	locked := filepath.Join(root, "locked.md")
	// 中身を読まないので、root でも root でなくても nil になる。RequireNonRoot で打ち切らない。
	require.NoError(t, os.WriteFile(locked, []byte("x"), 0o000))
	require.NoError(t, StatRegular(root, "locked.md"), "中身を読まないので、読めなくても在れば nil")

	require.NoError(t, os.Symlink(filepath.Join(root, "a", "b.md"), filepath.Join(root, "link.md")))
	outside := filepath.Join(t.TempDir(), "o.md")
	require.NoError(t, os.WriteFile(outside, []byte("o"), 0o600))
	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(root, "out")))
	for name, rel := range map[string]string{
		"無い":                "none.md",
		"ディレクトリ":            "a",
		"symlink":           "link.md",
		"木の外へ出る symlink の下": "out/o.md",
		"木の外を指す ..":         "../x.md",
	} {
		require.ErrorIs(t, StatRegular(root, rel), ErrRead, name)
	}
	require.ErrorIs(t, StatRegular(filepath.Join(root, "none"), "a.md"), ErrRead, "root を開けない")
}

func Test_FrontMatterEnd(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		in   string
		want int
	}{
		"--- で閉じる":    {in: "---\na: b\n---\n# x", want: 3},
		"... で閉じる":    {in: "---\na: b\n...\n", want: 3},
		"閉じなければ無いとする": {in: "---\na: b\n", want: 0},
		"空の文書":        {in: "", want: 0},
		"頭が --- でない":  {in: "# x\n---\n", want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, FrontMatterEnd(strings.Split(tc.in, "\n")))
		})
	}
}
