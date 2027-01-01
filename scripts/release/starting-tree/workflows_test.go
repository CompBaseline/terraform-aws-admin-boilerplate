package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

func Test_dropWorkflows(t *testing.T) {
	t.Parallel()

	t.Run("env ごとの workflow を種類の数だけ消し、drift と plan-gate の job を外す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, dropWorkflows(tr, pendingenvs.Members()))
		assert.Len(t, tr.removed, len(workflowKinds)*len(pendingenvs.Members()))
		assert.Contains(t, tr.edits[driftFile], "needs: [drift-target-admin, drift-infra-code-gate-admin, drift-admin-identity, drift-admin-workload]")
		assert.NotContains(t, tr.edits[planGateFile], "terraform-plan-dev")
	})

	t.Run("知らない種類の env の workflow が在れば errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files[workflowDir+"new-kind-stg.yaml"] = ""
		err := dropWorkflows(opened(t, files), pendingenvs.Members())
		require.ErrorIs(t, err, errShape)
		assert.ErrorContains(t, err, "new-kind-stg.yaml")
	})

	t.Run("種類の1つが欠けていれば errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		delete(files, workflowDir+"terraform-unlock-prd.yaml")
		require.ErrorIs(t, dropWorkflows(opened(t, files), pendingenvs.Members()), errShape)
	})

	t.Run("workflow の外の、env の名前で終わるファイルは見ない", func(t *testing.T) {
		t.Parallel()
		files := completeFiles()
		files["docs/example-dev.yaml"] = ""
		tr := opened(t, files)
		require.NoError(t, dropWorkflows(tr, pendingenvs.Members()))
		assert.False(t, tr.removed["docs/example-dev.yaml"])
	})

	t.Run("残る workflow に消す job が1つ無ければ errShape", func(t *testing.T) {
		t.Parallel()
		files := completeFiles()
		files[driftFile] = strings.Replace(files[driftFile], "  drift-stg-workload:", "  other:", 1)
		require.ErrorIs(t, dropWorkflows(opened(t, files), pendingenvs.Members()), errShape)
	})
}

func Test_driftJobs(t *testing.T) {
	t.Parallel()

	t.Run("env ごとの4つの job", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"drift-target-dev", "drift-infra-code-gate-dev", "drift-dev-identity", "drift-dev-workload"}, driftJobs([]string{"dev"}))
	})
}

func Test_planGateJobs(t *testing.T) {
	t.Parallel()

	t.Run("env ごとの呼び出しの job", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"call-terraform-plan-dev"}, planGateJobs([]string{"dev"}))
	})
}

func Test_jobNames(t *testing.T) {
	t.Parallel()

	t.Run("書かれた順に返す", func(t *testing.T) {
		t.Parallel()
		got, err := jobNames("jobs:\n  b: {}\n  a: {}\n")
		require.NoError(t, err)
		assert.Equal(t, []string{"b", "a"}, got)
	})

	for name, src := range map[string]string{"jobs が無い": "on: {}\n", "jobs が一覧": "jobs: [a]\n", "YAML でない": "jobs: [\n"} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := jobNames(src)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_dropJobs(t *testing.T) {
	t.Parallel()

	const src = "jobs:\n  # a の説明\n  a:\n    runs-on: x\n    # 中の注\n\n  # b の説明\n  b:\n    needs: [a, c]\n\n  c:\n    runs-on: x\n"

	t.Run("job を直前のコメントごと外し、次の job のコメントは残す", func(t *testing.T) {
		t.Parallel()
		got, err := dropJobs(src, []string{"a"})
		require.NoError(t, err)
		assert.Equal(t, "jobs:\n  # b の説明\n  b:\n    needs: [c]\n\n  c:\n    runs-on: x\n", got)
	})

	t.Run("無い job は errShape", func(t *testing.T) {
		t.Parallel()
		_, err := dropJobs(src, []string{"z"})
		require.ErrorIs(t, err, errShape)
	})

	for name, bad := range map[string]string{
		"引用符付きの job":  strings.Replace(src, "  a:\n", "  \"a\":\n", 1),
		"flow の jobs": "jobs: {a: {}, b: {}}\n",
	} {
		t.Run(name+"は、行で外せず errShape", func(t *testing.T) {
			t.Parallel()
			_, err := dropJobs(bad, []string{"a"})
			require.ErrorIs(t, err, errShape)
			assert.ErrorContains(t, err, "残った job")
		})
	}

	t.Run("書き換えられない形の needs に消す job が残れば errShape", func(t *testing.T) {
		t.Parallel()
		_, err := dropJobs(strings.Replace(src, "needs: [a, c]", "needs:\n      - a\n      - c", 1), []string{"a"})
		require.ErrorIs(t, err, errShape)
	})

	t.Run("needs のすべてが消えれば errShape", func(t *testing.T) {
		t.Parallel()
		_, err := dropJobs(src, []string{"a", "c"})
		require.ErrorIs(t, err, errShape)
	})

	for name, src := range map[string]string{
		"YAML でない":    "jobs: [",
		"job がすべて消える": "jobs:\n  a:\n    x: 1\n",
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := dropJobs(src, []string{"a"})
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_dropNeeds(t *testing.T) {
	t.Parallel()

	t.Run("名前の一部が同じだけの job は残す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "    needs: [ab]", dropNeeds("    needs: [a, ab]", []string{"a"}))
		assert.Equal(t, "    if: a", dropNeeds("    if: a", []string{"a"}))
	})
}

func Test_checkNeeds(t *testing.T) {
	t.Parallel()

	t.Run("1つだけの needs も読む", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkNeeds("jobs:\n  b:\n    needs: c\n", []string{"a"}))
		require.ErrorIs(t, checkNeeds("jobs:\n  b:\n    needs: a\n", []string{"a"}), errShape)
	})

	t.Run("YAML でなければ errShape", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkNeeds("jobs: [", []string{"a"}), errShape)
	})
}

func Test_dropMakeTargets(t *testing.T) {
	t.Parallel()

	edited := func(t *testing.T, change func(string) string) (string, error) {
		t.Helper()

		files := completeFiles()
		files[makeFile] = change(files[makeFile])
		tr := opened(t, files)
		err := dropMakeTargets(tr, pendingenvs.Members())

		return tr.edits[makeFile], err
	}

	t.Run("メンバーの target と Policy の一覧だけを外す", func(t *testing.T) {
		t.Parallel()
		got, err := edited(t, func(s string) string {
			return s + "# 見出し\n.PHONY: ci-report-drift ## 報告\nci-report-drift:\n\t@x\n"
		})
		require.NoError(t, err)
		assert.Contains(t, got, "POLICY_NAMESPACES_ADMIN_IDENTITY := plan.a")
		assert.Contains(t, got, "ci-opsverify-admin:")
		assert.Contains(t, got, "# 見出し\n.PHONY: ci-report-drift")
		assert.NotContains(t, got, "LOG_ARCHIVE")
		assert.NotContains(t, got, "-stg")
	})

	for name, change := range map[string]func(string) string{
		"target が足りない":    func(s string) string { return strings.ReplaceAll(s, "ci-hold-dev-identity", "ci-hold-dev") },
		"Policy の一覧が足りない": func(s string) string { return strings.ReplaceAll(s, "POLICY_NAMESPACES_DEV_WORKLOAD", "X") },
		"target が別の env を呼ぶ": func(s string) string {
			i := strings.Index(s, ".PHONY: ci-opsplan-dev ")

			return s[:i] + strings.Replace(s[i:], "CI_X,dev)", "CI_X,admin)", 1)
		},
		"target が2つ在る": func(s string) string {
			return s + "\n.PHONY: ci-opsplan-dev ## x\nci-opsplan-dev:\n\t@$(call CI_X,dev)\n"
		},
		"Policy の一覧が2つ在る": func(s string) string { return s + "\nPOLICY_NAMESPACES_DEV_WORKLOAD := plan.b\n" },
		"区間に別の行が混ざる":      func(s string) string { return strings.Replace(s, "ci-opsplan-dev:\n", "ci-opsplan-dev:\nother:\n", 1) },
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := edited(t, change)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_missing(t *testing.T) {
	t.Parallel()

	t.Run("名前の順に並べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "A, b", missing(map[string]string{"b": "x"}, map[string]bool{"A": true}))
	})
}

func Test_makeNames(t *testing.T) {
	t.Parallel()

	t.Run("root ごとの種類は2つ、env ごとの種類は1つ、取り込み直しは workload だけ", func(t *testing.T) {
		t.Parallel()
		targets, lists := makeNames([]string{"log-archive"})
		assert.Len(t, targets, 5*2+3+1)
		assert.Equal(t, "log-archive", targets["ci-reimport-log-archive-workload"])
		assert.NotContains(t, targets, "ci-reimport-log-archive-identity")
		assert.Equal(t, map[string]bool{"LOG_ARCHIVE_IDENTITY": true, "LOG_ARCHIVE_WORKLOAD": true}, lists)
	})
}

func Test_makeCut_drops(t *testing.T) {
	t.Parallel()

	const target = ".PHONY: ci-plan-dev-identity ## 説明"

	c := makeCut{
		targets: map[string]string{"ci-plan-dev-identity": "dev"}, allTargets: map[string]string{"ci-plan-dev-identity": "dev"},
		lists: map[string]bool{"DEV_IDENTITY": true}, allLists: map[string]bool{"DEV_IDENTITY": true},
	}

	for _, l := range []struct {
		line string
		gone bool
	}{
		{"keep:", false}, {target, true}, {"ci-plan-dev-identity:", true}, {"", true}, {"", false},
		{"POLICY_NAMESPACES_DEV_IDENTITY := plan.a", true}, {"POLICY_NAMESPACES_ADMIN_IDENTITY := plan.a", false},
	} {
		got, err := c.drops(l.line)
		require.NoError(t, err, l.line)
		assert.Equal(t, l.gone, got, l.line)
	}

	assert.Empty(t, c.targets)
	assert.Empty(t, c.lists)

	for _, twice := range []string{target, "POLICY_NAMESPACES_DEV_IDENTITY := plan.b"} {
		_, err := c.drops(twice)
		require.ErrorIs(t, err, errShape, twice)
	}
}

func Test_makeCut_inside(t *testing.T) {
	t.Parallel()

	c := makeCut{drop: "ci-plan-dev", env: "dev"}

	for _, line := range []string{"ci-plan-dev:", "# 注", "\t@$(call CI_PLAN,dev,identity)"} {
		require.NoError(t, c.inside(line), line)
		assert.Equal(t, "ci-plan-dev", c.drop)
	}

	require.ErrorIs(t, c.inside("\t@$(call CI_PLAN,admin,identity)"), errShape)
	require.ErrorIs(t, c.inside("other:"), errShape)
	require.NoError(t, c.inside(""))
	assert.Empty(t, c.drop)
}

func Test_workflowFiles(t *testing.T) {
	t.Parallel()

	got := workflowFiles("dev")
	assert.Len(t, got, len(workflowKinds))
	assert.Contains(t, got, workflowDir+"terraform-apply-dev.yaml")
}

func Test_knownWorkflows(t *testing.T) {
	t.Parallel()

	require.NoError(t, knownWorkflows([]string{workflowDir + "terraform-apply-dev.yaml", workflowDir + "new-stg.yaml", "docs/new-dev.yaml"}, []string{"dev"}))
	require.ErrorIs(t, knownWorkflows([]string{workflowDir + "new-dev.yaml"}, []string{"dev"}), errShape)
}

func Test_dropMakeSections(t *testing.T) {
	t.Parallel()

	src := completeFiles()[makeFile]

	got, err := dropMakeSections(src, []string{"dev"})
	require.NoError(t, err)
	assert.NotContains(t, got, "-dev")
	assert.Contains(t, got, "ci-plan-stg-identity:")

	_, err = dropMakeSections(got, []string{"dev"})
	require.ErrorIs(t, err, errShape)
}
