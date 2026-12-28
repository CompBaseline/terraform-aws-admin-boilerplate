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

// editRegistry は、運用の変更の3種別の拒否を確かめ始める時点を、立ち上げの段2 の後に替えます。
// 新しい組織では role がまだ無いので、始めから確かめると最初の apply が落ちます。
func editRegistry(t *tree) error {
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

			name, deny := "", ast.Expr(nil)

			for _, e := range lit.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}

				switch key, _ := kv.Key.(*ast.Ident); {
				case key == nil:
				case key.Name == "Name":
					if v, ok := kv.Value.(*ast.Ident); ok {
						name = v.Name
					}
				case key.Name == denyField:
					deny = kv.Value
				}
			}

			if v, ok := deny.(*ast.Ident); ok && v.Name == deniedAlways {
				kinds = append(kinds, name)
				at = append(at, fset.Position(v.Pos()).Offset)
			}

			return true
		})

		slices.Sort(kinds)

		if want := []string{"OpsApply", "OpsPlan", "OpsVerify"}; !slices.Equal(kinds, want) {
			return "", xerrors.Wrapf(errShape, "%s: %s の種別が %s です（想定は %s）", denyField, deniedAlways, strings.Join(kinds, ", "), strings.Join(want, ", "))
		}

		slices.Sort(at)

		for _, i := range slices.Backward(at) {
			src = src[:i] + deniedLater + src[i+len(deniedAlways):]
		}

		return src, nil
	})
}
