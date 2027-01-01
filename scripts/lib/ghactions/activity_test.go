package ghactions

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/xerrors"
)

const (
	activityFirst = testBase + "/activity?direction=asc&per_page=100&ref=refs%2Fheads%2Fadmin"
	activityNext  = activityFirst + "&after=CURSOR"
)

var activityStart = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// act は、admin の i 番目の更新の記録。
func act(i int, kind, before, after string) Activity {
	return Activity{ID: int64(i), Before: before, After: after, Ref: "refs/heads/admin", At: activityStart.Add(time.Duration(i) * time.Minute), Type: kind}
}

func activityBody(t *testing.T, rows ...Activity) string {
	t.Helper()
	b, err := json.Marshal(append([]Activity{}, rows...))
	require.NoError(t, err)
	return string(b)
}

func TestActivities(t *testing.T) {
	t.Parallel()

	created := act(1, ActivityCreation, zeroSHA, shaA)
	merged := act(2, ActivityMerge, shaA, shaB)
	deleted := act(3, ActivityDeletion, shaB, zeroSHA)
	again := act(4, ActivityCreation, zeroSHA, shaC)

	t.Run("作り直しをまたぐ記録を、頁をたどって古い順にすべて返す", func(t *testing.T) {
		t.Parallel()
		g := &paged{pages: map[string]string{
			activityFirst: activityBody(t, created, merged),
			activityNext:  activityBody(t, deleted, again),
		}, links: map[string]string{activityFirst: activityNext}}
		got, err := Activities(API{G: g, Base: testBase}, "admin")
		require.NoError(t, err)
		assert.Equal(t, []Activity{created, merged, deleted, again}, got)
	})

	t.Run("次の頁が /repositories/<id>/ の形でも、同じ一覧と読む", func(t *testing.T) {
		t.Parallel()
		next := testRoot + "/repositories/42/activity?ref=refs%2Fheads%2Fadmin&per_page=100&direction=asc&after=CURSOR"
		g := &paged{pages: map[string]string{
			testBase: repoBody, activityFirst: activityBody(t, created), next: activityBody(t, merged),
		}, links: map[string]string{activityFirst: next}}
		got, err := Activities(API{G: g, Base: testBase, Root: testRoot}, "admin")
		require.NoError(t, err)
		assert.Len(t, got, 2)
	})

	t.Run("一度も無い名前は0件", func(t *testing.T) {
		t.Parallel()
		got, err := Activities(API{G: &fixed{body: `[]`}, Base: testBase}, "admin")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("2頁目を読めなければ、読めた分を返さない", func(t *testing.T) {
		t.Parallel()
		g := &paged{pages: map[string]string{activityFirst: activityBody(t, created)}, links: map[string]string{activityFirst: activityNext},
			fail: map[string]error{activityNext: xerrors.Wrap(ErrAPI, "HTTP 502")}}
		got, err := Activities(API{G: g, Base: testBase}, "admin")
		require.ErrorIs(t, err, ErrAPI)
		assert.Nil(t, got)
	})

	t.Run("行の無い頁が次の頁を示せば読み切れない", func(t *testing.T) {
		t.Parallel()
		g := &paged{pages: map[string]string{activityFirst: `[]`, activityNext: `[]`}, links: map[string]string{activityFirst: activityNext}}
		_, err := Activities(API{G: g, Base: testBase}, "admin")
		require.ErrorIs(t, err, ErrAPI)
	})

	t.Run("次の頁が別のブランチの一覧なら読まない", func(t *testing.T) {
		t.Parallel()
		other := testBase + "/activity?direction=asc&per_page=100&ref=refs%2Fheads%2Fdevelop&after=CURSOR"
		g := &paged{pages: map[string]string{activityFirst: activityBody(t, created), other: activityBody(t, merged)}, links: map[string]string{activityFirst: other}}
		_, err := Activities(API{G: g, Base: testBase}, "admin")
		require.ErrorIs(t, err, ErrAPI)
		assert.Equal(t, []string{activityFirst}, g.calls)
	})

	for name, rows := range map[string][]Activity{
		"最初の記録が作成でない（古い記録が消えている）": {merged},
		"途中の記録が欠けている":             {created, deleted},
		"作成の後に削除を挟まず、また作成が在る":     {created, again},
		"時刻が前の記録より戻る": {created, func() Activity {
			m := merged
			m.At = activityStart
			return m
		}()},
	} {
		t.Run(name+"なら読み切れない", func(t *testing.T) {
			t.Parallel()
			_, err := Activities(API{G: &fixed{body: activityBody(t, rows...)}, Base: testBase}, "admin")
			require.ErrorIs(t, err, ErrAPI)
		})
	}
}

func Test_linked(t *testing.T) {
	t.Parallel()

	const ref = "refs/heads/admin"
	read := []Activity{act(1, ActivityCreation, zeroSHA, shaA)}

	t.Run("前の記録につながる記録を受け付ける", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, linked(read, act(2, ActivityMerge, shaA, shaB), ref))
	})

	t.Run("同じ時刻の記録を受け付ける", func(t *testing.T) {
		t.Parallel()
		r := act(2, "push", shaA, shaB)
		r.At = read[0].At
		require.NoError(t, linked(read, r, ref))
	})

	for name, edit := range map[string]func(*Activity){
		"id が無い":             func(a *Activity) { a.ID = 0 },
		"別のブランチの記録":          func(a *Activity) { a.Ref = "refs/heads/develop" },
		"種類が無い":              func(a *Activity) { a.Type = "" },
		"時刻が無い":              func(a *Activity) { a.At = time.Time{} },
		"before が sha の形でない": func(a *Activity) { a.Before = "" },
		"after が sha の形でない":  func(a *Activity) { a.After = shaB[:7] },
		"作成なのに before が在る":   func(a *Activity) { a.Type = ActivityCreation },
		"削除なのに after が在る":    func(a *Activity) { a.Type = ActivityDeletion },
		"削除でないのに after が無い":  func(a *Activity) { a.After = zeroSHA },
	} {
		t.Run(name+"なら受け付けない", func(t *testing.T) {
			t.Parallel()
			r := act(2, ActivityMerge, shaA, shaB)
			edit(&r)
			require.ErrorIs(t, linked(read, r, ref), ErrAPI)
		})
	}

	t.Run("作成でないのに before が無ければ、最初の記録でも受け付けない", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, linked(nil, act(1, "push", zeroSHA, shaA), ref), ErrAPI)
	})
}

func TestBranchRuns(t *testing.T) {
	t.Parallel()

	row := func(edit func(map[string]any)) string {
		r := map[string]any{"id": 7, "run_attempt": 1, "status": "waiting", "path": ".github/workflows/trivy-fs.yaml", "event": "push",
			"head_branch": "admin", "head_sha": shaA, "created_at": "2026-12-01T00:00:00Z"}
		if edit != nil {
			edit(r)
		}
		b, err := json.Marshal(map[string]any{"total_count": 1, "workflow_runs": []any{r}})
		require.NoError(t, err)
		return string(b)
	}

	countURL := testBase + "/actions/runs?" + url.Values{"branch": {"admin"}, "per_page": {"1"}}.Encode()

	for total, readable := range map[int]bool{maxListedRuns - 1: true, maxListedRuns: false} {
		t.Run(fmt.Sprintf("%d 件の一覧を読み始めるかを、先に件数で決める", total), func(t *testing.T) {
			t.Parallel()
			g := &paged{pages: map[string]string{countURL: fmt.Sprintf(`{"total_count": %d}`, total)}}
			_, err := BranchRuns(API{G: g, Base: testBase}, "admin")
			require.ErrorIs(t, err, ErrAPI)
			assert.Equal(t, readable, len(g.calls) == 2)
			assert.Equal(t, !readable, strings.Contains(err.Error(), "上限 1000 件に届く"))
		})
	}

	t.Run("上限より1件少ない一覧を、最後の頁まで読む", func(t *testing.T) {
		t.Parallel()
		const total = maxListedRuns - 1
		first := testBase + "/actions/runs?" + url.Values{"branch": {"admin"}, "per_page": {"100"}}.Encode()
		g := &paged{pages: map[string]string{countURL: fmt.Sprintf(`{"total_count": %d}`, total)}, links: map[string]string{}}
		for page, u := 0, first; page*100 < total; page++ {
			var rows []map[string]any
			for id := page*100 + 1; id <= min(page*100+100, total); id++ {
				rows = append(rows, map[string]any{"id": id, "run_attempt": 1, "status": "completed", "path": ".github/workflows/a.yaml", "event": "push",
					"head_branch": "admin", "head_sha": shaA, "created_at": "2026-12-01T00:00:00Z"})
			}
			b, err := json.Marshal(map[string]any{"total_count": total, "workflow_runs": rows})
			require.NoError(t, err)
			g.pages[u] = string(b)
			if (page+1)*100 < total {
				next := fmt.Sprintf("%s&page=%d", first, page+2)
				g.links[u], u = next, next
			}
		}
		got, err := BranchRuns(API{G: g, Base: testBase}, "admin")
		require.NoError(t, err)
		assert.Len(t, got, total)
	})

	t.Run("workflow で絞らず、ブランチの名前で問う", func(t *testing.T) {
		t.Parallel()
		u := testBase + "/actions/runs?" + url.Values{"branch": {"admin"}, "per_page": {"100"}}.Encode()
		got, err := BranchRuns(API{G: &paged{pages: map[string]string{countURL: `{"total_count": 1}`, u: row(nil)}}, Base: testBase}, "admin")
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, ".github/workflows/trivy-fs.yaml", got[0].Path)
		assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), got[0].CreatedAt)
	})

	t.Run("0件を0件と読む", func(t *testing.T) {
		t.Parallel()
		got, err := BranchRuns(API{G: &fixed{body: `{"total_count": 0, "workflow_runs": []}`}, Base: testBase}, "admin")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	listURL := testBase + "/actions/runs?" + url.Values{"branch": {"admin"}, "per_page": {"100"}}.Encode()
	for name, count := range map[string]string{"先に読んだ件数が一覧と違えば": `{"total_count": 1}`, "先に読む件数が無ければ": `{}`} {
		t.Run(name+"、0件の一覧を0件と読まない", func(t *testing.T) {
			t.Parallel()
			_, err := BranchRuns(API{G: &paged{pages: map[string]string{countURL: count, listURL: `{"total_count": 0, "workflow_runs": []}`}}, Base: testBase}, "admin")
			require.ErrorIs(t, err, ErrAPI)
		})
	}

	t.Run("件数が total_count に届かなければ読み切れない", func(t *testing.T) {
		t.Parallel()
		_, err := BranchRuns(API{G: &fixed{body: `{"total_count": 1, "workflow_runs": []}`}, Base: testBase}, "admin")
		require.ErrorIs(t, err, ErrAPI)
	})

	for name, edit := range map[string]func(map[string]any){
		"path が無い":       func(r map[string]any) { r["path"] = "" },
		"別のブランチの run":    func(r map[string]any) { r["head_branch"] = "develop" },
		"head の sha が無い": func(r map[string]any) { r["head_sha"] = "" },
		"event が無い":      func(r map[string]any) { r["event"] = "" },
		"created_at が無い": func(r map[string]any) { delete(r, "created_at") },
	} {
		t.Run(name+"なら読み切れない", func(t *testing.T) {
			t.Parallel()
			_, err := BranchRuns(API{G: &fixed{body: row(edit)}, Base: testBase}, "admin")
			require.ErrorIs(t, err, ErrAPI)
		})
	}
}
