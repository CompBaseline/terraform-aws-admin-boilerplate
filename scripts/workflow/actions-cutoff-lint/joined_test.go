package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 複数の検査を選びなしで1つの job に束ねた workflow の、実物の判定の step を走らせる。
func Test_joinedJudge(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, job string
		checks    []string
	}{
		{"go-lint.yaml", "go-lint", []string{"golangci", "gofmt"}},
		{"go-test.yaml", "go-test", []string{"test-mapping", "cover-test", "cover-gate"}},
		{"terraform-gates.yaml", "tf-lint", []string{"tf-static-check", "tf-fmt-check", "moved-detect"}},
	} {
		t.Run(c.file, func(t *testing.T) {
			t.Parallel()
			script, rows := realJudge(t, "../../../.github/workflows/"+c.file, c.job)
			var names []string
			for _, r := range rows {
				names = append(names, r.name)
			}
			require.Equal(t, c.checks, names)
			results := func(bad, result string) string {
				var b strings.Builder
				for _, n := range names {
					v := "success"
					if n == bad {
						v = result
					}
					b.WriteString(n + " " + v + "\n")
				}
				return b.String()
			}

			ok, out := runRaw(t, script, results("", ""))
			assert.True(t, ok, out)
			ok, out = runRaw(t, script, "\n")
			assert.False(t, ok, "判定する行が無い")
			assert.Contains(t, out, "判定する step が1つもありません")
			for _, n := range names {
				for _, result := range []string{"failure", "skipped", "cancelled", "missing", ""} {
					ok, out := runRaw(t, script, results(n, result))
					assert.False(t, ok, "%s が %q でも緑になった", n, result)
					assert.Contains(t, out, "success でない step: "+n)
				}
			}
		})
	}
}
