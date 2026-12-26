package main

import (
	"bytes"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/mddoc"
	"scripts/lib/xerrors"
)

var langDomains = []domain{
	{name: "sample", paths: []string{"sample.txt"}},
	{name: nsLanguage, class: classLanguage, paths: []string{".agents/doc-pair", ".agents/pair-skill"}, words: []string{translationSuffix}},
	{name: "tool", class: classRemover, paths: []string{"scripts/release/sample-remove", ".github/workflows/tool.yaml"}},
}

const (
	fixtureA = "---\nname: a\n---\n\n# Doc A\n\nSee [b](b.md#second-part) and [here](#own-part).\n\n## Own part\n\n" +
		"<!-- doc-pair:replace-begin -->\nThe canonical and X.ja.md.\n<!-- doc-pair:replace-with -->\n<!-- = One document. -->\n<!-- doc-pair:replace-end -->\n"
	fixtureAJa = "> `a.md`（正本・英語）の日本語の訳です。\n\n# 文書 A\n\n[b](b.md#second-part) と [ここ](#自分の節) を見る。\n\n## 自分の節\n\n" +
		"<!-- doc-pair:replace-begin -->\n正本と X.ja.md。\n<!-- doc-pair:replace-with -->\n<!-- = 1つの文書。 -->\n<!-- doc-pair:replace-end -->\n"
	fixtureB   = "# Doc B\n\n<!-- sample:begin -->\n## Sample part\n\n<!-- sample:end -->\n## Second part\n\n<!-- doc-language:begin -->\nChoose.\n\n<!-- doc-language:end -->\nend\n"
	fixtureBJa = "> `b.md`（正本・英語）の日本語の訳です。\n\n# 文書 B\n\n<!-- sample:begin -->\n## サンプルの節\n\n<!-- sample:end -->\n## 2つ目の節\n\n<!-- doc-language:begin -->\n選ぶ。\n\n<!-- doc-language:end -->\n終わり\n"

	fixtureRepoLint = "steps:\n  # doc-pair:begin\n  - run: make doc-pair-lint\n  # doc-pair:end\n  - run: |\n" +
		"      md-lint ${{ steps.md-lint.outcome }} x\n      doc-pair-lint ${{ steps.doc-pair-lint.outcome }} x\n"
)

func langFiles() map[string]string {
	return map[string]string{
		pinFile:                       fixtureLock,
		languageFile:                  "pending\n",
		doclangFile:                   "package doclang\n\nconst Current = English\n",
		".agents/pair-skill":          "p\n",
		exemptFile:                    "[[exempt]]\npath = \"CLAUDE.md\"\n",
		repoLintFile:                  fixtureRepoLint,
		".github/workflows/tool.yaml": "a\n# doc-language:begin\nLANG_CHOICE: both\n# doc-language:end\n",
		"scripts/release/sample-remove/x_test.go": "// doc-pair:bogus は道具のテストの例なので解釈しない\n",
		"CLAUDE.md":    "@AGENTS.md\n",
		"sample.txt":   "s\n",
		"docs/a.md":    fixtureA,
		"docs/a.ja.md": fixtureAJa,
		"docs/b.md":    fixtureB,
		"docs/b.ja.md": fixtureBJa,
	}
}

// langTree は、langFiles に edit を当てた木を作ります。中身が空のファイルは置かない。
func langTree(t *testing.T, edit map[string]string) string {
	t.Helper()
	files := langFiles()
	maps.Copy(files, edit)
	maps.DeleteFunc(files, func(_, c string) bool { return c == "" })
	root := t.TempDir()
	writeTree(t, root, files)
	return root
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files, err := listTree(root)(root)
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(root, f))
		require.NoError(t, err)
		out[f] = string(b)
	}
	return out
}

func applyLang(root string, args ...string) error {
	return run(append([]string{"apply"}, args...), root, langDomains, listTree(root), &bytes.Buffer{})
}

func Test_run_language(t *testing.T) {
	t.Parallel()

	t.Run("en は訳を消し、正本の対の記述を戻す行に替える", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		require.NoError(t, applyLang(root, "--class=language", "--lang=en"))
		got := readTree(t, root)
		assert.NotContains(t, got, "docs/a.ja.md")
		assert.NotContains(t, got, "docs/b.ja.md")
		assert.NotContains(t, got, exemptFile)
		assert.Contains(t, got["docs/a.md"], "\nOne document.\n")
		assert.NotContains(t, got["docs/a.md"], translationSuffix)
		assert.NotContains(t, got["docs/b.md"], "Choose.")
		assert.Contains(t, got["docs/b.md"], "<!-- sample:begin -->", "ほかの区分の印は残す")
		assert.Equal(t, "en\n", got[languageFile])
		assert.Contains(t, got[doclangFile], "const Current = English\n")
		assert.Equal(t, "steps:\n  - run: |\n      md-lint ${{ steps.md-lint.outcome }} x\n", got[repoLintFile])
		assert.Equal(t, "a\n", got[".github/workflows/tool.yaml"], "残る取り除く道具の workflow の印も外す")
	})

	t.Run("ja は訳を正本の名前へ移し、front matter を残して、別の文書へのアンカーを付け替える", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		require.NoError(t, applyLang(root, "--class=language", "--lang=ja"))
		got := readTree(t, root)
		assert.NotContains(t, got, "docs/a.ja.md")
		assert.Equal(t, "---\nname: a\n---\n\n# 文書 A\n\n[b](b.md#2つ目の節) と [ここ](#自分の節) を見る。\n\n## 自分の節\n\n1つの文書。\n", got["docs/a.md"])
		assert.True(t, strings.HasPrefix(got["docs/b.md"], "# 文書 B\n"), got["docs/b.md"])
		assert.Contains(t, got["docs/b.md"], "<!-- sample:begin -->", "ほかの区分の印は残す")
		assert.Equal(t, "ja\n", got[languageFile])
		assert.Contains(t, got[doclangFile], "const Current = Japanese\n")
	})

	t.Run("both は文書の中身を残し、印と選ぶ操作の記述だけを外す", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		require.NoError(t, applyLang(root, "--class=language", "--lang=both"))
		got := readTree(t, root)
		assert.Contains(t, got["docs/a.md"], "The canonical and X.ja.md.\n")
		assert.NotContains(t, got["docs/a.md"], "One document.")
		assert.NotContains(t, got["docs/a.md"], "doc-pair:")
		assert.True(t, strings.HasSuffix(got["docs/b.ja.md"], "\n## 2つ目の節\n\n終わり\n"), got["docs/b.ja.md"])
		assert.Contains(t, got, exemptFile)
		assert.Contains(t, got[repoLintFile], "doc-pair-lint ${{")
		assert.Contains(t, got["docs/b.md"], "<!-- sample:begin -->", "ほかの区分の印は残す")
		assert.Equal(t, "both\n", got[languageFile])
	})

	t.Run("--dry-run は何も書かない", func(t *testing.T) {
		t.Parallel()
		for _, c := range choices {
			root := langTree(t, nil)
			before := readTree(t, root)
			require.NoError(t, applyLang(root, "--class=language", "--lang="+string(c), "--dry-run"))
			assert.Equal(t, before, readTree(t, root), c)
		}
	})

	t.Run("取り除く順によらず、同じ木になる", func(t *testing.T) {
		t.Parallel()
		for _, c := range choices {
			lang := "--lang=" + string(c)
			first, last, all := langTree(t, nil), langTree(t, nil), langTree(t, nil)
			require.NoError(t, applyLang(first, "--class=language", lang))
			require.NoError(t, applyLang(first, "--class=sample"))
			require.NoError(t, applyLang(last, "--class=sample"))
			require.NoError(t, applyLang(last, "--class=language", lang))
			require.NoError(t, applyLang(all, lang))
			want := readTree(t, all)
			assert.NotContains(t, want, languageFile, "最後の区分と一緒に道具も消える")
			assert.Equal(t, want, readTree(t, first), c)
			assert.Equal(t, want, readTree(t, last), c)
		}
	})

	t.Run("選び終えた後に同じ言語を渡せば、何も書かずに成功する", func(t *testing.T) {
		t.Parallel()
		for _, c := range choices {
			root := langTree(t, nil)
			require.NoError(t, applyLang(root, "--class=language", "--lang="+string(c)))
			before := readTree(t, root)
			require.NoError(t, applyLang(root, "--class=language", "--lang="+string(c)))
			assert.Equal(t, before, readTree(t, root), c)
		}
	})

	t.Run("en では、消す訳の印が壊れていても成功する", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, map[string]string{"docs/a.ja.md": fixtureAJa + "<!-- doc-pair:end -->\n<!-- doc-pair:bogus -->\n"})
		require.NoError(t, applyLang(root, "--class=language", "--lang=en"))
	})

	t.Run("行をまたぐインラインコードの中の <!-- を、印にもコメントの始まりにもしない", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, map[string]string{
			"docs/b.md":    fixtureB + "\nUse `a\n<!-- b` here.\n\n<!-- doc-pair:begin -->\nX.ja.md\n<!-- doc-pair:end -->\n",
			"docs/b.ja.md": fixtureBJa + "\n`a\n<!-- b` を使う。\n\n<!-- doc-pair:begin -->\nX.ja.md\n<!-- doc-pair:end -->\n",
		})
		require.NoError(t, applyLang(root, "--class=language", "--lang=en"))
		got := readTree(t, root)["docs/b.md"]
		assert.Contains(t, got, "Use `a\n<!-- b` here.\n")
		assert.NotContains(t, got, translationSuffix, "後ろの本物の印は外す")
	})
}

func Test_run_languageRejects(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		edit map[string]string
		lang choice
		want error
	}{
		{"言語を渡さない", nil, "", errLanguageChoice},
		{"知らない言語", nil, "fr", errLanguageChoice},
		{"印が崩れている", map[string]string{"docs/a.md": fixtureA + "<!-- doc-pair:end -->\n"}, choiceEn, errBadMarker},
		{"別の名前空間の区間が交差する", map[string]string{"docs/b.md": "# Doc B\n\n<!-- doc-pair:begin -->\n<!-- sample:begin -->\n<!-- doc-pair:end -->\n<!-- sample:end -->\n<!-- doc-language:line -->\n"}, choiceEn, errBadMarker},
		{"見出しの数が正本と訳で違う", map[string]string{"docs/b.ja.md": fixtureBJa + "\n## 余り\n"}, choiceJa, errPair},
		{"リンクの指し先が正本と訳で違う", map[string]string{"docs/b.ja.md": fixtureBJa + "\n[a](a.md)\n"}, choiceJa, errPair},
		{"訳に注記が無い", map[string]string{"docs/b.ja.md": strings.SplitN(fixtureBJa, "\n\n", 2)[1]}, choiceJa, errPair},
		{"訳の注記が別の文書を名指す", map[string]string{"docs/b.ja.md": strings.Replace(fixtureBJa, "b.md", "a.md", 1)}, choiceJa, errPair},
		{"訳に注記しか無い", map[string]string{"docs/b.ja.md": "> `b.md` の訳です。\n"}, choiceJa, errPair},
		{"訳の無い文書が残る", map[string]string{"docs/c.md": "# C\n"}, choiceJa, errPair},
		{"正本の無い訳", map[string]string{"docs/c.ja.md": "> `c.md` の訳です。\n\n# C\n"}, choiceEn, errPair},
		{"訳が1つも無い", map[string]string{"docs/a.ja.md": "", "docs/b.ja.md": ""}, choiceEn, errPair},
		{"正本の言語の行が無い", map[string]string{doclangFile: "package doclang\n"}, choiceJa, errLanguageState},
		{"正本の言語の行が2つある", map[string]string{doclangFile: "const Current = English\nconst Current = English\n"}, choiceJa, errLanguageState},
		{"検査の結果の行が無い", map[string]string{repoLintFile: "# doc-pair:line\n"}, choiceEn, errOneLine},
		{"宣言が知らない値", map[string]string{languageFile: "fr\n"}, choiceEn, errLanguageState},
		{"宣言は選び終えているのに印が残る", map[string]string{languageFile: "en\n"}, choiceEn, errLanguageState},
		{"宣言は両方を残すなのに印が残る", map[string]string{languageFile: "both\n"}, choiceEn, errLanguageState},
		{"消す文書を指すリンクが残る", map[string]string{"docs/b.md": fixtureB + "\n[a](a.ja.md)\n"}, choiceEn, errLinks},
		{"別の文書に無いアンカーを指す", map[string]string{"docs/b.md": fixtureB + "\n[a](a.md#none)\n"}, choiceEn, errLinks},
		{"同じ文書に無いアンカーを指す", map[string]string{"docs/b.md": fixtureB + "\n[a](#none)\n"}, choiceEn, errLinks},
	}
	for _, c := range cases {
		t.Run(c.name+"なら落とし、何も書かない", func(t *testing.T) {
			t.Parallel()
			root := langTree(t, c.edit)
			before := readTree(t, root)
			args := []string{"--class=language"}
			if c.lang != "" {
				args = append(args, "--lang="+string(c.lang))
			}
			require.ErrorIs(t, applyLang(root, args...), c.want)
			assert.Equal(t, before, readTree(t, root))
		})
	}

}

func Test_run_languageMissing(t *testing.T) {
	t.Parallel()

	for f, c := range map[string]struct {
		edit map[string]string
		want error
	}{
		languageFile: {nil, errRead},
		doclangFile:  {nil, errRead},
		// 免除の宣言のディレクトリは残す。
		exemptFile:   {map[string]string{".agents/doc-pair/README": "x\n"}, errRead},
		repoLintFile: {nil, errRead},
	} {
		t.Run(f+" が無ければ、その名前を挙げて何も書かない", func(t *testing.T) {
			t.Parallel()
			edit := map[string]string{f: ""}
			maps.Copy(edit, c.edit)
			root := langTree(t, edit)
			before := readTree(t, root)
			err := applyLang(root, "--class=language", "--lang=ja")
			require.ErrorIs(t, err, c.want)
			assert.Contains(t, err.Error(), f)
			assert.Equal(t, before, readTree(t, root))
		})
	}
}

// langFilesWithout は、langFiles から名前空間 ns の印の行を除いたものです。
func langFilesWithout(ns string) map[string]string {
	files := langFiles()
	for f, c := range files {
		files[f] = strings.Join(slices.DeleteFunc(strings.Split(c, "\n"), func(l string) bool {
			return strings.Contains(l, ns+":") && !strings.Contains(l, "bogus")
		}), "\n")
	}
	return files
}

func Test_run_languageState(t *testing.T) {
	t.Parallel()

	t.Run("言語を選んでいない木で全部を取り除くときも、--lang が無ければ何も書かない", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		before := readTree(t, root)
		require.ErrorIs(t, applyLang(root), errLanguageChoice)
		assert.Equal(t, before, readTree(t, root))
	})

	t.Run("宣言は pending なのに、どちらかの名前空間の印が1つも無ければ落とす", func(t *testing.T) {
		t.Parallel()
		for _, ns := range []string{nsPair, nsLanguage} {
			root := langTree(t, langFilesWithout(ns))
			before := readTree(t, root)
			require.ErrorIs(t, applyLang(root, "--class=language", "--lang=en"), errLanguageState, ns)
			assert.Equal(t, before, readTree(t, root), ns)
		}
	})

	t.Run("選び終えた後に別の言語を渡せば errLanguageDecided にする", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		require.NoError(t, applyLang(root, "--class=language", "--lang=ja"))
		before := readTree(t, root)
		for _, args := range [][]string{{"--class=language", "--lang=en"}, {"--lang=both"}} {
			require.ErrorIs(t, applyLang(root, args...), errLanguageDecided)
		}
		assert.Equal(t, before, readTree(t, root))
	})

	t.Run("選び終えた木に消したはずの道具が戻っていれば errLanguageState にする", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		require.NoError(t, applyLang(root, "--class=language", "--lang=en"))
		writeTree(t, root, map[string]string{exemptFile: "x\n"})
		before := readTree(t, root)
		require.ErrorIs(t, applyLang(root, "--class=sample"), errLanguageState)
		assert.Equal(t, before, readTree(t, root))
	})

	t.Run("消すディレクトリに追跡していないファイルがあれば errUntracked にする", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		tracked, err := listTree(root)(root)
		require.NoError(t, err)
		writeTree(t, root, map[string]string{".agents/doc-pair/mine.txt": "m\n"})
		before := readTree(t, root)
		list := func(string) ([]string, error) { return tracked, nil }
		require.ErrorIs(t, run([]string{"apply", "--class=language", "--lang=en"}, root, langDomains, list, &bytes.Buffer{}), errUntracked)
		assert.Equal(t, before, readTree(t, root))
	})
}

func Test_withChoice(t *testing.T) {
	t.Parallel()

	ds := []domain{{name: "s"}, {name: nsLanguage, class: classLanguage, paths: []string{"p"}, words: []string{"w"},
		leftovers: []leftover{{makefilesReadme, "a"}, {makeRules, "b"}, {releaseNotes, "r"}, {"x/**", "c"}}}}

	t.Run("片方に畳むなら、消すパスと名前を持ったまま選択を置く", func(t *testing.T) {
		t.Parallel()
		for _, c := range []choice{choiceEn, choiceJa} {
			got := withChoice(ds, c)
			assert.Equal(t, c, choiceOf(got))
			assert.Equal(t, ds[1].paths, got[1].paths)
			assert.Equal(t, ds[1].words, got[1].words)
			assert.Len(t, got[1].leftovers, 4)
		}
	})

	t.Run("両方を残すなら、消すパスと名前を外し、作り直す生成物とリリースノートの許しだけを残す。元は変えない", func(t *testing.T) {
		t.Parallel()
		got := withChoice(ds, choiceBoth)
		assert.Empty(t, got[1].paths)
		assert.Equal(t, languageEntry, got[1].words, "入口の名前は、両方を残す木にも残さない")
		assert.Equal(t, []leftover{{makefilesReadme, "a"}, {makeRules, "b"}, {releaseNotes, "r"}}, got[1].leftovers)
		assert.Equal(t, []string{"p"}, ds[1].paths)
		assert.Len(t, ds[1].leftovers, 4)
	})

	t.Run("言語の区分が無ければ、選択は空", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, choiceOf(withChoice(ds[:1], choiceEn)))
	})
}

func Test_requireClean(t *testing.T) {
	t.Parallel()

	errStatus := xerrors.New("読めません")
	changed := func(n int) func(string) ([]string, error) {
		return func(string) ([]string, error) { return slices.Repeat([]string{" M x"}, n), nil }
	}
	args := []string{"apply", "--class=language", "--lang=en"}

	t.Run("言語だけを書き換える起動で変更があれば、件数を絞って並べ errDirty にする", func(t *testing.T) {
		t.Parallel()
		err := requireClean(args, "", changed(dirtyShown+1))
		require.ErrorIs(t, err, errDirty)
		assert.Equal(t, dirtyShown, strings.Count(err.Error(), " M x"))
		assert.Contains(t, err.Error(), "ほか 1 件")
	})

	t.Run("上限ちょうどの件数は、絞らずに並べる", func(t *testing.T) {
		t.Parallel()
		err := requireClean(args, "", changed(dirtyShown))
		require.ErrorIs(t, err, errDirty)
		assert.Equal(t, dirtyShown, strings.Count(err.Error(), " M x"))
		assert.NotContains(t, err.Error(), "ほか")
	})

	t.Run("変更が無ければ通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, requireClean(args, "", changed(0)))
	})

	t.Run("状態を読めなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, requireClean(args, "", func(string) ([]string, error) { return nil, errStatus }), errStatus)
	})

	t.Run("commit しない起動では確かめない", func(t *testing.T) {
		t.Parallel()
		for _, a := range [][]string{nil, {"check"}, {"apply"}, {"apply", "--class=sample"}, append(args[:3:3], "--dry-run")} {
			require.NoError(t, requireClean(a, "", changed(1)), a)
		}
	})
}

func Test_linker_target(t *testing.T) {
	t.Parallel()

	l := linker{
		docs: map[string]mddoc.Structure{
			"docs/a.md":       structure("# 甲\n\n## 乙\n"),
			"docs/b.md":       structure("# 丙\n"),
			"lib/x/README.md": structure("# 丁\n"),
		},
		moved: map[string]mddoc.AnchorSet{
			"docs/a.md":       mddoc.Anchors(structure("# First\n\n## Next\n")),
			"lib/x/README.md": mddoc.Anchors(structure("# Lib\n")),
		},
		paths: map[string]bool{"docs/a.md": true, "docs/b.md": true, "lib/x": true, "lib/x/README.md": true, "main.go": true},
	}

	t.Run("字面を返す", func(t *testing.T) {
		t.Parallel()
		for raw, want := range map[string]string{
			"https://example.com/a.md#x": "https://example.com/a.md#x",
			"//example.com/a":            "//example.com/a",
			"a.md":                       "a.md",
			"a.md#next":                  "a.md#乙",
			"/docs/a.md#first":           "/docs/a.md#甲",
			"../lib/x#lib":               "../lib/x#丁",
			"../lib/x/#lib":              "../lib/x/#丁",
			"#丙":                         "#丙",
			"../main.go#L1":              "../main.go#L1",
		} {
			got, problem := l.target("docs/b.md", raw)
			assert.Empty(t, problem, raw)
			assert.Equal(t, want, got, raw)
		}
	})

	t.Run("解決しないものは説明を返す", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{"gone.md", "none.md", "a.md#none", "#none", "a%zz.md", "a.md#%zz"} {
			_, problem := l.target("docs/b.md", raw)
			assert.NotEmpty(t, problem, raw)
		}
	})
}

func Test_replaceDests(t *testing.T) {
	t.Parallel()

	swaps := map[string]string{"x.md#a": "x.md#b", "x.md#b": "x.md#a"}
	for in, want := range map[string]string{
		"[a](x.md#a) [b](x.md#b) <x.md#a>":         "[a](x.md#b) [b](x.md#a) <x.md#b>",
		"[c]: x.md#a":                              "[c]: x.md#b",
		"[a](x.md#ab) [b](y/x.md#a) `x.md#a`":      "[a](x.md#ab) [b](y/x.md#a) `x.md#a`",
		"[外](https://example.org/x.md#a) と x.md#a": "[外](https://example.org/x.md#a) と x.md#b",
		"` [例](x.md#a) ` [a](x.md#a)":              "` [例](x.md#a) ` [a](x.md#b)",
		"\\` [a](x.md#a) \\`":                      "\\` [a](x.md#b) \\`",
		"":                                         "",
	} {
		assert.Equal(t, want, replaceDests(in, swaps), in)
	}
}

func Test_destAt(t *testing.T) {
	t.Parallel()

	swaps := map[string]string{"x.md#a": "y"}
	assert.Equal(t, "x.md#a", destAt("x.md#a) z", swaps))
	assert.Equal(t, "x.md#a", destAt("x.md#a", swaps))
	assert.Empty(t, destAt("x.md#ab", swaps))
	assert.Empty(t, destAt("(x.md#a", swaps))
}

func Test_linker_fix(t *testing.T) {
	t.Parallel()

	fixed := func(text string) (string, []string) {
		l := linker{
			docs:  map[string]mddoc.Structure{"a.md": structure("# 乙\n\n# 甲\n"), "b.md": structure(text)},
			moved: map[string]mddoc.AnchorSet{"a.md": mddoc.Anchors(structure("# 甲\n\n# 乙\n"))},
			paths: map[string]bool{"a.md": true, "b.md": true},
		}
		return l.fix("b.md", text)
	}

	t.Run("同じ行の2つのアンカーが入れ替わる向きでも、取り違えない", func(t *testing.T) {
		t.Parallel()
		got, bad := fixed("[1](a.md#甲) [2](a.md#乙) [外](https://example.org/a.md#甲)\n")
		assert.Empty(t, bad)
		assert.Equal(t, "[1](a.md#乙) [2](a.md#甲) [外](https://example.org/a.md#甲)\n", got)
	})

	t.Run("参照の定義は、定義の行だけを替える", func(t *testing.T) {
		t.Parallel()
		got, bad := fixed("[1][x]\n\n[x]: a.md#甲\n")
		assert.Empty(t, bad)
		assert.Equal(t, "[1][x]\n\n[x]: a.md#乙\n", got)
	})

	t.Run("解決しないリンクと、付け替えられないリンクは、元の本文と説明を返す", func(t *testing.T) {
		t.Parallel()
		for _, text := range []string{"[1](a.md#none)\n", "[1](\fa.md#甲)\n", "[x]: a.md#甲\r\n"} {
			got, bad := fixed(text)
			assert.Equal(t, text, got)
			assert.NotEmpty(t, bad, text)
		}
	})
}

func Test_linker_resolve(t *testing.T) {
	t.Parallel()

	l := linker{
		paths: map[string]bool{".": true, "README.md": true, "docs": true, "docs/a.md": true, "lib": true, "lib/README.md": true, "x y.md": true},
	}
	for dest, want := range map[string]string{
		"": "docs/a.md", "a.md": "docs/a.md", "a.md?plain=1": "docs/a.md", "../lib": "lib/README.md", "/lib/": "lib/README.md",
		"..": "README.md", ".": "docs", "../x%20y.md": "x y.md",
	} {
		got, problem := l.resolve("docs/a.md", dest)
		assert.Empty(t, problem, dest)
		assert.Equal(t, want, got, dest)
	}
	for _, dest := range []string{"../gone.md", "none.md", "../../out.md", "a%zz"} {
		_, problem := l.resolve("docs/a.md", dest)
		assert.NotEmpty(t, problem, dest)
	}
}

func Test_retarget(t *testing.T) {
	t.Parallel()

	old, now := mddoc.Anchors(structure("# A\n\n# B\n")), mddoc.Anchors(structure("# 甲\n\n# A\n"))
	for want, id := range map[string]string{"a": "甲", "b": "a"} {
		got, problem := retarget(old, now, want)
		assert.Empty(t, problem)
		assert.Equal(t, id, got, "同じ字面のアンカーが別の見出しに移っていても、元の見出しを追う")
	}
	same, problem := retarget(now, now, "a")
	assert.Empty(t, problem)
	assert.Equal(t, "a", same)
	for _, c := range []struct {
		now  mddoc.AnchorSet
		want string
	}{{now, "none"}, {mddoc.AnchorSet{}, "a"}} {
		_, problem := retarget(old, c.now, c.want)
		assert.NotEmpty(t, problem, c.want)
	}
}

func Test_livePaths(t *testing.T) {
	t.Parallel()

	p := &plan{deletes: []string{"tool"}, translations: []string{"docs/a.ja.md"}}
	assert.Equal(t, map[string]bool{".": true, "docs": true, "docs/x": true, "docs/x/b.md": true},
		livePaths([]string{"docs/a.ja.md", "docs/x/b.md", "tool/main.go"}, p))
}

func Test_plan_gone(t *testing.T) {
	t.Parallel()

	p := plan{deletes: []string{"tool"}, translations: []string{"a.ja.md"}}
	for f, want := range map[string]bool{"tool": true, "tool/x": true, "toolbox": false, "a.ja.md": true, "a.md": false} {
		assert.Equal(t, want, p.gone(f), f)
	}
}

func Test_fragments(t *testing.T) {
	t.Parallel()

	en, ja := structure("# A\n\n[x](#a) [y](b.md#c) [z](b.md)\n"), structure("# 甲\n\n[x](#甲) [y](b.md#c) [z](b.md)\n")
	require.Len(t, fragments(en), 3)
	assert.Equal(t, fragments(en), fragments(ja))
	assert.NotEqual(t, fragments(en), fragments(structure("# 甲\n\n[x](#甲) [y](b.md#d) [z](b.md)\n")))
	assert.Equal(t, fragments(structure("# A\n\n[x](?v=1#a)\n")), fragments(structure("# 甲\n\n[x](?v=1#甲)\n")), "`?` の付いた、同じ文書の中のリンク")
	assert.NotEqual(t, fragments(structure("# A\n\n[x](?v=1#none)\n")), fragments(structure("# A\n\n[x](?v=1)\n")), "当たらないアンカーと、アンカーの無いリンク")
	assert.NotEqual(t, fragments(structure("# A\n\n[x](#h0)\n")), fragments(structure("# A\n\n[x](#a)\n")), "当たらないアンカーの字面が、見出しの位置と同じ")
	assert.NotEqual(t, fragments(en), fragments(structure("# 甲\n\n[x](#none) [y](b.md#c) [z](b.md)\n")))
}

func Test_parseChoice(t *testing.T) {
	t.Parallel()

	for _, c := range choices {
		got, err := parseChoice(string(c))
		require.NoError(t, err)
		assert.Equal(t, c, got)
	}
	for _, v := range []string{"", "pending", "EN", "en ja"} {
		_, err := parseChoice(v)
		require.ErrorIs(t, err, errLanguageChoice, v)
	}
}

func Test_choice_folds(t *testing.T) {
	t.Parallel()

	for c, want := range map[choice]bool{choiceEn: true, choiceJa: true, choiceBoth: false, choicePending: false, "": false} {
		assert.Equal(t, want, c.folds(), c)
	}
}

func Test_domain_namespaces(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{nsLanguage, nsPair}, langDomains[1].namespaces())
	assert.Equal(t, []string{"sample"}, langDomains[0].namespaces())
}

func Test_choiceOf(t *testing.T) {
	t.Parallel()

	assert.Equal(t, choiceJa, choiceOf(withChoice(langDomains, choiceJa)))
	assert.Empty(t, choiceOf(langDomains[:1]))
}

func Test_languageLeft(t *testing.T) {
	t.Parallel()

	marks, none := map[string]int{nsPair: 1, nsLanguage: 1}, map[string]int{}
	for _, c := range []struct {
		name   string
		edit   map[string]string
		counts map[string]int
		left   bool
		want   error
	}{
		{"選ぶ前", nil, marks, true, nil},
		{"両方を残すと選んだ後", map[string]string{languageFile: "both\n"}, none, false, nil},
		{"英語だけにした後", map[string]string{languageFile: "en\n", exemptFile: "", ".agents/pair-skill": ""}, none, false, nil},
		{"選ぶ前なのに、対の道具が無い", map[string]string{exemptFile: ""}, marks, false, errLanguageState},
		{"両方を残すのに、対の道具の1つだけが無い", map[string]string{languageFile: "both\n", ".agents/pair-skill": ""}, none, false, errLanguageState},
		{"英語だけにしたのに、対の道具の1つだけが在る", map[string]string{languageFile: "en\n", exemptFile: ""}, none, false, errLanguageState},
		{"選ぶ前なのに、印が無い", nil, none, false, errLanguageState},
		{"英語だけにしたのに、対の道具が在る", map[string]string{languageFile: "en\n"}, none, false, errLanguageState},
		{"選んだ後なのに、印が在る", map[string]string{languageFile: "both\n"}, marks, false, errLanguageState},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := languageLeft(langTree(t, c.edit), langDomains[1], c.counts)
			require.ErrorIs(t, err, c.want)
			assert.Equal(t, c.left, got)
		})
	}
}

func Test_readChoice(t *testing.T) {
	t.Parallel()

	got, err := readChoice(langTree(t, nil))
	require.NoError(t, err)
	assert.Equal(t, choicePending, got)
	for _, v := range []string{"\n", "en\n\n", "xx\n"} {
		_, err := readChoice(langTree(t, map[string]string{languageFile: v}))
		require.ErrorIs(t, err, errLanguageState, v)
	}
	_, err = readChoice(t.TempDir())
	require.ErrorIs(t, err, errRead)
}

func Test_currentLine(t *testing.T) {
	t.Parallel()

	for c, want := range map[choice]string{
		choicePending: "const Current = English", choiceEn: "const Current = English", choiceBoth: "const Current = English", choiceJa: "const Current = Japanese",
	} {
		assert.Equal(t, want, currentLine(c), c)
	}
}

func Test_checkDecided(t *testing.T) {
	t.Parallel()

	root := langTree(t, map[string]string{languageFile: "ja\n"})
	require.NoError(t, checkDecided(root, choiceJa))
	require.NoError(t, checkDecided(root, ""))
	require.ErrorIs(t, checkDecided(root, choiceEn), errLanguageDecided)
	require.ErrorIs(t, checkDecided(t.TempDir(), choiceEn), errRead)
}

// langPlan は、root の、まだ何も載せていない plan と、追跡されているファイルを返します。
func langPlan(t *testing.T, root string) ([]string, *plan) {
	t.Helper()
	files, err := listTree(root)(root)
	require.NoError(t, err)
	return files, &plan{writes: map[string]string{}}
}

func Test_seedLanguage(t *testing.T) {
	t.Parallel()

	seed := func(t *testing.T, c choice) (folding, *plan) {
		t.Helper()
		root := langTree(t, nil)
		files, p := langPlan(t, root)
		fold, err := seedLanguage(root, c, files, p)
		require.NoError(t, err)
		assert.Equal(t, c, fold.choice)
		return fold, p
	}
	both := []string{"docs/a.ja.md", "docs/b.ja.md"}

	fold, p := seed(t, choiceEn)
	assert.Equal(t, both, p.translations)
	assert.Empty(t, p.writes)
	assert.Empty(t, fold.canon)

	fold, p = seed(t, choiceJa)
	assert.Equal(t, both, p.translations)
	assert.Len(t, p.writes, 2)
	assert.Equal(t, fixtureA, fold.canon["docs/a.md"])

	_, p = seed(t, choiceBoth)
	assert.Empty(t, p.translations)
	assert.Empty(t, p.writes)
}

func Test_adoptTranslation(t *testing.T) {
	t.Parallel()

	root := langTree(t, nil)
	_, p := langPlan(t, root)
	fold := folding{canon: map[string]string{}}
	require.NoError(t, adoptTranslation(root, "docs/a.md", "docs/a.ja.md", &fold, p))
	assert.True(t, strings.HasPrefix(p.writes["docs/a.md"], "---\nname: a\n---\n\n# 文書 A\n"), p.writes["docs/a.md"])
	assert.Equal(t, fixtureA, fold.canon["docs/a.md"])
	require.Error(t, adoptTranslation(root, "docs/none.md", "docs/a.ja.md", &fold, p))
	require.Error(t, adoptTranslation(root, "docs/a.md", "docs/none.ja.md", &fold, p))
	require.ErrorIs(t, adoptTranslation(root, "docs/a.md", "docs/b.ja.md", &fold, p), errPair)
}

func Test_joinTranslation(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ en, ja, want string }{
		{"# A\n", "> a.md の訳。\n> 続き\n\n# 甲\n", "# 甲\n"},
		{"---\nn: 1\n---\n\n# A\n", "\n> a.md の訳。\n\n# 甲\n", "---\nn: 1\n---\n\n# 甲\n"},
		{"---\nn: 1\n---\n# A\n", "> a.md の訳。\n\n# 甲\n", "---\nn: 1\n---\n# 甲\n"},
	} {
		got, err := joinTranslation("a.md", c.en, c.ja)
		require.NoError(t, err)
		assert.Equal(t, c.want, got)
	}
	for _, ja := range []string{"", "# 甲\n", "> b.md の訳。\n\n# 甲\n", "> aa.md の訳。\n\n# 甲\n", "> x/a.md の訳。\n\n# 甲\n", "> a.md の訳。\n\n"} {
		_, err := joinTranslation("a.md", "# A\n", ja)
		require.ErrorIs(t, err, errPair, ja)
	}
}

func Test_firstText(t *testing.T) {
	t.Parallel()

	lines := []string{"a", "", " ", "b", ""}
	for from, want := range map[int]int{0: 0, 1: 3, 4: 5, 5: 5} {
		assert.Equal(t, want, firstText(lines, from), from)
	}
}

func Test_exemptPaths(t *testing.T) {
	t.Parallel()

	got, err := exemptPaths("# x\n[[exempt]] # a\npath = \"a.md\"\n\n[[pending]]\npath = \"b.md\"\n\n[[exempt]]\npath = \"c/**\"\n")
	require.NoError(t, err)
	assert.Equal(t, []string{"a.md", "c/**"}, got)
	for _, raw := range []string{"[[unknown]]\npath = \"a.md\"\n", "[other]\n", "[[exempt]]\nPath = \"a.md\"\n", "[[exempt]]\npath = \"a.md\"\npath = \"b.md\"\n",
		"[[exempt]]\npath = \"a.md\"\npath = \"\"\n", "[[exempt]]\npath = \"\"\n", "[[exempt]\npath = \"a.md\"\n", "[exempt]]\npath = \"a.md\"\n", "[exempt]\npath = \"a.md\"\n",
		"[[exempt]]\npath = \"a.md\"\npath = \"b.md\"\n[[exempt]]\n", "[[exempt]]\n[[exempt]]\npath = \"a.md\"\npath = \"b.md\"\n"} {
		_, err := exemptPaths(raw)
		require.ErrorIs(t, err, errPair, raw)
	}
}

func Test_exemptTable(t *testing.T) {
	t.Parallel()

	for line, want := range map[string]string{"[[exempt]]": "exempt", "  [[pending]] # x": "pending"} {
		got, err := exemptTable(line)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	for _, line := range []string{"[exempt]", "[[exempt]", "[[other]]", "[[]]"} {
		_, err := exemptTable(line)
		require.ErrorIs(t, err, errPair, line)
	}
}

func Test_start(t *testing.T) {
	t.Parallel()

	args := []string{"apply", "--class=" + classLanguage, "--lang=en"}
	for name, c := range map[string]struct {
		status []string
		fail   error
	}{
		"変更のある木では始めない":   {[]string{" M a"}, errDirty},
		"状態を読めない木では始めない": {nil, errListFixture},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := langTree(t, nil)
			before := readTree(t, root)
			status := func(string) ([]string, error) {
				if c.status == nil {
					return nil, c.fail
				}
				return c.status, nil
			}
			require.ErrorIs(t, start(args, root, langDomains, listTree(root), status, io.Discard), c.fail)
			assert.Equal(t, before, readTree(t, root))
		})
	}

	t.Run("変更の無い木では、選んだ言語と訳の数を出して畳む", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		var out strings.Builder
		require.NoError(t, start(args, root, langDomains, listTree(root), func(string) ([]string, error) { return nil, nil }, &out))
		assert.Contains(t, out.String(), "language=en")
		assert.Contains(t, out.String(), "2 件")
		assert.NotContains(t, readTree(t, root), "docs/a.ja.md")
	})
}

func Test_checkUntranslated(t *testing.T) {
	t.Parallel()

	root := langTree(t, map[string]string{"docs/c.md": "# C\n"})
	files, p := langPlan(t, root)
	p.translations = []string{"docs/a.ja.md", "docs/b.ja.md"}
	fold := folding{canon: map[string]string{"docs/a.md": "x", "docs/b.md": "x"}}
	err := checkUntranslated(root, files, fold, p)
	require.ErrorIs(t, err, errPair)
	assert.Contains(t, err.Error(), "docs/c.md")
	assert.NotContains(t, err.Error(), "CLAUDE.md", "免除の宣言に在る")
	fold.canon["docs/c.md"] = "x"
	require.NoError(t, checkUntranslated(root, files, fold, p))
	require.ErrorIs(t, checkUntranslated(t.TempDir(), files, fold, p), errRead)
}

func Test_checkUntracked(t *testing.T) {
	t.Parallel()

	for _, c := range []choice{choiceEn, choiceBoth} {
		root := langTree(t, nil)
		files, _ := langPlan(t, root)
		list := func(string) ([]string, error) { return files, nil }
		ds := withChoice(langDomains, c)
		require.NoError(t, checkUntracked(root, ds, list))
		writeTree(t, root, map[string]string{"scripts/release/sample-remove/mine.txt": "m\n"})
		require.ErrorIs(t, checkUntracked(root, ds, list), errUntracked, "取り除く道具も一緒に消えるので照らす")
		require.NoError(t, checkUntracked(root, ds[:2], list), "道具が残るなら照らさない")
	}
	require.ErrorIs(t, checkUntracked(t.TempDir(), withChoice(langDomains, choiceEn), func(string) ([]string, error) { return nil, nil }), fs.ErrNotExist)
	require.ErrorIs(t, checkUntracked(t.TempDir(), nil, func(string) ([]string, error) { return nil, errListFixture }), errListFixture)
}

func Test_run_untrackedInRemover(t *testing.T) {
	t.Parallel()

	root := langTree(t, nil)
	require.NoError(t, run([]string{"apply", "--class=" + classLanguage, "--lang=both"}, root, langDomains, listTree(root), io.Discard))
	files := listTree(root)
	tracked, err := files(root)
	require.NoError(t, err)
	writeTree(t, root, map[string]string{"scripts/release/sample-remove/mine.txt": "m\n"})
	before := readTree(t, root)
	err = run([]string{"apply"}, root, langDomains, func(string) ([]string, error) { return tracked, nil }, io.Discard)
	require.ErrorIs(t, err, errUntracked, "言語を選んだ後の、すべての取り除き")
	assert.Equal(t, before, readTree(t, root))

	root = langTree(t, nil)
	tracked, err = listTree(root)(root)
	require.NoError(t, err)
	writeTree(t, root, map[string]string{"scripts/release/sample-remove/mine.txt": "m\n"})
	require.NoError(t, run([]string{"apply", "--class=" + classSample}, root, langDomains, func(string) ([]string, error) { return tracked, nil }, io.Discard), "道具が残る取り除きは止めない")
}

func Test_finishLanguage(t *testing.T) {
	t.Parallel()

	root := langTree(t, nil)
	files, p := langPlan(t, root)
	require.NoError(t, finishLanguage(root, folding{choice: choiceBoth}, nil, files, p))
	assert.Equal(t, map[string]string{languageFile: "both\n"}, p.writes)

	_, p = langPlan(t, root)
	p.deletes = []string{"scripts/release/sample-remove"}
	require.NoError(t, finishLanguage(root, folding{choice: choiceEn}, nil, files, p))
	assert.NotContains(t, p.writes, languageFile, "道具と一緒に消える宣言は書かない")
	assert.NotContains(t, p.writes[repoLintFile], "steps.doc-pair-lint.outcome")
	assert.NotContains(t, p.writes, doclangFile)
}

func Test_replaceOne(t *testing.T) {
	t.Parallel()

	re := regexp.MustCompile(`(?m)^x$`)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"one": "a\nx\nb\n", "two": "x\nx\n", "zero": "a\n"})
	_, p := langPlan(t, root)
	require.NoError(t, replaceOne(root, "one", re, "$1y", p))
	assert.Equal(t, "a\n$1y\nb\n", p.writes["one"])
	for _, f := range []string{"two", "zero"} {
		require.ErrorIs(t, replaceOne(root, f, re, "y", p), errOneLine, f)
	}
	require.ErrorIs(t, replaceOne(root, "none", re, "y", p), errRead)
}

func Test_relink(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]error{"[x](a.md#甲)\n": nil, "[x](a.md#none)\n": errLinks, "[x](none.md)\n": errLinks, "[x](lib)\n": nil,
		"[x][<!-- a]\n[y][<!-- a]\n~~~\n-->\n[<!-- a]: a.md\n": errLinks} {
		root := t.TempDir()
		writeTree(t, root, map[string]string{"a.md": "# 甲\n", "b.md": body, "lib/x.go": "x"})
		files, p := langPlan(t, root)
		require.ErrorIs(t, relink(root, folding{choice: choiceEn}, nil, files, p), want, body)
		assert.Empty(t, p.writes)
	}
}

func Test_movedAnchors(t *testing.T) {
	t.Parallel()

	en := "# A\n\n<!-- doc-pair:begin -->\n## Pair\n\n<!-- doc-pair:end -->\n"
	got, err := movedAnchors("a.md", en, []string{nsPair}, structure("# 甲\n"))
	require.NoError(t, err)
	assert.Equal(t, mddoc.Anchors(structure("# A\n")), got)
	_, err = movedAnchors("a.md", en, []string{nsPair}, structure("# 甲\n\n## 乙\n"))
	require.ErrorIs(t, err, errPair)
	_, err = movedAnchors("a.md", "<!-- doc-pair:begin -->\n", []string{nsPair}, structure(""))
	require.ErrorIs(t, err, errBadMarker)
}

func Test_structure(t *testing.T) {
	t.Parallel()

	got := structure("---\n# 見出しでない\n---\n\n# A\n")
	assert.Equal(t, []string{"A"}, got.AnchorTexts)
}

func Test_checkCrossing(t *testing.T) {
	t.Parallel()

	nss := []string{"a", "b"}
	require.NoError(t, checkCrossing("f", "# a:begin\n# b:begin\n# b:end\n# a:end\n", nss))
	require.ErrorIs(t, checkCrossing("f", "# a:begin\n# b:begin\n# a:end\n# b:end\n", nss), errBadMarker)
}

func Test_uninterpreted(t *testing.T) {
	t.Parallel()

	paths := []string{"scripts/tool", ".github/workflows/tool.yaml", ".makefiles/tool.mk", "guide.md"}
	assert.Equal(t, []string{"scripts/tool", "guide.md", "guide.ja.md"}, uninterpreted(domain{class: classRemover, paths: paths}))
	assert.Equal(t, append(paths, "guide.ja.md"), uninterpreted(domain{paths: paths}))
}

func Test_byChoice(t *testing.T) {
	t.Parallel()

	with := func(ds []domain) []domain { return append(ds[:len(ds):len(ds)], langDomains[2]) }
	got := byChoice("s", langDomains[:1], with)
	require.Len(t, got, 1)
	assert.Equal(t, "s", got[0].label)
	assert.Equal(t, []string{"sample", "tool"}, names(got[0].removed))
	got = byChoice("l", langDomains[1:2], with)
	require.Len(t, got, len(choices))
	for i, c := range choices {
		assert.Equal(t, c, choiceOf(got[i].terms))
		assert.Equal(t, c, choiceOf(got[i].removed))
		assert.Equal(t, []string{nsLanguage}, names(got[i].terms))
	}
}

func Test_scenarios_language(t *testing.T) {
	t.Parallel()

	t.Run("言語の区分は、選べる言語ごとの木を、全部と区分だけのそれぞれで照らす", func(t *testing.T) {
		t.Parallel()
		got := scenarios(langDomains)
		labels := make([]string, 0, len(got))
		for _, sc := range got {
			labels = append(labels, sc.label)
			assert.Equal(t, choiceOf(sc.removed), choiceOf(sc.terms), sc.label)
		}
		assert.Equal(t, []string{
			"全部（言語は en）", "全部（言語は ja）", "全部（言語は both）",
			"sample だけ", "language だけ（言語は en）", "language だけ（言語は ja）", "language だけ（言語は both）",
		}, labels)
	})
}

func Test_checkScenarios(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, ds []domain, edit map[string]string) error {
		t.Helper()
		root := langTree(t, edit)
		list := listTree(root)
		files, err := list(root)
		require.NoError(t, err)
		p, err := build(root, withChoice(ds, choiceEn), list)
		require.NoError(t, err)
		return checkScenarios(root, ds, list, files, p)
	}
	mention := func(en, ja string) map[string]string {
		return map[string]string{"docs/c.md": "# C\n\n" + en + "\n", "docs/c.ja.md": "> `c.md` の訳です。\n\n# C\n\n" + ja + "\n"}
	}

	t.Run("訳への言及がすべて印の中なら通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, check(t, langDomains, nil))
	})

	t.Run("訳への言及が印の外に1つあれば errLeftover にする", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, check(t, langDomains, mention("See X.ja.md.", "X.ja.md を見る。")), errLeftover)
	})

	t.Run("日本語だけを残す木にだけ残る言及も見つける", func(t *testing.T) {
		t.Parallel()
		err := check(t, langDomains[1:], mention("See X.", "X.ja.md を見る。"))
		require.ErrorIs(t, err, errLeftover)
		assert.Contains(t, err.Error(), "全部（言語は ja）")
	})
}

func Test_languageEntry(t *testing.T) {
	t.Parallel()

	want := []string{"LANG_CHOICE", "DOC_LANG", "folded-language"}
	for _, c := range choices {
		for _, d := range withChoice(manifest, c) {
			if d.classOf() == classLanguage {
				assert.Subset(t, d.words, want, string(c))
			}
			if d.classOf() == classRemover {
				assert.Contains(t, d.words, "setup-remove-", "取り除く道具の入口の名前も残さない")
			}
		}
	}
}

func Test_checkScenarios_languageEntry(t *testing.T) {
	t.Parallel()

	for _, word := range languageEntry {
		t.Run(word+" が印の外に残れば、両方を残す木でも errLeftover にする", func(t *testing.T) {
			t.Parallel()
			root := langTree(t, map[string]string{"notes.txt": "x " + word + "\n"})
			list := listTree(root)
			files, err := list(root)
			require.NoError(t, err)
			ds := withChoice(langDomains[1:2], choiceBoth)
			p, err := buildKeeping(root, ds, list, []string{"scripts/release/sample-remove"}, []string{"sample", "tool"})
			require.NoError(t, err)
			err = checkLeftovers(root, ds, files, p)
			require.ErrorIs(t, err, errLeftover)
			assert.Contains(t, err.Error(), "notes.txt")
		})
	}
}

func Test_checkLang(t *testing.T) {
	t.Parallel()

	t.Run("言語を選ぶ起動と、全部を選ぶ起動は言語を持てる", func(t *testing.T) {
		t.Parallel()
		for _, a := range []applyArgs{{}, {lang: choiceEn}, {class: classLanguage, lang: choiceBoth}, {class: classSample}} {
			require.NoError(t, checkLang(a), a)
		}
	})

	t.Run("言語の区分だけを選んで言語が無ければ errLanguageChoice にする", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkLang(applyArgs{class: classLanguage}), errLanguageChoice)
	})

	t.Run("ほかの区分か domain だけを選ぶ起動に言語があれば errUsage にする", func(t *testing.T) {
		t.Parallel()
		for _, a := range []applyArgs{{class: classSample, lang: choiceEn}, {class: classLicensed, lang: choiceEn}, {only: []string{"x"}, lang: choiceEn}} {
			require.ErrorIs(t, checkLang(a), errUsage)
		}
	})
}

func Test_diffShape(t *testing.T) {
	t.Parallel()

	base := "# A\n\n> ## Q\n\n[x](y.md#z)\n\n```sh\nls\n```\n\n<!-- sample:begin -->\n<!-- BEGIN_TF_DOCS -->\nz\n<!-- END_TF_DOCS -->\n<!-- sample:end -->\n"
	s := structure(base)
	require.NotEmpty(t, s.Regions, "見本が生成区間を持つ")
	require.NotEmpty(t, s.Markers, "見本が印を持つ")
	require.NotEmpty(t, s.Fences, "見本がコードフェンスを持つ")

	assert.Empty(t, diffShape(s, structure(strings.NewReplacer("# A", "# 甲", "## Q", "## 問").Replace(base))), "字面だけの違い")
	for _, c := range []struct{ from, to, want string }{
		{"# A", "## A", "見出しの並び"},
		{"# A\n\n> ## Q", "> ## Q\n\n# A", "見出しの並び"},
		{"\nls\n", "\nrm\n", "コードフェンス"},
		{"y.md", "w.md", "リンクの指し先の並び"},
		{"#z", "#w", "リンクのアンカーの並び"},
		{"sample:begin", "sample:line", "印の並び"},
		{"\nz\n", "\nw\n", "生成区間"},
	} {
		require.Contains(t, base, c.from)
		assert.Equal(t, c.want, diffShape(s, structure(strings.Replace(base, c.from, c.to, 1))), c.to)
	}
	unsettled := s
	unsettled.Unsettled = true
	assert.NotEmpty(t, diffShape(s, unsettled))
}

func Test_gitStatus(t *testing.T) {
	t.Parallel()

	t.Run("変更が無ければ空、追跡していないファイルがあればその行を返す", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q").Run())
		got, err := gitStatus(root)
		require.NoError(t, err)
		assert.Empty(t, got)
		writeTree(t, root, map[string]string{"d/a.txt": "a", "d/b.txt": "b"})
		got, err = gitStatus(root)
		require.NoError(t, err)
		assert.Equal(t, []string{"?? d/a.txt", "?? d/b.txt"}, got, "ディレクトリにまとめず、1つずつ返す")
	})

	t.Run("git status が 0 以外で終われば、変更なしとせずにその誤りを返す", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTree(t, root, map[string]string{".git": "gitdir: none\n"})
		_, err := gitStatus(root)
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit)
	})
}
