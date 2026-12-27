package lineshape

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

const (
	pushOn     = "on:\n  pull_request:\n  push:\n    branches: [x]\njobs: {}\n" // remover:line
	dispatchOn = "on:\n  pull_request:\n  workflow_dispatch:\njobs: {}\n"
	bothOn     = "on: [push, workflow_dispatch]\njobs: {}\n"
	plain      = `{"checks": [{"name": "a", "future_key": 1}]}`
	selecting  = `{"checks": [{"name": "a"}, {"name": "b", "select": "removal"}]}`

	verifyPath  = workflows + VerifyWorkflow
	gatePath    = workflows + GateWorkflow
	removalPath = workflows + RemovalWorkflow
	toolFile    = "scripts/release/sample-remove/main.go" // remover:line
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// treeOf は、files だけを持つ commit を作り、git を起動する関数と SHA を返します。
func treeOf(t *testing.T, files map[string]string) (func(args ...string) (string, error), string) {
	t.Helper()
	dir := t.TempDir()
	gitT(t, dir, "init", "-q")
	for p, body := range files {
		full := filepath.Join(dir, p)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
	}
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "c")
	return func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}, gitT(t, dir, "rev-parse", "HEAD")
}

func Test_Of(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		files map[string]string
		want  Shape
	}{
		"その形で道具を外した木":    {map[string]string{verifyPath: "x", checksdecl.File: plain}, Bundled},
		"別に持つ形から道具を外した木": {map[string]string{gatePath: "x", checksdecl.File: plain}, Stripped},
		// remover:begin
		"線の検証が取り除きの結果も受け取る木": {map[string]string{verifyPath: "x", removalPath: pushOn, toolFile: "x", checksdecl.File: selecting}, Bundled},
		"取り除きの検証を別に持つ木":      {map[string]string{gatePath: "x", removalPath: dispatchOn, toolFile: "x", checksdecl.File: selecting}, Separate},
		// remover:end
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, sha := treeOf(t, c.files)
			got, err := Of(run, sha)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, c := range map[string]struct {
		files map[string]string
		want  error
	}{
		"別に持つ形で、道具だけが無い木":        {map[string]string{gatePath: "x", removalPath: dispatchOn, checksdecl.File: selecting}, ErrShape},
		"どの形でもない木（線の検証が無い）":      {map[string]string{checksdecl.File: plain}, ErrShape},
		"検査の宣言が無い木":              {map[string]string{gatePath: "x"}, ErrRead},
		"検査の宣言が JSON でない木":       {map[string]string{gatePath: "x", checksdecl.File: "{"}, ErrRead},
		"取り除きの検証の on: を読めない木":    {map[string]string{gatePath: "x", removalPath: "jobs: {}\n", checksdecl.File: selecting}, ErrRead},
		"取り除きの検証が YAML として読めない木": {map[string]string{gatePath: "x", removalPath: "on: [\n", checksdecl.File: selecting}, ErrRead},
	} {
		t.Run(name+"は落とす", func(t *testing.T) {
			t.Parallel()
			run, sha := treeOf(t, c.files)
			got, err := Of(run, sha)
			require.ErrorIs(t, err, c.want)
			assert.Zero(t, got)
		})
	}

	t.Run("無い commit は読めない", func(t *testing.T) {
		t.Parallel()
		run, _ := treeOf(t, map[string]string{checksdecl.File: plain})
		_, err := Of(run, strings.Repeat("0", 40))
		require.ErrorIs(t, err, ErrRead)
	})
	t.Run("blob を読めなければ、形を決めない", func(t *testing.T) {
		t.Parallel()
		run, sha := treeOf(t, map[string]string{verifyPath: "x", checksdecl.File: plain})
		_, err := Of(func(args ...string) (string, error) {
			if args[0] == "cat-file" {
				return "", xerrors.New("壊れた object")
			}
			return run(args...)
		}, sha)
		require.ErrorIs(t, err, ErrRead)
	})
}

func Test_facts_shape(t *testing.T) {
	t.Parallel()

	for name, f := range map[string]facts{
		"線の検証が2つとも在る":              {verify: true, gate: true},
		"旧い線の検証で、取り除きの検証が手動":       {verify: true, removal: true, tool: true, selects: true, dispatch: true},
		"旧い線の検証で、取り除きの検証が両方で起動":    {verify: true, removal: true, tool: true, selects: true, push: true, dispatch: true},
		"旧い線の検証で、道具だけが残る":          {verify: true, tool: true},
		"旧い線の検証で、取り除きの検証だけが残る":     {verify: true, removal: true, push: true},
		"旧い線の検証で、取り除きの検査の宣言だけが残る":  {verify: true, selects: true},
		"新しい線の検証で、取り除きの検証が push":   {gate: true, removal: true, tool: true, selects: true, push: true},
		"新しい線の検証で、取り除きの検証が両方で起動":   {gate: true, removal: true, tool: true, selects: true, push: true, dispatch: true},
		"新しい線の検証で、取り除きの検証がどちらでもない": {gate: true, removal: true, tool: true, selects: true},
		"新しい線の検証で、道具だけが残る":         {gate: true, tool: true},
		"新しい線の検証で、取り除きの検証だけが残る":    {gate: true, removal: true, dispatch: true},
		"新しい線の検証で、取り除きの検査の宣言だけが残る": {gate: true, selects: true},
	} {
		t.Run(name+"木は、どの形でもない", func(t *testing.T) {
			t.Parallel()
			got, err := f.shape()
			require.ErrorIs(t, err, ErrShape)
			assert.Zero(t, got)
		})
	}
}

func Test_Shape_LineWorkflow(t *testing.T) {
	t.Parallel()
	assert.Equal(t, VerifyWorkflow, Bundled.LineWorkflow())
	assert.Equal(t, GateWorkflow, Separate.LineWorkflow())
	assert.Equal(t, GateWorkflow, Stripped.LineWorkflow())
	assert.Empty(t, Shape(0).LineWorkflow())
}

func Test_entries(t *testing.T) {
	t.Parallel()

	t.Run("形を決めるファイルの blob だけを返す", func(t *testing.T) {
		t.Parallel()
		blobs, tool, err := entries("100644 blob aa\t" + gatePath + "\x00100644 blob bb\tREADME.md\x00")
		require.NoError(t, err)
		assert.False(t, tool)
		assert.Equal(t, map[string]string{gatePath: "aa"}, blobs)
	})
	// remover:begin
	t.Run("道具の置き場の下にファイルが在れば、道具が在る", func(t *testing.T) {
		t.Parallel()
		_, tool, err := entries("100755 blob cc\t" + toolFile + "\x00")
		require.NoError(t, err)
		assert.True(t, tool)
	})
	t.Run("名前の頭が同じだけの置き場は、道具と読まない", func(t *testing.T) {
		t.Parallel()
		_, tool, err := entries("100644 blob aa\tscripts/release/sample-remove-x/main.go\x00")
		require.NoError(t, err)
		assert.False(t, tool)
	})
	// remover:end
	for name, listing := range map[string]string{
		"空の一覧":               "",
		"欄の足りない項目":           "100644 blob\t" + gatePath + "\x00",
		"symlink の workflow": "120000 blob aa\t" + gatePath + "\x00",
	} {
		t.Run(name+"は読めない", func(t *testing.T) {
			t.Parallel()
			_, _, err := entries(listing)
			require.ErrorIs(t, err, ErrRead)
		})
	}
}

func Test_events(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want []string
	}{
		"文字列":     {"on: push\n", []string{"push"}},
		"列":       {bothOn, []string{"push", "workflow_dispatch"}},
		"mapping": {dispatchOn, []string{"pull_request", "workflow_dispatch"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := events(c.src)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
	for name, src := range map[string]string{
		"on: が無い":       "jobs: {}\n",
		"on: が空":        "on:\njobs: {}\n",
		"列の要素が文字列でない":   "on: [[push]]\n",
		"on: を2つ持つ":     "on: push\non: workflow_dispatch\n",
		"別名（alias）で書いた": "x: &e [push]\non: *e\n",
	} {
		t.Run(name+"なら誤り", func(t *testing.T) {
			t.Parallel()
			_, err := events(src)
			require.Error(t, err)
		})
	}
}

func Test_hasSelect(t *testing.T) {
	t.Parallel()

	got, err := hasSelect(plain)
	require.NoError(t, err, "知らない鍵が在っても読む")
	assert.False(t, got)
	got, err = hasSelect(selecting)
	require.NoError(t, err)
	assert.True(t, got)
	for name, src := range map[string]string{"JSON でない": "x", "検査が0件": `{"checks": []}`, "checks が無い": `{}`} {
		t.Run(name+"なら読めない", func(t *testing.T) {
			t.Parallel()
			_, err := hasSelect(src)
			require.ErrorIs(t, err, ErrRead)
		})
	}
}
