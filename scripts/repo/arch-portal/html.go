package main

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

const (
	htmlDoctype = "DOCTYPE html"
	svgDoctype  = `DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"`
	xlinkSpace  = "http://www.w3.org/1999/xlink"
)

// selfClosing は、中身を持たず `<x/>` と書く要素です。HTML はほかの要素の `/>` を閉じと読まない。
var selfClosing = []string{"meta", "polygon", "image", "path"}

var errMarkup = xerrors.New("❌ ページか図の字面を読めません")

type attribute struct{ name, value string }

// element は、ページの要素です。name が空なら文字で、text だけを持つ。
type element struct {
	name  string
	attrs []attribute
	body  []element
	text  string
}

func words(s string) element { return element{text: s} }

func tag(name string, body ...element) element { return element{name: name, body: body} }

// with は、属性を名前と値の順に足した要素を返します。
func (e element) with(name, value string) element {
	e.attrs = append(slices.Clone(e.attrs), attribute{name, value})

	return e
}

// attr は、属性 name の値を返します。無ければ空。
func (e element) attr(name string) string {
	for _, a := range e.attrs {
		if a.name == name {
			return a.value
		}
	}

	return ""
}

// walk は、e とその中のすべての要素と文字を、字面の順に visit へ渡します。
func (e element) walk(visit func(element)) {
	visit(e)
	for _, c := range e.body {
		c.walk(visit)
	}
}

// find は、e の中の match に当たる要素を、字面の順に返します。
func (e element) find(match func(element) bool) []element {
	var out []element
	e.walk(func(c element) {
		if match(c) {
			out = append(out, c)
		}
	})

	return out
}

// content は、e の中の文字を、間に何も入れずにつないだものです。
func (e element) content() string {
	var b strings.Builder
	e.walk(func(c element) { b.WriteString(c.text) })

	return b.String()
}

var (
	escapeText  = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	escapeValue = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
)

// renderPage は、html 要素 e を、公開する字面にします。同じ木の字面は1通りです。
func renderPage(e element) string {
	var b strings.Builder
	b.WriteString("<!" + htmlDoctype + ">\n")
	e.render(&b)
	b.WriteByte('\n')

	return b.String()
}

func (e element) render(b *strings.Builder) {
	if e.name == "" {
		b.WriteString(escapeText.Replace(e.text))

		return
	}
	b.WriteString("<" + e.name)
	for _, a := range e.attrs {
		b.WriteString(" " + a.name + `="` + escapeValue.Replace(a.value) + `"`)
	}
	if slices.Contains(selfClosing, e.name) && len(e.body) == 0 {
		b.WriteString("/>")

		return
	}
	b.WriteByte('>')
	for _, c := range e.body {
		c.render(b)
	}
	b.WriteString("</" + e.name + ">")
}

// parsePage は、公開する字面 raw を読みます。[renderPage] が書く字面とちょうど同じでなければ落とす —— 書き方を1通りに
// 限ると、ここで読んだ木とブラウザが読む木が食い違わない。
func parsePage(raw []byte) (element, error) {
	e, err := parseTree(raw, readPageToken)
	if err != nil {
		return element{}, err
	}
	if renderPage(e) != string(raw) {
		return element{}, xerrors.Wrap(errMarkup, "ページの書き方が、道具の書く形と違います")
	}

	return e, nil
}

// readPageToken は、ページの、要素でも文字でもない印 tok を読みます。許すのは先頭の DOCTYPE だけ。
func readPageToken(tok xml.Token, first bool) error {
	if d, ok := tok.(xml.Directive); ok && first && string(d) == htmlDoctype {
		return nil
	}

	return xerrors.Wrapf(errMarkup, "ページに、要素でも文字でもない %T があります", tok)
}

// parseDrawing は、描いた図の字面 raw を、ページに入れる svg 要素にします。XML 宣言・DOCTYPE・コメント・`<title>`・id は
// 落とす（1枚のページに図をいくつも入れると、id が重なる）。
func parseDrawing(raw []byte) (element, error) {
	e, err := parseTree(raw, readDrawingToken)
	if err != nil {
		return element{}, err
	}
	if e.name != "svg" {
		return element{}, xerrors.Wrapf(errMarkup, "図の最上位が <%s> です", e.name)
	}

	return embeddable(e), nil
}

func readDrawingToken(tok xml.Token, _ bool) error {
	switch t := tok.(type) {
	case xml.Comment:
		return nil
	case xml.ProcInst:
		if t.Target == "xml" {
			return nil
		}
	case xml.Directive:
		if strings.Join(strings.Fields(string(t)), " ") == svgDoctype {
			return nil
		}
	}

	return xerrors.Wrapf(errMarkup, "図に、読めない %T があります", tok)
}

// embeddable は、図の要素から、ページに要らない物を落とします。
func embeddable(e element) element {
	out := element{name: e.name, text: e.text}
	for _, a := range e.attrs {
		switch a.name {
		case "id", "xmlns:xlink":
		case "xlink:href":
			out.attrs = append(out.attrs, attribute{"href", a.value})
		default:
			out.attrs = append(out.attrs, a)
		}
	}
	for _, c := range e.body {
		blank := c.name == "" && strings.TrimSpace(c.text) == ""
		if c.name == "title" || (blank && e.name != "text") {
			continue
		}
		out.body = append(out.body, embeddable(c))
	}

	return out
}

// parseTree は、字面 raw の最上位のただ1つの要素を返します。要素でも文字でもない印は other が読む（first は、まだ何も
// 読んでいないこと）。
func parseTree(raw []byte, other func(tok xml.Token, first bool) error) (element, error) {
	stack := []element{{}}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for first := true; ; first = false {
		tok, err := dec.Token()
		if xerrors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return element{}, xerrors.Join(errMarkup, err)
		}
		top := len(stack) - 1
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, startElement(t))
		case xml.EndElement:
			stack[top-1].body = append(stack[top-1].body, stack[top])
			stack = stack[:top]
		case xml.CharData:
			if top > 0 {
				stack[top].body = append(stack[top].body, words(string(t)))
			} else if strings.TrimSpace(string(t)) != "" {
				return element{}, xerrors.Wrap(errMarkup, "最上位の要素の外に文字があります")
			}
		default:
			if err := other(tok, first); err != nil {
				return element{}, err
			}
		}
	}
	if len(stack[0].body) != 1 {
		return element{}, xerrors.Wrapf(errMarkup, "最上位の要素が %d 個あります", len(stack[0].body))
	}

	return stack[0].body[0], nil
}

// startElement は、属性の名前空間を、書いた字面の接頭辞に戻します。
func startElement(t xml.StartElement) element {
	e := element{name: t.Name.Local}
	for _, a := range t.Attr {
		name := a.Name.Local
		switch a.Name.Space {
		case "":
		case xlinkSpace:
			name = "xlink:" + name
		default:
			name = a.Name.Space + ":" + name
		}
		e.attrs = append(e.attrs, attribute{name, a.Value})
	}

	return e
}
