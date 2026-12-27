// notification-response-lint は、env から使うユースケースが Slack の Topic へ送る通知と、通知を受けた後の手順書の表が、
// 過不足なく対応することを検査します。通知を足した変更で手順の行が抜けても、ほかの検査は落ちないためです。
//
// 通知の種類は、usecases/ の `.tf` の resource のうち、型が senders に在るものから読みます。1つの resource が複数の通知を
// 送るとき（for_each の key、Budgets の notification block）は、その数に展開します。表の行は、対応する通知の識別子を
// `<!-- notification: <ユースケース>/<module>/<型>.<名前>[<key>] -->` の形で持ちます。1行に複数、複数の行に同じものを
// 置けます。手順書と同じ名前で始まる文書（訳）が在れば、それにも同じ検査を当てます。
//
// Topic の変数を参照する resource の型が、送り手でも受け手でもなければ落ちます。知らない経路の通知を黙って外さない
// ためです。解釈できない式、0件、構文の木と行の走査で数えた resource の数の食い違いも、落ちます（ADR-0702 決定13-15）。
// Topic の ARN を locals 経由で渡す、senders に無い型の resource は見つけません。
//
// 対応の崩れは終了コード 1、使い方の誤り・読めない入力・0件・食い違いは 2 です。
package main

import (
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
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/xerrors"
)

const (
	usecasesDir = "usecases"
	envDir      = "env"
	docFile     = "docs/setup/notification-response.md"

	budgetType  = "aws_budgets_budget"
	markerStart = "<!-- notification:"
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

// kindLocals は、for_each の key に環境ごとの値（アカウントなど）が混ざる resource と、通知の種類を key に持つ locals の名前です。
var kindLocals = map[string]string{
	"audit-evidence/landing/aws_cloudwatch_metric_alarm.replication": "replication_alarms",
}

var (
	errUsage      = xerrors.New("引数は取りません")
	errRead       = xerrors.New("読めません")
	errShape      = xerrors.New("宣言の形を解釈できません")
	errUnknown    = xerrors.New("Topic の変数を参照する resource の型が、送り手にも受け手にもありません")
	errNone       = xerrors.New("対象が0件です")
	errCount      = xerrors.New("構文の木と行の走査で、送り手の resource の数が合いません")
	errViolations = xerrors.New("通知と手順書の表が対応していません")

	senderLine = regexp.MustCompile(`(?m)^resource\s+"(` + strings.Join(senders, "|") + `)"`)
	markerRe   = regexp.MustCompile(`<!-- notification: (\S+) -->`)
	topicVarRe = regexp.MustCompile(`(^|_)topic_arn$`)
	usecaseRe  = regexp.MustCompile(`^(?:\.\./)+usecases/([a-z0-9-]+)$`)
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
		return nil, xerrors.Wrapf(errRead, "%s: %v", dir, err)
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
	src, err := os.ReadFile(filepath.Join(base, rel))
	if err != nil {
		return nil, xerrors.Wrapf(errRead, "%s: %v", rel, err)
	}
	var problems, rows []string
	table, header := false, 0
	var bare []string
	marked := false
	flush := func() {
		if marked {
			problems = append(problems, bare...)
		}
		table, marked, header, bare = false, false, 0, nil
	}
	for i, line := range strings.Split(string(src), "\n") {
		ids := markerRe.FindAllStringSubmatch(line, -1)
		if strings.Count(line, markerStart) != len(ids) {
			return nil, xerrors.Wrapf(errShape, "%s:%d の識別子の印", rel, i+1)
		}
		inTable := strings.HasPrefix(line, "|")
		if !inTable {
			flush()
			if len(ids) > 0 {
				problems = append(problems, fmt.Sprintf("%s:%d: 識別子の印が、表の行の外に在ります", rel, i+1))
			}
			continue
		}
		table = true
		header++
		for _, m := range ids {
			rows = append(rows, m[1])
			if !slices.Contains(declared, m[1]) {
				problems = append(problems, fmt.Sprintf("%s:%d: %s は、env から使うユースケースが送る通知ではありません", rel, i+1, m[1]))
			}
		}
		marked = marked || len(ids) > 0
		// 表の最初の2行は、見出しと区切り。
		if table && header > 2 && len(ids) == 0 {
			bare = append(bare, fmt.Sprintf("%s:%d: 通知の表の行に、識別子の印がありません", rel, i+1))
		}
	}
	flush()
	if len(rows) == 0 {
		return nil, xerrors.Wrapf(errNone, "%s の識別子の印", rel)
	}
	for _, d := range declared {
		if !slices.Contains(rows, d) {
			problems = append(problems, fmt.Sprintf("%s: 通知 %s の行がありません", rel, d))
		}
	}

	return problems, nil
}

// usedUsecases は、env/ の `.tf` の module が source に指すユースケースの名前を返します。
func usedUsecases(base string) ([]string, error) {
	files, err := listTF(base, envDir)
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, f := range files {
		body, _, err := parse(base, f)
		if err != nil {
			return nil, err
		}
		for _, b := range body.Blocks {
			if b.Type != "module" {
				continue
			}
			source, err := literal(b, "source")
			if err != nil {
				return nil, xerrors.Wrap(err, f)
			}
			if m := usecaseRe.FindStringSubmatch(source); m != nil {
				used[m[1]] = true
			}
		}
	}
	if len(used) == 0 {
		return nil, xerrors.Wrap(errNone, "env から使うユースケース")
	}

	return slices.Sorted(maps.Keys(used)), nil
}

// module は、ディレクトリ1つの resource と locals です。
type module struct {
	id        string // <ユースケース>/<internal の下のパス>。ユースケースの直下ならユースケースの名前だけ
	resources map[string]*hclsyntax.Block
	locals    map[string]hclsyntax.Expression
}

// notifications は、ユースケース used が送る通知の識別子を、辞書順に返します。
func notifications(base string, used []string) ([]string, error) {
	all := map[string]bool{}
	kinds := map[string]bool{}
	for _, u := range used {
		mods, err := modules(base, u)
		if err != nil {
			return nil, err
		}
		for _, m := range mods {
			for _, addr := range slices.Sorted(maps.Keys(m.resources)) {
				ids, err := m.expand(addr, kinds)
				if err != nil {
					return nil, xerrors.Wrapf(err, "%s/%s", m.id, addr)
				}
				for _, id := range ids {
					all[id] = true
				}
			}
		}
		for id := range kindLocals {
			if strings.HasPrefix(id, u+"/") && !kinds[id] {
				return nil, xerrors.Wrapf(errShape, "kindLocals の %s に当たる resource がありません", id)
			}
		}
	}
	if len(all) == 0 {
		return nil, xerrors.Wrap(errNone, "ユースケースが送る通知")
	}

	return slices.Sorted(maps.Keys(all)), nil
}

// modules は、ユースケース u の `.tf` をディレクトリごとにまとめます。テストと、参照用の root は読みません。
func modules(base, u string) ([]*module, error) {
	files, err := listTF(base, path.Join(usecasesDir, u))
	if err != nil {
		return nil, err
	}
	mods := map[string]*module{}
	parsed, scanned := 0, 0
	for _, f := range files {
		body, src, err := parse(base, f)
		if err != nil {
			return nil, err
		}
		dir := path.Dir(f)
		m := mods[dir]
		if m == nil {
			rel := strings.TrimPrefix(strings.TrimPrefix(dir, usecasesDir+"/"+u), "/")
			m = &module{id: path.Join(u, strings.TrimPrefix(rel, "internal/")), resources: map[string]*hclsyntax.Block{}, locals: map[string]hclsyntax.Expression{}}
			mods[dir] = m
		}
		if err := m.add(body); err != nil {
			return nil, xerrors.Wrap(err, f)
		}
		scanned += len(senderLine.FindAll(src, -1))
	}
	for _, m := range mods {
		for addr := range m.resources {
			if slices.Contains(senders, resourceType(addr)) {
				parsed++
			}
		}
	}
	if parsed != scanned {
		return nil, xerrors.Wrapf(errCount, "%s: 構文の木 %d、行の走査 %d", u, parsed, scanned)
	}

	return slices.SortedFunc(maps.Values(mods), func(a, b *module) int { return strings.Compare(a.id, b.id) }), nil
}

func (m *module) add(body *hclsyntax.Body) error {
	for _, b := range body.Blocks {
		switch b.Type {
		case "resource":
			if len(b.Labels) != 2 {
				return xerrors.Wrapf(errShape, "%d 行目の resource のラベル", b.TypeRange.Start.Line)
			}
			m.resources[b.Labels[0]+"."+b.Labels[1]] = b
		case "locals":
			for name, a := range b.Body.Attributes {
				m.locals[name] = a.Expr
			}
		}
	}

	return nil
}

func resourceType(addr string) string { t, _, _ := strings.Cut(addr, "."); return t }

// expand は、resource addr が送る通知の識別子を返します。送り手でなければ空です。
func (m *module) expand(addr string, kinds map[string]bool) ([]string, error) {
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
	if resourceType(addr) == budgetType {
		return budgetIDs(id, b)
	}
	each := b.Body.Attributes["for_each"]
	if each == nil {
		return []string{id}, nil
	}
	expr := hclsyntax.Expression(each.Expr)
	if name, ok := kindLocals[id]; ok {
		kinds[id] = true
		if expr = m.locals[name]; expr == nil {
			return nil, xerrors.Wrapf(errShape, "locals の %s がありません", name)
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

// keys は、for_each の式の key を返します。object のリテラルと、同じ module の locals か resource への参照だけを読みます。
func (m *module) keys(expr hclsyntax.Expression, depth int) ([]string, error) {
	// 参照が輪になっていれば止める。Terraform の宣言は輪を持てない。
	if depth > 10 {
		return nil, xerrors.Wrap(errShape, "for_each の参照が輪になっています")
	}
	switch e := expr.(type) {
	case *hclsyntax.ObjectConsExpr:
		var keys []string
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
	case *hclsyntax.ScopeTraversalExpr:
		if len(e.Traversal) != 2 {
			break
		}
		name := e.Traversal[1].(hcl.TraverseAttr).Name
		if root := e.Traversal.RootName(); root != "local" {
			if b := m.resources[root+"."+name]; b != nil && b.Body.Attributes["for_each"] != nil {
				return m.keys(b.Body.Attributes["for_each"].Expr, depth+1)
			}
		} else if l := m.locals[name]; l != nil {
			return m.keys(l, depth+1)
		}
	}

	return nil, xerrors.Wrap(errShape, "for_each の式から key を読めません")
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
		for _, t := range a.Expr.Variables() {
			if t.RootName() != "var" {
				continue
			}
			for _, step := range t[1:] {
				if attr, ok := step.(hcl.TraverseAttr); ok && topicVarRe.MatchString(attr.Name) {
					return true
				}
			}
		}
	}
	for _, c := range b.Blocks {
		if c.Type != "lifecycle" && refersTopic(c.Body) {
			return true
		}
	}

	return false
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
	case cty.Number:
		return v.AsBigFloat().Text('f', -1), nil
	}

	return "", xerrors.Wrapf(errShape, "%d 行目の %s が文字列でも数でもありません", a.NameRange.Start.Line, name)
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
		return nil, xerrors.Wrapf(errRead, "%s: %v", dir, err)
	}
	if len(files) == 0 {
		return nil, xerrors.Wrapf(errNone, "%s の .tf", dir)
	}

	return files, nil
}

func parse(base, rel string) (*hclsyntax.Body, []byte, error) {
	src, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(rel)))
	if err != nil {
		return nil, nil, xerrors.Wrapf(errRead, "%s: %v", rel, err)
	}
	f, diags := hclsyntax.ParseConfig(src, rel, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, nil, xerrors.Wrapf(errRead, "%s: %v", rel, diags)
	}

	return f.Body.(*hclsyntax.Body), src, nil
}
