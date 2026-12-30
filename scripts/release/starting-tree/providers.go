package main

import (
	"regexp"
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
const memberProviderText = `
# 立ち上げの中のメンバーアカウントの provider（organization-baseline/ADR-0203、deployment-identity/ADR-0201 決定22）。
# 引き受けてよい主体は、管理アカウントの IAM の Allow とメンバーの role の信頼条件が限る。
data "aws_iam_session_context" "current" {
  arn = data.aws_caller_identity.current.arn
}

locals {
  # 引き受ける role と session の名前の末尾を1つの判定から決める。末尾は、CloudTrail でメンバーでの操作の出どころを見分ける。
  bootstrap_session_kind = data.aws_iam_session_context.current.issuer_arn == module.deployment_identity.apply_identity_role_arn ? "apply" : "plan"
  bootstrap_role = (
    local.bootstrap_session_kind == "apply"
    ? "role/OrganizationAccountAccessRole"
    : "role${module.organization_baseline.bootstrap_read_role.path}${module.organization_baseline.bootstrap_read_role.name}"
  )
  bootstrap_role_arns = {
    for env, id in module.organization_baseline.bootstrapping_account_ids :
    env => "arn:${data.aws_partition.current.partition}:iam::${id}:${local.bootstrap_role}"
  }
  bootstrap_session_names = {
    for env in keys(module.organization_baseline.bootstrapping_account_ids) :
    env => "{p}-${env}-bootstrap-${local.bootstrap_session_kind}"
  }
}

provider "aws" {
  alias  = "{e}"
  region = {r}

  assume_role {
    role_arn     = local.bootstrap_role_arns["{e}"]
    session_name = local.bootstrap_session_names["{e}"]
  }
}
`

// memberMockText は、メンバーのアカウントの provider の mock と、そのアカウントの ID と ARN です。ARN は、deployment-identity の入力の検証が形を見る。{a} は ID、{arn} は ARN、{r} はリージョンの式。
const memberMockText = `
mock_provider "aws" {
  alias = "{e}"

  mock_data "aws_caller_identity" {
    defaults = { account_id = "{a}" }
  }
  mock_data "aws_region" {
    defaults = { region = {r} }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
}

override_resource {
  target          = module.organization_baseline.module.organization.aws_organizations_account.this["{e}"]
  override_during = plan
  values          = { id = "{a}", arn = "{arn}" }
}
`

const providersTestHead = `# 立ち上げの中のメンバーの provider が引き受ける role を、呼び出し元の session の発行元で選ぶ分岐を固定する。
`

// memberModuleRun は、メンバーの module が、その env とアカウントの provider で呼ばれることを見る run です。{n} は env を識別子にした名前。
const memberModuleRun = `
run "member_modules_use_member_account" {
  command = plan

  assert {
    condition     = local.member_break_glass_arns == { "{e}" = "arn:aws:iam::{a}:role/break-glass/{p}-break-glass" }
    error_message = "メンバーの deployment-identity に渡す break-glass の ARN が、そのメンバーのアカウントの role の ARN になっていません。"
  }

  assert {
    condition     = strcontains(module.state_backend_{n}.bucket_name, "{p}-{e}-tfstate-{a}-")
    error_message = "メンバーの state-backend が、その env とメンバーのアカウントの provider で呼ばれていません。"
  }
}
`

// issuerCase は、session の発行元1つと、引き受けるはずの role です。
type issuerCase struct {
	name, issuer, role, kind, message string
}

// issuerCases は、分岐の両側と、apply-identity の role に似て違う発行元です。{m} は管理アカウントの ID。
var issuerCases = []issuerCase{
	{"apply_identity_assumes_organization_access_role", "arn:aws:iam::{m}:role/{p}-admin-ci-apply-identity", "OrganizationAccountAccessRole", "apply", "apply-identity の role の session"},
	{"plan_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/{p}-admin-ci-plan", "bootstrap/{p}-bootstrap-read", "plan", "plan の role の session"},
	{"near_name_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/{p}-admin-ci-apply", "bootstrap/{p}-bootstrap-read", "plan", "apply-identity に名前の近い role の session"},
	{"other_path_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/other/{p}-admin-ci-apply-identity", "bootstrap/{p}-bootstrap-read", "plan", "apply-identity と path の違う role の session"},
	{"break_glass_assumes_bootstrap_read_role", "arn:aws:iam::{m}:role/break-glass/{p}-break-glass", "bootstrap/{p}-bootstrap-read", "plan", "管理アカウントの break-glass の role の session"},
	{"other_principal_assumes_bootstrap_read_role", "", "bootstrap/{p}-bootstrap-read", "plan", "発行元を持たない主体"},
}

const issuerRunText = `
run "{name}" {
  command = plan

  override_data {
    target = data.aws_iam_session_context.current
    values = { issuer_arn = "{issuer}" }
  }

  assert {
    condition     = local.bootstrap_role_arns == { "{e}" = "arn:aws:iam::{a}:role/{role}" }
    error_message = "{message}で、メンバーの provider が引き受ける role が違います。"
  }

  assert {
    condition     = local.bootstrap_session_names == { "{e}" = "{p}-{e}-bootstrap-{kind}" }
    error_message = "{message}で、立ち上げの session の名前が違います。"
  }
}
`

// managementMock と memberMock は、管理アカウントの root のテストの mock が使う、例のアカウントの ID を取り出します。
var (
	managementMock = regexp.MustCompile(`master_account_id\s*=\s*"([0-9]{12})"`)
	memberMock     = regexp.MustCompile(`"(arn:[^"]*:account/o-[a-z0-9]+/([0-9]{12}))"`)
)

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

// mockAccounts は、管理アカウントの root のテストの mock が使う、例のアカウントです。
type mockAccounts struct{ management, member, memberARN string }

// mockIDs は、管理アカウントの root のテストの mock から、管理アカウントの ID と、それと違うメンバーの例の ID と ARN を返します。
func mockIDs(test string) (mockAccounts, error) {
	m := managementMock.FindStringSubmatch(test)
	if m == nil {
		return mockAccounts{}, xerrors.Wrapf(errShape, "%s の mock に管理アカウントの ID がありません", adminImportsTest)
	}

	for _, a := range memberMock.FindAllStringSubmatch(test, -1) {
		if a[2] != m[1] {
			return mockAccounts{management: m[1], member: a[2], memberARN: a[1]}, nil
		}
	}

	return mockAccounts{}, xerrors.Wrapf(errShape, "%s の mock に、管理アカウントと違うアカウントの ID がありません", adminImportsTest)
}

// addMemberMock は、管理アカウントの root のテスト test の最初の run の前に、env のアカウントの provider の mock を足します。
func addMemberMock(test, region, env string) (string, error) {
	ids, err := mockIDs(test)
	if err != nil {
		return "", err
	}

	at, err := firstRun(test)
	if err != nil {
		return "", err
	}

	mock := fill(memberMockText, map[string]string{"a": ids.member, "arn": ids.memberARN, "e": env, "r": region})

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
	ids, err := mockIDs(test)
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
