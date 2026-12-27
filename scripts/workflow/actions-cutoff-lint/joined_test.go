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

// joinedJobs は、複数の検査を選びなしで1つの job に束ねた workflow と、その検査の step の id を走る順に並べたもの。
var joinedJobs = []struct {
	file, job string
	checks    []string
}{
	{goLintFile, "go-lint", []string{"golangci", "gofmt"}},
	// test-mapping はテストの前に走る。テストが作業木に書いたファイルを、対応するテストとして数えない。
	{"../../../.github/workflows/go-test.yaml", "go-test", []string{"test-mapping", "cover-test", "cover-gate"}},
	{"../../../.github/workflows/terraform-gates.yaml", "tf-lint", []string{"tf-static-check", "tf-fmt-check", "moved-detect"}},
}

// evalRows は、行 rows の実物の結果の欄を、step ごとの結果 step で評価した RESULTS の本文を返します。
func evalRows(t *testing.T, rows []judgeRow, step func(judgeRow) stepRun) string {
	t.Helper()
	var b strings.Builder
	for _, r := range rows {
		require.Empty(t, r.sel, "選びを持たない job の行が選びの欄を持っています")
		b.WriteString(r.name + " " + evalResult(t, r.value, step(r)) + "\n")
	}
	return b.String()
}

func Test_joinedJudge(t *testing.T) {
	t.Parallel()
	for _, c := range joinedJobs {
		t.Run(filepath.Base(c.file), func(t *testing.T) {
			t.Parallel()
			script, rows := realJudge(t, c.file, c.job)
			passed := stepRun{"success", "success"}

			ok, out := runRaw(t, script, evalRows(t, rows, func(judgeRow) stepRun { return passed }))
			assert.True(t, ok, out)
			ok, out = runRaw(t, script, "\n")
			assert.False(t, ok, "判定する行が無い")
			assert.Contains(t, out, "判定する step が1つもありません")
			for _, bad := range rows {
				_, kind, _ := resultRef(bad.value)
				runs := []stepRun{{"failure", ""}, {"skipped", ""}, {"cancelled", ""}}
				if kind == kindStatus || kind == kindSkipStatus {
					// 落ちを status に書いて成功で終わる step と、status を書かずに終わった step。
					runs = append(runs, stepRun{"success", "failure"}, stepRun{"success", ""})
				}
				for _, run := range runs {
					ok, out := runRaw(t, script, evalRows(t, rows, func(r judgeRow) stepRun {
						if r == bad {
							return run
						}
						return passed
					}))
					assert.False(t, ok, "%s が %+v でも緑になった", bad.name, run)
					assert.Contains(t, out, "success でない step: "+bad.name)
				}
			}
		})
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
			var ids []string
			for _, st := range steps[from+1 : to] {
				ids = append(ids, scalar(st, "id"))
			}
			assert.Equal(t, c.checks, ids)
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
		"全部が成功":             {"success", "success", "success", "PASS"},
		"検査は成功で job が失敗":    {"success", "success", "failure", "FAIL"},
		"golangci-lint が失敗": {"failure", "success", "failure", "FAIL"},
		"gofmt が失敗":         {"success", "failure", "failure", "FAIL"},
		"打ち切り":              {"success", "", "cancelled", ""},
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
