package main

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/checksdecl"
	"scripts/lib/checktriggers"
	"scripts/lib/removaltouch" // remover:line
	"scripts/lib/xerrors"
)

// verdictWorld は、確認のコマンドが読むもの一式。どの欄も、読むたびに今の値を返す。
type verdictWorld struct {
	git        fakeGit
	info       pullInfo
	pull       pullState
	tip        string
	parents    []string
	tools      []string
	runs       []wfRun
	jobs       map[runKey][]runJob
	onShow     func(w *verdictWorld, p string) // 木のファイル p を読む間に、世界を変える
	fetched    []string
	infos      int
	onSecond   func(w *verdictWorld) // 合格の直前の読み直しの前に、世界を変える
	errs       map[string]error
	lists      int
	onLastList func(w *verdictWorld) // 2回目の run の一覧を読む間に、世界を変える
	// sample:begin

	allowed bool
	// sample:end
}

func newVerdictWorld() *verdictWorld {
	g := repoOf(repoDecl, map[string]string{"a/b.go": "package b\n"})
	g.trees["m"] = maps.Clone(g.trees["head"])
	delete(g.trees["head"], checksdecl.File) // head だけの木の宣言は読まない
	ok := true
	return &verdictWorld{
		git:     g,
		info:    pullInfo{number: 7, state: "open", mergeable: &ok, updatedAt: t0.Add(-time.Hour), readAt: t0, merge: "m", headSHA: "head", headRef: "feature/x", headRepo: 100, base: prTarget},
		pull:    pullState{headSHA: "head", base: prTarget},
		tip:     "base",
		parents: []string{"base", "head"},
		runs:    []wfRun{verdictRun(1, "always", "success"), verdictRun(2, "go", "success")},
		errs:    map[string]error{},
	}
}

// verdictRun は、判定の1時間前に作られ、完了した run を返す。
func verdictRun(id int64, name, conclusion string) wfRun {
	return createdAt(headRun(id, name, conclusion), -time.Hour)
}

func (w *verdictWorld) reader() gitReader {
	g := w.git.reader()
	show := g.show
	g.show = func(rev, p string) ([]byte, error) {
		if w.onShow != nil {
			w.onShow(w, p)
		}
		return show(rev, p)
	}
	g.patch = func(string) ([]byte, error) {
		var b strings.Builder
		for _, f := range w.git.files {
			b.WriteString("diff --git a/" + f + " b/" + f + "\nnew file mode 100644\n--- /dev/null\n+++ b/" + f + "\n@@ -0,0 +1 @@\n+x\n")
		}
		return []byte(b.String()), nil
	}
	g.parents = func(rev string) ([]string, error) {
		if rev != w.info.merge {
			return nil, xerrors.Wrapf(errGit, "偽の git: %s の親は読みません", rev)
		}
		return w.parents, w.errs["parents"]
	}
	g.fetch = func(revs ...string) error { w.fetched = append(w.fetched, revs...); return w.errs["fetch"] }
	g.toolDiff = func(rev string) ([]string, error) {
		if rev != w.tip {
			return nil, xerrors.Wrapf(errGit, "偽の git: %s の道具とは比べません", rev)
		}
		return w.tools, w.errs["tools"]
	}
	return g
}

func (w *verdictWorld) api() runsAPI {
	return runsAPI{
		list: func(context.Context, runsQuery) ([]wfRun, rateInfo, error) {
			w.lists++
			if w.lists == 2 && w.onLastList != nil {
				w.onLastList(w)
			}
			return w.runs, rateInfo{remaining: 900}, w.errs["list"]
		},
		jobs: func(_ context.Context, id int64, attempt int) ([]runJob, error) {
			return w.jobs[runKey{id, attempt}], w.errs["jobs"]
		},
		pull: func(_ context.Context, number int) (pullState, error) {
			if number != 7 {
				return pullState{}, xerrors.Wrapf(errRunsAPI, "偽の API: Pull Request %d は読みません", number)
			}
			return w.pull, w.errs["pull"]
		},
		info: func(_ context.Context, number int) (pullInfo, error) {
			if number != 7 {
				return pullInfo{}, xerrors.Wrapf(errRunsAPI, "偽の API: Pull Request %d は読みません", number)
			}
			w.infos++
			if w.infos == 2 && w.onSecond != nil {
				w.onSecond(w)
			}
			return w.info, w.errs["info"]
		},
		tip: func(_ context.Context, branch string) (string, error) {
			if branch != w.info.base {
				return "", xerrors.Wrapf(errRunsAPI, "偽の API: ブランチ %s は読みません", branch)
			}
			return w.tip, w.errs["tips"]
		},
		// sample:begin
		autoMerge: func(context.Context) (bool, error) { return w.allowed, w.errs["auto"] },
		// sample:end
	}
}

// run は、make ci-verdict と同じ引数で走らせる。
func (w *verdictWorld) run() (string, error) {
	var out bytes.Buffer
	err := runWith([]string{"verdict", "--pr", "7"}, w.reader(), envOf(map[string]string{"GITHUB_REPOSITORY": "o/r"}), &out, w.api(), newFakeClock().clock())
	return out.String(), err
}

const mergeCommand = "gh pr merge 7 --repo o/r --merge --match-head-commit head"

func Test_runVerdict(t *testing.T) {
	t.Parallel()

	t.Run("走るべき検査がすべて成功していれば、head を固定した merge のコマンドを出す", func(t *testing.T) {
		t.Parallel()
		w := newVerdictWorld()
		out, err := w.run()
		require.NoError(t, err, out)
		assert.Contains(t, out, mergeCommand)
		assert.Contains(t, out, "head head、宛先 "+prTarget+"（base）")
		assert.Equal(t, []string{"base", "m"}, w.fetched)
		assert.Equal(t, 3, w.infos, "合格の直前に、run の一覧の前後で読み直す")
	})

	t.Run("必須でない検査の失敗・作成の直後・読めない題は、表に出すだけで合否に数えない", func(t *testing.T) {
		t.Parallel()
		w := newVerdictWorld()
		decl := strings.Replace(repoDecl, `"checks": [`, `"checks": [
	{"name": "extra", "workflow": "extra.yaml", "paths": [], "scope": "change", "required": false},
	{"name": "other", "workflow": "other.yaml", "paths": [], "scope": "change", "required": false},`, 1)
		w.git.trees["base"][checksdecl.File], w.git.trees["m"][checksdecl.File] = decl, decl
		extra, other := verdictRun(3, "extra", "failure"), verdictRun(4, "other", "failure")
		extra.CreatedAt, other.DisplayTitle = t0, "読めない題"
		w.runs = append(w.runs, extra, other)
		w.onSecond = func(w *verdictWorld) { w.runs[2].RunAttempt = 2 }
		out, err := w.run()
		require.NoError(t, err, out)
		assert.Contains(t, out, mergeCommand)
		assert.Regexp(t, `(?m)^\| extra \| いいえ .*failure.* - \|$`, out)
		assert.Regexp(t, `(?m)^\| go \| はい .*success.* ✅ \|$`, out)
	})
}

func Test_runVerdict_rejects(t *testing.T) {
	t.Parallel()
	no := false
	running := createdAt(running(2, ".github/workflows/go.yaml"), -time.Hour)
	running.HeadSHA = "head"
	unread := verdictRun(9, "go", "failure")
	unread.DisplayTitle = "読めない題"
	other := verdictRun(2, "go", "success")
	other.DisplayTitle = titleOf(8, prTarget)

	for name, c := range map[string]struct {
		edit func(w *verdictWorld)
		want error
	}{
		"走るべき検査が失敗":                    {func(w *verdictWorld) { w.runs[1] = verdictRun(2, "go", "failure") }, errFailed},
		"走るべき検査が取り消し":                  {func(w *verdictWorld) { w.runs[1] = verdictRun(2, "go", "cancelled") }, errFailed},
		"走るべき検査が skipped":              {func(w *verdictWorld) { w.runs[1] = verdictRun(2, "go", "skipped") }, errFailed},
		"成功の後の新しい run が失敗":             {func(w *verdictWorld) { w.runs = append(w.runs, verdictRun(3, "go", "failure")) }, errFailed},
		"走るべき検査が未完了":                   {func(w *verdictWorld) { w.runs[1] = running }, errUnfinished},
		"走るべき検査の run が無い":              {func(w *verdictWorld) { w.runs = w.runs[:1] }, errNoRun},
		"run が1件も無い":                   {func(w *verdictWorld) { w.runs = nil }, errNoRun},
		"別の Pull Request の run":        {func(w *verdictWorld) { w.runs[1] = other }, errNoRun},
		"題を読めない、より新しい run":             {func(w *verdictWorld) { w.runs = append(w.runs, unread) }, errUnreadTitle},
		"run の作成の直後":                   {func(w *verdictWorld) { w.runs[1].CreatedAt = t0.Add(-settleTime + time.Second) }, errUnsettled},
		"Pull Request の更新の直後":          {func(w *verdictWorld) { w.info.updatedAt = t0.Add(-historyLag + time.Second) }, errUnsettled},
		"merge の結果の木だけが求める検査の run が無い": {func(w *verdictWorld) { w.git.trees["m"][checksdecl.File] = addedDecl }, errNoRun},
		"merge の結果の宣言を読めない":            {func(w *verdictWorld) { delete(w.git.trees["m"], checksdecl.File) }, errGit},
		"merge の結果が無い":                 {func(w *verdictWorld) { w.info.merge = "" }, errStaleMerge},
		"2つの API の base が違う":           {func(w *verdictWorld) { w.pull.base = "hotfix/v0.2.1" }, errMoved},
		"base を変えて戻した後に走っていない": {func(w *verdictWorld) {
			w.pull.changes = []baseChange{{At: t0.Add(-30 * time.Minute), From: "x", To: prTarget}}
		}, errNoRun},
		"閉じている":               {func(w *verdictWorld) { w.info.state = "closed" }, errPullState},
		"競合している":              {func(w *verdictWorld) { w.info.mergeable = &no }, errPullState},
		"競合の有無が計算中":           {func(w *verdictWorld) { w.info.mergeable = nil }, errPullState},
		"auto-merge が有効":      {func(w *verdictWorld) { w.info.autoMerge = true }, errAutoMerge},
		"デプロイブランチを宛先とする":      {func(w *verdictWorld) { w.info.base, w.pull.base = "production", "production" }, errNotLine},
		"手元の道具が違う":            {func(w *verdictWorld) { w.tools = []string{"scripts/x.go"} }, errToolDiffers},
		"merge の結果の base が古い": {func(w *verdictWorld) { w.parents = []string{"old", "head"} }, errStaleMerge},
		"merge の結果の head が違う": {func(w *verdictWorld) { w.parents = []string{"base", "old"} }, errStaleMerge},
		"2つの API の head が違う":  {func(w *verdictWorld) { w.pull.headSHA = "newer" }, errMoved},
		"検査の宣言を無断で外す": {func(w *verdictWorld) {
			w.git = repoOf(repoDecl, removedGoHead)
			w.git.trees["m"] = w.git.trees["head"]
		}, errRemoved},
		"合否に数える検査が無い": {func(w *verdictWorld) {
			g := repoOf(`{"checks": [{"name": "go", "workflow": "go.yaml", "paths": ["**/*.go"], "scope": "tree", "required": false}]}`, map[string]string{"a/b.go": "package b\n"})
			g.trees["m"] = g.trees["head"]
			w.git = g
		}, checksdecl.ErrNoChecks},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newVerdictWorld()
			c.edit(w)
			out, err := w.run()
			require.ErrorIs(t, err, c.want, out)
			assert.NotContains(t, out, "gh pr merge")
		})
	}
}

// 文書だけを変えた Pull Request では go は走るべきでないが、合否には数える。
func Test_runVerdict_notSelected(t *testing.T) {
	t.Parallel()
	world := func(rs ...wfRun) *verdictWorld {
		w := newVerdictWorld()
		w.git.files = []string{"docs/a.md"}
		w.runs = append([]wfRun{verdictRun(1, "always", "success")}, rs...)
		return w
	}
	out, err := world().run()
	require.NoError(t, err, out)
	_, err = world(verdictRun(2, "go", "failure")).run()
	require.ErrorIs(t, err, errFailed)
	unread := verdictRun(2, "go", "failure")
	unread.DisplayTitle = "読めない題"
	_, err = world(unread).run()
	require.ErrorIs(t, err, errUnreadTitle)
}

const groupedDecl = `{"checks": [
	{"name": "always", "workflow": "always.yaml", "paths": [], "scope": "change", "required": true},
	{"name": "removed", "workflow": "removed.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal"},
	{"name": "plan-qa", "workflow": "plan-qa.yaml", "paths": ["env/**"], "scope": "tree", "required": true, "plan_env": "qa", "contexts": ["plan-qa-identity"]}
]}`

func Test_runVerdict_grouped(t *testing.T) {
	t.Parallel()
	ok := okJob
	full := map[runKey][]runJob{
		{2, 1}: {ok("select"), ok("call-removed / removed")},
		{3, 1}: {ok("select"), ok("call-plan-qa / plan-qa")},
	}
	world := func(t *testing.T) *verdictWorld {
		t.Helper()
		g := repoOf(groupedDecl, map[string]string{"env/qa/main.tf": "# x\n", "tool/a.go": "package a\n"})
		for _, rev := range []string{"base", "head"} {
			g.trees[rev][branchdecl.File] = newDeployHead[branchdecl.File]
			g.trees[rev][removaltouch.File] = scopeDecl // remover:line
		}
		g.trees["m"] = maps.Clone(g.trees["head"])
		maps.Copy(g.trees["m"], callTree(checktriggers.RemovalWorkflow, "removed"))
		maps.Copy(g.trees["m"], callTree(checktriggers.PlanWorkflow, "plan-qa"))
		w := newVerdictWorld()
		w.git, w.jobs = g, maps.Clone(full)
		w.runs = []wfRun{
			verdictRun(1, "always", "success"),
			verdictRun(2, strings.TrimSuffix(checktriggers.RemovalWorkflow, ".yaml"), "success"),
			verdictRun(3, strings.TrimSuffix(checktriggers.PlanWorkflow, ".yaml"), "success"),
		}
		return w
	}
	out, err := world(t).run()
	require.NoError(t, err, out)
	assert.Contains(t, out, mergeCommand)

	for name, c := range map[string]struct {
		id   int64
		jobs []runJob
	}{
		"取り除きの検査を選ばずに成功した run": {2, []runJob{ok("select"), {Name: "call-removed", Conclusion: "skipped"}}},
		"plan を選ばずに成功した run":   {3, []runJob{ok("select"), {Name: "call-plan-qa", Conclusion: "skipped"}}},
		"名前の先が同じ別の検査":          {3, []runJob{ok("call-plan-qa-2 / plan-qa")}},
		"job が skipped":        {3, []runJob{{Name: "call-plan-qa / plan-qa", Conclusion: "skipped"}}},
		"job が0件":              {2, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := world(t)
			w.jobs[runKey{c.id, 1}] = c.jobs
			out, err := w.run()
			require.ErrorIs(t, err, errNotGrouped, out)
			assert.NotContains(t, out, "gh pr merge")
		})
	}
	t.Run("走り直した run は、最新の試行の job だけを数える", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.runs[1].RunAttempt = 2
		_, err := w.run()
		require.ErrorIs(t, err, errNotGrouped)
		w.jobs[runKey{2, 2}] = full[runKey{2, 1}]
		w.lists, w.infos = 0, 0
		out, err := w.run()
		require.NoError(t, err, out)
	})
	handover := func(t *testing.T, head string) *verdictWorld {
		t.Helper()
		w := world(t)
		w.git.trees["base"][checksdecl.File] = strings.Replace(groupedDecl, `"select": "removal"`, `"select": "removal", "removable": "使わない", "successor": "next"`, 1)
		w.git.trees["m"][checksdecl.File] = head
		maps.Copy(w.git.trees["m"], callTree(checktriggers.RemovalWorkflow, "next"))
		return w
	}
	next := strings.NewReplacer(`"removed"`, `"next"`, "removed.yaml", "next.yaml").Replace(groupedDecl)
	t.Run("引き継ぐ検査が無いまま検査を外せば、run を読まずに errHandover", func(t *testing.T) {
		t.Parallel()
		w := handover(t, strings.NewReplacer(`"removed"`, `"other"`, "removed.yaml", "other.yaml").Replace(groupedDecl))
		out, err := w.run()
		require.ErrorIs(t, err, errHandover)
		require.ErrorContains(t, err, "removed → next: 宣言に無い")
		assert.Equal(t, 0, w.lists)
		assert.NotContains(t, out, "gh pr merge")
	})
	t.Run("引き継いだ検査の job がそろえば合格し、飛ばされていれば errNotGrouped", func(t *testing.T) {
		t.Parallel()
		w := handover(t, next)
		w.jobs[runKey{2, 1}] = []runJob{ok("select"), ok("call-next / next")}
		out, err := w.run()
		require.NoError(t, err, out)
		w = handover(t, next)
		w.jobs[runKey{2, 1}] = []runJob{ok("select"), {Name: "call-next", Conclusion: "skipped"}}
		out, err = w.run()
		require.ErrorIs(t, err, errNotGrouped)
		assert.NotContains(t, out, "gh pr merge")
	})
	t.Run("宛先が進んで、走るべき検査の job が増えた", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.git.trees["m"][".github/workflows/removed.yaml"] += "  added:\n    runs-on: x\n"
		out, err := w.run()
		require.ErrorIs(t, err, errNotGrouped)
		assert.Contains(t, out, "added: run に無い")
	})
	t.Run("照合する workflow を読む間に run が走り直された", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.onShow = func(w *verdictWorld, p string) {
			if p == ".github/workflows/removed.yaml" {
				w.runs[1].RunAttempt, w.runs[1].Status = 2, "in_progress"
			}
		}
		out, err := w.run()
		require.ErrorIs(t, err, errMoved)
		assert.NotContains(t, out, "gh pr merge")
	})
	t.Run("job の一覧を読めない", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.errs["jobs"] = errRunsAPI
		_, err := w.run()
		require.ErrorIs(t, err, errRunsAPI)
	})
}

func Test_runPoll_grouped(t *testing.T) {
	t.Parallel()
	planWf := strings.TrimSuffix(checktriggers.PlanWorkflow, ".yaml")
	poll := func(t *testing.T, edit func(g fakeGit), jobs ...runJob) (string, error) {
		t.Helper()
		decl := strings.Replace(groupedDecl, `"select": "removal"`, `"bases": ["deploy"]`, 1)
		head := callTree(checktriggers.PlanWorkflow, "plan-qa")
		head["env/qa/main.tf"] = "# x\n"
		g := repoOf(decl, head)
		for _, rev := range []string{"base", "head"} {
			g.trees[rev][branchdecl.File] = newDeployHead[branchdecl.File]
		}
		g.trees["m"] = maps.Clone(g.trees["head"])
		if edit != nil {
			edit(g)
		}
		r := g.reader()
		r.parents = func(string) ([]string, error) { return []string{"base", "head"}, nil }
		list, _ := listSeq(t, runsQuery{headSHA: "head", event: "pull_request"}, runs(headRun(1, "always", "success"), headRun(2, planWf, "success")))
		api, _ := fakeAPI(list)
		api.jobs = func(context.Context, int64, int) ([]runJob, error) { return jobs, nil }
		var out bytes.Buffer
		err := runWith([]string{"poll", "--merge", "m", "--head", "head", "--base-ref", prTarget}, r, prEnv(t, "head"), &out, api, newFakeClock().clock())
		return out.String(), err
	}

	t.Run("走るべき plan の job が、merge の結果の木の workflow のとおりに成功していれば合格", func(t *testing.T) {
		t.Parallel()
		out, err := poll(t, nil, okJob("select"), okJob("call-plan-qa / plan-qa"))
		require.NoError(t, err, out)
	})
	t.Run("merge の結果の木にだけ在る job が足りなければ errNotGrouped", func(t *testing.T) {
		t.Parallel()
		add := func(g fakeGit) { g.trees["m"][".github/workflows/plan-qa.yaml"] += "  added:\n    runs-on: x\n" }
		out, err := poll(t, add, okJob("select"), okJob("call-plan-qa / plan-qa"))
		require.ErrorIs(t, err, errNotGrouped)
		assert.Contains(t, out, "added: run に無い")
	})
	t.Run("plan の呼び出しが飛ばされていれば、run が success でも errNotGrouped", func(t *testing.T) {
		t.Parallel()
		out, err := poll(t, nil, okJob("select"), runJob{Name: "call-plan-qa", Conclusion: "skipped"})
		require.ErrorIs(t, err, errNotGrouped)
		assert.Contains(t, out, "| plan-qa | はい | はい | success（試行 1） | ❌ |")
	})
}

func Test_confirm(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		edit func(w *verdictWorld)
		want error
	}{
		"検査が再実行された": {func(w *verdictWorld) {
			w.runs[1].RunAttempt, w.runs[1].Status, w.runs[1].Conclusion = 2, "in_progress", ""
		}, errMoved},
		"同じ試行の結論だけが変わった": {func(w *verdictWorld) { w.runs[1].Conclusion = "failure" }, errMoved},
		"同じ試行の状態だけが変わった": {func(w *verdictWorld) { w.runs[1].Status = "in_progress" }, errMoved},
		"再実行がまた成功した":     {func(w *verdictWorld) { w.runs[1].RunAttempt = 2 }, errMoved},
		"run が増えた":       {func(w *verdictWorld) { w.runs = append(w.runs, verdictRun(3, "new", "success")) }, nil},
		"新しい run ができた":   {func(w *verdictWorld) { w.runs = append(w.runs, verdictRun(3, "go", "success")) }, errMoved},
		"run が消えた":       {func(w *verdictWorld) { w.runs = w.runs[:1] }, errMoved},
		"宛先が別の線に変わった": {func(w *verdictWorld) {
			w.info.base, w.pull.base = "hotfix/v0.2.1", "hotfix/v0.2.1"
		}, errMoved},
		"merge の結果が作り直された": {func(w *verdictWorld) { w.info.merge = "m2" }, errMoved},
		"更新の時刻が動いた":        {func(w *verdictWorld) { w.info.updatedAt = t0 }, errMoved},
		"head が動いた":        {func(w *verdictWorld) { w.info.headSHA, w.pull.headSHA = "newer", "newer" }, errMoved},
		"宛先の先端が動いた":        {func(w *verdictWorld) { w.tip = "newer" }, errMoved},
		"base を変えて戻した": {func(w *verdictWorld) {
			w.pull.changes = []baseChange{{At: t0, From: "x", To: prTarget}}
		}, errMoved},
		"auto-merge が有効になった": {func(w *verdictWorld) { w.info.autoMerge = true }, errAutoMerge},
		"Pull Request が閉じた":  {func(w *verdictWorld) { w.info.state = "closed" }, errPullState},
		"読めなくなった":            {func(w *verdictWorld) { w.errs["info"] = errRunsAPI }, errRunsAPI},
		"run を読めなくなった":       {func(w *verdictWorld) { w.errs["list"] = errRunsAPI }, errRunsAPI},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newVerdictWorld()
			w.runs = append([]wfRun{}, w.runs...)
			w.onSecond = c.edit
			out, err := w.run()
			require.GreaterOrEqual(t, w.infos, 2, out)
			if c.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, c.want, out)
			assert.NotContains(t, out, "gh pr merge")
		})
	}
}

// 最後の run の一覧を読む間に変わったもの。
func Test_sameSnapshot(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(w *verdictWorld){
		"宛先が進んだ":    func(w *verdictWorld) { w.tip = "newer" },
		"head が動いた": func(w *verdictWorld) { w.info.headSHA, w.pull.headSHA = "newer", "newer" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newVerdictWorld()
			w.onLastList = edit
			out, err := w.run()
			require.ErrorIs(t, err, errMoved, out)
			assert.NotContains(t, out, "gh pr merge")
		})
	}
}

func Test_readSnapshot(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"info", "pull", "tips", "fetch", "tools", "parents", "list"} {
		t.Run(key+" を読めなければ、その誤りで落とす", func(t *testing.T) {
			t.Parallel()
			boom := xerrors.New("boom")
			w := newVerdictWorld()
			w.errs[key] = boom
			_, err := w.run()
			require.ErrorIs(t, err, boom)
		})
	}
}

func Test_checkPull(t *testing.T) {
	t.Parallel()
	info := newVerdictWorld().info
	require.NoError(t, checkPull(info))
	info.autoMerge = true
	require.ErrorIs(t, checkPull(info), errAutoMerge)
}

// sample:begin
func Test_checkRepo(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	require.NoError(t, checkRepo(context.Background(), w.api()))
	w.allowed = true
	require.ErrorIs(t, checkRepo(context.Background(), w.api()), errAutoMerge, "リポジトリの設定が許すだけでも落とす")
	w.errs["auto"] = errRunsAPI
	require.ErrorIs(t, checkRepo(context.Background(), w.api()), errRunsAPI)

	w = newVerdictWorld()
	w.allowed = true
	out, err := w.run()
	require.ErrorIs(t, err, errAutoMerge)
	assert.NotContains(t, out, "gh pr merge")

	w = newVerdictWorld()
	w.onSecond = func(w *verdictWorld) { w.allowed = true }
	_, err = w.run()
	require.ErrorIs(t, err, errAutoMerge, "読み直しでも見る")

	w = newVerdictWorld()
	w.onSecond = func(w *verdictWorld) { w.errs["auto"] = errRunsAPI }
	_, err = w.run()
	require.ErrorIs(t, err, errRunsAPI)
}

func Test_ghAutoMerge(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]struct {
		allowed bool
		err     error
	}{
		`{"allow_auto_merge": true}`:  {true, nil},
		`{"allow_auto_merge": false}`: {false, nil},
		`{}`:                          {false, errRunsAPI},
		`x`:                           {false, errRunsAPI},
	} {
		srv := bodyServer(t, "/repos/o/r", http.StatusOK, body)
		got, err := ghAPI(srv.Client(), srv.URL, srv.URL, "o/r", "tok").autoMerge(context.Background())
		require.ErrorIs(t, err, want.err, body)
		assert.Equal(t, want.allowed, got, body)
	}
	srv := bodyServer(t, "/repos/o/r", http.StatusNotFound, "")
	_, err := ghAutoMerge(context.Background(), srv.Client(), srv.URL+"/repos/o/r", "tok")
	require.ErrorContains(t, err, "HTTP 404")
}

// sample:end

func bodyServer(t *testing.T, path string, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, path, r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func Test_ghPullInfo(t *testing.T) {
	t.Parallel()
	const full = `{"number": 7, "state": "open", "mergeable": true, "auto_merge": null, "updated_at": "2026-01-01T00:00:00Z", "merge_commit_sha": "m",
		"head": {"sha": "h", "ref": "feature/x", "repo": {"id": 100}}, "base": {"ref": "release/v0.2.0"}}`
	read := func(t *testing.T, status int, body string) (pullInfo, error) {
		t.Helper()
		srv := bodyServer(t, "/repos/o/r/pulls/7", status, body)
		return ghAPI(srv.Client(), srv.URL, srv.URL, "o/r", "tok").info(context.Background(), 7)
	}

	got, err := read(t, http.StatusOK, full)
	require.NoError(t, err)
	require.NotNil(t, got.mergeable)
	assert.True(t, *got.mergeable)
	assert.False(t, got.autoMerge)
	assert.Equal(t, []any{7, "open", "h", "feature/x", int64(100), prTarget, "m"}, []any{got.number, got.state, got.headSHA, got.headRef, got.headRepo, got.base, got.merge})
	assert.Equal(t, "2026-01-01T00:00:00Z", got.updatedAt.Format(time.RFC3339))
	assert.WithinDuration(t, time.Now(), got.readAt, time.Minute, "応答の Date を読む")

	got, err = read(t, http.StatusOK, replaceOnce(t, replaceOnce(t, full, `"mergeable": true`, `"mergeable": null`), `"auto_merge": null`, `"auto_merge": {"merge_method": "merge"}`))
	require.NoError(t, err)
	assert.Nil(t, got.mergeable)
	assert.True(t, got.autoMerge)

	for _, c := range [][2]string{
		{`"number": 7`, `"number": 8`}, {`"state": "open"`, `"state": ""`}, {`"auto_merge": null, `, ``}, {`"sha": "h"`, `"sha": ""`},
		{`"ref": "feature/x"`, `"ref": ""`}, {`"ref": "release/v0.2.0"`, `"ref": ""`}, {`"updated_at": "2026-01-01T00:00:00Z",`, ``}, {`{"number"`, `{number`},
	} {
		_, err := read(t, http.StatusOK, replaceOnce(t, full, c[0], c[1]))
		require.ErrorIs(t, err, errRunsAPI, c[1])
	}
	_, err = read(t, http.StatusNotFound, "")
	require.ErrorContains(t, err, "HTTP 404")

	noDate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Date"] = nil
		_, _ = w.Write([]byte(full))
	}))
	t.Cleanup(noDate.Close)
	_, err = ghPullInfo(context.Background(), noDate.Client(), noDate.URL, "tok", 7)
	require.ErrorIs(t, err, errRunsAPI, "GitHub の時刻が無い")
}

func Test_ghTip(t *testing.T) {
	t.Parallel()
	read := func(status int, body string) (string, error) {
		srv := bodyServer(t, "/repos/o/r/git/ref/heads/release/v0.2.0", status, body)
		return ghAPI(srv.Client(), srv.URL, srv.URL, "o/r", "tok").tip(context.Background(), "release/v0.2.0")
	}
	got, err := read(http.StatusOK, `{"ref": "refs/heads/release/v0.2.0", "object": {"sha": "abc"}}`)
	require.NoError(t, err)
	assert.Equal(t, "abc", got)
	for _, body := range []string{`{}`, `x`} {
		_, err = read(http.StatusOK, body)
		require.ErrorIs(t, err, errRunsAPI, body)
	}
	_, err = read(http.StatusNotFound, "")
	require.ErrorContains(t, err, "HTTP 404")
}

func replaceOnce(t *testing.T, s, from, to string) string {
	t.Helper()
	require.Equal(t, 1, bytes.Count([]byte(s), []byte(from)), from)
	return string(bytes.Replace([]byte(s), []byte(from), []byte(to), 1))
}

// originRepo は、宛先の先端と Pull Request 7 の merge の結果を origin から取り寄せられるリポジトリを返す。
func originRepo(t *testing.T) (clone, tip, merge string) {
	t.Helper()
	origin, _, merge, _ := mergeRepo(t)
	tip = gitIn(t, origin, "rev-parse", merge+"^1")
	gitIn(t, origin, "update-ref", "refs/heads/release/v0.2.0", tip)
	gitIn(t, origin, "update-ref", "refs/pull/7/merge", merge)
	clone, _ = commitRepo(t, map[string]string{"Makefile": "x\n", "scripts/a.go": "a\n", "other.md": "o\n", ".gitignore": "ignored\n"})
	gitIn(t, clone, "remote", "add", "origin", origin)
	return clone, tip, merge
}

func Test_hostGit_fetch(t *testing.T) {
	t.Parallel()
	clone, tip, merge := originRepo(t)
	g := hostGit(clone)

	require.NoError(t, g.fetch(tip, merge))
	raw, err := g.show(merge, branchdecl.File)
	require.NoError(t, err)
	assert.Equal(t, branchesFixture, string(raw), "取り寄せた commit の木を読める")
	assert.NotContains(t, gitIn(t, clone, "for-each-ref"), merge, "ref を書かない")
	require.ErrorIs(t, g.fetch("0000000000000000000000000000000000000001"), errGit)

	assert.NoFileExists(t, filepath.Join(clone, ".git", "FETCH_HEAD"))

	want := gitIn(t, clone, "rev-parse", merge+"^@")
	gitIn(t, clone, "replace", merge, tip)
	got, err := g.parents(merge)
	require.NoError(t, err)
	assert.Equal(t, strings.Fields(want), got, "手元の置き換えに従わない")
}

func Test_toolDiff_untracked(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	stub := "#!/bin/sh\ncase \" $* \" in *' ls-files '*) exit 1 ;; *' --local-env-vars '*) echo GIT_DIR ;; esac\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(stub), 0o700)) //nolint:gosec // 起動する偽の git
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := toolDiff(dir, "HEAD")
	require.ErrorIs(t, err, errGit)
}

func Test_toolDiff(t *testing.T) {
	t.Parallel()
	clone, _, _ := originRepo(t)
	g := hostGit(clone)
	rev := gitIn(t, clone, "rev-parse", "HEAD")

	writeFile(t, clone, "other.md", "changed\n")
	writeFile(t, clone, "scripts/ignored", "x\n")
	got, err := g.toolDiff(rev)
	require.NoError(t, err)
	assert.Empty(t, got, "道具でないファイルと、無視するファイルは数えない")

	writeFile(t, clone, "Makefile", "changed\n")
	writeFile(t, clone, ".makefiles/new.mk", "x\n")
	got, err = g.toolDiff(rev)
	require.NoError(t, err)
	assert.Equal(t, []string{"Makefile", ".makefiles/new.mk"}, got, "commit していない変更と、追跡していないファイルを数える")

	gitIn(t, clone, "checkout", "-q", "Makefile")
	require.NoError(t, os.Remove(filepath.Join(clone, ".makefiles/new.mk")))
	writeFile(t, clone, "scripts/a.go", "changed\n")
	writeFile(t, clone, "scripts/new.go", "x\n")
	got, err = g.toolDiff(rev)
	require.NoError(t, err)
	assert.Equal(t, []string{"scripts/a.go", "scripts/new.go"}, got)

	_, err = g.toolDiff("no-such-rev")
	require.ErrorIs(t, err, errGit)
}

func Test_sameTools(t *testing.T) {
	t.Parallel()
	of := func(files ...string) gitReader {
		return gitReader{toolDiff: func(string) ([]string, error) { return files, nil }}
	}
	require.NoError(t, sameTools(of(), "base"))
	err := sameTools(of("1", "2", "3", "4", "5", "6"), "base")
	require.ErrorIs(t, err, errToolDiffers)
	assert.Contains(t, err.Error(), "6 件（1, 2, 3, 4, 5）")
}

func Test_onceVerdict(t *testing.T) {
	t.Parallel()
	of := func(name string, st runState) row { return row{Name: name, Required: true, State: st} }
	require.NoError(t, onceVerdict([]row{of("a", stateOK), {Name: "b", State: stateFailed}}), "合否に数えない検査は見ない")
	err := onceVerdict([]row{of("a", statePending), of("b", stateNotMade), of("c", stateFailed), of("d", stateFailed)})
	require.ErrorIs(t, err, errFailed)
	assert.Contains(t, err.Error(), "c, d")
	require.ErrorIs(t, onceVerdict([]row{of("a", statePending), of("b", stateNotMade)}), errNoRun)
	require.ErrorIs(t, onceVerdict([]row{of("a", statePending)}), errUnfinished)
}

func Test_settledAt(t *testing.T) {
	t.Parallel()
	at := func(run, updated time.Duration) error {
		s := snapshot{info: pullInfo{updatedAt: t0.Add(-updated)}}
		return settledAt(s, map[string]wfRun{wfA: createdAt(done(1, wfA, "success"), -run)}, t0)
	}
	require.NoError(t, at(settleTime, historyLag))
	require.ErrorIs(t, at(settleTime-time.Second, historyLag), errUnsettled)
	require.ErrorIs(t, at(settleTime, historyLag-time.Second), errUnsettled)
	require.ErrorIs(t, at(-time.Hour, historyLag), errUnsettled, "作成が今より後なら決めない")
}

func Test_planVerdict(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	s, err := readSnapshot(context.Background(), w.api(), 7)
	require.NoError(t, err)
	p, err := planVerdict(w.reader(), s)
	require.NoError(t, err)
	assert.Equal(t, []string{"always", "go"}, p.should)
	assert.Equal(t, []string{"a/b.go"}, p.files)

	whole := w.git.trees["m"][checksdecl.File]
	w.git.trees["m"][checksdecl.File] = strings.Replace(whole, `"scope"`, `"unknown": 1, "scope"`, 1)
	_, err = planVerdict(w.reader(), s)
	require.ErrorIs(t, err, checksdecl.ErrDecl)
	assert.Contains(t, err.Error(), "（宣言の新しい形は、読む側を先に線へ入れる）")
	w.git.trees["m"][checksdecl.File] = whole

	delete(w.git.trees, "base")
	_, err = planVerdict(w.reader(), s)
	require.ErrorIs(t, err, errGit, "宛先の宣言を読めない")
}

// sample:begin
func Test_runVerdict_weakened(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	weak := strings.Replace(w.git.trees["m"][checksdecl.File], `"required": true`, `"required": false`, 1)
	require.NotEqual(t, w.git.trees["m"][checksdecl.File], weak)
	w.git.trees["m"][checksdecl.File] = weak
	var out bytes.Buffer
	err := runVerdict(7, w.reader(), w.api(), "o/r", &out)
	require.ErrorIs(t, err, errWeakened, "gate が落とす宣言の変更を、確認のコマンドも落とす")
	assert.NotContains(t, out.String(), "gh pr merge")
}

// sample:end

func Test_snapshot_ownPull(t *testing.T) {
	t.Parallel()
	own := snapshot{info: newVerdictWorld().info}.ownPull()
	assert.Equal(t, ownPull{number: 7, headSHA: "head", headRef: "feature/x", headRepo: 100, base: prTarget}, own)
}

func Test_ownPull_runsAfter(t *testing.T) {
	t.Parallel()
	own := snapshot{info: newVerdictWorld().info}.ownPull()
	before, at, after := verdictRun(1, "go", "success"), verdictRun(2, "go", "success"), verdictRun(3, "go", "success")
	changed := at.CreatedAt
	before.CreatedAt, after.CreatedAt = changed.Add(-time.Second), changed.Add(time.Second)
	fork := after
	fork.HeadRepository.ID = 999
	assert.Equal(t, []wfRun{after}, own.runsAfter([]wfRun{before, at, after, fork}, changed), "base の変更と同じ時刻の run と、別のリポジトリの run は数えない")
}

func Test_readLatest(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	exps := []expectation{exp("go", ".github/workflows/go.yaml", true, true)}
	s := snapshot{info: w.info}
	old := verdictRun(1, "go", "failure")
	old.DisplayTitle = "読めない題"
	w.runs = append(w.runs, old)
	got, err := readLatest(context.Background(), w.api(), s, exps)
	require.NoError(t, err, "題を読めない run でも、選んだ run より古ければ判定を変えない")
	assert.Len(t, got, 1, "待つ検査の workflow だけを返す")
	assert.Equal(t, int64(2), got[".github/workflows/go.yaml"].ID)

	old.ID, old.HeadBranch = 9, "feature/other"
	w.runs = append(w.runs, old)
	_, err = readLatest(context.Background(), w.api(), s, exps)
	require.NoError(t, err, "別のブランチの run は、題を読めなくても別の Pull Request のもの")
}

func Test_judgeOnce(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	exps := []expectation{exp("go", ".github/workflows/go.yaml", true, true), exp("new", ".github/workflows/new.yaml", true, false)}
	rows, seen, err := judgeOnce(context.Background(), w.api(), snapshot{info: w.info}, exps)
	require.NoError(t, err, "走るべきでない検査は、run が無ければ合格")
	assert.Len(t, rows, 2)
	assert.Len(t, seen, 1)

	w.runs = append(w.runs, verdictRun(3, "new", "failure"))
	_, _, err = judgeOnce(context.Background(), w.api(), snapshot{info: w.info}, exps)
	require.ErrorIs(t, err, errFailed, "走るべきでない検査でも、失敗した run が在れば落とす")
}

func Test_reportWith(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	rows := []row{{Name: "go", Required: true, Should: true, State: stateFailed, RunID: 1}}
	require.ErrorIs(t, reportWith("", "t", rows, errFailed, []string{"次の一手"}, &out), errFailed)
	assert.Contains(t, out.String(), "💡 次の一手")
	assert.NotContains(t, out.String(), "この gate も走り直してください")
}

func Test_onlyPR(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	run := func(args ...string) error {
		return runWith(args, w.reader(), envOf(nil), &bytes.Buffer{}, w.api(), newFakeClock().clock())
	}
	require.NoError(t, run("verdict", "--pr", "7"))
	for _, flag := range []string{"--decl-rev", "--merge", "--base", "--head", "--base-ref", "--event", "--ref", "--output", "--summary"} {
		require.ErrorIs(t, run("verdict", "--pr", "7", flag, "x"), errUsage, flag)
	}
	for _, pr := range []string{"", "0", "-7", "+7", "07", "010", "0x7", "7a", "99999999999"} {
		require.ErrorIs(t, run("verdict", "--pr", pr), errUsage, pr)
	}
	require.ErrorIs(t, run("verdict", "--pr", "7", "8"), errUsage, "余分な引数")

	changes := []string{"changes", "--output", filepath.Join(t.TempDir(), "out"), "--decl-rev", "base", "--base", "base", "--head", "m", "--base-ref", prTarget}
	w.git.rng = "base...m"
	require.NoError(t, run(changes...))
	require.ErrorIs(t, run(append(changes, "--pr", "7")...), errUsage, "ほかの部分コマンドは --pr を受け取らない")
}

func Test_countedRuns(t *testing.T) {
	t.Parallel()
	latest := map[string]wfRun{"a": {ID: 1}, "b": {ID: 2}, "c": {ID: 3}}
	exps := []expectation{exp("a", "a", true, true), exp("b1", "b", false, true), exp("b2", "b", true, false), exp("c", "c", false, true), exp("d", "d", true, true)}
	assert.Equal(t, map[string]wfRun{"a": {ID: 1}, "b": {ID: 2}}, countedRuns(exps, latest), "同じ workflow の1つでも数えるなら数える")
}

func Test_snapshot_id(t *testing.T) {
	t.Parallel()
	base := snapshot{info: newVerdictWorld().info, tip: "base"}
	seen := map[string]bool{base.id(): true}
	for _, edit := range []func(s *snapshot){
		func(s *snapshot) { s.info.headSHA = "x" }, func(s *snapshot) { s.info.base = "x" }, func(s *snapshot) { s.tip = "x" },
		func(s *snapshot) { s.info.merge = "x" }, func(s *snapshot) { s.info.updatedAt = t0 }, func(s *snapshot) { s.changed = t0 },
	} {
		s := base
		edit(&s)
		assert.False(t, seen[s.id()], s.id())
		seen[s.id()] = true
	}
}

func Test_ownPull_sameHead(t *testing.T) {
	t.Parallel()
	own := ownPull{headRef: "feature/x", headRepo: 100}
	assert.True(t, own.sameHead(wfRun{}), "無い値は違いとしない")
	assert.False(t, own.sameHead(wfRun{HeadBranch: "feature/y"}))
	other := wfRun{HeadBranch: "feature/x"}
	other.HeadRepository.ID = 999
	assert.False(t, own.sameHead(other))
}

func Test_orEnvRuns(t *testing.T) {
	t.Parallel()
	for _, env := range []map[string]string{nil, {"GITHUB_REPOSITORY": "o/r"}, {"GITHUB_TOKEN": "t"}} {
		_, err := orEnvRuns(runsAPI{}, envOf(env))
		require.ErrorIs(t, err, errUsage)
		require.ErrorIs(t, run([]string{"verdict", "--pr", "7"}, newVerdictWorld().reader(), envOf(env), &bytes.Buffer{}), errUsage)
	}
	got, err := orEnvRuns(newVerdictWorld().api(), envOf(nil))
	require.NoError(t, err)
	assert.NotNil(t, got.list)
}
