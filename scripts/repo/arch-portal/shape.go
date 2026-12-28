package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image/png"
	"regexp"
	"slices"
	"strings"
)

const (
	num       = `-?[0-9]+(?:\.[0-9]+)?`
	color     = `^(?:none|black|white|transparent|#[0-9a-f]{6})$`
	pixels    = `^` + num + `px$`
	pngPrefix = "data:image/png;base64,"
	// anyText は、文字だけの属性の値。中身は禁じる値の検査が見る。
	anyText = `^[^\x00-\x1f]*$`
)

// shape は、要素ごとに、書いてよい属性とその値の形です。載っていない要素と属性は落とす。
type shape map[string]map[string]*regexp.Regexp

func attrs(pairs ...string) map[string]*regexp.Regexp {
	out := map[string]*regexp.Regexp{}
	for pair := range slices.Chunk(pairs, 2) {
		out[pair[0]] = regexp.MustCompile(pair[1])
	}

	return out
}

func literal(s string) string { return "^" + regexp.QuoteMeta(s) + "$" }

var pageShape = shape{
	"html": attrs("lang", "^ja$"), "head": nil, "body": nil, "main": nil, "title": nil, "style": nil,
	"meta": attrs("charset", "^utf-8$", "name", "^viewport$", "content", literal(viewport)),
	"h1":   nil, "h2": nil, "h3": nil, "h4": nil, "code": nil, "ul": nil, "li": nil,
	"p":       attrs("class", "^(?:note|where|layer|"+releaseClass+"|"+previewClass+")$"),
	"a":       attrs("href", "^#[a-z][a-z0-9-]*$"),
	"section": attrs("id", "^[a-z][a-z0-9-]*$"),
	"div":     attrs("class", "^(?:org|ou|acct|row|scroll)$", "tabindex", "^0$", "role", "^region$", "aria-label", anyText),
	"figure":  nil, "figcaption": nil, "details": nil, "summary": nil,
	"table": nil, "caption": nil, "thead": nil, "tbody": nil, "tr": nil,
	"th": attrs("scope", "^(?:col|row)$", "class", "^count$"), "td": attrs("class", "^count$"),
}

// drawingShape は、TerraVision が描く図で使う形です。CSS と style 属性は使わない。
var drawingShape = shape{
	"svg": attrs("width", "^"+num+"pt$", "height", "^"+num+"pt$", "viewBox", "^"+num+"(?: "+num+"){3}$",
		"xmlns", literal("http://www.w3.org/2000/svg"), "role", "^img$", "aria-label", anyText),
	"g": attrs("class", "^(?:graph|node|edge|cluster)$",
		"transform", `^scale\(`+num+" "+num+`\) rotate\(`+num+`\) translate\(`+num+" "+num+`\)$`),
	"polygon": attrs("fill", color, "stroke", color, "stroke-width", "^"+num+"$", "stroke-dasharray", "^"+num+"(?:,"+num+")*$",
		"points", "^"+num+","+num+"(?: "+num+","+num+")*$"),
	"image": attrs("href", "^"+regexp.QuoteMeta(pngPrefix)+"[A-Za-z0-9+/]+={0,2}$", "width", pixels, "height", pixels,
		"preserveAspectRatio", "^xMinYMin meet$", "x", "^"+num+"$", "y", "^"+num+"$"),
	"text": attrs("text-anchor", "^(?:start|middle|end)$", "x", "^"+num+"$", "y", "^"+num+"$", "font-family", "^Sans-Serif$",
		"font-size", "^"+num+"$", "fill", color),
	"path": attrs("fill", color, "stroke", color, "stroke-width", "^"+num+"$", "stroke-dasharray", "^"+num+"(?:,"+num+")*$",
		"d", "^[MC]"+num+","+num+"(?:[ CL]"+num+","+num+")*$"),
}

const notAllowed = "許していない形"

// checkShape は、e とその中が allowed の形だけでできていることを確かめます。svg の中は drawingShape で見る。落とした値は、
// 公開される記録に出さない。
func checkShape(p *problems, e element, allowed shape) {
	if e.name == "" {
		if strings.ContainsFunc(e.text, func(r rune) bool { return r < ' ' && r != '\n' }) {
			p.add("%s: 文字に制御文字があります", notAllowed)
		}

		return
	}
	if e.name == "svg" {
		allowed = drawingShape
	}
	names, ok := allowed[e.name]
	if !ok {
		p.add("%s: 要素 <%s>", notAllowed, e.name)

		return
	}
	checkAttrs(p, e, names)
	if e.name == "style" && e.content() != pageStyle {
		p.add("%s: <style> が、道具の持つ CSS と違います", notAllowed)
	}
	for _, c := range e.body {
		checkShape(p, c, allowed)
	}
}

func checkAttrs(p *problems, e element, names map[string]*regexp.Regexp) {
	seen := map[string]bool{}
	for _, a := range e.attrs {
		re := names[a.name]
		switch {
		case seen[a.name]:
			p.add("%s: <%s> の属性 %s の重なり", notAllowed, e.name, a.name)
		case re == nil || !re.MatchString(a.value):
			p.add("%s: <%s> の属性 %s", notAllowed, e.name, a.name)
		case e.name == "image" && a.name == "href":
			checkPNG(p, a.value)
		}
		seen[a.name] = true
	}
	if e.name == "image" && !seen["href"] {
		p.add("%s: <image> に href がありません", notAllowed)
	}
}

var pngChunks = []string{"IHDR", "PLTE", "IDAT", "IEND", "tRNS", "bKGD", "gAMA", "cHRM", "sRGB", "pHYs", "tIME", "tEXt"}

const pngHead = 8

// checkPNG は、data URI uri が、余りの無い1枚の PNG であることと、その中の文字に禁じる値が無いことを確かめます。
func checkPNG(p *problems, uri string) {
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(uri, pngPrefix))
	if err != nil {
		p.add("%s: 画像の base64 を復号できません（%v）", notAllowed, err)

		return
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		p.add("%s: 画像が PNG ではありません（%v）", notAllowed, err)

		return
	}
	for rest := raw[pngHead:]; len(rest) > 0; {
		// 長さ4・種類4・中身・CRC 4。
		if len(rest) < 12 || uint64(len(rest)) < uint64(binary.BigEndian.Uint32(rest))+12 {
			p.add("%s: PNG の終わりの後に余りがあります", notAllowed)

			return
		}
		size := int(binary.BigEndian.Uint32(rest))
		kind, body := string(rest[4:8]), rest[8:8+size]
		if !slices.Contains(pngChunks, kind) {
			p.add("%s: PNG の部分 %q", notAllowed, kind)
		}
		if kind == "tEXt" {
			checkValue(p, "PNG の文字", string(body))
		}
		rest = rest[12+size:]
		if kind == "IEND" && len(rest) > 0 {
			p.add("%s: PNG の終わりの後に余りがあります", notAllowed)

			return
		}
	}
}
