package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"scripts/lib/ghactions"
	"scripts/lib/lineshape" // remover:line
)

const mergedMain = `[{"number": 7, "merged_at": "2026-12-02T00:00:00Z", "base": {"ref": "main"}}]`

// drop は、木から path を除いて、デフォルトブランチの先頭を、その commit にします。手元のファイルは残す。
func (s *standup) drop(t *testing.T, path string) {
	t.Helper()
	gitT(t, s.root, "rm", "-q", "--cached", path)
	gitT(t, s.root, "commit", "-q", "-m", "drop")
	s.at(t, gitT(t, s.root, "rev-parse", "HEAD"))
}

// Test_createDeployBranch_unreadable は、作成の要求まで進めると、確かめていない commit か名前からブランチができる応答と木を固定します。
func Test_createDeployBranch_unreadable(t *testing.T) {
	t.Parallel()

	rules := func(page int) string { return "GET " + pagedPath("/repos/o/r/rules/branches/main", page) }
	tip := func(object string) func(*testing.T, *standup) {
		return func(_ *testing.T, s *standup) { s.routes[standupTip] = ok(object) }
	}
	for name, c := range map[string]struct {
		edit func(*testing.T, *standup)
		want error
	}{
		"ブランチに効く規則が null":   {func(_ *testing.T, s *standup) { s.routes[rules(1)] = ok(`null`) }, errUnexpectedResponse},
		"ruleset の一覧が null": {func(_ *testing.T, s *standup) { s.routes[rulesetListPath(1)] = ok(`null`) }, errUnexpectedResponse},
		"merged_at の欠けた行が在る": {func(_ *testing.T, s *standup) {
			s.routes[createdPulls] = ok(`[{"number": 7, "base": {"ref": "main"}}]`)
		}, ghactions.ErrAPI},
		"run の件数が一覧と違う": {func(_ *testing.T, s *standup) { s.routes[createdRunCount] = ok(`{"total_count": 1}`) }, ghactions.ErrAPI},
		"default_branch が空": {func(_ *testing.T, s *standup) {
			s.routes["GET /repos/o/r"] = ok(`{"default_branch": "", "owner": {"id": 42, "type": "User"}}`)
		}, ghactions.ErrAPI},
		"先頭の object が無い":              {tip(`{}`), ghactions.ErrAPI},
		"先頭の sha が無い":                 {tip(`{"object": {}}`), ghactions.ErrAPI},
		"先頭の sha が短い":                 {tip(`{"object": {"sha": "abc"}}`), ghactions.ErrAPI},
		"先頭の sha が41桁":                {tip(`{"object": {"sha": "` + strings.Repeat("a", 41) + `"}}`), ghactions.ErrAPI},
		"先頭の sha が大文字":                {tip(`{"object": {"sha": "` + strings.Repeat("A", 40) + `"}}`), ghactions.ErrAPI},
		"木に environments.json が無い":    {func(t *testing.T, s *standup) { s.drop(t, environmentsFile) }, errSourceGit},
		"木の environments.json が壊れている": {func(t *testing.T, s *standup) { s.recommit(t, environmentsFile, `{`) }, bringup.ErrDecl},
		"木の apply の job の environment を読めない": {func(t *testing.T, s *standup) {
			s.recommit(t, applyFile, mustReplace(t, standupWorkflow, "    environment: x-apply\n", "    environment: {name: x-apply}\n"))
		}, errTrigger},
		"木に env の apply の workflow が2件在る": {func(t *testing.T, s *standup) {
			second := ".github/workflows/apply2.yaml"
			writeFile(t, s.root, second, standupWorkflow)
			s.at(t, commitTree(t, s.root))
			require.NoError(t, os.Remove(filepath.Join(s.root, second)))
		}, errNoApplyFile},
	} {
		t.Run(name+"なら、何も書かずに失敗する", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			c.edit(t, s)
			f, cl := newFakeGitHub(t, s.routes)
			err := createDeployBranch(context.Background(), s.root, cl, repo, "x", &bytes.Buffer{})
			require.ErrorIs(t, err, c.want)
			require.NotErrorIs(t, err, errNotReady)
			assert.Empty(t, f.writes())
		})
	}

	t.Run("規則は2頁目まで読む", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[rules(1)] = ok("[" + strings.TrimSuffix(strings.Repeat(`{"ruleset_id": 77},`, perPage), ",") + "]")
		s.routes[rules(2)] = ok(`[{"ruleset_id": 78}]`)
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		require.ErrorIs(t, createDeployBranch(context.Background(), s.root, c, repo, "x", &out), errNotReady)
		assert.Contains(t, out.String(), "ruleset 78 の規則が")
		assert.Empty(t, f.writes())
	})

	t.Run("branches.json が無ければ、GitHub に問わずに失敗する", func(t *testing.T) {
		t.Parallel()
		f, c := newFakeGitHub(t, map[string]fakeResponse{})
		require.ErrorIs(t, createDeployBranch(context.Background(), t.TempDir(), c, repo, "x", &bytes.Buffer{}), os.ErrNotExist)
		assert.Zero(t, requestCount(f))
	})
}

// remover:begin
// Test_standup_separateShape は、取り除きの検証を別に持つ木では、線の検証だけの成功で、作りも、plan に許しもしないことを確かめます。
func Test_standup_separateShape(t *testing.T) {
	t.Parallel()
	separate := func(t *testing.T) *standup {
		t.Helper()
		s := newStandup(t)
		checks, err := os.ReadFile(filepath.Join(s.root, ".github/settings/checks.json")) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)
		writeShape(t, s.root, lineshape.Separate)
		s.at(t, commitTree(t, s.root))
		writeFile(t, s.root, ".github/settings/checks.json", string(checks))
		maps.Copy(s.routes, sourceRoutes(t, gateSource, testLine, s.sha, lineRun{}))
		maps.Copy(s.routes, sourceRoutes(t, removalSource, testLine, s.sha))
		return s
	}

	t.Run("作らない", func(t *testing.T) {
		t.Parallel()
		s := separate(t)
		f, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		require.ErrorIs(t, createDeployBranch(context.Background(), s.root, c, repo, "x", &out), errNotReady)
		assert.Contains(t, out.String(), "昇格の head の条件を満たしません")
		assert.Empty(t, f.writes())
	})

	t.Run("plan に許さない", func(t *testing.T) {
		t.Parallel()
		s := separate(t)
		s.created(t)
		f, c := newFakeGitHub(t, s.routes)
		require.ErrorIs(t, syncSettings(context.Background(), s.root, c, repo, onlyEnvironments, &bytes.Buffer{}), errNotConfirmed)
		assert.Empty(t, f.writes())
	})
}

// remover:end

func Test_checkUnmoved(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, s *standup, src createSource) error {
		t.Helper()
		want, err := loadDesired(s.root)
		require.NoError(t, err)
		want.OwnerID = 42
		_, c := newFakeGitHub(t, s.routes)
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		return checkUnmoved(context.Background(), c, repo, a, want, src)
	}

	t.Run("変わっていなければ通す", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		require.NoError(t, check(t, s, createSource{line: "release/v1", sha: s.sha}))
	})

	t.Run("同じ commit を指す別の線へデフォルトブランチが移っても errMoved", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		require.ErrorIs(t, check(t, s, createSource{line: "release/v0", sha: s.sha}), errMoved)
	})

	t.Run("先頭を読み直せなければ、変わっていないと言わない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		delete(s.routes, standupTip)
		require.ErrorIs(t, check(t, s, createSource{line: "release/v1", sha: s.sha}), ghactions.ErrAPI)
	})
}

func Test_holdsTerraform(t *testing.T) {
	t.Parallel()
	sha := strings.Repeat("a", 40)
	for name, c := range map[string]struct {
		listing string
		want    bool
	}{
		"通常の .tf が在る":           {"100644 blob b\tenv/x/main.tf\x00", true},
		".tf がシンボリックリンクだけ":      {"120000 blob b\tenv/x/main.tf\x00", false},
		"ほかのファイルだけ":             {"100644 blob b\tenv/x/README.md\x00", false},
		"identity のディレクトリだけが在る": {"040000 tree b\tenv/x/identity\x00", false},
		"何も無い":                  {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := holdsTerraform(func(string, ...string) (string, error) { return c.listing, nil }, "/r", sha, "env/x/")
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("git が失敗すれば、root が無いとは言わない", func(t *testing.T) {
		t.Parallel()
		_, err := holdsTerraform(func(string, ...string) (string, error) { return "", errors.New("exit 128") }, "/r", sha, "env/x/")
		require.ErrorIs(t, err, errSourceGit)
	})
}

// Test_checkCreatedBranch_moving は、読む間に変わる実態と、記録の一方にだけ現れる昇格を固定します。
func Test_checkCreatedBranch_moving(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, r createdRepo, later map[string]fakeResponse) (string, error) {
		t.Helper()
		f, c := newFakeGitHub(t, r.routes)
		maps.Copy(f.later, later)
		var out bytes.Buffer
		err := checkCreatedBranch(context.Background(), r.root, c, repo, createdDeploy, realGit, &out)
		return out.String(), err
	}
	act := func(minute int, kind, before, after string) ghactions.Activity {
		a := lifeAct(minute, kind, "0", "0")
		a.Before, a.After, a.Ref = before, after, "refs/heads/main"
		return a
	}
	zero, other := lifeSHA("0"), lifeSHA("b")

	t.Run("ruleset を読む間に更新され、元の先頭へ戻っていれば、確かめを拒む", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		out, err := check(t, r, map[string]fakeResponse{createdActivity: ok(mustJSON(t, []ghactions.Activity{
			act(0, ghactions.ActivityCreation, zero, r.sha), act(1, "push", r.sha, other), act(2, "force_push", other, r.sha)}))})
		assertOnlySentinel(t, err, errNotConfirmed)
		assert.Contains(t, out, "作成の後に更新が在ります")
	})

	t.Run("読む間に最初の昇格が merge されれば、作り直しを案内しない", func(t *testing.T) {
		t.Parallel()
		out, err := check(t, newCreatedRepo(t), map[string]fakeResponse{createdPulls: ok(mergedMain)})
		assertOnlySentinel(t, err, errNotConfirmed)
		assert.Contains(t, out, "作り直してはいけません")
		assert.NotContains(t, out, "次の順に消して")
	})

	t.Run("merge 済みの Pull Request を、先頭より後に読み直す", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		f, c := newFakeGitHub(t, r.routes)
		require.NoError(t, checkCreatedBranch(context.Background(), r.root, c, repo, createdDeploy, realGit, &bytes.Buffer{}))
		f.mu.Lock()
		defer f.mu.Unlock()
		last := map[string]int{}
		for i, q := range f.requests {
			last[q.method+" "+q.target] = i
		}
		assert.Greater(t, last[createdPulls], last["GET /repos/o/r/git/ref/heads/main"])
	})

	t.Run("先頭が変わり、最後の Pull Request の読み直しが失敗すれば、消す順を出さず、何も消さないよう出す", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		r.routes["GET /repos/o/r/git/ref/heads/main"] = ok(`{"object": {"sha": "` + other + `", "type": "commit"}}`)
		out, err := check(t, r, map[string]fakeResponse{createdPulls: {status: http.StatusInternalServerError, body: `{}`}})
		assertOnlySentinel(t, err, ghactions.ErrAPI)
		assert.Contains(t, out, "ruleset もブランチも消さないでください")
		assert.NotContains(t, out, "次の順に消して")
	})

	t.Run("Pull Request の一覧に無くても、消える前のブランチの記録に merge が在れば、作り直しを案内しない", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		r.routes[createdActivity] = ok(mustJSON(t, []ghactions.Activity{
			act(0, ghactions.ActivityCreation, zero, r.sha), act(1, ghactions.ActivityMerge, r.sha, other),
			act(2, ghactions.ActivityDeletion, other, zero), act(9, ghactions.ActivityCreation, zero, r.sha)}))
		out, err := check(t, r, nil)
		assertOnlySentinel(t, err, errNotConfirmed)
		assert.Contains(t, out, "作り直してはいけません")
	})

	t.Run("作った後に手元で apply の workflow を改名しても、作成の run を数える", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		require.NoError(t, os.Rename(filepath.Join(r.root, applyFile), filepath.Join(r.root, ".github/workflows/renamed.yaml")))
		out, err := check(t, r, nil)
		require.NoError(t, err)
		assert.Contains(t, out, "✅")
	})
}

func Test_checkApprovers_unreadable(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		edit func(*standup)
		want error
	}{
		"environment が0件":   {func(s *standup) { s.routes[envListPath(1)] = ok(`{"total_count": 0, "environments": []}`) }, errApprovers},
		"environment を読めない": {func(s *standup) { delete(s.routes, envListPath(1)) }, errNotFound},
		"組織の CODEOWNERS を読めない": {func(s *standup) {
			s.routes["GET /repos/o/r"] = ok(`{"default_branch": "release/v1", "owner": {"id": 42, "type": "Organization"}}`)
		}, errNotFound},
	} {
		t.Run(name+"なら失敗する", func(t *testing.T) {
			t.Parallel()
			s := newStandup(t)
			c.edit(s)
			_, cl := newFakeGitHub(t, s.routes)
			var out bytes.Buffer
			require.ErrorIs(t, checkApprovers(context.Background(), s.root, cl, repo, &out), c.want)
			assert.NotContains(t, out.String(), "✅")
		})
	}
}

func Test_syncSettings_approvers(t *testing.T) {
	t.Parallel()
	temporary := slices.DeleteFunc(slices.Clone(standupApprovers), func(n string) bool { return n == "x-ops-apply" })
	puts := func(t *testing.T, s *standup) map[string]map[string]any {
		t.Helper()
		for _, n := range temporary {
			s.routes["PUT /repos/o/r/environments/"+n] = ok(`{}`)
		}
		f, c := newFakeGitHub(t, s.routes)
		require.NoError(t, syncSettings(context.Background(), s.root, c, repo, onlyEnvironments, &bytes.Buffer{}))
		out := map[string]map[string]any{}
		for _, w := range f.writes() {
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(w.body), &body))
			out[strings.TrimPrefix(w.target, "/repos/o/r/environments/")] = body
		}
		return out
	}

	t.Run("名指しが在れば、承認者の無い environment の全部に所有者を置く", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.routes[envListPath(1)] = liveRoutes(t)[envListPath(1)]
		got := puts(t, s)
		assert.ElementsMatch(t, temporary, slices.Collect(maps.Keys(got)))
		for name, body := range got {
			assert.Equal(t, []any{map[string]any{"type": "User", "id": 42.0}}, body["reviewers"], name)
			assert.Equal(t, false, body["prevent_self_review"], name)
			assert.Equal(t, false, body["can_admins_bypass"], name)
		}
	})

	t.Run("名指しを外せば、鍵が足した承認者だけを外し、常設のものに触れない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		writeFile(t, s.root, environmentsFile, environmentsFixture)
		s.routes[policyPath("x-plan", 1)] = liveRoutes(t)[policyPath("x-plan", 1)]
		got := puts(t, s)
		assert.ElementsMatch(t, temporary, slices.Collect(maps.Keys(got)))
		for name, body := range got {
			assert.Empty(t, body["reviewers"], name)
		}
	})
}

func Test_syncSettings_patternRejected(t *testing.T) {
	t.Parallel()
	t.Run("GitHub がパターンを拒めば、足したと言わない", func(t *testing.T) {
		t.Parallel()
		s := newStandup(t)
		s.created(t)
		s.routes[standupPattern] = fakeResponse{status: http.StatusInternalServerError, body: `{}`}
		_, c := newFakeGitHub(t, s.routes)
		var out bytes.Buffer
		require.ErrorIs(t, syncSettings(context.Background(), s.root, c, repo, onlyEnvironments, &out), errHTTP)
		assert.NotContains(t, out.String(), "作成を確かめたので")
	})
}

// Test_loadDesired_withheldEverywhere は、立ち上げ中のブランチを、その env の plan だけでなく、どの env の plan でも保留することを
// 確かめます。plan の environment は、すべてのデプロイブランチを許す。
func Test_loadDesired_withheldEverywhere(t *testing.T) {
	t.Parallel()
	t.Run("どの env の plan も保留する", func(t *testing.T) {
		t.Parallel()
		root := writeRequirementRepo(t)
		src, err := os.ReadFile(filepath.Join(root, environmentsFile)) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)
		var rows []map[string]any
		require.NoError(t, json.Unmarshal(src, &rows))
		for _, r := range rows {
			if slices.Contains(bringup.ApproverEnvironments("admin"), fmt.Sprint(r["name"])) {
				r["bringing_up_reviewers"] = []string{"repository-owner"}
			}
		}
		writeFile(t, root, environmentsFile, mustJSON(t, rows))
		want, err := loadDesired(root)
		require.NoError(t, err)
		var withheld []string
		for _, e := range want.Envs {
			if e.Withheld != "" {
				assert.Equal(t, "admin", e.Withheld, e.Name)
				withheld = append(withheld, e.Name)
			}
		}
		plans := make([]string, 0, len(requirementEnvs))
		for _, env := range requirementEnvs {
			plans = append(plans, env+"-plan")
		}
		assert.ElementsMatch(t, plans, withheld)
	})
}

func Test_runBranchCheck_declaration(t *testing.T) {
	t.Parallel()
	broken := t.TempDir()
	writeFile(t, broken, branchesFile, `{`)
	for name, c := range map[string]struct {
		root string
		want error
	}{
		"branches.json が無い":    {t.TempDir(), os.ErrNotExist},
		"branches.json が壊れている": {broken, branchdecl.ErrDeclaration},
	} {
		for _, sub := range []string{subBranchCreated, subBranchRuns} {
			t.Run(sub+": "+name+"なら、GitHub に問わずに失敗する", func(t *testing.T) {
				t.Parallel()
				f, cl := newFakeGitHub(t, map[string]fakeResponse{})
				require.ErrorIs(t, runBranchCheck(context.Background(), sub, c.root, cl, runFlags{repo: repo, env: "x"}, &bytes.Buffer{}), c.want)
				assert.Zero(t, requestCount(f))
			})
		}
	}
}
