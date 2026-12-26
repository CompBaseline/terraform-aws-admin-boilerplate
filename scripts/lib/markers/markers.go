// Package markers は、ファイルの中に置いた印を頭に、その区間を取り除く。
//
// 印はコメントの中に置く（`//`、`#`、`<!--` のあと）。名前空間ごとに次の形を持つ。
//
//	<ns>:begin … <ns>:end           印の行を含めて区間を消す。入れ子は深さで数える
//	<ns>:line                       その行を消す
//	<ns>:replace-begin … <ns>:replace-with … <ns>:replace-end
//	                                replace-with より前を消し、後ろの行を戻す
//
// replace-with の後ろの行は `= ` を付けたコメントで書く（`# = x`、`// = x`、`<!-- = x -->`）。
// 取り除くと、字下げを残してコメントと `= ` を外した行になる。replace-with は省いてよく、
// そのときは区間を消すだけになる。replace の区間は入れ子にできない。
//
// 区間を消すのが [Markers.Strip]、印だけを外して区間の中身を残すのが [Markers.Keep] である。
//
// 名前空間に続く語が上のどれでもない印はエラーにする。綴りを誤った印は、黙って残ると
// 取り除いたはずの記述が残る。
package markers

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"scripts/lib/xerrors"
)

var (
	// ErrUnknownMarker は、名前空間に続く語が既知の形でない印があることを表す。
	ErrUnknownMarker = xerrors.New("解釈できない印があります")
	// ErrUnbalanced は、begin と end、または replace の印の対応が取れていないことを表す。
	ErrUnbalanced = xerrors.New("印の対応が取れていません")
	// ErrNestedReplace は、replace の区間の中に replace-begin があることを表す。
	ErrNestedReplace = xerrors.New("replace の区間は入れ子にできません")
	// ErrCrossing は、名前空間の違う2つの区間が、入れ子にならずに重なることを表す。
	ErrCrossing = xerrors.New("名前空間の違う印の区間が交差しています")
	// ErrBadReplacement は、replace-with の後ろの行が `= ` の形のコメントでないことを表す。
	ErrBadReplacement = xerrors.New("replace-with の後ろの行が `= ` の形ではありません")
)

// 印の語。
const (
	kindBegin        = "begin"
	kindEnd          = "end"
	kindLine         = "line"
	kindReplaceBegin = "replace-begin"
	kindReplaceWith  = "replace-with"
	kindReplaceEnd   = "replace-end"
)

// stashed は、replace-with の後ろの1行。字下げ、コメント、`= ` の順に並ぶ。
var stashed = regexp.MustCompile(`^([ \t]*)(?:(?://|#)[ \t]*=[ \t]?(.*)|<!--[ \t]*=[ \t]?(.*?)[ \t]*-->)$`)

// anyMarker は、どの名前空間かを問わない印。
var anyMarker = regexp.MustCompile(`(?://|#|<!--)[ \t]*[a-z0-9-]+:(?:begin|end|line|replace-begin|replace-with|replace-end)\b`)

// Markers は、1つの名前空間の印を扱う。
type Markers struct {
	ns string
	re *regexp.Regexp
	// loose は、大文字小文字やコメント記号の違いを問わずに名前空間を探す。re が拾わずに loose が
	// 拾う行は、綴りの揺れた印である。
	loose *regexp.Regexp
	// tail は、行の中の印と、その前の空白。HTML コメントは閉じまで、ほかは行末までを印とする。
	tail *regexp.Regexp
}

// New は、名前空間 ns の印を扱う Markers を返します。
func New(ns string) Markers {
	return Markers{
		ns:    ns,
		re:    regexp.MustCompile(`(?://|#|<!--)[ \t]*` + regexp.QuoteMeta(ns) + `:([A-Za-z0-9_-]*)`),
		loose: regexp.MustCompile(`(?i)` + regexp.QuoteMeta(ns) + `[ \t]*:[a-z]`),
		tail:  regexp.MustCompile(`[ \t]*(?:<!--[ \t]*` + regexp.QuoteMeta(ns) + `:[A-Za-z0-9_-]*.*?-->|(?://|#)[ \t]*` + regexp.QuoteMeta(ns) + `:.*$)`),
	}
}

// Count は、content にある印の数を返します。解釈できない印があればエラーを返します。
func (m Markers) Count(content string) (int, error) {
	n := 0
	for i, line := range strings.Split(content, "\n") {
		_, ok, err := m.kind(line)
		if err != nil {
			return 0, xerrors.Wrapf(err, "%d 行目", i+1)
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// Strip は、content から印の区間を取り除いた内容を返します。
//
// 印の対応が取れない、解釈できない印がある、replace-with の後ろの行が `= ` の形でない、の
// いずれかならエラーを返し、内容は返しません。エラーには行番号を付けます。
func (m Markers) Strip(content string) (string, error) { return m.rewrite(content, false) }

// Keep は、content から印だけを外し、区間の中身を残した内容を返します。line の印は行に残る字を残し、replace の区間は
// replace-with より前を残して後ろの行を捨てる。エラーは [Markers.Strip] と同じ。
func (m Markers) Keep(content string) (string, error) { return m.rewrite(content, true) }

// rewrite は、[Markers.Strip]（keep が false）と [Markers.Keep]（true）の本体です。
func (m Markers) rewrite(content string, keep bool) (string, error) {
	lines := strings.Split(content, "\n")
	// CRLF のファイルは行末の \r を外して解釈し、書き戻すときに付け直す。
	crlf := strings.Contains(content, "\r\n")
	if crlf {
		for i := range lines {
			lines[i] = strings.TrimSuffix(lines[i], "\r")
		}
	}
	st := stripState{out: make([]string, 0, len(lines)), body: keep}
	for i, line := range lines {
		no := i + 1
		kind, ok, err := m.kind(line)
		if err != nil {
			return "", xerrors.Wrapf(err, "%d 行目", no)
		}
		if keep && ok && kind == kindLine {
			if line, err = m.untail(line); err != nil {
				return "", xerrors.Wrapf(err, "%d 行目", no)
			}
			// 印だけの行は落とし、字の残る行は印でない行として読む。
			if ok = strings.TrimSpace(line) == ""; ok {
				st.seam = true

				continue
			}
		}
		if st.replace != replaceOutside {
			err = st.inReplace(no, line, kind, ok)
		} else {
			err = st.outside(no, line, kind, ok)
		}
		if err != nil {
			return "", err
		}
	}
	if err := st.finish(); err != nil {
		return "", err
	}
	if crlf {
		return strings.Join(st.out, "\r\n"), nil
	}
	return strings.Join(st.out, "\n"), nil
}

// untail は、line の印の行から、印とその前の空白を外します。`//` と `#` の印は行末までを外すので、その中に別の名前空間の印が
// 続く行は ErrUnknownMarker にする。
func (m Markers) untail(line string) (string, error) {
	at := m.tail.FindStringIndex(line)
	if at == nil || len(anyMarker.FindAllString(line[at[0]:at[1]], -1)) > 1 {
		return "", xerrors.Wrapf(ErrUnknownMarker, "%s: の印を外すと、同じコメントに続く別の印も消えます", m.ns)
	}
	return line[:at[0]] + line[at[1]:], nil
}

// replace の区間の中での位置。
const (
	replaceOutside = iota // 区間の外
	replaceBefore         // replace-with より前
	replaceAfter          // replace-with より後ろ
)

// stripState は、Strip が行を順に読む間の状態。
type stripState struct {
	out []string
	// body は、区間の中身を残し、replace-with の後ろの行を捨てることを表す。
	body bool
	// seam は、直前に行を取り除いたことを表す。取り除いた跡に空行が2つ並ぶのを避ける。
	seam         bool
	depth        int
	replace      int
	replaceStart int
	blockStart   int
}

// keep は、line を出力へ足す。取り除いた跡で、空行が2つ並ぶことになる空行は足さない。
func (s *stripState) keep(line string) {
	if s.seam && strings.TrimSpace(line) == "" && len(s.out) > 0 && strings.TrimSpace(s.out[len(s.out)-1]) == "" {
		return
	}
	s.seam = false
	s.out = append(s.out, line)
}

// inReplace は、replace の区間の中の no 行目（line、印なら ok と語 kind）を読む。replace-with の後ろの行は戻し、
// それより前の行は消す。区間の中の replace-begin は ErrNestedReplace、ほかの印の誤った並びは ErrUnbalanced、戻す行の
// 形の誤りは ErrBadReplacement。
func (s *stripState) inReplace(no int, line, kind string, ok bool) error {
	switch {
	case ok && kind == kindReplaceBegin:
		return xerrors.Wrapf(ErrNestedReplace, "%d 行目", no)
	case ok && kind == kindReplaceWith:
		if s.replace == replaceAfter {
			return xerrors.Wrapf(ErrUnbalanced, "%d 行目: replace-with が2回あります", no)
		}
		s.replace = replaceAfter
	case ok && kind == kindReplaceEnd:
		s.replace = replaceOutside
		s.seam = true
	case ok:
		return xerrors.Wrapf(ErrUnbalanced, "%d 行目: replace の区間の中に %s があります", no, kind)
	case s.replace == replaceAfter:
		restored, err := restore(line)
		if err != nil {
			return xerrors.Wrapf(err, "%d 行目", no)
		}
		if s.body {
			s.seam = true
		} else if s.depth == 0 {
			s.keep(restored)
		}
	case s.body:
		s.keep(line)
	default:
		s.seam = true
	}
	return nil
}

// outside は、replace の区間の外の no 行目（line、印なら ok と語 kind）を読む。begin と end の深さを数え、深さ 0 の
// 印でない行を残す。begin の無い end と replace-begin の無い replace の印は ErrUnbalanced。
func (s *stripState) outside(no int, line, kind string, ok bool) error {
	switch {
	case ok && kind == kindBegin:
		s.seam = true
		if s.depth == 0 {
			s.blockStart = no
		}
		s.depth++
	case ok && kind == kindEnd:
		if s.depth == 0 {
			return xerrors.Wrapf(ErrUnbalanced, "%d 行目: begin の無い end です", no)
		}
		s.depth--
		s.seam = true
	case ok && kind == kindLine:
		s.seam = true
	case ok && kind == kindReplaceBegin:
		s.seam = true
		s.replace = replaceBefore
		s.replaceStart = no
	case ok:
		return xerrors.Wrapf(ErrUnbalanced, "%d 行目: replace-begin の無い %s です", no, kind)
	case s.depth == 0 || s.body:
		s.keep(line)
	default:
		s.seam = true
	}
	return nil
}

// finish は、読み終えたときに replace の区間か begin の区間が閉じていなければ ErrUnbalanced を返す。
func (s *stripState) finish() error {
	if s.replace != replaceOutside {
		return xerrors.Wrapf(ErrUnbalanced, "%d 行目の replace-begin が閉じていません", s.replaceStart)
	}
	if s.depth != 0 {
		return xerrors.Wrapf(ErrUnbalanced, "%d 行目の begin が閉じていません", s.blockStart)
	}
	return nil
}

// kind は、line にある印の語を返します。印が無ければ ok は false。
func (m Markers) kind(line string) (kind string, ok bool, err error) {
	if !m.mentions(line) {
		return "", false, nil
	}
	matches := m.re.FindAllStringSubmatch(line, -1)
	if len(matches) == 0 {
		if m.loose.MatchString(line) {
			return "", false, xerrors.Wrapf(ErrUnknownMarker, "%s: の印の綴りが揺れています（小文字で、//・#・<!-- の直後に置く）", m.ns)
		}
		return "", false, nil
	}
	if len(matches) > 1 {
		return "", false, xerrors.Wrapf(ErrUnknownMarker, "1行に印が %d 個あります", len(matches))
	}
	switch k := matches[0][1]; k {
	case kindBegin, kindEnd, kindLine, kindReplaceBegin, kindReplaceWith, kindReplaceEnd:
		return k, true, nil
	default:
		return "", false, xerrors.Wrapf(ErrUnknownMarker, "%s:%s", m.ns, k)
	}
}

// mentions は、line の `:` の直前（空白を除く）に、大文字と小文字を区別せずに名前空間が在るかを返します。無い行は re にも loose にも
// 当たらないので、行ごとに正規表現へ掛けるのを省く。
func (m Markers) mentions(line string) bool {
	for i := range len(line) {
		if line[i] != ':' {
			continue
		}
		head := strings.TrimRight(line[:i], " \t")
		at := len(head)
		for range len(m.ns) {
			_, size := utf8.DecodeLastRuneInString(head[:at])
			at -= size
		}
		if strings.EqualFold(head[at:], m.ns) {
			return true
		}
	}
	return false
}

// restore は、replace-with の後ろの1行からコメントと `= ` を外します。
func restore(line string) (string, error) {
	g := stashed.FindStringSubmatch(line)
	if g == nil {
		return "", ErrBadReplacement
	}
	if g[3] != "" || strings.HasPrefix(strings.TrimSpace(line), "<!--") {
		return g[1] + g[3], nil
	}
	return g[1] + g[2], nil
}

// Layout は、1つのファイルの、名前空間1つの印の在りか。行番号は1から数える。
type Layout struct {
	// InRegion は、行番号ごとに、その行が印の区間に含まれるか（印の行を含む）。添字0は使わない。
	InRegion []bool
	// Marks は、印の行の行番号を昇順に並べたもの。
	Marks []int
	// Regions は、区間（入れ子の内側も含む）の、最初と最後の行番号（印の行を含む）を、閉じた順に並べたもの。
	Regions [][2]int
}

// Layout は、content の印の区間と印の行を返します。印の解釈に失敗するときは、[Markers.Strip] と同じエラーを返します。
func (m Markers) Layout(content string) (Layout, error) {
	if _, err := m.Strip(content); err != nil {
		return Layout{}, err
	}
	lines := strings.Split(content, "\n")
	l := Layout{InRegion: make([]bool, len(lines)+1)}
	var open []int
	for i, line := range lines {
		no := i + 1
		kind, ok, _ := m.kind(strings.TrimSuffix(line, "\r"))
		l.InRegion[no] = ok || len(open) > 0
		if !ok {
			continue
		}
		l.Marks = append(l.Marks, no)
		switch kind {
		case kindBegin, kindReplaceBegin:
			open = append(open, no)
		case kindEnd, kindReplaceEnd:
			l.Regions = append(l.Regions, [2]int{open[len(open)-1], no})
			open = open[:len(open)-1]
		}
	}
	return l, nil
}

// Crossing は、content の名前空間 nss の区間が、名前空間をまたいで交差しないことを確かめます。交差すれば、位置を添えて
// ErrCrossing を返す。交差した区間は、取り除く順で結果が変わる。印の解釈に失敗するときは [Markers.Strip] と同じエラーを返す。
func Crossing(content string, nss []string) error {
	var spans []span
	marks := map[int]string{}
	for _, ns := range nss {
		l, err := New(ns).Layout(content)
		if err != nil {
			return err
		}
		for _, r := range l.Regions {
			spans = append(spans, span{ns: ns, first: r[0], last: r[1]})
		}
		// 区間の端の行に別の名前空間の印があると、その行だけが先に消えて、区間が閉じなくなる。
		for _, no := range l.Marks {
			if other, ok := marks[no]; ok {
				return xerrors.Wrapf(ErrCrossing, "%d 行目に %s と %s の印があります", no, other, ns)
			}
			marks[no] = ns
		}
	}
	slices.SortFunc(spans, func(a, b span) int { return a.first - b.first })
	for i, a := range spans {
		for _, b := range spans[i+1:] {
			if a.ns != b.ns && b.first < a.last && b.last > a.last {
				return xerrors.Wrapf(ErrCrossing, "%s の %d-%d 行目と %s の %d-%d 行目", a.ns, a.first, a.last, b.ns, b.first, b.last)
			}
		}
	}
	return nil
}

// span は、名前空間 ns の区間の、最初と最後の行番号。
type span struct {
	ns          string
	first, last int
}
