package main

import (
	"maps"
	"slices"
	"strings"
)

// ここは、開始の木に残るべきものと、完成の木から変わってよいものの一覧です。人が書き、道具（starting-tree）とは共有しません。
// 道具の側の一覧を直したら落ちるので、落ちたときに、消えてよいものかを人が決めてから、こちらも直します。

// members は、開始の木にまだ無い env です。
var members = []string{"security", logArchive, "dev", "stg", "prd"}

const (
	identityDir = "env/admin/identity"

	// 名前の部品。
	logArchive       = "log-archive"
	identitySuffix   = "-identity"
	workloadSuffix   = "-workload"
	driftPrefix      = "drift-"
	applyNotifyLabel = "通知の宛先 terraform-apply-"
)

// identityRoot は、メンバーの env の identity root のディレクトリです。
func identityRoot(env string) string { return "env/" + env + "/identity" }

// 開始の木に在るものの集合。
var (
	wantRoots        = []string{"env/admin", identityDir}
	wantPlanChecks   = []string{"terraform-plan-admin"}
	wantPlanContexts = []string{"plan-admin-identity", "plan-admin-workload"}
	wantRulesets     = []string{"admin", "hotfix", "release"}
	wantEnvironments = []string{
		"admin-apply", "admin-apply-identity", "admin-ops-apply", "admin-ops-approve", "admin-ops-plan", "admin-ops-verify",
		"admin-plan", "admin-unlock", "admin-unlock-identity", "copilot",
		"github-pages", // sample:line
	}
	// wantApprovers は、立ち上げの間の承認者が付く environment。
	wantApprovers = []string{
		"admin-apply", "admin-apply-identity", "admin-ops-apply", "admin-ops-plan", "admin-ops-verify", "admin-unlock", "admin-unlock-identity",
	}
	wantMockRoots    = []string{"env-admin-identity"}
	wantMockDir      = identityDir
	wantMockPackages = []string{
		"plan.env_deployment_identity_plan_reads", "plan.env_deployment_identity_wildcard_allows", "plan.env_guardduty_wiring",
		"plan.env_bootstrap_imports", "plan.env_ops_ledger", "plan.env_service_provisioning", "plan.env_state_backend_bucket",
	}
	wantCalls = map[string][]string{
		"env/admin": {"finops", "ops-notification"},
		identityDir: {"deployment-identity", "organization-baseline", "state-backend"},
	}
	wantPolicies = map[string][]string{
		"ADMIN_IDENTITY": {
			"plan.deployment_identity_organization", "plan.kms_key_policy", "plan.organization_baseline_parent",
			"plan.organization_baseline_transition", "plan.resource_policy_exclusive", "plan.s3_bucket_namespace",
			"plan.service_backend", "plan.state_backend_bucket", "plan.state_backend_write_deny",
			"plan.stateful_protection",
		},
		"ADMIN_WORKLOAD": {
			"plan.finops", "plan.s3_bucket_namespace", "plan.sns_sender_names", "plan.stateful_protection",
			"plan.workload_role_boundary",
		},
	}
)

// 完成の木から消えるもの。
var (
	goneRulesets  = []string{"develop", logArchive, "production", "security", "staging"}
	goneChecks    = []string{"terraform-plan-dev", "terraform-plan-log-archive", "terraform-plan-prd", "terraform-plan-security", "terraform-plan-stg"}
	goneWorkflows = []string{
		"deploy-gate", "ops-migrate", "terraform-apply", "terraform-lock-hold", "terraform-plan", "terraform-reimport", "terraform-unlock",
	}
	goneTests = []string{"env/admin/tests/account_baseline_wiring.tftest.hcl"}
	// goneTypes は、account-baseline とメンバーの env だけが使う resource の型の、egress の宣言の表です。
	goneTypes = []string{
		"aws_accessanalyzer_", "aws_account_", "aws_cloudtrail", "aws_cloudwatch_", "aws_cloudwatch_event_",
		"aws_cloudwatch_metric_alarm", "aws_config_", "aws_ebs_", "aws_ecr_",
		"aws_ecr_registry_scanning_configuration", "aws_emr_", "aws_regions", "aws_sqs_", "aws_ssm_service_setting",
		"aws_vpc_", "aws_vpcs",
	}
	// goneBlocks は、env/admin のファイルごとの、消えてよいブロックです。
	goneBlocks = map[string][]string{
		"env/admin/main.tf": {
			"data.aws_kms_key.config_delivery", "data.aws_region.current", "data.aws_ssm_parameter.account_ids",
			"data.aws_ssm_parameter.security_contact", "module.account_baseline",
			"locals(audit_evidence_name,config_delivery,config_delivery_bucket_name,config_delivery_key_alias_arn,log_archive_account_id)",
		},
		"env/admin/outputs.tf":                      {"output.config_delivery"},
		"env/admin/tests/boundary_match.tftest.hcl": goneOverrides,
		"env/admin/tests/finops_wiring.tftest.hcl":  goneOverrides,
		"env/admin/tests/wiring.tftest.hcl":         goneOverrides,
		"env/admin/tests/wiring_account.tftest.hcl": goneOverrides,
	}
	goneOverrides = []string{
		"override_data(data.aws_ssm_parameter.account_ids)", "override_data(data.aws_ssm_parameter.security_contact)",
		"override_module(module.account_baseline)",
	}
)

const (
	branchesFile     = ".github/settings/branches.json"
	checksFile       = ".github/settings/checks.json"
	environmentsFile = ".github/settings/environments.json"
	rulesetDir       = ".github/settings/rulesets/"
	workflowDir      = ".github/workflows/"
	driftFile        = workflowDir + "terraform-drift.yaml"
	planGateFile     = workflowDir + "plan-gate.yaml"
	egressFile       = ".github/egress.toml"
	channelsFile     = ".github/notify-channels.toml"
	makeFile         = ".makefiles/terraform/operation/ci.mk"
	rootDeclFile     = "conftest/hcl/root/decl.json"
	policyDeclFile   = "conftest/plan/decl.json"
	releaseFile      = ".github/settings/release-checks.json"
	registryFile     = "scripts/lib/cientry/cientry.go"
	identityFile     = identityDir + "/main.tf"
	recordFile       = ".github/starting-tree.json"
)

// addedFiles は、道具が足すファイルです。中身は compareRecord が見ます。
var addedFiles = []string{recordFile}

// changed は、道具が中身を変えるファイルです。どれも、変わり方を compare が見ます。
func changed() []string {
	return slices.AppendSeq([]string{
		branchesFile, checksFile, environmentsFile, driftFile, planGateFile, egressFile, channelsFile, makeFile, rootDeclFile,
		policyDeclFile, registryFile, identityFile,
	}, maps.Keys(goneBlocks))
}

// regenerated は、作り直しの段が中身を変えるファイルです。中身は、それぞれの生成の検査（*-check）が見ます。
var regenerated = []string{
	".claude/settings.json",
	".codex/rules/make-targets.rules",
	".github/workflows/deploy-gate-admin.yaml",
	".github/workflows/deploy-gate.yaml",
	".github/workflows/graphify.yaml",
	".github/workflows/terraform-apply.yaml",
	".github/workflows/terraform-lock-hold.yaml",
	".github/workflows/terraform-plan.yaml",
	".github/workflows/terraform-reimport.yaml",
	".github/workflows/trivy-fs.yaml",
	".github/workflows/trivy-release-gate.yaml",
	".makefiles/README.ja.md", // doc-pair:line
	".makefiles/README.md",
}

func goneFiles(before tree) []string {
	var out []string

	for f := range before {
		for _, env := range members {
			if len(f) > len("env/"+env+"/") && f[:len("env/"+env+"/")] == "env/"+env+"/" {
				out = append(out, f)
			}
		}
	}

	for _, env := range members {
		for _, k := range goneWorkflows {
			out = append(out, workflowDir+k+"-"+env+".yaml")
		}
	}

	for _, r := range goneRulesets {
		out = append(out, rulesetDir+r+".json")
	}

	out = append(out, goneTests...)
	slices.Sort(out)

	return out
}

// goneJobs は、残る workflow から消える job です。
func goneJobs() map[string][]string {
	out := map[string][]string{}
	for _, env := range members {
		out[driftFile] = append(out[driftFile], "drift-target-"+env, "drift-infra-code-gate-"+env, driftPrefix+env+identitySuffix, driftPrefix+env+workloadSuffix)
		out[planGateFile] = append(out[planGateFile], "call-terraform-plan-"+env)
	}

	return out
}

// deployBranchOf は、メンバーの env のデプロイブランチの名前です。
var deployBranchOf = map[string]string{"security": "security", logArchive: logArchive, "dev": "develop", "stg": "staging", "prd": "production"}

// foundationItems は、段2 が env のために足すもののすべてです。名前は presentItems が付けるもの。
func foundationItems(env string) []string {
	branch, gate := deployBranchOf[env], workflowDir+"deploy-gate-"+env+".yaml"
	out := []string{
		"デプロイブランチ " + branch + "（" + env + "）", rulesetDir + branch + ".json",
		gate, gate + " の job deploy-source-check-" + env, gate + " の job plan-" + env + identitySuffix, gate + " の job plan-" + env + workloadSuffix,
	}

	kinds := []string{"plan", "apply", "apply-identity", "unlock", "unlock-identity", "ops-plan", "ops-apply", "ops-verify"}
	// dev は、merge を運用の変更の承認とする。
	if env != "dev" {
		kinds = append(kinds, "ops-approve")
	}

	for _, k := range kinds {
		out = append(out, "environment "+env+"-"+k)
	}

	if env == "prd" {
		out = append(out, "昇格の起点 prd")
	}

	return out
}

// rootItems は、段3 が env のために足すもののすべてです。job ごとの egress の表と、宣言から作り直す行は、それぞれの検査が見ます。
func rootItems(env string) []string {
	gate := workflowDir + "deploy-gate-" + env + ".yaml"
	out := []string{
		gate + " の job detect-infra-code", gate + " の job run-plan-" + env + identitySuffix, gate + " の job run-plan-" + env + workloadSuffix,
		"mock の plan " + identityRoot(env),
		"make ci-reimport-" + env + workloadSuffix, planGateFile + " の job call-terraform-plan-" + env,
	}

	// ほかの env の workload root は、mock の plan を持たない。
	if env == logArchive || env == "security" {
		out = append(out, "mock の plan env/"+env)
	}

	for _, k := range goneWorkflows[1:] {
		out = append(out, workflowDir+k+"-"+env+".yaml")
	}

	for _, k := range []string{"opsplan", "opsapply", "opsverify"} {
		out = append(out, "make ci-"+k+"-"+env)
	}

	for _, root := range []string{"identity", "workload"} {
		dir := "env/" + env
		if root == "identity" {
			dir = identityRoot(env)
		}

		out = append(out,
			"root "+dir, "egress の root "+dir, "plan の検査 "+env+" の plan-"+env+"-"+root,
			"Policy の一覧 "+strings.ToUpper(strings.ReplaceAll(env, "-", "_")+"_"+root),
			applyNotifyLabel+env+".yaml:notify-success-"+env+"-"+root,
		)

		for _, k := range []string{"plan", "apply", "unlock", "hold", "drift"} {
			out = append(out, "make ci-"+k+"-"+env+"-"+root)
		}
	}

	for _, j := range []string{"drift-target-" + env, "drift-infra-code-gate-" + env, driftPrefix + env + identitySuffix, driftPrefix + env + workloadSuffix} {
		out = append(out, driftFile+" の job "+j, driftFile+" の job report の needs "+j)
	}

	return append(out, applyNotifyLabel+env+".yaml:notify-failure", applyNotifyLabel+env+".yaml:notify-revert")
}
