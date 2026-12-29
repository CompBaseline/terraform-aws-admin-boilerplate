package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/cientry"
	"scripts/lib/xerrors"
)

// argHow は、完成の木の module の引数を、立ち上げの間だけの module へどう移すかです。
type argHow int

const (
	argCopy    argHow = iota // 完成の木の定数を写す。local は定義まで読む
	argCurrent               // いまの木の、管理アカウントの同じ module から取る
	argWrite                 // expr を書く。{n} は env を識別子にした名前、{e} は env
	argOmit                  // 書かない
)

type argRule struct {
	how  argHow
	expr string
}

const (
	stateBackend       = "state_backend"
	deploymentIdentity = "deployment_identity"

	retiringKeyID  = "retiring_output_key_id"
	retiringKeyARN = "retiring_output_key_arn"
	// retiringKeyExpr は、完成の木のメンバーの root が鍵の ARN を組む式。
	retiringKeyExpr = `"${split("key/", module.state_backend.state_key_arn)[0]}key/${local.retiring_output_key_id}"`

	accountIDs = "module.organization_baseline.account_ids"
)

// auditLocals は、log-archive の証跡の送り元を選ぶ local です。書く順に並べます。
var auditLocals = []string{"config_source_envs", "guardduty_retired_envs", "guardduty_finding_account_ids", "audit_evidence_sources"}

// serviceEnvs は、サービスの基盤へ引き渡す env です。
var serviceEnvs = []string{"dev", "stg", "prd"}

// stateBackendArgs は、env の state-backend の引数の移し方です。
func stateBackendArgs(env string) map[string]argRule {
	roles := make([]string, 0, 5) //nolint:mnd // 下の5つ
	for _, r := range []string{"plan", "apply", "apply_identity", "unlock_identity", "unlock"} {
		roles = append(roles, r+" = module.deployment_identity_{n}."+r+"_role_arn")
	}

	rules := map[string]argRule{
		"provision_service": {argWrite, "false"},
		"project":           {how: argCopy},
		"env":               {how: argCopy},
		"state_noncurrent_version_retention_days": {how: argCopy},
		"output_reader_permission_set_name":       {how: argCopy},
		"ci_role_arns":                            {argWrite, "{\n" + strings.Join(roles, "\n") + "\n}"},
	}

	if slices.Contains(serviceEnvs, env) {
		rules["service"] = argRule{how: argOmit}
	}

	return rules
}

// deploymentIdentityArgs は、env の deployment-identity の引数の移し方です。log-archive に自分の ID を渡すと、root を置いた後の呼び出しに
// 無い許可が付きます。
func deploymentIdentityArgs(env string) map[string]argRule {
	rules := map[string]argRule{
		"provision_service":       {argWrite, "false"},
		"service_cost_tag_active": {argWrite, "false"},
		"project":                 {how: argCopy},
		"env":                     {how: argCopy},
		"github":                  {how: argCurrent},
		"state_bucket_arn":        {argWrite, "module.state_backend_{n}.bucket_arn"},
		"state_key_arn":           {argWrite, "module.state_backend_{n}.state_key_arn"},
		"output_key_arn":          {argWrite, "local.member_" + retiringKeyARN},
		"plan_output_bucket_arn":  {argWrite, "module.state_backend_{n}.plan_output_bucket_arn"},
		"apply_output_bucket_arn": {argWrite, "module.state_backend_{n}.apply_output_bucket_arn"},
		"break_glass_arns":        {argWrite, `[local.member_break_glass_arns["{e}"]]`},
		"management_account_id":   {argWrite, "data.aws_caller_identity.current.account_id"},
	}

	if env == cientry.LedgerEnv {
		rules["audit_evidence_sources"] = argRule{argWrite, "local.audit_evidence_sources"}

		return rules
	}

	rules["log_archive_account_id"] = argRule{argWrite, accountIDs + `["` + cientry.LedgerEnv + `"]`}
	rules["ops_ledger_key_lookup"] = argRule{how: argOmit}
	rules["ops_ledger_key_account_id"] = argRule{how: argOmit}

	if slices.Contains(serviceEnvs, env) {
		rules["service"] = argRule{how: argOmit}
		rules["service_state_key_arn"] = argRule{how: argOmit}
		rules["image_registry_repositories"] = argRule{how: argCopy}
	} else {
		rules["organization_id"] = argRule{argWrite, "module.organization_baseline.organization.id"}
	}

	return rules
}

// rootSource は、root の .tf 1つの字面と、その最上位の中身です。
type rootSource struct {
	src  string
	body *hclsyntax.Body
}

func readSource(src string) (rootSource, error) {
	body, err := parseHCL(src)

	return rootSource{src, body}, err
}

func (r rootSource) text(e hcl.Expression) string {
	return string(e.Range().SliceBytes([]byte(r.src)))
}

// module は、usecase を呼ぶ module name の呼び出しを返します。ちょうど1つでない、source が違う、入れ子のブロックが在る、のどれも errShape。
func (r rootSource) module(name string) (*hclsyntax.Block, error) {
	var hits []*hclsyntax.Block

	for _, b := range r.body.Blocks {
		if b.Type == "module" && slices.Equal(b.Labels, []string{name}) {
			hits = append(hits, b)
		}
	}

	if len(hits) != 1 {
		return nil, xerrors.Wrapf(errShape, "module.%s の呼び出しが %d 個です", name, len(hits))
	}

	want := `"` + usecaseSource(name) + `"`
	if a := hits[0].Body.Attributes["source"]; a == nil || r.text(a.Expr) != want || len(hits[0].Body.Blocks) != 0 {
		return nil, xerrors.Wrapf(errShape, "module.%s が、%s だけを呼ぶ形ではありません", name, want)
	}

	return hits[0], nil
}

func usecaseSource(name string) string {
	return "../../../usecases/" + strings.ReplaceAll(name, "_", "-")
}

// local は、local name の式を返します。ちょうど1つでなければ errShape。
func (r rootSource) local(name string) (hclsyntax.Expression, error) {
	var hits []hclsyntax.Expression

	for _, b := range r.body.Blocks {
		if a := b.Body.Attributes[name]; b.Type == "locals" && a != nil {
			hits = append(hits, a.Expr)
		}
	}

	if len(hits) != 1 {
		return nil, xerrors.Wrapf(errShape, "local.%s が %d 個です", name, len(hits))
	}

	return hits[0], nil
}

// constant は、式 e の定数の字面を返します。local を1つ指すだけの式は、その定義を読みます。ほかを参照していれば errShape。
func (r rootSource) constant(e hclsyntax.Expression) (string, error) {
	if name, ok := strings.CutPrefix(r.text(e), "local."); ok {
		def, err := r.local(name)
		if err != nil {
			return "", err
		}

		e = def
	}

	if len(e.Variables()) != 0 {
		return "", xerrors.Wrapf(errShape, "%s は定数ではありません", r.text(e))
	}

	return r.text(e), nil
}

// temporaryModule は、完成の木の env の root の module name から、管理アカウントの identity root に立ち上げの間だけ置く呼び出しを作ります。
// 完成の木の引数の組が rules と違えば errShape。
func temporaryModule(complete, current rootSource, name, env string, rules map[string]argRule) (string, error) {
	call, err := complete.module(name)
	if err != nil {
		return "", err
	}

	admin, err := current.module(name)
	if err != nil {
		return "", err
	}

	args := slices.SortedFunc(maps.Values(call.Body.Attributes), func(a, b *hclsyntax.Attribute) int {
		return a.SrcRange.Start.Byte - b.SrcRange.Start.Byte
	})

	if err := sameArgs(args, rules, name); err != nil {
		return "", err
	}

	var out strings.Builder

	fmt.Fprintf(&out, "module %q {\nsource = %q\nproviders = {\naws = aws.%s\n}\n\n", name+"_"+identifier(env), usecaseSource(name), env)

	for _, a := range args {
		rule, ok := rules[a.Name]
		if !ok || rule.how == argOmit {
			continue
		}

		text, err := argText(rule, complete, a, current, admin, env)
		if err != nil {
			return "", err
		}

		fmt.Fprintf(&out, "%s = %s\n", a.Name, text)
	}

	out.WriteString("}\n")

	return out.String(), nil
}

// sameArgs は、完成の木の引数が、移し方を決めたものと過不足なく同じであることを確かめます。
func sameArgs(args []*hclsyntax.Attribute, rules map[string]argRule, name string) error {
	got := make([]string, 0, len(args))

	for _, a := range args {
		if a.Name != "source" {
			got = append(got, a.Name)
		}
	}

	slices.Sort(got)

	if want := slices.Sorted(maps.Keys(rules)); !slices.Equal(got, want) {
		return xerrors.Wrapf(errShape, "完成の木の module.%s の引数が、移し方を決めたものと違います（完成の木: %s / 決めたもの: %s）", name, strings.Join(got, ", "), strings.Join(want, ", "))
	}

	return nil
}

// argText は、引数 a を rule で移した後の式の字面です。admin は、いまの木の管理アカウントの同じ module。
func argText(rule argRule, complete rootSource, a *hclsyntax.Attribute, current rootSource, admin *hclsyntax.Block, env string) (string, error) {
	switch rule.how {
	case argWrite:
		return strings.NewReplacer("{n}", identifier(env), "{e}", env).Replace(rule.expr), nil
	case argCurrent:
		mine := admin.Body.Attributes[a.Name]
		if mine == nil {
			return "", xerrors.Wrapf(errShape, "管理アカウントの呼び出しに %s がありません", a.Name)
		}

		return current.constant(mine.Expr)
	case argCopy:
		return complete.constant(a.Expr)
	case argOmit:
	}

	return "", xerrors.Wrapf(errShape, "%s は書かない引数です", a.Name)
}

// identifier は、env を Terraform の識別子にします。
func identifier(env string) string { return strings.ReplaceAll(env, "-", "_") }

// temporaryLocals は、立ち上げの間だけの module が読む local を作ります。
func temporaryLocals(complete rootSource, env string) (string, error) {
	arn, err := complete.local(retiringKeyARN)
	if err != nil {
		return "", err
	}

	if got := complete.text(arn); got != retiringKeyExpr {
		return "", xerrors.Wrapf(errShape, "完成の木の local.%s の式が違います: %s", retiringKeyARN, got)
	}

	id, err := complete.local(retiringKeyID)
	if err != nil {
		return "", err
	}

	key, err := complete.constant(id)
	if err != nil {
		return "", err
	}

	var out strings.Builder

	out.WriteString(`locals {
# 立ち上げの中のメンバーの break-glass の role の ARN（organization-baseline/ADR-0203）。
member_break_glass_arns = {
for env, id in module.organization_baseline.bootstrapping_account_ids :
env => "arn:${data.aws_partition.current.partition}:iam::${id}:role${module.organization_baseline.member_break_glass_role.path}${module.organization_baseline.member_break_glass_role.name}"
}
}

locals {
# この鍵は、前の組織に在ったもの。引数 output_key_arn が無くなるまで、新しい組織へ apply しない。
`)
	fmt.Fprintf(&out, "member_%s = %s\n", retiringKeyID, key)
	fmt.Fprintf(&out, "member_%s = %s\n}\n", retiringKeyARN, strings.NewReplacer(
		"module.state_backend.", "module.state_backend_"+identifier(env)+".", "local."+retiringKeyID, "local.member_"+retiringKeyID).Replace(retiringKeyExpr))

	if env != cientry.LedgerEnv {
		return out.String(), nil
	}

	audit, err := auditSources(complete)

	return out.String() + "\n" + audit, err
}

// auditSources は、証跡の送り元を選ぶ local を写します。ID の取り先だけを、管理アカウントの root が持つものに替えます。
func auditSources(complete rootSource) (string, error) {
	var out strings.Builder

	out.WriteString("locals {\naccount_ids = merge(" + accountIDs + ", { admin = data.aws_caller_identity.current.account_id })\n\n")

	for _, name := range auditLocals {
		e, err := complete.local(name)
		if err != nil {
			return "", err
		}

		if err := onlyAudit(e, name); err != nil {
			return "", err
		}

		fmt.Fprintf(&out, "%s = %s\n", name, complete.text(e))
	}

	out.WriteString("}\n")

	return out.String(), nil
}

// onlyAudit は、証跡の送り元を選ぶ式が、写す local と ID の一覧のほかを参照しないことを確かめます。
func onlyAudit(e hclsyntax.Expression, name string) error {
	for _, v := range e.Variables() {
		ref := ""

		if len(v) > 1 && v.RootName() == "local" {
			if a, ok := v[1].(hcl.TraverseAttr); ok {
				ref = a.Name
			}
		}

		if ref != "account_ids" && !slices.Contains(auditLocals, ref) {
			return xerrors.Wrapf(errShape, "完成の木の local.%s が、写さないもの（%s）を参照しています", name, v.RootName())
		}
	}

	return nil
}

// addTemporaryModules は、管理アカウントの identity root の main.tf に、env の立ち上げの間だけの module と、それが読む local を足します。字下げと桁は揃えず、
// 作り直しの terraform fmt に任せます。
func addTemporaryModules(src, complete, env string) (string, error) {
	current, err := readSource(src)
	if err != nil {
		return "", err
	}

	member, err := readSource(complete)
	if err != nil {
		return "", err
	}

	backend, err := temporaryModule(member, current, stateBackend, env, stateBackendArgs(env))
	if err != nil {
		return "", err
	}

	identity, err := temporaryModule(member, current, deploymentIdentity, env, deploymentIdentityArgs(env))
	if err != nil {
		return "", err
	}

	locals, err := temporaryLocals(member, env)
	if err != nil {
		return "", err
	}

	return strings.TrimRight(src, "\n") + "\n\n" + strings.Join([]string{backend, identity, locals}, "\n"), nil
}
