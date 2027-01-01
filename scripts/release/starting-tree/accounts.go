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
	accountID = regexp.MustCompile(`^[0-9]{12}$`)
	memberARN = regexp.MustCompile(`^arn:[^:]+:organizations::[0-9]{12}:account/o-[a-z0-9]+/([0-9]{12})$`)
)

// mockAccounts は、管理アカウントの root のテストが使う、例のアカウントです。
type mockAccounts struct{ management, member, memberARN string }

// mockIDs は、管理アカウントの root のテスト test から、管理アカウントの ID と、run accountsRun が env のアカウントに与える ID と ARN を返します。
// mock が違う ID を返すと、アカウントを比べる precondition が落ちます。
func mockIDs(test, env string) (mockAccounts, error) {
	r, err := readSource(test)
	if err != nil {
		return mockAccounts{}, err
	}

	management, err := managementID(r.body.Blocks)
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

	return memberPair(override, "values", management, "run "+accountsRun+" の "+target)
}

// defaultIDs は、Policy の入力を作るテスト test の mock が、どのメンバーのアカウントにも返す ID と ARN です。
// Policy の宣言は、入力のメンバーのアカウントをこの1つの値で読むので、これと違う ID を入れると、宣言の組と一致しません。
func defaultIDs(test string) (mockAccounts, error) {
	r, err := readSource(test)
	if err != nil {
		return mockAccounts{}, err
	}

	management, err := managementID(r.body.Blocks)
	if err != nil {
		return mockAccounts{}, err
	}

	account, err := defaultResource(r.body.Blocks, "aws_organizations_account")
	if err != nil {
		return mockAccounts{}, err
	}

	return memberPair(account, "defaults", management, "mock の既定の aws_organizations_account")
}

// memberPair は、b の属性 attr が持つ ID と ARN を、メンバーのアカウントの組として返します。組でなければ、name を名指して errShape。
func memberPair(b *hclsyntax.Block, attr, management, name string) (mockAccounts, error) {
	id, arn := constant(b, attr, "id"), constant(b, attr, "arn")
	if found := memberARN.FindStringSubmatch(arn); found == nil || found[1] != id || id == management {
		return mockAccounts{}, xerrors.Wrapf(errShape, "%s の ID %q と ARN %q が、メンバーのアカウントの組ではありません", name, id, arn)
	}

	return mockAccounts{management: management, member: id, memberARN: arn}, nil
}

// defaultResource は、別名の無い mock_provider "aws" の、種類 kind の mock_resource です。
func defaultResource(blocks hclsyntax.Blocks, kind string) (*hclsyntax.Block, error) {
	provider, err := one(blocks, "別名の無い mock_provider \"aws\"", func(b *hclsyntax.Block) bool {
		return b.Type == "mock_provider" && slices.Equal(b.Labels, []string{"aws"}) && b.Body.Attributes["alias"] == nil
	})
	if err != nil {
		return nil, err
	}

	return one(provider.Body.Blocks, kind+" の mock_resource", func(b *hclsyntax.Block) bool {
		return b.Type == "mock_resource" && slices.Equal(b.Labels, []string{kind})
	})
}

// managementID は、別名の無い mock_provider "aws" の組織が返す、管理アカウントの ID です。
func managementID(blocks hclsyntax.Blocks) (string, error) {
	organization, err := defaultResource(blocks, "aws_organizations_organization")
	if err != nil {
		return "", err
	}

	id := constant(organization, "defaults", "master_account_id")
	if !accountID.MatchString(id) {
		return "", xerrors.Wrapf(errShape, "組織の mock の master_account_id %q が、アカウントの ID ではありません", id)
	}

	return id, nil
}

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

// constant は、b の属性 attr の object が key に持つ文字列です。定数の文字列でなければ空。
func constant(b *hclsyntax.Block, attr, key string) string {
	a := b.Body.Attributes[attr]
	if a == nil {
		return ""
	}

	v, diags := a.Expr.Value(nil)
	if diags.HasErrors() || !v.Type().IsObjectType() || !v.Type().HasAttribute(key) {
		return ""
	}

	s := v.GetAttr(key)
	if s.Type() != cty.String || s.IsNull() {
		return ""
	}

	return s.AsString()
}

// openMockedOutput は、run withoutCenterRun が差し替える出力の、空の bootstrapping_account_ids に env のアカウントを入れます。
func openMockedOutput(test, env string) (string, error) {
	return swapMockedOutput(test, env, func(id string) (cty.Value, string) {
		return cty.EmptyObjectVal, fmt.Sprintf("{ %q = %q }", env, id)
	})
}

// closeMockedOutput は、[openMockedOutput] が入れた env のアカウントを外し、空に戻します。
func closeMockedOutput(test, env string) (string, error) {
	return swapMockedOutput(test, env, func(id string) (cty.Value, string) {
		return cty.ObjectVal(map[string]cty.Value{env: cty.StringVal(id)}), "{}"
	})
}

// swapMockedOutput は、run withoutCenterRun が差し替える bootstrapping_account_ids を、値が from のときだけ字面 to に替えます。from と to は、
// env のアカウントの ID から forms が決めます。
func swapMockedOutput(test, env string, forms func(id string) (from cty.Value, to string)) (string, error) {
	ids, err := mockIDs(test, env)
	if err != nil {
		return "", err
	}

	from, to := forms(ids.member)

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

	if v, diags := value.Value(nil); diags.HasErrors() || !v.RawEquals(from) {
		return "", xerrors.Wrapf(errShape, "run %s の %s が、替える前の値ではありません", withoutCenterRun, bootstrappingOutput)
	}

	at := value.Range()

	return test[:at.Start.Byte] + to + test[at.End.Byte:], nil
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
