package main

import (
	"path"
	"regexp"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/orgdecl"
	"scripts/lib/xerrors"
)

const (
	// usecaseFile・accountsFile・ouFile は、-usecase のディレクトリの中で、break-glass の role の名前を持つファイル、
	// 対応表とメールの形を持つファイル、OU の階層を持つファイル。
	usecaseFile         = "main.tf"
	accountsFile        = "internal/organization/accounts.tf"
	ouFile              = "internal/organization/main.tf"
	policiesFile        = "internal/organization/policies.tf"
	breakGlassNameLocal = "break_glass_role_name"
)

var (
	errHCL = xerrors.New("ユースケースの Terraform を HCL として読めません")
	// errBreakGlassName は、usecase の main.tf の locals から break-glass の role の名前を決められないこと。
	errBreakGlassName = xerrors.New("break-glass の role の名前（locals の break_glass_role_name）を決められません")
	// errEmailRegex は、accounts.tf の precondition からメールの形の正規表現をただ1つに決められないこと。
	errEmailRegex = xerrors.New("accounts.tf からメールの形の正規表現をただ1つに決められません")
)

// organization は、organization-baseline の Terraform から読む、手順が守るべき形。対応表の行、OU の階層、
// メールの形、break-glass の StackSet の名前は Terraform が正本で、ここは写しを持たずに毎回読む（ADR-0031 決定12）。
type organization struct {
	members      []orgdecl.Member
	emailPattern *regexp.Regexp
	breakGlass   string
}

// readOrganization は、usecase のディレクトリ dir の Terraform を読む。project は break-glass の名前を組むのに使う。
func readOrganization(readFile func(string) ([]byte, error), dir, project string) (organization, error) {
	usecase, err := parseFile(readFile, path.Join(dir, usecaseFile))
	if err != nil {
		return organization{}, err
	}

	breakGlass, err := readBreakGlassName(usecase, project)
	if err != nil {
		return organization{}, err
	}

	accounts, err := parseFile(readFile, path.Join(dir, accountsFile))
	if err != nil {
		return organization{}, err
	}

	ous, err := parseFile(readFile, path.Join(dir, ouFile))
	if err != nil {
		return organization{}, err
	}

	hierarchy, err := orgdecl.OUHierarchy(ous)
	if err != nil {
		return organization{}, err
	}

	members, err := orgdecl.Members(accounts, hierarchy)
	if err != nil {
		return organization{}, err
	}

	pattern, err := readEmailPattern(accounts)
	if err != nil {
		return organization{}, err
	}

	return organization{members: members, emailPattern: pattern, breakGlass: breakGlass}, nil
}

// readBreakGlassName は、locals の break_glass_role_name を、var.project に project を入れて評価する。
func readBreakGlassName(body *hclsyntax.Body, project string) (string, error) {
	var found []*hclsyntax.Attribute

	for _, b := range body.Blocks {
		if b.Type == "locals" {
			if a, ok := b.Body.Attributes[breakGlassNameLocal]; ok {
				found = append(found, a)
			}
		}
	}

	if len(found) != 1 {
		return "", xerrors.Wrapf(errBreakGlassName, "%d 件", len(found))
	}

	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{
		"var": cty.ObjectVal(map[string]cty.Value{"project": cty.StringVal(project)}),
	}}

	v, diags := found[0].Expr.Value(ctx)
	if diags.HasErrors() || v.Type() != cty.String || !v.IsKnown() || v.IsNull() || v.AsString() == "" {
		return "", xerrors.Wrap(errBreakGlassName, "var.project だけを使う文字列の式ではありません")
	}

	return v.AsString(), nil
}

func parseFile(readFile func(string) ([]byte, error), name string) (*hclsyntax.Body, error) {
	src, err := readFile(name)
	if err != nil {
		return nil, xerrors.Join(errHCL, err)
	}

	file, diags := hclsyntax.ParseConfig(src, name, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, xerrors.Wrap(errHCL, diags.Error())
	}

	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, xerrors.Wrap(errHCL, name)
	}

	return body, nil
}

func envs(accounts []orgdecl.Member) []string {
	out := make([]string, len(accounts))
	for i, a := range accounts {
		out[i] = a.Env
	}

	return out
}

// readEmailPattern は、body の中のただ1つの regex("...") の正規表現（accounts.tf の precondition がメールに課す形）を返す。
func readEmailPattern(body *hclsyntax.Body) (*regexp.Regexp, error) {
	var patterns []string

	diags := hclsyntax.VisitAll(body, func(n hclsyntax.Node) hcl.Diagnostics {
		call, ok := n.(*hclsyntax.FunctionCallExpr)
		if !ok || call.Name != "regex" {
			return nil
		}

		if len(call.Args) != 2 {
			patterns = append(patterns, "")

			return nil
		}

		v, d := call.Args[0].Value(nil)
		if d.HasErrors() || v.Type() != cty.String || !v.IsKnown() || v.IsNull() {
			patterns = append(patterns, "")

			return nil
		}

		patterns = append(patterns, v.AsString())

		return nil
	})
	if diags.HasErrors() {
		return nil, xerrors.Wrap(errEmailRegex, diags.Error())
	}

	if len(patterns) != 1 || patterns[0] == "" {
		return nil, xerrors.Wrapf(errEmailRegex, "regex のリテラルが %d 件", len(patterns))
	}

	re, err := regexp.Compile(patterns[0])
	if err != nil {
		return nil, xerrors.Join(errEmailRegex, err)
	}

	return re, nil
}
