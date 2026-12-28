package main

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"scripts/lib/atomicwrite"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

var (
	errSite = xerrors.New("❌ 公開してはいけない形のページです")
	errSelf = xerrors.New("❌ 公開前の検査が、見本を正しく見分けません")
)

// 違反の種類。見本の検査が、その種類で落ちたことを確かめるのに使う。
const (
	wrongMark    = "公開の印"
	wrongSection = "usecase の節"
	wrongFiles   = "公開するファイルの集合"
)

// runCheck は、site のページを確かめ、確かめたバイト列そのものを out の tar に入れます。先に、見本を見分けられることを
// 確かめる。1つでも問題が在れば、tar を残さない。
func runCheck(d deps, declFile, site, publish, releaseFile, out string) error {
	file, err := workdir.Resolve(d.root, out)
	if err != nil {
		return xerrors.Join(errUsage, err)
	}
	if err := os.Remove(file); err != nil && !xerrors.Is(err, os.ErrNotExist) {
		return xerrors.Join(errSite, err)
	}
	if err := checkSelf(samples()); err != nil {
		return err
	}
	dc, err := readDecl(filepath.Join(d.root, declFile))
	if err != nil {
		return err
	}
	r, err := publishing(d, publish, releaseFile)
	if err != nil {
		return err
	}
	raw, err := readSite(filepath.Join(d.root, site))
	if err != nil {
		return err
	}
	if err := checkPage(raw, dc, r); err != nil {
		return err
	}
	body, err := pack(raw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return xerrors.Join(errSite, err)
	}
	if err := atomicwrite.Apply(map[string]string{file: string(body)}, filePerm); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "✅ %s check: 見本 %d 件を見分け、ページ %d バイトを確かめて %s に入れました\n", toolName, len(samples()), len(raw), out)

	return nil
}

// readSite は、dir のただ1つのページを読みます。ほかの物が在るか、ページが通常のファイルでないか、ほかの名前からも
// 指されていれば落とす。
func readSite(dir string) ([]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, xerrors.Join(errSite, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if err := checkNames(names); err != nil {
		return nil, err
	}
	// os.Root は、dir の外を指す symlink を開かない。
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, xerrors.Join(errSite, err)
	}
	f, err := root.OpenFile(siteFile, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, xerrors.Join(errSite, xerrors.Wrap(err, wrongFiles), root.Close())
	}
	raw, err := readPlain(f)

	return raw, xerrors.Join(err, f.Close(), root.Close())
}

// checkNames は、公開するファイルが、ページの1つだけであることを確かめます。図はページの中に入れる。
func checkNames(names []string) error {
	if !slices.Equal(names, []string{siteFile}) {
		return xerrors.Wrapf(errSite, "%s: %s だけのはずが、%q です", wrongFiles, siteFile, names)
	}

	return nil
}

// readPlain は、開いたファイル f が、名前を1つだけ持つ通常のファイルなら、中身を返します。
func readPlain(f *os.File) ([]byte, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, xerrors.Join(errSite, err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || !ok || sys.Nlink != 1 {
		return nil, xerrors.Wrapf(errSite, "%s: %s が、名前を1つだけ持つ通常のファイルではありません", wrongFiles, siteFile)
	}
	raw, err := io.ReadAll(f)

	return raw, xerrors.Wrap(err, siteFile)
}

// checkPage は、公開する字面 raw が、許す形だけでできていて、禁じる値を持たず、宣言 dc の usecase をちょうど持ち、公開の
// 有無 r に合う印を持つことを確かめます。
func checkPage(raw []byte, dc decl, r *release) error {
	e, err := parsePage(raw)
	if err != nil {
		return xerrors.Join(errSite, err)
	}
	var p problems
	checkShape(&p, e, pageShape)
	commit := ""
	if r != nil {
		commit = r.Commit
	}
	checkValues(&p, e, commit)
	checkMark(&p, e, r)
	checkSections(&p, e, dc)
	checkTargets(&p, e)

	return p.err(errSite)
}

func named(name string) func(element) bool { return func(e element) bool { return e.name == name } }

// checkMark は、公開するページが版と commit だけを、公開しないページが「確認用」だけを出していることを確かめます。
func checkMark(p *problems, e element, r *release) {
	marks := e.find(func(c element) bool { return c.attr("class") == releaseClass || c.attr("class") == previewClass })
	want := renderText(pageMark(r))
	if len(marks) != 1 || renderText(marks[0]) != want {
		p.add("%s: 版と commit か「%s」の段落が、ちょうど1つ、決めた文で在りません", wrongMark, previewWord)
	}
	if r != nil && strings.Contains(e.content(), previewWord) {
		p.add("%s: 公開するページに「%s」があります", wrongMark, previewWord)
	}
}

func renderText(e element) string {
	var b strings.Builder
	e.render(&b)

	return b.String()
}

// checkSections は、usecase の節が宣言とちょうど同じ順に在り、図の節は図を1つ、表の節は表を1つ持つことを確かめます。
func checkSections(p *problems, e element, dc decl) {
	sections := e.find(named("section"))
	got, want := make([]string, 0, len(sections)), make([]string, 0, len(dc.Usecases))
	for _, s := range sections {
		form := fmt.Sprintf("図 %d・表 %d", len(s.find(named("svg"))), len(s.find(named("table"))))
		got = append(got, s.attr("id")+"（"+form+"）")
	}
	for _, u := range dc.Usecases {
		form := "図 0・表 1"
		if u.Form == formDiagram {
			form = "図 1・表 0"
		}
		want = append(want, u.Name+"（"+form+"）")
	}
	if !slices.Equal(got, want) {
		p.add("%s: ページは %s、宣言は %s です", wrongSection, strings.Join(got, "、"), strings.Join(want, "、"))
	}
	inSections := 0
	for _, s := range sections {
		inSections += len(s.find(named("svg")))
	}
	if n := len(e.find(named("svg"))); n != inSections {
		p.add("%s: 節の外に図が %d 個あります", wrongSection, n-inSections)
	}
}

// checkTargets は、ページの中のリンクの先が、どれもページに在ることを確かめます。
func checkTargets(p *problems, e element) {
	ids := map[string]bool{}
	for _, s := range e.find(named("section")) {
		ids["#"+s.attr("id")] = true
	}
	for _, a := range e.find(named("a")) {
		// `#` で始まらない参照は checkShape が落とす。
		if h := a.attr("href"); strings.HasPrefix(h, "#") && !ids[h] {
			p.add("%s: リンクの先 %q がページにありません", wrongSection, a.attr("href"))
		}
	}
}

// pack は、ページ raw だけを入れた tar を返します。形は actions/upload-pages-artifact が作る物（`./` と、その下のファイル）
// に合わせる。
func pack(raw []byte) ([]byte, error) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	epoch := time.Unix(0, 0)
	for _, h := range []*tar.Header{
		{Typeflag: tar.TypeDir, Name: "./", Mode: 0o755, ModTime: epoch, Format: tar.FormatUSTAR},
		{Typeflag: tar.TypeReg, Name: "./" + siteFile, Mode: filePerm, Size: int64(len(raw)), ModTime: epoch, Format: tar.FormatUSTAR},
	} {
		if err := w.WriteHeader(h); err != nil {
			return nil, xerrors.Wrap(err, "tar")
		}
	}
	if _, err := w.Write(raw); err != nil {
		return nil, xerrors.Wrap(err, "tar")
	}
	if err := w.Close(); err != nil {
		return nil, xerrors.Wrap(err, "tar")
	}

	return b.Bytes(), nil
}
