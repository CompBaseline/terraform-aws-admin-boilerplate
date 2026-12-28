package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/checksdecl"
	"scripts/lib/commentjob" // remover:line
	"scripts/lib/gomodules"
	"scripts/lib/lintreport"
	"scripts/lib/removedtree" // remover:line
	"scripts/lib/yamlnode"
)

// partRefInIf は、step の if: の中で選び（[checksdecl.PartsRun]）の中身を名指す字面。部分の名前を1つ目の部分一致で取る。
var partRefInIf = regexp.MustCompile(`contains\(fromJSON\(` + regexp.QuoteMeta(checksdecl.PartsRun) + `\), '([^']*)'\)`)

// partsFindings は、部分を持つ検査ごとに、その workflow の step の選びが宣言の部分と一致することを確かめます。
//
//   - 宣言の部分のそれぞれに、if: の末尾にその部分の選びの式（[checksdecl.PartSelection]）を持ち、id と run を持つ step が
//     1つ以上ある。その結果を判定が読むことは actions-cutoff-lint が見る
//   - 選びを読む if: は、宣言の部分のどれかの選びの式をそのまま持つ。選びが空のとき全部を走らせる形を崩した式、宣言に
//     無い部分、他の検査の部分を名指す式は、全部を走らせる起動でもその step を飛ばしうる
//   - 選びを読む step を持つ job が、選びの step を決めた形で先に持つ（[selectStepFindings]）
func partsFindings(in gateInput, byName map[string]wfDoc, failed map[string]bool) []lintreport.Finding {
	var findings []lintreport.Finding
	for _, c := range in.decl.Checks {
		if len(c.Parts) == 0 || failed[c.Workflow] {
			continue
		}
		d, ok := byName[c.Workflow]
		if !ok {
			findings = append(findings, lintreport.Finding{
				File: filepath.Join(in.workflowsDir, c.Workflow), Line: 1,
				Message: fmt.Sprintf("%s がありません（%s の部分を持つ検査 `%s` の workflow です）", c.Workflow, in.checksPath, c.Name),
			})
			continue
		}
		findings = append(findings, workflowPartsFindings(c, d, in.download)...)
	}
	return findings
}

// workflowPartsFindings は、部分を持つ検査 c の workflow d の step の選びを、c の部分と照らします。
func workflowPartsFindings(c checksdecl.Check, d wfDoc, download gomodules.Download) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: line, Message: fmt.Sprintf("検査 `%s` の部分の選び: ", c.Name) + fmt.Sprintf(format, args...)})
	}
	want := map[string]string{}
	for _, p := range c.Parts {
		want[checksdecl.PartRef(c.Name, p.Name)] = checksdecl.PartSelection(c.Name, p.Name)
	}
	_, on := yamlnode.Lookup(d.root, "on")
	_, call := yamlnode.Lookup(on, "workflow_call")
	_, inputs := yamlnode.Lookup(call, "inputs")
	if k, _ := yamlnode.Lookup(inputs, "selected"); k != nil {
		add(k.Line, "入力 selected を持てません。部分は step `%s` が選び、呼び手は選びを渡しません", checksdecl.SelectStep)
	}
	seen := map[string]bool{}
	for _, j := range d.jobs {
		refs, reads, problems := jobPartRefs(j, want)
		for _, p := range problems {
			add(p.line, "%s", p.msg)
		}
		if reads {
			selectStepFindings(d, j, download, add)
		}
		for _, ref := range refs {
			seen[ref] = true
		}
	}
	for _, ref := range sortedKeys(want) {
		if !seen[ref] {
			add(1, "部分 `%s` を選び、id と run を持つ検査の step がありません", ref)
		}
	}
	return findings
}

// partProblem は、部分の選びの違反の行と理由の文。
type partProblem struct {
	line int
	msg  string
}

// selectStepSpec は、束の job の中で、変更から走らせる部分を選ぶ step の形。checkout から選びの step までを決めた並びに
// 限り、前の step が選びの結果を変えられないようにする。
// remover:replace-begin
func selectStepSpec(d wfDoc) pollSpec {
	s := selectSpec
	// 取り除いた後の木で走らせる入力が真なら選ばない。選べば、その木を一部の部分しか見ない。
	if commentjob.InputFinding(d.root) == "" {
		s.cond += " && !inputs." + removedtree.Input
	}
	return s
}

// remover:replace-with
// = func selectStepSpec(wfDoc) pollSpec { return selectSpec }
// remover:replace-end

// selectStepFindings は、選びを読む job j が、[selectStepSpec] の step で始まり、その出力をそのまま job の出力 run に渡すことを
// 検査します。job [commentJob] は、書く結果をその出力で選ぶ。
func selectStepFindings(d wfDoc, j wfJob, download gomodules.Download, add func(int, string, ...any)) {
	jobAdd := func(line int, format string, args ...any) {
		add(line, "job `%s` "+format, append([]any{j.id}, args...)...)
	}
	selectEnvFindings(d.root, add)
	selectKeyFindings(j, jobAdd)
	if !selectionOutput(j) {
		jobAdd(j.line, "の outputs の run は `${{ %s }}` にします", checksdecl.PartsRun)
	}
	_, steps := j.get("steps")
	rest := steps.Content[generatedTriple(d, j, steps):]
	shapes := pollShapes(selectStepSpec(d), goNoCache, download)
	// remover:begin
	// checkout の直後の step が、呼ばれる組の artifact を当てるかは [removedCalledFindings] が見る。
	if len(rest) > 1 && slices.ContainsFunc(removedtree.Groups(), func(g removedtree.Group) bool { return applyStep(rest[1], g.Artifact()) }) {
		rest = slices.Concat(rest[:1], rest[2:])
	}
	// remover:end
	leadingStepFindings(j, rest, shapes, jobAdd)
}

// passesSelection は、job j が、選びを読む step を持ち（[selectStepFindings] が形を見る job）、選びの step の出力をそのまま出力 run に
// 渡すかを返します。
func passesSelection(j wfJob) bool {
	_, steps := j.get("steps")
	return selectionOutput(j) && steps != nil && slices.ContainsFunc(steps.Content, func(st *yaml.Node) bool {
		_, v := yamlnode.Lookup(st, "if")
		return strings.Contains(yamlnode.Scalar(v), checksdecl.PartsRun)
	})
}

// selectionOutput は、job j の出力 run が、選びの step の出力そのものかを返します。
func selectionOutput(j wfJob) bool {
	_, outputs := j.get("outputs")
	_, run := yamlnode.Lookup(outputs, "run")
	return yamlnode.Scalar(run) == "${{ "+checksdecl.PartsRun+" }}"
}

// jobPartRefs は、job j の id と run を持つ step が選ぶ部分の字面と、選びを読む step を持つかと、選びの違反を返します。want は
// [stepPartRef] と同じ。
func jobPartRefs(j wfJob, want map[string]string) (refs []string, reads bool, problems []partProblem) {
	_, steps := yamlnode.Lookup(j.node, "steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return nil, false, nil
	}
	for _, st := range steps.Content {
		ref, line, msg := stepPartRef(st, want)
		if msg != "" {
			problems = append(problems, partProblem{line: line, msg: msg})
		} else if ref != "" && runStep(st) {
			refs = append(refs, ref)
		}
		reads = reads || ref != ""
	}
	return refs, reads, problems
}

// stepPartRef は、step st の if: が選びを読むなら、それが選ぶ部分の字面を返します。if: が宣言の部分（want: 字面 →
// 選びの式）の選びの式を末尾にちょうど1つ持つ形でなければ、その行と理由の文を返す。選びを読まない step は空を返す。
func stepPartRef(st *yaml.Node, want map[string]string) (ref string, line int, msg string) {
	_, v := yamlnode.Lookup(st, "if")
	if v == nil || v.Kind != yaml.ScalarNode || !strings.Contains(v.Value, checksdecl.PartsRun) {
		return "", 0, ""
	}
	cond := strings.TrimSpace(yamlnode.UnwrapExpr(v.Value))
	refs := partRefInIf.FindAllStringSubmatch(cond, -1)
	if len(refs) != 1 {
		return "", v.Line, fmt.Sprintf("選びを読む if: は、部分の選びの式をちょうど1つ持ちます（%d 個）", len(refs))
	}
	ref = refs[0][1]
	sel, ok := want[ref]
	switch {
	case !ok:
		return "", v.Line, fmt.Sprintf("if: が、宣言に無い部分 `%s` を選びます（宣言の部分: %s）", ref, strings.Join(sortedKeys(want), ", "))
	case !strings.HasSuffix(cond, "&& "+sel):
		return "", v.Line, fmt.Sprintf("部分 `%s` の step の if: の末尾に、`&& %s` をそのまま置いてください（選びが空なら全部を走らせる形）", ref, sel)
	}
	return ref, v.Line, ""
}

// runStep は、step が id と run を持つ（判定の step が結果を読む検査の step の形）かを返します。
func runStep(st *yaml.Node) bool {
	_, id := yamlnode.Lookup(st, "id")
	_, run := yamlnode.Lookup(st, "run")
	return id != nil && id.Kind == yaml.ScalarNode && id.Value != "" && run != nil
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
