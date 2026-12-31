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

	"scripts/lib/bringup"
	"scripts/lib/pendingenvs"
)

// checkApplied は、道具を1回通した木 root で、完成の木のファイル name が、消えるべきなら消え、残るべきなら残るかを見る。
func checkApplied(t *testing.T, root, name, body string) {
	t.Helper()

	got, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // テストの木
	member := slices.ContainsFunc(pendingenvs.Members(), func(e string) bool {
		return strings.HasPrefix(name, "env/"+e+"/") || strings.HasSuffix(name, "-"+e+".yaml") || name == rulesetDir+branchOf[e]+".json"
	})

	if member || name == baselineTest {
		require.ErrorIs(t, err, os.ErrNotExist, name)

		return
	}

	require.NoError(t, err, name)

	if name == "README.md" || strings.HasPrefix(name, "usecases/") || name == rulesetDir+"admin.json" {
		assert.Equal(t, body, string(got), name)
	}
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("完成の木から、メンバーの env の実体だけを外し、2回目は何も変えない", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		root := repo(t, files)

		var out bytes.Buffer
		require.NoError(t, run([]string{"apply"}, root, runGit(root), &out))

		for name, body := range files {
			checkApplied(t, root, name, body)
		}

		want, err := runGit(root)("rev-parse", "HEAD^{tree}")
		require.NoError(t, err)
		assert.JSONEq(t, `{"complete_tree": "`+strings.TrimSpace(want)+`"}`, readFile(t, root, recordFile))

		for _, env := range pendingenvs.Members() {
			assert.NoDirExists(t, filepath.Join(root, "env", env))
		}

		first := changedFiles(t, root)

		// 1回目の変更を index に載せる前は、2回目を始めない。作り直しが、書きかけを上書きする。
		require.ErrorIs(t, run([]string{"apply"}, root, runGit(root), &out), errDirty)
		assert.Equal(t, first, changedFiles(t, root))

		_, err = runGit(root)("add", "-A")
		require.NoError(t, err)

		tree := func() string {
			out, err := runGit(root)("add", "-A")
			require.NoError(t, err, out)
			out, err = runGit(root)("write-tree")
			require.NoError(t, err)

			return out
		}

		before := tree()

		require.NoError(t, run([]string{"apply"}, root, runGit(root), &out))
		assert.Equal(t, before, tree())

		identity, err := os.ReadFile(filepath.Join(root, "env/admin/identity/main.tf")) //nolint:gosec // テストの木
		require.NoError(t, err)
		assert.Contains(t, string(identity), "ops_ledger_key_lookup = false")
		assert.Contains(t, out.String(), "外すものはありません")
	})

	t.Run("dry-run は計画を出し、何も書かない", func(t *testing.T) {
		t.Parallel()

		root := repo(t, completeFiles())

		var out bytes.Buffer
		require.NoError(t, run([]string{"apply", "-dry-run"}, root, runGit(root), &out))
		assert.Contains(t, out.String(), "消す:   env/dev/main.tf")
		assert.Contains(t, out.String(), "変える: "+branchesFile)
		assert.Empty(t, changedFiles(t, root))
	})

	for name, broken := range map[string]func(map[string]string){
		"最後に読む egress の宣言が壊れている": func(f map[string]string) { f[".github/egress.toml"] = "[x\n" },
		"外すブロックが2つ在る":            func(f map[string]string) { f[adminMain] += "module \"account_baseline\" {}\n" },
		"知らない種類の workflow が在る":   func(f map[string]string) { f[workflowDir+"terraform-new-dev.yaml"] = "on: {}\n" },
		"ruleset が足りない":          func(f map[string]string) { delete(f, rulesetDir+"develop.json") },
		"JSON を読めない":             func(f map[string]string) { f[checksFile] = "{" },
		"environment の行が1つ足りない": func(f map[string]string) {
			f[environmentsFile] = strings.Replace(f[environmentsFile], "dev-ops-plan", "other", 1)
		},
	} {
		t.Run(name+"なら、何も書かずに落ちる", func(t *testing.T) {
			t.Parallel()

			files := completeFiles()
			broken(files)
			root := repo(t, files)

			err := run([]string{"apply"}, root, runGit(root), &bytes.Buffer{})
			require.Error(t, err)
			require.NotErrorIs(t, err, errWrite)
			assert.Empty(t, changedFiles(t, root))
		})
	}

	t.Run("追跡するファイルに変更が在れば、始めない", func(t *testing.T) {
		t.Parallel()

		root := repo(t, completeFiles())
		require.NoError(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("書きかけ"), 0o600))
		require.ErrorIs(t, run([]string{"apply"}, root, runGit(root), &bytes.Buffer{}), errDirty)

		got, err := os.ReadFile(filepath.Join(root, "README.md")) //nolint:gosec // テストの木
		require.NoError(t, err)
		assert.Equal(t, "書きかけ", string(got))
	})

	t.Run("書き込めなければ、何も消さずに errWrite と戻し方を返す", func(t *testing.T) {
		t.Parallel()

		root := repo(t, completeFiles())
		dir := filepath.Join(root, "conftest/hcl/root")
		require.NoError(t, os.Chmod(dir, 0o500))       //nolint:gosec // 書けないディレクトリを作る
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // 片付けられるように戻す

		err := run([]string{"apply"}, root, runGit(root), &bytes.Buffer{})
		require.ErrorIs(t, err, errWrite)
		require.ErrorContains(t, err, restore)
		assert.Empty(t, changedFiles(t, root))
	})

	for _, args := range [][]string{nil, {"check"}, {"apply", "x"}, {"apply", "-force"}} {
		t.Run("引数 "+strings.Join(args, " ")+" は使い方を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(args, t.TempDir(), nil, &bytes.Buffer{}), errUsage)
		})
	}

	t.Run("段を決められなければ、何も書かずにその誤りを返す", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct {
			change func(map[string]string)
			want   error
		}{
			"宣言が壊れている":           {func(f map[string]string) { f[pendingenvs.DeclFile] = "{" }, pendingenvs.ErrDecl},
			"最後の env の root が片方": {func(f map[string]string) { delete(f, "env/prd/identity/main.tf") }, errState},
		} {
			files := completeFiles()
			c.change(files)
			root := repo(t, files)
			require.ErrorIs(t, run([]string{"apply"}, root, runGit(root), &bytes.Buffer{}), c.want, name)
			assert.Empty(t, changedFiles(t, root), name)
		}
	})
}

func Test_runGit(t *testing.T) {
	t.Parallel()

	t.Run("起動した git の失敗を、引数を添えて返す", func(t *testing.T) {
		t.Parallel()
		_, err := runGit(t.TempDir())("rev-parse", "--verify", "無い")
		require.ErrorContains(t, err, "rev-parse")
	})
}

func Test_stageArgs(t *testing.T) {
	t.Parallel()

	t.Run("引数を読む", func(t *testing.T) {
		t.Parallel()

		got, err := stageArgs([]string{"-env", "dev", "-stage", "1", "-complete", "c", "-dry-run"})
		require.NoError(t, err)
		assert.Equal(t, stageOptions{env: "dev", stage: 1, complete: "c", dry: true}, got)
	})

	for _, args := range [][]string{{"-stage", ""}, {"-stage", "x"}, {"-stage", "02"}, {"-stage", "+2"}, {"-stage", "0x2"}, {"-z"}, {"-env", "dev", "x"}} {
		t.Run("引数 "+strings.Join(args, " ")+" は使い方を返す", func(t *testing.T) {
			t.Parallel()
			_, err := stageArgs(args)
			require.ErrorIs(t, err, errUsage)
		})
	}
}

func Test_classify(t *testing.T) {
	t.Parallel()

	pending := func(envs string) string { return `{"root_decl":{"pending_envs":[` + envs + `]}}` }

	for name, c := range map[string]struct {
		change  func(map[string]string)
		created bool
		want    error
	}{
		"完成の木": {func(map[string]string) {}, false, nil},
		"開始の木": {func(f map[string]string) {
			dropPrefix(f, "env/security/", "env/log-archive/", "env/dev/", "env/stg/", "env/prd/")
			f[pendingenvs.DeclFile] = pending(`"security","log-archive","dev","stg","prd"`)
		}, true, nil},
		"メンバーも管理アカウントも root の無い木": {func(f map[string]string) {
			dropPrefix(f, "env/")
			f[pendingenvs.DeclFile] = pending(`"security","log-archive","dev","stg","prd"`)
		}, false, errState},
		"途中の木": {func(f map[string]string) {
			dropPrefix(f, "env/dev/")
			f[pendingenvs.DeclFile] = pending(`"dev"`)
		}, false, errState},
		"記録が残る木":             {func(f map[string]string) { f[recordFile] = "{}" }, false, errState},
		"印の無いまま root が欠けた木":  {func(f map[string]string) { dropPrefix(f, "env/dev/") }, false, errState},
		"管理アカウントの root が無い木": {func(f map[string]string) { dropPrefix(f, "env/admin/identity/") }, false, errState},
		"宣言を読めない木":           {func(f map[string]string) { f[pendingenvs.DeclFile] = "{" }, false, pendingenvs.ErrDecl},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := completeFiles()
			c.change(files)

			created, err := classify(repo(t, files))
			require.ErrorIs(t, err, c.want)
			assert.Equal(t, c.created, created)
		})
	}
}

func dropPrefix(f map[string]string, prefixes ...string) {
	for name := range f {
		if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
			delete(f, name)
		}
	}
}

func Test_rootDirs(t *testing.T) {
	t.Parallel()

	t.Run("env の workload root と identity root を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"env/dev", "env/dev/identity"}, rootDirs("dev"))
	})
}

func Test_haveRoots(t *testing.T) {
	t.Parallel()

	t.Run("名指した env の root の1つでも無ければ errState", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"env/a/main.tf": "", "env/a/identity/main.tf": "", "env/b/main.tf": ""})
		require.NoError(t, haveRoots(root, "a"))

		err := haveRoots(root, "a", "b")
		require.ErrorIs(t, err, errState)
		assert.ErrorContains(t, err, "env/b/identity")
	})
}

func Test_hasTerraform(t *testing.T) {
	t.Parallel()

	t.Run("直下に通常のファイルの .tf が在るときだけ真", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a/main.tf": "", "b/sub/main.tf": "", "c/x.md": ""})
		assert.True(t, hasTerraform(root, "a"))
		assert.False(t, hasTerraform(root, "b"))
		assert.False(t, hasTerraform(root, "c"))
		assert.False(t, hasTerraform(root, "無い"))
	})

	t.Run(".tf の名前のリンクとディレクトリは数えない", func(t *testing.T) {
		t.Parallel()
		root := repo(t, map[string]string{"a/dir.tf/x": "", "b/x.md": ""})
		require.NoError(t, os.Symlink("x.md", filepath.Join(root, "b", "link.tf")))
		assert.False(t, hasTerraform(root, "a"))
		assert.False(t, hasTerraform(root, "b"))
	})
}

func Test_plan(t *testing.T) {
	t.Parallel()

	t.Run("木の上でだけ決め、ディスクには書かない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, plan(tr, removing(pendingenvs.Members()...)))
		assert.Contains(t, tr.edits, registryFile)
		assert.True(t, tr.removed["env/prd/identity/main.tf"])
		assert.Empty(t, changedFiles(t, tr.root))
	})

	t.Run("途中の段の失敗を返す", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files[registryFile] = "package cientry\n"
		require.ErrorIs(t, plan(opened(t, files), removing(pendingenvs.Members()...)), errShape)
	})
}

func Test_takeApart(t *testing.T) {
	t.Parallel()

	t.Run("env を外し、完成の木の記録は足さない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, takeApart(tr, removing(pendingenvs.Members()...)))
		assert.True(t, tr.removed["env/prd/identity/main.tf"])
		assert.NotContains(t, tr.created, recordFile)
	})
}

func Test_newScope(t *testing.T) {
	t.Parallel()

	t.Run("空なら、すべてのメンバーを外す", func(t *testing.T) {
		t.Parallel()
		got, err := newScope("")
		require.NoError(t, err)
		assert.Equal(t, scope{gone: pendingenvs.Members()}, got)
		assert.Equal(t, []string{"admin"}, got.envs())
	})

	t.Run("書いた env を残し、ほかを外す", func(t *testing.T) {
		t.Parallel()
		got, err := newScope("log-archive,security,dev")
		require.NoError(t, err)
		assert.Equal(t, []string{"log-archive", "security", "dev"}, got.kept)
		assert.ElementsMatch(t, []string{"stg", "prd"}, got.gone)
	})

	for name, keep := range map[string]string{
		"知らない env": "qa", "管理アカウント": "admin", "重なり": "log-archive,log-archive", "空の要素": "log-archive,",
		"log-archive の無い組": "dev", "security の無い dev": "log-archive,dev",
		"dev と stg の無い prd": "log-archive,security,prd", "stg の無い、先頭の prd": "prd,log-archive,security,dev",
		"すべての env": strings.Join(pendingenvs.Members(), ","),
	} {
		t.Run(name+"なら errUsage", func(t *testing.T) {
			t.Parallel()
			_, err := newScope(keep)
			require.ErrorIs(t, err, errUsage)
		})
	}
}

func Test_run_keep(t *testing.T) {
	t.Parallel()

	t.Run("残す env の root を残し、外した env だけを pending_envs に載せる", func(t *testing.T) {
		t.Parallel()

		root := repo(t, completeFiles())
		require.NoError(t, run([]string{"apply", "-keep", "log-archive,security,dev"}, root, runGit(root), &bytes.Buffer{}))

		envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, root)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"stg", "prd"}, envs.Pending)
		assert.ElementsMatch(t, []string{"stg", "prd"}, envs.Unplaced)
		assert.NotContains(t, readFile(t, root, environmentsFile), bringup.ReviewersKey)

		makes := readFile(t, root, makeFile)
		for _, env := range []string{"log-archive", "security", "dev"} {
			assert.Contains(t, makes, "ci-plan-"+env+"-identity:")
			assert.FileExists(t, filepath.Join(root, rulesetDir+branchOf[env]+".json"))
		}

		assert.NotContains(t, makes, "ci-plan-stg-identity:")
		assert.NoFileExists(t, filepath.Join(root, rulesetDir+branchOf["stg"]+".json"))
	})

	t.Run("空の -keep は、-keep の無い apply と同じ木を作る", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()

		var trees []string
		for _, args := range [][]string{{"apply"}, {"apply", "-keep", ""}} {
			root := repo(t, files)
			git := runGit(root)
			require.NoError(t, run(args, root, git, &bytes.Buffer{}))
			_, err := git("add", "-A")
			require.NoError(t, err)
			tree, err := git("write-tree")
			require.NoError(t, err)
			trees = append(trees, strings.TrimSpace(tree))
		}

		assert.NotEmpty(t, trees[0])
		assert.Equal(t, trees[0], trees[1])
	})

	t.Run("開始の木に残す指定をすれば errState", func(t *testing.T) {
		t.Parallel()

		root := repo(t, completeFiles())
		git := runGit(root)
		require.NoError(t, run([]string{"apply"}, root, git, &bytes.Buffer{}))
		_, err := git("add", "-A")
		require.NoError(t, err)
		require.ErrorIs(t, run([]string{"apply", "-keep", "log-archive"}, root, git, &bytes.Buffer{}), errState)
	})
}

func Test_scope_String(t *testing.T) {
	t.Parallel()

	t.Run("残す env を述べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "管理アカウントだけ", scope{}.String())
		assert.Equal(t, "管理アカウントと log-archive・dev だけ", scope{kept: []string{"log-archive", "dev"}}.String())
	})
}

func Test_scope_envs(t *testing.T) {
	t.Parallel()

	t.Run("管理アカウントを先頭にして、残す env を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"admin"}, scope{}.envs())
		assert.Equal(t, []string{"admin", "dev"}, scope{kept: []string{"dev"}}.envs())
	})
}

func Test_identityRoot(t *testing.T) {
	t.Parallel()

	assert.Equal(t, rootDirs("dev")[1]+"/", identityRoot("dev"))
}
