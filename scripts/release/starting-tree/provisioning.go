package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/xerrors"
)

// env の identity root のうち、払い出しを止めるときに変えるファイル。
const (
	rootMain        = "main.tf"
	rootImportsTest = "tests/imports.tftest.hcl"
	rootPolicyInput = "tests/policy-input.tftest.hcl"
)

// notProvisioned は、払い出しが無いことを見る run の名前です。払い出さない env のテストと同じもの。
const notProvisioned = "no_service_provisioning"

// breakGlassLocal は、払い出しの鍵の local と同じ locals に在る、残る local です。
const breakGlassLocal = "break_glass_arn"

// provisionedAttr は、払い出しを止めると変わる項目1つです。module が空なら local。withheld は止めたときの値で、空なら項目ごと無い。
type provisionedAttr struct{ module, name, withheld string }

// provisionedAttrs は、払い出しを止めると変わる項目のすべてです。withhold と reprovision の両方がこれを読みます。
var provisionedAttrs = []provisionedAttr{
	{stateBackend, "provision_service", "false"},
	{stateBackend, "service", ""},
	{deploymentIdentity, "provision_service", "false"},
	{deploymentIdentity, "service", ""},
	{deploymentIdentity, "service_state_key_arn", ""},
	{"", "service_state_keys", ""},
}

var (
	// provisionedRuns は、払い出しの中身を見る run です。書かれている順。
	provisionedRuns = []block{
		{kind: "run", labels: []string{"service_provisioning_counts"}},
		{kind: "run", labels: []string{"service_handoff_value"}},
	}
	notProvisionedRun = block{kind: "run", labels: []string{notProvisioned}}
	// provisionedOverride は、払い出しの policy にだけ要る override です。
	provisionedOverride = block{kind: "override_resource", target: "module.deployment_identity.module.github_oidc.aws_iam_policy.service_read"}

	// provisionedLeft は、払い出しを止めた main.tf に在ってはならない参照です。使われない local が残っても、ほかの検査は落ちない。
	provisionedLeft = regexp.MustCompile(`\b(?:service_state_keys?(?:_arn)?|service_role_arns|service_provisioning_grant)\b`)
)

// rootFiles は、env の identity root のファイルの中身です。鍵は root からのパス。
type rootFiles map[string]string

// provisions は、env が払い出しを始める env かを返します。
func provisions(env string) bool { return slices.Contains(serviceEnvs, env) }

// withhold は、完成の木の root から、払い出しを始めていない形を作ります。absent は、代わりに置く run の字面です。払い出さない env の root
// は、既にその形であることを確かめて、変えません。
func withhold(complete rootFiles, absent, env string) (rootFiles, error) {
	out := maps.Clone(complete)

	if provisions(env) {
		var err error
		if out[rootMain], err = withholdMain(complete[rootMain]); err != nil {
			return nil, xerrors.Wrap(err, rootMain)
		}

		if out[rootImportsTest], err = withholdRuns(complete[rootImportsTest], absent); err != nil {
			return nil, xerrors.Wrap(err, rootImportsTest)
		}

		if out[rootPolicyInput], err = dropBlocks(complete[rootPolicyInput], []block{provisionedOverride}); err != nil {
			return nil, xerrors.Wrap(err, rootPolicyInput)
		}

		back, err := reprovision(out, complete, absent)
		if err != nil {
			return nil, err
		}

		if !maps.Equal(back, complete) {
			return nil, xerrors.Wrap(errShape, "払い出しを止めた形から、完成の木の形へ戻せません")
		}
	}

	return out, withheld(out)
}

// reprovision は、払い出しを止めた root を、完成の木の形へ戻します。桁は、呼ぶ側が terraform fmt でそろえる。止めた形でない項目が1つでも在れば errShape です。
func reprovision(current, complete rootFiles, absent string) (rootFiles, error) {
	if err := withheld(current); err != nil {
		return nil, err
	}

	out := maps.Clone(current)

	var err error
	if out[rootMain], err = restoreMain(current[rootMain], complete[rootMain]); err != nil {
		return nil, xerrors.Wrap(err, rootMain)
	}

	if out[rootImportsTest], err = restoreRuns(current[rootImportsTest], complete[rootImportsTest], absent); err != nil {
		return nil, xerrors.Wrap(err, rootImportsTest)
	}

	if out[rootPolicyInput], err = restoreOverride(current[rootPolicyInput], complete[rootPolicyInput]); err != nil {
		return nil, xerrors.Wrap(err, rootPolicyInput)
	}

	return out, nil
}

// withheld は、root が払い出しを始めていない形であることを確かめます。
func withheld(files rootFiles) error {
	r, err := readSource(files[rootMain])
	if err != nil {
		return err
	}

	for _, p := range provisionedAttrs {
		body, err := r.holder(p)
		if err != nil {
			return err
		}

		a := body.Attributes[p.name]
		if p.withheld == "" && a != nil || p.withheld != "" && (a == nil || r.text(a.Expr) != p.withheld) {
			return xerrors.Wrapf(errShape, "%s の %s が、払い出しを始めていない形ではありません", rootMain, p)
		}
	}

	if left := provisionedLeft.FindString(files[rootMain]); left != "" {
		return xerrors.Wrapf(errShape, "%s に、払い出しの %s が残っています", rootMain, left)
	}

	runs, err := parseHCL(files[rootImportsTest])
	if err != nil {
		return err
	}

	if _, err := onlyBlock(files[rootImportsTest], runs, notProvisionedRun); err != nil {
		return err
	}

	input, err := parseHCL(files[rootPolicyInput])
	if err != nil {
		return err
	}

	for _, gone := range []struct {
		src  string
		body *hclsyntax.Body
		want block
	}{{files[rootImportsTest], runs, provisionedRuns[0]}, {files[rootImportsTest], runs, provisionedRuns[1]}, {files[rootPolicyInput], input, provisionedOverride}} {
		if slices.ContainsFunc(gone.body.Blocks, func(b *hclsyntax.Block) bool { return gone.want.matches(gone.src, b) }) {
			return xerrors.Wrapf(errShape, "払い出しの %s が残っています", gone.want)
		}
	}

	return nil
}

// provisionedRefs は、src の式が読む、払い出しの間だけ値の在る local と module の出力を返します。出力の名前は service_ で始まる。
func provisionedRefs(src string) ([]string, error) {
	r, err := readSource(src)
	if err != nil {
		return nil, err
	}

	var out []string

	diags := hclsyntax.VisitAll(r.body, func(n hclsyntax.Node) hcl.Diagnostics {
		e, ok := n.(*hclsyntax.ScopeTraversalExpr)
		if !ok {
			return nil
		}

		var names []string

		for _, step := range e.Traversal {
			switch s := step.(type) {
			case hcl.TraverseRoot:
				names = append(names, s.Name)
			case hcl.TraverseAttr:
				names = append(names, s.Name)
			}
		}

		local := len(names) > 1 && names[0] == "local" && slices.ContainsFunc(provisionedAttrs, func(p provisionedAttr) bool { return p.module == "" && p.name == names[1] })
		output := len(names) > 2 && names[0] == "module" && slices.Contains([]string{stateBackend, deploymentIdentity}, names[1]) && strings.HasPrefix(names[2], "service_")

		if local || output {
			out = append(out, strings.Join(names, "."))
		}

		return nil
	})
	if diags.HasErrors() {
		return nil, xerrors.Join(errShape, diags)
	}

	return out, nil
}

func (p provisionedAttr) String() string {
	if p.module == "" {
		return "local." + p.name
	}

	return "module." + p.module + " の " + p.name
}

// holder は、p の在る、または在るはずの block の中身を返します。
func (r rootSource) holder(p provisionedAttr) (*hclsyntax.Body, error) {
	if p.module != "" {
		b, err := r.module(p.module)
		if err != nil {
			return nil, err
		}

		return b.Body, nil
	}

	b, err := one(r.body.Blocks, "local."+breakGlassLocal+" の在る locals", func(b *hclsyntax.Block) bool {
		return b.Type == "locals" && b.Body.Attributes[breakGlassLocal] != nil
	})
	if err != nil {
		return nil, err
	}

	return b.Body, nil
}

func withholdMain(src string) (string, error) {
	for _, p := range provisionedAttrs {
		r, err := readSource(src)
		if err != nil {
			return "", err
		}

		body, err := r.holder(p)
		if err != nil {
			return "", err
		}

		a := body.Attributes[p.name]
		if a == nil {
			return "", xerrors.Wrapf(errShape, "%s がありません", p)
		}

		if p.withheld == "" {
			start, end := attrLines(src, a)
			src = src[:start] + src[end:]

			continue
		}

		if r.text(a.Expr) != "true" {
			return "", xerrors.Wrapf(errShape, "%s が true ではありません", p)
		}

		src = src[:a.Expr.Range().Start.Byte] + p.withheld + src[a.Expr.Range().End.Byte:]
	}

	return src, nil
}

func restoreMain(src, complete string) (string, error) {
	from, err := readSource(complete)
	if err != nil {
		return "", err
	}

	for _, p := range provisionedAttrs {
		r, err := readSource(src)
		if err != nil {
			return "", err
		}

		body, err := r.holder(p)
		if err != nil {
			return "", err
		}

		origin, err := from.holder(p)
		if err != nil {
			return "", err
		}

		a := origin.Attributes[p.name]
		if a == nil {
			return "", xerrors.Wrapf(errShape, "完成の木に %s がありません", p)
		}

		if p.withheld != "" {
			now := body.Attributes[p.name].Expr.Range()
			src = src[:now.Start.Byte] + from.text(a.Expr) + src[now.End.Byte:]

			continue
		}

		at, err := attrSlot(src, body, origin, a)
		if err != nil {
			return "", err
		}

		start, end := attrLines(complete, a)
		src = src[:at] + complete[start:end] + src[at:]
	}

	return src, nil
}

// attrSlot は、body に a を差し込む位置です。origin の並びで直前に在り、body にも在る項目の次の行。無ければ block の最初の行。
func attrSlot(src string, body, origin *hclsyntax.Body, a *hclsyntax.Attribute) (int, error) {
	if len(body.Attributes) == 0 {
		return 0, xerrors.Wrapf(errShape, "%s を差し込む block が空です", a.Name)
	}

	var before *hclsyntax.Attribute

	for name, o := range origin.Attributes {
		if o.SrcRange.Start.Byte < a.SrcRange.Start.Byte && body.Attributes[name] != nil && (before == nil || o.SrcRange.Start.Byte > before.SrcRange.Start.Byte) {
			before = o
		}
	}

	if before != nil {
		_, end := attrLines(src, body.Attributes[before.Name])

		return end, nil
	}

	return body.SrcRange.Start.Byte + strings.Index(src[body.SrcRange.Start.Byte:], "\n") + 1, nil
}

// attrLines は、a の行の始まりと、次の行の始まりです。
func attrLines(src string, a *hclsyntax.Attribute) (int, int) {
	end := a.SrcRange.End.Byte
	if i := strings.Index(src[end:], "\n"); i >= 0 {
		end += i + 1
	}

	return strings.LastIndex(src[:a.SrcRange.Start.Byte], "\n") + 1, end
}

func withholdRuns(src, absent string) (string, error) {
	out, err := dropBlocks(src, provisionedRuns[1:])
	if err != nil {
		return "", err
	}

	return replaceBlock(out, provisionedRuns[0], absent)
}

func restoreRuns(src, complete, absent string) (string, error) {
	if now, err := blockText(src, notProvisionedRun); err != nil || now != absent {
		return "", xerrors.Join(xerrors.Wrapf(errShape, "%s が、置いた形から変わっています", notProvisionedRun), err)
	}

	texts := make([]string, 0, len(provisionedRuns))

	for _, run := range provisionedRuns {
		text, err := blockText(complete, run)
		if err != nil {
			return "", err
		}

		texts = append(texts, text)
	}

	return replaceBlock(src, notProvisionedRun, strings.Join(texts, "\n"))
}

// restoreOverride は、払い出しの override を、完成の木での直前の block の後へ戻します。
func restoreOverride(src, complete string) (string, error) {
	text, err := blockText(complete, provisionedOverride)
	if err != nil {
		return "", err
	}

	body, err := parseHCL(complete)
	if err != nil {
		return "", err
	}

	i := slices.IndexFunc(body.Blocks, func(b *hclsyntax.Block) bool { return provisionedOverride.matches(complete, b) })
	if i == 0 {
		return "", xerrors.Wrapf(errShape, "%s の前に block がありません", provisionedOverride)
	}

	before := body.Blocks[i-1]
	prev := block{kind: before.Type, labels: before.Labels}

	if a := before.Body.Attributes["target"]; a != nil {
		prev.target = complete[a.Expr.Range().Start.Byte:a.Expr.Range().End.Byte]
	}

	_, end, err := blockLines(src, prev)
	if err != nil {
		return "", err
	}

	return src[:end] + "\n" + text + src[end:], nil
}

// blockLines は、want の block の、直前に続くコメントの始まりと、閉じる括弧の次の行の始まりです。
func blockLines(src string, want block) (int, int, error) {
	body, err := parseHCL(src)
	if err != nil {
		return 0, 0, err
	}

	b, err := onlyBlock(src, body, want)
	if err != nil {
		return 0, 0, err
	}

	start, end := b.TypeRange.Start.Byte, b.CloseBraceRange.End.Byte
	for start > 0 {
		prev := strings.LastIndex(src[:start-1], "\n") + 1
		if !strings.HasPrefix(src[prev:], "#") {
			break
		}

		start = prev
	}

	if i := strings.Index(src[end:], "\n"); i >= 0 {
		end += i + 1
	}

	return start, end, nil
}

func blockText(src string, want block) (string, error) {
	start, end, err := blockLines(src, want)

	return src[start:end], err
}

func replaceBlock(src string, want block, text string) (string, error) {
	start, end, err := blockLines(src, want)
	if err != nil {
		return "", err
	}

	return src[:start] + text + src[end:], nil
}

// absentRun は、払い出さない env のテスト src の、払い出しが無いことを見る run を、env の名前に替えたものです。
func absentRun(src, from, env string) (string, error) {
	text, err := blockText(src, notProvisionedRun)
	if err != nil {
		return "", err
	}

	if n := strings.Count(text, from); n != 1 {
		return "", xerrors.Wrapf(errShape, "%s に env の名前が %d 個です", notProvisionedRun, n)
	}

	return strings.Replace(text, from, env, 1), nil
}
