package main

import (
	"fmt"
	"regexp"
	"strings"

	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

// workflowNameExpr は、式が起動元の workflow を name と比べる所。
var workflowNameExpr = regexp.MustCompile(`github\.workflow\s*[!=]=\s*'([^']*)'`)

// workflowNameFindings は、式が github.workflow と比べる名前を、docs のどれかの workflow が name に持つことを検査します。
// workflow だけを改名すると、比較はどこも落とさずに偽へ変わる。
func workflowNameFindings(docs []wfDoc) []lintreport.Finding {
	names := map[string]bool{}
	for _, d := range docs {
		if _, v := yamlnode.Lookup(d.root, "name"); v != nil {
			names[yamlnode.Scalar(v)] = true
		}
	}
	var findings []lintreport.Finding
	for _, d := range docs {
		for i, line := range d.lines {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			for _, m := range workflowNameExpr.FindAllStringSubmatch(line, -1) {
				if !names[m[1]] {
					findings = append(findings, lintreport.Finding{File: d.file, Line: i + 1,
						Message: fmt.Sprintf("式が比べる名前 `%s` を name に持つ workflow がありません", m[1])})
				}
			}
		}
	}
	return findings
}
