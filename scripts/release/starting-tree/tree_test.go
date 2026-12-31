package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/testenv"
)

func Test_openTree(t *testing.T) {
	t.Parallel()

	t.Run("追跡するファイルだけを載せる", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a.md": "a", ".gitignore": "tmp\n"})
		require.NoError(t, os.WriteFile(filepath.Join(root, "tmp"), nil, 0o600))

		tr, err := openTree(root, runGit(root))
		require.NoError(t, err)
		assert.Equal(t, map[string]bool{"a.md": true, ".gitignore": true}, tr.tracked)
	})

	t.Run("追跡していないファイルが在れば errDirty", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a.md": "a"})
		require.NoError(t, os.WriteFile(filepath.Join(root, "b.md"), nil, 0o600))

		_, err := openTree(root, runGit(root))
		require.ErrorIs(t, err, errDirty)
		assert.ErrorContains(t, err, "b.md")
	})

	t.Run("git が落ちれば、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		_, err := openTree(t.TempDir(), func(...string) (string, error) { return "", boom })
		require.ErrorIs(t, err, boom)

		_, err = openTree(t.TempDir(), func(args ...string) (string, error) {
			if args[0] == "status" {
				return "", nil
			}

			return "", boom
		})
		require.ErrorIs(t, err, boom)
	})

	t.Run("git が追跡していないファイルを出さない設定でも errDirty", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a.md": "a"})
		git := runGit(root)
		_, err := git("config", "status.showUntrackedFiles", "no")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, "b.md"), nil, 0o600))

		_, err = openTree(root, git)
		require.ErrorIs(t, err, errDirty)
	})
}

func Test_trackedTree(t *testing.T) {
	t.Parallel()

	t.Run("変更が在っても、追跡するファイルだけを載せて開く", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a.md": "a", "c.md": "c"})
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.md"), []byte("書きかけ"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "b.md"), nil, 0o600))

		tr, err := trackedTree(root, runGit(root))
		require.NoError(t, err)
		assert.Equal(t, map[string]bool{"a.md": true, "c.md": true}, tr.tracked)
	})

	t.Run("git が落ちれば、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		_, err := trackedTree(t.TempDir(), func(...string) (string, error) { return "", boom })
		require.ErrorIs(t, err, boom)
	})
}

func Test_settled(t *testing.T) {
	t.Parallel()

	members := []string{"dev"}

	t.Run("変更がすべて index に載っていれば通す", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a.md": "a"})
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.md"), []byte("b"), 0o600))
		_, err := runGit(root)("add", "-A")
		require.NoError(t, err)
		require.NoError(t, settled(runGit(root), members))
	})

	t.Run("git が追跡していないファイルを出さない設定でも errDirty", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a.md": "a"})
		git := runGit(root)
		_, err := git("config", "status.showUntrackedFiles", "no")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, "b.md"), nil, 0o600))
		require.ErrorIs(t, settled(git, members), errDirty)
	})

	for name, c := range map[string]struct {
		files map[string]string
		write string
		want  error
	}{
		"index に載っていない変更が在る":    {map[string]string{"a.md": "a"}, "a.md", errDirty},
		"追跡していないファイルが在る":        {map[string]string{"a.md": "a"}, "b.md", errDirty},
		"env のファイルが残っている":       {map[string]string{"env/dev/tests/x.tftest.hcl": ""}, "", errState},
		"env の workflow が残っている": {map[string]string{workflowDir + "terraform-plan-dev.yaml": ""}, "", errState},
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()

			root := repo(t, c.files)
			if c.write != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, c.write), []byte("書きかけ"), 0o600))
			}

			require.ErrorIs(t, settled(runGit(root), members), c.want)
		})
	}

	t.Run("git が落ちれば、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		require.ErrorIs(t, settled(func(...string) (string, error) { return "", boom }, members), boom)
		require.ErrorIs(t, settled(func(args ...string) (string, error) {
			if args[0] == "status" {
				return "", nil
			}

			return "", boom
		}, members), boom)
	})
}

func Test_split0(t *testing.T) {
	t.Parallel()

	t.Run("NUL で分け、空を除く", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a", "b c"}, split0("a\x00b c\x00"))
		assert.Empty(t, split0(""))
	})
}

func Test_tree_files(t *testing.T) {
	t.Parallel()

	t.Run("消したものを除き、名前の順に返す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"c": "", "a": "", "b": ""})
		require.NoError(t, tr.remove("b"))
		assert.Equal(t, []string{"a", "c"}, tr.files(func(string) bool { return true }))
	})
}

func Test_tree_read(t *testing.T) {
	t.Parallel()

	t.Run("書いていない変更を先に返す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		tr.edits["a"] = "2"
		got, err := tr.read("a")
		require.NoError(t, err)
		assert.Equal(t, "2", got)
	})

	t.Run("追跡していないファイルと、消したファイルは errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		_, err := tr.read("無い")
		require.ErrorIs(t, err, errShape)
		require.NoError(t, tr.remove("a"))
		_, err = tr.read("a")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("追跡しているリンクは、読まず消さず errShape", func(t *testing.T) {
		t.Parallel()
		root := repo(t, map[string]string{"d/a": "1"})
		require.NoError(t, os.Symlink("a", filepath.Join(root, "d", "l")))
		git := runGit(root)
		_, err := git("add", "-A")
		require.NoError(t, err)

		tr := &tree{root: root, git: git, tracked: map[string]bool{"d/a": true, "d/l": true}, edits: map[string]string{}, removed: map[string]bool{}}
		_, err = tr.read("d/l")
		require.ErrorIs(t, err, errShape)
		require.ErrorIs(t, tr.remove("d/l"), errShape)
		require.ErrorIs(t, tr.removeDir("d"), errShape)
		assert.False(t, tr.removed["d/l"])
	})

	t.Run("通常のファイルを読めなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()
		testenv.RequireNonRoot(t, "root は権限の無いファイルも読める")

		tr := opened(t, map[string]string{"a": "1"})
		require.NoError(t, os.Chmod(filepath.Join(tr.root, "a"), 0))
		_, err := tr.read("a")
		require.ErrorIs(t, err, os.ErrPermission)
	})
}

func Test_tree_regular(t *testing.T) {
	t.Parallel()

	t.Run("リンクは errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		require.NoError(t, tr.regular("a"))
		require.NoError(t, os.Symlink("a", filepath.Join(tr.root, "l")))
		require.ErrorIs(t, tr.regular("l"), errShape)
		require.ErrorIs(t, tr.regular("無い"), os.ErrNotExist)
	})
}

func Test_tree_edit(t *testing.T) {
	t.Parallel()

	t.Run("中身が変わらなければ errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		require.ErrorIs(t, tr.edit("a", func(s string) (string, error) { return s, nil }), errShape)
		assert.Empty(t, tr.edits)
	})

	t.Run("変えた中身を持つ", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		require.NoError(t, tr.edit("a", func(s string) (string, error) { return s + "2", nil }))
		assert.Equal(t, "12", tr.edits["a"])
	})

	t.Run("開いた後に消えたファイルは、その誤りを返す", func(t *testing.T) {
		t.Parallel()
		tr := opened(t, map[string]string{"a": "1"})
		require.NoError(t, os.Remove(filepath.Join(tr.root, "a")))
		require.ErrorIs(t, tr.edit("a", func(s string) (string, error) { return s + "2", nil }), os.ErrNotExist)
	})
}

func Test_tree_remove(t *testing.T) {
	t.Parallel()

	t.Run("無いファイルと、2度目は errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		require.ErrorIs(t, tr.remove("無い"), errShape)
		require.NoError(t, tr.remove("a"))
		require.ErrorIs(t, tr.remove("a"), errShape)
	})

	t.Run("足す予定のファイルは、足すのをやめるだけで、消す予定に入れない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		require.NoError(t, tr.create("b", "2"))
		require.NoError(t, tr.remove("b"))
		assert.False(t, tr.has("b"))
		assert.Empty(t, tr.removed)
		require.ErrorIs(t, tr.remove("b"), errShape)
	})
}

func Test_tree_removeDir(t *testing.T) {
	t.Parallel()

	t.Run("名前の前が同じだけの隣のディレクトリは消さない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"env/dev/a": "", "env/dev2/a": ""})
		require.NoError(t, tr.removeDir("env/dev"))
		assert.Equal(t, map[string]bool{"env/dev/a": true}, tr.removed)
	})

	t.Run("無視されていても、追跡していないファイルが在れば errShape。.terraform の下は除く", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"env/dev/a": "", ".gitignore": "*.tfvars\n.terraform/\n"})
		require.NoError(t, os.MkdirAll(filepath.Join(tr.root, "env/dev/.terraform"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(tr.root, "env/dev/.terraform/x"), nil, 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tr.root, "env/dev/my.tfvars"), nil, 0o600))
		err := tr.removeDir("env/dev")
		require.ErrorIs(t, err, errShape)
		require.ErrorContains(t, err, "my.tfvars")
		assert.Empty(t, tr.removed)

		require.NoError(t, os.Remove(filepath.Join(tr.root, "env/dev/my.tfvars")))
		require.NoError(t, tr.removeDir("env/dev"))
	})

	t.Run("追跡していないファイルを数えられなければ、その誤りを返し、何も消さない", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		tr := opened(t, map[string]string{"env/dev/a": ""})
		tr.git = func(...string) (string, error) { return "", boom }
		require.ErrorIs(t, tr.removeDir("env/dev"), boom)
		assert.Empty(t, tr.removed)
	})

	t.Run("消すファイルが0件なら errShape", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, opened(t, map[string]string{"a": ""}).removeDir("env/dev"), errShape)
	})
}

func Test_tree_report(t *testing.T) {
	t.Parallel()

	t.Run("消すものと変えるものと件数を出す", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		(&tree{removed: map[string]bool{"r": true}, edits: map[string]string{"e": ""}, created: map[string]string{"c": ""}}).report(&out)
		assert.Equal(t, "消す:   r\n変える: e\n足す:   c\n合計: 消す 1 件、変える 1 件、足す 1 件\n", out.String())
	})
}

func Test_tree_write(t *testing.T) {
	t.Parallel()

	t.Run("変更を書き、消し、空になったディレクトリだけを片付ける", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1", "d/e/f": "", "d/g": ""})
		tr.edits["a"] = "2"
		require.NoError(t, tr.remove("d/e/f"))
		require.NoError(t, tr.write())

		got, err := os.ReadFile(filepath.Join(tr.root, "a"))
		require.NoError(t, err)
		assert.Equal(t, "2", string(got))
		assert.NoDirExists(t, filepath.Join(tr.root, "d/e"))
		assert.FileExists(t, filepath.Join(tr.root, "d/g"))
	})

	t.Run("消せなければ誤りを返し、足したファイルを残さない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		require.NoError(t, tr.create("n", "1"))
		require.NoError(t, tr.remove("a"))
		require.NoError(t, os.Remove(filepath.Join(tr.root, "a")))
		require.ErrorIs(t, tr.write(), os.ErrNotExist)
		assert.NoFileExists(t, filepath.Join(tr.root, "n"))
	})

	t.Run("足すファイルを書く", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"d/a": "1"})
		require.NoError(t, tr.create("d/n", "2"))
		require.NoError(t, tr.write())
		assert.Equal(t, "2", readFile(t, tr.root, "d/n"))
	})
}

func Test_tree_create(t *testing.T) {
	t.Parallel()

	for name, f := range map[string]string{"追跡しているファイル": "a", "追跡していないファイル": "b", "切れた link": "c"} {
		t.Run(name+"が在れば errShape", func(t *testing.T) {
			t.Parallel()

			tr := opened(t, map[string]string{"a": "1"})
			require.NoError(t, os.WriteFile(filepath.Join(tr.root, "b"), nil, 0o600))
			require.NoError(t, os.Symlink("無い", filepath.Join(tr.root, "c")))
			require.ErrorIs(t, tr.create(f, "2"), errShape)
			assert.Empty(t, tr.created)
		})
	}
}

func Test_tree_emptied(t *testing.T) {
	t.Parallel()

	t.Run("深いディレクトリから返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a/b/c", "a/b", "a"}, (&tree{removed: map[string]bool{"a/b/c/f": true, "g": true}}).emptied())
	})
}

func Test_tree_has(t *testing.T) {
	t.Parallel()

	tr := opened(t, map[string]string{"a": "", "b": ""})
	require.NoError(t, tr.remove("b"))
	require.NoError(t, tr.create("c", ""))

	for file, want := range map[string]bool{"a": true, "b": false, "c": true, "d": false} {
		assert.Equal(t, want, tr.has(file), file)
	}
}

func Test_tree_missingDirs(t *testing.T) {
	t.Parallel()

	t.Run("無い親だけを、浅い順に返す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a/x": ""})
		require.NoError(t, tr.create("a/b/c/y", ""))
		require.NoError(t, tr.create("a/z", ""))

		got, err := tr.missingDirs()
		require.NoError(t, err)
		assert.Equal(t, []string{"a/b", "a/b/c"}, got)
	})

	t.Run("親がリンクかファイルなら errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": ""})
		require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(tr.root, "l")))

		for _, f := range []string{"a/x", "l/x"} {
			tr.created = map[string]string{f: ""}
			_, err := tr.missingDirs()
			require.Error(t, err, f)
		}
	})
}

func Test_tree_write_created(t *testing.T) {
	t.Parallel()

	t.Run("書けなければ、作ったディレクトリも残さない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "x"})
		require.NoError(t, tr.create("d/e/new", "1"))
		tr.edits["gone/dir/file"] = "y"

		require.Error(t, tr.write())
		assert.NoDirExists(t, filepath.Join(tr.root, "d"))
	})

	t.Run("無いディレクトリを作って書く", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "x"})
		require.NoError(t, tr.create("d/e/new", "1"))
		require.NoError(t, tr.write())
		assert.Equal(t, "1", readFile(t, tr.root, "d/e/new"))
	})
}

func Test_tree_namesAt(t *testing.T) {
	t.Parallel()

	tr := opened(t, map[string]string{"a/x": "", "a/b/y": "", "z": ""})

	for at, want := range map[string][]string{"a": {"a/b/y", "a/x"}, "z": {"z"}} {
		got, err := tr.namesAt(head(t, tr.root), at)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	got, err := tr.namesAt(head(t, tr.root), "none")
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = tr.namesAt(someID, "a")
	require.Error(t, err)
}

func Test_tree_clone(t *testing.T) {
	t.Parallel()

	changed := func(t *testing.T) *tree {
		t.Helper()

		tr := opened(t, map[string]string{"a": "1", "b": "1", "c": "1"})
		require.NoError(t, tr.create("n", "1"))
		require.NoError(t, tr.edit("a", func(string) (string, error) { return "2", nil }))
		require.NoError(t, tr.remove("b"))

		return tr
	}

	t.Run("まだ書いていない変更も写す", func(t *testing.T) {
		t.Parallel()

		tr := changed(t)
		c := tr.clone()
		assert.Equal(t, tr.files(func(string) bool { return true }), c.files(func(string) bool { return true }))
		assert.Equal(t, "2", placedFile(t, c, "a"))
	})

	t.Run("写しを変えても、元は変わらない", func(t *testing.T) {
		t.Parallel()

		tr := changed(t)
		c := tr.clone()
		require.NoError(t, c.remove("c"))
		require.NoError(t, c.remove("n"))
		require.NoError(t, c.edit("a", func(string) (string, error) { return "3", nil }))

		assert.True(t, tr.has("c"))
		assert.True(t, tr.has("n"))
		assert.Equal(t, "2", placedFile(t, tr, "a"))
	})
}
