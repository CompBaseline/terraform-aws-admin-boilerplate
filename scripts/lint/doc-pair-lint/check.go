package main

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"scripts/lib/mddoc"
)

// maxShown は、食い違いの説明に載せる値の最大の文字数。
const maxShown = 80

// checkPair は、対 p の問題を返します。どちらかを読めなければエラー。
func checkPair(root string, p pair) ([]string, error) {
	doc, err := mddoc.ReadRegular(root, p.doc)
	if err != nil {
		return nil, err
	}
	ja, err := mddoc.ReadRegular(root, p.ja)
	if err != nil {
		return nil, err
	}

	return comparePair(p, string(doc), string(ja)), nil
}

// comparePair は、正本 doc と訳 ja の中身を照らした問題を、訳のパスを頭に付けて返します。
func comparePair(p pair, doc, ja string) []string {
	var problems []string
	jaLines := strings.Split(strings.TrimPrefix(ja, "\xef\xbb\xbf"), "\n")
	if strings.TrimSpace(jaLines[0]) == "---" {
		problems = append(problems, "訳が front matter（頭の --- の行）を持ちます。訳は front matter を持ちません")
	}
	skipJa, problem := noteEnd(jaLines, path.Base(p.doc))
	if problem != "" {
		problems = append(problems, problem)
	}

	a := mddoc.Extract(doc, mddoc.FrontMatterEnd(strings.Split(doc, "\n")))
	b := mddoc.Extract(ja, skipJa)
	// 定まらない読みの構造は、読み直しの回数で変わる。比べても意味が無いので、定まらないことだけを挙げる。
	if unsettled := unsettledSides(a, b); len(unsettled) > 0 {
		problems = append(problems, unsettled...)
	} else {
		problems = append(problems, diffStructure(a, b)...)
	}

	for i := range problems {
		problems[i] = p.ja + ": " + problems[i]
	}

	return problems
}

// unsettledSides は、正本の構造 a と訳の構造 b のうち、参照の定義が定まらなかった側ごとの問題を返します。
func unsettledSides(a, b mddoc.Structure) []string {
	var out []string
	for _, side := range []struct {
		name string
		s    mddoc.Structure
	}{{"正本", a}, {"訳", b}} {
		if side.s.Unsettled {
			out = append(out, side.name+"の参照の定義が定まりません（リンクの文字かラベルの中の <!-- がコメントの境界を動かします）")
		}
	}

	return out
}

// diffStructure は、正本の構造 a と訳の構造 b の食い違いを、見出し・コードフェンス・リンク・印・生成区間の順に返します。
func diffStructure(a, b mddoc.Structure) []string {
	var out []string
	for _, s := range []string{
		diffSeq("見出しの階層の並び", a.Headings, b.Headings),
		diffFences(a.Fences, b.Fences),
		diffSeq("リンクの指し先の並び", a.Links, b.Links),
		diffFragments(a, b),
		diffSeq("印の HTML コメントの並び", pluck(a.Markers, func(m mddoc.Marker) string { return m.Text }), pluck(b.Markers, func(m mddoc.Marker) string { return m.Text })),
	} {
		if s != "" {
			out = append(out, s)
		}
	}

	return append(out, diffRegions(a.Regions, b.Regions)...)
}

// diffFragments は、リンクの `#` の後ろの並びの食い違いを返します。訳のリンクは正本と同じ指し先を持つ（ADR-0030 決定7）。
// ほかのファイルを指すリンクは `#` の後ろの字面を比べる。同じ文書の中のアンカーだけのリンクは、字面が見出しの言語で
// 変わるので、それぞれの文書の中で当たる場所（何番目の見出しか、どの明示のアンカーか）を比べる（fragmentKey）。
// 指し先の並びが食い違うときは、その食い違いだけを挙げる。
func diffFragments(a, b mddoc.Structure) string {
	if diffSeq("", a.Links, b.Links) != "" {
		return ""
	}
	key := func(s mddoc.Structure) []string {
		anchors := mddoc.Anchors(s)

		return pluck(s.Refs, func(r mddoc.Ref) string { return fragmentKey(r, anchors) })
	}

	return diffSeq("リンクのアンカーの並び", key(a), key(b))
}

// fragmentKey は、リンク r の `#` の後ろを比べる形です。ほかのファイルを指せば字面、同じ文書の中のアンカーだけなら、
// その文書のアンカー anchors で当たる場所（当たらなければ "?" と字面。解決は doc-link-lint が挙げる）。`#` が無ければ空。
func fragmentKey(r mddoc.Ref, anchors mddoc.AnchorSet) string {
	target, frag, ok := strings.Cut(r.Raw, "#")
	target, _, _ = strings.Cut(target, "?") // `?` の後ろは指し先を変えない（doc-link-lint と同じ）
	switch {
	case !ok:
		return ""
	case target != "":
		return "#" + frag
	}
	f, ok := mddoc.Unescape(frag)
	if !ok {
		return "同じ文書の ?" + frag
	}
	if at, found := anchors.Find(f); found {
		return "同じ文書の " + at
	}

	return "同じ文書の ?" + frag
}

// diffFences は、コードフェンスの info string の並びの食い違いを返します。並びが一致すれば、中身の最初の食い違いを返す。
// 食い違いが無ければ空。
func diffFences(a, b []mddoc.Fence) string {
	if s := diffSeq("コードフェンスの info string の並び", pluck(a, func(f mddoc.Fence) string { return f.Info }), pluck(b, func(f mddoc.Fence) string { return f.Info })); s != "" {
		return s
	}
	for i := range a {
		if s := diffLines(fmt.Sprintf("%d 番目のコードフェンスの中身", i+1), a[i].Body, b[i].Body); s != "" {
			return s
		}
	}

	return ""
}

// diffRegions は、生成区間の名前の並びの食い違いを返します。並びが一致すれば、中身の食い違う区間ごとの食い違いを返す。
func diffRegions(a, b []mddoc.Region) []string {
	if s := diffSeq("生成区間の名前の並び", pluck(a, func(r mddoc.Region) string { return r.Name }), pluck(b, func(r mddoc.Region) string { return r.Name })); s != "" {
		return []string{s}
	}
	var out []string
	for i := range a {
		if s := diffLines(fmt.Sprintf("生成区間 %s の中身", a[i].Name), a[i].Body, b[i].Body); s != "" {
			out = append(out, s)
		}
	}

	return out
}

// noteEnd は、訳の頭の注記（最初の空でない行から続く `>` の行）の後ろの行の番号（0始まり）を返します。注記が無いか、
// 正本の名前 base を名指さなければ、その説明を返し、番号は 0。
func noteEnd(lines []string, base string) (int, string) {
	first := -1
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			first = i

			break
		}
	}
	if first < 0 || !isQuote(lines[first]) {
		return 0, fmt.Sprintf("訳の最初の空でない行が、正本 %s を名指す引用（> で始まる注記）ではありません", base)
	}
	if !namesFile(lines[first], base) {
		return 0, fmt.Sprintf("訳の頭の注記が正本の名前 %s を名指しません", base)
	}
	end := first
	for end < len(lines) && isQuote(lines[end]) {
		end++
	}

	return end, ""
}

func isQuote(l string) bool {
	t := strings.TrimLeft(l, " ")

	return len(l)-len(t) <= 3 && strings.HasPrefix(t, ">")
}

// namesFile は、line が base を、前後をファイル名の文字に挟まれずに含むかを返します。
func namesFile(line, base string) bool {
	for i := 0; ; {
		j := strings.Index(line[i:], base)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(base)
		before, _ := utf8.DecodeLastRuneInString(line[:start])
		after, _ := utf8.DecodeRuneInString(line[end:])
		next, _ := utf8.DecodeRuneInString(line[min(end+1, len(line)):])
		if !nameRune(before) && (!nameRune(after) || (after == '.' && !nameRune(next))) {
			return true
		}
		i = start + 1
	}
}

func nameRune(r rune) bool {
	return r == '_' || r == '-' || r == '.' || r == '/' ||
		('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9')
}

// pluck は、xs の各要素から f で取り出した文字列を並べます。
func pluck[T any](xs []T, f func(T) string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}

	return out
}

// diffSeq は、正本の並び a と訳の並び b が食い違えば、最初に食い違う位置と両方の値を述べます。同じなら空。
func diffSeq(what string, a, b []string) string {
	for i := 0; i < max(len(a), len(b)); i++ {
		if i < len(a) && i < len(b) && a[i] == b[i] {
			continue
		}

		return fmt.Sprintf("%sが食い違います（正本 %d 件・訳 %d 件、%d 番目: 正本 %s / 訳 %s）",
			what, len(a), len(b), i+1, shown(a, i), shown(b, i))
	}

	return ""
}

// diffLines は、正本の中身 a と訳の中身 b が食い違えば、最初に食い違う行と両方の行を述べます。同じなら空。
func diffLines(what, a, b string) string {
	if a == b {
		return ""
	}
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < max(len(la), len(lb)); i++ {
		if i < len(la) && i < len(lb) && la[i] == lb[i] {
			continue
		}

		return fmt.Sprintf("%sが食い違います（%d 行目: 正本 %s / 訳 %s）", what, i+1, shown(la, i), shown(lb, i))
	}

	return what + "が食い違います"
}

// shown は、xs[i] を引用符で囲んで、長ければ切って返します。無ければ「（無し）」。
func shown(xs []string, i int) string {
	if i >= len(xs) {
		return "（無し）"
	}
	s := xs[i]
	if utf8.RuneCountInString(s) > maxShown {
		s = string([]rune(s)[:maxShown]) + "…"
	}

	return fmt.Sprintf("%q", s)
}
