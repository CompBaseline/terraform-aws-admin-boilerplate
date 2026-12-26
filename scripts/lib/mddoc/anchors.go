package mddoc

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

var (
	// 見出しの文字から描画される文字を取り出す置き換え（plainText）。順に当てる。
	commentRe    = regexp.MustCompile(`<!--.*?-->`)
	imageRe      = regexp.MustCompile(`!\[[^\]]*\](?:\([^)]*\)|\[[^\]]*\])`)
	inlineLinkRe = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	refUseRe     = regexp.MustCompile(`\[([^\]]*)\]\[[^\]]*\]`)
	autoLinkRe   = regexp.MustCompile(`<([A-Za-z][A-Za-z0-9+.-]{1,31}:[^\s<>]*)>`)
	htmlTagRe    = regexp.MustCompile(`</?[A-Za-z][A-Za-z0-9-]*(?:\s[^<>]*)?/?>`)
	strongRe     = regexp.MustCompile(`(\*\*|__)(\S(?:.*?\S)?)(\*\*|__)`)
	emRe         = regexp.MustCompile(`(^|[^\p{L}\p{N}])[*_](\S(?:.*?\S)?)[*_]([^\p{L}\p{N}]|$)`)
	escapeRe     = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")
	// escapedRunes は逃がした記号（`\*` など）を Unicode の私用領域の文字へ写し、置き換えの外に置きます。restoredRunes は
	// その文字を記号へ、restoredEscapes は逃がしのバックスラッシュごと戻します（plainText が改めて読む）。本文に私用領域の
	// U+E001-U+E008 がそのまま書かれた見出しは読み違える（文書にそれを書くことは無いものとする）。
	escapedRunes, restoredRunes, restoredEscapes = escapeReplacers("*_[]<>`!")
)

// escapeReplacers は、記号の並び syms のそれぞれを、逃がした形（`\` と記号）と私用領域の文字（U+E001 から順）の間で
// 写す3つの置き換えを返します: 逃がした形から私用領域へ、私用領域から記号へ、私用領域から逃がした形へ。
func escapeReplacers(syms string) (escaped, restored, restoredEscaped *strings.Replacer) {
	toMark := make([]string, 0, 2*len(syms))
	toSym := make([]string, 0, 2*len(syms))
	toEsc := make([]string, 0, 2*len(syms))
	next := ''
	for _, r := range syms {
		mark := string(next)
		next++
		toMark = append(toMark, `\`+string(r), mark)
		toSym = append(toSym, mark, string(r))
		toEsc = append(toEsc, mark, `\`+string(r))
	}

	return strings.NewReplacer(toMark...), strings.NewReplacer(toSym...), strings.NewReplacer(toEsc...)
}

// UnescapeBackslash は、s の CommonMark のバックスラッシュの逃がし（`\.` など）を外します。
func UnescapeBackslash(s string) string { return escapeRe.ReplaceAllString(s, "$1") }

// Unescape は、s の %xx を戻します。戻せなければ偽。
func Unescape(s string) (string, bool) {
	u, err := url.PathUnescape(s)

	return u, err == nil
}

// AnchorSet は、文書のアンカーから、それを持つ場所（見出しの位置 "h<n>" か、明示のアンカー "id:<値>"）への写しです。
type AnchorSet map[string]string

// Find は、`#` の後ろ f を、そのままか小文字にして引き、持つ場所を返します。
func (a AnchorSet) Find(f string) (string, bool) {
	if at, ok := a[f]; ok {
		return at, true
	}
	at, ok := a[strings.ToLower(f)]

	return at, ok
}

// Anchors は、文書の構造 s の見出しと明示のアンカーから、アンカーの写しを作ります。
func Anchors(s Structure) AnchorSet {
	set := headingAnchors(s.AnchorTexts)
	for _, a := range s.Anchors {
		if _, dup := set[a]; !dup {
			set[a] = "id:" + a
		}
	}

	return set
}

// headingAnchors は、見出しの文字の並びから、GitHub と同じ作り方のアンカーを作り、見出しの位置（"h<n>"、0始まり）へ写します。
// 同じアンカーは2つ目から `-1`・`-2` と続き、続けた名前が既に在れば番号を進める（`A`・`A-1`・`A` は a・a-1・a-2。
// `Dup`・`Dup`・`Dup-1` は dup・dup-1・dup-1-1）。
func headingAnchors(texts []string) AnchorSet {
	set := AnchorSet{}
	seen := map[string]int{}
	for i, t := range texts {
		base := slug(plainHeading(t))
		id := base
		for {
			if _, taken := set[id]; !taken {
				break
			}
			seen[base]++
			id = fmt.Sprintf("%s-%d", base, seen[base])
		}
		set[id] = fmt.Sprintf("h%d", i)
	}

	return set
}

// plainHeading は、見出しの Markdown の文字 t から、描画される文字を取り出します。inline code の中は字面のまま残し、
// その外は plainText で読む。
func plainHeading(t string) string {
	// リンクの文字に inline code を含む見出し（[`API`](x.md)）は、先にリンクを文字だけにしてから code を分ける。
	// リンクの置き換えは inline code を印に退避してから当て、code の字面を保つ。
	if inlineLinkOutsideCode(t) {
		hidden, spans := hideCodeSpans(escapedRunes.Replace(t))
		hidden = imageRe.ReplaceAllString(hidden, "")
		hidden = inlineLinkRe.ReplaceAllString(hidden, "$1")
		hidden = refUseRe.ReplaceAllString(hidden, "$1")
		t = restoredEscapes.Replace(showCodeSpans(hidden, spans))
	}

	return plainCode(t)
}

// codeMark は、hideCodeSpans が inline code を退避する印の書式です。
const codeMark = "\ue010%d\ue011"

// hideCodeSpans は、t の inline code を印（私用領域の U+E010 と番号と U+E011）に置き換え、置き換えた code を返します。
func hideCodeSpans(t string) (string, []string) {
	var b strings.Builder
	var spans []string
	last := 0
	for i := 0; i < len(t); {
		if t[i] != '`' {
			i++

			continue
		}
		end := skipCode(t, i)
		run := len(t[i:]) - len(strings.TrimLeft(t[i:], "`"))
		if end == i+run {
			i = end

			continue
		}
		b.WriteString(t[last:i])
		fmt.Fprintf(&b, codeMark, len(spans))
		spans = append(spans, t[i:end])
		last, i = end, end
	}
	b.WriteString(t[last:])

	return b.String(), spans
}

// showCodeSpans は、hideCodeSpans の印を、置き換えた code に戻します。
func showCodeSpans(t string, spans []string) string {
	for i, s := range spans {
		t = strings.Replace(t, fmt.Sprintf(codeMark, i), s, 1)
	}

	return t
}

// plainCode は、見出しの文字 t の inline code の中を字面のまま残し、その外を plainText で読みます。
func plainCode(t string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(t); {
		if t[i] == '\\' {
			i += 2

			continue
		}
		if t[i] != '`' {
			i++

			continue
		}
		end := skipCode(t, i)
		run := len(t[i:]) - len(strings.TrimLeft(t[i:], "`"))
		if end == i+run {
			i = end // 閉じの無いバッククォートの並びは、ただの文字

			continue
		}
		b.WriteString(plainText(t[last:i]))
		b.WriteString(strings.TrimSpace(t[i+run : end-run]))
		last, i = end, end
	}
	b.WriteString(plainText(t[last:]))

	return b.String()
}

// inlineLinkOutsideCode は、見出しの文字 t の inline code の外に `](` か `][` があるかを返します。
func inlineLinkOutsideCode(t string) bool {
	for i := 0; i < len(t); {
		switch {
		case t[i] == '\\':
			i += 2
		case t[i] == '`':
			i = skipCode(t, i)
		case strings.HasPrefix(t[i:], "](") || strings.HasPrefix(t[i:], "]["):
			return true
		default:
			i++
		}
	}

	return false
}

// plainText は、inline code の外の文字 t から描画される文字を取り出します: HTML コメント・画像・タグを落とし、リンクと
// 参照の使用は文字だけ、autolink は中身だけを残し、強調の記号とバックスラッシュの逃がしを外し、文字の参照（`&amp;` など）を戻す。
func plainText(t string) string {
	// 逃がした記号は、強調やリンクやタグの記号として読まないよう、私用領域の文字に置き換えておき、最後に戻す。
	t = escapeRe.ReplaceAllString(escapedRunes.Replace(t), "$1")
	t = commentRe.ReplaceAllString(t, "")
	t = imageRe.ReplaceAllString(t, "")
	t = inlineLinkRe.ReplaceAllString(t, "$1")
	t = refUseRe.ReplaceAllString(t, "$1")
	t = autoLinkRe.ReplaceAllString(t, "$1")
	t = htmlTagRe.ReplaceAllString(t, "")
	for prev := ""; prev != t; {
		prev = t
		t = strongRe.ReplaceAllString(t, "$2")
		t = emRe.ReplaceAllString(t, "$1$2$3")
	}

	return html.UnescapeString(restoredRunes.Replace(t))
}

// slug は、描画される見出しの文字 t のアンカーです: 小文字にし、文字・結合文字・数字・連結の記号・`-` 以外を落とし、空白を `-` にする。
func slug(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	var b strings.Builder
	for _, r := range t {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r == '-' || unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.Pc):
			b.WriteRune(r)
		}
	}

	return b.String()
}
