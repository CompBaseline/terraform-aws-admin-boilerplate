package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/workflowjobs"
	"scripts/lib/xerrors"
)

const groupPath = ".github/workflows/group.yaml"

// commentJob は、検査 a のほかの job を待って、結果を Pull Request へ書くだけの job。
const commentJob = "  comment:\n" +
	"    needs: [prepare, part, call-b]\n" +
	"    if: always() && github.event_name == 'pull_request'\n" +
	"    runs-on: x\n" +
	"    continue-on-error: true\n" +
	"    permissions:\n" +
	"      contents: read\n" +
	"      pull-requests: write\n" +
	"    steps:\n" +
	"      - uses: actions/download-artifact@v8\n" +
	"        with:\n" +
	"          artifact-ids: ${{ needs.part.outputs.body }}\n" +
	"          path: ${{ runner.temp }}/comment\n" +
	"          merge-multiple: true\n" +
	"      - uses: ./.github/actions/upsert-pr-comment\n"

// groupTree は、groupPath が検査 a と b を呼ぶ木。a は、matrix の2つと、入れ子の呼び出し、結果を書くだけの job を持つ。
var groupTree = map[string]string{
	groupPath: "jobs:\n  select:\n    runs-on: x\n  call-a:\n    uses: ./.github/workflows/a.yaml\n  call-b:\n    uses: ./.github/workflows/b.yaml\n",
	".github/workflows/a.yaml": "jobs:\n  prepare:\n    runs-on: x\n  part:\n    strategy:\n      matrix:\n        lang: [en, ja]\n" +
		"  call-b:\n    uses: ./.github/workflows/b.yaml\n" + commentJob,
	".github/workflows/b.yaml": "jobs:\n  b:\n    runs-on: x\n",
}

func readGroup(p string) ([]byte, error) {
	body, ok := groupTree[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(body), nil
}

func okJob(name string) runJob { return runJob{Name: name, Conclusion: "success"} }

// jobsOfA は、検査 a が全部成功し、検査 b が選ばれなかった run の job。
func jobsOfA() []runJob {
	return []runJob{
		okJob("select"), okJob("call-a / prepare"), okJob("call-a / part (en)"), okJob("call-a / part (ja)"), okJob("call-a / call-b / b"),
		{Name: "call-a / comment", Conclusion: "skipped"}, {Name: "call-b", Conclusion: "skipped"},
	}
}

func groupExp(name string, required, should bool) expectation {
	return expectation{name: name, path: groupPath, required: required, should: should, call: "call-" + name, called: ".github/workflows/" + name + ".yaml"}
}

func Test_groupedRuns(t *testing.T) {
	t.Parallel()
	exps := []expectation{groupExp("a", true, true), groupExp("b", true, true), exp("c", wfA, true, true), groupExp("d", true, false), groupExp("e", false, true), groupExp("f", true, true)}
	rows := []row{{RunID: 1, Attempt: 2}, {RunID: 1, Attempt: 2}, {RunID: 3, Attempt: 1}, {RunID: 4, Attempt: 1}, {RunID: 5, Attempt: 1}, {RunID: 6, Attempt: 1}}
	assert.Equal(t, []runKey{{1, 2}, {6, 1}}, groupedRuns(exps, rows))
}

func Test_expectation_counts(t *testing.T) {
	t.Parallel()
	assert.True(t, exp("a", wfA, true, true).counts())
	assert.False(t, exp("a", wfA, false, true).counts())
	assert.False(t, exp("a", wfA, true, false).counts())
}

func Test_readJobs(t *testing.T) {
	t.Parallel()
	list := func(_ context.Context, id int64, attempt int) ([]runJob, error) {
		if id == 9 {
			return nil, errRunsChanged
		}
		return []runJob{{ID: id, RunAttempt: attempt}}, nil
	}
	got, err := readJobs(context.Background(), list, []runKey{{1, 2}, {3, 1}})
	require.NoError(t, err)
	assert.Equal(t, map[runKey][]runJob{{1, 2}: {{ID: 1, RunAttempt: 2}}, {3, 1}: {{ID: 3, RunAttempt: 1}}}, got)

	_, err = readJobs(context.Background(), list, []runKey{{1, 2}, {9, 1}})
	require.ErrorIs(t, err, errRunsChanged)
}

func Test_callGaps(t *testing.T) {
	t.Parallel()
	want, err := workflowjobs.CallRows(readGroup, groupPath, "call-a")
	require.NoError(t, err)
	assert.Empty(t, callGaps(want, jobsOfA()))

	with := func(i int, conclusion string) []runJob {
		jobs := jobsOfA()
		jobs[i].Conclusion = conclusion
		return jobs
	}
	for name, c := range map[string]struct {
		jobs []runJob
		want []string
	}{
		"呼び出しが skip した":      {[]runJob{okJob("select"), {Name: "call-a", Conclusion: "skipped"}}, []string{"call\\-b \\/ b: run に無い", "part \\(en\\): run に無い", "part \\(ja\\): run に無い", "prepare: run に無い", "call\\-a: workflow から決まる job に無い（skipped）"}},
		"job が0件":            {nil, []string{"call\\-b \\/ b: run に無い", "part \\(en\\): run に無い", "part \\(ja\\): run に無い", "prepare: run に無い"}},
		"matrix の1つが欠ける":     {slices.Delete(jobsOfA(), 3, 4), []string{"part \\(ja\\): run に無い"}},
		"入れ子の job が skip した": {with(4, "skipped"), []string{"call\\-b \\/ b: 成功していない（skipped）"}},
		"job の結論が無い":         {with(1, ""), []string{"prepare: 成功していない（）"}},
		"job が failure":      {with(1, "failure"), []string{"prepare: 成功していない（failure）"}},
		"job が cancelled":    {with(1, "cancelled"), []string{"prepare: 成功していない（cancelled）"}},
		"job が neutral":      {with(1, "neutral"), []string{"prepare: 成功していない（neutral）"}},
		"同じ名前が2つ在る":          {append(jobsOfA(), okJob("call-a / prepare")), []string{"prepare: run に 2 件ある"}},
		"workflow に無い job":   {append(jobsOfA(), okJob("call-a / old")), []string{"call\\-a \\/ old: workflow から決まる job に無い（success）"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := callGaps(want, c.jobs)
			require.Len(t, got, len(c.want))
			for i := range got {
				assert.Contains(t, got[i], c.want[i])
			}
		})
	}
	t.Run("結果を書く job と、ほかの呼び出しの job は照らさない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, callGaps(want, append(with(5, "failure"), runJob{Name: "call-a2 / prepare", Conclusion: "failure"})))
	})
}

func Test_checkGaps(t *testing.T) {
	t.Parallel()
	got, err := checkGaps(readGroup, groupExp("a", true, true), jobsOfA())
	require.NoError(t, err)
	assert.Empty(t, got)

	other := groupExp("a", true, true)
	other.called = ".github/workflows/other.yaml"
	got, err = checkGaps(readGroup, other, jobsOfA())
	require.NoError(t, err)
	require.Len(t, got, 1, "宣言と違う workflow の成功は、job がそろっていても数えない")
	assert.Contains(t, got[0], "を呼んでいる")

	_, err = checkGaps(readGroup, groupExp("gone", true, true), jobsOfA())
	require.ErrorIs(t, err, workflowjobs.ErrJobs)
}

func Test_judgeGrouped(t *testing.T) {
	t.Parallel()
	key := runKey{1, 1}
	judge := func(jobs []runJob, exps ...expectation) ([]row, error) {
		rows := make([]row, len(exps))
		for i, e := range exps {
			rows[i] = row{Name: e.name, State: stateOK, RunID: key.id, Attempt: key.attempt}
		}
		return rows, judgeGrouped(readGroup, exps, rows, map[runKey][]runJob{key: jobs})
	}

	t.Run("選ばれた検査の job がすべて成功していれば、行を変えずに通す", func(t *testing.T) {
		t.Parallel()
		rows, err := judge(jobsOfA(), groupExp("a", true, true), groupExp("b", true, false), exp("c", wfA, true, true))
		require.NoError(t, err)
		for _, r := range rows {
			assert.Equal(t, stateOK, r.State, r.Name)
			assert.Empty(t, r.Failed)
		}
	})

	t.Run("走るべき検査の呼び出しが飛ばされていれば、その検査だけを失敗にして名指す", func(t *testing.T) {
		t.Parallel()
		rows, err := judge(jobsOfA(), groupExp("a", true, true), groupExp("b", true, true))
		require.ErrorIs(t, err, errNotGrouped)
		require.ErrorContains(t, err, "b: ")
		assert.Equal(t, []runState{stateOK, stateFailed}, []runState{rows[0].State, rows[1].State})
		assert.Len(t, rows[1].Failed, 2)
	})

	t.Run("合否に数えない検査は照らさない", func(t *testing.T) {
		t.Parallel()
		_, err := judge(jobsOfA(), groupExp("b", false, true))
		require.NoError(t, err)
	})

	t.Run("木の workflow に呼び出しが無ければ、job の名前を決められないとして落とす", func(t *testing.T) {
		t.Parallel()
		_, err := judge(jobsOfA(), groupExp("gone", true, true))
		require.ErrorIs(t, err, workflowjobs.ErrJobs)
	})
}

func Test_pollGrouped(t *testing.T) {
	t.Parallel()
	w := window{start: t0, deadline: t0.Add(pollTimeout)}
	attempt := func(n int, status, conclusion string) wfRun {
		r := done(1, groupPath, conclusion)
		r.RunAttempt, r.Status = n, status
		return r
	}
	ok := attempt(1, "completed", "success")
	poll := func(t *testing.T, jobs jobsLister, exps []expectation, seq ...func() ([]wfRun, rateInfo, error)) ([]row, error) {
		t.Helper()
		list, _ := listSeq(t, prQuery, seq...)
		return pollGrouped(context.Background(), runsAPI{list: list, jobs: jobs}, awaited{readGroup, exps}, newFakeClock().clock(), prQuery, w, io.Discard)
	}
	a := []expectation{groupExp("a", true, true)}
	never := func(context.Context, int64, int) ([]runJob, error) {
		return nil, xerrors.New("job は読まないはず")
	}

	t.Run("まとめて起動する検査が無ければ job を読まない", func(t *testing.T) {
		t.Parallel()
		_, err := poll(t, never, []expectation{exp("a", groupPath, true, true)}, runs(ok))
		require.NoError(t, err)
	})
	t.Run("run が失敗なら job を照らさずに失敗", func(t *testing.T) {
		t.Parallel()
		_, err := poll(t, never, a, runs(attempt(1, "completed", "failure")))
		require.ErrorIs(t, err, errFailed)
	})
	t.Run("job がそろっていれば合格", func(t *testing.T) {
		t.Parallel()
		rows, err := poll(t, func(context.Context, int64, int) ([]runJob, error) { return jobsOfA(), nil }, a, runs(ok), runs(ok))
		require.NoError(t, err)
		assert.Equal(t, stateOK, rows[0].State)
	})
	t.Run("呼び出しが飛ばされた run は、成功していても errNotGrouped", func(t *testing.T) {
		t.Parallel()
		rows, err := poll(t, func(context.Context, int64, int) ([]runJob, error) {
			return []runJob{{Name: "call-a", Conclusion: "skipped"}}, nil
		}, a, runs(ok), runs(ok))
		require.ErrorIs(t, err, errNotGrouped)
		assert.Equal(t, stateFailed, rows[0].State)
	})
	t.Run("job を読む間に走り直されたら、新しい試行の job を読み直す", func(t *testing.T) {
		t.Parallel()
		var read []int
		jobs := func(_ context.Context, _ int64, n int) ([]runJob, error) {
			read = append(read, n)
			if n == 1 {
				return jobsOfA(), nil
			}
			return []runJob{{Name: "call-a", Conclusion: "skipped"}}, nil
		}
		again := attempt(2, "completed", "success")
		_, err := poll(t, jobs, a, runs(ok), runs(attempt(2, "in_progress", "")), runs(again), runs(again), runs(again))
		require.ErrorIs(t, err, errNotGrouped)
		assert.Equal(t, []int{1, 2}, read)
	})
	t.Run("workflow を読む間に走り直されたら、照合の結果を捨てて新しい試行の job を読む", func(t *testing.T) {
		t.Parallel()
		cur, read := ok, []int{}
		list := func(context.Context, runsQuery) ([]wfRun, rateInfo, error) {
			return []wfRun{cur}, rateInfo{remaining: 900}, nil
		}
		jobs := func(_ context.Context, _ int64, n int) ([]runJob, error) {
			read = append(read, n)
			if n == 1 {
				return []runJob{{Name: "call-a", Conclusion: "skipped"}}, nil
			}
			return jobsOfA(), nil
		}
		tree := func(p string) ([]byte, error) {
			cur = attempt(2, "completed", "success")
			return readGroup(p)
		}
		rows, err := pollGrouped(context.Background(), runsAPI{list: list, jobs: jobs}, awaited{tree, a}, newFakeClock().clock(), prQuery, w, io.Discard)
		require.NoError(t, err)
		assert.Equal(t, []int{1, 2}, read)
		assert.Equal(t, 2, rows[0].Attempt)
		assert.Empty(t, rows[0].Failed)
	})
	t.Run("まとめない検査の行は、最後に判定した試行を返す", func(t *testing.T) {
		t.Parallel()
		single := func(n int) wfRun {
			r := done(2, "always.yaml", "success")
			r.Path, r.RunAttempt = ".github/workflows/always.yaml", n
			return r
		}
		both := []expectation{groupExp("a", true, true), exp("always", ".github/workflows/always.yaml", true, true)}
		rows, err := poll(t, func(context.Context, int64, int) ([]runJob, error) { return jobsOfA(), nil }, both, runs(ok, single(1)), runs(ok, single(2)))
		require.NoError(t, err)
		assert.Equal(t, 2, rows[1].Attempt)
	})
	t.Run("job を読んだ後に走り直されて失敗したら、失敗", func(t *testing.T) {
		t.Parallel()
		_, err := poll(t, func(context.Context, int64, int) ([]runJob, error) { return jobsOfA(), nil }, a, runs(ok), runs(attempt(2, "completed", "failure")))
		require.ErrorIs(t, err, errFailed)
	})
	t.Run("job の一覧が読む間に変わったら読み直し、読めなければ落とす", func(t *testing.T) {
		t.Parallel()
		n := 0
		jobs := func(context.Context, int64, int) ([]runJob, error) {
			n++
			if n == 1 {
				return nil, errRunsChanged
			}
			return nil, errRunsAPI
		}
		_, err := poll(t, jobs, a, runs(ok), runs(ok))
		require.ErrorIs(t, err, errRunsAPI)
		assert.Equal(t, 2, n)
	})
	t.Run("job の一覧が変わり続ければ、期限で落とす", func(t *testing.T) {
		t.Parallel()
		list := func(context.Context, runsQuery) ([]wfRun, rateInfo, error) {
			return []wfRun{ok}, rateInfo{remaining: -1}, nil
		}
		jobs := func(context.Context, int64, int) ([]runJob, error) { return nil, errRunsChanged }
		_, err := pollGrouped(context.Background(), runsAPI{list: list, jobs: jobs}, awaited{readGroup, a}, newFakeClock().clock(), prQuery, w, &bytes.Buffer{})
		require.ErrorIs(t, err, errTimeout)
	})
}

func Test_gitReader_files(t *testing.T) {
	t.Parallel()
	g := gitReader{show: func(rev, p string) ([]byte, error) { return []byte(rev + ":" + p), nil }}
	got, err := g.files("m")("w.yaml")
	require.NoError(t, err)
	assert.Equal(t, "m:w.yaml", string(got))
}
