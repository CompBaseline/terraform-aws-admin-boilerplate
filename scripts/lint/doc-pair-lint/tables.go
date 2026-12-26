package main

import (
	"fmt"
	"slices"
	"strings"

	"scripts/lib/cientry"
	"scripts/lib/doclang"
	"scripts/lib/mddoc"
	"scripts/lib/ownedattrs"
)

// machineTable は、機械が読む表を持つ正本 doc と、表の項目を読む関数です。read は、言語 lang で書いた文書を読む。
type machineTable struct {
	doc  string
	read func(lang doclang.Lang, src []byte) ([]string, error)
}

// machineTables は、機械が読む表の一覧です。正本と訳のどちらを残しても、読み手の得る項目を変えないために照らす。
var machineTables = []machineTable{
	{doc: ownedattrs.File, read: func(lang doclang.Lang, src []byte) ([]string, error) {
		pairs, err := ownedattrs.Parse(lang, src)

		return pluck(pairs, func(p ownedattrs.Pair) string { return p.Type + "." + p.Attr }), err
	}},
	{doc: cientry.ReadmeRolesFile, read: cientry.ParseReadmeRoles},
}

// checkTables は、tables の表を対 pairs の正本（英語）と訳（日本語）から同じ読み手で読み、項目の集合の食い違いを返します。対が無い表と、
// 読めない表も問題として挙げる。ファイルを読めなければエラー。
func checkTables(root string, pairs []pair, tables []machineTable) ([]string, error) {
	var out []string
	for _, t := range tables {
		at := slices.IndexFunc(pairs, func(p pair) bool { return p.doc == t.doc })
		if at < 0 {
			out = append(out, t.doc+": 機械が読む表を持つ文書に、正本と訳の対がありません")

			continue
		}
		doc, err := mddoc.ReadRegular(root, pairs[at].doc)
		if err != nil {
			return nil, err
		}
		ja, err := mddoc.ReadRegular(root, pairs[at].ja)
		if err != nil {
			return nil, err
		}
		a, errA := t.read(doclang.English, doc)
		b, errB := t.read(doclang.Japanese, ja)
		if errA != nil {
			out = append(out, fmt.Sprintf("%s: 機械が読む表を読めません: %v", pairs[at].doc, errA))
		}
		if errB != nil {
			out = append(out, fmt.Sprintf("%s: 機械が読む表を読めません: %v", pairs[at].ja, errB))
		}
		if errA != nil || errB != nil {
			continue
		}
		if s := diffSet(a, b); s != "" {
			out = append(out, fmt.Sprintf("%s: 機械が読む表の項目が正本と食い違います（%s）", pairs[at].ja, s))
		}
	}

	return out, nil
}

// diffSet は、正本の項目 a と訳の項目 b の、片方にだけ在るものを名指します。無ければ空。
func diffSet(a, b []string) string {
	only := func(x, y []string) []string {
		return slices.DeleteFunc(slices.Clone(x), func(s string) bool { return slices.Contains(y, s) })
	}
	var parts []string
	if s := only(a, b); len(s) > 0 {
		parts = append(parts, "正本にだけ在る: "+strings.Join(s, "、"))
	}
	if s := only(b, a); len(s) > 0 {
		parts = append(parts, "訳にだけ在る: "+strings.Join(s, "、"))
	}

	return strings.Join(parts, "。")
}
