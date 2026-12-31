package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

const (
	registryFile = "scripts/lib/cientry/cientry.go"
	denyField    = "AssumeDeniedFrom"
	deniedAlways = "DeniedAlways"
	deniedLater  = "DeniedAfterStage2"
)

// editRegistry は、運用の変更の3種別の拒否を確かめ始める時点を、from から to へ替えます。3種別がそろって from でなければ errShape です。
// 新しい組織では role がまだ無いので、始めから確かめる（deniedAlways）と最初の apply が落ちます。
func editRegistry(t *tree, from, to string) error {
	return t.edit(registryFile, func(src string) (string, error) {
		fset := token.NewFileSet()

		file, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
		if err != nil {
			return "", xerrors.Join(errShape, err)
		}

		var (
			kinds []string
			at    []int
		)

		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}

			if name, pos := deniedFrom(lit, from); pos.IsValid() {
				kinds = append(kinds, name)
				at = append(at, fset.Position(pos).Offset)
			}

			return true
		})

		slices.Sort(kinds)

		if want := []string{"OpsApply", "OpsPlan", "OpsVerify"}; !slices.Equal(kinds, want) {
			return "", xerrors.Wrapf(errShape, "%s: %s の種別が %s です（想定は %s）", denyField, from, strings.Join(kinds, ", "), strings.Join(want, ", "))
		}

		slices.Sort(at)

		for _, i := range slices.Backward(at) {
			src = src[:i] + to + src[i+len(from):]
		}

		return src, nil
	})
}

// deniedFrom は、拒否を stage から確かめる種別の、名前と、その値の位置を返します。そうでない種別は、位置が無効です。
func deniedFrom(lit *ast.CompositeLit, stage string) (string, token.Pos) {
	name, pos := "", token.NoPos

	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			continue
		}

		key, _ := kv.Key.(*ast.Ident)
		value, isIdent := kv.Value.(*ast.Ident)

		switch {
		case key == nil:
		case key.Name == "Name" && isIdent:
			name = value.Name
		case key.Name == denyField:
			// 同じ field が2つ在れば、後の値で決める。
			pos = token.NoPos
			if isIdent && value.Name == stage {
				pos = value.Pos()
			}
		}
	}

	return name, pos
}
