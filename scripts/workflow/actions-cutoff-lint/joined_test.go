package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const goLintFile = "../../../.github/workflows/go-lint.yaml"

// joinedCheck は、束ねた検査の step。status は、落ちを出力の status に書いて成功で終わる step か。
type joinedCheck struct {
	id     string
	status bool
}

// joinedJobs は、複数の検査を選びなしで1つの job に束ねた workflow と、その検査の step を走る順に並べたもの。
var joinedJobs = []struct {
	file, job string
	checks    []joinedCheck
}{
	{goLintFile, "go-lint", []joinedCheck{{"golangci", true}, {"gofmt", true}}},
	// test-mapping はテストの前に走る。テストが作業木に書いたファイルを、対応するテストとして数えない。
	{"../../../.github/workflows/go-test.yaml", "go-test", []joinedCheck{{"test-mapping", true}, {"cover-test", true}, {"cover-gate", true}}},
	{"../../../.github/workflows/terraform-gates.yaml", "tf-lint", []joinedCheck{{"tf-static-check", false}, {"tf-fmt-check", false}, {"moved-detect", false}}},
}

// evalRows は、行 rows の実物の結果の欄を、欄が名指す step の結果 runs で評価した RESULTS の本文を返します。
func evalRows(t *testing.T, rows []judgeRow, runs map[string]stepRun) string {
	t.Helper()
	var b strings.Builder
	for _, r := range rows {
		require.Empty(t, r.sel, "選びを持たない job の行が選びの欄を持っています")
		ref, _, ok := resultRef(r.value)
		require.True(t, ok, r.value)
		run, ok := runs[ref]
		require.True(t, ok, "行 %s が検査でない step %s の結果を読んでいます", r.name, ref)
		b.WriteString(r.name + " " + evalResult(t, r.value, run) + "\n")
	}
	return b.String()
}

// runsWith は、検査 id の結果を run に替え、ほかの検査 checks を成功にした、step ごとの結果を返します。id が空なら全部を成功にする。
func runsWith(checks []joinedCheck, id string, run stepRun) map[string]stepRun {
	out := map[string]stepRun{}
	for _, k := range checks {
		out[k.id] = stepRun{"success", ""}
		if k.status {
			out[k.id] = stepRun{"success", "success"}
		}
	}
	if id != "" {
		out[id] = run
	}
	return out
}

// badRuns は、検査 k の、判定が落とすべき結果を返します。
func badRuns(k joinedCheck) []stepRun {
	runs := []stepRun{{"failure", ""}, {"skipped", ""}, {"cancelled", ""}}
	if k.status {
		// 落ちを status に書いて成功で終わった step と、status を書かずに終わった step。
		runs = append(runs, stepRun{"success", "failure"}, stepRun{"success", ""})
	}
	return runs
}

func Test_joinedJudge(t *testing.T) {
	t.Parallel()
	for _, c := range joinedJobs {
		t.Run(filepath.Base(c.file), func(t *testing.T) {
			t.Parallel()
			script, rows := realJudge(t, c.file, c.job)
			ok, out := runRaw(t, script, evalRows(t, rows, runsWith(c.checks, "", stepRun{})))
			assert.True(t, ok, out)
			ok, out = runRaw(t, script, "\n")
			assert.False(t, ok, "判定する行が無い")
			assert.Contains(t, out, "判定する step が1つもありません")
			for _, bad := range c.checks {
				assertRejected(t, script, rows, c.checks, bad)
			}
		})
	}
}

// assertRejected は、検査 bad だけが成功でない結果のどれでも、判定の run が bad を名指して落ちることを確かめます。
func assertRejected(t *testing.T, script string, rows []judgeRow, checks []joinedCheck, bad joinedCheck) {
	t.Helper()
	for _, run := range badRuns(bad) {
		ok, out := runRaw(t, script, evalRows(t, rows, runsWith(checks, bad.id, run)))
		assert.False(t, ok, "%s が %+v でも緑になった", bad.id, run)
		assert.Contains(t, out, "success でない step: "+bad.id)
	}
}

func Test_joinedJudge_order(t *testing.T) {
	t.Parallel()
	for _, c := range joinedJobs {
		t.Run(filepath.Base(c.file), func(t *testing.T) {
			t.Parallel()
			steps := realSteps(t, c.file, c.job)
			from := slices.IndexFunc(steps, func(st *yaml.Node) bool { return scalar(st, "id") == setupID })
			to := slices.IndexFunc(steps, func(st *yaml.Node) bool { return scalar(st, "name") == judgeStep })
			require.Less(t, from, to)
			var want, ids []string
			for _, k := range c.checks {
				want = append(want, k.id)
			}
			for _, st := range steps[from+1 : to] {
				ids = append(ids, scalar(st, "id"))
			}
			assert.Equal(t, want, ids)
		})
	}
}

// 実物の go-lint のコメントの本文を作る step を走らせ、見出しが検査と job の両方の結果で決まることを見る。
func Test_joinedJudge_comment(t *testing.T) {
	t.Parallel()
	steps := realSteps(t, goLintFile, "go-lint")
	i := slices.IndexFunc(steps, func(st *yaml.Node) bool { return scalar(st, "id") == commentID })
	require.GreaterOrEqual(t, i, 0)
	env := mapValue(steps[i], "env")
	assert.Equal(t, "${{ steps.golangci.outputs.status }}", scalar(env, "LINT"))
	assert.Equal(t, "${{ steps.gofmt.outputs.status }}", scalar(env, "FMT"))
	assert.Equal(t, "${{ job.status }}", scalar(env, "JOB_STATUS"))

	for name, c := range map[string]struct{ lint, fmt, job, want string }{
		"全部が成功":                   {"success", "success", "success", "PASS"},
		"検査は成功で job が失敗":          {"success", "success", "failure", "FAIL"},
		"golangci-lint が失敗":       {"failure", "success", "failure", "FAIL"},
		"gofmt が失敗":               {"success", "failure", "failure", "FAIL"},
		"検査は成功で job が打ち切り":        {"success", "success", "cancelled", ""},
		"golangci-lint が失敗して打ち切り": {"failure", "", "cancelled", "FAIL"},
		"gofmt が失敗して打ち切り":         {"success", "failure", "cancelled", "FAIL"},
		"打ち切り":                    {"success", "", "cancelled", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			script := strings.ReplaceAll(scalar(steps[i], "run"), "/tmp/", dir+"/")
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", script)
			cmd.Env = append(os.Environ(), "LINT="+c.lint, "FMT="+c.fmt, "JOB_STATUS="+c.job, "GITHUB_OUTPUT="+filepath.Join(dir, "output"))
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			got, err := os.ReadFile(filepath.Join(dir, "output")) //nolint:gosec // テストの一時ディレクトリ
			if c.want == "" {
				assert.ErrorIs(t, err, os.ErrNotExist, "打ち切りでは見出しを書かない")
				return
			}
			require.NoError(t, err)
			assert.Contains(t, string(got), "Go lint: "+c.want)
		})
	}
}
