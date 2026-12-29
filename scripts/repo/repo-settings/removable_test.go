package main

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/bringup"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

const (
	removableIdentity = "apply-x-identity"
	removableWorkload = "apply-x-workload"
	removableOther    = ".github/workflows/other.yaml"
)

// removable は、env x の立ち上げの承認者を外せる木と GitHub の実態。run 1 がブランチの作成、run 2 が昇格の merge のもので、run 2 の
// attempt 1 で両方の root の apply が成功している。
type removable struct {
	root   string
	routes map[string]fakeResponse
	acts   []ghactions.Activity
	runs   []ghactions.Run
}

func newRemovable(t *testing.T, stage string) *removable {
	t.Helper()
	root := writeStandupTree(t)
	if stage == stageApply {
		writeFile(t, root, environmentsFile, environmentsFixture)
	}
	r := &removable{root: root, routes: standupEnvs(t)}
	r.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
	r.acts = []ghactions.Activity{lifeAct(0, ghactions.ActivityCreation, "0", "a"), lifeAct(1, ghactions.ActivityMerge, "a", "b")}
	for i := range r.acts {
		r.acts[i].Ref = "refs/heads/main"
	}
	r.runs = []ghactions.Run{removableRun(1, 0, "a"), removableRun(2, 1, "b")}
	r.jobs(t, 2, 1, "success", "success")
	r.sync(t)
	return r
}

func removableRun(id int64, minute int, sha string) ghactions.Run {
	run := lifeRun(id, minute, sha)
	run.HeadBranch, run.Path, run.Status, run.Conclusion = "main", applyFile, runCompleted, "success"
	return run
}

func jobsPath(run int64, attempt int) string {
	return fmt.Sprintf("GET /repos/o/r/actions/runs/%d/attempts/%d/jobs?per_page=100", run, attempt)
}

// jobs は、run の attempt の両方の root の job の結果を置きます。結果が空の root の job は置かない。
func (r *removable) jobs(t *testing.T, run int64, attempt int, identity, workload string) {
	t.Helper()
	list := []any{}
	for _, j := range [][2]string{{removableIdentity, identity}, {removableWorkload, workload}} {
		if j[1] != "" {
			list = append(list, map[string]any{"name": j[0], "status": runCompleted, "conclusion": j[1], "run_attempt": attempt})
		}
	}
	r.routes[jobsPath(run, attempt)] = ok(mustJSON(t, map[string]any{"total_count": len(list), "jobs": list}))
}

func removableRuns(t *testing.T, runs []ghactions.Run) map[string]fakeResponse {
	t.Helper()
	return map[string]fakeResponse{
		createdRunCount: ok(fmt.Sprintf(`{"total_count": %d}`, len(runs))),
		createdRuns:     ok(mustJSON(t, map[string]any{"total_count": len(runs), "workflow_runs": runs})),
	}
}

// sync は、acts と runs を GitHub の経路へ写します。
func (r *removable) sync(t *testing.T) {
	t.Helper()
	r.routes[createdActivity] = ok(mustJSON(t, r.acts))
	maps.Copy(r.routes, removableRuns(t, r.runs))
}

func removableFile(string) (string, error) { return applyFile, nil }

// check は、later を2回目からの応答にして checkRemovable を呼びます。どの結果でも、GitHub へ何も書かないことを確かめる。
func (r *removable) check(t *testing.T, env, stage string, later map[string]fakeResponse) (string, error) {
	t.Helper()
	f, c := newFakeGitHub(t, r.routes)
	maps.Copy(f.later, later)
	d := createdDeploy
	d.Env = env
	var out bytes.Buffer
	err := checkRemovable(context.Background(), r.root, c, repo, d, stage, removableFile, &out)
	assert.Empty(t, f.writes())
	assert.Contains(t, out.String(), "段 "+stage+": env "+env)
	assert.Contains(t, out.String(), removableNotice)
	return out.String(), err
}

func Test_checkRemovable(t *testing.T) {
	t.Parallel()

	stages := []string{stageBefore, stageApply}
	for _, stage := range stages {
		t.Run("段 "+stage+" の条件をすべて満たせば、証拠の run と attempt を名指して成功する", func(t *testing.T) {
			t.Parallel()
			out, err := newRemovable(t, stage).check(t, "x", stage, nil)
			require.NoError(t, err)
			assert.Contains(t, out, "✅ repo-settings: 段 "+stage+": env x は、昇格の run 2 の attempt 1")
			assert.NotContains(t, out, "❌")
		})
		t.Run("段 "+stage+" で両方の root が別々の attempt でしか成功していなければ errUndecided", func(t *testing.T) {
			t.Parallel()
			r := newRemovable(t, stage)
			r.runs[1].RunAttempt = 2
			r.jobs(t, 2, 1, "success", "failure")
			r.jobs(t, 2, 2, "", "success")
			r.sync(t)
			out, err := r.check(t, "x", stage, nil)
			require.ErrorIs(t, err, errUndecided)
			require.NotErrorIs(t, err, errNotRemovable)
			assert.Contains(t, out, "❌ 自動では決められません: run 2 ")
			assert.NotContains(t, out, "✅ repo-settings: 段")
		})
	}
	t.Run("満たさない条件と決められない証拠が在れば、両方を出して errNotRemovable", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.runs[1].RunAttempt = 2
		r.jobs(t, 2, 1, "success", "failure")
		r.jobs(t, 2, 2, "", "success")
		r.sync(t)
		writeFile(t, r.root, environmentsFile, environmentsFixture)
		out, err := r.check(t, "x", stageBefore, nil)
		require.ErrorIs(t, err, errNotRemovable)
		require.NotErrorIs(t, err, errUndecided)
		assert.Contains(t, out, "立ち上げ中と名指していません")
		assert.Contains(t, out, "自動では決められません")
	})
	t.Run("設定と run の両方に満たさないものが在れば、すべてを出して件数を数える", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageApply)
		writeFile(t, r.root, environmentsFile, named(t, environmentsFixture, standupApprovers...))
		r.jobs(t, 2, 1, "success", "")
		out, err := r.check(t, "x", stageApply, nil)
		require.ErrorIs(t, err, errNotRemovable)
		assert.Contains(t, out, "まだ env x を立ち上げ中と名指しています")
		assert.Contains(t, out, "両方の root が成功したものがありません")
	})
	t.Run("before の実態を apply の段で確かめると errNotRemovable、その逆も同じ", func(t *testing.T) {
		t.Parallel()
		_, err := newRemovable(t, stageBefore).check(t, "x", stageApply, nil)
		require.ErrorIs(t, err, errNotRemovable)
		_, err = newRemovable(t, stageApply).check(t, "x", stageBefore, nil)
		require.ErrorIs(t, err, errNotRemovable)
	})
	for _, stage := range stages {
		for name, key := range map[string]string{
			"ruleset の一覧": rulesetListPath(1), "environment の一覧": envListPath(1), "パターン": policyPath("x-apply", 1),
			"更新の記録": createdActivity, "run の件数": createdRunCount, "run の一覧": createdRuns, "job の一覧": jobsPath(2, 1),
		} {
			t.Run("段 "+stage+" で"+name+"を読めなければ、外せるとも外せないとも言わずに失敗する", func(t *testing.T) {
				t.Parallel()
				r := newRemovable(t, stage)
				r.routes[key] = fakeResponse{status: http.StatusInternalServerError, body: `{}`}
				out, err := r.check(t, "x", stage, nil)
				require.Error(t, err)
				require.NotErrorIs(t, err, errNotRemovable)
				require.NotErrorIs(t, err, errUndecided)
				assert.NotContains(t, out, "✅ repo-settings: 段")
			})
		}
	}
}

func Test_settingProblems(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, r *removable, stage string) ([]string, error) {
		t.Helper()
		_, c := newFakeGitHub(t, r.routes)
		return settingProblems(context.Background(), r.root, c, repo, "x", stage)
	}
	for _, stage := range []string{stageBefore, stageApply} {
		t.Run("段 "+stage+" の宣言と実態が合えば0件", func(t *testing.T) {
			t.Parallel()
			p, err := read(t, newRemovable(t, stage), stage)
			require.NoError(t, err)
			assert.Empty(t, p)
		})
	}
	t.Run("ruleset の迂回の欄を観測できなければ errUnobserved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		key := "GET /repos/o/r/rulesets/9"
		r.routes[key] = ok(mustReplace(t, r.routes[key].body, `"bypass_actors"`, `"unread"`))
		_, err := read(t, r, stageBefore)
		require.ErrorIs(t, err, errUnobserved)
	})
}

func Test_knownOwner(t *testing.T) {
	t.Parallel()

	t.Run("既に読んでいれば、GitHub に問わない", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, nil)
		got, err := knownOwner(context.Background(), c, repo, 7)
		require.NoError(t, err)
		assert.Equal(t, int64(7), got)
		assert.Zero(t, requestCount(f))
	})
	t.Run("まだなら、リポジトリの所有者を読む", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, liveRoutes(t))
		got, err := knownOwner(context.Background(), c, repo, 0)
		require.NoError(t, err)
		assert.Equal(t, int64(42), got)
	})
	t.Run("所有者を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, nil)
		_, err := knownOwner(context.Background(), c, repo, 0)
		require.Error(t, err)
	})
}

func Test_declaredProblems(t *testing.T) {
	t.Parallel()

	naming := desired{BringingUp: &createdDeploy}
	t.Run("名指しが合い、差分が無ければ0件", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, declaredProblems("x", naming, diff{}))
	})
	for name, tc := range map[string]struct {
		env  string
		want desired
		d    diff
		msg  string
	}{
		"名指しが無い":            {"x", desired{}, diff{}, "env x を立ち上げ中と名指していません"},
		"別の env を名指している":    {"y", naming, diff{}, "env y を立ち上げ中と名指していません"},
		"ruleset がずれている":    {"x", naming, diff{Rulesets: []rulesetDiff{{Name: "main", Findings: []string{"ずれ"}}}}, "ruleset main: ずれ"},
		"余分なパターンが在る":        {"x", naming, diff{Envs: []envDiff{{Name: "x-apply", RemovePatterns: []int64{9}, Findings: []string{"余分"}}}}, "x-apply: 余分"},
		"デプロイブランチをまだ許していない": {"x", naming, diff{Envs: []envDiff{{Name: "x-plan", Withheld: true}}}, "x-plan: デプロイブランチをまだ許していません"},
	} {
		t.Run(name+"なら、それを1件返す", func(t *testing.T) {
			t.Parallel()
			got := declaredProblems(tc.env, tc.want, tc.d)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], tc.msg)
		})
	}
}

// removalInput は、env x の立ち上げの承認者を外すことちょうどになる、宣言と実態。
func removalInput() (desired, live) {
	bypass := false
	owner := liveEnv{CanAdminsBypass: &bypass, ReviewerRule: true, Reviewers: []liveReviewer{{Type: reviewerTypeUser, ID: 42}}, PreventSelfReview: &bypass}
	want, got := desired{OwnerID: 42}, live{Envs: map[string]liveEnv{}}
	for _, n := range bringup.ApproverEnvironments("x") {
		want.Envs = append(want.Envs, desiredEnv{Name: n, Reviewers: n == "x-ops-apply"})
		got.Envs[n] = owner
	}
	want.Envs = append(want.Envs, desiredEnv{Name: "x-plan"})
	got.Envs["x-plan"] = liveEnv{CanAdminsBypass: &bypass}
	return want, got
}

func Test_removalProblems(t *testing.T) {
	t.Parallel()

	t.Run("立ち上げの承認者を外すことちょうどなら0件", func(t *testing.T) {
		t.Parallel()
		want, got := removalInput()
		assert.Empty(t, removalProblems("x", want, got, computeDiff(want, got)))
	})
	edit := func(name string, f func(*liveEnv)) func(*desired, *live) {
		return func(_ *desired, got *live) {
			e := got.Envs[name]
			f(&e)
			got.Envs[name] = e
		}
	}
	yes := true
	for name, tc := range map[string]struct {
		edit func(*desired, *live)
		msg  string
	}{
		"名指しが残っている":                {func(w *desired, _ *live) { w.BringingUp = &createdDeploy }, "まだ env x を立ち上げ中と名指しています"},
		"承認者が既に無い environment が在る": {edit("x-apply", func(e *liveEnv) { e.Reviewers, e.ReviewerRule = nil, false }), "x-apply: 承認者は既に付いていません"},
		"承認者が所有者でない":               {edit("x-apply", func(e *liveEnv) { e.Reviewers = []liveReviewer{{Type: reviewerTypeUser, ID: 7}} }), "x-apply: 所有者1人の承認者を外すだけの変更ではありません"},
		"承認者が2人居る": {edit("x-apply", func(e *liveEnv) {
			e.Reviewers = append(slices.Clone(e.Reviewers), liveReviewer{Type: reviewerTypeUser, ID: 7})
		}), "x-apply: 所有者1人の承認者を外すだけの変更ではありません"},
		"外す environment に別の変更も起きる":      {edit("x-apply", func(e *liveEnv) { e.CanAdminsBypass = &yes }), "管理者による保護の迂回が有効です"},
		"常設の承認者を持つ environment に変更が起きる": {edit("x-ops-apply", func(e *liveEnv) { e.CanAdminsBypass = &yes }), "x-ops-apply: 承認者を外すほかの変更が起きます"},
		"ほかの environment に変更が起きる":       {edit("x-plan", func(e *liveEnv) { e.CanAdminsBypass = &yes }), "x-plan: 承認者を外すほかの変更が起きます"},
		"外す environment の宣言が無い": {func(w *desired, _ *live) {
			w.Envs = slices.DeleteFunc(w.Envs, func(e desiredEnv) bool { return e.Name == "x-apply" })
		}, "x-apply: 宣言がありません"},
	} {
		t.Run(name+"なら、それを1件返す", func(t *testing.T) {
			t.Parallel()
			want, got := removalInput()
			tc.edit(&want, &got)
			p := removalProblems("x", want, got, computeDiff(want, got))
			require.Len(t, p, 1)
			assert.Contains(t, p[0], tc.msg)
		})
	}
	t.Run("ruleset がずれていれば、それを返す", func(t *testing.T) {
		t.Parallel()
		want, got := removalInput()
		d := computeDiff(want, got)
		d.Rulesets = []rulesetDiff{{Name: "main", Findings: []string{"ずれ"}}}
		assert.Equal(t, []string{"ruleset main: ずれ"}, removalProblems("x", want, got, d))
	})
	t.Run("適用がもう済んでいれば、常設の承認者を持たない environment をすべて返す", func(t *testing.T) {
		t.Parallel()
		want, got := removalInput()
		for _, e := range want.Envs {
			if !e.Reviewers {
				got.Envs[e.Name] = got.Envs["x-plan"]
			}
		}
		assert.Len(t, removalProblems("x", want, got, computeDiff(want, got)), len(bringup.ApproverEnvironments("x"))-1)
	})
}

func Test_changeOf(t *testing.T) {
	t.Parallel()

	assert.Empty(t, changeOf(envDiff{Name: "x"}))
	assert.Equal(t, "甲、乙", changeOf(envDiff{Findings: []string{"甲", "乙"}}))
	assert.Equal(t, "甲、デプロイブランチのパターンを足します", changeOf(envDiff{Findings: []string{"甲"}, Withheld: true}))
}

func Test_dropsOwnerOnly(t *testing.T) {
	t.Parallel()

	_, l := removalInput()
	got := l.Envs["x-apply"]
	drop := envDiff{Put: true, Findings: diffReviewers(false, got, 42)}
	assert.True(t, dropsOwnerOnly(drop, got, 42))
	assert.False(t, dropsOwnerOnly(drop, got, 7), "所有者が違う")
	withheld := drop
	withheld.Withheld = true
	assert.False(t, dropsOwnerOnly(withheld, got, 42), "パターンも足す")
	more := drop
	more.Findings = append(slices.Clone(drop.Findings), "ほか")
	assert.False(t, dropsOwnerOnly(more, got, 42), "ほかの変更も在る")
}

func Test_rulesetFindings(t *testing.T) {
	t.Parallel()

	assert.Empty(t, rulesetFindings(diff{Rulesets: []rulesetDiff{{Name: "a"}}}))
	assert.Equal(t, []string{"ruleset a: 甲", "ruleset a: 乙", "ruleset b: 丙"},
		rulesetFindings(diff{Rulesets: []rulesetDiff{{Name: "a", Findings: []string{"甲", "乙"}}, {Name: "b", Findings: []string{"丙"}}}}))
}

func Test_readProof(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, r *removable, later map[string]fakeResponse) (applyProof, []string, error) {
		t.Helper()
		f, c := newFakeGitHub(t, r.routes)
		maps.Copy(f.later, later)
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		return readProof(a, createdDeploy, removableFile, &bytes.Buffer{})
	}
	t.Run("昇格の apply で両方の root が成功していれば、満たさない条件は0件", func(t *testing.T) {
		t.Parallel()
		p, problems, err := read(t, newRemovable(t, stageBefore), nil)
		require.NoError(t, err)
		assert.Empty(t, problems)
		assert.Equal(t, applyProof{state: proofFound, run: 2, attempt: 1}, p)
	})
	t.Run("作成の run で成功していても、昇格の証拠にはしない", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.jobs(t, 1, 1, "success", "success")
		r.jobs(t, 2, 1, "failure", "failure")
		p, _, err := read(t, r, nil)
		require.NoError(t, err)
		assert.Equal(t, proofMissing, p.state)
	})
	for name, tc := range map[string]struct {
		edit func(*removable)
		msg  string
	}{
		"どの更新にも当たらない run が在る": {func(r *removable) {
			stray := removableRun(3, 2, "b")
			stray.Event = "workflow_dispatch"
			r.runs = append(r.runs, stray)
		}, errStrayRuns.Error()},
		"作成の run が残っていない":   {func(r *removable) { r.runs = r.runs[1:] }, errNoCreationRun.Error()},
		"作成の run が承認を待っている": {func(r *removable) { r.runs[0].Status, r.runs[0].Conclusion = "waiting", "" }, "run 1（" + applyFile + "）が終わっていません（waiting）"},
	} {
		t.Run(name+"なら、満たさない条件として返す", func(t *testing.T) {
			t.Parallel()
			r := newRemovable(t, stageBefore)
			tc.edit(r)
			r.sync(t)
			p, problems, err := read(t, r, nil)
			require.NoError(t, err)
			require.Len(t, problems, 1)
			assert.Contains(t, problems[0], tc.msg)
			assert.Equal(t, proofFound, p.state)
		})
	}
	t.Run("確かめの間に run の attempt が増えれば errRunsMoved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		moved := slices.Clone(r.runs)
		moved[1].RunAttempt, moved[1].Status, moved[1].Conclusion = 2, "in_progress", ""
		later := removableRuns(t, moved)
		later[jobsPath(2, 2)] = fakeResponse{status: http.StatusInternalServerError}
		_, _, err := read(t, r, later)
		require.ErrorIs(t, err, errRunsMoved)
	})
	t.Run("確かめの間にブランチが作り直されれば errRunsMoved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		gone, again := lifeAct(2, ghactions.ActivityDeletion, "b", "0"), lifeAct(3, ghactions.ActivityCreation, "0", "a")
		gone.Ref, again.Ref = "refs/heads/main", "refs/heads/main"
		_, _, err := read(t, r, map[string]fakeResponse{createdActivity: ok(mustJSON(t, append(slices.Clone(r.acts), gone, again)))})
		require.ErrorIs(t, err, errRunsMoved)
	})
	t.Run("ブランチが無ければ errNoBranchRecord", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.routes[createdActivity] = ok(`[]`)
		_, _, err := read(t, r, nil)
		require.ErrorIs(t, err, errNoBranchRecord)
	})
}

func Test_readBranchState(t *testing.T) {
	t.Parallel()

	r := newRemovable(t, stageBefore)
	_, c := newFakeGitHub(t, r.routes)
	a, err := newPromotionAPI(c, repo)
	require.NoError(t, err)
	s, err := readBranchState(a, "main")
	require.NoError(t, err)
	assert.Equal(t, r.acts[0].ID, s.life.created.ID)
	assert.Len(t, s.life.updates, 1)
	assert.Equal(t, []int64{1, 2}, runIDs(s.runs))
}

func Test_branchState_same(t *testing.T) {
	t.Parallel()

	base := func() branchState {
		return branchState{
			life: branchLife{created: lifeAct(0, ghactions.ActivityCreation, "0", "a"), updates: []ghactions.Activity{lifeAct(1, ghactions.ActivityMerge, "a", "b")}},
			runs: []ghactions.Run{removableRun(1, 0, "a"), removableRun(2, 1, "b")},
		}
	}
	t.Run("run の並びが違うだけなら同じ", func(t *testing.T) {
		t.Parallel()
		o := base()
		slices.Reverse(o.runs)
		assert.True(t, base().same(o))
	})
	for name, edit := range map[string]func(*branchState){
		"作成の記録":         func(s *branchState) { s.life.created.ID = 9 },
		"更新の記録":         func(s *branchState) { s.life.updates = nil },
		"run の件数":       func(s *branchState) { s.runs = s.runs[:1] },
		"run の ID":      func(s *branchState) { s.runs[1].ID = 9 },
		"run の attempt": func(s *branchState) { s.runs[1].RunAttempt = 2 },
		"run の状態":       func(s *branchState) { s.runs[1].Status = "queued" },
		"run の結果":       func(s *branchState) { s.runs[1].Conclusion = "failure" },
	} {
		t.Run(name+"が違えば同じでない", func(t *testing.T) {
			t.Parallel()
			o := base()
			edit(&o)
			assert.False(t, base().same(o))
		})
	}
}

// jobsAPI は、r の経路の job を読む API を返します。
func jobsAPI(t *testing.T, r *removable) ghactions.API {
	t.Helper()
	_, c := newFakeGitHub(t, r.routes)
	a, err := newPromotionAPI(c, repo)
	require.NoError(t, err)
	return a
}

func Test_proveApply(t *testing.T) {
	t.Parallel()

	promoted := []ghactions.Run{removableRun(2, 1, "b"), removableRun(3, 2, "c")}
	t.Run("新しい昇格の apply が失敗していても、前の昇格の成功を証拠にする", func(t *testing.T) {
		t.Parallel()
		r := &removable{routes: map[string]fakeResponse{}}
		r.jobs(t, 2, 1, "success", "success")
		r.jobs(t, 3, 1, "success", "failure")
		p, err := proveApply(jobsAPI(t, r), "x", promoted, removableFile)
		require.NoError(t, err)
		assert.Equal(t, applyProof{state: proofFound, run: 2, attempt: 1}, p)
	})
	t.Run("別々の昇格で root が1つずつ成功しただけなら、証拠は無い", func(t *testing.T) {
		t.Parallel()
		r := &removable{routes: map[string]fakeResponse{}}
		r.jobs(t, 2, 1, "failure", "success")
		r.jobs(t, 3, 1, "success", "failure")
		p, err := proveApply(jobsAPI(t, r), "x", promoted, removableFile)
		require.NoError(t, err)
		assert.Equal(t, applyProof{}, p)
	})
	t.Run("昇格の run が無ければ、証拠は無い", func(t *testing.T) {
		t.Parallel()
		p, err := proveApply(jobsAPI(t, &removable{}), "x", nil, removableFile)
		require.NoError(t, err)
		assert.Equal(t, applyProof{}, p)
	})
}

func Test_promotedApplies(t *testing.T) {
	t.Parallel()

	other := removableRun(4, 1, "b")
	other.Path = removableOther
	t.Run("その commit の木の apply の workflow の run だけを、新しい順に返す", func(t *testing.T) {
		t.Parallel()
		renamed := removableRun(5, 3, "d")
		renamed.Path = removableOther
		got, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b"), other, removableRun(3, 2, "c"), renamed}, func(sha string) (string, error) {
			if sha == lifeSHA("d") {
				return removableOther, nil
			}
			return applyFile, nil
		})
		require.NoError(t, err)
		assert.Equal(t, []int64{5, 3, 2}, runIDs(got))
	})
	t.Run("同じ commit の apply の run が2件在れば ErrManyApplies", func(t *testing.T) {
		t.Parallel()
		_, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b"), removableRun(3, 2, "b")}, removableFile)
		require.ErrorIs(t, err, ghactions.ErrManyApplies)
	})
	t.Run("commit の木の workflow を読めなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()
		broken := xerrors.New("読めない")
		_, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b")}, func(string) (string, error) { return "", broken })
		require.ErrorIs(t, err, broken)
	})
}

func Test_proveRun(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		attempts [][2]string
		status   string
		want     applyProof
	}{
		"最新の attempt で両方が成功":           {[][2]string{{"failure", "skipped"}, {"success", "success"}}, runCompleted, applyProof{proofFound, 2, 2}},
		"前の attempt で両方が成功し、最新が失敗":     {[][2]string{{"success", "success"}, {"failure", "skipped"}}, runCompleted, applyProof{proofFound, 2, 1}},
		"root が別々の attempt で成功":        {[][2]string{{"success", "failure"}, {"", "success"}}, runCompleted, applyProof{proofSplit, 2, 0}},
		"identity だけが成功":               {[][2]string{{"success", "failure"}}, runCompleted, applyProof{}},
		"workload の job が無い":           {[][2]string{{"success", ""}}, runCompleted, applyProof{}},
		"最新の attempt が終わっておらず、前で両方が成功": {[][2]string{{"success", "success"}, {"success", "success"}}, "in_progress", applyProof{proofFound, 2, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := &removable{routes: map[string]fakeResponse{}}
			for i, at := range tc.attempts {
				r.jobs(t, 2, i+1, at[0], at[1])
			}
			run := removableRun(2, 1, "b")
			run.RunAttempt, run.Status = len(tc.attempts), tc.status
			got, err := proveRun(jobsAPI(t, r), "x", run)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	t.Run("job を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := proveRun(jobsAPI(t, &removable{}), "x", removableRun(2, 1, "b"))
		require.Error(t, err)
	})
}
