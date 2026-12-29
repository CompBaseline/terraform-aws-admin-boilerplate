package main

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_runContract(t *testing.T) {
	t.Parallel()

	t.Run("GitHub の入力も宣言も無しに、受付が探す名前と output の鍵を出して 0", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		code := run([]string{"contract"}, func(string) string { return "" }, nil, testRoot, t.TempDir(), fixedNow, &out)
		require.Equal(t, 0, code, out.String())
		assert.Equal(t, strings.Join([]string{
			"promotion-lock: contract job terraform-apply.yaml apply-admin-identity",
			"promotion-lock: contract job terraform-apply.yaml apply-admin-workload",
			"promotion-lock: contract job deploy-gate-admin.yaml deploy-source-check-admin",
			"promotion-lock: contract event terraform-apply.yaml push",
			"promotion-lock: contract event deploy-gate-admin.yaml pull_request",
			"promotion-lock: contract event admin-recovery-approve.yaml workflow_dispatch",
			"promotion-lock: contract artifact-file deploy-gate-admin.yaml promotion-lock.json",
			"promotion-lock: contract artifact-name deploy-gate-admin.yaml promotion-lock-${{ github.run_attempt }}",
			"promotion-lock: contract run-name admin-recovery-approve.yaml admin-recovery base=${{ inputs.base }} run=${{ inputs.run }} attempt=${{ inputs.attempt }} pr=${{ inputs.pr }} head=${{ inputs.head }}",
			"promotion-lock: contract output deploy-gate-admin.yaml pr",
			"promotion-lock: contract output deploy-gate-admin.yaml head_sha",
			"promotion-lock: contract output deploy-gate-admin.yaml base_sha",
			"promotion-lock: contract output deploy-gate-admin.yaml apply_run_id",
			"promotion-lock: contract output deploy-gate-admin.yaml apply_run_attempt",
			"promotion-lock: contract output deploy-gate-admin.yaml apply_head_sha",
			"promotion-lock: contract output deploy-gate-admin.yaml mode",
		}, "\n")+"\n", out.String())
	})

	t.Run("引数を取らない", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runContract([]string{"x"}, &bytes.Buffer{}), errUsage)
	})
}

func Test_contractLines(t *testing.T) {
	t.Parallel()

	t.Run("output の鍵は、gate が GITHUB_OUTPUT へ書く鍵と同じ集合", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		env := gateEnv(dir)
		require.NoError(t, runGate(okWorld().api(), nil, getenvOf(env), "admin", testOwner, &bytes.Buffer{}))
		written, err := os.ReadFile(env["GITHUB_OUTPUT"])
		require.NoError(t, err)
		var keys []string
		for _, kv := range strings.Split(strings.TrimSpace(string(written)), "\n") {
			k, _, _ := strings.Cut(kv, "=")
			keys = append(keys, "output deploy-gate-admin.yaml "+k)
		}
		var got []string
		for _, l := range contractLines() {
			if strings.HasPrefix(l, "output ") {
				got = append(got, l)
			}
		}
		require.NotEmpty(t, keys)
		assert.Equal(t, keys, got)
	})

	t.Run("artifact の名前の式を attempt で評価した名前の artifact を、check の readArtifact がその attempt で読む", func(t *testing.T) {
		t.Parallel()
		a := artifactOf(t, 900, gateRun, 2, normalVerdict())
		a.name = strings.ReplaceAll(artifactNameExpr, "${{ github.run_attempt }}", "2")
		w := okWorld()
		w.artifacts = []artifact{a}
		v, err := readArtifact(w.api(), gateRun, 2)
		require.NoError(t, err)
		assert.Equal(t, normalVerdict(), v)
	})

	t.Run("run-name の式を入力で評価した値を、受付の recoveryTitle が読み、値を順に取り出す", func(t *testing.T) {
		t.Parallel()
		title := strings.NewReplacer("${{ inputs.base }}", baseSHA, "${{ inputs.run }}", "7", "${{ inputs.attempt }}", "2",
			"${{ inputs.pr }}", "12", "${{ inputs.head }}", headSHA).Replace(recoveryRunName)
		assert.Equal(t, recoveryTitleOf(baseSHA, 7, 2, 12, headSHA), title)
		assert.Equal(t, []string{title, baseSHA, "7", "2", "12", headSHA}, recoveryTitle.FindStringSubmatch(title))
	})

	t.Run("apply の job は、受付が成功を数える job と同じ", func(t *testing.T) {
		t.Parallel()
		var got []string
		for _, l := range contractLines() {
			if strings.HasPrefix(l, "job "+applyWorkflow+" ") {
				got = append(got, strings.TrimPrefix(l, "job "+applyWorkflow+" "))
			}
		}
		assert.Equal(t, applyJobs, got)
	})
}

// failWriter は、n 回目の書き込みから失敗する書き込み先。
type failWriter struct{ n int }

func (w *failWriter) Write(p []byte) (int, error) {
	if w.n--; w.n < 1 {
		return 0, os.ErrClosed
	}
	return len(p), nil
}

// recoveryWorld は、base の apply が失敗し、その attempt を所有者が承認した世界と、その受付の組。
func recoveryWorld() (*world, verdict) {
	w := failedWorld()
	w.approvals = []approval{{id: 1, title: recoveryTitleOf(baseSHA, applyRun, 2, testPR, headSHA), actor: testOwner}}
	v := normalVerdict()
	v.Attempt, v.Mode = 2, "recovery"
	return w, v
}

// Test_contractLines_events は、契約の event の行が、受付が起動のイベントで絞って問う組と同じ集合であることを確かめます。
func Test_contractLines_events(t *testing.T) {
	t.Parallel()
	var events, workflows []string
	for _, l := range contractLines() {
		f := strings.Fields(l)
		if f[0] == "event" {
			events = append(events, f[1]+" "+f[2])
		} else {
			workflows = append(workflows, f[1])
		}
	}
	slices.Sort(events)
	slices.Sort(workflows)
	workflows = slices.Compact(workflows)

	t.Run("通常と回復の、gate と merge-check が問う組と同じ", func(t *testing.T) {
		t.Parallel()
		normal := okWorld().withArtifact(t, normalVerdict())
		recovery, rv := recoveryWorld()
		recovery.withArtifact(t, rv)
		var calls []string
		for _, w := range []*world{normal, recovery} {
			_, err := gate(w.api(), gateReq())
			require.NoError(t, err)
			_, err = mergeCheck(w.api(), mergeReq())
			require.NoError(t, err)
			calls = append(calls, w.calls...)
		}
		assert.Equal(t, askedEvents(t, calls), events)
	})

	t.Run("契約の行が名指す workflow の全部に1つずつ在る", func(t *testing.T) {
		t.Parallel()
		var named []string
		for _, e := range events {
			wf, _, _ := strings.Cut(e, " ")
			named = append(named, wf)
		}
		assert.Equal(t, workflows, named)
	})

	t.Run("行を書けなければ errWrite", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runContract(nil, &failWriter{n: 1}), errWrite)
		require.ErrorIs(t, runContract(nil, &failWriter{n: len(contractLines())}), errWrite)
		require.NoError(t, runContract(nil, &failWriter{n: len(contractLines()) + 1}))
	})
}

// Test_applyState_event は、apply の run の応答の event だけが違うと、gate も merge-check も受け付けないことを確かめます。
func Test_applyState_event(t *testing.T) {
	t.Parallel()
	worlds := map[string]func(t *testing.T) *world{
		"通常": func(t *testing.T) *world { t.Helper(); return okWorld().withArtifact(t, normalVerdict()) },
		"回復": func(t *testing.T) *world {
			t.Helper()
			w, v := recoveryWorld()
			return w.withArtifact(t, v)
		},
	}
	for name, world := range worlds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := world(t)
			w.applyEvent = "workflow_dispatch"
			_, err := gate(w.api(), gateReq())
			require.ErrorIs(t, err, errAPI)
			_, err = mergeCheck(w.api(), mergeReq())
			require.ErrorIs(t, err, errAPI)
		})
	}
}
