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

// fakeTool は、sampleID を元の木の本当の hash に替えて置きます。
const sampleID = "0123456789abcdef0123456789abcdef01234567"

const sampleRecord = `{"complete_tree": "` + sampleID + `"}`

const override = "override_data {\n  target = data.aws_ssm_parameter.account_ids\n}\n\noverride_data {\n  target = data.aws_ssm_parameter.security_contact\n}\n\noverride_module {\n  target = module.account_baseline\n}\n\n"

const sampleDetector = "0123456789abcdef0123456789abcdef"

// sampleVault は、完成の木の log-archive の workload root のうち、監査の配線の値です。
const sampleVault = `locals {
  guardduty_finding_account_ids = []
  audit_evidence_writers = {
    guardduty = {
      account_id = local.account_ids["security"]
      detectors = {
        "us-east-1" = "` + sampleDetector + `"
      }
    }
  }
}

module "audit_evidence" {
  source                  = "../../usecases/audit-evidence"
  audit_reader_account_id = local.account_ids["security"]
}

module "ops_ledger" {
  source = "../../usecases/ops-ledger"
}
`

// sampleAudit は、完成の木の Policy の宣言の、監査の配線の行を plan に足します。
func sampleAudit(plan map[string]any) map[string]any {
	var pairs []any
	for _, name := range slices.Concat(vaultPairs, findingPairs, ledgerPairs) {
		pairs = append(pairs, map[string]any{"target": name + ".this", "policy": name + "_policy.this"})
	}

	plan["ops_ledger"] = map[string]any{"root": "env-log-archive"}
	plan["audit_evidence_reader"] = map[string]any{"optional_roots": []string{}}
	plan["guardduty_wiring"] = map[string]any{"regions": []string{"us-east-1"}, "source_account": "333333333333", "source_arns": []string{"arn:aws:guardduty:us-east-1:333333333333:detector/" + sampleDetector}}
	plan["workload_roots"] = map[string]any{vaultRow: map[string]any{"resource_policies": pairs}}

	return plan
}

func encode(t *testing.T, v any) string {
	t.Helper()

	b, err := json.MarshalIndent(v, "", "  ")
	require.NoError(t, err)

	return string(b) + "\n"
}

// sampler は、sample が env ごとに書き足していく宣言です。
type sampler struct {
	starting                     bool
	out                          tree
	deploy, checks, environments []any
	mocks, drift, gate           map[string]any
	needs                        []string
	makes, channels, egress      strings.Builder
}

func (s *sampler) pick(complete, start string) string {
	if s.starting {
		return start
	}

	return complete
}

// sample は、検査の読むものだけを持つ木を返す。starting なら開始の木、そうでなければ完成の木。
func sample(t *testing.T, starting bool) tree {
	t.Helper()

	s := &sampler{
		starting: starting,
		checks:   []any{map[string]any{"name": "go-test", "paths": []string{"scripts/**"}}},
		environments: []any{
			map[string]any{"name": "copilot"},
			map[string]any{"name": "github-pages"}, // sample:line
		},
		mocks: map[string]any{}, drift: map[string]any{}, gate: map[string]any{"select": map[string]any{"runs-on": "x"}},
	}
	s.files()
	s.egress.WriteString("[class.aws]\nhosts = [\"a\"]\n[region_set.r]\nmatches = \"z\"\n")

	envs := []string{"admin"}
	if !starting {
		envs = append(envs, members...)
	}

	for _, env := range envs {
		s.declare(env)
		s.jobs(env)
		s.lines(env)
	}

	s.egress.WriteString("[type.aws_iam_]\nhosts = [\"iam\"]\n")

	if !starting {
		for _, ty := range goneTypes {
			fmt.Fprintf(&s.egress, "[type.%s]\nhosts = [\"%s\"]\n", ty, ty)
		}
	}

	s.write(t)

	return s.out
}

// files は、env の数に依らないファイルを書く。
func (s *sampler) files() {
	s.out = tree{
		"README.md":                 "x\n",
		"usecases/finops/main.tf":   "x\n",
		rulesetDir + "release.json": "{}\n",
		rulesetDir + "hotfix.json":  "{}\n",
		identityFile: "module \"a\" {\n  source = \"../../../usecases/state-backend\"\n}\n\nmodule \"b\" {\n  source = \"../../../usecases/deployment-identity\"\n}\n\n" +
			"module \"c\" {\n  source = \"../../../usecases/organization-baseline\"\n}\n\nlocals {\n  ops_ledger_key_lookup = " + s.pick("true", "false") + "\n}\n",
		"env/admin/main.tf": "module \"finops\" {\n  source = \"../../usecases/finops\"\n}\n\nmodule \"ops_notification\" {\n  source = \"../../usecases/ops-notification\"\n}\n" +
			s.pick("\ndata \"aws_region\" \"current\" {}\n\ndata \"aws_ssm_parameter\" \"account_ids\" {}\n\ndata \"aws_ssm_parameter\" \"security_contact\" {}\n\ndata \"aws_kms_key\" \"config_delivery\" {}\n\n"+
				"locals {\n  audit_evidence_name = 1\n  config_delivery = 1\n  config_delivery_bucket_name = 1\n  config_delivery_key_alias_arn = 1\n  log_archive_account_id = 1\n}\n\n"+
				"module \"account_baseline\" {\n  source = \"../../usecases/account-baseline\"\n}\n", ""),
		"env/admin/outputs.tf": "output \"keep\" {}\n" + s.pick("\noutput \"config_delivery\" {}\n", ""),
	}

	for f := range goneBlocks {
		if strings.HasSuffix(f, ".tftest.hcl") {
			s.out[f] = s.pick(override, "") + "run \"keep\" {\n  assert {\n    condition = true\n  }\n}\n"
		}
	}

	if s.starting {
		s.out[recordFile] = sampleRecord
	} else {
		s.out[goneTests[0]] = "run \"x\" {}\n"
	}

	var kinds strings.Builder
	for _, k := range []string{"ops-plan", "ops-apply", "ops-verify"} {
		fmt.Fprintf(&kinds, "EnvRole: %q, AssumeDeniedFrom: %s},\n", k, s.pick("DeniedAlways", "DeniedAfterStage2"))
	}

	s.out[registryFile] = kinds.String()
}

// declare は、env の行を JSON の宣言へ足し、env のファイルを書く。
func (s *sampler) declare(env string) {
	row := map[string]any{"branch": branchOf[env], "env": env}
	if s.starting || env == "prd" {
		row["release_base"] = true
	}

	s.deploy = append(s.deploy, row)
	s.checks = append(s.checks, map[string]any{"name": "terraform-plan-" + env, "plan_env": env, "contexts": []string{"plan-" + env + "-identity", "plan-" + env + "-workload"}})
	s.mocks["env-"+env+"-identity"] = map[string]any{"dir": "env/" + env + "/identity", "namespaces": wantMockPackages}
	s.out[rulesetDir+branchOf[env]+".json"] = "{}\n"

	for _, e := range wantEnvironments {
		if k, ok := strings.CutPrefix(e, "admin-"); ok {
			environment := map[string]any{"name": env + "-" + k}
			if s.starting && slices.Contains(wantApprovers, e) {
				environment["bringing_up_reviewers"] = []string{"repository-owner"}
			}

			s.environments = append(s.environments, environment)
		}
	}

	if env == "admin" {
		return
	}

	s.out["env/"+env+"/main.tf"], s.out["env/"+env+"/identity/main.tf"] = "", "locals {\n  ops_ledger_key_lookup = true\n}\n"
	if env == logArchive {
		s.out[vaultMain], s.out[identityRoot(env)+mainFile] = sampleVault, ""
	}

	for _, k := range goneWorkflows {
		s.out[workflowDir+k+"-"+env+".yaml"] = "on: {}\n"
	}
}

// jobs は、env の job を、共有の workflow へ足す。
func (s *sampler) jobs(env string) {
	for _, j := range []string{"drift-target-" + env, "drift-infra-code-gate-" + env, "drift-" + env + "-identity", "drift-" + env + "-workload"} {
		s.drift[j] = map[string]any{"runs-on": "x", "steps": []any{map[string]any{"with": map[string]any{"allowed-domains": "d"}}}}
		s.needs = append(s.needs, j)
	}

	s.gate["call-terraform-plan-"+env] = map[string]any{"needs": []string{"select"}}
}

// lines は、env の行を、行で読む宣言（Makefile・通知の宛先・egress）へ足す。
func (s *sampler) lines(env string) {
	upper := strings.ToUpper(strings.ReplaceAll(env, "-", "_"))
	for _, r := range []string{"IDENTITY", "WORKLOAD"} {
		fmt.Fprintf(&s.makes, "POLICY_NAMESPACES_%s_%s := %s\n", upper, r, strings.Join(wantPolicies["ADMIN_"+r], " "))
	}

	fmt.Fprintf(&s.makes, "\n.PHONY: ci-plan-%s-identity ## 説明\nci-plan-%s-identity:\n\t@x\n\n.PHONY: ci-opsplan-%s ## 説明\nci-opsplan-%s:\n\t@x\n\n", env, env, env, env)

	ref := "terraform-apply-" + env + ".yaml:apply"
	if env == "admin" {
		ref = "terraform-apply.yaml:apply"
	}

	fmt.Fprintf(&s.channels, "\"job:%s\" = \"c\"\n", ref)

	for _, root := range []string{"env/" + env, "env/" + env + "/identity"} {
		fmt.Fprintf(&s.egress, "[root.%q]\njobs = [%q, \"terraform-drift.yaml:drift-%s-identity\"]\n", root, ref, env)
	}

	fmt.Fprintf(&s.egress, "[job.%q]\nclasses = [\"aws\"%s]\n", ref, s.pick(`, "aws-baseline"`, ""))
}

// write は、足し終えた宣言をファイルにする。
func (s *sampler) write(t *testing.T) {
	t.Helper()

	s.drift["report"] = map[string]any{"needs": s.needs, "runs-on": "x"}

	except := []string{}
	if s.starting {
		except = []string{"admin"}
	}

	rootDecl := map[string]any{"management_env": "admin", "required_callers": map[string]any{
		"account-baseline": map[string]any{"except": except}, "finops": map[string]any{"except": []string{}},
	}}
	if s.starting {
		rootDecl["pending_envs"] = members
	}

	s.out[branchesFile] = encode(t, map[string]any{"deploy": s.deploy, "revert": "revert/"})
	s.out[checksFile] = encode(t, map[string]any{"checks": s.checks})
	s.out[environmentsFile] = encode(t, s.environments)
	s.out[policyDeclFile] = encode(t, map[string]any{"policy_plan": sampleAudit(map[string]any{"env_mock_roots": s.mocks, "other": 1})})
	s.out[rootDeclFile] = encode(t, map[string]any{"root_decl": rootDecl})
	s.out[driftFile] = encode(t, map[string]any{"on": map[string]any{}, "jobs": s.drift})
	s.out[planGateFile] = encode(t, map[string]any{"on": map[string]any{}, "jobs": s.gate})
	s.out[makeFile], s.out[channelsFile], s.out[egressFile] = s.makes.String(), s.channels.String(), s.egress.String()
}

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
