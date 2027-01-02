// Package doclang は、文書（Markdown）の正本 `X.md` を書く言語を1箇所で持ちます（ADR-0030 決定6）。
//
// 文書の見出しや表の見出しの行を名指しで読む道具は、読む字面を [Pick] で言語ごとに持ち、正本には [Current] を渡します。
package doclang

import "fmt"

// Lang は文書を書く言語です。
type Lang string

// 文書を書く言語。
const (
	English  Lang = "en"
	Japanese Lang = "ja"
)

// Current は正本の言語です。
const Current = English

// Pick は、lang の字面を返します。知らない言語なら panic する（空の字面で読めば、対象の無い検査が成功になる）。
func Pick[T any](lang Lang, en, ja T) T {
	switch lang {
	case English:
		return en
	case Japanese:
		return ja
	default:
		panic(fmt.Sprintf("doclang: 知らない言語 %q", lang))
	}
}
