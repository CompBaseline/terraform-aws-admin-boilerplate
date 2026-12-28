package main

import (
	"cmp"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/checksdecl"
	"scripts/lib/commentjob"
	"scripts/lib/harden"
	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

const (
	commentJob        = commentjob.ID
	prCommentAction   = commentjob.PostAction
	pullRequestsScope = "pull-requests"
)

// commentShape は、workflow d を、結果を書くだけの job の形の判定（[commentjob]）が読む形にします。
func (d wfDoc) commentShape() commentjob.Workflow {
	w := commentjob.Workflow{File: d.file, Source: strings.Join(d.lines, "\n"), Root: d.root}
	for _, j := range d.jobs {
		w.Jobs = append(w.Jobs, j.commentShape())
	}
	return w
}

func (j wfJob) commentShape() commentjob.Job {
	return commentjob.Job{ID: j.id, Line: j.line, Node: j.node}
}

func isCommentJob(d wfDoc, j wfJob) bool {
	return commentjob.Is(d.commentShape(), j.commentShape())
}

// commentConditions は、commentJob j の step の if: が、[harden.Guard]・always()・検査の部分の選びと、[commentjob.BodyRef] が返す参照が空でないことの項だけの
// `&&` の積であることを検査します。ほかの項は、書くはずの結果を黙って落とす。
func (s checkSteps) commentConditions(d wfDoc, j wfJob) []lintreport.Finding {
	var findings []lintreport.Finding
	add := commentjob.Adder(d.file, &findings)
	_, steps := j.get("steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return nil
	}
	for _, st := range steps.Content[generatedTriple(d, j, steps):] {
		k, v := yamlnode.Lookup(st, "if")
		if k == nil {
			continue
		}
		terms, ok := yamlnode.IfTerms(v)
		if !ok {
			add(k.Line, "の step の if: を、項の `&&` の積として読めません")
			continue
		}
		ref := commentjob.BodyRef(st)
		for _, t := range terms {
			if t != harden.Guard && t != alwaysTerm && !s.commentPart(d, t) && (ref == "" || t != ref+" != ''") {
				add(k.Line, "の step の if: に、項 `%s` を置けません。書くはずの結果が黙って落ちます", t)
			}
		}
	}
	return findings
}

// commentPart は、commentJob の step の if: の項 t が、選びの step の出力を渡す job（[passesSelection]）の出力 run で読んだ、
// 検査の部分の選びの式かを返します。
func (s checkSteps) commentPart(d wfDoc, t string) bool {
	for _, j := range d.jobs {
		if !passesSelection(j) {
			continue
		}
		if from := "needs." + j.id + ".outputs.run"; strings.Contains(t, from) && s.parts[strings.ReplaceAll(t, from, checksdecl.PartsRun)] {
			return true
		}
	}
	return false
}

// comments は、検査の workflow d の commentJob の形と、書くことが無いときにそれを飛ばす形（[commentjob.QuietFindings]）を検査し、
// ほかの job が書き込みの権限（[writeGrantFindings]）も prCommentAction の step も持たないことを検査します。
func (s checkSteps) comments(d wfDoc) []lintreport.Finding {
	findings := append(writeGrantFindings(d), commentjob.QuietFindings(d.commentShape())...)
	for _, j := range d.jobs {
		if j.id == commentJob {
			findings = append(findings, commentjob.Findings(d.commentShape(), j.commentShape())...)
			findings = append(findings, s.commentConditions(d, j)...)
			continue
		}
		findings = append(findings, s.callGrantFindings(d, j)...)
		_, steps := j.get("steps")
		if steps == nil || steps.Kind != yaml.SequenceNode {
			continue
		}
		for _, st := range steps.Content {
			if yamlnode.StepUses(st) == prCommentAction {
				findings = append(findings, lintreport.Finding{File: d.file, Line: st.Line, Message: fmt.Sprintf("検査の workflow の job `%s` の step が Pull Request へ書きます。書く step は job `%s` だけに置きます", j.id, commentJob)})
			}
		}
	}
	return findings
}

// callGrantFindings は、reusable workflow を呼ぶ job j が、Pull Request へ書く権限を宣言の検査の workflow にだけ渡すことを検査します。
func (s checkSteps) callGrantFindings(d wfDoc, j wfJob) []lintreport.Finding {
	k, v := j.get("uses")
	_, perms := j.get("permissions")
	if k == nil || perms == nil || !grantsPullRequestsWrite(perms) {
		return nil
	}
	if name, ok := localWorkflow(j); ok && s.checked[name] {
		return nil
	}
	return []lintreport.Finding{{File: d.file, Line: k.Line, Message: fmt.Sprintf("検査の workflow の job `%s` が、宣言の検査でない reusable workflow `%s` へ `%s: write` を渡します。渡した先の job は、だれも照らしません", j.id, yamlnode.Scalar(v), pullRequestsScope)}}
}

// writeGrantFindings は、検査の workflow d で、commentJob のほかに Pull Request へ書ける権限を持つ所が無いことを検査します。reusable
// workflow を呼ぶ job は [checkSteps.callGrantFindings] が見る。理由は .github/workflows/README.md の「検査の workflow」が持つ。
func writeGrantFindings(d wfDoc) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(k *yaml.Node, where string) {
		findings = append(findings, lintreport.Finding{
			File: d.file, Line: k.Line,
			Message: fmt.Sprintf("検査の workflow の%sが `%s: write` を持っています。Pull Request へ書く権限は job `%s` だけに置きます", where, pullRequestsScope, commentJob),
		})
	}
	if k, v := yamlnode.Lookup(d.root, "permissions"); k != nil && grantsPullRequestsWrite(v) {
		add(k, "最上位の permissions ")
	}
	for _, j := range d.jobs {
		calls, _ := j.get("uses")
		if k, v := j.get("permissions"); k != nil && calls == nil && j.id != commentJob && grantsPullRequestsWrite(v) {
			add(k, " job `"+j.id+"` ")
		}
	}
	return findings
}

// grantsPullRequestsWrite は、permissions の値 v が `pull-requests: write` を与えるかを返します。
func grantsPullRequestsWrite(v *yaml.Node) bool {
	if v.Kind == yaml.ScalarNode {
		return strings.TrimSpace(v.Value) == "write-all"
	}
	_, scope := yamlnode.Lookup(v, pullRequestsScope)
	return strings.TrimSpace(cmp.Or(yamlnode.Scalar(scope), "none")) == "write"
}
