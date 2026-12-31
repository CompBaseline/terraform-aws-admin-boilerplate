package main

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/bootstrapclose"
	"scripts/lib/checksdecl"
	"scripts/lib/checktriggers"
	"scripts/lib/cientry"
	"scripts/lib/egressdecl"
	"scripts/lib/goimports"
	"scripts/lib/makedb"
	"scripts/lib/tffiles"
	"scripts/lib/tflock"
	"scripts/lib/xerrors"
)

// gatesCheck は、terraform test を走らせる検査。テストが読むファイルは、この検査だけの入力になる。
const gatesCheck = "terraform-gates"

// requiredInputs は、道具が既定の場所から読むので、コードにも make の展開にも名前が出ない入力。
var requiredInputs = map[string][]string{
	gatesCheck: {".tflint.hcl", ".gitignore"},
	"iac-scan": {"docker-compose.yaml", "docker/images-pin.toml"},
}

// goNameReasons は、道具のコードの字面に在っても、検査の入力として求めないディレクトリと、その理由。
var goNameReasons = map[string]string{
	".github/workflows/": "workflow の置き場の名前。検査が読む workflow は、名前ごとに別に求める",
	".makefiles/":        "make の定義の置き場の名前。検査が読む定義は job-tools-lint が確かめる",
	"conftest/":          "Conftest の道具の名前。読む Policy は、下のディレクトリの名前で別に求める",
	"docker/":            "docker の道具の名前",
	"docs/adr/":          "ADR を番号で引く lib の既定の置き場。引くのは infra-code-gate decl だけで、その判定は、ADR も入力に持つ必須の検査 infra-code-gate が同じ Pull Request で出す",
	"python/":            "道具の名前",
	"scripts/":           "go の作業ディレクトリ。道具の package と lib は、それぞれ別に求める",
	"scripts/lib/":       "lib の置き場の名前。読む lib は import から導く",
}

// planNameReasons は、env ごとの plan の検査でだけ、入力として求めない名前と、その理由。
var planNameReasons = map[string]string{
	"env/":      "root の置き場の名前。読む root は planGlobs が足す",
	"modules/":  "module の置き場の名前。読む module は planGlobs が root から導く",
	"usecases/": "usecase の置き場の名前。読む usecase は planGlobs が root から導く",
	"usecases/organization-baseline/internal/organization/policies.tf": "role の一覧の写し先（cientry.StateWriterSCPFile）。読むのはテストだけで、plan は読まない",
}

// deriversOf は、宣言 decl の、paths を導く検査とその導き方を返します。名前で決まる検査が宣言に無くても、その名前を含める
// （[derived] が落とす）。
func deriversOf(decl checksdecl.Decl) map[string]deriver {
	out := map[string]deriver{}
	derive := func(repo string, c checksdecl.Check, db makedb.DB, tracked []string) (want, findings []string, err error) {
		return deriveNarrowed(repo, decl, c, db, tracked)
	}
	for _, n := range checksdecl.NarrowedNames() {
		out[n] = derive
	}
	for _, c := range decl.Narrowed() {
		out[c.Name] = derive
	}
	return out
}

// deriveNarrowed は、[derivePaths] の並びに Terraform の木の拡張子の glob を足し、検査が読むものが paths から漏れていれば、
// その文を findings に足して返します。
func deriveNarrowed(repo string, decl checksdecl.Decl, c checksdecl.Check, db makedb.DB, tracked []string) (want, findings []string, err error) {
	walk, err := checktriggers.WalkCheck(repo, decl, c)
	if err != nil {
		return nil, nil, xerrors.Join(errUnreadable, err)
	}
	want, findings, launched, err := derivePaths(repo, c, walk, db)
	if err != nil {
		return nil, nil, err
	}
	need := map[string]string{}
	add := func(name, why string) {
		if need[name] == "" {
			need[name] = why
		}
	}
	for _, in := range walk.Inputs() {
		add(in.Name, "workflow か、そこから辿る定義")
	}
	for _, n := range requiredInputs[c.Name] {
		add(n, "道具が既定の場所から読む")
	}
	deps, err := goimports.Closure(repo, launched)
	if err != nil {
		return nil, nil, xerrors.Join(errUnreadable, err)
	}
	names, err := goNames(repo, slices.Concat(launched, deps), tracked)
	if err != nil {
		return nil, nil, err
	}
	for n, at := range names {
		if goNameReasons[n] == "" && (c.PlanEnv == "" || planNameReasons[n] == "") {
			add(n, at+" が名指す")
		}
	}
	// 読まない usecase の式は、検査の入力を決めない。
	read := slices.DeleteFunc(slices.Clone(tracked), func(f string) bool {
		return isTerraform(f) && !slices.ContainsFunc(want, func(g string) bool { return checksdecl.MatchGlob(g, f) })
	})
	refs, msgs, err := terraformRefs(repo, read, tracked, c.Name == gatesCheck)
	if err != nil {
		return nil, nil, err
	}
	findings = append(findings, msgs...)
	for n, at := range refs {
		add(n, at+" が読む")
	}
	return want, slices.Concat(findings, missingInputs(c.Name, want, need), treeFindings(repo, tracked)), nil
}

// missingInputs は、入力 need（値は読む側の説明）のうち paths が覆わないものを、名前の順に文で返します。
func missingInputs(check string, paths []string, need map[string]string) []string {
	var out []string
	for _, n := range slices.Sorted(maps.Keys(need)) {
		if !checksdecl.CoversInput(paths, n) {
			out = append(out, fmt.Sprintf("検査 %s の入力 %s（%s）が paths にありません", check, n, need[n]))
		}
	}
	return out
}

// isTreeGlob は、p が Terraform の木の全体か、木の中の拡張子の glob（導く部分）かを返します。
func isTreeGlob(p string) bool {
	for _, t := range checksdecl.TerraformTrees() {
		if p == t.Dir+"/**" || strings.HasPrefix(p, t.Dir+"/**/*.") || strings.HasPrefix(p, t.Dir+"/") && slices.ContainsFunc(t.Exts, func(e string) bool { return strings.HasSuffix(p, "/*."+e) }) {
			return true
		}
	}
	return false
}

// isTerraform は、f が Terraform の木のファイルかを返します。
func isTerraform(f string) bool {
	return slices.ContainsFunc(checksdecl.TerraformTrees(), func(t checksdecl.TerraformTree) bool { return strings.HasPrefix(f, t.Dir+"/") })
}

// planGlobs は、検査 c が読む Terraform の木の拡張子の glob を返します。plan の検査は、その env の root と、root が呼ぶ usecase・module
// だけを読む。ほかに、立ち上げを閉じる順序の判定が読む identity root の .tf を足す —— 管理アカウントの plan は、どの env に root が
// 在るかも見る。.tftpl は、置く usecase が限られ、当たるファイルの無い glob を宣言に置けないので、木の全体の glob にする。
func planGlobs(repo string, c checksdecl.Check) ([]string, error) {
	if c.PlanEnv == "" {
		return treeGlobs(), nil
	}
	dirs, err := egressdecl.PlanDirs(repo, c.PlanEnv)
	if err != nil {
		return nil, xerrors.Join(errUnreadable, err)
	}
	raw, err := fs.ReadFile(os.DirFS(repo), bootstrapclose.DeclFile)
	if err != nil {
		return nil, xerrors.Join(errUnreadable, err)
	}
	decl, err := bootstrapclose.ParseDecl(raw)
	if err != nil {
		return nil, xerrors.Join(errUnreadable, err)
	}
	var out []string
	for _, t := range checksdecl.TerraformTrees() {
		for _, e := range t.Exts {
			if e == "tftpl" {
				out = append(out, t.Glob(e))
				continue
			}
			for _, d := range dirs {
				if strings.HasPrefix(d, t.Dir+"/") {
					out = append(out, checksdecl.TerraformTree{Dir: d}.Glob(e))
				}
			}
		}
	}
	if c.PlanEnv == decl.ManagementEnv {
		return append(out, "env/*/identity/*.tf"), nil
	}
	return append(out, cientry.RootIdentity.Dir(decl.ManagementEnv)+"/*.tf"), nil
}

// treeGlobs は、Terraform の木を読む拡張子の glob を、木の宣言の順に返します。
func treeGlobs() []string { return extGlobs(checksdecl.TerraformTrees()) }

// extGlobs は、木 trees を読む拡張子の glob を、木の順に返します。
func extGlobs(trees []checksdecl.TerraformTree) []string {
	var out []string
	for _, t := range trees {
		for _, e := range t.Exts {
			out = append(out, t.Glob(e))
		}
	}
	return out
}

// treeFindings は、拡張子の glob で木（checksdecl.InputTrees）を読んでよいことを確かめます。木に在るどのファイルも、glob に当たるか、検査が
// 読まない md であること、当たるファイルの無い glob が無いこと、md が検査の入力になる形で置かれていないことを見る。
func treeFindings(repo string, tracked []string) []string {
	trees := checksdecl.InputTrees()
	globs := extGlobs(trees)
	hit := map[string]bool{}
	var out []string
	for _, f := range tracked {
		if !slices.ContainsFunc(trees, func(t checksdecl.TerraformTree) bool { return strings.HasPrefix(f, t.Dir+"/") }) {
			continue
		}
		if path.Ext(f) == ".md" {
			if msg := docFinding(repo, f, tracked); msg != "" {
				out = append(out, msg)
			}
			continue
		}
		i := slices.IndexFunc(globs, func(g string) bool { return checksdecl.MatchGlob(g, f) })
		if i < 0 {
			out = append(out, f+" の拡張子が、検査の paths の拡張子の一覧（scripts/lib/checksdecl の InputTrees）にありません")
			continue
		}
		hit[globs[i]] = true
	}
	for _, g := range globs {
		if !hit[g] {
			out = append(out, g+" に当たるファイルが1つもありません（scripts/lib/checksdecl の InputTrees から拡張子を外してください）")
		}
	}
	return out
}

// docFinding は、Terraform の木の md f が、検査の結果を変えうる置き方なら、その文を返します。変えないなら空。
func docFinding(repo, f string, tracked []string) string {
	info, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(f)))
	switch {
	case err != nil:
		return fmt.Sprintf("%s を確かめられません: %v", f, err)
	case !info.Mode().IsRegular():
		return f + " は通常のファイルではないので、検査の入力になります"
	}
	segs := strings.Split(path.Dir(f), "/")
	if i := slices.IndexFunc(segs, func(s string) bool { return tffiles.IsConfigName(s) || s == tflock.LockFile }); i >= 0 {
		return fmt.Sprintf("%s の祖先のディレクトリ %s が構成ファイルの名前なので、検査の入力になります", f, segs[i])
	}
	if len(segs) >= 3 && segs[0] == "usecases" && segs[2] == "reference" {
		if in := path.Join(segs[0], segs[1], segs[2], "tests/policy-input.tftest.hcl"); !slices.Contains(tracked, in) {
			return fmt.Sprintf("%s を持つ reference に %s がないので、この md だけで検査の対象が変わります", f, in)
		}
	}
	return ""
}
