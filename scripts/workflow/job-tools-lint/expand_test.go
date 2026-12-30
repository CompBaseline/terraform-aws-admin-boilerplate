package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/testenv"
	"scripts/lib/xerrors"
)

func TestMain(m *testing.M) {
	code := testenv.RunGitIsolated(m)
	for _, dir := range []string{fixtureDir, recorderDir} {
		if dir == "" {
			continue
		}
		if root, err := os.OpenRoot(filepath.Dir(dir)); err == nil {
			_ = root.RemoveAll(filepath.Base(dir))
			_ = root.Close()
		}
	}
	os.Exit(code)
}

var recorderDir string

// buildRecorder は、make が SHELL として起動する記録の役（この道具）を1回だけ組み、パスを返します。make は1回の展開で
// 記録の役を何度も起動するので、起動の重い -race のテストのバイナリを使わない。
var buildRecorder = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "job-tools-lint-recorder-*")
	if err != nil {
		return "", err
	}
	recorderDir = dir
	bin := filepath.Join(dir, "job-tools-lint")
	if out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		return "", xerrors.Wrap(err, string(out))
	}
	return bin, nil
})

// testExpander は、dir を木として、PATH の make と [buildRecorder] の記録の役で expander を作ります。
func testExpander(t *testing.T, dir string) *expander {
	t.Helper()
	_, err := exec.LookPath("make")
	require.NoError(t, err, "make が要ります")
	self, err := buildRecorder()
	require.NoError(t, err)
	e, err := newExpander(dir, self, t.TempDir())
	require.NoError(t, err)
	return e
}

func writeMakefile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Makefile"), []byte(content), 0o600))
	return dir
}

func Test_newExpander(t *testing.T) {
	t.Parallel()
	_, err := newExpander("/r", "/s", "/e")
	require.NoError(t, err)
	_, err = newExpander("r", "/s", "/e")
	require.ErrorIs(t, err, errExpand, "絶対パスでない")
}

func Test_expander_expandAny(t *testing.T) {
	t.Parallel()

	t.Run("make の失敗を、終了の仕方と stderr で返す", func(t *testing.T) {
		t.Parallel()
		x, err := testExpander(t, writeMakefile(t, "a:\n\t$(error broken)\n")).expandAny(context.Background(), makeInvocation{Args: []string{"a"}})
		require.NoError(t, err)
		assert.Contains(t, x.Failure, "broken")
	})

	t.Run("makefile が在れば、Makefile に代えて読む", func(t *testing.T) {
		t.Parallel()
		e := testExpander(t, writeMakefile(t, "a:\n\t@echo old\n"))
		e.makefile = filepath.Join(writeMakefile(t, "a:\n\t@echo new\n"), "Makefile")
		x, err := e.expandAny(context.Background(), makeInvocation{Args: []string{"a"}})
		require.NoError(t, err)
		assert.Equal(t, []string{"echo new"}, x.Lines)
	})

	t.Run("環境変数を記録する行は、recipe に届いた環境変数を記録する", func(t *testing.T) {
		t.Parallel()
		e := testExpander(t, writeMakefile(t, "export X = 1\n"+probeRule))
		x, err := e.expandAny(context.Background(), makeInvocation{Args: []string{probeGoal}})
		require.NoError(t, err)
		require.Len(t, x.Records, 1)
		assert.Contains(t, strings.Split(x.Records[0], "\n"), "X=1")
		assert.NotContains(t, x.Records[0], recordEnv)
	})
}

func Test_expander_database(t *testing.T) {
	t.Parallel()

	t.Run("recipe も $(shell) も実行せずに、データベースを返す", func(t *testing.T) {
		t.Parallel()
		dir := writeMakefile(t, "X := $(shell touch ran)\na: b\nb:\n\t@touch ran\n")
		got, err := testExpander(t, dir).database(context.Background(), makefileName)
		require.NoError(t, err)
		assert.Contains(t, got, "\na: b\n")
		assert.NoFileExists(t, filepath.Join(dir, "ran"))
	})

	t.Run("make が入口の無いこと以外で落ちれば errExpand", func(t *testing.T) {
		t.Parallel()
		_, err := testExpander(t, writeMakefile(t, "$(error broken)\n")).database(context.Background(), makefileName)
		require.ErrorIs(t, err, errExpand)
	})
}

func Test_recipeEnviron(t *testing.T) {
	t.Parallel()

	t.Run("記録のファイルのパスを除き、名前の順に並べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"A=1", "B=2"}, recipeEnviron([]string{"B=2", recordEnv + "=/r", "A=1"}))
	})
}

func Test_expander_expand(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		dir := writeMakefile(t, `RULESET = $(shell mise where github:x/ruleset)/r
MODE ?= container
a:
	@echo $(MODE) $(V) $$HOME
	@tflint --plugin $(RULESET) \
	--x
	@$(MAKE) b
	-@touch never-run
b:
	@echo b
`)
		e := testExpander(t, dir)
		x, err := e.expand(context.Background(), makeInvocation{Args: []string{"a", "V=v"}, Env: map[string]string{"MODE": "host"}})
		require.NoError(t, err)
		require.Len(t, x.Lines, 4)
		assert.Equal(t, "echo host v $HOME", x.Lines[0], "env が ?= に勝ち、引数の変数が届く")
		assert.Equal(t, []string{"tflint", "--plugin", "/job-tools-lint/mise-where/github:x_ruleset/r", "--x"}, strings.Fields(x.Lines[1]), "継続を1行に戻す")
		assert.Contains(t, x.Records, "mise where github:x/ruleset", "$(shell) を記録する")
		assert.NoFileExists(t, filepath.Join(dir, "never-run"), "recipe は実行しない")
		var recursive bool
		for _, r := range x.Records {
			if r == x.Lines[2] {
				recursive = true
			}
		}
		assert.True(t, recursive, "$(MAKE) の行は、実行せずに記録の役へ渡る")
	})

	// G204 の抑止の理由が言う「recipe を実行させない」を固定する。recipe の行、-n でも実行される $(MAKE) の行、$(shell) の
	// どれも走らず、子の PATH は空のディレクトリである。
	t.Run("recipe の行も子の make の行も shell 関数も実行しない", func(t *testing.T) {
		t.Parallel()
		dir := writeMakefile(t, `X := $(shell touch shell-ran)
$(info PATH=$(PATH))
a:
	@touch recipe-ran
	@$(MAKE) b; touch recursive-ran
b:
	@touch child-ran
`)
		e := testExpander(t, dir)
		x, err := e.expand(context.Background(), makeInvocation{Args: []string{"a"}})
		require.NoError(t, err)
		for _, f := range []string{"shell-ran", "recipe-ran", "recursive-ran", "child-ran"} {
			assert.NoFileExists(t, filepath.Join(dir, f))
		}
		require.NotEmpty(t, x.Lines)
		assert.Equal(t, "PATH="+e.emptyDir, x.Lines[0], "子の PATH は空のディレクトリ")
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		e := testExpander(t, writeMakefile(t, "a:\n\t@true\n"))
		_, err := e.expand(context.Background(), makeInvocation{Args: []string{"missing"}})
		require.ErrorIs(t, err, errExpand, "無い入口")

		long := writeMakefile(t, "a:\n\t@echo "+strings.Repeat("x", 17*1024*1024)+"\n")
		_, err = testExpander(t, long).expand(context.Background(), makeInvocation{Args: []string{"a"}})
		require.ErrorIs(t, err, errExpand, "読み切れない出力は、後ろの recipe を黙って捨てずに誤りにする")

		// G204 の抑止の理由と記録の役の前提を守る: 展開を制御する変数を workflow から渡せば、make を起動せずに落とす。
		dir := writeMakefile(t, "a:\n\t@touch ran\n")
		e = testExpander(t, dir)
		for _, inv := range []makeInvocation{
			{Args: []string{"a", "SHELL=/bin/sh"}},
			{Args: []string{"a", ".SHELLFLAGS=-ec"}},
			{Args: []string{"a"}, Env: map[string]string{"PATH": "/usr/bin"}},
			{Args: []string{"a"}, Env: map[string]string{"MAKEFLAGS": "-B"}},
			{Args: []string{"a"}, Env: map[string]string{recordEnv: "/x"}},
		} {
			_, err := e.expand(context.Background(), inv)
			require.ErrorIs(t, err, errExpand, "%v", inv)
		}
		assert.NoFileExists(t, filepath.Join(dir, "ran"))
	})
}

func Test_joinRecipeLines(t *testing.T) {
	t.Parallel()
	got, err := joinRecipeLines("a b \\\n c\n\nd\n")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"a", "b", "c"}, strings.Fields(got[0]))
	assert.Equal(t, "d", got[1])
	got, err = joinRecipeLines("tail\\")
	require.NoError(t, err)
	assert.Equal(t, []string{"tail"}, got, "最後の継続")
	got, err = joinRecipeLines("")
	require.NoError(t, err)
	assert.Empty(t, got)
	_, err = joinRecipeLines(strings.Repeat("x", 17*1024*1024))
	require.Error(t, err, "読み切れない行は、後ろの recipe を黙って捨てずに誤りにする")
}

func Test_splitRecords(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"a\nb", "c"}, splitRecords([]byte("a\nb\x00c\x00")))
	assert.Empty(t, splitRecords(nil))
}

func Test_recordMain(t *testing.T) {
	t.Parallel()
	rec := filepath.Join(t.TempDir(), "rec")
	require.NoError(t, os.WriteFile(rec, nil, 0o600))
	var out, errOut bytes.Buffer
	assert.Equal(t, 0, recordMain([]string{"-c", "echo x"}, rec, &out, &errOut))
	assert.Empty(t, out.String(), "一覧の外の問い合わせには何も返さない")
	assert.Equal(t, 0, recordMain([]string{"-c", "mise where a/b"}, rec, &out, &errOut))
	assert.Equal(t, "/job-tools-lint/mise-where/a_b", out.String())
	raw, err := os.ReadFile(rec)
	require.NoError(t, err)
	assert.Equal(t, []string{"echo x", "mise where a/b"}, splitRecords(raw))
	assert.Equal(t, 2, recordMain([]string{"-ec", "x"}, rec, &out, &errOut), "SHELL の引数の形が違う")
	assert.Equal(t, 2, recordMain([]string{"-c", "x"}, filepath.Join(t.TempDir(), "missing", "rec"), &out, &errOut), "記録を書けない")
}

func Test_queryAnswer(t *testing.T) {
	t.Parallel()
	v, ok := queryAnswer("mise where github:a/b 2>/dev/null")
	assert.True(t, ok)
	assert.Equal(t, "/job-tools-lint/mise-where/github:a_b", v)
	_, ok = queryAnswer("git symbolic-ref HEAD")
	assert.False(t, ok, "一覧の外は値を返さない（collectQuery が判定する）")
}

func Test_checkReserved(t *testing.T) {
	t.Parallel()
	require.NoError(t, checkReserved(makeInvocation{Args: []string{"-k", "a", "V=1"}, Env: map[string]string{"RUNNER_MODE": "host"}}))
	require.ErrorIs(t, checkReserved(makeInvocation{Args: []string{"MAKE=x"}}), errExpand)
	require.ErrorIs(t, checkReserved(makeInvocation{Env: map[string]string{"HOME": "/h"}}), errExpand)
}
