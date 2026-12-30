package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/markers"
	"scripts/lib/xerrors"
)

// 区分は、派生リポジトリが別々に決めることの単位。サンプル（classSample）はどの派生リポジトリも取り除き、
// 費用の掛かる道具（classLicensed）は private で使う派生リポジトリだけが取り除く。取り除く道具そのもの
// （classRemover）は、ほかの区分がすべて取り除かれたときに一緒に消える。
const (
	classSample   = "sample"
	classLicensed = "licensed"
	classRemover  = "remover"
)

var (
	errUnknownClass = xerrors.New("❌ --class は sample か licensed か language です")
	errUnknownOnly  = xerrors.New("❌ --only の名前が licensed の区分の domain にありません")
)

// applyArgs は、apply の引数を解釈したもの。
type applyArgs struct {
	class  string
	only   []string
	lang   choice
	dryRun bool
}

// parseApplyArgs は、apply に続く引数を解釈します。--only は licensed の区分の domain の名前をカンマで並べたもので、
// --class=sample とは併せられない。
func parseApplyArgs(args []string, ds []domain) (applyArgs, error) {
	var a applyArgs
	for _, arg := range args {
		switch {
		case arg == "--dry-run":
			a.dryRun = true
		case strings.HasPrefix(arg, "--class="):
			a.class = strings.TrimPrefix(arg, "--class=")
			if !slices.Contains([]string{classSample, classLicensed, classLanguage}, a.class) {
				return applyArgs{}, xerrors.Wrap(errUnknownClass, a.class)
			}
		case strings.HasPrefix(arg, "--only="):
			only, err := parseOnly(strings.TrimPrefix(arg, "--only="))
			if err != nil {
				return applyArgs{}, err
			}
			a.only = append(a.only, only...)
		case strings.HasPrefix(arg, "--lang="):
			lang, err := parseChoice(strings.TrimPrefix(arg, "--lang="))
			if err != nil {
				return applyArgs{}, err
			}
			a.lang = lang
		default:
			return applyArgs{}, errUsage
		}
	}
	if err := checkLang(a); err != nil {
		return applyArgs{}, err
	}
	if err := checkOnly(a, ds); err != nil {
		return applyArgs{}, err
	}
	return a, nil
}

// parseOnly は、--only の値をカンマで分けた名前を返します。空の名前を捨てると、ONLY=, が何も絞らない（licensed を
// すべて取り除く）指定になるので、空の名前は errUnknownOnly にする。
func parseOnly(v string) ([]string, error) {
	var out []string
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n == "" {
			return nil, xerrors.Wrap(errUnknownOnly, "空の名前があります")
		}
		out = append(out, n)
	}
	return out, nil
}

// checkLang は、--lang を、言語の区分を選ぶ起動だけが持つことを確かめます。言語の区分だけを選ぶ起動は必ず持つ。
func checkLang(a applyArgs) error {
	switch {
	case a.class == classLanguage && a.lang == "":
		return errLanguageChoice
	case a.lang != "" && (a.class == classSample || a.class == classLicensed || len(a.only) > 0):
		return xerrors.Wrap(errUsage, "--lang は、サンプルか費用の掛かる道具だけを選ぶ起動では使えません")
	}
	return nil
}

// checkOnly は、--only の名前がどれも licensed の domain で、ほかの区分の --class と併せていないことを確かめます。
func checkOnly(a applyArgs, ds []domain) error {
	if len(a.only) > 0 && a.class != "" && a.class != classLicensed {
		return xerrors.Wrapf(errUnknownOnly, "--class=%s と --only は併せられません", a.class)
	}
	for _, n := range a.only {
		if !slices.ContainsFunc(ds, func(d domain) bool { return d.name == n && d.class == classLicensed }) {
			return xerrors.Wrap(errUnknownOnly, n)
		}
	}
	return nil
}

// classOf は、domain の区分を返します。区分を書かない domain はサンプルである。
func (d domain) classOf() string {
	if d.class == "" {
		return classSample
	}
	return d.class
}

// namespace は、domain の印の名前空間を返します。licensed の区分は domain ごとに名前空間を持ち、--only で選べる。
// サンプルは1つの名前空間を分け合い、まとめて取り除く。
func (d domain) namespace() string {
	if d.classOf() == classLicensed {
		return d.name
	}
	return d.classOf()
}

// namespaces は、domain の印の名前空間をすべて返します。言語の区分だけが2つ持つ。
func (d domain) namespaces() []string {
	if d.classOf() == classLanguage {
		return []string{nsLanguage, nsPair}
	}
	return []string{d.namespace()}
}

// namespaces は、ds の印の名前空間を、重ねずに ds の順で返します。
func namespaces(ds []domain) []string {
	var out []string
	for _, d := range ds {
		for _, ns := range d.namespaces() {
			if !slices.Contains(out, ns) {
				out = append(out, ns)
			}
		}
	}
	return out
}

// markerCounts は、files のうち skip の外にある印の数を、名前空間ごとに返します。消すパスの中は解釈しない（build と同じ）。
func markerCounts(root string, nss, files, skip []string) (map[string]int, error) {
	counts := map[string]int{}
	for _, f := range files {
		if under(f, skip) {
			continue
		}
		b, err := os.ReadFile(filepath.Clean(filepath.Join(root, f)))
		if err != nil {
			return nil, readErr(f, err)
		}
		for _, ns := range nss {
			n, err := markers.New(ns).Count(string(b))
			if err != nil {
				return nil, xerrors.Join(errBadMarker, xerrors.Wrap(err, f))
			}
			counts[ns] += n
		}
	}
	return counts, nil
}

// present は、まだ取り除かれていない domain を ds の順で返します。消すパスのどれかが在るか、名前空間の印が在れば
// 残っている。言語の区分は、選んだ言語の宣言で決める（[languageLeft]）。取り除く道具の domain は、動いている以上いつも残っている。
// lang は、この起動で選ぶ言語。英語だけを残すなら、消す訳の印は数えない。
func present(root string, ds []domain, files []string, lang choice) ([]domain, error) {
	if lang == choiceEn {
		files = slices.DeleteFunc(slices.Clone(files), func(f string) bool { return strings.HasSuffix(f, translationSuffix) })
	}
	skip := make([]string, 0, len(ds))
	for _, d := range ds {
		skip = append(skip, uninterpreted(d)...)
	}
	counts, err := markerCounts(root, namespaces(ds), files, skip)
	if err != nil {
		return nil, err
	}
	var out []domain
	for _, d := range ds {
		if d.classOf() == classLanguage {
			left, err := languageLeft(root, d, counts)
			if err != nil {
				return nil, err
			}
			if left {
				out = append(out, d)
			}
			continue
		}
		has, err := anyPath(root, d.paths)
		if err != nil {
			return nil, err
		}
		if d.classOf() == classRemover || counts[d.namespace()] > 0 || has {
			out = append(out, d)
		}
	}
	return out, nil
}

// runRemaining は、サンプルと licensed の区分ごとに、残っている domain のパスを `<区分>_paths=<空白で並べたパス>` の行で、
// その区分だけを取り除いてもほかの区分（言語を含む）が残る区分の名前を `alone=<空白で並べた区分>` の行で w へ書きます。
// 取り除きの検査が、一方の区分だけを取り除いて確かめる区分を選ぶために読む。そういう区分が無ければ `alone=none` ——
// 空にすると、読み手が値を受け取れなかったときと見分けられない。
//
// domain のパスは全部在るか全部無いかのどちらかで、一部だけ在るか、パスが無いのに印が残れば errMissingPath。言語も含めて
// どの区分も残っていないのに取り除く道具だけが在れば errNoRemaining。
func runRemaining(root string, ds []domain, list func(string) ([]string, error), w io.Writer) error {
	rest, err := remaining(root, ds, list, "")
	if err != nil {
		return err
	}
	byClass := groupByClass(rest)
	left := len(rest) - len(byClass[classRemover])
	if left == 0 {
		return errNoRemaining
	}
	var b strings.Builder
	var alone []string
	for _, c := range []string{classSample, classLicensed} {
		paths, err := deletePaths(root, byClass[c])
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s_paths=%s\n", c, strings.Join(paths, " "))
		if len(byClass[c]) > 0 && left > len(byClass[c]) {
			alone = append(alone, c)
		}
	}
	if len(alone) == 0 {
		alone = []string{"none"}
	}
	fmt.Fprintf(&b, "alone=%s\n", strings.Join(alone, " "))
	fmt.Fprint(w, b.String())
	return nil
}

// runSamplesRemoved は、サンプルの区分が1つでも残っていれば errSamplesLeft を返します。開始の木は HEAD の木を完成の木として
// 記録し、メンバーの環境を足す段がその木を読むので、サンプルの残る木を記録させない。費用の掛かる道具と言語の区分は、残っていてよい。
func runSamplesRemoved(root string, ds []domain, list func(string) ([]string, error)) error {
	rest, err := remaining(root, ds, list, "")
	if err != nil {
		return err
	}
	var left []string
	for _, d := range groupByClass(rest)[classSample] {
		left = append(left, d.name)
	}
	if len(left) > 0 {
		return xerrors.Wrap(errSamplesLeft, strings.Join(left, " "))
	}
	return nil
}

// anyPath は、paths のどれかがパスそのものとして在るかを返します。リンク先をたどらない —— 先の無いリンクも、残った
// パスである。在るか無いか以外の失敗は返す。
func anyPath(root string, paths []string) (bool, error) {
	for _, p := range paths {
		_, err := os.Lstat(filepath.Join(root, p))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, readErr(p, err)
		}
	}
	return false, nil
}

// nsWithout は、nss から drop の名前空間を除いたものを返します。
func nsWithout(nss, drop []string) []string {
	var out []string
	for _, ns := range nss {
		if !slices.Contains(drop, ns) {
			out = append(out, ns)
		}
	}
	return out
}

// selection は、残っている domain から、区分と --only で選んだものを返します。選んだ後に区分の domain が1つも
// 残らなければ、取り除く道具の domain も加える。何も選ばれなければ空を返す（取り除き済み）。
func selection(rest []domain, a applyArgs) []domain {
	var sel, left []domain
	for _, d := range rest {
		switch {
		case d.classOf() == classRemover:
		case a.picks(d):
			sel = append(sel, d)
		default:
			left = append(left, d)
		}
	}
	if len(sel) == 0 {
		return nil
	}
	if len(left) == 0 {
		sel = append(sel, groupByClass(rest)[classRemover]...)
	}
	return sel
}

// picks は、domain d が区分と --only の指定に当たるかを返します。指定の無い側は、すべてに当たる。
func (a applyArgs) picks(d domain) bool {
	return (a.class == "" || d.classOf() == a.class) && (len(a.only) == 0 || slices.Contains(a.only, d.name))
}

// groupByClass は、ds を区分ごとに、ds の順のまま分けます。
func groupByClass(ds []domain) map[string][]domain {
	out := map[string][]domain{}
	for _, d := range ds {
		out[d.classOf()] = append(out[d.classOf()], d)
	}
	return out
}

// scenario は、check が取り除いた後の木を照らす1つの選び方。terms は名前の残りを照らす domain、removed は
// その木を作るために取り除く domain（terms に取り除く道具を加えたもの）。
type scenario struct {
	label   string
	terms   []domain
	removed []domain
}

// scenarios は、残っている domain から、check が照らす取り除き方を返します。全部を取り除く木のほか、区分が2つ以上
// 残っていれば区分ごとの木、licensed の domain が2つ以上残っていれば domain ごとの木も照らす。言語の区分は、選べる言語の
// それぞれを別の取り除き方として照らす。区分ごとと domain ごとの木では取り除く道具は残るが、その印の間とパスは最後に消える
// ので、取り除いたものとして照らす。
func scenarios(rest []domain) []scenario {
	byClass := groupByClass(rest)
	with := func(ds []domain) []domain { return append(slices.Clone(ds), byClass[classRemover]...) }
	out := byChoice("全部", rest, slices.Clone[[]domain])
	var left []string
	for _, c := range []string{classSample, classLicensed, classLanguage} {
		if len(byClass[c]) > 0 {
			left = append(left, c)
		}
	}
	if len(left) > 1 {
		for _, c := range left {
			out = append(out, byChoice(c+" だけ", byClass[c], with)...)
		}
	}
	if licensed := byClass[classLicensed]; len(licensed) > 1 {
		for _, d := range licensed {
			out = append(out, scenario{label: d.name + " だけ", terms: []domain{d}, removed: with([]domain{d})})
		}
	}
	return out
}

// byChoice は、ds を取り除く取り除き方を返します。ds が言語の区分を含めば、選べる言語ごとに1つ。with は、照らす ds から
// 取り除く domain を返す。
func byChoice(label string, ds []domain, with func([]domain) []domain) []scenario {
	if !slices.ContainsFunc(ds, func(d domain) bool { return d.classOf() == classLanguage }) {
		return []scenario{{label: label, terms: ds, removed: with(ds)}}
	}
	out := make([]scenario, 0, len(choices))
	for _, c := range choices {
		chosen := withChoice(ds, c)
		out = append(out, scenario{label: fmt.Sprintf("%s（言語は %s）", label, c), terms: chosen, removed: with(chosen)})
	}
	return out
}
