package removedtree

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
)

// withAllExcluded は、除外と [Verify] の名前をすべて線の検証の検査として持ち、その後ろに extra を足した宣言を返す。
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

		t.Run("線の検証の検査から除外を引いたものを、宣言の順に返す", func(t *testing.T) {
			t.Parallel()
			b := checksdecl.Check{Name: "b", Workflow: "b.yaml", Scope: checksdecl.ScopeTree, Required: &yes}
			a := checksdecl.Check{Name: "a", Workflow: "a.yaml", Scope: checksdecl.ScopeTree, Required: &yes}
			change := checksdecl.Check{Name: "c", Scope: checksdecl.ScopeChange, Required: &yes}

			got, err := Checks(withAllExcluded(b, change, a))
			require.NoError(t, err)
			assert.Equal(t, []string{"go-lint", "go-test", "b", "a"}, names(got))
		})

		t.Run("除外と組のほかに線の検証の検査が無ければ、組の検査だけを返す", func(t *testing.T) {
			t.Parallel()
			got, err := Checks(withAllExcluded())
			require.NoError(t, err)
			assert.Equal(t, []string{"go-lint", "go-test"}, names(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外の名前が線の検証の検査に無ければ落とす", func(t *testing.T) {
			t.Parallel()
			d := withAllExcluded()
			d.Checks = slices.DeleteFunc(d.Checks, func(c checksdecl.Check) bool { return c.Name == "kics" })

			_, err := Checks(d)
			require.ErrorIs(t, err, ErrStaleExclusion)
			assert.Contains(t, err.Error(), "kics")
		})

		t.Run("組が名指す検査が線の検証の検査に無ければ落とす", func(t *testing.T) {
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
				if d.Checks[i].Name == "semgrep" {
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
		d := withAllExcluded(checksdecl.Check{Name: "a", Scope: checksdecl.ScopeTree, Required: &yes})

		verify, err := Verify.Checks(d)
		require.NoError(t, err)
		assert.Equal(t, []string{"go-lint", "go-test"}, names(verify))
		rest, err := Rest.Checks(d)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, names(rest), "名指されない検査は Rest に入る")
	})

	t.Run("除外が古ければ落とす", func(t *testing.T) {
		t.Parallel()
		_, err := Rest.Checks(checksdecl.Decl{})
		require.ErrorIs(t, err, ErrStaleExclusion)
	})
}

func TestGroup_Artifact(t *testing.T) {
	t.Parallel()
	assert.NotEqual(t, Verify.Artifact(), Rest.Artifact(), "1つの run が両方を呼ぶので、同じ名前なら後から上げた側が落ちる")
}

// リポジトリの宣言で、組の検査が今の5つと一致することを固定する。検査を足したら、どちらの組に入れるかを決めてここを直す。
func TestGroup_repository(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(checksdecl.File)))
	require.NoError(t, err)
	d, err := checksdecl.Parse(raw)
	require.NoError(t, err)

	verify, err := Verify.Checks(d)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"go-lint", "go-test"}, names(verify))
	rest, err := Rest.Checks(d)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"repo-lint", "versions-check", "secret-scan"}, names(rest))
}
