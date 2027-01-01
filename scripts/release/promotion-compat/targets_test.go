package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
)

const (
	branchesPath     = ".github/settings/branches.json"
	environmentsPath = ".github/settings/environments.json"
	markedDevelop    = `{ "branch": "develop", "env": "dev", "from": ["release/"], "bringing_up": true }`
	plainDevelop     = `{ "branch": "develop", "env": "dev", "from": ["release/"] }`
	namedDev         = `[{"name": "dev-apply", "bringing_up_reviewers": ["repository-owner"]}]`
)

func swapped(t *testing.T, tr tree, from, to string) tree {
	t.Helper()
	require.Contains(t, tr[branchesPath], from)
	return tr.with(branchesPath, strings.Replace(tr[branchesPath], from, to, 1))
}

func markedTree(t *testing.T) tree {
	t.Helper()
	return swapped(t, baseTree(), plainDevelop, markedDevelop).with(environmentsPath, namedDev)
}

func withoutDevelop(t *testing.T) tree {
	t.Helper()
	tr := swapped(t, baseTree(), "    "+plainDevelop+"\n", "")
	return swapped(t, tr, `"after": ["develop"] },`, `"after": ["admin"] }`)
}

// Test_decide は、ADR-0603 決定50 の表を1行ずつ固定します。
func Test_decide(t *testing.T) {
	t.Parallel()
	table := []struct {
		base, merge     state
		exists, missing outcome
	}{
		{undeclared, marked, refused, leftOut},
		{undeclared, unmarked, refused, refused},
		{unmarked, unmarked, examined, refused},
		{unmarked, marked, refused, refused},
		{unmarked, undeclared, refused, refused},
		{marked, marked, refused, leftOut},
		{marked, undeclared, refused, leftOut},
		{marked, unmarked, examined, refused},
		{undeclared, undeclared, refused, refused},
	}
	for _, c := range table {
		t.Run(fmt.Sprintf("base は%s、merge は%s", c.base, c.merge), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.exists, decide(c.base, c.merge, true), "ブランチが在る")
			assert.Equal(t, c.missing, decide(c.base, c.merge, false), "ブランチが無い")
		})
	}
	assert.Len(t, table, 9, "状態の組を全部持つ")
}

func Test_classify(t *testing.T) {
	t.Parallel()
	const tip = "1111111111111111111111111111111111111111"
	decl := func(d ...branchdecl.DeployBranch) branchdecl.Branches { return branchdecl.Branches{Deploy: d} }
	dev := branchdecl.DeployBranch{Branch: "develop", Env: "dev"}
	up := branchdecl.DeployBranch{Branch: "develop", Env: "dev", BringingUp: true}

	for name, c := range map[string]struct {
		base, merge branchdecl.Branches
		tip, named  string
		want        outcome
		reason      string
	}{
		"両方に印が無く、在れば検査する":         {decl(dev), decl(dev), tip, "", examined, ""},
		"足す変更は、ブランチが無ければ除外する":     {decl(), decl(up), "", "dev", leftOut, "base は宣言なし、merge の木は印つきで、ブランチは在りません"},
		"印を外す変更は、ブランチが在れば検査する":    {decl(up), decl(dev), tip, "", examined, ""},
		"env が違えば、ブランチが在っても拒否する":  {decl(dev), decl(branchdecl.DeployBranch{Branch: "develop", Env: "stg"}), tip, "", refused, "env が、base の宣言（dev）と merge の木の宣言（stg）で違います"},
		"env が違えば、表が除外とする組でも拒否する": {decl(up), decl(branchdecl.DeployBranch{Branch: "develop", Env: "stg", BringingUp: true}), "", "stg", refused, "env が、"},
		"env を失った行は、宣言から消えたと読む":   {decl(dev), decl(branchdecl.DeployBranch{Branch: "develop"}), tip, "", refused, "merge の木は宣言なし"},
		"env を得た行は、宣言に足したと読む":     {decl(branchdecl.DeployBranch{Branch: "develop"}), decl(dev), tip, "", refused, "base は宣言なし"},
		"印の env を名指していなければ拒否する":   {decl(), decl(up), "", "", refused, "名指していません"},
		"ほかの env を名指していれば拒否する":    {decl(), decl(up), "", "stg", refused, `名指し: "stg"`},
		"足すのをやめた宣言は、名指しを見ない":      {decl(up), decl(), "", "", leftOut, "merge の木は宣言なし"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := classify("develop", c.base, c.merge, c.tip, c.named)
			assert.Equal(t, c.want, got.outcome)
			assert.NotEmpty(t, got.env)
			if c.reason == "" {
				assert.Empty(t, got.reason)
				return
			}
			assert.Contains(t, got.reason, c.reason)
		})
	}
}

// Test_check_marks は、印の移りごとに、git の木から終了の結果までを通します。
func Test_check_marks(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		base, merge func(*testing.T) tree
		develop     bool
		want        error
		contains    string
	}{
		"env を足す":        {withoutDevelop, markedTree, false, nil, "promotion-compat: develop dev left-out "},
		"ブランチの前に印を外す":    {markedTree, func(*testing.T) tree { return baseTree() }, false, errCompat, "promotion-compat: develop dev refused\n"},
		"ブランチの後に印を外す":    {markedTree, func(*testing.T) tree { return baseTree() }, true, nil, "examined 3 left-out 0 refused 0"},
		"印のままブランチが在る":    {markedTree, markedTree, true, errCompat, "refused 1"},
		"印のままブランチが無い":    {markedTree, markedTree, false, nil, "examined 2 left-out 1 refused 0"},
		"済んだ env に印を付ける": {func(*testing.T) tree { return baseTree() }, markedTree, true, errCompat, "base は印なし、merge の木は印つき"},
		"足すのをやめる":        {markedTree, withoutDevelop, false, nil, "examined 2 left-out 1 refused 0"},
		"印の無い env を足す":   {withoutDevelop, func(*testing.T) tree { return baseTree() }, false, errCompat, "refused 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			base := r.commit(c.base(t))
			tip := r.commit(baseTree())
			merge := r.commit(c.merge(t))
			tips := map[string]string{"admin": tip, "production": tip}
			if c.develop {
				tips["develop"] = tip
			}
			r.tips(tips)
			f := okTools()
			text, err := check(f.deps(), r.dir, t.TempDir(), base, merge)
			assert.Contains(t, text, c.contains)
			if c.want == nil {
				require.NoError(t, err, text)
				return
			}
			require.ErrorIs(t, err, c.want)
		})
	}
}

// Test_run_marks は、印と remote の判定が、終了コードまで届くことを確かめます。
func Test_run_marks(t *testing.T) {
	t.Parallel()

	t.Run("印の移りの拒否は 1", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), markedTree(t), baseTree())
		var out bytes.Buffer
		assert.Equal(t, 1, run([]string{"check"}, envOf(base, merge, t.TempDir()), okTools().deps(), r.dir, &out), out.String())
		assert.Contains(t, out.String(), "promotion-compat: develop dev refused\n")
	})

	for name, edit := range map[string]func(string) string{
		"SHA が違えば": func(s string) string {
			return regexp.MustCompile(`[0-9a-f]{40}(\trefs/heads/develop\n)`).ReplaceAllString(s, strings.Repeat("0", 40)+"$1")
		},
		"手元に無いブランチが remote に在れば": func(s string) string { return s + strings.Repeat("1", 40) + "\trefs/heads/develop\n" },
	} {
		t.Run("remote の先頭が手元と違い、"+name+"、build せずに 2", func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			base := r.commit(withoutDevelop(t))
			merge := r.commit(markedTree(t))
			tips := map[string]string{"admin": base, "production": base}
			if name == "SHA が違えば" {
				tips["develop"] = base
			}
			r.tips(tips)
			f := okTools()
			d := f.deps()
			ls := d.lsRemote
			d.lsRemote = func(dir string) ([]byte, error) {
				b, err := ls(dir)
				got := edit(string(b))
				assert.NotEqual(t, string(b), got, "書き換えが空振りしている")
				return []byte(got), err
			}
			var out bytes.Buffer
			assert.Equal(t, 2, run([]string{"check"}, envOf(base, merge, t.TempDir()), d, r.dir, &out), out.String())
			assert.Contains(t, out.String(), "デプロイブランチ develop の先頭が")
			assert.Empty(t, f.builds)
		})
	}
}

// Test_check_prdPerTip は、契約の行の期待値を、base や merge ではなく、先頭ごとの宣言から決めることを確かめます。
func Test_check_prdPerTip(t *testing.T) {
	t.Parallel()
	noPrd := func(t *testing.T) tree {
		t.Helper()
		decl := `{"deploy": [{ "branch": "admin", "env": "admin", "from": ["release/"], "release_base": true }], "lines": { "release": "release/", "hotfix": "hotfix/" }, "line_version": "v<major>.<minor>.<patch>", "revert": "revert/"}`
		return baseTree().with(branchesPath, decl)
	}
	for name, c := range map[string]struct {
		order func(hasPrd bool) string
		want  error
	}{
		"先頭の宣言どおりに述べれば通る": {func(hasPrd bool) string {
			if hasPrd {
				return orderOK
			}
			return "promotion-order: contract none\n"
		}, nil},
		"prd の在る先頭も none なら落ちる": {func(bool) string { return "promotion-order: contract none\n" }, errCompat},
		"prd の無い先頭も契約の行なら落ちる":   {func(bool) string { return orderOK }, errCompat},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			base := r.commit(baseTree())
			old := r.commit(noPrd(t))
			merge := r.commit(baseTree())
			r.tips(map[string]string{"admin": old, "production": base, "develop": base})
			d := okTools().deps()
			exec := d.exec
			d.exec = func(bin, cwd string, env []string, args ...string) (string, int, error) {
				if filepath.Base(bin) != toolOrder {
					return exec(bin, cwd, env, args...)
				}
				src, err := os.ReadFile(filepath.Join(cwd, branchesPath)) //nolint:gosec // テストの一時ディレクトリ
				return c.order(strings.Contains(string(src), `"prd"`)), 0, err
			}
			text, err := check(d, r.dir, t.TempDir(), base, merge)
			if c.want == nil {
				require.NoError(t, err, text)
				return
			}
			require.ErrorIs(t, err, c.want)
			assert.Contains(t, text, "examined 3 ")
		})
	}
}

func Test_targetsOf_marks(t *testing.T) {
	t.Parallel()

	t.Run("base と merge で別の env に印が在れば、付け替えとして拒む", func(t *testing.T) {
		t.Parallel()
		other := swapped(t, baseTree(), `"after": ["develop"] },`, `"after": ["develop"], "bringing_up": true },`).
			with(environmentsPath, `[{"name": "prd-apply", "bringing_up_reviewers": ["repository-owner"]}]`)
		r, base, merge := world(t, markedTree(t), other, baseTree())
		_, err := targetsOf(okTools().deps(), r.dir, t.TempDir(), base, merge)
		require.ErrorIs(t, err, errCompat)
		assert.ErrorContains(t, err, "合わせて1つまで")
	})

	for name, body := range map[string]string{"無い": "", "読めない": "{"} {
		t.Run("印が在るのに environment の宣言が"+name+"なら誤り", func(t *testing.T) {
			t.Parallel()
			r, base, merge := world(t, withoutDevelop(t), markedTree(t).with(environmentsPath, body), baseTree())
			_, err := targetsOf(okTools().deps(), r.dir, t.TempDir(), base, merge)
			require.ErrorIs(t, err, errDecl)
		})
	}

	t.Run("印が無ければ environment の宣言を読まない", func(t *testing.T) {
		t.Parallel()
		tr := baseTree().with(environmentsPath, "{")
		r, base, merge := world(t, tr, tr, tr)
		_, err := targetsOf(okTools().deps(), r.dir, t.TempDir(), base, merge)
		require.NoError(t, err)
	})
}

// wasAccepted は、印を読まない判定（env を持つデプロイブランチの集合が一致し、どの先頭も在って、build と照合が通る）。印の無い
// 宣言での期待値として、対象のコードとは別に書く。
func wasAccepted(base, merge, exists []bool, buildOK, judgeOK bool) bool {
	n := 0
	for i := range base {
		if base[i] != merge[i] || (base[i] && !exists[i]) {
			return false
		}
		if base[i] {
			n++
		}
	}
	return n > 0 && buildOK && judgeOK
}

// unmarkedCase は、admin と develop の、宣言の有無・ブランチの有無と、build と照合の成否の組。
type unmarkedCase struct {
	base, merge, exists []bool
	buildOK, judgeOK    bool
}

// unmarkedCaseOf は、n の下位8ビットが表す組。
func unmarkedCaseOf(n int) unmarkedCase {
	bits := func(n int) []bool { return []bool{n&1 != 0, n&2 != 0} }
	return unmarkedCase{base: bits(n), merge: bits(n >> 2), exists: bits(n >> 4), buildOK: n>>6&1 != 0, judgeOK: n>>7&1 != 0}
}

// unmarkedDecl は、on が真の行だけを持つ、印の無い宣言。
func unmarkedDecl(on []bool) branchdecl.Branches {
	var b branchdecl.Branches
	for i, d := range []branchdecl.DeployBranch{{Branch: "admin", Env: "admin"}, {Branch: "develop", Env: "dev"}} {
		if on[i] {
			b.Deploy = append(b.Deploy, d)
		}
	}
	return b
}

// reportUnmarked は、組 c を [classify] で分け、[report] に渡した結果。
func reportUnmarked(c unmarkedCase) error {
	base, merge := unmarkedDecl(c.base), unmarkedDecl(c.merge)
	tips := map[string]string{}
	for i, name := range []string{"admin", "develop"} {
		if c.exists[i] {
			tips[name] = strings.Repeat("1", 40)
		}
	}
	var targets []target
	var vs []verdict
	for _, name := range unionNames(base, merge) {
		v := verdict{target: classify(name, base, merge, tips[name], "")}
		if v.outcome == examined && (!c.buildOK || !c.judgeOK) {
			v.reasons = []string{"r"}
		}
		targets = append(targets, v.target)
		vs = append(vs, v)
	}
	_, err := report(targets, vs, 1)
	return err
}

// Test_marks_notWeaker は、env を替えない、印の無い宣言の組のすべてで、[report] が通すものと、[wasAccepted] が通すものが一致することを確かめます。
func Test_marks_notWeaker(t *testing.T) {
	t.Parallel()
	passed := 0
	for n := range 1 << 8 {
		c := unmarkedCaseOf(n)
		err := reportUnmarked(c)
		assert.Equal(t, wasAccepted(c.base, c.merge, c.exists, c.buildOK, c.judgeOK), err == nil, "%+v", c)
		if err == nil {
			passed++
		}
	}
	assert.NotZero(t, passed, "通る組が無ければ、比べたことにならない")
}

func Test_state_String(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"宣言なし", "印なし", "印つき"}, []string{undeclared.String(), unmarked.String(), marked.String()})
}

func Test_stateOf(t *testing.T) {
	t.Parallel()
	assert.Equal(t, undeclared, stateOf(branchdecl.DeployBranch{BringingUp: true}, false))
	assert.Equal(t, unmarked, stateOf(branchdecl.DeployBranch{}, true))
	assert.Equal(t, marked, stateOf(branchdecl.DeployBranch{BringingUp: true}, true))
}

func Test_unionNames(t *testing.T) {
	t.Parallel()
	decl := func(ds ...branchdecl.DeployBranch) branchdecl.Branches { return branchdecl.Branches{Deploy: ds} }
	a, b, c := branchdecl.DeployBranch{Branch: "a", Env: "x"}, branchdecl.DeployBranch{Branch: "b", Env: "y"}, branchdecl.DeployBranch{Branch: "c"}
	assert.Equal(t, []string{"b", "a"}, unionNames(decl(b, c), decl(a, b)), "base の順の後に merge だけのもの。env の無いものは除く")
	assert.Empty(t, unionNames(decl(), decl(c)))
}

func Test_oneMark(t *testing.T) {
	t.Parallel()
	mark := func(name string) branchdecl.Branches {
		return branchdecl.Branches{Deploy: []branchdecl.DeployBranch{{Branch: name, Env: name, BringingUp: true}}}
	}
	for name, c := range map[string]struct {
		base, merge branchdecl.Branches
		want        error
	}{
		"両方の同じ行":   {mark("a"), mark("a"), nil},
		"merge だけ": {branchdecl.Branches{}, mark("a"), nil},
		"base だけ":  {mark("a"), branchdecl.Branches{}, nil},
		"別々の行":     {mark("a"), mark("b"), errCompat},
	} {
		t.Run("印が"+name, func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, oneMark(c.base, c.merge), c.want)
		})
	}
}

func Test_namedEnv(t *testing.T) {
	t.Parallel()
	md := branchdecl.Branches{Deploy: []branchdecl.DeployBranch{{Branch: "develop", Env: "dev", BringingUp: true}}}
	show := func(body string, err error) deps {
		return deps{git: func(_ string, args ...string) ([]byte, error) {
			assert.Equal(t, []string{"show", "M:" + environmentsPath}, args)
			return []byte(body), err
		}}
	}

	t.Run("merge の木の宣言が名指す env を返す", func(t *testing.T) {
		t.Parallel()
		got, err := namedEnv(show(namedDev, nil), "", "M", md)
		require.NoError(t, err)
		assert.Equal(t, "dev", got)
	})

	for name, d := range map[string]deps{"起動できない": show("", assert.AnError), "JSON でない": show("{", nil)} {
		t.Run("宣言を読めない（"+name+"）なら errDecl", func(t *testing.T) {
			t.Parallel()
			_, err := namedEnv(d, "", "M", md)
			require.ErrorIs(t, err, errDecl)
		})
	}

	t.Run("印が無ければ読まない", func(t *testing.T) {
		t.Parallel()
		got, err := namedEnv(deps{}, "", "M", branchdecl.Branches{})
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func Test_scriptsOf(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	tip := r.commit(baseTree())
	got, err := scriptsOf(okTools().deps(), r.dir, "admin", tip)
	require.NoError(t, err)
	assert.Equal(t, gitT(t, r.dir, "rev-parse", tip+":scripts"), got)

	_, err = scriptsOf(okTools().deps(), r.dir, "admin", strings.Repeat("0", 40))
	require.ErrorIs(t, err, errGit)
	assert.ErrorContains(t, err, "admin")
}
