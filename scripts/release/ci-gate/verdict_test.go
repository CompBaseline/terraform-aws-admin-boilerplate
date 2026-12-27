package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

// verdictWorld は、確認のコマンドが読むもの一式。どの欄も、読むたびに今の値を返す。
type verdictWorld struct {
	git      fakeGit
	info     pullInfo
	pull     pullState
	tip      string
	merge    string
	parents  []string
	tools    []string
	runs     []wfRun
	allowed  bool
	fetched  []string
	lists    int
	onSecond func(w *verdictWorld) // 合格の直前の読み直しの前に、世界を変える
	errs     map[string]error
}

// newVerdictWorld は、走るべき検査 always と go が成功した、線を宛先とする Pull Request の世界を返す。
func newVerdictWorld() *verdictWorld {
	g := repoOf(repoDecl, map[string]string{"a/b.go": "package b\n"})
	g.trees["m"] = g.trees["head"]
	ok := true
	return &verdictWorld{
		git:     g,
		info:    pullInfo{number: 7, state: "open", mergeable: &ok, updatedAt: t0.Add(-time.Hour), headSHA: "head", headRef: "feature/x", headRepo: 100, base: prTarget},
		pull:    pullState{headSHA: "head", base: prTarget},
		tip:     "base",
		merge:   "m",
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
	g.parents = func(string) ([]string, error) { return w.parents, w.errs["parents"] }
	g.tips = func(string, int) (string, string, error) { return w.tip, w.merge, w.errs["tips"] }
	g.fetch = func(revs ...string) error { w.fetched = append(w.fetched, revs...); return w.errs["fetch"] }
	g.toolDiff = func(string) ([]string, error) { return w.tools, w.errs["tools"] }
	return g
}

func (w *verdictWorld) api() runsAPI {
	return runsAPI{
		list: func(context.Context, runsQuery) ([]wfRun, rateInfo, error) {
			w.lists++
			if w.lists == 2 && w.onSecond != nil {
				w.onSecond(w)
			}
			return w.runs, rateInfo{remaining: 900}, w.errs["list"]
		},
		jobs: func(context.Context, int64, int) ([]runJob, int, error) { return nil, 0, nil },
		pull: func(context.Context, int) (pullState, error) { return w.pull, w.errs["pull"] },
		info: func(context.Context, int) (pullInfo, error) { return w.info, w.errs["info"] },
		// sample:begin
		autoMerge: func(context.Context) (bool, error) { return w.allowed, w.errs["auto"] },
		// sample:end
	}
}

// run は、make の入口と同じ引数で判定を走らせ、出力と誤りを返す。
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
		assert.Equal(t, 2, w.lists, "合格の直前に読み直す")
	})

	t.Run("番号が無ければ使い方の誤り", func(t *testing.T) {
		t.Parallel()
		w := newVerdictWorld()
		require.ErrorIs(t, runVerdict(options{}, w.reader(), w.api(), "o/r", newFakeClock().clock(), &bytes.Buffer{}), errUsage)
	})
}

// 検査の結果と Pull Request の状態のうち、merge してはならないもの。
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
		"走るべき検査が失敗":             {func(w *verdictWorld) { w.runs[1] = verdictRun(2, "go", "failure") }, errFailed},
		"走るべき検査が取り消し":           {func(w *verdictWorld) { w.runs[1] = verdictRun(2, "go", "cancelled") }, errFailed},
		"走るべき検査が skipped":       {func(w *verdictWorld) { w.runs[1] = verdictRun(2, "go", "skipped") }, errFailed},
		"成功の後の新しい run が失敗":      {func(w *verdictWorld) { w.runs = append(w.runs, verdictRun(3, "go", "failure")) }, errFailed},
		"走るべき検査が未完了":            {func(w *verdictWorld) { w.runs[1] = running }, errUnfinished},
		"走るべき検査の run が無い":       {func(w *verdictWorld) { w.runs = w.runs[:1] }, errNoRun},
		"run が1件も無い":            {func(w *verdictWorld) { w.runs = nil }, errNoRun},
		"別の Pull Request の run": {func(w *verdictWorld) { w.runs[1] = other }, errNoRun},
		"題を読めない、より新しい run":      {func(w *verdictWorld) { w.runs = append(w.runs, unread) }, errUnreadTitle},
		"run の作成の直後":            {func(w *verdictWorld) { w.runs[1].CreatedAt = t0.Add(-settleTime + time.Second) }, errUnsettled},
		"Pull Request の更新の直後":   {func(w *verdictWorld) { w.info.updatedAt = t0.Add(-historyLag + time.Second) }, errUnsettled},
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
			g := repoOf(repoDecl, removedGoHead)
			g.trees["m"] = g.trees["head"]
			w.git = g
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

// 1回目の読み取りでは合格で、合格の直前の読み直しまでに変わったもの。
func Test_confirm(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		edit func(w *verdictWorld)
		want error
	}{
		"検査が再実行された": {func(w *verdictWorld) {
			w.runs[1].RunAttempt, w.runs[1].Status, w.runs[1].Conclusion = 2, "in_progress", ""
		}, errMoved},
		"再実行がまた成功した":   {func(w *verdictWorld) { w.runs[1].RunAttempt = 2 }, errMoved},
		"run が増えた":     {func(w *verdictWorld) { w.runs = append(w.runs, verdictRun(3, "new", "success")) }, nil},
		"新しい run ができた": {func(w *verdictWorld) { w.runs = append(w.runs, verdictRun(3, "go", "success")) }, errMoved},
		"run が消えた":     {func(w *verdictWorld) { w.runs = w.runs[:1] }, errMoved},
		"head が動いた":    {func(w *verdictWorld) { w.info.headSHA, w.pull.headSHA = "newer", "newer" }, errMoved},
		"宛先の先端が動いた":    {func(w *verdictWorld) { w.tip = "newer" }, errMoved},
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
			require.Equal(t, 2, w.lists, out)
			if c.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, c.want, out)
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

// sample:begin
func Test_checkPull(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	require.NoError(t, checkPull(context.Background(), w.api(), w.info))
	w.allowed = true
	require.ErrorIs(t, checkPull(context.Background(), w.api(), w.info), errAutoMerge, "リポジトリの設定が許すだけでも落とす")
	w.errs["auto"] = errRunsAPI
	require.ErrorIs(t, checkPull(context.Background(), w.api(), w.info), errRunsAPI)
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
	require.ErrorIs(t, err, errRunsAPI)
}

// sample:end

// bodyServer は、path への問い合わせに status と body を返すサーバを立てる。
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
	const full = `{"number": 7, "state": "open", "mergeable": true, "auto_merge": null, "updated_at": "2026-01-01T00:00:00Z",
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
	assert.Equal(t, []any{7, "open", "h", "feature/x", int64(100), prTarget}, []any{got.number, got.state, got.headSHA, got.headRef, got.headRepo, got.base})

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
	require.ErrorIs(t, err, errRunsAPI)
}

func replaceOnce(t *testing.T, s, from, to string) string {
	t.Helper()
	require.Equal(t, 1, bytes.Count([]byte(s), []byte(from)), from)
	return string(bytes.Replace([]byte(s), []byte(from), []byte(to), 1))
}

// originRepo は、mergeRepo を origin とし、その main と Pull Request 7 の merge の結果を持つ、別の実物のリポジトリを返す。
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

func Test_originTips(t *testing.T) {
	t.Parallel()
	clone, tip, merge := originRepo(t)
	g := hostGit(clone)

	gotTip, gotMerge, err := g.tips("release/v0.2.0", 7)
	require.NoError(t, err)
	assert.Equal(t, []string{tip, merge}, []string{gotTip, gotMerge})
	require.NoError(t, g.fetch(gotTip, gotMerge))
	raw, err := g.show(merge, branchdecl.File)
	require.NoError(t, err)
	assert.Equal(t, branchesFixture, string(raw), "取り寄せた commit の木を読める")
	assert.NotContains(t, gitIn(t, clone, "for-each-ref"), merge, "ref を書かない")

	_, _, err = g.tips("release/v0.2.0", 8)
	require.ErrorIs(t, err, errGit, "merge の結果が無い")
	_, _, err = g.tips("release/v9.9.9", 7)
	require.ErrorIs(t, err, errGit, "宛先が無い")
	require.ErrorIs(t, g.fetch("0000000000000000000000000000000000000001"), errGit)
	_, _, err = hostGit(t.TempDir()).tips("release/v0.2.0", 7)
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
	require.ErrorIs(t, at(-time.Hour, historyLag), errUnsettled, "手元の時計が遅れていれば決めない")
}

func Test_planVerdict(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	s, err := readSnapshot(context.Background(), w.reader(), w.api(), 7)
	require.NoError(t, err)
	p, err := planVerdict(options{pr: 7}, w.reader(), s)
	require.NoError(t, err)
	assert.Equal(t, []string{"always", "go"}, p.should)
	assert.Equal(t, []string{"a/b.go"}, p.files)

	delete(w.git.trees, "base")
	_, err = planVerdict(options{pr: 7}, w.reader(), s)
	require.ErrorIs(t, err, errGit, "宛先の宣言を読めない")
}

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
}

func Test_judgeOnce(t *testing.T) {
	t.Parallel()
	w := newVerdictWorld()
	exps := []expectation{exp("go", ".github/workflows/go.yaml", true, true), exp("new", ".github/workflows/new.yaml", true, false)}
	rows, seen, err := judgeOnce(context.Background(), w.api(), snapshot{info: w.info}, exps, t0)
	require.NoError(t, err, "走るべきでない検査は、run が無ければ合格")
	assert.Len(t, rows, 2)
	assert.Len(t, seen, 1)

	w.runs = append(w.runs, verdictRun(3, "new", "failure"))
	_, _, err = judgeOnce(context.Background(), w.api(), snapshot{info: w.info}, exps, t0)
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
	for _, flag := range []string{"--decl-rev", "--merge", "--base", "--head", "--base-ref", "--event", "--ref", "--output", "--summary"} {
		err := runWith([]string{"verdict", "--pr", "7", flag, "x"}, w.reader(), envOf(nil), &bytes.Buffer{}, w.api(), newFakeClock().clock())
		require.ErrorIs(t, err, errUsage, flag)
	}
	require.ErrorIs(t, runWith([]string{"changes", "--pr", "7"}, w.reader(), envOf(nil), &bytes.Buffer{}, w.api(), newFakeClock().clock()), errUsage, "ほかの部分コマンドは --pr を受け取らない")
}

func Test_orEnvRuns(t *testing.T) {
	t.Parallel()
	_, err := orEnvRuns(runsAPI{}, envOf(nil))
	require.ErrorIs(t, err, errUsage)
	got, err := orEnvRuns(newVerdictWorld().api(), envOf(nil))
	require.NoError(t, err)
	assert.NotNil(t, got.list)
}
