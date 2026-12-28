package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

var branchOf = map[string]string{"admin": "admin", "security": "security", "log-archive": "log-archive", "dev": "develop", "stg": "staging", "prd": "production"}

// adminTestFile は、残るテストのファイル。run は開始の木にもそのまま残る。
const adminTestFile = "env/admin/tests/wiring.tftest.hcl"

// completeFiles は、道具の読むものをひととおり持つ、小さな完成の木を返す。
func completeFiles() map[string]string {
	f := map[string]string{
		"env/admin/main.tf": `provider "aws" {
	region = "ap-northeast-1"
}

resource "aws_sns_topic" "keep" {}

data "aws_region" "current" {}

# ID の一覧。
data "aws_ssm_parameter" "account_ids" {
	name = "a"
}

data "aws_ssm_parameter" "security_contact" {
	name = "b"
}

locals {
	audit_evidence_name           = "a"
	config_delivery               = {}
	config_delivery_bucket_name   = "b"
	config_delivery_key_alias_arn = "c"
	log_archive_account_id        = "d"
}

data "aws_kms_key" "config_delivery" {
	key_id = "k"
}

module "account_baseline" {
	source = "../../usecases/account-baseline"
}
`,
		"env/admin/outputs.tf": "output \"keep\" {\n  value = 1\n}\n\noutput \"config_delivery\" {\n  value = 2\n}\n",
		"env/admin/identity/main.tf": `provider "aws" {
	region = "ap-northeast-1"
}

resource "aws_iam_role" "r" {}

locals {
	ops_ledger_key_lookup = true
}
`,
		baselineTest: "run \"baseline\" {}\n",
		adminTestFile: `mock_provider "aws" {}

# 配線は別のテストが見る。
override_data {
	target = data.aws_ssm_parameter.account_ids
	values = {}
}

override_data {
	target = data.aws_ssm_parameter.security_contact
}

override_module {
	target = module.account_baseline
}

run "keep" {
	command = plan
}
`,
		"usecases/account-baseline/main.tf": "resource \"aws_config_configuration_recorder\" \"r\" {}\n",
		pendingenvs.DeclFile: `{
	"root_decl": {
		"required_callers": {
			"account-baseline": {"except": []},
			"finops": {"except": []}
		},
		"management_env": "admin"
	}
}
`,
		registryFile: `package cientry

var kinds = []Kind{
	{Name: Plan, EnvRole: "x"},
	{Name: OpsPlan, AssumeDeniedFrom: DeniedAlways},
	{Name: OpsApply, AssumeDeniedFrom: DeniedAlways},
	{Name: OpsVerify, AssumeDeniedFrom: DeniedAlways},
}
`,
		rulesetDir + "release.json": "{}\n",
		"README.md":                 "変わらない\n",
	}

	var (
		deploy, checks, envs, mocks  []string
		drift, gate, makes, channels strings.Builder
		egressRoots, egressJobs      strings.Builder
		driftNeeds                   []string
	)

	for _, env := range append([]string{"admin"}, pendingenvs.Members()...) {
		extra := ""
		if env == "prd" {
			extra = `, "release_base": true`
		}

		deploy = append(deploy, fmt.Sprintf("    { %q: %q, \"env\": %q%s }", "branch", branchOf[env], env, extra))
		checks = append(checks, fmt.Sprintf(`    { "name": "terraform-plan-%s", "plan_env": %q }`, env, env))
		mocks = append(mocks, fmt.Sprintf(`      "env-%s-identity": { "dir": "env/%s/identity" }`, env, env))

		for _, k := range environmentKinds {
			// dev は merge を承認とするので、承認の environment を持たない。
			if env == "dev" && k == "ops-approve" {
				continue
			}

			envs = append(envs, fmt.Sprintf(`  { "name": "%s-%s" }`, env, k))
		}

		f[rulesetDir+branchOf[env]+".json"] = "{}\n"

		if env != "admin" {
			f["env/"+env+"/main.tf"], f["env/"+env+"/identity/main.tf"] = "# root\n", "# root\n"
			for _, k := range workflowKinds {
				f[workflowDir+k+"-"+env+".yaml"] = "on: {}\n"
			}
		}

		for _, j := range []string{"drift-target-" + env, "drift-infra-code-gate-" + env, "drift-" + env + "-identity", "drift-" + env + "-workload"} {
			fmt.Fprintf(&drift, "  # %s の説明\n  %s:\n    runs-on: x\n\n", j, j)
			driftNeeds = append(driftNeeds, j)
		}

		fmt.Fprintf(&gate, "  call-terraform-plan-%s:\n    needs: [select]\n    uses: ./x\n\n", env)

		upper := strings.ToUpper(strings.ReplaceAll(env, "-", "_"))
		fmt.Fprintf(&makes, "POLICY_NAMESPACES_%s_IDENTITY := plan.a\nPOLICY_NAMESPACES_%s_WORKLOAD := plan.b\n\n", upper, upper)

		for kind, perRoot := range makeKinds {
			names := []string{env}
			if perRoot {
				names = []string{env + "-identity", env + "-workload"}
			}

			for _, n := range names {
				fmt.Fprintf(&makes, ".PHONY: ci-%s-%s ## 説明\nci-%s-%s: X := y\n# 注\nci-%s-%s:\n\t@$(call CI_X,%s)\n\n", kind, n, kind, n, kind, n, env)
			}
		}

		fmt.Fprintf(&makes, ".PHONY: ci-reimport-%s-workload ## 説明\nci-reimport-%s-workload:\n\t@$(call CI_X,%s,workload)\n\n", env, env, env)

		apply := "terraform-apply-" + env + ".yaml:apply"
		if env == "admin" {
			apply = "terraform-apply.yaml:apply-admin-workload"
		}

		fmt.Fprintf(&channels, "\"job:%s\" = \"c\"\n", apply)
		fmt.Fprintf(&egressJobs, "# %s の job。\n[job.%q]\nclasses = [\"aws-notify\", \"aws-baseline\"]\n\n", env, apply)
		fmt.Fprintf(&egressRoots, "[root.\"env/%s/identity\"]\njobs = [%q, \"terraform-drift.yaml:drift-%s-identity\"]\n\n", env, apply, env)
		fmt.Fprintf(&egressRoots, "[root.\"env/%s\"]\njobs = [%q]\n\n", env, apply)
		fmt.Fprintf(&egressJobs, "[job.\"terraform-drift.yaml:drift-%s-identity\"]\nclasses = [\"aws\"]\n\n", env)
	}

	f[branchesFile] = "{\n  \"deploy\": [\n" + strings.Join(deploy, ",\n") + "\n  ],\n  \"revert\": \"revert/\"\n}\n"
	f[checksFile] = "{\n  \"checks\": [\n    { \"name\": \"go-test\" },\n" + strings.Join(checks, ",\n") + "\n  ]\n}\n"
	f[environmentsFile] = "[\n" + strings.Join(envs, ",\n") + ",\n  { \"name\": \"security-notify\" }\n]\n"
	f[policyDeclFile] = "{\n  \"policy_plan\": {\n    \"env_mock_roots\": {\n" + strings.Join(mocks, ",\n") + "\n    }\n  }\n}\n"
	f[driftFile] = "on: {}\njobs:\n" + drift.String() + "  report:\n    needs: [" + strings.Join(driftNeeds, ", ") + "]\n    runs-on: x\n"
	f[planGateFile] = "on: {}\njobs:\n  select:\n    runs-on: x\n\n" + gate.String()
	f[makeFile] = makes.String()
	f[channelsFile] = "[channels]\n" + channels.String()
	f[".github/egress.toml"] = `[class.base]
hosts = ["github.test"]

[class.aws]
hosts = ["sts.test"]

[class.aws-notify]
includes = ["aws"]
hosts = ["sns.test"]

[class.aws-baseline]
includes = ["aws"]
hosts = ["config.test"]

` + egressRoots.String() + `[type.aws_sns_]
hosts = ["sns.test"]

[type.aws_iam_]
hosts = ["iam.test"]

# 開始の木では、どの root も使わない。
[type.aws_config_]
hosts = ["config.test"]

[type.aws_region]
hosts = []

[type.aws_ssm_]
hosts = ["ssm.test"]

[type.aws_kms_]
hosts = ["kms.test"]

` + egressJobs.String()

	return f
}

func repo(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}

	for _, args := range [][]string{
		{"init", "-q"}, {"add", "-A", "-f"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "commit", "-q", "-m", "x"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // 固定の引数
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	return root
}

func opened(t *testing.T, files map[string]string) *tree {
	t.Helper()

	root := repo(t, files)
	got, err := openTree(root, runGit(root))
	require.NoError(t, err)

	return got
}

func changedFiles(t *testing.T, root string) string {
	t.Helper()

	out, err := runGit(root)("status", "--porcelain", "--untracked-files=all")
	require.NoError(t, err)

	return out
}
