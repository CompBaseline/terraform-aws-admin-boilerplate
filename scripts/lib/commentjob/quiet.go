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
	// QuietAction は、書くことが無いときだけ出力 quiet を true にする action の uses の値。
	QuietAction = "./.github/actions/find-pr-comments"
	// QuietOutput は、QuietAction の答えを job [ID] へ渡す、検査の job の出力の名前。
	QuietOutput = "comment-quiet"

	uploadAction = "actions/upload-artifact"
	githubExpr   = "${{ secrets.GITHUB_TOKEN }}"
	readAccess   = "read"
	outputsOf    = ".outputs."

	permissionsKey = "permissions"
	tempPrefix     = "${{ runner.temp }}/"
	stepOutput     = `steps\.[A-Za-z0-9_-]+\.outputs\.[A-Za-z0-9_-]+`
	statusName     = `comment-status(?:-[a-z0-9-]+)?|[a-z0-9-]+-comment-status`
)

var (
	// statusRef は、書く step の status: の値。名前は掲載の判定の出力に限る。検査の実行の成否を渡す出力（trivy-fs-status など）は、
	// 検出が在っても success になる。
	statusRef    = regexp.MustCompile(`^\$\{\{ needs\.([A-Za-z0-9_-]+)\.outputs\.(` + statusName + `) \}\}$`)
	statusOutput = regexp.MustCompile(`^(?:` + statusName + `)$`)
	// statusExpr は、掲載の判定の出力の値。ほかの式は、[QuietAction] の step と job の出力とで、評価の時点による違いが出うる。
	statusExpr = regexp.MustCompile(`^\$\{\{ ` + stepOutput + `(?: == '[^']*'(?: && ` + stepOutput + ` == '[^']*')* && 'success' \|\| '[a-z]+')? \}\}$`)
	// uploadRef の捕獲グループは、本文を送った step の id。
	uploadRef = regexp.MustCompile(`^\$\{\{ steps\.([A-Za-z0-9_-]+)\.outputs\.artifact-id \}\}$`)
	// literalMarker に式を含めない。式は job ごとに別の値になり、探す印と書く印が分かれる。
	literalMarker = regexp.MustCompile(`^<!-- [a-z0-9-]+ -->$`)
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
	if m == nil || !literalMarker.MatchString(marker) || !ok || body == "" || slices.Contains(s.statuses, m[2]) {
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

// QuietFindings は、飛ばす項・出力 [QuietOutput]・[QuietAction] の step のどれかを持つ workflow w が、書くことが無いときに job [ID] を
// 飛ばす形をすべて持つことを検査します。Pull Request を読む権限の置き場は、どれも持たない workflow でも検査する。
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
	found := false
	for _, j := range w.Jobs {
		switch {
		case j.ID == s.job:
			found = true
			quietJob(j, s, add)
		case givesQuiet(j):
			add(j.Line, "job `%s` が、出力 `%s` か %s の step を持っています。置けるのは、書くものを渡す job `%s` だけです", j.ID, QuietOutput, QuietAction, s.job)
		}
	}
	if !found {
		add(w.Jobs[i].Line, "job `%s` が読む job `%s` がありません", ID, s.job)
	}
	return findings
}

// readGrants は、Pull Request を読む権限を、[QuietAction] の step を持つ job のほかに置かないことを検査します。検査の job は外から
// 取ったコードを動かすので、使わない権限を持たせない。reusable workflow を呼ぶ job が渡す先は、required-check-lint が見る。
func readGrants(w Workflow, add func(line int, format string, args ...any)) {
	if k, v := yamlnode.Lookup(w.Root, permissionsKey); k != nil && ReadsPullRequests(v) {
		add(k.Line, "検査の workflow の最上位の permissions が、Pull Request を読む権限を持っています。置けるのは、%s の step を持つ job だけです", QuietAction)
	}
	for _, j := range w.Jobs {
		calls, _ := j.get("uses")
		if k, v := j.get(permissionsKey); k != nil && calls == nil && len(quietSteps(j)) == 0 && ReadsPullRequests(v) {
			add(k.Line, "検査の workflow の job `%s` が、Pull Request を読む権限を持っています。置けるのは、%s の step を持つ job だけです", j.ID, QuietAction)
		}
	}
}

// ReadsPullRequests は、permissions の値 v が、Pull Request を読むだけの権限を与えるかを返します。
func ReadsPullRequests(v *yaml.Node) bool {
	if v.Kind == yaml.ScalarNode {
		return strings.TrimSpace(v.Value) == "read-all"
	}
	_, scope := yamlnode.Lookup(v, "pull-requests")
	return strings.TrimSpace(yamlnode.Scalar(scope)) == readAccess
}

// quietJob は、前の step が落ちれば [QuietAction] の step が飛び、[QuietOutput] が空になる形を job j に求めます。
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
	} else if want := "${{ steps." + yamlnode.Scalar(id) + ".outputs.quiet }}"; output(j, QuietOutput) != want {
		add(j.Line, "job `%s` の出力 `%s` は `%s` にします", j.ID, QuietOutput, want)
	}
	if got := statusOutputs(j); !sameSet(got, s.statuses) {
		add(j.Line, "job `%s` の掲載の判定の出力（%s）と、job `%s` の書く step が読む出力（%s）が違います", j.ID, strings.Join(got, "、"), ID, strings.Join(s.statuses, "、"))
	}
	if _, v := j.get(permissionsKey); v == nil || !ReadsPullRequests(v) || v.Kind != yaml.MappingNode {
		add(j.Line, "job `%s` の permissions に `pull-requests: read` がありません。非公開のリポジトリで、前のコメントを読めません", j.ID)
	}
	quietInputs(j, st, s, add)
}

// quietInputs は、[QuietAction] の step st が、job [ID] の書く印・status・本文の元の file を、過不足なく受け取ることを検査します。
// status も渡すのは、if: の式の比較が大文字と小文字を区別せず、[PostAction] の比較が区別するからである。
func quietInputs(j Job, st *yaml.Node, s source, add func(line int, format string, args ...any)) {
	_, with := yamlnode.Lookup(st, "with")
	if with == nil || !yamlnode.OnlyKeys(with, "github-token", "markers", "statuses", "body-files") || withValue(st, "github-token") != githubExpr {
		add(st.Line, "%s の with: は、github-token（`%s`）・markers・statuses・body-files だけにします", QuietAction, githubExpr)
	}
	if !sameSet(lines(withValue(st, "markers")), s.markers) {
		add(st.Line, "%s の markers が、job `%s` の書く印（%s）と違います", QuietAction, ID, strings.Join(s.markers, "、"))
	}
	statuses := make([]string, 0, len(s.statuses))
	for _, n := range s.statuses {
		v := output(j, n)
		statuses = append(statuses, v)
		if v != "" && !statusExpr.MatchString(v) {
			add(j.Line, "job `%s` の出力 `%s` は、`${{ steps.<id>.outputs.<名前> }}` か、その比較の `&&` の後に `&& 'success' || '<ほかの語>'` を続けた式にします", j.ID, n)
		}
	}
	if !sameSet(lines(withValue(st, "statuses")), statuses) {
		add(st.Line, "%s の statuses が、job `%s` の書く step が読む出力の値（%s）と違います", QuietAction, ID, strings.Join(statuses, "、"))
	}
	uploaded, files := uploads(j, s.artifacts), lines(withValue(st, "body-files"))
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, path.Base(f))
		if !slices.ContainsFunc(uploaded, func(paths []string) bool { return atRoot(paths, f) }) {
			add(st.Line, "%s の body-files の `%s` を、job `%s` が取り出す artifact の直下の file として読めません。path: に同じ字面で書き、ほかの行もそのディレクトリの下に揃えます", QuietAction, f, ID)
		}
	}
	if !sameSet(names, s.bodies) {
		add(st.Line, "%s の body-files の file 名が、job `%s` の書く本文（%s）と違います", QuietAction, ID, strings.Join(s.bodies, "、"))
	}
}

// uploads は、job j の出力 artifacts が ID を渡す artifact ごとの、path: の行を返します。
func uploads(j Job, artifacts []string) [][]string {
	var out [][]string
	for _, a := range artifacts {
		m := uploadRef.FindStringSubmatch(output(j, a))
		if m == nil {
			continue
		}
		for _, st := range stepsOf(j) {
			if _, id := yamlnode.Lookup(st, "id"); yamlnode.Scalar(id) == m[1] && strings.HasPrefix(yamlnode.StepUses(st), uploadAction+"@") {
				out = append(out, lines(withValue(st, "path")))
			}
		}
	}
	return out
}

// atRoot は、path: が paths の artifact で、file f が直下に置かれるかを返します。upload-artifact は、すべての行に共通の親
// ディレクトリを根にする。式は展開で行や階層が増えうるので、先頭の runner.temp だけを受ける。
func atRoot(paths []string, f string) bool {
	dir := path.Dir(f)
	for _, p := range paths {
		if rest := strings.TrimPrefix(p, tempPrefix); strings.ContainsAny(p, "*?[!") || strings.Contains(p, "..") || strings.Contains(rest, "${{") {
			return false
		}
		under := strings.HasPrefix(p, dir+"/")
		if dir == "." {
			under = !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") && !strings.HasPrefix(p, "$")
		}
		if !under {
			return false
		}
	}
	return slices.Contains(paths, f)
}

func hasTerms(j Job, want []string) bool {
	_, v := j.get("if")
	return sameTerms(v, want)
}

func givesQuiet(j Job) bool {
	_, outs := j.get("outputs")
	k, _ := yamlnode.Lookup(outs, QuietOutput)
	return k != nil || len(quietSteps(j)) > 0
}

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

func lines(s string) []string {
	var out []string
	for l := range strings.Lines(s) {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
