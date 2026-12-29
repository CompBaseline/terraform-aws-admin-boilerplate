package main

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/fakeexec"
	"scripts/lib/gitenv"
)

var (
	sha1s = strings.Repeat("1", 40)
	sha2s = strings.Repeat("2", 40)
)

func Test_withoutToken(t *testing.T) {
	t.Parallel()
	in := []string{"A=1", "GH_TOKEN=x", "GITHUB_TOKEN=y", "MAKEFLAGS= -- GH_TOKEN=x", "MFLAGS=-k", "GH_TOKENS=z"}
	assert.Equal(t, []string{"A=1", "GH_TOKENS=z"}, withoutToken(in))
	assert.Len(t, in, 6, "渡した一覧を変えない")
}

func Test_remoteEnv(t *testing.T) {
	t.Parallel()

	t.Run("token が在れば、server への header だけに載せ、変数そのものは渡さない", func(t *testing.T) {
		t.Parallel()
		env, err := remoteEnv([]string{"PATH=" + os.Getenv("PATH"), "GH_TOKEN=secret", "GITHUB_SERVER_URL=https://ghe.example.com"})
		require.NoError(t, err)
		assert.Contains(t, env, "GIT_CONFIG_COUNT=1")
		assert.Contains(t, env, "GIT_CONFIG_KEY_0=http.https://ghe.example.com/.extraheader")
		assert.Contains(t, env, "GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:secret")))
		assert.NotContains(t, strings.Join(env, "\n"), "secret")
	})

	t.Run("server が無いか空なら、github.com への header にする", func(t *testing.T) {
		t.Parallel()
		env, err := remoteEnv([]string{"PATH=" + os.Getenv("PATH"), "GH_TOKEN=secret", "GITHUB_SERVER_URL="})
		require.NoError(t, err)
		assert.Contains(t, env, "GIT_CONFIG_KEY_0=http.https://github.com/.extraheader")
	})

	for name, extra := range map[string][]string{"無い": nil, "空": {"GH_TOKEN="}} {
		t.Run("token が"+name+"なら、header を足さない", func(t *testing.T) {
			t.Parallel()
			env, err := remoteEnv(append([]string{"PATH=" + os.Getenv("PATH")}, extra...))
			require.NoError(t, err)
			assert.NotContains(t, strings.Join(env, "\n"), "GIT_CONFIG_COUNT")
			assert.Contains(t, env, "GIT_TERMINAL_PROMPT=0")
		})
	}
}

// Test_realExec_token は、t.Setenv を使うので並べない。
func Test_realExec_token(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-a")
	t.Setenv("GITHUB_TOKEN", "secret-b")
	t.Setenv("MAKEFLAGS", " -- GH_TOKEN=secret-c")
	t.Setenv("MFLAGS", "secret-d")

	bin := filepath.Join(t.TempDir(), "tool")
	fakeexec.Write(t, bin, "#!/bin/sh\nenv\n", 0o700)
	out, code, err := realExec(bin, t.TempDir(), []string{"X=1"})
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Contains(t, out, "X=1")
	assert.NotContains(t, out, "secret-")

	dir := t.TempDir()
	gitT(t, dir, "init", "-q")
	gitT(t, dir, "config", "alias.showenv", "!env")
	b, err := realGit(dir, "showenv")
	require.NoError(t, err)
	assert.NotContains(t, string(b), "secret-")
}

// Test_realBuild_token は、build が起動する go の環境に token が無いことを、PATH の先頭に置いた go で見ます。
func Test_realBuild_token(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "env")
	fakeexec.Write(t, filepath.Join(bin, "go"), "#!/bin/sh\nenv >'"+log+"'\n", 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "secret-a")
	t.Setenv("GITHUB_TOKEN", "secret-b")
	t.Setenv("MAKEFLAGS", " -- GH_TOKEN=secret-c")
	t.Setenv("MFLAGS", "secret-d")
	src := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(src, "scripts", "release", toolOrder), 0o750))
	require.NoError(t, realBuild(src, toolOrder, filepath.Join(t.TempDir(), "o")))
	got, err := os.ReadFile(log) //nolint:gosec // テストの一時ディレクトリ
	require.NoError(t, err)
	assert.Contains(t, string(got), "GOWORK=off")
	assert.NotContains(t, string(got), "secret-")
}

func Test_parseRefs(t *testing.T) {
	t.Parallel()

	t.Run("名前ごとの SHA を返す", func(t *testing.T) {
		t.Parallel()
		got, err := parseRefs(sha1s+"\trefs/heads/a\n"+sha2s+"\trefs/heads/release/v1.0.0\n", "\t", headsPrefix)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"a": sha1s, "release/v1.0.0": sha2s}, got)
	})

	t.Run("git が名前に許す ASCII の外の空白は読む", func(t *testing.T) {
		t.Parallel()
		got, err := parseRefs(sha1s+"\trefs/heads/作業\u3000中\n", "\t", headsPrefix)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"作業\u3000中": sha1s}, got)
	})

	for name, out := range map[string]string{
		"0件":      "",
		"途中で切れた行": sha1s + "\trefs/heads/a\n" + sha2s[:10],
		"ブランチ名の途中で切れた最終行": sha1s + "\trefs/heads/a\n" + sha2s + "\trefs/heads/devel",
		"余分な列を持つ行":        sha1s + "\trefs/heads/a\n" + sha2s + "\trefs/heads/develop\tx\n",
		"名前に空白を持つ行":       sha1s + "\trefs/heads/develop x\n",
		"行末に CR を持つ行":     sha1s + "\trefs/heads/develop\r\n",
		"SHA が短い":         sha1s[:39] + "\trefs/heads/a\n",
		"ブランチでない ref":     sha1s + "\trefs/tags/a\n",
		"名前が空":            sha1s + "\trefs/heads/\n",
		"空の行を挟む":          sha1s + "\trefs/heads/a\n\n" + sha2s + "\trefs/heads/b\n",
		"同じ名前の重複":         sha1s + "\trefs/heads/a\n" + sha1s + "\trefs/heads/a\n",
	} {
		t.Run(name+"は読み切れないとする", func(t *testing.T) {
			t.Parallel()
			_, err := parseRefs(out, "\t", headsPrefix)
			require.ErrorIs(t, err, errRemote)
		})
	}
}

func Test_notRefRune(t *testing.T) {
	t.Parallel()
	for _, r := range " \t\r\x00\x7f" {
		assert.True(t, notRefRune(r), "%q", r)
	}
	for _, r := range "a/-._あ\u0080\u00a0\u3000" {
		assert.False(t, notRefRune(r), "%q", r)
	}
}

// FuzzParseRefs は、任意の出力で panic せず、受け入れたときは行と名前がちょうど対応することを確かめます。
func FuzzParseRefs(f *testing.F) {
	f.Add(sha1s + "\trefs/heads/a\n" + sha2s + "\trefs/heads/release/v1.0.0\n")
	f.Add(sha1s + "\trefs/heads/devel")
	f.Add(sha1s + "\trefs/heads/a\tb\n")
	f.Add("\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, out string) {
		refs, err := parseRefs(out, "\t", headsPrefix)
		if err != nil {
			require.ErrorIs(t, err, errRemote)
			return
		}
		require.Len(t, refs, strings.Count(out, "\n"))
		for name, sha := range refs {
			require.Contains(t, out, sha+"\t"+headsPrefix+name+"\n")
		}
	})
}

func refsDeps(remote string, remoteErr error, local string, localErr error) deps {
	return deps{
		lsRemote: func(string) ([]byte, error) { return []byte(remote), remoteErr },
		git:      func(string, ...string) ([]byte, error) { return []byte(local), localErr },
	}
}

func Test_agreedTips(t *testing.T) {
	t.Parallel()
	remote := sha1s + "\trefs/heads/admin\n" + sha2s + "\trefs/heads/feature/x\n"
	local := sha1s + " refs/remotes/origin/admin\n" + sha1s + " refs/remotes/origin/HEAD\n" + sha1s + " refs/remotes/origin/feature/x\n"

	t.Run("判定するブランチが一致すれば、ほかのブランチの違いは問わない", func(t *testing.T) {
		t.Parallel()
		got, err := agreedTips(refsDeps(remote, nil, local, nil), "", []string{"admin", "develop"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"admin": sha1s}, got, "どちらにも無い develop は、無いと読む")
	})

	for name, d := range map[string]deps{
		"SHA が違う":             refsDeps(sha2s+"\trefs/heads/admin\n", nil, local, nil),
		"remote だけに在る":        refsDeps(remote, nil, sha1s+" refs/remotes/origin/x\n", nil),
		"手元だけに在る":             refsDeps(sha1s+"\trefs/heads/x\n", nil, local, nil),
		"remote を起動できない":      refsDeps("", os.ErrPermission, local, nil),
		"行を出した後に remote が落ちる": refsDeps(remote, os.ErrClosed, local, nil),
		"remote が0件":          refsDeps("", nil, local, nil),
		"手元の一覧を読めない":          refsDeps(remote, nil, local, os.ErrPermission),
		"手元が0件":               refsDeps(remote, nil, "", nil),
	} {
		t.Run(name+"なら失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := agreedTips(d, "", []string{"admin"})
			require.ErrorIs(t, err, errRemote)
		})
	}
}

func Test_targetsOf_pinned(t *testing.T) {
	t.Parallel()
	r, base, merge := world(t, baseTree(), baseTree(), baseTree())
	agreed := gitT(t, r.dir, "rev-parse", "refs/remotes/origin/admin")
	d := okTools().deps()
	git := d.git
	d.git = func(dir string, args ...string) ([]byte, error) {
		out, err := git(dir, args...)
		if args[0] == "for-each-ref" {
			r.tips(map[string]string{"admin": merge})
		}
		return out, err
	}
	require.NotEqual(t, agreed, merge)
	got, err := targetsOf(d, r.dir, t.TempDir(), base, merge)
	require.NoError(t, err)
	assert.Equal(t, agreed, got[0].tip, "照合の後に手元の参照が動いても、照合した SHA を使う")
}

func Test_realLsRemote(t *testing.T) {
	t.Parallel()

	t.Run("origin のブランチだけを、手元の参照に依らず返す", func(t *testing.T) {
		t.Parallel()
		origin := newRepo(t)
		sha := origin.commit(baseTree())
		gitT(t, origin.dir, "branch", "develop")
		gitT(t, origin.dir, "tag", "v1.0.0")
		dir := t.TempDir()
		gitT(t, dir, "init", "-q")
		gitT(t, dir, "remote", "add", "origin", origin.dir)
		got, err := remoteBranches(deps{lsRemote: realLsRemote}, dir)
		require.NoError(t, err)
		assert.Len(t, got, 2)
		assert.Equal(t, sha, got["develop"])
	})

	t.Run("origin が無ければ失敗する", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		gitT(t, dir, "init", "-q")
		_, err := realLsRemote(dir)
		var ee *exec.ExitError
		require.ErrorAs(t, err, &ee)
	})
}

// Test_realLsRemote_isolation は、git の環境を切り離せなければ、remote を読まずに失敗することを、PATH の先頭に置いた git で見ます。
func Test_realLsRemote_isolation(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls")
	fakeexec.Write(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$1\" >>'"+log+"'\n", 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := realLsRemote(t.TempDir())
	require.ErrorIs(t, err, gitenv.ErrNames)
	calls, err := os.ReadFile(log) //nolint:gosec // テストの一時ディレクトリ
	require.NoError(t, err)
	assert.NotContains(t, string(calls), "ls-remote")
}

func Test_remoteBranches(t *testing.T) {
	t.Parallel()
	got, err := remoteBranches(refsDeps(sha1s+"\trefs/heads/admin\n", nil, "", nil), "")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"admin": sha1s}, got)

	_, err = remoteBranches(refsDeps(sha1s+"\trefs/heads/admin\n", os.ErrClosed, "", nil), "")
	require.ErrorIs(t, err, errRemote, "行を返していても、失敗した読み取りは使わない")
}

func Test_localBranches(t *testing.T) {
	t.Parallel()
	got, err := localBranches(refsDeps("", nil, sha1s+" refs/remotes/origin/admin\n"+sha2s+" refs/remotes/origin/HEAD\n", nil), "")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"admin": sha1s}, got)

	_, err = localBranches(refsDeps("", nil, "", os.ErrPermission), "")
	require.ErrorIs(t, err, errRemote)
}

func Test_orNone(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "無し", orNone(""))
	assert.Equal(t, sha1s, orNone(sha1s))
}
