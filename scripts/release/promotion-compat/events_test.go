package main

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/lineshape"
)

const (
	applyDev = "terraform-apply-dev.yaml"
	recovery = "admin-recovery-approve.yaml"
)

func Test_splitEvents(t *testing.T) {
	t.Parallel()

	t.Run("event の行とほかの行を、順を保って分ける", func(t *testing.T) {
		t.Parallel()
		events, rest, reasons := splitEvents("x", []string{"job a.yaml j", "event a.yaml push", "output a.yaml event", "event b.yaml push"})
		assert.Equal(t, []eventRow{{"a.yaml", "push"}, {"b.yaml", "push"}}, events)
		assert.Equal(t, []string{"job a.yaml j", "output a.yaml event"}, rest)
		assert.Empty(t, reasons)
	})

	for name, line := range map[string]string{"欄が足りない": "event a.yaml", "欄が多い": "event a.yaml push x", "種類だけ": "event"} {
		t.Run(name+"event の行は理由にする", func(t *testing.T) {
			t.Parallel()
			events, rest, reasons := splitEvents("x", []string{line})
			assert.Empty(t, events)
			assert.Empty(t, rest)
			assert.Equal(t, []string{fmt.Sprintf("x の契約の行 %q を読めません", line)}, reasons)
		})
	}

	t.Run("同じ行が2つなら理由にし、同じ workflow の別のイベントは重複にしない", func(t *testing.T) {
		t.Parallel()
		events, _, reasons := splitEvents("x", []string{"event a.yaml push", "event a.yaml push", "event a.yaml pull_request"})
		assert.Equal(t, []eventRow{{"a.yaml", "push"}, {"a.yaml", "pull_request"}}, events)
		assert.Equal(t, []string{`x の契約の行 "event a.yaml push" が2つ以上あります`}, reasons)
	})
}

func Test_workflowsAtField(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"b", "d"}, workflowsAtField([]string{"a b", "c b x", "e", "c d"}, 1))
	assert.Empty(t, workflowsAtField(nil, 0))
}

func Test_eventResult(t *testing.T) {
	t.Parallel()
	push := []eventRow{{applyDev, "push"}}
	for name, c := range map[string]struct {
		tool   string
		events []eventRow
		named  []string
		want   toolResult
	}{
		"在って合えば理由なし":                   {toolOrder, push, []string{applyDev}, toolResult{}},
		"行の無い order は unchecked":       {toolOrder, nil, []string{applyDev}, toolResult{unchecked: true}},
		"行の無い lock は unchecked":        {toolLock, nil, []string{applyDev}, toolResult{unchecked: true}},
		"行の無い egress は unchecked":      {toolEgress, nil, []string{""}, toolResult{unchecked: true}},
		"行の無い repo-settings は失敗":       {toolSettings, nil, []string{applyDev}, toolResult{reasons: []string{"先頭の repo-settings が、起動のイベントの行を1つも出しません"}}},
		"on: に無いイベントは失敗":               {toolOrder, []eventRow{{applyDev, "schedule"}}, []string{applyDev}, toolResult{reasons: []string{"merge の木の terraform-apply-dev.yaml が、先頭の promotion-order が探す schedule で起動しません"}}},
		"一部の workflow だけ行が無ければ失敗":      {toolLock, push, []string{applyDev, recovery}, toolResult{reasons: []string{"先頭の promotion-lock が、admin-recovery-approve.yaml の起動のイベントの行を出しません"}}},
		"ほかの行に無い workflow の event は失敗": {toolLock, append([]eventRow{{recovery, "workflow_dispatch"}}, push...), []string{applyDev}, toolResult{reasons: []string{"先頭の promotion-lock の起動のイベントの行の admin-recovery-approve.yaml が、ほかの契約の行にありません"}}},
		"merge の木に workflow が無ければ失敗":   {toolOrder, []eventRow{{"none.yaml", "push"}}, []string{"none.yaml"}, toolResult{reasons: []string{"merge の木に workflow none.yaml がありません: " + assert.AnError.Error()}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, eventResult(c.tool, c.events, c.named, wfOf(okFiles())))
		})
	}
}

func Test_readResult(t *testing.T) {
	t.Parallel()
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	args := []string{"--env", "dev", "--base-sha", a, "--head-sha", b}
	okOut, oldOut := fillArgs(egressOK, args), fillArgs(egressOld, args)
	lines := strings.SplitAfter(okOut, "\n")

	t.Run("新しい形は、起動のイベントを照らして理由なし", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, toolResult{}, readResult(okOut, "dev", a, b, wfOf(okFiles())))
	})

	t.Run("旧い形は unchecked", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, toolResult{unchecked: true}, readResult(oldOut, "dev", a, b, wfOf(okFiles())))
	})

	t.Run("merge の木の on: からイベントが消えれば失敗", func(t *testing.T) {
		t.Parallel()
		got := readResult(okOut, "dev", a, b, wfOf(edited(t, applyDev, "  push:\n", "  workflow_dispatch:\n")))
		assert.Equal(t, []string{"merge の木の terraform-apply-dev.yaml が、先頭の promotion-egress が探す push で起動しません"}, got.reasons)
	})

	for name, out := range map[string]string{
		"空":                    "",
		"結論だけ":                 lines[2],
		"head の行が無い":           lines[0] + lines[2],
		"結論が無い":                lines[0] + lines[1],
		"結論が受理でない":             lines[0] + lines[1] + "promotion-egress: verdict reject\n",
		"順が逆":                  lines[1] + lines[0] + lines[2],
		"base の行が2つ":           lines[0] + okOut,
		"env が違う":              strings.ReplaceAll(okOut, "read dev", "read stg"),
		"base の SHA が違う":       strings.Replace(okOut, a, b, 1),
		"head の SHA が違う":       strings.Replace(okOut, b, a, 1),
		"job が0件":              strings.Replace(okOut, "jobs 4 event", "jobs 0 event", 1),
		"event の組が途中で切れる":      strings.Replace(okOut, applyDev+" push", applyDev, 1),
		"event の組の後に余りが在る":     strings.Replace(okOut, applyDev+" push", applyDev+" push x", 1),
		"head の行が event の組を持つ": lines[0] + strings.TrimSuffix(lines[1], "\n") + " event " + applyDev + " push\n" + lines[2],
	} {
		t.Run(name+"出力は失敗にし、unchecked にしない", func(t *testing.T) {
			t.Parallel()
			got := readResult(out, "dev", a, b, wfOf(okFiles()))
			assert.False(t, got.unchecked)
			require.Len(t, got.reasons, 1)
			assert.Contains(t, got.reasons[0], "先頭の promotion-egress read の出力を読めません")
		})
	}
}

// Test_contractReasons_events は、contract の3つの道具の event の行を、道具ごとに照らすことを確かめます。
func Test_contractReasons_events(t *testing.T) {
	t.Parallel()
	bins := map[string]string{toolOrder: toolOrder, toolLock: toolLock, toolSettings: toolSettings}
	for name, c := range map[string]struct {
		tool, out string
		files     map[string]string
		reasons   []string
		unchecked []string
	}{
		"order の行が無い": {tool: toolOrder, out: orderOld, unchecked: []string{toolOrder}},
		"lock の行が無い":  {tool: toolLock, out: lockOld, unchecked: []string{toolLock}},
		"repo-settings の行が無い": {tool: toolSettings, out: "repo-settings: contract job line-verify.yaml line-gate\n",
			reasons: []string{"先頭の repo-settings が、起動のイベントの行を1つも出しません"}},
		"order の event の行だけ": {tool: toolOrder, out: "promotion-order: contract event " + applyDev + " push\n",
			reasons: []string{"先頭の promotion-order contract が、起動のイベントのほかの契約の行を1つも出しません"}},
		"order の workflow が push を失う": {tool: toolOrder, out: orderOK, files: edited(t, applyDev, "  push:\n", "  schedule:\n"),
			reasons: []string{"merge の木の terraform-apply-dev.yaml が、先頭の promotion-order が探す push で起動しません"}},
		"lock の承認の workflow が workflow_dispatch を失う": {tool: toolLock, out: lockOK, files: edited(t, recovery, "on: workflow_dispatch", "on: push"),
			reasons: []string{"merge の木の admin-recovery-approve.yaml が、先頭の promotion-lock が探す workflow_dispatch で起動しません"}},
		"repo-settings の線の検証が push を失う": {tool: toolSettings, out: sourceOK, files: edited(t, "line-verify.yaml", "  push:\n", "  pull_request:\n"),
			reasons: []string{"merge の木の line-verify.yaml が、先頭の repo-settings が探す push で起動しません"}},
		"lock の1つの workflow だけ行が無い": {tool: toolLock, out: lockOld + "promotion-lock: contract event deploy-gate-admin.yaml pull_request\n",
			reasons: []string{"先頭の promotion-lock が、admin-recovery-approve.yaml の起動のイベントの行を出しません"}},
		"行が無く、ほかの行も合わない order は unchecked に数えない": {tool: toolOrder, out: orderOld + "promotion-order: contract a b\n",
			reasons: []string{`promotion-order の契約の行 "a b" を読めません`}},
		"読めない event の行しか無い order は unchecked に数えない": {tool: toolOrder, out: orderOld + "promotion-order: contract event x\n",
			reasons: []string{`promotion-order の契約の行 "event x" を読めません`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := okTools()
			f.outputs[c.tool+" contract"] = result{out: c.out}
			files := c.files
			if files == nil {
				files = okFiles()
			}
			reasons, unchecked := contractReasons(f.deps(), "tip", bins, wfOf(files), lineshape.Bundled, true)
			assert.Equal(t, c.reasons, reasons)
			assert.Equal(t, c.unchecked, unchecked)
		})
	}
}

// Test_run_events は、event の行を持つ先頭・持たない先頭・その混在で、出す行の全体を固定します。
func Test_run_events(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		old   []string // event の行を持たない先頭のデプロイブランチ
		count int
	}{
		"すべての先頭が行を持つ":        {nil, 0},
		"すべての先頭が行を持たない":      {[]string{"admin", "production", "develop"}, 9},
		"production だけが持たない": {[]string{"production"}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			base := r.commit(baseTree())
			isOld, tips := map[string]bool{}, map[string]string{}
			for _, b := range []string{"admin", "production", "develop"} {
				tips[b] = r.commit(baseTree().with("tip.txt", b+"\n"))
			}
			for _, b := range c.old {
				isOld[tips[b]] = true
			}
			merge := r.commit(baseTree())
			r.tips(tips)
			d := okTools().deps()
			exec := d.exec
			d.exec = func(bin, cwd string, env []string, args ...string) (string, int, error) {
				tip := strings.TrimPrefix(filepath.Base(cwd), "tip-")
				if args[0] == "read" {
					tip = fillArgs("<base>", args)
				}
				old, ok := map[string]string{toolOrder: orderOld, toolLock: lockOld, toolEgress: egressOld}[filepath.Base(bin)]
				if ok && isOld[tip] {
					return fillArgs(old, args), 0, nil
				}
				return exec(bin, cwd, env, args...)
			}
			scripts := gitT(t, r.dir, "rev-parse", base+":scripts")
			want := ""
			for _, row := range [][2]string{{"admin", "admin"}, {"production", "prd"}, {"develop", "dev"}} {
				head := "promotion-compat: " + row[0] + " " + row[1] + " "
				want += head + tips[row[0]] + " " + scripts + " ok\n"
				if isOld[tips[row[0]]] {
					want += head + "event-unchecked promotion-egress\n" + head + "event-unchecked promotion-order\n" + head + "event-unchecked promotion-lock\n"
				}
			}
			want += fmt.Sprintf("promotion-compat: targets 3 examined 3 left-out 0 refused 0 builds 1 failed 0 event-unchecked %d\n", c.count)
			var out bytes.Buffer
			assert.Equal(t, 0, run([]string{"check"}, envOf(base, merge, t.TempDir()), d, r.dir, &out))
			assert.Equal(t, want, out.String())
		})
	}
}
