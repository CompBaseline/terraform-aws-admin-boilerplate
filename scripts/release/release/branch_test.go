package main

import (
	"net/http"
	"strings"
	"testing"

	"scripts/lib/branchdecl"
	"scripts/lib/publishedrelease"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// branchRunner は、最新のタグが v1.2.3 で、release/v1.3.0 をまだ切っていない状態の runner を返す。線とデフォルト
// ブランチは、作った後の読み直しで現れる。
func branchRunner() *fakeRunner {
	f := taggableRunner()
	f.outputs[permCall] = `{"admin":true,"push":true}`
	f.outputSeq = map[string][]string{defaultReadCall: {oldLine + "\n", "release/v1.3.0\n"}}
	f.refSeq = map[string][]string{lineRef: {"", fakeSHA}}

	return f
}

// lineLeft は、f を、前の実行が線を作った後に止まり、デフォルトブランチが def のままの状態にする。
func lineLeft(f *fakeRunner, def string) {
	f.refSeq = map[string][]string{lineRef: {fakeSHA}}
	f.outputSeq = map[string][]string{defaultReadCall: {def + "\n", "release/v1.3.0\n"}}
}

func Test_runBranch(t *testing.T) {
	t.Parallel()

	cut := func(f *fakeRunner) error { return runBranch(f.runner(), testDecl, []string{"-bump", "minor"}) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権限と基点の先頭を確かめ、名指したリポジトリに API で線を作り、切り替えて読み直す", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			require.NoError(t, cut(f))
			assert.Equal(t, []string{
				tagListCall, ghRepoCall, remoteCall, pushURLCall, statusCall, permCall, baseFetchCall, tipCall,
				lineRefCall, defaultReadCall, compareCall, lineCreateCall, lineDefaultCall, defaultReadCall, lineRefCall,
			}, f.calls)
		})

		t.Run("線の接頭辞と基点は宣言から読む", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			f.outputs["git rev-parse --verify origin/main"] = fakeSHA + "\n"
			f.outputSeq[defaultReadCall] = []string{oldLine + "\n", "fix/v1.2.4\n"}
			f.refSeq = map[string][]string{"refs/heads/fix/v1.2.4": {"", fakeSHA}}
			require.NoError(t, runBranch(f.runner(), otherDecl, []string{"-bump", "patch", "-line", "hotfix"}))
			assert.Contains(t, f.calls, "git fetch origin main")
			assert.Contains(t, f.calls, "gh repo edit o/r --default-branch fix/v1.2.4")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		noCalls := map[string]struct {
			decl branchdecl.Branches
			args []string
			want error
		}{
			"未知の線の役割":    {testDecl, []string{"-bump", "patch", "-line", "release/"}, errUnknownLine},
			"接頭辞の無い線の役割": {branchdecl.Branches{Deploy: testDecl.Deploy, Lines: branchdecl.Lines{Release: "release/"}}, []string{"-bump", "patch", "-line", "hotfix"}, errUnknownLine},
			"基点の無い宣言":    {branchdecl.Branches{Lines: testDecl.Lines}, []string{"-bump", "patch"}, errNoReleaseBase},
			"ヘルプ要求":      {testDecl, []string{"-h"}, errHelpRequested},
		}
		for name, tc := range noCalls {
			t.Run(name+"なら git にも gh にも触れない", func(t *testing.T) {
				t.Parallel()
				f := branchRunner()
				require.ErrorIs(t, runBranch(f.runner(), tc.decl, tc.args), tc.want)
				assert.Empty(t, f.calls)
			})
		}

		for _, name := range []string{"-base", "-prefix"} {
			t.Run(name+" は無い", func(t *testing.T) {
				t.Parallel()
				f := branchRunner()
				require.ErrorContains(t, runBranch(f.runner(), testDecl, []string{"-bump", "patch", name, "x"}), "flag provided but not defined: "+name)
				assert.Empty(t, f.calls)
			})
		}

		// タグ不在は tag 側と原因が同じでも復旧手順が違うため、案内を差し替える。
		t.Run("タグが無ければ初期タグ作成の案内へ差し替える", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			f.originTags = nil
			err := cut(f)
			require.ErrorIs(t, err, errNoTagForBranch)
			require.NotErrorIs(t, err, errNoTag)
		})

		stops := map[string]struct {
			setup func(f *fakeRunner)
			want  error
		}{
			"origin のタグを読めない":    {func(f *fakeRunner) { f.failOn = tagListCall }, publishedrelease.ErrRemoteRef},
			"origin と gh の対象が違う": {func(f *fakeRunner) { f.outputs[ghRepoCall] = "other/r\n" }, publishedrelease.ErrRepo},
			"作業ツリーが汚れている":        {func(f *fakeRunner) { f.outputs[statusCall] = " M .github/settings/branches.json\n" }, errDirtyWorktree},
			"管理者の権限が無い":          {func(f *fakeRunner) { f.outputs[permCall] = `{"admin":false,"push":true}` }, errPermission},
			"基点を取り直せない":          {func(f *fakeRunner) { f.failOn = baseFetchCall }, errFakeCommand},
			"基点の先頭を読めない":         {func(f *fakeRunner) { f.failOn = tipCall }, errFakeCommand},
			"線を照会できない":           {func(f *fakeRunner) { f.refFailOn = lineRef }, publishedrelease.ErrRemoteRef},
			"基点に入っていない commit":   {func(f *fakeRunner) { f.outputs[compareCall] = "diverged\n" }, errNotReachable},
			"基点を取り直した後に先頭が進んだ":   {func(f *fakeRunner) { f.outputs[compareCall] = "behind\n" }, errLineBaseMoved},
			"デフォルトブランチを読めない":     {func(f *fakeRunner) { f.failOn = defaultReadCall }, errFakeCommand},
			"デフォルトブランチがより新しい線":   {func(f *fakeRunner) { f.outputSeq[defaultReadCall] = []string{"release/v1.4.0\n"} }, errNewerLine},
			"先頭かを GitHub に問えない":  {func(f *fakeRunner) { f.failOn = compareCall }, errFakeCommand},
		}
		for name, tc := range stops {
			t.Run(name+"なら何も書かない", func(t *testing.T) {
				t.Parallel()
				f := branchRunner()
				tc.setup(f)
				require.ErrorIs(t, cut(f), tc.want)
				assert.Empty(t, writes(f.calls))
			})
		}
	})

	t.Run("止まった後の打ち直し", func(t *testing.T) {
		t.Parallel()

		t.Run("線の作成で落ちて線が無ければ、最初から作る", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			injected := apiFails(f, http.StatusBadGateway, "gh: HTTP 502")
			require.ErrorIs(t, cut(f), injected)
			require.Equal(t, []string{lineCreateCall}, writes(f.calls))
			f.errOn, f.calls = nil, nil
			delete(f.outputs, lineCreateCall)
			f.refSeq = map[string][]string{lineRef: {"", fakeSHA}}
			f.outputSeq[defaultReadCall] = []string{oldLine + "\n", "release/v1.3.0\n"}
			require.NoError(t, cut(f))
			assert.Equal(t, []string{lineCreateCall, lineDefaultCall}, writes(f.calls))
		})

		t.Run("線の作成が失敗を返しても線が出来ていれば、作らずに切り替えから続ける", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			injected := apiFails(f, http.StatusBadGateway, "gh: HTTP 502")
			require.ErrorIs(t, cut(f), injected)
			require.Equal(t, []string{lineCreateCall}, writes(f.calls))
			f.errOn, f.calls = nil, nil
			lineLeft(f, oldLine)
			require.NoError(t, cut(f))
			assert.Equal(t, []string{lineDefaultCall}, writes(f.calls))
		})

		t.Run("切り替えで落ちれば、線を作らずに切り替えから続ける", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			f.failOn = lineDefaultCall
			require.ErrorIs(t, cut(f), errFakeCommand)
			f.failOn, f.calls = "", nil
			lineLeft(f, oldLine)
			require.NoError(t, cut(f))
			assert.Equal(t, []string{lineDefaultCall}, writes(f.calls))
		})

		t.Run("切り替えの後の読み直しで落ちれば、何も書かずに確かめる", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			f.failOn, f.failSkip = defaultReadCall, 1
			require.ErrorIs(t, cut(f), errFakeCommand)
			require.Equal(t, []string{lineCreateCall, lineDefaultCall}, writes(f.calls))
			f.failOn, f.failSkip, f.calls = "", 0, nil
			lineLeft(f, "release/v1.3.0")
			require.NoError(t, cut(f))
			assert.Empty(t, writes(f.calls))
		})

		t.Run("切り替え済みでも、読み直した線が別の commit なら errLineMismatch", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			lineLeft(f, "release/v1.3.0")
			f.refSeq = map[string][]string{lineRef: {fakeSHA, otherSHA}}
			require.ErrorIs(t, cut(f), errLineMismatch)
			assert.Empty(t, writes(f.calls))
		})

		t.Run("切り替え済みでも、読み直したデフォルトブランチが別の線なら errLineMismatch", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			lineLeft(f, "release/v1.3.0")
			f.outputSeq[defaultReadCall] = []string{"release/v1.3.0\n", "release/v1.4.0\n"}
			require.ErrorIs(t, cut(f), errLineMismatch)
			assert.Empty(t, writes(f.calls))
		})

		t.Run("間に基点が動いていれば、線を動かさず、線と基点の先頭を出して落ちる", func(t *testing.T) {
			t.Parallel()
			f := branchRunner()
			lineLeft(f, oldLine)
			moved := strings.Repeat("2", 40)
			f.outputs[tipCall] = moved + "\n"
			err := cut(f)
			require.ErrorIs(t, err, errLineHead)
			assert.Contains(t, err.Error(), "期待 "+moved+"・観測 "+fakeSHA)
			assert.Empty(t, writes(f.calls))
		})
	})
}

func Test_openLine(t *testing.T) {
	t.Parallel()

	t.Run("線が在り、デフォルトブランチが hotfix の線なら切り替える", func(t *testing.T) {
		t.Parallel()
		f := branchRunner()
		lineLeft(f, "hotfix/v1.2.4")
		require.NoError(t, openLine(f.runner(), testDecl, testLine))
		assert.Equal(t, []string{lineDefaultCall}, writes(f.calls))
	})

	t.Run("線が在り、デフォルトブランチがより新しい release の線なら、戻さずに落ちる", func(t *testing.T) {
		t.Parallel()
		f := branchRunner()
		lineLeft(f, "release/v1.4.0")
		require.ErrorIs(t, openLine(f.runner(), testDecl, testLine), errNewerLine)
		assert.Empty(t, writes(f.calls))
	})

	t.Run("線が在り、デフォルトブランチを読めなければ切り替えない", func(t *testing.T) {
		t.Parallel()
		f := branchRunner()
		lineLeft(f, oldLine)
		f.failOn = defaultReadCall
		require.ErrorIs(t, openLine(f.runner(), testDecl, testLine), errFakeCommand)
		assert.Empty(t, writes(f.calls))
	})

	t.Run("照会の後に同じ commit の線が作られていれば、作成済みとして続ける", func(t *testing.T) {
		t.Parallel()
		f := branchRunner()
		_ = apiFails(f, http.StatusUnprocessableEntity, "gh: Reference already exists (HTTP 422)")
		require.NoError(t, openLine(f.runner(), testDecl, testLine))
		assert.Equal(t, []string{lineCreateCall, lineDefaultCall}, writes(f.calls))
	})
}

func Test_checkNotNewer(t *testing.T) {
	t.Parallel()

	for name, def := range map[string]string{
		"古い release の線": oldLine, "同じ線": "release/v1.3.0", "役割の違う新しい線": "hotfix/v9.0.0", "線でないブランチ": "production",
	} {
		t.Run(name+"なら通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, checkNotNewer(testDecl, def, "release/v1.3.0"))
		})
	}

	t.Run("同じ役割の新しい線なら errNewerLine", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkNotNewer(testDecl, "release/v1.3.1", "release/v1.3.0"), errNewerLine)
		require.ErrorIs(t, checkNotNewer(testDecl, "hotfix/v1.2.6", "hotfix/v1.2.5"), errNewerLine)
	})
}

func Test_checkAtTip(t *testing.T) {
	t.Parallel()

	t.Run("状態が identical なら通す", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{compareCall: "identical\n"}}
		require.NoError(t, checkAtTip(f.runner(), "o/r", "production", fakeSHA))
		assert.Equal(t, []string{compareCall}, f.calls)
	})

	t.Run("状態が behind なら、先頭が進んだとして errLineBaseMoved", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{compareCall: "behind\n"}}
		require.ErrorIs(t, checkAtTip(f.runner(), "o/r", "production", fakeSHA), errLineBaseMoved)
	})

	for name, status := range map[string]string{"ahead": "ahead\n", "diverged": "diverged\n", "空": "\n", "null": "null\n"} {
		t.Run("状態が "+name+" なら errNotReachable", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{compareCall: status}}
			require.ErrorIs(t, checkAtTip(f.runner(), "o/r", "production", fakeSHA), errNotReachable)
		})
	}

	t.Run("問えなければその誤り", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{failOn: compareCall}
		require.ErrorIs(t, checkAtTip(f.runner(), "o/r", "production", fakeSHA), errFakeCommand)
	})
}
