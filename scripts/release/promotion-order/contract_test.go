package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
)

func Test_runContract(t *testing.T) {
	t.Parallel()

	t.Run("先行を持つ宛先ごとに、先行の apply の workflow と両 root の job を出し、GitHub の入力は要らない", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".github", "settings"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, branchdecl.File), []byte(branchesJSON), 0o600))
		var out bytes.Buffer
		code := run([]string{"contract"}, func(string) string { return "" }, nil, testRoot, dir, &out)
		require.Equal(t, 0, code, out.String())
		assert.Equal(t, strings.Join([]string{
			"promotion-order: contract production develop terraform-apply-dev.yaml apply-dev-identity",
			"promotion-order: contract production develop terraform-apply-dev.yaml apply-dev-workload",
			"promotion-order: contract production staging terraform-apply-stg.yaml apply-stg-identity",
			"promotion-order: contract production staging terraform-apply-stg.yaml apply-stg-workload",
			"promotion-order: contract event terraform-apply-dev.yaml push",
			"promotion-order: contract event terraform-apply-stg.yaml push",
			"promotion-order: verdict accept",
		}, "\n")+"\n", out.String())
	})

	t.Run("契約は gate が探す先行の名前と同じ", func(t *testing.T) {
		t.Parallel()
		dir := writeDecl(t)
		ps, err := predecessors(readDecl(t, dir), "production", dir)
		require.NoError(t, err)
		var out bytes.Buffer
		require.NoError(t, runContract(dir, nil, &out))
		for _, p := range ps {
			for _, j := range p.jobs {
				assert.Contains(t, out.String(), "production "+p.branch+" "+p.workflow+" "+j+"\n")
			}
		}
	})

	t.Run("prd が宣言に在るのに先行を持つ宛先が無ければ、0件の契約で成功しない", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".github", "settings"), 0o750))
		decl := strings.Replace(branchesJSON, `, "after": ["develop", "staging"]`, "", 1)
		require.NotEqual(t, branchesJSON, decl)
		require.NoError(t, os.WriteFile(filepath.Join(dir, branchdecl.File), []byte(decl), 0o600))
		var out bytes.Buffer
		err := runContract(dir, nil, &out)
		require.ErrorIs(t, err, errUsage)
		assert.Empty(t, out.String())
	})

	t.Run("prd が宣言に無く、先行を持つ宛先も無ければ、照らすものが無いことだけを述べて成功する", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".github", "settings"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, branchdecl.File), []byte(noPrdDecl(t)), 0o600))
		var out bytes.Buffer
		assert.Zero(t, run([]string{"contract"}, func(string) string { return "" }, nil, testRoot, dir, &out))
		assert.Equal(t, "promotion-order: contract none\npromotion-order: verdict accept\n", out.String())
	})

	t.Run("宣言を読めなければ入力の誤り", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runContract(t.TempDir(), nil, &bytes.Buffer{}), errUsage)
	})

	t.Run("引数を取らない", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runContract(writeDecl(t), []string{"x"}, &bytes.Buffer{}), errUsage)
	})
}

func Test_predecessorsOf(t *testing.T) {
	t.Parallel()

	t.Run("木を読まずに、先行と apply の workflow と job を返す", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".github", "settings"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, branchdecl.File), []byte(branchesJSON), 0o600))
		ps, err := predecessorsOf(readDecl(t, dir), "production")
		require.NoError(t, err)
		assert.Equal(t, []predecessor{devPred(), stgPred()}, ps)
	})

	t.Run("先行を持たない宛先は入力の誤り", func(t *testing.T) {
		t.Parallel()
		_, err := predecessorsOf(readDecl(t, writeDecl(t)), "staging")
		require.ErrorIs(t, err, errUsage)
	})
}

// noPrdDecl は、branchesJSON から prd の env と先行を外し、基点を admin に移した宣言を返します。
func noPrdDecl(t *testing.T) string {
	t.Helper()
	row := `    { "branch": "production", "env": "prd", "from": ["release/"], "release_base": true, "after": ["develop", "staging"] },` + "\n"
	decl := strings.Replace(branchesJSON, row, "", 1)
	require.NotEqual(t, branchesJSON, decl)
	decl = strings.Replace(decl, `"env": "admin", "from": ["release/"] }`, `"env": "admin", "from": ["release/"], "release_base": true }`, 1)

	return decl
}

// failWriter は、n 回目の書き込みだけが失敗する書き込み先。
type failWriter struct{ n int }

func (w *failWriter) Write(p []byte) (int, error) {
	if w.n--; w.n == 0 {
		return 0, os.ErrClosed
	}
	return len(p), nil
}

// Test_runContract_events は、契約の event の行が、受付が起動のイベントで絞って問う workflow の全部と同じ集合であることを確かめます。
func Test_runContract_events(t *testing.T) {
	t.Parallel()
	contract := func(t *testing.T) (events, workflows []string) {
		t.Helper()
		var out bytes.Buffer
		require.NoError(t, runContract(writeDecl(t), nil, &out))
		for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			f := strings.Fields(l)
			if f[2] == "event" {
				events = append(events, f[3]+" "+f[4])
			} else {
				workflows = append(workflows, f[4])
			}
		}
		return events, slices.Compact(workflows)
	}

	t.Run("両方の先行の判定・失敗の後の読み直し・成功の後の読み直しで問う組と同じ", func(t *testing.T) {
		t.Parallel()
		w := okWorld().withStaging("completed", "success", "success")
		w.applies["develop/"+devTip] = []run1{{id: 500, attempt: 1, status: "completed", identity: "success", workload: "failure"}}
		got, _, err := decide(w.api(), []predecessor{devPred(), stgPred()}, headSHA)
		require.NoError(t, err)
		assert.Equal(t, "staging", got.branch)
		assert.Equal(t, 5, w.runReads, "develop の判定と読み直し、staging の判定と2回の読み直し")
		events, _ := contract(t)
		assert.Equal(t, askedEvents(t, w.calls), events)
	})

	t.Run("契約の行が名指す workflow の全部に在る", func(t *testing.T) {
		t.Parallel()
		events, workflows := contract(t)
		require.Len(t, workflows, 2)
		for i, wf := range workflows {
			assert.Equal(t, wf+" push", events[i])
		}
	})

	t.Run("どの行を書けなくても errWrite", func(t *testing.T) {
		t.Parallel()
		for n := 1; n <= 6; n++ {
			require.ErrorIs(t, runContract(writeDecl(t), nil, &failWriter{n: n}), errWrite, n)
		}
		require.NoError(t, runContract(writeDecl(t), nil, &failWriter{n: 7}))

		none := writeDecl(t)
		require.NoError(t, os.WriteFile(filepath.Join(none, branchdecl.File), []byte(noPrdDecl(t)), 0o600))
		require.ErrorIs(t, runContract(none, nil, &failWriter{n: 1}), errWrite)
	})
}

// Test_decide_rowEvent は、run の一覧の応答の event だけが違うと、どの読み取りでも成立に数えないことを確かめます。
func Test_decide_rowEvent(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		read     int
		workload string
	}{
		"判定":                {1, "success"},
		"成功の後の apply の読み直し": {2, "success"},
		"成功の後の一覧の読み直し":      {3, "success"},
		"失敗の後の読み直し":         {2, "failure"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := okWorld()
			w.applies["develop/"+devTip][0].workload = c.workload
			w.rowEvent = map[int]string{c.read: "workflow_dispatch"}
			_, rs, err := decide(w.api(), []predecessor{devPred()}, headSHA)
			require.ErrorIs(t, err, ghactions.ErrAPI)
			require.Len(t, rs, 1)
			assert.Equal(t, stateUnknown, rs[0].state)
			assert.Contains(t, rs[0].reason, "問いと合いません")
			assert.Equal(t, c.read, w.runReads)
		})
	}
}
