package main

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

// auditStep は、監査の配線の段です。値は進む順で、env の段とは別に読みます。
type auditStep int

const (
	auditNone     auditStep = iota // log-archive の workload root がまだ無い
	auditVault                     // log-archive だけが在る
	auditConfig                    // GuardDuty の受けと、管理アカウントの Config を足した
	auditTrail                     // security の root を置いた
	auditReader                    // 証跡の読み手を足した
	auditClosed                    // 全部の env を閉じ、完成の木の記録が残る
	auditComplete                  // 完成の木
)

var auditNames = map[auditStep]string{
	auditNone: "log-archive の前", auditVault: "log-archive だけ", auditConfig: "受けと管理アカウントの Config", auditTrail: "security の root",
	auditReader: "証跡の読み手", auditClosed: "全部の env を閉じた後", auditComplete: "完成の木",
}

func (s auditStep) String() string { return auditNames[s] }

// 運用の台帳の形。
const (
	ledgerUnplaced = "未配置"
	ledgerPlaced   = "配置済み・鍵の確認前"
	ledgerKeyed    = "鍵の確認後"
)

const (
	vaultMain     = "env/log-archive/main.tf"
	adminMainFile = "env/admin/main.tf"
	baselineName  = "account-baseline"
	doneStage     = "立ち上げを終えた"
	untouched     = "まだ置いていない"
	vaultRow      = "log-archive-workload"
	policyKey     = "policy_plan"
	ledgerKey     = "ops_ledger"
	lookupLocal   = "ops_ledger_key_lookup"
	// openedPlanFile と openedTestFile は、立ち上げの中のメンバーが在る間だけのファイル。
	openedPlanFile = "docs/setup/scripts/check-plan-bootstrapping.expected"
	openedTestFile = identityDir + "/tests/bootstrap-providers.tftest.hcl"
)

// log-archive の workload root の、守る対象と policy の組。target のモジュールの名前だけを書く。
var (
	vaultPairs = []string{
		"module.ops_notification.module.kms.aws_kms_key", "module.audit_evidence.module.archive.aws_s3_bucket",
		"module.audit_evidence.module.config_landing[0].aws_s3_bucket", "module.audit_evidence.module.archive_key.aws_kms_key",
		"module.audit_evidence.module.access_log_key.aws_kms_key",
	}
	findingPairs = []string{"module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket"}
	ledgerPairs  = []string{
		"module.ops_ledger.module.ledger.aws_s3_bucket", "module.ops_ledger.module.ledger_key.aws_kms_key",
		"module.ops_ledger.module.access_log_key.aws_kms_key", "module.ops_ledger.module.local_ledger[0].aws_s3_bucket",
		"module.ops_ledger.module.local_ledger_key[0].aws_kms_key",
	}
)

// auditState は、木から読んだ監査の配線です。
type auditState struct {
	step   auditStep
	ledger string
	// done は、立ち上げを終え、pending_envs からも、片付けの残りからも外れた env。
	done []string
	// begun は、段1 から後を始めた env。
	begun []string
}

// auditBefore は、env の段1 より前に要る監査の段です。log-archive には無い。
var auditBefore = map[string]auditStep{"security": auditConfig, "dev": auditReader, "stg": auditReader, "prd": auditReader}

var (
	// openedInput は、メンバーのアカウントへ入る provider のための、管理アカウントの identity root の宣言。
	openedInput = regexp.MustCompile(`(?m)^\s+(?:bootstrap_session_kind|bootstrap_role|bootstrap_role_arns|bootstrap_session_names|member_break_glass_arns)\s*=|^data "aws_iam_session_context"`)
	envName     = regexp.MustCompile(`"([a-z-]+)"`)
	regionShape = regexp.MustCompile(`^[a-z]{2}(?:-[a-z]+)+-[0-9]$`)
	detectorARN = regexp.MustCompile(`^arn:aws[a-z-]*:guardduty:([a-z]{2}(?:-[a-z]+)+-[0-9]):([0-9]{12}):detector/([0-9a-f]{32})$`)
	// readerShape は、証跡の読み手の式。読む role は security が作る。
	readerShape = regexp.MustCompile(`^local\.account_ids\["security"\]$`)
)

// auditFacts は、log-archive の workload root・管理アカウントの root・宣言から読んだ値です。
type auditFacts struct {
	except, optional, pairs []string
	config, finding, reader bool
}

// auditForm は、段 s の在るべき値です。log-archive の workload root がまだ無い段では、その値を見ません。
func (s auditStep) auditForm(ledger string) auditFacts {
	f := auditFacts{except: []string{"admin"}, optional: []string{vaultRow}, pairs: slices.Clone(vaultPairs)}

	if s >= auditConfig {
		f.except, f.config, f.finding = nil, true, true
		f.pairs = append(f.pairs, findingPairs...)
	}

	if s >= auditReader {
		f.optional, f.reader = nil, true
	}

	if ledger != ledgerUnplaced {
		f.pairs = append(f.pairs, ledgerPairs...)
	}

	return f
}

// auditFindings は、木の監査の配線の段と、その段の形と違う所を返します。stages は memberFindings の段の行、recorded は完成の木の記録の有無です。
// 運用の台帳の「鍵の確認前」は、記録の無い完成の木でも通す。docs/setup/ops-ledger.md の復旧が、全部の root と登録簿をこの形へ戻すため。
func auditFindings(t tree, stages []string) (auditState, []string) {
	pending, bad := pendingOf(t)
	if len(bad) != 0 {
		return auditState{}, bad
	}

	s := auditState{begun: begunEnvs(t, stages)}

	left, bad := leftoversOf(t, s.begun)
	if len(bad) != 0 {
		return s, bad
	}

	for _, env := range members {
		if at(stages, env) == doneStage && !slices.Contains(pending, env) && !slices.Contains(left, env) {
			s.done = append(s.done, env)
		}
	}

	_, recorded := t[recordFile]
	placed := slices.Contains(rootsOf(t), path.Dir(vaultMain))

	ledger, bad := ledgerOf(t, placed)
	s.ledger = ledger

	facts, more := factsOf(t, placed)
	if len(more) != 0 {
		return s, append(bad, more...)
	}

	if !placed {
		// 組と例外の一覧は、log-archive の workload root を置く段が替える。
		want := s.step.auditForm(ledgerUnplaced)
		want.optional, want.pairs = facts.optional, facts.pairs

		return s, slices.Concat(bad, orderFindings(s, stages), formFindings(s.step, want, facts))
	}

	s.step = stepOf(facts, s, slices.Contains(rootsOf(t), "env/security"), len(pending) == 0, recorded)
	bad = append(bad, orderFindings(s, stages)...)

	// 台帳を読めない木では、組の数を決められない。
	if ledger == "" {
		return s, bad
	}

	bad = append(bad, formFindings(s.step, s.step.auditForm(ledger), facts)...)
	bad = append(bad, pairedFindings(t, ledger, facts.finding)...)

	if facts.finding {
		bad = append(bad, detectorFindings(t)...)
	}

	return s, bad
}

// begunEnvs は、段1 から後を始めた env です。段1 は、管理アカウントの bootstrapping だけに現れます。
func begunEnvs(t tree, stages []string) []string {
	// 項目が無いときは、module の既定の空。
	opened, _ := argument(t[identityFile], "module.organization_baseline", "bootstrapping")

	var out []string

	for _, env := range members {
		name := at(stages, env)
		open := slices.ContainsFunc(envName.FindAllStringSubmatch(opened, -1), func(m []string) bool { return m[1] == env })

		if open || name != "" && name != untouched {
			out = append(out, env)
		}
	}

	return out
}

// leftoverDecl は、Policy の宣言のうち、立ち上げの間だけの値か許可が載る所です。
type leftoverDecl struct {
	Plan struct {
		Backend struct {
			Instances map[string][]struct {
				Env string `json:"env"`
			} `json:"instances"`
		} `json:"state_backend"`
		Protection struct {
			Allow map[string][]allowedRow `json:"allow"`
		} `json:"stateful_protection"`
		Baseline struct {
			Unpreviewed []struct {
				Statement string `json:"statement"`
			} `json:"prod_without_preview"`
		} `json:"organization_baseline"`
	} `json:"policy_plan"`
}

type allowedRow struct {
	Address string `json:"address"`
}

// leftoversOf は、立ち上げの間だけの値か許可が残る env です。env を名指さない残りは、begun のうち最後に始めた env のものと読みます。
func leftoversOf(t tree, begun []string) ([]string, []string) {
	var policy leftoverDecl
	if bad := decode(t, policyDeclFile, &policy); bad != nil {
		return nil, bad
	}

	out := declaredLeftovers(policy)

	for _, env := range members {
		// 取り込みの切り替えを戻していない。root が無ければ空。
		on, _ := argument(t[identityRoot(env)+"/imports.tf"], "variable.import_bootstrap", "default")
		if on == "true" || releaseAllowed(policy.Plan.Protection.Allow, env) {
			out = append(out, env)
		}
	}

	if openedFiles(t) {
		order := slices.Concat([]string{logArchive, "security"}, serviceEnvs)
		slices.Reverse(order)

		if i := slices.IndexFunc(order, func(env string) bool { return slices.Contains(begun, env) }); i >= 0 {
			out = append(out, order[i])
		}
	}

	slices.Sort(out)

	return slices.Compact(out), nil
}

// declaredLeftovers は、policy の行のうち、手放す許可のほかの残りの env です。
func declaredLeftovers(policy leftoverDecl) []string {
	var out []string

	for key, rows := range policy.Plan.Backend.Instances {
		// 例の plan の分だけは、常に在る。
		if key == "state-backend" {
			continue
		}

		for _, r := range rows {
			out = append(out, r.Env)
		}
	}

	for _, r := range policy.Plan.Baseline.Unpreviewed {
		// prd を閉じるときにだけ書く、予告を通らない文。もう1つの DenyOrganizationAccountAccessRole は、閉じた後に外れた SCP を付け直す
		// 変更（docs/setup/member-bootstrap.md の 3.4）も書くので、残りと読まない。
		if r.Statement == "DenyUnusedRegions" {
			out = append(out, "prd")
		}
	}

	return out
}

// releaseAllowed は、allow に、env の一時の module の resource を名指す行が在るかを返します。
func releaseAllowed(allow map[string][]allowedRow, env string) bool {
	name := strings.ReplaceAll(env, "-", "_")

	for _, rows := range allow {
		if slices.ContainsFunc(rows, func(r allowedRow) bool {
			return strings.HasPrefix(r.Address, "module.state_backend_"+name+".") || strings.HasPrefix(r.Address, "module.deployment_identity_"+name+".")
		}) {
			return true
		}
	}

	return false
}

// openedFiles は、立ち上げの中のメンバーが在る間だけのファイルか宣言が、管理アカウントの側に在るかを返します。
func openedFiles(t tree) bool {
	_, plan := t[openedPlanFile]
	_, test := t[openedTestFile]

	if plan || test {
		return true
	}

	for f, src := range t {
		if path.Dir(f) == identityDir && strings.HasSuffix(f, ".tf") && openedInput.MatchString(src) {
			return true
		}
	}

	return false
}

// at は、memberFindings の行から、env の段の名前を返します。
func at(stages []string, env string) string {
	for _, line := range stages {
		if name, ok := strings.CutPrefix(line, env+": "); ok {
			return name
		}
	}

	return ""
}

func pendingOf(t tree) ([]string, []string) {
	var decl struct {
		RootDecl struct {
			Pending []string `json:"pending_envs"`
		} `json:"root_decl"`
	}

	bad := decode(t, pendingenvs.DeclFile, &decl)

	return decl.RootDecl.Pending, bad
}

// stepOf は、env の置き方から段を決めます。値の食い違いは formFindings が名指すので、ここでは近い段を選ぶだけです。security は、security の
// workload root が在るか。empty は、pending_envs が無いか。prd の段4 が最後の pending_envs を消すので、それだけでは閉じ終えていません。
func stepOf(f auditFacts, s auditState, security, empty, recorded bool) auditStep {
	switch {
	case empty && !recorded:
		return auditComplete
	case empty && len(s.done) == len(members):
		return auditClosed
	case slices.ContainsFunc(serviceEnvs, func(env string) bool { return slices.Contains(s.begun, env) }), security && f.reader:
		return auditReader
	case security:
		return auditTrail
	case f.finding:
		return auditConfig
	default:
		return auditVault
	}
}

// orderFindings は、前の env を閉じ終える前に次の監査の段へ進んだ木と、要る監査の段より先に始めた env を名指します。
func orderFindings(s auditState, stages []string) []string {
	need := map[string]auditStep{logArchive: auditConfig, "security": auditReader}

	var out []string

	for _, env := range s.begun {
		if s.step < auditBefore[env] {
			out = append(out, fmt.Sprintf("%s の立ち上げを始めているのに、監査の配線が「%s」です。先に「%s」が要ります", env, s.step, auditBefore[env]))
		}
	}

	for _, env := range slices.Sorted(maps.Keys(need)) {
		// 閉じた後と完成の木では、どの env も閉じている。それを見るのは段4 と段5 の検査。
		if s.step >= need[env] && s.step < auditClosed && !slices.Contains(s.done, env) {
			out = append(out, fmt.Sprintf("監査の配線が「%s」なのに、%s の立ち上げが終わっていません（%s）", s.step, env, at(stages, env)))
		}
	}

	if s.step < auditClosed && (s.ledger == ledgerPlaced || s.ledger == ledgerKeyed) {
		out = append(out, fmt.Sprintf("運用の台帳が「%s」なのに、立ち上げの終わっていない env が在ります（監査の配線は「%s」）", s.ledger, s.step))
	}

	if s.step == auditComplete && s.ledger == ledgerUnplaced {
		out = append(out, "完成の木の記録（"+recordFile+"）が無いのに、運用の台帳がまだ在りません。記録は、台帳の鍵を確かめ終えた後に消してください")
	}

	return out
}

// formFindings は、段の在るべき値 want と違う値を名指します。余分も不足も違いです。
func formFindings(s auditStep, want, got auditFacts) []string {
	var out []string

	flag := func(what string, want, got bool) {
		if want != got {
			out = append(out, fmt.Sprintf("監査の配線の段「%s」: %sが在るか（%t）が、在るべき形（%t）と違います", s, what, got, want))
		}
	}

	flag(adminMainFile+" の "+baselineName+" の呼び出し", want.config, got.config)
	flag(vaultMain+" の GuardDuty の書き手", want.finding, got.finding)
	flag(vaultMain+" の証跡の読み手", want.reader, got.reader)

	for _, c := range []struct {
		what      string
		want, got []string
	}{
		{baselineName + " の except", want.except, got.except},
		{"audit_evidence_reader の optional_roots", want.optional, got.optional},
		{vaultRow + " の resource_policies", want.pairs, got.pairs},
	} {
		out = append(out, sameSet(fmt.Sprintf("監査の配線の段「%s」: %s", s, c.what), c.want, c.got)...)
	}

	return out
}

// factsOf は、木から値を読みます。log-archive の workload root が無ければ（placed が false）、その root の値は「無い」です。
func factsOf(t tree, placed bool) (auditFacts, []string) {
	var (
		f    auditFacts
		root struct {
			RootDecl struct {
				Callers map[string]struct {
					Except *[]string `json:"except"`
				} `json:"required_callers"`
			} `json:"root_decl"`
		}
		policy struct {
			Plan struct {
				Reader struct {
					Optional *[]string `json:"optional_roots"`
				} `json:"audit_evidence_reader"`
				Roots map[string]struct {
					Pairs []struct{ Target, Policy string } `json:"resource_policies"`
				} `json:"workload_roots"`
			} `json:"policy_plan"`
		}
	)

	if bad := append(decode(t, rootDeclFile, &root), decode(t, policyDeclFile, &policy)...); len(bad) != 0 {
		return f, bad
	}

	except, optional := root.RootDecl.Callers[baselineName].Except, policy.Plan.Reader.Optional
	if except == nil || optional == nil {
		return f, []string{fmt.Sprintf("%s の required_callers.%s.except か、%s の audit_evidence_reader.optional_roots がありません。空なら [] と書いてください", rootDeclFile, baselineName, policyDeclFile)}
	}

	f.except, f.optional = *except, *optional
	for _, p := range policy.Plan.Roots[vaultRow].Pairs {
		f.pairs = append(f.pairs, pairName(p.Target, p.Policy))
	}

	calls, err := usecaseCalls(t[adminMainFile])
	if err != nil {
		return f, []string{fmt.Sprintf("%s: 読めません: %v", adminMainFile, err)}
	}

	f.config = slices.Contains(calls, baselineName)

	if !placed {
		return f, nil
	}

	writers, err := writersOf(t[vaultMain])
	if err != nil {
		return f, []string{fmt.Sprintf("%s: 読めません: %v", vaultMain, err)}
	}

	f.finding = itemOf(writers, "guardduty") != nil

	reader, err := argument(t[vaultMain], "module.audit_evidence", "audit_reader_account_id")
	f.reader = err == nil && reader != "null"

	if f.reader && !readerShape.MatchString(reader) {
		return f, []string{vaultMain + ": audit_reader_account_id が、null でも、local.account_ids[\"security\"] でもありません"}
	}

	// finding のアカウントの一覧は書き手だけが読むので、片方だけが在る木は戻し忘れ。
	if _, err := localValue(t[vaultMain], "guardduty_finding_account_ids"); (err == nil) != f.finding {
		return f, []string{vaultMain + ": guardduty の書き手と guardduty_finding_account_ids の片方だけが在ります"}
	}

	return f, nil
}

// pairName は、target と policy が同じ module の対のとき、その module と型を返します。ほかの対は、そのままの字面で返し、一覧と食い違わせます。
func pairName(target, policy string) string {
	name, ok := strings.CutSuffix(target, ".this")
	if ok && policy == name+"_policy.this" {
		return name
	}

	return target + " と " + policy
}

// writersOf は、log-archive の workload root の audit_evidence_writers の object です。
func writersOf(src string) (*hclsyntax.ObjectConsExpr, error) {
	bs, err := blocks(src)
	if err != nil {
		return nil, err
	}

	for _, b := range bs {
		if a := b.body.Attributes["audit_evidence_writers"]; a != nil && strings.HasPrefix(b.name, "locals(") {
			if obj, ok := a.Expr.(*hclsyntax.ObjectConsExpr); ok {
				return obj, nil
			}
		}
	}

	return nil, xerrors.Wrap(errHCL, "object の audit_evidence_writers がありません")
}

// itemOf は、object の項目 name の値です。無ければ nil。
func itemOf(obj *hclsyntax.ObjectConsExpr, name string) hclsyntax.Expression {
	for _, i := range obj.Items {
		if k, diags := i.KeyExpr.Value(nil); !diags.HasErrors() && k.Type() == cty.String && k.IsKnown() && !k.IsNull() && k.AsString() == name {
			return i.ValueExpr
		}
	}

	return nil
}

// detectorFindings は、log-archive の workload root の detector の ID が、Policy の宣言の detector の ARN と、リージョンごとに同じことを見ます。
// 所見に ID は出しません。
func detectorFindings(t tree) []string {
	var policy struct {
		Plan struct {
			Wiring struct {
				Regions []string `json:"regions"`
				Account string   `json:"source_account"`
				ARNs    []string `json:"source_arns"`
			} `json:"guardduty_wiring"`
		} `json:"policy_plan"`
	}

	if bad := decode(t, policyDeclFile, &policy); bad != nil {
		return bad
	}

	arns := map[string]string{}

	for _, arn := range policy.Plan.Wiring.ARNs {
		m := detectorARN.FindStringSubmatch(arn)
		if m == nil || arns[m[1]] != "" || m[2] != policy.Plan.Wiring.Account {
			return []string{policyDeclFile + ": guardduty_wiring の source_arns に、detector の ARN でないか、リージョンの重なるか、アカウントが source_account と違う行が在ります"}
		}

		// detector の ID は、リージョンごとに違う。
		if slices.Contains(slices.Collect(maps.Values(arns)), m[3]) {
			return []string{policyDeclFile + ": guardduty_wiring の source_arns に、同じ detector の ID が2回在ります"}
		}

		arns[m[1]] = m[3]
	}

	if len(arns) == 0 {
		return []string{policyDeclFile + ": guardduty_wiring の source_arns に行がありません"}
	}

	if slices.ContainsFunc(policy.Plan.Wiring.Regions, func(r string) bool { return !regionShape.MatchString(r) }) {
		return []string{policyDeclFile + ": guardduty_wiring の regions に、リージョンの名前でない値が在ります"}
	}

	if bad := sameSet(policyDeclFile+" の guardduty_wiring の regions と source_arns", policy.Plan.Wiring.Regions, slices.Collect(maps.Keys(arns))); bad != nil {
		return bad
	}

	ids, err := detectorIDs(t[vaultMain])
	if err != nil {
		return []string{fmt.Sprintf("%s: 読めません: %v", vaultMain, err)}
	}

	out := sameSet("detector のリージョン（"+vaultMain+" と "+policyDeclFile+"）", slices.Collect(maps.Keys(arns)), slices.Collect(maps.Keys(ids)))

	for _, region := range slices.Sorted(maps.Keys(ids)) {
		if arn, ok := arns[region]; ok && arn != ids[region] {
			out = append(out, fmt.Sprintf("%s の detector の ID が、%s と %s で違います", region, vaultMain, policyDeclFile))
		}
	}

	return out
}

func detectorIDs(src string) (map[string]string, error) {
	writers, err := writersOf(src)
	if err != nil {
		return nil, err
	}

	guardduty, _ := itemOf(writers, "guardduty").(*hclsyntax.ObjectConsExpr)
	if guardduty == nil {
		return nil, xerrors.Wrap(errHCL, "guardduty が object ではありません")
	}

	detectors := itemOf(guardduty, "detectors")
	if detectors == nil {
		return nil, xerrors.Wrap(errHCL, "guardduty に detectors がありません")
	}

	v, diags := detectors.Value(nil)
	if diags.HasErrors() || !v.IsKnown() || v.IsNull() || !v.Type().IsObjectType() {
		return nil, xerrors.Wrap(errHCL, "detectors が、リージョンと ID の文字列の組ではありません")
	}

	out := map[string]string{}

	for region, id := range v.AsValueMap() {
		// 鍵の側に ID を書き間違えた木で、それを出さない。
		if !regionShape.MatchString(region) {
			return nil, xerrors.Wrap(errHCL, "detectors に、リージョンの名前でない鍵が在ります")
		}

		if id.IsNull() || id.Type() != cty.String {
			return nil, xerrors.Wrapf(errHCL, "%s の detector の ID が文字列ではありません", region)
		}

		out[region] = id.AsString()
	}

	return out, nil
}

// ledgerForm は、運用の台帳の値です。
type ledgerForm struct {
	call, unplaced bool
	kinds, lookups string
}

// ledgerOf は、運用の台帳の形を返します。3つの形のどれでもなければ、空と所見です。placed は、log-archive の workload root が在るか。
func ledgerOf(t tree, placed bool) (string, []string) {
	got := ledgerForm{kinds: joinSame(deniedStages(t)), lookups: joinSame(lookupsOf(t))}

	var policy any
	if bad := decode(t, policyDeclFile, &policy); bad != nil {
		return "", bad
	}

	row, _ := dig(policy, policyKey, ledgerKey).(map[string]any)
	if row == nil {
		return "", []string{fmt.Sprintf("%s: %s の宣言がありません", policyDeclFile, ledgerKey)}
	}

	mark, ok := row["unplaced"]
	got.unplaced = ok

	if ok && mark != true {
		return "", []string{fmt.Sprintf("%s: ops_ledger の unplaced に書けるのは true だけです（%v）", policyDeclFile, mark)}
	}

	calls, err := usecaseCalls(t[vaultMain])
	if placed && err != nil {
		return "", []string{fmt.Sprintf("%s: 読めません: %v", vaultMain, err)}
	}

	got.call = slices.Contains(calls, "ops-ledger")

	const early, always = "DeniedAfterStage2", "DeniedAlways"

	for form, want := range map[string]ledgerForm{
		// log-archive の workload root が無い木は、台帳の plan も無いので、印を持たない。
		ledgerUnplaced: {false, placed, early, "false"},
		ledgerPlaced:   {true, false, early, "false"},
		ledgerKeyed:    {true, false, always, "true"},
	} {
		if got == want {
			return form, nil
		}
	}

	return "", []string{fmt.Sprintf("運用の台帳が、%s・%s・%s のどの形でもありません（ops-ledger の呼び出し: %t、unplaced: %t、種別の拒否の時点: %s、%s: %s）",
		ledgerUnplaced, ledgerPlaced, ledgerKeyed, got.call, got.unplaced, got.kinds, lookupLocal, got.lookups)}
}

// deniedStages は、運用の変更の3つの種別が拒否を確かめ始める時点です。
func deniedStages(t tree) []string {
	stages := map[string]string{"ops-plan": "無し", "ops-apply": "無し", "ops-verify": "無し"}
	for _, m := range denyRow.FindAllStringSubmatch(t[registryFile], -1) {
		stages[m[1]] = m[2]
	}

	return slices.Collect(maps.Values(stages))
}

// lookupsOf は、log-archive のほかの、在る identity root の ops_ledger_key_lookup の字面です。
func lookupsOf(t tree) []string {
	var out []string

	for _, dir := range rootsOf(t) {
		if path.Base(dir) != "identity" || dir == identityRoot(logArchive) {
			continue
		}

		value, err := localValue(t[dir+mainFile], lookupLocal)
		if err != nil {
			value = dir + " は読めない"
		}

		out = append(out, value)
	}

	return out
}

// joinSame は、値がすべて同じならその値、違えば全部の種類を並べたものです。
func joinSame(values []string) string {
	return strings.Join(slices.Compact(slices.Sorted(slices.Values(values))), "・")
}
