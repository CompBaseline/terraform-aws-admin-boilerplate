package main

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/cientry"
	"scripts/lib/egressdecl"
	"scripts/lib/ghactions"
)

// readArgs は、read の引数。
func readArgs(tip, head string) []string {
	return []string{"read", "--env", env, "--base-sha", tip, "--head-sha", head}
}

// withCIMake は、tr の ci.mk の末尾に text を足した写しを返します。
func withCIMake(tr tree, text string) tree {
	c := tr.clone()
	c[cientry.Makefile] += text
	return c
}

func Test_runRead(t *testing.T) {
	t.Parallel()

	t.Run("基準の木と候補の木を読めれば 0 で、木ごとの行と verdict accept を出す。GitHub の入力は要らない", func(t *testing.T) {
		t.Parallel()
		r, tip, head := promotion(t, s1(env), dropC(s1(env)))
		var out bytes.Buffer
		code := run(readArgs(tip, head), getenvOf(map[string]string{"RUNNER_TEMP": t.TempDir()}), nil, testRoot, r.dir, realGit, &out)
		require.Equal(t, 0, code, out.String())
		assert.Equal(t, "promotion-egress: read dev base "+tip+" jobs 4 event terraform-apply-dev.yaml push apply \"apply-dev-identity\" \"apply-dev-workload\"\npromotion-egress: read dev head "+head+" jobs 4\npromotion-egress: verdict accept\n", out.String())
	})

	t.Run("候補の ci.mk が登録簿に無い種別の入口を持てば、読めずに 2", func(t *testing.T) {
		t.Parallel()
		cand := withCIMake(s1(env), "define CI_ZZZ\nx\nendef\n.PHONY: ci-zzz-dev-identity\nci-zzz-dev-identity:\n\t@$(call CI_ZZZ,dev,identity)\n")
		r, tip, head := promotion(t, s1(env), cand)
		var out bytes.Buffer
		code := run(readArgs(tip, head), getenvOf(nil), nil, testRoot, r.dir, realGit, &out)
		assert.Equal(t, 2, code, out.String())
		assert.ErrorIs(t, readErr(t, r.dir, tip, head), cientry.ErrKindUnknown)
		assert.NotContains(t, out.String(), "read dev head")
		assert.Equal(t, "promotion-egress: verdict error", lastLine(out.String()))
	})

	t.Run("候補の ci.mk が、入口でないと名指していない ci- のターゲットを持てば、読めずに 2", func(t *testing.T) {
		t.Parallel()
		cand := withCIMake(s1(env), ".PHONY: ci-report-other\nci-report-other:\n\t@$(call TF_LOCAL,x)\n")
		r, tip, head := promotion(t, s1(env), cand)
		var out bytes.Buffer
		code := run(readArgs(tip, head), getenvOf(nil), nil, testRoot, r.dir, realGit, &out)
		assert.Equal(t, 2, code, out.String())
		assert.ErrorIs(t, readErr(t, r.dir, tip, head), cientry.ErrParse)
	})

	t.Run("基準の木を読めなくても 2 で、候補の木の行を出さない", func(t *testing.T) {
		t.Parallel()
		base := s1(env).clone()
		base[".github/egress.toml"] = "[job\n"
		r, tip, head := promotion(t, base, s1(env))
		var out bytes.Buffer
		code := run(readArgs(tip, head), getenvOf(nil), nil, testRoot, r.dir, realGit, &out)
		assert.Equal(t, 2, code, out.String())
		assert.ErrorIs(t, readErr(t, r.dir, tip, head), errRead)
		assert.NotContains(t, out.String(), "promotion-egress: read ")
	})

	t.Run("archive が木と違う（export-ignore）なら、checkout では読めても 2", func(t *testing.T) {
		t.Parallel()
		cand := s1(env).clone()
		cand[".gitattributes"] = "modules/** export-ignore\n"
		r, tip, head := promotion(t, s1(env), cand)
		var out bytes.Buffer
		code := run(readArgs(tip, head), getenvOf(nil), nil, testRoot, r.dir, realGit, &out)
		assert.Equal(t, 2, code, out.String())
		assert.ErrorIs(t, readErr(t, r.dir, tip, head), errTree)
	})

	t.Run("commit でない object（木）の SHA は、基準・候補のどちらでも、木を読めても 2 で、read の行を出さない", func(t *testing.T) {
		t.Parallel()
		r, tip, head := promotion(t, s1(env), s1(env))
		tipTree := gitT(t, r.dir, "rev-parse", tip+"^{tree}")
		headTree := gitT(t, r.dir, "rev-parse", head+"^{tree}")
		for name, args := range map[string][]string{
			"基準が木": readArgs(tipTree, head),
			"候補が木": readArgs(tip, headTree),
		} {
			var out bytes.Buffer
			code := run(args, getenvOf(nil), nil, testRoot, r.dir, realGit, &out)
			assert.Equal(t, 2, code, name+": "+out.String())
			assert.ErrorIs(t, runRead(checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}, args[1:], &bytes.Buffer{}), errUsage, name)
			assert.NotContains(t, out.String(), "promotion-egress: read ", name)
		}
	})

	t.Run("手元に無い commit は、取り出せずに 2", func(t *testing.T) {
		t.Parallel()
		r, tip, _ := promotion(t, s1(env), s1(env))
		assert.ErrorIs(t, runRead(checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}, readArgs(tip, strings.Repeat("1", 40))[1:], &bytes.Buffer{}), errTree)
	})

	t.Run("引数の誤りは 2", func(t *testing.T) {
		t.Parallel()
		r, tip, head := promotion(t, s1(env), s1(env))
		for name, args := range map[string][]string{
			"env が無い":       {"read", "--base-sha", tip, "--head-sha", head},
			"env が読めない":     {"read", "--env", "Dev", "--base-sha", tip, "--head-sha", head},
			"SHA が短い":       {"read", "--env", env, "--base-sha", tip[:7], "--head-sha", head},
			"位置の引数を持つ":      append(readArgs(tip, head), "x"),
			"知らない flag を持つ": append(readArgs(tip, head), "--pr", "1"),
		} {
			var out bytes.Buffer
			code := run(args, getenvOf(nil), nil, testRoot, r.dir, realGit, &out)
			assert.Equal(t, 2, code, name)
			assert.True(t, strings.Contains(out.String(), "入力が誤っています"), name+": "+out.String())
		}
	})
}

// readErr は、run を介さずに runRead の誤りを返します（誤りの種類を assert するため）。
func readErr(t *testing.T, dir, tip, head string) error {
	t.Helper()
	var out bytes.Buffer
	return runRead(checkout{git: realGit, dir: dir, tmp: t.TempDir()}, readArgs(tip, head)[1:], &out)
}

func Test_extractAndRead(t *testing.T) {
	t.Parallel()

	t.Run("基準の木は要る宛先まで読み、候補の木はそれを読まない", func(t *testing.T) {
		t.Parallel()
		r, tip, head := promotion(t, s1(env), dropC(s1(env)))
		base, cand, err := extractAndRead(checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}, env, tip, head)
		require.NoError(t, err)
		assert.NotEmpty(t, base.roots[cientry.RootWorkload].required)
		assert.Empty(t, cand.roots[cientry.RootWorkload].required)
		assert.Len(t, cand.allowed, 4)
	})

	t.Run("候補の commit が無ければ、取り出せずに errTree", func(t *testing.T) {
		t.Parallel()
		r, tip, _ := promotion(t, s1(env), s1(env))
		_, _, err := extractAndRead(checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}, env, tip, strings.Repeat("0", 40))
		assert.ErrorIs(t, err, errTree)
	})
}

func Test_readTrees(t *testing.T) {
	t.Parallel()

	t.Run("読めれば、基準・候補の順に SHA と job の数を返す", func(t *testing.T) {
		t.Parallel()
		r, tip, head := promotion(t, s1(env), dropC(s1(env)))
		got, err := readTrees(checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}, env, tip, head)
		require.NoError(t, err)
		assert.Equal(t, []readSide{{side: "base", sha: tip, jobs: 4, asked: &askedApply{workflow: "terraform-apply-dev.yaml", identity: "apply-dev-identity", workload: "apply-dev-workload"}}, {side: "head", sha: head, jobs: 4}}, got)
	})

	t.Run("読めなければ、記録を返さずに誤りを返す", func(t *testing.T) {
		t.Parallel()
		cand := withCIMake(s1(env), ".PHONY: ci-report-other\nci-report-other:\n\t@$(call TF_LOCAL,x)\n")
		r, tip, head := promotion(t, s1(env), cand)
		got, err := readTrees(checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}, env, tip, head)
		assert.ErrorIs(t, err, cientry.ErrParse)
		assert.Nil(t, got)
	})
}

// renameApply は、tr の apply の workflow のファイルと、宣言の job の鍵を、名前 to に替えた写しを返します。
func renameApply(tr tree, env, to string) tree {
	c := tr.clone()
	from := namesOf(env).applyWF
	c[".github/workflows/"+to] = c[".github/workflows/"+from]
	delete(c, ".github/workflows/"+from)
	c[egressdecl.File] = strings.ReplaceAll(c[egressdecl.File], from+":", to+":")
	return c
}

// nameApply は、tr の apply の2つの job に、job id と違い、引用符と空白を持つ name: を付けた写しを返します。
func nameApply(tr tree, env string) tree {
	c := tr.clone()
	file := ".github/workflows/" + namesOf(env).applyWF
	for _, root := range []string{"identity", "workload"} {
		id := "  apply-" + env + "-" + root + ":\n"
		c[file] = strings.Replace(c[file], id, id+"    name: 適用 \""+root+"\" 1\n", 1)
	}
	return c
}

// Test_runRead_events は、read の base の行の workflow・起動のイベント・job の名前が、gate が問うものと同じであることを
// 確かめます。
func Test_runRead_events(t *testing.T) {
	t.Parallel()
	for env, branch := range map[string]string{"dev": "develop", "admin": "admin"} {
		id, wl := "apply-"+env+"-identity", "apply-"+env+"-workload"
		for name, c := range map[string]struct {
			base, cand tree
			workflow   string
			identity   string
			workload   string
		}{
			"どちらも既定の名前":     {s1(env), s1(env), namesOf(env).applyWF, id, wl},
			"候補の job だけが改名": {s1(env), nameApply(s1(env), env), namesOf(env).applyWF, id, wl},
			"基準の job だけが改名": {nameApply(s1(env), env), s1(env), namesOf(env).applyWF, `適用 "identity" 1`, `適用 "workload" 1`},
			"候補だけが改名":       {s1(env), renameApply(s1(env), env, "renamed.yaml"), namesOf(env).applyWF, id, wl},
			"基準だけが改名":       {renameApply(s1(env), env, "renamed.yaml"), s1(env), "renamed.yaml", id, wl},
		} {
			t.Run(env+": "+name, func(t *testing.T) {
				t.Parallel()
				r, tip, head := promotion(t, c.base, c.cand)
				w := okWorld(env, branch, tip)
				w.workflow = c.workflow
				w.jobs = map[string]string{c.identity: "success", c.workload: "success"}
				_, err := gateOf(w, r.dir, t.TempDir(), branch, env, head)
				require.NoError(t, err)
				require.Equal(t, 2, w.runReads, "判定と読み直し")
				var out bytes.Buffer
				args := []string{"--env", env, "--base-sha", tip, "--head-sha", head}
				require.NoError(t, runRead(checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}, args, &out))
				rows := strings.Split(strings.TrimSpace(out.String()), "\n")
				require.Len(t, rows, 2)
				_, asked, _ := strings.Cut(rows[0], " event ")
				event, jobs, _ := strings.Cut(asked, " apply ")
				assert.Equal(t, askedEvents(t, w.calls), []string{event})
				assert.Equal(t, strconv.Quote(c.identity)+" "+strconv.Quote(c.workload), jobs)
				assert.NotContains(t, rows[1], " event ")
			})
		}
	}

	t.Run("行を書けなければ errWrite", func(t *testing.T) {
		t.Parallel()
		r, tip, head := promotion(t, s1(env), s1(env))
		c := checkout{git: realGit, dir: r.dir, tmp: t.TempDir()}
		for _, n := range []int{1, 2} {
			require.ErrorIs(t, runRead(c, readArgs(tip, head)[1:], &failWriter{n: n}), errWrite)
		}
		require.NoError(t, runRead(c, readArgs(tip, head)[1:], &failWriter{n: 3}))
	})
}

// failWriter は、n 回目の書き込みだけが失敗する書き込み先。
type failWriter struct{ n int }

func (w *failWriter) Write(p []byte) (int, error) {
	if w.n--; w.n == 0 {
		return 0, os.ErrClosed
	}
	return len(p), nil
}

// Test_gate_rowEvent は、run の一覧の応答の event だけが違うと、判定でも読み直しでも受け付けないことを確かめます。
func Test_gate_rowEvent(t *testing.T) {
	t.Parallel()
	for name, n := range map[string]int{"判定": 1, "読み直し": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, tip, head := promotion(t, s1(env), s1(env))
			w := okWorld(env, "develop", tip)
			w.rowEvent = map[int]string{n: "workflow_dispatch"}
			_, err := gateOf(w, r.dir, t.TempDir(), "develop", env, head)
			require.ErrorIs(t, err, ghactions.ErrAPI)
			assert.Equal(t, n, w.runReads)
		})
	}
}
