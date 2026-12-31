package main

import "regexp"

const (
	expectedPlan  = "docs/setup/scripts/check-plan.expected"
	adminProvider = identityDir + "/providers.tf"
	importsTest   = identityDir + "/tests/imports.tftest.hcl"
	inputTest     = identityDir + "/tests/policy-input.tftest.hcl"
	bootstrapTest = identityDir + "/tests/bootstrap-providers.tftest.hcl"
)

// deployBranch は、env のデプロイブランチの名前です。
var deployBranch = map[string]string{logArchive: "log-archive", "security": "security", "dev": "develop", "stg": "staging", "prd": "production"}

// allowedChanges は、変更 s で変わるはずのファイルと、変わってよいファイルの形です。どちらも git の差分の種類とパスを空白でつないだもの。
// 開始の木と段3 は、完成の木に照らす compare と placed が中身まで見るので、ここでは絞りません。
func allowedChanges(s chainStep) ([]string, []*regexp.Regexp) {
	switch s.op {
	case opOwners:
		return []string{"M " + ownersFile}, nil
	case opStart, stageOp(3):
		return nil, []*regexp.Regexp{regexp.MustCompile(`^[ADM] `)}
	case opNotes:
		return nil, []*regexp.Regexp{regexp.MustCompile(`^D ` + regexp.QuoteMeta(notesDir) + `/v[0-9.]+\.md$`)}
	case opApprovers:
		return []string{"M " + environmentsFile}, nil
	case opValues, opExecutor:
		return prefixed("M ", identityFile, policyDeclFile), nil
	case opSlack:
		return []string{"M " + adminMainFile}, nil
	case opCenter:
		return []string{"M " + identityFile}, nil
	case opCreating:
		return []string{"M " + policyDeclFile}, nil
	case opMark:
		return []string{"M " + branchesFile}, nil
	case stageOp(1):
		return prefixed("M ", expectedPlan, identityFile, importsTest), nil
	case stageOp(2):
		return foundationChanges(s.env), nil
	case stageOp(4):
		return append(prefixed("D ", openedPlanFile, bootstrapTest),
			prefixed("M ", rootDeclFile, policyDeclFile, expectedPlan, identityFile, adminProvider, importsTest, identityRoot(s.env)+"/imports.tf")...), nil
	case stageOp(5):
		return closingChanges(s.env), nil
	default:
		return auditChanges(s.op), nil
	}
}

func foundationChanges(env string) []string {
	out := append(prefixed("A ", rulesetDir+deployBranch[env]+".json", workflowDir+"deploy-gate-"+env+".yaml", openedPlanFile, bootstrapTest),
		prefixed("M ", ".claude/settings.json", egressFile, branchesFile, environmentsFile, workflowDir+"deploy-gate.yaml", workflowDir+"trivy-fs.yaml",
			workflowDir+"trivy-release-gate.yaml", policyDeclFile, identityFile, adminProvider, importsTest, inputTest)...)

	// 昇格の起点が本番のブランチへ移る。
	if env == "prd" {
		out = append(out, "M "+workflowDir+"graphify.yaml")
	}

	return out
}

func prefixed(prefix string, files ...string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, prefix+f)
	}

	return out
}

func closingChanges(env string) []string {
	out := prefixed("M ", policyDeclFile, identityFile, adminProvider, importsTest, inputTest)

	// 払い出しを始めるのは、サービスの env だけ。
	if env != logArchive && env != "security" {
		root := identityRoot(env)
		out = append(out, prefixed("M ", root+mainFile, root+"/tests/imports.tftest.hcl", root+"/tests/policy-input.tftest.hcl")...)
	}

	return out
}

// auditChanges は、監査の段 op のものです。知らない操作では空で、どの変更も一覧の外になります。
func auditChanges(op string) []string {
	const (
		adminTests = "env/admin/tests/"
		vaultTests = "env/log-archive/tests/"
	)

	switch op {
	case opConfig:
		return append(prefixed("M ", egressFile, workflowDir+"deploy-gate-admin.yaml", workflowDir+"terraform-apply.yaml", driftFile,
			workflowDir+"terraform-lock-hold.yaml", workflowDir+"terraform-plan.yaml", workflowDir+"terraform-reimport.yaml", rootDeclFile, policyDeclFile,
			adminMainFile, "env/admin/outputs.tf", adminTests+"boundary_match.tftest.hcl", adminTests+"finops_wiring.tftest.hcl", adminTests+"wiring.tftest.hcl",
			adminTests+"wiring_account.tftest.hcl", vaultMain, identityRoot(logArchive)+"/tests/imports.tftest.hcl", vaultTests+"policy-input.tftest.hcl",
			vaultTests+"wiring.tftest.hcl"),
			"A "+adminTests+"account_baseline_wiring.tftest.hcl")
	case opReader:
		return prefixed("M ", policyDeclFile, vaultMain)
	case opLedger:
		return append(prefixed("M ", releaseFile, policyDeclFile, vaultMain, "env/log-archive/outputs.tf", vaultTests+"account_baseline_wiring.tftest.hcl",
			vaultTests+"boundary_match.tftest.hcl", vaultTests+"finops_wiring.tftest.hcl", vaultTests+"policy-input.tftest.hcl", vaultTests+"wiring.tftest.hcl",
			vaultTests+"wiring_account.tftest.hcl"), "A "+vaultTests+"ops_ledger_wiring.tftest.hcl")
	case opLedgerKey:
		out := append(prefixed("M ", registryFile, identityFile), "D "+recordFile)
		for _, env := range []string{"security", "dev", "stg", "prd"} {
			out = append(out, "M "+identityRoot(env)+mainFile)
		}

		return out
	default:
		return nil
	}
}
