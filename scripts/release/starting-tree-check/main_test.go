package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/testenv"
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

	out, err := command(t.Context(), dir, "git", args...)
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

// fakeTool は、go の起動を成功扱いにし、道具の代わりに写しの木を want に置き換える runner を返す。ほかの起動は本物へ渡す。
func fakeTool(t *testing.T, want tree) runner {
	t.Helper()

	return func(dir, name string, args ...string) (string, error) {
		if name == "go" {
			assert.Equal(t, []string{"-C", "scripts", "build", "-o", filepath.Join(filepath.Dir(dir), "tool"), "./release/starting-tree"}, args)

			return "", nil
		}

		if filepath.Base(name) != "tool" {
			return command(t.Context(), dir, name, args...)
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

		id, err := command(t.Context(), dir, "git", "rev-parse", "HEAD^{tree}")
		if err != nil {
			return "", err
		}

		out := maps.Clone(want)
		if src, ok := out[recordFile]; ok {
			out[recordFile] = strings.Replace(src, sampleID, strings.TrimSpace(id), 1)
		}

		place(t, dir, out)

		return "", nil
	}
}

func Test_timeLimit(t *testing.T) {
	t.Parallel()

	t.Run("make を起動する sh だけが、長い上限を持つ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, makeTimeout, timeLimit("sh"))
		assert.Equal(t, cmdTimeout, timeLimit("git"))
	})
}

func Test_inGroup(t *testing.T) {
	t.Parallel()

	t.Run("上限が来たら、子が起動したものも止まり、出力を待ち続けない", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		cmd := exec.CommandContext(ctx, "sh", "-c", "(sleep 30; echo alive) & echo ready; wait")
		inGroup(cmd)

		out, err := cmd.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, cmd.Start())

		var word string
		_, err = fmt.Fscanln(out, &word)
		require.NoError(t, err)
		require.Equal(t, "ready", word)

		cancel()

		// 出力の口は、孫まで止まったときにだけ閉じる。
		rest, err := io.ReadAll(out)
		require.NoError(t, err)
		assert.Empty(t, string(rest))
		require.Error(t, cmd.Wait())
		assert.Positive(t, cmd.WaitDelay)
	})
}

func Test_under(t *testing.T) {
	t.Parallel()

	t.Run("割り込みの後は、次の起動を始めずに失敗する", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		exe := under(ctx)
		_, err := exe(t.TempDir(), "git", "version")
		require.NoError(t, err)

		cancel()

		_, err = exe(t.TempDir(), "git", "version")
		require.ErrorIs(t, err, context.Canceled)
	})
}

func Test_command(t *testing.T) {
	t.Parallel()

	t.Run("失敗したら標準エラーを添える", func(t *testing.T) {
		t.Parallel()
		_, err := command(t.Context(), t.TempDir(), "git", "rev-parse", "--verify", "無い")
		require.ErrorContains(t, err, "fatal")
		_, err = command(t.Context(), t.TempDir(), "無いプログラム")
		require.Error(t, err)
	})
}

func Test_placeable(t *testing.T) {
	t.Parallel()

	t.Run("メンバーの env と、2つの commit の全桁が揃ったときだけ", func(t *testing.T) {
		t.Parallel()
		assert.True(t, placeable("dev", oldHash, newHash, ""))
		assert.False(t, placeable("admin", oldHash, newHash, ""))
		assert.False(t, placeable("dev", "HEAD", newHash, ""))
		assert.False(t, placeable("dev", oldHash, "", ""))
		assert.False(t, placeable("dev", oldHash, newHash, "x"))
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		nil, {"x"}, {"compare"}, {"compare", "-base", "HEAD"}, {"check", "-base", "b"}, {"stage", "-base", "b"}, {"check", "b"}, {"check", "-z"},
		{"chain", "-base", "b"}, {"chain", "-event", "e"}, {"chain", "-env", "dev"}, {"check", "-rows", "{}"},
	} {
		t.Run("引数 "+strings.Join(args, " ")+" は使い方を返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(args, ".", nil, &bytes.Buffer{}), errUsage)
		})
	}

	t.Run("chain へ、行の出力を渡して振り分ける", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, run([]string{"chain", "-rows", "{}"}, ".", nil, &bytes.Buffer{}), errRows)
	})

	t.Run("check と compare へ振り分ける", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, false))

		var out bytes.Buffer
		require.NoError(t, run([]string{"check"}, dir, fakeTool(t, sample(t, true)), &out))
		assert.Contains(t, out.String(), "完成の木から開始の木を作り")
		require.ErrorIs(t, run([]string{"compare", "-base", git(t, dir, "rev-parse", "HEAD")}, dir, under(t.Context()), &out), errStage)
		require.ErrorIs(t, run([]string{"check", "-base", strings.Repeat("0", 40)}, dir, under(t.Context()), &out), errRead, "前の木を読む")
	})
}

// failingAt は、道具を建てる go か、建てた道具（tool）のどちらかで err を返す実行です。tool で落とすときは、go は何もせずに成功する。
func failingAt(t *testing.T, at string, err error) func(string, string, ...string) (string, error) {
	t.Helper()

	return func(dir, name string, args ...string) (string, error) {
		switch filepath.Base(name) {
		case at:
			return "", err
		case "go":
			return "", nil
		default:
			return command(t.Context(), dir, name, args...)
		}
	}
}

func Test_runCheck(t *testing.T) {
	t.Parallel()

	t.Run("道具が外し過ぎた木は、名指して落ち、元の木は変わらない", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, false))
		err := runCheck(dir, "", fakeTool(t, without(sample(t, true), "README.md")), &bytes.Buffer{})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, "README.md")
		assert.Empty(t, git(t, dir, "status", "--porcelain"))
	})

	t.Run("道具が、元の木と違う hash を記録すれば落ちる", func(t *testing.T) {
		t.Parallel()

		other := swap(t, sample(t, true), recordFile, sampleID, strings.Repeat("a", 40))
		err := runCheck(commitTree(t, sample(t, false)), "", fakeTool(t, other), &bytes.Buffer{})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, recordFile)
	})

	t.Run("道具が何もしなければ落ちる", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runCheck(commitTree(t, sample(t, false)), "", fakeTool(t, sample(t, false)), &bytes.Buffer{}), errDiffers)
	})

	t.Run("道具を建てられなければ、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		err := runCheck(commitTree(t, sample(t, false)), "", failingAt(t, "go", boom), &bytes.Buffer{})
		require.ErrorIs(t, err, boom)
	})

	t.Run("道具が落ちれば、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("boom")
		err := runCheck(commitTree(t, sample(t, false)), "", failingAt(t, "tool", boom), &bytes.Buffer{})
		require.ErrorIs(t, err, boom)
	})

	t.Run("environments.json にだけメンバーの行を足した開始の木は、名指して落ちる", func(t *testing.T) {
		t.Parallel()

		files := swap(t, sample(t, true), environmentsFile, "[", `[{"name": "security-plan"},`)
		err := runCheck(commitTree(t, files), "", under(t.Context()), &bytes.Buffer{})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, "security-plan")
	})

	t.Run("段の組が欠けた途中の木は、足りないものを名指して落ちる", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		files := swap(t, withRow(t, `{"branch": "security", "env": "security", "bringing_up": true}`), environmentsFile, "[", `[{"name": "security-plan"},`)
		err := runCheck(commitTree(t, files), "", under(t.Context()), &out)
		require.ErrorIs(t, err, errDiffers)
		require.ErrorContains(t, err, "security: 段2 の組のうち、environment security-apply がありません")
		assert.Empty(t, out.String())
	})

	t.Run("開始の木は、道具を起動せずに一覧だけを見る", func(t *testing.T) {
		t.Parallel()

		noTool := func(dir, name string, args ...string) (string, error) {
			assert.Equal(t, "git", name)

			return command(t.Context(), dir, name, args...)
		}

		require.NoError(t, runCheck(commitTree(t, sample(t, true)), "", noTool, &bytes.Buffer{}))

		broken := swap(t, sample(t, true), makeFile, " plan.finops", "")
		require.ErrorIs(t, runCheck(commitTree(t, broken), "", noTool, &bytes.Buffer{}), errDiffers)
	})

	t.Run("台帳を鍵の確認前へ戻した完成の木は、道具を起動せずに通す", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		require.NoError(t, runCheck(commitTree(t, recovering(t)), "", failingAt(t, "go", errors.New("boom")), &out))
		assert.Contains(t, out.String(), "開始の木は作っていません")
	})

	t.Run("途中の木は、env ごとの段と、中身を見ていないことを出して通す", func(t *testing.T) {
		t.Parallel()

		files := realTree(t)
		if stages, _ := memberFindings(files); !slices.Contains(stages, "log-archive: 立ち上げを終えた") {
			t.Skip("log-archive を置き終えていない木")
		}

		files[recordFile] = sampleRecord

		var out bytes.Buffer
		require.NoError(t, runCheck(commitTree(t, files), "", under(t.Context()), &out))
		assert.Contains(t, out.String(), "中身は見ていません")
		assert.Contains(t, out.String(), "log-archive: 立ち上げを終えた")
	})

	t.Run("作業ツリーではなく index の木を読む", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, true))
		place(t, dir, tree{makeFile: "書きかけ\n"})
		require.NoError(t, runCheck(dir, "", under(t.Context()), &bytes.Buffer{}))
	})

	t.Run("git の外では errRead", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runCheck(t.TempDir(), "", under(t.Context()), &bytes.Buffer{}), errRead)
	})

	t.Run("前後で差が無くても、残るべき context が元から違えば落ちる", func(t *testing.T) {
		t.Parallel()
		bad := func(starting bool) tree {
			return swap(t, sample(t, starting), checksFile, "plan-admin-workload", "plan-other")
		}
		err := runCheck(commitTree(t, bad(false)), "", fakeTool(t, bad(true)), &bytes.Buffer{})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, "plan-admin-workload がありません")
	})

	t.Run("段を決められない木は、道具を起動せずに errStage", func(t *testing.T) {
		t.Parallel()
		err := runCheck(commitTree(t, without(sample(t, false), identityFile)), "", under(t.Context()), &bytes.Buffer{})
		require.ErrorIs(t, err, errStage)
	})

	t.Run("写しが空か、道具が全部を消せば errRead", func(t *testing.T) {
		t.Parallel()
		empty := func(string, string, ...string) (string, error) { return "", nil }
		require.ErrorIs(t, runCheck(t.TempDir(), "", empty, &bytes.Buffer{}), errRead)
		require.ErrorIs(t, runCheck(commitTree(t, sample(t, false)), "", fakeTool(t, tree{}), &bytes.Buffer{}), errRead)
	})

	for _, step := range []string{"init", "add", "commit"} {
		t.Run("写しの git "+step+" が落ちれば、道具を起動せずに errRead", func(t *testing.T) {
			t.Parallel()

			boom := errors.New("boom")
			dir := commitTree(t, sample(t, false))
			err := runCheck(dir, "", func(at, name string, args ...string) (string, error) {
				assert.Equal(t, "git", name)

				if at != dir && slices.Contains(args, step) {
					return "", boom
				}

				return command(t.Context(), at, name, args...)
			}, &bytes.Buffer{})
			require.ErrorIs(t, err, errRead)
			require.ErrorIs(t, err, boom)
		})
	}
}

func Test_checkMove(t *testing.T) {
	t.Parallel()

	starting := commitTree(t, sample(t, true))
	base := git(t, starting, "rev-parse", "HEAD")

	broken := commitTree(t, without(sample(t, true), identityFile))
	torn := commitTree(t, swap(t, withRow(t, `{"branch": "security", "env": "security", "bringing_up": true}`), environmentsFile, "[", `[{"name": "security-plan"},`))
	mixed := commitTree(t, swap(t, sample(t, true), "env/admin/main.tf", "module \"finops\"", "module \"b\" {\n  source = \"../../usecases/account-baseline\"\n}\n\nmodule \"finops\""))

	for name, c := range map[string]struct {
		dir, base string
		after     auditState
		kind      stageKind
		want      error
		says      string
	}{
		"前の木を渡さなければ飛ばし、それを述べる": {starting, "", auditState{}, stagePartial, nil, "渡されていない"},
		"同じ段なら通る":                    {starting, base, auditState{ledger: ledgerUnplaced}, stagePartial, nil, ""},
		"段を飛ばせば落ちる":                  {starting, base, auditState{step: auditConfig, ledger: ledgerUnplaced}, stagePartial, errDiffers, ""},
		"読めない commit は誤り":            {starting, strings.Repeat("0", 40), auditState{}, stagePartial, errRead, ""},
		"前の木がどの段でもなければ飛ばし、述べる":       {broken, git(t, broken, "rev-parse", "HEAD"), auditState{}, stagePartial, nil, "どの段の木でもない"},
		"前の木の env がどの段でもなければ飛ばし、述べる": {torn, git(t, torn, "rev-parse", "HEAD"), auditState{}, stagePartial, nil, "どの段の形でもない"},
		"前の木の配線がどの形でもなければ飛ばし、述べる":    {mixed, git(t, mixed, "rev-parse", "HEAD"), auditState{}, stagePartial, nil, "どの段の形でもない"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			require.ErrorIs(t, checkMove(c.dir, c.base, sampleRecord, c.after, c.kind, under(t.Context()), &out), c.want)
			assert.Contains(t, out.String(), c.says)
		})
	}

	t.Run("前の木の段を決められなくても、記録の書き換えは落とす", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		require.ErrorIs(t, checkMove(torn, git(t, torn, "rev-parse", "HEAD"), strings.Replace(sampleRecord, sampleID, strings.Repeat("a", 40), 1), auditState{}, stagePartial, under(t.Context()), &out), errDiffers)
		assert.Contains(t, out.String(), "どの段の形でもない")
	})
}

func Test_stagesOf(t *testing.T) {
	t.Parallel()

	stages, bad := stagesOf(sample(t, false), stageComplete)
	assert.Empty(t, stages)
	assert.Empty(t, bad)

	stages, _ = stagesOf(sample(t, true), stageStarting)
	assert.Len(t, stages, len(members))
}

func Test_loadTree(t *testing.T) {
	t.Parallel()

	dir := commitTree(t, sample(t, true))
	got, kind, err := loadTree(dir, git(t, dir, "rev-parse", "HEAD"), under(t.Context()))
	require.NoError(t, err)
	assert.Equal(t, stageStarting, kind)
	assert.Equal(t, sample(t, true), got)

	_, _, err = loadTree(dir, strings.Repeat("0", 40), under(t.Context()))
	require.ErrorIs(t, err, errRead)
}

func Test_writeCommit(t *testing.T) {
	t.Parallel()

	root, work := commitTree(t, tree{"a": "1"}), t.TempDir()
	require.NoError(t, os.Symlink("a", filepath.Join(root, "link")))
	git(t, root, "add", "link")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "commit", "-q", "-m", "link")
	place(t, root, tree{"a": "2"})
	git(t, root, "add", "a")

	before := git(t, root, "write-tree")
	require.NoError(t, writeCommit(root, git(t, root, "rev-parse", "HEAD"), filepath.Join(work, "index"), filepath.Join(work, "tree"), under(t.Context())))
	assert.Equal(t, before, git(t, root, "write-tree"), "root の index を変えない")

	got, err := readTree(filepath.Join(work, "tree"))
	require.NoError(t, err)
	assert.Equal(t, tree{"a": "1", "link": "link:a"}, got, "リンクの在る commit も読む")

	require.ErrorIs(t, writeCommit(root, strings.Repeat("0", 40), filepath.Join(work, "none"), filepath.Join(work, "x"), under(t.Context())), errRead)
}

func Test_writeIndex(t *testing.T) {
	t.Parallel()

	t.Run("commit していなくても、index に載せた中身を書き出す", func(t *testing.T) {
		t.Parallel()

		root, dir := commitTree(t, tree{"a": "1"}), t.TempDir()
		place(t, root, tree{"a": "2"})
		git(t, root, "add", "a")
		place(t, root, tree{"a": "3"})
		require.NoError(t, writeIndex(root, dir, under(t.Context())))

		got, err := readTree(dir)
		require.NoError(t, err)
		assert.Equal(t, tree{"a": "2"}, got)
	})

	t.Run("git の外では errRead", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, writeIndex(t.TempDir(), t.TempDir(), under(t.Context())), errRead)
	})
}

// recovering は、運用の台帳を鍵の確認前へ戻した完成の木です。
func recovering(t *testing.T) tree {
	t.Helper()

	files := sample(t, false)
	files[registryFile] = strings.ReplaceAll(files[registryFile], "DeniedAlways", "DeniedAfterStage2")

	for f, src := range files {
		files[f] = strings.ReplaceAll(src, "ops_ledger_key_lookup = true", "ops_ledger_key_lookup = false")
	}

	return files
}

func Test_runStage(t *testing.T) {
	t.Parallel()

	for want, files := range map[string]tree{"recovering": recovering(t), "complete": sample(t, false), "starting": sample(t, true), "partial": withRow(t, `{"branch": "security", "env": "security", "bringing_up": true}`)} {
		t.Run(want+" を1行で出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			require.NoError(t, run([]string{"stage"}, commitTree(t, files), under(t.Context()), &out))
			assert.Equal(t, "stage="+want+"\n", out.String())
		})
	}

	t.Run("どの段でもなければ、行を出さずに errStage", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		require.ErrorIs(t, runStage(commitTree(t, without(sample(t, false), identityFile)), under(t.Context()), &out), errStage)
		assert.Empty(t, out.String())
	})

	t.Run("index を書き出せなければ、行を出さずに errRead", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		require.ErrorIs(t, runStage(t.TempDir(), under(t.Context()), &out), errRead)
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
		require.NoError(t, runCompare(dir, base, under(t.Context()), &bytes.Buffer{}))
	})

	t.Run("HEAD ではなく base の tree の hash と照らす", func(t *testing.T) {
		t.Parallel()

		dir, base := setup(t, sample(t, true))
		git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "commit", "-q", "-m", "開始の木")
		require.NotEqual(t, base, git(t, dir, "rev-parse", "HEAD"))
		require.NoError(t, runCompare(dir, base, under(t.Context()), &bytes.Buffer{}))
	})

	t.Run("一覧に無い差は落ちる", func(t *testing.T) {
		t.Parallel()
		dir, base := setup(t, swap(t, sample(t, true), "README.md", "x", "y"))
		require.ErrorIs(t, runCompare(dir, base, under(t.Context()), &bytes.Buffer{}), errDiffers)
	})

	t.Run("記録が base の木と違えば落ちる", func(t *testing.T) {
		t.Parallel()
		dir, base := setup(t, swap(t, sample(t, true), recordFile, sampleID, strings.Repeat("a", 40)))
		err := runCompare(dir, base, under(t.Context()), &bytes.Buffer{})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, recordFile)
	})

	t.Run("前後で差が無くても、残るべき Policy が元から無ければ落ちる", func(t *testing.T) {
		t.Parallel()

		gone := func(starting bool) tree { return swap(t, sample(t, starting), makeFile, " plan.finops", "") }
		dir := commitTree(t, gone(false))
		base := git(t, dir, "rev-parse", "HEAD")
		_, err := fakeTool(t, gone(true))(dir, "tool", "apply")
		require.NoError(t, err)
		git(t, dir, "add", "-A", "-f")

		err = runCompare(dir, base, under(t.Context()), &bytes.Buffer{})
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, "plan.finops がありません")
	})

	t.Run("作った木を index に載せ忘れれば errStage", func(t *testing.T) {
		t.Parallel()
		dir := commitTree(t, sample(t, false))
		require.ErrorIs(t, runCompare(dir, git(t, dir, "rev-parse", "HEAD"), under(t.Context()), &bytes.Buffer{}), errStage)
	})

	t.Run("base を読めなければ errRead", func(t *testing.T) {
		t.Parallel()
		dir := commitTree(t, sample(t, true))
		require.ErrorIs(t, runCompare(dir, strings.Repeat("0", 40), under(t.Context()), &bytes.Buffer{}), errRead)
	})
}

func Test_treeID(t *testing.T) {
	t.Parallel()

	t.Run("commit の tree の hash を返し、読めなければ errRead", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, tree{"a": "1"})
		got, err := treeID(dir, "HEAD", under(t.Context()))
		require.NoError(t, err)
		assert.Equal(t, git(t, dir, "write-tree"), got)

		_, err = treeID(dir, strings.Repeat("0", 40), under(t.Context()))
		require.ErrorIs(t, err, errRead)
		_, err = treeID(dir, "HEAD", func(string, string, ...string) (string, error) { return "x", nil })
		require.ErrorIs(t, err, errRead)
	})
}

func Test_hasRecord(t *testing.T) {
	t.Parallel()

	t.Run("通常のファイルだけを記録と認める", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		got, err := hasRecord(dir)
		require.NoError(t, err)
		assert.False(t, got)

		place(t, dir, tree{recordFile: sampleRecord})
		got, err = hasRecord(dir)
		require.NoError(t, err)
		assert.True(t, got)

		link := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(link, ".github"), 0o750))
		require.NoError(t, os.Symlink("record", filepath.Join(link, recordFile)))
		_, err = hasRecord(link)
		require.ErrorIs(t, err, errStage)

		place(t, link, tree{".github/record": sampleRecord})
		_, err = hasRecord(link)
		require.ErrorIs(t, err, errStage)
	})

	t.Run("hash を1つだけ名指す形でない記録は errStage", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		place(t, dir, tree{recordFile: "{}"})
		_, err := hasRecord(dir)
		require.ErrorIs(t, err, errStage)
	})
}

func Test_loadStage(t *testing.T) {
	t.Parallel()

	t.Run("commit の木を読み、段が違えば errStage、無い commit は errRead", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, false))
		got, err := loadStage(dir, git(t, dir, "rev-parse", "HEAD"), stageComplete, under(t.Context()))
		require.NoError(t, err)
		assert.Equal(t, sample(t, false), got)

		_, err = loadStage(dir, "", stageStarting, under(t.Context()))
		require.ErrorIs(t, err, errStage)
		_, err = loadStage(dir, strings.Repeat("0", 40), stageComplete, under(t.Context()))
		require.ErrorIs(t, err, errRead)
	})

	t.Run("commit の木を書き出せなければ errRead", func(t *testing.T) {
		t.Parallel()
		_, err := loadStage(t.TempDir(), "c", stageComplete, func(string, string, ...string) (string, error) { return "", os.ErrPermission })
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

	for name, locked := range map[string]string{"ファイル": "b", "ディレクトリ": "d"} {
		t.Run("読めない"+name+"が1つでも在れば errRead", func(t *testing.T) {
			t.Parallel()
			testenv.RequireNonRoot(t, "root は権限の無いものも読める")

			dir := t.TempDir()
			place(t, dir, tree{"a": "1", "b": "2", "d/c": "3"})

			p := filepath.Join(dir, locked)
			require.NoError(t, os.Chmod(p, 0))
			t.Cleanup(func() { _ = os.Chmod(p, 0o700) }) //nolint:gosec // 片付けられるように戻す

			_, err := readTree(dir)
			require.ErrorIs(t, err, errRead)
		})
	}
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
		"全部を置き、印と記録が残る木":          {func(f tree) { f[rootDeclFile] = allPending; f[recordFile] = sampleRecord }, stagePartial, nil},
		"全部を置き、記録だけが残る木":          {func(f tree) { f[recordFile] = sampleRecord }, stagePartial, nil},
		"印が残るのに記録が無い木":            {func(f tree) { f[rootDeclFile] = allPending }, "", errStage},
		"env を足し終え、壊れた記録が残る木":     {func(f tree) { f[recordFile] = "{}" }, "", errStage},
		"記録が通常のファイルでない木":          {func(f tree) { f[recordFile+"/x"] = "" }, "", errStage},
		"印の無いまま root が欠けた木":       {func(f tree) { delete(f, "env/dev/main.tf") }, "", errStage},
		"root が片方だけ在る木":           {func(f tree) { f[rootDeclFile] = allPending; delete(f, "env/dev/main.tf") }, "", errStage},
		"管理アカウントの root が無い木":      {func(f tree) { delete(f, identityFile) }, "", errStage},
		"宣言を読めない木":                {func(f tree) { f[rootDeclFile] = "{" }, "", errStage},
		"root の .tf が通常のファイルでない木": {func(f tree) { delete(f, identityFile); f[identityFile+"/x"] = "" }, "", errStage},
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

	t.Run("記録の無い開始の木は errStage", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		place(t, dir, without(sample(t, true), recordFile))
		_, _, err := stage(dir)
		require.ErrorIs(t, err, errStage)
	})

	t.Run("最後のメンバーの identity root だけが欠けても errStage", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		place(t, dir, without(sample(t, false), "env/prd/identity/main.tf"))
		_, _, err := stage(dir)
		require.ErrorIs(t, err, errStage)
	})
}

// withRow は、開始の木の branches.json に行を足した木を返す。
func withRow(t *testing.T, rows ...string) tree {
	t.Helper()

	out := sample(t, true)
	for _, row := range rows {
		out = swap(t, out, branchesFile, `"deploy": [`, `"deploy": [`+row+`,`)
	}

	return out
}

func Test_stage_bringingUp(t *testing.T) {
	t.Parallel()

	const security = `{"branch": "security", "env": "security", "bringing_up": true}`

	for name, c := range map[string]struct {
		files tree
		want  stageKind
		err   error
	}{
		"印の在る行が1つ在れば、root がまだ無くても途中の木":  {withRow(t, security), stagePartial, nil},
		"印が在っても、完成の木の記録が無ければ落ちる":        {without(withRow(t, security), recordFile), "", errStage},
		"印の無いメンバーの行が在って root が無ければ落ちる":  {withRow(t, `{"branch": "security", "env": "security"}`), "", errStage},
		"印の在る行のほかに、印も root も無い行が在れば落ちる": {withRow(t, security, `{"branch": "develop", "env": "dev"}`), "", errStage},
		"印が false なら落ちる":                {withRow(t, `{"branch": "security", "env": "security", "bringing_up": false}`), "", errStage},
		"印が文字列の true なら落ちる":             {withRow(t, `{"branch": "security", "env": "security", "bringing_up": "true"}`), "", errStage},
		"印の鍵の大文字小文字が違えば落ちる":             {withRow(t, `{"branch": "security", "env": "security", "Bringing_Up": true}`), "", errStage},
		"印が2つ在れば落ちる":                    {withRow(t, security, `{"branch": "develop", "env": "dev", "bringing_up": true}`), "", errStage},
		"admin の行に在れば落ちる":               {swap(t, sample(t, true), branchesFile, `"env": "admin"`, `"env": "admin", "bringing_up": true`), "", errStage},
		"完成の木でも、admin の行に在れば落ちる":        {swap(t, sample(t, false), branchesFile, `"env": "admin"`, `"env": "admin", "bringing_up": true`), "", errStage},
		"完成の木に、最後の env の印が残っていても完成の木":   {swap(t, sample(t, false), branchesFile, `"env": "prd"`, `"env": "prd", "bringing_up": true`), stageComplete, nil},
		"env の無い行が在れば落ちる":               {withRow(t, `{"branch": "x"}`), "", errStage},
		"branches.json が無ければ落ちる":        {without(sample(t, true), branchesFile), "", errStage},
		"branches.json を読めなければ落ちる":      {swap(t, sample(t, true), branchesFile, "{", ""), "", errStage},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			place(t, dir, c.files)

			got, _, err := stage(dir)
			require.ErrorIs(t, err, c.err)
			assert.Equal(t, c.want, got)
		})
	}
}

func Test_bringingUp(t *testing.T) {
	t.Parallel()

	t.Run("印の在る行の env を返し、無ければ空を返す", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		place(t, dir, withRow(t, `{"branch": "develop", "env": "dev", "bringing_up": true}`))

		got, err := bringingUp(dir, members)
		require.NoError(t, err)
		assert.Equal(t, "dev", got)

		dir = t.TempDir()
		place(t, dir, sample(t, true))

		got, err = bringingUp(dir, members)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("同じ鍵が1つの行に2つ在れば errStage", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		place(t, dir, withRow(t, `{"branch": "develop", "env": "dev", "bringing_up": false, "bringing_up": true}`))
		_, err := bringingUp(dir, nil)
		require.ErrorIs(t, err, errStage)
		assert.ErrorContains(t, err, "bringing_up")
	})
}

func Test_rowOf(t *testing.T) {
	t.Parallel()

	t.Run("鍵ごとの値を、入れ子のまま返す", func(t *testing.T) {
		t.Parallel()
		got, err := rowOf([]byte(`{"a": {"b": 1}, "c": true}`))
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.JSONEq(t, `{"b": 1}`, string(got["a"]))
	})

	for name, src := range map[string]string{"object でない": `[1]`, "同じ鍵が2つ在る": `{"a": 1, "\u0061": 2}`} {
		t.Run(name+"なら errStage", func(t *testing.T) {
			t.Parallel()
			_, err := rowOf([]byte(src))
			require.ErrorIs(t, err, errStage)
		})
	}
}
