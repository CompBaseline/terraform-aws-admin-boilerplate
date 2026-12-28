package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/xerrors"
	"scripts/lib/yamlnode"
)

const (
	formDiagram = "diagram"
	formTable   = "table"
)

// 線の端の名指し（[clause] の In と Names）。
const (
	endFrom = "from"
	endTo   = "to"
)

// frameType は、宣言しないで `in` に書ける枠の種類です。AZ は resource でなく、subnet の属性からだけ分かる。
const frameType = "tv_aws_az"

type decl struct {
	// Omit は、どの usecase でも図と表に載せない resource の種類。
	Omit     []omission `json:"omit"`
	Usecases []usecase  `json:"usecases"`
}

type usecase struct {
	Name string `json:"name"`
	// Form は diagram か table。
	Form string `json:"form"`
	// Calls は、見本の plan のうち読む、最上位の module の呼び出しの名前。
	Calls []string `json:"calls"`
	// OtherCalls は、Calls のほかの呼び出しを読まない理由。ほかの呼び出しが在るときだけ書く。中の resource は [scope] が照らす。
	OtherCalls string        `json:"other_calls,omitempty"`
	Parts      []part        `json:"parts"`
	Outside    []outsidePart `json:"outside,omitempty"`
	Lines      []line        `json:"lines,omitempty"`
	Omit       []omission    `json:"omit,omitempty"`
}

// part は、plan の resource から取る部品です。当たる resource が複数で Each が無ければ、1つの部品に数を添えて出す。
type part struct {
	// ID は `<resource の種類>.<名前>`。種類は Match の種類と同じにする（図のアイコンは種類で決まる）。表では書かない。
	ID    string   `json:"id,omitempty"`
	Label string   `json:"label,omitempty"`
	Match selector `json:"match"`
	// Each を書くと、resource ごとに部品を1つ作る。ID・Label・In の `${名前}` は、Pattern の名前付きの組で置き換える。
	Each *each `json:"each,omitempty"`
	// In は、部品を入れる枠を外側から並べたもの。
	In []string `json:"in,omitempty"`
	// Attrs は、図に値を出す属性の名前。
	Attrs []string `json:"attrs,omitempty"`
}

// each は、resource ごとの部品の名前の取り出し方です。
type each struct {
	// Value は、読む属性の名前。`key` は address の最後の `["..."]` の中。
	Value   string `json:"value"`
	Pattern string `json:"pattern"`
}

// outsidePart は、usecase の外の部品です。plan に無いので、何を根拠に描くかを Reason に書く。
type outsidePart struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

// line は、部品の間の線です。Proof か Unverified のちょうど一方を持つ。
type line struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
	// Proof は、線が在ることを plan の値で確かめる条件。すべて成り立てば線が在るとみなす。
	Proof []clause `json:"proof,omitempty"`
	// Unverified は、plan の値で確かめられない理由。端のどちらかが usecase の外に在る線にだけ書ける。
	Unverified string `json:"unverified,omitempty"`
}

// clause は、根拠の resource の Path の値が、線の端 Names の resource の属性 Attr か、決まった字面 Text を名指していることを
// 求める条件です。Text は、端が usecase の外に在って plan に無いときに使う。
type clause struct {
	// In は、根拠の resource を線の端で選ぶ。Match と一方だけ書く。
	In string `json:"in,omitempty"`
	// Match は、根拠の resource を種類と address で選ぶ。当たった resource は、線として描いたものに数える。
	Match *selector `json:"match,omitempty"`
	Path  string    `json:"path"`
	Names string    `json:"names,omitempty"`
	Attr  string    `json:"attr,omitempty"`
	Text  string    `json:"text,omitempty"`
	// Every は、Path の値のすべてに Text を求める。書かなければ、1つでよい。
	Every bool `json:"every,omitempty"`
}

type selector struct {
	Type    string `json:"type"`
	Address string `json:"address,omitempty"`
}

type omission struct {
	Type    string `json:"type"`
	Address string `json:"address,omitempty"`
	Reason  string `json:"reason"`
}

var (
	idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[A-Za-z0-9_${}]+$`)
	// asciiLabel は、図の中の文字。描くイメージは日本語の字形を持たない。
	asciiLabel = regexp.MustCompile(`^[ -~]+$`)
)

var (
	errDecl  = xerrors.New("❌ 図の宣言が使えません")
	errPlan  = xerrors.New("❌ 図の宣言と見本の plan が食い違います")
	errInput = xerrors.New("❌ 入力を読めません")
)

// readDecl は、図の宣言を読み、plan を見ずに分かる誤りがあれば errDecl を返します。
func readDecl(file string) (decl, error) {
	raw, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return decl{}, xerrors.Join(errInput, xerrors.Wrap(err, file))
	}
	d, err := parseDecl(raw)
	if err != nil {
		return decl{}, xerrors.Wrap(err, file)
	}

	return d, nil
}

// parseDecl は、raw を宣言として解釈します。知らないキーと、値の後ろに残る字面は誤りにする。
func parseDecl(raw []byte) (decl, error) {
	var d decl
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return decl{}, xerrors.Wrapf(errDecl, "解釈できません: %v", err)
	}
	if _, err := dec.Token(); !xerrors.Is(err, io.EOF) {
		return decl{}, xerrors.Wrap(errDecl, "宣言の後ろに余分な字面があります")
	}
	// encoding/json は同じキーの先の値を黙って捨てるので、YAML として読んで重複を落とす。
	root, line, err := yamlnode.Document(string(raw))
	if err != nil {
		return decl{}, xerrors.Wrapf(errDecl, "%d 行目: %v", line, err)
	}
	if k := oddKey(root); k != nil {
		return decl{}, xerrors.Wrapf(errDecl, "%d 行目: キー %q は小文字と `_` だけにします", k.Line, k.Value)
	}
	var p problems
	if len(d.Usecases) == 0 {
		p.add("usecase が1つもありません")
	}
	seen := map[string]bool{}
	for _, o := range d.Omit {
		checkOmission(&p, "共通の omit", o)
		if o.Address != "" {
			p.add("共通の omit の %s は、address で絞れません", o.Type)
		}
		if seen["omit "+o.Type] {
			p.add("共通の omit に %s が2つあります", o.Type)
		}
		seen["omit "+o.Type] = true
	}
	for _, u := range d.Usecases {
		if u.Name == "" {
			p.add("名前の無い usecase があります")
		}
		if seen[u.Name] {
			p.add("%s: usecase が2つあります", u.Name)
		}
		seen[u.Name] = true
		checkUsecase(&p, u)
	}

	return d, p.err(errDecl)
}

// problemMark は、誤りの1件ずつの行の先頭です。
const problemMark = "  - "

// problems は、見つけた誤りを貯めて、まとめて1つのエラーにします。
type problems []string

func (p *problems) add(format string, args ...any) {
	*p = append(*p, fmt.Sprintf(format, args...))
}

func (p problems) err(kind error) error {
	if len(p) == 0 {
		return nil
	}

	return xerrors.Wrap(kind, "\n"+problemMark+strings.Join(p, "\n"+problemMark))
}

func checkOmission(p *problems, where string, o omission) {
	if o.Type == "" || strings.TrimSpace(o.Reason) == "" {
		p.add("%s: omit の %q に、種類か理由がありません", where, o.Type)
	}
}

// checkUsecase は、usecase 1つの宣言を、plan を見ずに確かめます。
func checkUsecase(p *problems, u usecase) {
	if len(u.Calls) == 0 {
		p.add("%s: calls が空です", u.Name)
	}
	if len(u.Parts) == 0 {
		p.add("%s: 載せる部品が1つもありません", u.Name)
	}
	for _, o := range u.Omit {
		checkOmission(p, u.Name, o)
	}
	switch u.Form {
	case formTable:
		checkTable(p, u)
	case formDiagram:
		checkDiagram(p, u)
	default:
		p.add("%s: form は %s か %s です（%q）", u.Name, formDiagram, formTable, u.Form)
	}
}

// checkTable は、表の部品が名前と選び方だけを持つことを確かめます。
func checkTable(p *problems, u usecase) {
	if len(u.Outside)+len(u.Lines) > 0 {
		p.add("%s: 表に、usecase の外の部品と線は書けません", u.Name)
	}
	seen := map[string]bool{}
	for _, t := range u.Parts {
		if t.Label == "" || t.Match.Type == "" {
			p.add("%s: 表の部品 %q に、名前か種類がありません", u.Name, t.Label)
		}
		if t.ID != "" || t.Each != nil || len(t.In)+len(t.Attrs) > 0 {
			p.add("%s: 表の部品 %q に、図だけの項があります", u.Name, t.Label)
		}
		if seen[t.Label] {
			p.add("%s: 表の部品 %q が2つあります", u.Name, t.Label)
		}
		seen[t.Label] = true
	}
}

// checkDiagram は、図の部品・枠・線の名指しが宣言の中で閉じていることを確かめます。
func checkDiagram(p *problems, u usecase) {
	inPlan := map[string]bool{}
	ids := map[string]bool{}
	for _, t := range u.Parts {
		checkID(p, u.Name, t.ID, t.Label, len(t.Attrs) == 0, ids)
		inPlan[t.ID] = true
		if kind, _, _ := strings.Cut(t.ID, "."); kind != t.Match.Type {
			p.add("%s: %s の種類が、選ぶ resource の種類 %q と違います", u.Name, t.ID, t.Match.Type)
		}
		if t.Each == nil && strings.Contains(t.ID+t.Label+strings.Join(t.In, ""), "${") {
			p.add("%s: %s は each を持たないのに `${` を使っています", u.Name, t.ID)
		}
		if t.Each != nil {
			checkEach(p, u.Name, t)
		}
	}
	for _, o := range u.Outside {
		checkID(p, u.Name, o.ID, o.Label, true, ids)
		if strings.TrimSpace(o.Reason) == "" {
			p.add("%s: usecase の外の部品 %s に、理由がありません", u.Name, o.ID)
		}
	}
	checkFrames(p, u, ids)
	seen := map[string]bool{}
	for _, l := range u.Lines {
		checkLine(p, u.Name, l, ids, inPlan)
		if seen[l.From+" "+l.To] {
			p.add("%s: 線 %s が2つあります", u.Name, l)
		}
		seen[l.From+" "+l.To] = true
	}
}

// checkID は、部品の id と名前の形と、id が ids に無いことを確かめ、id を ids に足します。
func checkID(p *problems, name, id, label string, needLabel bool, ids map[string]bool) {
	if !idPattern.MatchString(id) {
		p.add("%s: 部品の id %q は `<種類>.<名前>` の形ではありません", name, id)
	}
	if ids[id] {
		p.add("%s: 部品の id %s が2つあります", name, id)
	}
	ids[id] = true
	if label == "" && needLabel || label != "" && !asciiLabel.MatchString(label) {
		p.add("%s: %s の label %q は、ASCII の1字以上にします（描くイメージは日本語の字形を持たない）", name, id, label)
	}
}

// checkFrames は、部品を入れる枠が、宣言した部品 ids か、種類が [frameType] の id であることを確かめます。
func checkFrames(p *problems, u usecase, ids map[string]bool) {
	for _, t := range u.Parts {
		for _, f := range t.In {
			if !ids[f] && !strings.HasPrefix(f, frameType+".") {
				p.add("%s: %s を入れる枠 %s が、宣言にありません", u.Name, t.ID, f)
			}
		}
	}
}

// keyPattern は、宣言のキーの形です。encoding/json は大文字と小文字を区別せずに項へ入れるので、`CALLS` が `calls` を上書きする。
var keyPattern = regexp.MustCompile(`^[a-z_]+$`)

// oddKey は、n の中の [keyPattern] に合わない最初のキーを返します。無ければ nil。
func oddKey(n *yaml.Node) *yaml.Node {
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && !keyPattern.MatchString(c.Value) {
			return c
		}
		if k := oddKey(c); k != nil {
			return k
		}
	}

	return nil
}

// placeholder は、each の組の値で置き換わる字面です。
var placeholder = regexp.MustCompile(`\$\{([^{}]*)\}`)

// checkEach は、部品 t の each が読め、置き換える名前がどれも pattern の組に在ることを確かめます。組に無い名前は、置き換えると
// 黙って空になる。
func checkEach(p *problems, name string, t part) {
	re, err := regexp.Compile(t.Each.Pattern)
	if err != nil || t.Each.Value == "" || !strings.Contains(t.ID, "${") {
		p.add("%s: %s の each は、読む属性と、解釈できる正規表現と、id の中の `${名前}` を要します", name, t.ID)

		return
	}
	for _, s := range append([]string{t.ID, t.Label}, t.In...) {
		for _, m := range placeholder.FindAllStringSubmatch(s, -1) {
			if m[1] == "" || !slices.Contains(re.SubexpNames(), m[1]) {
				p.add("%s: %s の置き換え %s が、each の pattern の組にありません", name, t.ID, m[0])
			}
		}
		if strings.Contains(placeholder.ReplaceAllString(s, ""), "$") {
			p.add("%s: %s の %q の `$` は、`${名前}` の形だけにします", name, t.ID, s)
		}
	}
}

func (l line) String() string { return l.From + " → " + l.To }

// checkLine は、線1本の両端と、根拠の書き方を確かめます。
func checkLine(p *problems, name string, l line, ids, inPlan map[string]bool) {
	for _, end := range []string{l.From, l.To} {
		if !ids[end] {
			p.add("%s: 線 %s の端 %q が、宣言にありません", name, l, end)
		}
	}
	if l.Label != "" && !asciiLabel.MatchString(l.Label) {
		p.add("%s: 線 %s の label %q は、ASCII だけにします", name, l, l.Label)
	}
	if l.Unverified != "" && inPlan[l.From] && inPlan[l.To] {
		p.add("%s: 線 %s は両端とも usecase の中に在るので、unverified でなく proof を書きます", name, l)
	}
	if (len(l.Proof) == 0) == (strings.TrimSpace(l.Unverified) == "") {
		p.add("%s: 線 %s は、proof か unverified（理由）のちょうど一方を持ちます", name, l)
	}
	for _, c := range l.Proof {
		checkClause(p, name, l, c, inPlan)
	}
}

// checkClause は、線 l の根拠の条件 c が、根拠と名指しの選び方をちょうど一通りだけ持つことを確かめます。
func checkClause(p *problems, name string, l line, c clause, inPlan map[string]bool) {
	if (c.In == "") == (c.Match == nil) || c.Path == "" || c.Match != nil && c.Match.Type == "" {
		p.add("%s: 線 %s の proof は、in か match のちょうど一方と、path を要します", name, l)
	}
	if (c.Text == "") == (c.Names == "") || (c.Names == "") != (c.Attr == "") {
		p.add("%s: 線 %s の proof は、names と attr の組か、text のちょうど一方を要します", name, l)
	}
	if c.Every && c.Text == "" {
		p.add("%s: 線 %s の proof の every は、text と一緒に書きます", name, l)
	}
	end := map[string]string{endFrom: l.From, endTo: l.To}
	for _, e := range []string{c.In, c.Names} {
		if e != "" && !inPlan[end[e]] {
			p.add("%s: 線 %s の proof の端 %q は、%s か %s で、usecase の中の部品にします", name, l, e, endFrom, endTo)
		}
	}
}
