package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

// sample は、公開前の検査の見本です。want が空なら通るはずの物、空でなければ、すべての違反が want を含んで落ちるはずの物。
type sample struct {
	name, want string
	run        func() error
}

const (
	sampleName   = "sample-usecase"
	sampleCommit = "0123456789012345678901234567890123456789"
	sampleLead   = "見本の説明。"
	sampleMain   = "<main>"
)

func checkSelf(ss []sample) error {
	var p problems
	good := 0
	for _, s := range ss {
		err := s.run()
		if s.want == "" {
			good++
			if err != nil {
				p.add("良い見本「%s」が落ちました: %v", s.name, err)
			}

			continue
		}
		if err == nil {
			p.add("悪い見本「%s」が通りました", s.name)

			continue
		}
		if !allMention(err, s.want) {
			p.add("悪い見本「%s」が、「%s」でない理由で落ちました: %v", s.name, s.want, err)
		}
	}
	if good == 0 || good == len(ss) {
		p.add("良い見本が %d 件、悪い見本が %d 件です", good, len(ss)-good)
	}

	return p.err(errSelf)
}

// allMention は、want が誤りの文に現れ、problemMark を含む明細がすべて want を含むときに真を返します。
func allMention(err error, want string) bool {
	hit := false
	for line := range strings.Lines(err.Error()) {
		if !strings.Contains(line, problemMark) {
			hit = hit || strings.Contains(line, want)

			continue
		}
		if !strings.Contains(line, want) {
			return false
		}
		hit = true
	}

	return hit
}

// samples は、良い見本と、それを1箇所だけ変えた悪い見本です。
func samples() []sample {
	in, dc := sampleInput(samplePNG())
	r := &release{Version: "v1.2.3", Commit: sampleCommit}
	good := renderPage(buildPage(in))
	in.release = r
	published := renderPage(buildPage(in))
	in.release = &release{Version: r.Version, Commit: strings.Repeat("ab", 20)}
	otherCommit := renderPage(buildPage(in))
	page := func(raw string, r *release) func() error {
		return func() error { return checkPage([]byte(raw), dc, r) }
	}
	edit := func(name, want, old, repl string) sample {
		return sample{name, want, page(strings.Replace(good, old, repl, 1), nil)}
	}
	lead := func(name, want, text string) sample { return edit(name, want, sampleLead, text) }
	withPNG := func(name, want string, img []byte) sample {
		in, _ := sampleInput(img)

		return sample{name, want, page(renderPage(buildPage(in)), nil)}
	}
	files := func(names ...string) func() error { return func() error { return checkNames(names) } }
	material := func(raw string) func() error {
		return func() error { return checkMaterial("見本", []byte(raw)) }
	}
	account := strings.Repeat("1", 12)

	return []sample{
		{"公開しないページ", "", page(good, nil)},
		{"公開するページ", "", page(published, r)},
		{"ページだけのディレクトリ", "", files(siteFile)},
		{"図の材料", "", material(`{"aws_vpc.main": ["aws_subnet.a"], "n": 3}`)},

		lead("12桁の数字", valueAccount, "口座 "+account),
		lead("要素に分けた12桁の数字", valueAccount, account[:5]+"</p><p>"+account[5:]),
		lead("ARN", valueARN, "arn:aws:s3:::x"),
		lead("メールアドレス", valueMail, "a@example.com"),
		lead("資源の ID", valueResource, "vpc-0a1b2c3d"),
		lead("組織の ID", valueResource, "o-a1b2c3d4e5"),
		lead("接頭辞の無い ID", valueResource, strings.Repeat("0a", 16)),
		lead("鍵の ID", valueResource, "1a2b3c4d-0000-1111-2222-1a2b3c4d5e6f"),
		edit("属性の中の12桁の数字", valueAccount, `aria-label="`+sampleName, `aria-label="`+account),
		{"公開の commit のほかの12桁の数字", valueAccount, page(strings.Replace(published, sampleLead, sampleCommit[:12], 1), r)},
		{"材料のキーの ARN", valueARN, material(`{"arn:aws:iam::x": []}`)},
		{"材料の値の12桁の数字", valueAccount, material(`{"a": ["` + account + `"]}`)},
		{"材料の script", valueMarkup, material(`{"a": "<script></script>"}`)},
		{"材料の外の参照", valueLoad, material(`{"a": "https://example.com/x.png"}`)},
		{"値の無い材料", errInput.Error(), material(`{}`)},
		withPNG("画像の文字の ARN", valueARN, pngWithChunk("tEXt", "Comment\x00arn:aws:s3:::x")),

		lead("script", "<script>", "<script></script>"),
		lead("iframe", "<iframe>", `<iframe src="https://example.com/"></iframe>`),
		edit("イベントの属性", "属性 onclick", sampleMain, `<main onclick="x()">`),
		edit("外へのリンク", "<a> の属性 href", `href="#`+sampleName+`"`, `href="https://example.com/"`),
		edit("外の画像", "<image> の属性 href", `href="`+pngPrefix, `href="https://example.com/`),
		edit("入れ子の data URI", "<image> の属性 href", `href="`+pngPrefix, `href="data:image/svg+xml;base64,`),
		edit("style 属性", "属性 style", sampleMain, `<main style="background:url(x)">`),
		edit("CSS の追加", "<style> が", "*{box-sizing", "@import url(x);*{box-sizing"),
		edit("図の中の script", "<script>", "<polygon", "<script></script><polygon"),
		edit("図の中の HTML", "<foreignObject>", "<polygon", "<foreignObject></foreignObject><polygon"),
		edit("属性の重なり", "属性 class の重なり", `<p class="where"`, `<p class="where" class="where"`),
		withPNG("画像の知らない部分", "PNG の部分", pngWithChunk("zTXt", "x")),
		withPNG("画像の後ろの余り", "余りがあります", append(samplePNG(), "xxxxxxxxxxxxxxxx"...)),
		withPNG("PNG でない画像", "PNG ではありません", []byte("GIF89a")),

		edit("コメント", errMarkup.Error(), sampleMain, "<main><!-- x -->"),
		edit("処理命令", errMarkup.Error(), sampleMain, "<main><?x y?>"),
		edit("DOCTYPE の実体", errMarkup.Error(), "<!"+htmlDoctype+">", `<!DOCTYPE html [<!ENTITY x "y">]>`),
		edit("CDATA", errMarkup.Error(), sampleLead, "<![CDATA["+sampleLead+"]]>"),
		edit("文字参照", errMarkup.Error(), sampleLead, "&#97;"),
		edit("閉じていない要素", errMarkup.Error(), "</main>", ""),

		{"足りないファイル", wrongFiles, files()},
		{"余りのファイル", wrongFiles, files(siteFile, "plan.json")},
		edit("宣言に無い節", wrongSection, `<section id="`+sampleName, `<section id="other`),
		edit("足りない図", wrongSection, renderText(in.drawings[sampleName]), ""),
		{"公開するのに確認用", wrongMark, page(good, r)},
		{"公開しないのに版", wrongMark, page(strings.Replace(published, sampleCommit, "abc", 1), nil)},
		{"ほかの版", wrongMark, page(published, &release{Version: "v9.9.9", Commit: r.Commit})},
		{"同じ版のほかの commit", wrongMark, page(otherCommit, r)},
		edit("行き先の無いリンク", wrongSection, `href="#`+sampleName, `href="#other`),
	}
}

func sampleInput(img []byte) (pageInput, decl) {
	drawing := tag("svg", tag("g",
		tag("polygon").with("fill", "none").with("points", "0,0 1,1"),
		tag("image").with("href", pngPrefix+base64.StdEncoding.EncodeToString(img)).with("width", "1px"),
		tag("text", words("Sample")).with("x", "1"),
	).with("class", "graph")).with("role", "img").with("aria-label", sampleName)

	return pageInput{
		pages:    []page{{Name: sampleName, Form: formDiagram, Parts: []string{"Sample"}}},
		drawings: map[string]element{sampleName: drawing},
		leads:    map[string]string{sampleName: sampleLead},
		placement: placement{accounts: []account{
			{env: "admin"}, {env: "dev", ouPath: []string{"Workloads"}, workload: []string{sampleName}},
		}},
	}, decl{Usecases: []usecase{{Name: sampleName, Form: formDiagram}}}
}

func samplePNG() []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		panic(xerrors.Wrap(err, "見本の PNG"))
	}

	return b.Bytes()
}

// pngWithChunk は、終わりの部分の前に、種類 kind の部分を足した PNG です。
func pngWithChunk(kind, body string) []byte {
	img := samplePNG()
	const end = 12
	size, err := hex.DecodeString(fmt.Sprintf("%08x", len(body)))
	if err != nil {
		panic(xerrors.Wrap(err, "見本の PNG"))
	}
	chunk := slices.Concat(size, []byte(kind+body))
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE([]byte(kind+body)))
	at := len(img) - end

	return slices.Concat(img[:at], chunk, img[at:])
}
