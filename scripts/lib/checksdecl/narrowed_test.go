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

func Test_InputTrees(t *testing.T) {
	t.Parallel()

	t.Run("Terraform の木に、Policy と make の定義と workflow の木を続ける", func(t *testing.T) {
		t.Parallel()

		var dirs []string
		for _, tr := range InputTrees() {
			dirs = append(dirs, tr.Dir)
			assert.NotContains(t, tr.Exts, "md", "md は検査の入力でない")
		}
		assert.Equal(t, []string{"usecases", "modules", "env", "conftest/hcl", "conftest/plan", ".makefiles", ".github/workflows"}, dirs)
	})
}

func Test_extGlob(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a/b/**/*.rego", extGlob("a/b", "rego"))
}

func Test_under(t *testing.T) {
	t.Parallel()

	assert.True(t, under("env", "env"))
	assert.True(t, under("env/dev", "env"))
	assert.False(t, under("environment", "env"))
	assert.False(t, under("env", "env/dev"))
}

func Test_coversExts(t *testing.T) {
	t.Parallel()

	var all []string
	for _, tr := range InputTrees() {
		for _, e := range tr.Exts {
			all = append(all, tr.Glob(e))
		}
	}

	for name, c := range map[string]struct {
		paths []string
		dir   string
		want  bool
	}{
		"全部の拡張子の glob は、木を覆う":       {all, "usecases", true},
		"木の下のディレクトリも覆う":             {all, "env/dev", true},
		"Terraform でない木も覆う":         {all, "conftest/hcl/root", true},
		"木の中の祖先の拡張子の glob も覆う":      {[]string{"env/dev/**/*.tf", "env/dev/**/*.hcl"}, "env/dev/tests", true},
		"木の中の glob は、木の全体を覆わない":     {[]string{"env/dev/**/*.tf", "env/dev/**/*.hcl"}, "env", false},
		"木の中の glob は、隣のディレクトリを覆わない": {[]string{"env/dev/**/*.tf", "env/dev/**/*.hcl"}, "env/dev2", false},
		"拡張子が1つ欠ければ覆わない":            {slices.DeleteFunc(slices.Clone(all), func(g string) bool { return g == "usecases/**/*.tftpl" }), "usecases", false},
		"いま在るファイルを並べても覆わない":         {[]string{"env/dev/main.tf", "env/dev/.terraform.lock.hcl"}, "env/dev", false},
		"浅い glob は覆わない":             {[]string{"env/*/*.tf", "env/*/*.hcl"}, "env/dev", false},
		"docs の下は md を読むので覆わない":     {all, "usecases/a/docs/adr", false},
		"木でないディレクトリは覆わない":           {all, "scripts", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.want, coversExts(c.paths, c.dir))
		})
	}
}

func Test_Decl_MkNarrowed(t *testing.T) {
	t.Parallel()

	t.Run("絞る検査と plan の検査と、絞る部分を返し、ほかは返さない", func(t *testing.T) {
		t.Parallel()

		d := Decl{Checks: []Check{
			{Name: "go-lint"}, {Name: "zizmor"}, {Name: "p", PlanEnv: "dev"}, {Name: "iac-scan"},
			{Name: "repo-lint", Workflow: "r.yaml", Parts: []Part{{Name: "docker-lint", Paths: []string{"x"}}, {Name: "other"}}},
		}}
		got := d.MkNarrowed()
		require.Len(t, got, 4)
		assert.Equal(t, []string{"zizmor", "p", "iac-scan", "docker-lint"}, []string{got[0].Name, got[1].Name, got[2].Name, got[3].Name})
		assert.Empty(t, got[0].Part)
		assert.Equal(t, MkUnit{Check: Check{Name: "docker-lint", Workflow: "r.yaml", Paths: []string{"x"}}, Part: PartRef("repo-lint", "docker-lint")}, got[3])
	})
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
