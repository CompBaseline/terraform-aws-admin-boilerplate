package main

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"scripts/lib/xerrors"
)

// 禁じる値の種類（ADR-0704 決定14）。
const (
	valueAccount  = "12桁の数字"
	valueARN      = "ARN"
	valueMail     = "メールアドレス"
	valueResource = "資源の ID"
)

var errValue = xerrors.New("❌ 図の材料に、公開してはいけない値があります")

// forbidden は、公開する字面のどこにも在ってはいけない値の形です。資源の ID は、`vpc-` のような種類と16進の8桁か17桁、
// 組織・OU・Root の ID、UUID（鍵など）、IAM の一意の ID、Hosted Zone の ID を見る。
var forbidden = []struct {
	name string
	re   *regexp.Regexp
}{
	{valueAccount, regexp.MustCompile(`[0-9]{12}`)},
	{valueARN, regexp.MustCompile(`(?i)arn:[a-z0-9-]*:`)},
	{valueMail, regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[A-Za-z0-9-]+`)},
	{valueResource, regexp.MustCompile(`(?:^|[^A-Za-z0-9-])[a-z]{1,12}-(?:[0-9a-f]{17}|[0-9a-f]{8})(?:[^0-9A-Za-z-]|$)`)},
	{valueResource, regexp.MustCompile(`(?:^|[^A-Za-z0-9-])(?:o-[a-z0-9]{10,32}|ou-[a-z0-9]{4,32}-[a-z0-9]{8,32}|r-[a-z0-9]{4,32})(?:[^0-9A-Za-z-]|$)`)},
	{valueResource, regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)},
	{valueResource, regexp.MustCompile(`A(?:KIA|SIA|ROA|IDA|GPA|NPA|CCA)[A-Z0-9]{16}`)},
	{valueResource, regexp.MustCompile(`(?:^|[^A-Za-z0-9])Z[A-Z0-9]{12,31}(?:[^A-Za-z0-9]|$)`)},
}

// checkValue は、文字 s に禁じる値が無いことを確かめます。見つけた値は、公開される記録に出さない。
func checkValue(p *problems, where, s string) {
	for _, f := range forbidden {
		if f.re.MatchString(s) {
			p.add("%s: %s の中にあります", f.name, where)
		}
	}
}

// checkValues は、ページ e の属性の値と文字を1つずつと、文字を全部つないだ列の両方で、禁じる値を探します。commit は、
// ページに出す公開の commit の名前で、16進の40桁に数字が12個続くことがあるので、その名前そのものだけを除く。
func checkValues(p *problems, e element, commit string) {
	var joined strings.Builder
	e.walk(func(c element) {
		if c.name == "" {
			if commit != "" && c.text == commit {
				joined.WriteByte(' ')

				return
			}
			joined.WriteString(c.text)
			checkValue(p, "文字", c.text)

			return
		}
		for _, a := range c.attrs {
			// 画像の中身は checkPNG が復号して見る。
			if c.name != "image" || a.name != "href" {
				checkValue(p, "<"+c.name+"> の属性 "+a.name, a.value)
			}
		}
	})
	checkValue(p, "つないだ文字", joined.String())
}

// checkMaterial は、コンテナへ渡す図の材料 raw の、JSON のキーと値に、禁じる値が無いことを確かめます。
func checkMaterial(name string, raw []byte) error {
	if !json.Valid(raw) {
		return xerrors.Wrapf(errInput, "%s が JSON ではありません", name)
	}
	var p problems
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if xerrors.Is(err, io.EOF) {
			return p.err(errValue)
		}
		if err != nil {
			return xerrors.Wrapf(errInput, "%s を解釈できません: %v", name, err)
		}
		switch v := tok.(type) {
		case string:
			checkValue(&p, name, v)
		case json.Number:
			checkValue(&p, name, v.String())
		}
	}
}
