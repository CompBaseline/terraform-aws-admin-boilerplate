package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_changed(t *testing.T) {
	t.Parallel()

	t.Run("変わってよいファイルに、usecase・module・Policy の本体は無い", func(t *testing.T) {
		t.Parallel()

		got := changed()
		assert.Contains(t, got, "env/admin/main.tf")

		for _, f := range append(got, regenerated...) {
			assert.False(t, strings.HasPrefix(f, "usecases/") || strings.HasPrefix(f, "modules/") || strings.HasSuffix(f, ".rego"), f)
		}
	})
}

func Test_goneFiles(t *testing.T) {
	t.Parallel()

	t.Run("メンバーの env の下と、名前を挙げたファイルだけ", func(t *testing.T) {
		t.Parallel()

		got := goneFiles(tree{"env/dev/a": "", "env/dev2/a": "", "env/admin/a": ""})
		assert.Contains(t, got, "env/dev/a")
		assert.NotContains(t, got, "env/dev2/a")
		assert.NotContains(t, got, "env/admin/a")
		assert.Len(t, got, 1+len(members)*len(goneWorkflows)+len(goneRulesets)+len(goneTests))
	})
}

func Test_goneJobs(t *testing.T) {
	t.Parallel()

	t.Run("env ごとに drift の4つと plan-gate の1つ", func(t *testing.T) {
		t.Parallel()

		got := goneJobs()
		assert.Len(t, got[driftFile], 4*len(members))
		assert.Len(t, got[planGateFile], len(members))
	})
}

func Test_independence(t *testing.T) {
	t.Parallel()

	t.Run("道具と検査は、互いのパッケージを import せず、ファイルも埋め込まない", func(t *testing.T) {
		t.Parallel()

		for dir, other := range map[string]string{".": "\"scripts/release/starting-tree\"", "../starting-tree": "\"scripts/release/starting-tree-check\""} {
			files, err := filepath.Glob(filepath.Join(dir, "*.go"))
			require.NoError(t, err)
			require.NotEmpty(t, files)

			for _, f := range files {
				if strings.HasSuffix(f, "_test.go") {
					continue
				}

				b, err := os.ReadFile(f) //nolint:gosec // このパッケージと、隣の道具のソースだけを読む
				require.NoError(t, err)
				assert.False(t, strings.Contains(string(b), other), f)
				assert.False(t, strings.Contains(string(b), "//go:embed"), f)
			}
		}
	})
}
