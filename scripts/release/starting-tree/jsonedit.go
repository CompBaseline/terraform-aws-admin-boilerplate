package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"scripts/lib/xerrors"
)

// span は、JSON の中の1つの値の位置です。object の子では、start は key の頭を指します。
type span struct {
	key        string
	start, end int
	value      int
}

// children は、path の指す object か array の子の位置と、閉じる括弧の位置を返します。
// 字面を保って子だけを外すために使います。作り直すと、人の書いた改行と並びが失われます。
func children(src string, path ...string) ([]span, int, error) {
	from := 0

	for _, key := range path {
		kids, _, err := childrenAt(src, from)
		if err != nil {
			return nil, 0, err
		}

		found := -1

		for _, k := range kids {
			if k.key == key {
				if found >= 0 {
					return nil, 0, xerrors.Wrapf(errShape, "JSON の鍵 %s が重複しています", key)
				}

				found = k.value
			}
		}

		if found < 0 {
			return nil, 0, xerrors.Wrapf(errShape, "JSON の鍵 %s がありません", strings.Join(path, "."))
		}

		from = found
	}

	return childrenAt(src, from)
}

func childrenAt(src string, from int) ([]span, int, error) {
	dec := json.NewDecoder(strings.NewReader(src[from:]))

	open, err := dec.Token()
	if err != nil {
		return nil, 0, xerrors.Join(errShape, err)
	}

	delim, ok := open.(json.Delim)
	if !ok {
		return nil, 0, xerrors.Wrap(errShape, "JSON の object か array ではありません")
	}

	var kids []span

	for dec.More() {
		k := span{start: skip(src, from+int(dec.InputOffset()))}

		if delim == '{' {
			name, err := dec.Token()
			if err != nil {
				return nil, 0, xerrors.Join(errShape, err)
			}

			k.key, _ = name.(string)
		}

		k.value = skip(src, from+int(dec.InputOffset()))

		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, 0, xerrors.Join(errShape, err)
		}

		k.end = from + int(dec.InputOffset())
		kids = append(kids, k)
	}

	if _, err := dec.Token(); err != nil {
		return nil, 0, xerrors.Join(errShape, err)
	}

	return kids, from + int(dec.InputOffset()) - 1, nil
}

func skip(src string, i int) int {
	for i < len(src) && strings.IndexByte(" \t\r\n,:", src[i]) >= 0 {
		i++
	}

	return i
}

// dropChildren は、path の指す object か array から、drop が真の子を外し、外した数を返します。
func dropChildren(src string, drop func(key, value string) (bool, error), path ...string) (string, int, error) {
	kids, closing, err := children(src, path...)
	if err != nil {
		return "", 0, err
	}

	if len(kids) == 0 {
		return src, 0, nil
	}

	var (
		kept    []string
		dropped int
	)

	prev := strings.LastIndexAny(src[:kids[0].start], "[{") + 1

	for _, k := range kids {
		out, err := drop(k.key, src[k.value:k.end])
		if err != nil {
			return "", 0, err
		}

		if out {
			dropped++
		} else {
			kept = append(kept, strings.TrimPrefix(src[prev:k.end], ","))
		}

		prev = k.end
	}

	tail := src[kids[len(kids)-1].end:closing]
	if len(kept) == 0 {
		tail = ""
	}

	return src[:strings.LastIndexAny(src[:kids[0].start], "[{")+1] + strings.Join(kept, ",") + tail + src[closing:], dropped, nil
}

// replaceValue は、path の指す値を value に替えます。
func replaceValue(src, value string, path ...string) (string, error) {
	kids, _, err := children(src, path[:len(path)-1]...)
	if err != nil {
		return "", err
	}

	for _, k := range kids {
		if k.key == path[len(path)-1] {
			return src[:k.value] + value + src[k.end:], nil
		}
	}

	return "", xerrors.Wrapf(errShape, "JSON の鍵 %s がありません", strings.Join(path, "."))
}

// appendMember は、path の指す object の最後に member（鍵と値の字面）を足します。字下げは最後の子に合わせます。
func appendMember(src, member string, path ...string) (string, error) {
	kids, _, err := children(src, path...)
	if err != nil {
		return "", err
	}

	if len(kids) == 0 {
		return "", xerrors.Wrapf(errShape, "%s が空です", strings.Join(path, "."))
	}

	last := kids[len(kids)-1]
	indent := src[strings.LastIndexAny(src[:last.start], ",{")+1 : last.start]

	return src[:last.end] + "," + indent + member + src[last.end:], nil
}

// addItems は、path の指す object か array の最後に items（要素か、鍵と値の字面）を足します。空なら、開く括弧の行に合わせて字下げします。
func addItems(src string, items []string, path ...string) (string, error) {
	kids, closing, err := children(src, path...)
	if err != nil {
		return "", err
	}

	if len(kids) != 0 {
		last := kids[len(kids)-1]
		sep := "," + indentOf(src, last)

		return src[:last.end] + sep + strings.Join(items, sep) + src[last.end:], nil
	}

	open := strings.LastIndexAny(src[:closing], "[{") + 1
	line := src[strings.LastIndexByte(src[:open], '\n')+1 : open]
	indent := "\n" + line[:len(line)-len(strings.TrimLeft(line, " \t"))]

	return src[:open] + indent + "  " + strings.Join(items, ","+indent+"  ") + indent + src[closing:], nil
}

// jsonRow は、鍵と値の組を、並びを保って1行の object にします。
func jsonRow(fields [][2]any) (string, error) {
	out := make([]string, 0, len(fields))

	for _, f := range fields {
		var b bytes.Buffer

		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)

		if err := enc.Encode(f[1]); err != nil {
			return "", xerrors.Join(errShape, err)
		}

		out = append(out, fmt.Sprintf("%q: %s", f[0], strings.TrimSpace(b.String())))
	}

	return "{" + strings.Join(out, ", ") + "}", nil
}

func valid(src string) (string, error) {
	if !json.Valid(bytes.TrimSpace([]byte(src))) {
		return "", xerrors.Wrap(errShape, "書き換えた後の JSON を読めません")
	}

	return src, nil
}
