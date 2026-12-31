package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/cientry"
	"scripts/lib/xerrors"
)

const (
	baselineUsecase  = "account-baseline"
	adminMain        = "env/admin/main.tf"
	adminOutputs     = "env/admin/outputs.tf"
	adminIdentity    = "env/admin/identity/main.tf"
	adminTests       = "env/admin/tests/"
	baselineTest     = adminTests + "account_baseline_wiring.tftest.hcl"
	ledgerLookupName = "ops_ledger_key_lookup"
)

// block は、名前で指す HCL のブロックです。labels は全部を書きます。無名の locals は attrs の集合で、override は target で、removed は target に書いた from で、別名の在る provider は
// alias で決めます。
type block struct {
	kind   string
	labels []string
	attrs  []string
	target string
	alias  string
}

func (b block) String() string {
	return strings.TrimSpace(fmt.Sprintf("%s %s %s%s%s", b.kind, strings.Join(b.labels, "."), strings.Join(b.attrs, ","), b.target, b.alias))
}

// baselineBlocks は、env/admin/main.tf の account-baseline の呼び出しと、それだけが使うブロックです。
// 残る側が使っていれば、開始の木の validate が落ちます。
var baselineBlocks = []block{
	{kind: "data", labels: []string{"aws_region", "current"}},
	{kind: "data", labels: []string{"aws_ssm_parameter", "account_ids"}},
	{kind: "data", labels: []string{"aws_ssm_parameter", "security_contact"}},
	{kind: "locals", attrs: []string{
		"audit_evidence_name", "config_delivery", "config_delivery_bucket_name", "config_delivery_key_alias_arn", "log_archive_account_id",
	}},
	{kind: "data", labels: []string{"aws_kms_key", "config_delivery"}},
	{kind: "module", labels: []string{"account_baseline"}},
}

// baselineOverrides は、残るテストの1ファイルごとに外す override です。
var baselineOverrides = []block{
	{kind: "override_data", target: "data.aws_ssm_parameter.account_ids"},
	{kind: "override_data", target: "data.aws_ssm_parameter.security_contact"},
	{kind: "override_module", target: "module.account_baseline"},
}

func editAdmin(t *tree) error {
	if err := t.edit(adminMain, func(s string) (string, error) { return dropBlocks(s, baselineBlocks) }); err != nil {
		return err
	}

	if err := t.edit(adminOutputs, func(s string) (string, error) {
		return dropBlocks(s, []block{{kind: "output", labels: []string{"config_delivery"}}})
	}); err != nil {
		return err
	}

	if err := t.remove(baselineTest); err != nil {
		return err
	}

	tests := t.files(func(f string) bool { return strings.HasPrefix(f, adminTests) && strings.HasSuffix(f, ".tftest.hcl") })
	if len(tests) == 0 {
		return xerrors.Wrapf(errShape, "%s に残るテストがありません", adminTests)
	}

	for _, f := range tests {
		if err := t.edit(f, func(s string) (string, error) { return dropBlocks(s, baselineOverrides) }); err != nil {
			return err
		}
	}

	return nil
}

// editLedgerLookup は、envs の identity root が運用の台帳の鍵を引くかを、on に替えます。鍵は log-archive に在り、すべての env を置くまで、
// 登録簿の段（editRegistry）と揃えて引かない。log-archive の root は、この値を持たない。
func editLedgerLookup(t *tree, envs []string, on bool) error {
	from, to := cty.BoolVal(!on), strconv.FormatBool(on)

	for _, env := range envs {
		if env == cientry.LedgerEnv {
			continue
		}

		file := "env/" + env + "/identity/main.tf"
		if err := t.edit(file, func(s string) (string, error) { return setLocal(s, ledgerLookupName, from, to) }); err != nil {
			return err
		}
	}

	return nil
}

func parseHCL(src string) (*hclsyntax.Body, error) {
	f, diags := hclsyntax.ParseConfig([]byte(src), "", hcl.InitialPos)
	if diags.HasErrors() {
		return nil, xerrors.Join(errShape, diags)
	}

	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil, xerrors.Wrap(errShape, "HCL の本体を読めません")
	}

	return body, nil
}

// dropBlocks は、want のブロックを、直前の行に続くコメントごと外します。どれもちょうど1つ無ければ errShape。
func dropBlocks(src string, want []block) (string, error) {
	body, err := parseHCL(src)
	if err != nil {
		return "", err
	}

	lines := strings.Split(src, "\n")
	drop := make([]bool, len(lines))

	for _, w := range want {
		hit, err := onlyBlock(src, body, w)
		if err != nil {
			return "", err
		}

		first, last := hit.TypeRange.Start.Line-1, hit.CloseBraceRange.End.Line-1
		for first > 0 && strings.HasPrefix(lines[first-1], "#") {
			first--
		}

		for i := first; i <= last; i++ {
			drop[i] = true
		}

		// 残すと、前後の空行が重なる。terraform fmt はそれを直さない。
		if last+1 < len(lines) && lines[last+1] == "" {
			drop[last+1] = true
		}
	}

	var out []string

	for i, l := range lines {
		if !drop[i] {
			out = append(out, l)
		}
	}

	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n", nil
}

// onlyBlock は、want に当たるただ1つのブロックを返します。1つでなければ errShape。
func onlyBlock(src string, body *hclsyntax.Body, want block) (*hclsyntax.Block, error) {
	var hit []*hclsyntax.Block

	for _, b := range body.Blocks {
		if want.matches(src, b) {
			hit = append(hit, b)
		}
	}

	if len(hit) != 1 {
		return nil, xerrors.Wrapf(errShape, "ブロック %s が %d 個です", want, len(hit))
	}

	return hit[0], nil
}

func (b block) matches(src string, got *hclsyntax.Block) bool {
	if got.Type != b.kind || !slices.Equal(got.Labels, b.labels) {
		return false
	}

	if b.attrs != nil {
		names := make([]string, 0, len(got.Body.Attributes))
		for n := range got.Body.Attributes {
			names = append(names, n)
		}

		slices.Sort(names)

		return slices.Equal(names, b.attrs)
	}

	if b.target != "" {
		name := "target"
		if b.kind == "removed" {
			name = "from"
		}

		a, ok := got.Body.Attributes[name]

		return ok && src[a.Expr.Range().Start.Byte:a.Expr.Range().End.Byte] == b.target
	}

	if b.alias != "" {
		a, ok := got.Body.Attributes["alias"]
		if !ok {
			return false
		}

		v, diags := a.Expr.Value(nil)

		return !diags.HasErrors() && v.RawEquals(cty.StringVal(b.alias))
	}

	return true
}

// setLocal は、値が from の local name を、字面 to に替えます。name がちょうど1つでないか、値が from でなければ errShape。
func setLocal(src, name string, from cty.Value, to string) (string, error) {
	body, err := parseHCL(src)
	if err != nil {
		return "", err
	}

	var hit []hcl.Range

	for _, b := range body.Blocks {
		if b.Type != "locals" {
			continue
		}

		if a, ok := b.Body.Attributes[name]; ok {
			v, diags := a.Expr.Value(nil)
			if diags.HasErrors() || !v.RawEquals(from) {
				return "", xerrors.Wrapf(errShape, "local.%s が、替える前の値ではありません", name)
			}

			hit = append(hit, a.Expr.Range())
		}
	}

	if len(hit) != 1 {
		return "", xerrors.Wrapf(errShape, "local.%s が %d 個です", name, len(hit))
	}

	return src[:hit[0].Start.Byte] + to + src[hit[0].End.Byte:], nil
}
