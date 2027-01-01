package publishedrelease

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitIn は、一時リポジトリに対して git を実行し、標準出力の前後の空白を除いて返します。ホストの設定に左右されないよう
// 著者と署名を固定します。
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	base := []string{"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}
	out, err := output(dir, "git", append(base, args...)...)
	require.NoError(t, err, ExitStderr(err))

	return strings.TrimSpace(out)
}

// newRepo は、origin を自分自身へ向けた production ブランチ 1 本のリポジトリを用意します。
// origin がローカルパスなので、fetch も ls-remote も実際の GitHub には触れません。
func newRepo(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "production")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("x\n"), 0o600))
	gitIn(t, dir, "add", "README.md")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	gitIn(t, dir, "remote", "add", "origin", dir)
	gitIn(t, dir, "fetch", "-q", "--tags", "origin")

	return dir
}

func Test_remoteRef(t *testing.T) {
	t.Parallel()

	t.Run("origin のブランチの先頭を返す", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		got, found, err := Host(dir).RemoteRef("refs/heads/production")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, gitIn(t, dir, "rev-parse", "HEAD"), got)
	})

	t.Run("annotated tag は commit まで剥がして返す", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		gitIn(t, dir, "tag", "-a", "v9.9.9", "-m", "x")
		got, found, err := Host(dir).RemoteRef("refs/tags/v9.9.9")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, gitIn(t, dir, "rev-parse", "HEAD"), got)
	})

	t.Run("無い ref は誤りでなく無いと返す", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		_, found, err := Host(dir).RemoteRef("refs/heads/release/v9.9.9")
		require.NoError(t, err)
		assert.False(t, found)
	})

	// **exit code 2 だけが「無い」である。** 照会の失敗を「無い」と読むと、在る線へ向かって進む。
	t.Run("origin を解決できなければ無いと読まずに ErrRemoteRef", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "no-such-repo"))
		_, found, err := Host(dir).RemoteRef("refs/heads/production")
		require.ErrorIs(t, err, ErrRemoteRef)
		assert.False(t, found)
	})
}

func Test_parseLsRemote(t *testing.T) {
	t.Parallel()

	two := strings.Repeat("2", 40)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前がちょうど ref の行の commit を返す", func(t *testing.T) {
			t.Parallel()
			got, found, err := parseLsRemote(fakeSHA+"\t"+lineRef+"\n", lineRef)
			require.NoError(t, err)
			assert.True(t, found)
			assert.Equal(t, fakeSHA, got)
		})

		t.Run("annotated tag は剥がす前の行と剥がした行から commit を返す", func(t *testing.T) {
			t.Parallel()
			got, found, err := parseLsRemote(two+"\t"+tagRef+"\n"+fakeSHA+"\t"+tagRef+"^{}\n", tagRef)
			require.NoError(t, err)
			assert.True(t, found)
			assert.Equal(t, fakeSHA, got)
		})

		t.Run("同じ ref が同じ commit で繰り返しても受け付ける", func(t *testing.T) {
			t.Parallel()
			got, _, err := parseLsRemote(fakeSHA+"\t"+lineRef+"\n"+fakeSHA+"\t"+lineRef+"\n", lineRef)
			require.NoError(t, err)
			assert.Equal(t, fakeSHA, got)
		})

		t.Run("空の出力なら無いと返す", func(t *testing.T) {
			t.Parallel()
			_, found, err := parseLsRemote("", lineRef)
			require.NoError(t, err)
			assert.False(t, found)
		})

		t.Run("形の正しい別の ref だけなら無いと返す", func(t *testing.T) {
			t.Parallel()
			_, found, err := parseLsRemote(fakeSHA+"\trefs/heads/x/refs/heads/release/v1.3.0\n", lineRef)
			require.NoError(t, err)
			assert.False(t, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, out := range map[string]string{
			"改行だけ":                  "\n",
			"空白だけの行":                " \n",
			"タブだけの行":                "\t\n",
			"途中の空行":                 fakeSHA + "\t" + lineRef + "\n\n",
			"commit の形でない値":         "abc\t" + lineRef + "\n",
			"タブの無い行":                fakeSHA + " " + lineRef + "\n",
			"名前の無い行":                fakeSHA + "\t\n",
			"名前の末尾に CR":             fakeSHA + "\t" + lineRef + "\r\n",
			"名前の末尾に空白":              fakeSHA + "\t" + lineRef + " \n",
			"関係の無い ref の名前の末尾に CR":  fakeSHA + "\trefs/heads/other\r\n" + fakeSHA + "\t" + lineRef + "\n",
			"関係の無い ref の壊れた行":       "zzz\trefs/heads/other\n" + fakeSHA + "\t" + lineRef + "\n",
			"同じ ref が違う commit で2つ": fakeSHA + "\t" + lineRef + "\n" + two + "\t" + lineRef + "\n",
			"剥がした行が違う commit で2つ":   two + "\t" + tagRef + "\n" + fakeSHA + "\t" + tagRef + "^{}\n" + two + "\t" + tagRef + "^{}\n",
			"剥がす前の行の無い剥がした行":        fakeSHA + "\t" + tagRef + "^{}\n",
		} {
			t.Run(name+"なら ErrRemoteRef", func(t *testing.T) {
				t.Parallel()
				ref := lineRef
				if strings.Contains(out, tagRef) {
					ref = tagRef
				}
				_, _, err := parseLsRemote(out, ref)
				require.ErrorIs(t, err, ErrRemoteRef)
			})
		}
	})
}

func TestOutput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		// 出力はタグ一覧と作業ツリーの汚れ判定の入力になるため、加工せずに渡す。
		t.Run("標準出力をそのまま返す", func(t *testing.T) {
			t.Parallel()
			got, err := Output("echo", "hello")
			require.NoError(t, err)
			assert.Equal(t, "hello\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗したコマンドは引数まで含めて返す", func(t *testing.T) {
			t.Parallel()
			got, err := Output("git", "no-such-subcommand")
			require.Error(t, err)
			assert.Empty(t, got)
			assert.Contains(t, err.Error(), "failed: git no-such-subcommand")
		})

		// `gh api --include` は失敗しても状態行を標準出力に出す。それを読めないと 422 を見分けられない。
		t.Run("失敗しても、それまでの標準出力を誤りと一緒に返し、標準エラー出力は誤りが持つ", func(t *testing.T) {
			t.Parallel()
			got, err := Output("sh", "-c", "echo HTTP/2.0 422 x; echo boom >&2; exit 1")
			require.Error(t, err)
			assert.Equal(t, "HTTP/2.0 422 x\n", got)
			assert.Equal(t, "boom\n", ExitStderr(err))
		})
	})
}

func Test_output(t *testing.T) {
	t.Parallel()

	t.Run("渡したディレクトリで走らせる", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		got, err := output(dir, "git", "rev-parse", "--show-prefix", "--is-inside-work-tree")
		require.NoError(t, err)
		assert.Equal(t, "\ntrue\n", got)
		_, err = output(t.TempDir(), "git", "rev-parse", "--is-inside-work-tree")
		require.Error(t, err)
	})
}

func TestExitStderr(t *testing.T) {
	t.Parallel()

	t.Run("終了したコマンドの誤りなら標準エラー出力を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "gh: x (HTTP 422)\n", ExitStderr(ghExit("gh: x (HTTP 422)")))
	})

	t.Run("ほかの誤りなら空を返す", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, ExitStderr(errFakeCommand))
		assert.Empty(t, ExitStderr(nil))
	})
}

func TestHost(t *testing.T) {
	t.Parallel()

	t.Run("ホストの git で、origin のタグを取り寄せて読む", func(t *testing.T) {
		t.Parallel()
		origin := newRepo(t)
		gitIn(t, origin, "tag", "-a", "v9.9.9", "-m", "x")
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", origin)

		gitIn(t, origin, "tag", "other")

		require.NoError(t, Host(dir).FetchTag("v9.9.9"))
		out, err := Host(dir).Output("git", "tag")
		require.NoError(t, err)
		assert.Equal(t, "v9.9.9\n", out, "名指したタグだけを取り寄せる")
		_, found, err := Host(dir).RemoteRef("refs/tags/v9.9.9")
		require.NoError(t, err)
		assert.True(t, found)
	})

	t.Run("手元に違う同名のタグが在れば、書き換えずに誤り", func(t *testing.T) {
		t.Parallel()
		origin := newRepo(t)
		gitIn(t, origin, "tag", "-a", "v9.9.9", "-m", "origin")
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", origin)
		gitIn(t, dir, "tag", "-a", "v9.9.9", "-m", "local")
		before := gitIn(t, dir, "rev-parse", "refs/tags/v9.9.9")

		require.Error(t, Host(dir).FetchTag("v9.9.9"))
		assert.Equal(t, before, gitIn(t, dir, "rev-parse", "refs/tags/v9.9.9"))
	})

	t.Run("取り寄せられなければ誤り", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "no-such-repo"))
		require.Error(t, Host(dir).FetchTag("v9.9.9"))
	})
}

func TestFetchTagArgs(t *testing.T) {
	t.Parallel()

	t.Run("名指したタグだけを、手元の同名のタグを書き換えない refspec で取り寄せる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"fetch", "--no-tags", "origin", "refs/tags/v1.2.4:refs/tags/v1.2.4"}, FetchTagArgs("v1.2.4"))
	})
}

func TestRemoteTags(t *testing.T) {
	t.Parallel()

	t.Run("origin のタグだけを名前の順に返し、手元にだけ在るタグを数えない", func(t *testing.T) {
		t.Parallel()
		origin := newRepo(t)
		gitIn(t, origin, "tag", "-a", "v0.2.0", "-m", "x")
		gitIn(t, origin, "tag", "light")
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", origin)
		gitIn(t, dir, "tag", "-a", "v0.9.0", "-m", "local")

		head := gitIn(t, origin, "rev-parse", "HEAD")
		got, err := RemoteTags(Host(dir).Output)
		require.NoError(t, err)
		assert.Equal(t, []RemoteTag{
			{Name: "light", Object: head, Commit: head},
			{Name: "v0.2.0", Object: gitIn(t, origin, "rev-parse", "refs/tags/v0.2.0"), Commit: head},
		}, got)
	})

	t.Run("タグが1つも無ければ、誤りでなく空", func(t *testing.T) {
		t.Parallel()
		got, err := RemoteTags(Host(newRepo(t)).Output)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	// 照会の失敗を「タグが無い」と読むと、既に在る版を打ち直す。
	t.Run("origin を読めなければ、空と読まずに ErrRemoteRef", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "no-such-repo"))
		_, err := RemoteTags(Host(dir).Output)
		require.ErrorIs(t, err, ErrRemoteRef)
	})
}

func Test_parseTags(t *testing.T) {
	t.Parallel()

	two := strings.Repeat("2", 40)

	t.Run("annotated tag の object と剥がした commit を分けて返す", func(t *testing.T) {
		t.Parallel()
		got, err := parseTags(two + "\t" + tagRef + "\n" + fakeSHA + "\t" + tagRef + "^{}\n")
		require.NoError(t, err)
		assert.Equal(t, []RemoteTag{{Name: "v1.2.4", Object: two, Commit: fakeSHA}}, got)
	})

	for name, out := range map[string]string{
		"空の行":           "\n",
		"タグでない ref":     fakeSHA + "\t" + lineRef + "\n",
		"名前の無いタグ":       fakeSHA + "\trefs/tags/\n",
		"剥がした行だけのタグ":    fakeSHA + "\t" + tagRef + "^{}\n",
		"正しい行の後の壊れた行":   fakeSHA + "\t" + tagRef + "\n" + "broken\n",
		"違う object の重複": fakeSHA + "\t" + tagRef + "\n" + two + "\t" + tagRef + "\n",
	} {
		t.Run(name+"なら ErrRemoteRef", func(t *testing.T) {
			t.Parallel()
			_, err := parseTags(out)
			require.ErrorIs(t, err, ErrRemoteRef)
		})
	}
}

func Test_splitTagLine(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		line string
		peel bool
	}{
		"ref の行":  {fakeSHA + "\t" + tagRef, false},
		"剥がした先の行": {fakeSHA + "\t" + tagRef + "^{}", true},
	} {
		t.Run(name+"を、object と refs/tags/ を除いた名前に分ける", func(t *testing.T) {
			t.Parallel()
			sha, tag, peel, err := splitTagLine(tc.line)
			require.NoError(t, err)
			assert.Equal(t, fakeSHA, sha)
			assert.Equal(t, "v1.2.4", tag)
			assert.Equal(t, tc.peel, peel)
		})
	}

	for name, line := range map[string]string{
		"壊れた行": "broken", "タグでない ref": fakeSHA + "\t" + lineRef,
		"名前の無いタグ": fakeSHA + "\trefs/tags/", "名前の無い、剥がした先の行": fakeSHA + "\trefs/tags/^{}",
	} {
		t.Run(name+"なら ErrRemoteRef", func(t *testing.T) {
			t.Parallel()
			_, _, _, err := splitTagLine(line)
			require.ErrorIs(t, err, ErrRemoteRef)
		})
	}
}

func Test_splitRefLine(t *testing.T) {
	t.Parallel()

	t.Run("object と ref の名前に分ける", func(t *testing.T) {
		t.Parallel()
		sha, name, err := splitRefLine(fakeSHA + "\t" + tagRef)
		require.NoError(t, err)
		assert.Equal(t, fakeSHA, sha)
		assert.Equal(t, tagRef, name)
	})

	for name, line := range map[string]string{"タブが無い": fakeSHA + " " + tagRef, "object の形でない": "abc\t" + tagRef, "名前に CR": fakeSHA + "\t" + tagRef + "\r"} {
		t.Run(name+"なら ErrRemoteRef", func(t *testing.T) {
			t.Parallel()
			_, _, err := splitRefLine(line)
			require.ErrorIs(t, err, ErrRemoteRef)
		})
	}
}
