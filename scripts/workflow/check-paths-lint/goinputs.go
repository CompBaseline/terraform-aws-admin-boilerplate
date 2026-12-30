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
	files, err := sourceFiles(repo, pkgs)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		texts, err := stringLiterals(filepath.Join(repo, filepath.FromSlash(f)))
		if err != nil {
			return nil, xerrors.Wrapf(errUnreadable, "%s: %v", f, err)
		}
		for _, l := range texts {
			if n, ok := known[strings.TrimSuffix(strings.TrimPrefix(l, "./"), "/")]; ok && out[n] == "" {
				out[n] = f
			}
		}
	}
	return out, nil
}

// sourceFiles は、package pkgs のテストでない Go のファイルの path を返します。
func sourceFiles(repo string, pkgs []string) ([]string, error) {
	var out []string
	for _, pkg := range pkgs {
		entries, err := os.ReadDir(filepath.Join(repo, filepath.FromSlash(pkg)))
		if err != nil {
			return nil, xerrors.Wrapf(errUnreadable, "%s: %v", pkg, err)
		}
		for _, e := range entries {
			if n := e.Name(); !e.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
				out = append(out, pkg+"/"+n)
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
