package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	callBaseline = "\nmodule \"account_baseline\" {\n  source = \"../../usecases/account-baseline\"\n}\n"
	writerText   = "    guardduty = {\n      account_id = local.account_ids[\"security\"]\n      detectors = {\n        \"us-east-1\" = \"" + sampleDetector + "\"\n      }\n    }\n"
	readerText   = "  audit_reader_account_id = local.account_ids[\"security\"]\n"
	ledgerText   = "module \"ops_ledger\" {\n  source = \"../../usecases/ops-ledger\"\n}\n"
)

// auditStages は、段の並びの順に、done の env が終えていて、doing が段の途中の、env の段の行です。
func auditStages(doing string, done ...string) []string {
	var out []string

	for _, env := range members {
		name := untouched

		switch {
		case slices.Contains(done, env):
			name = doneStage
		case env == doing:
			name = "段の途中"
		}

		out = append(out, env+": "+name)
	}

	return out
}

// auditTreeAt は、監査の段 step と台帳の形 ledger の木のうち、監査の配線の検査が読むものだけです。pending は、まだ終えていない env。
func auditTreeAt(t *testing.T, step auditStep, ledger string, pending ...string) tree {
	t.Helper()

	want := step.auditForm(ledger)
	except := want.except

	if except == nil {
		except = []string{}
	}

	plan := sampleAudit(map[string]any{})
	kinds, lookup := "DeniedAfterStage2", "false"

	if ledger == ledgerKeyed {
		kinds, lookup = "DeniedAlways", "true"
	}

	var pairs []any
	for _, name := range want.pairs {
		pairs = append(pairs, map[string]any{"target": name + ".this", "policy": name + "_policy.this"})
	}

	plan["workload_roots"] = map[string]any{vaultRow: map[string]any{"resource_policies": pairs}}
	plan["audit_evidence_reader"] = map[string]any{"optional_roots": append([]string{}, want.optional...)}

	if ledger == ledgerUnplaced {
		plan["ops_ledger"] = map[string]any{"unplaced": true}
	}

	root := map[string]any{"required_callers": map[string]any{baselineName: map[string]any{"except": except}}}
	if pending != nil {
		root["pending_envs"] = pending
	}

	main := sampleVault
	if !want.finding {
		main = strings.Replace(strings.Replace(main, "  guardduty_finding_account_ids = []\n", "", 1), writerText, "", 1)
	}

	if !want.reader {
		main = strings.Replace(main, "  audit_reader_account_id = local.account_ids[\"security\"]\n", "", 1)
	}

	if ledger == ledgerUnplaced {
		main = strings.Replace(main, ledgerText, "", 1)
	}

	admin := "locals {}\n"
	if want.config {
		admin += callBaseline
	}

	var registry strings.Builder
	for _, k := range []string{"ops-plan", "ops-apply", "ops-verify"} {
		registry.WriteString("EnvRole: \"" + k + "\", AssumeDeniedFrom: " + kinds + "},\n")
	}

	out := tree{
		vaultMain: main, adminMainFile: admin, registryFile: registry.String(),
		identityFile:   "locals {\n  ops_ledger_key_lookup = " + lookup + "\n}\n",
		policyDeclFile: encode(t, map[string]any{"policy_plan": plan}), rootDeclFile: encode(t, map[string]any{"root_decl": root}),
	}

	checks := map[string]any{"a": map[string]any{}}
	if ledger != ledgerUnplaced {
		checks[ledgerUsecase] = map[string]any{}
	}

	out[releaseFile] = encode(t, map[string]any{"usecases": checks})

	if want.finding {
		out["env/log-archive/identity"+identityTest] = findingText
	}

	if step != auditComplete {
		out[recordFile] = sampleRecord
	}

	if step >= auditTrail {
		out["env/security/main.tf"] = "locals {}\n"
	}

	return out
}

func Test_auditStep_String(t *testing.T) {
	t.Parallel()

	for s := auditNone; s <= auditComplete; s++ {
		assert.NotEmpty(t, s.String())
	}
}

func Test_auditStep_auditForm(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		step   auditStep
		ledger string
		pairs  int
		want   auditFacts
	}{
		{auditVault, ledgerUnplaced, 5, auditFacts{except: []string{"admin"}, optional: []string{vaultRow}}},
		{auditConfig, ledgerUnplaced, 6, auditFacts{optional: []string{vaultRow}, config: true, finding: true}},
		{auditTrail, ledgerUnplaced, 6, auditFacts{optional: []string{vaultRow}, config: true, finding: true}},
		{auditReader, ledgerUnplaced, 6, auditFacts{config: true, finding: true, reader: true}},
		{auditClosed, ledgerPlaced, 11, auditFacts{config: true, finding: true, reader: true}},
		{auditComplete, ledgerKeyed, 11, auditFacts{config: true, finding: true, reader: true}},
	} {
		got := c.step.auditForm(c.ledger)
		assert.Len(t, got.pairs, c.pairs, c.step)

		got.pairs = nil
		assert.Equal(t, c.want, got, c.step)
	}
}

func Test_auditFindings(t *testing.T) {
	t.Parallel()

	services := []string{"dev", "stg", "prd"}
	stages := map[auditStep][]string{
		auditVault: auditStages("", logArchive), auditConfig: auditStages("", logArchive), auditTrail: auditStages("security", logArchive),
		auditReader: auditStages("dev", logArchive, "security"), auditClosed: auditStages("", members...),
	}
	pending := map[auditStep][]string{
		auditVault: append([]string{"security"}, services...), auditConfig: append([]string{"security"}, services...),
		auditTrail: append([]string{"security"}, services...), auditReader: services,
	}

	for step := auditVault; step <= auditComplete; step++ {
		ledger := ledgerUnplaced
		if step == auditComplete {
			ledger = ledgerKeyed
		}

		t.Run(step.String()+"の形は通り、段を返す", func(t *testing.T) {
			t.Parallel()

			got, bad := auditFindings(auditTreeAt(t, step, ledger, pending[step]...), stages[step])
			assert.Empty(t, bad)
			assert.Equal(t, step, got.step)
			assert.Equal(t, ledger, got.ledger)
		})
	}

	t.Run("このリポジトリの木は通る", func(t *testing.T) {
		t.Parallel()

		files := realTree(t)
		stages, _ := memberFindings(files)

		_, bad := auditFindings(files, stages)
		assert.Empty(t, bad)
	})

	t.Run("受けが在るのに、identity root の assert が戻っていなければ落ちる", func(t *testing.T) {
		t.Parallel()

		files := auditTreeAt(t, auditConfig, ledgerUnplaced, pending[auditConfig]...)
		files["env/log-archive/identity"+identityTest] = ""

		_, bad := auditFindings(files, stages[auditConfig])
		require.Len(t, bad, 1)
		assert.Contains(t, bad[0], identityTest)
	})

	t.Run("log-archive を置く前に管理アカウントが account-baseline を呼べば落ちる", func(t *testing.T) {
		t.Parallel()

		files := swap(t, sample(t, true), adminMainFile, "module \"finops\"", strings.TrimPrefix(callBaseline, "\n")+"\nmodule \"finops\"")
		_, bad := auditFindings(files, auditStages(""))
		require.Len(t, bad, 1)
		assert.Contains(t, bad[0], adminMainFile)
	})

	t.Run("始めた security の前に受けが無ければ、足りないものを名指す", func(t *testing.T) {
		t.Parallel()

		files := auditTreeAt(t, auditVault, ledgerUnplaced, pending[auditVault]...)
		got, bad := auditFindings(files, stages[auditTrail])
		assert.Equal(t, auditVault, got.step)
		assert.Contains(t, joined(bad), "security の立ち上げを始めている")

		files["env/security/main.tf"] = "locals {}\n"
		got, bad = auditFindings(files, stages[auditTrail])
		assert.Equal(t, auditTrail, got.step)
		assert.Contains(t, joined(bad), "GuardDuty の書き手")
	})

	t.Run("dev を始めた木に読み手が無ければ、足りないものを名指す", func(t *testing.T) {
		t.Parallel()

		got, bad := auditFindings(auditTreeAt(t, auditTrail, ledgerUnplaced, pending[auditReader]...), stages[auditReader])
		assert.Equal(t, auditReader, got.step)
		assert.Contains(t, joined(bad), "証跡の読み手")
	})

	t.Run("鍵の確認前の台帳は、記録の無い完成の木でも通す", func(t *testing.T) {
		t.Parallel()

		_, bad := auditFindings(auditTreeAt(t, auditComplete, ledgerPlaced), nil)
		assert.Empty(t, bad)
	})

	t.Run("宣言を読めなければ落ちる", func(t *testing.T) {
		t.Parallel()

		for _, f := range []string{rootDeclFile, policyDeclFile, vaultMain, adminMainFile} {
			files := auditTreeAt(t, auditComplete, ledgerKeyed)
			files[f] = "{"
			_, bad := auditFindings(files, nil)
			assert.NotEmpty(t, bad, f)
		}
	})
}

func Test_begunEnvs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{logArchive, "dev"}, begunEnvs(tree{}, auditStages("dev", logArchive)))

	opened := tree{identityFile: "module \"organization_baseline\" {\n  bootstrapping = [\"security\"]\n}\n"}
	assert.Equal(t, []string{"security", logArchive}, begunEnvs(opened, auditStages("", logArchive)), "段1 は、行に現れない")
	assert.Empty(t, begunEnvs(tree{}, nil), "完成の木は、段の行を持たない")
}

func Test_leftoversOf(t *testing.T) {
	t.Parallel()

	const decl = `{"policy_plan": {"stateful_protection": {"allow": {"admin-identity": [{"address": "module.state_backend_log_archive.a.b"}, {"address": "module.x.a.b"}]}},
"state_backend": {"instances": {"state-backend": [{"env": "stg"}], "admin-identity": [{"env": "dev"}]}},
"organization_baseline": {"prod_without_preview": [{"statement": "DenyUnusedRegions"}, {"statement": "x"}]}}}`

	got, bad := leftoversOf(tree{policyDeclFile: decl}, nil)
	assert.Empty(t, bad)
	assert.Equal(t, []string{"dev", logArchive, "prd"}, got, "例の plan の分は、残りでない")

	got, bad = leftoversOf(tree{
		policyDeclFile:                           `{}`,
		identityRoot("security") + "/imports.tf": "variable \"import_bootstrap\" {\n  default = true\n}\n",
		identityRoot("dev") + "/imports.tf":      "variable \"import_bootstrap\" {\n  default = false\n}\n",
	}, nil)
	assert.Empty(t, bad)
	assert.Equal(t, []string{"security"}, got)

	for f, src := range map[string]string{
		openedPlanFile: "# 見出しだけ\n", openedTestFile: "# 見出しだけ\n",
		identityDir + "/providers.tf": "locals {\n  bootstrap_session_kind = 1\n}\n",
		identityDir + "/main.tf":      "data \"aws_iam_session_context\" \"current\" {\n}\n",
	} {
		got, bad = leftoversOf(tree{policyDeclFile: `{}`, f: src}, []string{"security", logArchive})
		assert.Empty(t, bad)
		assert.Equal(t, []string{"security"}, got, "最後に始めた env の残り: "+f)
	}

	got, bad = leftoversOf(tree{policyDeclFile: `{"policy_plan": {"organization_baseline": {"prod_without_preview": [{"statement": "DenyOrganizationAccountAccessRole"}]}}}`}, members)
	assert.Empty(t, bad)
	assert.Empty(t, got, "外れた SCP の付け直しは、残りでない")

	_, bad = leftoversOf(tree{policyDeclFile: "x"}, nil)
	assert.NotEmpty(t, bad)
}

func Test_declaredLeftovers(t *testing.T) {
	t.Parallel()

	for src, want := range map[string][]string{
		`{}`: nil,
		`{"policy_plan": {"state_backend": {"instances": {"state-backend": [{"env": "stg"}]}}}}`:                                     nil,
		`{"policy_plan": {"state_backend": {"instances": {"admin-identity": [{"env": "dev"}]}}}}`:                                    {"dev"},
		`{"policy_plan": {"organization_baseline": {"prod_without_preview": [{"statement": "DenyUnusedRegions"}]}}}`:                 {"prd"},
		`{"policy_plan": {"organization_baseline": {"prod_without_preview": [{"statement": "DenyOrganizationAccountAccessRole"}]}}}`: nil,
	} {
		var policy leftoverDecl
		require.NoError(t, json.Unmarshal([]byte(src), &policy))
		assert.Equal(t, want, declaredLeftovers(policy), src)
	}
}

func Test_releaseAllowed(t *testing.T) {
	t.Parallel()

	for address, want := range map[string]bool{
		"module.state_backend_log_archive.a.b": true, "module.deployment_identity_log_archive.a.b": true,
		"module.state_backend_log_archive_x.a.b": false, "module.state_backend_dev.a.b": false, "module.x.a.b": false,
	} {
		assert.Equal(t, want, releaseAllowed(map[string][]allowedRow{"env-dev": nil, "admin-identity": {{Address: "module.y.a.b"}, {Address: address}}}, logArchive), address)
	}
}

func Test_openedFiles(t *testing.T) {
	t.Parallel()

	const local = "locals {\n  bootstrap_session_kind = 1\n}\n"

	for f, want := range map[string]bool{
		openedPlanFile: true, openedTestFile: true, identityDir + "/providers.tf": true,
		identityDir + "/tests/x.tf": false, identityDir + "/x.txt": false, "env/dev/identity/main.tf": false,
	} {
		assert.Equal(t, want, openedFiles(tree{f: local}), f)
	}

	assert.False(t, openedFiles(tree{identityDir + "/main.tf": "locals {}\n"}))
}

func Test_at(t *testing.T) {
	t.Parallel()

	assert.Equal(t, doneStage, at(auditStages("", "dev"), "dev"))
	assert.Empty(t, at(nil, "dev"))
}

func Test_pendingOf(t *testing.T) {
	t.Parallel()

	got, bad := pendingOf(sample(t, true))
	assert.Empty(t, bad)
	assert.Equal(t, members, got)

	_, bad = pendingOf(tree{rootDeclFile: "x"})
	assert.NotEmpty(t, bad)
}

func Test_stepOf(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		facts                     auditFacts
		state                     auditState
		security, empty, recorded bool
		want                      auditStep
	}{
		"記録も残りも無い":             {auditFacts{}, auditState{}, true, true, false, auditComplete},
		"記録だけが残る":              {auditFacts{}, auditState{begun: members, done: members}, true, true, true, auditClosed},
		"prd を手放す途中":           {auditFacts{reader: true}, auditState{begun: members, done: members[:4]}, true, true, true, auditReader},
		"dev を始めた":             {auditFacts{}, auditState{begun: []string{"dev"}}, true, false, true, auditReader},
		"security と読み手":        {auditFacts{reader: true}, auditState{begun: []string{"security"}}, true, false, true, auditReader},
		"security の root を置いた": {auditFacts{finding: true}, auditState{begun: []string{"security"}}, true, false, true, auditTrail},
		"security の root の前":   {auditFacts{finding: true}, auditState{begun: []string{"security"}}, false, false, true, auditConfig},
		"log-archive だけ":       {auditFacts{}, auditState{}, false, false, true, auditVault},
	} {
		assert.Equal(t, c.want, stepOf(c.facts, c.state, c.security, c.empty, c.recorded), name)
	}
}

func Test_orderFindings(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		state auditState
		want  []string
	}{
		"終える前の受け":             {auditState{step: auditConfig, ledger: ledgerUnplaced}, []string{logArchive}},
		"終えた後の受け":             {auditState{step: auditConfig, ledger: ledgerUnplaced, done: []string{logArchive}}, nil},
		"終える前の読み手":            {auditState{step: auditReader, ledger: ledgerUnplaced, done: []string{logArchive}}, []string{"security"}},
		"受けの前の security":      {auditState{step: auditVault, ledger: ledgerUnplaced, begun: []string{logArchive, "security"}}, []string{"security の立ち上げ"}},
		"受けの後の security":      {auditState{step: auditConfig, ledger: ledgerUnplaced, done: []string{logArchive}, begun: []string{"security"}}, nil},
		"log-archive の前の dev": {auditState{step: auditNone, ledger: ledgerUnplaced, begun: []string{"dev"}}, []string{"dev の立ち上げ"}},
		"閉じた後":                {auditState{step: auditClosed, ledger: ledgerUnplaced}, nil},
		"閉じる前の台帳":             {auditState{step: auditReader, ledger: ledgerPlaced, done: []string{logArchive, "security"}}, []string{"運用の台帳"}},
		"台帳の無い完成の木":           {auditState{step: auditComplete, ledger: ledgerUnplaced}, []string{recordFile}},
		"鍵の確認前の完成の木":          {auditState{step: auditComplete, ledger: ledgerPlaced}, nil},
	} {
		got := orderFindings(c.state, auditStages(""))
		require.Len(t, got, len(c.want), name)

		for i, want := range c.want {
			assert.Contains(t, got[i], want, name)
		}
	}
}

func Test_formFindings(t *testing.T) {
	t.Parallel()

	want := auditReader.auditForm(ledgerUnplaced)
	assert.Empty(t, formFindings(auditReader, want, want))

	for name, change := range map[string]func(*auditFacts){
		baselineName + " の呼び出し": func(f *auditFacts) { f.config = false },
		"GuardDuty の書き手":        func(f *auditFacts) { f.finding = false },
		"証跡の読み手":                func(f *auditFacts) { f.reader = false },
		"except":                func(f *auditFacts) { f.except = []string{"admin"} },
		"optional_roots":        func(f *auditFacts) { f.optional = []string{vaultRow} },
		"resource_policies":     func(f *auditFacts) { f.pairs = append(slices.Clone(f.pairs), "x") },
	} {
		got := want
		change(&got)
		assert.Contains(t, joined(formFindings(auditReader, want, got)), name)
	}

	got := want
	got.pairs = got.pairs[1:]
	assert.Contains(t, joined(formFindings(auditReader, want, got)), want.pairs[0])
}

func Test_factsOf(t *testing.T) {
	t.Parallel()

	files := auditTreeAt(t, auditReader, ledgerUnplaced, "dev")
	got, bad := factsOf(files, true)
	require.Empty(t, bad)

	want := auditReader.auditForm(ledgerUnplaced)
	assert.Equal(t, want.pairs, got.pairs)
	assert.True(t, got.config && got.finding && got.reader)

	got, bad = factsOf(files, false)
	require.Empty(t, bad)
	assert.False(t, got.finding || got.reader)

	got, bad = factsOf(swap(t, files, vaultMain, readerText, "  audit_reader_account_id = null\n"), true)
	require.Empty(t, bad)
	assert.False(t, got.reader, "null は、読み手を渡していない")

	for name, broken := range map[string]tree{
		"読み手が条件式":            swap(t, files, vaultMain, readerText, "  audit_reader_account_id = false ? local.account_ids[\"security\"] : null\n"),
		"読み手が security でない":  swap(t, files, vaultMain, readerText, strings.Replace(readerText, "security", "dev", 1)),
		"except が無い":         swap(t, files, rootDeclFile, `"except"`, `"x"`),
		"optional_roots が無い": swap(t, files, policyDeclFile, `"optional_roots"`, `"x"`),
	} {
		_, bad = factsOf(broken, true)
		assert.Len(t, bad, 1, name)
	}

	_, bad = factsOf(swap(t, files, vaultMain, "  guardduty_finding_account_ids = []\n", ""), true)
	require.Len(t, bad, 1)
	assert.Contains(t, bad[0], "片方だけ")
}

func Test_pairName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "module.a.aws_s3_bucket", pairName("module.a.aws_s3_bucket.this", "module.a.aws_s3_bucket_policy.this"))
	assert.Equal(t, "module.a.aws_s3_bucket.this と module.b.aws_s3_bucket_policy.this", pairName("module.a.aws_s3_bucket.this", "module.b.aws_s3_bucket_policy.this"))
	assert.Equal(t, "a と b", pairName("a", "b"))
}

func Test_writersOf(t *testing.T) {
	t.Parallel()

	got, err := writersOf(sampleVault)
	require.NoError(t, err)
	assert.Len(t, got.Items, 1)

	for _, src := range []string{"a {", "locals {}\n", "locals {\n  audit_evidence_writers = local.a\n}\n"} {
		_, err := writersOf(src)
		require.ErrorIs(t, err, errHCL, src)
	}
}

func Test_itemOf(t *testing.T) {
	t.Parallel()

	writers, err := writersOf(sampleVault)
	require.NoError(t, err)
	assert.IsType(t, &hclsyntax.ObjectConsExpr{}, itemOf(writers, "guardduty"))
	assert.Nil(t, itemOf(writers, "x"))
}

func Test_detectorFindings(t *testing.T) {
	t.Parallel()

	files := auditTreeAt(t, auditComplete, ledgerKeyed)
	assert.Empty(t, detectorFindings(files))

	other := strings.Repeat("f", 32)

	for name, c := range map[string]struct {
		file, from, to, want string
	}{
		"片方の ID だけを替えた":     {vaultMain, sampleDetector, other, "us-east-1 の detector の ID"},
		"リージョンが違う":          {vaultMain, `"us-east-1"`, `"us-west-2"`, "detector のリージョン"},
		"ARN でない行":          {policyDeclFile, "arn:aws:guardduty:us-east-1:", "", "detector の ARN でない"},
		"別のサービスの ARN":       {policyDeclFile, "aws:guardduty:", "aws:s3:", "detector の ARN でない"},
		"detector/ の無い ARN": {policyDeclFile, ":detector/", ":", "detector の ARN でない"},
		"別のアカウントの ARN":      {policyDeclFile, `"source_account": "333333333333"`, `"source_account": "000000000000"`, "source_account と違う"},
		"regions と違う":       {policyDeclFile, `"us-east-1"`, `"us-west-2"`, "regions と source_arns"},
		"regions に ID":      {policyDeclFile, `"us-east-1"`, `"` + other + `"`, "リージョンの名前でない値"},
		"リージョンの鍵が ID":       {vaultMain, `"us-east-1"`, `"` + other + `"`, "リージョンの名前でない鍵"},
		"ID が文字列でない":        {vaultMain, `"` + sampleDetector + `"`, "1", "文字列ではありません"},
		"detectors が式の値":    {vaultMain, `"` + sampleDetector + `"`, "local.id", "文字列の組ではありません"},
	} {
		got := joined(detectorFindings(swap(t, files, c.file, c.from, c.to)))
		assert.Contains(t, got, c.want, name)
		assert.NotContains(t, got, sampleDetector, name)
		assert.NotContains(t, got, other, name)
	}
}

func Test_detectorIDs(t *testing.T) {
	t.Parallel()

	got, err := detectorIDs(sampleVault)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"us-east-1": sampleDetector}, got)

	for _, src := range []string{"locals {}\n", strings.Replace(sampleVault, writerText, "    guardduty = null\n", 1), strings.Replace(sampleVault, "detectors =", "x =", 1)} {
		_, err := detectorIDs(src)
		require.ErrorIs(t, err, errHCL)
	}
}

func Test_ledgerOf(t *testing.T) {
	t.Parallel()

	for _, form := range []string{ledgerUnplaced, ledgerPlaced, ledgerKeyed} {
		got, bad := ledgerOf(auditTreeAt(t, auditClosed, form), true)
		assert.Empty(t, bad)
		assert.Equal(t, form, got)
	}

	got, bad := ledgerOf(sample(t, true), false)
	assert.Empty(t, bad)
	assert.Equal(t, ledgerUnplaced, got)

	keyed := auditTreeAt(t, auditClosed, ledgerKeyed)
	placed := auditTreeAt(t, auditClosed, ledgerPlaced)

	for name, files := range map[string]tree{
		"1つの種別だけが戻った":      swap(t, keyed, registryFile, "DeniedAlways", "DeniedAfterStage2"),
		"identity だけが鍵を引く": swap(t, placed, identityFile, "= false", "= true"),
		"呼び出しが無い":          swap(t, keyed, vaultMain, ledgerText, ""),
		"印が残る":             swap(t, keyed, policyDeclFile, `"root": "env-log-archive"`, `"unplaced": true`),
		"印が false":         swap(t, placed, policyDeclFile, `"root": "env-log-archive"`, `"unplaced": false`),
	} {
		got, bad := ledgerOf(files, true)
		assert.Empty(t, got, name)
		assert.Len(t, bad, 1, name)
	}
}

func Test_deniedStages(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"DeniedAlways", "DeniedAlways", "DeniedAlways"}, deniedStages(sample(t, false)))
	assert.Equal(t, []string{"無し", "無し", "無し"}, deniedStages(tree{}))
}

func Test_lookupsOf(t *testing.T) {
	t.Parallel()

	files := tree{
		identityFile: "locals {\n  ops_ledger_key_lookup = true\n}\n", identityRoot("dev") + mainFile: "locals {}\n",
		identityRoot(logArchive) + mainFile: "locals {}\n", "env/dev" + mainFile: "locals {}\n",
	}
	assert.ElementsMatch(t, []string{"true", identityRoot("dev") + " は読めない"}, lookupsOf(files))
}

func Test_joinSame(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a", joinSame([]string{"a", "a"}))
	assert.Equal(t, "a・b", joinSame([]string{"b", "a", "b"}))
	assert.Empty(t, joinSame(nil))
}
