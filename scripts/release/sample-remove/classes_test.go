package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/markers"
	"scripts/lib/xerrors"
)

// classDomains は、区分を持つテスト用の manifest。sample は自分のパスとサンプルの印を、paid と vendor は licensed の
// domain で、それぞれ自分の名前空間の印を、tool は取り除く道具を持つ。
var classDomains = []domain{
	{name: "sample", paths: []string{"sample.txt"}},
	{name: "paid", class: classLicensed, paths: []string{"paid.yaml"}},
	{name: "vendor", class: classLicensed, paths: []string{"vendor.yaml"}},
	{name: "tool", class: classRemover, paths: []string{"tool"}},
}

func classTree(t *testing.T) (string, func(string) ([]string, error)) {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		pinFile:        fixtureLock,
		"sample.txt":   "s\n",
		"paid.yaml":    "p\n",
		"vendor.yaml":  "v\n",
		"tool/main.go": "// sample:bogus は道具のテストの例なので解釈しない\n",
		"README.md": "a\n<!-- sample:line -->\n<!-- paid:begin -->\npaid の説明\n<!-- paid:end -->\n" +
			"vendor の説明 <!-- vendor:line -->\n<!-- remover:begin -->\n取り除き方\n<!-- remover:end -->\nb\n",
	})
	return root, listTree(root)
}

// listTree は、root の下のファイルを、作業ツリーに在るものだけ字の順に返す一覧の関数を返します。
func listTree(root string) func(string) ([]string, error) {
	return func(string) ([]string, error) {
		var out []string
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
			return err
		})
		sort.Strings(out)
		return out, err
	}
}

func names(ds []domain) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.name)
	}
	return out
}

func Test_parseApplyArgs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が無ければ区分も domain も選ばない", func(t *testing.T) {
			t.Parallel()
			a, err := parseApplyArgs(nil, classDomains)
			require.NoError(t, err)
			assert.Equal(t, applyArgs{}, a)
		})

		t.Run("--only を重ねれば、すべての名前を順に読む", func(t *testing.T) {
			t.Parallel()
			a, err := parseApplyArgs([]string{"--only=paid", "--only=vendor"}, classDomains)
			require.NoError(t, err)
			assert.Equal(t, []string{"paid", "vendor"}, a.only)
		})

		t.Run("区分と licensed の domain と --dry-run を読む", func(t *testing.T) {
			t.Parallel()
			a, err := parseApplyArgs([]string{"--class=licensed", "--only=paid, vendor", "--dry-run"}, classDomains)
			require.NoError(t, err)
			assert.Equal(t, applyArgs{class: classLicensed, only: []string{"paid", "vendor"}, dryRun: true}, a)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない区分は errUnknownClass にする", func(t *testing.T) {
			t.Parallel()
			_, err := parseApplyArgs([]string{"--class=remover"}, classDomains)
			require.ErrorIs(t, err, errUnknownClass)
		})

		t.Run("licensed でない domain の --only は errUnknownOnly にする", func(t *testing.T) {
			t.Parallel()
			for _, n := range []string{"sample", "tool", "nothing"} {
				_, err := parseApplyArgs([]string{"--only=" + n}, classDomains)
				require.ErrorIs(t, err, errUnknownOnly, n)
			}
			_, err := parseApplyArgs([]string{"--only=nothing", "--only=vendor"}, classDomains)
			require.ErrorIs(t, err, errUnknownOnly, "先の --only の名前も確かめる")
		})

		t.Run("--only の空の名前は、何も絞らない指定にせず errUnknownOnly にする", func(t *testing.T) {
			t.Parallel()
			for _, v := range []string{"--only=,", "--only=", "--only=paid,"} {
				_, err := parseApplyArgs([]string{v}, classDomains)
				require.ErrorIs(t, err, errUnknownOnly, v)
			}
		})

		t.Run("--class=sample と --only は併せられない", func(t *testing.T) {
			t.Parallel()
			_, err := parseApplyArgs([]string{"--class=sample", "--only=paid"}, classDomains)
			require.ErrorIs(t, err, errUnknownOnly)
		})

		t.Run("知らない引数は errUsage にする", func(t *testing.T) {
			t.Parallel()
			_, err := parseApplyArgs([]string{"--force"}, classDomains)
			require.ErrorIs(t, err, errUsage)
		})
	})
}

func Test_domain_classOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区分を書かない domain はサンプル、書いた domain はその区分を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, classSample, domain{name: "x"}.classOf())
			assert.Equal(t, classLicensed, classDomains[1].classOf())
			assert.Equal(t, classRemover, classDomains[3].classOf())
		})
	})
}

func Test_domain_namespace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サンプルは sample、licensed は domain の名前、取り除く道具は remover の名前空間を使う", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "sample", domain{name: "x"}.namespace())
			assert.Equal(t, "paid", classDomains[1].namespace())
			assert.Equal(t, "remover", classDomains[3].namespace())
		})
	})
}

func Test_namespaces(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前空間を重ねずに ds の順で返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"sample", "paid", "vendor", "remover"}, namespaces(append(classDomains, domain{name: "y"})))
			assert.Empty(t, namespaces(nil))
		})
	})
}

func Test_nsWithout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("drop の名前空間を除き、残りの順を保つ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"sample", "remover"}, nsWithout([]string{"sample", "paid", "remover"}, []string{"paid", "other"}))
			assert.Empty(t, nsWithout([]string{"paid"}, []string{"paid"}))
		})
	})
}

func Test_markerCounts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前空間ごとに数え、skip の下は読まない", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{
				"a.md":      "<!-- sample:line -->\n<!-- paid:begin -->\nx\n<!-- paid:end -->\n",
				"tool/x.go": "// sample:bogus\n",
			})
			got, err := markerCounts(root, []string{"sample", "paid", "vendor"}, []string{"a.md", "tool/x.go"}, []string{"tool"})
			require.NoError(t, err)
			assert.Equal(t, map[string]int{"sample": 1, "paid": 2, "vendor": 0}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解釈できない印は errBadMarker、読めないファイルは errRead にする", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"a.md": "<!-- paid:bogus -->\n"})
			_, err := markerCounts(root, []string{"paid"}, []string{"a.md"}, nil)
			require.ErrorIs(t, err, errBadMarker)
			_, err = markerCounts(root, []string{"paid"}, []string{"missing.md"}, nil)
			require.ErrorIs(t, err, errRead)
		})
	})
}

func Test_anyPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルか先の無いリンクが1つでも在れば真、どれも無ければ偽を返す", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"a.txt": "a"})
			require.NoError(t, os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "link")))
			for _, c := range []struct {
				paths []string
				want  bool
			}{{[]string{"none", "a.txt"}, true}, {[]string{"link"}, true}, {[]string{"none"}, false}, {nil, false}} {
				got, err := anyPath(root, c.paths)
				require.NoError(t, err)
				assert.Equal(t, c.want, got, c.paths)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("在るか無いか以外の失敗は errRead にする", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"file": "x"})
			_, err := anyPath(root, []string{"file/child"})
			require.ErrorIs(t, err, errRead)
		})
	})
}

func Test_present(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パスか印の在る domain と取り除く道具を残っているものとして返す", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "vendor.yaml")))
			files, err := list(root)
			require.NoError(t, err)
			got, err := present(root, classDomains, files, "")
			require.NoError(t, err)
			assert.Equal(t, []string{"sample", "paid", "vendor", "tool"}, names(got), "vendor はパスが無くても印が残る")
		})

		t.Run("先の無いリンクとして残ったパスも、残っているものとして返す", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			require.NoError(t, os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "paid.yaml")))
			got, err := present(root, classDomains, nil, "")
			require.NoError(t, err)
			assert.Equal(t, []string{"paid", "tool"}, names(got))
		})

		t.Run("消す文書の訳の中の印は解釈しない", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"guide.md": "a\n", "guide.ja.md": "a\n<!-- paid\x3abogus -->\n"})
			ds := []domain{{name: "paid", class: classLicensed, paths: []string{"guide.md"}}}
			got, err := present(root, ds, []string{"guide.md", "guide.ja.md"}, "")
			require.NoError(t, err)
			assert.Equal(t, []string{"paid"}, names(got))
		})

		t.Run("パスも印も無い domain は取り除き済みとして返さない", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"README.md": "a\n<!-- paid:line -->\n"})
			got, err := present(root, classDomains, []string{"README.md"}, "")
			require.NoError(t, err)
			assert.Equal(t, []string{"paid", "tool"}, names(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解釈できない印は errBadMarker にする", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"README.md": "<!-- paid:bogus -->\n"})
			_, err := present(root, classDomains, []string{"README.md"}, "")
			require.ErrorIs(t, err, errBadMarker)
		})

		t.Run("読めないファイルは errRead にする", func(t *testing.T) {
			t.Parallel()
			_, err := present(t.TempDir(), classDomains, []string{"missing.md"}, "")
			require.ErrorIs(t, err, errRead)
		})
	})
}

func Test_parseOnly(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カンマで分け、前後の空白を外す", func(t *testing.T) {
			t.Parallel()
			got, err := parseOnly(" paid ,vendor")
			require.NoError(t, err)
			assert.Equal(t, []string{"paid", "vendor"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の名前は errUnknownOnly にする", func(t *testing.T) {
			t.Parallel()
			for _, v := range []string{"", ",", "paid,", " , vendor"} {
				_, err := parseOnly(v)
				require.ErrorIs(t, err, errUnknownOnly, v)
			}
		})
	})
}

func Test_checkOnly(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("licensed の domain の名前だけなら通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, checkOnly(applyArgs{class: classLicensed, only: []string{"paid", "vendor"}}, classDomains))
			require.NoError(t, checkOnly(applyArgs{}, classDomains))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("licensed でない名前と、--class=sample との併用は errUnknownOnly にする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkOnly(applyArgs{only: []string{"sample"}}, classDomains), errUnknownOnly)
			require.ErrorIs(t, checkOnly(applyArgs{class: classSample, only: []string{"paid"}}, classDomains), errUnknownOnly)
		})
	})
}

func Test_applyArgs_picks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区分と --only の両方に当たる domain だけを選ぶ", func(t *testing.T) {
			t.Parallel()
			assert.True(t, applyArgs{}.picks(classDomains[0]))
			assert.True(t, applyArgs{class: classLicensed}.picks(classDomains[1]))
			assert.False(t, applyArgs{class: classLicensed}.picks(classDomains[0]))
			assert.True(t, applyArgs{only: []string{"vendor"}}.picks(classDomains[2]))
			assert.False(t, applyArgs{only: []string{"vendor"}}.picks(classDomains[1]))
		})
	})
}

func Test_groupByClass(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区分ごとに ds の順のまま分ける", func(t *testing.T) {
			t.Parallel()
			got := groupByClass(append(classDomains, domain{name: "y"}))
			assert.Equal(t, []string{"sample", "y"}, names(got[classSample]))
			assert.Equal(t, []string{"paid", "vendor"}, names(got[classLicensed]))
			assert.Equal(t, []string{"tool"}, names(got[classRemover]))
		})
	})
}

func Test_unallowedHits(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("許しの無い domain の名前だけを返し、当たった許しに印を付ける", func(t *testing.T) {
			t.Parallel()
			ds := []domain{{name: "paid", leftovers: []leftover{{"gen.md", "生成物"}}}, {name: "vendor"}}
			allows := []ownedLeftover{{leftover: ds[0].leftovers[0], owner: 0}}
			got := unallowedHits("gen.md", "paid と vendor", ds, allows)
			assert.Equal(t, []string{"vendor"}, got)
			assert.True(t, allows[0].used)
		})

		t.Run("名前が無ければ空を返し、許しに印を付けない", func(t *testing.T) {
			t.Parallel()
			ds := []domain{{name: "paid", leftovers: []leftover{{"gen.md", "生成物"}}}}
			allows := []ownedLeftover{{leftover: ds[0].leftovers[0], owner: 0}}
			assert.Empty(t, unallowedHits("gen.md", "x", ds, allows))
			assert.False(t, allows[0].used)
		})
	})
}

func Test_remaining(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧の中で残っている domain を返す", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			got, err := remaining(root, classDomains, list, "")
			require.NoError(t, err)
			assert.Equal(t, names(classDomains), names(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を取れなければその誤りを、0件なら errNoFiles を返す", func(t *testing.T) {
			t.Parallel()
			_, err := remaining(t.TempDir(), classDomains, func(string) ([]string, error) { return nil, errListFixture }, "")
			require.ErrorIs(t, err, errListFixture)
			_, err = remaining(t.TempDir(), classDomains, func(string) ([]string, error) { return nil, nil }, "")
			require.ErrorIs(t, err, errNoFiles)
		})
	})
}

func Test_reportSelection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り除く domain を区分とともに書く", func(t *testing.T) {
			t.Parallel()
			var w bytes.Buffer
			reportSelection(&w, classDomains[1:4])
			assert.Equal(t, "取り除く domain: paid（licensed）、vendor（licensed）、tool（remover）\n", w.String())
		})
	})
}

func Test_buildKeeping(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("keep の下は読まず、選んだ名前空間だけを取り除く", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			// keep の下を読めば、選んだ名前空間の解釈できない印で落ちる。
			writeTree(t, root, map[string]string{"tool/main.go": "// paid:bogus\n"})
			p, err := buildKeeping(root, classDomains[1:3], list, []string{"tool"}, []string{"sample", "remover"})
			require.NoError(t, err)
			assert.Equal(t, []string{"paid.yaml", "vendor.yaml"}, p.deletes)
			assert.Equal(t, "a\n<!-- sample:line -->\n<!-- remover:begin -->\n取り除き方\n<!-- remover:end -->\nb\n", p.writes["README.md"])
			assert.NotContains(t, p.writes, "tool/main.go")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り除いた後に残る名前空間の印が壊れれば errBadMarker にする", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			writeTree(t, root, map[string]string{"x.md": "<!-- sample:begin -->\n<!-- paid:begin -->\n<!-- sample:end -->\n<!-- paid:end -->\n"})
			_, err := buildKeeping(root, classDomains[:1], list, []string{"tool"}, []string{"paid"})
			require.ErrorIs(t, err, errBadMarker)
		})

		t.Run("keep を渡さなければ、道具のテストの例の印で errBadMarker にする", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			_, err := buildKeeping(root, classDomains[:1], list, nil, nil)
			require.ErrorIs(t, err, errBadMarker)
		})
	})
}

func Test_runCheck(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残っている domain をすべて取り除く木を照らし、件数を書く", func(t *testing.T) {
			t.Parallel()
			root, list, p := fixturePlan(t)
			writeChecks(t, root, withDerived(t, root, p, treeFixture()))
			deriveAndWrite(t, root, fixtureDomains, p)
			var w bytes.Buffer
			require.NoError(t, runCheck(root, fixtureDomains, func(string) ([]string, error) { return list, nil }, &w))
			assert.Equal(t, "✅ sample-remove check: 印 4 個（2 ファイル）、manifest のパス 3 件、pin の action 2 件を確認しました\n", w.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一方の区分だけを取り除く木に名前が残れば、その木を名指して errLeftover にする", func(t *testing.T) {
			t.Parallel()
			root, list, p := fixturePlan(t)
			writeChecks(t, root, withDerived(t, root, p, treeFixture()))
			ds := []domain{fixtureDomains[0], fixtureDomains[1]}
			ds[0].class = classLicensed
			// scan を licensed にすると、サンプルの印の中に置いた scan の説明は licensed だけを取り除く木に残る。
			writeTree(t, root, map[string]string{"notes.md": "x <!-- scan:line -->\n"})
			list = append(list, "notes.md")
			err := runCheck(root, ds, func(string) ([]string, error) { return list, nil }, &bytes.Buffer{})
			require.ErrorIs(t, err, errLeftover)
			assert.Contains(t, err.Error(), "licensed だけ を取り除く木")
		})

		t.Run("取り除いた後に戻るはずの行が無ければ、その木を名指して errRestored にする", func(t *testing.T) {
			t.Parallel()
			root, list, p := fixturePlan(t)
			writeChecks(t, root, withDerived(t, root, p, treeFixture()))
			ds := slices.Clone(fixtureDomains)
			ds[0].restored = []restoredLine{{"README.md", "戻るはずの行"}}
			err := runCheck(root, ds, func(string) ([]string, error) { return list, nil }, &bytes.Buffer{})
			require.ErrorIs(t, err, errRestored)
			assert.Contains(t, err.Error(), "全部 を取り除く木")
		})

		t.Run("全部を取り除けば戻る行が、一方の区分だけの木で戻らなければ、その木を名指す", func(t *testing.T) {
			t.Parallel()
			root, list, p := fixturePlan(t)
			writeChecks(t, root, withDerived(t, root, p, treeFixture()))
			ds := slices.Clone(fixtureDomains)
			ds[0].class = classLicensed
			ds[1].restored = []restoredLine{{"gate.yaml", "wait"}}
			writeTree(t, root, map[string]string{"gate.yaml": "# scan:replace-begin\ngo\n# scan:replace-with\n# = wait\n# scan:replace-end\n"})
			err := runCheck(root, ds, func(string) ([]string, error) { return append(list, "gate.yaml"), nil }, &bytes.Buffer{})
			require.ErrorIs(t, err, errRestored)
			assert.Contains(t, err.Error(), "sample だけ を取り除く木")
		})
	})
}

func Test_selection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区分を選ばなければ全部と取り除く道具を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"sample", "paid", "vendor", "tool"}, names(selection(classDomains, applyArgs{})))
		})

		t.Run("一方の区分だけなら取り除く道具を残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"sample"}, names(selection(classDomains, applyArgs{class: classSample})))
			assert.Equal(t, []string{"paid", "vendor"}, names(selection(classDomains, applyArgs{class: classLicensed})))
		})

		t.Run("--only は licensed の domain を絞る", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"vendor"}, names(selection(classDomains, applyArgs{class: classLicensed, only: []string{"vendor"}})))
		})

		t.Run("最後に残った区分を選べば取り除く道具も加える", func(t *testing.T) {
			t.Parallel()
			rest := []domain{classDomains[1], classDomains[3]}
			assert.Equal(t, []string{"paid", "tool"}, names(selection(rest, applyArgs{class: classLicensed})))
		})

		t.Run("選んだ区分が取り除き済みなら空を返す", func(t *testing.T) {
			t.Parallel()
			rest := []domain{classDomains[1], classDomains[3]}
			assert.Empty(t, selection(rest, applyArgs{class: classSample}))
		})
	})
}

func Test_scenarios(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全部・区分ごと・licensed の domain ごとの木を、取り除く道具を除いた名前で照らす", func(t *testing.T) {
			t.Parallel()
			got := scenarios(classDomains)
			labels := make([]string, 0, len(got))
			for _, sc := range got {
				labels = append(labels, sc.label)
			}
			assert.Equal(t, []string{"全部", "sample だけ", "licensed だけ", "paid だけ", "vendor だけ"}, labels)
			want := [][2][]string{
				{names(classDomains), names(classDomains)},
				{{"sample"}, {"sample", "tool"}},
				{{"paid", "vendor"}, {"paid", "vendor", "tool"}},
				{{"paid"}, {"paid", "tool"}},
				{{"vendor"}, {"vendor", "tool"}},
			}
			for i, sc := range got {
				assert.Equal(t, want[i][0], names(sc.terms), sc.label+" の terms")
				assert.Equal(t, want[i][1], names(sc.removed), sc.label+" の removed")
			}
		})

		t.Run("一方の区分だけが残る木は全部の木だけを照らす", func(t *testing.T) {
			t.Parallel()
			got := scenarios([]domain{classDomains[0], classDomains[3]})
			require.Len(t, got, 1)
			assert.Equal(t, "全部", got[0].label)
		})
	})
}

func Test_stripAll(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ子の名前空間は、どちらを先に取り除いても同じ内容になる", func(t *testing.T) {
			t.Parallel()
			in := "a\n# sample:begin\nb\n# paid:begin\nc\n# paid:end\n# sample:end\nd\n# paid:line\n"
			got1, n1, err := stripAll(in, []string{"sample", "paid"})
			require.NoError(t, err)
			got2, n2, err := stripAll(in, []string{"paid", "sample"})
			require.NoError(t, err)
			assert.Equal(t, "a\nd\n", got1)
			assert.Equal(t, got1, got2)
			assert.Equal(t, 3, n1, "外側を先に取り除くと、内側の印は区間と一緒に消えて数えない")
			assert.Equal(t, 5, n2)
		})

		t.Run("選ばない名前空間の印は残す", func(t *testing.T) {
			t.Parallel()
			got, n, err := stripAll("a\n# paid:line\n# vendor:line\n", []string{"vendor"})
			require.NoError(t, err)
			assert.Equal(t, "a\n# paid:line\n", got)
			assert.Equal(t, 1, n)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていない begin は markers.ErrUnbalanced にする", func(t *testing.T) {
			t.Parallel()
			_, _, err := stripAll("# paid:begin\n", []string{"paid"})
			require.ErrorIs(t, err, markers.ErrUnbalanced)
		})
	})
}

func Test_runSamplesRemoved(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		apply []string
		want  error
	}{
		"何も取り除いていない木は errSamplesLeft": {nil, errSamplesLeft},
		"道具だけを取り除いた木は errSamplesLeft": {[]string{"--class=licensed"}, errSamplesLeft},
		"サンプルだけを取り除いた木は通す":            {[]string{"--class=sample"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			if c.apply != nil {
				require.NoError(t, run(append([]string{"apply"}, c.apply...), root, classDomains, list, &bytes.Buffer{}))
			}
			require.ErrorIs(t, run([]string{"samples-removed"}, root, classDomains, list, &bytes.Buffer{}), c.want)
		})
	}

	t.Run("サンプルを取り除き、言語を選んでいない木は通す", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		require.ErrorIs(t, run([]string{"samples-removed"}, root, langDomains, listTree(root), &bytes.Buffer{}), errSamplesLeft)
		require.NoError(t, applyLang(root, "--class=sample"))
		require.NoError(t, run([]string{"samples-removed"}, root, langDomains, listTree(root), &bytes.Buffer{}))
	})

	for name, c := range map[string]struct {
		files map[string]string
		want  error
	}{
		"サンプルのパスだけが戻った木は errSamplesLeft": {map[string]string{"sample.txt": "s\n"}, errSamplesLeft},
		"サンプルの印だけが残る木は errSamplesLeft":   {map[string]string{"left.md": "<!-- sample:line -->\n"}, errSamplesLeft},
		"解釈できない印は errBadMarker":          {map[string]string{"bad.md": "<!-- sample:bogus -->\n"}, errBadMarker},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			require.NoError(t, run([]string{"apply", "--class=sample"}, root, classDomains, list, &bytes.Buffer{}))
			writeTree(t, root, c.files)
			require.ErrorIs(t, run([]string{"samples-removed"}, root, classDomains, list, &bytes.Buffer{}), c.want)
		})
	}

	boom := xerrors.New("boom")
	for name, c := range map[string]struct {
		files []string
		err   error
		want  error
	}{
		"ファイルを1件も数えられなければ errNoFiles": {nil, nil, errNoFiles},
		"一覧の取得の失敗はそのまま返す":             {nil, boom, boom},
		"読めないファイルは errRead":           {[]string{"gone.md"}, nil, errRead},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			list := func(string) ([]string, error) { return c.files, c.err }
			require.ErrorIs(t, runSamplesRemoved(t.TempDir(), classDomains, list), c.want)
		})
	}
}

func Test_runRemaining(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct {
			apply []string
			want  string
		}{
			"何も取り除いていない木は、両方の区分のパスを返し、どちらの段も走らせる": {
				nil, "sample_paths=sample.txt\nlicensed_paths=paid.yaml vendor.yaml\nalone=sample licensed\n",
			},
			"サンプルだけを取り除いた木は、最後の区分なので道具の段も走らせない": {
				[]string{"--class=sample"}, "sample_paths=\nlicensed_paths=paid.yaml vendor.yaml\nalone=none\n",
			},
			"道具だけを取り除いた木は、最後の区分なのでサンプルの段も走らせない": {
				[]string{"--class=licensed"}, "sample_paths=sample.txt\nlicensed_paths=\nalone=none\n",
			},
			"道具の1つだけを取り除いた木は、残りの道具のパスを返し、どちらの段も走らせる": {
				[]string{"--class=licensed", "--only=vendor"}, "sample_paths=sample.txt\nlicensed_paths=paid.yaml\nalone=sample licensed\n",
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				root, list := classTree(t)
				if c.apply != nil {
					require.NoError(t, run(append([]string{"apply"}, c.apply...), root, classDomains, list, &bytes.Buffer{}))
				}
				var out bytes.Buffer
				require.NoError(t, run([]string{"remaining"}, root, classDomains, list, &out))
				assert.Equal(t, c.want, out.String())
			})
		}
	})

	t.Run("言語を選んでいなければ、最後の1区分でもその段を走らせる", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		var out bytes.Buffer
		require.NoError(t, run([]string{"remaining"}, root, langDomains, listTree(root), &out))
		assert.Contains(t, out.String(), "alone=sample\n")

		require.NoError(t, applyLang(root, "--class=language", "--lang=both"))
		out.Reset()
		require.NoError(t, run([]string{"remaining"}, root, langDomains, listTree(root), &out))
		assert.Contains(t, out.String(), "alone=none\n", "言語を選ぶと、サンプルが最後の区分になる")
	})

	t.Run("訳の対を持つ文書のパスは、訳も並べる", func(t *testing.T) {
		t.Parallel()
		root, list := classTree(t)
		writeTree(t, root, map[string]string{"guide.md": "g\n", "guide.ja.md": "g\n"})
		ds := append([]domain{{name: "guide", paths: []string{"guide.md"}}}, classDomains...)
		var out bytes.Buffer
		require.NoError(t, run([]string{"remaining"}, root, ds, list, &out))
		assert.Contains(t, out.String(), "sample_paths=guide.md guide.ja.md sample.txt\n")
	})

	t.Run("言語だけが残る木は、どちらの段も走らせずに成功する", func(t *testing.T) {
		t.Parallel()
		root := langTree(t, nil)
		require.NoError(t, applyLang(root, "--class=sample"))
		var out bytes.Buffer
		require.NoError(t, run([]string{"remaining"}, root, langDomains, listTree(root), &out))
		assert.Equal(t, "sample_paths=\nlicensed_paths=\nalone=none\n", out.String())
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り除く道具だけが残る木は errNoRemaining で、何も書かない", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			// 道具の入口は最後の区分と一緒に道具も消すので、手で消した木を作る。
			for _, f := range []string{"sample.txt", "paid.yaml", "vendor.yaml", "README.md"} {
				require.NoError(t, os.Remove(filepath.Join(root, f)))
			}
			var out bytes.Buffer
			require.ErrorIs(t, run([]string{"remaining"}, root, classDomains, list, &out), errNoRemaining)
			assert.Empty(t, out.String())
		})

		boom := xerrors.New("boom")
		for name, c := range map[string]struct {
			list  func(root string) func(string) ([]string, error)
			files map[string]string
			want  error
		}{
			"一覧が0件なら errNoFiles": {func(string) func(string) ([]string, error) { return func(string) ([]string, error) { return nil, nil } }, nil, errNoFiles},
			"一覧の取得の失敗はそのまま返す": {func(string) func(string) ([]string, error) {
				return func(string) ([]string, error) { return nil, boom }
			}, nil, boom},
			"読めないファイルは errRead": {func(string) func(string) ([]string, error) {
				return func(string) ([]string, error) { return []string{"gone.md"}, nil }
			}, nil, errRead},
			"解釈できない印は errBadMarker": {listTree, map[string]string{"bad.md": "<!-- sample:bogus -->\n"}, errBadMarker},
		} {
			t.Run(name+"で、何も書かない", func(t *testing.T) {
				t.Parallel()
				root, _ := classTree(t)
				writeTree(t, root, c.files)
				var out bytes.Buffer
				require.ErrorIs(t, run([]string{"remaining"}, root, classDomains, c.list(root), &out), c.want)
				assert.Empty(t, out.String())
			})
		}

		t.Run("区分のパスが1つだけ欠けた木は errMissingPath", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			ds := append([]domain{{name: "pair", class: classLicensed, paths: []string{"a.yaml", "b.yaml"}}}, classDomains...)
			writeTree(t, root, map[string]string{"a.yaml": "a\n"})
			var out bytes.Buffer
			err := run([]string{"remaining"}, root, ds, list, &out)
			require.ErrorIs(t, err, errMissingPath)
			assert.Contains(t, err.Error(), "b.yaml")
			assert.Empty(t, out.String())
		})

		t.Run("パスを消しても印が残る木は errMissingPath", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "paid.yaml")))
			var out bytes.Buffer
			require.ErrorIs(t, run([]string{"remaining"}, root, classDomains, list, &out), errMissingPath)
			assert.Empty(t, out.String())
		})
	})
}

func Test_run_classes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("licensed だけを取り除くと、サンプルと取り除く道具を残す", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			var out bytes.Buffer
			require.NoError(t, run([]string{"apply", "--class=licensed"}, root, classDomains, list, &out))
			assert.NoFileExists(t, filepath.Join(root, "paid.yaml"))
			assert.NoFileExists(t, filepath.Join(root, "vendor.yaml"))
			assert.FileExists(t, filepath.Join(root, "sample.txt"))
			assert.FileExists(t, filepath.Join(root, "tool/main.go"), "道具のテストの例の印は解釈しない")
			b, err := os.ReadFile(filepath.Join(root, "README.md"))
			require.NoError(t, err)
			assert.Equal(t, "a\n<!-- sample:line -->\n<!-- remover:begin -->\n取り除き方\n<!-- remover:end -->\nb\n", string(b))
		})

		t.Run("残った区分を取り除くと、取り除く道具も消える", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			require.NoError(t, run([]string{"apply", "--class=licensed"}, root, classDomains, list, &bytes.Buffer{}))
			require.NoError(t, run([]string{"apply", "--class=sample"}, root, classDomains, list, &bytes.Buffer{}))
			assert.NoFileExists(t, filepath.Join(root, "sample.txt"))
			assert.NoDirExists(t, filepath.Join(root, "tool"))
			b, err := os.ReadFile(filepath.Join(root, "README.md"))
			require.NoError(t, err)
			assert.Equal(t, "a\nb\n", string(b))
		})

		t.Run("--only で選んだ domain だけを取り除く", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			require.NoError(t, run([]string{"apply", "--class=licensed", "--only=vendor"}, root, classDomains, list, &bytes.Buffer{}))
			assert.FileExists(t, filepath.Join(root, "paid.yaml"))
			assert.NoFileExists(t, filepath.Join(root, "vendor.yaml"))
			b, err := os.ReadFile(filepath.Join(root, "README.md"))
			require.NoError(t, err)
			assert.Equal(t, "a\n<!-- sample:line -->\n<!-- paid:begin -->\npaid の説明\n<!-- paid:end -->\n"+
				"<!-- remover:begin -->\n取り除き方\n<!-- remover:end -->\nb\n", string(b))
		})

		t.Run("先の無いリンクとして残ったパスも消す", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, "paid.yaml")))
			require.NoError(t, os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "paid.yaml")))
			require.NoError(t, run([]string{"apply", "--class=licensed", "--only=paid"}, root, classDomains, list, &bytes.Buffer{}))
			_, err := os.Lstat(filepath.Join(root, "paid.yaml"))
			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("パスを持たないサンプルも、印があれば取り除く", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{pinFile: fixtureLock, "a.md": "a\n<!-- sample:line -->\nb\n"})
			ds := []domain{{name: "marks"}, {name: "tool", class: classRemover, paths: []string{"tool"}}}
			writeTree(t, root, map[string]string{"tool/x.go": "x\n"})
			require.NoError(t, run([]string{"apply", "--class=sample"}, root, ds, listTree(root), &bytes.Buffer{}))
			b, err := os.ReadFile(filepath.Join(root, "a.md"))
			require.NoError(t, err)
			assert.Equal(t, "a\nb\n", string(b))
			var out bytes.Buffer
			require.NoError(t, run([]string{"apply", "--class=sample"}, root, ds, listTree(root), &out))
			assert.Contains(t, out.String(), "取り除くものはありません")
		})

		t.Run("取り除き済みの区分を選べば、何も書かずに成功する", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			require.NoError(t, run([]string{"apply", "--class=licensed"}, root, classDomains, list, &bytes.Buffer{}))
			before, err := os.ReadFile(filepath.Join(root, "README.md"))
			require.NoError(t, err)
			var out bytes.Buffer
			require.NoError(t, run([]string{"apply", "--class=licensed"}, root, classDomains, list, &out))
			assert.Contains(t, out.String(), "取り除くものはありません")
			after, err := os.ReadFile(filepath.Join(root, "README.md"))
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("apply の引数の誤りは何も書かずに返す", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			err := run([]string{"apply", "--class=nothing"}, root, classDomains, list, &bytes.Buffer{})
			require.ErrorIs(t, err, errUnknownClass)
			assert.FileExists(t, filepath.Join(root, "paid.yaml"))
		})

		t.Run("名前空間をまたいで交差する区間は、片方だけを取り除くときに何も書かずに errBadMarker にする", func(t *testing.T) {
			t.Parallel()
			root, list := classTree(t)
			x := "<!-- sample:begin -->\na\n<!-- paid:begin -->\nb\n<!-- sample:end -->\nc\n<!-- paid:end -->\n"
			writeTree(t, root, map[string]string{"x.md": x})
			readme, err := os.ReadFile(filepath.Join(root, "README.md"))
			require.NoError(t, err)
			err = run([]string{"apply", "--class=sample"}, root, classDomains, list, &bytes.Buffer{})
			require.ErrorIs(t, err, errBadMarker)
			assert.FileExists(t, filepath.Join(root, "sample.txt"))
			for f, want := range map[string]string{"x.md": x, "README.md": string(readme)} {
				got, err := os.ReadFile(filepath.Join(root, f))
				require.NoError(t, err)
				assert.Equal(t, want, string(got), f+" を書き換えていない")
			}
		})

		t.Run("ファイルの一覧を取れなければ apply は何も書かずに返す", func(t *testing.T) {
			t.Parallel()
			root, _ := classTree(t)
			err := run([]string{"apply"}, root, classDomains, func(string) ([]string, error) { return nil, errListFixture }, &bytes.Buffer{})
			require.ErrorIs(t, err, errListFixture)
			assert.FileExists(t, filepath.Join(root, "paid.yaml"))
		})

		t.Run("ファイルの一覧が0件なら errNoFiles にする", func(t *testing.T) {
			t.Parallel()
			err := run([]string{"apply"}, t.TempDir(), classDomains, func(string) ([]string, error) { return nil, nil }, &bytes.Buffer{})
			require.ErrorIs(t, err, errNoFiles)
		})
	})
}

func Test_checkLeftovers_sharedAllow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じファイルを許す許しが2つの domain に在れば、どちらも使ったとする", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"gen.md": "paid と vendor の行\n"})
			ds := []domain{
				{name: "paid", leftovers: []leftover{{"gen.md", "生成物"}}},
				{name: "vendor", leftovers: []leftover{{"gen.md", "生成物"}}},
			}
			require.NoError(t, checkLeftovers(root, ds, []string{"gen.md"}, plan{writes: map[string]string{}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの domain の名前の当たりだけでは、許しを使ったことにしない", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"gen.md": "vendor の行\n"})
			ds := []domain{
				{name: "paid", leftovers: []leftover{{"gen.md", "生成物"}}},
				{name: "vendor", leftovers: []leftover{{"gen.md", "生成物"}}},
			}
			err := checkLeftovers(root, ds, []string{"gen.md"}, plan{writes: map[string]string{}})
			require.ErrorIs(t, err, errStaleLeftover)
		})

		t.Run("ほかの domain の許ししか当たらない名前は errLeftover にする", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"gen.md": "paid と vendor の行\n"})
			ds := []domain{{name: "paid", leftovers: []leftover{{"gen.md", "生成物"}}}, {name: "vendor"}}
			err := checkLeftovers(root, ds, []string{"gen.md"}, plan{writes: map[string]string{}})
			require.ErrorIs(t, err, errLeftover)
		})

		t.Run("どのファイルにも当たらない許しは errStaleLeftover にする", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTree(t, root, map[string]string{"gen.md": "paid の行\n", "other.md": "x\n"})
			ds := []domain{{name: "paid", leftovers: []leftover{{"gen.md", "生成物"}, {"none.md", "消えた"}}}}
			err := checkLeftovers(root, ds, []string{"gen.md", "other.md"}, plan{writes: map[string]string{}})
			require.ErrorIs(t, err, errStaleLeftover)
		})
	})
}

func Test_removerPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り除く道具が残るときだけ、そのパスを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"tool"}, removerPaths(classDomains, classDomains[:1]))
			assert.Nil(t, removerPaths(classDomains, classDomains))
		})

		t.Run("残る取り除く道具の文書の訳も、解釈しないパスとして返す", func(t *testing.T) {
			t.Parallel()
			ds := []domain{{name: "paid", class: classLicensed, paths: []string{"paid.yaml"}}, {name: "tool", class: classRemover, paths: []string{"guide.md"}}}
			assert.Equal(t, []string{"guide.md", "guide.ja.md"}, removerPaths(ds, ds[:1]))
		})

		t.Run("残る取り除く道具の workflow と make の入口は、印を解釈するので返さない", func(t *testing.T) {
			t.Parallel()
			ds := []domain{{name: "paid", class: classLicensed}, {name: "tool", class: classRemover, paths: []string{"scripts/tool", ".github/workflows/tool.yaml", ".makefiles/tool.mk"}}}
			assert.Equal(t, []string{"scripts/tool"}, removerPaths(ds, ds[:1]))
		})
	})
}
