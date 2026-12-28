package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/atomicwrite"
	"scripts/lib/branchdecl"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

const (
	siteFile = "index.html"
	project  = "terraform-aws-admin-boilerplate"
	viewport = "width=device-width,initial-scale=1"
)

// 公開の有無で変わる段落の class と、その文です。[checkMark] がこの class で探す。
const (
	releaseClass = "release"
	previewClass = "preview"
	previewWord  = "確認用"
)

const (
	boolTrue  = "true"
	boolFalse = "false"
)

// pageStyle は、ページのただ1つの CSS です。`&`・`<`・`>` は、HTML と XML で読み方が違うので使わない。
const pageStyle = `:root{color-scheme:light dark;--b:#c9ced6;--m:#5b6470;--p:#f5f7f9;--a:#0b62c4}
@media(prefers-color-scheme:dark){:root{--b:#434a54;--m:#a5adb8;--p:#1c2026;--a:#7db5ff}}
*{box-sizing:border-box}
body{margin:0 auto;max-width:1040px;padding:24px 16px 64px;font:16px/1.75 system-ui,"Hiragino Sans","Noto Sans JP",sans-serif;overflow-wrap:anywhere}
h1{font-size:1.6rem;line-height:1.35}h2{margin-top:3rem;font-size:1.3rem}h3{font-size:1.1rem;margin:0 0 .4rem}h4{margin:0;font-size:1rem}
a{color:var(--a)}
.note,.preview{border-left:4px solid var(--a);background:var(--p);padding:10px 14px}
.where,.layer,figcaption,caption,summary{color:var(--m);font-size:.9rem}
section{border-top:1px solid var(--b);padding:24px 0 8px;scroll-margin-top:8px}
figure{margin:12px 0}figcaption{margin-top:8px}
svg{display:block;width:auto;height:auto;max-width:max(100%,640px);max-height:1600px;margin:0 auto;background:#fff}
.org,.ou,.acct{border:1px solid var(--b);border-radius:8px;padding:12px}
.org{background:var(--p)}.ou{margin-top:12px;flex:1 1 220px}.ou .ou{margin-top:0}
.row{display:flex;flex-wrap:wrap;gap:12px}
.acct{flex:1 1 190px;background:Canvas}.acct ul{margin:0;padding-left:1.1em}.layer{margin:8px 0 0}
.scroll{overflow-x:auto;border:1px solid var(--b);border-radius:6px}
table{border-collapse:collapse;min-width:100%}caption{text-align:left;padding:6px 12px}
th,td{border-top:1px solid var(--b);padding:6px 12px;text-align:left;vertical-align:top}.count{text-align:right}
`

// pageInput は、ページ1枚の材料です。
type pageInput struct {
	pages     []page
	drawings  map[string]element
	leads     map[string]string
	placement placement
	// release は、公開するときの版と commit。公開しないときは nil。
	release *release
}

// runPage は、図の材料と描いた図と宣言から、公開するページを out の index.html に書きます。
func runPage(d deps, graphs, images, usecases, publish, releaseFile, out string) error {
	in := pageInput{drawings: map[string]element{}, leads: map[string]string{}}
	var err error
	if in.release, err = publishing(d, publish, releaseFile); err != nil {
		return err
	}
	if in.pages, err = readPages(filepath.Join(d.root, graphs, pagesFile)); err != nil {
		return err
	}
	if in.placement, err = readPlacement(d.root); err != nil {
		return err
	}
	for _, p := range in.pages {
		if in.leads[p.Name], err = readLead(filepath.Join(d.root, usecases), p.Name); err != nil {
			return err
		}
		if p.Form != formDiagram {
			continue
		}
		if in.drawings[p.Name], err = readDrawing(filepath.Join(d.root, images), p.Name); err != nil {
			return err
		}
	}
	dst, err := workdir.Recreate(d.root, out)
	if err != nil {
		return xerrors.Join(errUsage, err)
	}
	if err := atomicwrite.Apply(map[string]string{filepath.Join(dst, siteFile): renderPage(buildPage(in))}, filePerm); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "✅ %s page: usecase %d 件（図 %d 件）のページを %s に書きました\n", toolName, len(in.pages), len(in.drawings), out)

	return nil
}

// publishing は、公開するなら、照合の結果 file の版と commit を返します。中身が HEAD と合わなければ落とす。公開しない
// （publish が false）なら file を読まずに nil を返す。
func publishing(d deps, publish, file string) (*release, error) {
	switch publish {
	case boolFalse:
		return nil, nil
	case boolTrue:
	default:
		return nil, xerrors.Wrapf(errUsage, "-publish は %s か %s です（%q）", boolTrue, boolFalse, publish)
	}
	raw, err := fs.ReadFile(os.DirFS(d.root), file)
	if err != nil {
		return nil, xerrors.Join(errRelease, err)
	}
	var r release
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, xerrors.Join(errRelease, err)
	}
	head, err := headCommit(d)
	if err != nil {
		return nil, err
	}
	if _, ok := branchdecl.ParseTag(r.Version); !ok || r.Commit != head {
		return nil, xerrors.Wrapf(errRelease, "照合の結果は %q の %q、HEAD は %s です", r.Version, r.Commit, head)
	}

	return &r, nil
}

func readPages(file string) ([]page, error) {
	raw, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return nil, xerrors.Join(errInput, xerrors.Wrap(err, file))
	}
	var pages []page
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, xerrors.Wrapf(errInput, "%s を解釈できません: %v", file, err)
	}
	if len(pages) == 0 {
		return nil, xerrors.Wrapf(errInput, "%s に、usecase が1つもありません", file)
	}

	return pages, nil
}

func readDrawing(dir, name string) (element, error) {
	raw, err := fs.ReadFile(os.DirFS(dir), name+imageSuffix)
	if err != nil {
		return element{}, xerrors.Join(errInput, xerrors.Wrap(err, name))
	}
	svg, err := parseDrawing(raw)
	if err != nil {
		return element{}, xerrors.Wrap(err, name)
	}

	return svg.with("role", "img").with("aria-label", name+" の構成図。部品と線は、図の下に文字でも載せています"), nil
}

func class(name string, body ...element) element { return tag("div", body...).with("class", name) }

func para(name string, body ...element) element { return tag("p", body...).with("class", name) }

// scroll は、横にはみ出す中身を、キーボードでも送れる枠に入れます。
func scroll(label string, body ...element) element {
	return class("scroll", body...).with("tabindex", "0").with("role", "region").with("aria-label", label)
}

// buildPage は、材料からページの木を組みます。
func buildPage(in pageInput) element {
	sections := make([]element, 0, len(in.pages))
	for _, p := range in.pages {
		sections = append(sections, usecaseSection(in, p))
	}
	body := []element{
		tag("h1", words(project+" の構成図")),
		pageMark(in.release),
		tag("p", words("複数の AWS アカウントの土台（組織・権限・証跡・通知・ネットワークなど）を Terraform で作る、参照用の実装です。アプリケーションそのものと、それを動かす基盤（ECS など）は持ちません。")),
		para("note", words("usecase ごとの図と表は、架空の値を入れた見本（"), tag("code", words("usecases/*/reference")),
			words("）から作っています。アカウントと usecase の対応は、公開している Terraform の宣言（"), tag("code", words("env/")), words(" と "+orgUsecase),
			words("）から作っています。どちらも、実際に動いている環境の状態を読んだものではありません。")),
		para("note", words("図の中の AWS のアイコンは、Amazon Web Services が公開しているものです。このページとリポジトリは、AWS と提携しておらず、AWS の承認も受けていません。")),
		tag("h2", words("アカウントと usecase")),
		tag("p", words("どのアカウントに、どの usecase を置くかです。名前を選ぶと、その説明へ移ります。")),
		para("where", words("アカウントごとに Terraform の root が2つあります。「権限と土台」は、CI の role や state の置き場を持つ identity の root です。「ふだんの基盤」は、その role で変更する workload の root です。")),
		organizationFrame(in.placement.accounts),
		tag("h2", words("usecase ごとの構成")),
	}

	return tag("html",
		tag("head",
			tag("meta").with("charset", "utf-8"),
			tag("meta").with("name", "viewport").with("content", viewport),
			tag("title", words("構成図 - "+project)),
			tag("style", words(pageStyle))),
		tag("body", tag("main", slices.Concat(body, sections)...))).with("lang", "ja")
}

// pageMark は、公開する版と commit か、公開しないページであることを書いた段落です。
func pageMark(r *release) element {
	if r == nil {
		return para(previewClass, words(previewWord+"のページです。公開するものではありません。"))
	}

	return para(releaseClass, words("リリース "), tag("code", words(r.Version)), words(" の commit "), tag("code", words(r.Commit)), words(" から作りました。"))
}

// organizationFrame は、管理アカウントと、OU ごとのメンバーアカウントの枠です。
func organizationFrame(accounts []account) element {
	management := class("row", accountFrame("管理アカウント（"+accounts[0].env+"）", accounts[0]))

	return class("org", slices.Concat([]element{tag("h3", words("組織（AWS Organizations）")), management}, ouFrames(accounts[1:], 0))...)
}

// ouFrames は、OU の並びの depth 番目が同じアカウントを1つの枠にまとめます。枠は OU の名前の順。
func ouFrames(accounts []account, depth int) []element {
	groups := map[string][]account{}
	var names []string
	for _, a := range accounts {
		ou := a.ouPath[depth]
		if groups[ou] == nil {
			names = append(names, ou)
		}
		groups[ou] = append(groups[ou], a)
	}
	slices.Sort(names)
	out := make([]element, 0, len(names))
	for _, ou := range names {
		var here []element
		var below []account
		for _, a := range groups[ou] {
			if len(a.ouPath) == depth+1 {
				here = append(here, accountFrame(a.env, a))
			} else {
				below = append(below, a)
			}
		}
		out = append(out, class("ou", tag("h3", words("OU: "+ou)), class("row", append(here, ouFrames(below, depth+1)...)...)))
	}

	return out
}

func accountFrame(title string, a account) element {
	body := []element{tag("h4", words(title))}
	for _, l := range []struct {
		name     string
		usecases []string
	}{{"権限と土台", a.identity}, {"ふだんの基盤", a.workload}} {
		if len(l.usecases) == 0 {
			continue
		}
		var items []element
		for _, u := range l.usecases {
			items = append(items, tag("li", tag("a", words(u)).with("href", "#"+u)))
		}
		body = append(body, para("layer", words(l.name)), tag("ul", items...))
	}

	return class("acct", body...)
}

func usecaseSection(in pageInput, p page) element {
	body := []element{
		tag("h3", words(p.Name)),
		tag("p", inline(in.leads[p.Name])...),
		para("where", words("置き場所: "+placeText(in.placement, p.Name))),
	}
	if p.Form == formDiagram {
		body = append(body, tag("figure",
			scroll(p.Name+" の構成図", in.drawings[p.Name]),
			tag("figcaption", words("架空の値を入れた見本から描いた図です。"))),
			listing("図の部品と線（文字）", append(slices.Clone(p.Parts), p.Links...)))
	} else {
		body = append(body, scroll(p.Name+" の部品の表", countTable(p.Rows)))
	}
	body = append(body, listing(fmt.Sprintf("ここに載せていない部品の種類（%d）", len(p.Omitted)), p.Omitted),
		para("where", words("詳しい説明: "), tag("code", words("usecases/"+p.Name+"/"+readmeFile))))

	return tag("section", body...).with("id", p.Name)
}

// placeText は、usecase を呼ぶアカウントの名前を、枠と同じ順に並べます。
func placeText(pl placement, usecase string) string {
	var out []string
	for i, a := range pl.accounts {
		if !slices.Contains(a.identity, usecase) && !slices.Contains(a.workload, usecase) {
			continue
		}
		if i == 0 {
			out = append(out, "管理アカウント")
		} else {
			out = append(out, a.env)
		}
	}
	if len(out) == 0 {
		return "まだどのアカウントからも呼んでいません"
	}

	return strings.Join(out, "、")
}

func countTable(rows []row) element {
	lines := make([]element, 0, len(rows))
	for _, r := range rows {
		lines = append(lines, tag("tr", tag("th", words(r.Label)).with("scope", "row"), tag("td", words(strconv.Itoa(r.Count))).with("class", "count")))
	}
	head := tag("tr", tag("th", words("部品")).with("scope", "col"), tag("th", words("数")).with("scope", "col").with("class", "count"))

	return tag("table", tag("caption", words("数は、架空の値を入れた見本の中の数です。")), tag("thead", head), tag("tbody", lines...))
}

// listing は、開くと items を並べる折り畳みです。
func listing(title string, items []string) element {
	lis := make([]element, 0, len(items))
	for _, i := range items {
		lis = append(lis, tag("li", words(i)))
	}

	return tag("details", tag("summary", words(title)), tag("ul", lis...))
}
