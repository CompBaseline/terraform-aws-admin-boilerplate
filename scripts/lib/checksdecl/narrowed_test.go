package checksdecl

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_NarrowedNames(t *testing.T) {
	t.Parallel()

	t.Run("返した一覧を書き換えても元は変わらない", func(t *testing.T) {
		t.Parallel()

		got := NarrowedNames()
		got[0] = "x"
		assert.Equal(t, []string{"terraform-gates", "iac-scan"}, NarrowedNames())
	})
}

func Test_Decl_Narrowed(t *testing.T) {
	t.Parallel()

	t.Run("名前で決まる検査と、plan_env を持つ検査を、宣言の順に返す", func(t *testing.T) {
		t.Parallel()

		d := Decl{Checks: []Check{{Name: "go-lint"}, {Name: "p", PlanEnv: "dev"}, {Name: "iac-scan"}, {Name: "terraform-gates"}}}
		got := d.Narrowed()
		require.Len(t, got, 3)
		assert.Equal(t, []string{"p", "iac-scan", "terraform-gates"}, []string{got[0].Name, got[1].Name, got[2].Name})
	})
}

func Test_TerraformTrees(t *testing.T) {
	t.Parallel()

	t.Run("3つの木が、どれも tf と hcl を持つ", func(t *testing.T) {
		t.Parallel()

		var dirs []string
		for _, tr := range TerraformTrees() {
			dirs = append(dirs, tr.Dir)
			assert.Subset(t, tr.Exts, []string{"tf", "hcl"})
		}
		assert.Equal(t, []string{"usecases", "modules", "env"}, dirs)
	})
}

func Test_TerraformTree_Glob(t *testing.T) {
	t.Parallel()

	t.Run("木の直下と、深いディレクトリのどちらにも当たる", func(t *testing.T) {
		t.Parallel()

		g := TerraformTree{Dir: "env"}.Glob("hcl")
		assert.Equal(t, "env/**/*.hcl", g)
		assert.True(t, MatchGlob(g, "env/a.hcl"))
		assert.True(t, MatchGlob(g, "env/dev/tests/x.tftest.hcl"))
		assert.True(t, MatchGlob(g, "env/dev/.terraform.lock.hcl"))
		assert.False(t, MatchGlob(g, "env/dev/README.md"))
	})
}

func Test_CoversTerraform(t *testing.T) {
	t.Parallel()

	var all []string
	for _, tr := range TerraformTrees() {
		for _, e := range tr.Exts {
			all = append(all, tr.Glob(e))
		}
	}

	for name, c := range map[string]struct {
		paths []string
		dir   string
		want  bool
	}{
		"全部の拡張子の glob は、木を覆う":       {all, "usecases/", true},
		"木の下のディレクトリも覆う":             {all, "env/dev/", true},
		"木の全体の glob も覆う":            {[]string{"env/**"}, "env/dev/", true},
		"拡張子が1つ欠ければ覆わない":            {slices.DeleteFunc(slices.Clone(all), func(g string) bool { return g == "usecases/**/*.tftpl" }), "usecases/", false},
		"いま在るファイルを並べても覆わない":         {[]string{"env/dev/main.tf", "env/dev/.terraform.lock.hcl"}, "env/dev/", false},
		"浅い glob は覆わない":             {[]string{"env/*/*.tf", "env/*/*.hcl"}, "env/dev/", false},
		"木でないディレクトリは、全体の glob を求める": {all, "docs/", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.want, CoversTerraform(c.paths, c.dir))
		})
	}
}

func Test_TrackedNames(t *testing.T) {
	t.Parallel()

	t.Run("ファイルはそのまま、祖先のディレクトリは末尾に / を付けた名前にする", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]string{"a/b/c.md": "a/b/c.md", "a/b": "a/b/", "a": "a/", "x": "x"}, TrackedNames([]string{"a/b/c.md", "x"}))
	})
}

func Test_CoversInput(t *testing.T) {
	t.Parallel()

	var all []string
	for _, tr := range TerraformTrees() {
		for _, e := range tr.Exts {
			all = append(all, tr.Glob(e))
		}
	}

	t.Run("Terraform の木のディレクトリは拡張子の glob で覆い、md のファイルは覆わない", func(t *testing.T) {
		t.Parallel()

		assert.True(t, CoversInput(all, "usecases/a/reference/"))
		assert.True(t, CoversInput(all, "env/dev/main.tf"))
		assert.False(t, CoversInput(all, "usecases/a/README.md"))
		assert.False(t, CoversInput(all, "docs/"))
		assert.True(t, CoversInput([]string{"docs/**"}, "docs/"))
	})
}
