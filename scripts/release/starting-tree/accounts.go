package main

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/xerrors"
)

const (
	// accountsRun は、メンバーのアカウントの ID を env ごとに決めている run。
	accountsRun = "admin_identity_center"
	// withoutCenterRun は、organization_baseline の出力を丸ごと差し替える run。
	withoutCenterRun = "without_identity_center"

	bootstrappingOutput = "bootstrapping_account_ids"
)

var (
	managementMock = regexp.MustCompile(`master_account_id\s*=\s*"([0-9]{12})"`)
	memberARN      = regexp.MustCompile(`^arn:[^:]+:organizations::[0-9]{12}:account/o-[a-z0-9]+/([0-9]{12})$`)
)

// mockAccounts は、管理アカウントの root のテストが使う、例のアカウントです。
type mockAccounts struct{ management, member, memberARN string }

// mockIDs は、管理アカウントの root のテスト test から、管理アカウントの ID と、run accountsRun が env のアカウントに与える ID と ARN を返します。
// mock が違う ID を返すと、アカウントを比べる precondition が落ちます。
func mockIDs(test, env string) (mockAccounts, error) {
	m := managementMock.FindStringSubmatch(test)
	if m == nil {
		return mockAccounts{}, xerrors.Wrapf(errShape, "%s の mock に管理アカウントの ID がありません", adminImportsTest)
	}

	r, err := readSource(test)
	if err != nil {
		return mockAccounts{}, err
	}

	run, err := one(r.body.Blocks, "run "+accountsRun, func(b *hclsyntax.Block) bool {
		return b.Type == "run" && slices.Equal(b.Labels, []string{accountsRun})
	})
	if err != nil {
		return mockAccounts{}, err
	}

	target := memberAccount(env)

	override, err := one(run.Body.Blocks, target+" の override_resource", func(b *hclsyntax.Block) bool {
		a := b.Body.Attributes["target"]

		return b.Type == "override_resource" && a != nil && r.text(a.Expr) == target
	})
	if err != nil {
		return mockAccounts{}, err
	}

	id, arn := overriddenAccount(override)
	if found := memberARN.FindStringSubmatch(arn); found == nil || found[1] != id || id == m[1] {
		return mockAccounts{}, xerrors.Wrapf(errShape, "run %s の %s の ID %q と ARN %q が、メンバーのアカウントの組ではありません", accountsRun, target, id, arn)
	}

	return mockAccounts{management: m[1], member: id, memberARN: arn}, nil
}

// memberAccount は、env のアカウントの resource のアドレスです。
func memberAccount(env string) string {
	return fmt.Sprintf("module.organization_baseline.module.organization.aws_organizations_account.this[%q]", env)
}

// one は、blocks のうち keep に当たるちょうど1つを返します。1つでなければ、name を名指して errShape。
func one(blocks hclsyntax.Blocks, name string, keep func(*hclsyntax.Block) bool) (*hclsyntax.Block, error) {
	var hits []*hclsyntax.Block

	for _, b := range blocks {
		if keep(b) {
			hits = append(hits, b)
		}
	}

	if len(hits) != 1 {
		return nil, xerrors.Wrapf(errShape, "%s が %d 個です", name, len(hits))
	}

	return hits[0], nil
}

// overriddenAccount は、アカウントの差し替え b の id と arn です。文字列の定数でなければ空。
func overriddenAccount(b *hclsyntax.Block) (id, arn string) {
	a := b.Body.Attributes["values"]
	if a == nil {
		return "", ""
	}

	v, diags := a.Expr.Value(nil)
	if diags.HasErrors() || !v.Type().IsObjectType() {
		return "", ""
	}

	read := func(name string) string {
		if !v.Type().HasAttribute(name) {
			return ""
		}

		s := v.GetAttr(name)
		if s.Type() != cty.String || s.IsNull() {
			return ""
		}

		return s.AsString()
	}

	return read("id"), read("arn")
}

// openMockedOutput は、run withoutCenterRun が差し替える出力の、空の bootstrapping_account_ids に env のアカウントを入れます。
func openMockedOutput(test, env string) (string, error) {
	ids, err := mockIDs(test, env)
	if err != nil {
		return "", err
	}

	r, err := readSource(test)
	if err != nil {
		return "", err
	}

	run, err := one(r.body.Blocks, "run "+withoutCenterRun, func(b *hclsyntax.Block) bool {
		return b.Type == "run" && slices.Equal(b.Labels, []string{withoutCenterRun})
	})
	if err != nil {
		return "", err
	}

	module, err := one(run.Body.Blocks, "run "+withoutCenterRun+" の organization_baseline の override_module", func(b *hclsyntax.Block) bool {
		a := b.Body.Attributes["target"]

		return b.Type == "override_module" && a != nil && r.text(a.Expr) == "module.organization_baseline"
	})
	if err != nil {
		return "", err
	}

	value, err := r.output(module, bootstrappingOutput)
	if err != nil {
		return "", err
	}

	if v, diags := value.Value(nil); diags.HasErrors() || !v.RawEquals(cty.EmptyObjectVal) {
		return "", xerrors.Wrapf(errShape, "run %s の %s が空ではありません", withoutCenterRun, bootstrappingOutput)
	}

	at := value.Range()

	return test[:at.Start.Byte] + fmt.Sprintf("{ %q = %q }", env, ids.member) + test[at.End.Byte:], nil
}

// output は、override_module の b の outputs のうち、name の値の式です。ちょうど1つでなければ errShape。
func (r rootSource) output(b *hclsyntax.Block, name string) (hclsyntax.Expression, error) {
	var hits []hclsyntax.Expression

	if a := b.Body.Attributes["outputs"]; a != nil {
		if o, ok := a.Expr.(*hclsyntax.ObjectConsExpr); ok {
			for _, item := range o.Items {
				if r.text(item.KeyExpr) == name {
					hits = append(hits, item.ValueExpr)
				}
			}
		}
	}

	if len(hits) != 1 {
		return nil, xerrors.Wrapf(errShape, "差し替える出力 %s が %d 個です", name, len(hits))
	}

	return hits[0], nil
}
