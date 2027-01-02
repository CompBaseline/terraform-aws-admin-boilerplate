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
		want   []string
	}{
		"在って合えば理由なし":                   {toolOrder, push, []string{applyDev}, nil},
		"行の無い order は失敗":               {toolOrder, nil, []string{applyDev}, []string{"先頭の promotion-order が、起動のイベントの行を1つも出しません"}},
		"行の無い lock は失敗":                {toolLock, nil, []string{applyDev}, []string{"先頭の promotion-lock が、起動のイベントの行を1つも出しません"}},
		"行の無い egress は失敗":              {toolEgress, nil, nil, []string{"先頭の promotion-egress が、起動のイベントの行を1つも出しません"}},
		"行の無い repo-settings は失敗":       {toolSettings, nil, []string{applyDev}, []string{"先頭の repo-settings が、起動のイベントの行を1つも出しません"}},
		"on: に無いイベントは失敗":               {toolOrder, []eventRow{{applyDev, "schedule"}}, []string{applyDev}, []string{"merge の木の terraform-apply-dev.yaml が、先頭の promotion-order が探す schedule で起動しません"}},
		"一部の workflow だけ行が無ければ失敗":      {toolLock, push, []string{applyDev, recovery}, []string{"先頭の promotion-lock が、admin-recovery-approve.yaml の起動のイベントの行を出しません"}},
		"ほかの行に無い workflow の event は失敗": {toolLock, append([]eventRow{{recovery, "workflow_dispatch"}}, push...), []string{applyDev}, []string{"先頭の promotion-lock の起動のイベントの行の admin-recovery-approve.yaml が、ほかの契約の行にありません"}},
		"数が同じでも workflow が入れ替われば失敗": {toolOrder, []eventRow{{"line-verify.yaml", "push"}}, []string{applyDev}, []string{
			"先頭の promotion-order が、terraform-apply-dev.yaml の起動のイベントの行を出しません",
			"先頭の promotion-order の起動のイベントの行の line-verify.yaml が、ほかの契約の行にありません",
		}},
		"merge の木に workflow が無ければ失敗": {toolOrder, []eventRow{{"none.yaml", "push"}}, []string{"none.yaml"}, []string{"merge の木に workflow none.yaml がありません: " + assert.AnError.Error()}},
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
		assert.Empty(t, readResult(okOut, "dev", a, b, wfOf(okFiles())))
	})

	t.Run("イベントと apply job の名前が無ければ失敗", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"先頭の promotion-egress が、起動のイベントの行を1つも出しません"}, readResult(oldOut, "dev", a, b, wfOf(okFiles())))
	})

	t.Run("merge の木の on: からイベントが消えれば失敗", func(t *testing.T) {
		t.Parallel()
		got := readResult(okOut, "dev", a, b, wfOf(edited(t, applyDev, "  push:\n", "  workflow_dispatch:\n")))
		assert.Equal(t, []string{"merge の木の terraform-apply-dev.yaml が、先頭の promotion-egress が探す push で起動しません"}, got)
	})

	t.Run("名前に空白と引用符を持つ job も、書いた字面のまま照らす", func(t *testing.T) {
		t.Parallel()
		const quoted = `適用 "dev" 1`
		for _, job := range []string{"apply-dev-identity", "apply-dev-workload"} {
			files := edited(t, applyDev, "  "+job+":\n", "  "+job+":\n    name: "+quoted+"\n")
			out := strings.Replace(okOut, `"`+job+`"`, strconv.Quote(quoted), 1)
			assert.Empty(t, readResult(out, "dev", a, b, wfOf(files)), job)
			got := readResult(out, "dev", a, b, wfOf(okFiles()))
			require.Len(t, got, 1, job)
			assert.Contains(t, got[0], "探す job "+quoted+" がありません")
		}
	})

	t.Run("木ごとの job の件数は、違っても2桁でもよい", func(t *testing.T) {
		t.Parallel()
		out := strings.Replace(okOut, b+" jobs 4", b+" jobs 10", 1)
		assert.Empty(t, readResult(out, "dev", a, b, wfOf(okFiles())))
		out = strings.Replace(okOut, a+" jobs 4", a+" jobs 10", 1)
		assert.Empty(t, readResult(out, "dev", a, b, wfOf(okFiles())))
	})

	for _, tail := range []string{" event", " event " + applyDev, " apply \"a\" \"b\""} {
		t.Run("途中で切れた末尾"+tail+"は、旧い形と読まずに失敗", func(t *testing.T) {
			t.Parallel()
			got := readResult(strings.Replace(oldOut, a+" jobs 4", a+" jobs 4"+tail, 1), "dev", a, b, wfOf(okFiles()))
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "先頭の promotion-egress read の出力を読めません")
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
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("2つとも改名すれば、2つとも挙げて失敗", func(t *testing.T) {
		t.Parallel()
		files := edited(t, applyDev, "  "+id+":\n", "  x:\n")
		files[applyDev] = strings.Replace(files[applyDev], "  "+wl+":\n", "  y:\n", 1)
		assert.Equal(t, []string{lost(id), lost(wl)}, readResult(okOut, "dev", a, b, wfOf(files)))
	})

	t.Run("merge の木に workflow が無ければ、読めない理由だけを1つ返す", func(t *testing.T) {
		t.Parallel()
		files := okFiles()
		delete(files, applyDev)
		got := readResult(okOut, "dev", a, b, wfOf(files))
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "merge の木に workflow terraform-apply-dev.yaml がありません")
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
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "先頭の promotion-egress read の出力を読めません")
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
			t.Run(form+": "+name+"出力は読めないとして失敗", func(t *testing.T) {
				t.Parallel()
				got := readResult(out, "dev", a, b, wfOf(okFiles()))
				require.Len(t, got, 1)
				assert.Contains(t, got[0], "先頭の promotion-egress read の出力を読めません")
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
	for name, c := range map[string]struct {
		lines []string
		prd   bool
		want  []string
	}{
		"prd があればイベントの欠落を理由にする": {
			lines: lines, prd: true,
			want: []string{"先頭の promotion-order が、起動のイベントの行を1つも出しません"},
		},
		"イベントの欠落と契約の誤りを両方示す": {
			lines: append(slices.Clone(lines), "a b"), prd: true,
			want: []string{`promotion-order の契約の行 "a b" を読めません`, "先頭の promotion-order が、起動のイベントの行を1つも出しません"},
		},
		"prd がなければ none 単独を受け付ける": {
			lines: []string{contractNone},
		},
		"prd がなければ none とイベントの混在を拒む": {
			lines: []string{contractNone, "event terraform-apply-dev.yaml push"},
			want:  []string{`宣言に env prd の無い先頭の promotion-order contract が、"none" だけを述べません: ["none" "event terraform-apply-dev.yaml push"]`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, lineReasons(ct, c.lines, wfOf(okFiles()), c.prd))
		})
	}
}

func Test_contractReasons_events(t *testing.T) {
	t.Parallel()
	bins := map[string]string{toolOrder: toolOrder, toolLock: toolLock, toolSettings: toolSettings}
	for name, c := range map[string]struct {
		tool, out string
		files     map[string]string
		reasons   []string
	}{
		"order の行が無い": {tool: toolOrder, out: orderOld,
			reasons: []string{"先頭の promotion-order が、起動のイベントの行を1つも出しません"}},
		"lock の行が無い": {tool: toolLock, out: lockOld,
			reasons: []string{"先頭の promotion-lock が、起動のイベントの行を1つも出しません"}},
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
		"イベントの欠落とほかの行の誤りを両方示す": {tool: toolOrder, out: orderOld + "promotion-order: contract a b\n",
			reasons: []string{`promotion-order の契約の行 "a b" を読めません`, "先頭の promotion-order が、起動のイベントの行を1つも出しません"}},
		"event という名前の宛先の job の行を、event の行と取り違えない": {tool: toolOrder, out: strings.ReplaceAll(orderOK, " production ", " event ")},
		"読めない行はイベントの行として受け付けない": {tool: toolOrder, out: orderOld + "promotion-order: contract event x\n",
			reasons: []string{`promotion-order の契約の行 "event x" を読めません`, "先頭の promotion-order が、起動のイベントの行を1つも出しません"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := okTools()
			f.outputs[c.tool+" contract"] = result{out: c.out}
			files := c.files
			if files == nil {
				files = okFiles()
			}
			assert.Equal(t, c.reasons, contractReasons(f.deps(), "tip", bins, wfOf(files), lineshape.Bundled, true))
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

func mixedReport(tips, scripts map[string]string, old, oldAt []string) string {
	var want strings.Builder
	for _, row := range [][2]string{{"admin", "admin"}, {"production", "prd"}, {"develop", "dev"}} {
		head := "promotion-compat: " + row[0] + " " + row[1] + " "
		tip := head + tips[row[0]] + " " + scripts[row[0]]
		if !slices.Contains(oldAt, row[0]) {
			want.WriteString(tip + " ok\n")
			continue
		}
		want.WriteString(tip + " fail\n")
		for _, tool := range old {
			fmt.Fprintf(&want, "❌ %s: 先頭の %s が、起動のイベントの行を1つも出しません\n", row[0], tool)
		}
	}
	return want.String()
}

func Test_run_events(t *testing.T) {
	t.Parallel()
	three := []string{toolEgress, toolOrder, toolLock}
	for name, c := range map[string]struct {
		old    []string // event の行を持たない道具
		oldAt  []string // その道具を持つデプロイブランチ
		builds int
	}{
		"すべての先頭が行を持つ":                 {nil, nil, 1},
		"すべての先頭が行を持たない":               {three, []string{"admin", "production", "develop"}, 1},
		"production の egress が行を持たない": {[]string{toolEgress}, []string{"production"}, 2},
		"production の lock が行を持たない":   {[]string{toolLock}, []string{"production"}, 2},
		"admin の2つの道具が行を持たない":         {[]string{toolEgress, toolLock}, []string{"admin"}, 2},
		"2つの先頭の order が行を持たない":        {[]string{toolOrder}, []string{"admin", "develop"}, 2},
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
			failed := len(c.oldAt)
			want := mixedReport(tips, scripts, c.old, c.oldAt) +
				fmt.Sprintf("promotion-compat: targets 3 examined 3 left-out 0 refused 0 builds %d failed %d\n", c.builds, failed)
			code := 0
			if failed > 0 {
				code = 1
				want += fmt.Sprintf("❌ promotion-compat: 拒否 0 件、読めない先頭 %d 件: %s\n", failed, errCompat)
			}
			var out bytes.Buffer
			assert.Equal(t, code, run([]string{"check"}, envOf(base, merge, t.TempDir()), d, r.dir, &out), out.String())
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
		})
	}
}
