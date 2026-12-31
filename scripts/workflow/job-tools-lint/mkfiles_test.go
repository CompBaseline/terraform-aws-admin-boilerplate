package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"scripts/lib/checksdecl"
)

func Test_lineInputs(t *testing.T) {
	t.Parallel()
	known := checksdecl.TrackedNames([]string{"conf/a.json", "scripts/terraform/x/main.go", "env/dev/main.tf", ".ignore.yaml"})

	for line, want := range map[string][]string{
		`tool -decl ./conf/a.json --base=env/dev "conf/"`:         {"conf/", "conf/a.json", "env/dev/"},
		`tool -ignore=.ignore.yaml -x tmp/none.json`:              {".ignore.yaml"},
		`(go -C scripts build -o "$d/x" ./terraform/x) || exit 1`: {"scripts/", "scripts/terraform/x/"},
		`(go -C scripts build -o "$d/y" ./terraform/y)`:           {"scripts/"},
		`echo ./terraform/x`:                                      nil,
	} {
		t.Run(line, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, lineInputs([]string{line}, known))
		})
	}
}

func Test_namesElsewhere(t *testing.T) {
	t.Parallel()

	assert.Equal(t, rootNames, namesElsewhere(checksdecl.Check{Name: "p", PlanEnv: "dev"}))
	assert.Equal(t, rootNames, namesElsewhere(checksdecl.Check{Name: "trivy-config"}))
	assert.Equal(t, []string{"docker/"}, namesElsewhere(checksdecl.Check{Name: "docker-lint"}))
	assert.Empty(t, namesElsewhere(checksdecl.Check{Name: "iac-scan"}), "ほかの検査は、展開の名前で求める")
}

func Test_uncoveredInputs(t *testing.T) {
	t.Parallel()

	t.Run("覆われない入力だけを返し、入力でない名前は求めない", func(t *testing.T) {
		t.Parallel()
		got := uncoveredInputs([]string{"conf/**"}, []string{"conf/a.json", "conftest/", "other.json", "scripts/", "scripts/terraform/x/"})
		assert.Equal(t, []string{"other.json", "scripts/terraform/x/"}, got)
	})
}
