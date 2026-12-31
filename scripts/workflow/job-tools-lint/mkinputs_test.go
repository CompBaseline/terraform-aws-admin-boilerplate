package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/makedb"
)

// mkTree は、kept.mk と dropped.mk を読み込む Makefile の木を作ります。kept.mk は入口 gate を持つ。
func mkTree(t *testing.T, dropped string) string {
	t.Helper()
	dir := writeMakefile(t, "MODE_NAME = $(RUNNER_MODE)\ninclude .makefiles/kept.mk\ninclude .makefiles/dropped.mk # 注記\n")
	files := map[string]string{
		".makefiles/kept.mk":        "FLAG ?= base\n.PHONY: gate\ngate: dep\n\t@tool $(FLAG) $(RULE_$(RUNNER_MODE)) cfg/a.json\n\t@$(MAKE) child\n.PHONY: dep child\ndep:\n\t@echo dep\nchild:\n\t@echo child $(CHILD)\n",
		".makefiles/dropped.mk":     dropped,
		".github/workflows/g.yaml":  "on: push\njobs:\n  j:\n    runs-on: x\n    steps:\n      - run: make gate RUNNER_MODE=host\n",
		"cfg/a.json":                "{}\n",
		".github/settings/checks.x": "",
	}
	for p, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
	}
	return dir
}

// appendFile は、dir の下のファイル p の末尾に body を足す。無ければ作る。
func appendFile(t *testing.T, dir, p, body string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(p))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	raw, err := os.ReadFile(full) //nolint:gosec // t.TempDir の下
	if !os.IsNotExist(err) {
		require.NoError(t, err)
	}
	require.NoError(t, os.WriteFile(full, append(raw, body...), 0o600))
}

func gateMakes() []stepMake {
	return []stepMake{{
		Point: runPoint{Job: &wfJob{File: ".github/workflows/g.yaml"}},
		Inv:   makeInvocation{Args: []string{"gate", "RUNNER_MODE=host"}}, Goals: []string{"gate"},
	}}
}

func gateDecl(paths ...string) checksdecl.Decl {
	return checksdecl.Decl{Checks: []checksdecl.Check{{Name: "iac-scan", Workflow: "g.yaml", Paths: append([]string{"Makefile", "cfg/**"}, paths...)}}}
}

func mkMessages(t *testing.T, dir string, d checksdecl.Decl) (string, int) {
	t.Helper()
	fs, n, err := checkMkInputs(context.Background(), testExpander(t, dir), d, gateMakes(), []string{"cfg/a.json"}, t.TempDir())
	require.NoError(t, err)
	msgs := make([]string, 0, len(fs))
	for _, f := range fs {
		msgs = append(msgs, f.Message)
	}
	return strings.Join(msgs, "\n"), n
}

func Test_checkMkInputs(t *testing.T) {
	t.Parallel()

	for name, dropped := range map[string]string{
		"関係の無い入口と変数":       "OTHER = 1\n.PHONY: other\nother: export X = 1\nother:\n\t@echo other\n",
		"関係の無い入口だけの SHELL": "other: SHELL := /bin/bash\nother:\n\t@echo other\n",
	} {
		t.Run("paths に無い定義に、"+name+"が在っても通す", func(t *testing.T) {
			t.Parallel()
			msg, n := mkMessages(t, mkTree(t, dropped), gateDecl(".makefiles/kept.mk"))
			assert.Empty(t, msg)
			assert.Equal(t, 4, n, "gate と子の child を、host と container で比べる")
		})
	}

	for name, dropped := range map[string]string{
		"変数の値":      "FLAG = other\n",
		"型の入口の変数":   "gat%: FLAG = other\n",
		"型の入口の環境変数": "gat%: export HIDDEN = 1\n",
		"eval":      "$(eval FLAG = other)\n",
		"計算した名前の前提": "T = gate\n$(T): extra\nextra:\n\t@echo extra\n",
		"計算した名前の入口の環境変数": "T = gate\n$(T): export HIDDEN = 1\n",
		"環境変数":            "export GOFLAGS = -x\n",
		"値の無い export":     "export UNSET\nUNSET =\n",
		"SHELL":           "SHELL := /bin/bash\n",
		"前提":              "gate: extra\nextra:\n\t@echo extra\n",
		"container だけの変数": "RULE_container = x\n",
		"host だけの変数":      "RULE_host = x\n",
		"条件式の中の変数":        "ifeq ($(MODE_NAME),host)\nFLAG = other\nendif\n",
		"入口の並びで分かれる変数":    "ifeq ($(MAKECMDGOALS),gate)\nFLAG = other\nendif\n",
		"子の make だけが使う変数": "CHILD = x\n",
		"特別な入口":           ".SILENT: gate\n",
		"字下げした特別な入口":      "  .IGNORE: gate\n",
		"計算した名前の特別な入口":    "T = .IGNORE\n$(T): gate\n",
		"入口の並びで分かれる特別な入口": "ifeq ($(MAKECMDGOALS),gate)\n  .IGNORE: gate\nendif\n",
		"入口の並びで分かれる環境変数":  "ifeq ($(MAKECMDGOALS),gate)\nexport HIDDEN = 1\nendif\n",
		"継続の行に分けた入口の環境変数": "other \\\n  gate: export HIDDEN = 1\n",
	} {
		t.Run("paths に無い定義が、"+name+"で検査を変えれば所見を返す", func(t *testing.T) {
			t.Parallel()
			msg, _ := mkMessages(t, mkTree(t, dropped), gateDecl(".makefiles/kept.mk"))
			assert.Contains(t, msg, "dropped.mk")
		})
	}

	t.Run("paths に在る定義が読み込む定義が paths に無ければ所見を返す", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "")
		appendFile(t, dir, ".makefiles/kept.mk", "include .makefiles/inner.mk\n")
		appendFile(t, dir, ".makefiles/inner.mk", "FLAG = other\n")
		msg, _ := mkMessages(t, dir, gateDecl(".makefiles/kept.mk"))
		assert.Contains(t, msg, "kept.mk が読み込む .makefiles/inner.mk")
	})

	t.Run("paths に無い定義の入れ子の定義も、展開に出ない形を見る", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "include .makefiles/inner.mk\n")
		appendFile(t, dir, ".makefiles/inner.mk", "gate: SHELL := /bin/bash\n")
		msg, _ := mkMessages(t, dir, gateDecl(".makefiles/kept.mk"))
		assert.Contains(t, msg, "inner.mk")
	})

	t.Run("検査の組の子の make だけが変わっても所見を返す", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "ifneq ($(filter check-set-passed/tf-test,$(MAKECMDGOALS)),)\nFLAG = other\nendif\n")
		appendFile(t, dir, ".makefiles/kept.mk", "gate: tf-validate-test\ntf-validate-test:\n\t@sh -c 'exec ./tmp/bin/check-set \"$$@\"' check-set run -set $@ -make \"$(MAKE)\"\ncheck-set-passed/%:\n\t@echo $(FLAG) $*\ntf-validate tf-test check-plan-expected:\n\t@true\n")
		msg, _ := mkMessages(t, dir, gateDecl(".makefiles/kept.mk"))
		assert.Contains(t, msg, "check-set-passed/tf-test")
		assert.Contains(t, msg, "dropped.mk")
	})

	t.Run("container だけの失敗の文が変わっても、終了の違いとして所見を返す", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "REASON = other\n")
		appendFile(t, dir, ".makefiles/kept.mk", "RULE_container = $(error stop $(REASON))\n")
		msg, _ := mkMessages(t, dir, gateDecl(".makefiles/kept.mk"))
		assert.Contains(t, msg, "終了が違います")
		assert.Contains(t, msg, "dropped.mk")
	})

	t.Run("展開が名指すファイルが paths に無ければ、make の定義の全体を持つ検査でも所見を返す", func(t *testing.T) {
		t.Parallel()
		d := gateDecl(".makefiles/**")
		d.Checks[0].Paths = []string{"Makefile", ".makefiles/**"}
		msg, n := mkMessages(t, mkTree(t, ""), d)
		assert.Contains(t, msg, "cfg/a.json")
		assert.Zero(t, n)
	})

	t.Run("絞らない検査は見ない", func(t *testing.T) {
		t.Parallel()
		msg, n := mkMessages(t, mkTree(t, "FLAG = other\n"), checksdecl.Decl{Checks: []checksdecl.Check{{Name: "go-lint", Workflow: "none.yaml"}}})
		assert.Empty(t, msg)
		assert.Zero(t, n)
	})
}

func Test_checkMkInputs_broken(t *testing.T) {
	t.Parallel()

	t.Run("paths に無い定義で make が読めなくなれば、比べずに失敗する", func(t *testing.T) {
		t.Parallel()
		_, _, err := checkMkInputs(context.Background(), testExpander(t, mkTree(t, "$(error broken)\n")), gateDecl(".makefiles/kept.mk"), gateMakes(), []string{"cfg/a.json"}, t.TempDir())
		require.ErrorIs(t, err, errExpand)
	})
}

func Test_newMkComparer(t *testing.T) {
	t.Parallel()

	t.Run("include を読む順に返す", func(t *testing.T) {
		t.Parallel()
		c, err := newMkComparer(testExpander(t, mkTree(t, "")), t.TempDir())
		require.NoError(t, err)
		assert.Equal(t, []string{".makefiles/kept.mk", ".makefiles/dropped.mk"}, c.mks)
	})

	for name, src := range map[string]string{
		"include が無い":     "a:\n",
		"計算した include":    "include .makefiles/a.mk\ninclude $(X)\n",
		"読めなくてよい include": "include .makefiles/a.mk\n-include .makefiles/b.mk\n",
		"2つを並べた include":  "include .makefiles/a.mk .makefiles/b.mk\n",
	} {
		t.Run(name+"なら errMkInputs", func(t *testing.T) {
			t.Parallel()
			_, err := newMkComparer(testExpander(t, writeMakefile(t, src)), t.TempDir())
			require.ErrorIs(t, err, errMkInputs)
		})
	}
}

func Test_mkComparer_without(t *testing.T) {
	t.Parallel()

	t.Run("除く定義の include だけを空の行にし、行の数を保つ", func(t *testing.T) {
		t.Parallel()
		c := &mkComparer{dir: t.TempDir(), makefile: []string{"include .makefiles/a.mk", "include .makefiles/b.mk", "X = 1"}}
		p, err := c.without("n", []string{".makefiles/a.mk"})
		require.NoError(t, err)
		raw, err := os.ReadFile(p) //nolint:gosec // t.TempDir の下
		require.NoError(t, err)
		assert.Equal(t, "\ninclude .makefiles/b.mk\nX = 1"+probeRule, string(raw))
	})
}

func comparerOf(t *testing.T, dropped string) *mkComparer {
	t.Helper()
	c, err := newMkComparer(testExpander(t, mkTree(t, dropped)), t.TempDir())
	require.NoError(t, err)
	return c
}

func Test_mkComparer_expandWith(t *testing.T) {
	t.Parallel()

	t.Run("失敗の文の中の一時のパスを Makefile に戻す", func(t *testing.T) {
		t.Parallel()
		c := comparerOf(t, "")
		p := filepath.Join(c.dir, "bad")
		require.NoError(t, os.WriteFile(p, []byte("\n$(error broken)\n"), 0o600))
		x, err := c.expandWith(context.Background(), p, gateMakes()[0].Inv)
		require.NoError(t, err)
		assert.Contains(t, x.Failure, "Makefile:2: *** broken")
		assert.NotContains(t, x.Failure, c.dir)
	})
}

func Test_modes(t *testing.T) {
	t.Parallel()

	t.Run("RUNNER_MODE を、host と container の両方に置き換える", func(t *testing.T) {
		t.Parallel()
		got := modes(makeInvocation{Args: []string{"a", "RUNNER_MODE=host", "X=1"}, Env: map[string]string{"E": "1"}})
		require.Len(t, got, 2)
		assert.Equal(t, []string{"a", "X=1", "RUNNER_MODE=host"}, got[0].Args)
		assert.Equal(t, []string{"a", "X=1", "RUNNER_MODE=container"}, got[1].Args)
		assert.Equal(t, map[string]string{"E": "1"}, got[1].Env)
	})
}

func Test_diffExpansion(t *testing.T) {
	t.Parallel()
	base := expansion{Lines: []string{"a"}, Records: []string{"r"}}

	for name, tc := range map[string]struct {
		other expansion
		want  string
	}{
		"同じ":   {expansion{Lines: []string{"a"}, Records: []string{"r"}}, ""},
		"終了":   {expansion{Lines: []string{"a"}, Records: []string{"r"}, Failure: "x"}, "終了が違います"},
		"行":    {expansion{Lines: []string{"b"}, Records: []string{"r"}}, "recipe の行が違います"},
		"記録の数": {expansion{Lines: []string{"a"}}, "SHELL に渡るコマンドか環境変数が違います"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := diffExpansion(base, tc.other)
			if tc.want == "" {
				assert.Empty(t, got)
				return
			}
			assert.Contains(t, got, tc.want)
		})
	}
}

func Test_firstDiff(t *testing.T) {
	t.Parallel()

	t.Run("複数行の要素は、違う行だけを返す", func(t *testing.T) {
		t.Parallel()
		l, r, ok := firstDiff([]string{"x", "A=1\nB=2"}, []string{"x", "A=1\nB=3"})
		assert.True(t, ok)
		assert.Equal(t, []string{"B=2", "B=3"}, []string{l, r})
	})

	t.Run("空の要素が1つ多いだけでも違いにする", func(t *testing.T) {
		t.Parallel()
		_, _, ok := firstDiff([]string{"x", ""}, []string{"x"})
		assert.True(t, ok)
		_, _, ok = firstDiff([]string{"x"}, []string{"x"})
		assert.False(t, ok)
	})
}

func Test_mkComparer_compare(t *testing.T) {
	t.Parallel()

	t.Run("違いに、起動と原因の定義を添える", func(t *testing.T) {
		t.Parallel()
		got, err := comparerOf(t, "FLAG = other\n").compare(context.Background(), "n", []string{".makefiles/dropped.mk"}, []makeInvocation{gateMakes()[0].Inv})
		require.NoError(t, err)
		assert.Contains(t, got, "make gate RUNNER_MODE=host")
		assert.Contains(t, got, "単独で違いを起こす定義: .makefiles/dropped.mk")
	})
}

func Test_mkComparer_diff(t *testing.T) {
	t.Parallel()

	t.Run("環境変数だけの違いも返す", func(t *testing.T) {
		t.Parallel()
		c := comparerOf(t, "export HIDDEN = 1\n")
		full, err := c.without("full", nil)
		require.NoError(t, err)
		reduced, err := c.without("r", []string{".makefiles/dropped.mk"})
		require.NoError(t, err)
		got, err := c.diff(context.Background(), full, reduced, gateMakes()[0].Inv)
		require.NoError(t, err)
		assert.Contains(t, got, "HIDDEN=1")
	})
}

func Test_mkComparer_diff_explicitGoals(t *testing.T) {
	t.Parallel()

	t.Run("起動が MAKECMDGOALS を渡せば、その値で環境変数を比べる", func(t *testing.T) {
		t.Parallel()
		c := comparerOf(t, "ifeq ($(MAKECMDGOALS),alternate)\nexport HIDDEN = 1\nendif\n")
		full, err := c.without("full", nil)
		require.NoError(t, err)
		reduced, err := c.without("r", []string{".makefiles/dropped.mk"})
		require.NoError(t, err)
		got, err := c.diff(context.Background(), full, reduced, makeInvocation{Args: []string{"gate", "MAKECMDGOALS=alternate"}})
		require.NoError(t, err)
		assert.Contains(t, got, "HIDDEN=1")
	})
}

func Test_mkComparer_causes(t *testing.T) {
	t.Parallel()

	t.Run("除く並びが違う検査を続けて見ても、原因の定義を取り違えない", func(t *testing.T) {
		t.Parallel()
		c := comparerOf(t, "FLAG = other\n")
		full, err := c.without("full", nil)
		require.NoError(t, err)
		for _, drop := range [][]string{{".makefiles/dropped.mk"}, {".makefiles/none.mk", ".makefiles/dropped.mk"}} {
			got, err := c.causes(context.Background(), full, drop, gateMakes()[0].Inv)
			require.NoError(t, err)
			assert.Equal(t, ".makefiles/dropped.mk", got)
		}
	})

	t.Run("1つだけ除いても変わらなければ、組み合わせと書く", func(t *testing.T) {
		t.Parallel()
		c := comparerOf(t, "")
		full, err := c.without("full", nil)
		require.NoError(t, err)
		got, err := c.causes(context.Background(), full, []string{".makefiles/dropped.mk"}, gateMakes()[0].Inv)
		require.NoError(t, err)
		assert.Contains(t, got, "組み合わせ")
	})
}

func Test_includes(t *testing.T) {
	t.Parallel()

	t.Run("recipe の中の include の字は読まず、読む順に返す", func(t *testing.T) {
		t.Parallel()
		got, err := includes("x.mk", "# include x\ninclude .makefiles/b.mk\na:\n\tinclude x\ninclude .makefiles/a.mk\n")
		require.NoError(t, err)
		assert.Equal(t, []string{".makefiles/b.mk", ".makefiles/a.mk"}, got)
	})

	for _, src := range []string{"$(eval include .makefiles/a.mk)\n", "define X\n# $(eval include a.mk)\nendef\n", "a:\n\t$(eval include a.mk)\n", "  include $(X)\n", "include \\\n  .makefiles/a.mk\n", "sinclude .makefiles/a.mk\n"} {
		t.Run(src+" は errMkInputs", func(t *testing.T) {
			t.Parallel()
			_, err := includes("x.mk", src)
			require.ErrorIs(t, err, errMkInputs)
		})
	}
}

func Test_mkComparer_nested(t *testing.T) {
	t.Parallel()

	t.Run("入れ子の入れ子も、環が在っても1回ずつ返す", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "include .makefiles/a.mk\n")
		appendFile(t, dir, ".makefiles/a.mk", "include .makefiles/b.mk\n")
		appendFile(t, dir, ".makefiles/b.mk", "include .makefiles/a.mk\n")
		c, err := newMkComparer(testExpander(t, dir), t.TempDir())
		require.NoError(t, err)
		got, err := c.nested()
		require.NoError(t, err)
		assert.Equal(t, []nestedInclude{
			{".makefiles/dropped.mk", ".makefiles/a.mk"}, {".makefiles/a.mk", ".makefiles/b.mk"}, {".makefiles/b.mk", ".makefiles/a.mk"},
		}, got)
	})

	t.Run("読み込む定義が無ければ errMkInputs", func(t *testing.T) {
		t.Parallel()
		_, err := comparerOf(t, "include .makefiles/none.mk\n").nested()
		require.ErrorIs(t, err, errMkInputs)
	})
}

func Test_splitNested(t *testing.T) {
	t.Parallel()

	t.Run("paths に無い定義を、読み込む側が paths に在るかで分ける", func(t *testing.T) {
		t.Parallel()
		kept, dropped := splitNested([]string{"a.mk", "in.mk"}, []nestedInclude{{"a.mk", "in.mk"}, {"a.mk", "x.mk"}, {"b.mk", "y.mk"}, {"c.mk", "y.mk"}})
		assert.Equal(t, []string{"a.mk が読み込む x.mk が paths にありません"}, kept)
		assert.Equal(t, []string{"y.mk"}, dropped)
	})
}

func Test_goalsOf(t *testing.T) {
	t.Parallel()

	t.Run("option と代入を除く", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a", "b"}, goalsOf(makeInvocation{Args: []string{"-k", "a", "X=1", "b"}}))
	})
}

func Test_mkComparer_readDB(t *testing.T) {
	t.Parallel()

	t.Run("除いた定義の入口を持たない", func(t *testing.T) {
		t.Parallel()
		c := comparerOf(t, "other:\n\t@echo other\n")
		full, err := c.readDB(context.Background(), "full", nil)
		require.NoError(t, err)
		assert.Contains(t, full.Rules, "other")
		reduced, err := c.readDB(context.Background(), "r", []string{".makefiles/dropped.mk"})
		require.NoError(t, err)
		assert.NotContains(t, reduced.Rules, "other")
		assert.Contains(t, reduced.Rules, "gate")
	})
}

func Test_specialDiff(t *testing.T) {
	t.Parallel()

	db := func(rules map[string][]string) makedb.DB {
		out := makedb.DB{Rules: map[string]makedb.Rule{}}
		for n, deps := range rules {
			out.Rules[n] = makedb.Rule{Deps: deps}
		}
		return out
	}

	t.Run("前提の無い特別な入口が在るだけでも違いにする", func(t *testing.T) {
		t.Parallel()
		got := specialDiff(db(map[string][]string{".IGNORE": nil}), db(nil), nil)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], ".IGNORE")
	})

	t.Run(".PHONY は、辿れる入口の違いだけを返す", func(t *testing.T) {
		t.Parallel()
		full := db(map[string][]string{".PHONY": {"b", "a"}, "x": {"y"}})
		assert.Empty(t, specialDiff(full, db(map[string][]string{".PHONY": {"a"}}), []string{"a"}))
		assert.Len(t, specialDiff(full, db(map[string][]string{".PHONY": {"a"}}), []string{"a", "b"}), 1)
	})
}

func Test_causeName(t *testing.T) {
	t.Parallel()

	t.Run("定義ごとに違う、1つのディレクトリの名前にする", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "without-.makefiles_a_b.mk", causeName(".makefiles/a/b.mk"))
	})
}

func Test_mkComparer_hidden(t *testing.T) {
	t.Parallel()

	t.Run("読む定義が無ければ errMkInputs", func(t *testing.T) {
		t.Parallel()
		_, err := comparerOf(t, "").hidden(context.Background(), gateDecl(".makefiles/kept.mk").Checks[0], []string{".makefiles/none.mk"}, []makeInvocation{gateMakes()[0].Inv})
		require.ErrorIs(t, err, errMkInputs)
	})
}

func Test_mkComparer_compareSpecial(t *testing.T) {
	t.Parallel()

	t.Run("違いに、原因の定義だけを添える", func(t *testing.T) {
		t.Parallel()
		c := comparerOf(t, ".SILENT: gate\n")
		full, err := c.readDB(context.Background(), "full", nil)
		require.NoError(t, err)
		got, err := c.compareSpecial(context.Background(), "n", full, []string{".makefiles/dropped.mk"}, []string{"gate"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "単独で違いを起こす定義: .makefiles/dropped.mk")
		got, err = c.compareSpecial(context.Background(), "n", full, nil, []string{"gate"})
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

// treeDB は、mkTree の木のデータベースを返す。
func treeDB(t *testing.T) makedb.DB {
	t.Helper()
	db, err := comparerOf(t, "").readDB(context.Background(), "full", nil)
	require.NoError(t, err)
	return db
}

func Test_reached(t *testing.T) {
	t.Parallel()

	t.Run("前提と子の make の入口も返す", func(t *testing.T) {
		t.Parallel()
		got, err := reached(treeDB(t), []makeInvocation{gateMakes()[0].Inv})
		require.NoError(t, err)
		assert.Equal(t, []string{"child", "dep", "gate"}, got)
	})

	t.Run("組のゴールは、その名前と検査の入口の両方を返す", func(t *testing.T) {
		t.Parallel()
		got, err := reached(treeDB(t), []makeInvocation{{Args: []string{"-k", "X=1", "check-set-passed/dep"}}})
		require.NoError(t, err)
		assert.Equal(t, []string{"dep", "check-set-passed/dep"}, got)
	})

	t.Run("入口が無ければ errMkInputs", func(t *testing.T) {
		t.Parallel()
		_, err := reached(treeDB(t), []makeInvocation{{Args: []string{"none"}}})
		require.ErrorIs(t, err, errMkInputs)
	})
}

func Test_hiddenForms(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]int{
		"SHELL = x\n":                    1,
		"export SHELL := x\n":            1,
		".SHELLFLAGS = -c\n":             1,
		"MY_SHELL = x\n":                 0,
		"other: SHELL := x\n":            0,
		"gate: SHELL := x\n":             1,
		"gate: X = 1\n":                  1,
		"a gate: X = 1\n":                1,
		"gate: dep\n":                    0,
		"\tSHELL=x run\n":                0,
		"# SHELL = x\n":                  0,
		".PHONY: gate\n":                 0,
		"$(foreach t,a,x): export X=1\n": 1,
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			assert.Len(t, hiddenForms("x.mk", src, []string{"gate"}), want)
		})
	}
}

func Test_definesSpecial(t *testing.T) {
	t.Parallel()

	for l, want := range map[string]bool{
		".IGNORE: gate": true, "  .IGNORE : gate": true, ".SILENT .IGNORE:": true, ".DELETE_ON_ERROR:": true,
		".PHONY: gate": false, "gate: dep": false, ".IGNORE := x": false, "X = .IGNORE: gate": false,
	} {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, definesSpecial(l))
		})
	}
}

func Test_joinContinued(t *testing.T) {
	t.Parallel()

	t.Run("継続を前の行につなぎ、行の位置を保つ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a  b  c", "", "", "d"}, joinContinued("a \\\n  b \\\n  c\nd"))
	})
}

func Test_touches(t *testing.T) {
	t.Parallel()

	for targets, want := range map[string]string{
		"x gate": "gate", "ga%": "ga%", "%te": "%te", "gate%": "", "other": "", "$(T)": "$(T)", "%": "%",
	} {
		t.Run(targets, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, touches(targets, []string{"gate"}))
		})
	}
}

func Test_mkComparer_check(t *testing.T) {
	t.Parallel()

	t.Run("workflow に make の起動が無ければ errMkInputs", func(t *testing.T) {
		t.Parallel()
		_, _, err := comparerOf(t, "").check(context.Background(), checksdecl.Decl{}, checksdecl.MkUnit{Check: gateDecl().Checks[0]}, nil, nil)
		require.ErrorIs(t, err, errMkInputs)
	})
}

func Test_checkMakes(t *testing.T) {
	t.Parallel()

	t.Run("workflow の起動だけを選ぶ", func(t *testing.T) {
		t.Parallel()
		other := stepMake{Point: runPoint{Job: &wfJob{File: ".github/workflows/other.yaml"}}}
		got, err := checkMakes(mkTree(t, ""), checksdecl.Decl{}, checksdecl.MkUnit{Check: gateDecl().Checks[0]}, slices.Concat(gateMakes(), []stepMake{other}))
		require.NoError(t, err)
		assert.Len(t, got, 1)
	})

	t.Run("部分では、その部分を選ぶ if: の step の起動だけを選ぶ", func(t *testing.T) {
		t.Parallel()
		mine, other := gateMakes()[0], gateMakes()[0]
		part := checksdecl.PartRef("g", "p")
		mine.Point.Step = &wfStep{If: "contains(x, '" + part + "')"}
		other.Point.Step = &wfStep{If: "contains(x, '" + part + "2')"}
		unit := checksdecl.MkUnit{Check: gateDecl().Checks[0], Part: part}
		got, err := checkMakes(mkTree(t, ""), checksdecl.Decl{}, unit, []stepMake{other, mine})
		require.NoError(t, err)
		assert.Equal(t, []stepMake{mine}, got)

		_, err = checkMakes(mkTree(t, ""), checksdecl.Decl{}, unit, []stepMake{other})
		require.ErrorIs(t, err, errMkInputs, "ほかの部分の起動しか無い")
	})

	t.Run("再利用の workflow の起動も選ぶ", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "")
		appendFile(t, dir, ".github/workflows/g.yaml", "  k:\n    uses: ./.github/workflows/inner.yaml\n")
		appendFile(t, dir, ".github/workflows/inner.yaml", "jobs:\n  j:\n    steps:\n      - run: make child\n")
		at := func(f string) stepMake { return stepMake{Point: runPoint{Job: &wfJob{File: ".github/workflows/" + f}}} }
		got, err := checkMakes(dir, checksdecl.Decl{}, checksdecl.MkUnit{Check: gateDecl().Checks[0]}, []stepMake{at("g.yaml"), at("inner.yaml"), at("other.yaml")})
		require.NoError(t, err)
		assert.Equal(t, []stepMake{at("g.yaml"), at("inner.yaml")}, got)
	})

	t.Run("plan の検査は、前に走る job の起動も選び、ほかの plan の起動は選ばない", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "")
		appendFile(t, dir, ".github/workflows/plan-gate.yaml", "jobs:\n  j:\n    steps:\n      - run: make child\n  g:\n    uses: ./.github/workflows/g.yaml\n  o:\n    uses: ./.github/workflows/other.yaml\n")
		at := func(f string) stepMake { return stepMake{Point: runPoint{Job: &wfJob{File: ".github/workflows/" + f}}} }
		ck := checksdecl.Check{Name: "p", Workflow: "g.yaml", PlanEnv: "dev"}
		d := checksdecl.Decl{Checks: []checksdecl.Check{ck, {Name: "o", Workflow: "other.yaml", PlanEnv: "stg"}}}
		got, err := checkMakes(dir, d, checksdecl.MkUnit{Check: ck}, []stepMake{at("g.yaml"), at("plan-gate.yaml"), at("other.yaml")})
		require.NoError(t, err)
		assert.Equal(t, []stepMake{at("g.yaml"), at("plan-gate.yaml")}, got)
	})

	t.Run("composite action が make を起動すれば errMkInputs", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "")
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".github/actions/a"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".github/actions/a/action.yml"), []byte("runs:\n  steps:\n    - run: make gate\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".github/workflows/g.yaml"), []byte("jobs:\n  j:\n    steps:\n      - run: make gate\n      - uses: ./.github/actions/a\n"), 0o600))
		_, err := checkMakes(dir, checksdecl.Decl{}, checksdecl.MkUnit{Check: gateDecl().Checks[0]}, gateMakes())
		require.ErrorIs(t, err, errMkInputs)
	})
}
