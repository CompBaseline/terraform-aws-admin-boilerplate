package main

import (
	"bytes"
	"context"
	"maps"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/checksdecl"
	"scripts/lib/ghactions"
	"scripts/lib/lineshape"
	"scripts/lib/xerrors"
)

const applyFile = ".github/workflows/apply.yaml"

func goodFacts() createdFacts {
	run := lifeRun(1, 0, "a")
	run.Path = applyFile
	other := lifeRun(2, 0, "a")
	other.Path = ".github/workflows/trivy-fs.yaml"
	return createdFacts{
		life: branchLife{created: lifeAct(0, ghactions.ActivityCreation, "0", "a")}, tip: lifeSHA("a"),
		runs: lifeRuns{created: []ghactions.Run{run, other}}, applyFile: applyFile,
	}
}

func Test_createdFacts_problems(t *testing.T) {
	t.Parallel()

	t.Run("条件をすべて満たせば無い。同じ push のほかの workflow は数えない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, goodFacts().problems())
	})

	for name, c := range map[string]struct {
		edit func(*createdFacts)
		want string
	}{
		"ruleset が違う":                        {func(f *createdFacts) { f.ruleset = []string{"X が宣言と異なります"} }, "ruleset: X が宣言と異なります"},
		"記録に昇格の merge が在る":                   {func(f *createdFacts) { f.life.promoted = true }, "既に Pull Request の merge を受けています"},
		"記録に無くても、merge 済みの Pull Request が在る": {func(f *createdFacts) { f.pulls = []int{7} }, "既に Pull Request の merge を受けています"},
		"作成の後に push が在る":                     {func(f *createdFacts) { f.life.updates = []ghactions.Activity{lifeAct(3, "push", "a", "b")} }, "作成の後に更新が在ります: 2026-12-01T00:03:00Z push（aaaaaaa → bbbbbbb）"},
		"先頭が作成した commit でない":                 {func(f *createdFacts) { f.tip = lifeSHA("b") }, "先頭 " + lifeSHA("b") + " が、作成した commit " + lifeSHA("a") + " ではありません"},
		"線の検証が無い":                            {func(f *createdFacts) { f.line = xerrors.New("線の検証なし") }, "昇格の head の条件を満たしません: 線の検証なし"},
		"apply の run が無い":                    {func(f *createdFacts) { f.runs.created = f.runs.created[1:] }, "の run が 0 件です"},
		"apply の run が2件":                    {func(f *createdFacts) { f.runs.created = append(f.runs.created, f.runs.created[0]) }, "の run が 2 件です"},
		"apply の run が、いまの作成のものでない":          {func(f *createdFacts) { f.runs.stray, f.runs.created = f.runs.created, nil }, "の run が 0 件です"},
	} {
		t.Run(name+"なら、それだけを名指す", func(t *testing.T) {
			t.Parallel()
			f := goodFacts()
			c.edit(&f)
			got := f.problems()
			require.Len(t, got, 1)
			assert.Contains(t, got[0], c.want)
		})
	}
}

func Test_writeRecreate(t *testing.T) {
	t.Parallel()

	write := func(f createdFacts) string {
		var out bytes.Buffer
		writeRecreate(&out, "admin", f)
		return out.String()
	}

	t.Run("昇格を受けていなければ、消すものと順を、ほかの workflow と前のブランチの run も含めて出す", func(t *testing.T) {
		t.Parallel()
		f := goodFacts()
		f.runs.stray = []ghactions.Run{lifeRun(9, -5, "a")}
		assert.Contains(t, write(f), "立ち上げの承認者を付けたまま、次の順に消して作り直します: ruleset admin、ブランチ admin、run 1・2・9")
	})

	for name, edit := range map[string]func(*createdFacts){
		"更新の記録":            func(f *createdFacts) { f.life.promoted = true },
		"Pull Request の一覧": func(f *createdFacts) { f.pulls = []int{7} },
	} {
		t.Run(name+"が昇格を示せば、消すものを出さない", func(t *testing.T) {
			t.Parallel()
			f := goodFacts()
			edit(&f)
			got := write(f)
			assert.Contains(t, got, "作り直してはいけません")
			assert.NotContains(t, got, "次の順に消して")
		})
	}
}

// createdRepo は、env x のデプロイブランチ main を、release/v1 の先頭 sha から作った木と、条件をすべて満たす GitHub の経路。
type createdRepo struct {
	root, sha string
	routes    map[string]fakeResponse
}

var createdDeploy = branchdecl.DeployBranch{Branch: "main", Env: "x", From: []string{"release/"}}

func newCreatedRepo(t *testing.T) createdRepo {
	t.Helper()
	root := writeRepo(t, releaseFixture)
	writeShape(t, root, lineshape.Bundled)
	writeFile(t, root, checksdecl.File, checksFixture)
	gitT(t, root, "init", "-q", "-b", "rel")
	gitT(t, root, "add", "-A")
	gitT(t, root, "commit", "-q", "-m", "tree")
	sha := gitT(t, root, "rev-parse", "HEAD")

	act := lifeAct(0, ghactions.ActivityCreation, "0", "a")
	act.After, act.Ref = sha, "refs/heads/main"
	run := lifeRun(1, 0, "a")
	run.HeadSHA, run.HeadBranch, run.Path = sha, "main", applyFile

	base := "GET /repos/" + repo
	routes := lineRoutes(t, testLine, sha, lineRun{})
	maps.Copy(routes, map[string]fakeResponse{
		base:                         ok(`{"default_branch": "release/v1"}`),
		rulesetListPath(1):           ok("[" + liveRulesetList + "]"),
		"GET /repos/o/r/rulesets/9":  ok(liveBody(t, mainFixture, 9)),
		base + "/git/ref/heads/main": ok(`{"object": {"sha": "` + sha + `", "type": "commit"}}`),
		createdActivity:              ok(mustJSON(t, []ghactions.Activity{act})),
		createdPulls:                 ok(`[]`),
		createdRunCount:              ok(`{"total_count": 1}`),
		createdRuns:                  ok(mustJSON(t, map[string]any{"total_count": 1, "workflow_runs": []ghactions.Run{run}})),
	})
	return createdRepo{root: root, sha: sha, routes: routes}
}

var (
	createdActivity = "GET /repos/" + repo + "/activity?" + url.Values{"ref": {"refs/heads/main"}, "direction": {"asc"}, "per_page": {"100"}}.Encode()
	createdPulls    = "GET /repos/" + repo + "/pulls?" + url.Values{"base": {"main"}, "state": {"closed"}, "per_page": {"100"}}.Encode()
	createdRunCount = "GET /repos/" + repo + "/actions/runs?" + url.Values{"branch": {"main"}, "per_page": {"1"}}.Encode()
	createdRuns     = "GET /repos/" + repo + "/actions/runs?" + url.Values{"branch": {"main"}, "per_page": {"100"}}.Encode()
)

func Test_checkCreatedBranch(t *testing.T) {
	t.Parallel()

	check := func(t *testing.T, r createdRepo, d branchdecl.DeployBranch) (string, *fakeGitHub, error) {
		t.Helper()
		f, c := newFakeGitHub(t, r.routes)
		var out bytes.Buffer
		err := checkCreatedBranch(context.Background(), r.root, c, repo, d, realGit, &out)
		return out.String(), f, err
	}

	t.Run("条件をすべて満たせば、次の命令を出して成功し、何も書かない", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		out, f, err := check(t, r, createdDeploy)
		require.NoError(t, err)
		assert.Contains(t, out, "main は "+r.sha+" から作られたままで")
		assert.Contains(t, out, "次は make setup-environments-apply")
		assert.Empty(t, f.writes())
	})

	for name, c := range map[string]struct {
		edit func(*testing.T, *createdRepo)
		want string
	}{
		"承認者数だけが違う": {func(t *testing.T, r *createdRepo) {
			r.routes["GET /repos/o/r/rulesets/9"] = ok(liveBody(t, strings.Replace(mainFixture, `"required_approving_review_count": 1`, `"required_approving_review_count": 0`, 1), 9))
		}, "❌ ruleset: ruleset main: "},
		"ruleset がまだ無い": {func(_ *testing.T, r *createdRepo) {
			r.routes[rulesetListPath(1)] = ok(`[{"id": 7, "name": "release", "source_type": "Repository"}]`)
		}, "宣言の ruleset が実在しません"},
		"線の検証の run が無い": {func(t *testing.T, r *createdRepo) {
			maps.Copy(r.routes, lineRoutes(t, testLine, r.sha))
		}, "昇格の head の条件を満たしません"},
		"デフォルトブランチが from の線でない": {func(_ *testing.T, r *createdRepo) {
			r.routes["GET /repos/"+repo] = ok(`{"default_branch": "main"}`)
		}, "変更を運ぶ線ではありません"},
	} {
		t.Run(name+"なら、名指して失敗する", func(t *testing.T) {
			t.Parallel()
			r := newCreatedRepo(t)
			c.edit(t, &r)
			out, _, err := check(t, r, createdDeploy)
			assertOnlySentinel(t, err, errNotConfirmed)
			assert.Contains(t, out, c.want)
			assert.Contains(t, out, "まだ昇格の merge を受けていません")
			assert.NotContains(t, out, "✅")
		})
	}

	t.Run("bypass_actors が応答に無ければ、何も消さないよう出して失敗する", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		r.routes["GET /repos/o/r/rulesets/9"] = ok(dropField(t, liveBody(t, mainFixture, 9), "bypass_actors"))
		out, _, err := check(t, r, createdDeploy)
		assertOnlySentinel(t, err, errUnobserved)
		assert.Contains(t, out, "ruleset もブランチも消さないでください")
		assert.NotContains(t, out, "次の順に消して")
	})

	for name, key := range map[string]string{
		"更新の記録": createdActivity, "merge 済みの Pull Request": createdPulls, "run の一覧": createdRuns,
		"先頭": "GET /repos/" + repo + "/git/ref/heads/main", "デフォルトブランチ": "GET /repos/" + repo,
		"線の検証の run": "line",
	} {
		t.Run(name+"を読めなければ、満たさないとも作り直せとも言わず、何も消さないよう出して失敗する", func(t *testing.T) {
			t.Parallel()
			r := newCreatedRepo(t)
			if key == "line" {
				delete(r.routes, lineRunsTarget(testLine, r.sha))
			} else {
				delete(r.routes, key)
			}
			out, _, err := check(t, r, createdDeploy)
			assertOnlySentinel(t, err, ghactions.ErrAPI)
			assert.Contains(t, out, "ruleset もブランチも消さないでください")
			assert.NotContains(t, out, "❌")
			assert.NotContains(t, out, "次の順に消して")
		})
	}

	t.Run("昇格を受けていれば、ほかの条件を読まずに、作り直してはいけないと出して失敗する", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		r.routes[createdPulls] = ok(`[{"number": 7, "merged_at": "2026-12-02T00:00:00Z", "base": {"ref": "main"}}]`)
		delete(r.routes, rulesetListPath(1))
		out, _, err := check(t, r, createdDeploy)
		assertOnlySentinel(t, err, errNotConfirmed)
		assert.Contains(t, out, "作り直してはいけません")
	})

	t.Run("ブランチを作っていなければ、作る入口を名指して失敗する", func(t *testing.T) {
		t.Parallel()
		r := newCreatedRepo(t)
		r.routes[createdActivity] = ok(`[]`)
		_, _, err := check(t, r, createdDeploy)
		assertOnlySentinel(t, err, errNoBranchRecord)
	})

	t.Run("env の apply の workflow が、作成した commit の木に無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, _, err := check(t, newCreatedRepo(t), branchdecl.DeployBranch{Branch: "main", Env: "y"})
		assertOnlySentinel(t, err, errNoApplyFile)
	})
}
