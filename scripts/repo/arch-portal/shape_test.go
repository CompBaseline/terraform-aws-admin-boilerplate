package main

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_attrs(t *testing.T) {
	t.Parallel()

	t.Run("名前ごとに値の形を持つ", func(t *testing.T) {
		t.Parallel()
		got := attrs("a", "^1$", "b", "^2$")
		assert.Len(t, got, 2)
		assert.True(t, got["b"].MatchString("2"))
	})
}

func Test_literal(t *testing.T) {
	t.Parallel()

	t.Run("記号も含めて、その字面だけに当たる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `^a\.b$`, literal("a.b"))
	})
}

func Test_checkShape(t *testing.T) {
	t.Parallel()

	svg := func(body ...element) element { return tag("svg", body...) }
	for name, c := range map[string]struct {
		in   element
		want int
	}{
		"許した要素":          {tag("p", words("a\nb")).with("class", "note"), 0},
		"許した図":           {svg(tag("path").with("d", "M1,2C3,4 5,6 7,8").with("fill", "none")), 0},
		"知らない要素":         {tag("object"), 1},
		"知らない属性":         {tag("p").with("id", "x"), 1},
		"知らない class":     {tag("p").with("class", "note x"), 1},
		"同じ属性が2つ":        {tag("p").with("class", "note").with("class", "note"), 1},
		"制御文字":           {tag("p", words("a\x01")), 1},
		"図の外の図の要素":       {tag("p", tag("path")), 1},
		"図の中の HTML の要素":  {svg(tag("p")), 1},
		"図の中の a":         {svg(tag("a").with("href", "#a")), 1},
		"図の中の style":     {svg(tag("style")), 1},
		"図の外の参照の色":       {svg(tag("polygon").with("fill", "url(#a)")), 1},
		"図の style 属性":    {svg(tag("polygon").with("style", "fill:red")), 1},
		"svg でない xmlns":  {svg().with("xmlns", "http://www.w3.org/1999/xhtml"), 1},
		"パスの知らない命令":      {svg(tag("path").with("d", "M1,2A1,1")), 1},
		"javascript の参照": {tag("a").with("href", "javascript:x"), 1},
		"外の参照":           {tag("a").with("href", "//example.com"), 1},
		"meta の refresh": {tag("meta").with("http-equiv", "refresh"), 1},
		"別の CSS":         {tag("style", words("a{}")), 1},
		"道具の CSS":        {tag("style", words(pageStyle)), 0},
		"参照の無い画像":        {svg(tag("image")), 1},
		"知らない要素の中は、1件だけ数える":   {tag("object", tag("script")), 1},
		"許した要素の中の知らない要素を見つける": {tag("div", tag("ul", tag("script"))), 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p problems
			checkShape(&p, c.in, pageShape)
			assert.Len(t, p, c.want, "%v", p)
		})
	}
}

func Test_checkPNG(t *testing.T) {
	t.Parallel()

	uri := func(raw []byte) string { return pngPrefix + base64.StdEncoding.EncodeToString(raw) }
	for name, c := range map[string]struct {
		in, want string
	}{
		"PNG":        {uri(samplePNG()), ""},
		"文字を持つ PNG":  {uri(pngWithChunk("tEXt", "Software\x00x")), ""},
		"禁じる値の文字":    {uri(pngWithChunk("tEXt", "a\x00b@example.com")), valueMail},
		"圧縮した文字":     {uri(pngWithChunk("iTXt", "x")), `"iTXt"`},
		"後ろの余り":      {uri(append(samplePNG(), 'x')), "余り"},
		"途中まで":       {uri(samplePNG()[:20]), "PNG ではありません"},
		"base64 でない": {pngPrefix + "!", "復号できません"},
		"空":          {"", "PNG ではありません"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p problems
			checkPNG(&p, c.in)
			if c.want == "" {
				assert.Empty(t, p)

				return
			}
			if assert.Len(t, p, 1) {
				assert.Contains(t, p[0], c.want)
			}
		})
	}
}

func Test_checkAttrs(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		in   element
		want problems
	}{
		"許した値":       {tag("x").with("a", "1"), nil},
		"許さない値":      {tag("x").with("a", "secret"), problems{notAllowed + ": <x> の属性 a"}},
		"知らない属性":     {tag("x").with("b", "secret"), problems{notAllowed + ": <x> の属性 b"}},
		"属性の重なり":     {tag("x").with("a", "1").with("a", "secret"), problems{notAllowed + ": <x> の属性 a の重なり"}},
		"href の無い画像": {tag("image").with("a", "1"), problems{notAllowed + ": <image> に href がありません"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p problems
			checkAttrs(&p, c.in, attrs("a", "^1$"))
			assert.Equal(t, c.want, p)
		})
	}
}
