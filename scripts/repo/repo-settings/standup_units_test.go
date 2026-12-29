package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/cientry"
	"scripts/lib/ghactions"
	"scripts/lib/workflow"
)

const (
	standupRules  = "GET /repos/o/r/rules/branches/main?per_page=100&page=1"
	branchesWith  = `[{"name": "release/v1"}, {"name": "main"}]`
	absentCommit  = "ffffffffffffffffffffffffffffffffffffffff"
	planFinding   = "environment x-plan: 作る前のブランチ main を既に許しています"
	standupBranch = "main"
)

func apiOf(t *testing.T, routes map[string]fakeResponse) ghactions.API {
	t.Helper()
	_, c := newFakeGitHub(t, routes)
	a, err := newPromotionAPI(c, repo)
	require.NoError(t, err)
	return a
}

// wantOf は、s の宣言を読み、承認者の記号を所有者の ID に解いたものを返します。
func wantOf(t *testing.T, s *standup) desired {
	t.Helper()
	want, err := loadDesired(s.root)
	require.NoError(t, err)
	want.OwnerID = 42
	return want
}

func Test_readCreateSource(t *testing.T) {
	t.Parallel()

	t.Run("デフォルトブランチと、その先頭を返す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		got, err := readCreateSource(apiOf(t, s.routes))
		require.NoError(t, err)
		assert.Equal(t, createSource{line: "release/v1", sha: s.sha}, got)
	})

	t.Run("先頭を読めなければ、作る元を返さない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, standupTip)
		got, err := readCreateSource(apiOf(t, s.routes))
		require.ErrorIs(t, err, ghactions.ErrAPI)
		assert.Zero(t, got)
	})
}

func Test_createProblems(t *testing.T) {
	t.Parallel()
	problems := func(t *testing.T, s *standup) ([]string, error) {
		t.Helper()
		_, c := newFakeGitHub(t, s.routes)
		return createProblems(context.Background(), s.root, c, repo, wantOf(t, s), createSource{line: "release/v1", sha: s.sha}, realGit)
	}

	t.Run("条件をすべて満たせば無い", func(t *testing.T) {
		t.Parallel()
		got, err := problems(t, newStandup(t))
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("違う種類の条件を、途中で止めずにすべて挙げる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupBranches] = ok(branchesWith)
		s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		s.routes[standupRules] = ok(`[{"ruleset_id": 77}]`)
		got, err := problems(t, s)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, planFinding, got[0])
		assert.Contains(t, got[1], "既に在ります")
		assert.Contains(t, got[2], "ruleset 77")
	})
}

func Test_treeProblems(t *testing.T) {
	t.Parallel()

	t.Run("木が宣言・名指し・root・job を持てば無い", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		got, err := treeProblems(realGit.run, s.root, s.sha, *wantOf(t, s).BringingUp)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("木の宣言が手元と違えば挙げる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		d := *wantOf(t, s).BringingUp
		d.From = []string{"other/"}
		got, err := treeProblems(realGit.run, s.root, s.sha, d)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "手元と違います")
	})

	t.Run("commit が手元に無ければ、足りないとは言わない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		got, err := treeProblems(realGit.run, s.root, absentCommit, *wantOf(t, s).BringingUp)
		require.ErrorIs(t, err, errSourceGit)
		assert.Empty(t, got)
	})
}

func Test_missingApplyJobs(t *testing.T) {
	t.Parallel()

	t.Run("両 root の job が在れば無い", func(t *testing.T) {
		t.Parallel()
		got, err := missingApplyJobs(writeStandupTree(t), "x")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("identity の job だけなら、workload の environment を返す", func(t *testing.T) {
		t.Parallel()
		got, err := missingApplyJobs(writeRepo(t, releaseFixture), "x")
		require.NoError(t, err)
		assert.Equal(t, []string{"x-apply"}, got)
	})

	t.Run("env の workflow が無ければ errNoApplyFile", func(t *testing.T) {
		t.Parallel()
		_, err := missingApplyJobs(writeStandupTree(t), "y")
		require.ErrorIs(t, err, errNoApplyFile)
	})
}

func Test_environmentProblems(t *testing.T) {
	t.Parallel()
	problems := func(t *testing.T, s *standup) ([]string, error) {
		t.Helper()
		_, c := newFakeGitHub(t, s.routes)
		return environmentProblems(context.Background(), c, repo, wantOf(t, s))
	}

	t.Run("承認者が揃い、plan がブランチを許していなければ無い", func(t *testing.T) {
		t.Parallel()
		got, err := problems(t, newStandup(t))
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("plan が既に許していれば挙げる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		got, err := problems(t, s)
		require.NoError(t, err)
		assert.Equal(t, []string{planFinding}, got)
	})
}

func Test_leftovers(t *testing.T) {
	t.Parallel()

	t.Run("何も残っていなければ無い", func(t *testing.T) {
		t.Parallel()
		got, err := leftovers(apiOf(t, newStandup(t).routes), standupBranch)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("ブランチ・merge・run を、それぞれ挙げる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		run := lifeRun(9, 0, "a")
		run.HeadBranch = standupBranch
		s.routes[standupBranches] = ok(branchesWith)
		s.routes[createdPulls] = ok(mergedMain)
		s.routes[createdRunCount] = ok(`{"total_count": 1}`)
		s.routes[createdRuns] = ok(mustJSON(t, map[string]any{"total_count": 1, "workflow_runs": []ghactions.Run{run}}))
		got, err := leftovers(apiOf(t, s.routes), standupBranch)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Contains(t, got[0], "既に在ります")
		assert.Contains(t, got[1], "#7")
		assert.Contains(t, got[2], "run が残っています: 9")
	})
}

func Test_targetingRulesets(t *testing.T) {
	t.Parallel()

	t.Run("同名の ruleset も、効く規則も無ければ無い", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, newStandup(t).routes)
		got, err := targetingRulesets(context.Background(), c, repo, standupBranch)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("2頁目が null なら、1頁目までの分を返さずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupRules] = ok("[" + strings.TrimSuffix(strings.Repeat(`{"ruleset_id": 77},`, perPage), ",") + "]")
		s.routes["GET /repos/o/r/rules/branches/main?per_page=100&page=2"] = ok(`null`)
		_, c := newFakeGitHub(t, s.routes)
		got, err := targetingRulesets(context.Background(), c, repo, standupBranch)
		require.ErrorIs(t, err, errUnexpectedResponse)
		assert.Empty(t, got)
	})
}

func Test_createdFacts_promoted(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		facts createdFacts
		want  bool
	}{
		"どちらにも無い":               {createdFacts{}, false},
		"更新の記録に在る":              {createdFacts{life: branchLife{promoted: true}}, true},
		"Pull Request の一覧にだけ在る": {createdFacts{pulls: []int{7}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, c.facts.promoted())
		})
	}
}

func Test_confirmCreated(t *testing.T) {
	t.Parallel()
	confirm := func(t *testing.T, r createdRepo) (string, string, error) {
		t.Helper()
		_, c := newFakeGitHub(t, r.routes)
		var out bytes.Buffer
		tip, err := confirmCreated(context.Background(), r.root, c, repo, createdDeploy, realGit, &out)
		return tip, out.String(), err
	}

	t.Run("通れば先頭の commit を返し、何も出さない", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		tip, out, err := confirm(t, r)
		require.NoError(t, err)
		assert.Equal(t, r.sha, tip)
		assert.Empty(t, out)
	})

	t.Run("満たさなければ、commit を返さない", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		r.routes[createdPulls] = ok(mergedMain)
		tip, out, err := confirm(t, r)
		require.ErrorIs(t, err, errNotConfirmed)
		assert.Empty(t, tip)
		assert.Contains(t, out, "❌")
	})
}

func Test_runNumbers(t *testing.T) {
	t.Parallel()

	t.Run("3つの種類を合わせて、番号の順に並べる", func(t *testing.T) {
		t.Parallel()
		got := runNumbers(lifeRuns{created: []ghactions.Run{{ID: 30}}, promoted: []ghactions.Run{{ID: 4}}, stray: []ghactions.Run{{ID: 200}, {ID: 1}}})
		assert.Equal(t, []string{"1", "4", "30", "200"}, got)
	})
}

func Test_readCreatedFacts(t *testing.T) {
	t.Parallel()

	t.Run("作成したブランチの事実をすべて読む", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		_, c := newFakeGitHub(t, r.routes)
		got, err := readCreatedFacts(context.Background(), r.root, c, repo, createdDeploy, realGit)
		require.NoError(t, err)
		assert.Equal(t, r.sha, got.tip)
		assert.Equal(t, r.sha, got.life.created.After)
		assert.Equal(t, applyFile, got.applyFile)
		assert.Len(t, got.runs.created, 1)
		require.NoError(t, got.line)
		assert.Empty(t, got.ruleset)
	})

	t.Run("昇格を受けていれば、ruleset を読まずに止める", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		r.routes[createdPulls] = ok(mergedMain)
		delete(r.routes, rulesetListPath(1))
		_, c := newFakeGitHub(t, r.routes)
		got, err := readCreatedFacts(context.Background(), r.root, c, repo, createdDeploy, realGit)
		require.NoError(t, err)
		assert.Equal(t, []int{7}, got.pulls)
		assert.Empty(t, got.tip)
	})
}

func Test_applyEnvironment(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "x-apply-identity", applyEnvironment("x", cientry.RootIdentity))
	assert.Equal(t, "x-apply", applyEnvironment("x", cientry.RootWorkload))
}

func Test_applyEntryOf(t *testing.T) {
	t.Parallel()

	t.Run("root ごとに、job が報告する名前を返す", func(t *testing.T) {
		t.Parallel()
		root := writeStandupTree(t)
		writeFile(t, root, applyFile, mustReplace(t, standupWorkflow, "  apply-workload:\n", "  apply-workload:\n    name: 当てる\n"))
		got, err := applyEntryOf(root, "x")
		require.NoError(t, err)
		assert.Equal(t, applyEntry{file: applyFile, jobs: map[cientry.Root][]string{cientry.RootIdentity: {"apply"}, cientry.RootWorkload: {"当てる"}},
			reported: map[string]int{"apply": 1, "当てる": 1}}, got)
	})

	t.Run("apply の job と同じ名前を、行末コメントを付けて名乗る別の job も数える", func(t *testing.T) {
		t.Parallel()
		root := writeStandupTree(t)
		writeFile(t, root, applyFile, standupWorkflow+"  verify:\n    name: apply-workload # 確かめ\n    runs-on: x\n")
		got, err := applyEntryOf(root, "x")
		require.NoError(t, err)
		assert.Equal(t, 2, got.reported["apply-workload"])
		_, err = got.proofJobs()
		require.ErrorIs(t, err, errManyJobs)
	})

	t.Run("env の workflow が無ければ errNoApplyFile", func(t *testing.T) {
		t.Parallel()
		_, err := applyEntryOf(writeStandupTree(t), "y")
		require.ErrorIs(t, err, errNoApplyFile)
	})
}

func Test_applyEntryAt(t *testing.T) {
	t.Parallel()

	t.Run("手元で消した workflow も、commit の木から読む", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		require.NoError(t, os.Remove(filepath.Join(r.root, applyFile)))
		got, err := applyEntryAt(realGit.run, r.root, r.sha, "x")
		require.NoError(t, err)
		assert.Equal(t, applyEntry{file: applyFile, jobs: map[cientry.Root][]string{cientry.RootIdentity: {"apply"}}, reported: map[string]int{"apply": 1}}, got)
	})

	t.Run("commit が手元に無ければ errSourceGit", func(t *testing.T) {
		t.Parallel()
		_, err := applyEntryAt(realGit.run, newCreatedRepo(t).root, absentCommit, "x")
		require.ErrorIs(t, err, errSourceGit)
	})
}

func Test_applyFileAt(t *testing.T) {
	t.Parallel()

	t.Run("手元で消した workflow も、commit の木から返す", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		require.NoError(t, os.Remove(filepath.Join(r.root, applyFile)))
		got, err := applyFileAt(realGit.run, r.root, r.sha, "x")
		require.NoError(t, err)
		assert.Equal(t, applyFile, got)
	})

	t.Run("commit が手元に無ければ errSourceGit", func(t *testing.T) {
		t.Parallel()
		_, err := applyFileAt(realGit.run, newCreatedRepo(t).root, absentCommit, "x")
		require.ErrorIs(t, err, errSourceGit)
	})
}

func Test_readLife(t *testing.T) {
	t.Parallel()

	t.Run("いまのブランチの作成を返す", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		got, err := readLife(apiOf(t, r.routes), standupBranch)
		require.NoError(t, err)
		assert.Equal(t, r.sha, got.created.After)
		assert.False(t, got.promoted)
	})

	t.Run("記録が無ければ errNoBranchRecord", func(t *testing.T) {
		t.Parallel()
		_, err := readLife(apiOf(t, map[string]fakeResponse{createdActivity: ok(`[]`)}), standupBranch)
		require.ErrorIs(t, err, errNoBranchRecord)
	})
}

func Test_applyFileOf(t *testing.T) {
	t.Parallel()

	t.Run("env の apply の workflow を返す", func(t *testing.T) {
		t.Parallel()
		got, err := applyFileOf(writeRepo(t, releaseFixture), "x")
		require.NoError(t, err)
		assert.Equal(t, applyFile, got)
	})

	t.Run("env のものが無ければ errNoApplyFile", func(t *testing.T) {
		t.Parallel()
		_, err := applyFileOf(writeRepo(t, releaseFixture), "y")
		require.ErrorIs(t, err, errNoApplyFile)
	})
}

func Test_rulesetProblems(t *testing.T) {
	t.Parallel()

	t.Run("宣言どおりなら無い", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		_, c := newFakeGitHub(t, r.routes)
		got, err := rulesetProblems(context.Background(), r.root, c, repo, standupBranch)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("宣言に無い名前なら errMissingRuleset", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		_, c := newFakeGitHub(t, r.routes)
		_, err := rulesetProblems(context.Background(), r.root, c, repo, "nope")
		require.ErrorIs(t, err, errMissingRuleset)
	})
}

func Test_lineProblem(t *testing.T) {
	t.Parallel()
	problem := func(t *testing.T, s *standup, def string) (reason, err error) {
		t.Helper()
		return lineProblem(s.root, apiOf(t, s.routes), *wantOf(t, s).BringingUp, def, s.sha, realGit)
	}

	t.Run("線の検証が成功していれば、理由も誤りも無い", func(t *testing.T) {
		t.Parallel()
		reason, err := problem(t, newStandup(t), testLine)
		require.NoError(t, err)
		require.NoError(t, reason)
	})

	t.Run("変更を運ぶ線でなければ、理由として返す", func(t *testing.T) {
		t.Parallel()
		reason, err := problem(t, newStandup(t), "develop")
		require.NoError(t, err)
		require.ErrorIs(t, reason, errSource)
	})

	t.Run("検証を読めなければ、理由ではなく誤りを返す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, lineRunsTarget(testLine, s.sha))
		reason, err := problem(t, s, testLine)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.NoError(t, reason)
	})
}

func Test_defaultBranchOf(t *testing.T) {
	t.Parallel()

	t.Run("名前を返す", func(t *testing.T) {
		t.Parallel()
		got, err := defaultBranchOf(apiOf(t, map[string]fakeResponse{"GET /repos/o/r": ok(`{"default_branch": "release/v1"}`)}))
		require.NoError(t, err)
		assert.Equal(t, "release/v1", got)
	})

	t.Run("名前が無ければ ErrAPI", func(t *testing.T) {
		t.Parallel()
		_, err := defaultBranchOf(apiOf(t, map[string]fakeResponse{"GET /repos/o/r": ok(`{}`)}))
		require.ErrorIs(t, err, ghactions.ErrAPI)
	})
}

func Test_branchPresent(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		list string
		want bool
	}{
		"一覧に在れば真":        {branchesWith, true},
		"デフォルトブランチだけなら偽": {`[{"name": "release/v1"}]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			s.routes[standupBranches] = ok(c.list)
			got, err := branchPresent(apiOf(t, s.routes), standupBranch)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("空の一覧から、無いとは言わない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupBranches] = ok(`[]`)
		_, err := branchPresent(apiOf(t, s.routes), standupBranch)
		require.ErrorIs(t, err, ghactions.ErrAPI)
	})
}

func Test_patternsWithoutBranch(t *testing.T) {
	t.Parallel()
	allowing := live{Envs: map[string]liveEnv{"x-plan": {Patterns: map[string]int64{standupBranch: 1}}}}
	for name, c := range map[string]struct {
		list string
		want []string
	}{
		"ブランチが無いのに許していれば所見": {`[{"name": "release/v1"}]`, []string{"environment x-plan: 無いブランチ main を許しています"}},
		"ブランチが在れば所見は無い":     {branchesWith, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			s.routes[standupBranches] = ok(c.list)
			_, gh := newFakeGitHub(t, s.routes)
			got, err := patternsWithoutBranch(gh, repo, wantOf(t, s), allowing)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("どこも許していなければ、GitHub に問わない", func(t *testing.T) {
		t.Parallel()
		f, gh := newFakeGitHub(t, map[string]fakeResponse{})
		got, err := patternsWithoutBranch(gh, repo, wantOf(t, newStandup(t)), live{})
		require.NoError(t, err)
		assert.Empty(t, got)
		assert.Zero(t, requestCount(f))
	})
}

func Test_holdRuleset(t *testing.T) {
	t.Parallel()
	hold := func(t *testing.T, list string, r rulesetDiff) (diff, string) {
		t.Helper()
		s := newStandup(t)
		s.routes[standupBranches] = ok(list)
		_, gh := newFakeGitHub(t, s.routes)
		got, note, err := holdRuleset(gh, repo, wantOf(t, s), diff{Rulesets: []rulesetDiff{{Name: "release"}, r}})
		require.NoError(t, err)
		return got, note
	}
	const absent = `[{"name": "release/v1"}]`

	t.Run("ブランチも ruleset も無ければ、その ruleset だけを外し、次の入口を返す", func(t *testing.T) {
		t.Parallel()
		got, note := hold(t, absent, rulesetDiff{Name: standupBranch, Missing: true})
		assert.Equal(t, []rulesetDiff{{Name: "release"}}, got.Rulesets)
		assert.Contains(t, note, "make setup-deploy-branch-create DEPLOY_ENV=x")
	})

	t.Run("既に在る ruleset は外さず、名前を返す", func(t *testing.T) {
		t.Parallel()
		got, note := hold(t, absent, rulesetDiff{Name: standupBranch, ID: 9})
		assert.Len(t, got.Rulesets, 2)
		assert.Contains(t, note, "ruleset main（9）が在ります")
	})

	t.Run("ブランチが在れば外さない", func(t *testing.T) {
		t.Parallel()
		got, note := hold(t, branchesWith, rulesetDiff{Name: standupBranch, Missing: true})
		assert.Len(t, got.Rulesets, 2)
		assert.Empty(t, note)
	})
}

func Test_addWithheld(t *testing.T) {
	t.Parallel()
	add := func(t *testing.T, s *standup) (*fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		return f, addWithheld(context.Background(), s.root, c, repo, *wantOf(t, s).BringingUp, []string{"x-plan"}, &bytes.Buffer{})
	}

	t.Run("ブランチがまだ無ければ、何も書かずに成功する", func(t *testing.T) {
		t.Parallel()
		f, err := add(t, newStandup(t))
		require.NoError(t, err)
		assert.Empty(t, f.writes())
	})

	t.Run("作成の確かめが通れば、パターンを足す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.created(t)
		f, err := add(t, s)
		require.NoError(t, err)
		assert.Equal(t, []string{standupPattern}, targets(f.writes()))
	})

	t.Run("確かめが通らなければ、何も書かない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.created(t)
		s.routes[createdPulls] = ok(mergedMain)
		f, err := add(t, s)
		require.ErrorIs(t, err, errNotConfirmed)
		assert.Empty(t, f.writes())
	})
}

func Test_approverProblems(t *testing.T) {
	t.Parallel()

	t.Run("実態が揃っていれば無い", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		_, c := newFakeGitHub(t, s.routes)
		envs, err := fetchEnvironments(context.Background(), c, repo)
		require.NoError(t, err)
		assert.Empty(t, approverProblems(wantOf(t, s), envs))
	})

	t.Run("environment が1つも無ければ、承認者を置くものをすべて挙げ、plan は挙げない", func(t *testing.T) {
		t.Parallel()
		got := approverProblems(wantOf(t, newStandup(t)), map[string]liveEnv{})
		names := func(env string) bool {
			return slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, "environment "+env+": ") })
		}
		for _, env := range standupApprovers {
			assert.True(t, names(env), env)
		}
		assert.False(t, names("x-plan"))
	})
}

func Test_runBranchCheck(t *testing.T) {
	t.Parallel()
	for sub, want := range map[string]string{subBranchCreated: "作られたまま", subBranchRuns: "それ以外 0 件"} {
		t.Run(sub+" の確かめを走らせる", func(t *testing.T) {
			t.Parallel()
			r := newCreatedRepo(t)
			_, c := newFakeGitHub(t, r.routes)
			var out bytes.Buffer
			require.NoError(t, runBranchCheck(context.Background(), sub, r.root, c, runFlags{repo: repo, env: "x"}, &out))
			assert.Contains(t, out.String(), want)
		})
	}
}

func Test_send(t *testing.T) {
	t.Parallel()

	t.Run("失敗した要求で止まり、送れたものだけを出す", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, map[string]fakeResponse{"PUT /a": ok(`{}`), "PUT /c": ok(`{}`)})
		var out bytes.Buffer
		err := send(context.Background(), c, []request{{Method: http.MethodPut, Path: "/a"}, {Method: http.MethodPut, Path: "/b"}, {Method: http.MethodPut, Path: "/c"}}, &out)
		require.ErrorIs(t, err, errNotFound)
		assert.Equal(t, []string{"PUT /a", "PUT /b"}, targets(f.writes()))
		assert.Equal(t, "🔧 PUT /a\n", out.String())
	})
}

func Test_commitRoot(t *testing.T) {
	t.Parallel()

	t.Run("手元の変更でなく、commit の宣言と workflow を書き出す", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		writeFile(t, r.root, environmentsFile, "changed")
		dir, cleanup, err := commitRoot(realGit.run, r.root, r.sha, []string{environmentsFile})
		require.NoError(t, err)
		t.Cleanup(cleanup)
		got, err := os.ReadFile(filepath.Join(dir, environmentsFile)) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)
		assert.Equal(t, environmentsFixture, string(got))
		assert.FileExists(t, filepath.Join(dir, applyFile))
		assert.NoFileExists(t, filepath.Join(dir, branchesFile))
	})

	t.Run("commit に無い宣言なら errSourceGit", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		_, _, err := commitRoot(realGit.run, r.root, r.sha, []string{"nope.json"})
		require.ErrorIs(t, err, errSourceGit)
	})
}

func Test_diff_withheld(t *testing.T) {
	t.Parallel()

	t.Run("保留した environment だけを返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"b"}, diff{Envs: []envDiff{{Name: "a"}, {Name: "b", Withheld: true}}}.withheld())
	})
}

func Test_patternRequest(t *testing.T) {
	t.Parallel()

	t.Run("ブランチのパターンを足す POST を組む", func(t *testing.T) {
		t.Parallel()
		want := request{Method: http.MethodPost, Path: "/e/deployment-branch-policies", Body: map[string]any{"name": "main", "type": "branch"}}
		assert.Equal(t, want, patternRequest("/e", "main"))
	})
}

func Test_jobApplyEnvironments(t *testing.T) {
	t.Parallel()
	read := func(t *testing.T, environment string) ([]string, error) {
		t.Helper()
		jobs := workflow.SplitJobs("jobs:\n  a:\n    environment: " + environment + "\n    steps:\n      - run: x\n").Jobs
		require.Len(t, jobs, 1)
		return jobApplyEnvironments(jobs[0])
	}
	for environment, want := range map[string][]string{"x-apply": {"x-apply"}, "x-apply-identity": {"x-apply-identity"}, "x-plan": nil} {
		t.Run(environment, func(t *testing.T) {
			t.Parallel()
			got, err := read(t, environment)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	t.Run("読めない書き方なら errTrigger", func(t *testing.T) {
		t.Parallel()
		_, err := read(t, "{name: x-apply}")
		require.ErrorIs(t, err, errTrigger)
	})
}
