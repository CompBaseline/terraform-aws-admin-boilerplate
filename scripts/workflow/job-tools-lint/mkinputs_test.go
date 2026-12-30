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
		"継続の行に分けた入口の環境変数": "other \\\n  gate: export HIDDEN = 1\n",
	} {
		t.Run("paths に無い定義が、"+name+"で検査を変えれば所見を返す", func(t *testing.T) {
			t.Parallel()
			msg, _ := mkMessages(t, mkTree(t, dropped), gateDecl(".makefiles/kept.mk"))
			assert.Contains(t, msg, "dropped.mk")
		})
	}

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

func Test_mkComparer_causes(t *testing.T) {
	t.Parallel()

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

func Test_mkComparer_reached(t *testing.T) {
	t.Parallel()

	t.Run("前提と子の make の入口も返す", func(t *testing.T) {
		t.Parallel()
		got, err := comparerOf(t, "").reached(context.Background(), []makeInvocation{gateMakes()[0].Inv})
		require.NoError(t, err)
		assert.Equal(t, []string{"child", "dep", "gate"}, got)
	})

	t.Run("組のゴールは、その名前と検査の入口の両方を返す", func(t *testing.T) {
		t.Parallel()
		got, err := comparerOf(t, "").reached(context.Background(), []makeInvocation{{Args: []string{"-k", "X=1", "check-set-passed/dep"}}})
		require.NoError(t, err)
		assert.Equal(t, []string{"dep", "check-set-passed/dep"}, got)
	})

	t.Run("入口が無ければ errMkInputs", func(t *testing.T) {
		t.Parallel()
		_, err := comparerOf(t, "").reached(context.Background(), []makeInvocation{{Args: []string{"none"}}})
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
		".DELETE_ON_ERROR:\n":            1,
		"$(foreach t,a,x): export X=1\n": 1,
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			assert.Len(t, hiddenForms("x.mk", src, []string{"gate"}), want)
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
		_, _, err := comparerOf(t, "").check(context.Background(), gateDecl().Checks[0], nil, nil)
		require.ErrorIs(t, err, errMkInputs)
	})
}

func Test_checkMakes(t *testing.T) {
	t.Parallel()

	t.Run("workflow の起動だけを選ぶ", func(t *testing.T) {
		t.Parallel()
		other := stepMake{Point: runPoint{Job: &wfJob{File: ".github/workflows/other.yaml"}}}
		got, err := checkMakes(mkTree(t, ""), "g.yaml", slices.Concat(gateMakes(), []stepMake{other}))
		require.NoError(t, err)
		assert.Len(t, got, 1)
	})

	t.Run("composite action が make を起動すれば errMkInputs", func(t *testing.T) {
		t.Parallel()
		dir := mkTree(t, "")
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".github/actions/a"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".github/actions/a/action.yml"), []byte("runs:\n  steps:\n    - run: make gate\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".github/workflows/g.yaml"), []byte("jobs:\n  j:\n    steps:\n      - run: make gate\n      - uses: ./.github/actions/a\n"), 0o600))
		_, err := checkMakes(dir, "g.yaml", gateMakes())
		require.ErrorIs(t, err, errMkInputs)
	})
}
