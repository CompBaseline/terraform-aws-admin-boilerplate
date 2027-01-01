// Package orgdecl は、organization-baseline の Terraform から、メンバーアカウントの env と、それを置く OU の階層を読みます。
// どちらも Terraform が正本で、読む側は写しを持ちません（ADR-0031 決定12）。
package orgdecl

import (
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/xerrors"
)

const (
	membersLocal   = "member_accounts"
	ouResourceType = "aws_organizations_organizational_unit"
)

var (
	// ErrNoMembers は、対応表（locals の member_accounts）が無いか、行が0件なこと。
	ErrNoMembers = xerrors.New("locals の member_accounts が無いか、行がありません")
	// ErrMembersShape は、対応表の形を解釈できないこと（key がリテラルでない、値が OU の参照でない、key の重複）。
	ErrMembersShape = xerrors.New("locals の member_accounts を解釈できません")
	// ErrOUShape は、OU の resource の階層（for_each と parent_id）を解釈できないこと。
	ErrOUShape = xerrors.New("OU の resource の階層を解釈できません")
)

// Member は、対応表の1行。OUPath は Root からその OU までの OU の名前の並び。
type Member struct {
	Env    string
	OUPath []string
}

// ouResource は、OU の resource の1つ。names は for_each の OU の名前、parent はその親の参照。
type ouResource struct {
	names  []string
	parent hclsyntax.Expression
}

// OUHierarchy は、OU の resource の名前と OU の名前から、Root からその OU までの OU の名前の並びへの写像を作る。
// parent_id は local.root_id（Root の直下）か、別の OU の resource の参照でなければならない。
func OUHierarchy(body *hclsyntax.Body) (map[string]map[string][]string, error) {
	resources, err := readOUResources(body)
	if err != nil {
		return nil, err
	}

	hierarchy := map[string]map[string][]string{}

	for name, r := range resources {
		parents, err := resolveOUParents(resources, name, nil)
		if err != nil {
			return nil, err
		}

		hierarchy[name] = map[string][]string{}
		for _, ou := range r.names {
			hierarchy[name][ou] = append(slices.Clone(parents), ou)
		}
	}

	return hierarchy, nil
}

// readOUResources は、OU の resource の名前から、その for_each の OU の名前と parent_id の式への写像を返す。
// OU の resource が1つも無いか、for_each か parent_id が読めなければ ErrOUShape。
func readOUResources(body *hclsyntax.Body) (map[string]ouResource, error) {
	resources := map[string]ouResource{}

	for _, b := range body.Blocks {
		if b.Type != "resource" || len(b.Labels) != 2 || b.Labels[0] != ouResourceType {
			continue
		}

		names, err := LiteralSet(b.Body.Attributes["for_each"])
		if err != nil {
			return nil, xerrors.Wrap(ErrOUShape, b.Labels[1]+": "+err.Error())
		}

		parent, ok := b.Body.Attributes["parent_id"]
		if !ok {
			return nil, xerrors.Wrap(ErrOUShape, b.Labels[1]+" に parent_id がありません")
		}

		resources[b.Labels[1]] = ouResource{names: names, parent: parent.Expr}
	}

	if len(resources) == 0 {
		return nil, xerrors.Wrap(ErrOUShape, ouResourceType+" がありません")
	}

	return resources, nil
}

// resolveOUParents は、OU の resource name の親を Root から順にたどった OU の名前の並びを返す（Root の直下なら空）。
// seen は、たどってきた resource の名前で、循環を検出する。
func resolveOUParents(resources map[string]ouResource, name string, seen []string) ([]string, error) {
	if slices.Contains(seen, name) {
		return nil, xerrors.Wrap(ErrOUShape, "parent_id が循環しています: "+strings.Join(append(seen, name), " → "))
	}

	r, ok := resources[name]
	if !ok {
		return nil, xerrors.Wrap(ErrOUShape, ouResourceType+"."+name+" がありません")
	}

	st, ok := r.parent.(*hclsyntax.ScopeTraversalExpr)
	if !ok {
		return nil, xerrors.Wrap(ErrOUShape, name+" の parent_id が参照ではありません")
	}

	if isRootRef(st.Traversal) {
		return nil, nil
	}

	parentRes, ou, err := ouRef(st.Traversal)
	if err != nil {
		return nil, xerrors.Wrap(ErrOUShape, name+" の parent_id: "+err.Error())
	}

	above, err := resolveOUParents(resources, parentRes, append(seen, name))
	if err != nil {
		return nil, err
	}

	if !slices.Contains(resources[parentRes].names, ou) {
		return nil, xerrors.Wrap(ErrOUShape, name+" の親 "+ou+" が "+parentRes+" の for_each にありません")
	}

	return append(slices.Clone(above), ou), nil
}

func isRootRef(tr hcl.Traversal) bool {
	if len(tr) != 2 || tr.RootName() != "local" {
		return false
	}

	a, ok := tr[1].(hcl.TraverseAttr)

	return ok && a.Name == "root_id"
}

// ouRef は、`aws_organizations_organizational_unit.<resource>["<OU>"].id` を読む。
func ouRef(tr hcl.Traversal) (string, string, error) {
	if len(tr) != 4 || tr.RootName() != ouResourceType {
		return "", "", errNotOURef
	}

	name, ok1 := tr[1].(hcl.TraverseAttr)
	index, ok2 := tr[2].(hcl.TraverseIndex)
	id, ok3 := tr[3].(hcl.TraverseAttr)

	if !ok1 || !ok2 || !ok3 || id.Name != "id" || index.Key.Type() != cty.String || !index.Key.IsKnown() || index.Key.IsNull() || index.Key.AsString() == "" {
		return "", "", errNotOURef
	}

	return name.Name, index.Key.AsString(), nil
}

var errNotOURef = xerrors.New("OU の resource の参照（aws_organizations_organizational_unit.<name>[\"<OU>\"].id）ではありません")

// LiteralSet は、`toset(["a", "b"])` の文字列を、並びのまま返す。ほかの形・空・重複は ErrNotLiteralSet。
func LiteralSet(attr *hclsyntax.Attribute) ([]string, error) {
	if attr == nil {
		return nil, ErrNotLiteralSet
	}

	call, ok := attr.Expr.(*hclsyntax.FunctionCallExpr)
	if !ok || call.Name != "toset" || len(call.Args) != 1 {
		return nil, ErrNotLiteralSet
	}

	tuple, ok := call.Args[0].(*hclsyntax.TupleConsExpr)
	if !ok || len(tuple.Exprs) == 0 {
		return nil, ErrNotLiteralSet
	}

	names := make([]string, 0, len(tuple.Exprs))

	for _, e := range tuple.Exprs {
		v, diags := e.Value(nil)
		if diags.HasErrors() || v.Type() != cty.String || !v.IsKnown() || v.IsNull() || v.AsString() == "" || slices.Contains(names, v.AsString()) {
			return nil, ErrNotLiteralSet
		}

		names = append(names, v.AsString())
	}

	return names, nil
}

// ErrNotLiteralSet は、for_each の式が LiteralSet の読める形でないこと。
var ErrNotLiteralSet = xerrors.New("for_each が、重複の無い空でない文字列の toset([...]) ではありません")

// Members は、body の locals の member_accounts を読み、env の昇順で返す。
func Members(body *hclsyntax.Body, hierarchy map[string]map[string][]string) ([]Member, error) {
	var found *hclsyntax.Attribute

	for _, b := range body.Blocks {
		if b.Type != "locals" {
			continue
		}

		if a, ok := b.Body.Attributes[membersLocal]; ok {
			if found != nil {
				return nil, xerrors.Wrap(ErrMembersShape, "member_accounts が2つの locals に在ります")
			}

			found = a
		}
	}

	if found == nil {
		return nil, ErrNoMembers
	}

	obj, ok := found.Expr.(*hclsyntax.ObjectConsExpr)
	if !ok {
		return nil, xerrors.Wrap(ErrMembersShape, "object の構文ではありません")
	}

	if len(obj.Items) == 0 {
		return nil, ErrNoMembers
	}

	accounts := make([]Member, 0, len(obj.Items))

	for _, item := range obj.Items {
		a, err := readMember(item, hierarchy)
		if err != nil {
			return nil, err
		}

		if slices.ContainsFunc(accounts, func(x Member) bool { return x.Env == a.Env }) {
			return nil, xerrors.Wrap(ErrMembersShape, "env "+a.Env+" が重複しています")
		}

		accounts = append(accounts, a)
	}

	slices.SortFunc(accounts, func(a, b Member) int { return strings.Compare(a.Env, b.Env) })

	return accounts, nil
}

// readMember は、`<env> = aws_organizations_organizational_unit.<name>["<OU>"].id` の1行を読む。
func readMember(item hclsyntax.ObjectConsItem, hierarchy map[string]map[string][]string) (Member, error) {
	key, diags := item.KeyExpr.Value(nil)
	if diags.HasErrors() || key.Type() != cty.String || !key.IsKnown() || key.IsNull() || key.AsString() == "" {
		return Member{}, xerrors.Wrap(ErrMembersShape, "key がリテラルの文字列ではありません")
	}

	env := key.AsString()

	st, ok := item.ValueExpr.(*hclsyntax.ScopeTraversalExpr)
	if !ok {
		return Member{}, xerrors.Wrap(ErrMembersShape, env+" の値が OU の参照ではありません")
	}

	res, ou, err := ouRef(st.Traversal)
	if err != nil {
		return Member{}, xerrors.Wrap(ErrMembersShape, env+": "+err.Error())
	}

	p, ok := hierarchy[res][ou]
	if !ok {
		return Member{}, xerrors.Wrap(ErrMembersShape, env+" の OU "+res+"[\""+ou+"\"] が main.tf にありません")
	}

	return Member{Env: env, OUPath: p}, nil
}
