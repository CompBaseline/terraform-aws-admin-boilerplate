package publishedrelease

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitIn は、一時リポジトリに対して git を実行します。ホストの設定に左右されないよう
// 著者と署名を固定します。
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()

	base := []string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}

	//nolint:gosec // 引数は本ファイル内のリテラルと t.TempDir のパス
	out, err := exec.CommandContext(t.Context(), "git", append(base, args...)...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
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

// gitOut は、一時リポジトリに対して git を実行し、標準出力の前後の空白を除いて返します。
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()

	//nolint:gosec // 引数は本ファイル内のリテラルと t.TempDir のパス
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).Output()
	require.NoError(t, err)

	return strings.TrimSpace(string(out))
}

//nolint:paralleltest // t.Chdir でプロセスの作業ディレクトリを変えるため並列化不可
func TestRemoteRef(t *testing.T) {
	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("origin のブランチの先頭を返す", func(t *testing.T) {
		dir := newRepo(t)
		t.Chdir(dir)
		got, found, err := RemoteRef("refs/heads/production")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, gitOut(t, dir, "rev-parse", "HEAD"), got)
	})

	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("annotated tag は commit まで剥がして返す", func(t *testing.T) {
		dir := newRepo(t)
		gitIn(t, dir, "-c", "tag.gpgsign=false", "tag", "-a", "v9.9.9", "-m", "x")
		t.Chdir(dir)
		got, found, err := RemoteRef("refs/tags/v9.9.9")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, gitOut(t, dir, "rev-parse", "HEAD"), got)
	})

	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("無い ref は誤りでなく無いと返す", func(t *testing.T) {
		t.Chdir(newRepo(t))
		_, found, err := RemoteRef("refs/heads/release/v9.9.9")
		require.NoError(t, err)
		assert.False(t, found)
	})

	// **exit code 2 だけが「無い」である。** 照会の失敗を「無い」と読むと、在る線へ向かって進む。
	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("origin を解決できなければ無いと読まずに ErrRemoteRef", func(t *testing.T) {
		dir := newRepo(t)
		t.Chdir(dir)
		gitIn(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "no-such-repo"))
		_, found, err := RemoteRef("refs/heads/production")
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

//nolint:paralleltest // t.Chdir でプロセスの作業ディレクトリを変えるため並列化不可
func TestHost(t *testing.T) {
	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("ホストの git で、origin のタグを取り寄せて読む", func(t *testing.T) {
		origin := newRepo(t)
		gitIn(t, origin, "-c", "tag.gpgsign=false", "tag", "-a", "v9.9.9", "-m", "x")
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", origin)
		t.Chdir(dir)

		require.NoError(t, Host().FetchTags())
		out, err := Host().Output("git", "tag")
		require.NoError(t, err)
		assert.Equal(t, "v9.9.9\n", out)
		_, found, err := Host().RemoteRef("refs/tags/v9.9.9")
		require.NoError(t, err)
		assert.True(t, found)
	})

	//nolint:paralleltest // 親が t.Chdir を使うため並列化不可
	t.Run("取り寄せられなければ誤り", func(t *testing.T) {
		dir := newRepo(t)
		gitIn(t, dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "no-such-repo"))
		t.Chdir(dir)
		require.Error(t, Host().FetchTags())
	})
}
