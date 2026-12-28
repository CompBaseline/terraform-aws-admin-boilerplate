package main

import (
	"fmt"
	"regexp"

	"gopkg.in/yaml.v3"

	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

// workflowNameExpr は、式が起動元の workflow を名前と比べる所。名前は左右のどちらにも置ける。
var workflowNameExpr = regexp.MustCompile(`github\.workflow\s*[!=]=\s*'([^']*)'|'([^']*)'\s*[!=]=\s*github\.workflow\b`)

// workflowNameFindings は、式が github.workflow と比べる名前を、docs のどれかの workflow が name に持つことを検査します。
// workflow だけを改名すると、比較はどこも落とさずに偽へ変わる。その名前の workflow が、式を持つ workflow を呼ぶかは見ない。
func workflowNameFindings(docs []wfDoc) []lintreport.Finding {
	names := map[string]bool{}
	for _, d := range docs {
		if _, v := yamlnode.Lookup(d.root, "name"); v != nil {
			names[yamlnode.Scalar(v)] = true
		}
	}
	var findings []lintreport.Finding
	for _, d := range docs {
		for _, n := range scalarNodes(d.root) {
			for _, m := range workflowNameExpr.FindAllStringSubmatch(n.Value, -1) {
				if name := m[1] + m[2]; !names[name] {
					findings = append(findings, lintreport.Finding{File: d.file, Line: n.Line,
						Message: fmt.Sprintf("式が比べる名前 `%s` を name に持つ workflow がありません", name)})
				}
			}
		}
	}
	return findings
}

// scalarNodes は、n とその下の scalar を、書かれた順に返します。
func scalarNodes(n *yaml.Node) []*yaml.Node {
	if n.Kind == yaml.ScalarNode {
		return []*yaml.Node{n}
	}
	var out []*yaml.Node
	for _, c := range n.Content {
		out = append(out, scalarNodes(c)...)
	}
	return out
}
