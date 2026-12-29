package main

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/bringup"
	"scripts/lib/cientry"
	"scripts/lib/ghactions"
)

const (
	removableIdentity = "apply"
	removableWorkload = "apply-workload"
	removableOther    = ".github/workflows/other.yaml"
	removableTip      = "GET /repos/o/r/git/ref/heads/main"
)

// removable は、env x の立ち上げの承認者を外せる木と GitHub の実態。run 1 がブランチの作成、run 2 が昇格の merge のもので、run 2 の
// attempt 1 で両方の root の apply が成功している。どちらの commit も root の git に在り、デフォルトブランチの先頭は手元の木と同じである。
type removable struct {
	root   string
	routes map[string]fakeResponse
	acts   []ghactions.Activity
	runs   []ghactions.Run
}

func newRemovable(t *testing.T, stage string) *removable {
	t.Helper()
	root := writeStandupTree(t)
	created := commitTree(t, root)
	if stage == stageApply {
		writeFile(t, root, environmentsFile, environmentsFixture)
	} else {
		writeFile(t, root, "env/x/main.tf", "locals {\n}\n")
	}
	r := &removable{root: root, routes: standupEnvs(t)}
	r.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
	r.routes["GET /repos/o/r"] = ok(`{"default_branch": "release/v1", "visibility": "public", "owner": {"id": 42, "type": "User"}}`)
	r.acts = []ghactions.Activity{lifeAct(0, ghactions.ActivityCreation, "0", "a"), lifeAct(1, ghactions.ActivityMerge, "a", "b")}
	for i := range r.acts {
		r.acts[i].Ref = "refs/heads/main"
	}
	r.acts[0].After, r.acts[1].Before = created, created
	r.runs = []ghactions.Run{removableRun(1, 0, "a"), removableRun(2, 1, "b")}
	r.runs[0].HeadSHA = created
	r.promote(t, commitTree(t, root))
	r.jobs(t, 2, 1, "success", "success")
	r.sync(t)
	return r
}

// promote は、昇格の commit とデフォルトブランチの先頭を sha にします。
func (r *removable) promote(t *testing.T, sha string) {
	t.Helper()
	r.acts[1].After, r.runs[1].HeadSHA = sha, sha
	r.routes[standupTip] = ok(`{"object": {"sha": "` + sha + `", "type": "commit"}}`)
}

func removableRun(id int64, minute int, sha string) ghactions.Run {
	run := lifeRun(id, minute, sha)
	run.HeadBranch, run.Path, run.Status, run.Conclusion = "main", applyFile, runCompleted, "success"
	return run
}

func jobsPath(run int64, attempt int) string {
	return fmt.Sprintf("GET /repos/o/r/actions/runs/%d/attempts/%d/jobs?per_page=100", run, attempt)
}

// jobs は、結果が空の root の job を応答に含めません。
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
		createdRuns:     ok(mustJSON(t, map[string]any{"total_count": len(runs), "workflow_runs": append([]ghactions.Run{}, runs...)})),
	}
}

func (r *removable) sync(t *testing.T) {
	t.Helper()
	r.routes[createdActivity] = ok(mustJSON(t, r.acts))
	r.routes[removableTip] = ok(`{"object": {"sha": "` + r.acts[len(r.acts)-1].After + `", "type": "commit"}}`)
	maps.Copy(r.routes, removableRuns(t, r.runs))
}

func removableEntry(string) (applyEntry, error) {
	return applyEntry{file: applyFile, jobs: map[cientry.Root][]string{cientry.RootIdentity: {removableIdentity}, cientry.RootWorkload: {removableWorkload}},
		reported: map[string]int{removableIdentity: 1, removableWorkload: 1}}, nil
}

// split は、両方の root の成功を、run 2 の別々の attempt に分けます。
func (r *removable) split(t *testing.T) {
	t.Helper()
	r.runs[1].RunAttempt = 2
	r.jobs(t, 2, 1, "success", "failure")
	r.jobs(t, 2, 2, "", "success")
	r.sync(t)
}

// check は、later を2回目からの応答にします。
func (r *removable) check(t *testing.T, stage string, later map[string]fakeResponse) (string, error) {
	t.Helper()
	f, c := newFakeGitHub(t, r.routes)
	maps.Copy(f.later, later)
	var out bytes.Buffer
	err := checkRemovable(context.Background(), r.root, c, repo, createdDeploy, stage, &out)
	assert.Empty(t, f.writes())
	assert.Contains(t, out.String(), "段 "+stage+": env x")
	assert.Contains(t, out.String(), "role が AWS に無いことを、所有者が別に確かめてください")
	return out.String(), err
}

// assertUnread は、外せるとも外せないとも決められないとも言わずに失敗したことを求めます。
func assertUnread(t *testing.T, out string, err error) {
	t.Helper()
	require.Error(t, err)
	require.NotErrorIs(t, err, errNotRemovable)
	require.NotErrorIs(t, err, errUndecided)
	assert.NotContains(t, out, "✅ repo-settings: 段")
}

func Test_checkRemovable(t *testing.T) {
	t.Parallel()

	stages := []string{stageBefore, stageApply}
	for _, stage := range stages {
		t.Run("段 "+stage+" の条件をすべて満たせば、証拠の run と attempt を名指して成功する", func(t *testing.T) {
			t.Parallel()
			out, err := newRemovable(t, stage).check(t, stage, nil)
			require.NoError(t, err)
			assert.Contains(t, out, "✅ repo-settings: 段 "+stage+": env x は、昇格の run 2 の attempt 1")
			assert.NotContains(t, out, "❌")
		})
		t.Run("段 "+stage+" は、main の ruleset の承認者数だけが宣言より少なくても成功する", func(t *testing.T) {
			t.Parallel()
			r := newRemovable(t, stage)
			r.routes["GET /repos/o/r/rulesets/9"] = ok(liveBody(t, mustReplace(t, mainFixture, `"required_approving_review_count": 1`, `"required_approving_review_count": 0`), 9))
			_, err := r.check(t, stage, nil)
			require.NoError(t, err)
		})
		t.Run("段 "+stage+" で両方の root が別々の attempt でしか成功していなければ errUndecided", func(t *testing.T) {
			t.Parallel()
			r := newRemovable(t, stage)
			r.split(t)
			out, err := r.check(t, stage, nil)
			require.ErrorIs(t, err, errUndecided)
			require.NotErrorIs(t, err, errNotRemovable)
			assert.Contains(t, out, "❌ 自動では決められません: run 2 ")
			assert.NotContains(t, out, "✅ repo-settings: 段")
		})
	}
	for name, tc := range map[string]struct {
		edit func(*testing.T, *removable)
		msg  string
	}{
		"手で起動した run が残っている": {func(_ *testing.T, r *removable) {
			stray := removableRun(3, 2, "b")
			stray.HeadSHA, stray.Event = r.runs[1].HeadSHA, "workflow_dispatch"
			r.runs = append(r.runs, stray)
		}, errStrayRuns.Error()},
		"作成の run が残っていない":       {func(_ *testing.T, r *removable) { r.runs = r.runs[1:] }, errNoCreationRun.Error()},
		"終わっていない run が在る":       {func(_ *testing.T, r *removable) { r.runs[0].Status, r.runs[0].Conclusion = "waiting", "" }, "run 1（" + applyFile + "）が終わっていません"},
		"昇格の attempt の job が0件": {func(t *testing.T, r *removable) { t.Helper(); r.jobs(t, 2, 1, "", "") }, "両方の root が成功したものがありません"},
	} {
		t.Run("設定が合っていても、"+name+"なら errNotRemovable", func(t *testing.T) {
			t.Parallel()
			r := newRemovable(t, stageBefore)
			tc.edit(t, r)
			r.sync(t)
			out, err := r.check(t, stageBefore, nil)
			require.ErrorIs(t, err, errNotRemovable)
			require.ErrorContains(t, err, ": 1 件")
			assert.Contains(t, out, tc.msg)
		})
	}
	t.Run("ブランチが在っても run が0件なら errNotRemovable", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.runs = nil
		r.sync(t)
		_, err := r.check(t, stageBefore, nil)
		require.ErrorIs(t, err, errNotRemovable)
	})
	t.Run("設定と run の両方に満たさないものが在れば、すべてを出して errNotRemovable", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		writeFile(t, r.root, environmentsFile, environmentsFixture)
		r.runs = r.runs[1:]
		r.sync(t)
		out, err := r.check(t, stageBefore, nil)
		require.ErrorIs(t, err, errNotRemovable)
		assert.Contains(t, out, "立ち上げ中と名指していません")
		assert.Contains(t, out, errNoCreationRun.Error())
	})
	t.Run("名指しが残る木を apply の段で、外した木を before の段で確かめると errNotRemovable", func(t *testing.T) {
		t.Parallel()
		_, err := newRemovable(t, stageBefore).check(t, stageApply, nil)
		require.ErrorIs(t, err, errNotRemovable)
		_, err = newRemovable(t, stageApply).check(t, stageBefore, nil)
		require.ErrorIs(t, err, errNotRemovable)
	})
	for _, stage := range stages {
		for name, tc := range map[string]struct {
			key  string
			want error
		}{
			"ruleset の一覧": {rulesetListPath(1), errHTTP}, "environment の一覧": {envListPath(1), errHTTP}, "パターン": {policyPath("x-apply", 1), errHTTP},
			"所有者": {"GET /repos/o/r", errHTTP}, "更新の記録": {createdActivity, ghactions.ErrAPI}, "run の件数": {createdRunCount, ghactions.ErrAPI},
			"run の一覧": {createdRuns, ghactions.ErrAPI}, "ブランチの先頭": {removableTip, ghactions.ErrAPI}, "job の一覧": {jobsPath(2, 1), ghactions.ErrAPI},
		} {
			t.Run("段 "+stage+" で"+name+"の要求が失敗すれば、判定しない", func(t *testing.T) {
				t.Parallel()
				r := newRemovable(t, stage)
				r.routes[tc.key] = fakeResponse{status: http.StatusInternalServerError, body: `{}`}
				out, err := r.check(t, stage, nil)
				assertUnread(t, out, err)
				require.ErrorIs(t, err, tc.want)
			})
			t.Run("段 "+stage+" で"+name+"の応答が壊れていれば、判定しない", func(t *testing.T) {
				t.Parallel()
				r := newRemovable(t, stage)
				r.routes[tc.key] = ok(`{`)
				out, err := r.check(t, stage, nil)
				assertUnread(t, out, err)
			})
		}
	}
	for name, edit := range map[string]func(*testing.T, *removable){
		"run の件数と一覧": func(_ *testing.T, r *removable) { r.routes[createdRunCount] = ok(`{"total_count": 3}`) },
		"job の件数と一覧": func(t *testing.T, r *removable) {
			t.Helper()
			r.routes[jobsPath(2, 1)] = ok(mustReplace(t, r.routes[jobsPath(2, 1)].body, `"total_count":2`, `"total_count":3`))
		},
		"environment の件数と一覧": func(t *testing.T, r *removable) {
			t.Helper()
			r.routes[envListPath(1)] = ok(mustReplace(t, r.routes[envListPath(1)].body, `"total_count": 10`, `"total_count": 11`))
		},
		"パターンの件数と一覧": func(t *testing.T, r *removable) {
			t.Helper()
			r.routes[policyPath("x-apply", 1)] = ok(mustReplace(t, deployPolicies, `"total_count": 1`, `"total_count": 2`))
		},
	} {
		t.Run(name+"が違えば、判定しない", func(t *testing.T) {
			t.Parallel()
			r := newRemovable(t, stageBefore)
			edit(t, r)
			out, err := r.check(t, stageBefore, nil)
			assertUnread(t, out, err)
		})
	}
	t.Run("昇格の commit が手元に無ければ errSourceGit", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.promote(t, absentCommit)
		r.sync(t)
		out, err := r.check(t, stageBefore, nil)
		assertUnread(t, out, err)
		require.ErrorIs(t, err, errSourceGit)
	})
	t.Run("昇格の commit に apply の workflow が無ければ errTrigger", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		gitT(t, r.root, "rm", "-q", "--cached", applyFile)
		gitT(t, r.root, "commit", "-q", "-m", "drop")
		r.promote(t, gitT(t, r.root, "rev-parse", "HEAD"))
		r.sync(t)
		out, err := r.check(t, stageBefore, nil)
		assertUnread(t, out, err)
		require.ErrorIs(t, err, errTrigger)
	})
	t.Run("確かめの間に run が再実行されれば errStateMoved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		moved := slices.Clone(r.runs)
		moved[1].RunAttempt, moved[1].Status, moved[1].Conclusion = 2, "waiting", ""
		out, err := r.check(t, stageBefore, removableRuns(t, moved))
		assertUnread(t, out, err)
		require.ErrorIs(t, err, errStateMoved)
	})
	t.Run("確かめの間にブランチが作り直されれば errStateMoved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		gone, again := lifeAct(2, ghactions.ActivityDeletion, "b", "0"), lifeAct(3, ghactions.ActivityCreation, "0", "a")
		gone.Ref, again.Ref = "refs/heads/main", "refs/heads/main"
		gone.Before, again.After = r.acts[1].After, r.acts[1].After
		out, err := r.check(t, stageBefore, map[string]fakeResponse{createdActivity: ok(mustJSON(t, append(slices.Clone(r.acts), gone, again)))})
		assertUnread(t, out, err)
		require.ErrorIs(t, err, errStateMoved)
	})
	t.Run("run を読み直すのは、設定を読み直した後", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		f, c := newFakeGitHub(t, r.routes)
		require.NoError(t, checkRemovable(context.Background(), r.root, c, repo, createdDeploy, stageBefore, &bytes.Buffer{}))
		last := func(key string) int {
			at := -1
			for i, q := range f.requests {
				if q.method+" "+q.target == key {
					at = i
				}
			}
			return at
		}
		assert.Greater(t, last(createdRuns), last(envListPath(1)))
	})
	t.Run("ブランチの記録が無ければ errNoBranchRecord", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.routes[createdActivity] = ok(`[]`)
		out, err := r.check(t, stageBefore, nil)
		assertUnread(t, out, err)
		require.ErrorIs(t, err, errNoBranchRecord)
	})
	t.Run("証拠を読む間に設定が変われば errStateMoved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageApply)
		moved := mustReplace(t, deployPolicies, `"name": "main"`, `"name": "other"`)
		out, err := r.check(t, stageApply, map[string]fakeResponse{policyPath("x-apply", 1): ok(moved)})
		assertUnread(t, out, err)
		require.ErrorIs(t, err, errStateMoved)
	})
	for name, tc := range map[string]struct {
		key  string
		want error
	}{
		"設定": {envListPath(1), errHTTP}, "更新の記録": {createdActivity, ghactions.ErrAPI}, "run の一覧": {createdRuns, ghactions.ErrAPI}, "ブランチの先頭": {removableTip, ghactions.ErrAPI},
	} {
		t.Run("証拠を得た後の"+name+"の読み直しだけが失敗しても、判定しない", func(t *testing.T) {
			t.Parallel()
			out, err := newRemovable(t, stageBefore).check(t, stageBefore, map[string]fakeResponse{tc.key: {status: http.StatusInternalServerError, body: `{}`}})
			assertUnread(t, out, err)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func Test_reportRemovable(t *testing.T) {
	t.Parallel()

	report := func(problems []string, p applyProof) (string, error) {
		var out bytes.Buffer
		err := reportRemovable(problems, p, repo, "x", stageBefore, &out)
		return out.String(), err
	}
	split := applyProof{state: proofSplit, run: 2}
	t.Run("満たさない条件が無く、証拠が在れば成功する", func(t *testing.T) {
		t.Parallel()
		out, err := report(nil, applyProof{state: proofFound, run: 2, attempt: 3})
		require.NoError(t, err)
		assert.Contains(t, out, "run 2 の attempt 3")
	})
	t.Run("証拠が無ければ、それも条件に数える", func(t *testing.T) {
		t.Parallel()
		out, err := report([]string{"甲"}, applyProof{})
		require.ErrorIs(t, err, errNotRemovable)
		require.ErrorContains(t, err, ": 2 件")
		assert.Contains(t, out, "❌ 甲\n")
		assert.Contains(t, out, "両方の root が成功したものがありません")
	})
	t.Run("決められないだけなら errUndecided で、run の URL と次にすることを出す", func(t *testing.T) {
		t.Parallel()
		out, err := report(nil, split)
		require.ErrorIs(t, err, errUndecided)
		assert.Contains(t, out, "すべての job を再実行し")
		assert.Contains(t, out, "https://github.com/o/r/actions/runs/2\n")
	})
	t.Run("満たさない条件も在れば、両方を出して errNotRemovable", func(t *testing.T) {
		t.Parallel()
		out, err := report([]string{"甲"}, split)
		require.ErrorIs(t, err, errNotRemovable)
		require.NotErrorIs(t, err, errUndecided)
		assert.Contains(t, out, "❌ 甲\n")
		assert.Contains(t, out, "自動では決められません")
	})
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
	t.Run("名指しを手元でだけ外した木は、apply の段で、merge していないことだけを返す", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		writeFile(t, r.root, environmentsFile, environmentsFixture)
		p, err := read(t, r, stageApply)
		require.NoError(t, err)
		require.Len(t, p, 1)
		assert.Contains(t, p[0], "手元の "+environmentsFile+" が、release/v1 の先頭")
	})
	t.Run("待機時間の規則に値が無ければ errUnobserved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageApply)
		r.routes[envListPath(1)] = ok(mustReplace(t, r.routes[envListPath(1)].body, `{"name": "x-plan", "protection_rules": []`, `{"name": "x-plan", "protection_rules": [{"type": "wait_timer"}]`))
		_, err := read(t, r, stageApply)
		require.ErrorIs(t, err, errUnobserved)
	})
	t.Run("ruleset の迂回の欄を観測できなければ errUnobserved", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		key := "GET /repos/o/r/rulesets/9"
		r.routes[key] = ok(mustReplace(t, r.routes[key].body, `"bypass_actors"`, `"unread"`))
		_, err := read(t, r, stageBefore)
		require.ErrorIs(t, err, errUnobserved)
	})
}

func Test_unmergedProblems(t *testing.T) {
	t.Parallel()

	src := func(r *removable) createSource { return createSource{line: "release/v1", sha: r.runs[1].HeadSHA} }
	t.Run("手元が先頭と同じなら0件", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageApply)
		p, err := unmergedProblems(realGit.run, r.root, src(r))
		require.NoError(t, err)
		assert.Empty(t, p)
	})
	t.Run("適用が読む宣言のうち、違うものをすべて返す", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageApply)
		writeFile(t, r.root, environmentsFile, environmentsFixture+"\n")
		writeFile(t, r.root, branchesFile, branchesFixture+"\n")
		p, err := unmergedProblems(realGit.run, r.root, src(r))
		require.NoError(t, err)
		require.Len(t, p, 2)
		assert.Contains(t, p[0], branchesFile)
		assert.Contains(t, p[1], environmentsFile)
	})
	t.Run("先頭の commit が手元に無ければ errSourceGit", func(t *testing.T) {
		t.Parallel()
		_, err := unmergedProblems(realGit.run, newRemovable(t, stageApply).root, createSource{line: "release/v1", sha: absentCommit})
		require.ErrorIs(t, err, errSourceGit)
	})
	t.Run("手元の宣言を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageApply)
		require.NoError(t, os.Remove(filepath.Join(r.root, branchesFile)))
		_, err := unmergedProblems(realGit.run, r.root, src(r))
		require.ErrorIs(t, err, os.ErrNotExist)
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
	t.Run("所有者を読めなければ errHTTP", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, nil)
		_, err := knownOwner(context.Background(), c, repo, 0)
		require.ErrorIs(t, err, errHTTP)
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
		"名指しが無い":                {"x", desired{}, diff{}, "env x を立ち上げ中と名指していません"},
		"別の env を名指している":        {"y", naming, diff{}, "env y を立ち上げ中と名指していません"},
		"ruleset がずれている":        {"x", naming, diff{Rulesets: []rulesetDiff{{Name: "main", Findings: []string{"ずれ"}}}}, "ruleset main: ずれ"},
		"余分なパターンが在る":            {"x", naming, diff{Envs: []envDiff{{Name: "x-apply", RemovePatterns: []int64{9}, Findings: []string{"余分"}}}}, "x-apply: 余分"},
		"宣言に無い ruleset が在る":     {"x", naming, diff{UndeclaredRulesets: []string{"old"}}, "ruleset old: 宣言に無い"},
		"宣言に無い environment が在る": {"x", naming, diff{Extra: []string{"old"}}, "environment old: 宣言に無い"},
		"デプロイブランチをまだ許していない":     {"x", naming, diff{Envs: []envDiff{{Name: "x-plan", Withheld: true}}}, "x-plan: デプロイブランチをまだ許していません"},
	} {
		t.Run(name+"なら、それを1件返す", func(t *testing.T) {
			t.Parallel()
			got := declaredProblems(tc.env, tc.want, tc.d)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], tc.msg)
		})
	}
}

// removalInput は、env の立ち上げの承認者を外すことちょうどになる、宣言と実態。
func removalInput(env string) (desired, live) {
	bypass := false
	owner := liveEnv{CanAdminsBypass: &bypass, ReviewerRule: true, Reviewers: []liveReviewer{{Type: reviewerTypeUser, ID: 42}}, PreventSelfReview: &bypass}
	want, got := desired{OwnerID: 42}, live{Envs: map[string]liveEnv{}}
	for _, n := range bringup.ApproverEnvironments(env) {
		want.Envs = append(want.Envs, desiredEnv{Name: n, Reviewers: n == "x-ops-apply"})
		got.Envs[n] = owner
	}
	want.Envs = append(want.Envs, desiredEnv{Name: env + "-plan"})
	got.Envs[env+"-plan"] = liveEnv{CanAdminsBypass: &bypass}
	return want, got
}

func Test_removalProblems(t *testing.T) {
	t.Parallel()

	t.Run("立ち上げの承認者を外すことちょうどなら0件", func(t *testing.T) {
		t.Parallel()
		want, got := removalInput("x")
		assert.Empty(t, removalProblems("x", want, got, computeDiff(want, got)))
	})
	t.Run("デプロイブランチへの merge が承認の env では、ops-apply の承認者も外す側に数える", func(t *testing.T) {
		t.Parallel()
		want, got := removalInput("dev")
		assert.Empty(t, removalProblems("dev", want, got, computeDiff(want, got)))
		e := got.Envs["dev-ops-apply"]
		e.Reviewers, e.ReviewerRule = nil, false
		got.Envs["dev-ops-apply"] = e
		assert.Equal(t, []string{"environment dev-ops-apply: 承認者は既に付いていません"}, removalProblems("dev", want, got, computeDiff(want, got)))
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
		"外す environment に別の変更も起きる": {edit("x-apply", func(e *liveEnv) { e.CanAdminsBypass = &yes }), "管理者による保護の迂回が有効です"},
		"外す environment のパターンも変わる": {func(w *desired, g *live) {
			i := slices.IndexFunc(w.Envs, func(e desiredEnv) bool { return e.Name == "x-apply" })
			w.Envs[i].Patterns = []string{"main"}
			e := g.Envs["x-apply"]
			policy := customOnly
			e.Policy, e.Patterns = &policy, map[string]int64{"main": 1, "other": 2}
			g.Envs["x-apply"] = e
		}, "宣言に無いパターン other があります"},
		"常設の承認者を持つ environment に変更が起きる": {edit("x-ops-apply", func(e *liveEnv) { e.CanAdminsBypass = &yes }), "x-ops-apply: 承認者を外すほかの変更が起きます"},
		"ほかの environment に変更が起きる":       {edit("x-plan", func(e *liveEnv) { e.CanAdminsBypass = &yes }), "x-plan: 承認者を外すほかの変更が起きます"},
		"外す environment の宣言が無い": {func(w *desired, _ *live) {
			w.Envs = slices.DeleteFunc(w.Envs, func(e desiredEnv) bool { return e.Name == "x-apply" })
		}, "x-apply: 宣言がありません"},
	} {
		t.Run(name+"なら、それを1件返す", func(t *testing.T) {
			t.Parallel()
			want, got := removalInput("x")
			tc.edit(&want, &got)
			p := removalProblems("x", want, got, computeDiff(want, got))
			require.Len(t, p, 1)
			assert.Contains(t, p[0], tc.msg)
		})
	}
	t.Run("ruleset がずれていれば、それを返す", func(t *testing.T) {
		t.Parallel()
		want, got := removalInput("x")
		d := computeDiff(want, got)
		d.Rulesets = []rulesetDiff{{Name: "main", Findings: []string{"ずれ"}}}
		assert.Equal(t, []string{"ruleset main: ずれ"}, removalProblems("x", want, got, d))
	})
	t.Run("適用がもう済んでいれば、常設の承認者を持たない environment をすべて返す", func(t *testing.T) {
		t.Parallel()
		want, got := removalInput("x")
		for _, e := range want.Envs {
			if !e.Reviewers {
				got.Envs[e.Name] = got.Envs["x-plan"]
			}
		}
		var wanted []string
		for _, n := range bringup.ApproverEnvironments("x") {
			if n != "x-ops-apply" {
				wanted = append(wanted, "environment "+n+": 承認者は既に付いていません")
			}
		}
		assert.Equal(t, wanted, removalProblems("x", want, got, computeDiff(want, got)))
	})
}

func Test_changeOf(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		e    envDiff
		want string
	}{
		"変更が無ければ空":       {envDiff{Name: "x"}, ""},
		"所見をつなぐ":         {envDiff{Findings: []string{"甲", "乙"}}, "甲、乙"},
		"保留のパターンも変更に数える": {envDiff{Findings: []string{"甲"}, Withheld: true}, "甲、デプロイブランチのパターンを足します"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, changeOf(tc.e))
		})
	}
}

func Test_dropsOwnerOnly(t *testing.T) {
	t.Parallel()

	_, l := removalInput("x")
	got := l.Envs["x-apply"]
	drop := diffReviewers(false, got, 42)
	for name, tc := range map[string]struct {
		e     envDiff
		owner int64
		want  bool
	}{
		"所有者1人を外すだけなら真": {envDiff{Findings: drop}, 42, true},
		"所有者が違えば偽":      {envDiff{Findings: drop}, 7, false},
		"パターンも足すなら偽":    {envDiff{Findings: drop, Withheld: true}, 42, false},
		"ほかの変更も在れば偽":    {envDiff{Findings: append(slices.Clone(drop), "ほか")}, 42, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, dropsOwnerOnly(tc.e, got, tc.owner))
		})
	}
}

func Test_rulesetFindings(t *testing.T) {
	t.Parallel()

	t.Run("所見が無ければ0件", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, rulesetFindings(diff{Rulesets: []rulesetDiff{{Name: "a", Exceptions: []string{"承認者数"}}}}))
	})
	t.Run("ruleset ごとの所見を、名前を付けて返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"ruleset a: 甲", "ruleset a: 乙", "ruleset b: 丙"},
			rulesetFindings(diff{Rulesets: []rulesetDiff{{Name: "a", Findings: []string{"甲", "乙"}}, {Name: "b", Findings: []string{"丙"}}}}))
	})
}

func Test_proofOf(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, r *removable) (applyProof, []string, error) {
		t.Helper()
		a := removableAPI(t, r)
		state, err := readBranchState(a, "main")
		require.NoError(t, err)
		return proofOf(a, repo, createdDeploy, state, removableEntry, &bytes.Buffer{})
	}
	t.Run("昇格の apply で両方の root が成功していれば、満たさない条件は0件", func(t *testing.T) {
		t.Parallel()
		p, problems, err := read(t, newRemovable(t, stageBefore))
		require.NoError(t, err)
		assert.Empty(t, problems)
		assert.Equal(t, applyProof{state: proofFound, run: 2, attempt: 1}, p)
	})
	t.Run("作成の run で成功していても、昇格の証拠にはしない", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.jobs(t, 1, 1, "success", "success")
		r.jobs(t, 2, 1, "failure", "failure")
		p, _, err := read(t, r)
		require.NoError(t, err)
		assert.Equal(t, proofMissing, p.state)
	})
	for name, tc := range map[string]struct {
		edit func(*removable)
		msg  string
	}{
		"どの更新にも当たらない run が在る": {func(r *removable) {
			stray := removableRun(3, 2, "b")
			stray.HeadSHA, stray.Event = r.runs[1].HeadSHA, "workflow_dispatch"
			r.runs = append(r.runs, stray)
		}, errStrayRuns.Error()},
		"作成の run が残っていない":   {func(r *removable) { r.runs = r.runs[1:] }, errNoCreationRun.Error()},
		"作成の run が承認を待っている": {func(r *removable) { r.runs[0].Status, r.runs[0].Conclusion = "waiting", "" }, "run 1（" + applyFile + "）が終わっていません（waiting）。承認者を外すと、承認を待たずに進みえます。承認を待っているなら拒み、走っているなら終わるのを待ってから、打ち直してください: https://github.com/o/r/actions/runs/1"},
	} {
		t.Run(name+"なら、満たさない条件として返す", func(t *testing.T) {
			t.Parallel()
			r := newRemovable(t, stageBefore)
			tc.edit(r)
			r.sync(t)
			p, problems, err := read(t, r)
			require.NoError(t, err)
			require.Len(t, problems, 1)
			assert.Contains(t, problems[0], tc.msg)
			assert.Equal(t, proofFound, p.state)
		})
	}
}

func Test_runURL(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "https://github.com/o/r/actions/runs/7", runURL("o/r", 7))
}

func Test_readBranchState(t *testing.T) {
	t.Parallel()

	t.Run("いまの作成からの記録と run を返す", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		s, err := readBranchState(removableAPI(t, r), "main")
		require.NoError(t, err)
		assert.Equal(t, r.acts[0].ID, s.life.created.ID)
		assert.Len(t, s.life.updates, 1)
		assert.Equal(t, []int64{1, 2}, runIDs(s.runs))
	})
	t.Run("更新の記録の末尾が欠けていれば ErrAPI", func(t *testing.T) {
		t.Parallel()
		r := newRemovable(t, stageBefore)
		r.routes[createdActivity] = ok(mustJSON(t, r.acts[:1]))
		_, err := readBranchState(removableAPI(t, r), "main")
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.ErrorContains(t, err, "いまの先頭")
	})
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

func removableAPI(t *testing.T, r *removable) ghactions.API {
	t.Helper()
	_, c := newFakeGitHub(t, r.routes)
	a, err := newPromotionAPI(c, repo)
	require.NoError(t, err)
	return a
}

func Test_proveApply(t *testing.T) {
	t.Parallel()

	promoted := []ghactions.Run{removableRun(2, 1, "b"), removableRun(3, 2, "c")}
	for name, tc := range map[string]struct {
		older, newer [2]string
		want         applyProof
	}{
		"新しい昇格の apply が失敗していても、前の昇格の成功を証拠にする": {[2]string{"success", "success"}, [2]string{"success", "failure"}, applyProof{proofFound, 2, 1}},
		"別々の昇格で root が1つずつ成功しただけなら、証拠は無い":     {[2]string{"failure", "success"}, [2]string{"success", "failure"}, applyProof{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := &removable{routes: map[string]fakeResponse{}}
			r.jobs(t, 2, 1, tc.older[0], tc.older[1])
			r.jobs(t, 3, 1, tc.newer[0], tc.newer[1])
			p, err := proveApply(removableAPI(t, r), promoted, removableEntry)
			require.NoError(t, err)
			assert.Equal(t, tc.want, p)
		})
	}
	t.Run("昇格の run が無ければ、証拠は無い", func(t *testing.T) {
		t.Parallel()
		p, err := proveApply(removableAPI(t, &removable{}), nil, removableEntry)
		require.NoError(t, err)
		assert.Equal(t, applyProof{}, p)
	})
}

func Test_promotedApplies(t *testing.T) {
	t.Parallel()

	t.Run("その commit の木の apply の workflow の run だけを、新しい順に返す", func(t *testing.T) {
		t.Parallel()
		other, renamed := removableRun(4, 1, "b"), removableRun(5, 3, "d")
		other.Path, renamed.Path = removableOther, removableOther
		got, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b"), other, removableRun(3, 2, "c"), renamed}, func(sha string) (applyEntry, error) {
			e, err := removableEntry(sha)
			if sha == lifeSHA("d") {
				e.file = removableOther
			}
			return e, err
		})
		require.NoError(t, err)
		ids := []int64{}
		for _, p := range got {
			ids = append(ids, p.run.ID)
			assert.Equal(t, []string{removableIdentity, removableWorkload}, p.jobs)
		}
		assert.Equal(t, []int64{5, 3, 2}, ids)
	})
	t.Run("root の job を持たない木の run は除く", func(t *testing.T) {
		t.Parallel()
		got, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b")}, func(string) (applyEntry, error) { return applyEntry{file: applyFile}, nil })
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("1つの root の job が2つ在れば errManyJobs", func(t *testing.T) {
		t.Parallel()
		_, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b")}, func(string) (applyEntry, error) {
			return applyEntry{file: applyFile, jobs: map[cientry.Root][]string{cientry.RootIdentity: {"甲", "乙"}}}, nil
		})
		require.ErrorIs(t, err, errManyJobs)
	})
	t.Run("同じ commit の apply の run が2件在れば ErrManyApplies", func(t *testing.T) {
		t.Parallel()
		_, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b"), removableRun(3, 2, "b")}, removableEntry)
		require.ErrorIs(t, err, ghactions.ErrManyApplies)
	})
	t.Run("commit の木の workflow を読めなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()
		_, err := promotedApplies([]ghactions.Run{removableRun(2, 1, "b")}, func(string) (applyEntry, error) { return applyEntry{}, errSourceGit })
		require.ErrorIs(t, err, errSourceGit)
	})
}

func Test_applyEntry_proofJobs(t *testing.T) {
	t.Parallel()

	t.Run("ほかの job が同じ名前を報告すれば errManyJobs", func(t *testing.T) {
		t.Parallel()
		e, err := removableEntry("")
		require.NoError(t, err)
		e.reported[removableWorkload] = 2
		_, err = e.proofJobs()
		require.ErrorIs(t, err, errManyJobs)
	})

	for name, tc := range map[string]struct {
		identity, workload, want []string
		err                      error
	}{
		"root ごとに1つなら、identity・workload の順に返す": {[]string{"i"}, []string{"w"}, []string{"i", "w"}, nil},
		"workload の job が無ければ nil":             {[]string{"i"}, nil, nil, nil},
		"workload の job が2つなら errManyJobs":     {[]string{"i"}, []string{"w", "v"}, nil, errManyJobs},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := applyEntry{jobs: map[cientry.Root][]string{cientry.RootIdentity: tc.identity, cientry.RootWorkload: tc.workload}}.proofJobs()
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, got)
		})
	}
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
			got, err := proveRun(removableAPI(t, r), promotedApply{run: run, jobs: []string{removableIdentity, removableWorkload}})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	t.Run("run と attempt の job を読めなければ ErrAPI で、問うた先を名指す", func(t *testing.T) {
		t.Parallel()
		_, err := proveRun(removableAPI(t, &removable{}), promotedApply{run: removableRun(2, 1, "b"), jobs: []string{removableIdentity}})
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.ErrorContains(t, err, "/actions/runs/2/attempts/1/jobs")
	})
}
