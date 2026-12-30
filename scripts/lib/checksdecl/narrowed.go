package checksdecl

import (
	"path"
	"slices"
	"strings"
)

// narrowedChecks は、plan_env を持つ検査のほかに、paths を実際に読むものだけへ絞る検査です。
var narrowedChecks = []string{"terraform-gates", "iac-scan"}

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

// TerraformTrees は、絞る検査が拡張子の glob で読む木です。拡張子が木の実物と一致することは check-paths-lint が見ます。
func TerraformTrees() []TerraformTree {
	return []TerraformTree{
		{Dir: "usecases", Exts: []string{"tf", "hcl", "tftpl"}},
		{Dir: "modules", Exts: []string{"tf", "hcl"}},
		{Dir: "env", Exts: []string{"tf", "hcl"}},
	}
}

// Glob は、木の下のどの深さの、拡張子 ext のファイルにも当たる glob です。
func (t TerraformTree) Glob(ext string) string { return t.Dir + "/**/*." + ext }

// CoversTerraform は、paths が、ディレクトリ dir（[TerraformTrees] の木か、その下）の、検査が読むどの拡張子のファイルも、どの
// 深さでも覆うかを返します。glob の形で決め、いま在るファイルは見ません —— 在るファイルだけを並べた paths は、次に足す
// ファイルを落とします。dir がどの木の下でもなければ、dir の全部を覆うことを求めます。
func CoversTerraform(paths []string, dir string) bool {
	dir = path.Clean(dir)
	if Covered(paths, Input{Name: dir, Kind: InputTree, Target: dir}) {
		return true
	}
	for _, t := range TerraformTrees() {
		if dir != t.Dir && !strings.HasPrefix(dir, t.Dir+"/") {
			continue
		}
		return !slices.ContainsFunc(t.Exts, func(ext string) bool { return !slices.Contains(paths, t.Glob(ext)) })
	}
	return false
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

// CoversInput は、paths が入力 name（[TrackedNames] の値）を覆うかを返します。Terraform の木か、その下のディレクトリは、検査が
// 読む拡張子の全部を覆えば覆います。
func CoversInput(paths []string, name string) bool {
	return Covered(paths, PathInput(name)) || strings.HasSuffix(name, "/") && CoversTerraform(paths, name)
}
