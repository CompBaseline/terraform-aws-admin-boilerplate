package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"scripts/lib/gomodules"
	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

const pollGateSrc = "on:\n" +
	"  pull_request:\n" +
	"    types: [opened, synchronize, reopened, edited]\n" +
	"concurrency:\n" +
	"  group: ci-gate-${{ github.ref }}\n" +
	"  cancel-in-progress: true\n" +
	"jobs:\n" +
	"  ci-gate:\n" +
	"    runs-on: x\n" +
	gateLimits +
	"    steps:\n" +
	"      - name: Checkout\n" +
	"        uses: actions/checkout@x\n" +
	"        with:\n" +
	"          fetch-depth: 0\n" +
	"          persist-credentials: false\n" +
	"      - uses: actions/setup-go@x\n" +
	"        with:\n" +
	"          go-version-file: scripts/go.mod\n" +
	"          cache: true\n" +
	"          cache-dependency-path: scripts/go.sum\n" +
	"      - uses: ./.github/actions/go-modules\n" +
	"        with:\n" +
	"          cache: \"false\"\n" +
	gateJudge

// sample:replace-begin
// gateLimits と gateJudge は、gate の判定の job の時間切れと権限の行と、判定の step。gatePerms は、権限の違反の文が並べる
// 権限。gateShort と gateLong は、時間切れの窓の外と内の分。
const (
	gateLimits = "    timeout-minutes: 10\n" +
		"    permissions:\n" +
		"      contents: read\n"
	gateJudge = "      - name: Judge\n" +
		"        env:\n" +
		"          MERGE_SHA: ${{ github.sha }}\n" +
		"          HEAD_SHA: ${{ github.event.pull_request.head.sha }}\n" +
		"        run: make ci-gate-compare RUNNER_MODE=host\n"
	gatePerms = "`contents: read`"
	gateShort = "9"
	gateLong  = "10"
)

// sample:replace-with
// = // gateLimits と gateJudge は、gate の判定の job の時間切れと権限の行と、判定の step。gatePerms は、権限の違反の文が並べる
// = // 権限。gateShort と gateLong は、時間切れの窓の外と内の分。
// = const (
// = 	gateLimits = "    timeout-minutes: 70\n" +
// = 		"    permissions:\n" +
// = 		"      actions: read\n" +
// = 		"      contents: read\n" +
// = 		"      pull-requests: read\n"
// = 	gateJudge = "      - name: Judge\n" +
// = 		"        env:\n" +
// = 		"          MERGE_SHA: ${{ github.sha }}\n" +
// = 		"          HEAD_SHA: ${{ github.event.pull_request.head.sha }}\n" +
// = 		"          BASE_REF: ${{ github.base_ref }}\n" +
// = 		"          GITHUB_TOKEN: ${{ github.token }}\n" +
// = 		"        run: make ci-gate-poll RUNNER_MODE=host\n"
// = 	gatePerms = "`actions: read`、`contents: read`、`pull-requests: read`"
// = 	gateShort = "60"
// = 	gateLong  = "61"
// = )
// sample:replace-end

const lineVerifySrc = "on:\n" +
	"  push:\n" +
	"concurrency:\n" +
	"  group: line-verify-${{ github.ref }}\n" +
	"  cancel-in-progress: true\n" +
	"jobs:\n" +
	"  line-gate:\n" +
	"    runs-on: x\n" +
	"    timeout-minutes: 70\n" +
	"    permissions:\n" +
	"      actions: read\n" +
	"      contents: read\n" +
	"    steps:\n" +
	"      - uses: actions/checkout@x\n" +
	"        with:\n" +
	"          persist-credentials: false\n" +
	"      - uses: actions/setup-go@x\n" +
	"        with:\n" +
	"          go-version-file: scripts/go.mod\n" +
	"          cache: true\n" +
	"          cache-dependency-path: scripts/go.sum\n" +
	"      - uses: ./.github/actions/go-modules\n" +
	"        with:\n" +
	"          cache: \"false\"\n" +
	"      - name: Query\n" +
	"        env:\n" +
	"          GITHUB_TOKEN: ${{ github.token }}\n" +
	"        run: make ci-line-poll RUNNER_MODE=host\n"

func pollMessages(t *testing.T, src string) string {
	t.Helper()
	return messages(pollWorkflowFindings(parsed(t, "wf/ci-gate.yaml", src), gatePoll, gomodules.Download{}))
}

// replaced は、pollGateSrc の from を to に1度だけ替えます。from が無ければ落とす。
func replaced(t *testing.T, from, to string) string {
	t.Helper()
	require.Contains(t, pollGateSrc, from)
	return strings.Replace(pollGateSrc, from, to, 1)
}

func Test_pollGateFindings(t *testing.T) {
	t.Parallel()

	in := gateInput{checksPath: "checks.json", workflowsDir: "wf"}
	find := func(t *testing.T, src string) []lintreport.Finding {
		t.Helper()
		return pollGateFindings(in, map[string]wfDoc{ciGateFile: parsed(t, "wf/ci-gate.yaml", src)}, nil)
	}

	t.Run("決めた形なら違反は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, find(t, pollGateSrc))
	})

	t.Run("workflow が無ければ違反", func(t *testing.T) {
		t.Parallel()
		got := pollGateFindings(in, map[string]wfDoc{}, nil)
		require.Len(t, got, 1)
		assert.Equal(t, "wf/ci-gate.yaml", got[0].File)
		assert.Contains(t, got[0].Message, "ci-gate.yaml がありません")
	})

	t.Run("解釈できなかった workflow は、無いとは報告しない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, pollGateFindings(in, map[string]wfDoc{}, map[string]bool{ciGateFile: true}))
	})

	t.Run("types が edited を欠けば違反", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, messages(find(t, replaced(t, ", edited]", "]"))), "（無いもの: edited）")
	})

	for _, event := range []string{"pull_request_target", "push", "workflow_dispatch"} {
		t.Run("ほかのイベント "+event+" でも起動すれば違反", func(t *testing.T) {
			t.Parallel()
			got := find(t, replaced(t, "on:\n", "on:\n  "+event+":\n"))
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, event+" で起動できません")
		})
	}
}

func Test_linePollFindings(t *testing.T) {
	t.Parallel()

	in := gateInput{checksPath: "checks.json", workflowsDir: "wf", branches: scanBranches}
	find := func(t *testing.T, src string) []lintreport.Finding {
		t.Helper()
		return linePollFindings(in, map[string]wfDoc{lineVerifyFile: parsed(t, "wf/line-verify.yaml", src)}, nil)
	}

	t.Run("決めた形なら違反は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, find(t, lineVerifySrc))
	})

	t.Run("正本と同じ download の step なら違反は無い", func(t *testing.T) {
		t.Parallel()
		inline := in
		inline.download = download()
		const local = "      - uses: ./.github/actions/go-modules\n        with:\n          cache: \"false\"\n"
		require.Contains(t, lineVerifySrc, local)
		src := strings.Replace(lineVerifySrc, local, downloadStep, 1)
		assert.Empty(t, linePollFindings(inline, map[string]wfDoc{lineVerifyFile: parsed(t, "wf/line-verify.yaml", src)}, nil))
	})

	t.Run("workflow が無ければ違反", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []lintreport.Finding{{File: "wf/line-verify.yaml", Line: 1,
			Message: "line-verify.yaml がありません（checks.json の tree の検査の結果を判定する workflow です）"}}, linePollFindings(in, map[string]wfDoc{}, nil))
	})

	t.Run("解釈できなかった workflow は、無いとは報告しない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, linePollFindings(in, map[string]wfDoc{}, map[string]bool{lineVerifyFile: true}))
	})

	for name, c := range map[string]struct{ from, to, want string }{
		"push を path で絞る":          {"  push:\n", "  push:\n    paths:\n      - x\n", "の push が線（release/**・hotfix/**）を path で絞らずに含みません"},
		"ほかのイベントでも起動する":            {"  push:\n", "  push:\n  workflow_dispatch:\n", "workflow_dispatch で起動できません。この workflow は push だけで起動します"},
		"検査を呼ぶ job を持つ":            {"jobs:\n", "jobs:\n  call-a:\n    uses: ./.github/workflows/a.yaml\n", "job `call-a` を置けません。この workflow は判定の job `line-gate` だけを持ちます"},
		"group が線を分けない":            {"line-verify-${{ github.ref }}", "line-verify", "concurrency は `group: line-verify-${{ github.ref }}` と `cancel-in-progress: true` だけにします"},
		"Pull Request の一覧まで読める":    {"      contents: read\n", "      contents: read\n      pull-requests: read\n", "job `line-gate` の permissions は `actions: read`、`contents: read` だけにします"},
		"actions を読めない":            {"      actions: read\n", "", "job `line-gate` の permissions は `actions: read`、`contents: read` だけにします"},
		"問い合わせの時間切れより先に打ち切られる":     {"timeout-minutes: 70", "timeout-minutes: 60", "job `line-gate` の timeout-minutes は 60 より大きい整数にします"},
		"ほかの commit を checkout する": {"          persist-credentials: false\n", "          persist-credentials: false\n          ref: main\n", "job `line-gate` の 1 番目の step は with が `persist-credentials: false` だけの actions/checkout にします"},
		"needs の判定の入口を使う":          {"make ci-line-poll", "make ci-needs-judge", "job `line-gate` の 4 番目の step は env が `GITHUB_TOKEN: ${{ github.token }}` だけの `make ci-line-poll RUNNER_MODE=host` にします"},
		"env に余分な変数を渡す":            {"          GITHUB_TOKEN: ${{ github.token }}\n", "          GITHUB_TOKEN: ${{ github.token }}\n          MAKEFLAGS: -n\n", "job `line-gate` の 4 番目の step は"},
	} {
		t.Run(name+"なら違反", func(t *testing.T) {
			t.Parallel()
			require.Contains(t, lineVerifySrc, c.from)
			got := find(t, strings.Replace(lineVerifySrc, c.from, c.to, 1))
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, c.want)
		})
	}
}

func Test_pollWorkflowFindings(t *testing.T) {
	t.Parallel()

	t.Run("決めた形なら違反は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, pollWorkflowFindings(parsed(t, "wf/ci-gate.yaml", pollGateSrc), gatePoll, gomodules.Download{}))
	})

	for name, c := range map[string]struct{ from, to, want string }{
		"最上位の env":      {"jobs:\n", "env:\n  A: b\njobs:\n", "最上位に env: を置けません"},
		"最上位の defaults": {"jobs:\n", "defaults:\n  run:\n    shell: sh\njobs:\n", "最上位に defaults: を置けません"},
		"ほかの job":       {"jobs:\n", "jobs:\n  other:\n    runs-on: x\n", "job `other` を置けません"},
		"判定の job が無い":   {"  ci-gate:\n", "  judge:\n", "job `ci-gate` は 1 件必要です（実際: 0）"},
	} {
		t.Run(name+"は違反", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, pollMessages(t, replaced(t, c.from, c.to)), c.want)
		})
	}
}

func Test_pollConcurrencyFindings(t *testing.T) {
	t.Parallel()
	const want = "concurrency は `group: ci-gate-${{ github.ref }}` と `cancel-in-progress: true` だけにします"

	for name, c := range map[string]struct{ from, to string }{
		"group が Pull Request を分けない": {"ci-gate-${{ github.ref }}", "ci-gate"},
		"取り消さない":                     {"cancel-in-progress: true", "cancel-in-progress: false"},
		"concurrency が無い":            {"concurrency:\n  group: ci-gate-${{ github.ref }}\n  cancel-in-progress: true\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, pollMessages(t, replaced(t, c.from, c.to)), want)
		})
	}
}

func Test_pollJobKeyFindings(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ from, to, want string }{
		"needs を持てない":     {"    runs-on: x\n", "    runs-on: x\n    needs: a\n", "に needs: を置けません"},
		"if を持てない":        {"    runs-on: x\n", "    runs-on: x\n    if: always()\n", "に if: を置けません"},
		"job の env を持てない": {"    runs-on: x\n", "    runs-on: x\n    env:\n      A: b\n", "に env: を置けません"},
		"失敗を無視できない":       {"    runs-on: x\n", "    runs-on: x\n    continue-on-error: true\n", "に continue-on-error: を置けません"},
		"権限を足せない":         {"      contents: read\n", "      contents: write\n", "の permissions は " + gatePerms + " だけにします"},
		"ほかの権限を並べられない":    {"      contents: read\n", "      contents: read\n      checks: read\n", "の permissions は " + gatePerms + " だけにします"},

		// sample:replace-begin
		// sample:replace-with
		// = "Pull Request の一覧を読めない": {"      pull-requests: read\n", "", "の permissions は " + gatePerms + " だけにします"},
		// = "Pull Request へ書ける":     {"      pull-requests: read\n", "      pull-requests: write\n", "の permissions は " + gatePerms + " だけにします"},
		// sample:replace-end

		"権限を書かない":               {gateLimits, "    timeout-minutes: 90\n", "の permissions は"},
		"timeout-minutes を書かない": {gateLimits, strings.SplitAfterN(gateLimits, "\n", 2)[1], "の timeout-minutes は " + gateShort + " より大きい整数にします"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, pollMessages(t, replaced(t, c.from, c.to)), "job `ci-gate` "+c.want)
		})
	}

	for minutes, want := range map[string]bool{gateShort: false, gateLong: true} {
		t.Run("timeout-minutes が "+minutes, func(t *testing.T) {
			t.Parallel()
			limits := "    timeout-minutes: " + minutes + "\n" + strings.SplitAfterN(gateLimits, "\n", 2)[1]
			got := pollMessages(t, replaced(t, gateLimits, limits))
			if want {
				assert.Empty(t, got)
				return
			}
			assert.Contains(t, got, "の timeout-minutes は "+gateShort+" より大きい整数にします")
		})
	}
}

func Test_pollStepsFindings(t *testing.T) {
	t.Parallel()

	t.Run("履歴を取らない gate の checkout は違反", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, pollMessages(t, replaced(t, "          fetch-depth: 0\n", "")), "job `ci-gate` の 1 番目の step は with が `fetch-depth: 0`、`persist-credentials: false` だけの")
	})

	for name, c := range map[string]struct{ from, to, want string }{
		"Pull Request の head を checkout する": {"          fetch-depth: 0\n", "          ref: ${{ github.event.pull_request.head.sha }}\n          fetch-depth: 0\n", "の 1 番目の step は with が"},
		"checkout が別のリポジトリを取る":              {"          fetch-depth: 0\n", "          fetch-depth: 0\n          repository: a/b\n", "の 1 番目の step は with が"},
		"checkout の後に木を替える step":            {"      - uses: actions/setup-go@x\n", "      - run: git checkout FETCH_HEAD\n      - uses: actions/setup-go@x\n", "の 2 番目の step は actions/setup-go にします"},
		"判定の後の step":                        {gateJudge, gateJudge + "      - run: echo done\n", "に余分な step があります"},
		"判定の step が無い":                      {gateJudge, "", "に 4 番目の step（"},
	} {
		t.Run(name+"は違反", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, pollMessages(t, replaced(t, c.from, c.to)), "job `ci-gate` "+c.want)
		})
	}

	// steps を1つだけ差し替え、ほかの位置は決めた形のままにする。
	for name, c := range map[string]struct {
		at         int
		step, want string
	}{
		"setup-go の位置の別の action": {1, "uses: evil/x@x\n", "の 2 番目の step は"},
		"setup-go の with が違う":    {1, "uses: actions/setup-go@x\nwith:\n  go-version-file: other/go.mod\n  cache: true\n  cache-dependency-path: scripts/go.sum\n", "の 2 番目の step は"},
		"モジュールの取得の位置の run":       {2, "run: echo MAKEFLAGS=-n >> x\n", "の 3 番目の step は"},
		"モジュールの取得の with が違う":     {2, "uses: ./.github/actions/go-modules\nwith:\n  cache: \"true\"\n", "の 3 番目の step は"},
	} {
		t.Run(name+"は違反", func(t *testing.T) {
			t.Parallel()
			d := parsed(t, "wf/ci-gate.yaml", pollGateSrc)
			_, steps := d.jobs[0].get("steps")
			steps.Content[c.at] = yamlNode(t, c.step)
			got := pollWorkflowFindings(d, gatePoll, gomodules.Download{})
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, c.want)
		})
	}

	t.Run("steps が空なら、必須の step が全部足りない", func(t *testing.T) {
		t.Parallel()
		d := parsed(t, "wf/ci-gate.yaml", pollGateSrc)
		_, steps := d.jobs[0].get("steps")
		steps.Content = nil
		assert.Len(t, pollWorkflowFindings(d, gatePoll, gomodules.Download{}), 4)
	})

	t.Run("steps が一覧でなければ違反", func(t *testing.T) {
		t.Parallel()
		before, _, ok := strings.Cut(pollGateSrc, "    steps:\n")
		require.True(t, ok)
		assert.Contains(t, pollMessages(t, before+"    steps: x\n"), "job `ci-gate` に steps の一覧がありません")
	})
}

func Test_usesStep(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"action と with が同じ":     {"uses: a/b@v1\nwith: {x: 1}", true},
		"接頭辞だけ同じ action":        {"uses: a/bc@v1\nwith: {x: 1}", false},
		"with の値が違う":            {"uses: a/b@v1\nwith: {x: 2}", false},
		"with が無い":              {"uses: a/b@v1", false},
		"if を持つ":                {"uses: a/b@v1\nwith: {x: 1}\nif: false", false},
		"continue-on-error を持つ": {"uses: a/b@v1\nwith: {x: 1}\ncontinue-on-error: true", false},
		"mapping でない":           {"[a]", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, usesStep(yamlNode(t, c.src), "a/b", map[string]string{"x": "1"}))
		})
	}
}

func Test_pollStep(t *testing.T) {
	t.Parallel()
	s := pollSpec{run: "make x", env: map[string]string{"A": "b"}}

	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"run と env が同じ":    {"name: J\nenv: {A: b}\nrun: make x", true},
		"run に後続がある":       {"env: {A: b}\nrun: make x || true", false},
		"env が足りない":        {"run: make x", false},
		"env に余分な変数がある":    {"env: {A: b, MAKEFLAGS: -n}\nrun: make x", false},
		"shell を替える":       {"env: {A: b}\nrun: make x\nshell: sh", false},
		"if を持つ":           {"env: {A: b}\nrun: make x\nif: false", false},
		"mapping でない step": {"[a]", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, pollStep(yamlNode(t, c.src), s))
		})
	}
}

func Test_pollShapes(t *testing.T) {
	t.Parallel()
	shapes := pollShapes(gatePoll, goCache, gomodules.Download{})
	require.Len(t, shapes, 4)
	assert.True(t, shapes[1].ok(yamlNode(t, "uses: "+setupGoAction+"@x\nwith:\n  go-version-file: scripts/go.mod\n  cache: true\n  cache-dependency-path: scripts/go.sum\n")))
	assert.False(t, shapes[1].ok(yamlNode(t, "uses: "+setupGoAction+"@x\nwith:\n  go-version-file: scripts/go.mod\n  cache: false\n")), "渡した setup-go の with だけを通す")
	assert.NotContains(t, shapes[3].what, "id が", "id の無い形は id を求めない")
	assert.Contains(t, pollShapes(selectSpec, goNoCache, gomodules.Download{})[3].what, "id が "+selectSpec.id+"、if: が `"+selectSpec.cond+"`")
}

func Test_leadingStepFindings(t *testing.T) {
	t.Parallel()
	named := func(name string) stepShape {
		return stepShape{what: name, ok: func(st *yaml.Node) bool {
			_, v := yamlnode.Lookup(st, "name")
			return yamlnode.Scalar(v) == name
		}}
	}
	shapes := []stepShape{named("one"), named("two")}
	find := func(names ...string) string {
		var rest []*yaml.Node
		for _, n := range names {
			rest = append(rest, yamlNode(t, "name: "+n+"\n"))
		}
		return collected(func(add func(int, string, ...any)) { leadingStepFindings(wfJob{line: 1}, rest, shapes, add) })
	}
	assert.Empty(t, find("one", "two"))
	assert.Empty(t, find("one", "two", "three"), "後ろに続く step は見ない")
	assert.Equal(t, "に 2 番目の step（two）がありません（egress の生成した三つ組を除く）\n", find("one"))
	assert.Equal(t, "の 1 番目の step は one にします（egress の生成した三つ組を除く）\nの 2 番目の step は two にします（egress の生成した三つ組を除く）\n", find("two", "one"))
}
