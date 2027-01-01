// Package commentjob は、検査の結果を Pull Request へ書くだけの job（ADR-0026 決定17 の例外）の形を持ちます。検査の step を1つも
// 持てない形なので、飛んでも落ちても検査は欠けない。required-check-lint が job の skip と失敗の規則から外す job と、リリースの
// 記録が飛んでよいとする job を、同じ判定で決める。
package commentjob

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/harden"
	"scripts/lib/lintreport"
	"scripts/lib/removedtree" // remover:line
	"scripts/lib/xerrors"
	"scripts/lib/yamlnode"
)

const (
	// ID は、検査の結果を Pull Request へ書くだけの job の ID。
	ID = "comment"
	// PostAction は、Pull Request へ書く action。
	PostAction = "./.github/actions/upsert-pr-comment"
	// DownloadAction は、本文の artifact を取る action。
	DownloadAction = "actions/download-artifact"
	// PullRequest は、Pull Request で起動した run だけで走らせる項。
	PullRequest = "github.event_name == 'pull_request'"
	// Always は、前の job や step の落ちと取り消しでも走らせる項。
	Always = "always()"

	checkoutAction     = "actions/checkout"
	continueOnErrorKey = "continue-on-error"
)

// ErrJobs は、jobs: が `id: mapping` の並びでないこと。
var ErrJobs = xerrors.New("jobs: が「id: mapping」の並びではありません")

var perms = map[string]string{"contents": "read", "pull-requests": "write"}

// bodyID は、本文の artifact を取る step の artifact-ids の値。捕獲グループは、検査の job の出力への参照。
var bodyID = regexp.MustCompile(`^\$\{\{ (needs\.[A-Za-z0-9_-]+\.outputs\.[A-Za-z0-9_-]+) \}\}$`)

// bodyPath は、本文の展開先。workspace へ展開すると、検査の job が作った file が、この job が書き込みの権限で動かす action を
// 上書きできる。
const bodyPath = "${{ runner.temp }}/comment"

// Workflow は、形を照らす workflow。Source は File の全文、Root は最上位の mapping（[yamlnode.Document]）、Jobs は jobs: の
// 並びの順の job。
type Workflow struct {
	File   string
	Source string
	Root   *yaml.Node
	Jobs   []Job
}

// Job は、job の ID と、その行と、中身の mapping。
type Job struct {
	ID   string
	Line int
	Node *yaml.Node
}

// Read は、source を [Workflow] として読みます。[yamlnode.Document] が読めないものと、jobs: が `id: mapping` の並びでないものは誤り。
func Read(file, source string) (Workflow, error) {
	root, _, err := yamlnode.Document(source)
	if err != nil {
		return Workflow{}, err
	}
	_, jobs := yamlnode.Lookup(root, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return Workflow{}, ErrJobs
	}
	w := Workflow{File: file, Source: source, Root: root}
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		k, v := jobs.Content[i], jobs.Content[i+1]
		if v.Kind != yaml.MappingNode {
			return Workflow{}, ErrJobs
		}
		w.Jobs = append(w.Jobs, Job{ID: k.Value, Line: k.Line, Node: v})
	}
	return w, nil
}

func (j Job) get(key string) (*yaml.Node, *yaml.Node) { return yamlnode.Lookup(j.Node, key) }

// Is は、job j の ID が [ID] で、[Findings] の違反が0件かを返します。名前だけでは外さない —— 検査の step を持つ job が、名前だけで skip と失敗の規則を免れる。
func Is(w Workflow, j Job) bool {
	return j.ID == ID && len(Findings(w, j)) == 0
}

// Findings は、検査の結果を Pull Request へ書くだけの job j の形を検査します。gate は run の結論だけを読むので、
// 飛んでも落ちてもよいのは、検査の step を1つも持てない形の job に限る。
func Findings(w Workflow, j Job) []lintreport.Finding {
	var findings []lintreport.Finding
	add := Adder(w.File, &findings)
	if !yamlnode.OnlyKeys(j.Node, "needs", "if", "runs-on", "timeout-minutes", continueOnErrorKey, "permissions", "steps") {
		add(j.Line, "に置ける key は needs・if・runs-on・timeout-minutes・%s・permissions・steps だけです", continueOnErrorKey)
	}
	if _, v := j.get("needs"); !needsAllOthers(w, v) {
		add(j.Line, "の needs に、ほかの job をすべて1度ずつ並べてください。待たない job の結果は、書く前に空になります")
	}
	if want := terms(w); !hasTerms(j, want) {
		src, ok := sourceOf(j)
		switch {
		case !ok:
			add(j.Line, "の if: は `%s` にします", strings.Join(want, " && "))
		case !hasTerms(j, append(want, src.term())):
			add(j.Line, "の if: は `%s` にします。書くことが無いときに飛ばすなら、項 `%s` だけを足します", strings.Join(want, " && "), src.term())
		}
	}
	if _, v := j.get(continueOnErrorKey); yamlnode.Scalar(v) != "true" {
		add(j.Line, "に `%s: true` がありません。書き込みの失敗で検査の run が落ちます", continueOnErrorKey)
	}
	if _, v := j.get("permissions"); !yamlnode.IsScalarMap(v, perms) {
		add(j.Line, "の permissions は %s だけにします", yamlnode.JoinPairs(perms))
	}
	stepFindings(w, j, add)
	return findings
}

// Adder は、file の、書くだけの job の違反を findings に足す関数を返します。
func Adder(file string, findings *[]lintreport.Finding) func(line int, format string, args ...any) {
	return func(line int, format string, args ...any) {
		*findings = append(*findings, lintreport.Finding{File: file, Line: line, Message: "結果を Pull Request へ書く job `" + ID + "` " + fmt.Sprintf(format, args...)})
	}
}

// terms は、workflow w の job [ID] の if: が持つ項を返します。needs を持つ job は、待つ job が落ちると飛ぶ。飛んだ検査には
// 書く結果が無いので、その job が飛んでいないことを項に足す。
func terms(w Workflow) []string {
	out := []string{Always, PullRequest}
	for _, j := range w.Jobs {
		if k, _ := j.get("needs"); k != nil && j.ID != ID {
			out = append(out, "needs."+j.ID+".result != 'skipped'")
		}
	}
	// remover:begin
	if InputFinding(w.Root) == "" {
		out = append(out, "!inputs."+removedtree.Input)
	}
	// remover:end
	return out
}

// sameTerms は、if: の値 v が、want の項をちょうど1度ずつ持つ `&&` の積かを返します。順序は問わない。
func sameTerms(v *yaml.Node, want []string) bool {
	if v == nil {
		return false
	}
	got, ok := yamlnode.IfTerms(v)
	return ok && sameSet(got, want)
}

func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// needsAllOthers は、needs の値 v が、workflow w の job [ID] のほかの job をちょうど1度ずつ持つかを返します。
func needsAllOthers(w Workflow, v *yaml.Node) bool {
	if v == nil {
		return false
	}
	got, ok := yamlnode.Needs(v)
	if !ok || len(got) == 0 {
		return false
	}
	var want []string
	for _, j := range w.Jobs {
		if j.ID != ID {
			want = append(want, j.ID)
		}
	}
	return sameSet(got, want)
}

// stepFindings は、job j の step が、結果を取って書くだけの action であることを検査します。
func stepFindings(w Workflow, j Job, add func(line int, format string, args ...any)) {
	_, steps := j.get("steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		add(j.Line, "の steps を step の並びとして読めません")
		return
	}
	writes, fetches := false, false
	for _, st := range steps.Content[harden.LeadingTriple(w.Source, j.ID, yamlnode.Lines(steps)):] {
		uses := yamlnode.StepUses(st)
		writes = writes || uses == PostAction
		if strings.HasPrefix(uses, DownloadAction+"@") {
			fetches = true
			if BodyRef(st) == "" {
				add(st.Line, "の %s の with: は、artifact-ids（`${{ needs.<job>.outputs.<名前> }}`）・path（`%s`）・merge-multiple: true だけにします", DownloadAction, bodyPath)
			}
		}
		if k, _ := yamlnode.Lookup(st, "run"); k != nil || !allowedUses(uses) {
			add(st.Line, "に、結果を取って書くほかの step があります。置けるのは、checkout・%s・%s だけです", DownloadAction, PostAction)
		}
	}
	if !writes {
		add(j.Line, "に、Pull Request へ書く step（%s）がありません", PostAction)
	}
	if !fetches {
		add(j.Line, "に、本文を取る step（%s）がありません", DownloadAction)
	}
}

// BodyRef は、本文の artifact を取る step st が名指す、検査の job の出力への参照を返します。with: が決まった形でなければ空。
func BodyRef(st *yaml.Node) string {
	_, with := yamlnode.Lookup(st, "with")
	_, ids := yamlnode.Lookup(with, "artifact-ids")
	m := bodyID.FindStringSubmatch(yamlnode.Scalar(ids))
	if m == nil || !yamlnode.IsScalarMap(with, map[string]string{"artifact-ids": m[0], "path": bodyPath, "merge-multiple": "true"}) {
		return ""
	}
	return m[1]
}

func allowedUses(uses string) bool {
	return uses == PostAction || strings.HasPrefix(uses, checkoutAction+"@") || strings.HasPrefix(uses, DownloadAction+"@")
}

// remover:begin

// InputFinding は、最上位の mapping が root の workflow の、workflow_call の入力 [removedtree.Input] が boolean で既定が false でなければ、その理由を返します。
func InputFinding(root *yaml.Node) string {
	_, on := yamlnode.Lookup(root, "on")
	_, call := yamlnode.Lookup(on, "workflow_call")
	_, inputs := yamlnode.Lookup(call, "inputs")
	if inputs == nil || inputs.Kind != yaml.MappingNode {
		return fmt.Sprintf("の workflow_call に入力 `%s` がありません", removedtree.Input)
	}
	_, in := yamlnode.Lookup(inputs, removedtree.Input)
	if in == nil || in.Kind != yaml.MappingNode {
		return fmt.Sprintf("の workflow_call に入力 `%s` がありません", removedtree.Input)
	}
	_, typ := yamlnode.Lookup(in, "type")
	_, def := yamlnode.Lookup(in, "default")
	if typ == nil || typ.Value != "boolean" || def == nil || def.Value != "false" {
		return fmt.Sprintf("の入力 `%s` は `type: boolean` と `default: false` にします", removedtree.Input)
	}
	return ""
}

// remover:end
