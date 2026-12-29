package main

import (
	"bytes"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/reporoot"
	"scripts/lib/testenv"
	"scripts/lib/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	missingCommand     = "gobp-repo-setup-missing-command"
	ghRepoViewCall     = `gh repo view --json name,owner -q .owner.login + "/" + .name`
	initialTagCall     = "git tag -a v0.0.0 -m Initial boilerplate tag"
	initialTagPushCall = "git push --no-follow-tags origin refs/tags/v0.0.0"
	linePushCall       = "git push --no-follow-tags origin refs/heads/release/v0.1.0"
)

var errFakeCommand = xerrors.New("fake command failed")

// fakeRunner は、git / gh を一切起動せず呼び出しの並びだけを控える実行器。
type fakeRunner struct {
	// calls は、run / output が呼ばれた順の「実行ファイル 引数...」表記。
	calls []string
	// outputs は、output が返す標準出力（キーは calls と同じ表記）。
	outputs map[string]string
	// failOn は、この表記の呼び出しだけを失敗させます（空なら常に成功）。
	failOn string
	env    map[string]string
}

func (f *fakeRunner) runner() runner {
	return runner{
		run: f.run, output: f.output, getenv: func(k string) string { return f.env[k] },
		tryBranch:  func(string, string) error { return nil },
		viewRemote: func(string) (string, error) { return originURL, nil },
		stdout:     io.Discard,
	}
}

func (f *fakeRunner) run(s step) error {
	call := s.String()
	f.calls = append(f.calls, call)

	if call == f.failOn {
		return errFakeCommand
	}

	return nil
}

func (f *fakeRunner) output(name string, args ...string) (string, error) {
	call := step{name: name, args: args}.String()
	f.calls = append(f.calls, call)

	if call == f.failOn {
		return "", errFakeCommand
	}

	return f.outputs[call], nil
}

// captureLog の出力先はプロセス共通のため、使うテストは並列化できない。
func captureLog(t *testing.T) func() string {
	t.Helper()

	var buf bytes.Buffer

	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	return buf.String
}

// mkdirStep は、手順が実行されたかをファイルシステム側から観測するための手順を返します。
func mkdirStep(path string) step {
	return step{name: "mkdir", args: []string{path}}
}

// git は、作業中のリポジトリへ触れないよう、対象を常に -C で明示する。
func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	//nolint:gosec // 引数はテスト内で組み立てた一時ディレクトリのパスと固定値
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
}

// initRepo は、コミットを 1 つ持つ独立した git リポジトリを一時ディレクトリに作り、そのパスを返します。
// リモートは持たせないため、誤って push 系の操作が走っても外へは出ません。
func initRepo(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()

	git(t, dir, "init", "--quiet")
	git(t, dir, "config", "user.email", "repo-setup-test@example.com")
	git(t, dir, "config", "user.name", "repo-setup-test")
	git(t, dir, "config", "commit.gpgsign", "false")
	git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "initial")

	return dir
}

var testDecl = branchdecl.Branches{
	Deploy: []branchdecl.DeployBranch{
		{Branch: "admin", Env: "admin", From: []string{"release/"}},
		{Branch: "develop", Env: "dev", From: []string{"release/"}}, {Branch: "staging", Env: "stg", From: []string{"release/"}},
		{Branch: "production", Env: "prd", From: []string{"release/"}, ReleaseBase: true},
	},
	Lines:       branchdecl.Lines{Release: "release/", Hotfix: "hotfix/"},
	LineVersion: branchdecl.VersionForm,
	Revert:      "revert/",
}

var testSetup = setup{base: "release/v0.1.0", decl: testDecl, bringingUp: "admin"}

func Test_setupFromDecl(t *testing.T) {
	t.Parallel()

	t.Run("最初のリリース線をデフォルトにする", func(t *testing.T) {
		t.Parallel()

		got, err := setupFromDecl(testDecl)
		require.NoError(t, err)
		assert.Equal(t, setup{base: testSetup.base, decl: testDecl}, got)
	})

	t.Run("リリース線の接頭辞は宣言から読む", func(t *testing.T) {
		t.Parallel()

		decl := branchdecl.Branches{Deploy: []branchdecl.DeployBranch{{Branch: "main", Env: "x", From: []string{"rel/"}, ReleaseBase: true}}, Lines: branchdecl.Lines{Release: "rel/", Hotfix: "fix/"}}
		got, err := setupFromDecl(decl)
		require.NoError(t, err)
		assert.Equal(t, "rel/v0.1.0", got.base)
	})

	t.Run("最初のリリース線の版は initialTag の次の minor である", func(t *testing.T) {
		t.Parallel()

		tag, ok := branchdecl.ParseVersion(initialTag)
		require.True(t, ok, "initialTag が版の形でないと、最初のリリース線の版が黙って v0.1.0 になる")
		assert.Equal(t, branchdecl.Version{Major: tag.Major, Minor: tag.Minor + 1}, initialLine)
	})

	t.Run("リリース線の接頭辞が無ければ失敗する", func(t *testing.T) {
		t.Parallel()

		_, err := setupFromDecl(branchdecl.Branches{Deploy: []branchdecl.DeployBranch{{Branch: "develop"}}})
		require.ErrorIs(t, err, errNoReleaseLine)
	})
}

func Test_step_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行ファイル名と引数を空白でつないだ 1 行にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "git push origin :refs/tags/v1.0.0",
				step{name: "git", args: []string{"push", "origin", ":refs/tags/v1.0.0"}}.String())
		})

		t.Run("引数が無い場合は実行ファイル名に区切りの空白だけが続く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "gh ", step{name: "gh"}.String())
		})
	})
}

func Test_parseLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空行と前後の空白を落として行を並べる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"v0.0.0", "v1.0.0"}, parseLines("v0.0.0\n\n  v1.0.0  \n"))
		})

		t.Run("出力が空なら空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, parseLines("\n \n"))
		})
	})
}

func Test_pinTargetStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gh の宛先を remote 名 origin で固定する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "gh repo set-default origin", pinTargetStep().String())
		})
	})
}

func Test_defaultBranchStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("REST API でデフォルトブランチを production にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t,
				"gh api --hostname github.com -X PATCH repos/example-org/example-api -f default_branch=production",
				defaultBranchStep("example-org/example-api", "production").String())
		})
	})
}

func Test_releaseNotesToDelete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期タグのノートだけを残す", func(t *testing.T) {
			t.Parallel()
			got := releaseNotesToDelete([]string{"v0.0.0.md", "v1.0.0.md", "v1.1.0.md"})
			assert.Equal(t, []string{"v1.0.0.md", "v1.1.0.md"}, got)
		})

		t.Run("置き場の説明の README.md を残す", func(t *testing.T) {
			t.Parallel()
			got := releaseNotesToDelete([]string{"README.md", "README.md.bak", "v0.0.0.md", "v1.0.0.md"})
			assert.Equal(t, []string{"README.md.bak", "v1.0.0.md"}, got)
		})

		t.Run("初期タグのノートしか無ければ削除対象は空", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, releaseNotesToDelete([]string{"v0.0.0.md"}))
		})

		t.Run("ディレクトリが空なら削除対象も空", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, releaseNotesToDelete(nil))
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドが成功すればエラーを返さない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, run(step{name: "true"}))
		})

	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手順が失敗したらどの手順かを含むエラーを返す", func(t *testing.T) {
			t.Parallel()
			err := run(step{name: missingCommand, args: []string{"tag", "-d", "v1.0.0"}})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed: "+missingCommand+" tag -d v1.0.0")
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_hostRunner(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("run はホストのコマンドを実行する", func(t *testing.T) {
			require.NoError(t, hostRunner().run(step{name: "true"}))
		})

		t.Run("output はホストのコマンドの標準出力を返す", func(t *testing.T) {
			got, err := hostRunner().output("echo", "example-org/example-api")
			require.NoError(t, err)
			assert.Equal(t, "example-org/example-api\n", got)
		})

		t.Run("tryBranch と viewRemote を持つ", func(t *testing.T) {
			assert.NotNil(t, hostRunner().tryBranch)
			assert.NotNil(t, hostRunner().viewRemote)
			assert.Equal(t, os.Stdout, hostRunner().stdout)
		})
	})
}

func Test_output(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("標準出力を改行も落とさずそのまま返す", func(t *testing.T) {
			t.Parallel()
			got, err := output("echo", "example-org/example-api")
			require.NoError(t, err)
			assert.Equal(t, "example-org/example-api\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コマンドが失敗したら出力は返さずどの実行かを含むエラーを返す", func(t *testing.T) {
			t.Parallel()
			got, err := output(missingCommand, "repo", "view")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed: "+missingCommand+" repo view")
			assert.Empty(t, got)
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runPreflight(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("環境変数が無ければ通る", func(t *testing.T) {
			t.Chdir(initRepo(t))

			require.NoError(t, runPreflight(func(string) string { return "" }))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("DRY_RUN が立てば、タグも宛先も見ずに止める", func(t *testing.T) {
			dir := initRepo(t)
			git(t, dir, "tag", initialTag)
			t.Chdir(dir)

			err := runPreflight(func(k string) string {
				if k == "DRY_RUN" {
					return "1"
				}
				return "someone/else"
			})
			require.ErrorIs(t, err, errDryRun)
		})

		for _, key := range targetOverrides {
			t.Run(key+" が環境にあれば、宛先が origin に固定されないので止める", func(t *testing.T) {
				t.Chdir(initRepo(t))

				err := runPreflight(func(k string) string {
					if k == key {
						return "someone/else"
					}
					return ""
				})
				require.ErrorIs(t, err, errTargetOverridden)
				assert.ErrorContains(t, err, key)
			})
		}
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runPruneReleaseNotes(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("初期タグのノートとディレクトリを残して他のノートを消す", func(t *testing.T) {
			dir := t.TempDir()
			noteDir := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(filepath.Join(noteDir, "archive"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(noteDir, initialTag+".md"), []byte("keep"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(noteDir, "v1.0.0.md"), []byte("drop"), 0o600))
			t.Chdir(dir)

			require.NoError(t, runPruneReleaseNotes())
			assert.FileExists(t, filepath.Join(noteDir, initialTag+".md"))
			assert.NoFileExists(t, filepath.Join(noteDir, "v1.0.0.md"))
			assert.DirExists(t, filepath.Join(noteDir, "archive"))
		})

		t.Run("リリースノートのディレクトリが無ければ何もせず成功する", func(t *testing.T) {
			t.Chdir(t.TempDir())

			require.NoError(t, runPruneReleaseNotes())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("置き場所がディレクトリとして読めなければ黙って飛ばさずエラーにする", func(t *testing.T) {
			dir := t.TempDir()
			notePath := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(filepath.Dir(notePath), 0o750))
			require.NoError(t, os.WriteFile(notePath, nil, 0o600))
			t.Chdir(dir)

			require.Error(t, runPruneReleaseNotes())
		})

		// 消せなかったノートを黙って飛ばすと、初期化後のリポジトリに前身のリリース履歴が残る。
		t.Run("ノートを消せなければどのファイルかを含むエラーにする", func(t *testing.T) {
			testenv.RequireNonRoot(t, "特権実行では書き込み権限を落としても unlink が通ってしまい、削除の失敗を作れない")

			dir := t.TempDir()
			noteDir := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(noteDir, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(noteDir, "v1.0.0.md"), []byte("drop"), 0o600))
			// ディレクトリは走査に実行ビットが要るため 0600 以下にはできない。書き込みビットだけを落とす。
			require.NoError(t, os.Chmod(noteDir, 0o500))       //nolint:gosec // 削除を失敗させるためディレクトリの権限を落とす
			t.Cleanup(func() { _ = os.Chmod(noteDir, 0o750) }) //nolint:gosec // t.TempDir を後片付けできるよう権限を戻す
			t.Chdir(dir)

			err := runPruneReleaseNotes()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to remove v1.0.0.md")
		})
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runBootstrap(t *testing.T) {
	t.Run("宛先の固定を最初に打ち、落ちれば何も続けない", func(t *testing.T) {
		w := newWorld(t)
		w.failBefore = 1
		require.ErrorIs(t, runBootstrap(w.runner(), testSetup), errFakeCommand)
		assert.Equal(t, []string{pinTargetStep().String()}, w.writes)
	})

	t.Run("宛先が github.com でなければ、何も打たない", func(t *testing.T) {
		w := newWorld(t)
		w.remotes = map[string]string{w.origin: "https://ghe.example.com/a/b"}
		require.ErrorIs(t, runBootstrap(w.runner(), testSetup), errTargetHost)
		assert.Empty(t, w.writes)
	})

	t.Run("確かめの後に origin の線へ別の commit が push されていれば、上書きもデフォルトの移動もせずに落ちる", func(t *testing.T) {
		w := newWorld(t)
		r := w.runner()
		inner := r.run
		other := w.read(w.dir, "commit-tree", "-m", "other", "HEAD^{tree}")
		r.run = func(s step) error {
			if s.String() == linePushCall {
				git(t, w.dir, "push", "--quiet", "origin", other+":refs/heads/"+firstLine)
			}

			return inner(s)
		}

		require.Error(t, runBootstrap(r, testSetup))
		assert.Equal(t, linePushCall, w.writes[len(w.writes)-1])
		assert.Equal(t, other, w.read(w.origin, "rev-parse", firstLine))
	})

	t.Run("確かめの後に進んだ元の線は、消さずに落ちる", func(t *testing.T) {
		w := newWorld(t)
		r := w.runner()
		inner := r.run
		r.run = func(s step) error {
			if strings.HasSuffix(s.String(), ":refs/heads/"+oldLine) {
				git(t, w.dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+oldLine)
			}

			return inner(s)
		}

		require.Error(t, runBootstrap(r, testSetup))
		assert.Equal(t, w.read(w.dir, "rev-parse", "HEAD"), w.read(w.origin, "rev-parse", oldLine))
	})

	t.Run("push.followTags が在っても、名指した ref だけを push する", func(t *testing.T) {
		w := newWorld(t)
		git(t, w.dir, "config", "push.followTags", "true")
		require.NoError(t, runBootstrap(w.runner(), testSetup))
		assert.Equal(t, "v1.0.0", w.read(w.origin, "tag"))
	})
}

func Test_pushLine(t *testing.T) {
	t.Parallel()

	const read = "git rev-parse --verify --quiet refs/heads/release/v0.1.0^{commit}"

	t.Run("無ければ作り、在れば作らずに push する", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{}
		require.NoError(t, pushLine(f.runner(), testSetup.base))
		assert.Equal(t, []string{read, "git branch release/v0.1.0", linePushCall}, f.calls)

		f = &fakeRunner{outputs: map[string]string{read: "a"}}
		require.NoError(t, pushLine(f.runner(), testSetup.base))
		assert.Equal(t, []string{read, linePushCall}, f.calls)
	})

	t.Run("作れなければ push しない", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{failOn: "git branch release/v0.1.0"}
		require.ErrorIs(t, pushLine(f.runner(), testSetup.base), errFakeCommand)
		assert.NotContains(t, f.calls, linePushCall)
	})
}

func Test_moveDefaultBranch(t *testing.T) {
	t.Parallel()

	const (
		show = "git branch --show-current"
		refs = "git ls-remote --heads --tags origin"
	)

	t.Run("元のブランチが線でなければ、何も消さない", func(t *testing.T) {
		t.Parallel()
		f := bootstrappableRunner()

		require.NoError(t, moveDefaultBranch(f.runner(), testSetup))
		assert.Equal(t, []string{ghRepoViewCall, patchCall, "git fetch --prune", show, "git switch release/v0.1.0"}, f.calls)
	})

	t.Run("元のブランチが最初のリリース線そのものなら、消さない", func(t *testing.T) {
		t.Parallel()
		f := bootstrappableRunner()
		f.outputs[show] = "release/v0.1.0\n"

		require.NoError(t, moveDefaultBranch(f.runner(), testSetup))
		assert.Equal(t, "git switch release/v0.1.0", f.calls[len(f.calls)-1])
	})

	t.Run("デフォルトブランチが線へ変わっていなければ、元の線を消さずに落ちる", func(t *testing.T) {
		t.Parallel()
		f := bootstrappableRunner()
		f.outputs[show] = oldLine
		f.outputs[defaultCall] = oldLine

		require.ErrorIs(t, moveDefaultBranch(f.runner(), testSetup), errDefaultNotMoved)
		assert.Equal(t, defaultCall, f.calls[len(f.calls)-1])
	})

	t.Run("消す元の線が確かめた後に進んでいれば、消さずに落ちる", func(t *testing.T) {
		t.Parallel()
		f := bootstrappableRunner()
		f.outputs[show] = oldLine
		f.outputs[defaultCall] = testSetup.base
		f.outputs[refs] = "new\trefs/heads/" + oldLine
		f.failOn = "git merge-base --is-ancestor new refs/heads/release/v0.1.0"

		require.ErrorIs(t, moveDefaultBranch(f.runner(), testSetup), errObsoleteMoved)
		assert.Equal(t, f.failOn, f.calls[len(f.calls)-1])
	})

	for current, deleted := range map[string]bool{"hotfix/v1.0.1": true, "release-old": false, "feature/x": false} {
		t.Run("元のブランチが "+current+" のとき、線の接頭辞のものだけを消す", func(t *testing.T) {
			t.Parallel()
			f := bootstrappableRunner()
			f.outputs[show] = current
			f.outputs[defaultCall] = testSetup.base
			f.outputs[refs] = "a\trefs/heads/" + current

			require.NoError(t, moveDefaultBranch(f.runner(), testSetup))
			assert.Equal(t, deleted, slices.Contains(f.calls, deleteRefStep(headsPrefix+current, "a").String()))
			assert.Equal(t, deleted, slices.Contains(f.calls, "git branch -D "+current))
		})
	}

	for name, call := range map[string]string{
		"リポジトリ名の読み取り": ghRepoViewCall, "デフォルトブランチの変更": patchCall, "fetch": "git fetch --prune", "元のブランチ名の読み取り": show, "変わったデフォルトブランチの読み取り": defaultCall, "origin の読み取り": refs,
	} {
		t.Run(name+"に失敗したら、switch も削除もしない", func(t *testing.T) {
			t.Parallel()
			f := bootstrappableRunner()
			f.outputs[show] = oldLine
			f.outputs[defaultCall] = testSetup.base
			f.failOn = call

			require.ErrorIs(t, moveDefaultBranch(f.runner(), testSetup), errFakeCommand)
			assert.Equal(t, call, f.calls[len(f.calls)-1])
		})
	}
}

func Test_deleteObsolete(t *testing.T) {
	t.Parallel()

	const refs = "git ls-remote --heads --tags origin"

	t.Run("origin に無ければ何も消さず、在れば origin だけから消す", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{defaultCall: firstLine + "\n"}}
		require.NoError(t, deleteObsolete(f.runner(), "example-org/example-api", oldLine, firstLine))
		assert.Equal(t, []string{defaultCall, refs}, f.calls)

		f = &fakeRunner{outputs: map[string]string{defaultCall: firstLine, refs: "a\trefs/heads/" + oldLine}}
		require.NoError(t, deleteObsolete(f.runner(), "example-org/example-api", oldLine, firstLine))
		assert.Equal(t, deleteRefStep(headsPrefix+oldLine, "a").String(), f.calls[len(f.calls)-1])
	})
}

func Test_deleteRefStep(t *testing.T) {
	t.Parallel()

	t.Run("確かめた object のままのときだけ、その ref だけを消す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "git push --no-follow-tags --force-with-lease=refs/tags/v1:abc origin :refs/tags/v1", deleteRefStep("refs/tags/v1", "abc").String())
	})
}

func Test_deleteTag(t *testing.T) {
	t.Parallel()

	t.Run("origin の削除に失敗したら、手元の記録を残す", func(t *testing.T) {
		t.Parallel()
		call := deleteRefStep("refs/tags/v1", "a").String()
		f := &fakeRunner{failOn: call}
		require.ErrorIs(t, deleteTag(f.runner(), refs{objects: map[string]string{"refs/tags/v1": "a"}}, "v1"), errFakeCommand)
		assert.Equal(t, []string{call}, f.calls)
	})
}

func Test_resetTags(t *testing.T) {
	t.Parallel()

	const refs = "git ls-remote --heads --tags origin"

	t.Run("origin に在るタグだけを、手元より先に origin から消す", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{"git tag": "v1.0.0\nv1.1.0\n", refs: "a\trefs/tags/v1.0.0"}}

		require.NoError(t, resetTags(f.runner()))
		assert.Equal(t, []string{
			refs, "git tag", deleteRefStep("refs/tags/v1.0.0", "a").String(), "git tag -d v1.0.0", "git tag -d v1.1.0", initialTagCall, initialTagPushCall,
		}, f.calls)
	})

	t.Run("HEAD と違う commit の初期タグは、打ち直す", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{
			"git tag": initialTag, "git rev-parse --verify --quiet refs/tags/v0.0.0^{commit}": "a", "git rev-parse --verify --quiet HEAD^{commit}": "b",
		}}

		require.NoError(t, resetTags(f.runner()))
		assert.Equal(t, []string{"git tag -d v0.0.0", initialTagCall, initialTagPushCall}, f.calls[len(f.calls)-3:])
	})

	for name, call := range map[string]string{
		"origin の一覧": refs, "手元の一覧": "git tag", "origin の削除": deleteRefStep("refs/tags/v1.0.0", "a").String(), "手元の削除": "git tag -d v1.0.0", "初期タグの作成": initialTagCall,
	} {
		t.Run(name+"に失敗したら、続けない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{"git tag": "v1.0.0", refs: "a\trefs/tags/v1.0.0"}, failOn: call}

			require.ErrorIs(t, resetTags(f.runner()), errFakeCommand)
			assert.Equal(t, call, f.calls[len(f.calls)-1])
		})
	}
}

func Test_runCommitReleaseNotes(t *testing.T) {
	t.Parallel()

	const (
		status = "git status --porcelain -z --untracked-files=normal -- .github/release"
		refs   = "git ls-remote --heads --tags origin"
		head   = "git rev-parse --verify --quiet HEAD^{commit}"
	)

	t.Run("変更が無く、線の先頭が HEAD なら、何も書かない", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{refs: "a\trefs/heads/release/v0.1.0", head: "a"}}

		require.NoError(t, runCommitReleaseNotes(f.runner(), testSetup))
		assert.Equal(t, []string{status, refs, head}, f.calls)
	})

	t.Run("変更が無くても、線の先頭が HEAD より古ければ push する", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{refs: "a\trefs/heads/release/v0.1.0", head: "b"}}

		require.NoError(t, runCommitReleaseNotes(f.runner(), testSetup))
		assert.Equal(t, linePushCall, f.calls[len(f.calls)-1])
	})

	for name, call := range map[string]string{
		"状態の読み取り": status, "origin の読み取り": refs, "add": "git add -A -- .github/release",
	} {
		t.Run(name+"に失敗したら、push しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{status: " D x"}, failOn: call}

			require.ErrorIs(t, runCommitReleaseNotes(f.runner(), testSetup), errFakeCommand)
			assert.NotContains(t, f.calls, linePushCall)
		})
	}
}

func bootstrappableRunner() *fakeRunner {
	return &fakeRunner{outputs: map[string]string{
		ghRepoViewCall:              "example-org/example-api\n",
		"git branch --show-current": "develop\n",
	}}
}

func writeReleaseNotes(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	noteDir := filepath.Join(dir, releaseNoteDir)
	require.NoError(t, os.MkdirAll(noteDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(noteDir, initialTag+".md"), []byte("keep"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(noteDir, "README.md"), []byte("keep"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(noteDir, "v1.0.0.md"), []byte("drop"), 0o600))
	t.Chdir(dir)

	return noteDir
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_execute(t *testing.T) {
	t.Run("正常系", func(t *testing.T) {
		t.Run("preflight は手順を1つも実行しない", func(t *testing.T) {
			t.Chdir(initRepo(t))
			f := bootstrappableRunner()

			require.NoError(t, execute(f.runner(), testSetup, []string{"preflight"}))
			assert.Empty(t, f.calls)
		})

		t.Run("prune-release-notes は初期タグのノートと README.md を残して消す", func(t *testing.T) {
			noteDir := writeReleaseNotes(t)
			f := bootstrappableRunner()

			require.NoError(t, execute(f.runner(), testSetup, []string{"prune-release-notes"}))
			assert.FileExists(t, filepath.Join(noteDir, initialTag+".md"))
			assert.FileExists(t, filepath.Join(noteDir, "README.md"))
			assert.NoFileExists(t, filepath.Join(noteDir, "v1.0.0.md"))
			assert.Empty(t, f.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("サブコマンドが無ければ使い方を示して手順を 1 つも実行しない", func(t *testing.T) {
			f := bootstrappableRunner()

			require.ErrorIs(t, execute(f.runner(), testSetup, nil), errUsage)
			assert.Empty(t, f.calls)
		})

		t.Run("未知のサブコマンドでは手順を 1 つも実行しない", func(t *testing.T) {
			f := bootstrappableRunner()

			require.ErrorIs(t, execute(f.runner(), testSetup, []string{"bogus"}), errUnknownSubcommand)
			assert.Empty(t, f.calls)
		})

		t.Run("preflight の中止をそのまま返す", func(t *testing.T) {
			f := bootstrappableRunner()
			f.env = map[string]string{"DRY_RUN": "1"}

			require.ErrorIs(t, execute(f.runner(), testSetup, []string{"preflight"}), errDryRun)
		})

		t.Run("preflight は実行層の環境変数で宛先の上書きを見る", func(t *testing.T) {
			t.Chdir(initRepo(t))
			f := bootstrappableRunner()
			f.env = map[string]string{"GH_REPO": "someone/else"}

			require.ErrorIs(t, execute(f.runner(), testSetup, []string{"preflight"}), errTargetOverridden)
			assert.Empty(t, f.calls)
		})

		t.Run("引数が余れば使い方を示して手順を 1 つも実行しない", func(t *testing.T) {
			f := bootstrappableRunner()

			require.ErrorIs(t, execute(f.runner(), testSetup, []string{"bootstrap", "x"}), errUsage)
			assert.Empty(t, f.calls)
		})

		for _, sub := range []string{"bootstrap", "release-notes", "detach-upstream", "reset-tags"} {
			t.Run(sub+" は、DRY_RUN か宛先の上書きが在れば、何も読まずに止まる", func(t *testing.T) {
				for key, want := range map[string]error{"DRY_RUN": errDryRun, "GH_REPO": errTargetOverridden, "REPO_SETTINGS_REPO": errTargetOverridden, "GITHUB_REPOSITORY": errTargetOverridden} {
					f := bootstrappableRunner()
					f.env = map[string]string{key: "someone/else"}

					require.ErrorIs(t, execute(f.runner(), testSetup, []string{sub}), want)
					assert.Empty(t, f.calls)
				}
			})
		}

		t.Run("prune-release-notes の失敗をそのまま返す", func(t *testing.T) {
			dir := t.TempDir()
			notePath := filepath.Join(dir, releaseNoteDir)
			require.NoError(t, os.MkdirAll(filepath.Dir(notePath), 0o750))
			require.NoError(t, os.WriteFile(notePath, nil, 0o600))
			t.Chdir(dir)

			require.Error(t, execute(bootstrappableRunner().runner(), testSetup, []string{"prune-release-notes"}))
		})
	})
}

func Test_start(t *testing.T) {
	t.Parallel()

	withDecl := func(t *testing.T, body string) func() (string, error) {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(branchdecl.File)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, branchdecl.File), []byte(body), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, bringup.File), []byte(`[{"name": "admin-apply", "bringing_up_reviewers": ["repository-owner"]}]`), 0o600))
		return func() (string, error) { return dir, nil }
	}
	decl := func(base string) string {
		return `{"deploy": [` + base + `, {"branch": "develop", "env": "dev", "from": ["release/"]}], "lines": {"release": "release/", "hotfix": "hotfix/"}, "line_version": "v<major>.<minor>.<patch>", "revert": "revert/"}`
	}
	same := withDecl(t, decl(`{"branch": "production", "env": "prd", "from": ["release/"], "release_base": true}`))

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("直下で宣言を読めれば execute へ進む", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}

			require.ErrorIs(t, start(f.runner(), nil, same, same), errUsage)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("直下でなければ手順を 1 つも実行しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}
			other := t.TempDir()
			sub := func() (string, error) { return other, nil }

			require.ErrorIs(t, start(f.runner(), []string{"bootstrap"}, sub, same), reporoot.ErrNotRoot)
			assert.Empty(t, f.calls)
		})

		t.Run("直下の宣言が壊れていればタグを消す前に止まる", func(t *testing.T) {
			t.Parallel()
			f := bootstrappableRunner()
			broken := withDecl(t, `{"lines": ["release/"]}`)

			require.ErrorIs(t, start(f.runner(), []string{"bootstrap"}, broken, broken), branchdecl.ErrDeclaration)
			assert.Empty(t, f.calls)
		})

		t.Run("env を持たないデプロイブランチが宣言にあれば、手順を 1 つも実行しない", func(t *testing.T) {
			t.Parallel()
			for _, sub := range []string{"preflight", "bootstrap"} {
				f := bootstrappableRunner()
				envless := withDecl(t, decl(`{"branch": "production", "release_base": true}`))

				require.ErrorIs(t, start(f.runner(), []string{sub}, envless, envless), branchdecl.ErrNoEnv)
				assert.Empty(t, f.calls)
			}
		})

		t.Run("environment の宣言を読めないか、名指しが規則に反すれば、手順を 1 つも実行しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}
			root := withDecl(t, decl(`{"branch": "production", "env": "prd", "from": ["release/"], "release_base": true}`))
			dir, _ := root()
			require.NoError(t, os.WriteFile(filepath.Join(dir, bringup.File), []byte(`[{"name": "admin-apply", "bringing_up_reviewers": []}]`), 0o600))
			require.ErrorIs(t, start(f.runner(), []string{"bootstrap"}, root, root), bringup.ErrDecl)

			require.NoError(t, os.Remove(filepath.Join(dir, bringup.File)))
			require.ErrorIs(t, start(f.runner(), []string{"bootstrap"}, root, root), os.ErrNotExist)
			assert.Empty(t, f.calls)
		})

		t.Run("直下に宣言が無ければ手順を 1 つも実行しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}
			empty := t.TempDir()
			bare := func() (string, error) { return empty, nil }

			require.ErrorIs(t, start(f.runner(), []string{"bootstrap"}, bare, bare), os.ErrNotExist)
			assert.Empty(t, f.calls)
		})

		t.Run("直下を解決できなければ手順を 1 つも実行しない", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{}
			unresolved := func() (string, error) { return "", reporoot.ErrNoToplevel }

			require.ErrorIs(t, start(f.runner(), []string{"bootstrap"}, same, unresolved), reporoot.ErrNoToplevel)
			assert.Empty(t, f.calls)
		})
	})
}

func placeNotes(t *testing.T, dir string) string {
	t.Helper()
	noteDir := filepath.Join(dir, releaseNoteDir)
	require.NoError(t, os.MkdirAll(noteDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(noteDir, initialTag+".md"), []byte("keep"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(noteDir, "v1.0.0.md"), []byte("drop"), 0o600))
	return noteDir
}

// TestEntryRequiresRepoRoot は、ビルドした repo-setup を直下以外で起動したとき、ノートに触れずに止まることを見る。
// 直下の外で起動すると、ノートの相対パスが別の場所を指し、ディレクトリが無いとして黙って成功する。
func TestEntryRequiresRepoRoot(t *testing.T) {
	t.Parallel()

	bin := filepath.Join(t.TempDir(), "repo-setup")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput()
	require.NoError(t, err, string(out))
	start := func(t *testing.T, dir string, env ...string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), bin, "prune-release-notes")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Run("直下の下では、そこのノートを消さない", func(t *testing.T) {
		t.Parallel()
		sub := filepath.Join(initRepo(t), "scripts")
		noteDir := placeNotes(t, sub)

		got, err := start(t, sub)
		require.Error(t, err, got)
		assert.Contains(t, got, "はリポジトリの直下ではありません")
		assert.FileExists(t, filepath.Join(noteDir, "v1.0.0.md"))
	})

	t.Run("直下を解決できなければノートを消さない", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		noteDir := placeNotes(t, dir)

		got, err := start(t, dir)
		require.Error(t, err, got)
		assert.Contains(t, got, "リポジトリの直下を解決できません")
		assert.FileExists(t, filepath.Join(noteDir, "v1.0.0.md"))
	})

	t.Run("GIT_DIR が立っていれば直下の下のノートを消さない", func(t *testing.T) {
		t.Parallel()
		root := initRepo(t)
		sub := filepath.Join(root, "scripts")
		noteDir := placeNotes(t, sub)

		got, err := start(t, sub, "GIT_DIR="+filepath.Join(root, ".git"))
		require.Error(t, err, got)
		assert.Contains(t, got, "GIT_DIR: が環境に立っています")
		assert.FileExists(t, filepath.Join(noteDir, "v1.0.0.md"))
	})
}
