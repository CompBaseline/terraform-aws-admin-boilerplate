package main

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/branchdecl"
	"scripts/lib/checksdecl"
	"scripts/lib/cientry"
	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

// absentRootKeys は、root の無い env の plan の context を報告する job が持てる key。needs と if: は、job を skip させ、required を
// 成功として満たす。
var absentRootKeys = []string{"runs-on", "timeout-minutes", "permissions", "steps"}

// defaultsKey は、run: の shell と場所の既定を置く、workflow と job の key。
const defaultsKey = "defaults"

// absentRootRun は、root の無い env の plan の context を報告する job の、最後の step の run: の全体。
func absentRootRun(env string, root cientry.Root) string {
	return fmt.Sprintf("echo \"❌ env %s の %s root がまだありません\"\nexit 1", env, root)
}

// planBodyFindings は、plan_env を持つ検査の workflow が、宣言の contexts の plan の入口を、それぞれちょうど1件の step で走らせることを
// 検査します。gate はこの workflow の結論だけを読むので、片方の root の step が無くても緑になる。
func planBodyFindings(in gateInput, byName map[string]wfDoc) []lintreport.Finding {
	var findings []lintreport.Finding
	for _, c := range in.decl.Checks {
		d, ok := byName[c.Workflow]
		if c.PlanEnv == "" || !ok {
			continue
		}
		var got []string
		for _, j := range d.jobs {
			got = append(got, planEntries(d, j)...)
		}
		slices.Sort(got)
		if want := slices.Sorted(slices.Values(c.Contexts)); !slices.Equal(got, want) {
			findings = append(findings, lintreport.Finding{File: d.file, Line: 1,
				Message: fmt.Sprintf("検査 `%s` の workflow が、条件も shell の指定も無い step で走らせる plan は %s でなければなりません（実際: %s）", c.Name, strings.Join(want, ", "), strings.Join(got, ", "))})
		}
	}
	return findings
}

// absentRootFindings は、デプロイブランチの ruleset が plan を求めるのに、plan_env の検査の無い env について、env が足している途中の
// 印を持つことと、その context を報告する job が必ず失敗する形（[absentRootJobFindings]）であることを検査します（ADR-0603 決定12・19）。
func absentRootFindings(in gateInput, docs []wfDoc) []lintreport.Finding {
	var findings []lintreport.Finding
	for _, b := range in.branches.Deploy {
		if b.Env == "" || slices.ContainsFunc(in.decl.Checks, func(c checksdecl.Check) bool { return c.PlanEnv == b.Env }) {
			continue
		}
		for _, root := range []cientry.Root{cientry.RootIdentity, cientry.RootWorkload} {
			findings = append(findings, absentRootOf(in, docs, b, root)...)
		}
	}
	return findings
}

// absentRootOf は、b の env の root の plan の context について [absentRootFindings] の検査をします。ruleset が求めない context は
// 対象にしない。
func absentRootOf(in gateInput, docs []wfDoc, b branchdecl.DeployBranch, root cientry.Root) []lintreport.Finding {
	name := "plan-" + b.Env + "-" + string(root)
	var findings []lintreport.Finding
	for _, c := range in.contexts {
		if c.Name == name && !b.BringingUp {
			findings = append(findings, lintreport.Finding{File: in.checksPath, Line: 1,
				Message: fmt.Sprintf("%s が required とする `%s` の、plan_env `%s` の検査がありません", c.File, name, b.Env)})
		}
	}
	for _, d := range docs {
		for _, j := range d.jobs {
			if j.id == name {
				findings = append(findings, absentRootJobFindings(d, j, absentRootRun(b.Env, root))...)
			}
		}
	}
	return findings
}

// absentRootJobFindings は、job j が、skip も失敗の無視もせずに、最後の step で run を走らせて失敗する形であることを検査します。
// run の実行を替えうるもの（workflow d の最上位の env: と defaults:、egress の生成した三つ組のほかの
// 前の step —— GITHUB_ENV などで、後の step の shell の起動を替えうる）も違反とする。
func absentRootJobFindings(d wfDoc, j wfJob, run string) []lintreport.Finding {
	var findings []lintreport.Finding
	add := func(line int, format string, args ...any) {
		findings = append(findings, lintreport.Finding{File: d.file, Line: line, Message: fmt.Sprintf("root の無い env の job `%s` ", j.id) + fmt.Sprintf(format, args...)})
	}
	for i := 0; i+1 < len(j.node.Content); i += 2 {
		if k := j.node.Content[i]; !slices.Contains(absentRootKeys, k.Value) {
			add(k.Line, "に %s: を置けません。置ける key は %s です", k.Value, strings.Join(absentRootKeys, ", "))
		}
	}
	for _, key := range []string{"env", defaultsKey} {
		if k, _ := yamlnode.Lookup(d.root, key); k != nil {
			add(k.Line, "の workflow の最上位に %s: を置けません", key)
		}
	}
	_, steps := j.get("steps")
	if steps == nil || steps.Kind != yaml.SequenceNode || len(steps.Content) == 0 {
		add(j.line, "に steps の一覧がありません")
		return findings
	}
	last := steps.Content[len(steps.Content)-1]
	for i := generatedTriple(d, j, steps); i < len(steps.Content)-1; i++ {
		add(steps.Content[i].Line, "の最後の step の前に置けるのは、egress の生成した三つ組だけです")
	}
	for i := 0; i+1 < len(last.Content); i += 2 {
		if k := last.Content[i]; k.Value != "name" && k.Value != "run" {
			add(k.Line, "の最後の step に %s: を置けません", k.Value)
		}
	}
	if _, r := yamlnode.Lookup(last, "run"); strings.TrimSpace(yamlnode.Scalar(r)) != run {
		add(last.Line, "の最後の step の run: は `%s` にします", strings.ReplaceAll(run, "\n", "; "))
	}
	return findings
}
