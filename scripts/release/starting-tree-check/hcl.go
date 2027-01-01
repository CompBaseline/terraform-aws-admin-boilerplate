package main

import (
	"errors"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

var errHCL = errors.New("HCL を読めません")

// namedBlock は、HCL の直下のブロックの名前と字面です。
type namedBlock struct {
	name, text string
	body       *hclsyntax.Body
}

func blocks(src string) ([]namedBlock, error) {
	f, diags := hclsyntax.ParseConfig([]byte(src), "", hcl.InitialPos)
	if diags.HasErrors() {
		return nil, errors.Join(errHCL, diags)
	}

	body, ok := f.Body.(*hclsyntax.Body)
	if !ok || len(body.Attributes) != 0 {
		return nil, errHCL
	}

	out := make([]namedBlock, 0, len(body.Blocks))
	for _, b := range body.Blocks {
		out = append(out, namedBlock{name: blockName(src, b), text: src[b.TypeRange.Start.Byte:b.CloseBraceRange.End.Byte], body: b.Body})
	}

	return out, nil
}

// blockName は、種類と全部のラベルを名前にします。ラベルの無い locals は属性の名前、override は target を括弧に添えます。
func blockName(src string, b *hclsyntax.Block) string {
	name := strings.Join(append([]string{b.Type}, b.Labels...), ".")

	switch {
	case b.Type == "locals":
		keys := make([]string, 0, len(b.Body.Attributes))
		for k := range b.Body.Attributes {
			keys = append(keys, k)
		}

		slices.Sort(keys)

		return name + "(" + strings.Join(keys, ",") + ")"
	case strings.HasPrefix(b.Type, "override_"):
		if a, ok := b.Body.Attributes["target"]; ok {
			return name + "(" + src[a.Expr.Range().Start.Byte:a.Expr.Range().End.Byte] + ")"
		}
	}

	return name
}

func usecaseCalls(src string) ([]string, error) {
	bs, err := blocks(src)
	if err != nil {
		return nil, err
	}

	var out []string

	for _, b := range bs {
		a, ok := b.body.Attributes["source"]
		if !ok || !strings.HasPrefix(b.name, "module.") {
			continue
		}

		v, diags := a.Expr.Value(nil)
		if diags.HasErrors() {
			return nil, errors.Join(errHCL, diags)
		}

		if v.IsNull() || v.Type() != cty.String {
			return nil, errHCL
		}

		if _, u, found := strings.Cut(v.AsString(), "/usecases/"); found {
			out = append(out, u)
		}
	}

	return out, nil
}

// localValue は、locals の name の値の字面を返します。ちょうど1つでなければ errHCL。
func localValue(src, name string) (string, error) {
	bs, err := blocks(src)
	if err != nil {
		return "", err
	}

	var got []string

	for _, b := range bs {
		if a, ok := b.body.Attributes[name]; ok && strings.HasPrefix(b.name, "locals(") {
			got = append(got, src[a.Expr.Range().Start.Byte:a.Expr.Range().End.Byte])
		}
	}

	if len(got) != 1 {
		return "", errHCL
	}

	return got[0], nil
}
