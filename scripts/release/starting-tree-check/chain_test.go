package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chainMake は、開始の木を作る make と道具、bootstrap の間の値を入れる make を真似る runner を返します。ほかの make は、失敗か、何もしない成功です。
func chainMake(t *testing.T, fail string) runner {
	t.Helper()

	starting := chainSample(t, true)

	// 道具は、所有者のファイルを変えない。
	tool := func(dir, name string, args ...string) (string, error) {
		files := starting

		if filepath.Base(name) == "tool" {
			src, err := os.ReadFile(filepath.Join(dir, ownersFile))
			if err != nil {
				return "", err
			}

			files = maps.Clone(starting)
			files[ownersFile] = string(src)
		}

		return fakeTool(t, files)(dir, name, args...)
	}

	return func(dir, name string, args ...string) (string, error) {
		if name != "sh" {
			return tool(dir, name, args...)
		}

		switch target := args[slices.Index(args, "make")+1]; target {
		case fail:
			return "", errRead
		case "starting-tree-placed":
			return tool(dir, "tool", "apply")
		case "starting-tree-bring-up-values":
			return "", bringUp(dir)
		default:
			return "", nil
		}
	}
}

func bringUp(dir string) error {
	for f, swap := range map[string]*strings.Replacer{
		identityFile:   strings.NewReplacer("user_name = null", `user_name = "x"`, "enabled = true", "enabled = false"),
		policyDeclFile: strings.NewReplacer(`user_name": null`, `user_name": "x"`),
	} {
		if err := rewriteFile(filepath.Join(dir, f), swap.Replace); err != nil {
			return err
		}
	}

	return nil
}

func Test_runChain(t *testing.T) {
	t.Parallel()

	steps := chainSteps()[:8]
	unused := func(string, string, ...string) (string, error) {
		t.Error("起動してはならない")

		return "", nil
	}

	t.Run("変更が0件なら、成功で終わらない", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runChain(t.TempDir(), "", nil, unused, io.Discard), errChain)
	})

	t.Run("行の出力が欠けていれば、何も作らずに errRows", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runChain(t.TempDir(), "{}", steps, unused, io.Discard), errRows)
	})

	t.Run("変更を1つずつ重ね、最後の木が完成の木に戻らなければ、違うファイルを名指して落ち、元の木は変わらない", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, chainSample(t, false))
		out := &bytes.Buffer{}
		err := runChain(dir, "", steps, chainMake(t, ""), out)
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, vaultMain)

		for _, s := range steps {
			assert.Contains(t, out.String(), "✅ "+s.String()+"\n")
		}

		assert.Empty(t, git(t, dir, "status", "--porcelain"))
		assert.Equal(t, "1", git(t, dir, "rev-list", "--count", "HEAD"))
	})

	t.Run("途中の道具が落ちれば、その変更を名指して止まる", func(t *testing.T) {
		t.Parallel()

		out := &bytes.Buffer{}
		err := runChain(commitTree(t, chainSample(t, false)), "", steps, chainMake(t, "starting-tree-regenerate"), out)
		require.ErrorIs(t, err, errChain)
		require.ErrorIs(t, err, errRead)
		assert.ErrorContains(t, err, "6 番目の変更（admin: "+opApprovers+"）")
		assert.NotContains(t, out.String(), opApprovers)
	})

	for name, tc := range map[string]struct {
		steps []chainStep
		at    string
	}{
		"段を1つ飛ばした": {[]chainStep{steps[0], steps[2]}, "2 番目の変更（admin: " + opNotes + "）"},
		"順を入れ替えた":  {[]chainStep{steps[1], steps[0]}, "2 番目の変更（admin: " + opOwners + "）"},
	} {
		t.Run(name+"列は、その変更を名指して、状態の違いで落ちる", func(t *testing.T) {
			t.Parallel()

			err := runChain(commitTree(t, chainSample(t, false)), "", tc.steps, chainMake(t, ""), io.Discard)
			require.ErrorIs(t, err, errDiffers)
			assert.ErrorContains(t, err, tc.at)
			assert.ErrorContains(t, err, "木の状態が違います")
		})
	}

	t.Run("完成でない木からは始めない", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runChain(commitTree(t, chainSample(t, true)), "", steps, chainMake(t, ""), io.Discard), errStage)
	})
}

// opened は、files を commit したリポジトリの写しを開いた chain です。
func opened(t *testing.T, files tree) *chain {
	t.Helper()

	work := t.TempDir()
	c := &chain{dir: filepath.Join(work, "tree"), side: filepath.Join(work, "side"), exe: chainMake(t, ""), w: io.Discard, tips: map[string][2]string{}}
	require.NoError(t, c.open(commitTree(t, files)))

	c.complete = c.base

	return c
}

func commitOn(t *testing.T, c *chain, files tree) string {
	t.Helper()

	place(t, c.dir, files)
	git(t, c.dir, "add", "-A")
	git(t, c.dir, "commit", "-q", "-m", "x")

	return git(t, c.dir, "rev-parse", "HEAD")
}

func Test_chain_open(t *testing.T) {
	t.Parallel()

	t.Run("元の HEAD から線を切り、値を読む", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		assert.Equal(t, chainLine, git(t, c.dir, "branch", "--show-current"))
		assert.Equal(t, git(t, c.dir, "rev-parse", "HEAD"), c.base)
		assert.Equal(t, "source-repo", c.origin.owner[2])
		assert.DirExists(t, c.side)
		assert.Equal(t, "/dev/null", git(t, c.dir, "config", "--local", "core.hooksPath"))
	})

	t.Run("git の外では errChain", func(t *testing.T) {
		t.Parallel()

		work := t.TempDir()
		c := &chain{dir: filepath.Join(work, "tree"), side: filepath.Join(work, "side"), exe: under(t.Context())}
		require.ErrorIs(t, c.open(t.TempDir()), errChain)
	})
}

func Test_chain_git(t *testing.T) {
	t.Parallel()

	t.Run("終わりの改行を外し、失敗は errChain", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		got, err := c.git("rev-parse", "HEAD")
		require.NoError(t, err)
		assert.Equal(t, c.base, got)

		_, err = c.git("rev-parse", "--verify", "none")
		require.ErrorIs(t, err, errChain)
	})
}

func Test_chain_make(t *testing.T) {
	t.Parallel()

	t.Run("外側の make の指定と、照らす木の位置を継がせない", func(t *testing.T) {
		t.Parallel()

		var got []string

		c := &chain{dir: "d", exe: func(dir, name string, args ...string) (string, error) {
			got = append([]string{dir, name}, args...)

			return "", nil
		}}
		require.NoError(t, c.make("x", "A=1"))
		assert.Equal(t, []string{
			"d", "sh", "-c", `exec "$@" >&2`, "sh", "env", "-u", "MAKEFLAGS", "-u", "MFLAGS", "-u", "MAKELEVEL", "make", "x", "A=1",
			"RUNNER_MODE=host", "TF_BASE=.", "RT_BASE=.", "RO_BASE=.", "IC_BASE=.",
		}, got)
	})

	t.Run("失敗は errChain", func(t *testing.T) {
		t.Parallel()

		c := &chain{exe: chainMake(t, "x")}
		require.ErrorIs(t, c.make("x"), errChain)
	})
}

func Test_chain_add(t *testing.T) {
	t.Parallel()

	t.Run("変更を merge commit で入れ、前後の線の先端を覚える", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		s := chainSteps()[0]
		require.NoError(t, c.add(s, wantState(chainSteps(), 0)))

		head := git(t, c.dir, "rev-parse", "HEAD")
		assert.Equal(t, [2]string{c.base, head}, c.tips[s.String()])
		assert.Equal(t, head, c.complete)
		assert.Equal(t, c.base, git(t, c.dir, "rev-parse", "HEAD^1"))
		assert.NotEmpty(t, git(t, c.dir, "rev-parse", "--verify", "HEAD^2"))
	})

	t.Run("merge commit の第1親が、直前の線の先端でなければ落ちる", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		inner := c.exe
		c.exe = func(dir, name string, args ...string) (string, error) {
			if slices.Equal(args, []string{"rev-parse", "HEAD", "HEAD^1"}) {
				args = []string{"rev-parse", "HEAD", "HEAD^2"}
			}

			return inner(dir, name, args...)
		}
		err := c.add(chainSteps()[0], wantState(chainSteps(), 0))
		require.ErrorIs(t, err, errChain)
		assert.ErrorContains(t, err, "第1親")
	})

	t.Run("何も変わらない変更は落ちる", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		require.ErrorIs(t, c.add(chainStep{env: "dev", op: stageOp(1)}, ""), errChain)
	})
}

func Test_chain_verify(t *testing.T) {
	t.Parallel()

	first := chainSteps()[0]
	want := wantState(chainSteps(), 0)
	owners := tree{ownersFile: "docs/ " + chainOwner + "\n"}

	t.Run("許したファイルと状態の変更を通す", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		commitOn(t, c, owners)
		require.NoError(t, c.verify(first, c.base, want))
	})

	for name, tc := range map[string]struct {
		files  tree
		want   string
		reason string
	}{
		"一覧の外のファイルが変わった": {tree{ownersFile: "x\n", "README.md": "y\n"}, want, "変えてよいものの外です: M README.md"},
		"状態が違う": {owners, "x", "木の状態が違います"},
	} {
		t.Run(name+"木は落ちる", func(t *testing.T) {
			t.Parallel()

			c := opened(t, chainSample(t, false))
			commitOn(t, c, tc.files)

			err := c.verify(first, c.base, tc.want)
			require.ErrorIs(t, err, errDiffers)
			assert.ErrorContains(t, err, tc.reason)
		})
	}

	t.Run("値を替えた後に、元の値が残る木は落ちる", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		c.tips["admin: "+opValues] = [2]string{}

		commitOn(t, c, owners)

		err := c.verify(first, c.base, want)
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, identityFile+" に、元の完成の木の値が在ります: source-repo")
	})

	t.Run("Slack の宛先を替えた後に、元の宛先へ戻った木は落ちる", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		c.tips["admin: "+opSlack] = [2]string{}

		commitOn(t, c, owners)

		err := c.verify(first, c.base, want)
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, adminMainFile+" の Slack の宛先が")
	})

	for name, tc := range map[string]struct{ diff, reason string }{
		"0件":     {"", "git の差分が0件です"},
		"読めない行の": {raw("100644", "100644", "M", ownersFile) + "x\n", "git の差分の行を読めません"},
	} {
		t.Run(name+"差分は、飛ばさずに落ちる", func(t *testing.T) {
			t.Parallel()

			c := opened(t, chainSample(t, false))
			commitOn(t, c, owners)

			inner := c.exe
			c.exe = func(dir, name string, args ...string) (string, error) {
				if slices.Contains(args, "diff-tree") {
					return tc.diff, nil
				}

				return inner(dir, name, args...)
			}

			err := c.verify(first, c.base, want)
			require.ErrorIs(t, err, errDiffers)
			assert.ErrorContains(t, err, tc.reason)
		})
	}

	for op, reason := range map[string]error{opStart: errStage, stageOp(3): errRead} {
		t.Run(op+"の後は、完成の木との照らしへ進む", func(t *testing.T) {
			t.Parallel()

			c := opened(t, chainSample(t, false))
			commitOn(t, c, owners)
			c.complete = "none"

			// 完成の木のままなので、照らしへ進んだときにだけ落ちる。
			require.ErrorIs(t, c.verify(chainStep{env: "dev", op: op}, c.base, want), reason)
		})
	}

	t.Run("前の木を読めなければ、飛ばさずに落ちる", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		require.ErrorIs(t, c.verify(first, "none", want), errChain)
	})
}

func Test_chain_done(t *testing.T) {
	t.Parallel()

	t.Run("入れた変更と、いま入れる変更だけを含む", func(t *testing.T) {
		t.Parallel()

		c := &chain{tips: map[string][2]string{"a: b": {}}}
		now := chainStep{env: "c", op: "d"}
		assert.True(t, c.done(now, "a: b"))
		assert.True(t, c.done(now, "c: d"))
		assert.False(t, c.done(now, "e: f"))
	})
}

func Test_chain_history(t *testing.T) {
	t.Parallel()

	c := opened(t, chainSample(t, false))
	one, two := chainStep{env: "dev", op: "x"}, chainStep{env: "stg", op: "x"}

	for i, s := range []chainStep{one, two} {
		git(t, c.dir, "switch", "-q", "-c", "side")
		commitOn(t, c, tree{"n": strings.Repeat("x", i+1)})
		git(t, c.dir, "switch", "-q", chainLine)
		git(t, c.dir, "merge", "-q", "--no-ff", "-m", s.String(), "side")
		git(t, c.dir, "branch", "-q", "-d", "side")
	}

	t.Run("同じ順の履歴を通し、入れ替えと、余りと、不足で落ちる", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, c.history([]chainStep{one, two}))

		for _, steps := range [][]chainStep{{two, one}, {one}, {one, two, two}, nil} {
			require.ErrorIs(t, c.history(steps), errChain)
		}
	})
}

// ownValues は、線の作業ツリーの値を、すべて利用者のものに替えます。
func ownValues(t *testing.T, c *chain) {
	t.Helper()

	swap := c.origin.to(c.user, true, true)
	for _, f := range []string{identityFile, vaultMain, policyDeclFile} {
		require.NoError(t, rewriteFile(filepath.Join(c.dir, f), swap))
	}

	require.NoError(t, rewriteFile(filepath.Join(c.dir, adminMainFile), c.origin.toSlack(c.user)))
}

// finished は、利用者の変更だけを当てた完成の木を、線の先端に置いた chain です。
func finished(t *testing.T) *chain {
	t.Helper()

	c := opened(t, chainSample(t, false))
	ownValues(t, c)
	require.NoError(t, pruneNotes(c.dir))
	commitOn(t, c, nil)

	return c
}

func Test_chain_finish(t *testing.T) {
	t.Parallel()

	t.Run("利用者の変更だけを当てた完成の木を通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, finished(t).finish())
	})

	for name, tc := range map[string]struct {
		change func(t *testing.T, c *chain)
		file   string
	}{
		"値が完成の木のものに戻った": {func(t *testing.T, c *chain) {
			t.Helper()
			require.NoError(t, rewriteFile(filepath.Join(c.dir, vaultMain), c.user.to(c.origin, true, true)))
		}, vaultMain},
		"Slack の宛先が元に戻った": {func(t *testing.T, c *chain) {
			t.Helper()
			require.NoError(t, rewriteFile(filepath.Join(c.dir, adminMainFile), c.user.toSlack(c.origin)))
		}, adminMainFile},
		"一覧の外のファイルが消えた": {func(t *testing.T, c *chain) {
			t.Helper()
			require.NoError(t, os.Remove(filepath.Join(c.dir, "README.md")))
		}, "README.md"},
		"記録が残った": {func(t *testing.T, c *chain) {
			t.Helper()
			place(t, c.dir, tree{recordFile: sampleRecord})
		}, recordFile},
		"mode だけが変わった": {func(t *testing.T, c *chain) {
			t.Helper()
			require.NoError(t, os.Chmod(filepath.Join(c.dir, "README.md"), 0o755)) //nolint:gosec // 実行の印だけを変えた木を作る
		}, "README.md"},
	} {
		t.Run(name+"木は、そのファイルを名指して落ちる", func(t *testing.T) {
			t.Parallel()

			c := finished(t)
			tc.change(t, c)
			commitOn(t, c, nil)

			err := c.finish()
			require.ErrorIs(t, err, errDiffers)
			assert.ErrorContains(t, err, tc.file)
		})
	}
}

func Test_chain_sideTree(t *testing.T) {
	t.Parallel()

	t.Run("前の直しを捨ててから、commit の木に直しを当てた hash を返す", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		nothing := func() error { return nil }

		edited, err := c.sideTree(c.base, func() error {
			place(t, c.side, tree{"extra": "x", "README.md": "y"})

			return nil
		})
		require.NoError(t, err)

		got, err := c.sideTree(c.base, nothing)
		require.NoError(t, err)

		commitOn(t, c, tree{"extra": "x", "README.md": "y"})
		assert.Equal(t, treeOf(t, c, "HEAD"), edited)
		assert.Equal(t, git(t, c.dir, "rev-parse", c.base+"^{tree}"), got)
	})

	t.Run("無い commit は errChain、直しの誤りはそのまま返す", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		_, err := c.sideTree("none", func() error { return nil })
		require.ErrorIs(t, err, errChain)

		_, err = c.sideTree(c.base, func() error { return errRows })
		require.ErrorIs(t, err, errRows)
	})

	for _, at := range []string{"add", "write-tree"} {
		t.Run("git "+at+" の失敗は errChain", func(t *testing.T) {
			t.Parallel()

			c := opened(t, chainSample(t, false))
			inner := c.exe
			c.exe = func(dir, name string, args ...string) (string, error) {
				if args[0] == at {
					return "", errRead
				}

				return inner(dir, name, args...)
			}

			_, err := c.sideTree(c.base, func() error { return nil })
			require.ErrorIs(t, err, errChain)
			require.ErrorIs(t, err, errRead)
		})
	}
}

func Test_chain_rewrite(t *testing.T) {
	t.Parallel()

	t.Run("指定した種類の値と Slack の宛先だけを替える", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		require.NoError(t, c.rewrite(c.origin, c.user, true, false))

		for f, want := range map[string]string{identityFile: `"example-admin"`, adminMainFile: exampleSlack[0], vaultMain: sampleDetector, policyDeclFile: sampleDetector} {
			got, err := os.ReadFile(filepath.Join(c.side, f))
			require.NoError(t, err)
			assert.Contains(t, string(got), want, f)
		}
	})
}

func Test_rowKey(t *testing.T) {
	t.Parallel()

	t.Run("行ごとに違い、台帳の行は段5 の行と分かれる", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "tree-log-archive-3", rowKey(row{Stage: 3, Env: logArchive}))
		assert.Equal(t, "tree-prd-5-ledger", rowKey(row{Stage: 5, Env: "prd", Ledger: true}))

		seen := map[string]bool{}
		for _, r := range allRows() {
			assert.False(t, seen[rowKey(r)], r)
			seen[rowKey(r)] = true
		}
	})
}

// rowJSON は、どの行も同じ hash を出した、段ごとの行の出力です。
func rowJSON(t *testing.T, change func(map[string]string)) string {
	t.Helper()

	in := map[string]string{}
	for _, r := range allRows() {
		in[rowKey(r)] = oldHash + " " + newHash
	}

	if change != nil {
		change(in)
	}

	b, err := json.Marshal(in)
	require.NoError(t, err)

	return string(b)
}

func Test_rowHashes(t *testing.T) {
	t.Parallel()

	t.Run("全部の行の、始まりと終わりの hash を読む", func(t *testing.T) {
		t.Parallel()

		got, err := rowHashes(rowJSON(t, nil), allRows())
		require.NoError(t, err)
		assert.Len(t, got, len(allRows()))
		assert.Equal(t, [2]string{oldHash, newHash}, got["tree-prd-5"])
	})

	t.Run("空の入力は、照らさない指定", func(t *testing.T) {
		t.Parallel()

		got, err := rowHashes("", allRows())
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	for name, src := range map[string]string{
		"JSON でない":  "x",
		"空の object": "{}",
		"1行欠けた":     rowJSON(t, func(m map[string]string) { delete(m, "tree-stg-5") }),
		"1行が空の":     rowJSON(t, func(m map[string]string) { m["tree-stg-5"] = "" }),
		"片方だけの":     rowJSON(t, func(m map[string]string) { m["tree-stg-5"] = oldHash }),
		"知らない行の在る":  rowJSON(t, func(m map[string]string) { m["tree-qa-1"] = oldHash + " " + newHash }),
	} {
		t.Run(name+"出力は errRows", func(t *testing.T) {
			t.Parallel()

			_, err := rowHashes(src, allRows())
			require.ErrorIs(t, err, errRows)
		})
	}
}

func Test_row_span(t *testing.T) {
	t.Parallel()

	t.Run("監査の段を挟む行は、その段の前から始まる", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			r           row
			first, last string
		}{
			{row{Stage: 2, Env: "prd"}, "prd: 段1", "prd: 段2"},
			{row{Stage: 1, Env: "security", Wire: "config"}, "log-archive: 監査の段 config", "security: 段1"},
			{row{Stage: 3, Env: "dev", Wire: "reader"}, "log-archive: 監査の段 reader", "dev: 段3"},
			{row{Stage: 5, Env: "prd", Ledger: true}, "prd: 段1", "log-archive: 監査の段 ledger"},
		} {
			first, last := tc.r.span()
			assert.Equal(t, [2]string{tc.first, tc.last}, [2]string{first, last})
		}
	})

	t.Run("どの行の両端も、続けた列に在る", func(t *testing.T) {
		t.Parallel()

		var names []string
		for _, s := range chainSteps() {
			names = append(names, s.String())
		}

		for _, r := range allRows() {
			first, last := r.span()
			assert.Subset(t, names, []string{first, last}, r)
		}
	})
}

// spanned は、行の始まりと終わりの時点ごとに違う木を持つ chain と、行の側の木の hash です。
func spanned(t *testing.T) (*chain, map[string][2]string) {
	t.Helper()

	c := opened(t, chainSample(t, false))
	record := func(commit, at string) tree {
		return tree{recordFile: strings.Replace(sampleRecord, sampleID, treeOf(t, c, commit), 1), "at": at}
	}

	want := map[string][2]string{}

	git(t, c.dir, "switch", "-q", "-c", "rows")

	for _, r := range allRows() {
		first, last := r.span()
		want[rowKey(r)] = [2]string{
			treeOf(t, c, commitOn(t, c, record(c.base, first+" の前"))),
			treeOf(t, c, commitOn(t, c, record(c.base, last+" の後"))),
		}
	}

	git(t, c.dir, "switch", "-q", chainLine)

	c.complete = commitOn(t, c, tree{ownersFile: "docs/ " + chainOwner + "\n"})

	for _, r := range allRows() {
		first, last := r.span()
		c.tips[first] = [2]string{commitOn(t, c, record(c.complete, first+" の前")), c.tips[first][1]}
		c.tips[last] = [2]string{c.tips[last][0], commitOn(t, c, record(c.complete, last+" の後"))}
	}

	return c, want
}

func treeOf(t *testing.T, c *chain, commit string) string {
	t.Helper()

	return git(t, c.dir, "rev-parse", commit+"^{tree}")
}

func Test_unseen(t *testing.T) {
	t.Parallel()

	t.Run("行の始まりの木と終わりの木の時点を除く", func(t *testing.T) {
		t.Parallel()

		got := unseen(chainSteps())
		assert.Contains(t, got, "admin: "+opExecutor)
		assert.NotContains(t, got, "admin: "+opCenter, "log-archive の段1 の始まり")
		assert.NotContains(t, got, "log-archive: "+stageOp(5), "監査の段 config の始まりで、段5 の終わり")
		assert.NotContains(t, got, "log-archive: "+opLedger, "台帳の行の終わり")
		assert.Contains(t, got, "admin: "+opLedgerKey, "最後の時点")
	})
}

func Test_chain_compareRows(t *testing.T) {
	t.Parallel()

	t.Run("行の持たない利用者の値を戻した木が同じなら通し、照らしていない時点を出す", func(t *testing.T) {
		t.Parallel()

		c, want := spanned(t)
		out := &bytes.Buffer{}
		c.w = out
		require.NoError(t, c.compareRows(chainSteps(), want))

		_, rest, ok := strings.Cut(strings.TrimSpace(out.String()), "行の出した木と照らしていない時点: ")
		require.True(t, ok, out.String())

		names := strings.Split(rest, ", ")
		assert.Contains(t, names, "stg: 段3")
		assert.NotContains(t, names, "dev: 段4")
		assert.NotContains(t, names, "log-archive: 監査の段 ledger")
	})

	for i, side := range []string{"始まり", "終わり"} {
		t.Run("1つの行の"+side+"だけが違っても、名指して落ちる", func(t *testing.T) {
			t.Parallel()

			c, want := spanned(t)
			pair := want["tree-dev-4"]
			pair[i] = oldHash
			want["tree-dev-4"] = pair

			err := c.compareRows(chainSteps(), want)
			require.ErrorIs(t, err, errDiffers)
			assert.ErrorContains(t, err, "段4 の dev の"+side+"の木")
			assert.ErrorContains(t, err, "合計 1 件")
		})
	}

	t.Run("hash を渡されなければ、照らしていないと述べる", func(t *testing.T) {
		t.Parallel()

		out := &bytes.Buffer{}
		require.NoError(t, (&chain{w: out}).compareRows(chainSteps(), nil))
		assert.Contains(t, out.String(), "照らしていません")
	})
}

func Test_chain_rowTree(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		r                    row
		repository, detector string
	}{
		"例の値を持たない":      {row{Stage: 2, Env: logArchive}, "source-repo", sampleDetector},
		"管理のリポジトリの値を持つ": {row{Stage: 3, Env: logArchive}, "example-admin", sampleDetector},
		"検出器の値を持つ":      {row{Stage: 1, Env: "security", Wire: "config"}, "source-repo", "00000000000000000000000000000001"},
		"読み手から始まる":      {row{Stage: 1, Env: "dev", Wire: "reader"}, "source-repo", sampleDetector},
	} {
		t.Run(name+"行では、行の持たない値だけを元に戻す", func(t *testing.T) {
			t.Parallel()

			c := opened(t, chainSample(t, false))
			ownValues(t, c)
			at := commitOn(t, c, tree{recordFile: sampleRecord})

			_, err := c.rowTree(at, tc.r)
			require.NoError(t, err)

			for f, want := range map[string]string{identityFile: tc.repository, vaultMain: tc.detector, policyDeclFile: tc.detector, adminMainFile: `"T1"`} {
				got, err := os.ReadFile(filepath.Join(c.side, f))
				require.NoError(t, err)
				assert.Contains(t, string(got), want, f)
			}
		})
	}
}

func Test_chain_settle(t *testing.T) {
	t.Parallel()

	last := chainStep{env: "dev", op: "x"}

	// settled は、行の時点の木を持つ線の先に、最後の木を merge した chain です。
	settled := func(t *testing.T) (*chain, map[string][2]string) {
		t.Helper()

		c, want := spanned(t)
		c.w = &bytes.Buffer{}

		git(t, c.dir, "switch", "-q", "-c", "side")
		ownValues(t, c)
		require.NoError(t, pruneNotes(c.dir))
		git(t, c.dir, "rm", "-q", recordFile, "at")
		commitOn(t, c, nil)
		git(t, c.dir, "switch", "-q", chainLine)
		git(t, c.dir, "merge", "-q", "--no-ff", "-m", last.String(), "side")

		return c, want
	}

	t.Run("履歴と最後の木と行の木が、すべて同じなら通す", func(t *testing.T) {
		t.Parallel()

		c, want := settled(t)
		require.NoError(t, c.settle([]chainStep{last}, want))
		assert.Contains(t, c.w.(*bytes.Buffer).String(), "段ごとの行 ")
	})

	t.Run("履歴か、行の木のどれかが違えば落ちる", func(t *testing.T) {
		t.Parallel()

		c, want := settled(t)
		require.ErrorIs(t, c.settle(nil, want), errChain)

		want["tree-prd-5"] = [2]string{oldHash, newHash}
		require.ErrorIs(t, c.settle([]chainStep{last}, want), errDiffers)
	})
}

func Test_row_ownOwner(t *testing.T) {
	t.Parallel()

	t.Run("例の値から始まるのは、log-archive の段3 から後の行だけ", func(t *testing.T) {
		t.Parallel()

		var got []string
		for _, r := range allRows() {
			if r.ownOwner() {
				got = append(got, rowKey(r))
			}
		}

		assert.Equal(t, []string{"tree-log-archive-3", "tree-log-archive-4", "tree-log-archive-5"}, got)
	})
}

func Test_rewriteFile(t *testing.T) {
	t.Parallel()

	t.Run("mode を保って書き、無いファイルは errChain", func(t *testing.T) {
		t.Parallel()

		file := filepath.Join(t.TempDir(), "a")
		require.NoError(t, os.WriteFile(file, []byte("x"), 0o700)) //nolint:gosec // 実行の印を保つかを見る
		require.NoError(t, rewriteFile(file, strings.ToUpper))

		got, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Equal(t, "X", string(got))

		info, err := os.Stat(file)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())

		require.ErrorIs(t, rewriteFile(file+"b", strings.ToUpper), errChain)
	})
}

func Test_chain_workflow(t *testing.T) {
	t.Parallel()

	body, err := os.ReadFile("../../../.github/workflows/starting-tree.yaml")
	require.NoError(t, err)

	_, declarations, ok := strings.Cut(string(body), "\n  member-declarations:\n")
	require.True(t, ok)
	declarations, _, ok = strings.Cut(declarations, "\n  member-policy:\n")
	require.True(t, ok)

	// 出力に無い行は、列が照らす前に落ちる。落ちるのは手で起動したときだけなので、行を足した変更で落とす。
	t.Run("行の job は、どの行の木も、行ごとの名前で出す", func(t *testing.T) {
		t.Parallel()

		for _, r := range allRows() {
			assert.Equal(t, 1, strings.Count(declarations, fmt.Sprintf("\n      %s: ${{ steps.record.outputs.%[1]s }}\n", rowKey(r))), r)
		}

		assert.Equal(t, len(allRows()), strings.Count(declarations, "steps.record.outputs."))
	})

	t.Run("行の木は、台帳を足した後で、完成の木へ戻す前に記録する", func(t *testing.T) {
		t.Parallel()

		last := -1

		for _, name := range []string{"Add the operations ledger and compare it with the list", "Record the trees that this row starts from and checks", "Finish the bring-up and compare the tree with the complete tree"} {
			at := strings.Index(declarations, "\n      - name: "+name+"\n")
			require.Greater(t, at, last, name)
			last = at
		}
	})

	t.Run("列の job は、手で起動したときだけ、行の後に、行の木を渡して走る", func(t *testing.T) {
		t.Parallel()

		_, chain, ok := strings.Cut(string(body), "\n  member-chain:\n")
		require.True(t, ok)
		assert.True(t, strings.HasPrefix(chain, "    needs: member-declarations\n    runs-on:"))
		assert.Contains(t, chain, "\n      - name: Make every change of the bring-up in order and compare each tree\n        if: github.event_name == 'workflow_dispatch'\n")
		assert.Contains(t, chain, "TREES: ${{ toJSON(needs.member-declarations.outputs) }}\n")
		assert.Contains(t, chain, `make starting-tree-chain ROWS="$rows" `)
	})
}
