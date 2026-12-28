package commentjob

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

const (
	// QuietAction は、書くことの無い検査が前に書いたコメントも持たないことを、出力 quiet で返す action。
	QuietAction = "./.github/actions/find-pr-comments"
	// QuietOutput は、QuietAction の答えを job [ID] へ渡す、検査の job の出力の名前。
	QuietOutput = "comment-quiet"

	uploadAction = "actions/upload-artifact"
	githubExpr   = "${{ secrets.GITHUB_TOKEN }}"
	readAccess   = "read"
	outputsOf    = ".outputs."

	permissionsKey = "permissions"
	statusName     = `comment-status(?:-[a-z0-9-]+)?|[a-z0-9-]+-comment-status`
)

var (
	// statusRef は、書く step の status: の値。名前は掲載の判定の出力に限る。検査の実行の成否を渡す出力（trivy-fs-status など）は、
	// 検出が在っても success になる。
	statusRef = regexp.MustCompile(`^\$\{\{ needs\.([A-Za-z0-9_-]+)\.outputs\.(` + statusName + `) \}\}$`)
	// statusOutput は、掲載の判定の出力の名前。
	statusOutput = regexp.MustCompile(`^(?:` + statusName + `)$`)
	// uploadRef は、本文の artifact の ID を渡す出力の値。捕獲グループは、送った step の id。
	uploadRef = regexp.MustCompile(`^\$\{\{ steps\.([A-Za-z0-9_-]+)\.outputs\.artifact-id \}\}$`)
)

// source は、job [ID] が書くものと、それを渡す検査の job。どの並びも step の順。
type source struct {
	job       string
	statuses  []string
	artifacts []string
	markers   []string
	// bodies は、展開先の下の、本文の file 名。
	bodies []string
}

// sourceOf は、job [ID] の step から [source] を読みます。書く step と取り出す step が決まった形の参照を持ち、どれも同じ1つの job を
// 指すのでなければ偽。
func sourceOf(j Job) (source, bool) {
	var s source
	for _, st := range stepsOf(j) {
		uses := yamlnode.StepUses(st)
		ok := true
		switch {
		case uses == PostAction:
			ok = s.addPost(st)
		case strings.HasPrefix(uses, DownloadAction+"@"):
			ok = s.addFetch(st)
		}
		if !ok {
			return source{}, false
		}
	}
	return s, len(s.statuses) > 0 && len(s.artifacts) > 0
}

func (s *source) addPost(st *yaml.Node) bool {
	m := statusRef.FindStringSubmatch(withValue(st, "status"))
	marker := withValue(st, "marker")
	body, ok := strings.CutPrefix(withValue(st, "body-file"), bodyPath+"/")
	if m == nil || marker == "" || !ok || body == "" || slices.Contains(s.statuses, m[2]) {
		return false
	}
	s.statuses = append(s.statuses, m[2])
	s.markers = append(s.markers, marker)
	s.bodies = append(s.bodies, body)
	return s.from(m[1])
}

func (s *source) addFetch(st *yaml.Node) bool {
	job, name, ok := strings.Cut(strings.TrimPrefix(BodyRef(st), "needs."), outputsOf)
	if !ok || slices.Contains(s.artifacts, name) {
		return false
	}
	s.artifacts = append(s.artifacts, name)
	return s.from(job)
}

func (s *source) from(job string) bool {
	if s.job == "" {
		s.job = job
	}
	return s.job == job
}

// term は、書くことが無いと分かったときだけ job [ID] を飛ばす項を返します。打ち切りと失敗と空の出力では真になる。
func (s source) term() string {
	needs := "needs." + s.job
	parts := make([]string, 0, 2+len(s.statuses)+len(s.artifacts))
	parts = append(parts, needs+".result != 'success'", needs+outputsOf+QuietOutput+" != 'true'")
	for _, n := range s.statuses {
		parts = append(parts, needs+outputsOf+n+" != 'success'")
	}
	for _, n := range s.artifacts {
		parts = append(parts, needs+outputsOf+n+" == ''")
	}
	return "(" + strings.Join(parts, " || ") + ")"
}

// QuietFindings は、書くことが無いときに job [ID] を飛ばす形の workflow w が、その形を最後まで持つことを検査します。飛ばす条件・
// [QuietOutput]・[QuietAction] のどれも持たない workflow では、読み取りの権限だけを見る。
func QuietFindings(w Workflow) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: w.File, Line: line, Message: fmt.Sprintf(format, args...)})
	}
	readGrants(w, add)
	i := slices.IndexFunc(w.Jobs, func(j Job) bool { return j.ID == ID })
	var s source
	known := false
	if i >= 0 {
		s, known = sourceOf(w.Jobs[i])
	}
	skips := known && hasTerms(w.Jobs[i], append(terms(w), s.term()))
	if !skips && !slices.ContainsFunc(w.Jobs, givesQuiet) {
		return findings
	}
	if !known {
		add(1, "書くことが無いときに job `%s` を飛ばす形ですが、その job の書く step の marker・status（`${{ needs.<job>.outputs.<掲載の判定の出力> }}`）・body-file（`%s/<名前>`）と、取り出す step の artifact-ids を、1つの検査の job への参照として読めません", ID, bodyPath)
		return findings
	}
	if !skips {
		add(w.Jobs[i].Line, "job `%s` の if: に、項 `%s` がありません。書くことが無くても起きます", ID, s.term())
	}
	for _, j := range w.Jobs {
		switch {
		case j.ID == s.job:
			quietJob(j, s, add)
		case givesQuiet(j):
			add(j.Line, "job `%s` が、出力 `%s` か %s の step を持っています。置けるのは、書くものを渡す job `%s` だけです", j.ID, QuietOutput, QuietAction, s.job)
		}
	}
	return findings
}

// readGrants は、Pull Request を読む権限を、[QuietAction] の step を持つ job のほかに置かないことを検査します。検査の job は外から
// 取ったコードを動かすので、使わない権限を持たせない。reusable workflow を呼ぶ job は、呼ばれる側の和を渡すので見ない。
func readGrants(w Workflow, add func(line int, format string, args ...any)) {
	if k, v := yamlnode.Lookup(w.Root, permissionsKey); k != nil && readsPullRequests(v) {
		add(k.Line, "検査の workflow の最上位の permissions が、Pull Request を読む権限を持っています。置けるのは、%s の step を持つ job だけです", QuietAction)
	}
	for _, j := range w.Jobs {
		calls, _ := j.get("uses")
		if k, v := j.get(permissionsKey); k != nil && calls == nil && len(quietSteps(j)) == 0 && readsPullRequests(v) {
			add(k.Line, "検査の workflow の job `%s` が、Pull Request を読む権限を持っています。置けるのは、%s の step を持つ job だけです", j.ID, QuietAction)
		}
	}
}

func readsPullRequests(v *yaml.Node) bool {
	if v.Kind == yaml.ScalarNode {
		return strings.TrimSpace(v.Value) == "read-all"
	}
	_, scope := yamlnode.Lookup(v, "pull-requests")
	return strings.TrimSpace(yamlnode.Scalar(scope)) == readAccess
}

// quietJob は、書くものを渡す job j が、[QuietAction] の step を最後に1つだけ持ち、その答えと、s の出力を渡すことを検査します。
// step は if: を持てない。前の step が落ちれば飛び、答えは空になる。
func quietJob(j Job, s source, add func(line int, format string, args ...any)) {
	steps, at := stepsOf(j), quietSteps(j)
	if len(at) != 1 || at[0] != len(steps)-1 {
		add(j.Line, "job `%s` は、%s の step を、最後に1つだけ持つ必要があります", j.ID, QuietAction)
		return
	}
	st := steps[at[0]]
	_, id := yamlnode.Lookup(st, "id")
	if yamlnode.Scalar(id) == "" || !yamlnode.OnlyKeys(st, "name", "id", "uses", "with") {
		add(st.Line, "%s の step は id を持ち、ほかに置ける key は name・uses・with だけです。if: と continue-on-error は、答えの空と失敗を取り違えさせます", QuietAction)
	}
	if want := "${{ steps." + yamlnode.Scalar(id) + ".outputs.quiet }}"; output(j, QuietOutput) != want {
		add(j.Line, "job `%s` の出力 `%s` は `%s` にします", j.ID, QuietOutput, want)
	}
	if got := statusOutputs(j); !sameSet(got, s.statuses) {
		add(j.Line, "job `%s` の掲載の判定の出力（%s）と、job `%s` の書く step が読む出力（%s）が違います", j.ID, strings.Join(got, "、"), ID, strings.Join(s.statuses, "、"))
	}
	if _, v := j.get(permissionsKey); v == nil || !readsPullRequests(v) || v.Kind != yaml.MappingNode {
		add(j.Line, "job `%s` の permissions に `pull-requests: read` がありません。非公開のリポジトリで、前のコメントを読めません", j.ID)
	}
	quietInputs(j, st, s, add)
}

// quietInputs は、[QuietAction] の step st が、job [ID] の書く印と、その本文の元の file を、過不足なく受け取ることを検査します。
func quietInputs(j Job, st *yaml.Node, s source, add func(line int, format string, args ...any)) {
	_, with := yamlnode.Lookup(st, "with")
	if with == nil || !yamlnode.OnlyKeys(with, "github-token", "markers", "body-files") || withValue(st, "github-token") != githubExpr {
		add(st.Line, "%s の with: は、github-token（`%s`）・markers・body-files だけにします", QuietAction, githubExpr)
	}
	if !sameSet(lines(withValue(st, "markers")), s.markers) {
		add(st.Line, "%s の markers が、job `%s` の書く印（%s）と違います", QuietAction, ID, strings.Join(s.markers, "、"))
	}
	uploaded, files := uploads(j, s.artifacts), lines(withValue(st, "body-files"))
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, path.Base(f))
		if !slices.Contains(uploaded, f) {
			add(st.Line, "%s の body-files の `%s` は、job `%s` が取り出す artifact の path: に在りません", QuietAction, f, ID)
		}
	}
	if !sameSet(names, s.bodies) {
		add(st.Line, "%s の body-files の file 名が、job `%s` の書く本文（%s）と違います", QuietAction, ID, strings.Join(s.bodies, "、"))
	}
}

// uploads は、job j の出力 artifacts が ID を渡す artifact の、path: の行を返します。
func uploads(j Job, artifacts []string) []string {
	var out []string
	for _, a := range artifacts {
		m := uploadRef.FindStringSubmatch(output(j, a))
		if m == nil {
			continue
		}
		for _, st := range stepsOf(j) {
			if _, id := yamlnode.Lookup(st, "id"); yamlnode.Scalar(id) == m[1] && strings.HasPrefix(yamlnode.StepUses(st), uploadAction+"@") {
				out = append(out, lines(withValue(st, "path"))...)
			}
		}
	}
	return out
}

func hasTerms(j Job, want []string) bool {
	_, v := j.get("if")
	return sameTerms(v, want)
}

func givesQuiet(j Job) bool { return output(j, QuietOutput) != "" || len(quietSteps(j)) > 0 }

// quietSteps は、job j の [QuietAction] の step の位置を返します。
func quietSteps(j Job) []int {
	var at []int
	for i, st := range stepsOf(j) {
		if yamlnode.StepUses(st) == QuietAction {
			at = append(at, i)
		}
	}
	return at
}

func stepsOf(j Job) []*yaml.Node {
	_, steps := j.get("steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return nil
	}
	return steps.Content
}

func output(j Job, name string) string {
	_, outs := j.get("outputs")
	_, v := yamlnode.Lookup(outs, name)
	return strings.TrimSpace(yamlnode.Scalar(v))
}

// statusOutputs は、job j の、掲載の判定の出力の名前を返します。
func statusOutputs(j Job) []string {
	_, outs := j.get("outputs")
	if outs == nil || outs.Kind != yaml.MappingNode {
		return nil
	}
	var names []string
	for i := 0; i+1 < len(outs.Content); i += 2 {
		if n := outs.Content[i].Value; statusOutput.MatchString(n) {
			names = append(names, n)
		}
	}
	return names
}

func withValue(st *yaml.Node, key string) string {
	_, with := yamlnode.Lookup(st, "with")
	_, v := yamlnode.Lookup(with, key)
	return strings.TrimSpace(yamlnode.Scalar(v))
}

// lines は、s の空でない行を、前後の空白を除いて返します。
func lines(s string) []string {
	var out []string
	for l := range strings.Lines(s) {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
