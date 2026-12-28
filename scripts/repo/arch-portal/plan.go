package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

// resource は、見本の plan の managed resource 1つです。
type resource struct {
	Address string
	Type    string
	After   map[string]any
}

// indexKey は、address の最後の `["..."]` の中を取り出します。
var indexKey = regexp.MustCompile(`\["([^"]*)"\][^\["]*$`)

// callPrefix は、address の先頭の、最上位の module の呼び出しです。
var callPrefix = regexp.MustCompile(`^module\.[^.\[]+(\[("(?:[^"\\]|\\.)*"|\d+)\])?\.`)

// readPlan は、tf-policy extract が書いた見本の plan から managed resource を読みます。1つも無ければ errPlan。
func readPlan(file string) ([]resource, error) {
	raw, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return nil, xerrors.Join(errInput, xerrors.Wrap(err, file))
	}
	rs, err := parsePlan(raw)
	if err != nil {
		return nil, xerrors.Wrap(err, file)
	}

	return rs, nil
}

func parsePlan(raw []byte) ([]resource, error) {
	var doc struct {
		Changes []struct {
			Address string `json:"address"`
			Mode    string `json:"mode"`
			Type    string `json:"type"`
			Change  struct {
				After map[string]any `json:"after"`
			} `json:"change"`
		} `json:"resource_changes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, xerrors.Wrapf(errInput, "plan を解釈できません: %v", err)
	}
	var out []resource
	for _, c := range doc.Changes {
		if c.Mode == "data" {
			continue
		}
		if c.Mode != "managed" || c.Address == "" || c.Type == "" || c.Change.After == nil {
			return nil, xerrors.Wrapf(errInput, "plan の resource の形が想定と違います: %q（mode %q）", c.Address, c.Mode)
		}
		out = append(out, resource{Address: c.Address, Type: c.Type, After: c.Change.After})
	}
	if len(out) == 0 {
		return nil, xerrors.Wrap(errPlan, "plan に resource が1つもありません")
	}
	slices.SortFunc(out, func(a, b resource) int { return strings.Compare(a.Address, b.Address) })

	return out, nil
}

// inCall は、r が最上位の module の呼び出し call の中に在るかを返します。
func (r resource) inCall(call string) bool {
	rest, ok := strings.CutPrefix(r.Address, "module."+call)

	return ok && (strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "["))
}

// pathInCall は、最上位の module の呼び出しの名前を伏せた address です。呼び出しの間で同じ部品を見分ける。module の外の
// resource の address とは重ならない。
func (r resource) pathInCall() string { return callPrefix.ReplaceAllString(r.Address, "module.*.") }

func (s selector) matches(r resource) bool {
	return r.Type == s.Type && strings.Contains(r.Address, s.Address)
}

func (s selector) String() string {
	if s.Address == "" {
		return s.Type
	}

	return fmt.Sprintf("%s（address に %s）", s.Type, s.Address)
}

func selectAll(rs []resource, s selector) []resource {
	var out []resource
	for _, r := range rs {
		if s.matches(r) {
			out = append(out, r)
		}
	}

	return out
}

// eachValue は、r から [each] の Value の値を返します。無いか文字列でなければ false。
func (r resource) eachValue(name string) (string, bool) {
	if name == "key" {
		m := indexKey.FindStringSubmatch(r.Address)
		if m == nil {
			return "", false
		}

		return m[1], true
	}
	v, ok := r.After[name].(string)

	return v, ok && v != ""
}

// leaves は、r の属性を `.` 区切りの path でたどった先の文字列をすべて返します。途中の配列は要素をすべてたどる。無いか
// 文字列でない所は、何も名指さない空の字面で返す —— 読めない値が在ることを、呼ぶ側から隠さない。
func (r resource) leaves(path string) []string {
	var out []string
	var walk func(v any, keys []string)
	walk = func(v any, keys []string) {
		if list, ok := v.([]any); ok {
			for _, e := range list {
				walk(e, keys)
			}

			return
		}
		if m, ok := v.(map[string]any); ok && len(keys) > 0 {
			walk(m[keys[0]], keys[1:])

			return
		}
		s, _ := v.(string)
		if len(keys) > 0 {
			s = ""
		}
		out = append(out, s)
	}
	walk(r.After, strings.Split(path, "."))

	return out
}

// namesValue は、text が value を名指すかを返します。値そのものか、ARN や policy の中で区切りに挟まれて現れるときだけ
// 当てる —— 別の名前の一部としての一致を、線の根拠にしない。
func namesValue(text, value string) bool {
	if value == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(text[from:], value)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(value)
		if (start == 0 || strings.ContainsRune(`:/"`, rune(text[start-1]))) &&
			(end == len(text) || strings.ContainsRune(`:/"`, rune(text[end]))) {
			return true
		}
		from = start + 1
	}
}
