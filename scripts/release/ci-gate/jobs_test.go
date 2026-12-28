package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jobsJSON(total, from, to int) string {
	var rows []string
	for id := from; id <= to; id++ {
		rows = append(rows, fmt.Sprintf(`{"id": %d, "run_attempt": 2, "name": "j%d", "conclusion": "success"}`, id, id))
	}
	return fmt.Sprintf(`{"total_count": %d, "jobs": [%s]}`, total, strings.Join(rows, ","))
}

func Test_ghJobs(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, pages ...string) ([]runJob, error) {
		t.Helper()
		srv := runsServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/5/attempts/2/jobs", r.URL.Path)
			assert.Equal(t, "100", r.URL.Query().Get("per_page"))
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			if !assert.NoError(t, err) || !assert.LessOrEqual(t, page, len(pages)) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(pages[page-1]))
		})
		return ghJobs(context.Background(), srv.Client(), srv.URL, "tok", 5, 2)
	}

	t.Run("100件を超える job を全頁読む", func(t *testing.T) {
		t.Parallel()
		jobs, err := read(t, jobsJSON(101, 1, 100), jobsJSON(101, 101, 101))
		require.NoError(t, err)
		require.Len(t, jobs, 101)
		assert.Equal(t, runJob{ID: 101, RunAttempt: 2, Name: "j101", Conclusion: "success"}, jobs[100])
	})
	t.Run("ちょうど100件なら次の頁を読まない", func(t *testing.T) {
		t.Parallel()
		jobs, err := read(t, jobsJSON(100, 1, 100))
		require.NoError(t, err)
		assert.Len(t, jobs, 100)
	})
	for name, pages := range map[string][]string{
		"総数より少ない":        {jobsJSON(3, 1, 2)},
		"総数より多い":         {jobsJSON(1, 1, 2)},
		"頁の間で総数が変わる":     {jobsJSON(101, 1, 100), jobsJSON(102, 101, 102)},
		"同じ job が2度現れる":  {jobsJSON(101, 1, 100), jobsJSON(101, 100, 100)},
		"別の試行の job が混ざる": {strings.Replace(jobsJSON(2, 1, 2), `"run_attempt": 2`, `"run_attempt": 1`, 1)},
	} {
		t.Run(name+"なら errRunsChanged", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, pages...)
			require.ErrorIs(t, err, errRunsChanged)
		})
	}
}

func Test_ghJobs_brokenPage(t *testing.T) {
	t.Parallel()
	srv := runsServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write([]byte(jobsJSON(101, 1, 100)))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	jobs, err := ghJobs(context.Background(), srv.Client(), srv.URL, "tok", 5, 2)
	require.ErrorIs(t, err, errRunsAPI)
	require.ErrorIs(t, err, errTransient)
	assert.Empty(t, jobs, "読めた頁だけを返さない")
}

func Test_markJobs(t *testing.T) {
	t.Parallel()
	k := runKey{5, 2}

	t.Run("読んだ job に印を付け、前の頁の印を残す", func(t *testing.T) {
		t.Parallel()
		seen := map[int64]bool{1: true}
		require.NoError(t, markJobs(seen, []runJob{{ID: 2, RunAttempt: 2}, {ID: 3, RunAttempt: 2}}, k))
		assert.Equal(t, map[int64]bool{1: true, 2: true, 3: true}, seen)
	})
	for name, jobs := range map[string][]runJob{
		"前の頁の job が再び現れる":  {{ID: 1, RunAttempt: 2}},
		"同じ頁に同じ job が2つ在る": {{ID: 2, RunAttempt: 2}, {ID: 2, RunAttempt: 2}},
		"別の試行の job が在る":    {{ID: 2, RunAttempt: 1}},
	} {
		t.Run(name+"なら errRunsChanged", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, markJobs(map[int64]bool{1: true}, jobs, k), errRunsChanged)
		})
	}
}

func Test_ghJobsPage(t *testing.T) {
	t.Parallel()

	t.Run("求めた頁の job と総数を読む", func(t *testing.T) {
		t.Parallel()
		srv := runsServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "3", r.URL.Query().Get("page"))
			_, _ = w.Write([]byte(`{"total_count": 3, "jobs": [{"id": 1, "run_attempt": 2, "name": "j", "conclusion": "failure", "steps": [{"name": "s", "conclusion": null}]}]}`))
		})
		jobs, total, err := ghJobsPage(context.Background(), srv.Client(), srv.URL, "tok", runKey{5, 2}, 3)
		require.NoError(t, err)
		assert.Equal(t, 3, total)
		assert.Equal(t, []runJob{{ID: 1, RunAttempt: 2, Name: "j", Conclusion: "failure", Steps: []jobStep{{Name: "s"}}}}, jobs)
	})

	for name, body := range map[string]string{
		"total_count が無い":       `{"jobs": []}`,
		"jobs が無い":              `{"total_count": 0}`,
		"本文が JSON でない":          `{`,
		"job に id が無い":          `{"total_count": 1, "jobs": [{"run_attempt": 2, "name": "j"}]}`,
		"job に name が無い":        `{"total_count": 1, "jobs": [{"id": 1, "run_attempt": 2}]}`,
		"job に run_attempt が無い": `{"total_count": 1, "jobs": [{"id": 1, "name": "j"}]}`,
		"404":                   "",
	} {
		t.Run(name+"なら errRunsAPI", func(t *testing.T) {
			t.Parallel()
			srv := runsServer(t, nil, func(w http.ResponseWriter, _ *http.Request) {
				if body == "" {
					w.WriteHeader(http.StatusNotFound)
				}
				_, _ = w.Write([]byte(body))
			})
			_, _, err := ghJobsPage(context.Background(), srv.Client(), srv.URL, "tok", runKey{5, 2}, 1)
			require.ErrorIs(t, err, errRunsAPI)
		})
	}
}

func Test_addFailedJobs(t *testing.T) {
	t.Parallel()

	t.Run("合否に数える、run が失敗した行だけを、run ごとに1度読む", func(t *testing.T) {
		t.Parallel()
		var ids [][2]int64
		list := func(_ context.Context, id int64, attempt int) ([]runJob, error) {
			ids = append(ids, [2]int64{id, int64(attempt)})
			return []runJob{{Name: "j", Conclusion: "failure"}}, nil
		}
		rows := []row{
			{Required: true, State: stateFailed, RunID: 1, Attempt: 3},
			{Required: true, State: stateFailed, RunID: 1, Attempt: 3},
			{Required: true, State: stateOK, RunID: 2},
			{State: stateFailed, RunID: 3},
			{Required: true, State: stateFailed},
			{Required: true, State: stateNotMade, RunID: 4},
			{Required: true, State: stateFailed, RunID: 5, Failed: []string{"既に在る理由"}},
		}
		addFailedJobs(context.Background(), list, rows, &bytes.Buffer{})
		assert.Equal(t, [][2]int64{{1, 3}}, ids)
		for i, r := range rows {
			if i < 2 {
				assert.Equal(t, []string{"j（failure）"}, r.Failed)
				continue
			}
			if r.RunID == 5 {
				assert.Equal(t, []string{"既に在る理由"}, r.Failed)
				continue
			}
			assert.Empty(t, r.Failed)
		}
	})

	t.Run("読めなければ、その旨を行に書いて状態を変えず、残りを読まない", func(t *testing.T) {
		t.Parallel()
		n := 0
		list := func(context.Context, int64, int) ([]runJob, error) {
			n++
			return nil, errRunsAPI
		}
		rows := []row{{Required: true, State: stateFailed, RunID: 1}, {Required: true, State: stateFailed, RunID: 2}}
		var out bytes.Buffer
		addFailedJobs(context.Background(), list, rows, &out)
		assert.Equal(t, 1, n)
		assert.Equal(t, stateFailed, rows[0].State)
		assert.Contains(t, rows[0].Failed[0], "読めませんでした")
		assert.Contains(t, out.String(), errRunsAPI.Error())
	})
}

func Test_failedJobs(t *testing.T) {
	t.Parallel()

	t.Run("失敗した job と step だけを並べる", func(t *testing.T) {
		t.Parallel()
		got := failedJobs([]runJob{
			{Name: "ok", Conclusion: "success", Steps: []jobStep{{Name: "x", Conclusion: "failure"}}},
			{Name: "bad", Conclusion: "failure", Steps: []jobStep{{Name: "a", Conclusion: "success"}, {Name: "b", Conclusion: "failure"}, {Name: "c", Conclusion: "cancelled"}, {Name: "d", Conclusion: "skipped"}}},
			{Name: "slow", Conclusion: "timed_out"},
		})
		assert.Equal(t, []string{"bad（failure）: b（failure）、c（cancelled）", `slow（timed\_out）`}, got)
	})

}

func Test_unsuccessful(t *testing.T) {
	t.Parallel()

	t.Run("成功・skip・neutral・完了していない、のほかは失敗", func(t *testing.T) {
		t.Parallel()
		for _, c := range []string{"", "success", "skipped", "neutral"} {
			assert.False(t, unsuccessful(c), c)
		}
		for _, c := range []string{"failure", "cancelled", "timed_out", "action_required", "startup_failure", "unknown"} {
			assert.True(t, unsuccessful(c), c)
		}
	})
}

func Test_plainText(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ in, want string }{
		"日本語と英数字はそのまま":    {"検査 go1", "検査 go1"},
		"改行を空白にする":        {"a\n## b\r", `a \#\# b `},
		"リンクと表の区切りを崩す":    {"[x](y)|", `\[x\]\(y\)\|`},
		"HTML と強調と逆斜線を崩す": {"<b>`*_\\", "\\<b\\>\\`\\*\\_\\\\"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, plainText(c.in))
		})
	}
}

func Test_writeFailedJobs(t *testing.T) {
	t.Parallel()

	t.Run("同じ run の検査を1つの項目にまとめ、一覧の無い行を書かない", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		writeFailedJobs(&b, []row{
			{Name: "a", RunID: 1, Failed: []string{"x", "y"}},
			{Name: "ok", RunID: 2},
			{Name: "b", RunID: 1, Failed: []string{"x", "y"}},
			{Name: "c", RunID: 3, Failed: []string{"z"}},
		})
		assert.Equal(t, "\n- a, b\n  - x\n  - y\n\n- c\n  - z\n", b.String())
	})
	t.Run("同じ run でも、一覧の違う検査は別の項目にする", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		writeFailedJobs(&b, []row{{Name: "a", RunID: 1, Failed: []string{"x"}}, {Name: "b", RunID: 1, Failed: []string{"y"}}})
		assert.Equal(t, "\n- a\n  - x\n\n- b\n  - y\n", b.String())
	})
}
