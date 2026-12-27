package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/gomodules"
	"scripts/lib/lintreport"
)

// editorconfig-checker-disable -- raw string の fixture は埋め込んだ YAML の字下げを持つ。撤回: fixture を外部ファイルへ移したとき

// bundleHead は、選びの step までの決めた並びを持つ job の先頭。
const bundleHead = `  b:
    runs-on: x
    permissions:
      contents: read
    outputs:
      run: ${{ steps.changes.outputs.run }}
    steps:
      - uses: actions/checkout@x
        with:
          fetch-depth: 0
          persist-credentials: false
      - uses: actions/setup-go@x
        with:
          go-version-file: scripts/go.mod
          cache: false
      - uses: ./.github/actions/go-modules
        with:
          cache: "false"
` + selectStepSrc

// bundleSrc は、部分 one と two を1つずつの step で選ぶ workflow。
const bundleSrc = "on:\n  workflow_call:\njobs:\n" + bundleHead + `      - id: setup
        run: "true"
      - id: one
        if: "!cancelled() && steps.setup.outcome == 'success' && (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:one'))"
        run: make one
      - id: two
        if: "!cancelled() && steps.setup.outcome == 'success' && (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:two'))"
        run: make two
`

// editorconfig-checker-enable

func bundleCheck(parts ...string) checksdecl.Check {
	c := declCheck("b", "b.yaml", checksdecl.ScopeTree, true)
	for _, p := range parts {
		c.Parts = append(c.Parts, checksdecl.Part{Name: p, Paths: []string{}})
	}
	return c
}

func Test_partsFindings(t *testing.T) {
	t.Parallel()

	in := func(c checksdecl.Check) gateInput {
		return gateInput{decl: checksdecl.Decl{Checks: []checksdecl.Check{declCheck("a", "a.yaml", checksdecl.ScopeTree, true), c}}, checksPath: "checks.json", workflowsDir: "wf"}
	}
	byName := func(t *testing.T, src string) map[string]wfDoc {
		t.Helper()
		return map[string]wfDoc{"b.yaml": parsed(t, "wf/b.yaml", src)}
	}

	t.Run("宣言の部分と step の選びが一致すれば所見なし", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, partsFindings(in(bundleCheck("one", "two")), byName(t, bundleSrc), map[string]bool{}))
	})

	t.Run("部分を持たない検査は見ない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, partsFindings(in(declCheck("b", "b.yaml", checksdecl.ScopeTree, true)), byName(t, bundleSrc), map[string]bool{}))
	})

	t.Run("読めなかった workflow は重ねて報告しない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, partsFindings(in(bundleCheck("one")), map[string]wfDoc{}, map[string]bool{"b.yaml": true}))
	})

	t.Run("workflow が無ければ落とす", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, messages(partsFindings(in(bundleCheck("one")), map[string]wfDoc{}, map[string]bool{})), "b.yaml がありません")
	})

	for name, tc := range map[string]struct {
		check checksdecl.Check
		src   string
		want  string
	}{
		"宣言の部分を選ぶ step が無ければ落とす": {
			check: bundleCheck("one", "two", "three"),
			src:   bundleSrc,
			want:  "部分 `b:three` を選び、id と run を持つ検査の step がありません",
		},
		"PR へのコメントの step だけが部分を選んでも、検査の step とは数えない": {
			check: bundleCheck("one", "two"),
			src:   strings.Replace(strings.Replace(bundleSrc, "      - id: two\n", "      - uses: ./.github/actions/upsert-pr-comment\n", 1), "        run: make two\n", "", 1),
			want:  "部分 `b:two` を選び、id と run を持つ検査の step がありません",
		},
		"使わない入力 selected を持てば落とす": {
			check: bundleCheck("one", "two"),
			src:   strings.Replace(bundleSrc, "  workflow_call:\n", "  workflow_call:\n    inputs:\n      selected:\n        type: string\n", 1),
			want:  "入力 selected を持てません",
		},
		"選びを読む job に選びの step が無ければ落とす": {
			check: bundleCheck("one", "two"),
			src:   swap(t, bundleSrc, selectStepSrc, ""),
			want:  "job `b` の 4 番目の step は",
		},
		"選びの出力を固定すれば落とす": {
			check: bundleCheck("one", "two"),
			src:   swap(t, bundleSrc, "      run: ${{ steps.changes.outputs.run }}\n", "      run: '[]'\n"),
			want:  "job `b` の outputs の run は",
		},
		"宣言に無い部分を選ぶ step を落とす": {
			check: bundleCheck("one"),
			src:   bundleSrc,
			want:  "宣言に無い部分 `b:two` を選びます",
		},
		"他の検査の部分を選ぶ step を落とす": {
			check: bundleCheck("one", "two"),
			src:   strings.Replace(bundleSrc, "'b:two'", "'a:two'", 1),
			want:  "宣言に無い部分 `a:two` を選びます",
		},
		"選びが空でも走る形を崩した式を落とす": {
			check: bundleCheck("one", "two"),
			src:   strings.Replace(bundleSrc, "(steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:two'))", "contains(fromJSON(steps.changes.outputs.run), 'b:two')", 1),
			want:  "末尾に、`&& (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:two'))` をそのまま置いてください",
		},
		"選びの式の後ろに条件を足せば落とす": {
			check: bundleCheck("one", "two"),
			src:   strings.Replace(bundleSrc, "'b:two'))\"", "'b:two')) && false\"", 1),
			want:  "末尾に、",
		},
		"選びの式を2つ持つ if: を落とす": {
			check: bundleCheck("one", "two"),
			src:   strings.Replace(bundleSrc, "'b:two'))\"", "'b:two')) && (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:two'))\"", 1),
			want:  "ちょうど1つ持ちます（2 個）",
		},
		"選びを読むのに部分を名指さない式を落とす": {
			check: bundleCheck("one", "two"),
			src:   strings.Replace(bundleSrc, "if: \"!cancelled() && steps.setup.outcome == 'success' && (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:two'))\"", "if: steps.changes.outputs.run != ''", 1),
			want:  "ちょうど1つ持ちます（0 個）",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := partsFindings(in(tc.check), byName(t, tc.src), map[string]bool{})
			require.NotEmpty(t, got)
			for _, f := range got {
				assert.Equal(t, "wf/b.yaml", f.File)
			}
			assert.Contains(t, got[0].Message, tc.want, "最初の所見が、壊した step を名指す")
		})
	}
}

func Test_workflowPartsFindings(t *testing.T) {
	t.Parallel()
	d := parsed(t, "wf/b.yaml", bundleSrc)
	assert.Empty(t, workflowPartsFindings(bundleCheck("one", "two"), d, gomodules.Download{}))
	got := workflowPartsFindings(bundleCheck("one"), d, gomodules.Download{})
	require.Len(t, got, 1)
	assert.Equal(t, "wf/b.yaml", got[0].File)
	assert.Contains(t, got[0].Message, "検査 `b` の部分の選び: if: が、宣言に無い部分 `b:two` を選びます（宣言の部分: b:one）")

	step := func(part string) string {
		return "      - if: \"x && " + checksdecl.PartSelection("b", part) + "\"\n        id: s\n        run: y\n"
	}
	src := "on: push\njobs:\n" + bundleHead
	first := strings.Count(src, "\n") + 1
	d = parsed(t, "wf/b.yaml", src+step("two")+step("three")+step("one"))
	finding := func(line int, msg string) lintreport.Finding {
		return lintreport.Finding{File: "wf/b.yaml", Line: line, Message: "検査 `b` の部分の選び: " + msg}
	}
	assert.Equal(t, []lintreport.Finding{
		finding(first, "if: が、宣言に無い部分 `b:two` を選びます（宣言の部分: b:one）"),
		finding(first+3, "if: が、宣言に無い部分 `b:three` を選びます（宣言の部分: b:one）"),
	}, workflowPartsFindings(bundleCheck("one"), d, gomodules.Download{}), "step の違反を書いた順に出す")
}

func Test_selectStepFindings(t *testing.T) {
	t.Parallel()
	find := func(t *testing.T, src string) string {
		t.Helper()
		return messages(workflowPartsFindings(bundleCheck("one", "two"), parsed(t, "wf/b.yaml", src), gomodules.Download{}))
	}

	// remover:begin
	called := func(t *testing.T) string {
		t.Helper()
		src := swap(t, bundleSrc, "  workflow_call:\n", "  workflow_call:\n    inputs:\n      remove_samples:\n        type: boolean\n        default: false\n")
		return swap(t, src, "      - uses: actions/setup-go@x\n", "      - if: inputs.remove_samples\n        uses: ./.github/actions/apply-sample-removal\n        with:\n          artifact: sample-removal-removed-tree-rest\n      - uses: actions/setup-go@x\n")
	}

	t.Run("Verify の組の差分を当てる workflow も、取り除いた後の木で走る workflow として見る", func(t *testing.T) {
		t.Parallel()
		src := swap(t, called(t), "sample-removal-removed-tree-rest", "sample-removal-removed-tree-verify")
		assert.Contains(t, find(t, src), "の 4 番目の step は")
		assert.Empty(t, find(t, swap(t, src, "if: github.event_name == 'pull_request'\n", "if: github.event_name == 'pull_request' && !inputs.remove_samples\n")))
	})

	t.Run("取り除いた後の木でも走る workflow は、そのときに選ばない式だけを置ける", func(t *testing.T) {
		t.Parallel()
		src := called(t)
		assert.Contains(t, find(t, src), "の 4 番目の step は")
		assert.Empty(t, find(t, swap(t, src, "if: github.event_name == 'pull_request'\n", "if: github.event_name == 'pull_request' && !inputs.remove_samples\n")))
	})
	// remover:end

	for name, tc := range map[string]struct{ from, to, want string }{
		"最上位の env":          {"on:\n", "env:\n  A: b\non:\n", "最上位に env: を置けません"},
		"最上位の defaults":     {"on:\n", "defaults:\n  run:\n    shell: x\non:\n", "最上位に defaults: を置けません"},
		"job の env":         {"  b:\n", "  b:\n    env:\n      A: b\n", "job `b` に env: を置けません"},
		"job の defaults":    {"  b:\n", "  b:\n    defaults:\n      run:\n        shell: x\n", "job `b` に defaults: を置けません"},
		"書ける権限":             {"      contents: read\n", "      contents: write\n", "の permissions は `contents: read` だけにします"},
		"job の if":          {"    runs-on: x\n", "    runs-on: x\n    if: x\n", "job `b` に if: を置けません"},
		"job の needs":       {"    runs-on: x\n", "    runs-on: x\n    needs: a\n", "job `b` に needs: を置けません"},
		"job の container":   {"    runs-on: x\n", "    runs-on: x\n    container: y\n", "job `b` に container: を置けません"},
		"出力 run が無い":        {"    outputs:\n      run: ${{ steps.changes.outputs.run }}\n", "", "の outputs の run は"},
		"ほかの commit":        {"          fetch-depth: 0\n", "          ref: main\n          fetch-depth: 0\n", "の 1 番目の step は"},
		"履歴を取らない":           {"          fetch-depth: 0\n", "", "の 1 番目の step は"},
		"checkout の直後の run": {"      - uses: actions/setup-go@x\n", "      - run: echo x\n      - uses: actions/setup-go@x\n", "の 2 番目の step は"},
		"選びの前に別の step":      {"      - name: Select\n", "      - run: echo x\n      - name: Select\n", "の 4 番目の step は"},
		"起動を限らない選びの step":   {"        if: github.event_name == 'pull_request'\n", "", "の 4 番目の step は"},
		"別の env":            {"${{ github.sha }}", "${{ github.event.pull_request.head.sha }}", "の 4 番目の step は"},
	} {
		t.Run(name+"は違反", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, find(t, swap(t, bundleSrc, tc.from, tc.to)), tc.want)
		})
	}
}

func Test_selectStepFindings_jobs(t *testing.T) {
	t.Parallel()
	find := func(src string) string {
		return messages(workflowPartsFindings(bundleCheck("one", "two"), parsed(t, "wf/b.yaml", src), gomodules.Download{}))
	}
	assert.Empty(t, find(swap(t, bundleSrc, "    steps:\n", "    steps:\n"+stepsTriple())), "egress の生成した三つ組は数えない")

	other := "  other:\n    runs-on: x\n    steps:\n      - uses: y\n        if: \"x && " + checksdecl.PartSelection("b", "one") + "\"\n"
	got := find(bundleSrc + other)
	assert.Contains(t, got, "job `other` の outputs の run は", "部分を uses: だけで読む job も見る")
	assert.Contains(t, got, "job `other` に 4 番目の step（")
}

func Test_passesSelection(t *testing.T) {
	t.Parallel()
	passes := func(src string) bool {
		return passesSelection(parsed(t, "wf/b.yaml", src).jobs[0])
	}
	assert.True(t, passes(bundleSrc))
	assert.False(t, passes("on: push\njobs:\n"+bundleHead), "選びを読む step が無く、選びの step の形を誰も見ない job")
	assert.False(t, passes(swap(t, bundleSrc, "      run: ${{ steps.changes.outputs.run }}\n", "      run: '[]'\n")), "選びでない出力")
	assert.False(t, passes("on: push\njobs:\n  b:\n    outputs:\n      run: ${{ steps.changes.outputs.run }}\n"), "steps が無い")
	assert.False(t, passes("on: push\njobs:\n  b:\n    outputs:\n      run: ${{ steps.changes.outputs.run }}\n    steps: []\n"))
}

func Test_runStep(t *testing.T) {
	t.Parallel()
	assert.True(t, runStep(yamlNode(t, "id: a\nrun: make a\n")))
	assert.False(t, runStep(yamlNode(t, "id: a\nuses: x\n")), "run の無い step")
	assert.False(t, runStep(yamlNode(t, "run: make a\n")), "id の無い step は判定が結果を読めない")
	assert.False(t, runStep(yamlNode(t, "id: ''\nrun: make a\n")))
}

func Test_sortedKeys(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"a", "b"}, sortedKeys(map[string]string{"b": "", "a": ""}))
	assert.Empty(t, sortedKeys(nil))
}

func Test_jobPartRefs(t *testing.T) {
	t.Parallel()

	want := map[string]string{"b:one": checksdecl.PartSelection("b", "one")}
	job := func(t *testing.T, body string) wfJob {
		t.Helper()
		d := parsed(t, "a.yaml", "on: push\njobs:\n  a:\n    runs-on: x\n"+body)
		require.Len(t, d.jobs, 1)
		return d.jobs[0]
	}
	step := func(part, rest string) string {
		return "      - if: \"x && " + checksdecl.PartSelection("b", part) + "\"\n" + rest
	}
	const run = "        id: s\n        run: y\n"

	t.Run("宣言の部分を選ぶ step なら、その部分を返して違反は無い", func(t *testing.T) {
		t.Parallel()
		refs, reads, problems := jobPartRefs(job(t, "    steps:\n"+step("one", run)), want)
		assert.Equal(t, []string{"b:one"}, refs)
		assert.True(t, reads)
		assert.Empty(t, problems)
	})

	t.Run("run の無い step の部分は返さないが、選びを読むとは返す", func(t *testing.T) {
		t.Parallel()
		refs, reads, problems := jobPartRefs(job(t, "    steps:\n"+step("one", "        id: s\n        uses: y\n")), want)
		assert.Empty(t, refs)
		assert.True(t, reads)
		assert.Empty(t, problems)
	})

	t.Run("宣言に無い部分を選ぶ step は、その行の違反にして、後の step の部分は返す", func(t *testing.T) {
		t.Parallel()
		refs, _, problems := jobPartRefs(job(t, "    steps:\n"+step("two", run)+step("one", run)), want)
		assert.Equal(t, []string{"b:one"}, refs)
		require.Len(t, problems, 1)
		assert.Equal(t, 6, problems[0].line)
		assert.Contains(t, problems[0].msg, "宣言に無い部分 `b:two`")
	})

	t.Run("選びを読まない job と、steps が無いか空か sequence でない job は、何も返さない", func(t *testing.T) {
		t.Parallel()
		mapping := "    steps:\n      s:\n        if: \"x && " + checksdecl.PartSelection("b", "one") + "\"\n" + run
		for _, body := range []string{"    steps:\n      - run: y\n", "", "    steps: []\n", mapping} {
			refs, reads, problems := jobPartRefs(job(t, body), want)
			assert.False(t, reads, body)
			assert.Empty(t, refs, body)
			assert.Empty(t, problems, body)
		}
	})
}

func Test_stepPartRef(t *testing.T) {
	t.Parallel()
	want := map[string]string{"b:one": checksdecl.PartSelection("b", "one")}
	ref, _, msg := stepPartRef(yamlNode(t, "if: \"x && "+checksdecl.PartSelection("b", "one")+"\"\nrun: y\n"), want)
	assert.Equal(t, "b:one", ref)
	assert.Empty(t, msg)
	ref, _, msg = stepPartRef(yamlNode(t, "if: always()\nrun: y\n"), want)
	assert.Empty(t, ref)
	assert.Empty(t, msg, "選びを読まない step は見ない")
	_, line, msg := stepPartRef(yamlNode(t, "id: z\nif: \"x && "+checksdecl.PartSelection("b", "two")+"\"\n"), want)
	assert.Equal(t, 2, line)
	assert.Contains(t, msg, "宣言に無い部分 `b:two`")
	_, _, msg = stepPartRef(yamlNode(t, "if: \"x && !("+checksdecl.PartSelection("b", "one")+")\"\n"), want)
	assert.Contains(t, msg, "の if: の末尾に", "選びの式の否定は、選びが空のときに走らない")
	_, _, msg = stepPartRef(yamlNode(t, "if: \"x || "+checksdecl.PartSelection("b", "one")+"\"\n"), want)
	assert.Contains(t, msg, "の if: の末尾に")
}

func Test_selectStepSpec(t *testing.T) {
	t.Parallel()
	s := selectStepSpec(parsed(t, "wf/b.yaml", bundleSrc))
	assert.Equal(t, selectSpec, s, "選びの job と同じ make の入口と env")
	// remover:begin
	d := parsed(t, "wf/b.yaml", "on:\n  workflow_call:\n    inputs:\n      remove_samples:\n        type: boolean\n        default: false\njobs: {}\n")
	assert.Equal(t, selectSpec.cond+" && !inputs.remove_samples", selectStepSpec(d).cond)
	// remover:end
}

func Test_selectionOutput(t *testing.T) {
	t.Parallel()
	output := func(outputs string) bool {
		return selectionOutput(parsed(t, "wf/b.yaml", "on: push\njobs:\n  b:\n    runs-on: x\n"+outputs).jobs[0])
	}
	assert.True(t, output("    outputs:\n      run: ${{ steps.changes.outputs.run }}\n"))
	assert.True(t, output("    outputs:\n      detail: x\n      run: ${{ steps.changes.outputs.run }}\n"), "ほかの出力は妨げない")
	assert.False(t, output("    outputs:\n      run: ${{ steps.other.outputs.run }}\n"))
	assert.False(t, output("    outputs:\n      run: ${{ steps.changes.outputs.run || '[]' }}\n"))
	assert.False(t, output("    outputs:\n      detail: ${{ steps.changes.outputs.run }}\n"))
	assert.False(t, output(""))
}
