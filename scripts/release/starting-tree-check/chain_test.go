package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chainMake は、開始の木を作る make と道具を真似る runner を返します。ほかの make は、失敗か、何もしない成功です。
func chainMake(t *testing.T, fail string) runner {
	t.Helper()

	starting := chainSample(t, true)
	// 所有者は、開始の木を作る前に替えている。
	starting[ownersFile] = "# 担当は @someone\ndocs/  " + chainOwner + "\nscripts/  " + chainOwner + " " + chainOwner + "\n"
	tool := fakeTool(t, starting)

	return func(dir, name string, args ...string) (string, error) {
		if name != "sh" {
			return tool(dir, name, args...)
		}

		target := args[slices.Index(args, "make")+1]
		if target == fail {
			return "", errRead
		}

		if target == "starting-tree-placed" {
			return tool(dir, "tool", "apply")
		}

		return "", nil
	}
}

func Test_runChain(t *testing.T) {
	t.Parallel()

	steps := chainSteps()[:5]

	t.Run("変更が0件なら、成功で終わらない", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, runChain(t.TempDir(), "", nil, command, io.Discard), errChain)
	})

	t.Run("行の出力が欠けていれば、何も作らずに errRows", func(t *testing.T) {
		t.Parallel()

		exe := func(string, string, ...string) (string, error) {
			t.Error("起動してはならない")

			return "", nil
		}
		require.ErrorIs(t, runChain(t.TempDir(), "{}", steps, exe, io.Discard), errRows)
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
		assert.ErrorContains(t, err, "4 番目の変更（admin: "+opApprovers+"）")
		assert.NotContains(t, out.String(), opApprovers)
	})

	for name, broken := range map[string][]chainStep{
		"段を1つ飛ばした": {steps[0], steps[2]},
		"順を入れ替えた":  {steps[1], steps[0]},
	} {
		t.Run(name+"列は落ちる", func(t *testing.T) {
			t.Parallel()
			require.Error(t, runChain(commitTree(t, chainSample(t, false)), "", broken, chainMake(t, ""), io.Discard))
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

// commitOn は、線の上の commit を1つ足して、その hash を返します。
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
	})

	t.Run("git の外では errChain", func(t *testing.T) {
		t.Parallel()

		work := t.TempDir()
		c := &chain{dir: filepath.Join(work, "tree"), side: filepath.Join(work, "side"), exe: command}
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

	t.Run("外側の make の指定を継がせない", func(t *testing.T) {
		t.Parallel()

		c, calls := making(t, nil)
		require.NoError(t, c.make("x", "A=1"))
		assert.Equal(t, []string{`sh -c exec "$@" >&2 sh env -u MAKEFLAGS -u MFLAGS -u MAKELEVEL make x A=1 RUNNER_MODE=host`}, *calls)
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
		require.ErrorContains(t, c.verify(first, c.base, want), "元の完成の木の値が在ります: source-repo")
	})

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

// finished は、利用者の変更だけを当てた完成の木を、線の先端に置いた chain です。
func finished(t *testing.T) *chain {
	t.Helper()

	c := opened(t, chainSample(t, false))
	swap := c.origin.to(c.user, true, true)

	for _, f := range []string{identityFile, vaultMain, policyDeclFile} {
		require.NoError(t, rewriteFile(filepath.Join(c.dir, f), swap))
	}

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

		_, err := c.sideTree(c.base, func() error {
			place(t, c.side, tree{"extra": "x", "README.md": "y"})

			return nil
		})
		require.NoError(t, err)

		got, err := c.sideTree(c.base, nothing)
		require.NoError(t, err)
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
}

func Test_chain_rewrite(t *testing.T) {
	t.Parallel()

	t.Run("値を持つファイルだけに当てる", func(t *testing.T) {
		t.Parallel()

		c := opened(t, chainSample(t, false))
		require.NoError(t, c.rewrite(func(s string) string { return s + "#" }))

		for f, want := range map[string]bool{identityFile: true, policyDeclFile: true, "README.md": false} {
			got, err := os.ReadFile(filepath.Join(c.side, f))
			require.NoError(t, err)
			assert.Equal(t, want, strings.HasSuffix(string(got), "#"), f)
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

// spanned は、どの変更の前後にも同じ開始の木を持つ chain と、行の側の木の hash です。
func spanned(t *testing.T) (*chain, string) {
	t.Helper()

	c := opened(t, chainSample(t, false))

	base := treeOf(t, c, c.base)
	c.complete = commitOn(t, c, tree{ownersFile: "docs/ " + chainOwner + "\n"})
	record := func(id string) tree { return tree{recordFile: strings.Replace(sampleRecord, sampleID, id, 1)} }

	git(t, c.dir, "switch", "-q", "--detach", c.base)
	want := treeOf(t, c, commitOn(t, c, record(base)))
	git(t, c.dir, "switch", "-q", chainLine)

	at := commitOn(t, c, record(treeOf(t, c, c.complete)))
	for _, s := range chainSteps() {
		c.tips[s.String()] = [2]string{at, at}
	}

	return c, want
}

func treeOf(t *testing.T, c *chain, commit string) string {
	t.Helper()

	return git(t, c.dir, "rev-parse", commit+"^{tree}")
}

func Test_chain_compareRows(t *testing.T) {
	t.Parallel()

	hashes := func(want string) map[string][2]string {
		out := map[string][2]string{}
		for _, r := range allRows() {
			out[rowKey(r)] = [2]string{want, want}
		}

		return out
	}

	t.Run("行の持たない利用者の値を戻した木が同じなら通し、照らしていない時点を出す", func(t *testing.T) {
		t.Parallel()

		c, want := spanned(t)
		out := &bytes.Buffer{}
		c.w = out
		require.NoError(t, c.compareRows(chainSteps(), hashes(want)))
		assert.Contains(t, out.String(), "stg: 段3")
		assert.NotContains(t, out.String(), "dev: 段4、")
	})

	t.Run("1つの行の片方だけが違っても、名指して落ちる", func(t *testing.T) {
		t.Parallel()

		c, want := spanned(t)
		in := hashes(want)
		in["tree-dev-4"] = [2]string{want, oldHash}

		err := c.compareRows(chainSteps(), in)
		require.ErrorIs(t, err, errDiffers)
		assert.ErrorContains(t, err, "段4 の dev の終わりの木")
		assert.ErrorContains(t, err, "合計 1 件")
	})

	t.Run("hash を渡されなければ、照らしていないと述べる", func(t *testing.T) {
		t.Parallel()

		out := &bytes.Buffer{}
		require.NoError(t, (&chain{w: out}).compareRows(chainSteps(), nil))
		assert.Contains(t, out.String(), "照らしていません")
	})
}

func Test_chain_rowTree(t *testing.T) {
	t.Parallel()

	t.Run("行の持つ値は残し、持たない値だけを元に戻す", func(t *testing.T) {
		t.Parallel()

		c, _ := spanned(t)
		require.NoError(t, rewriteFile(filepath.Join(c.dir, identityFile), c.origin.to(c.user, true, false)))
		at := commitOn(t, c, nil)

		for stage, want := range map[int]string{2: "source-repo", 3: "example-admin"} {
			_, err := c.rowTree(at, row{Stage: stage, Env: logArchive})
			require.NoError(t, err)

			got, err := os.ReadFile(filepath.Join(c.side, identityFile))
			require.NoError(t, err)
			assert.Contains(t, string(got), want, stage)
		}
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
