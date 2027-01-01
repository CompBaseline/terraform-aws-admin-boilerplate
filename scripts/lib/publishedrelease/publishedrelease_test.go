package publishedrelease

import (
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/releaserecord"
	"scripts/lib/xerrors"
)

const (
	fakeSHA = "1111111111111111111111111111111111111111"
	// resumeTree は、タグの木。commit（fakeSHA）と違う値にして、取り違えを見分ける。
	resumeTree = "3333333333333333333333333333333333333333"
	tagRef     = "refs/tags/v1.2.4"
	lineRef    = "refs/heads/release/v1.3.0"

	remoteCall      = "git remote get-url --all origin"
	pushURLCall     = "git remote get-url --push --all origin"
	ghRepoCall      = "gh repo view --json nameWithOwner --jq .nameWithOwner"
	tagRefCall      = "ls-remote " + tagRef
	fetchTagCall    = "fetch tag v1.2.4"
	tagCommitCall   = "git rev-parse --verify refs/tags/v1.2.4^{commit}"
	tagTreeCall     = "git rev-parse --verify refs/tags/v1.2.4^{tree}"
	releaseViewCall = "gh release view v1.2.4 --repo o/r --json tagName,isDraft,assets"
	releaseViewBody = `{"tagName":"v1.2.4","isDraft":false,"assets":[{"name":"release-record.json"}]}`
	assetGetCall    = "gh release download v1.2.4 --repo o/r --pattern release-record.json --output -"
)

var errFakeCommand = xerrors.New("fake command failed")

type fake struct {
	calls   []string
	outputs map[string]string
	errOn   map[string]error
	// refs は、origin の ref の commit（無い ref は「無い」）。
	refs map[string]string
}

func (f *fake) runner() Runner {
	return Runner{Output: f.output, RemoteRef: f.remoteRef, FetchTag: f.fetchTag}
}

func (f *fake) output(name string, args ...string) (string, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)

	return f.outputs[call], f.errOn[call]
}

func (f *fake) remoteRef(ref string) (string, bool, error) {
	call := "ls-remote " + ref
	f.calls = append(f.calls, call)
	sha, ok := f.refs[ref]

	return sha, ok, f.errOn[call]
}

func (f *fake) fetchTag(tag string) error {
	call := "fetch tag " + tag
	f.calls = append(f.calls, call)

	return f.errOn[call]
}

// metRecord は、版 release の、commit sha に結びつく記録の JSON を返す。met が偽なら行も未達にする。
func metRecord(t *testing.T, met bool, release, sha string) []byte {
	t.Helper()
	status := releaserecord.Met
	if !met {
		status = releaserecord.Unmet
	}
	rec := releaserecord.Record{
		Version: 1, Release: release, SHA: sha, Tree: resumeTree, Met: met, Problems: []string{},
		Verify: releaserecord.Run{ID: 1, Attempt: 1}, Drift: releaserecord.Run{ID: 2, Attempt: 1},
		Usecases: []releaserecord.Usecase{{Name: "finops", Met: met, Rows: []releaserecord.Row{{Check: "drift", Unit: "env/prd", Status: status}}}},
	}
	body, err := rec.Marshal()
	require.NoError(t, err)

	return body
}

// publishedRunner は、v1.2.4 が origin に在り、公開済みの Release に達成の記録が添えてある状態の fake を返す。
func publishedRunner(t *testing.T) *fake {
	t.Helper()

	return &fake{
		refs:  map[string]string{tagRef: fakeSHA},
		errOn: map[string]error{},
		outputs: map[string]string{
			remoteCall: "git@github.com:o/r.git\n", pushURLCall: "git@github.com:o/r.git\n", ghRepoCall: "o/r\n",
			tagCommitCall: fakeSHA + "\n", tagTreeCall: resumeTree + "\n",
			releaseViewCall: releaseViewBody, assetGetCall: string(metRecord(t, true, "v1.2.4", fakeSHA)),
		},
	}
}

func ghExit(msg string) error {
	return xerrors.Wrap(&exec.ExitError{Stderr: []byte(msg + "\n")}, "failed: gh")
}

func ghNotFound() error { return ghExit("release not found") }

func TestCheck(t *testing.T) {
	t.Parallel()

	t.Run("origin のタグと公開済みの Release の達成の記録を確かめ、リポジトリとタグの commit を返す", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		repo, sha, err := Check(f.runner(), "v1.2.4")
		require.NoError(t, err)
		assert.Equal(t, "o/r", repo)
		assert.Equal(t, fakeSHA, sha)
		assert.Equal(t, []string{
			ghRepoCall, remoteCall, pushURLCall, tagRefCall, fetchTagCall, tagCommitCall, tagTreeCall,
			releaseViewCall, assetGetCall,
		}, f.calls)
	})

	cases := map[string]struct {
		setup func(f *fake)
		want  error
	}{
		"origin にタグが無い":         {func(f *fake) { delete(f.refs, tagRef) }, ErrNoTag},
		"origin のタグを照会できない":     {func(f *fake) { f.errOn[tagRefCall] = ErrRemoteRef }, ErrRemoteRef},
		"手元のタグが origin と違う":     {func(f *fake) { f.outputs[tagCommitCall] = resumeTree + "\n" }, ErrTagDiffers},
		"Release が無い":           {func(f *fake) { f.errOn = map[string]error{releaseViewCall: ghNotFound()} }, ErrNoRelease},
		"Release が下書き":          {func(f *fake) { f.outputs[releaseViewCall] = strings.Replace(releaseViewBody, "false", "true", 1) }, ErrDraft},
		"origin と gh の対象が違う":    {func(f *fake) { f.outputs[ghRepoCall] = "other/r\n" }, ErrRepo},
		"Release の記録が JSON でない": {func(f *fake) { f.outputs[assetGetCall] = "not json" }, ErrRecord},
	}
	for name, tc := range cases {
		t.Run(name+"なら止まる", func(t *testing.T) {
			t.Parallel()
			f := publishedRunner(t)
			tc.setup(f)
			_, _, err := Check(f.runner(), "v1.2.4")
			require.ErrorIs(t, err, tc.want)
		})
	}

	// どの呼び出しも、出力を返しながら失敗しうる。誤りを捨てると、手元に残った物で照合が続く。
	calls := []string{tagCommitCall, tagTreeCall, releaseViewCall, assetGetCall}
	for i, call := range calls {
		t.Run("「"+call+"」が出力を返しながら失敗したら、その誤りで止まり、後を問わない", func(t *testing.T) {
			t.Parallel()
			f := publishedRunner(t)
			f.errOn[call] = errFakeCommand
			_, _, err := Check(f.runner(), "v1.2.4")
			require.ErrorIs(t, err, errFakeCommand)
			for _, later := range calls[i+1:] {
				assert.NotContains(t, f.calls, later)
			}
		})
	}

	t.Run("Release の記録が未達なら ErrRecord", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.outputs[assetGetCall] = string(metRecord(t, false, "v1.2.4", fakeSHA))
		_, _, err := Check(f.runner(), "v1.2.4")
		require.ErrorIs(t, err, ErrRecord)
	})
}

func TestResolveTag(t *testing.T) {
	t.Parallel()

	t.Run("リポジトリと、origin と同じ手元のタグの commit と木を返し、Release は読まない", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		got, err := ResolveTag(f.runner(), "v1.2.4")
		require.NoError(t, err)
		assert.Equal(t, Tag{Repo: "o/r", SHA: fakeSHA, Tree: resumeTree}, got)
		assert.Equal(t, []string{ghRepoCall, remoteCall, pushURLCall, tagRefCall, fetchTagCall, tagCommitCall, tagTreeCall}, f.calls)
	})

	t.Run("手元にだけ在るタグなら、手元を読まずに ErrNoTag", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		delete(f.refs, tagRef)
		_, err := ResolveTag(f.runner(), "v1.2.4")
		require.ErrorIs(t, err, ErrNoTag)
		assert.NotContains(t, f.calls, tagCommitCall)
	})

	t.Run("手元のタグの commit が origin と違えば、無いとは読まずに ErrTagDiffers", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.outputs[tagCommitCall] = resumeTree + "\n"
		_, err := ResolveTag(f.runner(), "v1.2.4")
		require.ErrorIs(t, err, ErrTagDiffers)
		require.NotErrorIs(t, err, ErrNoTag)
	})

	t.Run("取り寄せられなければ、同じ commit の手元のタグが在っても続けずにその誤り", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn[fetchTagCall] = errFakeCommand
		_, err := ResolveTag(f.runner(), "v1.2.4")
		require.ErrorIs(t, err, errFakeCommand)
		require.NotErrorIs(t, err, ErrTagDiffers)
		assert.NotContains(t, f.calls, tagTreeCall)
	})

	t.Run("手元の違うタグのせいで取り寄せが失敗したら、ErrTagDiffers と取り寄せの誤り", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn[fetchTagCall] = errFakeCommand
		f.outputs[tagCommitCall] = resumeTree + "\n"
		_, err := ResolveTag(f.runner(), "v1.2.4")
		require.ErrorIs(t, err, ErrTagDiffers)
		require.ErrorIs(t, err, errFakeCommand)
	})

	t.Run("取り寄せも手元のタグの読み取りも失敗したら、取り寄せの誤り", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn[fetchTagCall], f.errOn[tagCommitCall] = errFakeCommand, ErrRemoteRef
		f.outputs[tagCommitCall] = ""
		_, err := ResolveTag(f.runner(), "v1.2.4")
		require.ErrorIs(t, err, errFakeCommand)
		require.NotErrorIs(t, err, ErrTagDiffers)
	})
}

func TestReadRecord(t *testing.T) {
	t.Parallel()

	t.Run("そのタグの Release に添えた記録を取り寄せて読む", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		rec, err := ReadRecord(f.runner(), "o/r", "v1.2.4")
		require.NoError(t, err)
		assert.Equal(t, fakeSHA, rec.SHA)
		assert.Equal(t, "v1.2.4", rec.Release)
		assert.Equal(t, []string{assetGetCall}, f.calls)
	})

	t.Run("読めない中身なら ErrRecord", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.outputs[assetGetCall] = "not json"
		_, err := ReadRecord(f.runner(), "o/r", "v1.2.4")
		require.ErrorIs(t, err, ErrRecord)
	})

	t.Run("取り寄せられなければ、壊れていると読まずにその誤り", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn[assetGetCall] = errFakeCommand
		_, err := ReadRecord(f.runner(), "o/r", "v1.2.4")
		require.ErrorIs(t, err, errFakeCommand)
		require.NotErrorIs(t, err, ErrRecord)
	})
}

func Test_checkRelease(t *testing.T) {
	t.Parallel()

	t.Run("そのタグの公開済みの Release に記録の asset があれば通す", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		require.NoError(t, checkRelease(f.runner(), "o/r", "v1.2.4"))
		assert.Equal(t, []string{releaseViewCall}, f.calls)
	})

	t.Run("記録の asset が無ければ ErrNoRelease", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.outputs[releaseViewCall] = `{"tagName":"v1.2.4","isDraft":false,"assets":[{"name":"other.json"}]}`
		require.ErrorIs(t, checkRelease(f.runner(), "o/r", "v1.2.4"), ErrNoRelease)
	})

	t.Run("Release が無ければ ErrNoRelease", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn = map[string]error{releaseViewCall: ghNotFound()}
		require.ErrorIs(t, checkRelease(f.runner(), "o/r", "v1.2.4"), ErrNoRelease)
	})

	t.Run("下書きなら ErrDraft", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.outputs[releaseViewCall] = `{"tagName":"v1.2.4","isDraft":true,"assets":[{"name":"release-record.json"}]}`
		err := checkRelease(f.runner(), "o/r", "v1.2.4")
		require.ErrorIs(t, err, ErrDraft)
		require.NotErrorIs(t, err, ErrNoRelease)
	})

	t.Run("isDraft だけが欠けた応答なら ErrResponse", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.outputs[releaseViewCall] = `{"tagName":"v1.2.4","assets":[{"name":"release-record.json"}]}`
		require.ErrorIs(t, checkRelease(f.runner(), "o/r", "v1.2.4"), ErrResponse)
	})

	// 読めないことを「無い」と読むと、tag-resume へ誤って案内する。
	t.Run("Release を読めなければ無いと読まずにその誤り", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn[releaseViewCall] = errFakeCommand
		err := checkRelease(f.runner(), "o/r", "v1.2.4")
		require.ErrorIs(t, err, errFakeCommand)
		require.NotErrorIs(t, err, ErrNoRelease)
	})
}

func TestLookup(t *testing.T) {
	t.Parallel()

	t.Run("公開済みの Release なら在ると返し、asset の名前を返す", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		found, assets, err := Lookup(f.runner(), "o/r", "v1.2.4")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, []string{RecordAsset}, assets)
		assert.Equal(t, []string{releaseViewCall}, f.calls)
	})

	t.Run("gh が Release を見つけられなければ、誤りでなく無いと返す", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn = map[string]error{releaseViewCall: ghNotFound()}
		found, _, err := Lookup(f.runner(), "o/r", "v1.2.4")
		require.NoError(t, err)
		assert.False(t, found)
	})

	t.Run("下書きなら ErrDraft", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.outputs[releaseViewCall] = `{"tagName":"v1.2.4","isDraft":true,"assets":[{"name":"release-record.json"}]}`
		_, _, err := Lookup(f.runner(), "o/r", "v1.2.4")
		require.ErrorIs(t, err, ErrDraft)
	})

	for name, body := range map[string]string{
		"タグが違う":           `{"tagName":"v1.2.3","isDraft":false,"assets":[{"name":"release-record.json"}]}`,
		"assets が無い":      `{"tagName":"v1.2.4","isDraft":false}`,
		"isDraft が無い":     `{"tagName":"v1.2.4","assets":[{"name":"release-record.json"}]}`,
		"tagName が無い":     `{"isDraft":false,"assets":[{"name":"release-record.json"}]}`,
		"名前の無い asset":     `{"tagName":"v1.2.4","isDraft":false,"assets":[{"name":"release-record.json"},{"name":""}]}`,
		"name の欠けた asset": `{"tagName":"v1.2.4","isDraft":false,"assets":[{"name":"release-record.json"},{}]}`,
		"JSON でない":        "not json",
	} {
		t.Run(name+"なら ErrResponse", func(t *testing.T) {
			t.Parallel()
			f := publishedRunner(t)
			f.outputs[releaseViewCall] = body
			_, _, err := Lookup(f.runner(), "o/r", "v1.2.4")
			require.ErrorIs(t, err, ErrResponse)
		})
	}

	// 読めないことを「無い」と読むと、在る Release に重ねて作ろうとする。
	t.Run("ほかの理由で読めなければ無いと読まずにその誤り", func(t *testing.T) {
		t.Parallel()
		f := publishedRunner(t)
		f.errOn = map[string]error{releaseViewCall: ghExit("HTTP 502")}
		found, _, err := Lookup(f.runner(), "o/r", "v1.2.4")
		require.Error(t, err)
		assert.False(t, found)
	})
}

func Test_releaseNotFound(t *testing.T) {
	t.Parallel()

	t.Run("gh が release not found と答えて終わったなら真", func(t *testing.T) {
		t.Parallel()
		assert.True(t, releaseNotFound(ghNotFound()))
	})

	for name, stderr := range map[string]string{"末尾の改行が CRLF": "release not found\r\n", "末尾に改行が無い": "release not found"} {
		t.Run(name+"でも真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, releaseNotFound(&exec.ExitError{Stderr: []byte(stderr)}))
		})
	}

	t.Run("ほかの stderr で終わったなら偽", func(t *testing.T) {
		t.Parallel()
		assert.False(t, releaseNotFound(&exec.ExitError{Stderr: []byte("HTTP 502\n")}))
	})

	// 文言を含むだけのほかの失敗を「無い」と読むと、在る Release に重ねて作ろうとする。
	for name, stderr := range map[string]string{
		"文言の前に別の文":        "error: release not found in cache; HTTP 502\n",
		"文言の後に別の行":        "release not found\nHTTP 502\n",
		"別の名前の not found": "asset release not found\n",
		"前に改行、後に改行2つ":     "\nrelease not found\n\n",
		"前後に空白":           " release not found \n",
		"改行の無い文言の後に空白":    "release not found ",
		"後に改行2つ":          "release not found\n\n",
	} {
		t.Run(name+"なら偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, releaseNotFound(&exec.ExitError{Stderr: []byte(stderr)}))
		})
	}

	t.Run("終了の誤りでなければ偽", func(t *testing.T) {
		t.Parallel()
		assert.False(t, releaseNotFound(errFakeCommand))
		assert.False(t, releaseNotFound(nil))
	})
}

func TestCheckRecord(t *testing.T) {
	t.Parallel()

	good := func() releaserecord.Record {
		var rec releaserecord.Record
		require.NoError(t, json.Unmarshal(metRecord(t, true, "v1.2.4", fakeSHA), &rec))
		return rec
	}

	t.Run("達成で欠けの無い記録なら通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, CheckRecord(good(), "v1.2.4", fakeSHA, resumeTree))
	})

	cases := map[string]func(r *releaserecord.Record){
		"記録の形の版が違う":           func(r *releaserecord.Record) { r.Version = 2 },
		"検査の run が無い":         func(r *releaserecord.Record) { r.Verify.ID = 0 },
		"drift の run が無い":     func(r *releaserecord.Record) { r.Drift.ID = 0 },
		"問題が残っている":            func(r *releaserecord.Record) { r.Problems = []string{"x"} },
		"usecase が無い":         func(r *releaserecord.Record) { r.Usecases = nil },
		"行が未達":                func(r *releaserecord.Record) { r.Usecases[0].Rows[0].Status = releaserecord.Unmet },
		"usecase が未達":         func(r *releaserecord.Record) { r.Usecases[0].Met = false },
		"usecase に行が無い":       func(r *releaserecord.Record) { r.Usecases[0].Rows = nil },
		"検査の run が再実行":        func(r *releaserecord.Record) { r.Verify.Attempt = 2 },
		"drift の run が再実行":    func(r *releaserecord.Record) { r.Drift.Attempt = 2 },
		"検査の attempt が無い":     func(r *releaserecord.Record) { r.Verify.Attempt = 0 },
		"drift の attempt が無い": func(r *releaserecord.Record) { r.Drift.Attempt = 0 },
		"木がタグと違う":             func(r *releaserecord.Record) { r.Tree = strings.Repeat("9", 40) },
		"行の検査の名前が空":           func(r *releaserecord.Record) { r.Usecases[0].Rows[0].Check = "" },
		"行の単位が空":              func(r *releaserecord.Record) { r.Usecases[0].Rows[0].Unit = "" },
		"usecase の名前が空":       func(r *releaserecord.Record) { r.Usecases[0].Name = "" },
	}
	for name, mutate := range cases {
		t.Run(name+"なら ErrRecord", func(t *testing.T) {
			t.Parallel()
			rec := good()
			mutate(&rec)
			require.ErrorIs(t, CheckRecord(rec, "v1.2.4", fakeSHA, resumeTree), ErrRecord)
		})
	}
}

func TestParseRecord(t *testing.T) {
	t.Parallel()

	t.Run("未知のキーは ErrRecord", func(t *testing.T) {
		t.Parallel()
		_, err := ParseRecord("r", []byte(`{"met":true,"extra":1}`))
		require.ErrorIs(t, err, ErrRecord)
	})

	t.Run("記録を読む", func(t *testing.T) {
		t.Parallel()
		rec, err := ParseRecord("r", []byte(`{"met":true,"release":"v1.0.0"}`))
		require.NoError(t, err)
		assert.Equal(t, releaserecord.Record{Met: true, Release: "v1.0.0"}, rec)
	})
}

func TestResolveRepo(t *testing.T) {
	t.Parallel()

	out := func(fetch, push, gh string) func(string, ...string) (string, error) {
		return func(name string, args ...string) (string, error) {
			switch {
			case name == "gh":
				return gh, nil
			case slices.Contains(args, "--push"):
				return push, nil
			default:
				return fetch, nil
			}
		}
	}

	for _, remote := range []string{"git@github.com:o/r.git\n", "https://github.com/o/r\n", "ssh://git@github.com/O/R.git"} {
		t.Run(strings.TrimSpace(remote)+" と gh の o/r は同じ", func(t *testing.T) {
			t.Parallel()
			got, err := ResolveRepo(out(remote, remote, "o/r\n"))
			require.NoError(t, err)
			assert.Equal(t, "o/r", got)
		})
	}

	cases := map[string]func(string, ...string) (string, error){
		"gh の対象が違う":           out("git@github.com:o/r.git", "git@github.com:o/r.git", "fork/r"),
		"push の URL が違う":      out("git@github.com:o/r.git", "git@github.com:fork/r.git", "o/r"),
		"push の URL の1つが違う":   out("git@github.com:o/r.git", "git@github.com:o/r.git\ngit@github.com:fork/r.git", "o/r"),
		"origin が GitHub でない": out("/tmp/repo", "/tmp/repo", "o/r"),
		"push の URL が返らない":    out("git@github.com:o/r.git", "", "o/r"),
	}
	for name, f := range cases {
		t.Run(name+"なら ErrRepo", func(t *testing.T) {
			t.Parallel()
			_, err := ResolveRepo(f)
			require.ErrorIs(t, err, ErrRepo)
		})
	}

	t.Run("gh を読めなければその誤り", func(t *testing.T) {
		t.Parallel()
		_, err := ResolveRepo(func(string, ...string) (string, error) { return "", errFakeCommand })
		require.ErrorIs(t, err, errFakeCommand)
	})
}
