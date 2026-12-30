package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

// goNames は、package pkgs のテストでない Go のファイルに在る文字列の字面のうち、追跡しているファイルかディレクトリの path と
// 同じものを、最初に現れた場所とともに返します。ディレクトリの名前は末尾に `/` を付けます。道具が組み立てて作る path は出ません。
func goNames(repo string, pkgs, tracked []string) (map[string]string, error) {
	known := checksdecl.TrackedNames(tracked)
	out := map[string]string{}
	for _, pkg := range pkgs {
		dir := filepath.Join(repo, filepath.FromSlash(pkg))
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, xerrors.Wrapf(errUnreadable, "%s: %v", pkg, err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			lits, err := stringLiterals(filepath.Join(dir, name))
			if err != nil {
				return nil, xerrors.Wrapf(errUnreadable, "%s/%s: %v", pkg, name, err)
			}
			for _, l := range lits {
				if n, ok := known[strings.TrimSuffix(strings.TrimPrefix(l, "./"), "/")]; ok && out[n] == "" {
					out[n] = pkg + "/" + name
				}
			}
		}
	}
	return out, nil
}

// stringLiterals は、Go のファイル p の文字列の字面を、import の path を除いて、重ねずに返します。
func stringLiterals(p string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.BasicLit:
			if s, err := strconv.Unquote(v.Value); v.Kind == token.STRING && err == nil {
				seen[s] = true
			}
		}
		return true
	})
	return slices.Sorted(maps.Keys(seen)), nil
}
