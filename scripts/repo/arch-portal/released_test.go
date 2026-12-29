package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/publishedrelease"
	"scripts/lib/releaserecord"
	"scripts/lib/xerrors"
)

const (
	relSHA   = "1111111111111111111111111111111111111111"
	otherSHA = "2222222222222222222222222222222222222222"
	relTree  = "3333333333333333333333333333333333333333"

	relHead   = "git rev-parse --verify HEAD^{commit}"
	relStatus = "git status --porcelain"
	relList   = "gh api --paginate repos/o/r/releases?per_page=100 --jq .[] | {tag_name, draft} | @json"
	relView   = "gh release view v1.2.4 --repo o/r --json tagName,isDraft,assets"
	relAsset  = "gh release download v1.2.4 --repo o/r --pattern release-record.json --output -"
	relOut    = "tmp/arch-portal/release.json"
)

var errFake = xerrors.New("fake command failed")

type fakeRelease struct {
	outputs map[string]string
	refs    map[string]string
	// fail は、この表記の呼び出し（ref の照会は ref の名前）を失敗させる。
	fail string
	// moved は、名指した ref が2回目の照会から返す commit。
	moved map[string]string
	asked map[string]int
}

func (f *fakeRelease) runner() publishedrelease.Runner {
	return publishedrelease.Runner{
		Output: func(name string, args ...string) (string, error) {
			call := name + " " + strings.Join(args, " ")
			if call == f.fail {
				return "", errFake
			}

			return f.outputs[call], nil
		},
		RemoteRef: func(ref string) (string, bool, error) {
			if ref == f.fail {
				return "", false, errFake
			}
			f.asked[ref]++
			if sha, ok := f.moved[ref]; ok && f.asked[ref] > 1 {
				return sha, true, nil
			}
			sha, ok := f.refs[ref]

			return sha, ok, nil
		},
		FetchTag: func(string) error { return nil },
	}
}

// goodRelease は、起動の commit を、公開済みの v1.2.4 だけが指す状態です。前の版と、下書きも在る。
func goodRelease(t *testing.T) *fakeRelease {
	t.Helper()
	rec := releaserecord.Record{
		Version: 1, Release: "v1.2.4", SHA: relSHA, Tree: relTree, Met: true, Problems: []string{},
		Verify: releaserecord.Run{ID: 1, Attempt: 1}, Drift: releaserecord.Run{ID: 2, Attempt: 1},
		Usecases: []releaserecord.Usecase{{Name: "u", Met: true, Rows: []releaserecord.Row{{Check: "c", Unit: "x", Status: releaserecord.Met}}}},
	}
	body, err := rec.Marshal()
	require.NoError(t, err)

	return &fakeRelease{
		asked: map[string]int{},
		refs:  map[string]string{"refs/tags/v1.2.3": otherSHA, "refs/tags/v1.2.4": relSHA, "refs/tags/v1.2.5": relSHA},
		outputs: map[string]string{
			relHead: relSHA + "\n",
			relList: `{"tag_name":"v1.2.5","draft":true}` + "\n" + `{"tag_name":"v1.2.4","draft":false}` + "\n" + `{"tag_name":"v1.2.3","draft":false}` + "\n",
			relView: `{"tagName":"v1.2.4","isDraft":false,"assets":[{"name":"release-record.json"}]}`, relAsset: string(body),
			"git remote get-url --all origin":                       "git@github.com:o/r.git\n",
			"git remote get-url --push --all origin":                "git@github.com:o/r.git\n",
			"gh repo view --json nameWithOwner --jq .nameWithOwner": "o/r\n",
			"git rev-parse --verify refs/tags/v1.2.4^{commit}":      relSHA + "\n",
			"git rev-parse --verify refs/tags/v1.2.4^{tree}":        relTree + "\n",
		},
	}
}

// releasedDeps は、前の回の結果が残った場所と、その場所の deps を返します。
func releasedDeps(t *testing.T, f *fakeRelease) (string, *bytes.Buffer, deps) {
	t.Helper()
	root := gitRoot(t)
	put(t, root, relOut, "前の回の結果")
	var out bytes.Buffer

	return root, &out, deps{root: root, out: &out, environ: []string{"GITHUB_SHA=" + relSHA}, release: f.runner()}
}

func Test_runReleased(t *testing.T) {
	t.Parallel()

	t.Run("起動の commit を指す公開済みの Release が1つなら、版と commit を書く", func(t *testing.T) {
		t.Parallel()
		root, out, d := releasedDeps(t, goodRelease(t))
		require.NoError(t, runReleased(d, relOut))
		raw, err := os.ReadFile(filepath.Join(root, relOut))
		require.NoError(t, err)
		assert.JSONEq(t, `{"version":"v1.2.4","commit":"`+relSHA+`"}`, string(raw))
		assert.Contains(t, out.String(), "v1.2.4")
	})

	t.Run("書く先のディレクトリが無ければ作る", func(t *testing.T) {
		t.Parallel()
		root, _, d := releasedDeps(t, goodRelease(t))
		require.NoError(t, runReleased(d, "tmp/new/release.json"))
		assert.FileExists(t, filepath.Join(root, "tmp/new/release.json"))
	})

	for name, tc := range map[string]struct {
		breakIt func(f *fakeRelease)
		want    error
	}{
		"公開済みの Release が無い":      {func(f *fakeRelease) { f.outputs[relList] = "" }, errRelease},
		"Release の一覧を読めない":       {func(f *fakeRelease) { f.fail = relList }, errFake},
		"HEAD が起動の commit と違う":   {func(f *fakeRelease) { f.outputs[relHead] = otherSHA + "\n" }, errRelease},
		"記録の asset が無い":          {func(f *fakeRelease) { f.outputs[relView] = `{"tagName":"v1.2.4","isDraft":false,"assets":[]}` }, publishedrelease.ErrNoRelease},
		"記録を読めない":                {func(f *fakeRelease) { f.outputs[relAsset] = "nope" }, publishedrelease.ErrRecord},
		"記録の commit が違う":         {func(f *fakeRelease) { f.outputs[relAsset] = strings.ReplaceAll(f.outputs[relAsset], relSHA, otherSHA) }, publishedrelease.ErrRecord},
		"記録の木が違う":                {func(f *fakeRelease) { f.outputs[relAsset] = strings.ReplaceAll(f.outputs[relAsset], relTree, otherSHA) }, publishedrelease.ErrRecord},
		"記録が未達":                  {func(f *fakeRelease) { f.outputs[relAsset] = strings.ReplaceAll(f.outputs[relAsset], "true", "false") }, publishedrelease.ErrRecord},
		"選んだ後にタグが別の commit へ動いた": {func(f *fakeRelease) { f.moved = map[string]string{"refs/tags/v1.2.4": otherSHA} }, errRelease},
	} {
		t.Run(name+"なら、前の回の結果も残さずに落ちる", func(t *testing.T) {
			t.Parallel()
			f := goodRelease(t)
			tc.breakIt(f)
			root, _, d := releasedDeps(t, f)
			require.ErrorIs(t, runReleased(d, relOut), tc.want)
			assert.NoFileExists(t, filepath.Join(root, relOut))
		})
	}

	// 照合の中で手元のタグも動いた先を指していても、選んだときの commit と比べて落とす。
	t.Run("タグが、記録ごと別の commit へ揃って動いても落ちる", func(t *testing.T) {
		t.Parallel()
		f := goodRelease(t)
		f.moved = map[string]string{"refs/tags/v1.2.4": otherSHA}
		f.outputs["git rev-parse --verify refs/tags/v1.2.4^{commit}"] = otherSHA + "\n"
		f.outputs[relAsset] = strings.ReplaceAll(f.outputs[relAsset], relSHA, otherSHA)
		root, _, d := releasedDeps(t, f)
		err := runReleased(d, relOut)
		require.ErrorIs(t, err, errRelease)
		assert.ErrorContains(t, err, "変わりました")
		assert.NoFileExists(t, filepath.Join(root, relOut))
	})

	t.Run("前の回の結果を消せなければ、外へ問わずに落ちる", func(t *testing.T) {
		t.Parallel()
		root, _, d := releasedDeps(t, goodRelease(t))
		put(t, root, "tmp/dir/x", "")
		d.release = publishedrelease.Runner{}
		require.ErrorIs(t, runReleased(d, "tmp/dir"), errRelease)
	})

	t.Run("書く先が tmp の外なら usage で落ちる", func(t *testing.T) {
		t.Parallel()
		_, _, d := releasedDeps(t, goodRelease(t))
		require.ErrorIs(t, runReleased(d, "docs/release.json"), errUsage)
	})
}

func Test_startedCommit(t *testing.T) {
	t.Parallel()

	t.Run("起動の commit と HEAD が同じなら返す", func(t *testing.T) {
		t.Parallel()
		_, _, d := releasedDeps(t, goodRelease(t))
		sha, err := startedCommit(d)
		require.NoError(t, err)
		assert.Equal(t, relSHA, sha)
	})

	for name, env := range map[string][]string{"無い": nil, "commit の名前でない": {"GITHUB_SHA=main"}} {
		t.Run("起動の commit が"+name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			_, _, d := releasedDeps(t, goodRelease(t))
			d.environ = env
			_, err := startedCommit(d)
			require.ErrorIs(t, err, errRelease)
		})
	}
}

func Test_headCommit(t *testing.T) {
	t.Parallel()

	for name, breakIt := range map[string]func(f *fakeRelease){
		"HEAD を読めない":     func(f *fakeRelease) { f.fail = relHead },
		"作業ツリーの差分を読めない":  func(f *fakeRelease) { f.fail = relStatus },
		"作業ツリーに差分が在る":    func(f *fakeRelease) { f.outputs[relStatus] = " M a\n" },
		"追跡していないファイルが在る": func(f *fakeRelease) { f.outputs[relStatus] = "?? a\n" },
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			f := goodRelease(t)
			breakIt(f)
			_, _, d := releasedDeps(t, f)
			_, err := headCommit(d)
			require.ErrorIs(t, err, errRelease)
		})
	}
}

func Test_environ(t *testing.T) {
	t.Parallel()

	t.Run("名前がちょうど同じ変数の値を返す", func(t *testing.T) {
		t.Parallel()
		env := []string{"GITHUB_SHA_X=a", "GITHUB_SHA=b=c"}
		assert.Equal(t, "b=c", environ(env, "GITHUB_SHA"))
		assert.Empty(t, environ(env, "GITHUB"))
	})
}

func Test_releaseTag(t *testing.T) {
	t.Parallel()

	t.Run("下書きと、別の commit の Release は数えない", func(t *testing.T) {
		t.Parallel()
		tag, err := releaseTag(goodRelease(t).runner(), relSHA)
		require.NoError(t, err)
		assert.Equal(t, "v1.2.4", tag)
	})

	for name, tc := range map[string]struct {
		breakIt func(f *fakeRelease)
		text    string
	}{
		"下書きの Release だけが指す": {func(f *fakeRelease) { f.outputs[relList] = `{"tag_name":"v1.2.4","draft":true}` }, "0 件"},
		"Release の無いタグだけが指す": {func(f *fakeRelease) { f.outputs[relList] = `{"tag_name":"v1.2.3","draft":false}` }, "0 件"},
		"2つの Release が指す": {func(f *fakeRelease) {
			f.outputs[relList] = strings.ReplaceAll(f.outputs[relList], "true", "false")
		}, "2 件"},
		"版の形のものと、そうでないものが指す": {func(f *fakeRelease) {
			f.outputs[relList] += `{"tag_name":"preview","draft":false}`
			f.refs["refs/tags/preview"] = relSHA
		}, "2 件"},
		"版の形でない Release だけが指す": {func(f *fakeRelease) {
			f.outputs[relList] = `{"tag_name":"preview","draft":false}`
			f.refs["refs/tags/preview"] = relSHA
		}, "版の形"},
		"先頭が 0 の版の Release だけが指す": {func(f *fakeRelease) {
			f.outputs[relList] = `{"tag_name":"v01.2.4","draft":false}`
			f.refs["refs/tags/v01.2.4"] = relSHA
		}, "版の形"},
		"タグを照会できない":         {func(f *fakeRelease) { f.fail = "refs/tags/v1.2.3" }, errFake.Error()},
		"タグの無い Release が在る": {func(f *fakeRelease) { delete(f.refs, "refs/tags/v1.2.3") }, "origin にありません"},
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			f := goodRelease(t)
			tc.breakIt(f)
			_, err := releaseTag(f.runner(), relSHA)
			require.ErrorIs(t, err, errRelease)
			require.ErrorContains(t, err, tc.text)
		})
	}
}

func Test_publishedTags(t *testing.T) {
	t.Parallel()

	t.Run("下書きでない Release のタグを返す", func(t *testing.T) {
		t.Parallel()
		tags, err := publishedTags(goodRelease(t).runner())
		require.NoError(t, err)
		assert.Equal(t, []string{"v1.2.4", "v1.2.3"}, tags)
	})

	for name, body := range map[string]string{
		"JSON でない行":    "nope\n",
		"タグの名前の無い行":    `{"tag_name":null,"draft":false}`,
		"下書きかを言わない行":   `{"tag_name":"v1.2.4","draft":null}`,
		"読める行の後の読めない行": `{"tag_name":"v1.2.4","draft":false}` + "\n\n",
	} {
		t.Run(name+"が在れば落ちる", func(t *testing.T) {
			t.Parallel()
			f := goodRelease(t)
			f.outputs[relList] = body
			_, err := publishedTags(f.runner())
			require.ErrorIs(t, err, errRelease)
		})
	}

	t.Run("リポジトリを決められなければ落ちる", func(t *testing.T) {
		t.Parallel()
		f := goodRelease(t)
		f.outputs["git remote get-url --all origin"] = "/tmp/x\n"
		_, err := publishedTags(f.runner())
		require.ErrorIs(t, err, publishedrelease.ErrRepo)
	})
}
