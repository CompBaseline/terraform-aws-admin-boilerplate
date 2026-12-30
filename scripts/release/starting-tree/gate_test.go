package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gatePlanJob = `  # required の context。
  plan-dev-ROOT:
    needs: [run-plan-dev-ROOT]
    if: ${{ always() }}
    runs-on: x
    permissions:
      contents: read
    steps:
      - name: Harden the runner
        uses: h

      - name: Checkout
        uses: c

      - name: Judge
        run: make judge
`

const gateRunJob = `  # 規則は README。
  run-plan-dev-ROOT:
    needs: [detect-infra-code]
    environment: dev-plan
    permissions:
      id-token: write
    steps:
      - run: make ci-aws-credentials
`

const gatePlaceholder = `  # required の context。
  plan-dev-ROOT:
    runs-on: x
    permissions:
      contents: none
    steps:
      - name: Harden the runner
        uses: h

      - name: Report that the root does not exist yet
        run: |
          echo "❌ env dev の ROOT root がまだありません"
          exit 1
`

const gateHead = `on: {}
jobs:
  deploy-source-check-dev:
    runs-on: x
    permissions:
      contents: read
    steps:
      - name: Checkout
        uses: c

`

func gateComplete() string {
	jobs := []string{"  detect-infra-code:\n    runs-on: x\n"}
	for _, root := range gateRoots {
		jobs = append(jobs, strings.ReplaceAll(gateRunJob, "ROOT", root), strings.ReplaceAll(gatePlanJob, "ROOT", root))
	}

	return gateHead + strings.Join(jobs, "\n")
}

func Test_gateFile(t *testing.T) {
	t.Parallel()

	t.Run("env のデプロイブランチの workflow を指す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "deploy-gate-log-archive.yaml", gateFile("log-archive"))
	})
}

func Test_placeholderGate(t *testing.T) {
	t.Parallel()

	t.Run("出所の検査はそのまま、plan の2つは必ず失敗する形にし、ほかの job を外す", func(t *testing.T) {
		t.Parallel()

		got, err := placeholderGate(gateComplete(), "dev")
		require.NoError(t, err)
		assert.Equal(t, gateHead+strings.ReplaceAll(gatePlaceholder, "ROOT", "identity")+"\n"+strings.ReplaceAll(gatePlaceholder, "ROOT", "workload"), got)
	})

	t.Run("認証の無い形にならなければ errShape", func(t *testing.T) {
		t.Parallel()

		for _, line := range []string{"    environment: dev-plan\n", "    env: { X: aws-actions/x }\n"} {
			src := strings.Replace(gateComplete(), "  deploy-source-check-dev:\n", "  deploy-source-check-dev:\n"+line, 1)
			_, err := placeholderGate(src, "dev")
			require.ErrorIs(t, err, errShape)
		}
	})

	t.Run("外す job が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeholderGate(strings.Replace(gateComplete(), "  detect-infra-code:\n    runs-on: x\n", "", 1), "dev")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("workload の job が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeholderGate(strings.Replace(gateComplete(), "  plan-dev-workload:", "  plan-dev-other:", 1), "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_placeholderJob(t *testing.T) {
	t.Parallel()

	src := gateHead + strings.ReplaceAll(gatePlanJob, "ROOT", "identity")

	for name, c := range map[string]struct{ from, to string }{
		"job が無い":     {"plan-dev-identity:\n    needs", "plan-dev-x:\n    needs"},
		"needs の形が違う": {"needs: [run-plan-dev-identity]", "needs: [a, run-plan-dev-identity]"},
		"if が違う":      {"always()", "success()"},
		"permissions の形が違う": {
			"      contents: read\n    steps:\n      - name: Harden",
			"      actions: read\n    steps:\n      - name: Harden",
		},
		"Checkout の step が無い": {"      - name: Checkout\n        uses: c\n\n      - name: Judge", "      - name: Judge"},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			require.Contains(t, src, c.from)
			_, err := placeholderJob(strings.Replace(src, c.from, c.to, 1), "dev", "identity")
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("同じ job が2つ在れば errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeholderJob(src+"\n"+strings.ReplaceAll(gatePlanJob, "ROOT", "identity"), "dev", "identity")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_cutJob(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ src, job, after string }{
		"次の job の前で切る":        {"    a: 1\n\n  b:\n", "    a: 1\n\n", "  b:\n"},
		"次の job のコメントは後ろに付ける": {"    a: 1\n  # c\n  b:\n", "    a: 1\n", "  # c\n  b:\n"},
		"job の中のコメントでは切らない":   {"    # c\n    a: 1\n", "    # c\n    a: 1\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			job, after := cutJob(c.src)
			assert.Equal(t, c.job, job)
			assert.Equal(t, c.after, after)
		})
	}
}

const gateEgress = `[class.base]
hosts = []

[job."deploy-gate-admin.yaml:x"]
classes = ["mise"]

# dev の出所の検査。
[job."deploy-gate-dev.yaml:deploy-source-check-dev"]
classes = ["mise"]

[job."deploy-gate-dev.yaml:plan-dev-identity"]
classes = ["mise"]

[job."deploy-gate-dev.yaml:plan-dev-workload"]
classes = ["mise"]

[job."z.yaml:z"]
classes = []
`

const gateEgressStart = `[class.base]
hosts = []

[job."deploy-gate-admin.yaml:x"]
classes = ["mise", "new"]

[job."z.yaml:z"]
classes = []
`

func Test_placeGateEgress(t *testing.T) {
	t.Parallel()

	t.Run("既に在る行を変えずに3つを戻し、必ず失敗する job のクラスを空にする", func(t *testing.T) {
		t.Parallel()

		got, err := placeGateEgress(gateEgressStart, gateEgress, "dev")
		require.NoError(t, err)

		want := strings.Replace(gateEgress, `["mise"]`, `["mise", "new"]`, 1)
		for _, root := range gateRoots {
			head := `[job."deploy-gate-dev.yaml:plan-dev-` + root + "\"]\nclasses = "
			want = strings.Replace(want, head+`["mise"]`, head+"[]", 1)
		}

		assert.Equal(t, want, got)
	})

	t.Run("既に在れば errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeGateEgress(gateEgress, gateEgress, "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_placeJobParts(t *testing.T) {
	t.Parallel()

	keep := func(*part) error { return nil }
	names := []string{"deploy-gate-dev.yaml:plan-dev-identity"}

	for name, c := range map[string]struct{ src, complete string }{
		"完成の木に表が無い":    {gateEgressStart, gateEgressStart},
		"前に在る job が無い": {"[class.base]\nhosts = []\n", gateEgress},
		"見出しを読めない":     {gateEgressStart + "[x]\n", gateEgress},
		"末尾に空行が続く":     {gateEgressStart + "\n", gateEgress},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := placeJobParts(c.src, c.complete, names, keep)
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("書き換えの誤りを返す", func(t *testing.T) {
		t.Parallel()

		_, err := placeJobParts(gateEgressStart, gateEgress, names, func(*part) error { return errShape })
		require.ErrorIs(t, err, errShape)
	})

	t.Run("末尾の表も差し込める", func(t *testing.T) {
		t.Parallel()

		src := strings.Replace(gateEgress, "\n[job.\"z.yaml:z\"]\nclasses = []\n", "", 1)
		got, err := placeJobParts(src, gateEgress, []string{"z.yaml:z"}, keep)
		require.NoError(t, err)
		assert.Equal(t, gateEgress, got)
	})
}

func Test_jobPart(t *testing.T) {
	t.Parallel()

	t.Run("job の表だけを探す", func(t *testing.T) {
		t.Parallel()

		parts := []part{{kind: "root", name: "a"}, {kind: "job", name: "a"}}
		assert.Equal(t, 1, jobPart(parts, "a"))
		assert.Negative(t, jobPart(parts, "b"))
	})
}

func Test_lastBefore(t *testing.T) {
	t.Parallel()

	parts := []part{{kind: "root", name: "r"}, {kind: "job", name: "a"}, {kind: "job", name: "b"}}

	t.Run("在るもののうち最後を選び、job でない表は相手にしない", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, 1, lastBefore(parts, []part{{kind: "job", name: "a"}, {kind: "job", name: "x"}, {kind: "root", name: "r"}}))
	})

	t.Run("無ければ負", func(t *testing.T) {
		t.Parallel()
		assert.Negative(t, lastBefore(parts, []part{{kind: "job", name: "x"}}))
	})
}

func Test_joinParts(t *testing.T) {
	t.Parallel()

	t.Run("splitParts で分けたものを、元の字面に戻す", func(t *testing.T) {
		t.Parallel()

		head, parts := splitParts(gateEgress)
		assert.Equal(t, gateEgress, joinParts(head, parts))
	})
}
