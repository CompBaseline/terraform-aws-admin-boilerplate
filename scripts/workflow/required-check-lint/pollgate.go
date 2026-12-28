package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/gomodules"
	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

// pollSpec は、make の入口1つを決まった並びの step で走らせる job の形。gate と線の検証の判定（[gatePoll]・[linePoll]）と、
// 変更からの選び（[selectSpec]）が使う。event と group は、job だけを照らす [selectSpec] では空。
type pollSpec struct {
	job string
	// event は、workflow を起動するただ1つのイベント。
	event    string
	checkout map[string]string
	// run と env は、判定の step の run: と env の全体。
	run string
	env map[string]string
	// id と cond は、判定の step の id と if: の字面。id が空なら、どちらも置けない。
	id   string
	cond string
	// group は、workflow の concurrency の group。
	group string
	// perms は、判定の job の permissions の全体。
	perms map[string]string
	// over は、job の timeout-minutes がこれより長くなければならない分。
	over int
}

// fullCheckout は、変更の範囲を読む job の checkout の with。base の commit まで取る。
var fullCheckout = map[string]string{"fetch-depth": "0", "persist-credentials": "false"}

// linePoll は、線の検証の workflow の形。push の commit の木だけを読むので、履歴は取らない。
var linePoll = pollSpec{
	job:      lineGateJob,
	event:    "push",
	checkout: map[string]string{"persist-credentials": "false"},
	run:      "make ci-line-poll RUNNER_MODE=host",
	env:      envOfLines([]string{"GITHUB_TOKEN: ${{ github.token }}"}),
	group:    "line-verify-${{ github.ref }}",
	perms:    map[string]string{"actions": "read", "contents": "read"},
	over:     pollMinutes,
}

// sample:begin

// compareMinutes は、宣言を比べるだけの gate の job の timeout-minutes の下限から1を引いた値。.github/workflows/README.md の下限（10分）に
// 満たないと、runner の準備のやり直しだけで打ち切られうる。
const compareMinutes = 9

// sample:end

// sample:replace-begin
// gatePoll は、gate の workflow の形。検査の宣言を比べるだけで、run を問い合わせない（ADR-0603 決定18 の例外）。
var gatePoll = pollSpec{
	job:      gateJob,
	event:    "pull_request",
	checkout: fullCheckout,
	run:      "make ci-gate-compare RUNNER_MODE=host",
	env: envOfLines([]string{
		"MERGE_SHA: ${{ github.sha }}",
		"HEAD_SHA: ${{ github.event.pull_request.head.sha }}",
	}),
	group: "ci-gate-${{ github.ref }}",
	perms: map[string]string{"contents": "read"},
	over:  compareMinutes,
}

// sample:replace-with
// = // gatePoll は、gate の workflow の形。
// = var gatePoll = pollSpec{
// = 	job:      gateJob,
// = 	event:    "pull_request",
// = 	checkout: fullCheckout,
// = 	run:      "make ci-gate-poll RUNNER_MODE=host",
// = 	env: envOfLines([]string{
// = 		"MERGE_SHA: ${{ github.sha }}",
// = 		"HEAD_SHA: ${{ github.event.pull_request.head.sha }}",
// = 		"BASE_REF: ${{ github.base_ref }}",
// = 		"GITHUB_TOKEN: ${{ github.token }}",
// = 	}),
// = 	group: "ci-gate-${{ github.ref }}",
// = 	perms: map[string]string{"actions": "read", "contents": "read", "pull-requests": "read"},
// = 	over:  pollMinutes,
// = }
// sample:replace-end

// pollMinutes は、問い合わせの時間切れ（ADR-0603 決定18）。判定の job の timeout-minutes はこれより長くする —— 先に job が
// 打ち切られると、未着と未完の検査を名指せない。
const pollMinutes = 60

// 判定の step より前に置ける step の uses:（`@` より前）。
const (
	checkoutAction     = "actions/checkout"
	setupGoAction      = "actions/setup-go"
	fetchModulesAction = localActionPrefix + "go-modules"
)

// pollGateFindings は、gate の workflow が在り、[gatePoll] の形で、base の付け替えでも走り直す（[baseTypes]）ことを検査します。
func pollGateFindings(in gateInput, byName map[string]wfDoc, failed map[string]bool) []lintreport.Finding {
	d, ok := byName[ciGateFile]
	switch {
	case failed[ciGateFile]:
		return nil
	case !ok:
		return []lintreport.Finding{{
			File: filepath.Join(in.workflowsDir, ciGateFile), Line: 1,
			Message: fmt.Sprintf("%s がありません（%s の検査の結果を判定する workflow です）", ciGateFile, in.checksPath),
		}}
	}
	return append(typesFindings(d, baseTypes), pollWorkflowFindings(d, gatePoll, in.download)...)
}

// linePollFindings は、線の検証の workflow が在り、[linePoll] の形で、線への push を path で絞らずに起動することを検査します。
func linePollFindings(in gateInput, byName map[string]wfDoc, failed map[string]bool) []lintreport.Finding {
	d, ok := byName[lineVerifyFile]
	switch {
	case failed[lineVerifyFile]:
		return nil
	case !ok:
		return []lintreport.Finding{{
			File: filepath.Join(in.workflowsDir, lineVerifyFile), Line: 1,
			Message: fmt.Sprintf("%s がありません（%s の tree の検査の結果を判定する workflow です）", lineVerifyFile, in.checksPath),
		}}
	}
	return append(lineVerifyTriggerFindings(d, in.branches.Lines.Prefixes()), pollWorkflowFindings(d, linePoll, in.download)...)
}

// pollWorkflowFindings は、workflow d が s の形であることを検査します。job は判定の1つだけで、job の key と step は決めた
// ものだけを置ける。step を閉じた並びにすることで、ほかの commit を checkout する step も、判定の step の環境を替える
// step も置けない。
func pollWorkflowFindings(d wfDoc, s pollSpec, download gomodules.Download) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: line, Message: fmt.Sprintf(format, args...)})
	}

	for _, key := range []string{"env", "defaults"} {
		if k, _ := yamlnode.Lookup(d.root, key); k != nil {
			add(k.Line, "最上位に %s: を置けません。判定の step の環境・shell・場所を替えます", key)
		}
	}
	for _, e := range d.events {
		if e.name != s.event {
			add(e.line, "%s で起動できません。この workflow は %s だけで起動します", e.name, s.event)
		}
	}
	pollConcurrencyFindings(d, s, add)

	var judge *wfJob
	for _, j := range d.jobs {
		if j.id != s.job {
			add(j.line, "job `%s` を置けません。この workflow は判定の job `%s` だけを持ちます", j.id, s.job)
			continue
		}
		judge = &j
	}
	if judge == nil {
		add(1, oneJobFormat, s.job, 0)
		return findings
	}
	jobAdd := func(line int, format string, args ...any) {
		add(line, "job `%s` "+format, append([]any{s.job}, args...)...)
	}
	pollJobKeyFindings(*judge, s, jobAdd)
	pollStepsFindings(d, *judge, s, download, jobAdd)
	return findings
}

// pollConcurrencyFindings は、workflow d の concurrency が、group を s.group とし、前の run を取り消すことを検査します。
func pollConcurrencyFindings(d wfDoc, s pollSpec, add func(int, string, ...any)) {
	line := 1
	k, c := yamlnode.Lookup(d.root, "concurrency")
	if k != nil {
		line = k.Line
	}
	if !yamlnode.IsScalarMap(c, map[string]string{"group": s.group, "cancel-in-progress": "true"}) {
		add(line, "concurrency は `group: %s` と `cancel-in-progress: true` だけにします", s.group)
	}
}

// pollJobKeyFindings は、判定の job j が決めた key だけを持ち、permissions が s.perms とちょうど一致し、timeout-minutes が
// s.over より長いことを検査します。needs と if: は、判定を skip させうる。
func pollJobKeyFindings(j wfJob, s pollSpec, add func(int, string, ...any)) {
	allowed := []string{"runs-on", "timeout-minutes", "permissions", "steps"}
	for i := 0; i+1 < len(j.node.Content); i += 2 {
		if k := j.node.Content[i]; !slices.Contains(allowed, k.Value) {
			add(k.Line, "に %s: を置けません。置ける key は %s です", k.Value, strings.Join(allowed, ", "))
		}
	}
	if _, p := j.get("permissions"); !yamlnode.IsScalarMap(p, s.perms) {
		add(j.line, "の permissions は %s だけにします", yamlnode.JoinPairs(s.perms))
	}
	_, t := j.get("timeout-minutes")
	if n, err := strconv.Atoi(yamlnode.Scalar(t)); err != nil || n <= s.over {
		add(j.line, "の timeout-minutes は %d より大きい整数にします。先に打ち切られると、判定の理由を残せません", s.over)
	}
}

// pollStepsFindings は、job j の steps が、egress の生成した三つ組・checkout・setup-go・go のモジュールの取得・s の run の step の
// 順のちょうどその並びであることを検査します。三つ組が無いことは、ここでは見ない（egress-check が見る）。
func pollStepsFindings(d wfDoc, j wfJob, s pollSpec, download gomodules.Download, add func(int, string, ...any)) {
	_, steps := j.get("steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		add(j.line, "に steps の一覧がありません")
		return
	}
	rest := steps.Content[generatedTriple(d, j, steps):]
	shapes := pollShapes(s, goCache, download)
	leadingStepFindings(j, rest, shapes, add)
	for _, st := range rest[min(len(rest), len(shapes)):] {
		add(st.Line, "に余分な step があります。判定の結果を変えられます")
	}
}

// stepShape は、決まった位置に置く step の形と、その説明。
type stepShape struct {
	what string
	ok   func(*yaml.Node) bool
}

var (
	goCache   = map[string]string{"go-version-file": "scripts/go.mod", "cache": "true", "cache-dependency-path": "scripts/go.sum"}
	goNoCache = map[string]string{"go-version-file": "scripts/go.mod", "cache": "false"}
)

// pollShapes は、s の checkout から判定の step までの形を、置く順に返します。setupGo は setup-go の with の全体。
func pollShapes(s pollSpec, setupGo map[string]string, download gomodules.Download) []stepShape {
	judge := "env が " + yamlnode.JoinPairs(s.env) + " だけの `" + s.run + "`"
	if s.id != "" {
		judge = "id が " + s.id + "、if: が `" + s.cond + "`、" + judge
	}
	return []stepShape{
		{"with が " + yamlnode.JoinPairs(s.checkout) + " だけの " + checkoutAction, func(st *yaml.Node) bool {
			return usesStep(st, checkoutAction, s.checkout)
		}},
		{setupGoAction, func(st *yaml.Node) bool {
			return usesStep(st, setupGoAction, setupGo)
		}},
		{fetchModulesAction + "（か、それと同じ download）", func(st *yaml.Node) bool {
			return download.MatchNode(st) || usesStep(st, fetchModulesAction, map[string]string{"cache": "false"})
		}},
		{judge, func(st *yaml.Node) bool { return pollStep(st, s) }},
	}
}

// leadingStepFindings は、job j の step の並び rest（egress の生成した三つ組を除く）が、shapes の順の step で始まることを
// 検査します。
func leadingStepFindings(j wfJob, rest []*yaml.Node, shapes []stepShape, add func(int, string, ...any)) {
	for i, want := range shapes {
		if i >= len(rest) {
			add(j.line, "に %d 番目の step（%s）がありません（egress の生成した三つ組を除く）", i+1, want.what)
			continue
		}
		if !want.ok(rest[i]) {
			add(rest[i].Line, "の %d 番目の step は %s にします（egress の生成した三つ組を除く）", i+1, want.what)
		}
	}
}

// usesStep は、step st が action の uses: と、with だけを持つかを返します。
func usesStep(st *yaml.Node, action string, with map[string]string) bool {
	if st.Kind != yaml.MappingNode || !yamlnode.OnlyKeys(st, "name", "uses", "with") {
		return false
	}
	_, u := yamlnode.Lookup(st, "uses")
	name, _, _ := strings.Cut(yamlnode.Scalar(u), "@")
	_, w := yamlnode.Lookup(st, "with")
	return name == action && yamlnode.IsScalarMap(w, with)
}

// pollStep は、step st が s の判定の step（run: と env の全体、id と if: が一致し、ほかの key は name だけ）かを返します。
func pollStep(st *yaml.Node, s pollSpec) bool {
	keys := []string{"name", "env", "run"}
	if s.id != "" {
		keys = append(keys, "id", "if")
	}
	if st.Kind != yaml.MappingNode || !yamlnode.OnlyKeys(st, keys...) {
		return false
	}
	_, id := yamlnode.Lookup(st, "id")
	_, cond := yamlnode.Lookup(st, "if")
	if s.id != "" && (yamlnode.Scalar(id) != s.id || yamlnode.UnwrapExpr(yamlnode.Scalar(cond)) != s.cond) {
		return false
	}
	_, r := yamlnode.Lookup(st, "run")
	_, env := yamlnode.Lookup(st, "env")
	return strings.TrimSpace(yamlnode.Scalar(r)) == s.run && yamlnode.IsScalarMap(env, s.env)
}
