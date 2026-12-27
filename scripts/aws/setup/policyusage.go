package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"scripts/lib/xerrors"
)

// organization-baseline の、SCP・RCP で拒む範囲を広げる前の調べ（organization-baseline/ADR-0101 決定4）の入口。security の
// アカウントに在る、組織の trail の Log Group を Logs Insights で読む。

const (
	// startQueryRead は、既定の読み取りの動詞に当たらないので、使う入口の namedReads に完全一致で名指す。access level は Read。
	startQueryRead = "logs start-query"

	policyUsageDefaultDays = 90
	policyUsageMaxDays     = 365
	// policyUsageLimit は、1回の検索が返す行の上限。get-query-results の1回が返す行の上限（10,000）でもあるので、続きを読まない。
	policyUsageLimit = 10000
	// policyUsageQueries は、1回の起動が走らせる検索の数。どれも期間の全部を走査する。
	policyUsageQueries = 2
	policyUsagePoll    = 5 * time.Second
	// policyUsageWait は、検索を待つ上限。Logs Insights は 60 分で時間切れ（Timeout）にするので、それを読めるだけ待つ。
	policyUsageWait = 65 * time.Minute
	policyUsageDay  = 24 * time.Hour
	bytesPerGB      = 1e9
	secondsPerDay   = 86400
	// queryTimeLayout は、Logs Insights が時刻を返す形。UTC。
	queryTimeLayout = "2006-01-02 15:04:05.000"
)

var (
	// policyActionPattern は「<service>:<Action>」か「<service>:<Action>=<eventSource>/<eventName>」。wildcard を受けない。
	policyActionPattern = regexp.MustCompile(`^([a-z0-9-]+):([A-Za-z0-9]+)(?:=([a-z0-9.-]+\.amazonaws\.com)/([A-Za-z0-9]+))?$`)
	regionPattern       = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)
)

// policyAction は、拒む予定の Action と、それが記録される事象の eventSource と eventName。
type policyAction struct {
	action, source, event string
}

// matches は、事象の名前 event がこの Action のものか。API の版の日付が名前に付くサービスが在る（Lambda の
// GetFunction20150331v2）ので、その付け足しだけを許す。
func (a policyAction) matches(source, event string) bool {
	return source == a.source && regexp.MustCompile("^"+a.event+policyEventVersion+"$").MatchString(event)
}

const policyEventVersion = `([0-9]{8}(v[0-9]+)?)?`

// parsePolicyActions は、コンマ区切りの -actions を読む。
func parsePolicyActions(s string) ([]policyAction, error) {
	var out []policyAction

	for part := range strings.SplitSeq(s, ",") {
		m := policyActionPattern.FindStringSubmatch(part)
		if m == nil {
			return nil, xerrors.Wrap(errUsage, "-actions は <service>:<Action> か <service>:<Action>=<eventSource>/<eventName> のコンマ区切りで渡します（wildcard は受けません）: "+strconv.Quote(part))
		}

		a := policyAction{action: m[1] + ":" + m[2], source: m[1] + ".amazonaws.com", event: m[2]}
		if m[3] != "" {
			a.source, a.event = m[3], m[4]
		}

		if slices.ContainsFunc(out, func(b policyAction) bool { return b.action == a.action }) {
			return nil, xerrors.Wrap(errUsage, "-actions に同じ Action が2つ在ります: "+a.action)
		}

		out = append(out, a)
	}

	return out, nil
}

// policyUsageInput は、引数から決めた調べの範囲。
type policyUsageInput struct {
	actions    []policyAction
	regions    []string
	start, end time.Time
	// maxGB は、走査してよい量の上限。0 なら見積もりだけを出す。
	maxGB float64
}

// parsePolicyUsageInput は、引数を確かめて範囲を決める。-until を省けば、今の時刻を分へ切り捨てた時刻を終わりにする。
func parsePolicyUsageInput(o options) (policyUsageInput, error) {
	actions, err := parsePolicyActions(o.actions)
	if err != nil {
		return policyUsageInput{}, err
	}

	in := policyUsageInput{actions: actions, end: o.now().UTC().Truncate(time.Minute)}

	days := policyUsageDefaultDays

	if o.days != "" {
		if days, err = strconv.Atoi(o.days); err != nil || days < 1 || days > policyUsageMaxDays {
			return policyUsageInput{}, xerrors.Wrapf(errUsage, "-days は 1 から %d の整数です", policyUsageMaxDays)
		}
	}

	if o.until != "" {
		until, err := time.Parse("2006-01-02T15:04:05Z", o.until)
		if err != nil {
			return policyUsageInput{}, xerrors.Wrap(errUsage, "-until は UTC の時刻（2026-01-02T03:04:05Z の形）です")
		}

		if until.After(o.now()) {
			return policyUsageInput{}, xerrors.Wrap(errUsage, "-until に先の時刻は渡せません")
		}

		in.end = until
	}

	in.start = in.end.Add(-time.Duration(days) * policyUsageDay)

	if in.regions, err = policyUsageRegions(o); err != nil {
		return policyUsageInput{}, err
	}

	if o.maxGB != "" {
		if in.maxGB, err = strconv.ParseFloat(o.maxGB, 64); err != nil || !(in.maxGB > 0) || math.IsInf(in.maxGB, 0) {
			return policyUsageInput{}, xerrors.Wrap(errUsage, "-max-gb は 0 より大きい数です")
		}
	}

	return in, nil
}

// policyUsageRegions は、-regions のコンマ区切り。省けば、使うリージョン（-region と us-east-1）。
func policyUsageRegions(o options) ([]string, error) {
	regions := []string{o.region, "us-east-1"}
	if o.regions != "" {
		regions = strings.Split(o.regions, ",")
	}

	for _, r := range regions {
		if !regionPattern.MatchString(r) {
			return nil, xerrors.Wrap(errUsage, "-regions はリージョンの名前のコンマ区切りです: "+strconv.Quote(r))
		}
	}

	slices.Sort(regions)

	return slices.Compact(regions), nil
}

// checkPolicyUsage は、-env のアカウントが受けた、拒む予定の Action の事象を、組織の trail の記録から読む。使われているかの
// 判断はしない。先に期間と走査の量の見積もりを出し、-max-gb がそれを覆わなければ検索を始めずに止める。検索の失敗・途中・
// 行の上限・読めた範囲の欠けは NG にする。
func checkPolicyUsage(o options, c *client, w io.Writer, org organization) error {
	in, err := parsePolicyUsageInput(o)
	if err != nil {
		return err
	}

	id, err := policyUsageAccount(o, c, org)
	if err != nil {
		return err
	}

	r := newReport(w, "env "+o.env+" のアカウントが受けた、拒む予定の Action の事象（組織の trail の記録）")
	fmt.Fprintf(w, "# 期間: %s から %s まで（%d日）\n", in.start.Format(time.RFC3339), in.end.Format(time.RFC3339), int(in.end.Sub(in.start)/policyUsageDay))
	fmt.Fprintf(w, "# リージョン: %s\n", strings.Join(in.regions, "・"))

	group := accountName(o.project, securityEnv) + "-sec-cloudtrail-logs"

	readable, err := policyUsageReadable(c, group, o.now())
	if err != nil {
		return err
	}

	if in.start.Before(readable) {
		r.ng(fmt.Sprintf("Log Group %s が読めるのは %s からで、期間の始まりを覆わない。検索を始めずに止めた。DAYS を縮める", group, readable.Format(time.RFC3339)))

		return r.result()
	}

	gb, err := policyUsageEstimate(c, group, in)
	if err != nil {
		return err
	}

	fmt.Fprintf(w, "# 走査の見積もり: 約 %.1f GB（期間に取り込んだ量 × 検索 %d 回）。料金は走査した量に掛かる\n", gb, policyUsageQueries)

	if in.maxGB < gb {
		r.ng(fmt.Sprintf("まだ調べていない。この量を走査してよければ、MAX_GB に %d 以上を渡して起動し直す", int(math.Ceil(gb))))

		return r.result()
	}

	coverage, err := runPolicyQuery(o, c, group, in, policyCoverageQuery(id, in))
	if err != nil {
		return err
	}

	// 2回目も同じ期間の全部を走査する。
	if total := coverage.scanned * policyUsageQueries / bytesPerGB; in.maxGB < total {
		r.ng(fmt.Sprintf("1回目の検索が見積もりより多い %.1f GB を走査した。2回目を始めずに止めた。MAX_GB に %d 以上を渡して起動し直す", coverage.scanned/bytesPerGB, int(math.Ceil(total))))

		return r.result()
	}

	usage, err := runPolicyQuery(o, c, group, in, policyUsageQuery(id, in))
	if err != nil {
		return err
	}

	fmt.Fprintf(w, "# 走査した量: %.1f GB\n", (coverage.scanned+usage.scanned)/bytesPerGB)

	seen, err := judgePolicyCoverage(r, w, in, coverage.rows)
	if err != nil {
		return err
	}

	if err := printPolicyUsage(r, w, in, seen, usage.rows); err != nil {
		return err
	}

	return r.result()
}

// policyUsageAccount は、資格情報のアカウントが組織の security のアカウントであることを確かめ、-env のアカウントの ID を返す。
func policyUsageAccount(o options, c *client, org organization) (string, error) {
	if !slices.Contains(envs(org.members), o.env) {
		return "", xerrors.Wrap(errPrecondition, "env "+o.env+" は対応表に在りません")
	}

	accounts, err := listAccounts(o.orgAWS)
	if err != nil {
		return "", quietAWS("organizations list-accounts", err)
	}

	target, err := activeAccountID(accounts, accountName(o.project, o.env))
	if err != nil {
		return "", err
	}

	security, err := activeAccountID(accounts, accountName(o.project, securityEnv))
	if err != nil {
		return "", err
	}

	var caller struct {
		Account string `json:"Account"`
	}

	if err := c.read(&caller, "sts", "get-caller-identity"); err != nil {
		return "", quietAWS("sts get-caller-identity", err)
	}

	if !accountID.MatchString(target) || !accountID.MatchString(caller.Account) {
		return "", xerrors.Wrap(errAWSResponse, "アカウント ID を読めません")
	}

	if caller.Account != security {
		return "", xerrors.Wrap(errPrecondition, "資格情報のアカウントは、組織の "+accountName(o.project, securityEnv)+" と同じ ID ではありません。そのアカウントの read-only の profile を渡してください")
	}

	return target, nil
}

// policyUsageReadable は、Log Group が事象を持つ最も古い時刻。作った時刻と、保持の始まりの遅い方。
func policyUsageReadable(c *client, group string, now time.Time) (time.Time, error) {
	var resp struct {
		LogGroups []struct {
			Name      string `json:"logGroupName"`
			Created   int64  `json:"creationTime"`
			Retention *int   `json:"retentionInDays"`
		} `json:"logGroups"`
	}

	const what = "logs describe-log-groups"

	if err := c.read(&resp, "logs", "describe-log-groups", "--log-group-name-prefix", group); err != nil {
		return time.Time{}, quietAWS(what, err)
	}

	for _, g := range resp.LogGroups {
		if g.Name != group {
			continue
		}

		if g.Created <= 0 {
			return time.Time{}, xerrors.Wrap(errAWSResponse, what+": creationTime を読めません")
		}

		oldest := time.UnixMilli(g.Created).UTC()

		if g.Retention != nil {
			if kept := now.UTC().Add(-time.Duration(*g.Retention) * policyUsageDay); kept.After(oldest) {
				oldest = kept
			}
		}

		return oldest, nil
	}

	return time.Time{}, xerrors.Wrap(errPrecondition, "Log Group "+group+" が在りません")
}

// policyUsageEstimate は、検索の全部が走査する量（GB）の見積もり。IncomingBytes も Logs Insights の料金も、圧縮する前の量である。
func policyUsageEstimate(c *client, group string, in policyUsageInput) (float64, error) {
	var resp struct {
		Datapoints []struct {
			Sum *float64 `json:"Sum"`
		} `json:"Datapoints"`
	}

	const what = "cloudwatch get-metric-statistics"

	if err := c.read(&resp, "cloudwatch", "get-metric-statistics", "--namespace", "AWS/Logs", "--metric-name", "IncomingBytes",
		"--dimensions", "Name=LogGroupName,Value="+group, "--start-time", in.start.Format(time.RFC3339), "--end-time", in.end.Format(time.RFC3339),
		"--period", strconv.Itoa(secondsPerDay), "--statistics", "Sum"); err != nil {
		return 0, quietAWS(what, err)
	}

	sum := 0.0

	for _, p := range resp.Datapoints {
		if p.Sum == nil {
			return 0, xerrors.Wrap(errAWSResponse, what+": Sum の無い点があります")
		}

		sum += *p.Sum
	}

	if sum <= 0 {
		return 0, xerrors.Wrap(errPrecondition, "期間に Log Group "+group+" へ取り込んだ量が 0 で、走査の量を見積もれません")
	}

	return sum * policyUsageQueries / bytesPerGB, nil
}

// quotedList は、Logs Insights の in に渡す並び。値はどれも引数の形の検査を通っている。
func quotedList(values []string) string {
	return `["` + strings.Join(values, `", "`) + `"]`
}

func policySources(in policyUsageInput) []string {
	var out []string

	for _, a := range in.actions {
		if !slices.Contains(out, a.source) {
			out = append(out, a.source)
		}
	}

	return out
}

// policyCoverageQuery は、読めた範囲の検索。日とリージョンごとの事象の数と、そのうち対象の eventSource のものの数を返す。
// strcontains は途中の一致も数えるので、名前の頭に区切りを付ける（ds.amazonaws.com は rds.amazonaws.com の一部である）。
func policyCoverageQuery(id string, in policyUsageInput) string {
	fields, sums := make([]string, 0, len(in.actions)), make([]string, 0, len(in.actions))

	for i, s := range policySources(in) {
		fields = append(fields, fmt.Sprintf(`strcontains(concat("|", eventSource), "|%s") as s%d`, s, i))
		sums = append(sums, fmt.Sprintf("sum(s%d) as source%d", i, i))
	}

	return fmt.Sprintf(`filter recipientAccountId = "%s" and awsRegion in %s | fields %s | stats count(*) as events, %s by awsRegion, bin(1d) as day | limit %d`,
		id, quotedList(in.regions), strings.Join(fields, ", "), strings.Join(sums, ", "), policyUsageLimit)
}

// policyUsageQuery は、使われ方の検索。Logs Insights が JSON から取り出す欄の数には上限が在り、大きな事象は
// recipientAccountId を持たない形で読めるので、それも受け、placed で分ける。
func policyUsageQuery(id string, in policyUsageInput) string {
	conds := make([]string, 0, len(in.actions))
	for _, a := range in.actions {
		conds = append(conds, fmt.Sprintf(`(eventSource = "%s" and eventName like /^%s%s$/)`, a.source, a.event, policyEventVersion))
	}

	return fmt.Sprintf(`filter awsRegion in %s and (recipientAccountId = "%s" or not ispresent(recipientAccountId)) and (%s)`+
		` | fields coalesce(userIdentity.sessionContext.sessionIssuer.arn, userIdentity.invokedBy, userIdentity.arn, userIdentity.type, "-") as principal,`+
		` coalesce(recipientAccountId, "-") as placed,`+
		` strcontains(errorMessage, "explicit deny in a service control policy") as scp, strcontains(errorMessage, "explicit deny in a resource control policy") as rcp`+
		` | stats count(*) as events, count(errorCode) as errors, sum(scp) as scpDenied, sum(rcp) as rcpDenied, max(@timestamp) as last by eventSource, eventName, awsRegion, placed, principal`+
		` | limit %d`, quotedList(in.regions), id, strings.Join(conds, " or "), policyUsageLimit)
}

// policyRow は、検索の1行。欄の名前から値への対応。
type policyRow map[string]string

// count は、欄 name の件数。欄が無いのは、合計する値が1つも無かったこと。
func (r policyRow) count(name string) (int, error) {
	v, ok := r[name]
	if !ok || v == "" {
		return 0, nil
	}

	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || f != math.Trunc(f) || math.IsInf(f, 0) {
		return 0, xerrors.Wrap(errAWSResponse, "logs get-query-results: "+name+" を件数として読めません")
	}

	return int(f), nil
}

// events は、行の事象の数。行は事象からできるので、1 以上でなければ応答を読めていない。
func (r policyRow) events() (int, error) {
	n, err := r.count("events")
	if err == nil && n < 1 {
		return 0, xerrors.Wrap(errAWSResponse, "logs get-query-results: events の無い行があります")
	}

	return n, err
}

type policyQueryResult struct {
	rows    []policyRow
	scanned float64
}

// runPolicyQuery は、検索を1つ始め、終わるまで待って結果を読む。Complete のほかの終わり方と、上限に達した行の数は、
// 結果の一部しか無いのでエラーにする。
func runPolicyQuery(o options, c *client, group string, in policyUsageInput, query string) (policyQueryResult, error) {
	var started struct {
		QueryID string `json:"queryId"`
	}

	// 終わりの時刻は端を含むので、1秒引く。
	if err := c.read(&started, "logs", "start-query", "--log-group-name", group, "--start-time", strconv.FormatInt(in.start.Unix(), 10),
		"--end-time", strconv.FormatInt(in.end.Unix()-1, 10), "--query-string", query); err != nil {
		return policyQueryResult{}, quietAWS("logs start-query", err)
	}

	if started.QueryID == "" {
		return policyQueryResult{}, xerrors.Wrap(errAWSResponse, "logs start-query: queryId がありません")
	}

	for waited := time.Duration(0); waited <= policyUsageWait; waited += policyUsagePoll {
		res, done, err := readPolicyQuery(c, started.QueryID)
		if err != nil || done {
			return res, err
		}

		o.sleep(policyUsagePoll)
	}

	return policyQueryResult{}, xerrors.Wrapf(errAWSResponse, "logs get-query-results: 検索が %s で終わりません", policyUsageWait)
}

// readPolicyQuery は、検索の結果を1回読む。まだ終わっていなければ done は偽。
func readPolicyQuery(c *client, id string) (policyQueryResult, bool, error) {
	var resp struct {
		Status  string `json:"status"`
		Results []([]struct {
			Field string `json:"field"`
			Value string `json:"value"`
		}) `json:"results"`
		Statistics *struct {
			BytesScanned *json.Number `json:"bytesScanned"`
		} `json:"statistics"`
		NextToken string `json:"nextToken"`
	}

	const what = "logs get-query-results"

	if err := c.read(&resp, "logs", "get-query-results", "--query-id", id); err != nil {
		return policyQueryResult{}, false, quietAWS(what, err)
	}

	switch resp.Status {
	case "Complete":
	case "Scheduled", "Running", "Unknown":
		return policyQueryResult{}, false, nil
	default:
		return policyQueryResult{}, false, xerrors.Wrap(errAWSResponse, what+": 検索が "+strconv.Quote(resp.Status)+" で終わりました")
	}

	if len(resp.Results) >= policyUsageLimit || resp.NextToken != "" {
		return policyQueryResult{}, false, xerrors.Wrapf(errAWSResponse, "%s: 結果が上限の %d 行に達しました。DAYS か ACTIONS か REGIONS を減らしてください", what, policyUsageLimit)
	}

	if resp.Statistics == nil || resp.Statistics.BytesScanned == nil {
		return policyQueryResult{}, false, xerrors.Wrap(errAWSResponse, what+": bytesScanned がありません")
	}

	scanned, err := resp.Statistics.BytesScanned.Float64()
	if err != nil {
		return policyQueryResult{}, false, xerrors.Join(errAWSResponse, err)
	}

	res := policyQueryResult{scanned: scanned}

	for _, fields := range resp.Results {
		row := policyRow{}
		for _, f := range fields {
			row[f.Field] = f.Value
		}

		res.rows = append(res.rows, row)
	}

	return res, true, nil
}

// policyCoverage は、読めた範囲。days はリージョンごとの事象の在る UTC の日、seen は対象の eventSource ごとの事象の数。
type policyCoverage struct {
	days map[string]map[string]bool
	seen map[string]int
}

// add は、読めた範囲の検索の1行を足す。
func (p policyCoverage) add(in policyUsageInput, row policyRow) error {
	if _, err := row.events(); err != nil {
		return err
	}

	region := row["awsRegion"]

	day, err := time.Parse(queryTimeLayout, row["day"])
	if err != nil || !slices.Contains(in.regions, region) {
		return xerrors.Wrap(errAWSResponse, "logs get-query-results: 日かリージョンを読めない行があります")
	}

	if p.days[region] == nil {
		p.days[region] = map[string]bool{}
	}

	p.days[region][day.Format(time.DateOnly)] = true

	for i, s := range policySources(in) {
		n, err := row.count(fmt.Sprintf("source%d", i))
		if err != nil {
			return err
		}

		p.seen[s] += n
	}

	return nil
}

// policyMissingDays は、期間の UTC の日のうち、have に無いもの。edges は、期間の端の、丸1日でない日。
func policyMissingDays(in policyUsageInput, have map[string]bool) (missing, edges []string) {
	for day := in.start.Truncate(policyUsageDay); day.Before(in.end); day = day.Add(policyUsageDay) {
		name := day.Format(time.DateOnly)

		switch {
		case have[name]:
		case day.Before(in.start) || day.Add(policyUsageDay).After(in.end):
			edges = append(edges, name)
		default:
			missing = append(missing, name)
		}
	}

	return missing, edges
}

// judgePolicyCoverage は、リージョンごとに、期間の日のそれぞれに事象が在るかを判定し、対象の eventSource ごとの事象の数を
// 返す。期間の端の、丸1日でない日の欠けは、注記に留める。
func judgePolicyCoverage(r *report, w io.Writer, in policyUsageInput, rows []policyRow) (map[string]int, error) {
	fmt.Fprintln(w, "# 1. 読めた範囲（事象が在ることは、その日の記録が欠けていない証拠ではない）")

	c := policyCoverage{days: map[string]map[string]bool{}, seen: map[string]int{}}

	for _, row := range rows {
		if err := c.add(in, row); err != nil {
			return nil, err
		}
	}

	for _, region := range in.regions {
		if len(c.days[region]) == 0 {
			r.ng(region + ": 期間に事象が1件も無い")

			continue
		}

		missing, edges := policyMissingDays(in, c.days[region])
		if len(missing) > 0 {
			r.ng(fmt.Sprintf("%s: 事象の無い日が %d 日在る（%s）", region, len(missing), strings.Join(missing, "・")))
		} else {
			r.check(true, region+": 期間のどの日にも事象が在る")
		}

		if len(edges) > 0 {
			fmt.Fprintf(w, "  %s: 期間の端の、丸1日でない日に事象が無い（%s）\n", region, strings.Join(edges, "・"))
		}
	}

	return c.seen, nil
}

// policyUnjudged は、結果の中身によらず、この入口が判断しないもの。
var policyUnjudged = []string{
	"データイベント（S3 の GetObject など）: 組織の trail が記録しない",
	"256 KB を超える事象: CloudTrail が CloudWatch Logs へ送らない",
	"eventSource と eventName が Action の名前と違うもの: ACTIONS に <service>:<Action>=<eventSource>/<eventName> で渡す",
	"文の Condition・Resource・NotAction: 評価しない。件数には、拒否の文に当たらない事象と、SCP が掛からない service-linked role の事象も入る",
	"拒否の件数: 拒否の文言を errorMessage に出さないサービスが在るので、0件は、拒まれていない証拠ではない",
}

// policyUse は、1つの Action の使われ方。unplaced は、どのアカウントが受けたか分からない事象の数。
type policyUse struct {
	lines           []string
	total, unplaced int
}

// policyUses は、使われ方の検索の行を Action ごとに分ける。1つの事象が2つの Action に当たれば、どちらにも数える。
func policyUses(in policyUsageInput, rows []policyRow) (map[string]*policyUse, error) {
	uses := map[string]*policyUse{}
	for _, a := range in.actions {
		uses[a.action] = &policyUse{}
	}

	for _, row := range rows {
		line, n, err := policyUsageLine(row)
		if err != nil {
			return nil, err
		}

		matched := slices.DeleteFunc(slices.Clone(in.actions), func(a policyAction) bool { return !a.matches(row["eventSource"], row["eventName"]) })
		if len(matched) == 0 || row["placed"] == "" || row["principal"] == "" {
			return nil, xerrors.Wrap(errAWSResponse, "logs get-query-results: 頼んだ Action に当たらないか、欄の欠けた行があります")
		}

		for _, a := range matched {
			uses[a.action].add(row["placed"], line, n)
		}
	}

	return uses, nil
}

func (u *policyUse) add(placed, line string, n int) {
	if placed == "-" {
		u.unplaced += n

		return
	}

	u.total += n
	u.lines = append(u.lines, line)
}

// printPolicyUsage は、Action ごとの使われ方と、判断できないものを出す。どのアカウントが受けたか分からない事象が在れば NG。
func printPolicyUsage(r *report, w io.Writer, in policyUsageInput, seen map[string]int, rows []policyRow) error {
	uses, err := policyUses(in, rows)
	if err != nil {
		return err
	}

	fmt.Fprintln(w, "# 2. 使われ方（読めた範囲についてだけ言う）")

	var unknown []string

	for _, a := range in.actions {
		u := uses[a.action]
		if u.unplaced > 0 {
			r.ng(fmt.Sprintf("%s: 受けたアカウントの欄を読めない事象が %d 件在り、env ごとに分けられない", a.action, u.unplaced))
		}

		if u.total == 0 && seen[a.source] == 0 {
			unknown = append(unknown, a.action+": "+a.source+" の事象が期間に1件も無く、使われていないのか、eventSource の名前が違うのかを見分けられない")

			continue
		}

		slices.Sort(u.lines)
		fmt.Fprintln(w, strings.Join(append([]string{fmt.Sprintf("%s: 一致 %d 件", a.action, u.total)}, u.lines...), "\n  "))
	}

	fmt.Fprintln(w, "# 3. 判断できないもの")

	for _, l := range append(unknown, policyUnjudged...) {
		fmt.Fprintln(w, "  "+l)
	}

	return nil
}

// policyUsageLine は、使われ方の1行と、その事象の数。
func policyUsageLine(row policyRow) (string, int, error) {
	n, err := row.events()
	if err != nil {
		return "", 0, err
	}

	last, err := time.Parse(queryTimeLayout, row["last"])
	if err != nil {
		return "", 0, xerrors.Wrap(errAWSResponse, "logs get-query-results: 最後の時刻を読めない行があります")
	}

	counts := map[string]int{}

	for _, name := range []string{"errors", "scpDenied", "rcpDenied"} {
		if counts[name], err = row.count(name); err != nil {
			return "", 0, err
		}
	}

	return fmt.Sprintf("%s %s %s: %d 件（うちエラー %d、SCP の明示の拒否 %d、RCP の明示の拒否 %d）、最後 %s",
		row["awsRegion"], row["principal"], row["eventName"], n, counts["errors"], counts["scpDenied"], counts["rcpDenied"], last.Format(time.RFC3339)), n, nil
}
