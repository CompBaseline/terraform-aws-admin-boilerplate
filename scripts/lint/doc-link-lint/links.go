package main

// 文書のリンクの解決。追跡されたすべての Markdown の、リポジトリの中を指すリンクについて、
// 指し先のパスが追跡されたファイルか、追跡されたファイルを持つディレクトリであることと、`.md`（とディレクトリの
// README.md）を指す `#` の後ろが、指し先の見出しのアンカーか明示のアンカーに当たることを照らす。
//
//   - 読むリンクは lib/mddoc の抽出が拾うもの: inline のリンクと画像、参照の定義と使用、autolink、
//     HTML の `<a href>` と `<img src>`。コードフェンス・inline code・HTML コメントの中は読まない。抽出の件数は、
//     文書ごとに素朴な数え（naiveLinkCount）と突き合わせ、食い違えば終了コード 2（ADR-0031 決定15）。
//   - 外のリンク（`<scheme>:` で始まるもの、`//` で始まるもの）は照らさない。
//   - パスは参照元のディレクトリからの相対で、`/` で始まるものはリポジトリ直下から。`?` の後ろは見ない。CommonMark の
//     バックスラッシュの逃がしを外し、`/` で区切った段ごとに %xx を戻す（戻した段が `/` を含めば挙げる）。リポジトリの
//     外へ出る指し先と、追跡されていない指し先（`tmp/` や追跡しない生成物）は解決しないものとして挙げる。末尾が `/` なら
//     ディレクトリだけに当たる。
//   - アンカーは GitHub の見出しのアンカーの作り方に合わせる（lib/mddoc）。生成区間の中の
//     見出しも、描画されるので同じに数える。`#` の後ろは、そのままか小文字にして照らす。
//   - `.md` でないファイル（ソースの行の `#L10` など）を指す `#` の後ろは照らさない。

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"scripts/lib/mddoc"
)

var schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// tree は、追跡されたファイルと、それを持つディレクトリの集合です。
type tree struct {
	files map[string]bool
	dirs  map[string]bool
}

func newTree(tracked []string) tree {
	t := tree{files: make(map[string]bool, len(tracked)), dirs: map[string]bool{}}
	for _, f := range tracked {
		t.files[f] = true
		for d := path.Dir(f); d != "." && !t.dirs[d]; d = path.Dir(d) {
			t.dirs[d] = true
		}
	}

	return t
}

// linkChecker は、文書のリンクを照らすあいだの状態です。anchors は、読んだ `.md` のアンカーの写し。
type linkChecker struct {
	root    string
	tree    tree
	anchors map[string]mddoc.AnchorSet
	// internal は照らしたリポジトリの中を指すリンクの数、pathLinks はそのうちパスを持つ使用（参照の定義と、同じ文書の中の
	// アンカーだけのものを除く）の数です。0件の番兵は pathLinks で見る。
	internal, pathLinks int
}

// linkResult は、checkLinks の結果です。
type linkResult struct {
	findings []string
	// miscounts は、抽出の件数が素朴な数えと食い違った文書の説明です（終了コード 2）。
	miscounts           []string
	internal, pathLinks int
}

// checkLinks は、文書 files のリンクを照らします。読めなければエラー。
func checkLinks(root string, files, tracked []string) (linkResult, error) {
	c := linkChecker{root: root, tree: newTree(tracked), anchors: map[string]mddoc.AnchorSet{}}
	var r linkResult
	for _, f := range files {
		content, err := mddoc.ReadRegular(root, f)
		if err != nil {
			return linkResult{}, err
		}
		skip := mddoc.FrontMatterEnd(strings.Split(string(content), "\n"))
		s := mddoc.Extract(string(content), skip)
		if s.Unsettled {
			r.findings = append(r.findings, f+": 参照の定義が定まらないので、リンクを照らせません（リンクの文字かラベルの中の <!-- がコメントの境界を動かします）")

			continue
		}
		if got, want := extractedCount(s), naiveLinkCount(string(content), skip); got != want {
			r.miscounts = append(r.miscounts, fmt.Sprintf("%s: 抽出したリンクの数 %d が、素朴な数え（`](` と参照の定義の形の行と href・src）%d と食い違います", f, got, want))

			continue
		}
		for _, l := range s.Refs {
			p, err := c.check(f, l)
			if err != nil {
				return linkResult{}, err
			}
			if p != "" {
				r.findings = append(r.findings, fmt.Sprintf("%s:%d: リンク %q %s", f, l.Line, l.Raw, p))
			}
		}
	}
	r.internal, r.pathLinks = c.internal, c.pathLinks

	return r, nil
}

// check は、文書 from のリンク l を照らし、問題があればその説明を返します。外のリンクは照らさない。
func (c *linkChecker) check(from string, l mddoc.Ref) (string, error) {
	raw := l.Raw
	if schemeRe.MatchString(raw) || strings.HasPrefix(raw, "//") {
		return "", nil
	}
	c.internal++
	target, frag, hasFrag := strings.Cut(raw, "#")
	target, _, _ = strings.Cut(target, "?")
	if target != "" && l.Kind != mddoc.KindDef {
		c.pathLinks++
	}
	p, problem := unescapePath(mddoc.UnescapeBackslash(target))
	if problem != "" {
		return problem, nil
	}
	dest, ok := resolve(from, p)
	if !ok {
		return "の指し先がリポジトリの外へ出ます", nil
	}
	isDir := c.tree.dirs[dest] || dest == ""
	switch {
	case strings.HasSuffix(p, "/") && !isDir:
		return fmt.Sprintf("の指し先 %q は末尾が / ですが、追跡されたファイルを持つディレクトリではありません", dest), nil
	case !c.tree.files[dest] && !isDir:
		return fmt.Sprintf("の指し先 %q が、追跡されたファイルにもディレクトリにもありません", dest), nil
	}
	anchorFile := dest
	if isDir {
		anchorFile = path.Join(dest, "README.md")
	}
	if !hasFrag || frag == "" || !c.tree.files[anchorFile] || !strings.HasSuffix(anchorFile, mdSuffix) {
		return "", nil
	}
	f, ok := mddoc.Unescape(frag)
	if !ok {
		return "のアンカーの %xx を戻せません", nil
	}
	set, err := c.anchorsOf(anchorFile)
	if err != nil {
		return "", err
	}
	if _, ok := set.Find(f); !ok {
		return fmt.Sprintf("のアンカー %q が、%q の見出しにも明示のアンカーにもありません", "#"+f, anchorFile), nil
	}

	return "", nil
}

// unescapePath は、指し先のパス p を `/` で区切った段ごとに %xx を戻します。戻せないか、戻した段が `/` を含めば、その説明を返す。
func unescapePath(p string) (string, string) {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		u, ok := mddoc.Unescape(s)
		if !ok {
			return "", "の指し先の %xx を戻せません"
		}
		if strings.Contains(u, "/") {
			return "", "の指し先の段が %2F（/）を含みます。区切りは / で書きます"
		}
		segs[i] = u
	}

	return strings.Join(segs, "/"), ""
}

// resolve は、文書 from の中の指し先のパス p を、リポジトリ直下からのパスにします。空なら from 自身、直下なら空。
// `..` が直下より上へ出れば偽（`/` で始まるものも同じ）。
func resolve(from, p string) (string, bool) {
	if p == "" {
		return from, true
	}
	base := path.Dir(from)
	if strings.HasPrefix(p, "/") {
		base = "."
	}
	joined := path.Join(base, strings.TrimLeft(p, "/"))
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return "", false
	}
	if joined == "." {
		return "", true
	}

	return joined, true
}

// anchorsOf は、文書 f のアンカーを返します（読んだものは写しから）。
func (c *linkChecker) anchorsOf(f string) (mddoc.AnchorSet, error) {
	if set, ok := c.anchors[f]; ok {
		return set, nil
	}
	content, err := mddoc.ReadRegular(c.root, f)
	if err != nil {
		return nil, err
	}
	set := mddoc.Anchors(mddoc.Extract(string(content), mddoc.FrontMatterEnd(strings.Split(string(content), "\n"))))
	c.anchors[f] = set

	return set, nil
}

// extractedCount は、抽出したリンクのうち、素朴な数えが数える形（inline のリンクと画像、参照の定義、HTML の href・src）の数です。
func extractedCount(s mddoc.Structure) int {
	n := 0
	for _, r := range s.Refs {
		if r.Kind != mddoc.KindUse && r.Kind != mddoc.KindAuto {
			n++
		}
	}

	return n
}

var (
	naiveFenceRe = regexp.MustCompile("^\\s*(```+|~~~+)")
	naiveDefRe   = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:`)
	naiveTagRe   = regexp.MustCompile(`(?i)<(a|img)(\s[^<>]*)>`)
	naiveHrefRe  = regexp.MustCompile(`(?i)\shref\s*=`)
	naiveSrcRe   = regexp.MustCompile(`(?i)\ssrc\s*=`)
	naiveCodeRe  = regexp.MustCompile("`+[^`]*`+")
	// naiveTitleRe は、リンクの指し先の後ろの title（`"..."`・`'...'`）と閉じの `)`。title の中の `](` を数えないよう、先に除く。
	// 指し先に続くものだけを title とする（地の文の引用符の中のリンクを消さない）。
	naiveTitleRe = regexp.MustCompile(`(\]\([^\s()]*)\s+(?:"[^"]*"|'[^']*')\s*\)`)
)

// naiveLinkCount は、抽出とは別の素朴な読みで、文書 content（skip 行目より後ろ）のリンクを数えます: コードフェンスの中・
// HTML コメントの中・inline code を除いた行の `](` の数と、参照の定義の形の行の数と、a の href・img の src の数。
// 抽出の件数（extractedCount）と食い違えば、抽出がリンクを取りこぼしたか、余計に拾っている。
func naiveLinkCount(content string, skip int) int {
	n := 0
	fence := ""
	inComment := false
	for i, l := range strings.Split(content, "\n") {
		if i < skip {
			continue
		}
		if fence != "" {
			if t := strings.TrimSpace(l); strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]) == "" {
				fence = ""
			}

			continue
		}
		if m := naiveFenceRe.FindStringSubmatch(l); m != nil && !inComment {
			fence = m[1]

			continue
		}
		// inline code の中の `<!--` はコメントを開かないので、先に inline code を除いてからコメントを除く。
		var v string
		v, inComment = outsideComments(naiveCodeRe.ReplaceAllString(l, ""), inComment)
		v = naiveTitleRe.ReplaceAllString(v, "$1)")
		n += strings.Count(v, "](") + naiveAttrCount(v)
		if naiveDefRe.MatchString(v) {
			n++
		}
	}

	return n
}

// naiveAttrCount は、行 v の a の href と img の src の属性の数です。
func naiveAttrCount(v string) int {
	n := 0
	for _, m := range naiveTagRe.FindAllStringSubmatch(v, -1) {
		re := naiveHrefRe
		if strings.EqualFold(m[1], "img") {
			re = naiveSrcRe
		}
		n += len(re.FindAllString(m[2], -1))
	}

	return n
}

// outsideComments は、行 l のうち HTML コメントの外の部分をつないで返し、行の終わりでコメントの中にいるかを返します。
// inComment は、行の頭でコメントの中にいること。
func outsideComments(l string, inComment bool) (string, bool) {
	var b strings.Builder
	for rest := l; rest != ""; {
		if inComment {
			j := strings.Index(rest, "-->")
			if j < 0 {
				return b.String(), true
			}
			inComment, rest = false, rest[j+3:]

			continue
		}
		j := strings.Index(rest, "<!--")
		if j < 0 {
			b.WriteString(rest)

			break
		}
		b.WriteString(rest[:j])
		inComment, rest = true, rest[j+4:]
	}

	return b.String(), inComment
}
