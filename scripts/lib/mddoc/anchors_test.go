package mddoc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_UnescapeBackslash(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "b.md", UnescapeBackslash(`b\.md`))
	assert.Equal(t, `b\q\ `, UnescapeBackslash(`b\q\ `), "記号でない字の前のバックスラッシュは残す")
	assert.Equal(t, `\`, UnescapeBackslash(`\\`))
	assert.Empty(t, UnescapeBackslash(""))
}

func Test_Unescape(t *testing.T) {
	t.Parallel()

	t.Run("%xx を戻す", func(t *testing.T) {
		t.Parallel()
		got, ok := Unescape("a%20b")
		require.True(t, ok)
		assert.Equal(t, "a b", got)
	})
	t.Run("戻せなければ偽", func(t *testing.T) {
		t.Parallel()
		_, ok := Unescape("%zz")
		assert.False(t, ok)
	})
}

func Test_AnchorSet_Find(t *testing.T) {
	t.Parallel()

	a := AnchorSet{"usage": "h1", "Pin": "id:Pin"}
	t.Run("小文字にして引く", func(t *testing.T) {
		t.Parallel()
		at, ok := a.Find("Usage")
		require.True(t, ok)
		assert.Equal(t, "h1", at)
	})
	t.Run("明示のアンカーはそのままの字面でも引く", func(t *testing.T) {
		t.Parallel()
		at, ok := a.Find("Pin")
		require.True(t, ok)
		assert.Equal(t, "id:Pin", at)
	})
	t.Run("無ければ偽", func(t *testing.T) {
		t.Parallel()
		_, ok := a.Find("nope")
		assert.False(t, ok)
	})
}

func Test_Anchors(t *testing.T) {
	t.Parallel()

	got := Anchors(Structure{AnchorTexts: []string{"A", "B"}, Anchors: []string{"pin", "a"}})
	assert.Equal(t, AnchorSet{"a": "h0", "b": "h1", "pin": "id:pin"}, got, "見出しと同じ名前の明示のアンカーは、見出しを優先する")
}

func Test_headingAnchors(t *testing.T) {
	t.Parallel()

	t.Run("同じアンカーは2つ目から -1・-2 と続き、続けた名前が在れば番号を進める", func(t *testing.T) {
		t.Parallel()
		got := headingAnchors([]string{"A", "A-1", "A", "a"})
		assert.Equal(t, AnchorSet{"a": "h0", "a-1": "h1", "a-2": "h2", "a-3": "h3"}, got)
	})

	t.Run("番号付きの名前が後から来れば、その名前にさらに番号を付ける", func(t *testing.T) {
		t.Parallel()
		got := headingAnchors([]string{"Dup", "Dup", "Dup-1"})
		assert.Equal(t, AnchorSet{"dup": "h0", "dup-1": "h1", "dup-1-1": "h2"}, got)
	})

	t.Run("見出しの描画される文字からアンカーを作る", func(t *testing.T) {
		t.Parallel()
		got := headingAnchors([]string{"See [the guide](x.md#y)", "A &amp; B", "`code` *x*", "[`API`](guide.md)", "\\![Logo](ok.png)", "`[x](guide.md)`", "`[x](y)` [z](w)"})
		assert.Equal(t, AnchorSet{"see-the-guide": "h0", "a--b": "h1", "code-x": "h2", "api": "h3", "logo": "h4", "xguidemd": "h5", "xy-z": "h6"}, got)
	})

	t.Run("見出しが無ければ空", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, headingAnchors(nil))
	})
}

func Test_plainCode(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "<T> and Init", plainCode("`<T>` and __Init__"), "code の中は字面のまま、外は描画される文字")
}

func Test_hideCodeSpans(t *testing.T) {
	t.Parallel()

	got, spans := hideCodeSpans("a `b` c ` d")
	assert.Equal(t, "a \ue0100\ue011 c ` d", got, "閉じの無いバッククォートは退避しない")
	assert.Equal(t, []string{"`b`"}, spans)
}

func Test_showCodeSpans(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a `b` `c`", showCodeSpans("a \ue0100\ue011 \ue0101\ue011", []string{"`b`", "`c`"}))
}

func Test_plainHeading(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ in, want string }{
		"inline code の中は字面のまま":      {"`<T>` and `__init__`", "<T> and __init__"},
		"inline code の外は描画される文字にする": {"__Init__ `x`", "Init x"},
		"閉じの無いバッククォートはただの文字":        {"a ` b", "a ` b"},
		"逃がしたバッククォートは code を開かない":   {"\\`a\\` b", "`a` b"},
		"2つのバッククォートで囲んだ code":       {"``a ` b``", "a ` b"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, plainHeading(tc.in))
		})
	}
}

func Test_plainText(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ in, want string }{
		"リンクは文字だけ":        {"See [the guide](x.md#y) now", "See the guide now"},
		"参照の使用は文字だけ":      {"See [docs][d]", "See docs"},
		"画像は alt ごと落とす":   {"![logo](x.png) Title", " Title"},
		"autolink は中身だけ":  {"<https://e.example>", "https://e.example"},
		"HTML のタグを落とす":    {"A <code>b</code> c", "A b c"},
		"タグでない < > は残す":   {"a < b > c", "a < b > c"},
		"HTML コメントを落とす":   {"Title <!-- a > b -->", "Title "},
		"強調の記号を外す":        {"_Foo_ **bar** *baz* __qux__", "Foo bar baz qux"},
		"語の中の _ は残す":      {"snake_case_name", "snake_case_name"},
		"文字の参照を戻す":        {"A &amp; B", "A & B"},
		"バックスラッシュの逃がしを外す": {"a\\_b\\*", "a_b*"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, plainText(tc.in))
		})
	}
}

func Test_slug(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ in, want string }{
		"小文字にし、空白を - にする":     {"Look up denials in CloudTrail", "look-up-denials-in-cloudtrail"},
		"記号を落とし、数字は残す":        {"2.0b Create the profile for aws login", "20b-create-the-profile-for-aws-login"},
		"- と _ は残し、ほかの記号は落とす": {"a_b-c & d?", "a_b-c--d"},
		"日本語の文字は残し、全角の記号は落とす": {"段2: plan で突合する（再）", "段2-plan-で突合する再"},
		"前後の空白は落とす":           {"  Usage  ", "usage"},
		"空白の続きはそれぞれ - になる":    {"a  b", "a--b"},
		"ドットとスラッシュは落ちる":       {"3.11 docs/setup", "311-docssetup"},
		"結合文字は残す":             {in: "か\u3099き", want: "か\u3099き"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, slug(tc.in))
		})
	}
}

func Test_inlineLinkOutsideCode(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		in   string
		want bool
	}{
		"inline のリンク":     {in: "[a](b)", want: true},
		"参照の使用":           {in: "[a][b]", want: true},
		"code の中のリンクの形だけ": {in: "`[x](guide.md)`", want: false},
		"逃がした ]( はリンクでない": {in: `a\](b`, want: false},
		"リンクの形が無い":        {in: "Usage", want: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, inlineLinkOutsideCode(tc.in))
		})
	}
}

func Test_escapeReplacers(t *testing.T) {
	t.Parallel()

	esc, sym, back := escapeReplacers("*_")
	t.Run("逃がした記号を私用領域の文字へ写す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "ab", esc.Replace(`a\*b\_`))
	})
	t.Run("私用領域の文字を記号へ戻す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "a*b_", sym.Replace("ab"))
	})
	t.Run("私用領域の文字を逃がした形へ戻す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `a\*b\_`, back.Replace("ab"))
	})
}
