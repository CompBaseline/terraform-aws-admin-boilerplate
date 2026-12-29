package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_main(t *testing.T) {
	t.Parallel()
	t.Skip("main は実の go build・git・os.Exit を使うので、単体では検証できない。分岐は run と各関数のテストが見る")
}

func Test_realDeps(t *testing.T) {
	t.Parallel()
	d := realDeps()
	assert.NotNil(t, d.git)
	assert.NotNil(t, d.build)
	assert.NotNil(t, d.exec)
}

func Test_realGit(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	sha := r.commit(baseTree())
	out, err := realGit(r.dir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, sha, strings.TrimSpace(string(out)))
	_, err = realGit(r.dir, "rev-parse", "--verify", "no-such-ref")
	assert.Error(t, err)
}

func Test_realBuild(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	dir := filepath.Join(src, "scripts", "release", "promotion-egress")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, "scripts", "go.mod"), []byte("module x\n\ngo 1.21\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() { x }\n"), 0o600))
	err := realBuild(src, "promotion-egress", filepath.Join(t.TempDir(), "bin"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "go build promotion-egress")
}

func Test_realBuild_layouts(t *testing.T) {
	t.Parallel()
	for name, dir := range map[string]string{"区分の下の木": "release/promotion-egress", "区分へ分ける前の木": "promotion-egress"} {
		t.Run(name+"では、その置き場の package を build する", func(t *testing.T) {
			t.Parallel()
			src := t.TempDir()
			pkg := filepath.Join(src, "scripts", filepath.FromSlash(dir))
			require.NoError(t, os.MkdirAll(pkg, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(src, "scripts", "go.mod"), []byte("module x\n\ngo 1.21\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(pkg, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600))
			out := filepath.Join(t.TempDir(), "bin")
			require.NoError(t, realBuild(src, "promotion-egress", out))
			fi, err := os.Stat(out)
			require.NoError(t, err)
			assert.True(t, fi.Mode().IsRegular())
		})
	}
}

func Test_toolDir(t *testing.T) {
	t.Parallel()
	mk := func(t *testing.T, dirs ...string) string {
		t.Helper()
		src := t.TempDir()
		for _, d := range dirs {
			require.NoError(t, os.MkdirAll(filepath.Join(src, "scripts", filepath.FromSlash(d)), 0o750))
		}
		return src
	}

	t.Run("区分の下の置き場を、平らな置き場より先に返す", func(t *testing.T) {
		t.Parallel()
		dir, err := toolDir(mk(t, "repo/repo-settings", "repo-settings"), "repo-settings")
		require.NoError(t, err)
		assert.Equal(t, "repo/repo-settings", dir)
	})

	t.Run("区分を持たない先頭の木では、平らな置き場を返す", func(t *testing.T) {
		t.Parallel()
		dir, err := toolDir(mk(t, "promotion-lock"), "promotion-lock")
		require.NoError(t, err)
		assert.Equal(t, "promotion-lock", dir)
	})

	t.Run("ディレクトリでないものは置き場と数えない", func(t *testing.T) {
		t.Parallel()
		src := mk(t, "release")
		require.NoError(t, os.WriteFile(filepath.Join(src, "scripts", "release", "promotion-order"), nil, 0o600))
		_, err := toolDir(src, "promotion-order")
		require.ErrorIs(t, err, errNoToolDir)
	})

	t.Run("どの候補も無ければ誤り", func(t *testing.T) {
		t.Parallel()
		_, err := toolDir(mk(t), "promotion-egress")
		require.ErrorIs(t, err, errNoToolDir)
	})

	t.Run("受付のどの道具も候補を持つ", func(t *testing.T) {
		t.Parallel()
		for _, name := range tools {
			assert.NotEmpty(t, toolDirs[name], name)
		}
		assert.Len(t, toolDirs, len(tools))
	})
}

func Test_realExec(t *testing.T) {
	t.Parallel()

	t.Run("終了コードを誤りでなく返し、標準出力と標準エラーをまとめる", func(t *testing.T) {
		t.Parallel()
		out, code, err := realExec("/bin/sh", t.TempDir(), []string{"X=1"}, "-c", "echo a; echo b >&2; echo $X; exit 3")
		require.NoError(t, err)
		assert.Equal(t, 3, code)
		assert.Equal(t, "a\nb\n1\n", out)
	})

	t.Run("起動できなければ誤り", func(t *testing.T) {
		t.Parallel()
		_, _, err := realExec(filepath.Join(t.TempDir(), "none"), t.TempDir(), nil)
		assert.Error(t, err)
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("すべて ok なら 0 で、対象ごとの行と集計の行を出す", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree(), baseTree())
		var out bytes.Buffer
		code := run([]string{"check"}, envOf(base, merge, t.TempDir()), okTools().deps(), r.dir, &out)
		require.Equal(t, 0, code, out.String())
		assert.Contains(t, out.String(), "promotion-compat: admin admin ")
		assert.Contains(t, out.String(), "promotion-compat: production prd ")
		assert.Contains(t, out.String(), "promotion-compat: develop dev ")
		assert.True(t, strings.HasSuffix(out.String(), "promotion-compat: targets 3 examined 3 left-out 0 refused 0 builds 1 failed 0 event-unchecked 0\n"), out.String())
	})

	t.Run("fail が在れば 1", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree(), baseTree())
		f := okTools()
		f.outputs["promotion-egress read"] = result{out: "❌ promotion-egress: ci.mk の入口の種別が登録簿にありません\n", code: 2}
		var out bytes.Buffer
		assert.Equal(t, 1, run([]string{"check"}, envOf(base, merge, t.TempDir()), f.deps(), r.dir, &out), out.String())
	})

	t.Run("取り除きの検証を求める入口を持たない先頭が在れば 1", func(t *testing.T) {
		t.Parallel()
		merged := baseTree().with(".github/workflows/line-verify.yaml", "").with(".github/workflows/line-gate.yaml", lineGateYAML)
		r, base, merge := world(t, baseTree(), merged, baseTree())
		f := okTools()
		f.outputs["repo-settings contract-removal"] = result{out: "usage: repo-settings <apply>\n", code: 1}
		var out bytes.Buffer
		assert.Equal(t, 1, run([]string{"check"}, envOf(base, merge, t.TempDir()), f.deps(), r.dir, &out), out.String())
		assert.Contains(t, out.String(), "contract-removal の入口を持ちません")
	})

	t.Run("入力の誤りは 2", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		assert.Equal(t, 2, run([]string{"check"}, envOf("x", "y", t.TempDir()), okTools().deps(), t.TempDir(), &out))
		assert.Contains(t, out.String(), "入力が誤っています")
	})
}

func envOf(base, merge, tmp string) func(string) string {
	m := map[string]string{"BASE_SHA": base, "MERGE_SHA": merge, "RUNNER_TEMP": tmp}
	return func(k string) string { return m[k] }
}

func Test_dispatch(t *testing.T) {
	t.Parallel()

	for name, args := range map[string][]string{"subcommand が無い": nil, "知らない subcommand": {"gate"}, "余分な引数": {"check", "x"}} {
		t.Run(name+"は入力の誤り", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, dispatch(args, envOf(strings.Repeat("a", 40), strings.Repeat("b", 40), t.TempDir()), okTools().deps(), t.TempDir(), &bytes.Buffer{}), errUsage)
		})
	}

	t.Run("SHA が完全でなければ入力の誤り", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, dispatch([]string{"check"}, envOf(strings.Repeat("a", 39), strings.Repeat("b", 40), t.TempDir()), okTools().deps(), t.TempDir(), &bytes.Buffer{}), errUsage)
	})

	t.Run("step summary へ同じ記録を書く", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree(), baseTree())
		summary := filepath.Join(t.TempDir(), "s")
		env := envOf(base, merge, t.TempDir())
		var out bytes.Buffer
		require.NoError(t, dispatch([]string{"check"}, func(k string) string {
			if k == "GITHUB_STEP_SUMMARY" {
				return summary
			}
			return env(k)
		}, okTools().deps(), r.dir, &out))
		b, err := os.ReadFile(summary) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)
		assert.Equal(t, out.String(), string(b))
	})
}

func Test_appendFile(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "f")
	require.NoError(t, appendFile("", "x"))
	require.NoError(t, appendFile(p, "a"))
	require.NoError(t, appendFile(p, "b"))
	b, err := os.ReadFile(p) //nolint:gosec // テストの一時ディレクトリ
	require.NoError(t, err)
	assert.Equal(t, "ab", string(b))
	require.ErrorIs(t, appendFile(filepath.Join(t.TempDir(), "no", "f"), "x"), errUsage)
}

func Test_check(t *testing.T) {
	t.Parallel()

	t.Run("同じ scripts の木の先頭どうしは、build を1回にまとめる", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree(), baseTree())
		f := okTools()
		text, err := check(f.deps(), r.dir, t.TempDir(), base, merge)
		require.NoError(t, err, text)
		assert.Len(t, f.builds, len(tools))
		assert.Equal(t, 3, strings.Count(strings.Join(f.calls, "\n"), "promotion-egress read"))
	})

	t.Run("scripts の木が違う先頭は、別に build する", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		base := r.commit(baseTree())
		other := r.commit(baseTree().with("scripts/go.mod", "module y\n"))
		merge := r.commit(baseTree())
		r.tips(map[string]string{"admin": base, "production": other, "develop": base})
		f := okTools()
		text, err := check(f.deps(), r.dir, t.TempDir(), base, merge)
		require.NoError(t, err, text)
		assert.Len(t, f.builds, 2*len(tools))
		assert.Contains(t, text, "builds 2 failed 0")
	})

	t.Run("scripts を共有する別の先頭にも、それぞれの env と先頭と merge の木を渡し、contract はその先頭の宣言の木で起動する", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		base := r.commit(baseTree())
		otherDecl := strings.Replace(branchesJSON, `"after": ["develop"]`, `"after": ["develop", "admin"]`, 1)
		require.NotEqual(t, branchesJSON, otherDecl)
		other := r.commit(baseTree().with(".github/settings/branches.json", otherDecl))
		merge := r.commit(baseTree())
		r.tips(map[string]string{"admin": base, "production": other, "develop": base})
		f := okTools()
		text, err := check(f.deps(), r.dir, t.TempDir(), base, merge)
		require.NoError(t, err, text)
		assert.Len(t, f.builds, len(tools), "scripts の木は同じ")
		var got []string
		declOf := map[string]string{"admin": branchesJSON, "prd": otherDecl, "dev": branchesJSON}
		env := ""
		for _, c := range f.runs {
			got = append(got, c.tool+" "+strings.Join(c.args, " "))
			if c.args[0] == "read" {
				env = c.args[2]
				assert.Equal(t, r.dir, c.cwd)
				require.Len(t, c.env, 1)
				assert.True(t, strings.HasPrefix(c.env[0], "RUNNER_TEMP="))
				continue
			}
			assert.Equal(t, declOf[env], c.decl, "%s の %s は、その先頭の宣言の木で起動する", env, c.tool)
		}
		assert.Equal(t, []string{
			"promotion-egress read --env admin --base-sha " + base + " --head-sha " + merge,
			"promotion-order contract", "promotion-lock contract", "repo-settings contract",
			"promotion-egress read --env prd --base-sha " + other + " --head-sha " + merge,
			"promotion-order contract", "promotion-lock contract", "repo-settings contract",
			"promotion-egress read --env dev --base-sha " + base + " --head-sha " + merge,
			"promotion-order contract", "promotion-lock contract", "repo-settings contract",
		}, got)
	})

	t.Run("登録の無い道具の呼び出しは成功に読ませない", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree(), baseTree())
		f := okTools()
		delete(f.outputs, "promotion-lock contract")
		_, err := check(f.deps(), r.dir, t.TempDir(), base, merge)
		require.ErrorIs(t, err, errCompat)
	})

	t.Run("build できなければ、その木を共有する対象をすべて fail にする", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree(), baseTree())
		f := okTools()
		f.failPkg = "promotion-lock"
		text, err := check(f.deps(), r.dir, t.TempDir(), base, merge)
		require.ErrorIs(t, err, errCompat)
		assert.Equal(t, 3, strings.Count(text, "を build できません"), text)
		assert.Empty(t, f.calls)
	})
}

func Test_targetsOf(t *testing.T) {
	t.Parallel()

	t.Run("base の宣言の順に、env を持つデプロイブランチの先頭と scripts の木を返す", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree(), baseTree())
		got, err := targetsOf(okTools().deps(), r.dir, t.TempDir(), base, merge)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, []string{"admin", "production", "develop"}, []string{got[0].branch, got[1].branch, got[2].branch})
		assert.Equal(t, "prd", got[1].env)
		assert.Regexp(t, `^[0-9a-f]{40}$`, got[0].scripts)
	})

	t.Run("merge の木の宣言でデプロイブランチを1つ消すと、残りが通っても落とす", func(t *testing.T) {
		t.Parallel()
		decl := strings.Replace(branchesJSON, `    { "branch": "develop", "env": "dev", "from": ["release/"] }`+"\n", "", 1)
		decl = strings.Replace(decl, `"after": ["develop"] },`, `"after": ["admin"] }`, 1)
		require.NotEqual(t, branchesJSON, decl)
		r, base, merge := world(t, baseTree(), baseTree().with(".github/settings/branches.json", decl), baseTree())
		_, err := check(okTools().deps(), r.dir, t.TempDir(), base, merge)
		require.ErrorIs(t, err, errCompat)
	})

	t.Run("宣言を読めても、env を持つデプロイブランチが0件なら落とす", func(t *testing.T) {
		t.Parallel()
		decl := `{"deploy": [{ "branch": "main", "release_base": true }], "lines": { "release": "release/", "hotfix": "hotfix/" }, "line_version": "v<major>.<minor>.<patch>", "revert": "revert/"}`
		tr := baseTree().with(".github/settings/branches.json", decl)
		r, base, merge := world(t, tr, tr, tr)
		_, err := targetsOf(okTools().deps(), r.dir, t.TempDir(), base, merge)
		require.ErrorIs(t, err, errEmpty)
	})

	t.Run("env を持つデプロイブランチが0件の宣言は、宣言の検査で読めずに落ちる（0件のまま成功しない）", func(t *testing.T) {
		t.Parallel()
		decl := `{"deploy": [{ "branch": "main" }], "lines": { "release": "release/", "hotfix": "hotfix/" }, "line_version": "v<major>.<minor>.<patch>", "revert": "revert/"}`
		tr := baseTree().with(".github/settings/branches.json", decl)
		r, base, merge := world(t, tr, tr, tr)
		_, err := targetsOf(okTools().deps(), r.dir, t.TempDir(), base, merge)
		require.ErrorIs(t, err, errDecl)
	})

	t.Run("先頭の ref が無ければ落とす", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		base := r.commit(baseTree())
		r.tips(map[string]string{"admin": base, "production": base})
		text, err := check(okTools().deps(), r.dir, t.TempDir(), base, base)
		require.ErrorIs(t, err, errCompat)
		assert.Contains(t, text, "promotion-compat: develop dev refused\n")
	})

	t.Run("先頭に scripts が無ければ落とす", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		base := r.commit(baseTree())
		bare := r.commit(baseTree().with("scripts/go.mod", ""))
		r.tips(map[string]string{"admin": bare, "production": base, "develop": base})
		_, err := targetsOf(okTools().deps(), r.dir, t.TempDir(), base, base)
		require.ErrorIs(t, err, errGit)
	})
}

func Test_declAt(t *testing.T) {
	t.Parallel()

	t.Run("commit の木の宣言を読む", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		sha := r.commit(baseTree())
		b, err := declAt(okTools().deps(), r.dir, t.TempDir(), sha)
		require.NoError(t, err)
		assert.Equal(t, []string{"admin", "production", "develop"}, b.DeployNames())
	})

	t.Run("宣言が無いか読めなければ errDecl", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		none := r.commit(baseTree().with(".github/settings/branches.json", ""))
		broken := r.commit(baseTree().with(".github/settings/branches.json", "{"))
		for _, sha := range []string{none, broken} {
			_, err := declAt(okTools().deps(), r.dir, t.TempDir(), sha)
			require.ErrorIs(t, err, errDecl)
		}
	})
}

func Test_revParse(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	sha := r.commit(baseTree())
	got, err := revParse(okTools().deps(), r.dir, sha+"^{commit}")
	require.NoError(t, err)
	assert.Equal(t, sha, got)
	_, err = revParse(okTools().deps(), r.dir, "refs/remotes/origin/none")
	require.ErrorIs(t, err, errGit)
}

func Test_buildTools(t *testing.T) {
	t.Parallel()

	t.Run("先頭の scripts を取り出し、道具ごとに build する", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		sha := r.commit(baseTree())
		f := okTools()
		work := t.TempDir()
		tree := gitT(t, r.dir, "rev-parse", sha+":scripts")
		bt := buildTools(f.deps(), r.dir, work, target{tip: sha, scripts: tree})
		require.NoError(t, bt.err)
		assert.Len(t, bt.bins, len(tools))
		assert.FileExists(t, filepath.Join(work, "src-"+tree, "scripts", "go.mod"))
	})

	t.Run("scripts の木が無ければ誤り", func(t *testing.T) {
		t.Parallel()
		bt := buildTools(okTools().deps(), newRepo(t).dir, t.TempDir(), target{tip: strings.Repeat("1", 40), scripts: strings.Repeat("2", 40)})
		require.ErrorIs(t, bt.err, errGit)
	})

	t.Run("木の中の export-ignore で取り出しが木と違えば誤り（build を共有する鍵と入力をずらさない）", func(t *testing.T) {
		t.Parallel()
		r := newRepo(t)
		sha := r.commit(baseTree().with("scripts/.gitattributes", "go.mod export-ignore\n"))
		tree := gitT(t, r.dir, "rev-parse", sha+":scripts")
		bt := buildTools(okTools().deps(), r.dir, t.TempDir(), target{tip: sha, scripts: tree})
		require.ErrorIs(t, bt.err, errGit)
		assert.Contains(t, bt.err.Error(), "しか取り出されていません")
	})
}

func Test_extractTree(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	sha := r.commit(baseTree().with("scripts/run.sh", "#!/bin/sh\n"))
	tree := gitT(t, r.dir, "rev-parse", sha+":scripts")
	out := t.TempDir()
	require.NoError(t, extractTree(okTools().deps(), r.dir, tree, out))
	assert.FileExists(t, filepath.Join(out, "go.mod"))
	require.ErrorIs(t, extractTree(okTools().deps(), r.dir, strings.Repeat("3", 40), t.TempDir()), errGit)
}

func Test_blobHash(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	sha := r.commit(baseTree())
	want := gitT(t, r.dir, "rev-parse", sha+":scripts/go.mod")
	assert.Equal(t, want, blobHash([]byte("module x\n")))
}

func Test_extract(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	sha := r.commit(baseTree())
	out := t.TempDir()
	require.NoError(t, extract(okTools().deps(), r.dir, sha, out, "Makefile"))
	assert.FileExists(t, filepath.Join(out, "Makefile"))
	require.ErrorIs(t, extract(okTools().deps(), r.dir, sha, t.TempDir(), "no-such"), errGit)
}

func Test_judge(t *testing.T) {
	t.Parallel()

	t.Run("build の誤りがあれば、それだけを理由にする", func(t *testing.T) {
		t.Parallel()
		v := judge(okTools().deps(), t.TempDir(), t.TempDir(), "m", target{branch: "admin"}, builtTools{err: os.ErrInvalid})
		assert.Equal(t, []string{os.ErrInvalid.Error()}, v.reasons)
	})

	t.Run("read・contract・make の理由を集める", func(t *testing.T) {
		t.Parallel()
		r, base, merge := world(t, baseTree(), baseTree().with(".github/workflows/terraform-apply-dev.yaml", ""), baseTree())
		_ = base
		tip := gitT(t, r.dir, "rev-parse", "refs/remotes/origin/develop")
		f := okTools()
		f.outputs["promotion-egress read"] = result{out: "x\n", code: 2}
		v := judge(f.deps(), r.dir, t.TempDir(), merge, target{branch: "develop", env: "dev", tip: tip}, builtTools{bins: map[string]string{"promotion-egress": "promotion-egress", "promotion-order": "promotion-order", "promotion-lock": "promotion-lock", "repo-settings": "repo-settings"}})
		require.Len(t, v.reasons, 4, v.reasons)
		assert.Contains(t, v.reasons[0], "read が merge の木を読めません")
		assert.Contains(t, v.reasons[1], "terraform-apply-dev.yaml")
	})
}

func Test_readReasons(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		r    result
		want string
	}{
		"読めれば理由なし":           {r: result{out: egressOK}},
		"読めても、出した行が読めない":     {r: result{out: "ok\n"}, want: "出力を読めません"},
		"GitHub の入力で落ちる古い道具": {r: result{out: "❌ promotion-egress: GH_TOKEN がありません: 入力が誤っています\n", code: 2}, want: "read の入口を持ちません"},
		"read を知らない道具":       {r: result{out: `subcommand "read" を知りません` + "\n", code: 2}, want: "read の入口を持ちません"},
		"読めない木":              {r: result{out: "a\nb\nc\nd\n", code: 2}, want: "読めません: b / c / d"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := okTools()
			f.outputs["promotion-egress read"] = c.r
			got := readReasons(f.deps(), t.TempDir(), t.TempDir(), strings.Repeat("b", 40), target{env: "dev", tip: strings.Repeat("a", 40)}, "promotion-egress", wfOf(okFiles()))
			assert.False(t, got.unchecked)
			if c.want == "" {
				assert.Empty(t, got.reasons)
				return
			}
			require.Len(t, got.reasons, 1)
			assert.Contains(t, got.reasons[0], c.want)
		})
	}

	t.Run("起動できなければ理由にする", func(t *testing.T) {
		t.Parallel()
		d := okTools().deps()
		d.exec = func(string, string, []string, ...string) (string, int, error) { return "", 0, os.ErrNotExist }
		got := readReasons(d, t.TempDir(), t.TempDir(), "m", target{}, "x", wfOf(nil))
		require.Len(t, got.reasons, 1)
		assert.Contains(t, got.reasons[0], "起動できません")
	})
}

func Test_lacksEntry(t *testing.T) {
	t.Parallel()
	assert.True(t, lacksEntry("❌ x: GH_TOKEN がありません"))
	assert.True(t, lacksEntry(`subcommand "contract" を知りません`))
	assert.False(t, lacksEntry("ci.mk の入口の種別が登録簿にありません"))
}

func Test_report(t *testing.T) {
	t.Parallel()
	a := target{branch: "a", env: "x", tip: "t", scripts: "s", outcome: examined}
	b := target{branch: "b", env: "y", tip: "t", scripts: "s", outcome: examined}
	left := target{branch: "l", env: "z", outcome: leftOut, reason: "why"}
	no := target{branch: "n", env: "w", reason: "why"}

	t.Run("対象ごとの行と、fail の理由と、集計の行を出す", func(t *testing.T) {
		t.Parallel()
		text, err := report([]target{a, b}, []verdict{{target: a}, {target: b, reasons: []string{"r"}}}, 1)
		require.ErrorIs(t, err, errCompat)
		assert.Equal(t, "promotion-compat: a x t s ok\npromotion-compat: b y t s fail\n❌ b: r\npromotion-compat: targets 2 examined 2 left-out 0 refused 0 builds 1 failed 1 event-unchecked 0\n", text)
	})

	t.Run("すべて ok なら成功", func(t *testing.T) {
		t.Parallel()
		_, err := report([]target{a, b}, []verdict{{target: a}, {target: b}}, 1)
		require.NoError(t, err)
	})

	t.Run("対象より結果が少ないなら、残りが ok でも成功で返さない", func(t *testing.T) {
		t.Parallel()
		text, err := report([]target{a, b}, []verdict{{target: a}}, 1)
		require.ErrorIs(t, err, errCompat)
		assert.Contains(t, text, "targets 2 examined 1 ")
	})

	t.Run("全対象の結果に対象外の結果が混ざれば成功で返さない", func(t *testing.T) {
		t.Parallel()
		_, err := report([]target{a}, []verdict{{target: a}, {target: b}}, 1)
		require.ErrorIs(t, err, errCompat)
	})

	t.Run("同じ対象の結果が2件なら成功で返さない", func(t *testing.T) {
		t.Parallel()
		_, err := report([]target{a, b}, []verdict{{target: a}, {target: a}}, 1)
		require.ErrorIs(t, err, errCompat)
	})

	t.Run("除外は理由を記録し、検査が1件以上在れば成功する", func(t *testing.T) {
		t.Parallel()
		text, err := report([]target{a, left}, []verdict{{target: a}, {target: left}}, 1)
		require.NoError(t, err)
		assert.Contains(t, text, "promotion-compat: l z left-out why\npromotion-compat: targets 2 examined 1 left-out 1 refused 0 ")
	})

	for name, vs := range map[string][]verdict{
		"拒否が1件":            {{target: a}, {target: no}},
		"検査が0件":            {{target: left}},
		"除外と、検査の fail が1件": {{target: left}, {target: a, reasons: []string{"r"}}},
	} {
		t.Run(name+"なら、ほかが ok でも成功で返さない", func(t *testing.T) {
			t.Parallel()
			var targets []target
			for _, v := range vs {
				targets = append(targets, v.target)
			}
			_, err := report(targets, vs, 1)
			require.ErrorIs(t, err, errCompat)
		})
	}

	t.Run("対象が0件なら成功で返さない", func(t *testing.T) {
		t.Parallel()
		text, err := report(nil, nil, 0)
		require.ErrorIs(t, err, errEmpty)
		assert.Equal(t, "promotion-compat: targets 0 examined 0 left-out 0 refused 0 builds 0 failed 0 event-unchecked 0\n", text)
	})
}

func Test_lastLines(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "b / c", lastLines("a\n\n b \nc\n", 2))
	assert.Equal(t, "a", lastLines("a", 5))
	assert.Empty(t, lastLines("\n", 1))
}

func Test_judge_shape(t *testing.T) {
	t.Parallel()

	stripped := baseTree().with(".github/workflows/line-verify.yaml", "").with(".github/workflows/line-gate.yaml", lineGateYAML)
	merges := map[string]tree{"道具を外した木": stripped}
	// remover:begin
	merges["取り除きの検証を別に持つ木"] = stripped.with(".github/workflows/removal-gate.yaml", removalGateYAML).
		with(".github/settings/checks.json", `{"checks": [{"name": "a", "select": "removal"}]}`).
		with("scripts/release/sample-remove/main.go", "package main\n")
	// remover:end
	run := func(t *testing.T, merge tree, removal *result) (string, error) {
		t.Helper()
		r, base, sha := world(t, baseTree(), merge, baseTree())
		f := okTools()
		f.outputs["repo-settings contract-removal"] = result{out: "usage: repo-settings <apply>\n", code: 1}
		if removal != nil {
			f.outputs["repo-settings contract-removal"] = *removal
		}
		return check(f.deps(), r.dir, t.TempDir(), base, sha)
	}

	t.Run("前の形の木は、入口を持たない先頭でも通す", func(t *testing.T) {
		t.Parallel()
		_, err := run(t, baseTree(), nil)
		require.NoError(t, err)
	})
	for name, merge := range merges {
		t.Run(name+"は、入口を持たない先頭では落とし、持つ先頭では通す", func(t *testing.T) {
			t.Parallel()
			out, err := run(t, merge, nil)
			require.ErrorIs(t, err, errCompat)
			assert.Contains(t, out, "contract-removal の入口を持ちません")
			_, err = run(t, merge, &result{out: removalOK})
			require.NoError(t, err)
		})
	}
	// remover:begin
	t.Run("取り除きの検証を別に持つ木に、その判定の job が無ければ、入口を持つ先頭でも落とす", func(t *testing.T) {
		t.Parallel()
		merge := merges["取り除きの検証を別に持つ木"].with(".github/workflows/removal-gate.yaml", strings.Replace(removalGateYAML, "removed-tree-gate", "x", 1))
		out, err := run(t, merge, &result{out: removalOK})
		require.ErrorIs(t, err, errCompat)
		assert.Contains(t, out, "merge の木の removal-gate.yaml に、出所の検査が探す job removed-tree-gate がありません")
	})
	// remover:end
	for name, decl := range map[string]string{"無い": "", "壊れている": "{"} {
		t.Run("検査の宣言が"+name+"木は落とす", func(t *testing.T) {
			t.Parallel()
			out, err := run(t, baseTree().with(".github/settings/checks.json", decl), nil)
			require.ErrorIs(t, err, errCompat)
			assert.Contains(t, out, "線の検証の形を決めるファイルを読めません")
		})
	}
	// remover:begin
	t.Run("取り除きの検証の行だけを出さない先頭は、別に持つ木でだけ落とす", func(t *testing.T) {
		t.Parallel()
		lineOnly := &result{out: "repo-settings: contract event line-gate.yaml push\nrepo-settings: contract job line-gate.yaml line-gate\n"}
		_, err := run(t, stripped, lineOnly)
		require.NoError(t, err)
		_, err = run(t, merges["取り除きの検証を別に持つ木"], lineOnly)
		require.ErrorIs(t, err, errCompat)
	})
	// remover:end
	t.Run("どの形でもない木は落とす", func(t *testing.T) {
		t.Parallel()
		out, err := run(t, stripped.with(".github/workflows/line-verify.yaml", lineVerifyYAML), &result{out: removalOK})
		require.ErrorIs(t, err, errCompat)
		assert.Contains(t, out, "形を決められない木です")
	})
}

func Test_writeVerdict(t *testing.T) {
	t.Parallel()
	of := func(o outcome) target {
		return target{branch: "b", env: "e", tip: "t", scripts: "s", outcome: o, reason: "why"}
	}
	for name, c := range map[string]struct {
		v    verdict
		want string
	}{
		"読めた":  {verdict{target: of(examined)}, "promotion-compat: b e t s ok\n"},
		"読めない": {verdict{target: of(examined), reasons: []string{"r1", "r2"}}, "promotion-compat: b e t s fail\n❌ b: r1\n❌ b: r2\n"},
		"除外":   {verdict{target: of(leftOut)}, "promotion-compat: b e left-out why\n"},
		"拒否":   {verdict{target: of(refused)}, "promotion-compat: b e refused\n❌ b: why\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var sb strings.Builder
			writeVerdict(&sb, c.v)
			assert.Equal(t, c.want, sb.String())
		})
	}
}
