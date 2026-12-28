package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

// compareRepo は、宣言 base の木から分かれ、head と merge commit m の木の宣言が tree になる偽の git を返す。空の宣言は、ファイルが
// 無いことを表す。
func compareRepo(base, tree string) gitReader {
	f := repoOf(base, nil)
	for rev, decl := range map[string]string{"base": base, "head": tree, "m": tree} {
		f.trees[rev] = map[string]string{}
		if decl != "" {
			f.trees[rev][checksdecl.File] = decl
		}
	}
	g := f.reader()
	g.parents = func(rev string) ([]string, error) {
		if rev != "m" {
			return nil, xerrors.Wrapf(errGit, "親を読む版 %s", rev)
		}
		return []string{"base", "head"}, nil
	}
	return g
}

func Test_runCompare(t *testing.T) {
	t.Parallel()
	const (
		kept     = `{"name": "kept", "workflow": "kept.yaml", "paths": [], "scope": "tree", "required": true}`
		check    = `{"name": "c", "workflow": "c.yaml", "paths": ["a/**"], "scope": "tree", "required": true}`
		optional = `{"name": "c", "workflow": "c.yaml", "paths": ["a/**"], "scope": "tree", "required": false}`
		marked   = `{"name": "c", "workflow": "c.yaml", "paths": ["a/**"], "scope": "tree", "required": true, "removable": "使わない"}`
		handed   = `{"name": "c", "workflow": "c.yaml", "paths": ["a/**"], "scope": "tree", "required": true, "removable": "束ねる", "successor": "next"}`
		narrow   = `{"name": "next", "workflow": "next.yaml", "paths": ["b/**"], "scope": "tree", "required": true}`
		wide     = `{"name": "next", "workflow": "next.yaml", "paths": [], "scope": "tree", "required": true}`
	)
	decl := func(checks ...string) string { return `{"checks": [` + strings.Join(checks, ",") + `]}` }
	compare := func(t *testing.T, g gitReader, args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(append([]string{"compare", "--merge", "m", "--head", "head"}, args...), g, func(string) string { return "" }, &out)
		return out.String(), err
	}

	for name, c := range map[string]struct {
		base, tree string
		want       error
		says       string
	}{
		"宣言が同じなら通る":                     {decl(kept, check), decl(kept, check), nil, "2 件"},
		"検査を足すだけなら通る":                   {decl(kept), decl(kept, check), nil, "1 件"},
		"印の無い検査を外せば落ちる":                 {decl(kept, check), decl(kept), errRemoved, "c（removable を足す"},
		"印の無い必須の検査を必須でなくすれば落ちる":         {decl(kept, check), decl(kept, optional), errWeakened, "c（removable を足す"},
		"同じ Pull Request で印を足しても落ちる":    {decl(kept, check), decl(kept, strings.Replace(marked, `"required": true`, `"required": false`, 1)), errWeakened, "c（removable を足す"},
		"印の在る検査を外せば、名指して通る":             {decl(kept, marked), decl(kept), nil, "検査 c を外します（base の宣言の理由: 使わない）"},
		"印の在る検査を必須でなくすれば、名指して通る":        {decl(kept, marked), decl(kept, optional), nil, "検査 c を必須でなくします（base の宣言の理由: 使わない）"},
		"必須でない検査を必須にするのは通る":             {decl(kept, optional), decl(kept, check), nil, "2 件"},
		"引き継ぐ検査が狭ければ落ちる":                {decl(kept, handed), decl(kept, narrow), errHandover, "c → next: paths に a/** が無い"},
		"必須でなくす検査も、引き継ぐ検査が狭ければ落ちる":      {decl(kept, handed), decl(kept, optional, narrow), errHandover, "c → next: paths に a/** が無い"},
		"必須でなくす検査を、引き継ぐ検査が覆えば通る":        {decl(kept, handed), decl(kept, optional, wide), nil, "検査 c を必須でなくします"},
		"merge の結果の宣言が無ければ落ちる":          {decl(kept), "", errGit, ""},
		"merge の結果の宣言の JSON が壊れていれば落ちる": {decl(kept), `{"checks": [`, checksdecl.ErrDecl, ""},
		"merge の結果の宣言に知らないキーが在れば落ちる":    {decl(kept), decl(strings.Replace(kept, `"scope"`, `"unknown": 1, "scope"`, 1)), checksdecl.ErrDecl, ""},
		"merge の結果の宣言に検査が無ければ落ちる":       {decl(kept), decl(), checksdecl.ErrNoChecks, ""},
		"base の宣言に検査が無ければ落ちる":           {decl(), decl(kept), checksdecl.ErrNoChecks, ""},
		"base の宣言の JSON が壊れていれば落ちる":     {"x", decl(kept), checksdecl.ErrDecl, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := compare(t, compareRepo(c.base, c.tree))
			require.ErrorIs(t, err, c.want, out)
			assert.Contains(t, out, c.says)
		})
	}

	t.Run("引き継ぐ検査が無ければ、必須でなくすだけでも落ちる", func(t *testing.T) {
		t.Parallel()
		out, err := compare(t, compareRepo(decl(kept, handed), decl(kept, optional)))
		require.ErrorIs(t, err, errHandover)
		assert.Contains(t, out, "c → next: 宣言に無い")
	})

	t.Run("base の宣言が無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		_, err := compare(t, compareRepo("", decl(kept)))
		require.ErrorIs(t, err, errGit)
		assert.Contains(t, err.Error(), "base の宣言")
	})

	t.Run("通ったときも、検査の結果を読んでいないことと確かめ方を書く", func(t *testing.T) {
		t.Parallel()
		summary := filepath.Join(t.TempDir(), "summary.md")
		out, err := compare(t, compareRepo(decl(kept), decl(kept)), "--summary", summary)
		require.NoError(t, err)
		got, readErr := os.ReadFile(summary)
		require.NoError(t, readErr)
		assert.Equal(t, out, string(got))
		assert.Contains(t, out, "検査の結果は読んでいません。merge の前に `make ci-verdict PR=<番号>` で確かめてください")
	})

	// head の木は、分岐の後に base が足した検査を持たない。
	t.Run("比べる先は、head でなく merge の結果の木", func(t *testing.T) {
		t.Parallel()
		dir, _, merge, head := mergeRepo(t)
		var out bytes.Buffer
		require.NoError(t, run([]string{"compare", "--merge", merge, "--head", head}, hostGit(dir), func(string) string { return "" }, &out), out.String())
	})

	t.Run("判定を summary へも書き、検査の結果を読んでいないことを述べる", func(t *testing.T) {
		t.Parallel()
		summary := filepath.Join(t.TempDir(), "summary.md")
		out, err := compare(t, compareRepo(decl(kept, check), decl(kept)), "--summary", summary)
		require.ErrorIs(t, err, errRemoved)
		got, readErr := os.ReadFile(summary)
		require.NoError(t, readErr)
		assert.Equal(t, out, string(got))
		assert.Contains(t, out, "❌")
		assert.Contains(t, out, "検査の結果は読んでいません")
	})

	t.Run("summary に書けなければ落ちる", func(t *testing.T) {
		t.Parallel()
		_, err := compare(t, compareRepo(decl(kept), decl(kept)), "--summary", filepath.Join(t.TempDir(), "none", "s.md"))
		require.ErrorIs(t, err, errWrite)
	})

	t.Run("merge commit の第2の親が head でなければ落ちる", func(t *testing.T) {
		t.Parallel()
		g := compareRepo(decl(kept), decl(kept))
		g.parents = func(string) ([]string, error) { return []string{"base", "old"}, nil }
		_, err := compare(t, g)
		require.ErrorIs(t, err, errMerge)
	})

	for name, args := range map[string][]string{
		"--merge が無い":    {"compare", "--head", "head"},
		"--head が無い":     {"compare", "--merge", "m"},
		"--decl-rev を渡す": {"compare", "--merge", "m", "--head", "head", "--decl-rev", "x"},
		"--base を渡す":     {"compare", "--merge", "m", "--head", "head", "--base", "x"},
		"--base-ref を渡す": {"compare", "--merge", "m", "--head", "head", "--base-ref", "x"},
		"--event を渡す":    {"compare", "--merge", "m", "--head", "head", "--event", "x"},
		"--ref を渡す":      {"compare", "--merge", "m", "--head", "head", "--ref", "x"},
		"--output を渡す":   {"compare", "--merge", "m", "--head", "head", "--output", "x"},
		"--pr を渡す":       {"compare", "--merge", "m", "--head", "head", "--pr", "1"},
		"flag でない引数を渡す":  {"compare", "--merge", "m", "--head", "head", "x"},
	} {
		t.Run(name+"なら使い方の誤り", func(t *testing.T) {
			t.Parallel()
			g := compareRepo(decl(kept), decl(kept))
			require.ErrorIs(t, run(args, g, func(string) string { return "" }, &bytes.Buffer{}), errUsage)
		})
	}
}

func Test_judgeWeakened(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	base := checksdecl.Decl{Checks: []checksdecl.Check{
		{Name: "a", Required: &yes}, {Name: "b", Required: &yes}, {Name: "gone", Required: &yes},
		{Name: "m", Required: &yes, Removable: "理由"}, {Name: "free", Required: &no},
	}}
	tree := checksdecl.Decl{Checks: []checksdecl.Check{
		{Name: "a", Required: &no}, {Name: "b", Required: &no}, {Name: "m", Required: &no}, {Name: "free", Required: &no},
	}}
	notes, err := judgeWeakened(base, tree)
	require.ErrorIs(t, err, errWeakened)
	assert.Contains(t, err.Error(), "a, b")
	assert.NotContains(t, err.Error(), "gone", "外した検査は judgeRemoved が受け持つ")
	assert.Equal(t, []string{"⚠️ この Pull Request は検査 m を必須でなくします（base の宣言の理由: 理由）"}, notes)
}

func Test_readBoth(t *testing.T) {
	t.Parallel()
	const one, two = `{"checks": [{"name": "one", "workflow": "one.yaml", "paths": [], "scope": "tree", "required": true}]}`,
		`{"checks": [{"name": "two", "workflow": "two.yaml", "paths": [], "scope": "tree", "required": true}]}`
	from, tree, err := readBoth(compareRepo(one, two), "base", "m")
	require.NoError(t, err)
	assert.Equal(t, "one", from.Checks[0].Name)
	assert.Equal(t, "two", tree.Checks[0].Name)

	_, _, err = readBoth(compareRepo("x", two), "base", "m")
	require.ErrorIs(t, err, checksdecl.ErrDecl)
	assert.Contains(t, err.Error(), "base の宣言")

	_, _, err = readBoth(compareRepo(one, "x"), "base", "m")
	require.ErrorIs(t, err, checksdecl.ErrDecl)
	assert.Contains(t, err.Error(), "merge の結果の木の宣言")
}

func Test_judgeDecls(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	base := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "gone", Required: &yes}, {Name: "weak", Required: &yes}, {Name: "marked", Required: &yes, Removable: "理由"}}}
	notes, err := judgeDecls(base, checksdecl.Decl{Checks: []checksdecl.Check{{Name: "weak", Required: &no}}})
	require.ErrorIs(t, err, errRemoved)
	require.ErrorIs(t, err, errWeakened, "外した検査と必須でなくした検査を、一度に名指す")
	assert.Len(t, notes, 1, "エラーのときも、印の在る検査の行を返す")
}

func Test_judgeDeclsAt(t *testing.T) {
	t.Parallel()
	const one, none = `{"checks": [{"name": "one", "workflow": "one.yaml", "paths": [], "scope": "tree", "required": true}]}`,
		`{"checks": [{"name": "one", "workflow": "one.yaml", "paths": [], "scope": "tree", "required": false}]}`
	_, err := judgeDeclsAt(compareRepo(one, none), "base", "m")
	require.ErrorIs(t, err, errWeakened)
	_, err = judgeDeclsAt(compareRepo(one, ""), "base", "m")
	require.ErrorIs(t, err, errGit)
}
