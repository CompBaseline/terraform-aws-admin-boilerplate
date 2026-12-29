package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/checksdecl"
	"scripts/lib/cientry"
	"scripts/lib/harden"
	"scripts/lib/requiredchecks"
)

// editorconfig-checker-disable -- raw string の fixture は埋め込んだ YAML の字下げを持つ。撤回: fixture を外部ファイルへ移したとき

const planBody = `on:
  workflow_call:
jobs:
  plan:
    runs-on: x
    steps:
      - run: make ci-plan-dev-identity RUNNER_MODE=host
      - run: make ci-plan-dev-workload RUNNER_MODE=host
`

const absentGate = `on:
  pull_request:
jobs:
  plan-dev-identity:
    runs-on: x
    timeout-minutes: 5
    permissions:
      contents: read
    steps:
      - name: Report
        run: |
          echo "❌ env dev の identity root がまだありません"
          exit 1
`

// editorconfig-checker-enable

func hardenedGate(t *testing.T) string {
	t.Helper()
	triple := harden.Render("        uses: bullfrogsec/bullfrog@"+strings.Repeat("0", 40)+" # v0.0.0", []string{"        with:", "          egress-policy: block"})
	var sb strings.Builder
	for _, l := range triple {
		sb.WriteString(l + "\n")
	}
	return edit(t, absentGate, "    steps:\n", "    steps:\n"+sb.String())
}

func edit(t *testing.T, src, from, to string) string {
	t.Helper()
	out := strings.Replace(src, from, to, 1)
	require.NotEqual(t, src, out, "置き換えが空振りしている")
	return out
}

func Test_planBodyFindings(t *testing.T) {
	t.Parallel()
	in := gateInput{decl: checksdecl.Decl{Checks: []checksdecl.Check{
		{Name: "terraform-plan-dev", Workflow: "p.yaml", PlanEnv: "dev", Contexts: []string{"plan-dev-identity", "plan-dev-workload"}},
		{Name: "lint", Workflow: "lint.yaml"},
	}}}
	const workload = "      - run: make ci-plan-dev-workload RUNNER_MODE=host\n"
	for name, c := range map[string]struct {
		src string
		ok  bool
	}{
		"2つの root の入口がちょうど1件ずつ":        {planBody, true},
		"片方の root の step が無い":          {edit(t, planBody, workload, ""), false},
		"別の env の入口に替わる":               {edit(t, planBody, "ci-plan-dev-workload", "ci-plan-stg-workload"), false},
		"条件つきの step になる":               {edit(t, planBody, workload, workload+"        if: false\n"), false},
		"失敗を無視する step になる":             {edit(t, planBody, workload, workload+"        continue-on-error: true\n"), false},
		"shell が plan の実行を省く step になる": {edit(t, planBody, workload, workload+"        shell: 'true {0}'\n"), false},
		"job の既定の shell が実行を省く":        {edit(t, planBody, "    steps:\n", "    defaults:\n      run:\n        shell: 'true {0}'\n    steps:\n"), false},
		"workflow の既定の shell が実行を省く":   {edit(t, planBody, "jobs:\n", "defaults:\n  run:\n    shell: 'true {0}'\njobs:\n"), false},
		"入口が0件":             {strings.ReplaceAll(planBody, "make ci-plan-", "echo ci-plan-"), false},
		"同じ入口が2件":           {planBody + workload, false},
		"別の job に分かれていてもよい": {edit(t, planBody, workload, "  other:\n    runs-on: x\n    steps:\n"+workload), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := planBodyFindings(in, map[string]wfDoc{"p.yaml": parsed(t, "wf/p.yaml", c.src)})
			assert.Equal(t, c.ok, len(got) == 0, messages(got))
		})
	}
}

func Test_absentRootFindings(t *testing.T) {
	t.Parallel()
	input := func(marked bool, checks ...checksdecl.Check) gateInput {
		return gateInput{
			checksPath: "checks.json",
			contexts:   []requiredchecks.Context{{Name: "plan-dev-identity", File: "rulesets/develop.json"}},
			decl:       checksdecl.Decl{Checks: checks},
			branches:   branchdecl.Branches{Deploy: []branchdecl.DeployBranch{{Branch: "develop", Env: "dev", BringingUp: marked}}},
		}
	}
	docs := func(t *testing.T, src string) []wfDoc {
		t.Helper()
		return []wfDoc{parsed(t, "wf/deploy-gate-dev.yaml", src)}
	}

	t.Run("印の付いた env で、必ず失敗する job なら違反なし", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, messages(absentRootFindings(input(true), docs(t, absentGate))))
	})

	t.Run("egress の生成した三つ組を前に持っても違反なし", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, messages(absentRootFindings(input(true), docs(t, hardenedGate(t)))))
	})

	t.Run("前の3つの step のどれかが三つ組と違えば違反", func(t *testing.T) {
		t.Parallel()
		src := edit(t, hardenedGate(t), harden.Recovery()[0], "      - name: Other")
		assert.Contains(t, messages(absentRootFindings(input(true), docs(t, src))), "最後の step の前に置けるのは")
	})

	t.Run("三つ組の後ろに step を足せば違反", func(t *testing.T) {
		t.Parallel()
		src := edit(t, hardenedGate(t), "      - name: Report\n", "      - run: echo\n      - name: Report\n")
		assert.Contains(t, messages(absentRootFindings(input(true), docs(t, src))), "最後の step の前に置けるのは")
	})

	t.Run("印が無ければ、plan_env の検査が無いことを違反にする", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, messages(absentRootFindings(input(false), docs(t, absentGate))), "plan_env `dev` の検査がありません")
	})

	t.Run("plan_env の検査が在る env は対象にしない", func(t *testing.T) {
		t.Parallel()
		src := edit(t, absentGate, "exit 1", "exit 0")
		assert.Empty(t, absentRootFindings(input(true, checksdecl.Check{PlanEnv: "dev"}), docs(t, src)))
	})

	for name, c := range map[string]struct{ from, to, want string }{
		"成功を報告する":                  {"exit 1", "exit 0", "run: は"},
		"後ろに step を足す":             {"          exit 1\n", "          exit 1\n      - run: echo ok\n", "run: は"},
		"job に if: を置く":            {"    timeout-minutes: 5\n", "    if: false\n", "に if: を置けません"},
		"job に needs: を置く":         {"    timeout-minutes: 5\n", "    needs: other\n", "に needs: を置けません"},
		"job の失敗を無視する":             {"    timeout-minutes: 5\n", "    continue-on-error: true\n", "に continue-on-error: を置けません"},
		"step の失敗を無視する":            {"      - name: Report\n", "      - continue-on-error: true\n", "最後の step に continue-on-error: を置けません"},
		"step に条件を置く":              {"      - name: Report\n", "      - if: false\n", "最後の step に if: を置けません"},
		"step の shell を替える":        {"      - name: Report\n", "      - shell: 'true {0}'\n", "最後の step に shell: を置けません"},
		"workflow の既定の shell を替える": {"jobs:\n", "defaults:\n  run:\n    shell: 'true {0}'\njobs:\n", "最上位に defaults: を置けません"},
		"workflow の env を置く":       {"jobs:\n", "env:\n  BASH_ENV: x\njobs:\n", "最上位に env: を置けません"},
		"job の既定の shell を替える":      {"    timeout-minutes: 5\n", "    defaults:\n      run:\n        shell: 'true {0}'\n", "に defaults: を置けません"},
		"前の step で run: を走らせる":     {"      - name: Report\n", "      - run: echo BASH_ENV=x >> \"$GITHUB_ENV\"\n      - name: Report\n", "最後の step の前に置けるのは"},
		"前の step でほかの action を使う":  {"      - name: Report\n", "      - uses: a/b@v1\n      - name: Report\n", "最後の step の前に置けるのは"},
		"別の root の文を出す":            {"dev の identity", "dev の workload", "run: は"},
	} {
		t.Run(name+"なら違反", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, messages(absentRootFindings(input(true), docs(t, edit(t, absentGate, c.from, c.to)))), c.want)
		})
	}

	for name, steps := range map[string]string{"無い": "", "空の配列": "    steps: []\n", "配列でない": "    steps:\n      run: exit 1\n"} {
		t.Run("steps が"+name+"なら違反", func(t *testing.T) {
			t.Parallel()
			src := "on:\n  pull_request:\njobs:\n  plan-dev-identity:\n    runs-on: x\n" + steps
			assert.Contains(t, messages(absentRootFindings(input(true), docs(t, src))), "steps の一覧がありません")
		})
	}
}

func Test_absentRootRun(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "echo \"❌ env stg の workload root がまだありません\"\nexit 1", absentRootRun("stg", cientry.RootWorkload))
}

func Test_absentRootOf(t *testing.T) {
	t.Parallel()
	b := branchdecl.DeployBranch{Branch: "develop", Env: "dev"}
	in := gateInput{checksPath: "checks.json", contexts: []requiredchecks.Context{{Name: "plan-dev-identity", File: "rulesets/develop.json"}}}
	docs := []wfDoc{parsed(t, "wf/deploy-gate-dev.yaml", absentGate)}

	assert.Contains(t, messages(absentRootOf(in, docs, b, cientry.RootIdentity)), "`plan-dev-identity`")
	assert.Empty(t, absentRootOf(in, docs, b, cientry.RootWorkload), "ruleset が求めない context は対象にしない")
	b.BringingUp = true
	assert.Empty(t, absentRootOf(in, docs, b, cientry.RootIdentity))
}

func Test_absentRootJobFindings(t *testing.T) {
	t.Parallel()
	d := parsed(t, "wf/deploy-gate-dev.yaml", absentGate)
	require.Len(t, d.jobs, 1)
	assert.Empty(t, absentRootJobFindings(d, d.jobs[0], absentRootRun("dev", cientry.RootIdentity)))

	got := absentRootJobFindings(d, d.jobs[0], absentRootRun("dev", cientry.RootWorkload))
	require.Len(t, got, 1)
	assert.Equal(t, "wf/deploy-gate-dev.yaml", got[0].File)
	assert.Contains(t, got[0].Message, "job `plan-dev-identity` の最後の step の run: は")
}
