// notification-response-lint は、env から使うユースケースが Slack の Topic へ送る通知と、通知を受けた後の手順書の表が、
// 過不足なく対応することを検査します。通知を足した変更で手順の行が抜けても、ほかの検査は落ちないためです。
//
// 通知の種類は、env から使うユースケースの root と、そこから module の呼び出しを辿って届く `.tf` の resource のうち、型が
// senders に在るものから読みます。1つの resource が複数の通知を送るとき（for_each の key、Budgets の notification block）は、
// その数に展開します。count で置くか決まる resource は、gates の env の入力が true のときだけ数えます。module の呼び出しの
// count は読まず、呼び出しが在れば送るとみなします。
//
// 手順書の節 2 の表の行は、対応する通知の識別子を
// `<!-- notification: <ユースケース>/<module の呼び出しの名前>/<型>.<名前>[<key>] -->` の形で持ちます。1行に複数、複数の行に
// 同じものを置けます。手順書と同じ名前で始まる文書（訳）が在れば、それにも同じ検査を当てます。
//
// Topic の変数を参照する resource の型が、送り手でも受け手でもなければ落ちます。知らない経路の通知を黙って外さない
// ためです。解釈できない式、0件、構文の木と字句の走査で見つけた宣言の食い違いも、落ちます（ADR-0702 決定13-15）。
// Topic は変数の名前（`topic_arn` で終わる）で見分けます。locals か module の出力から Topic の ARN を取る、senders に無い型の
// resource は見つけず、どの Topic へ送るかも見分けません。
//
// 対応の崩れは終了コード 1、使い方の誤り・読めない入力・0件・食い違いは 2 です。
package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/mdscan"
	"scripts/lib/xerrors"
)

const (
	usecasesDir = "usecases"
	envDir      = "env"
	docFile     = "docs/setup/notification-response.md"

	budgetType  = "aws_budgets_budget"
	markerStart = "<!-- notification:"
	// sectionStart は、通知の表を持つ節の見出しの頭です。
	sectionStart = "## 2. "
	// readFormat は、読めなかったものの名前と理由を errRead に添える書式です。
	readFormat = "%s: %v"
)

// senders は、通知を送る resource の型です。
var senders = []string{
	budgetType,
	"aws_ce_anomaly_subscription",
	"aws_cloudwatch_event_target",
	"aws_cloudwatch_metric_alarm",
	"aws_scheduler_schedule",
}

// receivers は、Topic の変数を参照するが、通知を送らない resource の型です。
var receivers = []string{"aws_chatbot_slack_channel_configuration"}

// pin は、宣言の式 where（resource の属性、`local.<名前>`、module の呼び出しの引数なら
// `arg.<名前>`、呼び出し元の object の locals の値なら `caller.<名前>.<key>`）が、text のとおりで
// あることです。式を計算せずに数えるので、数え方の前提の式が変われば落とします。空白の違いは見ません。
type pin struct{ where, text string }

// expansion は、for_each の key に環境ごとの値（アカウントなど）が混ざる resource の、通知の種類を key に持つ locals です。
type expansion struct {
	kinds string
	pins  []pin
}

// gate は、count で置くか決まる resource の、それを決める env の module の入力（bool のリテラル）です。
type gate struct {
	input string
	pins  []pin
}

var replication = expansion{
	kinds: "replication_alarms",
	pins: []pin{
		{"for_each", "local.rule_alarms"},
		{"local.replication_rules", `local.guardduty == null ? [{ id = "config-to-vault", prefix = "AWSLogs/" }] : ` +
			`[ for a in local.finding_accounts : { id = "guardduty-to-vault-${a}", prefix = "AWSLogs/${a}/GuardDuty/" } ]`},
		{"local.rule_alarms", `merge([for r in local.replication_rules : { for kind, a in local.replication_alarms : ` +
			`(local.guardduty == null ? kind : "${trimprefix(r.id, "guardduty-to-vault-")}-${kind}") => merge(a, { rule_id = r.id }) }]...)`},
	},
}

var expansions = map[string]expansion{
	"audit-evidence/config_landing/aws_cloudwatch_metric_alarm.replication":    replication,
	"audit-evidence/guardduty_landing/aws_cloudwatch_metric_alarm.replication": replication,
}

var gates = map[string]gate{
	"ops-notification/heartbeat/aws_scheduler_schedule.us_east_1": {
		input: "notify_global_metric_alarms",
		pins: []pin{
			{"count", "local.us_east_1_count"},
			{"local.us_east_1_count", "var.us_east_1_name == null ? 0 : 1"},
			{"arg.us_east_1_name", "var.notify_global_metric_alarms ? local.heartbeat_args.us_east_1_name : null"},
			{"caller.heartbeat_args.us_east_1_name", `"${local.name_prefix}-ops-us-east-1"`},
		},
	},
}

var (
	errUsage      = xerrors.New("引数は取りません")
	errRead       = xerrors.New("読めません")
	errShape      = xerrors.New("宣言の形を解釈できません")
	errUnknown    = xerrors.New("Topic の変数を参照する resource の型が、送り手にも受け手にもありません")
	errNone       = xerrors.New("対象が0件です")
	errCount      = xerrors.New("構文の木と字句の走査で、見つけた宣言が合いません")
	errViolations = xerrors.New("通知と手順書の表が対応していません")

	markerRe   = regexp.MustCompile(`<!-- notification: (\S+) -->`)
	topicVarRe = regexp.MustCompile(`(^|_)topic_arn$`)
	localRe    = regexp.MustCompile(`^\.\.?/`)
	ruleRe     = regexp.MustCompile(`^\|(?: *:?-+:? *\|)+ *$`)
)

func main() {
	log.SetFlags(0)
	err := run(os.Args[1:], ".", os.Stdout)
	if err != nil {
		log.Print("❌ notification-response-lint: ", err)
	}
	os.Exit(exitCode(err))
}

func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case xerrors.Is(err, errViolations):
		return 1
	default:
		return 2
	}
}

func run(args []string, base string, out io.Writer) error {
	if len(args) != 0 {
		return errUsage
	}
	used, err := usedUsecases(base)
	if err != nil {
		return err
	}
	declared, err := notifications(base, used)
	if err != nil {
		return err
	}
	docs, err := docFiles(base)
	if err != nil {
		return err
	}
	var problems []string
	for _, d := range docs {
		ps, err := checkDoc(base, d, declared)
		if err != nil {
			return err
		}
		problems = append(problems, ps...)
	}
	for _, p := range problems {
		if _, err := fmt.Fprintln(out, p); err != nil {
			return xerrors.Wrap(err, "結果を書けません")
		}
	}
	if len(problems) > 0 {
		return xerrors.Wrapf(errViolations, "%d 件", len(problems))
	}
	_, err = fmt.Fprintf(out, "✅ notification-response-lint: env から使うユースケース %d 件の通知 %d 種類が、手順書 %d 件の表と対応しています\n", len(used), len(declared), len(docs))

	return err
}

// docFiles は、手順書と、同じディレクトリに在って同じ名前で始まる文書を返します。
func docFiles(base string) ([]string, error) {
	dir := path.Dir(docFile)
	entries, err := os.ReadDir(filepath.Join(base, dir))
	if err != nil {
		return nil, xerrors.Wrapf(errRead, readFormat, dir, err)
	}
	stem := strings.TrimSuffix(path.Base(docFile), "md")
	docs := []string{docFile}
	for _, e := range entries {
		if f := path.Join(dir, e.Name()); f != docFile && strings.HasPrefix(e.Name(), stem) && strings.HasSuffix(e.Name(), ".md") {
			docs = append(docs, f)
		}
	}

	return docs, nil
}

// checkDoc は、手順書 rel の表と通知 declared の対応の崩れを返します。
func checkDoc(base, rel string, declared []string) ([]string, error) {
	src, err := os.ReadFile(filepath.Clean(filepath.Join(base, rel)))
	if err != nil {
		return nil, xerrors.Wrapf(errRead, readFormat, rel, err)
	}
	d := &docTable{rel: rel, declared: declared}
	var sc mdscan.Scanner
	// mdscan.Lines はフェンスの中の行を返さないので、そこに置かれた印を見つけるために、全部の行を渡す。
	for i, line := range strings.Split(string(src), "\n") {
		l := mdscan.Line{Number: i + 1, Text: line}
		at := sc.Next(l)
		ids, ok := markers(line)
		if !ok {
			return nil, xerrors.Wrapf(errShape, "%s:%d の識別子の印", rel, l.Number)
		}
		d.enter(line, !at.Fence && !at.Comment)
		d.read(l.Number, ids)
	}
	d.flush()
	if d.sections != 1 {
		return nil, xerrors.Wrapf(errShape, "%s の見出し「%s」が %d 個", rel, strings.TrimSpace(sectionStart), d.sections)
	}
	if len(d.rows) == 0 {
		return nil, xerrors.Wrapf(errNone, "%s の識別子の印", rel)
	}
	for _, id := range declared {
		if !slices.Contains(d.rows, id) {
			d.problems = append(d.problems, fmt.Sprintf("%s: 通知 %s の行がありません", rel, id))
		}
	}

	return d.problems, nil
}

// docTable は、手順書を上から読むときの、今の行の位置と、見つけた印と崩れです。
type docTable struct {
	rel       string
	declared  []string
	inSection bool
	sections  int
	line      int      // 続いている `|` の行の、何行目か
	columns   int      // 見出しの行の列の数
	table     bool     // 2行目が区切りで、表である
	marked    bool     // 今の表に、印の在る行が在る
	bare      []string // 今の表の、印の無い行
	rows      []string // 印の識別子
	problems  []string
}

// enter は、行 line を読んだ後の位置へ進めます。text は、行がフェンスとコメントの外に在ることです。
func (d *docTable) enter(line string, text bool) {
	if text && strings.HasPrefix(line, "## ") {
		if d.inSection = strings.HasPrefix(line, sectionStart); d.inSection {
			d.sections++
		}
	}
	if !text || !strings.HasPrefix(line, "|") {
		d.flush()

		return
	}
	d.line++
	switch d.line {
	case 1:
		d.columns = cells(line)
	case 2:
		d.table = ruleRe.MatchString(line) && cells(line) == d.columns
	}
}

// read は、今の行 number の印 ids を、通知の表の行のものとして読みます。
func (d *docTable) read(number int, ids []string) {
	// 表の最初の2行は、見出しと区切り。
	if !d.inSection || !d.table || d.line <= 2 {
		if len(ids) > 0 {
			d.problems = append(d.problems, fmt.Sprintf("%s:%d: 識別子の印が、節 2 の表の行の外に在ります", d.rel, number))
		}

		return
	}
	if len(ids) == 0 {
		d.bare = append(d.bare, fmt.Sprintf("%s:%d: 通知の表の行に、識別子の印がありません", d.rel, number))

		return
	}
	d.marked = true
	for _, id := range ids {
		d.rows = append(d.rows, id)
		if !slices.Contains(d.declared, id) {
			d.problems = append(d.problems, fmt.Sprintf("%s:%d: %s は、env から使うユースケースが送る通知ではありません", d.rel, number, id))
		}
	}
}

// flush は、今の表を閉じます。印の無い行は、印の在る行を持つ表のものだけを崩れにします。
func (d *docTable) flush() {
	if d.marked {
		d.problems = append(d.problems, d.bare...)
	}
	d.line, d.table, d.marked, d.bare = 0, false, false, nil
}

// markers は、行 line の識別子の印の識別子を返します。形の崩れた印が在れば、ok は偽です。インラインコードの中の印は、
// 説明であって印ではないので数えません。
func markers(line string) (ids []string, ok bool) {
	for at := 0; ; at += len(markerStart) {
		n := strings.Index(line[at:], markerStart)
		if n < 0 {
			return ids, true
		}
		at += n
		// 印の頭を、ほかに現れない文字を持つコメントに替える。コメントを除いてもその文字が残れば、印はコードの中に在る。
		var sc mdscan.Scanner
		probe := line[:at] + "<!-- \x00" + line[at+len(markerStart):]
		if strings.Contains(sc.Next(mdscan.Line{Number: 1, Text: probe}).Visible, "\x00") {
			continue
		}
		m := markerRe.FindStringSubmatchIndex(line[at:])
		if m == nil || m[0] != 0 {
			return nil, false
		}
		ids = append(ids, line[at+m[2]:at+m[3]])
	}
}

// cells は、表の行 row の列の数を返します。インラインコードの中の `|` も、逃がしていなければ列を分けます。
func cells(row string) int {
	return strings.Count(strings.TrimSuffix(strings.TrimSpace(row), "|"), "|") - strings.Count(row, `\|`)
}

// usedUsecases は、env/ の `.tf` の module が source に指すユースケースの名前と、その呼び出しを返します。
func usedUsecases(base string) (map[string][]*hclsyntax.Block, error) {
	files, err := listTF(base, envDir)
	if err != nil {
		return nil, err
	}
	used := map[string][]*hclsyntax.Block{}
	for _, f := range files {
		body, src, err := parse(base, f)
		if err != nil {
			return nil, err
		}
		var found []int
		for _, b := range body.Blocks {
			if b.Type != "module" {
				continue
			}
			source, err := literal(b, "source")
			if err != nil {
				return nil, xerrors.Wrap(err, f)
			}
			// `./` を挟むなど、同じ場所を指す別の書き方も同じユースケースとして読む。
			if u, ok := strings.CutPrefix(path.Join(path.Dir(f), source), usecasesDir+"/"); ok {
				if strings.Contains(u, "/") {
					return nil, xerrors.Wrapf(errShape, "%s: source %q が、ユースケースの中の module を指しています", f, source)
				}
				used[u] = append(used[u], b)
				found = append(found, b.Body.Attributes["source"].NameRange.Start.Line)
			}
		}
		if err := sameLines(f, found, callLines(src, path.Dir(f))); err != nil {
			return nil, err
		}
	}
	if len(used) == 0 {
		return nil, xerrors.Wrap(errNone, "env から使うユースケース")
	}

	return used, nil
}

// scanTokens は、構文の木を使わずに字句の列だけを読み、visit に、残りの字句と、それを囲む波括弧の数と、いちばん外の
// block の種類を渡します。丸括弧と、その中の改行と、行の途中のコメントは渡しません。
func scanTokens(src []byte, visit func(ts hclsyntax.Tokens, depth int, top string)) {
	// 字句の誤りは、同じファイルを構文の木にする parse が報告する。
	tokens, _ := hclsyntax.LexConfig(src, "", hcl.InitialPos)
	parens := 0
	tokens = slices.DeleteFunc(tokens, func(t hclsyntax.Token) bool {
		switch t.Type {
		case hclsyntax.TokenOParen:
			parens++

			return true
		case hclsyntax.TokenCParen:
			parens--

			return true
		case hclsyntax.TokenNewline:
			// 丸括弧の中の改行は、式を区切らない。
			return parens > 0
		case hclsyntax.TokenComment:
			// 行末のコメントの字句は、改行を含む。
			return parens > 0 || !bytes.HasSuffix(t.Bytes, []byte("\n"))
		}

		return false
	})
	depth, top, lineHead := 0, "", true
	for i, t := range tokens {
		if depth == 0 && lineHead && t.Type == hclsyntax.TokenIdent {
			top = string(t.Bytes)
		}
		if lineHead {
			visit(tokens[i:], depth, top)
		}
		switch t.Type {
		case hclsyntax.TokenOBrace:
			depth++
		case hclsyntax.TokenCBrace:
			depth--
		}
		// 1行で書いた block の中の属性は、波括弧の直後から始まる。
		lineHead = t.Type == hclsyntax.TokenNewline || t.Type == hclsyntax.TokenComment || t.Type == hclsyntax.TokenOBrace
	}
}

// senderLines は、送り手の resource の行を、字句の列から返します。
func senderLines(src []byte) []int {
	var lines []int
	scanTokens(src, func(ts hclsyntax.Tokens, depth int, _ string) {
		if depth != 0 || len(ts) < 3 || string(ts[0].Bytes) != "resource" {
			return
		}
		label := ts[1]
		if label.Type == hclsyntax.TokenOQuote {
			label = ts[2]
		}
		if slices.Contains(senders, string(label.Bytes)) {
			lines = append(lines, ts[0].Range.Start.Line)
		}
	})

	return lines
}

// callLines は、ディレクトリ dir のファイルの、ユースケースを指す module の source の行を、字句の列から返します。
func callLines(src []byte, dir string) []int {
	var lines []int
	scanTokens(src, func(ts hclsyntax.Tokens, depth int, top string) {
		if depth == 1 && top == "module" && len(ts) > 3 && string(ts[0].Bytes) == "source" && ts[1].Type == hclsyntax.TokenEqual &&
			strings.HasPrefix(path.Join(dir, string(ts[3].Bytes)), usecasesDir+"/") {
			lines = append(lines, ts[0].Range.Start.Line)
		}
	})

	return lines
}

// sameLines は、構文の木で見つけた宣言の行 found が、字句だけで見つけた行 scanned と同じかを確かめます。
func sameLines(file string, found, scanned []int) error {
	slices.Sort(found)
	if !slices.Equal(found, scanned) {
		return xerrors.Wrapf(errCount, "%s: 構文の木 %v 行目、字句の走査 %v 行目", file, found, scanned)
	}

	return nil
}

// module は、module の呼び出し1つ（かユースケースの root）の resource と locals です。
type module struct {
	id        string // <ユースケース>/<呼び出しの名前>/…。root ならユースケースの名前だけ
	resources map[string]*hclsyntax.Block
	locals    map[string]hclsyntax.Expression
	calls     []*hclsyntax.Block
	caller    *module           // この module を呼び出す module。root なら nil
	call      *hclsyntax.Block  // この module の呼び出し。root なら nil
	srcs      map[string][]byte // 読んだファイルの中身。全部の module で共有する
}

// notifications は、ユースケース used が送る通知の識別子を、辞書順に返します。
func notifications(base string, used map[string][]*hclsyntax.Block) ([]string, error) {
	all := map[string]bool{}
	seen := map[string]bool{}
	for _, u := range slices.Sorted(maps.Keys(used)) {
		mods, err := modules(base, path.Join(usecasesDir, u), &module{id: u, srcs: map[string][]byte{}}, 0)
		if err != nil {
			return nil, err
		}
		for _, m := range mods {
			if err := m.collect(used[u], seen, all); err != nil {
				return nil, err
			}
		}
		if err := unseen(u, seen); err != nil {
			return nil, err
		}
	}
	if len(all) == 0 {
		return nil, xerrors.Wrap(errNone, "ユースケースが送る通知")
	}

	return slices.Sorted(maps.Keys(all)), nil
}

// collect は、m の resource が送る通知の識別子を all に足します。
func (m *module) collect(callers []*hclsyntax.Block, seen, all map[string]bool) error {
	for _, addr := range slices.Sorted(maps.Keys(m.resources)) {
		ids, err := m.expand(addr, callers, seen)
		if err != nil {
			return xerrors.Wrapf(err, "%s/%s", m.id, addr)
		}
		for _, id := range ids {
			if all[id] {
				return xerrors.Wrapf(errShape, "2つの通知が同じ識別子 %s になります", id)
			}
			all[id] = true
		}
	}

	return nil
}

// unseen は、ユースケース u の expansions と gates の項目が、どれも seen に在ることを確かめます。
func unseen(u string, seen map[string]bool) error {
	for name, ids := range map[string][]string{
		"expansions": slices.Collect(maps.Keys(expansions)),
		"gates":      slices.Collect(maps.Keys(gates)),
	} {
		for _, id := range ids {
			if strings.HasPrefix(id, u+"/") && !seen[id] {
				return xerrors.Wrapf(errShape, "%s の %s に当たる resource がありません", name, id)
			}
		}
	}

	return nil
}

// modules は、dir の `.tf` を読んだ m と、そこから呼び出しを辿って届く module を返します。
func modules(base, dir string, m *module, depth int) ([]*module, error) {
	// 呼び出しが輪になっていれば止める。Terraform の module は輪を持てない。
	if depth > 10 {
		return nil, xerrors.Wrapf(errShape, "%s の module の呼び出しが輪になっています", m.id)
	}
	files, err := listTF(base, dir)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f string) bool { return path.Dir(f) != dir })
	if len(files) == 0 {
		return nil, xerrors.Wrapf(errNone, "%s の直下の .tf", dir)
	}
	m.resources, m.locals = map[string]*hclsyntax.Block{}, map[string]hclsyntax.Expression{}
	for _, f := range files {
		body, src, err := parse(base, f)
		if err != nil {
			return nil, err
		}
		m.srcs[f] = src
		if err := m.add(body); err != nil {
			return nil, xerrors.Wrap(err, f)
		}
		var found []int
		for _, b := range body.Blocks {
			if b.Type == "resource" && slices.Contains(senders, b.Labels[0]) {
				found = append(found, b.TypeRange.Start.Line)
			}
		}
		if err := sameLines(f, found, senderLines(src)); err != nil {
			return nil, err
		}
	}
	mods := []*module{m}
	for _, c := range m.calls {
		source, err := literal(c, "source")
		if err != nil {
			return nil, xerrors.Wrap(err, m.id)
		}
		if len(c.Labels) != 1 || !localRe.MatchString(source) {
			return nil, xerrors.Wrapf(errShape, "%s の module の source %q が、このリポジトリの中を指しません", m.id, source)
		}
		sub, err := modules(base, path.Join(dir, source), &module{id: m.id + "/" + c.Labels[0], caller: m, call: c, srcs: m.srcs}, depth+1)
		if err != nil {
			return nil, err
		}
		mods = append(mods, sub...)
	}

	return mods, nil
}

func (m *module) add(body *hclsyntax.Body) error {
	for _, b := range body.Blocks {
		switch b.Type {
		case "resource":
			if len(b.Labels) != 2 {
				return xerrors.Wrapf(errShape, "%d 行目の resource のラベル", b.TypeRange.Start.Line)
			}
			addr := b.Labels[0] + "." + b.Labels[1]
			if m.resources[addr] != nil {
				return xerrors.Wrapf(errShape, "%s が2つ在ります", addr)
			}
			m.resources[addr] = b
		case "module":
			m.calls = append(m.calls, b)
		case "locals":
			for name, a := range b.Body.Attributes {
				m.locals[name] = a.Expr
			}
		}
	}

	return nil
}

func resourceType(addr string) string { t, _, _ := strings.Cut(addr, "."); return t }

// expand は、resource addr が送る通知の識別子を返します。送り手でないか、どの呼び出し callers でも置かれなければ空です。
// expansions と gates の項目を使ったら、seen に記します。
func (m *module) expand(addr string, callers []*hclsyntax.Block, seen map[string]bool) ([]string, error) {
	b := m.resources[addr]
	id := m.id + "/" + addr
	topic := refersTopic(b.Body)
	if !slices.Contains(senders, resourceType(addr)) {
		if topic && !slices.Contains(receivers, resourceType(addr)) {
			return nil, errUnknown
		}
		return nil, nil
	}
	if !topic {
		return nil, xerrors.Wrap(errShape, "送り先の Topic の変数を参照していません")
	}
	if b.Body.Attributes["count"] != nil {
		placed, err := m.gated(id, b, callers)
		if err != nil {
			return nil, err
		}
		seen[id] = true
		if !placed {
			return nil, nil
		}
	}
	if resourceType(addr) == budgetType {
		return budgetIDs(id, b)
	}
	each := b.Body.Attributes["for_each"]
	if each == nil {
		return []string{id}, nil
	}
	expr := each.Expr
	if e, ok := expansions[id]; ok {
		seen[id] = true
		if err := m.check(b, e.pins); err != nil {
			return nil, err
		}
		if expr = m.locals[e.kinds]; expr == nil {
			return nil, xerrors.Wrapf(errShape, "locals の %s がありません", e.kinds)
		}
	}
	keys, err := m.keys(expr, 0)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, id+"["+k+"]")
	}

	return ids, nil
}

// gated は、count を持つ resource id を、callers のどれかが置くかを返します。
func (m *module) gated(id string, b *hclsyntax.Block, callers []*hclsyntax.Block) (bool, error) {
	g, ok := gates[id]
	if !ok {
		return false, xerrors.Wrap(errShape, "count を持つ送り手が gates にありません")
	}
	if err := m.check(b, g.pins); err != nil {
		return false, err
	}
	placed := false
	for _, c := range callers {
		v, err := literal(c, g.input)
		if err != nil {
			return false, err
		}
		if v != "true" && v != "false" {
			return false, xerrors.Wrapf(errShape, "%s が bool ではありません", g.input)
		}
		placed = placed || v == "true"
	}

	return placed, nil
}

// check は、resource b の式が pins のとおりかを確かめます。
func (m *module) check(b *hclsyntax.Block, pins []pin) error {
	for _, p := range pins {
		expr := m.lookup(b, p.where)
		if expr == nil {
			return xerrors.Wrapf(errShape, "%s がありません", p.where)
		}
		rng := expr.Range()
		got := strings.Join(strings.Fields(string(rng.SliceBytes(m.srcs[rng.Filename]))), " ")
		if got != p.text {
			return xerrors.Wrapf(errShape, "%s の式が、数え方の前提と違います（前提 %q、実際 %q）", p.where, p.text, got)
		}
	}

	return nil
}

// lookup は、pin の where が指す式を返します。無ければ nil です。
func (m *module) lookup(b *hclsyntax.Block, where string) hclsyntax.Expression {
	if name, ok := strings.CutPrefix(where, "local."); ok {
		return m.locals[name]
	}
	if ref, ok := strings.CutPrefix(where, "caller."); ok {
		if m.caller == nil {
			return nil
		}
		name, key, _ := strings.Cut(ref, ".")

		return objectValue(m.caller.locals[name], key)
	}
	if arg, ok := strings.CutPrefix(where, "arg."); ok {
		b, where = m.call, arg
	}
	if b == nil || b.Body.Attributes[where] == nil {
		return nil
	}

	return b.Body.Attributes[where].Expr
}

// objectValue は、object のリテラル expr の key の値を返します。無いか、2つ以上在るか、
// 読めない key が在って決められなければ nil です。
func objectValue(expr hclsyntax.Expression, key string) hclsyntax.Expression {
	obj, ok := expr.(*hclsyntax.ObjectConsExpr)
	if !ok {
		return nil
	}
	var value hclsyntax.Expression
	for _, item := range obj.Items {
		v, diags := item.KeyExpr.Value(nil)
		if diags.HasErrors() || v.Type() != cty.String || !v.IsKnown() || v.IsNull() {
			return nil
		}
		if v.AsString() != key {
			continue
		}
		if value != nil {
			return nil
		}
		value = item.ValueExpr
	}

	return value
}

// keys は、for_each の式の key を返します。object のリテラルと、同じ module の locals か resource への参照だけを読みます。
func (m *module) keys(expr hclsyntax.Expression, depth int) ([]string, error) {
	// 参照が輪になっていれば止める。Terraform の宣言は輪を持てない。
	if depth > 10 {
		return nil, xerrors.Wrap(errShape, "for_each の参照が輪になっています")
	}
	switch e := expr.(type) {
	case *hclsyntax.ObjectConsExpr:
		return literalKeys(e)
	case *hclsyntax.ScopeTraversalExpr:
		if next := m.referred(e.Traversal); next != nil {
			return m.keys(next, depth+1)
		}
	}

	return nil, xerrors.Wrap(errShape, "for_each の式から key を読めません")
}

// literalKeys は、object のリテラル e の key を返します。
func literalKeys(e *hclsyntax.ObjectConsExpr) ([]string, error) {
	keys := make([]string, 0, len(e.Items))
	for _, item := range e.Items {
		v, diags := item.KeyExpr.Value(nil)
		if diags.HasErrors() || !v.IsKnown() || v.IsNull() || v.Type() != cty.String || v.AsString() == "" {
			return nil, xerrors.Wrap(errShape, "for_each の key が文字列のリテラルではありません")
		}
		keys = append(keys, v.AsString())
	}
	if len(keys) == 0 {
		return nil, xerrors.Wrap(errNone, "for_each の key")
	}

	return keys, nil
}

// referred は、参照 t が指す locals の式か、resource の for_each の式を返します。無ければ nil です。
func (m *module) referred(t hcl.Traversal) hclsyntax.Expression {
	if len(t) != 2 {
		return nil
	}
	root := t.RootName()
	var name string
	switch step := t[1].(type) {
	case hcl.TraverseAttr:
		name = step.Name
	case hcl.TraverseIndex:
		if root != "local" || step.Key.Type() != cty.String || !step.Key.IsKnown() || step.Key.IsNull() {
			return nil
		}
		name = step.Key.AsString()
	default:
		return nil
	}
	if root == "local" {
		return m.locals[name]
	}
	if b := m.resources[root+"."+name]; b != nil && b.Body.Attributes["for_each"] != nil {
		return b.Body.Attributes["for_each"].Expr
	}

	return nil
}

// budgetIDs は、Budgets の notification block ごとの識別子を返します。key は種類としきい値です。
func budgetIDs(id string, b *hclsyntax.Block) ([]string, error) {
	var ids []string
	for _, n := range b.Body.Blocks {
		switch n.Type {
		case "dynamic":
			return nil, xerrors.Wrap(errShape, "Budgets の dynamic block は読みません")
		case "notification":
			if !refersTopic(n.Body) {
				return nil, xerrors.Wrapf(errShape, "%d 行目の notification が Topic の変数を参照していません", n.TypeRange.Start.Line)
			}
			kind, err := literal(n, "notification_type")
			if err != nil {
				return nil, err
			}
			threshold, err := literal(n, "threshold")
			if err != nil {
				return nil, err
			}
			ids = append(ids, fmt.Sprintf("%s[%s-%s]", id, kind, threshold))
		}
	}
	if len(ids) == 0 {
		return nil, xerrors.Wrap(errNone, "Budgets の notification")
	}

	return ids, nil
}

// refersTopic は、b の属性（入れ子の block を含み、lifecycle を除く）が Topic の ARN の変数を参照するかを返します。
func refersTopic(b *hclsyntax.Body) bool {
	for _, a := range b.Attributes {
		if slices.ContainsFunc(a.Expr.Variables(), isTopic) {
			return true
		}
	}
	for _, c := range b.Blocks {
		if c.Type != "lifecycle" && refersTopic(c.Body) {
			return true
		}
	}

	return false
}

// isTopic は、参照 t が Topic の ARN の変数か、変数の中の Topic の ARN を指すかを返します。
func isTopic(t hcl.Traversal) bool {
	return t.RootName() == "var" && slices.ContainsFunc(t[1:], func(step hcl.Traverser) bool {
		attr, ok := step.(hcl.TraverseAttr)

		return ok && topicVarRe.MatchString(attr.Name)
	})
}

// literal は、b の属性 name のリテラルの値を、文字列で返します。
func literal(b *hclsyntax.Block, name string) (string, error) {
	a := b.Body.Attributes[name]
	if a == nil {
		return "", xerrors.Wrapf(errShape, "%d 行目の %s に %s がありません", b.TypeRange.Start.Line, b.Type, name)
	}
	v, diags := a.Expr.Value(nil)
	if diags.HasErrors() || !v.IsKnown() || v.IsNull() {
		return "", xerrors.Wrapf(errShape, "%d 行目の %s がリテラルではありません", a.NameRange.Start.Line, name)
	}
	switch v.Type() {
	case cty.String:
		return v.AsString(), nil
	case cty.Bool:
		return strconv.FormatBool(v.True()), nil
	case cty.Number:
		return v.AsBigFloat().Text('f', -1), nil
	}

	return "", xerrors.Wrapf(errShape, "%d 行目の %s が文字列でも数でも bool でもありません", a.NameRange.Start.Line, name)
}

// listTF は、dir の下の `.tf` を base からの相対パスで返します。テスト（tests）と、参照用の root（reference）と、
// `.terraform` の下は除きます。symlink と `.tf.json` は読めない入力です。
func listTF(base, dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(filepath.Join(base, dir), func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
			if slices.Contains([]string{".terraform", "tests", "reference"}, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		case !d.Type().IsRegular() || strings.HasSuffix(p, ".tf.json"):
			return xerrors.Newf("%s は、通常の .tf ではありません", p)
		case strings.HasSuffix(p, ".tf"):
			rel, err := filepath.Rel(base, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, xerrors.Wrapf(errRead, readFormat, dir, err)
	}
	if len(files) == 0 {
		return nil, xerrors.Wrapf(errNone, "%s の .tf", dir)
	}

	return files, nil
}

func parse(base, rel string) (*hclsyntax.Body, []byte, error) {
	src, err := os.ReadFile(filepath.Clean(filepath.Join(base, filepath.FromSlash(rel))))
	if err != nil {
		return nil, nil, xerrors.Wrapf(errRead, readFormat, rel, err)
	}
	f, diags := hclsyntax.ParseConfig(src, rel, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, nil, xerrors.Wrapf(errRead, readFormat, rel, diags)
	}

	return f.Body.(*hclsyntax.Body), src, nil
}
