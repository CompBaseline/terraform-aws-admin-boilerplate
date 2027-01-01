package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"scripts/lib/xerrors"
)

// jsonElement は、サンプルだけが、最上位が配列の JSON の宣言へ持ち込んだ要素。manifest が、要素の name で名指す。
type jsonElement struct {
	// file は、リポジトリのルートからの相対パス。
	file string
	name string
}

var errJSONElement = xerrors.New("❌ manifest の JSON の配列の要素が、宣言にちょうど1つありません")

type elementSpan struct {
	name       string
	start, end int
}

// dropJSONElements は、manifest の JSON の配列の要素を、宣言のほかの字面を変えずに外す書き換えを p へ加えます。名指した要素が
// ちょうど1つでなければ誤りにし、p には何も加えない。書き換えた後に読み直し、残りの要素が元の字面と順のままであることを確かめる。
func dropJSONElements(root string, ds []domain, p *plan) error {
	byFile := map[string][]string{}
	for _, d := range ds {
		for _, e := range d.jsonElements {
			byFile[e.file] = append(byFile[e.file], e.name)
		}
	}
	writes := map[string]string{}
	var dropped []string
	for _, f := range slices.Sorted(maps.Keys(byFile)) {
		raw, err := plannedContent(root, f, p)
		if err != nil {
			return err
		}
		for _, name := range byFile[f] {
			if raw, err = removeElement(raw, name); err != nil {
				return xerrors.Wrapf(err, "%s: %s", f, name)
			}
			dropped = append(dropped, f+": "+name)
		}
		writes[f] = string(raw)
	}
	maps.Copy(p.writes, writes)
	p.droppedJSONKeys = append(p.droppedJSONKeys, dropped...)
	return nil
}

func removeElement(raw []byte, name string) ([]byte, error) {
	spans, err := elements(raw)
	if err != nil {
		return nil, err
	}
	named := func(s elementSpan) bool { return s.name == name }
	i := slices.IndexFunc(spans, named)
	if i < 0 || slices.ContainsFunc(spans[i+1:], named) {
		return nil, xerrors.Wrapf(errJSONElement, "%q", name)
	}
	from, to := bytes.IndexByte(raw, '[')+1, spans[i].end
	switch {
	case i > 0:
		from = spans[i-1].end
	case len(spans) > 1:
		to += bytes.IndexByte(raw[to:], ',') + 1
	}
	out := slices.Concat(raw[:from], raw[to:])
	rest, err := elements(out)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(elementTexts(out, rest), elementTexts(raw, slices.Delete(slices.Clone(spans), i, i+1))) {
		return nil, xerrors.Wrapf(errJSONShape, "%q を外すと、ほかの要素が変わります", name)
	}
	return out, nil
}

func elementTexts(raw []byte, spans []elementSpan) []string {
	out := make([]string, 0, len(spans))
	for _, s := range spans {
		out = append(out, string(raw[s.start:s.end]))
	}
	return out
}

// elements は、最上位の配列の各要素の name と、元の字面での位置を、書かれた順で返します。配列でないか、要素を
// 読み取れなければ errJSONShape。
func elements(raw []byte) ([]elementSpan, error) {
	if !json.Valid(raw) {
		return nil, xerrors.Wrap(errJSONShape, "JSON として読めません")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('[') {
		return nil, xerrors.Wrap(errJSONShape, "配列ではありません")
	}
	var out []elementSpan
	for dec.More() {
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, xerrors.Wrap(errJSONShape, err.Error())
		}
		var e struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(v, &e); err != nil {
			return nil, xerrors.Wrap(errJSONShape, err.Error())
		}
		if e.Name == "" {
			return nil, xerrors.Wrap(errJSONShape, "name の無い要素があります")
		}
		end := int(dec.InputOffset())
		out = append(out, elementSpan{name: e.Name, start: end - len(v), end: end})
	}
	return out, nil
}
