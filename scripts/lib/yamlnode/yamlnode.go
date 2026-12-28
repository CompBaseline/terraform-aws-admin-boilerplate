// Package yamlnode は、GitHub Actions の workflow を yaml.Node のまま読む部品を持ちます。workflow の形を照らす検査と、リリースの
// 記録が、同じ読み方で job と step を見る。
package yamlnode

import (
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/xerrors"
)

const (
	// NullTag は、空か null の値の tag。
	NullTag = "!!null"
	// mergeTag は、yaml のマージキー（<<）の解決後の tag です。
	mergeTag = "!!merge"
)

var (
	// ErrSyntax は、文書を YAML として読めないこと。
	ErrSyntax = xerrors.New("YAML として読めません")
	// ErrRoot は、文書の最上位が mapping でないこと。
	ErrRoot = xerrors.New("最上位が mapping ではありません")
	// ErrOpaque は、文書に1通りに読めない書き方が在ること。
	ErrOpaque = xerrors.New("1通りに読めない書き方です")
)

// docError は、文書を読めない理由。理由の文をそのまま出し、種類は kind で見分ける。
type docError struct {
	kind   error
	reason string
}

func (e docError) Error() string { return e.reason }

func (e docError) Unwrap() error { return e.kind }

// Document は、source の最上位の mapping を返します。YAML として読めない、最上位が mapping でない、1通りに読めない書き方
// （[Opaque]）が在る、は誤りで、その行（分からなければ 1）とともに返します。
func Document(source string) (*yaml.Node, int, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(source), &doc); err != nil {
		return nil, 1, docError{ErrSyntax, err.Error()}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, 1, ErrRoot
	}
	if line, what := Opaque(doc.Content[0]); line != 0 {
		return nil, line, docError{ErrOpaque, what + "は使えません"}
	}
	return doc.Content[0], 0, nil
}

// Lines は、並び steps の要素の行を順に返します。
func Lines(steps *yaml.Node) []int {
	out := make([]int, 0, len(steps.Content))
	for _, st := range steps.Content {
		out = append(out, st.Line)
	}
	return out
}

// Lookup は mapping の key の node と値の node を返します。無ければ両方 nil です。
func Lookup(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k := m.Content[i]; k.Kind == yaml.ScalarNode && k.Value == key {
			return k, m.Content[i+1]
		}
	}
	return nil, nil
}

// Scalar は、スカラーの node の値を返します。nil かスカラーでなければ空。
func Scalar(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// IsScalarMap は、node m が、値がすべてスカラーで、want とちょうど同じ mapping かを返します。
func IsScalarMap(m *yaml.Node, want map[string]string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	got := map[string]string{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i+1].Kind != yaml.ScalarNode {
			return false
		}
		got[m.Content[i].Value] = strings.TrimSpace(m.Content[i+1].Value)
	}
	return maps.Equal(got, want)
}

// OnlyKeys は、mapping m の key が keys のどれかだけであるかを返します。
func OnlyKeys(m *yaml.Node, keys ...string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if !slices.Contains(keys, m.Content[i].Value) {
			return false
		}
	}
	return true
}

// JoinPairs は、m を `名前: 値` の並びにして名前の順に連ねます。
func JoinPairs(m map[string]string) string {
	out := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, "`"+k+": "+m[k]+"`")
	}
	return strings.Join(out, "、")
}

// Needs は needs: の単一値と配列を読みます。どちらでもないか、要素がスカラーでなければ false を返します。
func Needs(v *yaml.Node) ([]string, bool) {
	switch v.Kind {
	case yaml.ScalarNode:
		if v.ShortTag() == NullTag {
			return []string{}, true // check-callers の区間が空のときの、印のコメントだけの needs:
		}
		return []string{v.Value}, true
	case yaml.SequenceNode:
		out := make([]string, 0, len(v.Content))
		for _, e := range v.Content {
			if e.Kind != yaml.ScalarNode {
				return nil, false
			}
			out = append(out, e.Value)
		}
		return out, true
	}
	return nil, false
}

// IfTerms は、if: の値 v を項に分けます。スカラーでないか、項の `&&` の積として読めなければ偽を返す。
func IfTerms(v *yaml.Node) ([]string, bool) {
	if v.Kind != yaml.ScalarNode {
		return nil, false
	}
	return TopLevelAnd(UnwrapExpr(v.Value))
}

// TopLevelAnd は、式 expr を括弧の外の `&&` で分けた項を、前後の空白を除いて返します。括弧の外に `||` があれば偽を返す。
// 引用符の中は見ない。
func TopLevelAnd(expr string) ([]string, bool) {
	var terms []string
	depth, start := 0, 0
	inQuote := false
	for i := 0; i < len(expr); i++ {
		switch c := expr[i]; {
		case c == '\'':
			inQuote = !inQuote
		case inQuote:
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && strings.HasPrefix(expr[i:], "||"):
			return nil, false
		case depth == 0 && strings.HasPrefix(expr[i:], "&&"):
			terms = append(terms, strings.TrimSpace(expr[start:i]))
			start = i + 2
			i++
		}
	}
	return append(terms, strings.TrimSpace(expr[start:])), true
}

// UnwrapExpr は、if: の値の前後の空白と、全体を囲む ${{ }} を除きます。
func UnwrapExpr(v string) string {
	s := strings.TrimSpace(v)
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") {
		s = strings.TrimSpace(s[3 : len(s)-2])
	}
	return s
}

// StepUses は、step の uses: の値を返します。無ければ空。
func StepUses(st *yaml.Node) string {
	if st.Kind != yaml.MappingNode {
		return ""
	}
	if _, v := Lookup(st, "uses"); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

// Opaque は、n の下を文書の順に辿り、1通りに読めない最初の node（マージキー、別名、スカラーでない mapping の
// キー、同じ mapping の2つ目の同じキー）の行とその種類を返します。無ければ行は 0 です。[Lookup] は同じキーの先頭だけを返すので、
// 2つ目を許すと検査しない値が残る。
func Opaque(n *yaml.Node) (int, string) {
	if n.Kind == yaml.AliasNode {
		return n.Line, "別名（*）"
	}
	keys := map[string]bool{}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			switch {
			case c.Kind != yaml.ScalarNode:
				return c.Line, "スカラーでないキー"
			case c.ShortTag() == mergeTag:
				return c.Line, "マージキー（<<）"
			case keys[c.Value]:
				return c.Line, "同じキー（" + c.Value + "）の2つ目"
			}
			keys[c.Value] = true
		}
		if line, what := Opaque(c); line != 0 {
			return line, what
		}
	}
	return 0, ""
}
