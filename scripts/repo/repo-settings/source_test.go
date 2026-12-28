package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/lineshape"
	"scripts/lib/xerrors"
)

const sourceBranches = `{"deploy": [{"branch": "admin", "env": "admin", "from": ["release/"]}, {"branch": "production", "env": "prd", "from": ["release/"], "release_base": true}], "lines": {"release": "release/", "hotfix": "hotfix/"}, "line_version": "v<major>.<minor>.<patch>", "revert": "revert/"}`

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// sourceRepo は、デプロイブランチ admin の先頭 base と、デフォルトブランチ release/v1（origin の ref）の先頭 head を
// 持つ一時のリポジトリ。evil は base の上の、線に無い commit、ahead は線に無い変更を足した admin の commit、
// clash は head と同じ行を違う値に変えた admin の commit である。
type sourceRepo struct {
	dir                            string
	base, head, evil, ahead, clash string
}

func newSourceRepo(t *testing.T) sourceRepo {
	t.Helper()
	dir := t.TempDir()
	gitT(t, dir, "init", "-q", "-b", "admin")
	commit := func(path, body, msg string) string {
		writeFile(t, dir, path, body)
		gitT(t, dir, "add", path)
		gitT(t, dir, "commit", "-q", "-m", msg)
		return gitT(t, dir, "rev-parse", "HEAD")
	}
	writeFile(t, dir, branchesFile, sourceBranches)
	writeShape(t, dir, lineshape.Bundled)
	gitT(t, dir, "add", "-A")
	r := sourceRepo{dir: dir, base: commit("main.tf", "a\n", "base")}
	gitT(t, dir, "switch", "-q", "-c", "rel")
	r.head = commit("main.tf", "b\n", "release")
	gitT(t, dir, "update-ref", "refs/remotes/origin/release/v1", r.head)
	gitT(t, dir, "update-ref", "refs/remotes/origin/hotfix/v1", r.base)
	gitT(t, dir, "switch", "-q", "-c", "evil", r.base)
	r.evil = commit("main.tf", "evil\n", "evil")
	gitT(t, dir, "switch", "-q", "-c", "ahead", r.base)
	r.ahead = commit("extra.tf", "x\n", "ahead")
	gitT(t, dir, "switch", "-q", "-c", "clash", r.base)
	r.clash = commit("main.tf", "c\n", "clash")
	gitT(t, dir, "switch", "-q", "admin")
	return r
}

// writeShape は、root の線の検証の workflow と検査の宣言を、形 s のものに差し替えます。[lineshape.Separate] では、取り除きの検証の
// workflow と道具も足します。
func writeShape(t *testing.T, root string, s lineshape.Shape) {
	t.Helper()
	for _, name := range []string{lineshape.VerifyWorkflow, lineshape.GateWorkflow} {
		if err := os.Remove(filepath.Join(root, workflowsDir, name)); err != nil {
			require.ErrorIs(t, err, os.ErrNotExist)
		}
	}
	if s.LineWorkflow() != "" {
		writeFile(t, root, workflowsDir+"/"+s.LineWorkflow(), "on: push\njobs:\n  line-gate:\n    runs-on: x\n")
	}
	checks := `{"checks": [{"name": "a"}]}`
	// remover:begin
	if s == lineshape.Separate {
		checks = `{"checks": [{"name": "a", "select": "removal"}]}`
		writeFile(t, root, workflowsDir+"/"+lineshape.RemovalWorkflow, "on: workflow_dispatch\njobs:\n  removed-tree-gate:\n    runs-on: x\n")
		writeFile(t, root, "scripts/release/sample-remove/main.go", "package main\n")
	}
	// remover:end
	writeFile(t, root, checksdecl.File, checks)
}

// passLine は、線の検証の成功を問われたら成功を返す [lineVerifier]。
func passLine(string, string, lineshape.Shape) error { return nil }

// recordingLine は、問われた線と commit を記録し、err を返す [lineVerifier]。
func recordingLine(err error) (lineVerifier, *[]string) {
	var asked []string
	return func(line, sha string, shape lineshape.Shape) error {
		asked = append(asked, fmt.Sprintf("%s %s %d", line, sha, shape))
		return err
	}, &asked
}

func Test_checkSource(t *testing.T) {
	t.Parallel()

	r := newSourceRepo(t)
	req := func(base, baseSHA, headSHA, def string) sourceRequest {
		return sourceRequest{base: base, baseSHA: baseSHA, headSHA: headSHA, def: def}
	}

	t.Run("デフォルトブランチから到達でき、merge の木が head の木と一致し、線の検証が成功していれば通る", func(t *testing.T) {
		t.Parallel()
		verify, asked := recordingLine(nil)
		var out bytes.Buffer
		require.NoError(t, checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), realGit, verify, &out))
		assert.Contains(t, out.String(), "release/v1 から到達でき")
		assert.Contains(t, out.String(), "線の検証が成功しています")
		assert.Equal(t, []string{fmt.Sprintf("release/v1 %s %d", r.head, lineshape.Bundled)}, *asked, "デフォルトブランチ（線）と head と、head の木の形を問う")
	})
	t.Run("線の検証の成功が無ければ、ほかの条件を満たしても拒む", func(t *testing.T) {
		t.Parallel()
		verify, _ := recordingLine(xerrors.Wrap(errLineVerify, "run が無い"))
		err := checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), realGit, verify, &bytes.Buffer{})
		require.ErrorIs(t, err, errLineVerify)
	})
	t.Run("到達できない head は、線の検証を問う前に拒む", func(t *testing.T) {
		t.Parallel()
		verify, asked := recordingLine(nil)
		err := checkSource(r.dir, req("admin", r.base, r.evil, "release/v1"), realGit, verify, &bytes.Buffer{})
		require.ErrorIs(t, err, errSource)
		assert.Empty(t, *asked)
	})
	t.Run("デプロイブランチでない base は対象外として通り、git を呼ばない", func(t *testing.T) {
		t.Parallel()
		git, called := recordingGit()
		var out bytes.Buffer
		require.NoError(t, checkSource(r.dir, req("release/v1", "", "", ""), git, passLine, &out))
		assert.Contains(t, out.String(), "対象外")
		assert.False(t, *called)
	})
	t.Run("env を持たないデプロイブランチが宣言にあれば、対象外とせず git を呼ばずに失敗する", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, root, branchesFile, strings.Replace(sourceBranches, `"env": "prd", "from": ["release/"], `, "", 1))
		git, called := recordingGit()
		err := checkSource(root, req("production", "", "", ""), git, passLine, &bytes.Buffer{})
		require.ErrorIs(t, err, errDeclaration)
		assert.False(t, *called)
	})

	// 昇格は同じ head の commit を複数の宛先へ並べて運ぶ。判定は base に依るので、同じ head でも宛先 A（線に無い変更を
	// 持つ base）は落ち、宛先 B は通る。宛先ごとの名前で報告するので、B の成功は A の判定を覆わない。
	t.Run("同じ head でも、base が線に無い変更を持つ宛先は落ち、そうでない宛先は通る", func(t *testing.T) {
		t.Parallel()
		err := checkSource(r.dir, req("admin", r.ahead, r.head, "release/v1"), realGit, passLine, &bytes.Buffer{})
		require.ErrorIs(t, err, errSource)
		assert.Contains(t, err.Error(), "一致しません")
		var out bytes.Buffer
		require.NoError(t, checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), realGit, passLine, &out))
		assert.Contains(t, out.String(), "admin へ merge した木が一致し、")
	})

	rejected := map[string]struct {
		req  sourceRequest
		want string
	}{
		// 書き込み権限で release/x を作っても、その commit はデフォルトブランチから到達できない。
		"デフォルトブランチから到達できない commit は拒む":         {req("admin", r.base, r.evil, "release/v1"), "から到達できません"},
		"デフォルトブランチが from の線でなければ拒む（hotfix の間）": {req("admin", r.base, r.base, "hotfix/v1"), "デフォルトブランチ hotfix/v1 は admin へ変更を運ぶ線ではありません"},
		"デフォルトブランチがデプロイブランチなら拒む":               {req("admin", r.base, r.head, "production"), "デフォルトブランチ production は admin へ変更を運ぶ線ではありません"},
		"デプロイブランチが線に無い変更を持てば拒む":                {req("admin", r.ahead, r.head, "release/v1"), "一致しません"},
		"merge が衝突すれば拒む":                       {req("admin", r.clash, r.head, "release/v1"), "衝突します"},
	}
	for name, tc := range rejected {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := checkSource(r.dir, tc.req, realGit, passLine, &bytes.Buffer{})
			require.ErrorIs(t, err, errSource)
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	usage := map[string]sourceRequest{
		"base の SHA が名前":    req("admin", "main", r.head, "release/v1"),
		"base の SHA が空":     req("admin", "", r.head, "release/v1"),
		"head の SHA が空":     req("admin", r.base, "", "release/v1"),
		"head の SHA が 39 桁": req("admin", r.base, r.head[:39], "release/v1"),
		"head の SHA が大文字":   req("admin", r.base, strings.ToUpper(r.head), "release/v1"),
		"デフォルトブランチが空":       req("admin", r.base, r.head, ""),
	}
	for name, rq := range usage {
		t.Run("使い方の誤りにする（"+name+"）", func(t *testing.T) {
			t.Parallel()
			git, called := recordingGit()
			require.ErrorIs(t, checkSource(r.dir, rq, git, passLine, &bytes.Buffer{}), errUsage)
			assert.False(t, *called)
		})
	}
	t.Run("デフォルトブランチの ref が無ければ、到達できないと読まずに失敗する", func(t *testing.T) {
		t.Parallel()
		err := checkSource(r.dir, req("admin", r.base, r.head, "release/v9"), realGit, passLine, &bytes.Buffer{})
		require.ErrorIs(t, err, errSourceGit)
	})
	t.Run("木の SHA を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		git := realGit
		git.tree = func(string, string) (string, error) { return "not-a-tree\n", nil }
		err := checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), git, passLine, &bytes.Buffer{})
		require.ErrorIs(t, err, errSourceGit)
	})
	t.Run("merge-tree が 1 以外で失敗すれば衝突と読まずに失敗する", func(t *testing.T) {
		t.Parallel()
		git := realGit
		git.mergeTree = func(string, string, string) (string, error) {
			return "", xerrors.Wrap(fakeExitErr{code: 128}, "merge-tree")
		}
		err := checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), git, passLine, &bytes.Buffer{})
		require.ErrorIs(t, err, errSourceGit)
	})
	t.Run("head の木を読めなければ、拒否と読まずに失敗する", func(t *testing.T) {
		t.Parallel()
		git := realGit
		git.tree = func(string, string) (string, error) { return "", xerrors.Wrap(fakeExitErr{code: 128}, "rev-parse") }
		err := checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), git, passLine, &bytes.Buffer{})
		require.ErrorIs(t, err, errSourceGit)
		require.NotErrorIs(t, err, errSource)
	})
	for name, merged := range map[string]string{"空": "", "衝突の報告だけ": "CONFLICT x\n"} {
		// merge-tree の出力の先頭行を木と読まずに比べると、読めない出力が一致と不一致のどちらかへ落ちる。
		t.Run("merge-tree の出力が木の SHA でなければ失敗する（"+name+"）", func(t *testing.T) {
			t.Parallel()
			git := realGit
			git.mergeTree = func(string, string, string) (string, error) { return merged, nil }
			err := checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), git, passLine, &bytes.Buffer{})
			require.ErrorIs(t, err, errSourceGit)
		})
	}
	t.Run("祖先の判定が終了コードを持たずに失敗すれば、到達できないと読まずに失敗する", func(t *testing.T) {
		t.Parallel()
		git := realGit
		git.isAncestor = func(string, string, string) error { return errors.New("git が見つかりません") }
		err := checkSource(r.dir, req("admin", r.base, r.head, "release/v1"), git, passLine, &bytes.Buffer{})
		require.ErrorIs(t, err, errSourceGit)
		require.NotErrorIs(t, err, errSource)
	})
	t.Run("宣言を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkSource(t.TempDir(), req("admin", r.base, r.head, "release/v1"), realGit, passLine, &bytes.Buffer{}), os.ErrNotExist)
	})
}

func recordingGit() (gitOps, *bool) {
	called := new(bool)
	return gitOps{
		isAncestor: func(string, string, string) error { *called = true; return nil },
		mergeTree:  func(string, string, string) (string, error) { *called = true; return "", nil },
		tree:       func(string, string) (string, error) { *called = true; return "", nil },
	}, called
}

type fakeExitErr struct{ code int }

func (e fakeExitErr) Error() string { return "exit status" }
func (e fakeExitErr) ExitCode() int { return e.code }

func Test_gitIsAncestor(t *testing.T) {
	t.Parallel()

	r := newSourceRepo(t)
	t.Run("祖先なら成功する", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, gitIsAncestor(r.dir, r.base, "refs/remotes/origin/release/v1"))
	})
	t.Run("祖先でなければ終了コード 1 を呼び出し側へ渡す", func(t *testing.T) {
		t.Parallel()
		err := gitIsAncestor(r.dir, r.evil, "refs/remotes/origin/release/v1")
		var code exitCoder
		require.ErrorAs(t, err, &code)
		assert.Equal(t, notAncestor, code.ExitCode())
	})
	t.Run("ref が無いことを「祖先でない」と区別する", func(t *testing.T) {
		t.Parallel()
		err := gitIsAncestor(r.dir, r.base, "refs/remotes/origin/none")
		var code exitCoder
		require.ErrorAs(t, err, &code)
		assert.NotEqual(t, notAncestor, code.ExitCode())
	})
}

func Test_gitMergeTree(t *testing.T) {
	t.Parallel()

	r := newSourceRepo(t)
	t.Run("fast-forward になる merge の木は head の木", func(t *testing.T) {
		t.Parallel()
		out, err := gitMergeTree(r.dir, r.base, r.head)
		require.NoError(t, err)
		assert.Equal(t, gitT(t, r.dir, "rev-parse", r.head+"^{tree}"), strings.TrimSpace(out))
	})
	t.Run("衝突は終了コード 1", func(t *testing.T) {
		t.Parallel()
		_, err := gitMergeTree(r.dir, r.clash, r.head)
		var code exitCoder
		require.ErrorAs(t, err, &code)
		assert.Equal(t, notAncestor, code.ExitCode())
	})
}

func Test_gitTree(t *testing.T) {
	t.Parallel()

	r := newSourceRepo(t)
	t.Run("commit の木の SHA を返す", func(t *testing.T) {
		t.Parallel()
		got, err := gitTree(r.dir, r.head)
		require.NoError(t, err)
		assert.Equal(t, gitT(t, r.dir, "rev-parse", r.head+"^{tree}")+"\n", got)
	})
	t.Run("無い commit は終了コードを持って失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := gitTree(r.dir, strings.Repeat("0", 40))
		var code exitCoder
		require.ErrorAs(t, err, &code)
		assert.NotZero(t, code.ExitCode())
	})
}

func Test_deployBranch(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeFile(t, root, branchesFile, sourceBranches)
	t.Run("env のデプロイブランチの名前を1行で書く", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		require.NoError(t, deployBranch(root, "admin", &out))
		assert.Equal(t, "admin\n", out.String())
	})
	t.Run("宣言に無い env なら失敗する", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, deployBranch(root, "stg", &bytes.Buffer{}), errNoDeployEnv)
	})
	t.Run("宣言を読めなければ失敗する", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, deployBranch(filepath.Join(root, "none"), "admin", &bytes.Buffer{}), os.ErrNotExist)
	})
}

func Test_git(t *testing.T) {
	t.Parallel()

	r := newSourceRepo(t)
	t.Run("標準出力を返す", func(t *testing.T) {
		t.Parallel()
		got, err := git(r.dir, "rev-parse", "admin")
		require.NoError(t, err)
		assert.Equal(t, r.base+"\n", got)
	})
	t.Run("終了コードを呼び出し側へ渡す", func(t *testing.T) {
		t.Parallel()
		_, err := git(r.dir, "merge-base", "--is-ancestor", r.evil, "refs/remotes/origin/release/v1")
		var code exitCoder
		require.ErrorAs(t, err, &code)
		assert.Equal(t, notAncestor, code.ExitCode())
	})
}

// shapedHead は、edit で変えた線の commit を積み、origin/release/v1 もそこへ進めます。
func shapedHead(t *testing.T, r sourceRepo, edit func(dir string)) string {
	t.Helper()
	gitT(t, r.dir, "switch", "-q", "rel")
	edit(r.dir)
	gitT(t, r.dir, "add", "-A")
	gitT(t, r.dir, "commit", "-q", "-m", "shape")
	head := gitT(t, r.dir, "rev-parse", "HEAD")
	gitT(t, r.dir, "update-ref", "refs/remotes/origin/release/v1", head)
	gitT(t, r.dir, "switch", "-q", "admin")
	return head
}

func Test_checkSource_shape(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		shape lineshape.Shape
		want  string
	}{
		// remover:begin
		"取り除きの検証を別に持つ木": {lineshape.Separate, "線の検証と、手動で起動した取り除きの検証が成功しています"},
		// remover:end
		"道具を外した木": {lineshape.Stripped, "への push の線の検証が成功しています"},
	} {
		t.Run(name+"は、作業ツリーではなく head の形で問う", func(t *testing.T) {
			t.Parallel()
			r := newSourceRepo(t)
			head := shapedHead(t, r, func(dir string) { writeShape(t, dir, c.shape) })
			verify, asked := recordingLine(nil)
			var out bytes.Buffer
			require.NoError(t, checkSource(r.dir, sourceRequest{base: "admin", baseSHA: r.base, headSHA: head, def: "release/v1"}, realGit, verify, &out))
			assert.Equal(t, []string{fmt.Sprintf("release/v1 %s %d", head, c.shape)}, *asked)
			assert.Contains(t, out.String(), c.want)
		})
	}
	t.Run("どの形でもない head は、run を問わずに拒む", func(t *testing.T) {
		t.Parallel()
		r := newSourceRepo(t)
		head := shapedHead(t, r, func(dir string) { writeShape(t, dir, 0) })
		verify, asked := recordingLine(nil)
		err := checkSource(r.dir, sourceRequest{base: "admin", baseSHA: r.base, headSHA: head, def: "release/v1"}, realGit, verify, &bytes.Buffer{})
		require.ErrorIs(t, err, lineshape.ErrShape)
		assert.Empty(t, *asked)
	})
}

func Test_headShape(t *testing.T) {
	t.Parallel()

	t.Run("head の木の形を、作業ツリーではなく object から読む", func(t *testing.T) {
		t.Parallel()
		r := newSourceRepo(t)
		got, err := headShape(git, r.dir, r.head)
		require.NoError(t, err)
		assert.Equal(t, lineshape.Bundled, got)
	})
}
