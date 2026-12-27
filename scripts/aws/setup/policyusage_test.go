package main

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/xerrors"
)

const (
	puGroup     = "tabp-security-sec-cloudtrail-logs"
	puDescribe  = "logs describe-log-groups --log-group-name-prefix " + puGroup
	puMetric    = "cloudwatch get-metric-statistics"
	puCoverage  = "logs get-query-results --query-id q-coverage"
	puUsage     = "logs get-query-results --query-id q-usage"
	puRole      = "arn:aws:iam::" + ec2Member + ":role/app"
	puStatsJSON = `"statistics":{"recordsMatched":1.0,"recordsScanned":2.0,"bytesScanned":1500000000.0}`
)

// puReport は、puWorld の調べの出力の全文。
const puReport = "# env security のアカウントが受けた、拒む予定の Action の事象（組織の trail の記録）\n" +
	"# 期間: 2026-11-24T00:00:00Z から 2026-11-26T00:00:00Z まで（2日）\n" +
	"# リージョン: ap-northeast-1\n" +
	"# 走査の見積もり: 約 3.0 GB（期間に取り込んだ量 × 検索 2 回）。料金は走査した量に掛かる\n" +
	"# 走査した量: 3.0 GB\n" +
	"# 1. 読めた範囲（事象が在ることは、その日の記録が欠けていない証拠ではない）\n" +
	"✅ ap-northeast-1: 期間のどの日にも事象が在る\n" +
	"# 2. 使われ方（読めた範囲についてだけ言う）\n" +
	"ec2:RunInstances: 一致 3 件\n" +
	"  ap-northeast-1 " + puRole + " RunInstances: 3 件（うちエラー 2、SCP の明示の拒否 1、RCP の明示の拒否 0）、最後 2026-11-25T01:02:03Z\n" +
	"# 3. 判断できないもの\n" +
	"  データイベント（S3 の GetObject など）: 組織の trail が記録しない\n" +
	"  256 KB を超える事象: CloudTrail が CloudWatch Logs へ送らない\n" +
	"  eventSource と eventName が Action の名前と違うもの: ACTIONS に <service>:<Action>=<eventSource>/<eventName> で渡す。対応が2つ以上在れば、分けて起動する\n" +
	"  ほかの API に伴って評価される Action（iam:PassRole など）: その名前の事象が無いので、一致は 0 件になる\n" +
	"  文の Condition・Resource・NotAction: 評価しない。件数には、拒否の文に当たらない事象と、SCP が掛からない service-linked role の事象も入る\n" +
	"  拒否の件数: 拒否の文言を errorMessage に出さないサービスが在るので、0件は、拒まれていない証拠ではない\n"

var puNow = time.Date(2026, 11, 26, 5, 6, 7, 0, time.UTC)

// puOptions は、期間が 2026-11-24 から 2026-11-26 の 00:00 UTC（丸2日）で、ec2 の Action を1つ調べる引数。
func puOptions() options {
	o := ec2Options()
	o.orgProfile = ec2OrgProfile
	o.actions, o.days, o.until, o.regions, o.maxGB = "ec2:RunInstances", "2", "2026-11-26T00:00:00Z", testRegion, "10"
	o.now = func() time.Time { return puNow }
	o.sleep = func(time.Duration) {}

	return o
}

func puFields(kv ...string) string {
	parts := make([]string, 0, len(kv)/2)
	for i := 0; i < len(kv); i += 2 {
		parts = append(parts, fmt.Sprintf(`{"field":%q,"value":%q}`, kv[i], kv[i+1]))
	}

	return "[" + strings.Join(parts, ",") + "]"
}

func puResults(rows ...string) awsResult {
	return ok(`{"status":"Complete","results":[` + strings.Join(rows, ",") + `],` + puStatsJSON + `}`)
}

func puDay(region, day, source string) string {
	return puFields("awsRegion", region, "day", day+" 00:00:00.000", "events", "7", "source0", source)
}

func puRow(kv ...string) string {
	row := map[string]string{"eventSource": "ec2.amazonaws.com", "eventName": "RunInstances", "awsRegion": testRegion, "placed": ec2Member,
		"principal": puRole, "events": "3", "errors": "2", "scpDenied": "1", "rcpDenied": "0", "last": "2026-11-25 01:02:03.456"}
	for i := 0; i < len(kv); i += 2 {
		row[kv[i]] = kv[i+1]
	}

	flat := make([]string, 0, 2*len(row))
	for _, k := range keysOf(row) {
		flat = append(flat, k, row[k])
	}

	return puFields(flat...)
}

func puStart(t *testing.T, o options, query func(policyUsageInput) string) string {
	t.Helper()

	in, err := parsePolicyUsageInput(o)
	require.NoError(t, err)

	in.account = ec2Member

	return strings.Join([]string{"logs", "start-query", "--log-group-name", puGroup, "--start-time", strconv.FormatInt(in.start.Unix(), 10),
		"--end-time", strconv.FormatInt(in.end.Unix()-1, 10), "--query-string", query(in)}, " ")
}

func puWorld(t *testing.T, o options) map[string]awsResult {
	t.Helper()

	return map[string]awsResult{
		strings.Join(ec2OrgArgs, " "):      ok(ec2OrgAccounts),
		strings.Join(ec2CallerArgs, " "):   ok(ec2SecurityCaller),
		puDescribe:                         ok(`{"logGroups":[{"logGroupName":"` + puGroup + `","creationTime":1764547200000,"retentionInDays":365}]}`),
		puMetric:                           ok(`{"Datapoints":[{"Timestamp":"2026-11-24T00:00:00Z","Sum":1000000000.0},{"Timestamp":"2026-11-25T00:00:00Z","Sum":500000000.0}]}`),
		puStart(t, o, policyCoverageQuery): ok(`{"queryId":"q-coverage"}`),
		puStart(t, o, policyUsageQuery):    ok(`{"queryId":"q-usage"}`),
		puCoverage:                         puResults(puDay(testRegion, "2026-11-24", "0"), puDay(testRegion, "2026-11-25", "4")),
		puUsage:                            puResults(puRow()),
	}
}

func runPolicyUsage(t *testing.T, o options, world map[string]awsResult) (string, *fakeAWS, error) {
	t.Helper()

	f := newFakeAWS(t, world)
	c := namedClient(f, startQueryRead)
	o.orgAWS = &client{aws: f.fn(), region: testRegion, profile: o.orgProfile}

	var out bytes.Buffer

	err := checkPolicyUsage(o, c, &out, testOrg(t))

	return out.String(), f, err
}

type puBrokenWriter struct{}

func (puBrokenWriter) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

func puRan(f *fakeAWS, name string) int {
	n := 0

	for _, o := range f.ops() {
		if o == name {
			n++
		}
	}

	return n
}

func Test_parsePolicyActions(t *testing.T) {
	t.Parallel()

	got, err := parsePolicyActions("ec2:RunInstances,cloudwatch:PutMetricAlarm=monitoring.amazonaws.com/PutMetricAlarm")
	require.NoError(t, err)
	assert.Equal(t, []policyAction{
		{"ec2:RunInstances", "ec2.amazonaws.com", "RunInstances"},
		{"cloudwatch:PutMetricAlarm", "monitoring.amazonaws.com", "PutMetricAlarm"},
	}, got)

	for name, s := range map[string]string{
		"空":                   "",
		"空の要素":                "ec2:RunInstances,",
		"wildcard の Action":   "ec2:Run*",
		"全部の Action":          "*",
		"空白":                  "ec2:RunInstances, ec2:StopInstances",
		"引用符":                 `ec2:Run"Instances`,
		"eventName の無い対応":     "ec2:RunInstances=ec2.amazonaws.com",
		"AWS でない eventSource": "ec2:RunInstances=example.com/RunInstances",
		"同じ Action が2つ":       "ec2:RunInstances,ec2:RunInstances",
	} {
		t.Run(name+"なら errUsage", func(t *testing.T) {
			t.Parallel()

			_, err := parsePolicyActions(s)
			require.ErrorIs(t, err, errUsage)
		})
	}
}

func Test_policyAction_matches(t *testing.T) {
	t.Parallel()

	a := policyAction{"lambda:GetFunction", "lambda.amazonaws.com", "GetFunction"}

	assert.True(t, a.matches("lambda.amazonaws.com", "GetFunction"))
	assert.True(t, a.matches("lambda.amazonaws.com", "GetFunction20150331"))
	assert.True(t, a.matches("lambda.amazonaws.com", "GetFunction20150331v2"))
	assert.False(t, a.matches("lambda.amazonaws.com", "GetFunctionConfiguration20150331v2"), "別の Action の頭が同じでも当てない")
	assert.False(t, a.matches("lambda.amazonaws.com", "XGetFunction"))
	assert.False(t, a.matches("ec2.amazonaws.com", "GetFunction"))
}

func Test_parsePolicyUsageInput(t *testing.T) {
	t.Parallel()

	t.Run("省いた値は、直近90日、使うリージョン、見積もりだけになる", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		o.days, o.until, o.regions, o.maxGB = "", "", "", ""
		in, err := parsePolicyUsageInput(o)

		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 11, 26, 5, 6, 0, 0, time.UTC), in.end)
		assert.Equal(t, 90*24*time.Hour, in.end.Sub(in.start))
		assert.Equal(t, []string{testRegion, "us-east-1"}, in.regions)
		assert.Zero(t, in.maxGB)
	})

	t.Run("上限の365日と、重なったリージョンを受ける", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		o.days, o.regions, o.maxGB = "365", "us-east-1,"+testRegion+",us-east-1", "0.5"
		in, err := parsePolicyUsageInput(o)

		require.NoError(t, err)
		assert.Equal(t, 365*24*time.Hour, in.end.Sub(in.start))
		assert.Equal(t, []string{testRegion, "us-east-1"}, in.regions)
		assert.InDelta(t, 0.5, in.maxGB, 0)
	})

	for name, mutate := range map[string]func(*options){
		"Action が無い":     func(o *options) { o.actions = "" },
		"日数が 0":          func(o *options) { o.days = "0" },
		"日数が上限の次":        func(o *options) { o.days = "366" },
		"日数が数でない":        func(o *options) { o.days = "x" },
		"終わりが先の時刻":       func(o *options) { o.until = "2026-11-26T05:06:08Z" },
		"終わりが UTC の形でない": func(o *options) { o.until = "2026-11-26T00:00:00+09:00" },
		"リージョンの形でない":     func(o *options) { o.regions = `us-east-1"] or true` },
		"空のリージョン":        func(o *options) { o.regions = "us-east-1," },
		"量が 0":           func(o *options) { o.maxGB = "0" },
		"量が負":            func(o *options) { o.maxGB = "-1" },
		"量が NaN":         func(o *options) { o.maxGB = "NaN" },
		"量が Inf":         func(o *options) { o.maxGB = "Inf" },
		"量が数でない":         func(o *options) { o.maxGB = "10GB" },
	} {
		t.Run(name+"なら errUsage", func(t *testing.T) {
			t.Parallel()

			o := puOptions()
			mutate(&o)
			_, err := parsePolicyUsageInput(o)
			require.ErrorIs(t, err, errUsage)
		})
	}
}

func puQueryInput() policyUsageInput {
	return policyUsageInput{account: ec2Member, regions: []string{"ap-northeast-1", "us-east-1"}, actions: []policyAction{
		{"ec2:RunInstances", "ec2.amazonaws.com", "RunInstances"}, {"ec2:StopInstances", "ec2.amazonaws.com", "StopInstances"}, {"iam:CreateUser", "iam.amazonaws.com", "CreateUser"},
	}}
}

func Test_quotedList(t *testing.T) {
	t.Parallel()

	assert.Equal(t, `["a"]`, quotedList([]string{"a"}))
	assert.Equal(t, `["a", "b"]`, quotedList([]string{"a", "b"}))
}

func Test_policySources(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"ec2.amazonaws.com", "iam.amazonaws.com"}, policySources(puQueryInput()), "同じ eventSource は1つにし、渡した順を保つ")
}

func Test_policyCoverageQuery(t *testing.T) {
	t.Parallel()

	assert.Equal(t, `filter recipientAccountId = "`+ec2Member+`" and awsRegion in ["ap-northeast-1", "us-east-1"]`+
		` | fields strcontains(concat("|", eventSource), "|ec2.amazonaws.com") as s0, strcontains(concat("|", eventSource), "|iam.amazonaws.com") as s1`+
		` | stats count(*) as events, sum(s0) as source0, sum(s1) as source1 by awsRegion, bin(1d) as day | limit 10000`,
		policyCoverageQuery(puQueryInput()))
}

func Test_policyUsageQuery(t *testing.T) {
	t.Parallel()

	assert.Equal(t, `filter (awsRegion in ["ap-northeast-1", "us-east-1"] or not ispresent(awsRegion)) and (recipientAccountId = "`+ec2Member+`" or not ispresent(recipientAccountId))`+
		` and ((eventSource = "ec2.amazonaws.com" and eventName like /^RunInstances([0-9]{8}(v[0-9]+)?)?$/)`+
		` or (eventSource = "ec2.amazonaws.com" and eventName like /^StopInstances([0-9]{8}(v[0-9]+)?)?$/)`+
		` or (eventSource = "iam.amazonaws.com" and eventName like /^CreateUser([0-9]{8}(v[0-9]+)?)?$/)`+
		` or ((not ispresent(awsRegion) or not ispresent(eventSource) or not ispresent(eventName)) and (eventSource in ["ec2.amazonaws.com", "iam.amazonaws.com"] or not ispresent(eventSource)) and @message like /"eventVersion"/))`+
		` | fields coalesce(userIdentity.sessionContext.sessionIssuer.arn, userIdentity.invokedBy, userIdentity.arn, userIdentity.type, "-") as principal,`+
		` coalesce(recipientAccountId, "-") as placed,`+
		` strcontains(errorMessage, "explicit deny in a service control policy") as scp, strcontains(errorMessage, "explicit deny in a resource control policy") as rcp`+
		` | stats count(*) as events, count(errorCode) as errors, sum(scp) as scpDenied, sum(rcp) as rcpDenied, max(@timestamp) as last by eventSource, eventName, awsRegion, placed, principal`+
		` | limit 10000`, policyUsageQuery(puQueryInput()))
}

func Test_policyRow_count(t *testing.T) {
	t.Parallel()

	for v, want := range map[string]int{"0": 0, "3": 3, "3.0": 3, "1.2E3": 1200, "": 0} {
		n, err := policyRow{"n": v}.count("n")
		require.NoError(t, err, v)
		assert.Equal(t, want, n, v)
	}

	n, err := policyRow{}.count("n")
	require.NoError(t, err)
	assert.Zero(t, n, "合計する値が無い欄は返らない")

	for _, v := range []string{"-1", "1.5", "x", "NaN", "+Inf"} {
		_, err := policyRow{"n": v}.count("n")
		require.ErrorIs(t, err, errAWSResponse, v)
	}
}

func Test_policyRow_events(t *testing.T) {
	t.Parallel()

	n, err := policyRow{"events": "1"}.events()
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	for name, row := range map[string]policyRow{"欄が無い": {}, "0件": {"events": "0"}, "読めない": {"events": "x"}} {
		_, err := row.events()
		require.ErrorIs(t, err, errAWSResponse, name)
	}
}

func Test_policyUsageRegions(t *testing.T) {
	t.Parallel()

	o := puOptions()
	o.regions = ""
	got, err := policyUsageRegions(o)
	require.NoError(t, err)
	assert.Equal(t, []string{testRegion, "us-east-1"}, got)

	o.region = "us-east-1"
	got, err = policyUsageRegions(o)
	require.NoError(t, err)
	assert.Equal(t, []string{"us-east-1"}, got, "使うリージョンが us-east-1 なら1つだけ")

	o.regions = "us-gov-west-1"
	got, err = policyUsageRegions(o)
	require.NoError(t, err)
	assert.Equal(t, []string{"us-gov-west-1"}, got)

	o.regions = "us-east-1 "
	_, err = policyUsageRegions(o)
	require.ErrorIs(t, err, errUsage)
}

func Test_policyUsageReadable(t *testing.T) {
	t.Parallel()

	created := time.UnixMilli(1764547200000).UTC()

	for name, tc := range map[string]struct {
		group string
		want  time.Time
	}{
		"保持の期限が無ければ、作った時刻":         {`"creationTime":1764547200000`, created},
		"保持の始まりが作った時刻より前なら、作った時刻":  {`"creationTime":1764547200000,"retentionInDays":3653`, created},
		"保持の始まりが作った時刻より後なら、保持の始まり": {`"creationTime":1764547200000,"retentionInDays":30`, puNow.Add(-30 * 24 * time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// 名前の頭が同じ別の Log Group を先に置く。
			f := newFakeAWS(t, map[string]awsResult{puDescribe: ok(`{"logGroups":[{"logGroupName":"` + puGroup + `-old","creationTime":1},{"logGroupName":"` + puGroup + `",` + tc.group + `}]}`)})
			got, err := policyUsageReadable(testClient(f), puGroup, puNow)

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func Test_policyUsageEstimate(t *testing.T) {
	t.Parallel()

	in, err := parsePolicyUsageInput(puOptions())
	require.NoError(t, err)

	f := newFakeAWS(t, map[string]awsResult{puMetric: ok(`{"Datapoints":[{"Timestamp":"2026-11-24T00:00:00Z","Sum":1000000000.0},{"Timestamp":"2026-11-25T00:00:00Z","Sum":250000000.0}]}`)})
	got, err := policyUsageEstimate(testClient(f), puGroup, in)

	require.NoError(t, err)
	assert.InDelta(t, 2.5, got, 1e-9, "点の合計に、検索の数を掛ける")
	assert.Equal(t, []string{puMetric + " --namespace AWS/Logs --metric-name IncomingBytes --dimensions Name=LogGroupName,Value=" + puGroup +
		" --start-time 2026-11-24T00:00:00Z --end-time 2026-11-26T00:00:00Z --period 86400 --statistics Sum"}, f.joined())
}

func Test_readPolicyQuery(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, body string) (policyQueryResult, bool, error) {
		t.Helper()

		return readPolicyQuery(testClient(newFakeAWS(t, map[string]awsResult{puUsage: ok(body)})), "q-usage")
	}

	for _, status := range []string{"Scheduled", "Running", "Unknown"} {
		_, done, err := read(t, `{"status":"`+status+`","results":[]}`)
		require.NoError(t, err, status)
		assert.False(t, done, status)
	}

	for _, status := range []string{"Failed", "Cancelled", "Timeout", ""} {
		_, _, err := read(t, `{"status":"`+status+`","results":[],`+puStatsJSON+`}`)
		require.ErrorIs(t, err, errAWSResponse, "待ち続けずに落とす: "+status)
	}

	res, done, err := read(t, `{"status":"Complete","results":[`+puFields("a", "1", "b", "2")+`],`+puStatsJSON+`}`)
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, policyQueryResult{rows: []policyRow{{"a": "1", "b": "2"}}, scanned: 1.5e9}, res)

	for _, body := range []string{`{"status":"Complete",` + puStatsJSON + `}`, `{"status":"Complete","results":null,` + puStatsJSON + `}`} {
		_, _, err := read(t, body)
		require.ErrorIs(t, err, errAWSResponse, "結果の欄が無い応答を0件と読まない")
	}

	_, done, err = read(t, `{"status":"Complete","results":[],"statistics":{}}`)
	require.ErrorIs(t, err, errAWSResponse)
	assert.False(t, done)
}

func Test_policyCoverage_add(t *testing.T) {
	t.Parallel()

	in := puQueryInput()
	c := policyCoverage{days: map[string]map[string]bool{}, seen: map[string]int{}}

	require.NoError(t, c.add(in, policyRow{"awsRegion": "us-east-1", "day": "2026-11-25 00:00:00.000", "events": "9", "source0": "2", "source1": "3"}))
	require.NoError(t, c.add(in, policyRow{"awsRegion": "us-east-1", "day": "2026-11-24 00:00:00.000", "events": "1", "source0": "1"}))
	assert.Equal(t, policyCoverage{
		days: map[string]map[string]bool{"us-east-1": {"2026-11-24": true, "2026-11-25": true}},
		seen: map[string]int{"ec2.amazonaws.com": 3, "iam.amazonaws.com": 3},
	}, c)
}

func Test_policyMissingDays(t *testing.T) {
	t.Parallel()

	at := func(day, hour int) time.Time { return time.Date(2026, 11, day, hour, 0, 0, 0, time.UTC) }

	assert.Equal(t, []string{"2026-11-20", "2026-11-22"},
		policyMissingDays(policyUsageInput{start: at(20, 0), end: at(23, 0)}, map[string]bool{"2026-11-21": true}), "終わりの時刻の日は、期間に掛からない")
	assert.Equal(t, []string{"2026-11-20", "2026-11-21", "2026-11-22", "2026-11-23"},
		policyMissingDays(policyUsageInput{start: at(20, 1), end: at(23, 1)}, nil), "端の、丸1日でない日も数える")
}

func Test_policyUse_add(t *testing.T) {
	t.Parallel()

	var u policyUse

	u.add(ec2Member, "a", 2)
	u.add("-", "b", 3)
	assert.Equal(t, policyUse{lines: []string{"a"}, total: 2, unplaced: 3}, u)
}

func Test_policyUses(t *testing.T) {
	t.Parallel()

	in := policyUsageInput{account: ec2Member, actions: []policyAction{
		{"s3:PutLifecycleConfiguration", "s3.amazonaws.com", "PutBucketLifecycle"}, {"s3:PutBucketLifecycle", "s3.amazonaws.com", "PutBucketLifecycle"}, {"s3:DeleteBucket", "s3.amazonaws.com", "DeleteBucket"},
	}}
	row := policyRow{"eventSource": "s3.amazonaws.com", "eventName": "PutBucketLifecycle", "awsRegion": "us-east-1", "placed": ec2Member, "principal": "p", "events": "2", "last": "2026-11-25 01:02:03.456"}

	broken := func(name string) policyRow {
		r := maps.Clone(row)
		delete(r, name)

		return r
	}

	got, unclassified, err := policyUses(in, []policyRow{row, broken("awsRegion"), broken("eventSource"), broken("eventName")})

	require.NoError(t, err)
	assert.Equal(t, 6, unclassified, "欄の欠けた事象は、当たらない行ではなく、分けられない事象に数える")
	assert.Equal(t, 2, got["s3:PutLifecycleConfiguration"].total)
	assert.Equal(t, 2, got["s3:PutBucketLifecycle"].total, "同じ事象に当たる後ろの Action を0件にしない")
	assert.Equal(t, &policyUse{}, got["s3:DeleteBucket"])
}

func Test_judgePolicyCoverage(t *testing.T) {
	t.Parallel()

	o := puOptions()
	o.regions = testRegion + ",us-east-1"
	in, err := parsePolicyUsageInput(o)
	require.NoError(t, err)

	row := func(region, day, source string) policyRow {
		return policyRow{"awsRegion": region, "day": day + " 00:00:00.000", "events": "1", "source0": source}
	}

	var out bytes.Buffer

	r := newReport(&out, "x")
	seen, err := judgePolicyCoverage(r, &out, in, []policyRow{row(testRegion, "2026-11-24", "2"), row(testRegion, "2026-11-25", "0"), row("us-east-1", "2026-11-25", "3")})

	require.NoError(t, err)
	require.ErrorIs(t, r.result(), errNG)
	assert.Equal(t, map[string]int{"ec2.amazonaws.com": 5}, seen, "リージョンと日にまたがって足す")
	assert.Contains(t, out.String(), "✅ "+testRegion+": ")
	assert.Contains(t, out.String(), "❌ us-east-1: 事象の無い日が 1 日在る（2026-11-24）", "片方のリージョンの日で、もう片方の欠けを隠さない")
}

func Test_printPolicyUsage(t *testing.T) {
	t.Parallel()

	in := puQueryInput()

	var out bytes.Buffer

	r := newReport(&out, "x")
	base := policyRow{"eventSource": "ec2.amazonaws.com", "eventName": "StopInstances", "awsRegion": "us-east-1", "placed": ec2Member, "principal": "b", "events": "2", "last": "2026-11-25 01:02:03.456"}
	other := maps.Clone(base)
	other["principal"], other["events"] = "a", "5"

	r.check(true, "読めた範囲")
	require.NoError(t, printPolicyUsage(r, &out, in, map[string]int{"ec2.amazonaws.com": 9}, []policyRow{base, other}))
	require.NoError(t, r.result())
	assert.Contains(t, out.String(), "ec2:RunInstances: 一致 0 件\nec2:StopInstances: 一致 7 件\n  us-east-1 a StopInstances: 5 件")
	assert.Contains(t, out.String(), "\n  us-east-1 b StopInstances: 2 件")
	assert.NotContains(t, out.String(), "iam:CreateUser: 一致")

	var counted bytes.Buffer

	require.NoError(t, printPolicyUsage(r, &counted, in, map[string]int{}, []policyRow{base}))
	assert.Contains(t, counted.String(), "ec2:StopInstances: 一致 2 件", "一致が在れば、判断できないものに入れない")
	assert.Contains(t, out.String(), "  iam:CreateUser: iam.amazonaws.com の事象が期間に1件も無く")
}

func Test_policyUsageLine(t *testing.T) {
	t.Parallel()

	row := policyRow{"eventName": "RunInstances", "awsRegion": "us-east-1", "principal": "p", "events": "4", "errors": "3", "scpDenied": "2", "rcpDenied": "1", "last": "2026-11-25 01:02:03.456"}
	line, n, err := policyUsageLine(row)

	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Equal(t, "us-east-1 p RunInstances: 4 件（うちエラー 3、SCP の明示の拒否 2、RCP の明示の拒否 1）、最後 2026-11-25T01:02:03Z", line)
}

func Test_policyUsageAccount(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, env, accounts, caller string) (string, *fakeAWS, error) {
		t.Helper()

		f := newFakeAWS(t, map[string]awsResult{strings.Join(ec2OrgArgs, " "): ok(`{"Accounts":[` + accounts + `]}`), strings.Join(ec2CallerArgs, " "): ok(caller)})
		o := puOptions()
		o.env = env
		o.orgAWS = &client{aws: f.fn(), region: testRegion, profile: o.orgProfile}
		id, err := policyUsageAccount(o, testClient(f), testOrg(t))

		return id, f, err
	}

	const (
		security = `{"Id":"` + ec2Member + `","Name":"tabp-security","State":"ACTIVE"}`
		archive  = `{"Id":"` + ec2Mgmt + `","Name":"tabp-log-archive","State":"ACTIVE"}`
	)

	id, _, err := run(t, "log-archive", security+","+archive, ec2SecurityCaller)
	require.NoError(t, err)
	assert.Equal(t, ec2Mgmt, id, "資格情報の security ではなく、調べる env のアカウントを返す")

	_, _, err = run(t, "log-archive", security+","+archive, `{"Account":"`+ec2Mgmt+`"}`)
	require.ErrorIs(t, err, errPrecondition, "調べる env の資格情報では、組織の trail を読めない")

	_, f, err := run(t, "nope", security, ec2SecurityCaller)
	require.ErrorIs(t, err, errPrecondition)
	assert.Empty(t, f.ops(), "対応表に無い env では aws を起動しない")

	_, _, err = run(t, "log-archive", security, ec2SecurityCaller)
	require.ErrorIs(t, err, errPrecondition, "調べる env のアカウントが組織に無い")

	_, _, err = run(t, "log-archive", security+`,{"Id":"x","Name":"tabp-log-archive","State":"ACTIVE"}`, ec2SecurityCaller)
	require.ErrorIs(t, err, errAWSResponse, "調べる env の ID を読めなければ、検索の文に入れない")

	_, _, err = run(t, "log-archive", archive, ec2SecurityCaller)
	require.ErrorIs(t, err, errPrecondition, "security のアカウントが組織に無い")
}

func Test_checkPolicyUsage(t *testing.T) {
	t.Parallel()

	t.Run("読めた範囲・使われ方・判断できないものを分けて出し、一致で終わる", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		out, f, err := runPolicyUsage(t, o, puWorld(t, o))

		require.NoError(t, err)
		assert.Equal(t, puReport, out)
		assert.Empty(t, f.writes())
	})

	t.Run("サービスの事象は在って一致が無ければ 0 件と言い、サービスの事象も無ければ判断できないものに分ける", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		w := puWorld(t, o)
		w[puUsage] = puResults()
		out, _, err := runPolicyUsage(t, o, w)

		require.NoError(t, err)
		assert.Contains(t, out, "ec2:RunInstances: 一致 0 件\n")

		w = puWorld(t, o)
		w[puUsage] = puResults()
		w[puCoverage] = puResults(puDay(testRegion, "2026-11-24", "0"), puDay(testRegion, "2026-11-25", "0"))
		out, _, err = runPolicyUsage(t, o, w)

		require.NoError(t, err)
		assert.NotContains(t, out, "一致 0 件")
		assert.Contains(t, out, "# 3. 判断できないもの\n  ec2:RunInstances: ec2.amazonaws.com の事象が期間に1件も無く")
	})

	for name, tc := range map[string]struct {
		mutate func(*options)
		world  func(map[string]awsResult)
		want   string
	}{
		"走査してよい量を渡さなければ、見積もりだけを出す": {func(o *options) { o.maxGB = "" }, nil, "約 3.0 GB（期間に取り込んだ量 × 検索 2 回）。料金は走査した量に掛かる\n❌ まだ調べていない。この量を走査してよければ、MAX_GB に 3 以上を渡して起動し直す"},
		"走査してよい量が見積もりに足りなければ、始めない": {func(o *options) { o.maxGB = "2.9" }, nil, "❌ まだ調べていない。"},
		"保持の始まりが期間の始まりより後なら、始めない": {nil, func(w map[string]awsResult) {
			w[puDescribe] = ok(`{"logGroups":[{"logGroupName":"` + puGroup + `","creationTime":1764547200000,"retentionInDays":1}]}`)
		}, "が読めるのは 2026-11-25T05:06:07Z からで"},
		"Log Group を作ったのが期間の始まりより後なら、始めない": {nil, func(w map[string]awsResult) {
			w[puDescribe] = ok(`{"logGroups":[{"logGroupName":"` + puGroup + `","creationTime":1795478400001}]}`)
		}, "期間の始まりを覆わない"},
	} {
		t.Run(name+"（NG）", func(t *testing.T) {
			t.Parallel()

			o := puOptions()
			w := puWorld(t, o)
			if tc.mutate != nil {
				tc.mutate(&o)
			}
			if tc.world != nil {
				tc.world(w)
			}
			out, f, err := runPolicyUsage(t, o, w)

			require.ErrorIs(t, err, errNG)
			assert.Contains(t, out, tc.want)
			assert.Zero(t, puRan(f, startQueryRead), "検索を始めない")
		})
	}

	t.Run("1回目の検索が見積もりより多く走査し、2回目で上限を超えるなら、2回目を始めない（NG）", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		o.maxGB = "3"
		w := puWorld(t, o)
		w[puCoverage] = ok(strings.Replace(string(w[puCoverage].stdout), "1500000000.0", "1500000001.0", 1))
		out, f, err := runPolicyUsage(t, o, w)

		require.ErrorIs(t, err, errNG)
		assert.Contains(t, out, "2回目を始めずに止めた。MAX_GB に 4 以上を渡して起動し直す")
		assert.Equal(t, 1, puRan(f, startQueryRead))
	})

	t.Run("見積もりとちょうど同じ量なら始める", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		o.maxGB = "3"
		_, f, err := runPolicyUsage(t, o, puWorld(t, o))

		require.NoError(t, err)
		assert.Equal(t, policyUsageQueries, puRan(f, startQueryRead), "見積もりが掛けた数だけ走らせる")
	})

	for name, tc := range map[string]struct {
		key  string
		resp awsResult
		want string
	}{
		"期間の中の日が欠ける":           {puCoverage, puResults(puDay(testRegion, "2026-11-24", "1")), "❌ " + testRegion + ": 事象の無い日が 1 日在る（2026-11-25）"},
		"事象が1件も無い":             {puCoverage, puResults(), "❌ " + testRegion + ": 期間に事象が1件も無い"},
		"操作の欄を読めない事象が在る":       {puUsage, puResults(puRow("eventName", "")), "❌ リージョンか操作の欄を読めない事象が 3 件在り"},
		"受けたアカウントの欄を読めない事象が在る": {puUsage, puResults(puRow("placed", "-")), "❌ ec2:RunInstances: 受けたアカウントの欄を読めない事象が 3 件在り"},
	} {
		t.Run(name+"なら NG", func(t *testing.T) {
			t.Parallel()

			o := puOptions()
			w := puWorld(t, o)
			w[tc.key] = tc.resp
			out, _, err := runPolicyUsage(t, o, w)

			require.ErrorIs(t, err, errNG)
			assert.Contains(t, out, tc.want)
		})
	}

	for name, tc := range map[string]struct {
		key  string
		resp string
		want error
	}{
		"資格情報が security でない": {strings.Join(ec2CallerArgs, " "), `{"Account":"` + ec2Mgmt + `"}`, errPrecondition},
		"env のアカウントが組織に無い":   {strings.Join(ec2OrgArgs, " "), `{"Accounts":[{"Id":"` + ec2Mgmt + `","Name":"mgmt","State":"ACTIVE"}]}`, errPrecondition},
		"資格情報の ID を読めない":     {strings.Join(ec2CallerArgs, " "), `{}`, errAWSResponse},
		"Log Group が無い":      {puDescribe, `{"logGroups":[{"logGroupName":"` + puGroup + `-2","creationTime":1}]}`, errPrecondition},
		"作った時刻が無い":           {puDescribe, `{"logGroups":[{"logGroupName":"` + puGroup + `"}]}`, errAWSResponse},
		"取り込んだ量の点が無い":        {puMetric, `{"Datapoints":[]}`, errPrecondition},
		"取り込んだ量の点が日の数に足りない":  {puMetric, `{"Datapoints":[{"Timestamp":"2026-11-24T00:00:00Z","Sum":1}]}`, errPrecondition},
		"取り込んだ量の同じ日の点が重なる":   {puMetric, `{"Datapoints":[{"Timestamp":"2026-11-24T00:00:00Z","Sum":1},{"Timestamp":"2026-11-24T00:00:00Z","Sum":1}]}`, errPrecondition},
		"取り込んだ量の点に時刻が無い":     {puMetric, `{"Datapoints":[{"Sum":1},{"Sum":1}]}`, errAWSResponse},
		"取り込んだ量が 0":          {puMetric, `{"Datapoints":[{"Timestamp":"2026-11-24T00:00:00Z","Sum":0},{"Timestamp":"2026-11-25T00:00:00Z","Sum":0}]}`, errPrecondition},
		"取り込んだ量の点に値が無い":      {puMetric, `{"Datapoints":[{"Timestamp":"2026-11-24T00:00:00Z"},{"Timestamp":"2026-11-25T00:00:00Z"}]}`, errAWSResponse},
		"検索が Failed":         {puUsage, `{"status":"Failed","results":[],` + puStatsJSON + `}`, errAWSResponse},
		"検索が Cancelled":      {puUsage, `{"status":"Cancelled","results":[],` + puStatsJSON + `}`, errAWSResponse},
		"検索が Timeout":        {puCoverage, `{"status":"Timeout","results":[],` + puStatsJSON + `}`, errAWSResponse},
		"状態が無い":              {puCoverage, `{"results":[]}`, errAWSResponse},
		"走査した量が無い":           {puCoverage, `{"status":"Complete","results":[]}`, errAWSResponse},
		"続きの行が在る":            {puUsage, `{"status":"Complete","results":[],"nextToken":"t",` + puStatsJSON + `}`, errAWSResponse},
		"読めた範囲の日を読めない":       {puCoverage, string(puResults(puFields("awsRegion", testRegion, "events", "1")).stdout), errAWSResponse},
		"頼んでいないリージョンの行":      {puCoverage, string(puResults(puDay("eu-west-1", "2026-11-24", "0")).stdout), errAWSResponse},
		"件数の無い日":             {puCoverage, string(puResults(puFields("awsRegion", testRegion, "day", "2026-11-24 00:00:00.000")).stdout), errAWSResponse},
		"サービスの件数を読めない":       {puCoverage, string(puResults(puDay(testRegion, "2026-11-24", "x")).stdout), errAWSResponse},
		"頼んでいない Action の行":   {puUsage, string(puResults(puRow("eventName", "StopInstances")).stdout), errAWSResponse},
		"別のアカウントの行":          {puUsage, string(puResults(puRow("placed", ec2Mgmt)).stdout), errAWSResponse},
		"別のアカウントの、操作の欄の無い行":  {puUsage, string(puResults(puRow("placed", ec2Mgmt, "eventName", "")).stdout), errAWSResponse},
		"主体の欄が無い":            {puUsage, string(puResults(puRow("principal", "")).stdout), errAWSResponse},
		"受けたアカウントの欄が無い":      {puUsage, string(puResults(puRow("placed", "")).stdout), errAWSResponse},
		"最後の時刻を読めない":         {puUsage, string(puResults(puRow("last", "1766797323")).stdout), errAWSResponse},
		"件数が小数":              {puUsage, string(puResults(puRow("events", "1.5")).stdout), errAWSResponse},
		"拒否の件数が負":            {puUsage, string(puResults(puRow("scpDenied", "-1")).stdout), errAWSResponse},
	} {
		t.Run(name+"なら、結果として出さずにエラーにする", func(t *testing.T) {
			t.Parallel()

			o := puOptions()
			w := puWorld(t, o)
			w[tc.key] = ok(tc.resp)
			_, _, err := runPolicyUsage(t, o, w)

			require.ErrorIs(t, err, tc.want)
			assert.NotErrorIs(t, err, errNG)
		})
	}

	t.Run("aws の失敗は、操作の名前と code だけにして返す", func(t *testing.T) {
		t.Parallel()

		o := puOptions()

		for _, key := range []string{strings.Join(ec2OrgArgs, " "), strings.Join(ec2CallerArgs, " "), puDescribe, puMetric, puStart(t, o, policyCoverageQuery), puUsage} {
			w := puWorld(t, o)
			w[key] = fail(t, ec2AccessDenied)
			_, _, err := runPolicyUsage(t, o, w)

			require.ErrorIs(t, err, errAWSFailed, key)
			assert.NotContains(t, err.Error(), ec2Member, key)
		}
	})

	t.Run("検索は、資格情報の security ではなく、調べる env のアカウントで絞る", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		o.env = "log-archive"
		w := puWorld(t, o)
		w[strings.Join(ec2OrgArgs, " ")] = ok(`{"Accounts":[{"Id":"` + ec2Member + `","Name":"tabp-security","State":"ACTIVE"},{"Id":"` + ec2Mgmt + `","Name":"tabp-log-archive","State":"ACTIVE"}]}`)

		for _, query := range []func(policyUsageInput) string{policyCoverageQuery, policyUsageQuery} {
			key := puStart(t, o, query)
			w[strings.ReplaceAll(key, ec2Member, ec2Mgmt)] = w[key]
			delete(w, key)
		}

		w[puUsage] = puResults(puRow("placed", ec2Mgmt))
		out, _, err := runPolicyUsage(t, o, w)

		require.NoError(t, err)
		assert.Contains(t, out, "ec2:RunInstances: 一致 3 件\n")
	})

	t.Run("期間の端の、丸1日でない日の欠けも NG", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		o.until = "2026-11-26T05:00:00Z"
		out, _, err := runPolicyUsage(t, o, puWorld(t, o))

		require.ErrorIs(t, err, errNG)
		assert.Contains(t, out, "❌ "+testRegion+": 事象の無い日が 1 日在る（2026-11-26）")
	})

	t.Run("見積もりを出力できなければ、検索を始めない", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		f := newFakeAWS(t, puWorld(t, o))
		o.orgAWS = &client{aws: f.fn(), region: testRegion, profile: o.orgProfile}

		require.ErrorIs(t, checkPolicyUsage(o, namedClient(f, startQueryRead), puBrokenWriter{}, testOrg(t)), io.ErrShortWrite)
		assert.Zero(t, puRan(f, startQueryRead))
	})

	t.Run("検索の ID が無ければ、待たずにエラーにする", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		w := puWorld(t, o)
		w[puStart(t, o, policyCoverageQuery)] = ok(`{}`)
		_, f, err := runPolicyUsage(t, o, w)

		require.ErrorIs(t, err, errAWSResponse)
		assert.Zero(t, puRan(f, "logs get-query-results"))
	})
}

func Test_runPolicyQuery(t *testing.T) {
	t.Parallel()

	running := ok(`{"status":"Running","results":[` + puRow() + `],` + puStatsJSON + `}`)
	start := func(o options) string { return puStart(t, o, policyUsageQuery) }

	run := func(o options, f *fakeAWS) (policyQueryResult, error) {
		in, err := parsePolicyUsageInput(o)
		require.NoError(t, err)

		in.account = ec2Member

		return runPolicyQuery(o, namedClient(f, startQueryRead), puGroup, in, policyUsageQuery(in))
	}

	t.Run("終わるまで待ち、途中の行を結果にしない", func(t *testing.T) {
		t.Parallel()

		o := puOptions()

		var slept []time.Duration

		o.sleep = func(d time.Duration) { slept = append(slept, d) }
		f := newFakeAWS(t, map[string]awsResult{start(o): ok(`{"queryId":"q-usage"}`), puUsage: puResults()})
		f.seq = map[string][]awsResult{puUsage: {ok(`{"status":"Scheduled","results":[]}`), running, ok(`{"status":"Unknown","results":[]}`)}}

		res, err := run(o, f)

		require.NoError(t, err)
		assert.Empty(t, res.rows)
		assert.InDelta(t, 1.5e9, res.scanned, 0)
		assert.Equal(t, []time.Duration{policyUsagePoll, policyUsagePoll, policyUsagePoll}, slept)
	})

	t.Run("上限まで終わらなければエラーにする", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		waited := time.Duration(0)
		o.sleep = func(d time.Duration) { waited += d }
		_, err := run(o, newFakeAWS(t, map[string]awsResult{start(o): ok(`{"queryId":"q-usage"}`), puUsage: running}))

		require.ErrorIs(t, err, errAWSResponse)
		assert.Equal(t, 65*time.Minute+5*time.Second, waited, "Logs Insights が60分で返す時間切れを読んでから打ち切る")
	})

	t.Run("最後の1回で終わっていれば、結果を返す", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		f := newFakeAWS(t, map[string]awsResult{start(o): ok(`{"queryId":"q-usage"}`), puUsage: puResults(puRow())})
		f.seq = map[string][]awsResult{puUsage: slices.Repeat([]awsResult{running}, 780)}
		res, err := run(o, f)

		require.NoError(t, err)
		assert.Len(t, res.rows, 1)
	})

	t.Run("aws の応答が遅ければ、待った回数でなく時計で打ち切る", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		now := puNow
		f := newFakeAWS(t, map[string]awsResult{start(o): ok(`{"queryId":"q-usage"}`), puUsage: running})
		o.now = func() time.Time { return now }
		o.sleep = func(time.Duration) { now = now.Add(policyUsageWait/2 + time.Second) }
		_, err := run(o, f)

		require.ErrorIs(t, err, errAWSResponse)
		assert.Equal(t, 2, puRan(f, "logs get-query-results"))
	})

	t.Run("行の上限の1つ手前は受け、上限に達したら一部とみなしてエラーにする", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		rows := make([]string, policyUsageLimit)

		for i := range rows {
			rows[i] = `[]`
		}

		for n, want := range map[int]error{policyUsageLimit - 1: nil, policyUsageLimit: errAWSResponse} {
			res, err := run(o, newFakeAWS(t, map[string]awsResult{start(o): ok(`{"queryId":"q-usage"}`), puUsage: puResults(rows[:n]...)}))

			if want == nil {
				require.NoError(t, err)
				assert.Len(t, res.rows, n)

				continue
			}

			require.ErrorIs(t, err, want)
		}
	})

	t.Run("名指していない client では、検索を起動しない", func(t *testing.T) {
		t.Parallel()

		o := puOptions()
		in, err := parsePolicyUsageInput(o)
		require.NoError(t, err)

		f := newFakeAWS(t, maps.Clone(puWorld(t, o)))
		_, err = runPolicyQuery(o, testClient(f), puGroup, in, "x")

		require.True(t, xerrors.Is(err, errNotAllowed))
		assert.Empty(t, f.ops())
	})
}
