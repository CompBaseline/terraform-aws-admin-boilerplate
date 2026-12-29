package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

	t.Run("欄が3つでない行は event の行にせず、道具の行の読み手に残す", func(t *testing.T) {
		t.Parallel()
		lines := []string{"event", "event a.yaml", "event develop a.yaml job"}
		events, rest, reasons := splitEvents("x", lines)
		assert.Empty(t, events)
		assert.Equal(t, lines, rest)
		assert.Empty(t, reasons)
	})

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
		"数が同じでも workflow が入れ替われば失敗": {toolOrder, []eventRow{{"line-verify.yaml", "push"}}, []string{applyDev}, toolResult{reasons: []string{
			"先頭の promotion-order が、terraform-apply-dev.yaml の起動のイベントの行を出しません",
			"先頭の promotion-order の起動のイベントの行の line-verify.yaml が、ほかの契約の行にありません",
		}}},
		"merge の木に workflow が無ければ失敗": {toolOrder, []eventRow{{"none.yaml", "push"}}, []string{"none.yaml"}, toolResult{reasons: []string{"merge の木に workflow none.yaml がありません: " + assert.AnError.Error()}}},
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

	t.Run("名前に空白と引用符を持つ job も、書いた字面のまま照らす", func(t *testing.T) {
		t.Parallel()
		const quoted = `適用 "dev" 1`
		for _, job := range []string{"apply-dev-identity", "apply-dev-workload"} {
			files := edited(t, applyDev, "  "+job+":\n", "  "+job+":\n    name: "+quoted+"\n")
			out := strings.Replace(okOut, `"`+job+`"`, strconv.Quote(quoted), 1)
			assert.Equal(t, toolResult{}, readResult(out, "dev", a, b, wfOf(files)), job)
			got := readResult(out, "dev", a, b, wfOf(okFiles()))
			require.Len(t, got.reasons, 1, job)
			assert.Contains(t, got.reasons[0], "探す job "+quoted+" がありません")
		}
	})

	t.Run("木ごとの job の件数は、違っても2桁でもよい", func(t *testing.T) {
		t.Parallel()
		for good, want := range map[string]toolResult{okOut: {}, oldOut: {unchecked: true}} {
			out := strings.Replace(good, b+" jobs 4", b+" jobs 10", 1)
			assert.Equal(t, want, readResult(out, "dev", a, b, wfOf(okFiles())))
			out = strings.Replace(good, a+" jobs 4", a+" jobs 10", 1)
			assert.Equal(t, want, readResult(out, "dev", a, b, wfOf(okFiles())))
		}
	})

	for _, tail := range []string{" event", " event " + applyDev, " apply \"a\" \"b\""} {
		t.Run("途中で切れた末尾"+tail+"は、旧い形と読まずに失敗", func(t *testing.T) {
			t.Parallel()
			got := readResult(strings.Replace(oldOut, a+" jobs 4", a+" jobs 4"+tail, 1), "dev", a, b, wfOf(okFiles()))
			assert.False(t, got.unchecked)
			require.Len(t, got.reasons, 1)
			assert.Contains(t, got.reasons[0], "先頭の promotion-egress read の出力を読めません")
		})
	}

	lost := func(job string) string {
		return "merge の木の terraform-apply-dev.yaml に、先頭の promotion-egress が探す job " + job + " がありません（名前を字面から1つに決められない job も、在ると数えません）"
	}
	const id, wl = "apply-dev-identity", "apply-dev-workload"
	for name, c := range map[string]struct {
		from, to string
		want     []string
	}{
		"job id の改名":           {"  " + id + ":\n", "  renamed:\n", []string{lost(id)}},
		"name: による表示の名前の改名":    {"  " + wl + ":\n", "  " + wl + ":\n    name: renamed\n", []string{lost(wl)}},
		"job の削除":              {"  " + wl + ":\n    runs-on: ubuntu-24.04\n    steps: []\n", "", []string{lost(wl)}},
		"式を含む名前":               {"  " + id + ":\n", "  " + id + ":\n    name: ${{ github.ref }}\n", []string{lost(id), lost(wl)}},
		"matrix":               {"  " + id + ":\n", "  " + id + ":\n    strategy:\n      matrix:\n        a: [1]\n", []string{lost(id), lost(wl)}},
		"再利用する workflow の呼び出し": {"  " + id + ":\n    runs-on: ubuntu-24.04\n    steps: []\n", "  " + id + ":\n    uses: ./.github/workflows/x.yaml\n", []string{lost(id)}},
	} {
		t.Run("merge の木の apply の job が"+name+"なら、名前を挙げて失敗", func(t *testing.T) {
			t.Parallel()
			got := readResult(okOut, "dev", a, b, wfOf(edited(t, applyDev, c.from, c.to)))
			assert.Equal(t, toolResult{reasons: c.want}, got)
		})
	}

	t.Run("2つとも改名すれば、2つとも挙げて失敗", func(t *testing.T) {
		t.Parallel()
		files := edited(t, applyDev, "  "+id+":\n", "  x:\n")
		files[applyDev] = strings.Replace(files[applyDev], "  "+wl+":\n", "  y:\n", 1)
		assert.Equal(t, []string{lost(id), lost(wl)}, readResult(okOut, "dev", a, b, wfOf(files)).reasons)
	})

	t.Run("merge の木に workflow が無ければ、読めない理由だけを1つ返す", func(t *testing.T) {
		t.Parallel()
		files := okFiles()
		delete(files, applyDev)
		got := readResult(okOut, "dev", a, b, wfOf(files))
		require.Len(t, got.reasons, 1)
		assert.Contains(t, got.reasons[0], "merge の木に workflow terraform-apply-dev.yaml がありません")
	})

	for name, tail := range map[string]string{
		"job の名前が無い":     "",
		"job の名前が1つ":     ` apply "apply-dev-identity"`,
		"job の名前が3つ":     ` apply "a" "b" "c"`,
		"同じ job の名前が2つ":  ` apply "apply-dev-identity" "apply-dev-identity"`,
		"identity の名前が空": ` apply "" "apply-dev-workload"`,
		"workload の名前が空": ` apply "apply-dev-identity" ""`,
		"引用符の無い名前":       " apply apply-dev-identity apply-dev-workload",
		"読めない字面の名前":      ` apply "\q" "apply-dev-workload"`,
		"2つ目が読めない字面":     ` apply "apply-dev-identity" "\q"`,
	} {
		t.Run("event の組に続く "+name+"なら読めないとして失敗", func(t *testing.T) {
			t.Parallel()
			head, _, _ := strings.Cut(okOut, " apply ")
			_, rest, _ := strings.Cut(okOut, "\n")
			got := readResult(head+tail+"\n"+rest, "dev", a, b, wfOf(okFiles()))
			assert.False(t, got.unchecked)
			require.Len(t, got.reasons, 1)
			assert.Contains(t, got.reasons[0], "先頭の promotion-egress read の出力を読めません")
		})
	}

	for form, good := range map[string]string{"新しい形": okOut, "旧い形": oldOut} {
		l := strings.SplitAfter(good, "\n")
		for name, out := range map[string]string{
			"空":                    "",
			"結論だけ":                 l[2],
			"base の行が無い":           l[1] + l[2],
			"head の行が無い":           l[0] + l[2],
			"結論が無い":                l[0] + l[1],
			"結論が受理でない":             l[0] + l[1] + "promotion-egress: verdict reject\n",
			"順が逆":                  l[1] + l[0] + l[2],
			"base の行が2つ":           l[0] + good,
			"結論の後に空行が在る":           good + "\n",
			"結論の後に行が在る":            good + "❌ promotion-egress: 読み取り失敗\n",
			"結論の後に壊れた結論が在る":        good + "promotion-egress:verdict reject\n",
			"行の間に読めない行が在る":         l[0] + "x\n" + l[1] + l[2],
			"base の env だけが違う":     strings.Replace(l[0], "read dev", "read stg", 1) + l[1] + l[2],
			"head の env だけが違う":     l[0] + strings.Replace(l[1], "read dev", "read stg", 1) + l[2],
			"base の区分だけが違う":        strings.Replace(l[0], " base ", " head ", 1) + l[1] + l[2],
			"head の区分だけが違う":        l[0] + strings.Replace(l[1], " head ", " base ", 1) + l[2],
			"base の SHA だけが違う":     strings.Replace(l[0], a, b, 1) + l[1] + l[2],
			"head の SHA だけが違う":     l[0] + strings.Replace(l[1], b, a, 1) + l[2],
			"base の job が0件":       strings.Replace(l[0], "jobs 4", "jobs 0", 1) + l[1] + l[2],
			"head の job が0件":       l[0] + strings.Replace(l[1], "jobs 4", "jobs 0", 1) + l[2],
			"base の行に余りが在る":        strings.TrimSuffix(l[0], "\n") + " x\n" + l[1] + l[2],
			"head の行が event の組を持つ": l[0] + strings.TrimSuffix(l[1], "\n") + " event " + applyDev + ` push apply "a" "b"` + "\n" + l[2],
		} {
			t.Run(form+": "+name+"出力は失敗にし、unchecked にしない", func(t *testing.T) {
				t.Parallel()
				got := readResult(out, "dev", a, b, wfOf(okFiles()))
				assert.False(t, got.unchecked)
				require.Len(t, got.reasons, 1)
				assert.Contains(t, got.reasons[0], "先頭の promotion-egress read の出力を読めません")
			})
		}
	}
}

func Test_applyJobReasons(t *testing.T) {
	t.Parallel()
	assert.Empty(t, applyJobReasons(applyDev, []string{"apply-dev-identity", "apply-dev-workload"}, wfOf(okFiles())))
	assert.Len(t, applyJobReasons(applyDev, []string{"apply-dev-identity", "x"}, wfOf(okFiles())), 1)
	assert.Empty(t, applyJobReasons("none.yaml", []string{"x"}, wfOf(okFiles())), "読めない workflow は eventResult が述べる")
}

func Test_entryLines(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		r      result
		lines  []string
		reason string
	}{
		"成功なら契約の行を返す": {r: result{out: "promotion-lock: contract a b\nほかの行\n"}, lines: []string{"a b"}},
		"失敗なら行を返さず理由": {r: result{out: "promotion-lock: contract a b\nx\n", code: 1}, reason: "先頭の promotion-lock contract が失敗しました: "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := okTools()
			f.outputs[toolLock+" contract"] = c.r
			lines, reason := entryLines(f.deps(), "tip", toolLock, toolLock)
			assert.Equal(t, c.lines, lines)
			if c.reason == "" {
				assert.Empty(t, reason)
				return
			}
			assert.Contains(t, reason, c.reason)
		})
	}
}

func Test_lineReasons(t *testing.T) {
	t.Parallel()
	ct := contractTools[slices.IndexFunc(contractTools, func(c contractTool) bool { return c.name == toolOrder })]
	lines := contractLines(orderOld, toolOrder)
	reasons, unchecked := lineReasons(ct, lines, wfOf(okFiles()), true)
	assert.Empty(t, reasons)
	assert.True(t, unchecked, "event の行が無く、ほかの行が合う")
	reasons, unchecked = lineReasons(ct, append(lines, "a b"), wfOf(okFiles()), true)
	assert.Len(t, reasons, 1)
	assert.False(t, unchecked, "ほかの行が合わなければ数えない")
	reasons, unchecked = lineReasons(ct, []string{contractNone}, wfOf(okFiles()), false)
	assert.Empty(t, reasons)
	assert.False(t, unchecked, "prd の無い宣言は none だけを求める")
	reasons, _ = lineReasons(ct, lines, wfOf(okFiles()), false)
	assert.Len(t, reasons, 1)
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
		"lock の1つの workflow だけ行が無い": {tool: toolLock, out: lockOld + "promotion-lock: contract event deploy-gate-admin.yaml pull_request\npromotion-lock: contract event terraform-apply.yaml push\n",
			reasons: []string{"先頭の promotion-lock が、admin-recovery-approve.yaml の起動のイベントの行を出しません"}},
		"行が無く、ほかの行も合わない order は unchecked に数えない": {tool: toolOrder, out: orderOld + "promotion-order: contract a b\n",
			reasons: []string{`promotion-order の契約の行 "a b" を読めません`}},
		"event という名前の宛先の job の行を、event の行と取り違えない": {tool: toolOrder, out: strings.ReplaceAll(orderOK, " production ", " event ")},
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

// mixedDeps は、scripts/old.txt を持つ木から build した道具のうち old だけが、event の行を出さない起動の口を返します。
// build していない道具の起動は落とす。
func mixedDeps(old []string) deps {
	d := okTools().deps()
	exec, build := d.exec, d.build
	builtOld := map[string]bool{}
	d.build = func(src, pkg, out string) error {
		if _, err := os.Stat(filepath.Join(src, "scripts", "go.mod")); err != nil {
			return err
		}
		_, err := os.Stat(filepath.Join(src, "scripts", "old.txt"))
		builtOld[out] = err == nil
		return build(src, pkg, out)
	}
	d.exec = func(bin, cwd string, env []string, args ...string) (string, int, error) {
		tool := filepath.Base(bin)
		fromOld, built := builtOld[bin]
		if !built {
			return "", 0, os.ErrNotExist
		}
		if fromOld && slices.Contains(old, tool) {
			return fillArgs(map[string]string{toolOrder: orderOld, toolLock: lockOld, toolEgress: egressOld}[tool], args), 0, nil
		}
		return exec(bin, cwd, env, args...)
	}
	return d
}

// mixedReport は、先頭ごとの行の期待です。oldAt の先頭だけが、old の道具の event-unchecked の行を持つ。
func mixedReport(tips, scripts map[string]string, old, oldAt []string) string {
	var want strings.Builder
	for _, row := range [][2]string{{"admin", "admin"}, {"production", "prd"}, {"develop", "dev"}} {
		head := "promotion-compat: " + row[0] + " " + row[1] + " "
		want.WriteString(head + tips[row[0]] + " " + scripts[row[0]] + " ok\n")
		if !slices.Contains(oldAt, row[0]) {
			continue
		}
		for _, tool := range old {
			want.WriteString(head + "event-unchecked " + tool + "\n")
		}
	}
	return want.String()
}

// Test_run_events は、event の行を持つ先頭・持たない先頭・その混在で、出す行の全体を固定します。新旧の道具は、先頭の scripts の
// 木が違い、別に build される。
func Test_run_events(t *testing.T) {
	t.Parallel()
	three := []string{toolEgress, toolOrder, toolLock}
	for name, c := range map[string]struct {
		old    []string // event の行を持たない道具
		oldAt  []string // その道具を持つデプロイブランチ
		builds int
		count  int
	}{
		"すべての先頭が行を持つ":         {nil, nil, 1, 0},
		"すべての先頭が行を持たない":       {three, []string{"admin", "production", "develop"}, 1, 9},
		"production だけが持たない":  {three, []string{"production"}, 2, 3},
		"admin の2つの道具だけが持たない": {[]string{toolEgress, toolLock}, []string{"admin"}, 2, 2},
		"2つの先頭の1つの道具だけが持たない":  {[]string{toolOrder}, []string{"admin", "develop"}, 2, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			base := r.commit(baseTree())
			oldTree := baseTree().with("scripts/old.txt", "old\n")
			tips, scripts := map[string]string{}, map[string]string{}
			for _, b := range []string{"admin", "production", "develop"} {
				tr := baseTree()
				if slices.Contains(c.oldAt, b) {
					tr = oldTree
				}
				tips[b] = r.commit(tr.with("tip.txt", b+"\n"))
				scripts[b] = gitT(t, r.dir, "rev-parse", tips[b]+":scripts")
			}
			merge := r.commit(baseTree())
			r.tips(tips)
			d := mixedDeps(c.old)
			want := mixedReport(tips, scripts, c.old, c.oldAt) +
				fmt.Sprintf("promotion-compat: targets 3 examined 3 left-out 0 refused 0 builds %d failed 0 event-unchecked %d\n", c.builds, c.count)
			var out bytes.Buffer
			assert.Equal(t, 0, run([]string{"check"}, envOf(base, merge, t.TempDir()), d, r.dir, &out), out.String())
			assert.Equal(t, want, out.String())
		})
	}
}

func Test_judge_events(t *testing.T) {
	t.Parallel()
	const applyPrd = ".github/workflows/terraform-apply-prd.yaml"
	lost := strings.Replace(baseTree()[applyPrd], "  push:\n", "  schedule:\n", 1)
	bins := map[string]string{toolEgress: toolEgress, toolOrder: toolOrder, toolLock: toolLock, toolSettings: toolSettings}
	for name, c := range map[string]struct {
		tip, merge tree
		want       []string
	}{
		"merge の木でだけ失えば失敗": {baseTree(), baseTree().with(applyPrd, lost), []string{"merge の木の terraform-apply-prd.yaml が、先頭の promotion-egress が探す push で起動しません"}},
		"先頭の木でだけ失っていれば通る":  {baseTree().with(applyPrd, lost), baseTree(), nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, merge := world(t, baseTree(), c.merge, c.tip)
			tip := gitT(t, r.dir, "rev-parse", "refs/remotes/origin/production")
			v := judge(okTools().deps(), r.dir, t.TempDir(), merge, target{branch: "production", env: "prd", tip: tip}, builtTools{bins: bins})
			assert.Equal(t, c.want, v.reasons)
			assert.Empty(t, v.unchecked)
		})
	}
}
