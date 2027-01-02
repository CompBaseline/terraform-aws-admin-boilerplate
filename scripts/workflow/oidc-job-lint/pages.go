package main

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/harden"
	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

// 構成図を GitHub Pages へ公開する workflow の形（ADR-0033）。公開の job は id-token: write を持つが、AWS の role を取らない。
const (
	pagesFile        = "portal.yaml"
	pagesJob         = "deploy"
	pagesEnvironment = "github-pages"
	// pinnedSHA は、pagesShape の uses: の、commit の SHA の位置。SHA の値は pin の検査が持つ。
	pinnedSHA = "@<SHA>"
	// pinnedRunner は、pagesShape の runs-on: の値。版は .github/runners-pin.toml と pin-runners が持つ。
	pinnedRunner = "ubuntu-<版>"
)

// 各 job の先頭の三つ組は [harden.LeadingTriple] で別に検査するので、pages-shape.yaml に書かない。
//
//go:embed pages-shape.yaml
var pagesShape string

var (
	pinnedUses  = regexp.MustCompile(`@[0-9a-f]{40}$`)
	runnerLabel = regexp.MustCompile(`^ubuntu-[0-9]{2}\.[0-9]{2}$`)
)

// isPagesDeploy は、job id が、形を [pagesShape] で固定する公開の job かを返します。AWS の role を取る job の規則を外すのは、
// これが真の1つだけである。
func isPagesDeploy(file, id string) bool {
	return filepath.Base(file) == pagesFile && id == pagesJob
}

// checkPages は、pagesFile が [pagesShape] とちょうど同じ形であることと、ほかの workflow が pages: write を持たないことと、
// pagesFile と environment の宣言 names の pagesEnvironment が、両方在るか両方無いことを検査します。
func checkPages(files []string, sources map[string]string, names []string) []lintreport.Finding {
	var findings []lintreport.Finding
	found := ""
	for _, f := range files {
		if filepath.Base(f) == pagesFile {
			found = f
			findings = append(findings, pagesShapeFindings(f, sources[f])...)
			continue
		}
		findings = append(findings, pagesWriteFindings(f, sources[f])...)
	}
	declared := slices.Contains(names, pagesEnvironment)
	switch {
	case found != "" && !declared:
		findings = append(findings, lintreport.Finding{File: found, Line: 1,
			Message: fmt.Sprintf("environment %s が environments.json にありません。宣言の無い environment は、どのブランチからも使えます", pagesEnvironment)})
	case found == "" && declared:
		findings = append(findings, lintreport.Finding{File: pagesFile, Line: 1,
			Message: fmt.Sprintf("environments.json に environment %s が在りますが、それを使う %s がありません", pagesEnvironment, pagesFile)})
	}
	return findings
}

// pagesWriteFindings は、source を YAML として読み、pages: write の組ごとの違反を返します。読めなければ、それを違反にする。
func pagesWriteFindings(file, source string) []lintreport.Finding {
	doc, line, err := yamlnode.Document(source)
	if err != nil {
		return []lintreport.Finding{{File: file, Line: line, Message: "pages: write の有無を読めません（ADR-0033）: " + err.Error()}}
	}
	var findings []lintreport.Finding
	for _, at := range pagesWrites(doc) {
		findings = append(findings, lintreport.Finding{File: file, Line: at,
			Message: fmt.Sprintf("pages: write を置けるのは %s の job %s だけです（ADR-0033）", pagesFile, pagesJob)})
	}
	return findings
}

// pagesWrites は、n の中の permissions: が持つ、pages: write の組の行を返します。
func pagesWrites(n *yaml.Node) []int {
	var lines []int
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 1 && n.Content[i-1].Value == "permissions" {
			lines = append(lines, pagesWritePairs(c)...)
		}
		lines = append(lines, pagesWrites(c)...)
	}
	return lines
}

func pagesWritePairs(permissions *yaml.Node) []int {
	var lines []int
	if permissions.Kind != yaml.MappingNode {
		return nil
	}
	for i := 1; i < len(permissions.Content); i += 2 {
		if key := permissions.Content[i-1]; key.Value == "pages" && permissions.Content[i].Value == "write" {
			lines = append(lines, key.Line)
		}
	}
	return lines
}

func pagesShapeFindings(file, source string) []lintreport.Finding {
	finding := func(line int, message string) lintreport.Finding {
		return lintreport.Finding{File: file, Line: line, Message: "公開の workflow の形（ADR-0033）: " + message}
	}
	want, _, err := yamlnode.Document(pagesShape)
	if err != nil {
		return []lintreport.Finding{finding(1, "この検査が持つ形を読めません: "+err.Error())}
	}
	got, line, err := yamlnode.Document(source)
	if err != nil {
		return []lintreport.Finding{finding(line, err.Error())}
	}
	var findings []lintreport.Finding
	_, jobs := yamlnode.Lookup(got, "jobs")
	for _, id := range pagesJobs(jobs) {
		_, job := yamlnode.Lookup(jobs, id)
		_, steps := yamlnode.Lookup(job, "steps")
		if steps == nil || steps.Kind != yaml.SequenceNode {
			continue
		}
		n := harden.LeadingTriple(source, id, yamlnode.Lines(steps))
		if n == 0 {
			findings = append(findings, finding(steps.Line, fmt.Sprintf("job %s の先頭の3つの step が、生成した bullfrog の三つ組と違います（make egress-apply）", id)))
			continue
		}
		steps.Content = steps.Content[n:]
	}
	diffNodes("", want, got, func(line int, message string) { findings = append(findings, finding(line, message)) })
	return findings
}

func pagesJobs(jobs *yaml.Node) []string {
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return nil
	}
	var ids []string
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		ids = append(ids, jobs.Content[i].Value)
	}
	return ids
}

// diffNodes は、got が want と違う所ごとに、行と文を add へ渡します。mapping はキーの順を問わず、sequence は順を問う。
func diffNodes(at string, want, got *yaml.Node, add func(int, string)) {
	switch {
	case want.Kind != got.Kind:
		add(got.Line, at+" の値の種類が、決めた形と違います")
	case want.Kind == yaml.MappingNode:
		diffMappings(at, want, got, add)
	case want.Kind == yaml.SequenceNode:
		if len(want.Content) != len(got.Content) {
			add(got.Line, fmt.Sprintf("%s の要素は %d 個にしてください（実際: %d）", at, len(want.Content), len(got.Content)))
			return
		}
		for i := range want.Content {
			diffNodes(fmt.Sprintf("%s[%d]", at, i), want.Content[i], got.Content[i], add)
		}
	case want.Tag != got.Tag || !sameScalar(want.Value, got.Value):
		add(got.Line, fmt.Sprintf("%s は %q にしてください（実際: %q）", at, want.Value, got.Value))
	}
}

func diffMappings(at string, want, got *yaml.Node, add func(int, string)) {
	for i := 0; i+1 < len(want.Content); i += 2 {
		key := want.Content[i].Value
		if _, v := yamlnode.Lookup(got, key); v != nil {
			diffNodes(at+"."+key, want.Content[i+1], v, add)
			continue
		}
		add(got.Line, fmt.Sprintf("%s.%s がありません", at, key))
	}
	for i := 0; i+1 < len(got.Content); i += 2 {
		if k, _ := yamlnode.Lookup(want, got.Content[i].Value); k == nil {
			add(got.Content[i].Line, fmt.Sprintf("%s.%s は置けません", at, got.Content[i].Value))
		}
	}
}

// sameScalar は、[pinnedSHA] の位置に任意の小文字16進の40桁を、[pinnedRunner] に任意の版の label を許し、残りは完全一致で
// 比べます。
func sameScalar(want, got string) bool {
	if want == pinnedRunner {
		return runnerLabel.MatchString(got)
	}
	name, pinned := strings.CutSuffix(want, pinnedSHA)
	if !pinned {
		return want == got
	}
	return pinnedUses.MatchString(got) && pinnedUses.ReplaceAllString(got, "") == name
}
