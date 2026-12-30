package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"scripts/lib/workflow"
	"scripts/lib/xerrors"
)

func writeWorkflows(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}
	return dir
}

// editorconfig-checker-disable -- raw string の fixture は埋め込んだ YAML / シェルの字下げを持つ。撤回: fixture を外部ファイルへ移したとき

const sound = `jobs:
  lint:
    timeout-minutes: 10
    steps:
      - name: comment
        if: always() && github.event_name == 'pull_request'
        uses: ./.github/actions/upsert-pr-comment
        with:
          title: "${{ steps.x.outputs.title || '## ⚠️ CUT OFF (no result produced)' }}"
`

// judged は、判定の step を持つ job 1つの workflow。判定の照合の所見を持たない。
const judged = `jobs:
  bundle:
    timeout-minutes: 10
    steps:
      - name: Setup
        id: setup
        run: "true"
      - name: First
        id: first
        if: "!cancelled() && steps.setup.outcome == 'success' && (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:one'))"
        run: echo "status=success" >> "$GITHUB_OUTPUT"
      - name: Second
        id: second
        if: "!cancelled() && steps.setup.outcome == 'success' && (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:two'))"
        run: "true"
      - name: Clean
        id: clean
        if: "!cancelled() && steps.setup.outcome == 'success'"
        run: "true"
      - name: Judge the checks
        if: always()
        env:
          RESULTS: |
            first ${{ steps.first.outcome == 'skipped' && 'skipped' || steps.first.outputs.status || 'missing' }} ${{ (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:one')) && 'selected' || 'unselected' }}
            second ${{ steps.second.outcome }} ${{ (steps.changes.outputs.run == '' || contains(fromJSON(steps.changes.outputs.run), 'b:two')) && 'selected' || 'unselected' }}
            clean ${{ steps.clean.outcome }} selected
        run: "true"
      - name: Report the check status
        id: status
        if: always()
        run: "true"
`

// editorconfig-checker-enable

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("3点そろっていれば通る", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		require.NoError(t, run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": sound, "j.yaml": judged})}, &out))
		assert.Contains(t, out.String(), "job 2 件")
		assert.Contains(t, out.String(), "判定の step を持つ job 1 件")
	})

	t.Run("正常な workflow があっても、別の workflow を読めなければ落ちる", func(t *testing.T) {
		t.Parallel()
		dir := writeWorkflows(t, map[string]string{"a.yaml": sound, "j.yaml": judged})
		require.NoError(t, os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "z.yaml")))
		var out bytes.Buffer
		require.ErrorContains(t, run([]string{"-workflows", dir}, &out), "z.yaml")
	})

	t.Run("timeout-minutes が無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		src := "jobs:\n  lint:\n    runs-on: x\n"
		var out bytes.Buffer
		err := run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": src})}, &out)
		require.Error(t, err)
		assert.Contains(t, out.String(), "timeout-minutes がありません")
	})

	t.Run("reusable workflow 呼び出しは timeout の対象外", func(t *testing.T) {
		t.Parallel()
		// 呼び出し job には timeout-minutes を書けない（invalid key）。scanWorkflow は
		// この job を checkedJobs の分母からも外す。
		src := "jobs:\n  notify:\n    uses: ./.github/workflows/notify.yaml\n" + sound[len("jobs:\n"):]
		var out bytes.Buffer
		require.NoError(t, run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": src, "j.yaml": judged})}, &out))
	})

	t.Run("コメント投稿ステップに if: が無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - uses: ./.github/actions/upsert-pr-comment\n        with:\n          title: \"## ⚠️ CUT OFF\"\n"
		var out bytes.Buffer
		err := run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": src})}, &out)
		require.Error(t, err)
		assert.Contains(t, out.String(), "if: がありません")
	})

	t.Run("if: が打ち切りに到達しなければ落ちる", func(t *testing.T) {
		t.Parallel()
		// 理由は cancel.go の cutoffProblem を参照。
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - if: failure()\n        uses: ./.github/actions/upsert-pr-comment\n        with:\n          title: \"## ⚠️ CUT OFF\"\n"
		var out bytes.Buffer
		err := run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": src})}, &out)
		require.Error(t, err)
		assert.Contains(t, out.String(), "打ち切りに到達しません")
	})

	t.Run("title: に打ち切り見出しが無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - if: always()\n        uses: ./.github/actions/upsert-pr-comment\n        with:\n          title: \"## 結果\"\n"
		var out bytes.Buffer
		err := run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": src})}, &out)
		require.Error(t, err)
		assert.Contains(t, out.String(), "打ち切り時の見出しがありません")
	})

	t.Run("判定の step の所見を、正しい判定の job と並べても落とす", func(t *testing.T) {
		t.Parallel()
		broken := strings.Replace(judged, "            clean ${{ steps.clean.outcome }} selected\n", "", 1)
		require.NotEqual(t, judged, broken)
		var out bytes.Buffer
		err := run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": sound, "j.yaml": judged, "k.yaml": broken})}, &out)
		require.Error(t, err)
		assert.Contains(t, out.String(), "k.yaml")
		assert.Contains(t, out.String(), "step `clean` の結果を RESULTS の行が読んでいません")
	})

	t.Run("行で読めても YAML として読めない workflow を落とす", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		err := run([]string{"-workflows", writeWorkflows(t, map[string]string{"j.yaml": judged, "b.yaml": sound + "  x: [\n"})}, &out)
		require.Error(t, err)
		assert.Contains(t, out.String(), "YAML として読めず")
	})

	t.Run("判定の step を持つ job が0件なら落ちる", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		err := run([]string{"-workflows", writeWorkflows(t, map[string]string{"a.yaml": sound})}, &out)
		require.Error(t, err)
		assert.Contains(t, out.String(), errNoJudge.Error())
	})

	t.Run("検査対象の job が0件なら成功で返さない", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		err := run([]string{"-workflows", t.TempDir()}, &out)
		require.Error(t, err)
		assert.True(t, xerrors.Is(err, errNothingChecked))
	})
}

func Test_scanWorkflow(t *testing.T) {
	t.Parallel()

	t.Run("jobs: を読めなければ found が false", func(t *testing.T) {
		t.Parallel()
		got := scanWorkflow("a.yaml", "on:\n  pull_request:\n")
		assert.False(t, got.found)
	})

	t.Run("reusable 呼び出しは checkedJobs に数えない", func(t *testing.T) {
		t.Parallel()
		// 分母から外す理由は Test_run の「reusable workflow 呼び出しは timeout の対象外」を参照。
		src := "jobs:\n  notify:\n    uses: ./.github/workflows/notify.yaml\n  lint:\n    timeout-minutes: 1\n"
		got := scanWorkflow("a.yaml", src)
		assert.Equal(t, 1, got.checkedJobs)
		assert.Empty(t, got.findings)
	})

	t.Run("コメント投稿しないステップは checkedSteps に数えない", func(t *testing.T) {
		t.Parallel()
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - run: echo x\n      - uses: other\n"
		got := scanWorkflow("a.yaml", src)
		assert.Zero(t, got.checkedSteps)
	})

	t.Run("複数 job にまたがって数える", func(t *testing.T) {
		t.Parallel()
		src := sound + "  b:\n    timeout-minutes: 2\n    steps:\n      - run: x\n"
		got := scanWorkflow("a.yaml", src)
		assert.Equal(t, 2, got.checkedJobs)
		assert.Equal(t, 1, got.checkedSteps)
	})

	t.Run("違反の行番号はステップ内の該当行を指す", func(t *testing.T) {
		t.Parallel()
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - if: failure()\n        uses: ./.github/actions/upsert-pr-comment\n        with:\n          title: \"## ⚠️ CUT OFF\"\n"
		got := scanWorkflow("a.yaml", src)
		require.Len(t, got.findings, 1)
		assert.Equal(t, 5, got.findings[0].Line)
	})

	t.Run("同じステップの複数欠落", func(t *testing.T) {
		t.Parallel()

		// if: と title: は別々の問いなので、片方の欠落でもう片方の検査を止めない。
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - uses: ./.github/actions/upsert-pr-comment\n"
		got := scanWorkflow("a.yaml", src)
		require.Len(t, got.findings, 2)
		assert.Contains(t, got.findings[0].Message, "if: がありません")
		assert.Contains(t, got.findings[1].Message, "title: がありません")
		assert.Equal(t, 5, got.findings[0].Line)
		assert.Equal(t, 5, got.findings[1].Line)
	})

	t.Run("行と YAML でコメント投稿ステップの数が合わなければ落とす", func(t *testing.T) {
		t.Parallel()
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - if: always()\n        uses: >-\n          ./.github/actions/upsert-pr-comment\n        with:\n          title: \"CUT OFF\"\n"
		got := scanWorkflow("a.yaml", src)
		require.Len(t, got.findings, 1)
		assert.Contains(t, got.findings[0].Message, "行では 0 件、YAML では 1 件")
		assert.Equal(t, 2, got.findings[0].Line)
	})

	t.Run("1通りに読めない書き方を落とす", func(t *testing.T) {
		t.Parallel()
		src := "jobs:\n  lint:\n    timeout-minutes: 1\n    name: &c ./.github/actions/upsert-pr-comment\n    steps:\n      - uses: *c\n"
		got := scanWorkflow("a.yaml", src)
		require.Len(t, got.findings, 1)
		assert.Contains(t, got.findings[0].Message, "別名")
		assert.Equal(t, 6, got.findings[0].Line)
	})

	t.Run("timeout違反の行番号", func(t *testing.T) {
		t.Parallel()

		// job 見出しの行を指す。違反を直しに行く先がそこだから。
		src := "jobs:\n  a:\n    runs-on: x\n  b:\n    timeout-minutes: 1\n"
		got := scanWorkflow("a.yaml", src)
		require.Len(t, got.findings, 1)
		assert.Equal(t, 2, got.findings[0].Line)
	})
}

func Test_callsReusableWorkflow(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		line string
		want bool
	}{
		"job 直下の uses":   {line: "    uses: ./.github/workflows/x.yaml", want: true},
		"ステップの uses は違う": {line: "      - uses: actions/checkout@abc", want: false},
		"深い桁の uses も違う":  {line: "        uses: actions/checkout@abc", want: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			job := workflow.Job{Lines: []workflow.Line{{Number: 1, Text: tt.line}}}
			assert.Equal(t, tt.want, callsReusableWorkflow(job))
		})
	}
}

func Test_cutOffHeading(t *testing.T) {
	t.Parallel()
	assert.True(t, cutOffHeading.MatchString("## ⚠️ X: CUT OFF (no result produced)"))
	assert.True(t, cutOffHeading.MatchString("${{ steps.x.outputs.title || '## CUT OFF' }}"))
	assert.False(t, cutOffHeading.MatchString("## 結果"))
	// 大文字小文字は区別する。表記揺れを許すと、見出しの一致が偶然に頼る。
	assert.False(t, cutOffHeading.MatchString("cut off"))
}

func Test_hasJobTimeout(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		line string
		want bool
	}{
		"job 直下": {line: "    timeout-minutes: 10", want: true},
		"ステップの桁は job のものと誤認しない": {line: "        timeout-minutes: 10", want: false},
		"ステップ先頭キーの桁も誤認しない":      {line: "      - timeout-minutes: 10", want: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			job := workflow.Job{Lines: []workflow.Line{{Number: 1, Text: tt.line}}}
			assert.Equal(t, tt.want, hasJobTimeout(job))
		})
	}
}

func Test_callsCommentAction(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		line string
		want bool
	}{
		"ステップ先頭キー": {line: "      - uses: ./.github/actions/upsert-pr-comment", want: true},
		"先頭でない位置":  {line: "        uses: ./.github/actions/upsert-pr-comment", want: true},
		"桁が浅すぎる":   {line: "    uses: ./.github/actions/upsert-pr-comment", want: false},
		"別のアクション":  {line: "        uses: ./.github/actions/notify-detail", want: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			step := workflow.Step{Lines: []workflow.Line{{Number: 1, Text: tt.line}}}
			assert.Equal(t, tt.want, callsCommentAction(step))
		})
	}
}

func Test_checkCommentStep(t *testing.T) {
	t.Parallel()

	const (
		uses  = "uses: ./.github/actions/upsert-pr-comment\n"
		title = "with:\n  title: \"${{ steps.x.outputs.title || '## CUT OFF' }}\"\n"
	)
	// step の先頭を2行目に置く。所見が step の行を指すのか、キーの行を指すのかを見分ける。
	step := func(t *testing.T, body string) *yaml.Node {
		t.Helper()
		var doc yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte("\n"+body), &doc))
		return doc.Content[0]
	}

	t.Run("打ち切りに到達する if: と打ち切りの見出しがそろえば違反を返さない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, checkCommentStep("a.yaml", "lint", step(t, uses+"if: always()\n"+title)))
	})

	for name, tt := range map[string]struct {
		body     string
		messages []string
		numbers  []int
	}{
		"if: が無い":           {uses + title, []string{"if: がありません"}, []int{2}},
		"if: が打ち切りに到達しない":   {uses + "if: failure()\n" + title, []string{"打ち切りに到達しません"}, []int{3}},
		"title: が無い":        {uses + "if: always()\nwith:\n  body-file: /tmp/x\n", []string{"title: がありません"}, []int{2}},
		"title: に見出しが無い":    {uses + "if: always()\nwith:\n  title: x\n", []string{"打ち切り時の見出しがありません"}, []int{5}},
		"title: が行末のコメントだけ": {uses + "if: always()\nwith:\n  title: x # CUT OFF\n", []string{"打ち切り時の見出しがありません"}, []int{5}},
		"どちらも無い":            {uses, []string{"if: がありません", "title: がありません"}, []int{2, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := checkCommentStep("a.yaml", "lint", step(t, tt.body))
			require.Len(t, got, len(tt.messages))
			for i, f := range got {
				assert.Equal(t, "a.yaml", f.File)
				assert.Equal(t, tt.numbers[i], f.Line)
				assert.Contains(t, f.Message, tt.messages[i])
				assert.Contains(t, f.Message, "`lint`")
			}
		})
	}
}

func Test_commentSteps(t *testing.T) {
	t.Parallel()
	jobs := jobNodes("jobs:\n  a:\n    steps:\n      - uses: other\n      - uses: >-\n          ./.github/actions/upsert-pr-comment\n  b:\n    steps: {}\n")
	got := commentSteps(mapValue(jobs, "a"))
	require.Len(t, got, 1)
	assert.Equal(t, 5, got[0].Line)
	assert.Empty(t, commentSteps(mapValue(jobs, "b")))
	assert.Empty(t, commentSteps(nil))
}

func Test_scanComments(t *testing.T) {
	t.Parallel()

	const src = "jobs:\n  a:\n    needs: [scan]\n    steps:\n      - uses: ./.github/actions/upsert-pr-comment\n      - uses: >-\n          ./.github/actions/upsert-pr-comment\n"
	job := workflow.SplitJobs(src).Jobs[0]

	t.Run("件数の食い違い、step、job の順に所見を返し、YAML の件数を数える", func(t *testing.T) {
		t.Parallel()
		nodes := jobNodes(src)
		steps := commentSteps(mapValue(nodes, "a"))
		require.Len(t, steps, 2)
		first, second := checkCommentStep("a.yaml", "a", steps[0]), checkCommentStep("a.yaml", "a", steps[1])
		require.NotEmpty(t, first)
		require.NotEqual(t, first, second)

		findings, n := scanComments("a.yaml", job, nodes)
		assert.Equal(t, 2, n)
		require.NotEmpty(t, findings)
		assert.Contains(t, findings[0].Message, "行では 1 件、YAML では 2 件")
		assert.Equal(t, slices.Concat(first, second, checkCommentJob("a.yaml", job, nodes)), findings[1:])
	})

	t.Run("YAML として読めなければ、行の件数だけを返す", func(t *testing.T) {
		t.Parallel()
		findings, n := scanComments("a.yaml", job, nil)
		assert.Empty(t, findings)
		assert.Equal(t, 1, n)
	})
}

func Test_checkCommentJob(t *testing.T) {
	t.Parallel()

	src := func(head string) string {
		return strings.Replace(sound, "    timeout-minutes: 10\n", "    timeout-minutes: 10\n"+head, 1)
	}
	for name, head := range map[string]string{
		"待つ job が無ければ、job の if: を問わない": "    if: github.event_name == 'pull_request'\n",
		"always() なら通る":       "    needs: [scan]\n    if: always() && github.event_name == 'pull_request'\n",
		"cancelled() なら通る":    "    needs: scan\n    if: success() || cancelled()\n",
		"折り畳んだ always() なら通る": "    needs: [scan]\n    if: >-\n      always()\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, scanWorkflow("a.yaml", src(head)).findings)
		})
	}

	for name, c := range map[string]struct {
		head string
		line int
	}{
		"if: が無ければ、job の行に違反":       {"    needs: [scan]\n", 2},
		"イベントだけの if: は、その行に違反":      {"    needs: [scan]\n    if: github.event_name == 'pull_request'\n", 5},
		"failure() は打ち切りに到達しないので違反": {"    needs: [scan]\n    if: failure()\n", 5},
		"引用符付きの needs も待つ job":      {"    \"needs\" : [scan]\n    if: failure()\n", 5},
		"行末のコメントの always() は数えない":   {"    needs: [scan]\n    if: failure() # always()\n", 5},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := scanWorkflow("a.yaml", src(c.head)).findings
			require.Len(t, got, 1)
			assert.Equal(t, c.line, got[0].Line)
			assert.Contains(t, got[0].Message, "job の if: が打ち切りに到達しません")
		})
	}

	t.Run("読めない needs: は、その行に違反", func(t *testing.T) {
		t.Parallel()
		got := scanWorkflow("a.yaml", src("    needs: {a: b}\n    if: always()\n")).findings
		require.Len(t, got, 1)
		assert.Equal(t, 4, got[0].Line)
		assert.Contains(t, got[0].Message, "needs: を読めません")
	})

	t.Run("コメントしない job の if: は見ない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, scanWorkflow("a.yaml", "jobs:\n  a:\n    timeout-minutes: 1\n    needs: [b]\n    steps:\n      - run: x\n").findings)
	})
}

func Test_jobNodes(t *testing.T) {
	t.Parallel()

	t.Run("jobs: の mapping を返す", func(t *testing.T) {
		t.Parallel()
		assert.NotNil(t, mapValue(jobNodes("jobs:\n  a: {}\n"), "a"))
	})

	for name, src := range map[string]string{"読めない": "jobs: [\n", "空": "", "jobs: が無い": "on: push\n"} {
		t.Run(name+"なら nil", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, jobNodes(src))
		})
	}
}

func Test_unreadJobs(t *testing.T) {
	t.Parallel()

	const step = "    timeout-minutes: 1\n    steps:\n      - uses: ./.github/actions/upsert-pr-comment\n        if: always()\n        with:\n          title: \"CUT OFF\"\n"
	const good = "jobs:\n  lint:\n" + step
	for name, extra := range map[string]string{
		"コロンの前の空白": "  hidden :\n" + step,
		"流れの形":     "  hidden: {runs-on: x, steps: [{uses: ./.github/actions/upsert-pr-comment}]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			findings := scanWorkflow("a.yaml", good+extra).findings
			require.NotEmpty(t, findings)
			assert.Contains(t, findings[len(findings)-1].Message, "job `hidden` の見出しを行で読めません")
			assert.Equal(t, 9, findings[len(findings)-1].Line)
		})
	}
	assert.Empty(t, scanWorkflow("a.yaml", good).findings)
	assert.Empty(t, unreadJobs("a.yaml", nil, nil), "YAML として読めない workflow は judgeFindings が落とす")
}

func Test_checkCommentJob_together(t *testing.T) {
	t.Parallel()

	src := func(stepIf string) string {
		return "jobs:\n  scan:\n    timeout-minutes: 1\n  report:\n    needs: scan\n    if: always() && needs.scan.outputs.mode == 'on'\n    timeout-minutes: 1\n    steps:\n" +
			"      - uses: ./.github/actions/upsert-pr-comment\n        if: " + stepIf + "\n        with:\n          title: \"CUT OFF\"\n"
	}
	assert.Empty(t, scanWorkflow("a.yaml", src("always()")).findings)
	assert.Len(t, scanWorkflow("a.yaml", src("failure()")).findings, 1, "step だけの違反を2度数えない")
	findings := scanWorkflow("a.yaml", src("always() && needs.scan.outputs.mode != 'on'")).findings
	require.Len(t, findings, 1)
	assert.Contains(t, findings[0].Message, "job の if: と合わせると")
	assert.Equal(t, 10, findings[0].Line)
}
