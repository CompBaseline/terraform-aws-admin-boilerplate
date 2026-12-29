package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/bringup"
	"scripts/lib/xerrors"
)

var (
	policyRow = regexp.MustCompile(`(?m)^\s*(?:(?:override|export)\s+)*POLICY_NAMESPACES_([A-Z_]+)\s*[:+?]*=\s*(.*)$`)
	denyRow   = regexp.MustCompile(`EnvRole: "(ops-[a-z]+)", AssumeDeniedFrom: (\w+)\}`)
)

type checkRow struct {
	Name     string   `json:"name"`
	PlanEnv  string   `json:"plan_env"`
	Contexts []string `json:"contexts"`
}

// remaining は、開始の木だけを見て、残るべきものの集合と替えた値を照らします。数ではなく名前で比べます。
func remaining(t tree) []string {
	var out []string

	out = append(out, sameSet("env の root", wantRoots, rootsOf(t))...)
	out = append(out, sameSet("ruleset", wantRulesets, namesIn(t, rulesetDir, ".json"))...)
	out = append(out, remainingChecks(t)...)
	out = append(out, remainingEnvironments(t)...)
	out = append(out, remainingBranches(t)...)
	out = append(out, remainingMock(t)...)
	out = append(out, remainingCalls(t)...)
	out = append(out, remainingPolicies(t)...)

	return append(out, remainingValues(t)...)
}

func sameSet(what string, want, got []string) []string {
	var out []string

	want, got = slices.Sorted(slices.Values(want)), slices.Sorted(slices.Values(got))
	if slices.Equal(want, got) {
		return nil
	}

	for _, w := range want {
		if !slices.Contains(got, w) {
			out = append(out, fmt.Sprintf("%s: %s がありません", what, w))
		}
	}

	for _, g := range got {
		if !slices.Contains(want, g) {
			out = append(out, fmt.Sprintf("%s: 一覧に無い %s が在ります", what, g))
		}
	}

	if len(out) == 0 {
		out = append(out, fmt.Sprintf("%s: 同じ名前が重複しています（%s）", what, strings.Join(got, ", ")))
	}

	return out
}

func rootsOf(t tree) []string {
	dirs := map[string]bool{}

	for f := range t {
		if strings.HasPrefix(f, "env/") && strings.HasSuffix(f, ".tf") {
			dirs[path.Dir(f)] = true
		}
	}

	return slices.Collect(maps.Keys(dirs))
}

func namesIn(t tree, dir, suffix string) []string {
	var out []string

	for f := range t {
		if name, ok := strings.CutPrefix(f, dir); ok && strings.HasSuffix(name, suffix) {
			out = append(out, strings.TrimSuffix(name, suffix))
		}
	}

	return out
}

// decode は、file の JSON を v に読み、読めなければ所見を返します。無いファイルも読めないものとして扱います。
func decode(t tree, file string, v any) []string {
	if err := json.Unmarshal([]byte(t[file]), v); err != nil {
		return []string{fmt.Sprintf("%s: 読めません: %v", file, err)}
	}

	return nil
}

func remainingChecks(t tree) []string {
	var decl struct {
		Checks []checkRow `json:"checks"`
	}

	if bad := decode(t, checksFile, &decl); bad != nil {
		return bad
	}

	var names, contexts, out []string

	for _, c := range decl.Checks {
		if c.PlanEnv != "" || strings.HasPrefix(c.Name, "terraform-plan-") {
			names = append(names, c.Name)
			contexts = append(contexts, c.Contexts...)

			if c.PlanEnv != "admin" {
				out = append(out, fmt.Sprintf("plan の検査 %s の plan_env が admin ではありません（%s）", c.Name, c.PlanEnv))
			}
		}
	}

	return slices.Concat(out, sameSet("plan の検査", wantPlanChecks, names), sameSet("plan の必須の context", wantPlanContexts, contexts))
}

// remainingEnvironments は、environment の名前の集合と、立ち上げ中の env の名指しを照らします。名指しは、立ち上げを終えた木には無いので、
// 無ければ照らさない。
func remainingEnvironments(t tree) []string {
	var rows []struct {
		Name       string          `json:"name"`
		BringingUp json.RawMessage `json:"bringing_up_reviewers"`
	}

	if bad := decode(t, environmentsFile, &rows); bad != nil {
		return bad
	}

	named, err := bringup.NamedEnv([]byte(t[environmentsFile]))
	if err != nil {
		return []string{fmt.Sprintf("%s: 読めません: %v", environmentsFile, err)}
	}

	names := make([]string, 0, len(rows))

	var approvers []string

	for _, r := range rows {
		names = append(names, r.Name)

		if r.BringingUp != nil {
			approvers = append(approvers, r.Name)
		}
	}

	out := sameSet("environment", wantEnvironments, names)

	if named == "" {
		return out
	}

	return append(out, sameSet("立ち上げの承認者の付く environment", wantApprovers, approvers)...)
}

// startingMessage は、開始の木が通ったときに出す文を返します。立ち上げ中の env の名指しが無ければ、承認者を照らしていないことを添える。
func startingMessage(t tree) (string, error) {
	named, err := bringup.NamedEnv([]byte(t[environmentsFile]))
	if err != nil {
		return "", xerrors.Wrap(err, environmentsFile)
	}

	const kept = "✅ 開始の木に、残るべきものがすべて残っています"
	if named == "" {
		return kept + "\n🟡 立ち上げ中の env の名指しが無いので、承認者は照らしていません。立ち上げを終えていなければ、開始の木にする前の commit へ戻って、make setup-starting-tree から作り直してください", nil
	}

	return kept, nil
}

func remainingBranches(t tree) []string {
	var decl struct {
		Deploy []struct {
			Branch      string   `json:"branch"`
			Env         string   `json:"env"`
			ReleaseBase bool     `json:"release_base"`
			After       []string `json:"after"`
		} `json:"deploy"`
	}

	if bad := decode(t, branchesFile, &decl); bad != nil {
		return bad
	}

	if len(decl.Deploy) != 1 || decl.Deploy[0].Branch != "admin" || decl.Deploy[0].Env != "admin" || !decl.Deploy[0].ReleaseBase || decl.Deploy[0].After != nil {
		return []string{fmt.Sprintf("%s: デプロイブランチが、昇格の起点の admin の1つではありません: %+v", branchesFile, decl.Deploy)}
	}

	return nil
}

func remainingMock(t tree) []string {
	var decl struct {
		PolicyPlan struct {
			Roots map[string]struct {
				Dir        string   `json:"dir"`
				Namespaces []string `json:"namespaces"`
			} `json:"env_mock_roots"`
		} `json:"policy_plan"`
	}

	if bad := decode(t, policyDeclFile, &decl); bad != nil {
		return bad
	}

	out := sameSet("mock の plan の root", wantMockRoots, slices.Collect(maps.Keys(decl.PolicyPlan.Roots)))

	for name, r := range decl.PolicyPlan.Roots {
		if r.Dir != wantMockDir {
			out = append(out, fmt.Sprintf("mock の plan の root: %s の dir が %s です", name, r.Dir))
		}

		out = append(out, sameSet("mock の plan の "+name+" に掛ける Policy", wantMockPackages, r.Namespaces)...)
	}

	return out
}

func remainingCalls(t tree) []string {
	got := map[string][]string{}

	for f, src := range t {
		if !strings.HasPrefix(f, "env/") || !strings.HasSuffix(f, ".tf") {
			continue
		}

		calls, err := usecaseCalls(src)
		if err != nil {
			return []string{fmt.Sprintf("%s: 読めません: %v", f, err)}
		}

		got[path.Dir(f)] = append(got[path.Dir(f)], calls...)
	}

	var out []string

	for _, root := range wantRoots {
		out = append(out, sameSet(root+" が呼ぶ usecase", wantCalls[root], got[root])...)
	}

	return out
}

func remainingPolicies(t tree) []string {
	var out []string

	got := map[string][]string{}

	for _, m := range policyRow.FindAllStringSubmatch(t[makeFile], -1) {
		if _, twice := got[m[1]]; twice {
			out = append(out, "ci.mk の "+m[1]+" に2度代入しています。効くのは後のほうだけです")
		}

		got[m[1]] = strings.Fields(m[2])
	}

	out = append(out, sameSet("ci.mk の Policy の一覧", slices.Collect(maps.Keys(wantPolicies)), slices.Collect(maps.Keys(got)))...)

	for _, k := range slices.Sorted(maps.Keys(wantPolicies)) {
		out = append(out, sameSet("ci.mk の "+k+" の Policy", wantPolicies[k], got[k])...)
	}

	return out
}

func remainingValues(t tree) []string {
	var decl struct {
		RootDecl struct {
			Pending []string `json:"pending_envs"`
			Callers map[string]struct {
				Except []string `json:"except"`
			} `json:"required_callers"`
		} `json:"root_decl"`
	}

	if bad := decode(t, rootDeclFile, &decl); bad != nil {
		return bad
	}

	out := sameSet("pending_envs", members, decl.RootDecl.Pending)

	for _, u := range slices.Sorted(maps.Keys(decl.RootDecl.Callers)) {
		var want []string
		if u == "account-baseline" {
			want = []string{"admin"}
		}

		out = append(out, sameSet("required_callers の "+u+" の except", want, decl.RootDecl.Callers[u].Except)...)
	}

	if _, ok := decl.RootDecl.Callers["account-baseline"]; !ok {
		out = append(out, "required_callers: account-baseline がありません")
	}

	lookup, err := localValue(t[identityFile], "ops_ledger_key_lookup")
	if err != nil || lookup != "false" {
		out = append(out, fmt.Sprintf("%s: ops_ledger_key_lookup が false ではありません（%s、%v）", identityFile, lookup, err))
	}

	var kinds []string
	for _, m := range denyRow.FindAllStringSubmatch(t[registryFile], -1) {
		kinds = append(kinds, m[1]+"="+m[2])
	}

	return append(out, sameSet("運用の変更の種別が拒否を確かめ始める時点", []string{
		"ops-apply=DeniedAfterStage2", "ops-plan=DeniedAfterStage2", "ops-verify=DeniedAfterStage2",
	}, kinds)...)
}
