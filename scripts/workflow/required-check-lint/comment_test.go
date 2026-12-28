package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/commentjob"
	"scripts/lib/harden"
	"scripts/lib/lintreport"
)

const (
	commentIf    = "    if: always() && github.event_name == 'pull_request'\n"
	commentWrite = "      - if: " + harden.Guard + " && always()\n        continue-on-error: true\n        uses: ./.github/actions/upsert-pr-comment\n"
	commentFetch = "      - if: " + harden.Guard + " && always() && needs.a.outputs.body != ''\n        uses: actions/download-artifact@v8\n" + commentWith
	commentWith  = "        with:\n          artifact-ids: ${{ needs.a.outputs.body }}\n          path: ${{ runner.temp }}/comment\n          merge-multiple: true\n"
)

// commentSrc は、job needs を待つ、正しい形の結果を書く job の YAML です。jobs: の並びの末尾に続ける。
func commentSrc(needs string) string {
	return "  comment:\n    needs: [" + needs + "]\n" + commentIf +
		"    runs-on: x\n    timeout-minutes: 10\n    continue-on-error: true\n    permissions:\n      contents: read\n      pull-requests: write\n" +
		"    steps:\n      - uses: actions/checkout@v4\n" + commentFetch + commentWrite
}

func commentDoc() string { return stepsSrc(stepsBody) + commentSrc("a") }

func commentOf(t *testing.T, src string) (wfDoc, wfJob) {
	t.Helper()
	d := parsed(t, "wf/a.yaml", src)
	return d, d.jobs[len(d.jobs)-1]
}

func Test_wfDoc_commentShape(t *testing.T) {
	t.Parallel()
	d, _ := commentOf(t, commentDoc())
	w := d.commentShape()
	want, err := commentjob.Read("wf/a.yaml", commentDoc())
	require.NoError(t, err)
	assert.Equal(t, want, w, "検査と記録が、同じ workflow を同じ形に読む")
}

func Test_wfJob_commentShape(t *testing.T) {
	t.Parallel()
	_, j := commentOf(t, commentDoc())
	assert.Equal(t, commentjob.Job{ID: "comment", Line: 9, Node: j.node}, j.commentShape())
}

func Test_isCommentJob(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"正しい形の job comment":      {commentDoc(), true},
		"検査の step を持つ、名前だけの job": {commentDoc() + "      - run: make x\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, j := commentOf(t, c.src)
			assert.Equal(t, c.want, isCommentJob(d, j))
		})
	}
}

func Test_checkSteps_commentConditions(t *testing.T) {
	t.Parallel()

	part := checksdecl.PartSelection("a", "p")
	s := checkSteps{parts: map[string]bool{part: true}}
	doc := strings.Replace(stepsSrc(selectStepSrc+stepsBody+"      - run: make p\n        if: always() && "+part+"\n"), "    steps:\n", "    outputs:\n      run: ${{ steps.changes.outputs.run }}\n    steps:\n", 1) + commentSrc("a")
	fromJob := func(sel string) string {
		return strings.ReplaceAll(sel, checksdecl.PartsRun, "needs.a.outputs.run")
	}
	find := func(t *testing.T, step string) []lintreport.Finding {
		t.Helper()
		d, j := commentOf(t, doc+step)
		return s.commentConditions(d, j)
	}

	for name, step := range map[string]string{
		"決まった項だけ":  "",
		"自身の部分の選び": "      - uses: ./.github/actions/upsert-pr-comment\n        if: always() && " + fromJob(part) + "\n",
	} {
		t.Run(name+"なら違反0件", func(t *testing.T) {
			t.Parallel()
			got := find(t, step)
			assert.Empty(t, got, messages(got))
		})
	}

	for name, c := range map[string]struct{ cond, want string }{
		"結果で絞る":                {"needs.a.outputs.status == 'failure'", "項 `needs.a.outputs.status == 'failure'` を置けません"},
		"artifact の有無で絞る":      {"needs.a.outputs.body != ''", "項 `needs.a.outputs.body != ''` を置けません"},
		"別の検査の部分で絞る":           {fromJob(checksdecl.PartSelection("b", "p")), "を置けません"},
		"自分の job に無い step で絞る": {part, "を置けません"},
		"括弧の外の ||":             {"always() || x", "の step の if: を、項の `&&` の積として読めません"},
	} {
		t.Run("書く step を"+name+"と違反", func(t *testing.T) {
			t.Parallel()
			got := find(t, "      - uses: ./.github/actions/upsert-pr-comment\n        if: "+c.cond+"\n")
			require.Len(t, got, 1, messages(got))
			assert.Equal(t, strings.Count(doc, "\n")+2, got[0].Line)
			assert.Contains(t, got[0].Message, c.want)
		})
	}

	t.Run("選びの出力をそのまま渡さない job の出力で絞ると違反", func(t *testing.T) {
		t.Parallel()
		src := swap(t, doc, "      run: ${{ steps.changes.outputs.run }}\n", "      run: '[]'\n")
		d, j := commentOf(t, src+"      - uses: ./.github/actions/upsert-pr-comment\n        if: always() && "+fromJob(part)+"\n")
		got := s.commentConditions(d, j)
		require.Len(t, got, 1, messages(got))
		assert.Contains(t, got[0].Message, "を置けません")
	})

	t.Run("取る step の if: が、artifact-ids と別の出力を問えば違反", func(t *testing.T) {
		t.Parallel()
		src := strings.Replace(commentDoc(), "needs.a.outputs.body != ''", "needs.a.outputs.old != ''", 1)
		require.NotEqual(t, commentDoc(), src)
		d, j := commentOf(t, src)
		got := s.commentConditions(d, j)
		require.Len(t, got, 1, messages(got))
		assert.Contains(t, got[0].Message, "項 `needs.a.outputs.old != ''` を置けません")
	})

	t.Run("steps を読めない job は [commentStepFindings] に任せる", func(t *testing.T) {
		t.Parallel()
		d, j := commentOf(t, "on: workflow_call\njobs:\n  comment:\n    steps: {}\n")
		assert.Empty(t, s.commentConditions(d, j))
	})
}

func Test_checkSteps_comments(t *testing.T) {
	t.Parallel()

	find := func(t *testing.T, src string) []lintreport.Finding {
		t.Helper()
		return checkSteps{}.comments(parsed(t, "wf/a.yaml", src))
	}

	for name, src := range map[string]string{
		"結果を書く job が正しい形": commentDoc(),
		"steps を持たない job": "on: workflow_call\njobs:\n  a:\n    uses: ./.github/workflows/b.yaml\n",
	} {
		t.Run(name+"なら違反0件", func(t *testing.T) {
			t.Parallel()
			got := find(t, src)
			assert.Empty(t, got, messages(got))
		})
	}

	t.Run("結果を書く job の前と後ろの job を、どちらも見る", func(t *testing.T) {
		t.Parallel()
		const post = "      - uses: ./.github/actions/upsert-pr-comment\n"
		got := find(t, stepsSrc(post)+strings.Replace(commentSrc("a"), "needs: [a]", "needs: [a, b]", 1)+"  b:\n    runs-on: x\n    steps:\n"+post)
		require.Len(t, got, 2, messages(got))
		assert.Contains(t, got[0].Message, "job `a` の step が Pull Request へ書きます")
		assert.Contains(t, got[1].Message, "job `b` の step が Pull Request へ書きます")
		assert.Less(t, got[0].Line, got[1].Line)
	})

	t.Run("ほかの job の step が Pull Request へ書けば、その行に違反", func(t *testing.T) {
		t.Parallel()
		got := find(t, stepsSrc(stepsBody+"      - if: always()\n"+stepsComment))
		require.Len(t, got, 1, messages(got))
		assert.Equal(t, 9, got[0].Line)
		assert.Contains(t, got[0].Message, "job `a` の step が Pull Request へ書きます。書く step は job `comment` だけに置きます")
	})

	t.Run("宣言の検査でない reusable workflow へ read-all を渡せば違反", func(t *testing.T) {
		t.Parallel()
		got := find(t, "on: workflow_call\njobs:\n  a:\n    uses: ./.github/workflows/x.yaml\n    permissions: read-all\n")
		require.Len(t, got, 1, messages(got))
		assert.Equal(t, 4, got[0].Line)
		assert.Contains(t, got[0].Message, "へ `pull-requests` の権限を渡します")
	})

	t.Run("書くことが無いときに飛ばす形を一部だけ持てば違反", func(t *testing.T) {
		t.Parallel()
		got := find(t, swap(t, commentDoc(), "    steps:\n", "    outputs:\n      "+commentjob.QuietOutput+": 'true'\n    steps:\n"))
		require.Len(t, got, 1, messages(got))
		assert.Contains(t, got[0].Message, "書くことが無いときに job `comment` を飛ばす形ですが")
	})

	t.Run("結果を書く job の形と、step の if: の違反を、どちらも返す", func(t *testing.T) {
		t.Parallel()
		got := find(t, commentDoc()+"      - run: make x\n        if: github.actor == 'x'\n")
		require.Len(t, got, 2, messages(got))
		assert.Contains(t, got[0].Message, "に、結果を取って書くほかの step があります")
		assert.Contains(t, got[1].Message, "項 `github.actor == 'x'` を置けません")
	})
}

func Test_checkSteps_callGrantFindings(t *testing.T) {
	t.Parallel()

	t.Run("Pull Request の権限を渡してよい reusable workflow は、宣言の検査だけ", func(t *testing.T) {
		t.Parallel()
		s := checkSteps{checked: map[string]bool{"b.yaml": true}}
		find := func(uses, perm string) []lintreport.Finding {
			d := parsed(t, "wf/a.yaml", "on: workflow_call\njobs:\n  a:\n    uses: "+uses+"\n    permissions:\n      pull-requests: "+perm+"\n")
			return s.callGrantFindings(d, d.jobs[0])
		}
		assert.Empty(t, find("./.github/workflows/b.yaml", "write"))
		assert.Empty(t, find("./.github/workflows/b.yaml", "read"))
		assert.Empty(t, find("./.github/workflows/x.yaml", "none"))
		for _, c := range [][2]string{{"./.github/workflows/x.yaml", "write"}, {"o/r/.github/workflows/b.yaml@v1", "write"}, {"./.github/workflows/x.yaml", "read"}} {
			uses := c[0]
			got := find(uses, c[1])
			require.Len(t, got, 1, messages(got))
			assert.Equal(t, 4, got[0].Line)
			assert.Contains(t, got[0].Message, "宣言の検査でない reusable workflow `"+uses+"` へ `pull-requests` の権限を渡します")
		}
	})
}

func Test_writeGrantFindings(t *testing.T) {
	t.Parallel()

	for name, src := range map[string]string{
		"書く job だけが持つ": commentDoc(),
		"reusable workflow を呼ぶ job が、呼ばれる側の和を持つ": "on: workflow_call\njobs:\n  a:\n    uses: ./.github/workflows/b.yaml\n    permissions:\n      pull-requests: write\n",
	} {
		t.Run(name+"なら違反0件", func(t *testing.T) {
			t.Parallel()
			got := writeGrantFindings(parsed(t, "a.yaml", src))
			assert.Empty(t, got, messages(got))
		})
	}

	for name, c := range map[string]struct {
		src  string
		line int
		want string
	}{
		"最上位が持つ":         {"on: workflow_call\npermissions:\n  pull-requests: write\njobs:\n  a:\n    runs-on: x\n", 2, "検査の workflow の最上位の permissions が"},
		"最上位が write-all": {"on: workflow_call\npermissions: write-all\njobs:\n  a:\n    runs-on: x\n", 2, "最上位の permissions が"},
		"検査の job が持つ":    {"on: workflow_call\njobs:\n  a:\n    permissions:\n      pull-requests: write\n", 4, "検査の workflow の job `a` が"},
	} {
		t.Run(name+"と違反", func(t *testing.T) {
			t.Parallel()
			got := writeGrantFindings(parsed(t, "a.yaml", c.src))
			require.Len(t, got, 1, messages(got))
			assert.Equal(t, c.line, got[0].Line)
			assert.Contains(t, got[0].Message, c.want)
		})
	}
}

func Test_grantsPullRequestsWrite(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]bool{
		"pull-requests: write\n": true,
		"pull-requests: read\n":  false,
		"contents: write\n":      false,
		"write-all\n":            true,
		"read-all\n":             false,
		"{}\n":                   false,
		"{contents: read, pull-requests: write}\n": true,
	} {
		t.Run(strings.TrimSpace(src), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, grantsPullRequestsWrite(yamlNode(t, src)))
		})
	}
}

func Test_checkSteps_commentPart(t *testing.T) {
	t.Parallel()
	part := checksdecl.PartSelection("b", "one")
	s := checkSteps{parts: map[string]bool{part: true}}
	from := func(job string) string {
		return strings.ReplaceAll(part, checksdecl.PartsRun, "needs."+job+".outputs.run")
	}
	d := parsed(t, "wf/b.yaml", bundleSrc+"  other:\n    runs-on: x\n    outputs:\n      run: ${{ steps.changes.outputs.run }}\n    steps:\n      - run: y\n")
	assert.True(t, s.commentPart(d, from("b")))
	assert.False(t, s.commentPart(d, from("other")), "選びを読まない job の出力")
	assert.False(t, s.commentPart(d, from("none")), "無い job の出力")
	// 選びの step も出力も正しい形で持つが、その前に任意の run を置き、選びを読む step を持たない job。
	forged := strings.Replace(strings.Replace(bundleHead, "  b:\n", "  other:\n", 1), "    steps:\n", "    steps:\n      - run: y\n", 1)
	require.Contains(t, forged, "  other:\n")
	require.Contains(t, forged, "      - run: y\n")
	d2 := parsed(t, "wf/b.yaml", bundleSrc+forged)
	assert.True(t, s.commentPart(d2, from("b")))
	assert.False(t, s.commentPart(d2, from("other")), "選びの step は在るが、形を検査していない job の出力")
	assert.False(t, s.commentPart(d, part), "自分の job の step の出力")
	assert.False(t, s.commentPart(d, strings.Replace(from("b"), "b:one", "b:two", 1)), "検査が選ばない部分")
}
