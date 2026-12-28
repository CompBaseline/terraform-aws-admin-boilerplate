package main

import (
	"context"
	"fmt"
	"io"
	"slices"

	"scripts/lib/checksdecl"
	"scripts/lib/workflowjobs"
	"scripts/lib/xerrors"
)

// errNotGrouped は、検査をまとめて起動した run が成功していても、走るべき検査の job が1つずつ成功してはいないことを表す。
var errNotGrouped = xerrors.New("検査をまとめて起動した run が、走るべき検査の job をすべては成功させていません。base を取り込むか、その run の job をすべて走り直してください")

type runKey struct {
	id      int64
	attempt int
}

// groupedRuns は、走るべき合否に数える検査のうち、まとめて起動するもの（[expectation] の call）の run を、exps の順に重ねずに返す。
// rows は exps と同じ順の表の行。
func groupedRuns(exps []expectation, rows []row) []runKey {
	var out []runKey
	for i, e := range exps {
		if k := (runKey{rows[i].RunID, rows[i].Attempt}); e.counts() && e.call != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func (e expectation) counts() bool { return e.should && e.required }

func readJobs(ctx context.Context, list jobsLister, runs []runKey) (map[runKey][]runJob, error) {
	out := map[runKey][]runJob{}
	for _, k := range runs {
		jobs, err := list(ctx, k.id, k.attempt)
		if err != nil {
			return nil, err
		}
		out[k] = jobs
	}
	return out, nil
}

// judgeGrouped は、まとめて起動する検査の1つずつについて、木 read の workflow から決まる job が jobs にちょうど1つずつ在り、すべて
// 成功していることを確かめる。まとめる workflow は選ばれなかった検査を起動せずに成功するので、run の結論だけでは、走るべき検査が
// 走ったことが分からない。満たさない検査は、その行を失敗にして理由を足す。
func judgeGrouped(read workflowjobs.Read, exps []expectation, rows []row, jobs map[runKey][]runJob) error {
	var bad []string
	for i, e := range exps {
		if !e.counts() || e.call == "" {
			continue
		}
		r := &rows[i]
		gaps, err := checkGaps(read, e, jobs[runKey{r.RunID, r.Attempt}])
		if err != nil {
			return xerrors.Wrap(err, e.name)
		}
		if len(gaps) > 0 {
			r.State, r.Failed = stateFailed, gaps
			bad = append(bad, e.name)
		}
	}
	if len(bad) > 0 {
		return xerrors.Wrapf(errNotGrouped, "%s", checksdecl.JoinNames(bad))
	}
	return nil
}

// checkGaps は、検査 e の呼び出しが、宣言の workflow を呼ばないか、run の job の一覧 jobs と合わない点を1行ずつ返す。
func checkGaps(read workflowjobs.Read, e expectation, jobs []runJob) ([]string, error) {
	called, err := workflowjobs.Called(read, e.path, e.call)
	if err != nil {
		return nil, err
	}
	if called != e.called {
		return []string{fmt.Sprintf("%s: 宣言の %s でなく %s を呼んでいる", plainText(e.call), plainText(e.called), plainText(called))}, nil
	}
	want, err := workflowjobs.CallRows(read, e.path, e.call)
	if err != nil {
		return nil, err
	}
	return callGaps(want, jobs), nil
}

// callGaps は、run の job の一覧 jobs が、呼び出し1つの行 want と違う点を1行ずつ返す。結果を Pull Request へ書くだけの job は
// 照らさない。
func callGaps(want workflowjobs.Rows, jobs []runJob) []string {
	got := map[string][]string{}
	var extra []string
	for _, j := range jobs {
		if !want.Owns(j.Name) || slices.Contains(want.Comments, j.Name) {
			continue
		}
		if !slices.Contains(want.Checks, j.Name) {
			extra = append(extra, fmt.Sprintf("%s: workflow から決まる job に無い（%s）", plainText(j.Name), plainText(j.Conclusion)))
			continue
		}
		got[j.Name] = append(got[j.Name], j.Conclusion)
	}
	var out []string
	for _, name := range want.Checks {
		switch c := got[name]; {
		case len(c) == 0:
			out = append(out, plainText(name)+": run に無い")
		case len(c) > 1:
			out = append(out, fmt.Sprintf("%s: run に %d 件ある", plainText(name), len(c)))
		case c[0] != "success":
			out = append(out, fmt.Sprintf("%s: 成功していない（%s）", plainText(name), plainText(c[0])))
		}
	}
	return append(out, extra...)
}

// awaited は、gate が結果を待つ検査 exps と、その workflow を読む木 read。
type awaited struct {
	read workflowjobs.Read
	exps []expectation
}

// pollGrouped は、[pollRuns] に合格した、まとめて起動した run の job を [judgeGrouped] で確かめる。合否を返す直前に run を判定し直し、
// 不合格ならそれを返す。合格でも、run か試行が変わっていれば、照合の結果を捨てて始めからやり直す。
func pollGrouped(ctx context.Context, api runsAPI, want awaited, c clock, q runsQuery, w window, out io.Writer) ([]row, error) {
	for {
		rows, err := pollRuns(ctx, api.list, c, want.exps, q, w, out)
		if err != nil {
			return rows, err
		}
		runs := groupedRuns(want.exps, rows)
		if len(runs) == 0 {
			return rows, nil
		}
		got, err := readWithRetry(ctx, c, w.deadline, out, "まとめて起動した run の job", func(ctx context.Context) (map[runKey][]runJob, error) { return readJobs(ctx, api.jobs, runs) })
		if xerrors.Is(err, errRunsChanged) {
			continue
		}
		if err != nil {
			return rows, err
		}
		verdict := judgeGrouped(want.read, want.exps, rows, got)
		again, err := pollRuns(ctx, api.list, c, want.exps, q, w, out)
		if err != nil {
			return again, err
		}
		if slices.Equal(runs, groupedRuns(want.exps, again)) {
			for i, e := range want.exps {
				if e.counts() && e.call != "" {
					again[i] = rows[i]
				}
			}
			return again, verdict
		}
	}
}
