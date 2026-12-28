package main

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func place(t *testing.T, dir string, files tree) {
	t.Helper()

	for name, body := range files {
		p := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()

	out, err := command(dir, "git", args...)
	require.NoError(t, err)

	return strings.TrimSpace(out)
}

func commitTree(t *testing.T, files tree) string {
	t.Helper()

	dir := t.TempDir()
	place(t, dir, files)
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A", "-f")
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "commit", "-q", "-m", "x")

	return dir
}

// fakeTool は、道具の代わりに、写しの木を want に置き換える runner を返す。ほかの起動は本物へ渡す。
func fakeTool(t *testing.T, want tree) runner {
	t.Helper()

	return func(dir, name string, args ...string) (string, error) {
		if name == "go" {
			return "", nil
		}

		if filepath.Base(name) != "tool" {
			return command(dir, name, args...)
		}

		assert.Equal(t, []string{"apply"}, args)

		have, err := readTree(dir)
		if err != nil {
			return "", err
		}

		for f := range have {
			if _, ok := want[f]; !ok {
				if err := os.Remove(filepath.Join(dir, f)); err != nil {
					return "", err
				}
			}
		}

		place(t, dir, want)

		return "", nil
	}
}

func Test_command(t *testing.T) {
	t.Parallel()

	t.Run("失敗したら標準エラーを添える", func(t *testing.T) {
		t.Parallel()
		_, err := command(t.TempDir(), "git", "rev-parse", "--verify", "無い")
		require.ErrorContains(t, err, "fatal")
		_, err = command(t.TempDir(), "無いプログラム")
		require.Error(t, err)
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		nil, {"x"}, {"compare"}, {"compare", "-base", "HEAD"}, {"check", "-base", "b"}, {"stage", "-base", "b"}, {"check", "b"}, {"check", "-z"},
	} {
		t.Run("引数 "+strings.Join(args, " ")+" は使い方を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(args, ".", nil, &bytes.Buffer{}), errUsage)
		})
	}

	t.Run("check と compare へ振り分ける", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, false))

		var out bytes.Buffer
		require.NoError(t, run([]string{"check"}, dir, fakeTool(t, sample(t, true)), &out))
		assert.Contains(t, out.String(), "完成の木から開始の木を作り")
		require.ErrorIs(t, run([]string{"compare", "-base", git(t, dir, "rev-parse", "HEAD")}, dir, command, &out), errStage)
	})
}

func Test_runCheck(t *testing.T) {
	t.Parallel()

	t.Run("道具が外し過ぎた木は、名指して落ち、元の木は変わらない", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, false))
		err := runCheck(dir, fakeTool(t, without(sample(t, true), "README.md")), &bytes.Buffer{})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, "README.md")
		assert.Empty(t, git(t, dir, "status", "--porcelain"))
	})

	t.Run("道具が何もしなければ落ちる", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runCheck(commitTree(t, sample(t, false)), fakeTool(t, sample(t, false)), &bytes.Buffer{}), errDiffers)
	})

	t.Run("道具を建てられなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		err := runCheck(commitTree(t, sample(t, false)), func(dir, name string, args ...string) (string, error) {
			if name == "go" {
				return "", boom
			}

			return command(dir, name, args...)
		}, &bytes.Buffer{})
		require.ErrorIs(t, err, boom)
	})

	t.Run("道具が落ちれば、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		err := runCheck(commitTree(t, sample(t, false)), func(dir, name string, args ...string) (string, error) {
			if name == "go" {
				return "", nil
			}

			if filepath.Base(name) == "tool" {
				return "", boom
			}

			return command(dir, name, args...)
		}, &bytes.Buffer{})
		require.ErrorIs(t, err, boom)
	})

	t.Run("開始の木は、道具を起動せずに一覧だけを見る", func(t *testing.T) {
		t.Parallel()

		noTool := func(dir, name string, args ...string) (string, error) {
			assert.Equal(t, "git", name)

			return command(dir, name, args...)
		}

		require.NoError(t, runCheck(commitTree(t, sample(t, true)), noTool, &bytes.Buffer{}))

		broken := swap(t, sample(t, true), makeFile, " plan.finops", "")
		require.ErrorIs(t, runCheck(commitTree(t, broken), noTool, &bytes.Buffer{}), errDiffers)
	})

	t.Run("途中の木は、まだ置いていない env を出して通す", func(t *testing.T) {
		t.Parallel()

		files := sample(t, false)
		delete(files, "env/dev/main.tf")
		delete(files, "env/dev/identity/main.tf")
		files[rootDeclFile] = `{"root_decl": {"pending_envs": ["dev", "stg"]}}`

		var out bytes.Buffer
		require.NoError(t, runCheck(commitTree(t, files), command, &out))
		assert.Contains(t, out.String(), "まだ置いていない env: dev）")
	})

	t.Run("作業ツリーではなく index の木を読む", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, true))
		place(t, dir, tree{makeFile: "書きかけ\n"})
		require.NoError(t, runCheck(dir, command, &bytes.Buffer{}))
	})

	t.Run("git の外では errRead", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runCheck(t.TempDir(), command, &bytes.Buffer{}), errRead)
	})
}

func Test_writeIndex(t *testing.T) {
	t.Parallel()

	t.Run("commit していなくても、index に載せた中身を書き出す", func(t *testing.T) {
		t.Parallel()

		root, dir := commitTree(t, tree{"a": "1"}), t.TempDir()
		place(t, root, tree{"a": "2"})
		git(t, root, "add", "a")
		place(t, root, tree{"a": "3"})
		require.NoError(t, writeIndex(root, dir, command))

		got, err := readTree(dir)
		require.NoError(t, err)
		assert.Equal(t, tree{"a": "2"}, got)
	})

	t.Run("git の外では errRead", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, writeIndex(t.TempDir(), t.TempDir(), command), errRead)
	})
}

func Test_runStage(t *testing.T) {
	t.Parallel()

	for want, files := range map[string]tree{"complete": sample(t, false), "starting": sample(t, true)} {
		t.Run(want+" を1行で出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			require.NoError(t, runStage(commitTree(t, files), command, &out))
			assert.Equal(t, "stage="+want+"\n", out.String())
		})
	}

	t.Run("どの段でもなければ、行を出さずに errStage", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		require.ErrorIs(t, runStage(commitTree(t, without(sample(t, false), identityFile)), command, &out), errStage)
		assert.Empty(t, out.String())
	})
}

func Test_runCompare(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T, after tree) (string, string) {
		t.Helper()

		dir := commitTree(t, sample(t, false))
		base := git(t, dir, "rev-parse", "HEAD")
		_, err := fakeTool(t, after)(dir, "tool", "apply")
		require.NoError(t, err)
		git(t, dir, "add", "-A", "-f")

		return dir, base
	}

	t.Run("index の開始の木を、base の完成の木と照らす", func(t *testing.T) {
		t.Parallel()
		dir, base := setup(t, sample(t, true))
		require.NoError(t, runCompare(dir, base, command, &bytes.Buffer{}))
	})

	t.Run("一覧に無い差は落ちる", func(t *testing.T) {
		t.Parallel()
		dir, base := setup(t, swap(t, sample(t, true), "README.md", "x", "y"))
		require.ErrorIs(t, runCompare(dir, base, command, &bytes.Buffer{}), errDiffers)
	})

	t.Run("作った木を index に載せ忘れれば errStage", func(t *testing.T) {
		t.Parallel()
		dir := commitTree(t, sample(t, false))
		require.ErrorIs(t, runCompare(dir, git(t, dir, "rev-parse", "HEAD"), command, &bytes.Buffer{}), errStage)
	})
}

func Test_loadStage(t *testing.T) {
	t.Parallel()

	t.Run("commit の木を読み、段が違えば errStage、無い commit は errRead", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, false))
		got, err := loadStage(dir, git(t, dir, "rev-parse", "HEAD"), stageComplete, command)
		require.NoError(t, err)
		assert.Equal(t, sample(t, false), got)

		_, err = loadStage(dir, "", stageStarting, command)
		require.ErrorIs(t, err, errStage)
		_, err = loadStage(dir, strings.Repeat("0", 40), stageComplete, command)
		require.ErrorIs(t, err, errRead)
	})
}

func Test_verdict(t *testing.T) {
	t.Parallel()

	t.Run("所見が在れば、全部と件数を出して errDiffers", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, verdict(nil))
		err := verdict([]string{"a", "b"})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, "  - a\n  - b\n合計 2 件")
	})
}

func Test_orNone(t *testing.T) {
	t.Parallel()

	t.Run("空なら無しと出す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "無し", orNone(nil))
		assert.Equal(t, "a, b", orNone([]string{"a", "b"}))
	})
}

func Test_readTree(t *testing.T) {
	t.Parallel()

	t.Run(".git を除き、リンクは指す先を中身にする", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		place(t, dir, tree{"a/b": "1", ".git/c": "2"})
		require.NoError(t, os.Symlink("a/b", filepath.Join(dir, "l")))

		got, err := readTree(dir)
		require.NoError(t, err)
		assert.Equal(t, tree{"a/b": "1", "l": "link:a/b"}, got)
	})

	t.Run("0件と、無いディレクトリは errRead", func(t *testing.T) {
		t.Parallel()
		_, err := readTree(t.TempDir())
		require.ErrorIs(t, err, errRead)
		_, err = readTree(filepath.Join(t.TempDir(), "無い"))
		require.ErrorIs(t, err, errRead)
	})
}

func Test_stage(t *testing.T) {
	t.Parallel()

	allPending := `{"root_decl": {"pending_envs": ["security", "log-archive", "dev", "stg", "prd"]}}`

	for name, c := range map[string]struct {
		change func(tree)
		want   stageKind
		err    error
	}{
		"完成の木": {func(tree) {}, stageComplete, nil},
		"全部を置き、印だけが残る木":      {func(f tree) { f[rootDeclFile] = allPending }, stagePartial, nil},
		"印の無いまま root が欠けた木":  {func(f tree) { delete(f, "env/dev/main.tf") }, "", errStage},
		"root が片方だけ在る木":      {func(f tree) { f[rootDeclFile] = allPending; delete(f, "env/dev/main.tf") }, "", errStage},
		"管理アカウントの root が無い木": {func(f tree) { delete(f, identityFile) }, "", errStage},
		"宣言を読めない木":           {func(f tree) { f[rootDeclFile] = "{" }, "", errStage},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := maps.Clone(sample(t, false))
			c.change(files)

			dir := t.TempDir()
			place(t, dir, files)

			got, _, err := stage(dir)
			require.ErrorIs(t, err, c.err)
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("開始の木は、置いていない env を全部返す", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		place(t, dir, sample(t, true))

		got, envs, err := stage(dir)
		require.NoError(t, err)
		assert.Equal(t, stageStarting, got)
		assert.ElementsMatch(t, members, envs)
	})
}
