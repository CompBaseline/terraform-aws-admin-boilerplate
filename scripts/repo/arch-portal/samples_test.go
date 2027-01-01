package main

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/xerrors"
)

func Test_checkSelf(t *testing.T) {
	t.Parallel()

	fails := func(msg string) func() error {
		return func() error { p := problems{msg}; return p.err(errSite) }
	}
	pass := func() error { return nil }
	good, bad := sample{"良", "", pass}, sample{"悪", "理由", fails("理由: x")}

	t.Run("どれも期待どおりなら通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkSelf([]sample{good, bad}))
	})

	for name, ss := range map[string][]sample{
		"良い見本が落ちた": {{"良", "", fails("理由")}, bad},
		"悪い見本が通った": {good, {"悪", "理由", pass}},
		"別の理由で落ちた": {good, {"悪", "理由", fails("別")}},
		"良い見本が無い":  {bad},
		"悪い見本が無い":  {good},
		"見本が1つも無い": nil,
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkSelf(ss), errSelf)
		})
	}
}

func Test_allMention(t *testing.T) {
	t.Parallel()

	t.Run("違反の行のすべてが名指すときだけ真", func(t *testing.T) {
		t.Parallel()
		many := func(lines ...string) error { return problems(lines).err(errSite) }
		assert.True(t, allMention(many("a: 1", "a: 2"), "a"))
		assert.False(t, allMention(many("a: 1", "b: 2"), "a"))
		assert.True(t, allMention(xerrors.New("a だけの誤り"), "a"))
		assert.False(t, allMention(xerrors.New("別の誤り"), "a"))
	})
}

func Test_samples(t *testing.T) {
	t.Parallel()

	t.Run("検査は、どの見本も期待どおりに見分ける", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkSelf(samples()))
	})

	t.Run("違反の種類ごとに、悪い見本を持つ", func(t *testing.T) {
		t.Parallel()
		got := map[string]bool{}
		for _, s := range samples() {
			got[s.want] = true
		}
		for _, want := range []string{
			"", valueAccount, valueARN, valueMail, valueResource, valueLoad, valueMarkup, "<script>", "<a> の属性 href", "<image> の属性 href",
			"<style> が", "属性 onclick", "PNG の部分", wrongFiles, wrongSection, wrongMark, errMarkup.Error(), errInput.Error(),
		} {
			assert.True(t, got[want], want)
		}
	})
}

func Test_sampleInput(t *testing.T) {
	t.Parallel()

	t.Run("宣言とページの usecase が同じ", func(t *testing.T) {
		t.Parallel()
		in, dc := sampleInput(samplePNG())
		require.Len(t, in.pages, 1)
		require.Len(t, dc.Usecases, 1)
		assert.Equal(t, in.pages[0].Name, dc.Usecases[0].Name)
	})
}

func Test_samplePNG(t *testing.T) {
	t.Parallel()

	t.Run("1画素の PNG として読める", func(t *testing.T) {
		t.Parallel()
		img, err := png.Decode(bytes.NewReader(samplePNG()))
		require.NoError(t, err)
		assert.Equal(t, 1, img.Bounds().Dx())
	})
}

func Test_pngWithChunk(t *testing.T) {
	t.Parallel()

	t.Run("部分を足しても PNG として読める", func(t *testing.T) {
		t.Parallel()
		raw := pngWithChunk("tEXt", "a\x00b")
		assert.Contains(t, string(raw), "tEXta\x00b")
		_, err := png.Decode(bytes.NewReader(raw))
		require.NoError(t, err)
	})
}
