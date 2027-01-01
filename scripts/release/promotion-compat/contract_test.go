package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"scripts/lib/lineshape"
)

// wfOf は、merge の木の代わりに files から workflow を読む workflows を返します。
func wfOf(files map[string]string) *workflows {
	return &workflows{
		read: func(name string) (string, error) {
			body, ok := files[name]
			if !ok {
				return "", assert.AnError
			}
			return body, nil
		},
		cache: map[string]wfResult{},
	}
}

func okFiles() map[string]string {
	out := map[string]string{}
	for p, body := range baseTree() {
		if name, ok := strings.CutPrefix(p, ".github/workflows/"); ok {
			out[name] = body
		}
	}
	return out
}

// edited は、okFiles の file の old（ちょうど1つ在ること）を repl に替えた写しを返します。
func edited(t *testing.T, file, old, repl string) map[string]string {
	t.Helper()
	f := okFiles()
	require.Equal(t, 1, strings.Count(f[file], old), old)
	f[file] = strings.Replace(f[file], old, repl, 1)
	return f
}

func Test_workflowsAt(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	sha := r.commit(baseTree())
	w := workflowsAt(okTools().deps(), r.dir, sha)
	f, err := w.get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.True(t, f.hasJob("deploy-source-check-admin"))
	_, err = w.get("none.yaml")
	assert.Error(t, err)
}

func Test_workflows_get(t *testing.T) {
	t.Parallel()
	calls := 0
	w := &workflows{read: func(name string) (string, error) {
		calls++
		if name == "bad.yaml" {
			return "jobs: [", nil
		}
		return okFiles()[name], nil
	}, cache: map[string]wfResult{}}
	_, err := w.get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	_, err = w.get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	_, err = w.get("bad.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "読めません")
}

func Test_wfFile_hasJob(t *testing.T) {
	t.Parallel()
	get := func(body string) wfFile {
		f, err := wfOf(map[string]string{"w.yaml": body}).get("w.yaml")
		require.NoError(t, err)
		return f
	}
	f := get("jobs:\n  a:\n    runs-on: x\n  b:\n    name: B\n    runs-on: x\n")
	assert.True(t, f.hasJob("a"))
	assert.True(t, f.hasJob("B"))
	assert.False(t, f.hasJob("b"))
	assert.False(t, get("jobs:\n  a:\n    runs-on: x\n  b:\n    name: a\n    runs-on: x\n").hasJob("a"), "同じ名前の job が2つ")
	assert.False(t, get("jobs:\n  a:\n    runs-on: x\n    strategy:\n      matrix:\n        x: [1, 2]\n").hasJob("a"), "matrix の job")
	assert.False(t, get("jobs:\n  a:\n    uses: ./x.yaml\n").hasJob("a"), "reusable workflow を呼ぶ job")
	assert.False(t, get("jobs:\n  a:\n    name: ${{ inputs.x }}\n    runs-on: x\n").hasJob("a"), "式の name")
}

func Test_wfFile_gateStep(t *testing.T) {
	t.Parallel()
	f, err := wfOf(okFiles()).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	jid, at, err := f.gateStep("g")
	require.NoError(t, err)
	assert.Equal(t, "deploy-source-check-admin", jid)
	assert.Equal(t, "promotion-lock", f.Jobs[jid].Steps[at].ID)

	two := okFiles()
	two["deploy-gate-admin.yaml"] += "  other:\n    runs-on: x\n    steps:\n      - id: x\n        run: make promotion-lock-gate\n"
	f2, err := wfOf(two).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	_, _, err = f2.gateStep("g")
	assert.ErrorContains(t, err, "2 件")

	quoted := okFiles()
	quoted["deploy-gate-admin.yaml"] += "  other:\n    runs-on: x\n    steps:\n      - run: make promotion-lock-gate LABEL='a b'\n"
	f3, err := wfOf(quoted).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	_, _, err = f3.gateStep("g")
	assert.ErrorContains(t, err, "数えられません", "読めない2件目を数え落とさない")
}

func Test_stepRefs(t *testing.T) {
	t.Parallel()
	got, ok := stepRefs("${{ steps.a.outputs.x }} ${{ steps.b.outputs['y'] }} ${{ steps.c.outcome }}")
	require.True(t, ok)
	assert.Equal(t, []ref{{step: "a", key: "x"}, {step: "b", key: "y"}, {step: "c"}}, got)
	_, ok = stepRefs("${{ steps.a.outputs[matrix.k] }}")
	assert.False(t, ok)
	_, ok = stepRefs("${{ steps['promotion-lock'].outputs.kind }}")
	assert.False(t, ok, "step の id を添字で書く形は読めない")
	_, ok = stepRefs("echo 'mysteps.promotion-lock.outcome' ${{ steps['promotion-lock'].outputs.missing }}")
	assert.False(t, ok, "数が合っても、読めない位置が在れば読めない")
	got, ok = stepRefs("no refs")
	assert.True(t, ok)
	assert.Empty(t, got)
}

func Test_exprKey(t *testing.T) {
	t.Parallel()
	assert.Equal(t, exprKey("a-${{ github.run_attempt }}"), exprKey("a-${{github.run_attempt}}"))
	assert.NotEqual(t, exprKey("a -${{ github.run_attempt }}"), exprKey("a-${{ github.run_attempt }}"), "式の外の空白は残す")
	assert.NotEqual(t, exprKey("${{ format('a b') }}"), exprKey("${{ format('ab') }}"), "引用の中の空白は残す")
	assert.NotEqual(t, exprKey("a-${{ github.run_id }}"), exprKey("a-${{ github.run_attempt }}"))
}

func Test_wfStep_exprs(t *testing.T) {
	t.Parallel()
	got := wfStep{Run: "r", If: "i", Env: map[string]string{"E": "e"}, With: map[string]string{"w": "v"}}.exprs()
	assert.ElementsMatch(t, []string{"r", "i", "e", "v"}, got)
}

func Test_contractReasons(t *testing.T) {
	t.Parallel()
	bins := map[string]string{"promotion-order": "promotion-order", "promotion-lock": "promotion-lock", "repo-settings": "repo-settings"}

	t.Run("3つの道具の契約が merge の木に在れば理由なし", func(t *testing.T) {
		t.Parallel()
		f := okTools()
		reasons, unchecked := contractReasons(f.deps(), "tip", bins, wfOf(okFiles()), lineshape.Bundled, true)
		assert.Empty(t, reasons)
		assert.Empty(t, unchecked)
		require.Len(t, f.runs, 3)
		for _, c := range f.runs {
			assert.Equal(t, "tip", c.cwd, "contract は先頭の宣言を置いた木で起動する")
			assert.Equal(t, []string{"contract"}, c.args)
		}
	})

	for name, c := range map[string]struct {
		r    result
		want string
	}{
		"入口を持たない古い道具": {r: result{out: "❌ promotion-lock: GH_TOKEN がありません\n", code: 2}, want: "contract の入口を持ちません"},
		"失敗":          {r: result{out: "boom\n", code: 2}, want: "contract が失敗しました: boom"},
		"契約の行が0件":     {r: result{out: "promotion-lock: verdict accept\n"}, want: "契約の行を1つも出しません"},
	} {
		t.Run(name+"は理由にする", func(t *testing.T) {
			t.Parallel()
			f := okTools()
			f.outputs["promotion-lock contract"] = c.r
			got, unchecked := contractReasons(f.deps(), t.TempDir(), bins, wfOf(okFiles()), lineshape.Bundled, true)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], c.want)
			assert.Empty(t, unchecked, "失敗した道具を event-unchecked に数えない")
		})
	}

	t.Run("repo-settings の契約の行を、merge の木の線の検証と照らす", func(t *testing.T) {
		t.Parallel()
		f := okTools()
		files := okFiles()
		files["line-verify.yaml"] = strings.Replace(lineVerifyYAML, "  line-gate:\n", "  line-check:\n", 1)
		got, unchecked := contractReasons(f.deps(), t.TempDir(), bins, wfOf(files), lineshape.Bundled, true)
		assert.Equal(t, []string{"merge の木の line-verify.yaml に、出所の検査が探す job line-gate がありません"}, got)
		assert.Empty(t, unchecked)
	})

	t.Run("repo-settings の contract が契約の行を出さなければ理由にする", func(t *testing.T) {
		t.Parallel()
		f := okTools()
		f.outputs["repo-settings contract"] = result{out: ""}
		got, unchecked := contractReasons(f.deps(), t.TempDir(), bins, wfOf(okFiles()), lineshape.Bundled, true)
		assert.Equal(t, []string{"先頭の repo-settings contract が、起動のイベントのほかの契約の行を1つも出しません"}, got)
		assert.Empty(t, unchecked)
	})

	t.Run("repo-settings の contract が失敗すれば理由にする", func(t *testing.T) {
		t.Parallel()
		f := okTools()
		f.outputs["repo-settings contract"] = result{out: "❌ repo-settings: usage\n", code: 1}
		got, unchecked := contractReasons(f.deps(), t.TempDir(), bins, wfOf(okFiles()), lineshape.Bundled, true)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "先頭の repo-settings contract が失敗しました")
		assert.Empty(t, unchecked)
	})
}

// Test_contractReasons_prd は、先頭自身の宣言に env prd が在るかで、promotion-order に求める契約を分けることを確かめます。
func Test_contractReasons_prd(t *testing.T) {
	t.Parallel()
	bins := map[string]string{"promotion-order": "promotion-order", "promotion-lock": "promotion-lock", "repo-settings": "repo-settings"}
	const none = "promotion-order: contract none\n"
	for name, c := range map[string]struct {
		out  string
		code int
		prd  bool
		ok   bool
	}{
		"prd が在り、通常の行だけ":              {orderOK, 0, true, true},
		"prd が在るのに none":              {none, 0, true, false},
		"prd が在り、混ざる":                 {orderOK + none, 0, true, false},
		"prd が無く、none に event の行が混ざる": {none + "promotion-order: contract event terraform-apply-dev.yaml push\n", 0, false, false},
		"prd が在り、出力なし":                {"", 0, true, false},
		"prd が無く、none だけ":             {none, 0, false, true},
		"prd が無く、none が2件":            {none + none, 0, false, false},
		"prd が無いのに通常の行":               {orderOK, 0, false, false},
		"prd が無く、混ざる":                 {orderOK + none, 0, false, false},
		"prd が無く、出力なし":                {"", 0, false, false},
		"prd が無く、失敗する":                {none, 2, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := okTools()
			f.outputs["promotion-order contract"] = result{out: c.out, code: c.code}
			got, unchecked := contractReasons(f.deps(), "tip", bins, wfOf(okFiles()), lineshape.Bundled, c.prd)
			assert.Equal(t, c.ok, len(got) == 0, got)
			assert.Empty(t, unchecked, "none と失敗は event-unchecked に数えない")
		})
	}
}

func Test_declaresPrd(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body string
		want bool
		err  bool
	}{
		"在る":                   {branchesJSON, true, false},
		"無い":                   {`{"deploy": [{"branch": "production", "env": "admin"}]}`, false, false},
		"知らない鍵は読み飛ばす":          {`{"deploy": [{"branch": "production", "env": "prd", "later": 1}], "other": {}}`, true, false},
		"JSON でない":             {`{`, false, true},
		"deploy の行が null だけ":   {`{"deploy": [null]}`, false, true},
		"prd の後ろに branch の無い行": {`{"deploy": [{"branch": "production", "env": "prd"}, {}]}`, false, true},
		"deploy が無い":           {`{}`, false, true},
		"deploy の形が違う":         {`{"deploy": "prd"}`, false, true},
		"宣言のファイルが無い":           {"", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if c.body != "" {
				p := filepath.Join(dir, ".github", "settings", "branches.json")
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
				require.NoError(t, os.WriteFile(p, []byte(c.body), 0o600))
			}
			got, err := declaresPrd(dir)
			if c.err {
				require.ErrorIs(t, err, errDecl)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

func Test_contractLines(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"a b", "c"}, contractLines("x: contract a b\nx: verdict accept\ny: contract z\nx: contract c\n", "x"))
	assert.Empty(t, contractLines("x: verdict accept\n", "x"))
}

func Test_orderReasons(t *testing.T) {
	t.Parallel()
	lines := contractLines(orderOld, "promotion-order")
	assert.Empty(t, orderReasons(lines, wfOf(okFiles())))

	got := orderReasons(lines, wfOf(edited(t, "terraform-apply-dev.yaml", "apply-dev-workload:", "apply-dev-wl:")))
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "受付が探す job apply-dev-workload がありません")

	missing := okFiles()
	delete(missing, "terraform-apply-dev.yaml")
	assert.Len(t, orderReasons(lines, wfOf(missing)), 2)
	assert.Contains(t, orderReasons([]string{"a b c"}, wfOf(okFiles()))[0], "読めません")
}

func Test_lockReasons(t *testing.T) {
	t.Parallel()
	lines := contractLines(lockOld, "promotion-lock")

	t.Run("契約のすべてが merge の木に在れば理由なし", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, lockReasons(lines, wfOf(okFiles())))
	})

	const gate = "deploy-gate-admin.yaml"
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"gate の job の改名":                    {files: edited(t, gate, "deploy-source-check-admin:", "dsc-admin:"), want: "job deploy-source-check-admin がありません"},
		"run-name の項目の順の入れ替え":               {files: edited(t, "admin-recovery-approve.yaml", "base=${{ inputs.base }} pr=${{ inputs.pr }}", "pr=${{ inputs.pr }} base=${{ inputs.base }}"), want: "run-name"},
		"artifact の名前の接尾辞の変更":               {files: edited(t, gate, "promotion-lock-${{ github.run_attempt }}", "promotion-lock-${{ github.run_id }}"), want: "ただ1つの step ではありません"},
		"upload を別のパスの同じ名前のファイルに":           {files: edited(t, gate, "path: ${{ runner.temp }}/promotion-lock/promotion-lock.json", "path: ${{ runner.temp }}/other/promotion-lock.json"), want: "ただ1つの step ではありません"},
		"受付が別の名前のファイルに書く":                   {files: edited(t, gate, "PROMOTION_LOCK_FILE: ${{ runner.temp }}/promotion-lock/promotion-lock.json", "PROMOTION_LOCK_FILE: ${{ runner.temp }}/promotion-lock/lock.json"), want: "PROMOTION_LOCK_FILE に promotion-lock.json を置きません"},
		"受付の書かない output を読む":                {files: edited(t, gate, "outputs.mode", "outputs.kind"), want: "output kind"},
		"受付の step に id が無い":                 {files: edited(t, gate, "      - id: promotion-lock\n", "      - name: x\n"), want: "id を持つ1件を期待"},
		"受付の step の id だけを改名（参照が古い id のまま）": {files: edited(t, gate, "      - id: promotion-lock\n", "      - id: lock\n"), want: "無い step promotion-lock"},
	} {
		t.Run(name+"は理由にする", func(t *testing.T) {
			t.Parallel()
			got := lockReasons(lines, wfOf(c.files))
			require.NotEmpty(t, got)
			assert.Contains(t, strings.Join(got, "\n"), c.want)
		})
	}

	t.Run("job の名前を残したまま、受付と upload を別の job へ移すと理由にする", func(t *testing.T) {
		t.Parallel()
		files := okFiles()
		body := files[gate]
		i := strings.Index(body, "      - id: promotion-lock\n")
		j := strings.Index(body, "      - run: echo")
		files[gate] = body[:i] + body[j:] + "  moved:\n    runs-on: x\n    steps:\n" + body[i:j]
		got := strings.Join(lockReasons(lines, wfOf(files)), "\n")
		assert.Contains(t, got, "受付を走らせる job moved が")
	})

	t.Run("同じ name の artifact を別の path で上げ直す upload を足すと理由にする", func(t *testing.T) {
		t.Parallel()
		files := edited(t, gate, "      - run: echo", "      - uses: actions/upload-artifact@abc\n        with:\n          name: promotion-lock-${{ github.run_attempt }}\n          path: other.json\n          overwrite: true\n      - run: echo")
		assert.Contains(t, strings.Join(lockReasons(lines, wfOf(files)), "\n"), "（2 件）")
	})

	t.Run("正しい upload の name に式の外の空白を足すと理由にする", func(t *testing.T) {
		t.Parallel()
		files := edited(t, gate, "name: promotion-lock-${{ github.run_attempt }}", "name: promotion-lock -${{ github.run_attempt }}")
		assert.Contains(t, strings.Join(lockReasons(lines, wfOf(files)), "\n"), "（0 件）")
	})

	t.Run("式の空白だけが違う同じ name の upload を足すと理由にする", func(t *testing.T) {
		t.Parallel()
		files := edited(t, gate, "      - run: echo", "      - uses: actions/upload-artifact@abc\n        with:\n          name: promotion-lock-${{github.run_attempt}}\n          path: other.json\n          overwrite: true\n      - run: echo")
		assert.Contains(t, strings.Join(lockReasons(lines, wfOf(files)), "\n"), "（2 件）")
	})

	t.Run("読めない行と知らない種類と片方だけの artifact は理由にする", func(t *testing.T) {
		t.Parallel()
		got := lockReasons([]string{"job", "x deploy-gate-admin.yaml v", "artifact-file deploy-gate-admin.yaml promotion-lock.json"}, wfOf(okFiles()))
		require.Len(t, got, 3, got)
		assert.Contains(t, got[0], "読めません")
		assert.Contains(t, got[1], "知りません")
		assert.Contains(t, got[2], "片方しか持ちません")
	})
}

func Test_wfFile_artifactReasons(t *testing.T) {
	t.Parallel()
	f, err := wfOf(okFiles()).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Empty(t, f.artifactReasons("g", "promotion-lock-${{ github.run_attempt }}", "promotion-lock.json"))
	assert.Len(t, f.artifactReasons("g", "promotion-lock-${{ github.run_attempt }}", "other.json"), 1)
	assert.Len(t, f.artifactReasons("g", "x", "promotion-lock.json"), 1)

	moved := okFiles()
	body := moved["deploy-gate-admin.yaml"]
	upload := body[strings.Index(body, "      - uses: actions/upload-artifact@abc"):strings.Index(body, "      - run: echo")]
	moved["deploy-gate-admin.yaml"] = strings.Replace(body, upload, "", 1) + "  later:\n    runs-on: x\n    steps:\n" + upload
	fm, err := wfOf(moved).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Len(t, fm.artifactReasons("g", "promotion-lock-${{ github.run_attempt }}", "promotion-lock.json"), 1, "upload を別の job へ移す")
}

func Test_wfFile_outputReasons(t *testing.T) {
	t.Parallel()
	f, err := wfOf(okFiles()).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Empty(t, f.outputReasons("g", []string{"pr", "mode"}))
	got := f.outputReasons("g", []string{"pr"})
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "output mode")

	odd := edited(t, "deploy-gate-admin.yaml", "    runs-on: ubuntu-24.04\n", "    runs-on: ubuntu-24.04\n    outputs:\n      odd: ${{ steps.x }}\n")
	fOdd, err := wfOf(odd).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Contains(t, fOdd.outputReasons("g", []string{"pr", "mode"})[0], "読めません")

	viaOutputs := edited(t, "deploy-gate-admin.yaml", "    runs-on: ubuntu-24.04\n", "    runs-on: ubuntu-24.04\n    outputs:\n      apply: ${{ steps.promotion-lock.outputs.kind }}\n")
	fv, err := wfOf(viaOutputs).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(fv.outputReasons("g", []string{"pr", "mode"}), "\n"), "output kind", "job の outputs の参照も照らす")

	bracket := edited(t, "deploy-gate-admin.yaml", "${{ steps.promotion-lock.outputs.mode }}", "${{ steps.promotion-lock.outputs['kind'] }}")
	fb, err := wfOf(bracket).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(fb.outputReasons("g", []string{"pr", "mode"}), "\n"), "output kind", "添字の記法も鍵を読む")

	outcome := edited(t, "deploy-gate-admin.yaml", "    runs-on: ubuntu-24.04\n", "    runs-on: ubuntu-24.04\n    outputs:\n      ok: ${{ steps.promotion-lock.outcome }}\n")
	fc2, err := wfOf(outcome).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Empty(t, fc2.outputReasons("g", []string{"pr", "mode"}), "outcome は鍵の照合に数えない")

	mixed := edited(t, "deploy-gate-admin.yaml", "${{ steps.promotion-lock.outputs.mode }}", "${{ steps.promotion-lock.outputs.mode }} ${{ steps.promotion-lock.outputs[format('x')] }}")
	fm, err := wfOf(mixed).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(fm.outputReasons("g", []string{"pr", "mode"}), "\n"), "読めません", "1つ読めても、ほかの読めない参照を落とす")

	comment := okFiles()
	comment["deploy-gate-admin.yaml"] += "# ${{ steps.promotion-lock.outputs.kind }}\n"
	fc, err := wfOf(comment).get("deploy-gate-admin.yaml")
	require.NoError(t, err)
	assert.Empty(t, fc.outputReasons("g", []string{"pr", "mode"}), "YAML の comment は参照に数えない")
}

func Test_wfFile_hasEvent(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		on   string
		want bool
	}{
		"文字列の on: が同じイベント":    {on: "on: push\n", want: true},
		"列の on: にイベントがある":     {on: "on: [pull_request, push]\n", want: true},
		"mapping の on: に鍵がある": {on: "on:\n  push:\n    branches: [main]\n", want: true},
		"文字列の on: が別のイベント":    {on: "on: pull_request\n"},
		"列の on: にイベントが無い":     {on: "on: [pull_request]\n"},
		"mapping の on: に鍵が無い": {on: "on:\n  pull_request:\n"},
		"on: が無い":             {on: "name: x\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var f wfFile
			require.NoError(t, yaml.Unmarshal([]byte(c.on), &f))
			assert.Equal(t, c.want, f.hasEvent("push"))
		})
	}
}

func Test_sourceReasons(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"line-verify.yaml": lineVerifyYAML,
		"other.yaml":       "on: pull_request\njobs:\n  line-gate:\n    runs-on: x\n",
		"bad.yaml":         "on: [\n",
	}
	cases := map[string]struct {
		lines []string
		want  []string
	}{
		"job と event が merge の木の workflow に在れば理由は無い": {lines: []string{"event line-verify.yaml push", "job line-verify.yaml line-gate"}},
		"job が無ければ理由":                {lines: []string{"job line-verify.yaml renamed"}, want: []string{"merge の木の line-verify.yaml に、出所の検査が探す job renamed がありません"}},
		"workflow がそのイベントで起動しなければ理由": {lines: []string{"event other.yaml push"}, want: []string{"merge の木の other.yaml が、出所の検査が探す push で起動しません"}},
		"workflow が無ければ理由":           {lines: []string{"job gone.yaml line-gate"}, want: []string{"merge の木に workflow gone.yaml がありません: file does not exist"}},
		"workflow を読めなければ理由":         {lines: []string{"job bad.yaml line-gate"}},
		"行の欄が3つでなければ理由":              {lines: []string{"job line-verify.yaml"}, want: []string{`repo-settings の契約の行 "job line-verify.yaml" を読めません`}},
		"行の欄が多ければ理由":                 {lines: []string{"job line-verify.yaml line-gate x"}, want: []string{`repo-settings の契約の行 "job line-verify.yaml line-gate x" を読めません`}},
		"知らない種類なら理由":                 {lines: []string{"path line-verify.yaml x"}, want: []string{`repo-settings の契約の種類 "path" を知りません`}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wf := &workflows{read: func(name string) (string, error) {
				if s, ok := files[name]; ok {
					return s, nil
				}
				return "", os.ErrNotExist
			}, cache: map[string]wfResult{}}
			got := sourceReasons(c.lines, wf)
			if name == "workflow を読めなければ理由" {
				require.Len(t, got, 1)
				assert.Contains(t, got[0], "merge の木の workflow bad.yaml を読めません")
				return
			}
			assert.Equal(t, c.want, got)
		})
	}
}

const lineGateYAML = "on: push\njobs:\n  line-gate:\n    runs-on: x\n"

const removalGateYAML = "on:\n  pull_request:\n  workflow_dispatch:\njobs:\n  removed-tree-gate:\n    runs-on: x\n"

const removalOK = "repo-settings: contract event line-gate.yaml push\nrepo-settings: contract job line-gate.yaml line-gate\n" +
	"repo-settings: contract event removal-gate.yaml workflow_dispatch\nrepo-settings: contract job removal-gate.yaml removed-tree-gate\n"

func Test_removalReasons(t *testing.T) {
	t.Parallel()

	both := map[string]string{"line-gate.yaml": lineGateYAML, "removal-gate.yaml": removalGateYAML}
	lineOnly := map[string]string{"line-gate.yaml": lineGateYAML}
	for name, c := range map[string]struct {
		r     result
		files map[string]string
		shape lineshape.Shape
		want  []string
	}{
		"別に持つ木に、挙げたものがすべて在れば理由は無い": {r: result{out: removalOK}, files: both, shape: lineshape.Separate},
		"道具を外した木は、取り除きの検証の行を照らさない": {r: result{out: removalOK}, files: lineOnly, shape: lineshape.Stripped},
		"別に持つ木に取り除きの検証の job が無ければ理由": {
			r: result{out: removalOK}, files: map[string]string{"line-gate.yaml": lineGateYAML, "removal-gate.yaml": strings.Replace(removalGateYAML, "removed-tree-gate", "x", 1)},
			shape: lineshape.Separate, want: []string{"merge の木の removal-gate.yaml に、出所の検査が探す job removed-tree-gate がありません"},
		},
		"入口を持たない先頭は理由": {
			r: result{out: "❌ repo-settings: usage: repo-settings <apply|check>\n", code: 1}, files: both, shape: lineshape.Separate,
			want: []string{"先頭の repo-settings が contract-removal の入口を持ちません。先に、取り除きの検証を求める受付を、このデプロイブランチへ昇格してください"},
		},
		"道具を外した木でも、線の検証の job が違えば理由": {
			r: result{out: removalOK}, files: map[string]string{"line-gate.yaml": strings.Replace(lineGateYAML, "  line-gate:", "  x:", 1)}, shape: lineshape.Stripped,
			want: []string{"merge の木の line-gate.yaml に、出所の検査が探す job line-gate がありません"},
		},
		"道具を外した木でも、線の検証が push で起動しなければ理由": {
			r: result{out: removalOK}, files: map[string]string{"line-gate.yaml": strings.Replace(lineGateYAML, "on: push", "on: workflow_dispatch", 1)}, shape: lineshape.Stripped,
			want: []string{"merge の木の line-gate.yaml が、出所の検査が探す push で起動しません"},
		},
		"event が重複して job が欠ければ、行数が揃っても理由": {
			r: result{out: strings.Replace(removalOK, "job removal-gate.yaml removed-tree-gate", "event removal-gate.yaml workflow_dispatch", 1)}, files: both, shape: lineshape.Separate,
			want: []string{"先頭の repo-settings contract-removal が、removal-gate.yaml の job の行を出しません"},
		},
		"job が重複して event が欠ければ、行数が揃っても理由": {
			r: result{out: strings.Replace(removalOK, "event removal-gate.yaml workflow_dispatch", "job removal-gate.yaml removed-tree-gate", 1)}, files: both, shape: lineshape.Separate,
			want: []string{"先頭の repo-settings contract-removal が、removal-gate.yaml の event の行を出しません"},
		},
		"契約が指す線の検証が merge の木に無ければ理由": {
			r: result{out: removalOK}, files: map[string]string{"removal-gate.yaml": removalGateYAML}, shape: lineshape.Separate,
			want: []string{"merge の木に workflow line-gate.yaml がありません: " + assert.AnError.Error(), "merge の木に workflow line-gate.yaml がありません: " + assert.AnError.Error()},
		},
		"読めない契約の行は捨てずに理由": {
			r: result{out: removalOK + "repo-settings: contract job line-gate.yaml line-gate x\n"}, files: both, shape: lineshape.Separate,
			want: []string{`repo-settings の契約の行 "job line-gate.yaml line-gate x" を読めません`},
		},
		"入口が失敗すれば理由": {
			r: result{out: "boom\n", code: 1}, files: both, shape: lineshape.Separate, want: []string{"先頭の repo-settings contract-removal が失敗しました: boom"},
		},
		"取り除きの検証の行を出さない先頭は理由": {
			r: result{out: "repo-settings: contract event line-gate.yaml push\nrepo-settings: contract job line-gate.yaml line-gate\n"}, files: both, shape: lineshape.Separate,
			want: []string{
				"先頭の repo-settings contract-removal が、removal-gate.yaml の event の行を出しません",
				"先頭の repo-settings contract-removal が、removal-gate.yaml の job の行を出しません",
			},
		},
		"1行も出さない先頭は、道具を外した木でも理由": {
			r: result{}, files: lineOnly, shape: lineshape.Stripped,
			want: []string{
				"先頭の repo-settings contract-removal が、line-gate.yaml の event の行を出しません",
				"先頭の repo-settings contract-removal が、line-gate.yaml の job の行を出しません",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := okTools()
			f.outputs["repo-settings contract-removal"] = c.r
			assert.Equal(t, c.want, removalReasons(f.deps(), "tip", "repo-settings", wfOf(c.files), c.shape))
		})
	}
}

func Test_contractReasons_shape(t *testing.T) {
	t.Parallel()

	t.Run("別に持つ木では、先頭の宣言を置いた木で contract-removal だけを引数に起動する", func(t *testing.T) {
		t.Parallel()
		bins := map[string]string{"promotion-order": "promotion-order", "promotion-lock": "promotion-lock", "repo-settings": "repo-settings"}
		f := okTools()
		f.outputs["repo-settings contract-removal"] = result{out: removalOK}
		files := okFiles()
		delete(files, "line-verify.yaml")
		files["line-gate.yaml"], files["removal-gate.yaml"] = lineGateYAML, removalGateYAML
		reasons, unchecked := contractReasons(f.deps(), "tip", bins, wfOf(files), lineshape.Separate, true)
		assert.Empty(t, reasons)
		assert.Empty(t, unchecked)
		assert.Contains(t, f.calls, "repo-settings contract-removal")
		assert.NotContains(t, f.calls, "repo-settings contract", "前の形の入口は求めない")
		last := f.runs[len(f.runs)-1]
		assert.Equal(t, "tip", last.cwd)
		assert.Equal(t, []string{"contract-removal"}, last.args)
	})
}

func Test_removalReasons_exec(t *testing.T) {
	t.Parallel()

	t.Run("起動できなければ理由にする", func(t *testing.T) {
		t.Parallel()
		d := okTools().deps()
		d.exec = func(string, string, []string, ...string) (string, int, error) { return "", 0, os.ErrPermission }
		got := removalReasons(d, "tip", "repo-settings", wfOf(nil), lineshape.Separate)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "repo-settings を起動できません")
	})
}
