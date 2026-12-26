package main

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/mddoc"
	"scripts/lib/xerrors"
)

// langDomains は、文書の言語の区分を持つテスト用の manifest。
var langDomains = []domain{
	{name: "sample", paths: []string{"sample.txt"}},
	{name: nsLanguage, class: classLanguage, paths: []string{".agents/doc-pair"}, words: []string{translationSuffix}},
	{name: "tool", class: classRemover, paths: []string{"scripts/release/sample-remove", ".github/workflows/tool.yaml"}},
}

const (
	fixtureA = "---\nname: a\n---\n\n# Doc A\n\nSee [b](b.md#second-part) and [here](#own-part).\n\n## Own part\n\n" +
		"<!-- doc-pair:replace-begin -->\nThe canonical and X.ja.md.\n<!-- doc-pair:replace-with -->\n<!-- = One document. -->\n<!-- doc-pair:replace-end -->\n"
	fixtureAJa = "> `a.md`（正本・英語）の日本語の訳です。\n\n# 文書 A\n\n[b](b.md#second-part) と [ここ](#自分の節) を見る。\n\n## 自分の節\n\n" +
		"<!-- doc-pair:replace-begin -->\n正本と X.ja.md。\n<!-- doc-pair:replace-with -->\n<!-- = 1つの文書。 -->\n<!-- doc-pair:replace-end -->\n"
	fixtureB = "# Doc B\n\n<!-- sample:begin -->\n## Sample part\n\n<!-- sample:end -->\n## Second part\n\n<!-- doc-language:begin -->\nChoose.\n\n<!-- doc-language:end -->\nend\n"
	// fixtureBJa は、fixtureB の訳。
	fixtureBJa = "> `b.md`（正本・英語）の日本語の訳です。\n\n# 文書 B\n\n<!-- sample:begin -->\n## サンプルの節\n\n<!-- sample:end -->\n## 2つ目の節\n\n<!-- doc-language:begin -->\n選ぶ。\n\n<!-- doc-language:end -->\n終わり\n"

	fixtureRepoLint = "steps:\n  # doc-pair:begin\n  - run: make doc-pair-lint\n  # doc-pair:end\n  - run: |\n" +
		"      md-lint ${{ steps.md-lint.outcome }} x\n      doc-pair-lint ${{ steps.doc-pair-lint.outcome }} x\n"
)

func langFiles() map[string]string {
	return map[string]string{
		pinFile:                       fixtureLock,
		languageFile:                  "pending\n",
		doclangFile:                   "package doclang\n\nconst Current = English\n",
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

// readTree は、root の下の全ファイルの中身を返します。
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

func Test_run_文書の言語(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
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
			assert.NotContains(t, got["docs/b.ja.md"], "選ぶ。")
			assert.Contains(t, got, exemptFile)
			assert.Contains(t, got[repoLintFile], "doc-pair-lint ${{")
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
			root := langTree(t, map[string]string{"docs/a.ja.md": fixtureAJa + "<!-- doc-pair:end -->\n"})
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
	})

	t.Run("異常系", func(t *testing.T) {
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
				edit := langFiles()
				for f, c := range edit {
					var keep []string
					for _, l := range strings.Split(c, "\n") {
						if !strings.Contains(l, ns+":") || strings.Contains(l, "bogus") {
							keep = append(keep, l)
						}
					}
					edit[f] = strings.Join(keep, "\n")
				}
				require.ErrorIs(t, applyLang(langTree(t, edit), "--class=language", "--lang=en"), errLanguageState, ns)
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
			require.ErrorIs(t, applyLang(root, "--class=sample"), errLanguageState)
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
		assert.Empty(t, got[1].words)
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
	dirty := func(string) (string, error) {
		return strings.TrimRight(strings.Repeat(" M x\n", dirtyShown+2), "\n"), nil
	}
	args := []string{"apply", "--class=language", "--lang=en"}

	t.Run("言語だけを書き換える起動で変更があれば、件数を絞って並べ errDirty にする", func(t *testing.T) {
		t.Parallel()
		err := requireClean(args, "", dirty)
		require.ErrorIs(t, err, errDirty)
		assert.Equal(t, dirtyShown, strings.Count(err.Error(), " M x"))
		assert.Contains(t, err.Error(), "ほか 2 件")
	})

	t.Run("変更が無ければ通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, requireClean(args, "", func(string) (string, error) { return "", nil }))
	})

	t.Run("状態を読めなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, requireClean(args, "", func(string) (string, error) { return "", errStatus }), errStatus)
	})

	t.Run("commit しない起動では確かめない", func(t *testing.T) {
		t.Parallel()
		for _, a := range [][]string{nil, {"check"}, {"apply"}, {"apply", "--class=sample"}, append(args[:3:3], "--dry-run")} {
			require.NoError(t, requireClean(a, "", dirty), a)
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
		gone: func(p string) bool { return p == "docs/gone.md" },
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
		for _, raw := range []string{"gone.md", "a.md#none", "#none", "a%zz.md", "a.md#%zz"} {
			_, problem := l.target("docs/b.md", raw)
			assert.NotEmpty(t, problem, raw)
		}
	})
}

func Test_replaceDest(t *testing.T) {
	t.Parallel()

	t.Run("指し先のすべてを替え、後ろにアンカーの字が続くものは替えない", func(t *testing.T) {
		t.Parallel()
		got, n := replaceDest("[a](x.md#a) [b](x.md#ab) <x.md#a> [c]: x.md#a", "x.md#a", "x.md#甲")
		assert.Equal(t, "[a](x.md#甲) [b](x.md#ab) <x.md#甲> [c]: x.md#甲", got)
		assert.Equal(t, 3, n)
	})

	t.Run("無ければ0を返す", func(t *testing.T) {
		t.Parallel()
		got, n := replaceDest("[a](x.md)", "y.md", "z.md")
		assert.Equal(t, "[a](x.md)", got)
		assert.Zero(t, n)
	})
}

func Test_scenarios_文書の言語(t *testing.T) {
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
			"sample だけ", "language=en だけ", "language=ja だけ", "language=both だけ",
		}, labels)
	})
}

// checkScenarios は、runCheck と同じ組み方で、取り除き方ごとの木に名前が残らないことを照らします。
func checkScenarios(t *testing.T, root string) error {
	t.Helper()
	list := listTree(root)
	files, err := list(root)
	require.NoError(t, err)
	scs := scenarios(langDomains)
	require.NotEmpty(t, scs)
	for _, sc := range scs {
		p, err := buildKeeping(root, sc.removed, list, nil, nsWithout(namespaces(langDomains), namespaces(sc.removed)))
		if err != nil {
			return xerrors.Wrap(err, sc.label)
		}
		if err := checkLeftovers(root, sc.terms, files, p); err != nil {
			return xerrors.Wrap(err, sc.label)
		}
	}
	return nil
}

func Test_checkLeftovers_文書の言語(t *testing.T) {
	t.Parallel()

	t.Run("訳への言及がすべて印の中なら通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkScenarios(t, langTree(t, nil)))
	})

	t.Run("訳への言及の印を1つ外せば errLeftover にする", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, map[string]string{"docs/c.md": "# C\n\nSee X.ja.md.\n", "docs/c.ja.md": "> `c.md` の訳です。\n\n# C\n\nX.ja.md を見る。\n"})
		require.ErrorIs(t, checkScenarios(t, root), errLeftover)
	})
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

	base := "# A\n\n[x](y.md)\n\n<!-- BEGIN_TF_DOCS -->\nz\n<!-- END_TF_DOCS -->\n"

	t.Run("字面だけが違うなら空を返す", func(t *testing.T) {
		t.Parallel()
		require.NotEmpty(t, structure(base).Regions, "見本が生成区間を持つ")
		assert.Empty(t, diffShape(structure(base), structure(strings.Replace(base, "# A", "# 甲", 1))))
	})

	t.Run("見出し・リンク・生成区間の違いを名指す", func(t *testing.T) {
		t.Parallel()
		for want, other := range map[string]string{
			"見出しの並び":     strings.Replace(base, "# A", "## A", 1),
			"リンクの指し先の並び": strings.Replace(base, "y.md", "z.md", 1),
			"生成区間の並び":    "# A\n\n[x](y.md)\n",
		} {
			assert.Equal(t, want, diffShape(structure(base), structure(other)))
		}
	})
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
		writeTree(t, root, map[string]string{"a.txt": "a"})
		got, err = gitStatus(root)
		require.NoError(t, err)
		assert.Equal(t, "?? a.txt", got)
	})

	t.Run("git のリポジトリでなければ誤りを返す", func(t *testing.T) {
		t.Parallel()
		_, err := gitStatus(filepath.Join(t.TempDir(), "none"))
		require.Error(t, err)
	})
}
