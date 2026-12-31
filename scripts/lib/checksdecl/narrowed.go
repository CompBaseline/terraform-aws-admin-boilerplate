package checksdecl

import (
	"slices"
	"strings"
)

// narrowedChecks は、plan_env を持つ検査のほかに、paths を実際に読むものだけへ絞る検査です。
var narrowedChecks = []string{"terraform-gates", "iac-scan"}

// mkNarrowed は、[Decl.Narrowed] のほかに、paths の make の定義を、その検査が使うものだけへ絞る検査と部分です。使わない定義を
// 外してよいことは、job-tools-lint が make の展開で確かめます。
var mkNarrowed = []string{
	"docker-lint", "egress-check", "pin-actions-check", "pin-images-check", "pin-runners-check", "repo-settings-check",
	"versions-check", "cooldown", "zizmor", "go-test", "trivy-config", "trivy-fs",
}

// MkUnit は、make の定義を絞った検査か部分1つです。Part は、部分のとき、その [PartRef]。
type MkUnit struct {
	Check

	Part string
}

// MkNarrowed は、paths の make の定義を、使うものだけへ絞る検査と部分を、宣言の順に返します。
func (d Decl) MkNarrowed() []MkUnit {
	var out []MkUnit
	for _, c := range d.Checks {
		if c.PlanEnv != "" || slices.Contains(narrowedChecks, c.Name) || slices.Contains(mkNarrowed, c.Name) {
			out = append(out, MkUnit{Check: c})
		}
		for _, p := range c.Parts {
			if slices.Contains(mkNarrowed, p.Name) {
				out = append(out, MkUnit{Check: Check{Name: p.Name, Workflow: c.Workflow, Paths: p.Paths}, Part: PartRef(c.Name, p.Name)})
			}
		}
	}
	return out
}

// NarrowedNames は、名前で決まる絞る検査です。宣言に無いことを、導く側が落とすために使います。
func NarrowedNames() []string { return slices.Clone(narrowedChecks) }

// Narrowed は、paths を、make の定義・scripts/lib・Terraform の木の全体ではなく、実際に読むものだけへ絞る検査を、宣言の順に
// 返します。check-paths-lint が paths を導き、job-tools-lint が make の展開で確かめます。
func (d Decl) Narrowed() []Check {
	var out []Check
	for _, c := range d.Checks {
		if c.PlanEnv != "" || slices.Contains(narrowedChecks, c.Name) {
			out = append(out, c)
		}
	}
	return out
}

// TerraformTree は、Terraform のコードの木1つと、そこに置く、検査が読むファイルの拡張子です。
type TerraformTree struct {
	Dir  string
	Exts []string
}

// TerraformTrees は、絞る検査が拡張子の glob で読む木です。
func TerraformTrees() []TerraformTree {
	return []TerraformTree{
		{Dir: "usecases", Exts: []string{"tf", "hcl", "tftpl"}},
		{Dir: "modules", Exts: []string{"tf", "hcl"}},
		{Dir: "env", Exts: []string{"tf", "hcl"}},
	}
}

// InputTrees は、全体の glob（<dir>/**）のほかに、検査が読む拡張子の glob の組でも覆える木です。木に在る、どの拡張子にも当たらない
// ファイルは、検査が読まない md だけであることを check-paths-lint が確かめます。
func InputTrees() []TerraformTree {
	return append(TerraformTrees(),
		TerraformTree{Dir: "conftest/hcl", Exts: []string{"rego", "json", "txtar"}},
		TerraformTree{Dir: "conftest/plan", Exts: []string{"rego", "json"}},
		TerraformTree{Dir: ".makefiles", Exts: []string{"mk"}},
		TerraformTree{Dir: ".github/workflows", Exts: []string{"yaml"}},
	)
}

// extGlob は、ディレクトリ dir の下のどの深さの、拡張子 ext のファイルにも当たる glob です。
func extGlob(dir, ext string) string { return dir + "/**/*." + ext }

// Glob は、木の下のどの深さの、拡張子 ext のファイルにも当たる glob です。
func (t TerraformTree) Glob(ext string) string { return extGlob(t.Dir, ext) }

// under は、dir が base か、その下かを返します。
func under(dir, base string) bool { return dir == base || strings.HasPrefix(dir, base+"/") }

// coversExts は、paths が、ディレクトリ dir（[InputTrees] の木か、その下）の、検査が読むどの拡張子のファイルも、どの深さでも
// 覆うかを返します。dir か、木の中の祖先の拡張子の glob を覆いとします。glob の形で決め、いま在るファイルは見ません —— 在る
// ファイルだけを並べた paths は、次に足すファイルを落とします。docs/ の下は md を読むための入力なので、拡張子の glob では覆いません。
func coversExts(paths []string, dir string) bool {
	trees := InputTrees()
	i := slices.IndexFunc(trees, func(t TerraformTree) bool { return under(dir, t.Dir) })
	if i < 0 || strings.Contains(dir+"/", "/docs/") {
		return false
	}
	return !slices.ContainsFunc(trees[i].Exts, func(ext string) bool {
		return !slices.ContainsFunc(paths, func(p string) bool {
			base, ok := strings.CutSuffix(p, extGlob("", ext))
			return ok && under(base, trees[i].Dir) && under(dir, base)
		})
	})
}

// TrackedNames は、追跡しているファイルと、その祖先のディレクトリの path から、入力の名前（ディレクトリは末尾に `/`）への対応です。
func TrackedNames(tracked []string) map[string]string {
	out := map[string]string{}
	for _, f := range tracked {
		out[f] = f
		for i := strings.LastIndex(f, "/"); i > 0; i = strings.LastIndex(f[:i], "/") {
			out[f[:i]] = f[:i] + "/"
		}
	}
	return out
}

// CoversInput は、paths が入力 name（[TrackedNames] の値）を覆うかを返します。
func CoversInput(paths []string, name string) bool { return Covered(paths, PathInput(name)) }
