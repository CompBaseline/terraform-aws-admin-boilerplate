package main

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/checksdecl"
	"scripts/lib/ghactions"
	"scripts/lib/lineshape"
)

const (
	mainRules     = "GET /repos/o/r/rules/branches/main?per_page=100&page=1"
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
		edit func(*standup)
		want string
	}{
		"名指しのブランチが既に在る": {func(s *standup) {
			s.routes[standupBranches] = ok(`[{"name": "release/v1"}, {"name": "main"}]`)
		}, "ブランチ main が既に在ります"},
		"前に昇格の merge を受けている": {func(s *standup) {
			s.routes[createdPulls] = ok(`[{"number": 7, "merged_at": "2026-12-02T00:00:00Z", "base": {"ref": "main"}}]`)
		}, "#7 ほか"},
		"名前の同じ ruleset が在る": {func(s *standup) {
			s.routes[rulesetListPath(1)] = ok("[" + liveRulesetList + "]")
		}, "ruleset main（9）が既に在ります"},
		"別の名前の ruleset が効いている": {func(s *standup) {
			s.routes[mainRules] = ok(`[{"type": "deletion", "ruleset_id": 77}]`)
		}, "ruleset 77 の規則"},
	} {
		t.Run(name+"なら、それだけを名指して落ち、何も書かない", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			c.edit(s)
			out, f, err := ready(t, s)
			require.ErrorIs(t, err, errSetupNotReady)
			assert.Contains(t, out, c.want)
			assert.Equal(t, 1, strings.Count(out, "❌"), out)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("完成の木なら、名指しの無いデプロイブランチを全部名指して落ち、何も書かない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.root = writeRequirementRepo(t)
		src, err := os.ReadFile(filepath.Join(s.root, environmentsFile))
		require.NoError(t, err)
		body := string(src)
		for _, n := range standupApprovers {
			name := `"name":"` + strings.Replace(n, "x-", "admin-", 1) + `"`
			body = mustReplace(t, body, name, name+","+standupKey)
		}
		writeFile(t, s.root, environmentsFile, body)
		routes := map[string]fakeResponse{}
		for k, v := range s.routes {
			routes[strings.ReplaceAll(k, "main", "admin")] = v
		}
		s.routes = routes
		out, f, err := ready(t, s)
		require.ErrorIs(t, err, errSetupNotReady)
		for _, branch := range []string{"security", "log-archive", "production", "staging", "develop"} {
			assert.Contains(t, out, "立ち上げ中でないデプロイブランチ "+branch+" ")
		}
		assert.Equal(t, 5, strings.Count(out, "❌"), out)
		assert.Empty(t, f.writes())
	})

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
		err := lineRunStarted(context.Background(), s.root, c, repo, func(d time.Duration) { assert.Equal(t, 10*time.Second, d); waits++ }, realGit, &out)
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
		assert.Equal(t, 12, waits)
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

func Test_lineRunSubject(t *testing.T) {
	t.Parallel()

	subject := func(t *testing.T, s *standup, ops gitOps) (createSource, lineSource, error) {
		t.Helper()
		_, c := newFakeGitHub(t, s.routes)
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		return lineRunSubject(s.root, a, ops)
	}

	t.Run("デフォルトブランチの先頭と、push で起動する検証を返す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		src, source, err := subject(t, s, realGit)
		require.NoError(t, err)
		assert.Equal(t, createSource{line: testLine, sha: s.sha}, src)
		assert.Equal(t, bundledSource, source)
	})

	t.Run("手元の HEAD を読めなければ、違うとは言わずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.root = t.TempDir()
		_, _, err := subject(t, s, realGit)
		require.Error(t, err)
		require.NotErrorIs(t, err, errNoLineRun)
	})

	t.Run("検証の宣言を持たない木では、形を読めずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		gitT(t, s.root, "rm", "-q", "--cached", checksdecl.File)
		gitT(t, s.root, "commit", "-q", "-m", "drop")
		s.at(t, gitT(t, s.root, "rev-parse", "HEAD"))
		_, _, err := subject(t, s, realGit)
		require.ErrorIs(t, err, lineshape.ErrRead)
	})
}

func Test_lineRunOf(t *testing.T) {
	t.Parallel()

	src := createSource{line: "release/v0.1.0", sha: testHead}
	target := runsTarget(bundledSource, src.line, src.sha)
	row := func(id int64, status, event, branch, sha string) map[string]any {
		return map[string]any{"id": id, "run_attempt": 1, "head_sha": sha, "head_branch": branch, "event": event, "path": bundledSource.path(), "status": status}
	}
	read := func(t *testing.T, body string) (int64, bool, error) {
		t.Helper()
		_, c := newFakeGitHub(t, map[string]fakeResponse{target: ok(body)})
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		return lineRunOf(a, src, bundledSource)
	}
	list := func(t *testing.T, total int, rows ...map[string]any) string {
		t.Helper()
		return mustJSON(t, map[string]any{"total_count": total, "workflow_runs": append([]map[string]any{}, rows...)})
	}

	t.Run("待っている run も在ると数え、無ければ無いと返す", func(t *testing.T) {
		t.Parallel()
		id, found, err := read(t, list(t, 2, row(5, "queued", eventPush, src.line, src.sha), row(4, "completed", eventPush, src.line, src.sha)))
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, int64(5), id)

		_, found, err = read(t, list(t, 0))
		require.NoError(t, err)
		assert.False(t, found)
	})

	for name, bad := range map[string]map[string]any{
		"別の event の run":  row(4, "completed", "workflow_dispatch", src.line, src.sha),
		"別のブランチの run":     row(4, "completed", eventPush, "release/v0.2.0", src.sha),
		"別の commit の run": row(4, "completed", eventPush, src.line, strings.Repeat("2", 40)),
	} {
		t.Run(name+"が一覧に混ざれば、在ると数えずに失敗する", func(t *testing.T) {
			t.Parallel()
			_, found, err := read(t, list(t, 2, row(5, "completed", eventPush, src.line, src.sha), bad))
			require.ErrorIs(t, err, ghactions.ErrAPI)
			assert.False(t, found)
		})
	}

	for name, body := range map[string]string{"壊れた JSON": `{`, "件数の合わない一覧": `{"total_count": 1, "workflow_runs": []}`} {
		t.Run(name+"なら、無いとは言わずに失敗する", func(t *testing.T) {
			t.Parallel()
			_, _, err := read(t, body)
			require.ErrorIs(t, err, ghactions.ErrAPI)
		})
	}
}

func Test_requireLineRun(t *testing.T) {
	t.Parallel()

	missing := diff{Rulesets: []rulesetDiff{{Name: "release", Missing: true}, {Name: "hotfix", Missing: true}}}
	named := desired{BringingUp: &branchdecl.DeployBranch{Branch: "main", Env: "x"}}
	guard := func(t *testing.T, s *standup, want desired, d diff) (*fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		return f, requireLineRun(s.root, c, repo, want, d, realGit)
	}

	t.Run("名指しが無いか、リリース線の ruleset が在れば、GitHub に問わない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		f, err := guard(t, s, desired{}, missing)
		require.NoError(t, err)
		assert.Zero(t, requestCount(f))

		f, err = guard(t, s, named, diff{Rulesets: []rulesetDiff{{Name: "release", ID: 7}, {Name: "hotfix", Missing: true}}})
		require.NoError(t, err)
		assert.Zero(t, requestCount(f))
	})

	t.Run("run が在れば通り、無ければ戻し方を添えて落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		_, err := guard(t, s, named, missing)
		require.NoError(t, err)

		maps.Copy(s.routes, lineRoutes(t, testLine, s.sha))
		_, err = guard(t, s, named, missing)
		require.ErrorIs(t, err, errNoLineRun)
		require.ErrorContains(t, err, lineRunRecovery)
	})

	t.Run("run の一覧を読めなければ、無いとは言わずに落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, runsTarget(bundledSource, testLine, s.sha))
		_, err := guard(t, s, named, missing)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		require.NotErrorIs(t, err, errNoLineRun)
	})

	t.Run("手元の HEAD が線の先頭でなければ落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.at(t, strings.Repeat("b", 40))
		_, err := guard(t, s, named, missing)
		require.ErrorIs(t, err, errNoLineRun)
	})
}

func Test_requireEnvironments(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, s *standup) (string, *fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		err := requireEnvironments(context.Background(), s.root, c, repo, &out)
		assert.Empty(t, f.writes())
		return out.String(), f, err
	}

	t.Run("名指しの無い宣言では、GitHub に問わずに通る", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		writeFile(t, s.root, environmentsFile, environmentsFixture)
		out, f, err := check(t, s)
		require.NoError(t, err)
		assert.Empty(t, out)
		assert.Zero(t, requestCount(f))
	})

	t.Run("名指しの間も、実態が宣言どおりなら通り、作った後のデプロイブランチは咎めない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		_, _, err := check(t, s)
		require.NoError(t, err)

		s.created(t)
		_, _, err = check(t, s)
		require.NoError(t, err)
	})

	t.Run("宣言の environment が無ければ、名前を出して落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[envListPath(1)] = ok(`{"total_count": 0, "environments": []}`)
		out, _, err := check(t, s)
		require.ErrorIs(t, err, errEarlyEnable)
		require.ErrorContains(t, err, repo, "直す画面のリポジトリを名指す")
		assert.Contains(t, out, "environment x-apply: ")
	})

	t.Run("無い名指しのブランチを plan が許していれば、名前を出して落ちる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		out, _, err := check(t, s)
		require.ErrorIs(t, err, errEarlyEnable)
		assert.Contains(t, out, "environment x-plan: 無いブランチ main")
	})

	t.Run("environment の一覧か宣言を読めなければ、違うとは言わずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, envListPath(1))
		_, _, err := check(t, s)
		require.ErrorIs(t, err, errNotFound)

		writeFile(t, s.root, environmentsFile, strings.ReplaceAll(environmentsFixture, `{"name": "x-apply",`, `{"name": "x-apply", "bringing_up_reviewers": [],`))
		_, _, err = check(t, s)
		require.ErrorIs(t, err, bringup.ErrDecl)

		require.NoError(t, os.Remove(filepath.Join(s.root, environmentsFile)))
		_, _, err = check(t, s)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

func Test_environmentFindings(t *testing.T) {
	t.Parallel()

	t.Run("宣言と違うものと、絞っていない宣言外のものを全部返し、絞っているものは名前を出すだけ", func(t *testing.T) {
		t.Parallel()
		got := live{Envs: map[string]liveEnv{"a": {}, "none": {}, "both": {Policy: &branchPolicy{}}, "tight": {Policy: &customOnly}, "tight2": {Policy: &customOnly}}}
		var out bytes.Buffer
		assert.Equal(t, []string{
			"environment a: x", "environment a: y",
			"environment both: 宣言に無く、どのブランチからも使えます。中身を見て、要らなければ消してください",
			"environment none: 宣言に無く、どのブランチからも使えます。中身を見て、要らなければ消してください",
		}, environmentFindings(got, diff{Envs: []envDiff{{Name: "a", Findings: []string{"x", "y"}}}, Extra: []string{"both", "none", "tight", "tight2"}}, &out))
		assert.Equal(t, "🟡 environment tight: 宣言に無い environment です\n🟡 environment tight2: 宣言に無い environment です\n", out.String())
	})
}

func Test_printStopped(t *testing.T) {
	t.Parallel()

	t.Run("有効でない workflow を全部出す", func(t *testing.T) {
		t.Parallel()
		_, c := newFakeGitHub(t, map[string]fakeResponse{"GET " + workflowListPath(1): ok(`{"total_count": 2, "workflows": [{"id": 1, "name": "a", "state": "disabled_fork"}, {"id": 2, "name": "b", "state": "disabled_inactivity"}]}`)})
		var out bytes.Buffer
		require.NoError(t, printStopped(context.Background(), c, repo, &out))
		assert.Contains(t, out.String(), "a（disabled_fork）, b（disabled_inactivity）")
	})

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
