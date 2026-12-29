package githeads

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	sha1s = strings.Repeat("1", 40)
	sha2s = strings.Repeat("2", 40)
)

func TestParse(t *testing.T) {
	t.Parallel()

	t.Run("名前ごとの SHA を返す", func(t *testing.T) {
		t.Parallel()
		got, err := Parse(sha1s+"\trefs/heads/a\n"+sha2s+"\trefs/heads/release/v1.0.0\n", "\t", Prefix)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"a": sha1s, "release/v1.0.0": sha2s}, got)
	})

	t.Run("git が名前に許す ASCII の外の空白は読む", func(t *testing.T) {
		t.Parallel()
		got, err := Parse(sha1s+"\trefs/heads/作業\u3000中\n", "\t", Prefix)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"作業\u3000中": sha1s}, got)
	})

	for name, out := range map[string]string{
		"0件":      "",
		"途中で切れた行": sha1s + "\trefs/heads/a\n" + sha2s[:10],
		"ブランチ名の途中で切れた最終行": sha1s + "\trefs/heads/a\n" + sha2s + "\trefs/heads/devel",
		"余分な列を持つ行":        sha1s + "\trefs/heads/a\n" + sha2s + "\trefs/heads/develop\tx\n",
		"名前に空白を持つ行":       sha1s + "\trefs/heads/develop x\n",
		"行末に CR を持つ行":     sha1s + "\trefs/heads/develop\r\n",
		"SHA が短い":         sha1s[:39] + "\trefs/heads/a\n",
		"ブランチでない ref":     sha1s + "\trefs/tags/a\n",
		"名前が空":            sha1s + "\trefs/heads/\n",
		"空の行を挟む":          sha1s + "\trefs/heads/a\n\n" + sha2s + "\trefs/heads/b\n",
		"同じ名前の重複":         sha1s + "\trefs/heads/a\n" + sha1s + "\trefs/heads/a\n",
	} {
		t.Run(name+"は読み切れないとする", func(t *testing.T) {
			t.Parallel()
			_, err := Parse(out, "\t", Prefix)
			require.ErrorIs(t, err, ErrUnreadable)
		})
	}
}

func Test_notRefRune(t *testing.T) {
	t.Parallel()
	for _, r := range " \t\r\x00\x7f" {
		assert.True(t, notRefRune(r), "%q", r)
	}
	for _, r := range "a/-._あ\u0080\u00a0\u3000" {
		assert.False(t, notRefRune(r), "%q", r)
	}
}

// FuzzParse は、任意の出力で panic せず、受け入れたときは行と名前がちょうど対応することを確かめます。
func FuzzParse(f *testing.F) {
	f.Add(sha1s + "\trefs/heads/a\n" + sha2s + "\trefs/heads/release/v1.0.0\n")
	f.Add(sha1s + "\trefs/heads/devel")
	f.Add(sha1s + "\trefs/heads/a\tb\n")
	f.Add("\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, out string) {
		refs, err := Parse(out, "\t", Prefix)
		if err != nil {
			require.ErrorIs(t, err, ErrUnreadable)
			return
		}
		require.Len(t, refs, strings.Count(out, "\n"))
		for name, sha := range refs {
			require.Contains(t, out, sha+"\t"+Prefix+name+"\n")
		}
	})
}
