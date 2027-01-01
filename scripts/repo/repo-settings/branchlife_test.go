package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
)

var (
	lifeStart = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	lifeSHA   = func(c string) string { return strings.Repeat(c, 40) }
)

// lifeAct は、admin の、始めから minute 分後の更新の記録。
func lifeAct(minute int, kind, before, after string) ghactions.Activity {
	return ghactions.Activity{ID: int64(minute + 1), Before: lifeSHA(before), After: lifeSHA(after), Ref: "refs/heads/admin",
		At: lifeStart.Add(time.Duration(minute) * time.Minute), Type: kind}
}

// lifeRun は、admin の、始めから minute 分後の push の run。
func lifeRun(id int64, minute int, sha string) ghactions.Run {
	return ghactions.Run{ID: id, RunAttempt: 1, HeadSHA: lifeSHA(sha), HeadBranch: "admin", Event: pushEvent,
		Path: ".github/workflows/terraform-apply.yaml", Status: "waiting", CreatedAt: lifeStart.Add(time.Duration(minute) * time.Minute)}
}

func runIDs(rs []ghactions.Run) []int64 {
	out := []int64{}
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

func Test_lifeOf(t *testing.T) {
	t.Parallel()

	created := lifeAct(0, ghactions.ActivityCreation, "0", "a")
	merged := lifeAct(1, ghactions.ActivityMerge, "a", "b")
	pushed := lifeAct(1, "push", "a", "b")
	deleted := lifeAct(2, ghactions.ActivityDeletion, "b", "0")
	again := lifeAct(3, ghactions.ActivityCreation, "0", "a")

	for name, c := range map[string]struct {
		all  []ghactions.Activity
		want branchLife
	}{
		"作っただけなら、更新は無い":                      {[]ghactions.Activity{created}, branchLife{created: created}},
		"昇格の merge は更新で、昇格を受けたことになる":         {[]ghactions.Activity{created, merged}, branchLife{created: created, updates: []ghactions.Activity{merged}, promoted: true}},
		"直に push された更新は、昇格ではない":              {[]ghactions.Activity{created, pushed}, branchLife{created: created, updates: []ghactions.Activity{pushed}}},
		"作り直した後は、新しい作成から数える":                 {[]ghactions.Activity{created, pushed, deleted, again}, branchLife{created: again}},
		"消える前のブランチが受けた昇格も、この名前が昇格を受けたことに数える": {[]ghactions.Activity{created, merged, deleted, again}, branchLife{created: again, promoted: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := lifeOf("admin", c.all)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, all := range map[string][]ghactions.Activity{
		"記録が無ければ":    nil,
		"最後の記録が削除なら": {created, pushed, deleted},
	} {
		t.Run(name+"、ブランチは無い", func(t *testing.T) {
			t.Parallel()
			_, err := lifeOf("admin", all)
			assertOnlySentinel(t, err, errNoBranchRecord)
		})
	}
}

func Test_splitRuns(t *testing.T) {
	t.Parallel()

	l := branchLife{created: lifeAct(10, ghactions.ActivityCreation, "0", "a"),
		updates: []ghactions.Activity{lifeAct(20, ghactions.ActivityMerge, "a", "b"), lifeAct(30, "push", "b", "c")}}

	t.Run("作成と昇格の merge の push の run だけを、その更新に当てる", func(t *testing.T) {
		t.Parallel()
		dispatched := lifeRun(6, 25, "b")
		dispatched.Event = "workflow_dispatch"
		got := splitRuns(l, []ghactions.Run{
			lifeRun(1, 10, "a"), // 作成と同じ時刻
			lifeRun(2, 11, "a"),
			lifeRun(3, 9, "a"), // 同じ commit から作った、消える前のブランチの run
			lifeRun(4, 21, "b"),
			lifeRun(5, 19, "b"), // merge より前
			dispatched,
			lifeRun(7, 31, "c"), // 昇格でない更新
			lifeRun(8, 40, "d"), // 記録に無い commit
		})
		assert.Equal(t, []int64{1, 2}, runIDs(got.created))
		assert.Equal(t, []int64{4}, runIDs(got.promoted))
		assert.Equal(t, []int64{3, 5, 6, 7, 8}, runIDs(got.stray))
	})

	t.Run("前の commit へ戻す更新の run は、sha が同じ作成や merge の run に数えない", func(t *testing.T) {
		t.Parallel()
		back := branchLife{created: lifeAct(10, ghactions.ActivityCreation, "0", "a"), updates: []ghactions.Activity{
			lifeAct(20, ghactions.ActivityMerge, "a", "b"), lifeAct(30, "push", "b", "a"), lifeAct(40, ghactions.ActivityMerge, "a", "b"), lifeAct(50, "push", "b", "b")}}
		got := splitRuns(back, []ghactions.Run{lifeRun(1, 11, "a"), lifeRun(2, 31, "a"), lifeRun(3, 21, "b"), lifeRun(4, 41, "b"), lifeRun(5, 51, "b")})
		assert.Equal(t, []int64{1}, runIDs(got.created))
		assert.Equal(t, []int64{3, 4}, runIDs(got.promoted))
		assert.Equal(t, []int64{2, 5}, runIDs(got.stray))
	})

	t.Run("run が無ければ、どれも空", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, lifeRuns{}, splitRuns(l, nil))
	})
}

// lifeRoutes は、admin の更新の記録と run の一覧を返す経路。
func lifeRoutes(t *testing.T, acts []ghactions.Activity, runs []ghactions.Run) map[string]fakeResponse {
	t.Helper()
	enc := func(v any) string {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return string(b)
	}
	base := "GET /repos/" + repo
	return map[string]fakeResponse{
		base + "/activity?" + url.Values{"ref": {"refs/heads/admin"}, "direction": {"asc"}, "per_page": {"100"}}.Encode(): ok(enc(append([]ghactions.Activity{}, acts...))),
		base + "/actions/runs?" + url.Values{"branch": {"admin"}, "per_page": {"1"}}.Encode():                             ok(fmt.Sprintf(`{"total_count": %d}`, len(runs))),
		base + "/actions/runs?" + url.Values{"branch": {"admin"}, "per_page": {"100"}}.Encode():                           ok(enc(map[string]any{"total_count": len(runs), "workflow_runs": append([]ghactions.Run{}, runs...)})),
	}
}

func Test_judgeBranchRuns(t *testing.T) {
	t.Parallel()

	l := branchLife{created: lifeAct(0, ghactions.ActivityCreation, "0", "a")}
	runs := []ghactions.Run{lifeRun(1, 0, "a")}
	admin := branchdecl.DeployBranch{Branch: "admin", Env: "admin"}
	t.Run("渡した記録と run だけで判定する", func(t *testing.T) {
		t.Parallel()
		file := func(string) (string, error) { return runs[0].Path, nil }
		require.NoError(t, judgeBranchRuns(admin, l, runs, file, &bytes.Buffer{}))
		assertOnlySentinel(t, judgeBranchRuns(admin, l, append(slices.Clone(runs), lifeRun(2, 1, "d")), file, &bytes.Buffer{}), errStrayRuns)
	})
	t.Run("作成した commit の workflow を読めなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()
		err := judgeBranchRuns(admin, l, runs, func(string) (string, error) { return "", errSourceGit }, &bytes.Buffer{})
		require.ErrorIs(t, err, errSourceGit)
	})
}

func Test_checkBranchRuns(t *testing.T) {
	t.Parallel()

	admin := branchdecl.DeployBranch{Branch: "admin", Env: "admin"}
	created := lifeAct(0, ghactions.ActivityCreation, "0", "a")
	merged := lifeAct(5, ghactions.ActivityMerge, "a", "b")
	check := func(t *testing.T, routes map[string]fakeResponse) (string, error) {
		t.Helper()
		_, c := newFakeGitHub(t, routes)
		a, err := newPromotionAPI(c, repo)
		require.NoError(t, err)
		var out bytes.Buffer
		err = checkBranchRuns(a, admin, func(sha string) (string, error) {
			assert.Equal(t, created.After, sha)
			return ".github/workflows/terraform-apply.yaml", nil
		}, &out)
		return out.String(), err
	}

	t.Run("作成と昇格の run だけなら、件数を出して成功する", func(t *testing.T) {
		t.Parallel()
		out, err := check(t, lifeRoutes(t, []ghactions.Activity{created, merged}, []ghactions.Run{lifeRun(1, 0, "a"), lifeRun(2, 6, "b")}))
		require.NoError(t, err)
		assert.Contains(t, out, "作成（"+lifeSHA("a")+"、2026-12-01T00:00:00Z）の run 1 件、昇格の merge の run 1 件、それ以外 0 件")
		assert.Contains(t, out, "✅")
	})

	t.Run("それ以外の run が在れば、番号を出して失敗する", func(t *testing.T) {
		t.Parallel()
		out, err := check(t, lifeRoutes(t, []ghactions.Activity{created}, []ghactions.Run{lifeRun(1, 0, "a"), lifeRun(77, 1, "d")}))
		assertOnlySentinel(t, err, errStrayRuns)
		assert.Contains(t, out, "- run 77: .github/workflows/terraform-apply.yaml（push、ddddddd、waiting）")
		assert.NotContains(t, out, "✅")
	})

	trivy := lifeRun(3, 0, "a")
	trivy.Path = ".github/workflows/trivy-fs.yaml"
	for name, runs := range map[string][]ghactions.Run{"1件も無ければ": nil, "同じ作成のほかの workflow のものしか無ければ": {trivy}, "昇格の merge のものしか無ければ": {lifeRun(2, 6, "b")}} {
		t.Run("作成の記録が在るのに、run が"+name+"、成功と言わない", func(t *testing.T) {
			t.Parallel()
			out, err := check(t, lifeRoutes(t, []ghactions.Activity{created, merged}, runs))
			assertOnlySentinel(t, err, errNoCreationRun)
			assert.NotContains(t, out, "✅")
		})
	}

	t.Run("ブランチが無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := check(t, lifeRoutes(t, nil, nil))
		assertOnlySentinel(t, err, errNoBranchRecord)
	})

	t.Run("作成の記録が残っていなければ、run を数えずに失敗する", func(t *testing.T) {
		t.Parallel()
		out, err := check(t, lifeRoutes(t, []ghactions.Activity{merged}, []ghactions.Run{lifeRun(2, 6, "b")}))
		require.ErrorIs(t, err, ghactions.ErrAPI)
		assert.Empty(t, out)
	})

	t.Run("run の一覧を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		routes := lifeRoutes(t, []ghactions.Activity{created}, nil)
		for k := range routes {
			if strings.Contains(k, "/actions/runs?") {
				delete(routes, k)
			}
		}
		out, err := check(t, routes)
		require.ErrorIs(t, err, ghactions.ErrAPI)
		assert.Empty(t, out)
	})
}
