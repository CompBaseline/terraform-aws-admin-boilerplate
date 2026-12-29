package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/publicdiag"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

// security の workload root で、作成の直後の読み取りに失敗した組織の trail の taint を外す段（ADR-0602 決定13。ci.mk の
// ci-reimport-security-workload）。対象は decl.json の trail_recovery が名指す root の、security_tooling.trail の1件だけで、
// 原因と撤回の条件は usecases/security-tooling/README.md の失敗の表が持つ。
//
//	ci-reimport-targets（terraform）は trailReadTarget、ci-reimport-check（aws）は trailCheckTarget、ci-reimport-import
//	（terraform）は trailUntaint、ci-reimport-show（terraform）は trailVerify を使う。trail に taint が在れば、その起動では
//	trail だけを扱い、VPC Block Public Access を取り込み直さない。混ぜると、片方の途中の失敗がもう片方の成功に隠れる。

const (
	trailRecoveryRoot = "security-workload"

	stepTrailDescribe = "cloudtrail-describe-trails"
	stepTrailStatus   = "cloudtrail-get-trail-status"
	stepTrailPlan     = "terraform-plan-recovery"

	trailLabel = "組織の trail"
)

var (
	trailAddress = regexp.MustCompile(`^(module\.[a-z0-9_]+\.)+aws_cloudtrail\.[a-z0-9_]+$`)
	// organizationData は、root の組織の data source の address。
	organizationData = regexp.MustCompile(`^data\.aws_organizations_organization\.[a-z0-9_]+$`)
	arnPartition     = regexp.MustCompile(`^arn:(aws[a-z-]*):`)

	errTrailPlan = xerrors.New("❌ taint を外した後の plan を確かめられません。apply を走らせ直さず、所有者に返してください")
	// trailPlanAllowed は、taint を外した後の plan で trail に在ってよい操作。
	trailPlanAllowed = []string{"noop", "update"}
)

// trailTarget は、ci-reimport-targets が state から読んで後の段へ運ぶ、taint された trail です。値はアカウントの ID を
// 含むので公開の面へ出さない。ARN は state の arn で、作成の直後の読み取りに失敗した state では空。
type trailTarget struct {
	Address    string `json:"address"`
	ID         string `json:"id"`
	ARN        string `json:"arn"`
	Name       string `json:"name"`
	Region     string `json:"region"`
	Management string `json:"management"`
	Bucket     string `json:"bucket"`
	Key        string `json:"key"`
	LogGroup   string `json:"log_group"`
	Role       string `json:"role"`
}

// trailDeclared は、decl.json から読む、回復の対象の trail の宣言です。
type trailDeclared struct {
	address, organization, name, region string
}

// trailDecl は、decl.json から、回復の対象の trail の address・名前・リージョンと、管理アカウントの ID を読む data source の
// address を返します。欄が欠けるか形が崩れていれば errIdentityDecl です。
func trailDecl(raw []byte) (trailDeclared, error) {
	var d struct {
		PolicyPlan struct {
			TrailRecovery struct {
				Root         string `json:"root"`
				Organization string `json:"organization"`
			} `json:"trail_recovery"`
			SecurityTooling struct {
				Trail string `json:"trail"`
			} `json:"security_tooling"`
			DeploymentIdentity struct {
				OrganizationTrail struct {
					Region string `json:"region"`
					Name   string `json:"name"`
				} `json:"organization_trail"`
			} `json:"deployment_identity"`
		} `json:"policy_plan"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return trailDeclared{}, xerrors.Wrap(errIdentityDecl, "JSON として読めません")
	}
	p := d.PolicyPlan
	t := trailDeclared{
		address: p.SecurityTooling.Trail, organization: p.TrailRecovery.Organization,
		name: p.DeploymentIdentity.OrganizationTrail.Name, region: p.DeploymentIdentity.OrganizationTrail.Region,
	}
	switch {
	case p.TrailRecovery.Root != trailRecoveryRoot || !organizationData.MatchString(t.organization):
		return trailDeclared{}, xerrors.Wrap(errIdentityDecl, "trail_recovery の root か organization の形が不正です")
	case !trailAddress.MatchString(t.address):
		return trailDeclared{}, xerrors.Wrap(errIdentityDecl, "security_tooling.trail の形が不正です")
	case !declName.MatchString(t.name) || !publicdiag.IsRegion(t.region):
		return trailDeclared{}, xerrors.Wrap(errIdentityDecl, "deployment_identity.organization_trail の形が不正です")
	}

	return t, nil
}

// trailReadTarget は、state の trail が taint されていれば対象を返し、されていなければ nil を返します。trail が taint
// されているときは、trail と VPC Block Public Access の外の taint が1つでもあれば、address を出さずに件数で失敗する。
func trailReadTarget(s ciState, declPath string, values map[string]bpaShown) (*trailTarget, error) {
	if declPath == "" {
		return nil, xerrors.Wrap(errUsage, "security の workload root では -decl が要ります")
	}
	raw, err := readInRoot(declPath)
	if err != nil {
		return nil, xerrors.Wrap(errIdentityDecl, err.Error())
	}
	decl, err := trailDecl(raw)
	if err != nil {
		return nil, err
	}
	if !values[decl.address].Tainted {
		return nil, nil
	}
	outside := 0
	for addr, v := range values {
		if v.Tainted && addr != decl.address && !bpaAddressPattern.MatchString(addr) {
			outside++
		}
	}
	if outside > 0 {
		return nil, xerrors.Wrapf(errIdentityOutside, "%d 件", outside)
	}

	return trailTargetOf(s, decl, values)
}

// trailTargetOf は、taint された trail の state の値から対象を組みます。期待する ARN を、state の組織の管理アカウントの
// ID と宣言の名前・リージョンから別に組み、id がそれと同じであることを求める。provider は次の読み取りで id を ARN として引く。
func trailTargetOf(s ciState, decl trailDeclared, values map[string]bpaShown) (*trailTarget, error) {
	v := values[decl.address].Values
	t := &trailTarget{Address: decl.address, Name: decl.name, Region: decl.region}
	t.Management, _ = values[decl.organization].Values["master_account_id"].(string)
	if !accountID.MatchString(t.Management) || t.Management == s.Account {
		return nil, xerrors.Wrapf(errIdentityState, "%s: 組織の管理アカウントを state から読めません", trailLabel)
	}
	if s.Region != decl.region {
		return nil, xerrors.Wrapf(errIdentityState, "%s: 宣言のリージョンが root のリージョンと違います", trailLabel)
	}
	t.ID, _ = v["id"].(string)
	m := arnPartition.FindStringSubmatch(t.ID)
	if m == nil || t.ID != fmt.Sprintf("arn:%s:cloudtrail:%s:%s:trail/%s", m[1], decl.region, t.Management, decl.name) {
		return nil, xerrors.Wrapf(errIdentityState, "%s: id", trailLabel)
	}
	if arn := v["arn"]; arn != nil && arn != "" {
		t.ARN, _ = arn.(string)
		if t.ARN != t.ID {
			return nil, xerrors.Wrapf(errIdentityState, "%s: arn", trailLabel)
		}
	}
	if v["name"] != decl.name {
		return nil, xerrors.Wrapf(errIdentityState, "%s: name", trailLabel)
	}
	for _, f := range []struct {
		name string
		to   *string
	}{{"s3_bucket_name", &t.Bucket}, {"kms_key_id", &t.Key}, {"cloud_watch_logs_group_arn", &t.LogGroup}, {"cloud_watch_logs_role_arn", &t.Role}} {
		if *f.to, _ = v[f.name].(string); *f.to == "" {
			return nil, xerrors.Wrapf(errIdentityState, "%s: %s", trailLabel, f.name)
		}
	}
	// CloudTrail は Log Group の ARN を log stream の wildcard 付きで返す。
	if !strings.HasSuffix(t.LogGroup, ":*") {
		return nil, xerrors.Wrapf(errIdentityState, "%s: cloud_watch_logs_group_arn", trailLabel)
	}

	return t, nil
}

// trailReady は、describe が state と同じ trail のちょうど1件で、組織・全リージョン・グローバルのイベント・ログの検証が
// 有効で、status が記録中であることです。
func trailReady(describe, status []byte, t trailTarget) error {
	var out struct {
		TrailList []struct {
			Name                       string
			TrailARN                   string
			HomeRegion                 string
			S3BucketName               string
			KmsKeyID                   string `json:"KmsKeyId"`
			CloudWatchLogsLogGroupArn  string
			CloudWatchLogsRoleArn      string
			IsOrganizationTrail        bool
			IsMultiRegionTrail         bool
			IncludeGlobalServiceEvents bool
			LogFileValidationEnabled   bool
		} `json:"trailList"`
	}
	if err := json.Unmarshal(describe, &out); err != nil || len(out.TrailList) != 1 {
		return xerrors.Wrapf(errIdentityAWS, "%s の応答を1件に読めません", trailLabel)
	}
	var st struct {
		IsLogging *bool
	}
	if err := json.Unmarshal(status, &st); err != nil || st.IsLogging == nil {
		return xerrors.Wrapf(errIdentityAWS, "%s の状態の応答を読めません", trailLabel)
	}
	a := out.TrailList[0]
	var wrong []string
	for _, f := range []struct {
		name string
		ok   bool
	}{
		{"名前", a.Name == t.Name},
		{"ARN", a.TrailARN == t.ID},
		{"リージョン", a.HomeRegion == t.Region},
		{"Bucket", a.S3BucketName == t.Bucket},
		{"鍵", a.KmsKeyID == t.Key},
		{"Log Group", a.CloudWatchLogsLogGroupArn == t.LogGroup},
		{"role", a.CloudWatchLogsRoleArn == t.Role},
		{"組織の trail", a.IsOrganizationTrail},
		{"全リージョン", a.IsMultiRegionTrail},
		{"グローバルのイベント", a.IncludeGlobalServiceEvents},
		{"ログの検証", a.LogFileValidationEnabled},
		{"記録中", *st.IsLogging},
	} {
		if !f.ok {
			wrong = append(wrong, f.name)
		}
	}
	if len(wrong) > 0 {
		// 値は公開の面へ出さない。欄の名前だけを出す。
		return xerrors.Wrapf(errIdentityMismatch, "%s: %s", trailLabel, strings.Join(wrong, "・"))
	}

	return nil
}

// trailCheckTarget は、provider と同じ引き方（id を ARN として渡す）で trail を読み、trailReady を確かめます。
func trailCheckTarget(d deps, s ciState, stdout io.Writer) error {
	work, cleanup, err := workdir.Temp("", "tf-local-trail-")
	if err != nil {
		return xerrors.Wrap(err, workDirDetail)
	}
	defer cleanup()
	env := localEnv(d.environ, s.Profile, "AWS_REGION="+s.Region)
	describe, err := identityRunAWS(d, work, env, stepTrailDescribe, map[string][]string{"trailNameList": {s.TrailTarget.ID}})
	if err != nil {
		return err
	}
	status, err := identityRunAWS(d, work, env, stepTrailStatus, map[string]string{"Name": s.TrailTarget.ID})
	if err != nil {
		return err
	}
	if err := trailReady(describe, status, *s.TrailTarget); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s: 同じ実体が在り、記録しています\n", trailLabel)

	return err
}

// trailUntaint は、state が確かめた時のままであることを確かめ直してから、trail の taint を外します。
func trailUntaint(d deps, s ciState, declPath string, stdout io.Writer) error {
	raw, err := bpaTerraform(d, s, stepBPAShow)
	if err != nil {
		return err
	}
	values, err := bpaShowValues(raw)
	if err != nil {
		return err
	}
	now, err := trailReadTarget(s, declPath, values)
	if err != nil {
		return err
	}
	if now == nil || *now != *s.TrailTarget {
		return xerrors.Wrap(errBPAMoved, trailLabel)
	}
	if _, err := bpaTerraform(d, s, stepIdentityUntaint, "TF_CLI_ARGS_untaint=-no-color "+bpaCLIArgs(now.Address)); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s: taint を外しました\n", trailLabel)

	return err
}

// trailVerify は、untaint の後の state で trail が taint されておらず、確かめた実体を指すことと、plan が trail を作り直さない
// ことを確かめます。
func trailVerify(d deps, s ciState, stdout io.Writer) error {
	raw, err := bpaTerraform(d, s, stepBPAShow)
	if err != nil {
		return err
	}
	values, err := bpaShowValues(raw)
	if err != nil {
		return err
	}
	shown, ok := values[s.TrailTarget.Address]
	arn, _ := shown.Values["arn"].(string)
	switch {
	case !ok:
		return xerrors.Wrapf(errIdentityState, "%s が state にありません", trailLabel)
	case shown.Tainted:
		return xerrors.Wrapf(errIdentityState, "%s が taint されたままです", trailLabel)
	case shown.Values["id"] != s.TrailTarget.ID || arn != s.TrailTarget.ARN:
		return xerrors.Wrapf(errIdentityState, "%s: id か arn が確かめた実体と違います", trailLabel)
	}
	plan, err := bpaTerraform(d, s, stepTrailPlan)
	// plan の stream は出力の値を持つので、公開の面へは診断の行だけを出す。
	if werr := appendPrivate(s, plan); werr != nil {
		return xerrors.Join(err, werr)
	}
	if err != nil {
		// 終了コードは err が持つ。起動できないときは無いので、診断の節には出さない。
		if werr := writeLines(stdout, diagReport(readStream(plan), 0)); werr != nil {
			return xerrors.Join(err, werr)
		}

		return xerrors.Join(errTrailPlan, err)
	}
	if err := trailPlanKeeps(plan, s.TrailTarget.Address); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s: taint は無く、plan は作り直しません\n", trailLabel)

	return err
}

// trailPlanKeeps は、plan の `-json` の stream が最後まで読め、address の変更が trailPlanAllowed の中だけであることです。
// ほかの resource の変更は、止まった apply がまだ作っていない分が残るので、種類を見ずに件数だけを change_summary と
// 突き合わせる。欠けた変更の行を「変更が無い」と読まないためである。
func trailPlanKeeps(plan []byte, address string) error {
	stream := readStream(plan)
	if stream.Unparsed > 0 || len(stream.Summaries) != 1 || stream.Summaries[0]["operation"] != "plan" {
		return xerrors.Wrap(errTrailPlan, "plan の stream を最後まで読めません")
	}
	want, err := changeSummary(stream)
	if err != nil {
		return xerrors.Join(errTrailPlan, err)
	}
	var counts trailPlanCounts
	for raw := range bytes.SplitSeq(plan, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		n, err := trailPlanLine(raw, address)
		if err != nil {
			return err
		}
		for i := range counts {
			counts[i] += n[i]
		}
	}
	if counts != want {
		return xerrors.Wrapf(errTrailPlan, "変更の行 %v と change_summary %v の件数が合いません（import・add・change・remove）", counts, want)
	}

	return nil
}

// trailPlanCounts は、plan の変更の件数で、import・add・change・remove の順です。
type trailPlanCounts = [4]int

// trailPlanLine は、stream の1行が address の trail を trailPlanAllowed の外で変えないことを確かめ、その行の変更の件数を
// 返します。変更の行でなければ、どの件数も0です。
func trailPlanLine(raw []byte, address string) (trailPlanCounts, error) {
	var (
		n trailPlanCounts
		l struct {
			Type   string `json:"type"`
			Change struct {
				Resource struct {
					Addr string `json:"addr"`
				} `json:"resource"`
				Previous struct {
					Addr string `json:"addr"`
				} `json:"previous_resource"`
				Action    string          `json:"action"`
				Importing json.RawMessage `json:"importing"`
			} `json:"change"`
		}
	)
	if err := json.Unmarshal(raw, &l); err != nil {
		return n, xerrors.Wrap(errTrailPlan, "plan の stream の行を読めません")
	}
	if l.Type != "planned_change" {
		return n, nil
	}
	if l.Change.Resource.Addr == "" {
		return n, xerrors.Wrap(errTrailPlan, "address の無い変更があります")
	}
	if (l.Change.Resource.Addr == address || l.Change.Previous.Addr == address) && !slices.Contains(trailPlanAllowed, l.Change.Action) {
		return n, xerrors.Wrapf(errTrailPlan, "plan が%sを作り直すか、消すか、管理から外します", trailLabel)
	}
	if len(l.Change.Importing) > 0 && string(l.Change.Importing) != "null" {
		n[0]++
	}
	switch l.Change.Action {
	case "create":
		n[1]++
	case "update":
		n[2]++
	case "delete":
		n[3]++
	case "replace":
		n[1]++
		n[3]++
	case "noop", "move", "import", "read", "remove":
	default:
		return n, xerrors.Wrap(errTrailPlan, "知らない操作の変更があります")
	}

	return n, nil
}
