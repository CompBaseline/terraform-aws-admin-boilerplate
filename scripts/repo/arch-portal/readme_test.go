package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_readLead(t *testing.T) {
	t.Parallel()

	t.Run("最初の段落の1文目を返す", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, root, "u/"+readmeFile, "> 訳です。\n\n# u\n\n説明の文。次の文。\n")
		got, err := readLead(root, "u")
		require.NoError(t, err)
		assert.Equal(t, "説明の文。", got)
	})

	t.Run("文書が無いか、本文が無いか、文が終わらなければ落ちる", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, root, "empty/"+readmeFile, "# u\n\n- 一覧。\n\n本文。\n")
		put(t, root, "open/"+readmeFile, "# u\n\n終わらない文\n")
		put(t, root, "other/README.txt", "# u\n\n本文。\n")
		for _, u := range []string{"none", "empty", "open", "other"} {
			_, err := readLead(root, u)
			require.ErrorIs(t, err, errReadme, u)
		}
	})
}

func Test_firstParagraph(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ doc, want string }{
		"引用とコメントを飛ばす":         {"> 訳\n\n# a\n\n<!-- x -->\n本文\n続き\n\n次\n", "本文 続き"},
		"末尾の改行が無い":            {"# a\n本文", "本文"},
		"見出しの前の本文は使わない":       {"本文\n\n# a\n", ""},
		"本文の前の小見出しを飛ばす":       {"# a\n\n## b\n\n本文\n", "本文"},
		"行をまたぐコメントを飛ばす":       {"# a\n\n<!-- x。\ny。\n-->\n本文\n", "本文"},
		"閉じないコメントなら空":         {"# a\n\n<!-- x\n本文\n", ""},
		"本文の前に番号付きの一覧が来れば空":   {"# a\n\n1. b。\n\n本文\n", ""},
		"本文の前にほかの印の箇条書きが来れば空": {"# a\n\n* b。\n\n本文\n", ""},
		"数字で始まる本文":            {"# a\n\n13個の本文\n", "13個の本文"},
		"# の後に空きの無い本文":        {"# a\n\n#1 の本文\n", "#1 の本文"},
		"本文の前に箇条書きが来れば空":      {"# a\n\n- b\n\n本文\n", ""},
		"本文の前に表が来れば空":         {"# a\n\n|b|\n\n本文\n", ""},
		"本文の前にコードが来れば空":       {"# a\n\n```\n本文\n```\n", ""},
		"空の文書": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, firstParagraph(c.doc))
		})
	}
}

func Test_firstSentence(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		in, want string
		ok       bool
	}{
		"句点で終わる":       {"一つ。二つ。", "一つ。", true},
		"括弧の中の句点を数えない": {"旧（古い。名前）の物。次。", "旧（古い。名前）の物。", true},
		"コードの中の点を数えない": {"`a. b` を持つ。", "`a. b` を持つ。", true},
		"リンクは字だけにする":   {"[ADR](a.md) の物。", "ADR の物。", true},
		"字の無いリンクは消す":   {"[](a.md)本文。", "本文。", true},
		"太字の印を外す":      {"**太い**物。", "太い物。", true},
		"英語の文":         {"Holds v1.2 of it. Next.", "Holds v1.2 of it.", true},
		"英語の文が末尾で終わる":  {"Holds it.", "Holds it.", true},
		"終わりが無い":       {"終わらない", "", false},
		"空":            {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := firstSentence(c.in)
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.ok, ok)
		})
	}
}

func Test_inline(t *testing.T) {
	t.Parallel()

	t.Run("コードだけを要素にし、空の文字を作らない", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []element{tag("code", words("a")), words(" と "), tag("code", words("b"))}, inline("`a` と `b`"))
	})
}

// 任意の字面で panic せずに終わり、返す文が段落の中の、終わりの印で閉じた1文であること。
func FuzzReadLead(f *testing.F) {
	for _, s := range []string{"", "# a\n本文。", "# a\n<!-- x\n-->\n`a. b` を持つ（古い。）物。次。", "# a\n[x](y) Holds. ", "# a\n))。(。", "# \xff\n\xff。"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, doc string) {
		p := firstParagraph(doc)
		if strings.Contains(p, "\n") {
			t.Fatalf("段落 %q が1行ではありません", p)
		}
		got, ok := firstSentence(p)
		if ok != (strings.HasSuffix(got, "。") || strings.HasSuffix(got, ".")) {
			t.Fatalf("文 %q（%t）が、終わりの印と合いません", got, ok)
		}
		if plain := strings.ReplaceAll(mdLink.ReplaceAllString(p, "$1"), "**", ""); !strings.HasPrefix(plain, got) {
			t.Fatalf("文 %q が、段落 %q の始まりではありません", got, plain)
		}
		inline(got)
	})
}
