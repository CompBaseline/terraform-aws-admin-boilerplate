package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/checksdecl"
	"scripts/lib/lintreport"
	"scripts/lib/removedtree"
)

// inputSplit は、入力で artifact の名前を分ける式。1つ目と2つ目の部分一致が、入力が真と偽のときの字面。
var inputSplit = regexp.MustCompile(`\$\{\{\s*inputs\.` + removedtree.Input + `\s*&&\s*'([^']*)'\s*\|\|\s*'([^']*)'\s*\}\}`)

const (
	// prepareRemovalJob は、取り除きを1回だけ計算し、差分を artifact で渡す job の id。
	prepareRemovalJob = "prepare-removal"
	// applyRemovalAction は、checkout の直後に取り除きの差分を当てる composite action の uses:。
	applyRemovalAction = localActionPrefix + "apply-sample-removal"
	// uploadArtifactAction は、artifact を上げる action の uses: の `@` より前。
	uploadArtifactAction = "actions/upload-artifact"
)

// removedFindings は、取り除いた後の木で線の検証の検査を走らせる workflow が、組（[removedtree.Groups]）ごとに、その検査を
// ちょうど call-<name> で呼び、取り除きの差分を組の artifact に上げ、呼ばれる workflow がそれを当てた木で検査することを
// 確かめます。宣言に組の検査が無ければその組は見ない —— 検査が宣言から消えたことは、manifest に名を持つ sample-remove の
// check が落とす。
func removedFindings(in gateInput, byName map[string]wfDoc, failed map[string]bool) []lintreport.Finding {
	var findings []lintreport.Finding
	for _, g := range removedtree.Groups() {
		if !g.In(in.decl) {
			continue
		}
		checks, err := g.Checks(in.decl)
		if err != nil {
			return []lintreport.Finding{{File: in.checksPath, Line: 1, Message: err.Error()}}
		}
		if !failed[g.Workflow] {
			findings = append(findings, removedGroupFindings(in, byName, g, checks)...)
		}
	}
	return findings
}

func removedGroupFindings(in gateInput, byName map[string]wfDoc, g removedtree.Group, checks []checksdecl.Check) []lintreport.Finding {
	d, ok := byName[g.Workflow]
	if !ok {
		return []lintreport.Finding{{
			File: filepath.Join(in.workflowsDir, g.Workflow), Line: 1,
			Message: fmt.Sprintf("%s がありません（取り除いた後の木で %s の tree の検査を呼ぶ workflow です）", g.Workflow, in.checksPath),
		}}
	}
	var findings []lintreport.Finding
	if len(checks) == 0 {
		findings = append(findings, lintreport.Finding{File: d.file, Line: 1, Message: in.checksPath + " の、取り除いた後の木で走らせる検査が0件です"})
	}
	if !uploadsRemoval(d, g.Artifact()) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: 1, Message: fmt.Sprintf(
			"job `%s` に、取り除きの差分を artifact `%s` へ上げる step がありません", prepareRemovalJob, g.Artifact())})
	}
	spec := gateSpec{
		file: g.Workflow, checks: checks, setup: prepareRemovalJob,
		callers: callerTarget(g.Workflow), decl: in.decl,
		calledShape: func(d wfDoc) []lintreport.Finding { return removedCalledFindings(d, g.Artifact()) },
	}
	return append(findings, gateWorkflowFindings(spec, d, in.checksPath, byName)...)
}

// uploadsRemoval は、取り除きの job が artifact を name で上げる step を持つかを返します。
func uploadsRemoval(d wfDoc, name string) bool {
	for _, j := range d.jobs {
		if j.id != prepareRemovalJob {
			continue
		}
		_, steps := j.get("steps")
		if steps == nil {
			return false
		}
		return slices.ContainsFunc(steps.Content, func(st *yaml.Node) bool {
			return uploadsArtifact(stepUses(st)) && withValue(st, "name") == name
		})
	}
	return false
}

// withValue は、step の with: の key の値を返します。無ければ空。
func withValue(st *yaml.Node, key string) string {
	_, with := lookup(st, "with")
	if with == nil || with.Kind != yaml.MappingNode {
		return ""
	}
	_, v := lookup(with, key)
	if v == nil || v.Kind != yaml.ScalarNode {
		return ""
	}
	return v.Value
}

// removedCalledFindings は、呼ばれる workflow が workflow_call の入力 [removedtree.Input]（boolean、既定 false）を持ち、
// checkout するすべての job が、その直後の step で入力が真のときに artifact の取り除きの差分を当てることを確かめます。当てない job、
// checkout する job が1つも無い workflow、入力を渡さずに reusable workflow を呼ぶ job は、取り除く前の木を検査して緑を
// 返す。artifact を上げる step の名前は入力で分ける —— 同じ run で直接と取り除いた後の木の両方から呼ばれ、同じ名前の
// artifact は後から上げた側が落ちる。結果を Pull Request へ書くだけの job（[isCommentJob]）は、入力が真のときに走らないので見ない。
func removedCalledFindings(d wfDoc, artifact string) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: line, Message: "取り除いた後の木で呼ばれる workflow " + fmt.Sprintf(format, args...)})
	}

	if f := inputFinding(d); f != "" {
		add(1, "%s", f)
	}
	checkouts := 0
	for _, j := range d.jobs {
		if isCommentJob(d, j) {
			continue
		}
		checkouts += calledJobFindings(j, artifact, add)
	}
	if checkouts == 0 {
		add(1, "に checkout する job が1つもありません。取り除いた後の木を読まないまま緑を返します")
	}
	return findings
}

// calledJobFindings は、呼ばれる workflow の job 1つを検査し、checkout の数を返します。checkout は job の step の
// `actions/checkout@` だけを数え、composite action の中の checkout は見ない（.github/actions/ のどれも checkout しない）。
func calledJobFindings(j wfJob, artifact string, add func(line int, format string, args ...any)) int {
	if k, _ := j.get("uses"); k != nil {
		add(k.Line, "の job `%s` が reusable workflow を呼びます。入力が伝わらず、取り除く前の木で走ります", j.id)
		return 0
	}
	_, steps := j.get("steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		add(j.line, "の job `%s` の steps を step の並びとして読めません", j.id)
		return 0
	}
	checkouts := 0
	for i, st := range steps.Content {
		uses := stepUses(st)
		if uploadsArtifact(uses) && !splitByInput(st) {
			add(st.Line, "の job `%s` の artifact の名前が入力 `%s` で分かれていません。同じ run の2つの呼び出しで名前が重なります", j.id, removedtree.Input)
		}
		if uses == prCommentAction && !skipsWhenRemoved(st) {
			add(st.Line, "の job `%s` の Pull Request へ書く step の if: が `!inputs.%s` を項に持ちません。同じ marker のコメントを取り除いた後の木の結果で上書きします", j.id, removedtree.Input)
		}
		if !strings.HasPrefix(uses, checkoutAction+"@") {
			continue
		}
		checkouts++
		if i+1 >= len(steps.Content) || !applyStep(steps.Content[i+1], artifact) {
			add(st.Line, "の job `%s` の checkout の直後に、`if: inputs.%s` で `%s` に artifact `%s` を渡す step がありません", j.id, removedtree.Input, applyRemovalAction, artifact)
		}
	}
	return checkouts
}

// uploadsArtifact は、uses: が artifact を上げる action（`actions/upload-artifact` とその下の action）かを返します。
func uploadsArtifact(uses string) bool {
	return strings.HasPrefix(uses, uploadArtifactAction+"@") || strings.HasPrefix(uses, uploadArtifactAction+"/")
}

// splitByInput は、artifact を上げる step の with.name が、入力 [removedtree.Input] で別の字面を選ぶ式
// （`${{ inputs.remove_samples && '<a>' || '<b>' }}`、a と b は違う）を持つかを返します。
func splitByInput(st *yaml.Node) bool {
	m := inputSplit.FindStringSubmatch(withValue(st, "name"))
	return m != nil && m[1] != m[2]
}

// skipsWhenRemoved は、step の if: が `!inputs.remove_samples` を最も外側の `&&` の項に持つかを返します。括弧の外に
// `||` があれば偽 —— `&&` は `||` より強く結び付くので、項に持っても全体は入力で止まらない。
func skipsWhenRemoved(st *yaml.Node) bool {
	_, v := lookup(st, "if")
	if v == nil || v.Kind != yaml.ScalarNode {
		return false
	}
	terms, ok := topLevelAnd(unwrapExpr(v.Value))
	return ok && slices.Contains(terms, "!inputs."+removedtree.Input)
}

// inputFinding は、workflow_call の入力 [removedtree.Input] が boolean で既定が false でなければ、その理由を返します。
func inputFinding(d wfDoc) string {
	e, ok := d.event("workflow_call")
	if !ok || e.value == nil {
		return fmt.Sprintf("の workflow_call に入力 `%s` がありません", removedtree.Input)
	}
	_, inputs := lookup(e.value, "inputs")
	if inputs == nil || inputs.Kind != yaml.MappingNode {
		return fmt.Sprintf("の workflow_call に入力 `%s` がありません", removedtree.Input)
	}
	_, in := lookup(inputs, removedtree.Input)
	if in == nil || in.Kind != yaml.MappingNode {
		return fmt.Sprintf("の workflow_call に入力 `%s` がありません", removedtree.Input)
	}
	_, typ := lookup(in, "type")
	_, def := lookup(in, "default")
	if typ == nil || typ.Value != "boolean" || def == nil || def.Value != "false" {
		return fmt.Sprintf("の入力 `%s` は `type: boolean` と `default: false` にします", removedtree.Input)
	}
	return ""
}

// applyStep は、step が入力の真のときだけ、artifact の取り除きの差分を当てる形かを返します。
func applyStep(st *yaml.Node, artifact string) bool {
	if stepUses(st) != applyRemovalAction || withValue(st, "artifact") != artifact {
		return false
	}
	_, v := lookup(st, "if")
	return v != nil && v.Kind == yaml.ScalarNode && unwrapExpr(v.Value) == "inputs."+removedtree.Input
}
