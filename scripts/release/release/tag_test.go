package main

import (
	"cmp"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"scripts/lib/publishedrelease"
	"scripts/lib/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// otherSHA は、固定した commit でも最新のタグの commit でもない commit。
const otherSHA = "2222222222222222222222222222222222222222"

// ourTag は、偽の git が fakeSHA に打つタグ。
var ourTag = localTag{kind: "tag", object: tagObject, target: "commit", commit: fakeSHA, name: "v1.2.4"}

// remoteNames は、どれも前の版の object と commit を持つ origin のタグを返す。
func remoteNames(names ...string) []publishedrelease.RemoteTag {
	tags := make([]publishedrelease.RemoteTag, 0, len(names))
	for _, n := range names {
		tags = append(tags, publishedrelease.RemoteTag{Name: n, Object: previousObject, Commit: previousSHA})
	}

	return tags
}

// publishRelease は、v1.2.4 の Release が公開済みになった状態にする。
func (f *fakeRunner) publishRelease() {
	f.outputs[releaseViewCall] = releaseViewBody
	f.outputs[assetGetCall] = publishedRecord("v1.2.4", fakeSHA)
}

// tagWrites は、新しい版 v1.2.4 を打ち、次の線 release/v1.3.0 を切る実行の、書き込みの全部。
var tagWrites = []string{annotateTagCall, tagPushCall, releaseCreateCall, assetUploadCall, lineCreateCall, lineDefaultCall}

// callsWith は、calls のうち prefixes のどれかで始まるものを、順のまま返す。
func callsWith(calls []string, prefixes ...string) []string {
	var got []string
	for _, c := range calls {
		if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(c, p) }) {
			got = append(got, c)
		}
	}

	return got
}

// tagRetry は、1回目を first で落とし、between で間の変化を入れ、同じ引数で2回目を打つ場合。writes は2回目の書き込み。
type tagRetry struct {
	args    []string
	first   func(f *fakeRunner)
	between func(f *fakeRunner)
	want    error
	guide   string
	writes  []string
}

func (tc tagRetry) check(t *testing.T) {
	t.Helper()
	writeNote(t)
	f := lineRunner()
	f.errOn = map[string]error{releaseViewCall: ghNotFound()}
	tc.first(f)
	err := runTag(f.runner(), testDecl, tc.args)
	require.ErrorIs(t, err, cmp.Or(f.recordErr, errFakeCommand))
	stopped := cmp.Or(f.failOn, recordCall)
	assert.Contains(t, f.calls, stopped)
	assert.Equal(t, tagWrites[:slices.Index(tagWrites, stopped)+1], writes(f.calls), "1回目は、落とした段までを順に行う")

	f.failOn, f.calls = "", nil
	f.outputSeq[defaultReadCall] = lineRunner().outputSeq[defaultReadCall]
	if tc.between != nil {
		tc.between(f)
	}
	if _, ok := f.outputs[releaseViewCall]; ok {
		f.errOn = nil
	}

	err = runTag(f.runner(), testDecl, tc.args)
	if tc.want == nil {
		require.NoError(t, err)
	} else {
		require.ErrorIs(t, err, tc.want)
		assert.Contains(t, err.Error(), tc.guide)
		assert.NotContains(t, f.calls, recordCall, "落ちる打ち直しは、記録の run を待たない")
	}
	assert.Equal(t, append([]string{}, tc.writes...), writes(f.calls))
}

//nolint:paralleltest // t.Chdir を使うため並列化不可
func Test_newTag_firstMajor(t *testing.T) {
	// v0.3.0 の Release と記録が揃った状態から、v1.0.0 を名指して打つ。
	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("最新が公開済みの v0.3.0 のとき、-version v1.0.0 -next minor が止まらずに v1.0.0 と release/v1.1.0 を作る", func(t *testing.T) {
		writeNoteFor(t, "v1.0.0")
		const line = "release/v1.1.0"
		f := taggableRunner()
		f.originTags = nil
		for _, v := range []string{"v0.1.0", "v0.2.0", "v0.3.0"} {
			f.addOriginTag(v, previousObject, previousSHA)
		}
		f.outputs["gh release view v0.3.0 --repo o/r --json tagName,isDraft,assets"] = strings.ReplaceAll(previousViewBody, "v1.2.3", "v0.3.0")
		f.outputs["gh release download v1.0.0 --repo o/r --pattern release-record.json --output -"] = fakeRecord
		old := "release/v1.0.0\n"
		f.outputSeq = map[string][]string{defaultReadCall: {old, old, old, line + "\n"}}
		f.refs = map[string]string{baseRef: fakeSHA, headsPrefix + line: fakeSHA}

		require.NoError(t, runTag(f.runner(), testDecl, []string{"-version", "v1.0.0", "-next", "minor"}))

		assert.Equal(t, []string{
			"git tag -a v1.0.0 " + fakeSHA + " --cleanup=verbatim -F .github/release/v1.0.0.md",
			"git push --no-follow-tags origin refs/tags/v1.0.0:refs/tags/v1.0.0",
			"gh release create v1.0.0 --repo o/r --verify-tag --title v1.0.0 --notes-file tmp/release/v1.0.0/notes.md",
			"gh release upload v1.0.0 tmp/release/v1.0.0/release-record.json --repo o/r",
			"gh api --include -X POST repos/o/r/git/refs -f ref=refs/heads/" + line + " -f sha=" + fakeSHA,
			"gh repo edit o/r --default-branch " + line,
		}, callsWith(f.calls, "git tag", "git push", "gh release create", "gh release upload", "gh api --include", "gh repo edit"))
		assert.Equal(t, publishedrelease.RemoteTag{Name: "v1.0.0", Object: tagObject, Commit: fakeSHA}, f.originTags["v1.0.0"])
	})
}

//nolint:paralleltest // t.Chdir を使うため並列化不可
func Test_newTag(t *testing.T) {
	patch := []string{"-bump", "patch", "-next", "minor"}
	named := []string{"-version", "v1.2.4", "-next", "minor"}

	retries := map[string]tagRetry{
		"記録の未達の後は、同じ版を最初から打つ": {
			args: patch, first: func(f *fakeRunner) { f.recordErr = errUnmet },
			between: func(f *fakeRunner) { f.recordErr = nil }, writes: tagWrites,
		},
		"タグの作成の失敗の後は、同じ版を最初から打つ": {
			args: patch, first: func(f *fakeRunner) { f.failOn = annotateTagCall }, writes: tagWrites,
		},
		"push が届かずに失敗した後は、-bump でも同じ版の、残ったタグの push から続ける": {
			args: patch, first: func(f *fakeRunner) { f.failOn = tagPushCall }, writes: tagWrites[1:],
		},
		"push が届かずに失敗した後は、-version でも残ったタグの push から続ける": {
			args: named, first: func(f *fakeRunner) { f.failOn = tagPushCall }, writes: tagWrites[1:],
		},
		"push の失敗の後に基点が動けば、古い commit に残ったタグを使わずに落ちる": {
			args: patch, first: func(f *fakeRunner) { f.failOn = tagPushCall },
			between: func(f *fakeRunner) { f.outputs[tipCall] = otherSHA + "\n" },
			want:    errLocalTag, guide: "git tag -d v1.2.4",
		},
		"push の確かめの後に届いていれば、-bump は次の版へ進まずに tag-resume を示す": {
			args: patch, first: func(f *fakeRunner) { f.failOn = tagPushCall },
			between: func(f *fakeRunner) { f.addOriginTag("v1.2.4", tagObject, fakeSHA) },
			want:    errPreviousIncomplete, guide: "make tag-resume VERSION=v1.2.4",
		},
		"push の確かめの後に届いて基点も進んでいても、-bump は次の版へ進まない": {
			args: patch, first: func(f *fakeRunner) { f.failOn = tagPushCall },
			between: func(f *fakeRunner) {
				f.addOriginTag("v1.2.4", tagObject, fakeSHA)
				f.outputs[tipCall] = otherSHA + "\n"
			},
			want: errPreviousIncomplete, guide: "make tag-resume VERSION=v1.2.4",
		},
		"push の確かめの後に届いていれば、-version は在ると読んで tag-resume を示す": {
			args: named, first: func(f *fakeRunner) { f.failOn = tagPushCall },
			between: func(f *fakeRunner) { f.addOriginTag("v1.2.4", tagObject, fakeSHA) },
			want:    errVersionExists, guide: "make tag-resume VERSION=v1.2.4",
		},
		"Release の作成の失敗の後は、-bump は次の版へ進まずに tag-resume を示す": {
			args: patch, first: func(f *fakeRunner) { f.failOn = releaseCreateCall },
			want: errPreviousIncomplete, guide: "make tag-resume VERSION=v1.2.4",
		},
		"公開の後の線の段の失敗の後は、-bump は次の版へ進まずに tag-line-resume を示す": {
			args: patch, first: func(f *fakeRunner) { f.failOn = lineDefaultCall },
			between: (*fakeRunner).publishRelease,
			want:    errRepeated, guide: "make tag-line-resume VERSION=v1.2.4 NEXT=minor",
		},
		"公開の後の線の段の失敗の後は、-version は在ると読んで tag-line-resume を示す": {
			args: named, first: func(f *fakeRunner) { f.failOn = lineDefaultCall },
			between: (*fakeRunner).publishRelease,
			want:    errVersionExists, guide: "make tag-line-resume VERSION=v1.2.4",
		},
	}
	for name, tc := range retries {
		//nolint:paralleltest // t.Chdir を使うため並列化不可
		t.Run(name, func(t *testing.T) {
			tc.check(t)
		})
	}

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("push が失敗を返しても origin に届いていれば、その実行のまま Release と線へ進む", func(t *testing.T) {
		writeNote(t)
		f := lineRunner()
		f.failOn, f.pushLands = tagPushCall, true
		require.NoError(t, runTag(f.runner(), testDecl, patch))
		assert.Equal(t, tagWrites, writes(f.calls))
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("打ち直しが記録を待つ間に前の push が届けば、push せずに Release と線へ進む", func(t *testing.T) {
		writeNote(t)
		f := lineRunner()
		f.addLocalTag("v1.2.4", ourTag, "note\n")
		f.onRecord = func() { f.addOriginTag("v1.2.4", tagObject, fakeSHA) }
		require.NoError(t, runTag(f.runner(), testDecl, patch))
		assert.Equal(t, tagWrites[2:], writes(f.calls))
	})

	// ロックは待たないので、版を決めてからロックを取るまでに、別の実行が同じ版を公開し始めていることがある。
	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("ロックを取った時に同じ版が origin に届いていれば、その版の記録を書き換えずに止まる", func(t *testing.T) {
		writeNote(t)
		f := lineRunner()
		seen := f.originTags["v1.2.3"]
		before := seen.Object + "\trefs/tags/v1.2.3\n" + seen.Commit + "\trefs/tags/v1.2.3^{}\n"
		f.outputSeq[tagListCall] = []string{before, before + tagObject + "\trefs/tags/v1.2.4\n" + fakeSHA + "\trefs/tags/v1.2.4^{}\n"}
		r, output := f.runner(), f.runner().output
		locked := []bool{}
		r.output = func(name string, args ...string) (string, error) {
			if name == "git" && args[0] == "ls-remote" {
				_, err := os.Stat(filepath.Join(recordDir, "v1.2.4.lock"))
				locked = append(locked, err == nil)
			}

			return output(name, args...)
		}
		err := runTag(r, testDecl, patch)
		require.ErrorIs(t, err, errVersionExists)
		assert.Contains(t, err.Error(), "make tag-resume VERSION=v1.2.4")
		assert.Equal(t, []bool{false, true}, locked, "読み直しは、ロックを持ってから")
		assert.NotContains(t, f.calls, recordCall)
		assert.Empty(t, writes(f.calls))
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("ロックを取った時に、打つ版とほかの版が両方届いていても、打ち直しでなく打つ版の tag-resume だけを示す", func(t *testing.T) {
		writeNote(t)
		f := lineRunner()
		seen := f.originTags["v1.2.3"]
		before := seen.Object + "\trefs/tags/v1.2.3\n" + seen.Commit + "\trefs/tags/v1.2.3^{}\n"
		f.outputSeq[tagListCall] = []string{before, before + tagObject + "\trefs/tags/v1.2.4\n" + fakeSHA + "\trefs/tags/v1.2.4^{}\n" +
			strings.Repeat("7", 40) + "\trefs/tags/v1.2.5\n" + otherSHA + "\trefs/tags/v1.2.5^{}\n"}
		err := runTag(f.runner(), testDecl, patch)
		require.ErrorIs(t, err, errVersionExists)
		require.NotErrorIs(t, err, errTagsMoved)
		assert.Contains(t, err.Error(), "make tag-resume VERSION=v1.2.4")
		assert.NotContains(t, f.calls, recordCall)
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("ロックを取った時に、打つ版より小さい別の版が届いていれば、記録の workflow を起動せずに止まる", func(t *testing.T) {
		writeNoteFor(t, "v1.3.0")
		f := lineRunner()
		seen := f.originTags["v1.2.3"]
		before := seen.Object + "\trefs/tags/v1.2.3\n" + seen.Commit + "\trefs/tags/v1.2.3^{}\n"
		f.outputSeq[tagListCall] = []string{before, before + tagObject + "\trefs/tags/v1.2.4\n" + fakeSHA + "\trefs/tags/v1.2.4^{}\n"}
		require.ErrorIs(t, runTag(f.runner(), testDecl, []string{"-bump", "minor", "-next", "none"}), errTagsMoved)
		assert.NotContains(t, f.calls, "record production v1.3.0")
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("公開済みの最新のタグが基点の先頭に在っても、-version は別の版を打てる", func(t *testing.T) {
		writeNote(t)
		f := taggableRunner()
		f.addOriginTag("v1.2.3", previousObject, fakeSHA)
		require.NoError(t, runTag(f.runner(), testDecl, []string{"-version", "v1.2.4", "-next", "none"}))
		assert.Equal(t, tagWrites[:4], writes(f.calls))
	})

	for name, tc := range map[string]struct {
		kind         string
		want, absent string
	}{
		"線を切る種別なら tag-line-resume も示す":  {"minor", "make tag-line-resume VERSION=v1.2.4 NEXT=minor", "\x00"},
		"none なら tag-line-resume を示さない": {"none", "make tag-resume VERSION=v1.2.4", "tag-line-resume"},
	} {
		//nolint:paralleltest // t.Chdir を使うため並列化不可
		t.Run("Release の作成の失敗は tag-resume を示し、"+name, func(t *testing.T) {
			writeNote(t)
			f := lineRunner()
			f.failOn = releaseCreateCall
			err := runTag(f.runner(), testDecl, []string{"-bump", "patch", "-next", tc.kind})
			require.ErrorIs(t, err, errReleaseIncomplete)
			assert.Contains(t, err.Error(), "make tag-resume VERSION=v1.2.4")
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), tc.absent)
		})
	}
}

//nolint:paralleltest // t.Chdir を使うため並列化不可
func TestAbandonSkipsOnlyPrevious(t *testing.T) {
	version := []string{"-version", "v1.2.4", "-next", "minor"}
	abandon := append([]string{"-abandon", "v1.2.3"}, version...)
	broken := func(t *testing.T) *fakeRunner {
		t.Helper()
		writeNote(t)
		f := lineRunner()
		f.errOn = map[string]error{previousViewCall: ghNotFound()}

		return f
	}

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("前の版が揃っているときの実行と同じ手順をすべて行い、諦めた版と足りないものを最後に出す", func(t *testing.T) {
		writeNote(t)
		whole := lineRunner()
		require.NoError(t, runTag(whole.runner(), testDecl, version))

		f := broken(t)
		var buf strings.Builder
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(os.Stderr) })
		require.NoError(t, runTag(f.runner(), testDecl, abandon))
		assert.Equal(t, slices.DeleteFunc(whole.calls, func(c string) bool { return c == previousRecordCall }), f.calls, "違うのは、無い記録を読まないことだけ")

		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		assert.Contains(t, lines[len(lines)-1], "v1.2.3 は公開を終えないまま残っています。足りないもの: Release と、記録の release-record.json")
	})

	for name, tc := range map[string]struct {
		setup func(f *fakeRunner)
		want  error
	}{
		"origin のタグを読めない": {func(f *fakeRunner) { f.failOn = tagListCall }, publishedrelease.ErrRemoteRef},
		"作業ツリーが汚れている":     {func(f *fakeRunner) { f.outputs[statusCall] = " M x\n" }, errDirtyWorktree},
		"手元の基点が進んでいる":     {func(f *fakeRunner) { f.outputs[localBaseCall], f.outputs[aheadCall] = baseRef+"\n", "abc1234 x\n" }, errLocalAhead},
		"残ったタグが違う":        {func(f *fakeRunner) { f.addLocalTag("v1.2.4", ourTag, "別の本文\n") }, errLocalTag},
		"デプロイブランチの木が違う":   {func(f *fakeRunner) { f.recordErr = errDeployTrees }, errDeployTrees},
		"必須の検査の記録が未達":     {func(f *fakeRunner) { f.recordErr = errUnmet }, errUnmet},
		"記録を待つ間に基点が動いた": {func(f *fakeRunner) {
			f.onRecord = func() { f.outputs[tipCall] = otherSHA + "\n" }
		}, errBaseMoved},
		"古い線に昇格していない変更がある": {func(f *fakeRunner) { f.outputs[logCall] = "abc1234 x\n" }, errUnpromoted},
		"記録を待つ間に新しい版が打たれた": {func(f *fakeRunner) { f.onRecord = func() { f.addOriginTag("v1.3.0", previousObject, otherSHA) } }, errTagsMoved},
	} {
		//nolint:paralleltest // t.Chdir を使うため並列化不可
		t.Run("-abandon が在っても、"+name+"なら何も書かずに止まる", func(t *testing.T) {
			f := broken(t)
			tc.setup(f)
			require.ErrorIs(t, runTag(f.runner(), testDecl, abandon), tc.want)
			assert.Empty(t, writes(f.calls))
		})
	}
}

//nolint:paralleltest // t.Chdir を使うため並列化不可
func Test_checkBeforeRecord(t *testing.T) {
	target := tagTarget{next: version{Major: 1, Minor: 2, Patch: 4}, latest: remoteNames("v1.2.3")[0], hasLatest: true}
	bumped := tagArgs{bump: "patch", next: noLine, set: map[string]bool{"bump": true}}
	check := func(f *fakeRunner) error {
		return checkBeforeRecord(f.runner(), testDecl, lineTarget{repo: "o/r", base: "production"}, target, bumped)
	}

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("作業ツリー・基点・ノート・残ったタグの順に確かめ、線を切らないならデフォルトブランチを読まない", func(t *testing.T) {
		writeNote(t)
		f := taggableRunner()
		require.NoError(t, check(f))
		assert.Equal(t, beforeRecord[6:], f.calls)
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("残ったタグが打とうとするタグと同じなら通す", func(t *testing.T) {
		writeNote(t)
		f := taggableRunner()
		f.addLocalTag("v1.2.4", ourTag, "note\n")
		require.NoError(t, check(f))
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("残ったタグを読めなければ、無いと読まずにその誤り", func(t *testing.T) {
		writeNote(t)
		f := taggableRunner()
		f.failOn = localTagCall
		require.ErrorIs(t, check(f), errFakeCommand)
	})
}

func Test_latestTag(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		tags []string
		want string
	}{
		"数値の順で比べる":           {[]string{"v1.9.0", "v1.10.0", "v1.2.0"}, "v1.10.0"},
		"リリースの版でないタグは数えない":   {[]string{"v0.1.0", "nightly", "v1.0.0-rc1", "v0.2.0"}, "v0.2.0"},
		"major を先に比べる":       {[]string{"v2.0.0", "v1.99.99"}, "v2.0.0"},
		"最後に patch を比べる":     {[]string{"v1.2.3", "v1.2.10", "v1.2.4"}, "v1.2.10"},
		"先頭の 0 の在る名前を元のまま返す": {[]string{"v1.02.3", "v1.1.9"}, "v1.02.3"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, got, ok := latestTag(remoteNames(tc.tags...))
			require.True(t, ok)
			assert.Equal(t, tc.want, got.Name)
		})
	}

	t.Run("リリースの版が無ければ見つからないと返す", func(t *testing.T) {
		t.Parallel()
		_, _, ok := latestTag(remoteNames("nightly"))
		assert.False(t, ok)
		_, _, ok = latestTag(nil)
		assert.False(t, ok)
	})
}

func Test_findTag(t *testing.T) {
	t.Parallel()

	t.Run("名前がちょうど同じタグだけを返す", func(t *testing.T) {
		t.Parallel()
		tags := remoteNames("v1.2.30", "v1.2.3")
		got, ok := findTag(tags, "v1.2.3")
		require.True(t, ok)
		assert.Equal(t, "v1.2.3", got.Name)
		_, ok = findTag(tags, "v1.2")
		assert.False(t, ok)
	})
}

func Test_resolveNext(t *testing.T) {
	t.Parallel()

	t.Run("origin の最新のタグから次の版を決め、手元にだけ在るタグを数えない", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		f.addLocalTag("v1.2.4", ourTag, "note\n")
		got, err := resolveNext(f.runner(), "minor")
		require.NoError(t, err)
		assert.Equal(t, "v1.3.0", got.next.String())
		assert.Equal(t, "v1.2.3", got.latest.Name)
		assert.Equal(t, []string{tagListCall}, f.calls)
	})

	// 照会の失敗を「タグが無い」と読むと、初回の案内を出してしまう。
	t.Run("origin を読めなければ、タグが無いと読まずに ErrRemoteRef", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		f.failOn = tagListCall
		_, err := resolveNext(f.runner(), "patch")
		require.ErrorIs(t, err, publishedrelease.ErrRemoteRef)
		require.NotErrorIs(t, err, errNoTag)
	})

	t.Run("origin にタグが無ければ、手元に在っても errNoTag", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{}
		f.addLocalTag("v1.2.4", ourTag, "note\n")
		_, err := resolveNext(f.runner(), "patch")
		require.ErrorIs(t, err, errNoTag)
		assert.Contains(t, err.Error(), "make tag-version VERSION=vX.Y.Z")
	})

	t.Run("未知の粒度は errUnknownBump", func(t *testing.T) {
		t.Parallel()
		_, err := resolveNext(taggableRunner().runner(), "hotfix")
		require.ErrorIs(t, err, errUnknownBump)
	})
}

func Test_existsError(t *testing.T) {
	t.Parallel()

	err := existsError("v1.2.4")
	require.ErrorIs(t, err, errVersionExists)
	assert.Contains(t, err.Error(), "make tag-resume VERSION=v1.2.4、")
	assert.Contains(t, err.Error(), "make tag-line-resume VERSION=v1.2.4 NEXT=")
}

func Test_resolveExplicit(t *testing.T) {
	t.Parallel()

	with := func(names ...string) *fakeRunner {
		f := &fakeRunner{}
		for _, n := range names {
			f.addOriginTag(n, previousObject, previousSHA)
		}

		return f
	}

	for name, tc := range map[string]struct {
		tags []string
		v    string
	}{
		"タグが無ければ形だけを見る":      {nil, "v0.1.0"},
		"最新より patch が1つ新しい版": {[]string{"v1.2.3"}, "v1.2.4"},
		"数値で比べて新しい版":         {[]string{"v1.9.0"}, "v1.10.0"},
		"リリースの版でないタグより古い版":   {[]string{"nightly", "v9.0.0-rc1"}, "v0.1.0"},
	} {
		t.Run(name+"を受け付ける", func(t *testing.T) {
			t.Parallel()
			got, err := resolveExplicit(with(tc.tags...).runner(), tc.v)
			require.NoError(t, err)
			assert.Equal(t, tc.v, got.next.String())
		})
	}

	for name, v := range map[string]string{
		"空": "", "接頭辞が無い": "1.3.0", "プレリリース": "v1.3.0-rc1", "前に空白": " v1.3.0", "先頭に 0": "v1.03.0", "int に収まらない": "v99999999999999999999.0.0",
	} {
		t.Run(name+"の版は origin を読まずに拒む", func(t *testing.T) {
			t.Parallel()
			f := with("v1.2.3")
			_, err := resolveExplicit(f.runner(), v)
			require.ErrorIs(t, err, errVersionFormat)
			assert.Empty(t, f.calls)
		})
	}

	for name, tc := range map[string]struct {
		tags []string
		v    string
		want error
	}{
		"origin に在る最新の版":   {[]string{"v1.2.3"}, "v1.2.3", errVersionExists},
		"origin に在る最新でない版": {[]string{"v1.0.0", "v1.2.3"}, "v1.0.0", errVersionExists},
		"表記の違う既存のタグと同じ版":   {[]string{"v1.02.3"}, "v1.2.3", errVersionNotNewer},
		"最新より古い版":          {[]string{"v1.2.3"}, "v1.2.2", errVersionNotNewer},
	} {
		t.Run(name+"は拒む", func(t *testing.T) {
			t.Parallel()
			_, err := resolveExplicit(with(tc.tags...).runner(), tc.v)
			require.ErrorIs(t, err, tc.want)
		})
	}

	t.Run("手元にだけ残ったタグは、在ると読まない", func(t *testing.T) {
		t.Parallel()
		f := with("v1.2.3")
		f.addLocalTag("v1.2.4", ourTag, "note\n")
		_, err := resolveExplicit(f.runner(), "v1.2.4")
		require.NoError(t, err)
	})

	t.Run("origin を読めなければ ErrRemoteRef", func(t *testing.T) {
		t.Parallel()
		f := with()
		f.failOn = tagListCall
		_, err := resolveExplicit(f.runner(), "v0.1.0")
		require.ErrorIs(t, err, publishedrelease.ErrRemoteRef)
	})
}

func Test_resolveTagVersion(t *testing.T) {
	t.Parallel()

	t.Run("-version が無ければ -bump で決める", func(t *testing.T) {
		t.Parallel()
		got, err := resolveTagVersion(taggableRunner().runner(), tagArgs{bump: "minor", set: map[string]bool{"bump": true}})
		require.NoError(t, err)
		assert.Equal(t, "v1.3.0", got.next.String())
	})

	t.Run("-version があれば指定の版を返す", func(t *testing.T) {
		t.Parallel()
		got, err := resolveTagVersion((&fakeRunner{}).runner(), tagArgs{version: "v0.1.0", set: map[string]bool{"version": true}})
		require.NoError(t, err)
		assert.Equal(t, "v0.1.0", got.next.String())
		assert.False(t, got.hasLatest)
	})

	t.Run("同時に与えると origin を読まずに拒む", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		_, err := resolveTagVersion(f.runner(), tagArgs{bump: "patch", version: "v1.3.0", set: map[string]bool{"bump": true, "version": true}})
		require.ErrorIs(t, err, errVersionWithBump)
		assert.Empty(t, f.calls)
	})
}

func Test_checkPrevious(t *testing.T) {
	t.Parallel()

	target := tagTarget{next: version{Major: 1, Minor: 2, Patch: 4}, latest: remoteNames("v1.2.3")[0], hasLatest: true}
	abandon := func(v string) tagArgs {
		return tagArgs{abandon: v, set: map[string]bool{"version": true, flagAbandon: true}}
	}
	broken := map[string]struct {
		setup   func(f *fakeRunner)
		missing string
	}{
		"Release が無い": {func(f *fakeRunner) { f.errOn = map[string]error{previousViewCall: ghNotFound()} }, "足りないもの: Release と、記録の release-record.json"},
		"記録が無い":       {func(f *fakeRunner) { f.outputs[previousViewCall] = `{"tagName":"v1.2.3","isDraft":false,"assets":[]}` }, "足りないもの: Release に添える記録の release-record.json"},
		"下書き": {func(f *fakeRunner) {
			f.outputs[previousViewCall] = strings.Replace(previousViewBody, "false", "true", 1)
		}, "足りないもの: Release の公開（下書きのまま）"},
		"別の commit の記録": {func(f *fakeRunner) { f.outputs[previousRecordCall] = publishedRecord("v1.2.3", otherSHA) }, "足りないもの: このタグの達成の記録"},
		"別の版の記録":        {func(f *fakeRunner) { f.outputs[previousRecordCall] = publishedRecord("v1.2.2", previousSHA) }, "足りないもの: このタグの達成の記録"},
		"未達の記録": {func(f *fakeRunner) {
			f.outputs[previousRecordCall] = strings.Replace(publishedRecord("v1.2.3", previousSHA), `"met": true`, `"met": false`, 1)
		}, "足りないもの: このタグの達成の記録"},
		"木の無い記録": {func(f *fakeRunner) {
			f.outputs[previousRecordCall] = strings.Replace(publishedRecord("v1.2.3", previousSHA), otherSHA, "", 1)
		}, "足りないもの: このタグの達成の記録"},
		"木が39桁の記録": {func(f *fakeRunner) {
			f.outputs[previousRecordCall] = strings.Replace(publishedRecord("v1.2.3", previousSHA), otherSHA, otherSHA[1:], 1)
		}, "足りないもの: このタグの達成の記録"},
		"木が41桁の記録": {func(f *fakeRunner) {
			f.outputs[previousRecordCall] = strings.Replace(publishedRecord("v1.2.3", previousSHA), otherSHA, otherSHA+"2", 1)
		}, "足りないもの: このタグの達成の記録"},
		"木が16進数でない記録": {func(f *fakeRunner) {
			f.outputs[previousRecordCall] = strings.Replace(publishedRecord("v1.2.3", previousSHA), otherSHA, strings.Repeat("g", 40), 1)
		}, "足りないもの: このタグの達成の記録"},
		"壊れた記録": {func(f *fakeRunner) { f.outputs[previousRecordCall] = "{" }, "足りないもの: このタグの達成の記録"},
	}

	t.Run("揃っていれば通す", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		missing, err := checkPrevious(f.runner(), "o/r", target, tagArgs{})
		require.NoError(t, err)
		assert.Empty(t, missing)
		assert.Equal(t, []string{previousViewCall, previousRecordCall}, f.calls)
	})

	t.Run("タグが1つも無ければ何も問わずに通す", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		_, err := checkPrevious(f.runner(), "o/r", tagTarget{}, tagArgs{})
		require.NoError(t, err)
		assert.Empty(t, f.calls)
	})

	for name, tc := range broken {
		t.Run(name+"なら、版・足りないもの・次に打つ命令を出して止まる", func(t *testing.T) {
			t.Parallel()
			f := taggableRunner()
			tc.setup(f)
			_, err := checkPrevious(f.runner(), "o/r", target, tagArgs{})
			require.ErrorIs(t, err, errPreviousIncomplete)
			assert.Contains(t, err.Error(), "版: v1.2.3")
			assert.Contains(t, err.Error(), tc.missing)
			assert.Contains(t, err.Error(), "make tag-resume VERSION=v1.2.3")
			assert.Contains(t, err.Error(), "ABANDON=v1.2.3")
		})

		t.Run(name+"とき、その版を -abandon で名指せば進む", func(t *testing.T) {
			t.Parallel()
			f := taggableRunner()
			tc.setup(f)
			missing, err := checkPrevious(f.runner(), "o/r", target, abandon("v1.2.3"))
			require.NoError(t, err)
			assert.Contains(t, "足りないもの: "+missing, tc.missing)
		})

		for label, v := range map[string]string{"別の版": "v1.2.2", "空": ""} {
			t.Run(name+"とき、"+label+"を -abandon で名指しても進まない", func(t *testing.T) {
				t.Parallel()
				f := taggableRunner()
				tc.setup(f)
				_, err := checkPrevious(f.runner(), "o/r", target, abandon(v))
				require.ErrorIs(t, err, errAbandonTarget)
			})
		}
	}

	t.Run("揃っている版とタグの無いときの -abandon は errAbandonTarget", func(t *testing.T) {
		t.Parallel()
		_, err := checkPrevious(taggableRunner().runner(), "o/r", target, abandon("v1.2.3"))
		require.ErrorIs(t, err, errAbandonTarget)
		_, err = checkPrevious(taggableRunner().runner(), "o/r", tagTarget{}, abandon(""))
		require.ErrorIs(t, err, errAbandonTarget)
	})

	unread := map[string]struct {
		setup func(f *fakeRunner)
		want  error
	}{
		"Release を読めない":     {func(f *fakeRunner) { f.failOn = previousViewCall }, errFakeCommand},
		"Release の応答が壊れている": {func(f *fakeRunner) { f.outputs[previousViewCall] = "{" }, publishedrelease.ErrResponse},
		"記録を取り寄せられない":       {func(f *fakeRunner) { f.failOn = previousRecordCall }, errFakeCommand},
	}
	for name, tc := range unread {
		for label, a := range map[string]tagArgs{"-abandon が無くても": {}, "-abandon が在っても": abandon("v1.2.3")} {
			t.Run(name+"なら、"+label+"、欠けていると読まずにその誤り", func(t *testing.T) {
				t.Parallel()
				f := taggableRunner()
				tc.setup(f)
				_, err := checkPrevious(f.runner(), "o/r", target, a)
				require.ErrorIs(t, err, tc.want)
				require.NotErrorIs(t, err, errPreviousIncomplete)
			})
		}
	}
}

func Test_previousGap(t *testing.T) {
	t.Parallel()

	latest := remoteNames("v1.2.3")[0]

	for name, tc := range map[string]struct {
		setup  func(f *fakeRunner)
		before string
	}{
		"下書き": {func(f *fakeRunner) {
			f.outputs[previousViewCall] = strings.Replace(previousViewBody, "false", "true", 1)
		}, "下書きを公開するか消すかを決めてから "},
		"使えない記録": {func(f *fakeRunner) { f.outputs[previousRecordCall] = "{" }, "添えてある記録を消すかを決めてから "},
		"記録が無い":  {func(f *fakeRunner) { f.outputs[previousViewCall] = `{"tagName":"v1.2.3","isDraft":false,"assets":[]}` }, ""},
	} {
		t.Run(name+"とき、tag-resume の前に人が決めることを返す", func(t *testing.T) {
			t.Parallel()
			f := taggableRunner()
			tc.setup(f)
			missing, before, err := previousGap(f.runner().published(), "o/r", latest)
			require.NoError(t, err)
			assert.NotEmpty(t, missing)
			assert.Equal(t, tc.before, before)
		})
	}
}

func Test_checkUnmoved(t *testing.T) {
	t.Parallel()

	target := tagTarget{next: version{Major: 1, Minor: 3}, latest: remoteNames("v1.2.3")[0], hasLatest: true}

	for name, setup := range map[string]func(f *fakeRunner){
		"変わっていない":        func(*fakeRunner) {},
		"打つ版のタグだけが届いた":   func(f *fakeRunner) { f.addOriginTag("v1.3.0", tagObject, fakeSHA) },
		"版でないタグだけが足された":  func(f *fakeRunner) { f.addOriginTag("nightly", tagObject, fakeSHA) },
		"最新より古い版だけが足された": func(f *fakeRunner) { f.addOriginTag("v1.2.2", tagObject, fakeSHA) },
	} {
		t.Run(name+"なら、読んだ一覧を返す", func(t *testing.T) {
			t.Parallel()
			f := taggableRunner()
			setup(f)
			tags, err := checkUnmoved(f.runner(), target)
			require.NoError(t, err)
			assert.Len(t, tags, len(f.originTags))
		})
	}

	for name, setup := range map[string]func(f *fakeRunner){
		"打つ版より小さい間の版が届いた":     func(f *fakeRunner) { f.addOriginTag("v1.2.4", tagObject, fakeSHA) },
		"打つ版より新しい版が届いた":       func(f *fakeRunner) { f.addOriginTag("v1.4.0", tagObject, fakeSHA) },
		"最新のタグが消えた":           func(f *fakeRunner) { f.originTags = nil },
		"最新のタグの object が変わった": func(f *fakeRunner) { f.addOriginTag("v1.2.3", tagObject, previousSHA) },
	} {
		t.Run(name+"なら errTagsMoved", func(t *testing.T) {
			t.Parallel()
			f := taggableRunner()
			setup(f)
			_, err := checkUnmoved(f.runner(), target)
			require.ErrorIs(t, err, errTagsMoved)
		})
	}

	t.Run("タグが無いと読んだ後に届いたら errTagsMoved", func(t *testing.T) {
		t.Parallel()
		_, err := checkUnmoved(taggableRunner().runner(), tagTarget{next: target.next})
		require.ErrorIs(t, err, errTagsMoved)
	})

	t.Run("origin を読めなければ ErrRemoteRef", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		f.failOn = tagListCall
		_, err := checkUnmoved(f.runner(), target)
		require.ErrorIs(t, err, publishedrelease.ErrRemoteRef)
	})
}

func Test_repeatedError(t *testing.T) {
	t.Parallel()

	t.Run("線を切る種別なら tag-line-resume を示す", func(t *testing.T) {
		t.Parallel()
		err := repeatedError("v1.2.3", fakeSHA, "minor")
		require.ErrorIs(t, err, errRepeated)
		assert.Contains(t, err.Error(), "make tag-line-resume VERSION=v1.2.3 NEXT=minor")
	})

	t.Run("none なら tag-line-resume を示さない", func(t *testing.T) {
		t.Parallel()
		err := repeatedError("v1.2.3", fakeSHA, noLine)
		require.ErrorIs(t, err, errRepeated)
		assert.NotContains(t, err.Error(), "tag-line-resume")
	})
}

func Test_syncBase(t *testing.T) {
	t.Parallel()

	t.Run("手元に基点のブランチが無ければ、比べずに切り替えて早送りする", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{}
		require.NoError(t, syncBase(f.runner(), "production"))
		assert.Equal(t, []string{fetchAllCall, localBaseCall, switchCall, ffCall}, f.calls)
	})

	t.Run("手元にだけ在る commit があれば、名前を出し、切り替えずに errLocalAhead", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{localBaseCall: baseRef + "\n", aheadCall: "abc1234 手元の直し\n"}}
		err := syncBase(f.runner(), "production")
		require.ErrorIs(t, err, errLocalAhead)
		assert.Contains(t, err.Error(), "abc1234 手元の直し")
		assert.NotContains(t, f.calls, switchCall)
	})

	t.Run("切り替えに失敗したら、いまのブランチを早送りせずにその誤り", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{failOn: switchCall}
		require.ErrorIs(t, syncBase(f.runner(), "production"), errFakeCommand)
		assert.NotContains(t, f.calls, ffCall)
	})

	for _, call := range []string{fetchAllCall, localBaseCall, aheadCall} {
		t.Run("「"+call+"」が失敗したら、切り替えずにその誤り", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{outputs: map[string]string{localBaseCall: baseRef + "\n"}, failOn: call}
			require.ErrorIs(t, syncBase(f.runner(), "production"), errFakeCommand)
			assert.NotContains(t, f.calls, switchCall)
		})
	}
}

func Test_baseTip(t *testing.T) {
	t.Parallel()

	t.Run("origin の基点の先頭を、前後の空白を除いて返す", func(t *testing.T) {
		t.Parallel()
		got, err := baseTip(taggableRunner().runner(), "production")
		require.NoError(t, err)
		assert.Equal(t, fakeSHA, got)
	})

	t.Run("読めなければその誤り", func(t *testing.T) {
		t.Parallel()
		_, err := baseTip((&fakeRunner{failOn: tipCall}).runner(), "production")
		require.ErrorIs(t, err, errFakeCommand)
	})

	for name, out := range map[string]string{
		"空": "\n", "39桁": fakeSHA[1:] + "\n", "41桁": fakeSHA + "1\n", "16進数でない40文字": strings.Repeat("g", 40) + "\n",
	} {
		t.Run(name+"なら errBaseNotTip", func(t *testing.T) {
			t.Parallel()
			_, err := baseTip((&fakeRunner{outputs: map[string]string{tipCall: out}}).runner(), "production")
			require.ErrorIs(t, err, errBaseNotTip)
		})
	}
}

func Test_checkPinned(t *testing.T) {
	t.Parallel()

	t.Run("取り直した先頭が記録の commit なら通す", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		require.NoError(t, checkPinned(f.runner(), "production", fakeSHA))
		assert.Equal(t, []string{baseFetchCall, tipCall}, f.calls)
	})

	t.Run("取り直せても先頭を読めなければその誤り", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		f.failOn = tipCall
		require.ErrorIs(t, checkPinned(f.runner(), "production", fakeSHA), errFakeCommand)
	})

	t.Run("動いていれば errBaseMoved", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkPinned(taggableRunner().runner(), "production", otherSHA), errBaseMoved)
	})

	t.Run("取り直せなければ古い先頭で比べない", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		f.failOn = baseFetchCall
		require.ErrorIs(t, checkPinned(f.runner(), "production", fakeSHA), errFakeCommand)
	})
}

func Test_readLocalTag(t *testing.T) {
	t.Parallel()

	t.Run("名前がちょうど同じタグを返す", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{}
		f.addLocalTag("v1.2.4", ourTag, "note\n")
		got, found, err := readLocalTag(f.runner(), "v1.2.4")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, ourTag, got)
	})

	t.Run("下の階層のタグだけなら無いと返す", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{localTagCall: "refs/tags/v1.2.4/x\tcommit\t" + fakeSHA + "\t\t\n"}}
		_, found, err := readLocalTag(f.runner(), "v1.2.4")
		require.NoError(t, err)
		assert.False(t, found)
	})

	t.Run("列の足りない行は、無いと読まずに errLocalTag", func(t *testing.T) {
		t.Parallel()
		f := &fakeRunner{outputs: map[string]string{localTagCall: "refs/tags/v1.2.4\ttag\n"}}
		_, _, err := readLocalTag(f.runner(), "v1.2.4")
		require.ErrorIs(t, err, errLocalTag)
	})

	t.Run("読めなければその誤り", func(t *testing.T) {
		t.Parallel()
		_, _, err := readLocalTag((&fakeRunner{failOn: localTagCall}).runner(), "v1.2.4")
		require.ErrorIs(t, err, errFakeCommand)
	})
}

func Test_checkLocalTag(t *testing.T) {
	t.Parallel()

	check := func(tag localTag, body string) error {
		f := &fakeRunner{}
		f.addLocalTag("v1.2.4", tag, body)

		return checkLocalTag(f.runner(), tag, "v1.2.4", fakeSHA)
	}

	t.Run("その commit のノートを本文にした annotated tag なら通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, check(ourTag, "note\n"))
	})

	for name, tc := range map[string]struct {
		tag  localTag
		body string
		show string
	}{
		"別の commit":    {localTag{kind: "tag", object: tagObject, target: "commit", commit: otherSHA, name: "v1.2.4"}, "note\n", otherSHA},
		"lightweight":  {localTag{kind: "commit", object: fakeSHA}, "note\n", fakeSHA},
		"commit でないもの": {localTag{kind: "tag", object: tagObject, target: "tree", commit: fakeSHA, name: "v1.2.4"}, "note\n", fakeSHA},
		"違う本文":         {ourTag, "別の本文\n", "本文"},
		"別の名前で打ったもの":   {localTag{kind: "tag", object: tagObject, target: "commit", commit: fakeSHA, name: "v1.2.3"}, "note\n", "v1.2.3"},
	} {
		t.Run(name+"なら、消し方を示して errLocalTag", func(t *testing.T) {
			t.Parallel()
			err := check(tc.tag, tc.body)
			require.ErrorIs(t, err, errLocalTag)
			assert.Contains(t, err.Error(), tc.show)
			assert.Contains(t, err.Error(), "git tag -d v1.2.4")
		})
	}

	for _, call := range []string{localBodyCall, noteShowCall} {
		t.Run("「"+call+"」が失敗したら、同じと読まずにその誤り", func(t *testing.T) {
			t.Parallel()
			f := &fakeRunner{failOn: call}
			f.addLocalTag("v1.2.4", ourTag, "note\n")
			require.ErrorIs(t, checkLocalTag(f.runner(), ourTag, "v1.2.4", fakeSHA), errFakeCommand)
		})
	}
}

func Test_createTagStep(t *testing.T) {
	t.Parallel()

	t.Run("固定した commit に、ノートをそのまま本文にして打つ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, annotateTagCall, createTagStep("v1.2.4", fakeSHA, notePath("v1.2.4")).String())
	})
}

func Test_pushTagStep(t *testing.T) {
	t.Parallel()

	t.Run("名指したタグだけを、上書きせずに push し、上限は push のものを使う", func(t *testing.T) {
		t.Parallel()
		s := pushTagStep("v1.2.4")
		assert.Equal(t, tagPushCall, s.String())
		assert.Equal(t, pushTimeout, s.timeout())
	})
}

func Test_publishTag(t *testing.T) {
	t.Parallel()

	target := tagTarget{next: version{Major: 1, Minor: 2, Patch: 4}, latest: remoteNames("v1.2.3")[0], hasLatest: true}

	t.Run("タグを作り、確かめ、push し、origin で確かめる", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		require.NoError(t, publishTag(f.runner(), target, fakeSHA))
		assert.Equal(t, afterRecord, f.calls)
	})

	stops := map[string]struct {
		setup  func(f *fakeRunner)
		want   error
		writes []string
	}{
		"origin のタグを読めない":               {func(f *fakeRunner) { f.failOn = tagListCall }, publishedrelease.ErrRemoteRef, []string{}},
		"待つ間に新しい版が打たれた":                 {func(f *fakeRunner) { f.addOriginTag("v1.3.0", previousObject, otherSHA) }, errTagsMoved, []string{}},
		"公開直前に手元のタグを読めない":               {func(f *fakeRunner) { f.failOn = localTagCall }, errFakeCommand, []string{}},
		"作った直後のタグを読み直せない":               {func(f *fakeRunner) { f.failOn, f.failSkip = localTagCall, 1 }, errFakeCommand, []string{annotateTagCall}},
		"作った直後のタグが見えない":                 {func(f *fakeRunner) { f.outputs[localTagCall] = "" }, errLocalTag, []string{annotateTagCall}},
		"push が成功しても origin に無い":        {func(f *fakeRunner) { f.pushLost = true }, errNotPushed, []string{annotateTagCall, tagPushCall}},
		"push の後の origin のタグが別の object": {func(f *fakeRunner) { f.pushObject = previousObject }, errTagObject, []string{annotateTagCall, tagPushCall}},
		"手元に無いタグが origin に在る":           {func(f *fakeRunner) { f.addOriginTag("v1.2.4", tagObject, fakeSHA) }, errTagObject, []string{}},
		"残ったタグが別の commit に在る": {func(f *fakeRunner) {
			f.addLocalTag("v1.2.4", localTag{kind: "tag", object: tagObject, target: "commit", commit: otherSHA, name: "v1.2.4"}, "note\n")
		}, errLocalTag, []string{}},
		"同じ commit の別の object が origin に在る": {func(f *fakeRunner) {
			f.addLocalTag("v1.2.4", ourTag, "note\n")
			f.addOriginTag("v1.2.4", previousObject, fakeSHA)
		}, errTagObject, []string{}},
		"打ったタグの本文がノートと違う": {func(f *fakeRunner) { f.outputs[noteShowCall] = "別のノート\n" }, errLocalTag, []string{annotateTagCall}},
		"push が届かない":      {func(f *fakeRunner) { f.failOn = tagPushCall }, errNotPushed, []string{annotateTagCall, tagPushCall}},
		"push の後に読めない":    {func(f *fakeRunner) { f.failOn, f.failSkip = tagListCall, 1 }, errPushUnknown, []string{annotateTagCall, tagPushCall}},
	}
	for name, tc := range stops {
		t.Run(name+"なら止まり、手元のタグを消さない", func(t *testing.T) {
			t.Parallel()
			f := taggableRunner()
			tc.setup(f)
			require.ErrorIs(t, publishTag(f.runner(), target, fakeSHA), tc.want)
			assert.Equal(t, tc.writes, writes(f.calls))
		})
	}

	t.Run("push の失敗の誤りを、確かめの誤りと一緒に返す", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		f.failOn = tagPushCall
		require.ErrorIs(t, publishTag(f.runner(), target, fakeSHA), errFakeCommand)
	})
}

// tagRepo は、bare の origin と、ノートを持つ production を push 済みの作業リポジトリを作り、作業ディレクトリをそこへ
// 移して、ホストの git を使う runner と先頭の commit を返す。
func tagRepo(t *testing.T) (runner, string) {
	t.Helper()

	origin := filepath.Join(t.TempDir(), "origin.git")
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "--bare", "-b", "production", origin)
	gitIn(t, dir, "init", "-q", "-b", "production")
	for _, kv := range [][2]string{{"user.email", "t@example.com"}, {"user.name", "t"}, {"commit.gpgsign", "false"}, {"tag.gpgsign", "false"}, {"push.followTags", "true"}} {
		gitIn(t, dir, "config", kv[0], kv[1])
	}
	require.NoError(t, os.MkdirAll(filepath.Join(dir, releaseNoteDir), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, notePath("v1.2.4")), []byte("# v1.2.4\n\n## 変更\n\n- 本文\n"), 0o600))
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	gitIn(t, dir, "remote", "add", "origin", origin)
	gitIn(t, dir, "push", "-q", "origin", "production")
	t.Chdir(dir)

	return runner{run: run, output: publishedrelease.Output}, gitOut(t, dir, "rev-parse", "HEAD")
}

// TestTagWithGit は、偽の git が写していない挙動を、一時リポジトリに対する本物の git で確かめる。
//
//nolint:paralleltest // t.Chdir を使うため並列化不可
func TestTagWithGit(t *testing.T) {
	target := tagTarget{next: version{Major: 1, Minor: 2, Patch: 4}}

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("タグに署名する端末でも、新しく打つタグと手元に残ったタグの両方を push する", func(t *testing.T) {
		r, sha := tagRepo(t)
		key := filepath.Join(t.TempDir(), "key")
		out, err := exec.CommandContext(t.Context(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput()
		require.NoError(t, err, string(out))
		gitIn(t, ".", "config", "gpg.format", "ssh")
		gitIn(t, ".", "config", "user.signingkey", key+".pub")
		gitIn(t, ".", "config", "tag.gpgsign", "true")

		require.NoError(t, publishTag(r, target, sha))
		assert.Contains(t, gitOut(t, ".", "cat-file", "tag", "refs/tags/v1.2.4"), "SSH SIGNATURE")
		gitIn(t, ".", "push", "-q", "--no-follow-tags", "origin", ":refs/tags/v1.2.4")
		require.NoError(t, publishTag(r, target, sha))

		gitIn(t, ".", "push", "-q", "--no-follow-tags", "origin", ":refs/tags/v1.2.4")
		gitIn(t, ".", "tag", "-d", "v1.2.4")
		gitIn(t, ".", "tag", "-a", "v1.2.4", "-m", "別の本文")
		object := gitOut(t, ".", "rev-parse", "refs/tags/v1.2.4")
		require.ErrorIs(t, publishTag(r, target, sha), errLocalTag)
		assert.Equal(t, object, gitOut(t, ".", "rev-parse", "refs/tags/v1.2.4"))
		tags, err := publishedrelease.RemoteTags(r.output)
		require.NoError(t, err)
		assert.Empty(t, tags)
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("別の版の名前で打ったタグを付け替えたものなら、push せずに止まる", func(t *testing.T) {
		r, sha := tagRepo(t)
		gitIn(t, ".", "tag", "-a", "x", "--cleanup=verbatim", "-F", notePath("v1.2.4"))
		gitIn(t, ".", "update-ref", "refs/tags/v1.2.4", "refs/tags/x")
		require.ErrorIs(t, publishTag(r, target, sha), errLocalTag)
		tags, err := publishedrelease.RemoteTags(r.output)
		require.NoError(t, err)
		assert.Empty(t, tags)
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("見出しを残したタグだけを push し、origin から消えた後の打ち直しは同じ object を使う", func(t *testing.T) {
		r, sha := tagRepo(t)
		gitIn(t, ".", "tag", "-a", "other", "-m", "x")
		require.NoError(t, publishTag(r, target, sha))

		tags, err := publishedrelease.RemoteTags(r.output)
		require.NoError(t, err)
		require.Len(t, tags, 1, "push.followTags が真でも、ほかのタグを送らない")
		assert.Equal(t, sha, tags[0].Commit)
		assert.Equal(t, "# v1.2.4\n\n## 変更\n\n- 本文", gitOut(t, ".", "for-each-ref", "--format=%(contents)", "refs/tags/v1.2.4"))

		require.NoError(t, publishTag(r, target, sha), "既に届いた同じタグ")
		gitIn(t, ".", "push", "-q", "--no-follow-tags", "origin", ":refs/tags/v1.2.4")
		require.NoError(t, publishTag(r, target, sha), "手元にだけ残ったタグ")
		again, err := publishedrelease.RemoteTags(r.output)
		require.NoError(t, err)
		assert.Equal(t, tags, again)
	})

	for name, args := range map[string][]string{
		"lightweight": {"tag", "v1.2.4"},
		"違う本文":        {"tag", "-a", "v1.2.4", "-m", "x"},
		"木を指すもの":      {"tag", "-a", "v1.2.4", "-m", "x", "HEAD^{tree}"},
	} {
		//nolint:paralleltest // t.Chdir を使うため並列化不可
		t.Run("手元に残ったタグが"+name+"なら、消さず push せずに止まる", func(t *testing.T) {
			r, sha := tagRepo(t)
			gitIn(t, ".", args...)
			before := gitOut(t, ".", "rev-parse", "refs/tags/v1.2.4")
			require.ErrorIs(t, publishTag(r, target, sha), errLocalTag)
			assert.Equal(t, before, gitOut(t, ".", "rev-parse", "refs/tags/v1.2.4"))
			tags, err := publishedrelease.RemoteTags(r.output)
			require.NoError(t, err)
			assert.Empty(t, tags)
		})
	}

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("基点が遅れていれば早送りし、手元の食い違うタグでは止まらない", func(t *testing.T) {
		r, first := tagRepo(t)
		gitIn(t, ".", "tag", "-a", "v1.2.3", "-m", "origin")
		gitIn(t, ".", "commit", "-q", "--allow-empty", "-m", "second")
		gitIn(t, ".", "push", "-q", "origin", "production", "refs/tags/v1.2.3")
		tip := gitOut(t, ".", "rev-parse", "HEAD")
		gitIn(t, ".", "switch", "-q", "-c", "work")
		gitIn(t, ".", "branch", "-f", "production", first)
		gitIn(t, ".", "tag", "-f", "-a", "v1.2.3", "-m", "local")

		require.NoError(t, syncBase(r, "production"))
		assert.Equal(t, tip, gitOut(t, ".", "rev-parse", "HEAD"))
		assert.Equal(t, "production", gitOut(t, ".", "branch", "--show-current"))
	})

	//nolint:paralleltest // t.Chdir を使うため並列化不可
	t.Run("手元の基点にだけ在る commit を捨てずに止まる", func(t *testing.T) {
		r, _ := tagRepo(t)
		gitIn(t, ".", "commit", "-q", "--allow-empty", "-m", "手元の直し")
		ahead := gitOut(t, ".", "rev-parse", "HEAD")
		err := syncBase(r, "production")
		require.ErrorIs(t, err, errLocalAhead)
		assert.Contains(t, err.Error(), "手元の直し")
		assert.Equal(t, ahead, gitOut(t, ".", "rev-parse", "refs/heads/production"))
	})
}

func Test_confirmTag(t *testing.T) {
	t.Parallel()

	tags := []publishedrelease.RemoteTag{{Name: "v1.2.4", Object: tagObject, Commit: fakeSHA}}

	t.Run("同じ object なら通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, confirmTag(tags, "v1.2.4", tagObject))
	})

	t.Run("無ければ、同じ命令で続くことを示して errNotPushed", func(t *testing.T) {
		t.Parallel()
		err := confirmTag(nil, "v1.2.4", tagObject)
		require.ErrorIs(t, err, errNotPushed)
		assert.Contains(t, err.Error(), "同じ命令")
	})

	t.Run("同じ commit でも object が違えば、期待と観測を出して errTagObject", func(t *testing.T) {
		t.Parallel()
		err := confirmTag(tags, "v1.2.4", previousObject)
		require.ErrorIs(t, err, errTagObject)
		assert.Contains(t, err.Error(), "期待 "+previousObject+"・観測 "+tagObject)
	})
}

func Test_publishRelease(t *testing.T) {
	t.Parallel()

	out := recordOut{Repo: "o/r", Notes: "tmp/release/v1.2.4/notes.md", Record: "tmp/release/v1.2.4/release-record.json", Body: []byte(fakeRecord)}

	t.Run("作り、添え、読み戻す", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		require.NoError(t, publishRelease(f.runner(), "v1.2.4", out))
		assert.Equal(t, []string{releaseCreateCall, assetUploadCall, assetGetCall}, f.calls)
	})

	t.Run("作れなければ添えない", func(t *testing.T) {
		t.Parallel()
		f := taggableRunner()
		f.failOn = releaseCreateCall
		require.ErrorIs(t, publishRelease(f.runner(), "v1.2.4", out), errFakeCommand)
		assert.Equal(t, []string{releaseCreateCall}, f.calls)
	})
}

func Test_releaseError(t *testing.T) {
	t.Parallel()

	t.Run("元の誤りに tag-resume を添える", func(t *testing.T) {
		t.Parallel()
		err := releaseError(errFakeCommand, "v1.2.4", noLine)
		require.ErrorIs(t, err, errFakeCommand)
		require.ErrorIs(t, err, errReleaseIncomplete)
		assert.Contains(t, err.Error(), "make tag-resume VERSION=v1.2.4")
	})

	t.Run("添えた記録が違うなら、tag-resume を示さず人の判断を求める", func(t *testing.T) {
		t.Parallel()
		err := releaseError(xerrors.Wrap(errAssetMismatch, "x"), "v1.2.4", "minor")
		require.ErrorIs(t, err, errAssetMismatch)
		require.ErrorIs(t, err, errReleaseIncomplete)
		assert.NotContains(t, err.Error(), "make tag-resume")
	})
}
