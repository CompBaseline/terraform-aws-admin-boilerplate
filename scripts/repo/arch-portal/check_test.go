package main

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const siteTar = "tmp/artifact/artifact.tar"

// untarPage は、公開の tar を読み、ディレクトリと通常のファイルの2つだけであることを確かめて、ページの中身を返します。
func untarPage(t *testing.T, raw []byte) []byte {
	t.Helper()
	r := tar.NewReader(bytes.NewReader(raw))
	h, err := r.Next()
	require.NoError(t, err)
	assert.Equal(t, []any{"./", byte(tar.TypeDir), int64(0o755)}, []any{h.Name, h.Typeflag, h.Mode})
	h, err = r.Next()
	require.NoError(t, err)
	assert.Equal(t, []any{"./" + siteFile, byte(tar.TypeReg), int64(filePerm)}, []any{h.Name, h.Typeflag, h.Mode})
	body, err := io.ReadAll(r)
	require.NoError(t, err)
	_, err = r.Next()
	require.ErrorIs(t, err, io.EOF)

	return body
}

func Test_runCheck(t *testing.T) {
	t.Parallel()

	check := func(d deps, publish string) error {
		return runCheck(d, "decl.json", "tmp/site", publish, siteReleaseFile, siteTar)
	}

	for _, publish := range []string{"false", "true"} {
		t.Run("-publish "+publish+" のページを確かめ、そのバイト列を tar に入れる", func(t *testing.T) {
			t.Parallel()
			root, d := siteRoot(t)
			require.NoError(t, makePage(d, publish))
			var out bytes.Buffer
			d.out = &out
			require.NoError(t, check(d, publish))
			raw, err := os.ReadFile(filepath.Join(root, siteTar))
			require.NoError(t, err)
			page, err := os.ReadFile(filepath.Join(root, "tmp/site", siteFile))
			require.NoError(t, err)
			assert.Equal(t, page, untarPage(t, raw))
			assert.Contains(t, out.String(), "✅")
		})
	}

	for name, c := range map[string]struct {
		publish string
		spoil   func(t *testing.T, root string)
		want    error
	}{
		"確認用のページを公開する": {"true", func(*testing.T, string) {}, errSite},
		"余りのファイルが在る": {"false", func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "tmp/site/plan.json", "{}")
		}, errSite},
		"ページを書き換えた": {"false", func(t *testing.T, root string) {
			t.Helper()
			page := tree(t, filepath.Join(root, "tmp/site"))[siteFile]
			put(t, root, "tmp/site/"+siteFile, strings.Replace(page, "<main>", "<main><script></script>", 1))
		}, errSite},
		"宣言に usecase が増えた": {"false", func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "decl.json", strings.Replace(siteDecl, `"name": "tab"`, `"name": "new"`, 1))
		}, errSite},
		"宣言が無い": {"false", func(t *testing.T, root string) {
			t.Helper()
			require.NoError(t, os.Remove(filepath.Join(root, "decl.json")))
		}, errInput},
		"公開の指定が無い": {"", func(*testing.T, string) {}, errUsage},
	} {
		t.Run(name+"なら落ち、前の tar も残さない", func(t *testing.T) {
			t.Parallel()
			root, d := siteRoot(t)
			require.NoError(t, makePage(d, "false"))
			put(t, root, siteTar, "前の回の tar")
			c.spoil(t, root)
			require.ErrorIs(t, check(d, c.publish), c.want)
			assert.NoFileExists(t, filepath.Join(root, siteTar))
		})
	}

	t.Run("見本を見分けられなければ、ページを見ずに落ち、前の tar も残さない", func(t *testing.T) {
		t.Parallel()
		root, d := siteRoot(t)
		require.NoError(t, makePage(d, "false"))
		put(t, root, siteTar, "前の回の tar")
		d.samples = append(samples(), sample{"通ってしまう悪い見本", valueAccount, func() error { return nil }})
		require.ErrorIs(t, check(d, "false"), errSelf)
		assert.NoFileExists(t, filepath.Join(root, siteTar))
	})

	t.Run("前の回の出力を消せなければ落ちる", func(t *testing.T) {
		t.Parallel()
		root, d := siteRoot(t)
		require.NoError(t, makePage(d, "false"))
		put(t, root, siteTar+"/x", "")
		require.ErrorIs(t, check(d, "false"), errSite)
	})

	t.Run("出力先が tmp の外なら、何も消さずに落ちる", func(t *testing.T) {
		t.Parallel()
		root, d := siteRoot(t)
		require.ErrorIs(t, runCheck(d, "decl.json", "tmp/site", "false", siteReleaseFile, "decl.json"), errUsage)
		assert.FileExists(t, filepath.Join(root, "decl.json"))
	})
}

func Test_readSite(t *testing.T) {
	t.Parallel()

	t.Run("ページだけなら、中身を返す", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		put(t, dir, siteFile, "x")
		got, err := readSite(dir)
		require.NoError(t, err)
		assert.Equal(t, "x", string(got))
	})

	for name, build := range map[string]func(t *testing.T, dir, outside string) error{
		"symlink": func(_ *testing.T, dir, outside string) error {
			return os.Symlink(outside, filepath.Join(dir, siteFile))
		},
		"hard link": func(_ *testing.T, dir, outside string) error { return os.Link(outside, filepath.Join(dir, siteFile)) },
		"ディレクトリ":    func(_ *testing.T, dir, _ string) error { return os.Mkdir(filepath.Join(dir, siteFile), 0o750) },
		"空":         func(*testing.T, string, string) error { return nil },
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, "outside", "x")
			dir := filepath.Join(root, "site")
			require.NoError(t, os.Mkdir(dir, 0o750))
			require.NoError(t, build(t, dir, filepath.Join(root, "outside")))
			_, err := readSite(dir)
			require.ErrorIs(t, err, errSite)
		})
	}

	t.Run("ディレクトリが無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		_, err := readSite(filepath.Join(t.TempDir(), "none"))
		require.ErrorIs(t, err, errSite)
	})
}

func Test_checkNames(t *testing.T) {
	t.Parallel()

	t.Run("ページの1つだけを許す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkNames([]string{siteFile}))
		for _, names := range [][]string{nil, {"other.html"}, {".hidden", siteFile}, {siteFile, "x.svg"}} {
			require.ErrorIs(t, checkNames(names), errSite)
		}
	})
}

func Test_readPlain(t *testing.T) {
	t.Parallel()

	t.Run("名前を1つだけ持つファイルの中身を返し、2つ目の名前が在れば落ちる", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		put(t, dir, "a", "x")
		read := func() ([]byte, error) {
			f, err := os.Open(filepath.Join(dir, "a"))
			require.NoError(t, err)
			defer func() { assert.NoError(t, f.Close()) }()

			return readPlain(f)
		}
		got, err := read()
		require.NoError(t, err)
		assert.Equal(t, "x", string(got))
		require.NoError(t, os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "b")))
		_, err = read()
		require.ErrorIs(t, err, errSite)
	})
}

func Test_checkPage(t *testing.T) {
	t.Parallel()

	in, dc := sampleInput(samplePNG())

	t.Run("組んだままのページは通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkPage([]byte(renderPage(buildPage(in))), dc, nil))
	})

	t.Run("読めない字面は errSite で落ちる", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkPage([]byte("x"), dc, nil), errSite)
	})

	t.Run("違反は、種類が違っても全部並べる", func(t *testing.T) {
		t.Parallel()
		bad := in
		bad.leads = map[string]string{sampleName: "a@example.com"}
		err := checkPage([]byte(renderPage(buildPage(bad))), decl{}, &release{Version: "v1.2.3", Commit: sampleCommit})
		require.ErrorIs(t, err, errSite)
		for _, want := range []string{valueMail, wrongMark, wrongSection} {
			assert.Contains(t, err.Error(), want)
		}
	})
}

func Test_named(t *testing.T) {
	t.Parallel()

	t.Run("要素の名前で見分ける", func(t *testing.T) {
		t.Parallel()
		assert.True(t, named("p")(tag("p")))
		assert.False(t, named("p")(words("p")))
	})
}

func Test_checkMark(t *testing.T) {
	t.Parallel()

	r := &release{Version: "v1.2.3", Commit: "abc"}
	for name, c := range map[string]struct {
		in   element
		r    *release
		want int
	}{
		"確認用":              {tag("p", pageMark(nil)), nil, 0},
		"公開":               {tag("p", pageMark(r)), r, 0},
		"印が無い":             {tag("p"), nil, 1},
		"印が2つ":             {tag("p", pageMark(nil), pageMark(nil)), nil, 1},
		"両方の印":             {tag("p", pageMark(r), pageMark(nil)), r, 2},
		"公開の commit だけが違う": {tag("p", pageMark(&release{Version: "v1.2.3", Commit: "abc0"})), r, 1},
		"公開の版が違う":          {tag("p", pageMark(&release{Version: "v1.2.4", Commit: "abc"})), r, 1},
		"公開の本文に確認用の字が在る": {tag("p", pageMark(r), words(previewWord)), r, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p problems
			checkMark(&p, c.in, c.r)
			assert.Len(t, p, c.want, "%v", p)
		})
	}
}

func Test_renderText(t *testing.T) {
	t.Parallel()

	t.Run("要素の字面を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "<p>&lt;</p>", renderText(tag("p", words("<"))))
	})
}

func Test_checkSections(t *testing.T) {
	t.Parallel()

	dc := decl{Usecases: []usecase{{Name: "a", Form: formDiagram}, {Name: "b", Form: formTable}}}
	a := tag("section", tag("svg")).with("id", "a")
	b := tag("section", tag("table")).with("id", "b")
	for name, c := range map[string]struct {
		in   element
		want int
	}{
		"宣言どおり":    {tag("main", a, b), 0},
		"順が違う":     {tag("main", b, a), 2},
		"節が足りない":   {tag("main", a), 1},
		"節が余る":     {tag("main", a, b, b), 1},
		"図が表に在る":   {tag("main", a, tag("section", tag("svg")).with("id", "b")), 1},
		"節の外に図が在る": {tag("main", a, b, tag("svg")), 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p problems
			checkSections(&p, c.in, dc)
			assert.Len(t, p, c.want, "%v", p)
		})
	}

	t.Run("ページに在った id を文に出さない", func(t *testing.T) {
		t.Parallel()
		var p problems
		checkSections(&p, tag("main", a, tag("section", tag("table")).with("id", "p-abcdwxyz")), dc)
		if assert.Len(t, p, 1) {
			assert.NotContains(t, p[0], "p-abcdwxyz")
			assert.Contains(t, p[0], "2 番目の節が、宣言の b")
		}
	})
}

func Test_checkTargets(t *testing.T) {
	t.Parallel()

	t.Run("行き先の無いリンクだけを名指す", func(t *testing.T) {
		t.Parallel()
		var p problems
		checkTargets(&p, tag("main", tag("section").with("id", "a"), tag("a").with("href", "#a"), tag("a").with("href", "#nowhere")))
		if assert.Len(t, p, 1) {
			assert.Contains(t, p[0], "2 番目のリンク")
			assert.NotContains(t, p[0], "nowhere")
		}
	})
}

func Test_pack(t *testing.T) {
	t.Parallel()

	t.Run("ディレクトリとページの2つだけを、同じ入力なら同じバイト列で入れる", func(t *testing.T) {
		t.Parallel()
		raw, err := pack([]byte("x"))
		require.NoError(t, err)
		again, err := pack([]byte("x"))
		require.NoError(t, err)
		assert.Equal(t, raw, again)
		assert.Equal(t, "x", string(untarPage(t, raw)))
	})
}
