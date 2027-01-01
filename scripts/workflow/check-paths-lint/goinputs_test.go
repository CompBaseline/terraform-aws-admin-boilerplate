package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_goNames(t *testing.T) {
	t.Parallel()

	t.Run("字面が追跡しているファイルかディレクトリなら、テストと import を除いて場所とともに返す", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{
			"scripts/a/m.go":      "package a\n\nimport _ \"docs/x\"\n\nconst f, d, e, n = \"cfg/a.json\", \"./cfg/\", \"cfg\" + \"/b.json\", \"none\"\n",
			"scripts/a/m_test.go": "package a\n\nconst g = \"cfg/b.json\"\n",
		})
		got, err := goNames(repo, []string{"scripts/a"}, []string{"cfg/a.json", "cfg/b.json", "docs/x/y"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"cfg/a.json": "scripts/a/m.go", "cfg/": "scripts/a/m.go"}, got)
	})

	t.Run("先頭の ./ と末尾の / だけの違いは、同じディレクトリとする", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"scripts/a/m.go": "package a\n\nconst d = \"./cfg/\"\n"})
		got, err := goNames(repo, []string{"scripts/a"}, []string{"cfg/a.json"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"cfg/": "scripts/a/m.go"}, got)
	})

	t.Run("package を読めないか、Go として読めなければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"scripts/a/m.go": "package\n"})
		for _, p := range []string{"scripts/none", "scripts/a"} {
			_, err := goNames(repo, []string{p}, nil)
			require.ErrorIs(t, err, errUnreadable, p)
		}
	})
}

func Test_sourceFiles(t *testing.T) {
	t.Parallel()

	t.Run("テストと、Go でないファイルと、下のディレクトリを除く", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"scripts/a/m.go": "", "scripts/a/m_test.go": "", "scripts/a/x.md": "", "scripts/a/b.go/n.go": ""})
		got, err := sourceFiles(repo, []string{"scripts/a"})
		require.NoError(t, err)
		assert.Equal(t, []string{"scripts/a/m.go"}, got)
	})

	t.Run("ディレクトリが無ければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		_, err := sourceFiles(t.TempDir(), []string{"scripts/none"})
		require.ErrorIs(t, err, errUnreadable)
	})
}

func Test_stringLiterals(t *testing.T) {
	t.Parallel()

	t.Run("引用符と逆引用符の字面を、重ねずに字の順で返す", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"m.go": "package a\n\nimport \"fmt\"\n\nvar _ = []any{\"b\", `a`, \"b\", 'c', 1, fmt.Sprint()}\n"})
		got, err := stringLiterals(filepath.Join(repo, "m.go"))
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b"}, got)
	})

	t.Run("Go として読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := stringLiterals(filepath.Join(t.TempDir(), "none.go"))
		require.Error(t, err)
	})
}
