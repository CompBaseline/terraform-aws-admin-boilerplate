package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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
