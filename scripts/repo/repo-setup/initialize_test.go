package main

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// protectStage は、線の ruleset を当てる段。repo-settings が持つので、world が結果だけを表す。
const protectStage = "(ruleset)"

// setupStages は、make setup-repo が打つ段のうち、この道具のものと、その前提になる ruleset の段。
var setupStages = []string{"preflight", "ready", "target", "bootstrap", "release-notes", protectStage, "detach-upstream", "reset-tags"}

// stage は、段 name を1つ打ちます。
func (w *world) stage(name string) error {
	if name == protectStage {
		w.protected = true

		return nil
	}

	return execute(w.runner(), testSetup, []string{name})
}

// setup は、段を順に打ち、落ちた段で止まります。
func (w *world) setup() error {
	for _, name := range setupStages {
		if err := w.stage(name); err != nil {
			return err
		}
	}

	return nil
}

func (w *world) heads(dir string) string {
	w.t.Helper()

	return w.read(dir, "branch", "--format=%(refname:short)")
}

// dropLeftLine は、手元にだけ元の線が残っていることを確かめ、消します。
func (w *world) dropLeftLine() {
	w.t.Helper()

	assert.Equal(w.t, firstLine+"\n"+oldLine, w.heads(w.dir))
	assert.Equal(w.t, firstLine, w.heads(w.origin))
	git(w.t, w.dir, "branch", "-D", oldLine)
}

// forcedPushes は、calls のうち、force の付く push を返します。
func forcedPushes(calls []string) []string {
	var out []string

	for _, call := range calls {
		if strings.HasPrefix(call, "git push ") && (strings.Contains(call, " --force") || strings.Contains(call, " -f") || strings.Contains(call, " +")) {
			out = append(out, call)
		}
	}

	return out
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_execute_sequence(t *testing.T) {
	clean := newWorld(t)
	dropOld := deleteRefStep(headsPrefix+oldLine, clean.read(clean.origin, "rev-parse", oldLine)).String()
	dropTag := deleteRefStep("refs/tags/v1.0.0", clean.read(clean.origin, "rev-parse", "refs/tags/v1.0.0")).String()
	require.NoError(t, clean.setup())

	want := clean.state()
	steps := clean.writes

	t.Run("手順をこの順で打つ", func(t *testing.T) {
		assert.Equal(t, []string{
			"gh repo set-default origin",
			"git branch " + firstLine,
			linePushCall,
			patchCall,
			"git fetch --prune",
			dropOld,
			"git switch " + firstLine,
			deleteLine,
			"git add -A -- " + releaseNoteDir,
			"git commit -m Chore: 派生元のリリースノートを消す -- " + releaseNoteDir,
			linePushCall,
			"git remote remove upstream",
			dropTag,
			"git tag -d v1.0.0",
			"git tag -d v1.1.0",
			initialTagCall,
			initialTagPushCall,
		}, steps)
	})

	t.Run("force の付く push は、確かめた object に結んだ削除だけである", func(t *testing.T) {
		assert.Equal(t, []string{dropOld, dropTag}, forcedPushes(steps))
	})

	t.Run("線だけを残し、デフォルトブランチにし、ノートとタグを作り直す", func(t *testing.T) {
		assert.Equal(t, firstLine, clean.heads(clean.dir))
		assert.Equal(t, firstLine, clean.heads(clean.origin))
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
				require.ErrorIs(t, w.setup(), errFakeCommand)
				assert.Equal(t, steps[:i+1], w.writes, "落ちた手順の後を打たない")

				w.failBefore, w.failAfter = 0, 0

				// 初期タグが origin に在る回は、済んでいる。
				var wantErr error
				if call == initialTagPushCall && when == "打った後" {
					wantErr = errNotReady
				}

				require.ErrorIs(t, w.setup(), wantErr)

				// switch の後に落ちると、打ち直しは元の線の名前を知らない。手元にだけ残る。
				if call+when == "git switch "+firstLine+"打った後" || call+when == deleteLine+"打つ前" {
					w.dropLeftLine()
				}

				// remote の URL は、試すたびに違う一時ディレクトリである。
				assert.Equal(t, strings.ReplaceAll(want, clean.origin, ""), strings.ReplaceAll(w.state(), w.origin, ""))
			})
		}
	}

	t.Run("済んだリポジトリで打ち直せば、始めの確かめで落ち、何も変えない", func(t *testing.T) {
		w := newWorld(t)
		require.NoError(t, w.setup())

		before, writes := w.state(), len(w.writes)

		require.ErrorIs(t, w.setup(), errNotReady)
		assert.Equal(t, before, w.state())
		assert.Len(t, w.writes, writes)
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_execute_reordered(t *testing.T) {
	for name, c := range map[string]struct {
		done []string
		edit func(*world)
		sub  string
		want error
	}{
		"線へ移る前のノートの段":             {nil, nil, "release-notes", errNotOnLine},
		"線へ移る前のタグの段":              {[]string{protectStage}, nil, "reset-tags", errNotOnLine},
		"線を保護する前のタグの段":            {[]string{"bootstrap", "release-notes"}, nil, "reset-tags", errUnprotected},
		"線の先頭を push していないときのタグの段": {[]string{"bootstrap", "release-notes", protectStage}, func(w *world) { w.commit("next") }, "reset-tags", errNotOnLine},
		"変更が残るときの線の段":             {nil, func(w *world) { w.write("a.txt", "a") }, "bootstrap", errNotReady},
		"変更が残るときのノートの段":           {[]string{"bootstrap"}, func(w *world) { w.write("a.txt", "a") }, "release-notes", errNotReady},
		"変更が残るときのタグの段":            {[]string{"bootstrap", "release-notes", protectStage}, func(w *world) { w.write("a.txt", "a") }, "reset-tags", errNotReady},
		"済んだ後の線の段":                {setupStages, nil, "bootstrap", errNotReady},
		"済んだ後のタグの段":               {setupStages, nil, "reset-tags", errNotReady},
	} {
		t.Run(name+"は、何も変えずに落ちる", func(t *testing.T) {
			w := newWorld(t)
			for _, s := range c.done {
				require.NoError(t, w.stage(s))
			}

			if c.edit != nil {
				c.edit(w)
			}

			before, writes := w.state()+w.read(w.dir, "status", "--porcelain"), len(w.writes)

			require.ErrorIs(t, w.stage(c.sub), c.want)
			assert.Equal(t, before, w.state()+w.read(w.dir, "status", "--porcelain"))
			assert.Len(t, w.writes, writes)
		})
	}

	for _, sub := range []string{"ready", "bootstrap", "release-notes", "reset-tags"} {
		t.Run("立ち上げ中の env を名指していない木では、"+sub+"は何も打たない", func(t *testing.T) {
			w := newWorld(t)
			unnamed := testSetup
			unnamed.bringingUp = ""

			require.ErrorIs(t, execute(w.runner(), unnamed, []string{sub}), errNotReady)
			assert.Empty(t, w.writes)
		})
	}
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runTarget(t *testing.T) {
	t.Run("owner/name だけを標準出力へ出す", func(t *testing.T) {
		w := newWorld(t)
		r := w.runner()

		var out bytes.Buffer

		r.stdout = &out
		require.NoError(t, runTarget(r))
		assert.Equal(t, "example-org/example-api\n", out.String())
		assert.Empty(t, w.writes)
	})

	t.Run("宛先を決められなければ、何も出さずに落ちる", func(t *testing.T) {
		w := newWorld(t)
		w.remotes = map[string]string{w.origin: "https://ghe.example.com/a/b"}
		r := w.runner()

		var out bytes.Buffer

		r.stdout = &out
		require.ErrorIs(t, runTarget(r), errTargetHost)
		assert.Empty(t, out.String())
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runReleaseNotes(t *testing.T) {
	t.Run("ノートを消した commit を線へ push する", func(t *testing.T) {
		w := newWorld(t)
		require.NoError(t, w.stage("bootstrap"))
		require.NoError(t, runReleaseNotes(w.runner(), testSetup))
		assert.NoFileExists(t, filepath.Join(w.dir, oldNote))
		assert.Equal(t, w.read(w.dir, "rev-parse", "HEAD"), w.read(w.origin, "rev-parse", firstLine))
	})

	t.Run("origin の宛先を github.com のものとして解決できなければ、ノートも消さない", func(t *testing.T) {
		w := newWorld(t)
		require.NoError(t, w.stage("bootstrap"))

		w.remotes = map[string]string{w.origin: "https://ghe.example.com/a/b"}
		before, writes := w.state(), len(w.writes)

		require.ErrorIs(t, runReleaseNotes(w.runner(), testSetup), errTargetHost)
		assert.FileExists(t, filepath.Join(w.dir, oldNote))
		assert.Equal(t, before, w.state())
		assert.Len(t, w.writes, writes)
	})

	t.Run("置き場を読めなければ、commit も push もしない", func(t *testing.T) {
		w := newWorld(t)
		git(t, w.dir, "rm", "-r", "--quiet", releaseNoteDir)
		w.write(releaseNoteDir, "")
		w.commit("file")
		require.NoError(t, w.stage("bootstrap"))

		writes := len(w.writes)

		require.ErrorContains(t, runReleaseNotes(w.runner(), testSetup), "failed to read "+releaseNoteDir)
		assert.Len(t, w.writes, writes)
	})
}

//nolint:paralleltest // t.Chdir はプロセス全体の作業ディレクトリを変えるため並列化できない
func Test_runResetTags(t *testing.T) {
	t.Run("確かめた後に動いた origin のタグは、消さずに落ちる", func(t *testing.T) {
		w := newWorld(t)
		for _, s := range []string{"bootstrap", "release-notes", protectStage} {
			require.NoError(t, w.stage(s))
		}

		r := w.runner()
		inner := r.run
		r.run = func(s step) error {
			if strings.HasSuffix(s.String(), ":refs/tags/v1.0.0") {
				git(t, w.dir, "push", "--quiet", "--force", "origin", "HEAD:refs/tags/v1.0.0")
			}

			return inner(s)
		}

		require.Error(t, runResetTags(r, testSetup))
		assert.Equal(t, w.read(w.dir, "rev-parse", "HEAD"), w.read(w.origin, "rev-parse", "refs/tags/v1.0.0"))
		assert.Equal(t, "v1.0.0\nv1.1.0", w.read(w.dir, "tag"), "手元の記録を残す")
	})

	t.Run("HEAD に打ってある初期タグは、その object のまま push し、ほかのタグは消す", func(t *testing.T) {
		w := newWorld(t)
		for _, s := range []string{"bootstrap", "release-notes", protectStage} {
			require.NoError(t, w.stage(s))
		}

		git(t, w.dir, "tag", "-a", initialTag, "-m", "earlier")
		want := w.read(w.dir, "rev-parse", "refs/tags/"+initialTag)
		require.NoError(t, runResetTags(w.runner(), testSetup))
		assert.Equal(t, want, w.read(w.origin, "rev-parse", "refs/tags/"+initialTag))
		assert.Equal(t, initialTag, w.read(w.dir, "tag"))
	})
}

func Test_onLine(t *testing.T) {
	t.Parallel()

	const show = "git branch --show-current"

	t.Run("線を開いていれば通り、違うか、どのブランチでもなければ errNotOnLine", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, onLine((&fakeRunner{outputs: map[string]string{show: firstLine + "\n"}}).runner(), firstLine))
		require.ErrorIs(t, onLine((&fakeRunner{outputs: map[string]string{show: oldLine}}).runner(), firstLine), errNotOnLine)
		require.ErrorIs(t, onLine((&fakeRunner{}).runner(), firstLine), errNotOnLine)
	})

	t.Run("読めなければ、開いていないとは言わない", func(t *testing.T) {
		t.Parallel()

		err := onLine((&fakeRunner{failOn: show}).runner(), firstLine)
		require.ErrorIs(t, err, errFakeCommand)
		require.NotErrorIs(t, err, errNotOnLine)
	})
}

func Test_lineProtected(t *testing.T) {
	t.Parallel()

	for out, want := range map[string]error{"1\n": nil, "2": nil, "0\n": errUnprotected, "": errUnprotected, "null": errUnprotected, "-1": errUnprotected} {
		t.Run("規則の数の答えが "+strconv.Quote(out)+" のとき", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, lineProtected((&fakeRunner{outputs: map[string]string{rulesCall: out}}).runner(), "example-org/example-api", firstLine), want)
		})
	}

	t.Run("読めなければ、保護されていないとは言わない", func(t *testing.T) {
		t.Parallel()

		err := lineProtected((&fakeRunner{failOn: rulesCall}).runner(), "example-org/example-api", firstLine)
		require.ErrorIs(t, err, errFakeCommand)
		require.NotErrorIs(t, err, errUnprotected)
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
