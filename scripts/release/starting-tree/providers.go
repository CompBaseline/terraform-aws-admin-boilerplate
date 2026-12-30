package main

import (
	_ "embed"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/xerrors"
)

// currentAccountData は、管理アカウントの provider が読む data source のうち、立ち上げの仕組みが要るものです。
const currentAccountData = `data "aws_caller_identity" "current" {}

data "aws_partition" "current" {}
`

// memberProviderText は、メンバーのアカウントへ入る provider の仕組みです。{e} は env、{p} は project、{r} はリージョンの式。
//
//go:embed templates/member-provider-text.txt
var memberProviderText string

// memberMockText は、メンバーのアカウントの provider の mock と、そのアカウントの ID と ARN です。ARN は、deployment-identity の入力の検証が形を見る。{a} は ID、{arn} は ARN、{account} は resource のアドレス、{r} はリージョンの式。
//
//go:embed templates/member-mock-text.txt
var memberMockText string

const providersTestHead = `# 立ち上げの中のメンバーの provider が引き受ける role を、呼び出し元の session の発行元で選ぶ分岐を固定する。
`

// memberModuleRun は、メンバーの module が、その env とアカウントの provider で呼ばれることを見る run です。{n} は env を識別子にした名前。
//
//go:embed templates/member-module-run.txt
var memberModuleRun string

// issuerCase は、session の発行元1つと、引き受けるはずの role です。
type issuerCase struct {
	name, issuer, role, kind, message string
}

// bootstrapReadRole は、plan のときに引き受ける role の path と名前です。
const bootstrapReadRole = "bootstrap/{p}-bootstrap-read"

// issuerCases は、分岐の両側と、apply-identity の role に似て違う発行元です。{m} は管理アカウントの ID。
var issuerCases = []issuerCase{
	{"apply_identity_assumes_organization_access_role", "arn:aws:iam::{m}:role/{p}-admin-ci-apply-identity", "OrganizationAccountAccessRole", "apply", "apply-identity の role の session"},
	{"plan_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/{p}-admin-ci-plan", bootstrapReadRole, "plan", "plan の role の session"},
	{"near_name_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/{p}-admin-ci-apply", bootstrapReadRole, "plan", "apply-identity に名前の近い role の session"},
	{"other_path_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/other/{p}-admin-ci-apply-identity", bootstrapReadRole, "plan", "apply-identity と path の違う role の session"},
	{"break_glass_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/break-glass/{p}-break-glass", bootstrapReadRole, "plan", "管理アカウントの break-glass の role の session"},
	{"other_principal_assumes_bootstrap_read_role", "", bootstrapReadRole, "plan", "発行元を持たない主体"},
}

//go:embed templates/issuer-run-text.txt
var issuerRunText string

// fill は、text の {鍵} を values の値に替えます。値の中の {鍵} は替えません。
func fill(text string, values map[string]string) string {
	pairs := make([]string, 0, 2*len(values))
	for k, v := range values {
		pairs = append(pairs, "{"+k+"}", v)
	}

	return strings.NewReplacer(pairs...).Replace(text)
}

// addMemberProvider は、管理アカウントの identity root の providers.tf に、env のアカウントへ入る provider とその仕組みを足します。
// リージョンは、管理アカウントの別名の無い provider と同じにします。
func addMemberProvider(src, project, env string) (string, error) {
	r, err := readSource(src)
	if err != nil {
		return "", err
	}

	region, err := r.defaultRegion()
	if err != nil {
		return "", err
	}

	for _, b := range r.body.Blocks {
		if b.Type == "data" && len(b.Labels) == 2 && b.Labels[1] == "current" {
			return "", xerrors.Wrapf(errShape, "管理アカウントの providers.tf に data.%s.current が既に在ります", b.Labels[0])
		}
	}

	return strings.TrimRight(src, "\n") + "\n\n" + currentAccountData + fill(memberProviderText, map[string]string{"e": env, "p": project, "r": region}), nil
}

// defaultRegion は、別名の無い provider "aws" の region の式です。1つに決まらなければ errShape。
func (r rootSource) defaultRegion() (string, error) {
	var found []string

	for _, b := range r.body.Blocks {
		if b.Type != "provider" || !slices.Equal(b.Labels, []string{"aws"}) || b.Body.Attributes["alias"] != nil {
			continue
		}

		if a := b.Body.Attributes["region"]; a != nil {
			found = append(found, r.text(a.Expr))
		}
	}

	if len(found) != 1 {
		return "", xerrors.Wrapf(errShape, "別名の無い provider \"aws\" の region が %d 個です", len(found))
	}

	return found[0], nil
}

// addMemberMock は、管理アカウントの root のテスト test の最初の run の前に、env のアカウント ids の provider の mock を足します。
func addMemberMock(test, region, env string, ids mockAccounts) (string, error) {
	at, err := firstRun(test)
	if err != nil {
		return "", err
	}

	mock := fill(memberMockText, map[string]string{"a": ids.member, "account": memberAccount(env), "arn": ids.memberARN, "e": env, "r": region})

	return strings.TrimRight(test[:at], "\n") + "\n" + mock + "\n" + test[at:], nil
}

// firstRun は、最初の run の行頭の位置です。直前に続くコメントは run と一緒に扱います。
func firstRun(test string) (int, error) {
	body, err := parseBody(test, adminImportsTest)
	if err != nil {
		return 0, err
	}

	i := slices.IndexFunc(body.Blocks, func(b *hclsyntax.Block) bool { return b.Type == "run" })
	if i < 0 {
		return 0, xerrors.Wrapf(errShape, "%s に run がありません", adminImportsTest)
	}

	at := body.Blocks[i].TypeRange.Start.Byte
	for at > 0 {
		prev := strings.LastIndexByte(test[:at-1], '\n') + 1
		if !strings.HasPrefix(test[prev:at], "#") {
			break
		}

		at = prev
	}

	return at, nil
}

// memberProvidersTest は、引き受ける role の分岐を固定するテストを作ります。mock と override は、env の mock を足した test のものを写します。
func memberProvidersTest(test, project, env string) (string, error) {
	ids, err := mockIDs(test, env)
	if err != nil {
		return "", err
	}

	at, err := firstRun(test)
	if err != nil {
		return "", err
	}

	_, mocks, ok := strings.Cut(test[:at], "mock_provider ")
	if !ok {
		return "", xerrors.Wrapf(errShape, "%s に mock_provider がありません", adminImportsTest)
	}

	values := map[string]string{"a": ids.member, "e": env, "m": ids.management, "n": identifier(env), "p": project}

	var out strings.Builder

	out.WriteString(providersTestHead + "mock_provider " + strings.TrimRight(mocks, "\n") + "\n")

	for _, c := range issuerCases {
		run := fill(issuerRunText, map[string]string{"name": c.name, "issuer": c.issuer, "role": c.role, "kind": c.kind, "message": c.message})
		out.WriteString(fill(run, values))
	}

	out.WriteString(fill(memberModuleRun, values))

	return out.String(), nil
}
