package ghactions

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMergedPulls(t *testing.T) {
	t.Parallel()

	const first = testBase + "/pulls?base=admin&per_page=100&state=closed"
	const next = first + "&page=2"
	const merged = `{"number": 7, "merged_at": "2026-12-01T00:00:00Z", "base": {"ref": "admin"}}`
	const closed = `{"number": 8, "merged_at": null, "base": {"ref": "admin"}}`
	const older = `{"number": 3, "merged_at": "2026-11-01T00:00:00Z", "base": {"ref": "admin"}}`

	t.Run("頁をたどり、merge せずに閉じたものを除いて返す", func(t *testing.T) {
		t.Parallel()
		g := &paged{pages: map[string]string{first: "[" + closed + "," + merged + "]", next: "[" + older + "]"}, links: map[string]string{first: next}}
		got, err := MergedPulls(API{G: g, Base: testBase}, "admin")
		require.NoError(t, err)
		assert.Equal(t, []int{7, 3}, got)
	})

	t.Run("1件も無ければ空", func(t *testing.T) {
		t.Parallel()
		got, err := MergedPulls(API{G: &fixed{body: `[]`}, Base: testBase}, "admin")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	for _, at := range []string{`false`, `""`, `{}`, `"invalid"`} {
		t.Run("merged_at が "+at+" の行を、merge 済みと読まない", func(t *testing.T) {
			t.Parallel()
			_, err := MergedPulls(API{G: &fixed{body: `[{"number": 7, "merged_at": ` + at + `, "base": {"ref": "admin"}}]`}, Base: testBase}, "admin")
			require.ErrorIs(t, err, ErrAPI)
		})
	}

	t.Run("merged_at の無い行を、merge していないと読まない", func(t *testing.T) {
		t.Parallel()
		_, err := MergedPulls(API{G: &fixed{body: `[{"number": 7, "base": {"ref": "admin"}}]`}, Base: testBase}, "admin")
		require.ErrorIs(t, err, ErrAPI)
	})

	t.Run("2頁目を読めなければ、読めた分を返さない", func(t *testing.T) {
		t.Parallel()
		g := &paged{pages: map[string]string{first: "[" + closed + "]"}, links: map[string]string{first: next}}
		got, err := MergedPulls(API{G: g, Base: testBase}, "admin")
		require.ErrorIs(t, err, ErrAPI)
		assert.Nil(t, got)
	})

	t.Run("行の無い頁が次の頁を示せば読み切れない", func(t *testing.T) {
		t.Parallel()
		g := &paged{pages: map[string]string{first: `[]`, next: `[]`}, links: map[string]string{first: next}}
		_, err := MergedPulls(API{G: g, Base: testBase}, "admin")
		require.ErrorIs(t, err, ErrAPI)
	})

	for name, body := range map[string]string{
		"番号が無い":        `[{"merged_at": null, "base": {"ref": "admin"}}]`,
		"base が別のブランチ": `[{"number": 7, "merged_at": null, "base": {"ref": "develop"}}]`,
		"同じ番号が2回":      "[" + merged + "," + merged + "]",
	} {
		t.Run(name+"なら読み切れない", func(t *testing.T) {
			t.Parallel()
			_, err := MergedPulls(API{G: &fixed{body: body}, Base: testBase}, "admin")
			require.ErrorIs(t, err, ErrAPI)
		})
	}
}
