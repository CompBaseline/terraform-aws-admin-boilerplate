package checksdecl

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_validSuccessor(t *testing.T) {
	t.Parallel()
	parse := func(rest string) (Decl, error) {
		return Parse([]byte(`{"checks": [{"name": "a", "workflow": "a.yaml", "paths": [], "scope": "tree", "required": true` + rest + `}]}`))
	}

	t.Run("宣言にまだ無い検査を名指せる", func(t *testing.T) {
		t.Parallel()
		d, err := parse(`, "removable": "b が走らせる", "successor": "b"`)
		require.NoError(t, err)
		assert.Equal(t, CheckName("b"), d.Checks[0].Successor)
	})
	t.Run("省けば空", func(t *testing.T) {
		t.Parallel()
		d, err := parse(`, "removable": "使わない"`)
		require.NoError(t, err)
		assert.Empty(t, d.Checks[0].Successor)
	})

	for name, c := range map[string]struct{ rest, want string }{
		"removable が無い": {`, "successor": "b"`, "removable と一緒に"},
		"名前の形でない":       {`, "removable": "x", "successor": "B b"`, "検査の名前"},
		"空文字":           {`, "removable": "x", "successor": ""`, "検査の名前"},
		"null":          {`, "removable": "x", "successor": null`, "検査の名前"},
		"自分を名指す":        {`, "removable": "x", "successor": "a"`, "自分の名前"},
		"部分を持つ":         {`, "removable": "x", "successor": "b", "parts": [{"name": "p", "paths": []}]`, "parts と plan_env"},
		"plan_env を持つ":  {`, "removable": "x", "successor": "b", "plan_env": "dev", "contexts": ["c"]`, "parts と plan_env"},
	} {
		t.Run(name+"なら ErrDecl", func(t *testing.T) {
			t.Parallel()
			_, err := parse(c.rest)
			require.ErrorIs(t, err, ErrDecl)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func TestHandoverGaps(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	check := func(edit func(c *Check)) Check {
		c := Check{Name: "old", Workflow: "old.yaml", Paths: []string{".github/workflows/old.yaml", "a/**", "b.txt"}, Scope: ScopeTree, Required: &yes, Successor: "next"}
		if edit != nil {
			edit(&c)
		}
		return c
	}
	next := func(edit func(c *Check)) Decl {
		c := Check{Name: "next", Workflow: "next.yaml", Paths: []string{"b.txt", "c/**", "a/**", ".github/workflows/next.yaml"}, Scope: ScopeTree, Required: &yes}
		if edit != nil {
			edit(&c)
		}
		return Decl{Checks: []Check{{Name: "other"}, c}}
	}

	for name, c := range map[string]struct {
		old  Check
		tree Decl
	}{
		"paths が広い": {check(nil), next(nil)},
		"常に走る":      {check(nil), next(func(c *Check) { c.Paths = []string{} })},
		"取り除きに関わる変更で走る検査を、常に走る検査が引き継ぐ": {check(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemoval }), next(func(c *Check) { c.Paths = []string{} })},
		"どちらも取り除きに関わる変更で走る": {
			check(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemoval }), next(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemoval }),
		},
		"取り除きの機構を変える変更で走る検査を、取り除きに関わる変更で走る検査が引き継ぐ": {
			check(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemovalTool }), next(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemoval }),
		},
		"どちらも常に走る": {check(func(c *Check) { c.Paths = []string{} }), next(func(c *Check) { c.Paths = []string{} })},
		"合否に数えない検査を、数える検査が引き継ぐ": {check(func(c *Check) { c.Required = &no }), next(nil)},
		"base の役割が広い": {check(func(c *Check) { c.Bases = []string{BaseLine} }), next(nil)},
		"同じ名前の部分が paths を持つ": {check(nil), next(func(c *Check) {
			c.Parts = []Part{{Name: "x", Paths: []string{"c/**"}}, {Name: "old", Paths: []string{"a/**", "b.txt", ".github/workflows/next.yaml"}}}
		})},
	} {
		t.Run(name+"なら、狭い所は無い", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, HandoverGaps(c.old, c.tree))
		})
	}

	for name, c := range map[string]struct {
		old  Check
		tree Decl
		want string
	}{
		"宣言に無い":        {check(nil), Decl{Checks: []Check{{Name: "other"}}}, "宣言に無い"},
		"合否に数えない":      {check(nil), next(func(c *Check) { c.Required = &no }), "required が true でない"},
		"scope が違う":    {check(nil), next(func(c *Check) { c.Scope = ScopeChange }), `scope が "tree" でない`},
		"plan_env を持つ": {check(nil), next(func(c *Check) { c.PlanEnv = "dev" }), "plan_env を持つ"},
		"取り除きに関わる変更で走る検査を、機構を変える変更でしか走らない検査が引き継ぐ": {
			check(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemoval }), next(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemovalTool }), `select が "removal-tool"`,
		},
		"常に走る検査を、機構を変える変更でしか走らない検査が引き継ぐ": {
			check(func(c *Check) { c.Paths = []string{} }), next(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemovalTool }), `select が "removal-tool"`,
		},
		"取り除きに関わる変更でしか走らない": {check(func(c *Check) { c.Paths = []string{} }), next(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemoval }), `select が "removal"`},
		"線で走らない":  {check(nil), next(func(c *Check) { c.Bases = []string{BaseDeploy} }), `bases に "line" が無い`},
		"昇格で走らない": {check(nil), next(func(c *Check) { c.Bases = []string{BaseLine} }), `bases に "deploy" が無い`},
		"線だけの検査を、昇格だけの検査が引き継ぐ":             {check(func(c *Check) { c.Bases = []string{BaseLine} }), next(func(c *Check) { c.Bases = []string{BaseDeploy} }), `bases に "line" が無い`},
		"昇格だけの検査を、線だけの検査が引き継ぐ":             {check(func(c *Check) { c.Bases = []string{BaseDeploy} }), next(func(c *Check) { c.Bases = []string{BaseLine} }), `bases に "deploy" が無い`},
		"取り除きに関わる変更で走る検査を、path で絞る検査が引き継ぐ": {check(func(c *Check) { c.Paths, c.Select = []string{}, SelectRemoval }), next(nil), "paths が空（常に走る）でない"},
		"束は常に走るが、部分の paths が狭い": {check(nil), next(func(c *Check) {
			c.Paths = []string{}
			c.Parts = []Part{{Name: "x", Paths: []string{}}, {Name: "old", Paths: []string{"a/**", ".github/workflows/next.yaml"}}}
		}), "paths に b.txt が無い"},
		"常には走らない":           {check(func(c *Check) { c.Paths = []string{} }), next(nil), "paths が空（常に走る）でない"},
		"path が1つ欠ける":       {check(nil), next(func(c *Check) { c.Paths = []string{"b.txt", ".github/workflows/next.yaml"} }), "paths に a/** が無い"},
		"浅い glob に替えた":      {check(nil), next(func(c *Check) { c.Paths = []string{"b.txt", "a/*", ".github/workflows/next.yaml"} }), "paths に a/** が無い"},
		"字面の違う広い glob に替えた": {check(func(c *Check) { c.Paths = []string{"a/**"} }), next(func(c *Check) { c.Paths = []string{"**"} }), "paths に a/** が無い"},
		"自分の workflow が paths に無い": {check(nil), next(func(c *Check) { c.Paths = []string{"b.txt", "a/**", ".github/workflows/old.yaml"} }),
			"paths に .github/workflows/next.yaml が無い"},
		"部分の名前が無い": {check(nil), next(func(c *Check) { c.Parts = []Part{{Name: "x", Paths: c.Paths}} }), "部分 old が無い"},
		"部分の paths が狭い": {check(nil), next(func(c *Check) {
			c.Parts = []Part{{Name: "old", Paths: []string{"a/**", ".github/workflows/next.yaml"}}, {Name: "x", Paths: []string{"b.txt"}}}
		}), "paths に b.txt が無い"},
	} {
		t.Run(name+"なら、それだけを挙げる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{c.want}, HandoverGaps(c.old, c.tree))
		})
	}
}

func TestCheckName_UnmarshalJSON(t *testing.T) {
	t.Parallel()

	t.Run("検査の名前を読む", func(t *testing.T) {
		t.Parallel()
		var n CheckName
		require.NoError(t, n.UnmarshalJSON([]byte(`"iac-scan"`)))
		assert.Equal(t, CheckName("iac-scan"), n)
	})
	for _, raw := range []string{`null`, `""`, `" a"`, `"A"`, `1`, `["a"]`} {
		t.Run(raw+" は誤り", func(t *testing.T) {
			t.Parallel()
			var n CheckName
			require.ErrorContains(t, n.UnmarshalJSON([]byte(raw)), "successor の値 "+raw)
		})
	}
}

func Test_pathGaps(t *testing.T) {
	t.Parallel()
	c := Check{Name: "old", Workflow: "old.yaml", Paths: []string{"a/**", "b.txt"}}

	t.Run("欠けた path を、外す検査の順に全部挙げる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"paths に a/** が無い", "paths に b.txt が無い"}, pathGaps(c, Check{Name: "next", Paths: []string{"c/**"}}))
	})
	t.Run("同じ名前の部分が常に走るなら、狭い所は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, pathGaps(c, Check{Name: "next", Paths: []string{}, Parts: []Part{{Name: "old", Paths: []string{}}}}))
	})
}

func Test_selectCovers(t *testing.T) {
	t.Parallel()
	values := []string{"", SelectRemoval, SelectRemovalTool}
	for i, next := range values {
		for j, old := range values {
			t.Run(fmt.Sprintf("%q の検査を %q の検査が引き継ぐ", old, next), func(t *testing.T) {
				t.Parallel()
				// values は、選ばれる変更の広い順に並ぶ。
				assert.Equal(t, i <= j, selectCovers(next, old))
			})
		}
	}
}
