package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/fakeexec"
)

const (
	oldLine     = "release/v1.0.0"
	firstLine   = "release/v0.1.0"
	oldNote     = releaseNoteDir + "/v1.0.0.md"
	originURL   = "https://github.com/example-org/example-api"
	patchCall   = "gh api --hostname github.com -X PATCH repos/example-org/example-api -f default_branch=" + firstLine
	deleteLine  = "git branch -D " + oldLine
	defaultCall = "gh api --hostname github.com repos/example-org/example-api -q .default_branch"
	rulesCall   = "gh api --hostname github.com repos/example-org/example-api/rules/branches/" + firstLine +
		` -q [.[] | select(.type == "required_status_checks" and .ruleset_source_type == "Repository")] | length`
)

// world は、初期化前の手元のリポジトリと、その origin（bare）。手元は、開始の木の commit の分だけ origin より進んでいる。git は本物を使い、
// gh は差し替える。protected は、線の ruleset が効いていること。
type world struct {
	t           *testing.T
	dir, origin string
	remotes     map[string]string
	protected   bool
	// failBefore と failAfter は、1から数えた手順の、打つ前か打った後に失敗を返す位置（0 なら失敗させない）。
	writes                []string
	failBefore, failAfter int
}

func newWorld(t *testing.T) *world {
	t.Helper()

	// commit とタグの hash を、打ち直した回と初回で比べられるようにする。
	for _, key := range []string{"GIT_AUTHOR_DATE", "GIT_COMMITTER_DATE"} {
		t.Setenv(key, "2026-01-01T00:00:00Z")
	}

	w := &world{t: t, dir: initRepo(t), origin: filepath.Join(t.TempDir(), "origin.git")}
	git(t, w.dir, "config", "maintenance.auto", "false")
	git(t, w.dir, "branch", "-M", oldLine)

	for _, name := range []string{"README.md", initialTag + ".md", "v1.0.0.md"} {
		w.write(filepath.Join(releaseNoteDir, name), name)
	}

	w.commit("tree")
	git(t, w.dir, "init", "--quiet", "--bare", "--initial-branch="+oldLine, w.origin)
	git(t, w.dir, "remote", "add", "origin", w.origin)
	git(t, w.dir, "tag", "-a", "v1.0.0", "-m", "old")
	git(t, w.dir, "push", "--quiet", "origin", oldLine, "v1.0.0")
	git(t, w.dir, "tag", "-a", "v1.1.0", "-m", "old")
	w.commit("starting tree")
	git(t, w.dir, "remote", "add", upstream, "https://github.com/someone/template")
	t.Chdir(w.dir)

	return w
}

func (w *world) write(name, body string) {
	w.t.Helper()

	p := filepath.Join(w.dir, name)
	require.NoError(w.t, os.MkdirAll(filepath.Dir(p), 0o750))
	require.NoError(w.t, os.WriteFile(p, []byte(body), 0o600))
}

func (w *world) commit(message string) {
	w.t.Helper()
	git(w.t, w.dir, "add", "-A")
	git(w.t, w.dir, "commit", "--quiet", "--allow-empty", "-m", message)
}

func (w *world) read(dir string, args ...string) string {
	w.t.Helper()

	//nolint:gosec // 引数はテスト内で組み立てた一時ディレクトリのパスと固定値
	out, err := exec.CommandContext(w.t.Context(), "git", append([]string{"-C", dir}, args...)...).Output()
	require.NoError(w.t, err)

	return strings.TrimSpace(string(out))
}

func (w *world) runner() runner {
	return runner{
		run: func(s step) error {
			w.writes = append(w.writes, s.String())
			if len(w.writes) == w.failBefore {
				return errFakeCommand
			}

			if err := w.apply(s); err != nil {
				return err
			}

			if len(w.writes) == w.failAfter {
				return errFakeCommand
			}

			return nil
		},
		output: func(name string, args ...string) (string, error) {
			if (step{name: name, args: args}).String() == defaultCall {
				return strings.TrimPrefix(w.read(w.origin, "symbolic-ref", "HEAD"), headsPrefix), nil
			}

			if (step{name: name, args: args}).String() == rulesCall {
				return map[bool]string{true: "1\n", false: "0\n"}[w.protected], nil
			}

			if name == "gh" {
				return "example-org/example-api\n", nil
			}

			return output(name, args...)
		},
		tryBranch: tryBranch,
		viewRemote: func(remote string) (string, error) {
			if got, ok := w.remotes[remote]; ok {
				return got, nil
			}

			return originURL + "\n", nil
		},
		getenv: func(string) string { return "" },
		stdout: io.Discard,
	}
}

// apply は、git の手順をそのまま打ち、gh のデフォルトブランチの変更を origin の HEAD で表します。
func (w *world) apply(s step) error {
	if s.name == "git" {
		return run(s)
	}

	if s.String() == patchCall {
		git(w.t, w.origin, "symbolic-ref", "HEAD", headsPrefix+firstLine)
	}

	return nil
}

func (w *world) state() string {
	w.t.Helper()

	return strings.Join([]string{
		w.read(w.dir, "for-each-ref", "refs/heads", "refs/tags"), w.read(w.dir, "symbolic-ref", "HEAD"), w.read(w.dir, "config", "--local", "--list"),
		w.read(w.origin, "for-each-ref"), w.read(w.origin, "symbolic-ref", "HEAD"),
	}, "\n--\n")
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runReady(t *testing.T) {
	t.Run("初期化前の clone は通り、何も変えない", func(t *testing.T) {
		w := newWorld(t)
		before := w.state()
		require.NoError(t, runReady(w.runner(), testSetup))
		assert.Equal(t, before, w.state())
		assert.Empty(t, w.writes)
	})

	other := func(w *world) string {
		return w.read(w.dir, "commit-tree", "-m", "other", "HEAD^{tree}")
	}

	for name, c := range map[string]struct {
		edit func(*world)
		want string
	}{
		"commit していない変更が在る": {func(w *world) { w.write("a.txt", "a") }, "a.txt"},
		"残すノートが消えている": {func(w *world) {
			require.NoError(w.t, os.Remove(filepath.Join(w.dir, releaseNoteDir, "README.md")))
		}, "開始の木の commit を先に"},
		"手元の線が HEAD と違う":   {func(w *world) { git(w.t, w.dir, "branch", firstLine, other(w)) }, "手元のブランチ " + firstLine},
		"手元の線が HEAD より古い":  {func(w *world) { git(w.t, w.dir, "branch", firstLine); w.commit("next") }, "手元のブランチ " + firstLine},
		"線の名前の下にブランチが在る":   {func(w *world) { git(w.t, w.dir, "branch", firstLine+"/x") }, "を作れません"},
		"手元の線の ref が壊れている": {func(w *world) { w.write(".git/refs/heads/"+firstLine, "broken\n") }, "を作れません"},
		"別の worktree が線を開いている": {func(w *world) {
			git(w.t, w.dir, "worktree", "add", "--quiet", "-b", firstLine, filepath.Join(w.t.TempDir(), "wt"))
		}, "別の worktree"},
		"origin の線の履歴が違う": {func(w *world) {
			git(w.t, w.dir, "push", "--quiet", "origin", other(w)+":refs/heads/"+firstLine)
		}, "origin のブランチ " + firstLine},
		"origin の線の下にブランチが在る": {func(w *world) {
			git(w.t, w.dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+firstLine+"/x")
		}, "衝突します"},
		"origin の元の線が、手元に無い commit を持つ": {func(w *world) {
			w.commit("remote only")
			git(w.t, w.dir, "push", "--quiet", "origin", oldLine)
			git(w.t, w.dir, "reset", "--quiet", "--hard", "HEAD~1")
		}, "初期化が消す origin のブランチ " + oldLine},
		"origin にだけ初期タグが在る": {func(w *world) {
			git(w.t, w.dir, "push", "--quiet", "origin", "HEAD:refs/tags/"+initialTag)
		}, "初期化は済んでいます"},
		"手元の初期タグが HEAD の履歴に無い":  {func(w *world) { git(w.t, w.dir, "tag", initialTag, other(w)) }, "手元のタグ " + initialTag},
		"手元の初期タグが commit を指さない": {func(w *world) { git(w.t, w.dir, "tag", initialTag, "HEAD^{tree}") }, "手元のタグ " + initialTag},
		"origin の初期タグが HEAD より古い commit を指す": {func(w *world) {
			git(w.t, w.dir, "push", "--quiet", "origin", "HEAD~1:refs/tags/"+initialTag)
		}, "初期化は済んでいます"},
		"残すノートの v0.0.0.md が消えている": {func(w *world) {
			require.NoError(w.t, os.Remove(filepath.Join(w.dir, releaseNoteDir, initialTag+".md")))
		}, "開始の木の commit を先に"},
	} {
		t.Run(name+"なら、名指して落ち、何も変えない", func(t *testing.T) {
			w := newWorld(t)
			c.edit(w)

			before := w.stateWithBroken()
			logged := captureLog(t)
			require.ErrorIs(t, runReady(w.runner(), testSetup), errNotReady)
			assert.Contains(t, logged(), c.want)
			assert.Equal(t, 1, strings.Count(logged(), "❌"), logged())
			assert.Equal(t, before, w.stateWithBroken())
			assert.Empty(t, w.writes)
		})
	}

	for name, edit := range map[string]func(*world){
		"origin の線が HEAD の祖先である": func(w *world) {
			git(w.t, w.dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+firstLine)
			w.commit("next")
		},
		"手元の線と初期タグが HEAD に在る": func(w *world) {
			git(w.t, w.dir, "branch", firstLine)
			git(w.t, w.dir, "tag", "-a", initialTag, "-m", "x")
		},
		"手元の初期タグが HEAD より古い": func(w *world) { git(w.t, w.dir, "tag", initialTag); w.commit("next") },
		"消すノートだけが消えている":      func(w *world) { require.NoError(w.t, os.Remove(filepath.Join(w.dir, oldNote))) },
	} {
		t.Run(name+"なら、途中で落ちた回の続きとして通る", func(t *testing.T) {
			w := newWorld(t)
			edit(w)
			require.NoError(t, runReady(w.runner(), testSetup))
		})
	}

	t.Run("origin を読めなければ、始められるとも始められないとも言わずに落ちる", func(t *testing.T) {
		w := newWorld(t)
		git(t, w.dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "none"))
		err := runReady(w.runner(), testSetup)
		require.Error(t, err)
		require.NotErrorIs(t, err, errNotReady)
		assert.Empty(t, w.writes)
	})

	t.Run("origin にブランチが1つも無ければ errNotReady", func(t *testing.T) {
		w := newWorld(t)
		empty := filepath.Join(t.TempDir(), "empty.git")
		git(t, w.dir, "init", "--quiet", "--bare", empty)
		git(t, w.dir, "remote", "set-url", "origin", empty)

		logged := captureLog(t)
		require.ErrorIs(t, runReady(w.runner(), testSetup), errNotReady)
		assert.Contains(t, logged(), "origin にブランチが在りません")
	})

	for name, call := range map[string]string{
		"開いているブランチ": "git branch --show-current", "作業ツリーの状態": "git status --porcelain -z --untracked-files=normal",
		"worktree の一覧": "git worktree list --porcelain", "origin の一覧": "git ls-remote --heads --tags origin",
	} {
		t.Run(name+"を読めなければ、進められないとは言わずに落ち、何も打たない", func(t *testing.T) {
			w := newWorld(t)
			r := w.runner()
			inner := r.output
			r.output = func(name string, args ...string) (string, error) {
				if (step{name: name, args: args}).String() == call {
					return "", errFakeCommand
				}

				return inner(name, args...)
			}
			err := runReady(r, testSetup)
			require.ErrorIs(t, err, errFakeCommand)
			require.NotErrorIs(t, err, errNotReady)
			assert.Empty(t, w.writes)
		})
	}

	t.Run("commit の無いリポジトリでは errNotReady", func(t *testing.T) {
		dir := t.TempDir()
		git(t, dir, "init", "--quiet")
		t.Chdir(dir)
		require.ErrorIs(t, runReady(hostRunner(), testSetup), errNotReady)
	})
}

// stateWithBroken は、壊れた ref が在っても読める [world.state]。壊れた ref の中身も比べる。
func (w *world) stateWithBroken() string {
	w.t.Helper()

	b, err := os.ReadFile(filepath.Join(w.dir, ".git", "refs", "heads", firstLine))
	if err != nil {
		b = nil
	}

	return w.state() + string(b)
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_resolveTarget(t *testing.T) {
	const push = "ssh://alias/example-org/example-api"

	target := func(t *testing.T, remotes map[string]string, pushURL string) (string, error) {
		t.Helper()
		w := newWorld(t)
		w.remotes = remotes
		git(t, w.dir, "remote", "set-url", "origin", originURL)

		if pushURL != "" {
			git(t, w.dir, "remote", "set-url", "--push", "origin", pushURL)
		}

		before := w.state()

		got, err := resolveTarget(w.runner())
		assert.Equal(t, before, w.state())

		return got, err
	}

	t.Run("origin の指すリポジトリの owner/name を返す", func(t *testing.T) {
		got, err := target(t, nil, "")
		require.NoError(t, err)
		assert.Equal(t, "example-org/example-api", got)
	})

	t.Run("push の URL の字面が違っても、同じリポジトリなら通る", func(t *testing.T) {
		got, err := target(t, map[string]string{push: originURL}, push)
		require.NoError(t, err)
		assert.Equal(t, "example-org/example-api", got)
	})

	for name, c := range map[string]struct {
		remotes map[string]string
		push    string
	}{
		"github.com でない相手":       {map[string]string{originURL: "https://ghe.example.com/example-org/example-api"}, ""},
		"リポジトリの形でない相手":           {map[string]string{originURL: "https://github.com/example-org"}, ""},
		"読めない相手":                 {map[string]string{originURL: "https://github.com/%zz"}, ""},
		"push の URL が別のリポジトリを指す": {map[string]string{push: "https://github.com/someone/else"}, push},
	} {
		t.Run(name+"なら errTargetHost で、名前を返さない", func(t *testing.T) {
			got, err := target(t, c.remotes, c.push)
			require.ErrorIs(t, err, errTargetHost)
			assert.Empty(t, got)
		})
	}

	t.Run("2つ目の push の URL が別のリポジトリを指せば errTargetHost", func(t *testing.T) {
		w := newWorld(t)
		w.remotes = map[string]string{push: "https://github.com/someone/else"}
		git(t, w.dir, "remote", "set-url", "origin", originURL)
		git(t, w.dir, "remote", "set-url", "--add", "--push", "origin", originURL)
		git(t, w.dir, "remote", "set-url", "--add", "--push", "origin", push)

		_, err := resolveTarget(w.runner())
		require.ErrorIs(t, err, errTargetHost)
	})

	t.Run("push の URL を読めなければ失敗を返し、URL が1つも無ければ errTargetHost", func(t *testing.T) {
		_, err := resolveTarget((&fakeRunner{failOn: "git remote get-url --push --all origin"}).runner())
		require.ErrorIs(t, err, errFakeCommand)

		_, err = resolveTarget((&fakeRunner{}).runner())
		require.ErrorIs(t, err, errTargetHost)
	})

	t.Run("origin が無ければ失敗する", func(t *testing.T) {
		t.Chdir(initRepo(t))
		_, err := resolveTarget(hostRunner())
		require.Error(t, err)
	})
}

func Test_repositoryOf(t *testing.T) {
	t.Parallel()

	t.Run("gh が解決できなければ errTargetHost", func(t *testing.T) {
		t.Parallel()

		_, err := repositoryOf(runner{viewRemote: func(string) (string, error) { return "", errFakeCommand }}, originURL)
		require.ErrorIs(t, err, errTargetHost)
		require.ErrorIs(t, err, errFakeCommand)
	})
}

//nolint:paralleltest // t.Setenv を使うため並列化できない
func Test_viewRemote(t *testing.T) {
	stub := func(t *testing.T, body string) {
		t.Helper()
		bin := t.TempDir()
		fakeexec.Write(t, filepath.Join(bin, "gh"), "#!/bin/sh\n"+body+"\n", 0o700)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}

	t.Run("渡した URL を origin とする、remote が1つのリポジトリで gh に問う", func(t *testing.T) {
		stub(t, `echo "$*"; git remote -v | cut -f1,2`)
		got, err := viewRemote("https://example.com/a/b")
		require.NoError(t, err)
		assert.Contains(t, got, "repo view --json url -q .url\n")
		assert.Equal(t, 2, strings.Count(got, "origin\thttps://example.com/a/b"))
		assert.Equal(t, 3, strings.Count(got, "\n"))
	})

	t.Run("gh の失敗を返す", func(t *testing.T) {
		stub(t, "exit 1")
		_, err := viewRemote("https://example.com/a/b")
		require.Error(t, err)
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_tryBranch(t *testing.T) {
	t.Run("作れる名前は、ブランチを作らずに通る", func(t *testing.T) {
		w := newWorld(t)
		before := w.state()
		require.NoError(t, tryBranch(firstLine, w.read(w.dir, "rev-parse", "HEAD")))
		assert.Equal(t, before, w.state())
	})

	t.Run("作れない名前は、git の理由を添えて落ちる", func(t *testing.T) {
		w := newWorld(t)
		git(t, w.dir, "branch", firstLine+"/x")
		require.ErrorContains(t, tryBranch(firstLine, w.read(w.dir, "rev-parse", "HEAD")), firstLine+"/x")
	})
}

func Test_originRefs(t *testing.T) {
	t.Parallel()

	call := "git ls-remote --heads --tags origin"

	t.Run("ブランチと、注釈付きのタグの指す commit を読む", func(t *testing.T) {
		t.Parallel()

		f := &fakeRunner{outputs: map[string]string{call: "a\trefs/heads/release/v1\nb\trefs/tags/v1\nc\trefs/tags/v2\nd\trefs/tags/v2^{}\n"}}
		got, err := originRefs(f.runner())
		require.NoError(t, err)
		assert.Equal(t, refs{heads: map[string]string{"release/v1": "a"}, tags: map[string]string{"v1": "b", "v2": "d"}, objects: map[string]string{
			"refs/heads/release/v1": "a", "refs/tags/v1": "b", "refs/tags/v2": "c", "refs/tags/v2^{}": "d",
		}}, got)
	})

	t.Run("読めなければ失敗を返す", func(t *testing.T) {
		t.Parallel()

		_, err := originRefs((&fakeRunner{failOn: call}).runner())
		require.ErrorIs(t, err, errFakeCommand)
	})
}

func Test_originRefs_malformed(t *testing.T) {
	t.Parallel()

	for name, line := range map[string]string{
		"区切りが無い": "a refs/heads/x", "ref の種類が違う": "a\trefs/pull/1/head", "commit が空": "\trefs/heads/x", "同じ ref が2回在る": "b\trefs/heads/release/v1",
		"タグの名前が空": "a\trefs/tags/", "ブランチの名前が空": "a\trefs/heads/", "区切りが2つ在る": "a\trefs/tags/v1\tx",
	} {
		t.Run(name+"行が在れば、読めた分も返さずに errOriginRefs", func(t *testing.T) {
			t.Parallel()

			got, err := originRefs((&fakeRunner{outputs: map[string]string{"git ls-remote --heads --tags origin": "a\trefs/heads/release/v1\n" + line + "\n"}}).runner())
			require.ErrorIs(t, err, errOriginRefs)
			assert.Empty(t, got)
		})
	}
}

func Test_startingTreeProblems(t *testing.T) {
	t.Parallel()

	t.Run("名指しの無い宣言だけを挙げる", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, startingTreeProblems(testSetup))
		require.Len(t, startingTreeProblems(setup{}), 1)
		assert.Contains(t, startingTreeProblems(setup{})[0], "make setup-starting-tree")
	})
}

func Test_commitOf(t *testing.T) {
	t.Parallel()

	call := "git rev-parse --verify --quiet HEAD^{commit}"

	t.Run("commit を返し、読めなければ空を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "a", commitOf((&fakeRunner{outputs: map[string]string{call: "a\n"}}).runner(), "HEAD"))
		assert.Empty(t, commitOf((&fakeRunner{failOn: call}).runner(), "HEAD"))
	})

	t.Run("commit を指さない ref なら、それが指す object を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "b", commitOf((&fakeRunner{failOn: call, outputs: map[string]string{"git rev-parse --verify --quiet HEAD": "b\n"}}).runner(), "HEAD"))
	})
}

func Test_treeProblems(t *testing.T) {
	t.Parallel()

	call := "git status --porcelain -z --untracked-files=normal"

	t.Run("変更を1件にまとめて出し、読めなければ失敗を返す", func(t *testing.T) {
		t.Parallel()

		got, err := treeProblems((&fakeRunner{outputs: map[string]string{call: " M a\x00?? b\x00 D " + oldNote + "\x00"}}).runner())
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], " M a, ?? b")
		assert.NotContains(t, got[0], oldNote)

		_, err = treeProblems((&fakeRunner{failOn: call}).runner())
		require.ErrorIs(t, err, errFakeCommand)
	})
}

func Test_isPrunedNote(t *testing.T) {
	t.Parallel()

	for rec, want := range map[string]bool{
		" D " + oldNote: true, "D  " + oldNote: true, " M " + oldNote: false, "?? " + oldNote: false, "DD " + oldNote: false,
		" D " + releaseNoteDir + "/README.md": false, " D " + releaseNoteDir + "/archive/v1.0.0.md": false, " D v1.0.0.md": false, " D ": false, "": false,
	} {
		t.Run("「"+rec+"」を見分ける", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, isPrunedNote(rec))
		})
	}
}

func Test_localLineProblems(t *testing.T) {
	t.Parallel()

	call := "git rev-parse --verify --quiet refs/heads/" + firstLine + "^{commit}"

	t.Run("線が HEAD に在れば、作れるかを試さない", func(t *testing.T) {
		t.Parallel()

		r := (&fakeRunner{outputs: map[string]string{call: "a\n"}}).runner()
		r.tryBranch = func(string, string) error { return errFakeCommand }
		assert.Empty(t, localLineProblems(r, firstLine, "a"))
		assert.Len(t, localLineProblems(r, firstLine, "b"), 1)
	})
}

func Test_worktreeProblems(t *testing.T) {
	t.Parallel()

	call := "git worktree list --porcelain"
	list := "worktree /a\nHEAD x\nbranch refs/heads/main\n\nworktree /b c\nHEAD x\nbranch refs/heads/" + firstLine + "\n"

	t.Run("線を開いている worktree を名指し、ここが開いていれば見ない", func(t *testing.T) {
		t.Parallel()

		got, err := worktreeProblems((&fakeRunner{outputs: map[string]string{call: list}}).runner(), firstLine, "main")
		require.NoError(t, err)
		assert.Equal(t, []string{"別の worktree /b c が " + firstLine + " を開いています"}, got)

		got, err = worktreeProblems((&fakeRunner{failOn: call}).runner(), firstLine, firstLine)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("一覧に worktree が1つも無ければ、開いていないとは言わない", func(t *testing.T) {
		t.Parallel()

		for _, out := range []string{"", "/a  abc [main]\n"} {
			_, err := worktreeProblems((&fakeRunner{outputs: map[string]string{call: out}}).runner(), firstLine, "main")
			require.ErrorIs(t, err, errWorktrees)
		}
	})

	t.Run("一覧を読めなければ失敗を返す", func(t *testing.T) {
		t.Parallel()

		_, err := worktreeProblems((&fakeRunner{failOn: call}).runner(), firstLine, "main")
		require.ErrorIs(t, err, errFakeCommand)
	})
}

func Test_contained(t *testing.T) {
	t.Parallel()

	t.Run("git が祖先と答えたときだけ真", func(t *testing.T) {
		t.Parallel()
		assert.True(t, contained((&fakeRunner{}).runner(), "a", "b"))
		assert.False(t, contained((&fakeRunner{failOn: "git merge-base --is-ancestor a b"}).runner(), "a", "b"))
	})
}

func Test_originProblems(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		heads   map[string]string
		current string
		want    int
	}{
		"線が無い": {map[string]string{"main": "new"}, "main", 0},
		"線の上の名前のブランチが在る":                  {map[string]string{"release": "old"}, "main", 1},
		"名前の頭だけが同じブランチが在る":                {map[string]string{firstLine + "-x": "old"}, "main", 0},
		"線でない元のブランチが、HEAD に無い commit を持つ": {map[string]string{"main": "new"}, "main", 0},
		"元の線が、HEAD に無い commit を持つ":        {map[string]string{oldLine: "new"}, oldLine, 1},
		"開いている線が最初の線で、履歴が違う":              {map[string]string{firstLine: "new"}, firstLine, 1},
	} {
		t.Run(name+"ときの件数", func(t *testing.T) {
			t.Parallel()

			r := (&fakeRunner{failOn: "git merge-base --is-ancestor new head"}).runner()
			assert.Len(t, originProblems(r, testSetup, refs{heads: c.heads}, c.current, "head"), c.want)
		})
	}
}

func Test_tagProblems(t *testing.T) {
	t.Parallel()

	call := "git rev-parse --verify --quiet refs/tags/" + initialTag + "^{commit}"

	t.Run("origin の初期タグは、手元のタグに依らず済んだ印と読む", func(t *testing.T) {
		t.Parallel()

		r := (&fakeRunner{outputs: map[string]string{call: "a"}, failOn: "git merge-base --is-ancestor a b"}).runner()
		assert.Len(t, tagProblems(r, refs{tags: map[string]string{initialTag: "a"}}, "a"), 1)
		assert.Empty(t, tagProblems(r, refs{}, "a"))
		assert.Len(t, tagProblems(r, refs{}, "b"), 1)
		assert.Empty(t, tagProblems((&fakeRunner{}).runner(), refs{tags: map[string]string{"v1.0.0": "a"}}, "a"))
	})
}
