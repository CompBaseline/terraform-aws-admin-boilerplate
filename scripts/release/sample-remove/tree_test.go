package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
)

// tgPaths は、fixture の terraform-gates の paths です。
var tgPaths = []string{".github/workflows/terraform-gates.yaml", "usecases/**", "conftest/plan/**", "docs/setup/scripts/check-plan*"}

// treeFixture は、terraform-gates と Security の道具の検査の宣言を返します。
func treeFixture() checksdecl.Decl {
	yes := true
	return checksdecl.Decl{Checks: []checksdecl.Check{
		{Name: "terraform-gates", Workflow: "terraform-gates.yaml", Paths: slices.Clone(tgPaths), Scope: checksdecl.ScopeTree, Required: &yes},
		{Name: "trivy-config", Workflow: "trivy-config.yaml", Paths: []string{}, Scope: checksdecl.ScopeTree, Required: &yes},
		{Name: "iac-scan", Workflow: "iac-scan.yaml", Paths: []string{".makefiles/security/checkov.mk", "usecases/**"}, Scope: checksdecl.ScopeTree, Required: &yes},
	}}
}

// withTree は、d の検査 name の paths を f で書き換えた写しを返します。
func withTree(d checksdecl.Decl, name string, f func([]string) []string) checksdecl.Decl {
	out := checksdecl.Decl{Checks: slices.Clone(d.Checks)}
	for i := range out.Checks {
		if out.Checks[i].Name == name {
			out.Checks[i].Paths = f(slices.Clone(out.Checks[i].Paths))
		}
	}
	return out
}

func without(p string) func([]string) []string {
	return func(ps []string) []string { return slices.DeleteFunc(ps, func(x string) bool { return x == p }) }
}

// writeChecks は、root に検査の宣言 d を書きます。
func writeChecks(t *testing.T, root string, d checksdecl.Decl) {
	t.Helper()
	b, err := json.Marshal(d)
	require.NoError(t, err)
	writeTree(t, root, map[string]string{checksdecl.File: string(b)})
}
