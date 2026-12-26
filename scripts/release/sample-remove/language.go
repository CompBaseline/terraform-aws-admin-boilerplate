package main

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/checksdecl"
	"scripts/lib/markers"
	"scripts/lib/mddoc"
	"scripts/lib/xerrors"
)

// 文書の言語の区分。消すかどうかではなく、残す言語（choice）を1度だけ選ぶ。
//
// 印の名前空間は2つある。doc-pair は訳が在ることを述べる文と設定で、片方の言語に畳むと落とすか戻す行に替え、両方を残すなら
// 中身を残して印だけを外す。doc-language は言語を選ぶ操作の記述で、どれを選んでも落とす。
const (
	classLanguage = "language"
	nsPair        = "doc-pair"
	nsLanguage    = "doc-language"

	// languageFile は、選んだ言語の宣言。印の有無から決めると、印が事故ですべて消えた木と、両方を残すと選んだ木を見分けられない。
	languageFile = "scripts/release/sample-remove/doc-language.state"
	doclangFile  = "scripts/lib/doclang/doclang.go"
	exemptFile   = ".agents/doc-pair/doc-pair.toml"
	repoLintFile = ".github/workflows/repo-lint.yaml"
)

// choice は、文書の言語の選択です。
type choice string

const (
	choicePending choice = "pending"
	choiceEn      choice = "en"
	choiceJa      choice = "ja"
	choiceBoth    choice = "both"
)

var choices = []choice{choiceEn, choiceJa, choiceBoth}

var (
	errLanguageChoice = xerrors.New("❌ 文書の言語を LANG_CHOICE で選んでください（何も書き換えていません）\n" +
		"  LANG_CHOICE=en    英語だけを残す。訳（X.ja.md）を消す\n" +
		"  LANG_CHOICE=ja    日本語だけを残す。訳を正本の名前（X.md）へ移す\n" +
		"  LANG_CHOICE=both  両方を残す。文書は変えず、言語を選ぶための印だけを外す")
	errLanguageDecided = xerrors.New("❌ 文書の言語は選び終えています。別の言語には変えられません")
	errLanguageState   = xerrors.New("❌ 文書の言語の宣言 " + languageFile + " と実物が食い違います")
	errPair            = xerrors.New("❌ 訳と正本の対を畳めません")
	errOneLine         = xerrors.New("❌ 書き換える行がちょうど1行に当たりません")
	errLinks           = xerrors.New("❌ 畳んだ木のリンクが解決しません")
	errUntracked       = xerrors.New("❌ 消すディレクトリに、追跡していないファイルがあります")
	errDirty           = xerrors.New("❌ 作業ツリーに commit していない変更があります。結果を1つの commit に積むので、先に commit するか戻してください（何も書き換えていません）")
)

var (
	currentRe = regexp.MustCompile(`(?m)^const Current = [A-Za-z]+$`)
	// resultsRe は、repo-lint が検査の結果を集める行のうち、対の検査のもの。YAML のブロック文字列の中なので印を置けない。
	resultsRe     = regexp.MustCompile(`(?m)^ *doc-pair-lint \$\{\{ steps\.doc-pair-lint\.outcome \}\} .*\n`)
	exemptTableRe = regexp.MustCompile(`^\s*\[\[([^\[\]"]+)\]\]\s*(?:#.*)?$`)
	exemptPathRe  = regexp.MustCompile(`^\s*path\s*=\s*"([^"]*)"`)
	externalRe    = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*:|//)`)
)

// languageEntry は、言語を選ぶ入口の名前。どれを選んでも、選んだ後の木に残してはならない。
var languageEntry = []string{"LANG_CHOICE", "DOC_LANG", "folded-language"}

// parseChoice は、選んだ言語 v を読みます。知らない値は errLanguageChoice。
func parseChoice(v string) (choice, error) {
	if c := choice(v); slices.Contains(choices, c) {
		return c, nil
	}
	return "", xerrors.Wrapf(errLanguageChoice, "%q", v)
}

// folds は、片方の言語だけを残す選択かを返します。
func (c choice) folds() bool { return c == choiceEn || c == choiceJa }

// withChoice は、ds の言語の区分の domain を、選択 c のものに替えて返します。両方を残すなら、消すパスと、残ってはならない
// 名前のうち訳に関わるものを持たず、許しは入口の名前が残るもの（作り直す生成物とリリースノート）だけを持つ。
func withChoice(ds []domain, c choice) []domain {
	out := slices.Clone(ds)
	for i, d := range out {
		if d.classOf() != classLanguage {
			continue
		}
		out[i].choice = c
		if !c.folds() {
			out[i].paths, out[i].words = nil, languageEntry
			out[i].leftovers = slices.DeleteFunc(slices.Clone(d.leftovers), func(l leftover) bool {
				return !slices.Contains([]string{makefilesReadme, makeRules, releaseNotes}, l.glob)
			})
		}
	}
	return out
}

// choiceOf は、ds の言語の区分の domain の選択を返します。無ければ空。
func choiceOf(ds []domain) choice {
	for _, d := range ds {
		if d.classOf() == classLanguage {
			return d.choice
		}
	}
	return ""
}

// languageLeft は、宣言と実物が食い違わないことを確かめ、言語をまだ選んでいないかを返します。印の数は counts。
func languageLeft(root string, d domain, counts map[string]int) (bool, error) {
	c, err := readChoice(root)
	if err != nil {
		return false, err
	}
	src, err := os.ReadFile(filepath.Clean(filepath.Join(root, doclangFile)))
	if err != nil {
		return false, readErr(doclangFile, err)
	}
	want := currentLine(c)
	if got := currentRe.FindAllString(string(src), -1); !slices.Equal(got, []string{want}) {
		return false, xerrors.Wrapf(errLanguageState, "%s の言語の行が %q です（宣言は %s）", doclangFile, got, c)
	}
	for _, p := range d.paths {
		if has, err := anyPath(root, []string{p}); err != nil {
			return false, err
		} else if has == c.folds() {
			return false, xerrors.Wrapf(errLanguageState, "宣言は %s です。%s の有無が合いません", c, p)
		}
	}
	for _, ns := range d.namespaces() {
		if (counts[ns] > 0) != (c == choicePending) {
			return false, xerrors.Wrapf(errLanguageState, "宣言は %s なのに、%s の印が %d 個あります", c, ns, counts[ns])
		}
	}
	return c == choicePending, nil
}

// readChoice は、選んだ言語の宣言を読みます。
func readChoice(root string) (choice, error) {
	b, err := os.ReadFile(filepath.Clean(filepath.Join(root, languageFile)))
	if err != nil {
		return "", readErr(languageFile, err)
	}
	c := choice(strings.TrimSuffix(string(b), "\n"))
	if c != choicePending && !slices.Contains(choices, c) {
		return "", xerrors.Wrapf(errLanguageState, "知らない値 %q", c)
	}
	return c, nil
}

// currentLine は、選択 c の木で doclang が正本の言語を宣言する行です。
func currentLine(c choice) string {
	if c == choiceJa {
		return "const Current = Japanese"
	}
	return "const Current = English"
}

// checkDecided は、選び終えた木に、選んだものと違う言語 c を渡していれば errLanguageDecided を返します。
func checkDecided(root string, c choice) error {
	if got, err := readChoice(root); err != nil {
		return err
	} else if c != "" && got != c {
		return xerrors.Wrapf(errLanguageDecided, "選んだ言語: %s / 渡された言語: %s", got, c)
	}
	return nil
}

// folding は、言語を畳む間に持ち回るもの。
type folding struct {
	choice choice
	// canon は、日本語を残すときの、正本のパスから元の正本の中身への写し。アンカーの付け替えの元になる。
	canon map[string]string
}

// seedLanguage は、言語の選択 c の文書の移し替えを p に置きます。印の解釈より先に置くので、後の段は移した後の本文を読む。
func seedLanguage(root string, c choice, files []string, p *plan) (folding, error) {
	fold := folding{choice: c, canon: map[string]string{}}
	var translations []string
	for _, f := range files {
		if strings.HasSuffix(f, translationSuffix) && !p.gone(f) {
			translations = append(translations, f)
		}
	}
	if len(translations) == 0 {
		return folding{}, xerrors.Wrap(errPair, "訳が1つもありません")
	}
	if !c.folds() {
		return fold, nil
	}
	for _, ja := range translations {
		canon := strings.TrimSuffix(ja, translationSuffix) + ".md"
		if !slices.Contains(files, canon) {
			return folding{}, xerrors.Wrapf(errPair, "%s の正本がありません", ja)
		}
		if c == choiceJa {
			if err := adoptTranslation(root, canon, ja, &fold, p); err != nil {
				return folding{}, err
			}
		}
	}
	p.translations = translations
	if c == choiceJa {
		return fold, checkUntranslated(root, files, fold, p)
	}
	return fold, nil
}

// adoptTranslation は、訳 ja の本文に正本 canon の front matter を付けたものを、canon の書き換えとして p に置きます。
func adoptTranslation(root, canon, ja string, fold *folding, p *plan) error {
	en, err := mddoc.ReadRegular(root, canon)
	if err != nil {
		return err
	}
	tr, err := mddoc.ReadRegular(root, ja)
	if err != nil {
		return err
	}
	out, err := joinTranslation(path.Base(canon), string(en), string(tr))
	if err != nil {
		return xerrors.Wrap(err, ja)
	}
	fold.canon[canon] = string(en)
	p.writes[canon] = out
	return nil
}

// joinTranslation は、正本 en の front matter と、訳 tr の頭の注記（正本の名前 base を名指す引用）を外した本文をつなぎます。
// 間の空行は正本に合わせる。
func joinTranslation(base, en, tr string) (string, error) {
	enLines, jaLines := strings.Split(en, "\n"), strings.Split(tr, "\n")
	at := firstText(jaLines, 0)
	name := regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])` + regexp.QuoteMeta(base) + `(?:[^A-Za-z0-9_/-]|$)`)
	if at == len(jaLines) || !strings.HasPrefix(jaLines[at], ">") || !name.MatchString(jaLines[at]) {
		return "", xerrors.Wrapf(errPair, "頭に正本 %s を名指す注記がありません", base)
	}
	for at < len(jaLines) && strings.HasPrefix(jaLines[at], ">") {
		at++
	}
	if at = firstText(jaLines, at); at == len(jaLines) {
		return "", xerrors.Wrap(errPair, "注記の後ろに本文がありません")
	}
	head := enLines[:firstText(enLines, mddoc.FrontMatterEnd(enLines))]
	return strings.Join(slices.Concat(head, jaLines[at:]), "\n"), nil
}

// firstText は、lines の from から後ろの、最初の空でない行の位置を返します。無ければ行の数。
func firstText(lines []string, from int) int {
	for i := from; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			return i
		}
	}
	return len(lines)
}

// checkUntranslated は、日本語だけを残す木に、訳を持たず免除の宣言にも無い文書が残らないことを確かめます。
func checkUntranslated(root string, files []string, fold folding, p *plan) error {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(root, exemptFile)))
	if err != nil {
		return readErr(exemptFile, err)
	}
	exempt, err := exemptPaths(string(raw))
	if err != nil {
		return err
	}
	var bare []string
	for _, f := range files {
		if !strings.HasSuffix(f, ".md") || p.gone(f) || fold.canon[f] != "" {
			continue
		}
		if !slices.ContainsFunc(exempt, func(g string) bool { return checksdecl.MatchGlob(g, f) }) {
			bare = append(bare, f)
		}
	}
	if len(bare) > 0 {
		return xerrors.Wrapf(errPair, "訳の無い文書: %s", strings.Join(bare, "、"))
	}
	return nil
}

// exemptPaths は、免除の宣言 raw の exempt の表の path を返します。猶予の表の path は、訳の無い文書なので数えない。知らない表が
// 在るか、空でない path がちょうど1つでない表が在れば errPair。
func exemptPaths(raw string) ([]string, error) {
	table := ""
	var tables [][]string
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "[") {
			var err error
			if table, err = exemptTable(line); err != nil {
				return nil, err
			}
			if table == "exempt" {
				tables = append(tables, nil)
			}
		} else if m := exemptPathRe.FindStringSubmatch(line); m != nil && table == "exempt" {
			tables[len(tables)-1] = append(tables[len(tables)-1], m[1])
		}
	}
	out := make([]string, 0, len(tables))
	for i, t := range tables {
		if len(t) != 1 || t[0] == "" {
			return nil, xerrors.Wrapf(errPair, "%s の %d 個目の exempt の表の path が1つではありません", exemptFile, i+1)
		}
		out = append(out, t[0])
	}
	return out, nil
}

// exemptTable は、免除の宣言の表の見出しの行 line の、表の名前を返します。読めないか知らない表なら errPair。
func exemptTable(line string) (string, error) {
	m := exemptTableRe.FindStringSubmatch(line)
	if m == nil || (m[1] != "exempt" && m[1] != "pending") {
		return "", xerrors.Wrapf(errPair, "%s の知らない表 %q", exemptFile, line)
	}
	return m[1], nil
}

// checkUntracked は、言語の区分と取り除く道具が消すディレクトリに、追跡していないファイルが無いことを確かめます。git で戻せないので消さない。
func checkUntracked(root string, ds []domain, list func(string) ([]string, error)) error {
	files, err := list(root)
	if err != nil {
		return err
	}
	for _, d := range ds {
		if d.classOf() != classLanguage && d.classOf() != classRemover {
			continue
		}
		for _, p := range d.paths {
			err := filepath.WalkDir(filepath.Join(root, p), func(name string, e fs.DirEntry, err error) error {
				if err != nil || e.IsDir() {
					return err
				}
				rel, err := filepath.Rel(root, name)
				if err != nil {
					return err
				}
				if rel = filepath.ToSlash(rel); !slices.Contains(files, rel) {
					return xerrors.Wrap(errUntracked, rel)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// finishLanguage は、印を取り除いた後の木に、言語の選択の残りを当てます。nss は取り除いた名前空間。
func finishLanguage(root string, fold folding, nss, files []string, p *plan) error {
	if !p.gone(languageFile) {
		p.writes[languageFile] = string(fold.choice) + "\n"
	}
	if !fold.choice.folds() {
		return nil
	}
	if err := replaceOne(root, repoLintFile, resultsRe, "", p); err != nil {
		return err
	}
	if fold.choice == choiceJa {
		if err := replaceOne(root, doclangFile, currentRe, currentLine(choiceJa), p); err != nil {
			return err
		}
	}
	return relink(root, fold, nss, files, p)
}

// replaceOne は、ファイル f の re に当たるちょうど1箇所を with に替えます。
func replaceOne(root, f string, re *regexp.Regexp, with string, p *plan) error {
	b, err := plannedContent(root, f, p)
	if err != nil {
		return err
	}
	at := re.FindAllIndex(b, -1)
	if len(at) != 1 {
		return xerrors.Wrapf(errOneLine, "%s: %s に当たる行が %d 行", f, re, len(at))
	}
	p.writes[f] = string(b[:at[0][0]]) + with + string(b[at[0][1]:])
	return nil
}

// linker は、畳んだ木の文書のリンクを照らし、日本語を残すときは別の文書へのアンカーを付け替えます。
type linker struct {
	// docs は畳んだ後の文書の構造、moved は、アンカーが変わる文書の、元の正本でのアンカー。
	docs  map[string]mddoc.Structure
	moved map[string]mddoc.AnchorSet
	// paths は、畳んだ木の追跡されているファイルと、それを持つディレクトリ。
	paths map[string]bool
}

// relink は、畳んだ後の文書のリンクが、消したものを指さず、アンカーが在ることを確かめます。日本語を残すときは、別の文書の
// n 番目の見出しのアンカーを、移した本文の n 番目の見出しのアンカーへ付け替える。
func relink(root string, fold folding, nss, files []string, p *plan) error {
	l := linker{docs: map[string]mddoc.Structure{}, moved: map[string]mddoc.AnchorSet{}, paths: livePaths(files, p)}
	texts := map[string]string{}
	for _, f := range files {
		if !strings.HasSuffix(f, ".md") || p.gone(f) {
			continue
		}
		b, err := plannedContent(root, f, p)
		if err != nil {
			return err
		}
		texts[f], l.docs[f] = string(b), structure(string(b))
		if l.docs[f].Unsettled {
			return xerrors.Wrapf(errLinks, "%s: 参照の定義が定まりません", f)
		}
		if en := fold.canon[f]; en != "" {
			if l.moved[f], err = movedAnchors(f, en, nss, l.docs[f]); err != nil {
				return err
			}
		}
	}
	var broken []string
	for _, f := range files {
		text, ok := texts[f]
		if !ok {
			continue
		}
		out, bad := l.fix(f, text)
		broken = append(broken, bad...)
		if out != text {
			p.writes[f] = out
		}
	}
	if len(broken) > 0 {
		return xerrors.Wrapf(errLinks, "%d 件\n  %s", len(broken), strings.Join(broken, "\n  "))
	}
	return nil
}

func structure(text string) mddoc.Structure {
	return mddoc.Extract(text, mddoc.FrontMatterEnd(strings.Split(text, "\n")))
}

// movedAnchors は、訳へ移した文書 f の、元の正本 en のアンカーを返します。名前空間 nss の印を取り除いた正本と、移した訳の構造 ja が
// 違えば errPair。
func movedAnchors(f, en string, nss []string, ja mddoc.Structure) (mddoc.AnchorSet, error) {
	en, _, err := stripAll(en, nss)
	if err != nil {
		return nil, xerrors.Join(errBadMarker, xerrors.Wrap(err, f))
	}
	s := structure(en)
	if diff := diffShape(s, ja); diff != "" {
		return nil, xerrors.Wrapf(errPair, "%s: 印を取り除いた後の正本と訳で、%sが違います", f, diff)
	}
	return mddoc.Anchors(s), nil
}

// livePaths は、files のうち p が消さないものと、それを持つディレクトリの集合を返します。
func livePaths(files []string, p *plan) map[string]bool {
	out := map[string]bool{".": true}
	for _, f := range files {
		if p.gone(f) {
			continue
		}
		for ; !out[f]; f = path.Dir(f) {
			out[f] = true
		}
	}
	return out
}

// diffShape は、正本 a と訳 b の構造のうち、最初に見つけた違いを返します。無ければ空。畳むと対の検査が消えるので、
// 訳を正本にしてよいかをここで確かめる。
func diffShape(a, b mddoc.Structure) string {
	marks := func(s mddoc.Structure) []string {
		out := make([]string, 0, len(s.Markers))
		for _, m := range s.Markers {
			out = append(out, m.Text)
		}
		return out
	}
	for _, c := range []struct {
		what string
		same bool
	}{
		{"参照の定義が定まらず、構造", !a.Unsettled && !b.Unsettled},
		{"見出しの並び", slices.Equal(a.Headings, b.Headings) && slices.Equal(a.AnchorLevels, b.AnchorLevels)},
		{"コードフェンス", slices.Equal(a.Fences, b.Fences)},
		{"リンクの指し先の並び", slices.Equal(a.Links, b.Links)},
		{"リンクのアンカーの並び", slices.Equal(fragments(a), fragments(b))},
		{"印の並び", slices.Equal(marks(a), marks(b))},
		{"生成区間", slices.Equal(a.Regions, b.Regions)},
	} {
		if !c.same {
			return c.what
		}
	}
	return ""
}

// fragments は、s のリンクの `#` の後ろを、比べる形で返します。別の文書を指すものは字面、同じ文書の中のものは当たる場所。
func fragments(s mddoc.Structure) []string {
	anchors := mddoc.Anchors(s)
	out := make([]string, 0, len(s.Refs))
	for _, r := range s.Refs {
		dest, frag, _ := strings.Cut(r.Raw, "#")
		if name, _, _ := strings.Cut(dest, "?"); name == "" {
			id, _ := mddoc.Unescape(frag)
			at, ok := anchors.Find(id)
			if !ok && frag != "" {
				at = "#" + frag
			}
			frag = at
		}
		out = append(out, frag)
	}
	return out
}

// fix は、文書 f の本文 text のアンカーを付け替えた本文と、解決しないリンクの説明を返します。付け替えた本文を読み直し、
// どのリンクも決めた指し先を指すことを確かめる —— 行の中の別のリンクや、行をまたぐリンクを取り違えない。
func (l linker) fix(f, text string) (string, []string) {
	var bad []string
	refs := l.docs[f].Refs
	want := make([]string, 0, len(refs))
	swaps := map[int]map[string]string{}
	for _, r := range refs {
		to, problem := l.target(f, r.Raw)
		if problem != "" {
			bad = append(bad, fmt.Sprintf("%s:%d: %s %s", f, r.Line, r.Raw, problem))
		}
		want = append(want, to)
		if to == r.Raw || r.Kind == mddoc.KindUse {
			continue
		}
		if swaps[r.Line] == nil {
			swaps[r.Line] = map[string]string{}
		}
		swaps[r.Line][r.Raw] = to
	}
	if len(bad) > 0 || len(swaps) == 0 {
		return text, bad
	}
	lines := strings.Split(text, "\n")
	for no, m := range swaps {
		lines[no-1] = replaceDests(lines[no-1], m)
	}
	out := strings.Join(lines, "\n")
	got := structure(out).Refs
	for i, r := range refs {
		if len(got) != len(want) || got[i].Raw != want[i] {
			return text, []string{fmt.Sprintf("%s:%d: %s を %s へ付け替えられません", f, r.Line, r.Raw, want[i])}
		}
	}
	return out, nil
}

// target は、文書 f のリンクの指し先 raw の、畳んだ木での字面を返します。解決しなければその説明を返す。リポジトリの外を指す
// リンクはそのまま返す。
func (l linker) target(f, raw string) (string, string) {
	if externalRe.MatchString(raw) {
		return raw, ""
	}
	dest, frag, _ := strings.Cut(raw, "#")
	to, problem := l.resolve(f, dest)
	doc, ok := l.docs[to]
	if problem != "" || frag == "" || !ok {
		return raw, problem
	}
	want, ok := mddoc.Unescape(frag)
	if !ok {
		return raw, "の %xx を戻せません"
	}
	now := mddoc.Anchors(doc)
	old, moved := l.moved[to]
	// 同じ文書の中のアンカーは、移した本文の見出しを既に指しているので、付け替えずに照らす。
	if !moved || to == f {
		old = now
	}
	id, problem := retarget(old, now, want)
	if problem != "" || id == want {
		return raw, problem
	}
	return dest + "#" + id, ""
}

// resolve は、文書 f のリンクの、アンカーを除いた指し先 dest が指すパスを返します。ディレクトリなら、その README.md。
// 畳んだ木に無ければその説明を返す。
func (l linker) resolve(f, dest string) (string, string) {
	name, _, _ := strings.Cut(dest, "?")
	name, ok := mddoc.Unescape(mddoc.UnescapeBackslash(name))
	if !ok {
		return "", "の %xx を戻せません"
	}
	to := f
	if name != "" {
		base := path.Dir(f)
		if strings.HasPrefix(name, "/") {
			base = "."
		}
		to = path.Join(base, strings.TrimLeft(name, "/"))
	}
	if !l.paths[to] {
		return "", "の指し先がありません"
	}
	if readme := path.Join(to, "README.md"); l.paths[readme] {
		to = readme
	}
	return to, ""
}

// retarget は、元のアンカーの集合 old で want が当たる見出しの、集合 now でのアンカーを返します。want のままでよければ want。
func retarget(old, now mddoc.AnchorSet, want string) (string, string) {
	at, ok := old.Find(want)
	if !ok {
		return "", "のアンカーがありません"
	}
	if place, ok := now.Find(want); ok && place == at {
		return want, ""
	}
	for _, id := range slices.Sorted(maps.Keys(now)) {
		if now[id] == at {
			return id, ""
		}
	}
	return "", "のアンカーに当たる見出しが、移した本文にありません"
}

// replaceDests は、行 line の指し先を swaps（元の指し先から新しい指し先へ）で1度に替えます。前後に指し先の字が続くものは、
// 別の指し先なので替えない。コードの中はリンクではないので替えない。
func replaceDests(line string, swaps map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] == '`' || line[i] == '\\' {
			end := min(i+2, len(line))
			if line[i] == '`' {
				end = mddoc.SkipCode(line, i)
			}
			b.WriteString(line[i:end])
			i = end
			continue
		}
		from := ""
		if i == 0 || strings.ContainsRune("(< \t\"'=:", rune(line[i-1])) {
			from = destAt(line[i:], swaps)
		}
		if from == "" {
			b.WriteByte(line[i])
			i++
			continue
		}
		b.WriteString(swaps[from])
		i += len(from)
	}
	return b.String()
}

// destAt は、rest の頭にちょうど1つの指し先として在る swaps のキーを返します。無ければ空。
func destAt(rest string, swaps map[string]string) string {
	for from := range swaps {
		after, ok := strings.CutPrefix(rest, from)
		if ok && (after == "" || strings.ContainsRune(")> \t\"'", rune(after[0]))) {
			return from
		}
	}
	return ""
}

func checkCrossing(f, content string, nss []string) error {
	if err := markers.Crossing(content, nss); err != nil {
		return xerrors.Join(errBadMarker, xerrors.Wrap(err, f))
	}
	return nil
}
