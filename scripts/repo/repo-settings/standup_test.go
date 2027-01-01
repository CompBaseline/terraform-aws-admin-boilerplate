package main

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/checksdecl"
	"scripts/lib/ghactions"
	"scripts/lib/lineshape"
)

// standupApprovers は、env x の立ち上げの間に承認者を置く environment。実装の導き方に頼らず、名前で挙げる。
var standupApprovers = []string{"x-apply", "x-apply-identity", "x-unlock-identity", "x-unlock", "x-ops-plan", "x-ops-apply", "x-ops-verify"}

const (
	standupKey      = `"bringing_up_reviewers": ["repository-owner"]`
	standupWorkflow = applyWorkflowFixture + "  apply-workload:\n    needs: apply\n    runs-on: ubuntu-24.04\n    environment: x-apply\n" +
		"    steps:\n      - run: make ci-apply-x-workload\n"
	standupBranches = "GET /repos/o/r/branches?per_page=100"
	standupTip      = "GET /repos/o/r/git/ref/heads/release/v1"
	standupCreate   = "POST /repos/o/r/git/refs"
	standupPattern  = "POST /repos/o/r/environments/x-plan/deployment-branch-policies"
	planWithoutMain = `{"total_count": 3, "branch_policies": [{"id": 2, "name": "release/*", "type": "branch"}, {"id": 5, "name": "hotfix/*", "type": "branch"}, {"id": 3, "name": "refs/pull/*/merge", "type": "branch"}]}`
)

// named は、environment の宣言 src の、names の行に、立ち上げの承認者の鍵を足します。
func named(t *testing.T, src string, names ...string) string {
	t.Helper()
	for _, n := range names {
		src = mustReplace(t, src, `{"name": "`+n+`",`, `{"name": "`+n+`", `+standupKey+`,`)
	}
	return src
}

// writeStandupTree は、env x を立ち上げ中と名指し、両 root と両 root の apply の job を持つ宣言の一式を建てます。
func writeStandupTree(t *testing.T) string {
	t.Helper()
	root := writeRepo(t, releaseFixture)
	writeShape(t, root, lineshape.Bundled)
	writeFile(t, root, checksdecl.File, checksFixture)
	writeFile(t, root, environmentsFile, named(t, environmentsFixture, standupApprovers...))
	writeFile(t, root, "env/x/main.tf", "locals {}\n")
	writeFile(t, root, applyFile, standupWorkflow)
	return root
}

func commitTree(t *testing.T, root string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		gitT(t, root, "init", "-q", "-b", "rel")
	}
	gitT(t, root, "add", "-A")
	gitT(t, root, "commit", "-q", "-m", "tree")
	return gitT(t, root, "rev-parse", "HEAD")
}

// standupEnvs は、env x の承認者が揃い、plan の environment が main をまだ許していない environment の実態。
func standupEnvs(t *testing.T) map[string]fakeResponse {
	t.Helper()
	all := liveRoutes(t)
	list := all[envListPath(1)].body
	for _, n := range standupApprovers {
		if n != "x-ops-apply" {
			list = mustReplace(t, list, `{"name": "`+n+`", "protection_rules": []`, `{"name": "`+n+`", "protection_rules": [`+ownerReviewers+`]`)
		}
	}
	all[envListPath(1)] = ok(list)
	all[policyPath("x-plan", 1)] = ok(planWithoutMain)
	return all
}

// standup は、env x のデプロイブランチ main を作れる木と GitHub の経路。
type standup struct {
	root, sha string
	routes    map[string]fakeResponse
}

func newStandup(t *testing.T) *standup {
	t.Helper()
	root := writeStandupTree(t)
	s := &standup{root: root, routes: standupEnvs(t)}
	s.at(t, commitTree(t, root))
	maps.Copy(s.routes, map[string]fakeResponse{
		rulesetListPath(1): ok(`[{"id": 7, "name": "release", "source_type": "Repository"}, {"id": 8, "name": "hotfix", "source_type": "Repository"}]`),
		"GET /repos/o/r":   ok(`{"default_branch": "release/v1", "visibility": "public", "owner": {"id": 42, "type": "User"}}`),
		standupBranches:    ok(`[{"name": "release/v1"}, {"name": "feature/a"}]`),
		"GET " + pagedPath("/repos/o/r/rules/branches/main", 1): ok(`[]`),
		createdPulls:    ok(`[]`),
		createdRunCount: ok(`{"total_count": 0}`),
		createdRuns:     ok(`{"total_count": 0, "workflow_runs": []}`),
		standupCreate:   {status: http.StatusCreated, body: `{}`},
	})
	return s
}

// at は、デフォルトブランチの先頭を、線の検証の成功した commit sha にします。
func (s *standup) at(t *testing.T, sha string) {
	t.Helper()
	s.sha = sha
	s.routes[standupTip] = ok(`{"object": {"sha": "` + sha + `", "type": "commit"}}`)
	maps.Copy(s.routes, lineRoutes(t, testLine, sha, lineRun{}))
}

// recommit は、木の1つのファイルを差し替えて、デフォルトブランチの先頭を、その commit にします。手元のファイルは元へ戻す。
func (s *standup) recommit(t *testing.T, path, body string) {
	t.Helper()
	before, err := os.ReadFile(filepath.Join(s.root, path)) //nolint:gosec // テストの一時ディレクトリ
	require.NoError(t, err)
	writeFile(t, s.root, path, body)
	s.at(t, commitTree(t, s.root))
	writeFile(t, s.root, path, string(before))
}

// created は、main を先頭の commit から作り、ruleset を当て、apply の run が1件在る実態にします。
func (s *standup) created(t *testing.T) {
	t.Helper()
	act := lifeAct(0, ghactions.ActivityCreation, "0", "a")
	act.After, act.Ref = s.sha, "refs/heads/main"
	run := lifeRun(1, 0, "a")
	run.HeadSHA, run.HeadBranch, run.Path = s.sha, "main", applyFile
	maps.Copy(s.routes, map[string]fakeResponse{
		standupBranches:                     ok(`[{"name": "release/v1"}, {"name": "main"}]`),
		rulesetListPath(1):                  ok("[" + liveRulesetList + "]"),
		"GET /repos/o/r/git/ref/heads/main": ok(`{"object": {"sha": "` + s.sha + `", "type": "commit"}}`),
		createdActivity:                     ok(mustJSON(t, []ghactions.Activity{act})),
		createdRunCount:                     ok(`{"total_count": 1}`),
		createdRuns:                         ok(mustJSON(t, map[string]any{"total_count": 1, "workflow_runs": []ghactions.Run{run}})),
		standupPattern:                      {status: http.StatusOK, body: `{}`},
	})
}

func Test_createDeployBranch(t *testing.T) {
	t.Parallel()

	create := func(t *testing.T, s *standup, env string, later map[string]fakeResponse) (string, *fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		maps.Copy(f.later, later)
		var out bytes.Buffer
		err := createDeployBranch(context.Background(), s.root, c, repo, env, &out)
		return out.String(), f, err
	}

	t.Run("条件をすべて満たせば、デフォルトブランチの先頭から作り、続きの入口を出す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		out, f, err := create(t, s, "x", nil)
		require.NoError(t, err)
		w := f.writes()
		require.Len(t, w, 1)
		assert.Equal(t, standupCreate, targets(w)[0])
		assert.JSONEq(t, `{"ref": "refs/heads/main", "sha": "`+s.sha+`"}`, w[0].body)
		assert.Contains(t, out, "make deploy-branch-created-check DEPLOY_ENV=x")
	})

	envList := func(from, to string) func(*testing.T, *standup) {
		return func(t *testing.T, s *standup) {
			t.Helper()
			s.routes[envListPath(1)] = ok(mustReplace(t, s.routes[envListPath(1)].body, from, to))
		}
	}
	route := func(key, body string) func(*testing.T, *standup) {
		return func(_ *testing.T, s *standup) { s.routes[key] = ok(body) }
	}
	for name, c := range map[string]struct {
		edit func(*testing.T, *standup)
		want string
	}{
		"デフォルトブランチが from の線でない": {func(_ *testing.T, s *standup) {
			s.routes["GET /repos/o/r"] = ok(`{"default_branch": "feature/a", "owner": {"id": 42, "type": "User"}}`)
			s.routes["GET /repos/o/r/git/ref/heads/feature/a"] = s.routes[standupTip]
		}, "変更を運ぶ線ではありません"},
		"線の検証の run が無い": {func(t *testing.T, s *standup) { maps.Copy(s.routes, lineRoutes(t, testLine, s.sha)) }, "昇格の head の条件を満たしません"},
		"作る commit のブランチの宣言が手元と違う": {func(t *testing.T, s *standup) {
			s.recommit(t, branchesFile, mustReplace(t, branchesFixture, `"from": ["release/"]`, `"from": ["release/", "hotfix/"]`))
		}, "の宣言が、手元と違います"},
		"作る commit の木が env を名指していない": {func(t *testing.T, s *standup) { s.recommit(t, environmentsFile, environmentsFixture) }, "立ち上げ中と名指していません"},
		"作る commit の木に identity root が無い": {func(t *testing.T, s *standup) {
			gitT(t, s.root, "rm", "-q", "--cached", "env/x/identity/main.tf")
			gitT(t, s.root, "commit", "-q", "-m", "drop")
			s.at(t, gitT(t, s.root, "rev-parse", "HEAD"))
		}, "root env/x/identity/ がありません"},
		"作る commit の木に workload root が無い": {func(t *testing.T, s *standup) {
			gitT(t, s.root, "rm", "-q", "--cached", "env/x/main.tf")
			gitT(t, s.root, "commit", "-q", "-m", "drop")
			s.at(t, gitT(t, s.root, "rev-parse", "HEAD"))
		}, "root env/x/ がありません"},
		"作る commit の木に workload の apply の job が無い": {func(t *testing.T, s *standup) { s.recommit(t, applyFile, applyWorkflowFixture) }, "environment x-apply で apply の入口を走らせる job がありません"},
		"作る commit の木に identity の apply の job が無い": {func(t *testing.T, s *standup) {
			s.recommit(t, applyFile, mustReplace(t, standupWorkflow, "    environment: x-apply-identity\n", "    environment: x-apply\n"))
		}, "environment x-apply-identity で apply の入口を走らせる job がありません"},
		"作る commit の木の apply の job が、入口を走らせない": {func(t *testing.T, s *standup) {
			s.recommit(t, applyFile, mustReplace(t, standupWorkflow, "make ci-apply-x-workload", "make help"))
		}, "environment x-apply で apply の入口を走らせる job がありません"},
		"作る commit の木の apply の job が、make の変数の値に入口の名前を持つだけ": {func(t *testing.T, s *standup) {
			s.recommit(t, applyFile, mustReplace(t, standupWorkflow, "make ci-apply-x-workload", `make NOTE="see ci-apply-x-workload later" help`))
		}, "environment x-apply で apply の入口を走らせる job がありません"},
		"作る commit の木の apply の job が、入口の名前を表示するだけ": {func(t *testing.T, s *standup) {
			s.recommit(t, applyFile, mustReplace(t, standupWorkflow, "make ci-apply-x-workload", "echo make ci-apply-x-workload"))
		}, "environment x-apply で apply の入口を走らせる job がありません"},
		"承認者の無い environment が在る": {envList(`{"name": "x-unlock", "protection_rules": [`+ownerReviewers+`]`, `{"name": "x-unlock", "protection_rules": []`), "environment x-unlock: 承認者が設定されていません"},
		"ブランチが既に在る":              {route(standupBranches, `[{"name": "release/v1"}, {"name": "main"}]`), "ブランチ main が既に在ります"},
		"前に昇格の merge を受けている":     {route(createdPulls, `[{"number": 7, "merged_at": "2026-12-02T00:00:00Z", "base": {"ref": "main"}}]`), "#7 ほか、合わせて 1 件"},
		"前のブランチの run が残っている": {func(t *testing.T, s *standup) {
			run := lifeRun(9, 0, "a")
			run.HeadBranch = "main"
			s.routes[createdRunCount] = ok(`{"total_count": 1}`)
			s.routes[createdRuns] = ok(mustJSON(t, map[string]any{"total_count": 1, "workflow_runs": []ghactions.Run{run}}))
		}, "run が残っています: 9"},
		"plan の environment が既に許している": {func(t *testing.T, s *standup) {
			s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		}, "environment x-plan: 作る前のブランチ main を既に許しています"},
		"plan の environment に宣言に無いパターンが在る": {route(policyPath("x-plan", 1), mustReplace(t, planWithoutMain, `"hotfix/*"`, `"m*"`)), "environment x-plan: 宣言に無いパターン m* があります"},
		"plan の environment がブランチを絞っていない": {envList(`{"name": "x-plan", "protection_rules": [], "can_admins_bypass": false, "deployment_branch_policy": {"protected_branches": false, "custom_branch_policies": true}}`,
			`{"name": "x-plan", "protection_rules": [], "can_admins_bypass": false, "deployment_branch_policy": null}`), "environment x-plan: deployment branch policy が"},
		"名前の同じ ruleset が在る（無効でも）": {route(rulesetListPath(1), "["+liveRulesetList+"]"), "ruleset main（9）が既に在ります"},
		"別の名前の ruleset が効いている": {route("GET "+pagedPath("/repos/o/r/rules/branches/main", 1), `[{"type": "deletion", "ruleset_id": 77}, {"type": "creation", "ruleset_id": 77}]`),
			"ruleset 77 の規則が、作る前の main に効いています"},
	} {
		t.Run(name+"なら、それだけを名指して、何も書かない", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			c.edit(t, s)
			out, f, err := create(t, s, "x", nil)
			assertOnlySentinel(t, err, errNotReady)
			assert.Contains(t, out, c.want)
			assert.Equal(t, 1, strings.Count(out, "❌"), out)
			assert.Empty(t, f.writes())
		})
	}

	for name, key := range map[string]string{
		"ブランチの一覧": standupBranches, "merge 済みの Pull Request": createdPulls, "run の一覧": createdRuns, "environment の一覧": envListPath(1),
		"ruleset の一覧": rulesetListPath(1), "ブランチに効く規則": "GET " + pagedPath("/repos/o/r/rules/branches/main", 1), "デフォルトブランチの先頭": standupTip,
	} {
		t.Run(name+"を読めなければ、何も書かずに失敗する", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			delete(s.routes, key)
			_, f, err := create(t, s, "x", nil)
			want := ghactions.ErrAPI
			if slices.Contains([]string{envListPath(1), rulesetListPath(1), "GET " + pagedPath("/repos/o/r/rules/branches/main", 1)}, key) {
				want = errNotFound
			}
			require.ErrorIs(t, err, want)
			require.NotErrorIs(t, err, errNotReady)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("デフォルトブランチの現れない一覧からは、ブランチが無いと言わない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupBranches] = ok(`[{"name": "feature/a"}]`)
		_, f, err := create(t, s, "x", nil)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		assert.Empty(t, f.writes())
	})

	for name, c := range map[string]struct{ key, body, want string }{
		"デフォルトブランチの先頭が進めば": {standupTip, `{"object": {"sha": "` + strings.Repeat("b", 40) + `", "type": "commit"}}`, "へ変わりました"},
		"ブランチが作られれば":       {standupBranches, `[{"name": "release/v1"}, {"name": "main"}]`, "ブランチ main が作られました"},
		"承認者が外れれば":         {envListPath(1), "", "承認者が設定されていません"},
		"plan がブランチを許せば":   {policyPath("x-plan", 1), "", "作る前のブランチ main を既に許しています"},
	} {
		t.Run("書く直前に"+name+"、何も書かずに errMoved", func(t *testing.T) {
			t.Parallel()
			body := c.body
			if body == "" {
				body = liveRoutes(t)[c.key].body
			}
			_, f, err := create(t, newStandup(t), "x", map[string]fakeResponse{c.key: ok(body)})
			require.ErrorIs(t, err, errMoved)
			require.ErrorContains(t, err, c.want)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("apply の入口の前に make の変数を置く木からも作る", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.recommit(t, applyFile, mustReplace(t, standupWorkflow, "make ci-apply-x-workload", "make RUNNER_MODE=host ci-apply-x-workload"))
		_, f, err := create(t, s, "x", nil)
		require.NoError(t, err)
		assert.Len(t, f.writes(), 1)
	})

	t.Run("名指しの無い env は、GitHub に問わずに errNotBringingUp", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		writeFile(t, s.root, environmentsFile, environmentsFixture)
		_, f, err := create(t, s, "x", nil)
		require.ErrorIs(t, err, errNotBringingUp)
		assert.Zero(t, requestCount(f))
	})

	t.Run("名指しと違う env は、GitHub に問わずに errNotBringingUp", func(t *testing.T) {
		t.Parallel()
		_, f, err := create(t, newStandup(t), "y", nil)
		require.ErrorIs(t, err, errNotBringingUp)
		assert.Zero(t, requestCount(f))
	})

	t.Run("GitHub が作成を拒めば errHTTP", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupCreate] = fakeResponse{status: http.StatusUnprocessableEntity, body: `{}`}
		_, _, err := create(t, s, "x", nil)
		require.ErrorIs(t, err, errHTTP)
	})
}

func Test_checkApprovers(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, s *standup) (string, *fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		err := checkApprovers(context.Background(), s.root, c, repo, &out)
		return out.String(), f, err
	}

	t.Run("揃っていれば、ブランチも run も問わずに成功する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		for _, key := range []string{standupBranches, createdRuns, createdPulls, rulesetListPath(1)} {
			delete(s.routes, key)
		}
		out, f, err := check(t, s)
		require.NoError(t, err)
		assert.Contains(t, out, "environment 7 件")
		assert.Empty(t, f.writes())
	})

	for _, name := range standupApprovers {
		t.Run(name+"に承認者が無ければ、それを名指す", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			s.routes[envListPath(1)] = ok(mustReplace(t, s.routes[envListPath(1)].body, `{"name": "`+name+`", "protection_rules": [`+ownerReviewers+`]`, `{"name": "`+name+`", "protection_rules": []`))
			out, _, err := check(t, s)
			require.ErrorIs(t, err, errApprovers)
			assert.Contains(t, out, "environment "+name+": 承認者が設定されていません")
		})
	}

	t.Run("ほかのブランチも許していれば失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[policyPath("x-apply", 1)] = ok(planWithoutMain)
		out, _, err := check(t, s)
		require.ErrorIs(t, err, errApprovers)
		assert.Contains(t, out, "environment x-apply: 宣言に無いパターン release/* があります")
	})

	t.Run("plan の environment は見ない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[policyPath("x-plan", 1)] = ok(`{"total_count": 0, "branch_policies": []}`)
		_, _, err := check(t, s)
		require.NoError(t, err)
	})

	t.Run("名指しが無ければ errNotBringingUp", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		writeFile(t, s.root, environmentsFile, environmentsFixture)
		_, _, err := check(t, s)
		require.ErrorIs(t, err, errNotBringingUp)
	})
}

func Test_syncSettings_bringingUp(t *testing.T) {
	t.Parallel()

	syncOnly := func(t *testing.T, s *standup, only string) (string, *fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		err := syncSettings(context.Background(), s.root, c, repo, only, &out)
		return out.String(), f, err
	}

	t.Run("ブランチがまだ無ければ、パターンを足さずに成功する", func(t *testing.T) {
		t.Parallel()
		out, f, err := syncOnly(t, newStandup(t), onlyEnvironments)
		require.NoError(t, err)
		assert.Contains(t, out, "main はまだ無いので、x-plan のパターンへ足していません")
		assert.Empty(t, f.writes())
	})

	t.Run("作成の確かめが通れば、plan の environment だけに足す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.created(t)
		_, f, err := syncOnly(t, s, onlyEnvironments)
		require.NoError(t, err)
		w := f.writes()
		require.Len(t, w, 1)
		assert.Equal(t, standupPattern, targets(w)[0])
		assert.JSONEq(t, `{"name": "main", "type": "branch"}`, w[0].body)
	})

	for name, edit := range map[string]func(*testing.T, *standup){
		"ruleset の承認者数が0": func(t *testing.T, s *standup) {
			s.routes["GET /repos/o/r/rulesets/9"] = ok(liveBody(t, mustReplace(t, mainFixture, `"required_approving_review_count": 1`, `"required_approving_review_count": 0`), 9))
		},
		"ruleset が無い": func(_ *testing.T, s *standup) {
			s.routes[rulesetListPath(1)] = ok(`[{"id": 7, "name": "release", "source_type": "Repository"}, {"id": 8, "name": "hotfix", "source_type": "Repository"}]`)
		},
		"作成の後に push が在る": func(t *testing.T, s *standup) {
			made, pushed := lifeAct(0, ghactions.ActivityCreation, "0", "a"), lifeAct(3, "push", "a", "b")
			made.After, made.Ref, pushed.Before, pushed.Ref = s.sha, "refs/heads/main", s.sha, "refs/heads/main"
			s.routes[createdActivity] = ok(mustJSON(t, []ghactions.Activity{made, pushed}))
		},
		"apply の run が無い": func(_ *testing.T, s *standup) {
			s.routes[createdRunCount], s.routes[createdRuns] = ok(`{"total_count": 0}`), ok(`{"total_count": 0, "workflow_runs": []}`)
		},
		"線の検証が無い": func(t *testing.T, s *standup) { maps.Copy(s.routes, lineRoutes(t, testLine, s.sha)) },
		"昇格の merge を受けている": func(_ *testing.T, s *standup) {
			s.routes[createdPulls] = ok(`[{"number": 7, "merged_at": "2026-12-02T00:00:00Z", "base": {"ref": "main"}}]`)
		},
		"更新の記録を読めない": func(_ *testing.T, s *standup) { delete(s.routes, createdActivity) },
	} {
		t.Run(name+"なら、ほかの設定は適用し、パターンは足さずに失敗する", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			s.created(t)
			edit(t, s)
			s.routes[envListPath(1)] = ok(mustReplace(t, s.routes[envListPath(1)].body, `{"name": "copilot", "protection_rules": [], "can_admins_bypass": false`, `{"name": "copilot", "protection_rules": [], "can_admins_bypass": true`))
			s.routes["PUT /repos/o/r/environments/copilot"] = ok(`{}`)
			_, f, err := syncOnly(t, s, onlyEnvironments)
			want := errNotConfirmed
			if name == "更新の記録を読めない" {
				want = ghactions.ErrAPI
			}
			require.ErrorIs(t, err, want)
			require.ErrorContains(t, err, "main を x-plan のパターンへ足していません")
			assert.Equal(t, []string{"PUT /repos/o/r/environments/copilot"}, targets(f.writes()))
		})
	}

	t.Run("既に許していれば、ブランチが無くても、消しも足しもしない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		_, f, err := syncOnly(t, s, onlyEnvironments)
		require.NoError(t, err)
		assert.Empty(t, f.writes())
	})

	t.Run("plan の environment が無ければ、作るが、ブランチは足さない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[envListPath(1)] = ok(mustReplace(t, s.routes[envListPath(1)].body, `{"name": "x-plan",`, `{"name": "stray",`))
		s.routes[policyPath("stray", 1)] = ok(planWithoutMain)
		s.routes["PUT /repos/o/r/environments/x-plan"] = ok(`{}`)
		s.routes[standupPattern] = ok(`{}`)
		_, f, err := syncOnly(t, s, onlyEnvironments)
		require.NoError(t, err)
		w := f.writes()
		require.Len(t, w, 4)
		for _, r := range w {
			assert.NotContains(t, r.body, `"main"`)
		}
	})

	t.Run("ブランチがまだ無ければ、その ruleset だけを作らない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[rulesetListPath(1)] = ok(`[{"id": 7, "name": "release", "source_type": "Repository"}]`)
		s.routes["POST /repos/o/r/rulesets"] = ok(`{}`)
		out, f, err := syncOnly(t, s, onlyRuleset)
		require.NoError(t, err)
		w := f.writes()
		require.Len(t, w, 1)
		assert.Contains(t, w[0].body, `"name":"hotfix"`)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		last := lines[len(lines)-1]
		assert.Contains(t, last, "ruleset main は、ブランチ main がまだ無いので適用していません")
		assert.Contains(t, last, "make setup-deploy-branch-create DEPLOY_ENV=x")
	})

	t.Run("ブランチが無く ruleset だけが在れば、消さずに名前を出す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[rulesetListPath(1)] = ok("[" + liveRulesetList + "]")
		out, f, err := syncOnly(t, s, onlyRuleset)
		require.NoError(t, err)
		assert.Empty(t, f.writes())
		assert.Contains(t, out, "ブランチ main が無いのに、ruleset main（9）が在ります。消していません")
	})

	t.Run("ブランチが在れば、その ruleset を作る", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[standupBranches] = ok(`[{"name": "release/v1"}, {"name": "main"}]`)
		s.routes["POST /repos/o/r/rulesets"] = ok(`{}`)
		_, f, err := syncOnly(t, s, onlyRuleset)
		require.NoError(t, err)
		w := f.writes()
		require.Len(t, w, 1)
		assert.Contains(t, w[0].body, `"name":"main"`)
	})

	hotfixOnly := ok(`[{"id": 8, "name": "hotfix", "source_type": "Repository"}]`)

	t.Run("リリース線の ruleset がまだ無くても、線の検証の run が在れば作る", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[rulesetListPath(1)] = hotfixOnly
		s.routes["POST /repos/o/r/rulesets"] = ok(`{}`)
		_, f, err := syncOnly(t, s, onlyRuleset)
		require.NoError(t, err)
		w := f.writes()
		require.Len(t, w, 1)
		assert.Contains(t, w[0].body, `"name":"release"`)
	})

	t.Run("リリース線の ruleset がまだ無く、線の検証の run も無ければ、1つも書かずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[rulesetListPath(1)] = hotfixOnly
		maps.Copy(s.routes, lineRoutes(t, testLine, s.sha))
		_, f, err := syncOnly(t, s, onlyRuleset)
		require.ErrorIs(t, err, errNoLineRun)
		assert.Empty(t, f.writes())
	})

	t.Run("リリース線の ruleset が在れば、線の検証の run を問わずに当て直す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[rulesetListPath(1)] = ok(`[{"id": 7, "name": "release", "source_type": "Repository"}]`)
		s.routes["POST /repos/o/r/rulesets"] = ok(`{}`)
		delete(s.routes, runsTarget(bundledSource, testLine, s.sha))
		_, f, err := syncOnly(t, s, onlyRuleset)
		require.NoError(t, err)
		assert.Len(t, f.writes(), 1)
	})

	t.Run("ブランチの有無を読めなければ、ruleset を1つも書かずに失敗する", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, standupBranches)
		_, f, err := syncOnly(t, s, onlyRuleset)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		assert.Empty(t, f.writes())
	})
}

func Test_drift_bringingUp(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, s *standup) (string, error) {
		t.Helper()
		s.routes[rulesetListPath(1)] = ok("[" + liveRulesetList + "]")
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		err := drift(context.Background(), s.root, c, repo, &out)
		assert.Empty(t, f.writes())
		return out.String(), err
	}

	t.Run("まだ許していないことは、名指して出し、ずれに数えない", func(t *testing.T) {
		t.Parallel()
		out, err := check(t, newStandup(t))
		require.NoError(t, err)
		assert.Contains(t, out, "作成を確かめるまで許していません（ずれには数えない）: x-plan")
	})

	allowed := func(t *testing.T) *standup {
		t.Helper()
		s := newStandup(t)
		s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		return s
	}

	t.Run("適用を飛ばした ruleset は、ずれとして報せる", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		_, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		require.ErrorIs(t, drift(context.Background(), s.root, c, repo, &out), errDrift)
		assert.Contains(t, out.String(), "ruleset main: 宣言の ruleset が実在しません")
	})

	t.Run("無いブランチを許していれば、ずれとする", func(t *testing.T) {
		t.Parallel()
		out, err := check(t, allowed(t))
		require.ErrorIs(t, err, errDrift)
		assert.Contains(t, out, "environment x-plan: 無いブランチ main を許しています")
	})

	t.Run("在るブランチを許していれば、ずれは無い", func(t *testing.T) {
		t.Parallel()
		s := allowed(t)
		s.routes[standupBranches] = ok(`[{"name": "release/v1"}, {"name": "main"}]`)
		out, err := check(t, s)
		require.NoError(t, err)
		assert.NotContains(t, out, "🟡")
	})

	t.Run("許しているブランチの有無を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		s := allowed(t)
		delete(s.routes, standupBranches)
		_, err := check(t, s)
		require.ErrorIs(t, err, ghactions.ErrAPI)
	})
}

func Test_checkBringingUpReviewers(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, src string) (string, error) {
		t.Helper()
		_, env, err := readEnvironments(writeFile(t, t.TempDir(), "e.json", src))
		return env, err
	}

	t.Run("名指しが無ければ空", func(t *testing.T) {
		t.Parallel()
		env, err := read(t, environmentsFixture)
		require.NoError(t, err)
		assert.Empty(t, env)
	})

	t.Run("承認者を置く environment の全部に在れば、その env を返す", func(t *testing.T) {
		t.Parallel()
		env, err := read(t, named(t, environmentsFixture, standupApprovers...))
		require.NoError(t, err)
		assert.Equal(t, "x", env)
	})

	for i, missing := range standupApprovers {
		t.Run(missing+"に無ければ、それを名指して失敗する", func(t *testing.T) {
			t.Parallel()
			rest := append(append([]string{}, standupApprovers[:i]...), standupApprovers[i+1:]...)
			_, err := read(t, named(t, environmentsFixture, rest...))
			require.ErrorIs(t, err, errDeclaration)
			assert.ErrorContains(t, err, missing+" にありません")
		})
	}

	for _, extra := range []string{"x-plan", "x-ops-approve"} {
		t.Run(extra+"に在れば失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := read(t, named(t, environmentsFixture, append([]string{extra}, standupApprovers...)...))
			require.ErrorIs(t, err, errDeclaration)
		})
	}

	t.Run("宣言の行ごと無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		src := named(t, environmentsFixture, standupApprovers...)
		src = mustReplace(t, src, `  {"name": "x-unlock", `+standupKey+`, "deploy_from": "deploy-branch", "can_admins_bypass": false},`+"\n", "")
		_, err := read(t, src)
		require.ErrorIs(t, err, errDeclaration)
		assert.ErrorContains(t, err, "environment x-unlock の宣言がありません")
	})

	t.Run("merge を承認とする env でも、ops-apply に求める", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, bringup.ApproverEnvironments("dev"), "dev-ops-apply")
		assert.NotContains(t, bringup.ApproverEnvironments("dev"), "dev-ops-approve")
	})
}

func Test_checkNamedMark(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		marked bool
		named  string
		fails  bool
	}{
		"印も名指しも無い":    {false, "", false},
		"名指しだけが在る":    {false, "dev", false},
		"印の env を名指す": {true, "dev", false},
		"印だけが在る":      {true, "", true},
		"別の env を名指す": {true, "stg", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := checkNamedMark(lineBranches(branchdecl.DeployBranch{Branch: "develop", Env: "dev", BringingUp: c.marked}), c.named)
			if c.fails {
				require.ErrorIs(t, err, errDeclaration)
				return
			}
			require.NoError(t, err)
		})
	}
}

func Test_loadDesired_bringingUp(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, envs string) (reviewed, withheld []string) {
		t.Helper()
		root := writeStandupTree(t)
		writeFile(t, root, environmentsFile, envs)
		want, err := loadDesired(root)
		require.NoError(t, err)
		for _, e := range want.Envs {
			if e.Reviewers {
				reviewed = append(reviewed, e.Name)
			}
			if e.Withheld != "" {
				withheld = append(withheld, e.Name+" "+e.Withheld)
			}
		}
		return reviewed, withheld
	}

	t.Run("名指しが在れば、立ち上げの承認者を足し、plan のパターンを保留する", func(t *testing.T) {
		t.Parallel()
		reviewed, withheld := load(t, named(t, environmentsFixture, standupApprovers...))
		assert.ElementsMatch(t, append([]string{"x-ops-approve"}, standupApprovers...), reviewed)
		assert.Equal(t, []string{"x-plan main"}, withheld)
	})

	t.Run("名指しが無ければ、常設の承認者だけが残る", func(t *testing.T) {
		t.Parallel()
		reviewed, withheld := load(t, environmentsFixture)
		assert.Equal(t, []string{"x-ops-apply", "x-ops-approve"}, reviewed)
		assert.Empty(t, withheld)
	})
}
