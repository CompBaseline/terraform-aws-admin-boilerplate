package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"scripts/lib/xerrors"
)

// runJob は、run の job 1つのうち、判定と要約に使う値。
type runJob struct {
	ID         int64     `json:"id"`
	RunAttempt int       `json:"run_attempt"`
	Name       string    `json:"name"`
	Conclusion string    `json:"conclusion"`
	Steps      []jobStep `json:"steps"`
}

type jobStep struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
}

// jobsLister は、ID の run の試行 attempt の job をすべて返す。
type jobsLister func(ctx context.Context, id int64, attempt int) ([]runJob, error)

// ghJobs は、run の job の一覧の API を全頁読む。読む間に総数が変わったか、同じ job が2度現れたか、読んだ数が総数と合わないか、
// 別の試行の job が混ざれば errRunsChanged にする。失敗した job だけを再実行した試行の一覧にも、成功済みの job は載る。
func ghJobs(ctx context.Context, client *http.Client, root, token string, id int64, attempt int) ([]runJob, error) {
	var all []runJob
	seen := map[int64]bool{}
	for page, total := 1, -1; ; page++ {
		jobs, n, err := ghJobsPage(ctx, client, root, token, runKey{id, attempt}, page)
		if err != nil {
			return nil, err
		}
		if total >= 0 && n != total {
			return nil, xerrors.Wrapf(errRunsChanged, "run %d の job の総数 %d → %d", id, total, n)
		}
		total = n
		if err := markJobs(seen, jobs, runKey{id, attempt}); err != nil {
			return nil, err
		}
		all = append(all, jobs...)
		if len(jobs) < runsPerPage || len(all) >= total {
			if len(all) != total {
				return nil, xerrors.Wrapf(errRunsChanged, "run %d の job の総数 %d に対して %d 件", id, total, len(all))
			}
			return all, nil
		}
	}
}

// markJobs は、run の試行 k の job を読んだ印を seen に付ける。印の付いた job か、別の試行の job が在れば errRunsChanged にする。
func markJobs(seen map[int64]bool, jobs []runJob, k runKey) error {
	for _, j := range jobs {
		if seen[j.ID] || j.RunAttempt != k.attempt {
			return xerrors.Wrapf(errRunsChanged, "run %d の試行 %d の job %d が2度現れたか、別の試行 %d のものです", k.id, k.attempt, j.ID, j.RunAttempt)
		}
		seen[j.ID] = true
	}
	return nil
}

// ghJobsPage は、run の試行 k の job の一覧の頁 page と、job の総数を読む。ID・名前・試行の番号のどれかを欠く job が在れば errRunsAPI にする。
func ghJobsPage(ctx context.Context, client *http.Client, root, token string, k runKey, page int) ([]runJob, int, error) {
	body, _, err := ghGet(ctx, client, fmt.Sprintf("%s/%d/attempts/%d/jobs?per_page=%d&page=%d", root, k.id, k.attempt, runsPerPage, page), token)
	if err != nil {
		return nil, 0, err
	}
	var parsed struct {
		TotalCount *int      `json:"total_count"`
		Jobs       *[]runJob `json:"jobs"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, 0, xerrors.Wrapf(errRunsAPI, "job の一覧: %v", err)
	}
	if parsed.TotalCount == nil || parsed.Jobs == nil {
		return nil, 0, xerrors.Wrap(errRunsAPI, "job の一覧に total_count か jobs がありません")
	}
	for _, j := range *parsed.Jobs {
		if j.ID <= 0 || j.Name == "" || j.RunAttempt < 1 {
			return nil, 0, xerrors.Wrapf(errRunsAPI, "run %d の job %d（%s）に id・name・run_attempt のどれかがありません", k.id, j.ID, j.Name)
		}
	}
	return *parsed.Jobs, *parsed.TotalCount, nil
}

// addFailedJobs は、合否に数える検査のうち失敗し、理由の行をまだ持たないものへ、失敗した job と step の一覧を足す。要約のためだけの
// 読み取りなので、読めなくても判定を変えない。読めない間に job の時間を使い切らないよう、1度読めなければ残りを読まない。
func addFailedJobs(ctx context.Context, list jobsLister, rows []row, out io.Writer) {
	seen := map[int64][]string{}
	for i := range rows {
		r := &rows[i]
		if !r.Required || r.State != stateFailed || r.RunID == 0 || len(r.Failed) > 0 {
			continue
		}
		lines, ok := seen[r.RunID]
		if !ok {
			jobs, err := list(ctx, r.RunID, r.Attempt)
			if err != nil {
				fmt.Fprintf(out, "⚠️ 失敗した job の一覧を読めませんでした: %v\n", err)
				r.Failed = []string{"失敗した job の一覧を読めませんでした。run を見てください"}
				return
			}
			lines = failedJobs(jobs)
			seen[r.RunID] = lines
		}
		r.Failed = lines
	}
}

// failedJobs は、jobs のうち失敗した job を1行ずつにし、その中で失敗した step を同じ行に添える。
func failedJobs(jobs []runJob) []string {
	var out []string
	for _, j := range jobs {
		if !unsuccessful(j.Conclusion) {
			continue
		}
		var steps []string
		for _, s := range j.Steps {
			if unsuccessful(s.Conclusion) {
				steps = append(steps, plainText(s.Name)+"（"+plainText(s.Conclusion)+"）")
			}
		}
		line := plainText(j.Name) + "（" + plainText(j.Conclusion) + "）"
		if len(steps) > 0 {
			line += ": " + strings.Join(steps, "、")
		}
		out = append(out, line)
	}
	return out
}

// unsuccessful は、完了した job か step の結論が、成功とも飛ばしたとも言えないかを返す。空は完了していない。
func unsuccessful(conclusion string) bool {
	return !slices.Contains([]string{"", "success", "skipped", "neutral"}, conclusion)
}

// plainText は、Pull Request の側が決められる字面 s を、要約の Markdown の1行の中で、記法として働かない形にする。
func plainText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			b.WriteRune(' ')
		case r < unicode.MaxASCII && unicode.IsOneOf([]*unicode.RangeTable{unicode.Punct, unicode.Symbol}, r):
			b.WriteRune('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// writeFailedJobs は、行の持つ失敗した job と step の一覧を、検査ごとの項目として書く。同じ run の、同じ一覧を持つ検査は1つにまとめる。
func writeFailedJobs(b *strings.Builder, rows []row) {
	type block struct {
		run   int64
		lines string
	}
	names := map[block][]string{}
	key := func(r row) block { return block{r.RunID, strings.Join(r.Failed, "\n")} }
	var order []row
	for _, r := range rows {
		if len(r.Failed) == 0 {
			continue
		}
		k := key(r)
		if names[k] == nil {
			order = append(order, r)
		}
		names[k] = append(names[k], r.Name)
	}
	for _, r := range order {
		fmt.Fprintf(b, "\n- %s\n", strings.Join(names[key(r)], ", "))
		for _, line := range r.Failed {
			fmt.Fprintf(b, "  - %s\n", line)
		}
	}
}
