package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var branchOf = map[string]string{"admin": "admin", "security": "security", "log-archive": "log-archive", "dev": "develop", "stg": "staging", "prd": "production"}

const override = "override_data {\n  target = data.aws_ssm_parameter.account_ids\n}\n\noverride_data {\n  target = data.aws_ssm_parameter.security_contact\n}\n\noverride_module {\n  target = module.account_baseline\n}\n\n"

func encode(t *testing.T, v any) string {
	t.Helper()

	b, err := json.MarshalIndent(v, "", "  ")
	require.NoError(t, err)

	return string(b) + "\n"
}

// sample は、検査の読むものだけを持つ木を返す。starting なら開始の木、そうでなければ完成の木。
func sample(t *testing.T, starting bool) tree {
	t.Helper()

	envs := []string{"admin"}
	if !starting {
		envs = append(envs, members...)
	}

	pick := func(complete, start string) string {
		if starting {
			return start
		}

		return complete
	}

	out := tree{
		"README.md":                 "x\n",
		"usecases/finops/main.tf":   "x\n",
		rulesetDir + "release.json": "{}\n",
		rulesetDir + "hotfix.json":  "{}\n",
		identityFile: "module \"a\" {\n  source = \"../../../usecases/state-backend\"\n}\n\nmodule \"b\" {\n  source = \"../../../usecases/deployment-identity\"\n}\n\n" +
			"module \"c\" {\n  source = \"../../../usecases/organization-baseline\"\n}\n\nlocals {\n  ops_ledger_key_lookup = " + pick("true", "false") + "\n}\n",
		"env/admin/main.tf": "module \"finops\" {\n  source = \"../../usecases/finops\"\n}\n\nmodule \"ops_notification\" {\n  source = \"../../usecases/ops-notification\"\n}\n" +
			pick("\ndata \"aws_region\" \"current\" {}\n\ndata \"aws_ssm_parameter\" \"account_ids\" {}\n\ndata \"aws_ssm_parameter\" \"security_contact\" {}\n\ndata \"aws_kms_key\" \"config_delivery\" {}\n\n"+
				"locals {\n  audit_evidence_name = 1\n  config_delivery = 1\n  config_delivery_bucket_name = 1\n  config_delivery_key_alias_arn = 1\n  log_archive_account_id = 1\n}\n\n"+
				"module \"account_baseline\" {\n  source = \"../../usecases/account-baseline\"\n}\n", ""),
		"env/admin/outputs.tf": "output \"keep\" {}\n" + pick("\noutput \"config_delivery\" {}\n", ""),
	}

	for f := range goneBlocks {
		if strings.HasSuffix(f, ".tftest.hcl") {
			out[f] = pick(override, "") + "run \"keep\" {\n  assert {\n    condition = true\n  }\n}\n"
		}
	}

	if !starting {
		out[goneTests[0]] = "run \"x\" {}\n"
	}

	var (
		deploy, checks, environments []any
		makes, channels, egress      strings.Builder
		needs                        []string
	)

	mocks, drift, gate := map[string]any{}, map[string]any{}, map[string]any{"select": map[string]any{"runs-on": "x"}}
	checks = append(checks, map[string]any{"name": "go-test", "paths": []string{"scripts/**"}})
	environments = append(environments, map[string]any{"name": "copilot"}, map[string]any{"name": "github-pages"})

	egress.WriteString("[class.aws]\nhosts = [\"a\"]\n[region_set.r]\nmatches = \"z\"\n")

	for _, env := range envs {
		row := map[string]any{"branch": branchOf[env], "env": env}
		if starting || env == "prd" {
			row["release_base"] = true
		}

		deploy = append(deploy, row)
		checks = append(checks, map[string]any{"name": "terraform-plan-" + env, "plan_env": env, "contexts": []string{"plan-" + env + "-identity", "plan-" + env + "-workload"}})
		mocks["env-"+env+"-identity"] = map[string]any{"dir": "env/" + env + "/identity", "namespaces": wantMockPackages}
		out[rulesetDir+branchOf[env]+".json"] = "{}\n"

		for _, e := range wantEnvironments {
			if k, ok := strings.CutPrefix(e, "admin-"); ok {
				environments = append(environments, map[string]any{"name": env + "-" + k})
			}
		}

		if env != "admin" {
			out["env/"+env+"/main.tf"], out["env/"+env+"/identity/main.tf"] = "", ""
			for _, k := range goneWorkflows {
				out[workflowDir+k+"-"+env+".yaml"] = "on: {}\n"
			}
		}

		for _, j := range []string{"drift-target-" + env, "drift-infra-code-gate-" + env, "drift-" + env + "-identity", "drift-" + env + "-workload"} {
			drift[j] = map[string]any{"runs-on": "x", "steps": []any{map[string]any{"with": map[string]any{"allowed-domains": "d"}}}}
			needs = append(needs, j)
		}

		gate["call-terraform-plan-"+env] = map[string]any{"needs": []string{"select"}}

		upper := strings.ToUpper(strings.ReplaceAll(env, "-", "_"))
		for _, r := range []string{"IDENTITY", "WORKLOAD"} {
			policies := wantPolicies["ADMIN_"+r]
			fmt.Fprintf(&makes, "POLICY_NAMESPACES_%s_%s := %s\n", upper, r, strings.Join(policies, " "))
		}

		fmt.Fprintf(&makes, "\n.PHONY: ci-plan-%s-identity ## 説明\nci-plan-%s-identity:\n\t@x\n\n.PHONY: ci-opsplan-%s ## 説明\nci-opsplan-%s:\n\t@x\n\n", env, env, env, env)

		ref := "terraform-apply-" + env + ".yaml:apply"
		if env == "admin" {
			ref = "terraform-apply.yaml:apply"
		}

		fmt.Fprintf(&channels, "\"job:%s\" = \"c\"\n", ref)

		for _, root := range []string{"env/" + env, "env/" + env + "/identity"} {
			fmt.Fprintf(&egress, "[root.%q]\njobs = [%q, \"terraform-drift.yaml:drift-%s-identity\"]\n", root, ref, env)
		}

		fmt.Fprintf(&egress, "[job.%q]\nclasses = [\"aws\"%s]\n", ref, pick(`, "aws-baseline"`, ""))
	}

	egress.WriteString("[type.aws_iam_]\nhosts = [\"iam\"]\n")

	if !starting {
		for _, ty := range goneTypes {
			fmt.Fprintf(&egress, "[type.%s]\nhosts = [\"%s\"]\n", ty, ty)
		}
	}

	drift["report"] = map[string]any{"needs": needs, "runs-on": "x"}

	rootDecl := map[string]any{"management_env": "admin", "required_callers": map[string]any{
		"account-baseline": map[string]any{"except": []string{}}, "finops": map[string]any{"except": []string{}},
	}}
	if starting {
		rootDecl["pending_envs"] = members
		rootDecl["required_callers"] = map[string]any{"account-baseline": map[string]any{"except": []string{"admin"}}, "finops": map[string]any{"except": []string{}}}
	}

	out[branchesFile] = encode(t, map[string]any{"deploy": deploy, "revert": "revert/"})
	out[checksFile] = encode(t, map[string]any{"checks": checks})
	out[environmentsFile] = encode(t, environments)
	out[policyDeclFile] = encode(t, map[string]any{"policy_plan": map[string]any{"env_mock_roots": mocks, "other": 1}})
	out[rootDeclFile] = encode(t, map[string]any{"root_decl": rootDecl})
	out[driftFile] = encode(t, map[string]any{"on": map[string]any{}, "jobs": drift})
	out[planGateFile] = encode(t, map[string]any{"on": map[string]any{}, "jobs": gate})
	out[makeFile], out[channelsFile], out[egressFile] = makes.String(), channels.String(), egress.String()

	var kinds strings.Builder
	for _, k := range []string{"ops-plan", "ops-apply", "ops-verify"} {
		fmt.Fprintf(&kinds, "EnvRole: %q, AssumeDeniedFrom: %s},\n", k, pick("DeniedAlways", "DeniedAfterStage2"))
	}

	out[registryFile] = kinds.String()

	return out
}

// swap は、file の中の from を to に替えた木を返す。from が無ければテストの誤り。
func swap(t *testing.T, in tree, file, from, to string) tree {
	t.Helper()
	require.Contains(t, in[file], from)

	out := maps.Clone(in)
	out[file] = strings.Replace(in[file], from, to, 1)

	return out
}

func without(in tree, file string) tree {
	out := maps.Clone(in)
	delete(out, file)

	return out
}

func joined(findings []string) string {
	return strings.Join(slices.Sorted(slices.Values(findings)), "\n")
}
