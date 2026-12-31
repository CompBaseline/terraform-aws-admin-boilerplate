package main

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/xerrors"
)

// segment は、HCL の本体か object の中の、名前の付くひとかたまりです。直前のかたまりの次の行から、自分の終わりの行まで。前に付くコメントと空行を含む。
// 無名の locals は、持つ項目ごとの名前を持ちます。
type segment struct {
	names      []string
	start, end int
	// 中を辿れるかたまりだけが、どちらか1つを持つ。
	body   *hclsyntax.Body
	object *hclsyntax.ObjectConsExpr
}

// cutSegment は、path の指すかたまりを src から切ります。path は、外側から順に並べた名前です。
func cutSegment(src string, path ...string) (string, error) {
	all, _, err := segmentsIn(src, path[:len(path)-1])
	if err != nil {
		return "", err
	}

	at, err := onlySegment(all, path)
	if err != nil {
		return "", err
	}

	return src[:all[at].start] + src[all[at].end:], nil
}

// pasteSegment は、path の指すかたまりを、complete から字面のまま src へ戻します。位置は、complete での並びで直前に在り、src にも1つだけ在る
// かたまりの後。無ければ、入れ物の先頭です。src に既に在れば errShape。
func pasteSegment(src, complete string, path ...string) (string, error) {
	from, _, err := segmentsIn(complete, path[:len(path)-1])
	if err != nil {
		return "", xerrors.Wrap(err, "完成の木")
	}

	i, err := onlySegment(from, path)
	if err != nil {
		return "", xerrors.Wrap(err, "完成の木")
	}

	now, at, err := segmentsIn(src, path[:len(path)-1])
	if err != nil {
		return "", err
	}

	if len(named(now, from[i].names)) != 0 {
		return "", xerrors.Wrapf(errShape, "%s が既に在ります", strings.Join(path, " の "))
	}

	for _, before := range slices.Backward(from[:i]) {
		if hit := named(now, before.names); len(hit) == 1 {
			at = now[hit[0]].end

			break
		}
	}

	return src[:at] + complete[from[i].start:from[i].end] + src[at:], nil
}

// nullValue は、かたまりが、注の行の後の、値が null の項目であること。
var nullValue = regexp.MustCompile(`^(?:[ \t]*(?:#.*)?\n)*[^=#\n]+=[ \t(]*null\b`)

// hasSegment は、path の指すかたまりが src に在るかを返します。入れ物ごと無いときも false。
func hasSegment(src string, path ...string) (bool, error) {
	if _, err := parseHCL(src); err != nil {
		return false, err
	}

	all, _, err := segmentsIn(src, path[:len(path)-1])
	if err != nil {
		return false, nil //nolint:nilerr // 読めない src は上で落とした。残るのは、入れ物が無いことだけ
	}

	return len(named(all, path[len(path)-1:])) != 0, nil
}

// nullSegment は、path の指すかたまりが、値が null の項目かを返します。
func nullSegment(src string, path ...string) (bool, error) {
	all, _, err := segmentsIn(src, path[:len(path)-1])
	if err != nil {
		return false, err
	}

	at, err := onlySegment(all, path)
	if err != nil {
		return false, err
	}

	return nullValue.MatchString(src[all[at].start:all[at].end]), nil
}

// segmentsIn は、path の指す入れ物の中のかたまりと、入れ物の中身の始まりの位置を返します。path が空なら src の全体です。
func segmentsIn(src string, path []string) ([]segment, int, error) {
	body, err := parseHCL(src)
	if err != nil {
		return nil, 0, err
	}

	all, from := bodySegments(src, body, 0), 0

	for i := range path {
		at, err := onlySegment(all, path[:i+1])
		if err != nil {
			return nil, 0, err
		}

		switch s := all[at]; {
		case s.body != nil:
			from = nextLine(src, s.body.SrcRange.Start.Byte)
			all = bodySegments(src, s.body, from)
		case s.object != nil:
			from = nextLine(src, s.object.OpenRange.Start.Byte)
			all = objectSegments(src, s.object, from)
		default:
			return nil, 0, xerrors.Wrapf(errShape, "%s は、中を持つかたまりではありません", strings.Join(path[:i+1], " の "))
		}
	}

	return all, from, nil
}

// onlySegment は、path の最後の名前を持つ、ただ1つのかたまりの位置です。1つでなければ errShape。
func onlySegment(all []segment, path []string) (int, error) {
	hit := named(all, path[len(path)-1:])
	if len(hit) != 1 {
		return 0, xerrors.Wrapf(errShape, "%s が %d 個です", strings.Join(path, " の "), len(hit))
	}

	return hit[0], nil
}

// named は、names のどれかを持つかたまりの位置を返します。
func named(all []segment, names []string) []int {
	var out []int

	for i, s := range all {
		if slices.ContainsFunc(s.names, func(n string) bool { return slices.Contains(names, n) }) {
			out = append(out, i)
		}
	}

	return out
}

func bodySegments(src string, body *hclsyntax.Body, from int) []segment {
	out := make([]segment, 0, len(body.Attributes)+len(body.Blocks))

	for name, a := range body.Attributes {
		object, _ := a.Expr.(*hclsyntax.ObjectConsExpr)
		out = append(out, segment{names: []string{name}, start: a.SrcRange.Start.Byte, end: a.SrcRange.End.Byte, object: object})
	}

	for _, b := range body.Blocks {
		out = append(out, segment{names: blockNames(src, b), start: b.TypeRange.Start.Byte, end: b.CloseBraceRange.End.Byte, body: b.Body})
	}

	return joined(src, out, from)
}

func objectSegments(src string, object *hclsyntax.ObjectConsExpr, from int) []segment {
	out := make([]segment, 0, len(object.Items))

	for _, item := range object.Items {
		key := item.KeyExpr.Range()
		inner, _ := item.ValueExpr.(*hclsyntax.ObjectConsExpr)
		out = append(out, segment{names: []string{textOf(src, key)}, start: key.Start.Byte, end: item.ValueExpr.Range().End.Byte, object: inner})
	}

	return joined(src, out, from)
}

// joined は、かたまりを書かれた順に並べ、始まりを直前のかたまりの次の行まで、終わりを行の終わりまで広げます。
func joined(src string, all []segment, from int) []segment {
	slices.SortFunc(all, func(a, b segment) int { return cmp.Compare(a.start, b.start) })

	for i := range all {
		all[i].start, all[i].end = from, nextLine(src, all[i].end)
		from = all[i].end
	}

	return all
}

// blockNames は、block の名前です。assert は、条件が最初に読む値で呼びます。
func blockNames(src string, b *hclsyntax.Block) []string {
	switch b.Type {
	case "locals":
		out := make([]string, 0, len(b.Body.Attributes))
		for name := range b.Body.Attributes {
			out = append(out, "locals."+name)
		}

		return out
	case "assert":
		if a := b.Body.Attributes["condition"]; a != nil {
			if read := a.Expr.Variables(); len(read) != 0 {
				return []string{"assert " + textOf(src, read[0].SourceRange())}
			}
		}
	default:
	}

	name := strings.Join(append([]string{b.Type}, b.Labels...), " ")
	if a := b.Body.Attributes["target"]; a != nil {
		name += " " + textOf(src, a.Expr.Range())
	}

	return []string{name}
}

func textOf(src string, r hcl.Range) string { return src[r.Start.Byte:r.End.Byte] }

// nextLine は、at を含む行の次の行の始まりです。
func nextLine(src string, at int) int {
	if i := strings.IndexByte(src[at:], '\n'); i >= 0 {
		return at + i + 1
	}

	return len(src)
}
