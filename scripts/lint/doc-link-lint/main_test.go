package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/mddoc"
	"scripts/lib/xerrors"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

func fixed(files ...string) lister {
	return func(string) ([]string, error) { return files, nil }
}

// linkTree は files を書いた木を作り、root を返します。
func linkTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root, _ := linkRepo(t, files)

	return root
}

// goodFiles は問題の無い木: リポジトリの中を指すリンクが2本（b/README.md のアンカーと a/c.md）、a/notes.md のリンクが1本。
func goodFiles() map[string]string {
	return map[string]string{
		"CLAUDE.md":   "@AGENTS.md\n",
		"a/SKILL.md":  "---\nname: x\n---\n# T\n\n[b](../b/README.md#usage) [r]\n\n[r]: c.md\n",
		"a/notes.md":  "> 注記\n\n# 題\n\n[b](../b/README.md#usage)\n",
		"a/c.md":      "# C\n",
		"b/README.md": "# B\n\n## Usage\n",
		"todo/x.md":   "# x\n",
		"other.txt":   "x\n",
	}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("問題が無ければ、文書とリンクの数を出して 0", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		var out bytes.Buffer
		err := run([]string{"-root", linkTree(t, files)}, &out, fixed(keys(files)...))
		require.NoError(t, err)
		assert.Equal(t, 0, exitCode(err))
		assert.Equal(t, "✅ doc-link-lint: 文書 6 件の、リポジトリの中を指すリンク 3 本が解決します\n", out.String())
	})

	for name, tc := range map[string]struct {
		edit func(map[string]string)
		want string
	}{
		"ほかのファイルの無いアンカーへのリンク": {
			edit: func(f map[string]string) { f["todo/x.md"] = "# x\n\n[a](../b/README.md#nope)\n" },
			want: "todo/x.md:3: リンク \"../b/README.md#nope\" のアンカー \"#nope\" が、\"b/README.md\" の見出しにも明示のアンカーにもありません",
		},
		"同じ文書の無いアンカーへのリンク": {
			edit: func(f map[string]string) { f["todo/x.md"] = "# x\n\n[a](#nope)\n" },
			want: "todo/x.md:3: リンク \"#nope\" のアンカー \"#nope\" が、\"todo/x.md\" の見出しにも明示のアンカーにもありません",
		},
		"パスの無いリンク": {
			edit: func(f map[string]string) { f["todo/x.md"] = "# x\n\n[a](gone.md#x)\n" },
			want: "todo/x.md:3: リンク \"gone.md#x\" の指し先 \"todo/gone.md\" が、追跡されたファイルにもディレクトリにもありません",
		},
		"リポジトリの外へ出るリンク": {
			edit: func(f map[string]string) { f["todo/x.md"] = "# x\n\n[a](../../x.md)\n" },
			want: "todo/x.md:3: リンク \"../../x.md\" の指し先がリポジトリの外へ出ます",
		},
		"%xx を戻せない指し先": {
			edit: func(f map[string]string) { f["todo/x.md"] = "# x\n\n[a](%zz.md)\n" },
			want: "todo/x.md:3: リンク \"%zz.md\" の指し先の %xx を戻せません",
		},
		"%xx を戻せないアンカー": {
			edit: func(f map[string]string) { f["todo/x.md"] = "# x\n\n[a](../b/README.md#%zz)\n" },
			want: "todo/x.md:3: リンク \"../b/README.md#%zz\" のアンカーの %xx を戻せません",
		},
		"参照の定義の定まらない文書": {
			edit: func(f map[string]string) { f["todo/x.md"] = "[x][<!-- a]\n[y][<!-- a]\n~~~\n-->\n[<!-- a]: a.md\n" },
			want: "todo/x.md: 参照の定義が定まらないので、リンクを照らせません",
		},
		// doc-pair:begin
		"訳だけにある壊れたリンク": {
			edit: func(f map[string]string) { f["a/c.ja.md"] = "# 丙\n\n[b](../b/README.md#none)\n" },
			want: "a/c.ja.md:3: リンク \"../b/README.md#none\" のアンカー \"#none\" が、\"b/README.md\" の見出しにも明示のアンカーにもありません",
		},
		// doc-pair:end
		"日本語のアンカーの壊れたリンク": {
			edit: func(f map[string]string) { f["a/notes.md"] = "# 題\n\n[b](../b/README.md#使い方)\n" },
			want: "a/notes.md:3: リンク \"../b/README.md#使い方\" のアンカー \"#使い方\" が、\"b/README.md\" の見出しにも明示のアンカーにもありません",
		},
	} {
		t.Run(name+"は errFindings（終了コード 1）", func(t *testing.T) {
			t.Parallel()
			files := goodFiles()
			tc.edit(files)
			err := run([]string{"-root", linkTree(t, files)}, io.Discard, fixed(keys(files)...))
			require.ErrorIs(t, err, errFindings)
			assert.Equal(t, 1, exitCode(err))
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	t.Run("解決するリンクの形は、問題にしない", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		files["todo/x.md"] = "# x\n\n## Dup\n\n## Dup\n\n<a id=\"pin\"></a>\n\n" +
			"[a](#dup-1) [b](#pin) [c](../b/README.md#USAGE) [d](../b) [e](/todo/x.md#x) [f](https://e.example/#z) " +
			"[g](../other.txt#L1) [h](%2E%2E/b/README.md) [i](//e.example/a) [j](../b/README.md?plain=1#usage)\n\n" +
			"`[k](gone.md)` <!-- [l](gone.md) -->\n\n```md\n[m](gone.md)\n```\n"
		var out bytes.Buffer
		err := run([]string{"-root", linkTree(t, files)}, &out, fixed(keys(files)...))
		require.NoError(t, err)
		assert.Contains(t, out.String(), "リポジトリの中を指すリンク 11 本が解決します")
	})

	t.Run("作業ツリーに在っても追跡されていない指し先は、解決しない", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		files["todo/x.md"] = "# x\n\n[a](../tmp/out.md)\n"
		root := linkTree(t, files)
		write(t, root, "tmp/out.md", "# 生成物\n")
		err := run([]string{"-root", root}, &bytes.Buffer{}, fixed(keys(files)...))
		require.ErrorIs(t, err, errFindings)
		assert.Contains(t, err.Error(), "todo/x.md:3: リンク \"../tmp/out.md\" の指し先 \"tmp/out.md\" が、追跡されたファイルにもディレクトリにもありません")
	})

	t.Run("リンクの抽出の件数が素朴な数えと食い違えば、ほかの問題と一緒に errLinkCount（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		files["todo/x.md"] = "# x\n\n[長い\n文字](gone.md)\n"
		files["d/README.md"] = "# d\n\n[x](gone.md)\n"
		err := run([]string{"-root", linkTree(t, files)}, &bytes.Buffer{}, fixed(keys(files)...))
		require.ErrorIs(t, err, errLinkCount)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "todo/x.md: 抽出したリンクの数 0 が、素朴な数え（`](` と参照の定義の形の行と href・src）1 と食い違います")
		assert.Contains(t, err.Error(), "ほかに見つけた問題 1 件:\n  d/README.md:3: リンク \"gone.md\"")
	})

	t.Run("パスを持つ使用が無く、同じ文書のアンカーと参照の定義だけなら errNoLinks（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		files := map[string]string{"CLAUDE.md": "@AGENTS.md\n", "todo/x.md": "# x\n\n[a](#x)\n\n[r]: x.md\n"}
		err := run([]string{"-root", linkTree(t, files)}, &bytes.Buffer{}, fixed(keys(files)...))
		require.ErrorIs(t, err, errNoLinks)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "照らしたリンク 2 本")
	})

	t.Run("パスを持つ使用が1本あれば、errNoLinks にしない", func(t *testing.T) {
		t.Parallel()
		files := map[string]string{"CLAUDE.md": "@AGENTS.md\n", "todo/x.md": "# x\n\n[a](#x) [b](x.md)\n\n[r]: x.md\n"}
		var out bytes.Buffer
		require.NoError(t, run([]string{"-root", linkTree(t, files)}, &out, fixed(keys(files)...)))
		assert.Contains(t, out.String(), "リポジトリの中を指すリンク 3 本が解決します")
	})

	t.Run("免除の文書のリンクも照らす", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		files["CLAUDE.md"] = "@AGENTS.md\n\n[参照](gone.md)\n"
		err := run([]string{"-root", linkTree(t, files)}, &bytes.Buffer{}, fixed(keys(files)...))
		require.ErrorIs(t, err, errFindings)
		assert.Contains(t, err.Error(), `CLAUDE.md:3: リンク "gone.md" の指し先 "gone.md" が`)
	})

	t.Run("リポジトリの中を指すリンクが0件なら errNoLinks（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		files := map[string]string{"CLAUDE.md": "@AGENTS.md\n", "todo/x.md": "# x\n\n<https://e.example/a>\n"}
		err := run([]string{"-root", linkTree(t, files)}, &bytes.Buffer{}, fixed(keys(files)...))
		require.ErrorIs(t, err, errNoLinks)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("文書が0件なら errNoDocs（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		err := run([]string{"-root", t.TempDir()}, io.Discard, fixed("other.txt"))
		require.ErrorIs(t, err, errNoDocs)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("追跡されているのに作業ツリーに無い文書は、読めないものとして 2", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := linkTree(t, files)
		require.NoError(t, os.Remove(filepath.Join(root, "todo", "x.md")))
		err := run([]string{"-root", root}, io.Discard, fixed(keys(files)...))
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "todo/x.md")
	})

	t.Run("追跡されている文書が symlink なら、読めないものとして 2", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := linkTree(t, files)
		require.NoError(t, os.Remove(filepath.Join(root, "todo", "x.md")))
		require.NoError(t, os.Symlink("../CLAUDE.md", filepath.Join(root, "todo", "x.md")))
		err := run([]string{"-root", root}, io.Discard, fixed(keys(files)...))
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "todo/x.md")
	})

	t.Run("追跡の列挙が失敗すればそのエラー", func(t *testing.T) {
		t.Parallel()
		boom := xerrors.New("git の失敗")
		err := run(nil, io.Discard, func(string) ([]string, error) { return nil, boom })
		require.ErrorIs(t, err, boom)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("知らない引数は errUsage", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, run([]string{"-x"}, io.Discard, fixed()), errUsage)
		require.ErrorIs(t, run([]string{"extra"}, io.Discard, fixed()), errUsage)
	})
}

func Test_markdown(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"a.md", "z.md"}, markdown([]string{"z.md", "a.md", "b.txt", "x.MD"}))
	assert.Equal(t, []string{"a.ja.md", "a.md"}, markdown([]string{"a.md", "a.ja.md"})) // doc-pair:line
}

func Test_exitCode(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, exitCode(nil))
	assert.Equal(t, 1, exitCode(xerrors.Wrapf(errFindings, "x")))
	assert.Equal(t, 2, exitCode(errNoLinks))
}

func Test_withFindings(t *testing.T) {
	t.Parallel()

	t.Run("問題が無ければ空", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, withFindings(nil))
	})
	t.Run("問題を件数と一緒に並べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "\nほかに見つけた問題 2 件:\n  a\n  b", withFindings([]string{"a", "b"}))
	})
}
