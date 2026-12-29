package main

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/ghactions"
	"scripts/lib/lineshape" // remover:line
)

const (
	mainRules     = "GET /repos/o/r/rules/branches/main?per_page=100&page=1"
	secondDeploy  = `{"branch": "main", "env": "x", "from": ["release/"], "release_base": true}, {"branch": "dev", "env": "y", "from": ["release/"]}`
	firstDeploy   = `{"branch": "main", "env": "x", "from": ["release/"], "release_base": true}`
	extraEnvStart = `{"total_count": 11, "environments": [{"name": "stray", "protection_rules": [], "can_admins_bypass": true, "deployment_branch_policy": `
)

func Test_setupReady(t *testing.T) {
	t.Parallel()

	ready := func(t *testing.T, s *standup) (string, *fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		err := setupReady(context.Background(), s.root, c, repo, &out)
		return out.String(), f, err
	}

	t.Run("デプロイブランチが名指しの1本だけで、残りが何も無ければ通る", func(t *testing.T) {
		t.Parallel()
		out, f, err := ready(t, newStandup(t))
		require.NoError(t, err)
		assert.Contains(t, out, "初期化を始められる状態です")
		assert.Empty(t, f.writes())
	})

	for name, c := range map[string]struct {
		edit func(*testing.T, *standup)
		want string
	}{
		"名指しの無いデプロイブランチが宣言に在る": {func(t *testing.T, s *standup) {
			writeFile(t, s.root, branchesFile, mustReplace(t, branchesFixture, firstDeploy, secondDeploy))
		}, "デプロイブランチ dev"},
		"名指しのブランチが既に在る": {func(_ *testing.T, s *standup) {
			s.routes[standupBranches] = ok(`[{"name": "release/v1"}, {"name": "main"}]`)
		}, "ブランチ main が既に在ります"},
		"前に昇格の merge を受けている": {func(_ *testing.T, s *standup) {
			s.routes[createdPulls] = ok(`[{"number": 7, "merged_at": "2026-12-02T00:00:00Z", "base": {"ref": "main"}}]`)
		}, "#7 ほか"},
		"名前の同じ ruleset が在る": {func(_ *testing.T, s *standup) {
			s.routes[rulesetListPath(1)] = ok("[" + liveRulesetList + "]")
		}, "ruleset main（9）が既に在ります"},
		"別の名前の ruleset が効いている": {func(_ *testing.T, s *standup) {
			s.routes[mainRules] = ok(`[{"type": "deletion", "ruleset_id": 77}]`)
		}, "ruleset 77 の規則"},
	} {
		t.Run(name+"なら、それだけを名指して落ち、何も書かない", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			c.edit(t, s)
			out, f, err := ready(t, s)
			require.ErrorIs(t, err, errSetupNotReady)
			assert.Contains(t, out, c.want)
			assert.Equal(t, 1, strings.Count(out, "❌"), out)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("名指しの無い木では、GitHub に問わずに、開始の木の commit を先に打つと言って落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		writeFile(t, s.root, environmentsFile, environmentsFixture)
		_, f, err := ready(t, s)
		require.ErrorIs(t, err, errSetupNotReady)
		require.ErrorContains(t, err, "commit を先に")
		assert.Zero(t, requestCount(f))
	})

	t.Run("所有者が承認者になれなければ、書き込みの前に errOwnerNotUser", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes["GET /repos/o/r"] = ok(`{"default_branch": "release/v1", "owner": {"id": 42, "type": "Organization"}}`)
		_, _, err := ready(t, s)
		require.ErrorIs(t, err, errOwnerNotUser)
	})

	for name, key := range map[string]string{"ブランチの一覧": standupBranches, "run の一覧": createdRuns, "ruleset の一覧": rulesetListPath(1)} {
		t.Run(name+"を読めなければ、始められないとは言わずに失敗する", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			delete(s.routes, key)
			_, _, err := ready(t, s)
			require.Error(t, err)
			require.NotErrorIs(t, err, errSetupNotReady)
		})
	}

	t.Run("デフォルトブランチの現れない一覧からは、ブランチが無いと言わない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupBranches] = ok(`[{"name": "feature/a"}]`)
		_, _, err := ready(t, s)
		require.ErrorIs(t, err, ghactions.ErrAPI)
	})
}

func Test_reportProblems(t *testing.T) {
	t.Parallel()

	t.Run("0件なら何も出さず、在れば全部を出して sentinel を返す", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		require.NoError(t, reportProblems(nil, errUnsettled, &out))
		assert.Empty(t, out.String())
		require.ErrorIs(t, reportProblems([]string{"a", "b"}, errUnsettled, &out), errUnsettled)
		assert.Equal(t, "❌ a\n❌ b\n", out.String())
	})
}

func Test_lineRunStarted(t *testing.T) {
	t.Parallel()

	workflows := ok(`{"total_count": 2, "workflows": [{"id": 1, "name": "Line", "state": "disabled_manually"}, {"id": 2, "name": "Other", "state": "active"}]}`)
	started := func(t *testing.T, s *standup, later map[string]fakeResponse) (string, int, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		maps.Copy(f.later, later)
		waits := 0
		var out bytes.Buffer
		err := lineRunStarted(context.Background(), s.root, c, repo, func(time.Duration) { waits++ }, realGit, &out)
		assert.Empty(t, f.writes())
		return out.String(), waits, err
	}

	t.Run("run が在れば、結果を問わずに待たず通る", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		maps.Copy(s.routes, lineRoutes(t, testLine, s.sha, lineRun{conclusion: "failure"}))
		_, waits, err := started(t, s, nil)
		require.NoError(t, err)
		assert.Zero(t, waits)
	})

	t.Run("run が後から現れれば、待って通る", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		target := runsTarget(bundledSource, testLine, s.sha)
		found := s.routes[target]
		maps.Copy(s.routes, lineRoutes(t, testLine, s.sha))
		_, waits, err := started(t, s, map[string]fakeResponse{target: found})
		require.NoError(t, err)
		assert.Equal(t, 1, waits)
	})

	t.Run("run が現れなければ、上限まで待ち、止まっている workflow と戻し方を出して落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		maps.Copy(s.routes, lineRoutes(t, testLine, s.sha))
		s.routes["GET "+workflowListPath(1)] = workflows
		out, waits, err := started(t, s, nil)
		require.ErrorIs(t, err, errNoLineRun)
		require.ErrorContains(t, err, "線はまだ保護されていません")
		assert.Equal(t, lineRunTries-1, waits)
		assert.Contains(t, out, "Line（disabled_manually）")
		assert.NotContains(t, out, "Other")
		assert.Contains(t, out, "git commit --allow-empty")
	})

	t.Run("手元の HEAD が線の先頭でなければ、run を問わずに落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.at(t, strings.Repeat("b", 40))
		_, waits, err := started(t, s, nil)
		require.ErrorIs(t, err, errNoLineRun)
		require.ErrorContains(t, err, "手元の HEAD")
		assert.Zero(t, waits)
	})

	t.Run("run の一覧を読めなければ、無いとは言わずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, runsTarget(bundledSource, testLine, s.sha))
		_, _, err := started(t, s, nil)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.NotErrorIs(t, err, errNoLineRun)
	})
}

func Test_printStopped(t *testing.T) {
	t.Parallel()

	t.Run("全部が有効なら、戻し方だけを出す", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, map[string]fakeResponse{"GET " + workflowListPath(1): ok(`{"total_count": 1, "workflows": [{"id": 1, "name": "a", "state": "active"}]}`)})
		var out bytes.Buffer
		require.NoError(t, printStopped(context.Background(), c, repo, &out))
		assert.NotContains(t, out.String(), "有効でない workflow")
		assert.Contains(t, out.String(), lineRunRecovery)
	})

	t.Run("一覧を読めなければ失敗を返す", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, map[string]fakeResponse{})
		require.Error(t, printStopped(context.Background(), c, repo, io.Discard))
	})
}

func Test_pushSource(t *testing.T) {
	t.Parallel()

	// remover:begin
	t.Run("取り除きの検証を別に持つ木でも、push で起動する検証を選ぶ", func(t *testing.T) {
		t.Parallel()
		root := writeStandupTree(t)
		writeShape(t, root, lineshape.Separate)
		got, err := pushSource(realGit, root, commitTree(t, root))
		require.NoError(t, err)
		assert.Equal(t, gateSource, got)
	})
	// remover:end

	t.Run("線の検証を持たない木は、形を読めずに落ちる", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, root, "a", "a")
		_, err := pushSource(realGit, root, commitTree(t, root))
		require.Error(t, err)
	})
}

func Test_setupSettled(t *testing.T) {
	t.Parallel()

	settled := func(t *testing.T, s *standup) (string, *fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		err := setupSettled(context.Background(), s.root, c, repo, &out)
		return out.String(), f, err
	}
	stray := func(policy string) func(*testing.T, *standup) {
		return func(t *testing.T, s *standup) {
			t.Helper()
			s.routes[envListPath(1)] = ok(mustReplace(t, s.routes[envListPath(1)].body, `{"total_count": 10, "environments": [`, extraEnvStart+policy+`},`))
			s.routes[policyPath("stray", 1)] = ok(deployPolicies)
		}
	}

	t.Run("名指しのブランチをまだ許していない plan だけが残る実態は通る", func(t *testing.T) {
		t.Parallel()
		out, f, err := settled(t, newStandup(t))
		require.NoError(t, err)
		assert.Contains(t, out, "宣言どおりです")
		assert.Empty(t, f.writes())
	})

	t.Run("宣言に無くても、使えるブランチを絞っている environment は、名前を出すだけで通る", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		stray(`{"protected_branches": false, "custom_branch_policies": true}`)(t, s)
		out, _, err := settled(t, s)
		require.NoError(t, err)
		assert.Contains(t, out, "environment stray: 宣言に無い environment です")
	})

	for name, c := range map[string]struct {
		edit func(*testing.T, *standup)
		want string
	}{
		"宣言に無く、どのブランチからも使える environment が在る": {stray(`null`), "environment stray: 宣言に無く"},
		"宣言の environment の保護が外れている": {func(t *testing.T, s *standup) {
			s.routes[envListPath(1)] = ok(mustReplace(t, s.routes[envListPath(1)].body, `{"name": "x-unlock", "protection_rules": [`+ownerReviewers+`]`, `{"name": "x-unlock", "protection_rules": []`))
		}, "environment x-unlock: "},
		"名指しのブランチが作られている": {func(_ *testing.T, s *standup) {
			s.routes[standupBranches] = ok(`[{"name": "release/v1"}, {"name": "main"}]`)
		}, "ブランチ main が、初期化の間に作られました"},
		"無い名指しのブランチを plan が許している": {func(t *testing.T, s *standup) {
			s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		}, "environment x-plan: 無いブランチ main"},
	} {
		t.Run(name+"なら、名前を出して落ち、何も消さない", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			c.edit(t, s)
			out, f, err := settled(t, s)
			require.ErrorIs(t, err, errUnsettled)
			assert.Contains(t, out, c.want)
			assert.Equal(t, 1, strings.Count(out, "❌"), out)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("environment の一覧を読めなければ、宣言どおりと言わずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, envListPath(1))
		_, _, err := settled(t, s)
		require.ErrorIs(t, err, errNotFound)
	})
}

func Test_earlyBranchProblems(t *testing.T) {
	t.Parallel()

	t.Run("ブランチの一覧を読めなければ失敗を返す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		want, err := loadDesired(s.root)
		require.NoError(t, err)
		_, c := newFakeGitHub(t, map[string]fakeResponse{"GET /repos/o/r": s.routes["GET /repos/o/r"]})
		_, err = earlyBranchProblems(c, repo, want, live{})
		require.ErrorIs(t, err, ghactions.ErrAPI)
	})
}

func Test_runSetupCheck(t *testing.T) {
	t.Parallel()

	for _, sub := range []string{subSetupReady, subLineRunStarted, subSetupSettled} {
		t.Run(sub+"は、repo か token が無ければ、GitHub に問わずに落ちる", func(t *testing.T) {
			t.Parallel()
			f, c := newFakeGitHub(t, map[string]fakeResponse{})
			require.ErrorIs(t, dispatch(context.Background(), sub, t.TempDir(), runFlags{}, c, io.Discard), errNoRepo)
			c.token = ""
			require.ErrorIs(t, runSetupCheck(context.Background(), sub, t.TempDir(), c, repo, io.Discard), errNoToken)
			assert.Zero(t, requestCount(f))
		})
	}

	for sub, want := range map[string]string{subSetupReady: "初期化を始められる状態", subLineRunStarted: "の run", subSetupSettled: "宣言どおりです"} {
		t.Run(sub+"は、その確かめだけを走らせる", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			_, c := newFakeGitHub(t, s.routes)
			var out bytes.Buffer
			require.NoError(t, runSetupCheck(context.Background(), sub, s.root, c, repo, &out))
			assert.Contains(t, out.String(), want)
			assert.Equal(t, 1, strings.Count(out.String(), "✅"))
		})
	}

	t.Run("読めない応答は、そのまま失敗にする", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupTip] = fakeResponse{status: http.StatusInternalServerError, body: `{}`}
		_, c := newFakeGitHub(t, s.routes)
		require.ErrorIs(t, runSetupCheck(context.Background(), subLineRunStarted, s.root, c, repo, io.Discard), ghactions.ErrAPI)
	})
}
