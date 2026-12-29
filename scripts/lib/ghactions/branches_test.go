package ghactions

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBranchNames(t *testing.T) {
	t.Parallel()

	const first = testBase + "/branches?per_page=100"
	const next = first + "&page=2"

	t.Run("頁をたどって、すべての名前を返す", func(t *testing.T) {
		t.Parallel()
		g := &paged{pages: map[string]string{first: `[{"name": "main"}]`, next: `[{"name": "admin"}]`}, links: map[string]string{first: next}}
		got, err := BranchNames(API{G: g, Base: testBase})
		require.NoError(t, err)
		assert.Equal(t, map[string]bool{"main": true, "admin": true}, got)
	})

	for name, g := range map[string]*paged{
		"2頁目を読めない":   {pages: map[string]string{first: `[{"name": "main"}]`}, links: map[string]string{first: next}},
		"1件も無い":      {pages: map[string]string{first: `[]`}},
		"2頁目に行が無い":   {pages: map[string]string{first: `[{"name": "main"}]`, next: `[]`}, links: map[string]string{first: next}},
		"名前が無い":      {pages: map[string]string{first: `[{}]`}},
		"同じ名前が2回現れる": {pages: map[string]string{first: `[{"name": "main"}]`, next: `[{"name": "main"}]`}, links: map[string]string{first: next}},
		"頁の番号が2つ在る":  {pages: map[string]string{first: `[{"name": "main"}]`, first + "&page=2&page=3": `[{"name": "x"}]`}, links: map[string]string{first: first + "&page=2&page=3"}},
		"頁が飛ぶ":       {pages: map[string]string{first: `[{"name": "main"}]`, first + "&page=3": `[{"name": "x"}]`}, links: map[string]string{first: first + "&page=3"}},
		"別の一覧へ移る":    {pages: map[string]string{first: `[{"name": "main"}]`}, links: map[string]string{first: testBase + "/tags?per_page=100"}},
	} {
		t.Run(name+"なら、読めた分を返さずに失敗する", func(t *testing.T) {
			t.Parallel()
			got, err := BranchNames(API{G: g, Base: testBase})
			require.ErrorIs(t, err, ErrAPI)
			assert.Nil(t, got)
		})
	}
}
