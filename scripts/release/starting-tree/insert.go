package main

import (
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

// insertByField は、complete の path の指す array か object の行のうち、field の値が values のどれかであるものを、src の同じ path へ
// 字面のまま差し込みます。src に既に在る行は変えません。位置は、complete での並びで直前に在り、src にも在る行の後。無ければ先頭。
// complete に行がちょうど1つ無い、src に既に在る、src の側が空、のどれも errShape です。
func insertByField(src, complete, field string, values []string, path ...string) (string, error) {
	from, _, err := children(complete, path...)
	if err != nil {
		return "", err
	}

	ids, err := rowIDs(complete, field, from)
	if err != nil {
		return "", err
	}

	for _, v := range values {
		if n := count(ids, v); n != 1 {
			return "", xerrors.Wrapf(errShape, "完成の木に、%s が %s の行が %d 個です", field, v, n)
		}
	}

	for i, k := range from {
		if !slices.Contains(values, ids[i]) {
			continue
		}

		row := indentOf(complete, k) + complete[k.start:k.end]
		if src, err = insertAfter(src, row, field, ids[i], ids[:i], path...); err != nil {
			return "", err
		}
	}

	return src, nil
}

// insertAfter は、id の行 row を、before のうち src に在る最後の行の後へ入れます。
func insertAfter(src, row, field, id string, before []string, path ...string) (string, error) {
	kids, _, err := children(src, path...)
	if err != nil {
		return "", err
	}

	// どの宣言にも、管理アカウントの行が在る。
	if len(kids) == 0 {
		return "", xerrors.Wrapf(errShape, "差し込む先の %s に行がありません", strings.Join(path, "."))
	}

	ids, err := rowIDs(src, field, kids)
	if err != nil {
		return "", err
	}

	if slices.Contains(ids, id) {
		return "", xerrors.Wrapf(errShape, "%s が %s の行が既に在ります", field, id)
	}

	for _, b := range slices.Backward(before) {
		if i := slices.Index(ids, b); b != "" && i >= 0 {
			return src[:kids[i].end] + "," + row + src[kids[i].end:], nil
		}
	}

	open := strings.LastIndexAny(src[:kids[0].start], "[{") + 1

	return src[:open] + row + "," + src[open:], nil
}

// rowIDs は、行ごとの field の値です。field の無い行は空。
func rowIDs(src, field string, rows []span) ([]string, error) {
	out := make([]string, 0, len(rows))

	for _, k := range rows {
		v, _, err := stringField(src[k.value:k.end], field)
		if err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	return out, nil
}

// indentOf は、k の前の区切りから k までの字面（改行と字下げ）です。
func indentOf(src string, k span) string {
	return src[strings.LastIndexAny(src[:k.start], ",[{")+1 : k.start]
}

func count(ids []string, want string) int {
	n := 0

	for _, id := range ids {
		if id == want {
			n++
		}
	}

	return n
}
