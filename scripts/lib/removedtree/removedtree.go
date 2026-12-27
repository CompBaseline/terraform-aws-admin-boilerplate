// Package removedtree は、取り除く区分をすべて取り除いた後の木で走らせる線の検証の検査を決める。呼び手の workflow
// （[Group]）の job と、それを照らす検査と生成器は、ここを通す。
//
// 走らせる検査は、線の検証の検査（[checksdecl.Decl.TreeCheckDecls]）から [Excluded] を引いたもの。除外は
// 理由を持つ閉じた一覧で、線の検証の検査に無い名前を持てば誤りにする。検査を足したら、呼び手が追随するか、
// 除外に理由を書くかのどちらかになる。
package removedtree

import (
	"maps"
	"slices"

	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

// Input は、各検査の reusable workflow が持つ、取り除いた後の木で走らせるかの入力の名前。
const Input = "remove_samples"

// byRemovedIaCScan は、取り除いた後の木で IaC の走査の4つを既に持つ job を名指す理由。
const byRemovedIaCScan = "sample-remove-scan の removed-iac-scan が取り除いた後の木で持つ"

// byItself は、取り除いた後の木で検査を走らせる検査を名指す理由。
const byItself = "取り除いた後の木で検査を走らせる検査そのもの"

// Excluded は、取り除いた後の木で呼ばない線の検証の検査と、その理由。
var Excluded = map[string]string{
	"sample-remove-check": "取り除く道具の検査で、取り除いた後の木には無い",
	"sample-remove-scan":  "取り除いた後の木の lint・terraform validate・terraform test・IaC の走査（removed-tf-lint・removed-tf-validate-test・removed-iac-scan）を走らせる検査そのもの",
	"sample-remove-tree":  "取り除いた後の木で Policy を走らせる検査そのもの",
	"removed-tree-verify": byItself,
	"removed-tree-rest":   byItself,
	"terraform-gates":     "取り除いた後の木の fmt は sample-remove-check が、静的検査は sample-remove-scan の removed-tf-lint が、validate・test は同じ検査の removed-tf-validate-test が、Policy は sample-remove-tree が持つ。moved-detect は、取り除きが moved を伴わずに宣言を消すので、取り除いた後の木では落ちるのが正しい",
	"infra-code-gate":     "sample-remove-scan の removed-tf-lint が取り除いた後の木で持つ",
	"checkov":             byRemovedIaCScan,
	"kics":                byRemovedIaCScan,
	"semgrep":             byRemovedIaCScan,
	"trivy-config":        byRemovedIaCScan,
	"zizmor":              "結果を SARIF で既定ブランチの code scanning へ送る。取り除いた後の木の結果は送れず、送る workflow を木の検査から呼ぶことを required-check-lint が拒む",
}

// ErrStaleExclusion は、除外か組が線の検証の検査に無い名前を持つこと。
var ErrStaleExclusion = xerrors.New("❌ 取り除いた後の木の除外か組が、線の検証の検査に無い名前を持ちます")

// Checks は、取り除いた後の木で走らせる検査の宣言を、宣言の順に返します。[Excluded] か [Verify] の名前のどれかが線の
// 検証の検査に無ければ [ErrStaleExclusion] を返す。
func Checks(d checksdecl.Decl) ([]checksdecl.Check, error) {
	tree := d.TreeCheckDecls()

	var stale []string
	for _, name := range append(slices.Collect(maps.Keys(Excluded)), Verify.names...) {
		if !slices.ContainsFunc(tree, func(c checksdecl.Check) bool { return c.Name == name }) {
			stale = append(stale, name)
		}
	}
	if len(stale) > 0 {
		slices.Sort(stale)
		return nil, xerrors.Wrap(ErrStaleExclusion, checksdecl.JoinNames(stale))
	}

	var out []checksdecl.Check
	for _, c := range tree {
		if _, ok := Excluded[c.Name]; !ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// Group は、取り除いた後の木で走らせる検査の組。組ごとに、呼び手の workflow と、gate がそれを選ぶ印（宣言の select）が違う。
type Group struct {
	// Check は、組の検査を走らせる検査の名前。
	Check string
	// Workflow は、その呼び手の workflow のファイル名。
	Workflow string
	// names は、組が走らせる検査の名前。空なら、ほかの組が名指さない検査のすべて。
	names []string
}

var (
	// Verify は、落ちたときに直すのに元の作業の文脈が要る検査の組。変更が取り除きに関わるときに走る。
	Verify = Group{Check: "removed-tree-verify", Workflow: "removed-tree-verify.yaml", names: []string{"go-lint", "go-test"}}
	// Rest は、残りの検査の組。検査を足すとここに入る。
	Rest = Group{Check: "removed-tree-rest", Workflow: "removed-tree-rest.yaml"}
)

// Groups は、組の一覧を返します。
func Groups() []Group { return []Group{Verify, Rest} }

// Names は、組が名指す検査の名前を返します。[Rest] は空を返す。
func (g Group) Names() []string { return slices.Clone(g.names) }

// Artifact は、組の呼び手が取り除きの差分を上げる artifact の名前を返します。1つの run が両方の組を呼ぶので、組ごとに違う。
func (g Group) Artifact() string { return "sample-removal-" + g.Check }

// In は、宣言 d が組の検査を持つかを返します。
func (g Group) In(d checksdecl.Decl) bool { return slices.Contains(d.Names(), g.Check) }

// Checks は、[Checks] のうち組が走らせるものを、宣言の順に返します。
func (g Group) Checks(d checksdecl.Decl) ([]checksdecl.Check, error) {
	all, err := Checks(d)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(c checksdecl.Check) bool {
		return slices.Contains(Verify.names, c.Name) != (g.Check == Verify.Check)
	}), nil
}
