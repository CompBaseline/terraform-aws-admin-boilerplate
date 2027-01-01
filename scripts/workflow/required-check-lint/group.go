package main

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/checkcallers"
	"scripts/lib/checksdecl"
	"scripts/lib/checktriggers"
	"scripts/lib/gomodules"
	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

const (
	// detectInfraJob は、資格情報を取る job の前に、インフラのコードの検出を走らせる job の id（ADR-0024 決定9）。中身は
	// oidc-job-lint が見る。
	detectInfraJob = "detect-infra-code"
	// pullRequestOnly は、選びの step を Pull Request の起動に限る式。ほかの起動では出力が空になり、全部を走らせる。
	pullRequestOnly = "github.event_name == 'pull_request'"
)

// selectSpec は、変更から走らせる検査を選ぶ job（[checksdecl.SelectJob]）の step の形。
var selectSpec = pollSpec{
	job:      checksdecl.SelectJob,
	checkout: fullCheckout,
	run:      "make ci-changes RUNNER_MODE=host",
	env: envOfLines([]string{
		"MERGE_SHA: ${{ github.sha }}",
		"HEAD_SHA: ${{ github.event.pull_request.head.sha }}",
		"BASE_REF: ${{ github.base_ref }}",
	}),
	id:    checksdecl.SelectStep,
	cond:  pullRequestOnly,
	perms: map[string]string{"contents": "read"},
}

// removalGateIf の always() は、呼んだ検査が落ちても判定を走らせるため。
const removalGateIf = "${{ always() && github.event_name == 'workflow_dispatch' && github.ref_type == 'branch' }}"

// removalGateName は、secret-scan.yaml が、起動元が取り除きの検証であることを github.workflow で見分ける名前。
const removalGateName = "Removal Gate"

var removalGateSpec = pollSpec{
	job:      "removed-tree-gate",
	checkout: map[string]string{"persist-credentials": "false"},
	run:      needsJudgeRun,
	env:      map[string]string{"NEEDS": needsEnv},
	perms:    map[string]string{"contents": "read"},
}

// checkGroup は、線への Pull Request で起動し、checks のうち選んだものを workflow_call で呼ぶ workflow。
type checkGroup struct {
	file   string
	checks []checksdecl.Check
	// detect が真なら、呼び出しは [detectInfraJob] の成功も待つ。
	detect bool
	// manual が真なら、手動でも起動し、[removalGateSpec] の job がすべての呼び出しの成功を判定する（ADR-0026 決定37）。
	manual bool
}

// checkGroups は、宣言 d の検査をまとめる workflow を返します。検査が0件のものは含まない。
func checkGroups(d checksdecl.Decl) []checkGroup {
	removal := checkGroup{file: checktriggers.RemovalWorkflow, manual: true}
	plan := checkGroup{file: checktriggers.PlanWorkflow, detect: true}
	for _, c := range d.Checks {
		switch {
		case c.Select != "":
			removal.checks = append(removal.checks, c)
		case c.PlanEnv != "":
			plan.checks = append(plan.checks, c)
		}
	}
	return slices.DeleteFunc([]checkGroup{removal, plan}, func(g checkGroup) bool { return len(g.checks) == 0 })
}

// groupFindings は、検査をまとめる workflow が在り、選びの job と、宣言の検査をちょうど1度ずつ呼ぶ job だけを持つことを
// 検査します。gate はまとめた workflow の run の結論だけを読むので、呼び出しが宣言と違う条件で skip すれば、検査が走らない
// まま緑になる。起動条件を生成する workflow（want）が無いことは [triggerFindings] が挙げる。
func groupFindings(in gateInput, want map[string]checktriggers.Regions, byName map[string]wfDoc, failed map[string]bool) []lintreport.Finding {
	var findings []lintreport.Finding
	for _, g := range checkGroups(in.decl) {
		d, ok := byName[g.file]
		_, generated := want[g.file]
		switch {
		case ok:
			findings = append(findings, groupJobsFindings(g, d, byName, in.checksPath)...)
			findings = append(findings, selectJobFindings(d, in.download)...)
			if g.manual {
				findings = append(findings, removalGateFindings(g, d, in.download)...)
			}
		case !failed[g.file] && !generated:
			findings = append(findings, lintreport.Finding{File: filepath.Join(in.workflowsDir, g.file), Line: 1,
				Message: fmt.Sprintf("%s がありません（%s の検査 %d 件を呼ぶ workflow です）", g.file, in.checksPath, len(g.checks))})
		}
	}
	return findings
}

// groupJobsFindings は、workflow d の job が、g の検査を呼ぶ job と、選びの job（と検出の job）だけであることを検査します。
func groupJobsFindings(g checkGroup, d wfDoc, byName map[string]wfDoc, checksPath string) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: line, Message: fmt.Sprintf(format, args...)})
	}
	fixed := []string{checksdecl.SelectJob}
	if g.detect {
		fixed = append(fixed, detectInfraJob)
	}
	calls := map[string]checksdecl.Check{}
	for _, c := range g.checks {
		calls[checksdecl.CallerJob(c.Name)] = c
	}
	seen := map[string]int{}
	for _, j := range d.jobs {
		seen[j.id]++
		if c, ok := calls[j.id]; ok {
			groupCallFindings(j, c, fixed, add)
			if called, ok := byName[c.Workflow]; ok {
				groupGrantFindings(j, called, add)
			}
		} else if own := g.ownJobs(fixed); !slices.Contains(own, j.id) {
			add(j.line, "job `%s` を置けません。この workflow は、%s の検査を呼ぶ job と %s だけを持ちます", j.id, checksPath, strings.Join(own, "・"))
		}
	}
	for _, c := range g.checks {
		if id := checksdecl.CallerJob(c.Name); seen[id] != 1 {
			add(1, oneJobFormat, id, seen[id])
		}
	}
	if g.detect && seen[detectInfraJob] != 1 {
		add(1, oneJobFormat, detectInfraJob, seen[detectInfraJob])
	}
	return findings
}

func (g checkGroup) ownJobs(fixed []string) []string {
	if !g.manual {
		return fixed
	}
	return append(slices.Clone(fixed), removalGateSpec.job)
}

// removalGateFindings は、取り除きの検証の workflow d が [removalGateName] の名前を持ち、Pull Request と手動でだけ起動し、
// 判定の job がちょうど1つ在って、g の検査の呼び出しのすべてを待ち、[removalGateSpec] の step だけでその成功を判定することを検査します（ADR-0026 決定19）。
func removalGateFindings(g checkGroup, d wfDoc, download gomodules.Download) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: line, Message: fmt.Sprintf(format, args...)})
	}
	if _, v := yamlnode.Lookup(d.root, "name"); yamlnode.Scalar(v) != removalGateName {
		add(1, "name: は `%s` にします。secret-scan.yaml が、走査の範囲をこの名前で選びます", removalGateName)
	}
	for _, e := range d.events {
		if e.name != string(checktriggers.PullRequest) && e.name != string(checktriggers.Manual) {
			add(e.line, "%s で起動できません。取り除きの検証は、Pull Request と、入力の無い手動の起動だけで起動します", e.name)
		}
	}
	var jobs []wfJob
	for _, j := range d.jobs {
		if j.id == removalGateSpec.job {
			jobs = append(jobs, j)
		}
	}
	if len(jobs) != 1 {
		add(1, oneJobFormat, removalGateSpec.job, len(jobs))
		return findings
	}
	j := jobs[0]
	jobAdd := func(line int, format string, args ...any) {
		add(line, "job `%s` "+format, append([]any{j.id}, args...)...)
	}
	removalGateKeyFindings(g, j, jobAdd)
	pollStepsFindings(d, j, removalGateSpec, download, jobAdd)
	return findings
}

// removalGateKeyFindings は、判定の job j の key と needs と if: を検査します。needs から漏れた呼び出しの失敗は、判定に現れない。
func removalGateKeyFindings(g checkGroup, j wfJob, add func(int, string, ...any)) {
	allowed := []string{"needs", "if", "runs-on", "timeout-minutes", "permissions", "steps"}
	for i := 0; i+1 < len(j.node.Content); i += 2 {
		if k := j.node.Content[i]; !slices.Contains(allowed, k.Value) {
			add(k.Line, "に %s: を置けません。置ける key は %s です", k.Value, strings.Join(allowed, ", "))
		}
	}
	want := make([]string, 0, len(g.checks))
	for _, c := range g.checks {
		want = append(want, checksdecl.CallerJob(c.Name))
	}
	slices.Sort(want)
	var got []string
	if _, needs := j.get("needs"); needs != nil {
		got, _ = yamlnode.Needs(needs)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		add(j.line, "の needs: は %s だけにします", strings.Join(want, ", "))
	}
	if _, v := j.get("if"); strings.TrimSpace(yamlnode.Scalar(v)) != removalGateIf {
		add(j.line, "の if: は `%s` にします", removalGateIf)
	}
	if _, p := j.get("permissions"); !yamlnode.IsScalarMap(p, removalGateSpec.perms) {
		add(j.line, "の permissions は %s だけにします", yamlnode.JoinPairs(removalGateSpec.perms))
	}
}

// groupCallFindings は、検査 c を呼ぶ job j が、fixed の job をちょうど待ち、選びの式だけを if: に持って、宣言の workflow を
// 呼ぶことを検査します。
func groupCallFindings(j wfJob, c checksdecl.Check, fixed []string, add func(int, string, ...any)) {
	allowed := []string{"needs", "if", "uses", "permissions", "secrets"}
	for i := 0; i+1 < len(j.node.Content); i += 2 {
		if k := j.node.Content[i]; !slices.Contains(allowed, k.Value) {
			add(k.Line, "job `%s` に %s: を置けません。置ける key は %s です", j.id, k.Value, strings.Join(allowed, ", "))
		}
	}
	var ids []string
	if _, needs := j.get("needs"); needs != nil {
		ids, _ = yamlnode.Needs(needs)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, slices.Sorted(slices.Values(fixed))) {
		add(j.line, "job `%s` の needs: は %s だけにします", j.id, strings.Join(fixed, ", "))
	}
	if _, v := j.get("if"); strings.TrimSpace(yamlnode.Scalar(v)) != groupCallIf(c, fixed) {
		add(j.line, "job `%s` の if: は `%s` にします", j.id, groupCallIf(c, fixed))
	}
	if _, v := j.get("uses"); yamlnode.Scalar(v) != localWorkflowPrefix+c.Workflow {
		add(j.line, "job `%s` の uses: は `%s` にします", j.id, localWorkflowPrefix+c.Workflow)
	}
}

// groupGrantFindings は、呼び出しの job j の permissions と secrets が、呼ばれる workflow called の宣言から作ったものと
// ちょうど一致することを検査します。広い権限と要らない secret は、Pull Request の木のコードを走らせる検査へ渡る。
func groupGrantFindings(j wfJob, called wfDoc, add func(int, string, ...any)) {
	perms, names, err := checkcallers.Grants(docSource(called))
	if err != nil {
		add(j.line, "job `%s` に渡す権限を、呼ばれる workflow から作れません: %v", j.id, err)
		return
	}
	if _, p := j.get("permissions"); !yamlnode.IsScalarMap(p, perms) {
		add(j.line, "job `%s` の permissions は、呼ばれる workflow の job の和（%s）だけにします", j.id, cmp.Or(yamlnode.JoinPairs(perms), "`{}`"))
	}
	secrets := map[string]string{}
	for _, n := range names {
		secrets[n] = "${{ secrets." + n + " }}"
	}
	k, s := j.get("secrets")
	if len(secrets) == 0 && k != nil {
		add(k.Line, "job `%s` に secrets: を置けません。呼ばれる workflow は secret を宣言していません", j.id)
	}
	if len(secrets) > 0 && !yamlnode.IsScalarMap(s, secrets) {
		add(j.line, "job `%s` の secrets は、呼ばれる workflow が宣言する %s だけにします", j.id, yamlnode.JoinPairs(secrets))
	}
}

// groupCallIf は、検査 c を呼ぶ job の if: の字面。status の関数を持たないので、fixed の job がどれか落ちれば走らず、その
// 落ちで run が落ちる。
func groupCallIf(c checksdecl.Check, fixed []string) string {
	sel := checksdecl.Selection(c.Name)
	if slices.Contains(fixed, detectInfraJob) {
		sel = "needs." + detectInfraJob + ".result == 'success' && (" + sel + ")"
	}
	return "${{ " + sel + " }}"
}

// selectJobFindings は、workflow d の選びの job がちょうど1つ在り、[selectSpec] の step だけを走らせて、その出力をそのまま
// 渡すことを検査します。出力が選びと違えば、どの検査も走らないまま緑になる。
func selectJobFindings(d wfDoc, download gomodules.Download) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: line, Message: fmt.Sprintf(format, args...)})
	}
	selectEnvFindings(d.root, add)
	var jobs []wfJob
	for _, j := range d.jobs {
		if j.id == selectSpec.job {
			jobs = append(jobs, j)
		}
	}
	if len(jobs) != 1 {
		add(1, oneJobFormat, selectSpec.job, len(jobs))
		return findings
	}
	j := jobs[0]
	jobAdd := func(line int, format string, args ...any) {
		add(line, "job `%s` "+format, append([]any{j.id}, args...)...)
	}
	selectKeyFindings(j, jobAdd)
	outputs := map[string]string{"run": "${{ steps." + selectSpec.id + ".outputs.run }}"}
	if _, o := j.get("outputs"); !yamlnode.IsScalarMap(o, outputs) {
		jobAdd(j.line, "の outputs は %s だけにします", yamlnode.JoinPairs(outputs))
	}
	pollStepsFindings(d, j, selectSpec, download, jobAdd)
	return findings
}

// selectKeyFindings は、選びの step を持つ job j が、選びを飛ばすか環境を替える key と、[selectSpec] のほかの権限を持たないことを
// 検査します。
func selectKeyFindings(j wfJob, add func(int, string, ...any)) {
	allowed := []string{"runs-on", "timeout-minutes", "permissions", "outputs", "steps"}
	for i := 0; i+1 < len(j.node.Content); i += 2 {
		if k := j.node.Content[i]; !slices.Contains(allowed, k.Value) {
			add(k.Line, "に %s: を置けません。置ける key は %s です", k.Value, strings.Join(allowed, ", "))
		}
	}
	if _, p := j.get("permissions"); !yamlnode.IsScalarMap(p, selectSpec.perms) {
		add(j.line, "の permissions は %s だけにします", yamlnode.JoinPairs(selectSpec.perms))
	}
}

// selectEnvFindings は、選びの step の環境・shell・場所を替える key を、workflow の最上位 root が持たないことを検査します。
func selectEnvFindings(root *yaml.Node, add func(int, string, ...any)) {
	for _, key := range []string{"env", "defaults"} {
		if k, _ := yamlnode.Lookup(root, key); k != nil {
			add(k.Line, "最上位に %s: を置けません。選びの step の環境・shell・場所を替えます", key)
		}
	}
}
