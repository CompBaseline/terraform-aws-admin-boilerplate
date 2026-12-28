package removedtree

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
)

func withAllExcluded(extra ...checksdecl.Check) checksdecl.Decl {
	yes := true
	var names []string
	for name := range Excluded {
		names = append(names, name)
	}
	names = append(names, Verify.Names()...)
	slices.Sort(names)

	var checks []checksdecl.Check
	for _, n := range names {
		checks = append(checks, checksdecl.Check{Name: n, Scope: checksdecl.ScopeTree, Required: &yes})
	}
	return checksdecl.Decl{Checks: append(checks, extra...)}
}

func names(cs []checksdecl.Check) []string {
	return checksdecl.Decl{Checks: cs}.Names()
}

func TestChecks(t *testing.T) {
	t.Parallel()

	yes := true

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("木だけで決まる必須の検査から除外を引いたものを、宣言の順に返す", func(t *testing.T) {
			t.Parallel()
			b := checksdecl.Check{Name: "b", Workflow: "b.yaml", Scope: checksdecl.ScopeTree, Required: &yes}
			a := checksdecl.Check{Name: "a", Workflow: "a.yaml", Scope: checksdecl.ScopeTree, Required: &yes}
			change := checksdecl.Check{Name: "c", Scope: checksdecl.ScopeChange, Required: &yes}

			got, err := Checks(withAllExcluded(b, change, a))
			require.NoError(t, err)
			assert.Equal(t, []string{"go-lint", "go-test", "b", "a"}, names(got))
		})

		t.Run("除外と組のほかに木だけで決まる必須の検査が無ければ、組の検査だけを返す", func(t *testing.T) {
			t.Parallel()
			got, err := Checks(withAllExcluded())
			require.NoError(t, err)
			assert.Equal(t, []string{"go-lint", "go-test"}, names(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外の名前が木だけで決まる必須の検査に無ければ落とす", func(t *testing.T) {
			t.Parallel()
			d := withAllExcluded()
			d.Checks = slices.DeleteFunc(d.Checks, func(c checksdecl.Check) bool { return c.Name == "iac-scan" })

			_, err := Checks(d)
			require.ErrorIs(t, err, ErrStaleExclusion)
			assert.Contains(t, err.Error(), "iac-scan")
		})

		t.Run("組が名指す検査が木だけで決まる必須の検査に無ければ落とす", func(t *testing.T) {
			t.Parallel()
			d := withAllExcluded()
			d.Checks = slices.DeleteFunc(d.Checks, func(c checksdecl.Check) bool { return c.Name == "go-test" })

			_, err := Checks(d)
			require.ErrorIs(t, err, ErrStaleExclusion)
			assert.Contains(t, err.Error(), "go-test")
		})

		t.Run("除外の名前が required でない検査なら落とす", func(t *testing.T) {
			t.Parallel()
			no := false
			d := withAllExcluded()
			for i := range d.Checks {
				if d.Checks[i].Name == "trivy-config" {
					d.Checks[i].Required = &no
				}
			}

			_, err := Checks(d)
			require.ErrorIs(t, err, ErrStaleExclusion)
		})
	})
}

func TestGroup_Checks(t *testing.T) {
	t.Parallel()

	t.Run("組は重ならず、合わせると走らせる検査のすべてになる", func(t *testing.T) {
		t.Parallel()
		yes := true
		d := withAllExcluded(checksdecl.Check{Name: "b", Scope: checksdecl.ScopeTree, Required: &yes}, checksdecl.Check{Name: "a", Scope: checksdecl.ScopeTree, Required: &yes})

		verify, err := Verify.Checks(d)
		require.NoError(t, err)
		assert.Equal(t, []string{"go-lint", "go-test"}, names(verify))
		rest, err := Rest.Checks(d)
		require.NoError(t, err)
		assert.Equal(t, []string{"b", "a"}, names(rest), "名指されない検査は、宣言の順に Rest に入る")
	})

	t.Run("除外が古ければ落とす", func(t *testing.T) {
		t.Parallel()
		_, err := Rest.Checks(checksdecl.Decl{})
		require.ErrorIs(t, err, ErrStaleExclusion)
	})
}

func TestGroup_Artifact(t *testing.T) {
	t.Parallel()

	t.Run("組ごとに違う名前を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "sample-removal-removed-tree-verify", Verify.Artifact())
		assert.Equal(t, "sample-removal-removed-tree-rest", Rest.Artifact())
	})
}

func TestGroup_Names(t *testing.T) {
	t.Parallel()

	t.Run("名指す検査の写しを返す", func(t *testing.T) {
		t.Parallel()
		got := Verify.Names()
		assert.Equal(t, []string{"go-lint", "go-test"}, got)
		got[0] = "x"
		assert.Equal(t, []string{"go-lint", "go-test"}, Verify.Names())
	})

	t.Run("残りを受ける組は空を返す", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, Rest.Names())
	})
}

func TestGroups(t *testing.T) {
	t.Parallel()

	t.Run("2つの組を Verify、Rest の順に返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []Group{Verify, Rest}, Groups())
	})
}

func TestGroup_In(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		checks       []string
		verify, rest bool
	}{
		"Verify の検査だけの宣言": {[]string{"removed-tree-verify"}, true, false},
		"Rest の検査だけの宣言":   {[]string{"removed-tree-rest"}, false, true},
		"両方を持つ宣言":         {[]string{"removed-tree-verify", "removed-tree-rest"}, true, true},
		"どちらも無い宣言":        {[]string{"go-lint"}, false, false},
	} {
		t.Run(name+"を組ごとに判定する", func(t *testing.T) {
			t.Parallel()
			var d checksdecl.Decl
			for _, n := range c.checks {
				d.Checks = append(d.Checks, checksdecl.Check{Name: n})
			}
			assert.Equal(t, c.verify, Verify.In(d))
			assert.Equal(t, c.rest, Rest.In(d))
		})
	}
}
