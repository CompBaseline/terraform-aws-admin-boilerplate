package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	siteDecl = `{"usecases": [
		{"name": "net", "form": "diagram", "calls": ["net"], "parts": [{"id": "aws_vpc.a", "label": "A", "match": {"type": "aws_vpc"}}]},
		{"name": "organization-baseline", "form": "table", "calls": ["o"], "parts": [{"label": "組織", "match": {"type": "aws_organizations_organization"}}]},
		{"name": "tab", "form": "table", "calls": ["tab"], "parts": [{"label": "予算", "match": {"type": "aws_budgets_budget"}}]}
	]}`
	sitePages = `[
		{"name": "net", "form": "diagram", "parts": ["A"], "links": ["A → B"], "omitted": ["aws_kms_key"]},
		{"name": "organization-baseline", "form": "table", "rows": [{"label": "組織", "count": 1}], "omitted": []},
		{"name": "tab", "form": "table", "rows": [{"label": "予算", "count": 7}], "omitted": []}
	]`
	siteReleaseFile = "tmp/release.json"
)

// siteRoot は、ページの材料一式と、前の回のページを置いた場所と、その deps です。HEAD は relSHA。
func siteRoot(t *testing.T) (string, deps) {
	t.Helper()
	root := gitRoot(t)
	putPlacement(t, root)
	put(t, root, "decl.json", siteDecl)
	put(t, root, "tmp/graphs/"+pagesFile, sitePages)
	put(t, root, "tmp/images/net.svg", drawnSVG)
	put(t, root, siteReleaseFile, `{"version": "v1.2.4", "commit": "`+relSHA+`"}`)
	for _, u := range []string{"net", "tab", orgUsecase} {
		put(t, root, "usecases/"+u+"/"+readmeFile, "# "+u+"\n\n"+u+" の `説明`。\n")
	}
	put(t, root, "tmp/site/before", "前の回の出力")

	return root, deps{root: root, out: io.Discard, release: goodRelease(t).runner(), samples: samples()}
}

func makePage(d deps, publish string) error {
	return runPage(d, "tmp/graphs", "tmp/images", "usecases", publish, siteReleaseFile, "tmp/site")
}

func Test_runPage(t *testing.T) {
	t.Parallel()

	t.Run("公開しない形は、照合の結果を読まずに、確認用と書いたページだけを置く", func(t *testing.T) {
		t.Parallel()
		root, d := siteRoot(t)
		require.NoError(t, os.Remove(filepath.Join(root, siteReleaseFile)))
		var out bytes.Buffer
		d.out = &out
		require.NoError(t, makePage(d, "false"))
		got := tree(t, filepath.Join(root, "tmp/site"))
		require.Len(t, got, 1)
		assert.Contains(t, got[siteFile], previewWord)
		assert.Contains(t, got[siteFile], "net の <code>説明</code>。")
		assert.Contains(t, got[siteFile], `<td class="count">7</td>`)
		assert.NotContains(t, got[siteFile], relSHA)
		assert.Contains(t, out.String(), "usecase 3 件（図 1 件）")
	})

	t.Run("公開する形は、版と commit を書く", func(t *testing.T) {
		t.Parallel()
		root, d := siteRoot(t)
		require.NoError(t, makePage(d, "true"))
		got := tree(t, filepath.Join(root, "tmp/site"))[siteFile]
		assert.Contains(t, got, "<code>v1.2.4</code> の commit <code>"+relSHA+"</code>")
		assert.NotContains(t, got, previewWord)
	})

	for name, c := range map[string]struct {
		file, body string
		want       error
	}{
		"ページの材料が壊れている": {"tmp/graphs/" + pagesFile, "{", errInput},
		"図が壊れている":      {"tmp/images/net.svg", "<svg>", errMarkup},
		"説明が無い":        {"usecases/tab/" + readmeFile, "# tab\n", errReadme},
		"アカウントが合わない":   {"env/new/main.tf", "", errPlacement},
		"照合の結果が壊れている":  {siteReleaseFile, "{", errRelease},
	} {
		t.Run(name+"なら落ち、前のページに触らない", func(t *testing.T) {
			t.Parallel()
			root, d := siteRoot(t)
			put(t, root, c.file, c.body)
			require.ErrorIs(t, makePage(d, "true"), c.want)
			assert.Equal(t, map[string]string{"before": "前の回の出力"}, tree(t, filepath.Join(root, "tmp/site")))
		})
	}

	t.Run("出力先が tmp の外なら落ちる", func(t *testing.T) {
		t.Parallel()
		_, d := siteRoot(t)
		require.ErrorIs(t, runPage(d, "tmp/graphs", "tmp/images", "usecases", "false", siteReleaseFile, "docs"), errUsage)
	})
}

func Test_publishing(t *testing.T) {
	t.Parallel()

	t.Run("公開しないなら、ファイルが無くても nil", func(t *testing.T) {
		t.Parallel()
		r, err := publishing(deps{root: t.TempDir()}, "false", "none")
		require.NoError(t, err)
		assert.Nil(t, r)
	})

	t.Run("公開するなら、HEAD と合う版と commit を返す", func(t *testing.T) {
		t.Parallel()
		_, d := siteRoot(t)
		r, err := publishing(d, "true", siteReleaseFile)
		require.NoError(t, err)
		assert.Equal(t, &release{Version: "v1.2.4", Commit: relSHA}, r)
	})

	t.Run("公開の指定が true でも false でもなければ落ちる", func(t *testing.T) {
		t.Parallel()
		for _, v := range []string{"", "True", "1", "yes"} {
			_, err := publishing(deps{root: t.TempDir()}, v, "none")
			require.ErrorIs(t, err, errUsage, v)
		}
	})

	for name, body := range map[string]string{
		"commit が HEAD と違う": `{"version": "v1.2.4", "commit": "` + otherSHA + `"}`,
		"版の形でない":            `{"version": "v1.2", "commit": "` + relSHA + `"}`,
		"空の object":         `{}`,
		"JSON でない":          ``,
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			root, d := siteRoot(t)
			put(t, root, siteReleaseFile, body)
			_, err := publishing(d, "true", siteReleaseFile)
			require.ErrorIs(t, err, errRelease)
		})
	}

	t.Run("ファイルが無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		_, d := siteRoot(t)
		_, err := publishing(d, "true", "tmp/none.json")
		require.ErrorIs(t, err, errRelease)
	})

	t.Run("作業ツリーに変更が在れば落ちる", func(t *testing.T) {
		t.Parallel()
		_, d := siteRoot(t)
		f := goodRelease(t)
		f.outputs["git status --porcelain"] = " M a\n"
		d.release = f.runner()
		_, err := publishing(d, "true", siteReleaseFile)
		require.ErrorIs(t, err, errRelease)
	})
}

func Test_readPages(t *testing.T) {
	t.Parallel()

	t.Run("材料を読み、空か壊れているか無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, root, "good", sitePages)
		put(t, root, "empty", "[]")
		put(t, root, "bad", "{")
		got, err := readPages(filepath.Join(root, "good"))
		require.NoError(t, err)
		assert.Len(t, got, 3)
		for _, f := range []string{"empty", "bad", "none"} {
			_, err := readPages(filepath.Join(root, f))
			require.ErrorIs(t, err, errInput, f)
		}
	})
}

func Test_readDrawing(t *testing.T) {
	t.Parallel()

	t.Run("図に、読み上げる名前を付ける", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, root, "net.svg", drawnSVG)
		got, err := readDrawing(root, "net")
		require.NoError(t, err)
		assert.Equal(t, "img", got.attr("role"))
		assert.Contains(t, got.attr("aria-label"), "net の構成図")
		_, err = readDrawing(root, "none")
		require.ErrorIs(t, err, errInput)
	})
}

func Test_class(t *testing.T) {
	t.Parallel()

	t.Run("class の付いた div を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `<div class="a">x</div>`, renderText(class("a", words("x"))))
	})
}

func Test_para(t *testing.T) {
	t.Parallel()

	t.Run("class の付いた段落を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `<p class="a">x</p>`, renderText(para("a", words("x"))))
	})
}

func Test_scroll(t *testing.T) {
	t.Parallel()

	t.Run("キーボードで選べる、名前の付いた枠を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `<div class="scroll" tabindex="0" role="region" aria-label="表">x</div>`, renderText(scroll("表", words("x"))))
	})
}

func Test_buildPage(t *testing.T) {
	t.Parallel()

	in, _ := sampleInput(samplePNG())
	page := buildPage(in)

	t.Run("実環境でないことと、AWS と関係が無いことを書く", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, page.content(), "実際に動いている環境の状態を読んだものではありません")
		assert.Contains(t, page.content(), "AWS と提携しておらず、AWS の承認も受けていません")
	})

	t.Run("usecase の節を1つずつ持つ", func(t *testing.T) {
		t.Parallel()
		assert.Len(t, page.find(named("section")), 1)
		assert.Len(t, page.find(named("h1")), 1)
	})
}

func Test_pageMark(t *testing.T) {
	t.Parallel()

	t.Run("公開の有無で、版と commit か確認用かを書く", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `<p class="preview">確認用のページです。公開するものではありません。</p>`, renderText(pageMark(nil)))
		assert.Equal(t, `<p class="release">リリース <code>v1.2.3</code> の commit <code>abc</code> から作りました。</p>`,
			renderText(pageMark(&release{Version: "v1.2.3", Commit: "abc"})))
	})
}

func Test_organizationFrame(t *testing.T) {
	t.Parallel()

	t.Run("管理アカウントを OU の外に、メンバーを OU の中に置く", func(t *testing.T) {
		t.Parallel()
		got := organizationFrame([]account{{env: "admin"}, {env: "dev", ouPath: []string{"Work"}}})
		ous := got.find(func(e element) bool { return e.attr("class") == "ou" })
		require.Len(t, ous, 1)
		assert.Equal(t, "OU: Workdev", ous[0].content())
		assert.Contains(t, got.content(), "管理アカウント（admin）")
	})
}

func Test_ouFrames(t *testing.T) {
	t.Parallel()

	t.Run("同じ OU をまとめ、入れ子にし、名前の順に並べる", func(t *testing.T) {
		t.Parallel()
		got := class("x", ouFrames([]account{
			{env: "a", ouPath: []string{"W", "P"}}, {env: "b", ouPath: []string{"S"}}, {env: "c", ouPath: []string{"W"}}, {env: "d", ouPath: []string{"W", "P"}},
		}, 0)...)
		assert.Equal(t, "OU: SbOU: WcOU: Pad", got.content())
		assert.Len(t, got.body, 2)
	})

	t.Run("アカウントが無ければ、枠を作らない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, ouFrames(nil, 0))
	})
}

func Test_accountFrame(t *testing.T) {
	t.Parallel()

	t.Run("usecase の在る層だけを、節へのリンクで並べる", func(t *testing.T) {
		t.Parallel()
		got := renderText(accountFrame("dev", account{workload: []string{"net"}}))
		assert.Contains(t, got, `<a href="#net">net</a>`)
		assert.Contains(t, got, "ふだんの基盤")
		assert.NotContains(t, got, "権限と土台")
	})
}

func Test_usecaseSection(t *testing.T) {
	t.Parallel()

	in, _ := sampleInput(samplePNG())

	t.Run("図の節は、図と、部品と線の文字を持つ", func(t *testing.T) {
		t.Parallel()
		p := in.pages[0]
		p.Links = []string{"A → B"}
		got := usecaseSection(in, p)
		assert.Equal(t, sampleName, got.attr("id"))
		assert.Len(t, got.find(named("svg")), 1)
		assert.Empty(t, got.find(named("table")))
		assert.Contains(t, got.content(), "SampleA → B")
	})

	t.Run("表の節は、表を持ち、図を持たない", func(t *testing.T) {
		t.Parallel()
		got := usecaseSection(in, page{Name: "tab", Form: formTable, Rows: []row{{Label: "x", Count: 2}}, Omitted: []string{"aws_a"}})
		assert.Len(t, got.find(named("table")), 1)
		assert.Empty(t, got.find(named("svg")))
		assert.Contains(t, got.content(), "ここに載せていない部品の種類（1）aws_a")
	})
}

func Test_placeText(t *testing.T) {
	t.Parallel()

	t.Run("どちらの層でも数え、どこにも無ければそう書く", func(t *testing.T) {
		t.Parallel()
		pl := placement{accounts: []account{{env: "admin", identity: []string{"a"}}, {env: "dev", workload: []string{"a", "b"}}}}
		assert.Equal(t, "管理アカウント、dev", placeText(pl, "a"))
		assert.Equal(t, "dev", placeText(pl, "b"))
		assert.Contains(t, placeText(pl, "c"), "まだどのアカウントからも")
	})
}

func Test_countTable(t *testing.T) {
	t.Parallel()

	t.Run("見出しを付け、行を並びのまま出す", func(t *testing.T) {
		t.Parallel()
		got := countTable([]row{{Label: "b", Count: 12}, {Label: "a", Count: 1}})
		assert.Equal(t, `<tbody><tr><th scope="row">b</th><td class="count">12</td></tr><tr><th scope="row">a</th><td class="count">1</td></tr></tbody>`,
			renderText(got.find(named("tbody"))[0]))
	})
}

func Test_listing(t *testing.T) {
	t.Parallel()

	t.Run("項目を1つずつ並べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "<details><summary>t</summary><ul><li>a</li><li>b</li></ul></details>", renderText(listing("t", []string{"a", "b"})))
	})
}
