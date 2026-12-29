package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const reportingCall = "make setup-vulnerability-reporting-apply"

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runInitialize(t *testing.T) {
	clean := newWorld(t)
	require.NoError(t, clean.initialize())

	want := clean.state()
	steps := clean.writes

	t.Run("段をこの順で打つ", func(t *testing.T) {
		assert.Equal(t, []string{
			"check -x setup-ready -repo example-org/example-api",
			"gh repo set-default origin",
			"git branch " + firstLine,
			linePushCall,
			patchCall,
			"git fetch --prune",
			"git push origin :refs/heads/" + oldLine,
			"git switch " + firstLine,
			deleteLine,
			"make setup-environments-apply",
			"make setup-workflows-enable",
			"git add -A -- " + releaseNoteDir,
			"git commit -m Chore: 派生元のリリースノートを消す -- " + releaseNoteDir,
			linePushCall,
			"check -x line-run-started -repo example-org/example-api",
			"make setup-branch-protection-apply",
			"make setup-labels-delete-all",
			"make setup-labels-create",
			"git remote remove upstream",
			"check -x setup-settled -repo example-org/example-api",
			"git push origin :refs/tags/v1.0.0",
			"git tag -d v1.0.0",
			"git tag -d v1.1.0",
			initialTagCall,
			initialTagPushCall,
			reportingCall,
		}, steps)
	})

	t.Run("線だけを残し、デフォルトブランチにし、ノートとタグを作り直す", func(t *testing.T) {
		assert.Equal(t, firstLine, clean.read(clean.dir, "branch", "--format=%(refname:short)"))
		assert.Equal(t, firstLine, clean.read(clean.origin, "branch", "--format=%(refname:short)"))
		assert.Equal(t, headsPrefix+firstLine, clean.read(clean.origin, "symbolic-ref", "HEAD"))
		assert.Equal(t, initialTag, clean.read(clean.origin, "tag"))
		assert.Equal(t, clean.read(clean.dir, "rev-parse", "HEAD"), clean.read(clean.origin, "rev-parse", initialTag+"^{commit}"))
		assert.Equal(t, releaseNoteDir+"/README.md\n"+releaseNoteDir+"/v0.0.0.md", clean.read(clean.origin, "ls-tree", "-r", "--name-only", firstLine))
	})

	for i, call := range steps {
		for when, fail := range map[string]func(*world){
			"打つ前":  func(w *world) { w.failBefore = i + 1 },
			"打った後": func(w *world) { w.failAfter = i + 1 },
		} {
			t.Run(strconv.Itoa(i+1)+"番目の「"+call+"」を"+when+"に落ちても、打ち直しで同じ結果になる", func(t *testing.T) {
				w := newWorld(t)
				fail(w)
				require.ErrorIs(t, w.initialize(), errFakeCommand)
				assert.Len(t, w.writes, i+1, "落ちた段の後を打たない")

				w.failBefore, w.failAfter = 0, 0

				// 初期タグが origin に在る回は、済んでいる。
				if err := w.initialize(); call == reportingCall || (call == initialTagPushCall && when == "打った後") {
					require.ErrorIs(t, err, errNotReady)
				} else {
					require.NoError(t, err)
				}

				// switch の後に落ちると、打ち直しは元の線の名前を知らない。手元にだけ残る。
				if (call == "git switch "+firstLine && when == "打った後") || (call == deleteLine && when == "打つ前") {
					git(t, w.dir, "branch", "-D", oldLine)
				}

				// remote の URL は、試すたびに違う一時ディレクトリである。
				assert.Equal(t, strings.ReplaceAll(want, clean.origin, ""), strings.ReplaceAll(w.state(), w.origin, ""))
			})
		}
	}

	t.Run("確かめの後に、origin の線へ別の commit が push されていれば、上書きせずに落ちる", func(t *testing.T) {
		w := newWorld(t)
		r := w.runner()
		inner := r.run
		other := w.read(w.dir, "commit-tree", "-m", "other", "HEAD^{tree}")
		r.run = func(s step) error {
			if s.name == "check" {
				git(t, w.dir, "push", "--quiet", "origin", other+":refs/heads/"+firstLine)
			}

			return inner(s)
		}

		require.Error(t, runInitialize(r, testSetup, []string{"check"}))
		assert.Equal(t, linePushCall, w.writes[len(w.writes)-1])
		assert.Equal(t, other, w.read(w.origin, "rev-parse", firstLine))
	})

	t.Run("手元か origin の確かめで落ちれば、何も打たない", func(t *testing.T) {
		w := newWorld(t)
		w.write("a.txt", "a")
		require.ErrorIs(t, w.initialize(), errNotReady)
		assert.Empty(t, w.writes)
	})

	t.Run("宛先が github.com でなければ、何も打たない", func(t *testing.T) {
		w := newWorld(t)
		w.remotes = map[string]string{filepath.Clean(w.origin): "https://ghe.example.com/a/b"}
		require.ErrorIs(t, w.initialize(), errTargetHost)
		assert.Empty(t, w.writes)
	})
}

func Test_makeTarget(t *testing.T) {
	t.Parallel()

	t.Run("順に打ち、落ちたら続けない", func(t *testing.T) {
		t.Parallel()

		f := &fakeRunner{failOn: "make b"}
		require.ErrorIs(t, makeTarget(f.runner(), "a", "b", "c")(), errFakeCommand)
		assert.Equal(t, []string{"make a", "make b"}, f.calls)
	})
}

func Test_removeUpstream(t *testing.T) {
	t.Parallel()

	t.Run("在るときだけ外し、一覧を読めなければ失敗を返す", func(t *testing.T) {
		t.Parallel()

		f := &fakeRunner{outputs: map[string]string{"git remote": "origin\nupstream\n"}}
		require.NoError(t, removeUpstream(f.runner()))
		assert.Equal(t, []string{"git remote", "git remote remove upstream"}, f.calls)

		f = &fakeRunner{outputs: map[string]string{"git remote": "origin\n"}}
		require.NoError(t, removeUpstream(f.runner()))
		assert.Equal(t, []string{"git remote"}, f.calls)

		require.ErrorIs(t, removeUpstream((&fakeRunner{failOn: "git remote"}).runner()), errFakeCommand)
	})
}
