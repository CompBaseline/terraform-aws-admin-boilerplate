package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/ghactions"
	"scripts/lib/lineshape"
)

// lineRun は、線の検証の run の fixture。空の欄は、line への push で起動し、attempt 1 で成功し、job line-gate も成功した
// run の値で埋める。listedAttempt は一覧の行の attempt、attempt は読み直した run の attempt。
type lineRun struct {
	id                                   int64
	event, branch, sha, path, listedPath string
	status, conclusion, job              string
	listedAttempt, attempt               int
	noJob                                bool
}

func (r lineRun) filled(s lineSource, line, sha string) lineRun {
	def := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	if r.id == 0 {
		r.id = 11
	}
	def(&r.event, s.event)
	def(&r.branch, line)
	def(&r.sha, sha)
	def(&r.path, s.path())
	def(&r.listedPath, s.path())
	def(&r.status, "completed")
	def(&r.conclusion, "success")
	def(&r.job, "success")
	if r.listedAttempt == 0 {
		r.listedAttempt = 1
	}
	if r.attempt == 0 {
		r.attempt = r.listedAttempt
	}
	return r
}

func lineRunsTarget(line, sha string) string { return runsTarget(bundledSource, line, sha) }

func runsTarget(s lineSource, line, sha string) string {
	q := url.Values{"event": {s.event}, "branch": {line}, "head_sha": {sha}, "per_page": {"100"}}
	return "GET /repos/o/r/actions/workflows/" + s.workflow + "/runs?" + q.Encode()
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// lineRoutes は、line の sha への push の線の検証の run の一覧に runs を並べ、各 run の読み直しと job の一覧を返す
// GitHub の代役の経路。
func lineRoutes(t *testing.T, line, sha string, runs ...lineRun) map[string]fakeResponse {
	t.Helper()
	return sourceRoutes(t, bundledSource, line, sha, runs...)
}

// sourceRoutes は、[lineRoutes] と同じものを、run の種類 s について返す。
func sourceRoutes(t *testing.T, s lineSource, line, sha string, runs ...lineRun) map[string]fakeResponse {
	t.Helper()
	rows := make([]any, 0, len(runs))
	routes := map[string]fakeResponse{}
	for _, r := range runs {
		r = r.filled(s, line, sha)
		rows = append(rows, map[string]any{"id": r.id, "run_attempt": r.listedAttempt, "head_sha": sha, "head_branch": line,
			"event": s.event, "path": r.listedPath, "status": "completed"})
		routes[fmt.Sprintf("GET /repos/o/r/actions/runs/%d", r.id)] = ok(mustJSON(t, map[string]any{
			"id": r.id, "run_attempt": r.attempt, "head_sha": r.sha, "head_branch": r.branch, "event": r.event,
			"path": r.path, "status": r.status, "conclusion": r.conclusion,
		}))
		jobs := []any{map[string]any{"name": "call-hygiene / hygiene", "status": "completed", "conclusion": "success", "run_attempt": r.attempt}}
		if !r.noJob {
			jobs = append(jobs, map[string]any{"name": s.job, "status": "completed", "conclusion": r.job, "run_attempt": r.attempt})
		}
		routes[fmt.Sprintf("GET /repos/o/r/actions/runs/%d/attempts/%d/jobs?per_page=100", r.id, r.attempt)] = ok(mustJSON(t, map[string]any{
			"total_count": len(jobs), "jobs": jobs,
		}))
	}
	routes[runsTarget(s, line, sha)] = ok(mustJSON(t, map[string]any{"total_count": len(rows), "workflow_runs": rows}))
	return routes
}

const (
	testLine = "release/v1"
	testHead = "1111111111111111111111111111111111111111"
)

func Test_verifyLine(t *testing.T) {
	t.Parallel()

	verify := func(t *testing.T, routes map[string]fakeResponse) error {
		t.Helper()
		_, c := newFakeGitHub(t, routes)
		return githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled)
	}

	t.Run("線への push の run の最新の attempt と job line-gate が成功していれば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verify(t, lineRoutes(t, testLine, testHead, lineRun{})))
	})
	t.Run("run が2つあれば、どれか1つが成功と数えられれば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verify(t, lineRoutes(t, testLine, testHead, lineRun{id: 11, conclusion: "cancelled"}, lineRun{id: 12})))
	})

	notCounted := map[string]struct {
		run  lineRun
		want string
	}{
		"起動のイベントが push でない":        {lineRun{event: "pull_request"}, `event "pull_request"`},
		"ブランチが線でない":                {lineRun{branch: "feature/x"}, `branch "feature/x"`},
		"head が問いの commit でない":     {lineRun{sha: strings.Repeat("2", 40)}, "head"},
		"workflow のファイルが違う":        {lineRun{path: workflowsDir + "/ci-gate.yaml"}, `path ".github/workflows/ci-gate.yaml"`},
		"一覧の attempt が最新でない":       {lineRun{listedAttempt: 1, attempt: 2}, "一覧の 1 から 2 へ変わりました"},
		"結論が失敗":                    {lineRun{conclusion: "failure"}, `conclusion "failure"`},
		"取り消された":                   {lineRun{conclusion: "cancelled"}, `conclusion "cancelled"`},
		"完了していない":                  {lineRun{status: "in_progress", conclusion: "null"}, `status "in_progress"`},
		"結論が success でも完了していない":    {lineRun{status: "in_progress"}, `status "in_progress"`},
		"job line-gate が skip された": {lineRun{job: "skipped"}, "job line-gate は not-success"},
		"job line-gate が失敗した":      {lineRun{job: "failure"}, "job line-gate は not-success"},
		"job line-gate が無い":        {lineRun{noJob: true}, "job line-gate は absent"},
	}
	for name, tc := range notCounted {
		t.Run(name+"なら成功と数えず失敗する", func(t *testing.T) {
			t.Parallel()
			err := verify(t, lineRoutes(t, testLine, testHead, tc.run))
			require.ErrorIs(t, err, errLineVerify)
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	t.Run("run が0件なら失敗する", func(t *testing.T) {
		t.Parallel()
		err := verify(t, lineRoutes(t, testLine, testHead))
		require.ErrorIs(t, err, errLineVerify)
		assert.Contains(t, err.Error(), "run が "+testHead+" にありません")
	})
	t.Run("どの run も成功と数えられなければ、各々の理由を挙げて失敗する", func(t *testing.T) {
		t.Parallel()
		err := verify(t, lineRoutes(t, testLine, testHead, lineRun{id: 11, conclusion: "failure"}, lineRun{id: 12, job: "skipped"}))
		require.ErrorIs(t, err, errLineVerify)
		assert.Contains(t, err.Error(), "run 11 の attempt 1 は")
		assert.Contains(t, err.Error(), "run 12 の attempt 1 の job line-gate")
	})

	unreadable := map[string]func(routes map[string]fakeResponse){
		"一覧の件数が total_count に届かない（読み切れない頁）": func(routes map[string]fakeResponse) {
			routes[lineRunsTarget(testLine, testHead)] = ok(strings.Replace(routes[lineRunsTarget(testLine, testHead)].body, `"total_count":1`, `"total_count":2`, 1))
		},
		"一覧の行の workflow のファイルが違う": func(routes map[string]fakeResponse) {
			routes[lineRunsTarget(testLine, testHead)] = ok(strings.Replace(routes[lineRunsTarget(testLine, testHead)].body, lineshape.VerifyWorkflow, "ci-gate.yaml", 1))
		},
		"一覧が失敗を返す": func(routes map[string]fakeResponse) {
			routes[lineRunsTarget(testLine, testHead)] = fakeResponse{status: http.StatusInternalServerError, body: "{}"}
		},
		"読み直した run が別の id": func(routes map[string]fakeResponse) {
			routes["GET /repos/o/r/actions/runs/11"] = ok(strings.Replace(routes["GET /repos/o/r/actions/runs/11"].body, `"id":11`, `"id":12`, 1))
			// 別の id の run が成功していても、問うた run の証拠にしない。
			routes["GET /repos/o/r/actions/runs/12/attempts/1/jobs?per_page=100"] = routes["GET /repos/o/r/actions/runs/11/attempts/1/jobs?per_page=100"]
		},
		"run を読み直せない": func(routes map[string]fakeResponse) {
			delete(routes, "GET /repos/o/r/actions/runs/11")
		},
		"job の一覧を読み切れない": func(routes map[string]fakeResponse) {
			k := "GET /repos/o/r/actions/runs/11/attempts/1/jobs?per_page=100"
			routes[k] = ok(strings.Replace(routes[k].body, `"total_count":2`, `"total_count":3`, 1))
		},
	}
	for name, mutate := range unreadable {
		t.Run(name+"なら、成功とも不成功とも読まずに失敗する", func(t *testing.T) {
			t.Parallel()
			routes := lineRoutes(t, testLine, testHead, lineRun{})
			mutate(routes)
			err := verify(t, routes)
			require.ErrorIs(t, err, ghactions.ErrAPI)
			require.NotErrorIs(t, err, errLineVerify)
		})
	}
}

// dropField は、run の読み直しの応答から欄 field を外した本体を返す。
func dropField(t *testing.T, body, field string) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &m))
	delete(m, field)
	return mustJSON(t, m)
}

func Test_verifyLine_readsAgain(t *testing.T) {
	t.Parallel()

	t.Run("job を読んだ後に run の attempt が変われば（再実行が始まった）成功と数えず失敗する", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, lineRoutes(t, testLine, testHead, lineRun{}))
		f.later["GET /repos/o/r/actions/runs/11"] = ok(mustJSON(t, map[string]any{
			"id": 11, "run_attempt": 2, "head_sha": testHead, "head_branch": testLine, "event": "push",
			"path": bundledSource.path(), "status": "in_progress", "conclusion": nil,
		}))
		err := githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled)
		require.ErrorIs(t, err, errLineVerify)
		assert.Contains(t, err.Error(), "確かめの間に変わりました")
	})
	t.Run("job を読んだ後に attempt だけが変わっても（再実行が成功で終わっていても）成功と数えない", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, lineRoutes(t, testLine, testHead, lineRun{}))
		f.later["GET /repos/o/r/actions/runs/11"] = ok(strings.Replace(f.routes["GET /repos/o/r/actions/runs/11"].body, `"run_attempt":1`, `"run_attempt":2`, 1))
		err := githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled)
		require.ErrorIs(t, err, errLineVerify)
		assert.Contains(t, err.Error(), "attempt 1→2")
	})
	t.Run("job を読んだ後に conclusion だけが変わっても成功と数えない", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, lineRoutes(t, testLine, testHead, lineRun{}))
		f.later["GET /repos/o/r/actions/runs/11"] = ok(strings.Replace(f.routes["GET /repos/o/r/actions/runs/11"].body, `"conclusion":"success"`, `"conclusion":"failure"`, 1))
		err := githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled)
		require.ErrorIs(t, err, errLineVerify)
	})
	t.Run("記録の欠けた run と成功した run が並べば、成功した run で通さずに読めない誤りにする", func(t *testing.T) {
		t.Parallel()
		routes := lineRoutes(t, testLine, testHead, lineRun{id: 11}, lineRun{id: 12})
		routes["GET /repos/o/r/actions/runs/11"] = ok(dropField(t, routes["GET /repos/o/r/actions/runs/11"].body, "event"))
		_, c := newFakeGitHub(t, routes)
		err := githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.NotErrorIs(t, err, errLineVerify)
	})
	t.Run("成功した run が先に並んでも、後の記録の欠けた run を読んで読めない誤りにする", func(t *testing.T) {
		t.Parallel()
		routes := lineRoutes(t, testLine, testHead, lineRun{id: 11}, lineRun{id: 12})
		routes["GET /repos/o/r/actions/runs/12"] = ok(dropField(t, routes["GET /repos/o/r/actions/runs/12"].body, "path"))
		_, c := newFakeGitHub(t, routes)
		err := githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.NotErrorIs(t, err, errLineVerify)
	})
}

func Test_readRunDetail(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, body string) (ghactions.Run, error) {
		t.Helper()
		_, c := newFakeGitHub(t, map[string]fakeResponse{"GET /repos/o/r/actions/runs/11": ok(body)})
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		return readRunDetail(a, 11)
	}
	full := lineRoutes(t, testLine, testHead, lineRun{})["GET /repos/o/r/actions/runs/11"].body

	t.Run("揃った記録を読む", func(t *testing.T) {
		t.Parallel()
		r, err := read(t, full)
		require.NoError(t, err)
		assert.Equal(t, ghactions.Run{ID: 11, RunAttempt: 1, HeadSHA: testHead, HeadBranch: testLine, Event: "push", Path: bundledSource.path(), Status: "completed", Conclusion: "success"}, r)
	})
	t.Run("完了していない run は conclusion が null でも読む", func(t *testing.T) {
		t.Parallel()
		r, err := read(t, strings.Replace(strings.Replace(full, `"conclusion":"success"`, `"conclusion":null`, 1), `"status":"completed"`, `"status":"queued"`, 1))
		require.NoError(t, err)
		assert.Equal(t, "queued", r.Status)
		assert.Empty(t, r.Conclusion)
	})
	for _, field := range []string{"id", "event", "head_branch", "head_sha", "path", "run_attempt", "status", "conclusion"} {
		t.Run(field+" が無ければ読めない誤り", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, dropField(t, full, field))
			require.ErrorIs(t, err, ghactions.ErrAPI)
		})
	}
	for name, body := range map[string]string{
		"event が空":        strings.Replace(full, `"event":"push"`, `"event":""`, 1),
		"status が空":       strings.Replace(full, `"status":"completed"`, `"status":""`, 1),
		"run_attempt が 0": strings.Replace(full, `"run_attempt":1`, `"run_attempt":0`, 1),
		"完了しているのに conclusion が空": strings.Replace(full, `"conclusion":"success"`, `"conclusion":""`, 1),
		"id が問いと違う":              strings.Replace(full, `"id":11`, `"id":12`, 1),
	} {
		t.Run(name+"なら読めない誤り", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, body)
			require.ErrorIs(t, err, ghactions.ErrAPI)
		})
	}
}

func Test_githubLineVerifier(t *testing.T) {
	t.Parallel()

	t.Run("token が無ければ問い合わせずに errNoToken", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, map[string]fakeResponse{})
		c.token = ""
		require.ErrorIs(t, githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled), errNoToken)
		assert.Zero(t, requestCount(f))
	})
	t.Run("repo が無ければ問い合わせずに errNoRepo", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, map[string]fakeResponse{})
		require.ErrorIs(t, githubLineVerifier(c, "")(testLine, testHead, lineshape.Bundled), errNoRepo)
		assert.Zero(t, requestCount(f))
	})
	t.Run("token を付けて repo の線の検証の run を読む", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, lineRoutes(t, testLine, testHead, lineRun{}))
		require.NoError(t, githubLineVerifier(c, repo)(testLine, testHead, lineshape.Bundled))
		require.NotEmpty(t, f.requests)
		assert.Equal(t, "Bearer tkn", f.requests[0].auth)
	})
}

func Test_lineRunFailure(t *testing.T) {
	t.Parallel()

	listed := ghactions.Run{ID: 11, RunAttempt: 1}
	failure := func(t *testing.T, r lineRun) (string, error) {
		t.Helper()
		_, c := newFakeGitHub(t, lineRoutes(t, testLine, testHead, r))
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		return lineRunFailure(a, bundledSource, listed, testLine, testHead)
	}

	t.Run("成功と数えられる run は理由を返さない", func(t *testing.T) {
		t.Parallel()
		reason, err := failure(t, lineRun{})
		require.NoError(t, err)
		assert.Empty(t, reason)
	})
	t.Run("成功と数えられない run は、誤りではなく理由を返す", func(t *testing.T) {
		t.Parallel()
		reason, err := failure(t, lineRun{event: "workflow_dispatch"})
		require.NoError(t, err)
		assert.Contains(t, reason, `event "workflow_dispatch"`)
	})
	t.Run("一覧の run を読み直せなければ読めない誤り", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, lineRoutes(t, testLine, testHead, lineRun{}))
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		_, err = lineRunFailure(a, bundledSource, ghactions.Run{ID: 12, RunAttempt: 1}, testLine, testHead)
		require.ErrorIs(t, err, ghactions.ErrAPI)
	})
}

func Test_lineVerifyContract(t *testing.T) {
	t.Parallel()

	t.Run("出所の検査が照らす event と job を、字面の値で出す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"event line-verify.yaml push", "job line-verify.yaml line-gate"}, lineVerifyContract())
	})
}

// remover:begin

func Test_removalContract(t *testing.T) {
	t.Parallel()

	t.Run("線の検証と取り除きの検証の event と job を、字面の値で出す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{
			"event line-gate.yaml push", "job line-gate.yaml line-gate",
			"event removal-gate.yaml workflow_dispatch", "job removal-gate.yaml removed-tree-gate",
		}, removalContract())
	})
}

// remover:end

func Test_lineSource_contract(t *testing.T) {
	t.Parallel()

	t.Run("event と job を1行ずつ出す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"event a.yaml push", "job a.yaml b"}, lineSource{workflow: "a.yaml", event: "push", job: "b"}.contract())
	})
}

func Test_lineSource_path(t *testing.T) {
	t.Parallel()

	t.Run("リポジトリ直下からの位置を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, ".github/workflows/a.yaml", lineSource{workflow: "a.yaml"}.path())
	})
}

func Test_sourcesOf(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		shape lineshape.Shape
		want  []lineSource
	}{
		"取り除きの結果も受け取る形は、線の検証だけ":  {lineshape.Bundled, []lineSource{bundledSource}},
		"別に持つ形は、線の検証と取り除きの検証の両方": {lineshape.Separate, []lineSource{gateSource, removalSource}},
		"別に持つ形から道具を外した木は、線の検証だけ": {lineshape.Stripped, []lineSource{gateSource}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := sourcesOf(c.shape)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
	t.Run("どの形でもなければ、求めるものを0件にせず失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := sourcesOf(0)
		require.ErrorIs(t, err, lineshape.ErrShape)
	})
}

func Test_verifySource(t *testing.T) {
	t.Parallel()

	verify := func(t *testing.T, runs ...lineRun) error {
		t.Helper()
		_, c := newFakeGitHub(t, sourceRoutes(t, removalSource, testLine, testHead, runs...))
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		return verifySource(a, removalSource, testLine, testHead)
	}

	t.Run("線を選んだ手動の run と判定の job が成功していれば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verify(t, lineRun{}))
	})
	t.Run("落ちた job だけを再実行して揃えた成功も数える", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verify(t, lineRun{listedAttempt: 2}))
	})
	t.Run("落ちた run と成功した run が並べば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verify(t, lineRun{id: 11, conclusion: "failure"}, lineRun{id: 12}))
	})

	for name, c := range map[string]struct {
		run  lineRun
		want string
	}{
		"線への push で起動した":       {lineRun{event: "push"}, `event "push"`},
		"別のブランチを選んだ":           {lineRun{branch: "feature/x"}, `branch "feature/x"`},
		"head が問いの commit でない": {lineRun{sha: strings.Repeat("2", 40)}, "head"},
		"workflow のファイルが違う":    {lineRun{path: workflowsDir + "/scheduled-verify.yaml"}, "scheduled-verify.yaml"},
		"成功の後に再実行された":          {lineRun{listedAttempt: 1, attempt: 2}, "一覧の 1 から 2 へ変わりました"},
		"結論が失敗":                {lineRun{conclusion: "failure"}, `conclusion "failure"`},
		"タグを選んで判定の job が飛んだ":   {lineRun{job: "skipped"}, "job removed-tree-gate は not-success"},
		"判定の job が無い":          {lineRun{noJob: true}, "job removed-tree-gate は absent"},
	} {
		t.Run(name+"なら成功と数えない", func(t *testing.T) {
			t.Parallel()
			err := verify(t, c.run)
			require.ErrorIs(t, err, errRemovalVerify)
			assert.Contains(t, err.Error(), c.want)
			assert.Contains(t, err.Error(), "gh workflow run removal-gate.yaml --ref "+testLine)
		})
	}
	t.Run("run が0件なら、起動するコマンドを挙げて失敗する", func(t *testing.T) {
		t.Parallel()
		err := verify(t)
		require.ErrorIs(t, err, errRemovalVerify)
		assert.Contains(t, err.Error(), "gh workflow run removal-gate.yaml --ref "+testLine)
	})
}

func Test_verifyLine_sources(t *testing.T) {
	t.Parallel()

	verify := func(t *testing.T, shape lineshape.Shape, gate, removal []lineRun, edit func(map[string]fakeResponse)) error {
		t.Helper()
		routes := sourceRoutes(t, gateSource, testLine, testHead, gate...)
		for k, v := range sourceRoutes(t, removalSource, testLine, testHead, removal...) {
			routes[k] = v
		}
		if edit != nil {
			edit(routes)
		}
		_, c := newFakeGitHub(t, routes)
		return githubLineVerifier(c, repo)(testLine, testHead, shape)
	}
	gate, removal := []lineRun{{id: 11}}, []lineRun{{id: 21}}

	t.Run("別に持つ形は、両方が成功していれば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verify(t, lineshape.Separate, gate, removal, nil))
	})
	t.Run("別に持つ形で、取り除きの検証が無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		err := verify(t, lineshape.Separate, gate, nil, nil)
		require.ErrorIs(t, err, errRemovalVerify)
		require.NotErrorIs(t, err, errLineVerify)
	})
	t.Run("別に持つ形で、線の検証が無ければ、取り除きの検証が成功していても落ちる", func(t *testing.T) {
		t.Parallel()
		err := verify(t, lineshape.Separate, nil, removal, nil)
		require.ErrorIs(t, err, errLineVerify)
		require.NotErrorIs(t, err, errRemovalVerify)
		assert.NotContains(t, err.Error(), "gh workflow run", "push で起動する検証に、手動の起動を案内しない")
	})
	t.Run("どの形でもなければ、何も問わずに落ちる", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, nil)
		require.ErrorIs(t, githubLineVerifier(c, repo)(testLine, testHead, 0), lineshape.ErrShape)
		assert.Zero(t, requestCount(f))
	})
	truncated := map[string]string{
		"run の一覧": runsTarget(removalSource, testLine, testHead),
		"job の一覧": "GET /repos/o/r/actions/runs/21/attempts/1/jobs?per_page=100",
	}
	for name, target := range truncated {
		t.Run("取り除きの検証の"+name+"が total_count に届かなければ、成功が見えていても落ちる", func(t *testing.T) {
			t.Parallel()
			err := verify(t, lineshape.Separate, gate, removal, func(r map[string]fakeResponse) {
				require.Contains(t, r, target)
				var body map[string]any
				require.NoError(t, json.Unmarshal([]byte(r[target].body), &body))
				body["total_count"] = 9
				r[target] = ok(mustJSON(t, body))
			})
			require.ErrorIs(t, err, ghactions.ErrAPI)
		})
	}
	t.Run("別に持つ形で、どちらも無ければ、両方を挙げる", func(t *testing.T) {
		t.Parallel()
		err := verify(t, lineshape.Separate, nil, nil, nil)
		require.ErrorIs(t, err, errLineVerify)
		require.ErrorIs(t, err, errRemovalVerify)
	})
	t.Run("取り除きの検証を読めなければ、線の検証の不足とも成功とも読まない", func(t *testing.T) {
		t.Parallel()
		err := verify(t, lineshape.Separate, nil, removal, func(r map[string]fakeResponse) {
			delete(r, runsTarget(removalSource, testLine, testHead))
		})
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.NotErrorIs(t, err, errLineVerify)
	})
	t.Run("道具を外した木は、取り除きの検証を問わない", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verify(t, lineshape.Stripped, gate, nil, func(r map[string]fakeResponse) {
			delete(r, runsTarget(removalSource, testLine, testHead))
		}))
	})
	t.Run("新しい形の木に、前の名前の線の検証の成功は数えない", func(t *testing.T) {
		t.Parallel()
		routes := lineRoutes(t, testLine, testHead, lineRun{})
		routes[runsTarget(gateSource, testLine, testHead)] = sourceRoutes(t, gateSource, testLine, testHead)[runsTarget(gateSource, testLine, testHead)]
		_, c := newFakeGitHub(t, routes)
		require.ErrorIs(t, githubLineVerifier(c, repo)(testLine, testHead, lineshape.Stripped), errLineVerify)
	})
}

func Test_removalContract_separable(t *testing.T) {
	t.Parallel()

	t.Run("取り除きの検証の行は、別に持つ木を見分けられる受付だけが出す", func(t *testing.T) {
		t.Parallel()
		lines := strings.Join(removalContract(), "\n")
		assert.Contains(t, lines, "job line-gate.yaml line-gate")
		assert.Equal(t, lineshape.Separable(), strings.Contains(lines, lineshape.RemovalWorkflow))
	})
}
