package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"

	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

const expectedHead = `# make check-plan-expected（scripts/aws/bootstrap-check の plan -mock）だけが check-plan.expected に足して読む期待値。立ち上げの中のメンバーアカウント
# （docs/setup/member-bootstrap.md）の、管理アカウントの identity root の plan。段2-4 の実 plan には現れない。
# 書式は check-plan.expected と同じ。立ち上げの中のアカウントが無くなったら、このファイルを消す。

`

const (
	// realPlanRoot と mockPlanRoot は、管理アカウントの identity root の、本物の plan と mock の plan の Policy の入力の名前です。
	realPlanRoot = "admin-identity"
	mockPlanRoot = "env-admin-identity"

	creatingReason = "メンバーアカウントの立ち上げの作成の plan。鍵の ARN が作るまで決まらない。apply の後、この宣言を外す PR の plan で全件を見る"
)

// planInstance は、一時の module を Policy に見せる、decl.json の state_backend.instances の1行です。
type planInstance struct {
	Name               string    `json:"name"`
	Env                string    `json:"env"`
	StateBackend       string    `json:"state_backend"`
	DeploymentIdentity string    `json:"deployment_identity"`
	Creating           *creating `json:"creating,omitempty"`
}

type creating struct {
	Reason string `json:"reason"`
}

// importFunctions は、メンバーの identity root の import の for_each と、それが読む local が使う関数です。
var importFunctions = map[string]function.Function{
	"concat":     stdlib.ConcatFunc,
	"contains":   stdlib.ContainsFunc,
	"jsondecode": stdlib.JSONDecodeFunc,
	"length":     stdlib.LengthFunc,
	"merge":      stdlib.MergeFunc,
	"replace":    stdlib.ReplaceFunc,
	"toset":      stdlib.MakeToFunc(cty.Set(cty.DynamicPseudoType)),
}

// importData は、評価に渡す data source の値です。partition は aws、アカウントの ID は、どれも違う仮の値（env の名前）にします。
// アドレスは ID に依らず、効くのは在ることと数だけです。
func importData() (cty.Value, error) {
	ids := map[string]string{}
	for _, env := range pendingenvs.Members() {
		ids[env] = env
	}

	raw, err := json.Marshal(ids)
	if err != nil {
		return cty.NilVal, xerrors.Wrapf(errShape, "アカウントの ID の仮の一覧: %v", err)
	}

	object := func(name, attr, v string) cty.Value {
		return cty.ObjectVal(map[string]cty.Value{name: cty.ObjectVal(map[string]cty.Value{attr: cty.StringVal(v)})})
	}

	return cty.ObjectVal(map[string]cty.Value{
		"aws_partition":                  object("current", "partition", "aws"),
		"aws_caller_identity":            object("current", "account_id", "account"),
		"aws_organizations_organization": object("this", "master_account_id", "admin"),
		"aws_ssm_parameter":              object("account_ids", "insecure_value", string(raw)),
	}), nil
}

// importEval は、完成の木のメンバーの identity root の local を、import の for_each を解くのに要る分だけ評価します。
type importEval struct {
	src     rootSource
	data    cty.Value
	locals  map[string]cty.Value
	pending []string
}

// expectedPlan は、env の一時の module が作る resource の期待値を、完成の木のメンバーの identity root の import から作ります。
// import が2つの module の作る resource の全部を覆うことと、一時の module と同じアドレスを持つことは、Policy の
// plan.env_bootstrap_imports が見ます。src は、その root の main.tf と imports.tf をつないだものです。
func expectedPlan(src, env string) (string, error) {
	r, err := readSource(src)
	if err != nil {
		return "", err
	}

	data, err := importData()
	if err != nil {
		return "", err
	}

	ev := &importEval{src: r, data: data, locals: map[string]cty.Value{}}
	rename := strings.NewReplacer("module."+stateBackend+".", "module."+stateBackend+"_"+identifier(env)+".",
		"module."+deploymentIdentity+".", "module."+deploymentIdentity+"_"+identifier(env)+".")

	var lines []string

	for _, b := range r.body.Blocks {
		if b.Type != "import" {
			continue
		}

		addrs, err := ev.addresses(b)
		if err != nil {
			return "", err
		}

		for _, a := range addrs {
			renamed := rename.Replace(a)
			if renamed == a {
				return "", xerrors.Wrapf(errShape, "import の取り込み先 %s が、%s でも %s でもありません", a, stateBackend, deploymentIdentity)
			}

			lines = append(lines, "add "+renamed)
		}
	}

	if len(lines) == 0 {
		return "", xerrors.Wrap(errShape, "完成の木のメンバーの identity root に import がありません")
	}

	slices.Sort(lines)

	if n := len(lines); len(slices.Compact(slices.Clone(lines))) != n {
		return "", xerrors.Wrap(errShape, "import の取り込み先が重なっています")
	}

	return expectedHead + strings.Join(lines, "\n") + "\n", nil
}

// addresses は、import のブロック b が取り込む resource のアドレスです。
func (ev *importEval) addresses(b *hclsyntax.Block) ([]string, error) {
	each, to := b.Body.Attributes["for_each"], b.Body.Attributes["to"]
	if each == nil || to == nil {
		return nil, xerrors.Wrap(errShape, "import に for_each と to のどちらかがありません")
	}

	v, err := ev.value(each.Expr)
	if err != nil {
		return nil, err
	}

	if !v.IsKnown() || v.IsNull() || !v.CanIterateElements() {
		return nil, xerrors.Wrapf(errShape, "import の for_each が決まりません: %s", ev.src.text(each.Expr))
	}

	var out []string

	for it := v.ElementIterator(); it.Next(); {
		k, e := it.Element()
		if v.Type().IsSetType() {
			k = e
		}

		a, err := ev.address(to.Expr, k, e)
		if err != nil {
			return nil, err
		}

		out = append(out, a)
	}

	return out, nil
}

// address は、取り込み先の式を、each.key が k、each.value が v のときのアドレスにします。
func (ev *importEval) address(to hclsyntax.Expression, k, v cty.Value) (string, error) {
	ix, ok := to.(*hclsyntax.IndexExpr)
	if !ok {
		if _, ok := to.(*hclsyntax.ScopeTraversalExpr); !ok {
			return "", xerrors.Wrapf(errShape, "import の to を読めません: %s", ev.src.text(to))
		}

		return ev.src.text(to), nil
	}

	key, diags := ix.Key.Value(&hcl.EvalContext{Variables: map[string]cty.Value{"each": cty.ObjectVal(map[string]cty.Value{"key": k, "value": v})}})
	if diags.HasErrors() || !key.IsKnown() || key.IsNull() {
		return "", xerrors.Wrapf(errShape, "import の to の添字が決まりません: %s", ev.src.text(to))
	}

	switch key.Type() {
	case cty.String:
		return ev.src.text(ix.Collection) + "[" + strconv.Quote(key.AsString()) + "]", nil
	case cty.Number:
		return ev.src.text(ix.Collection) + "[" + key.AsBigFloat().String() + "]", nil
	default:
		return "", xerrors.Wrapf(errShape, "import の to の添字が、文字列でも数でもありません: %s", ev.src.text(to))
	}
}

// value は、式 e を評価します。取り込みの切り替えは有効、data source は [importData]、module の出力は未確定とします。
func (ev *importEval) value(e hclsyntax.Expression) (cty.Value, error) {
	locals := map[string]cty.Value{}

	for _, t := range e.Variables() {
		if t.RootName() != "local" || len(t) < 2 {
			continue
		}

		a, ok := t[1].(hcl.TraverseAttr)
		if !ok {
			return cty.NilVal, xerrors.Wrapf(errShape, "local の参照を読めません: %s", ev.src.text(e))
		}

		v, err := ev.local(a.Name)
		if err != nil {
			return cty.NilVal, err
		}

		locals[a.Name] = v
	}

	v, diags := e.Value(&hcl.EvalContext{
		Functions: importFunctions,
		Variables: map[string]cty.Value{
			"data":   ev.data,
			"local":  cty.ObjectVal(locals),
			"module": cty.DynamicVal,
			"var":    cty.ObjectVal(map[string]cty.Value{importSwitch: cty.True}),
		},
	})
	if diags.HasErrors() {
		return cty.NilVal, xerrors.Join(errShape, diags)
	}

	return v, nil
}

// local は、local.name の値です。自分を読む定義は errShape。
func (ev *importEval) local(name string) (cty.Value, error) {
	if v, ok := ev.locals[name]; ok {
		return v, nil
	}

	if slices.Contains(ev.pending, name) {
		return cty.NilVal, xerrors.Wrapf(errShape, "local.%s が自分を読んでいます", name)
	}

	e, err := ev.src.local(name)
	if err != nil {
		return cty.NilVal, err
	}

	ev.pending = append(ev.pending, name)

	v, err := ev.value(e)
	if err != nil {
		return cty.NilVal, err
	}

	ev.pending = ev.pending[:len(ev.pending)-1]
	ev.locals[name] = v

	return v, nil
}

// addPlanInstances は、decl.json の state_backend.instances に、env の一時の module を本物の plan と mock の plan で見せる行を足します。
// creating は本物の plan の行にだけ付けます —— mock の plan では、それを読む Policy を評価しません。
func addPlanInstances(src, env string) (string, error) {
	kids, _, err := children(src, "policy_plan", "state_backend", "instances")
	if err != nil {
		return "", err
	}

	if len(kids) != 1 || kids[0].key != exampleInstances {
		return "", xerrors.Wrapf(errShape, "%s の state_backend.instances が、%s だけではありません", policyDeclFile, exampleInstances)
	}

	row := planInstance{
		Name: env, Env: env,
		StateBackend:       "module." + stateBackend + "_" + identifier(env) + ".",
		DeploymentIdentity: "module." + deploymentIdentity + "_" + identifier(env) + ".",
	}
	created := row
	created.Creating = &creating{Reason: creatingReason}

	indent := strings.TrimLeft(indentOf(src, kids[0]), "\n")

	var out strings.Builder

	for _, r := range []struct {
		root string
		row  planInstance
	}{{realPlanRoot, created}, {mockPlanRoot, row}} {
		raw, err := json.MarshalIndent([]planInstance{r.row}, indent, "  ")
		if err != nil {
			return "", xerrors.Wrapf(errShape, "%s の行: %v", r.root, err)
		}

		fmt.Fprintf(&out, "%q: %s,\n%s", r.root, raw, indent)
	}

	return src[:kids[0].start] + out.String() + src[kids[0].start:], nil
}
