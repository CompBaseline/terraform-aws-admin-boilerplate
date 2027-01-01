package cientry

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/doclang"
	"scripts/lib/mdscan"
	"scripts/lib/xerrors"
)

// ReadmeRolesFile は CI の role の表を持つ use-case README の、リポジトリの直下からのパスです。
const ReadmeRolesFile = "usecases/deployment-identity/README.md"

var (
	// ErrReadmeParse は README の role の表を、決まった形として読めない場合のエラー。
	ErrReadmeParse = xerrors.New("README の role の表を解釈できません")
	// ErrReadmeRole は README の role の表が登録簿と一致しない場合のエラー。
	ErrReadmeRole = xerrors.New("README の role の表が登録簿と一致しません")
)

var (
	// readmeHeadRe と readmeHeadReJa は、英語と日本語の文書での role の表の見出しの行。先頭の2つの列で見分ける。
	readmeHeadRe    = regexp.MustCompile(`^\|\s*Role\s*\|\s*Role name\s*\|`)
	readmeHeadReJa  = regexp.MustCompile(`^\|\s*役割\s*\|\s*role 名\s*\|`)
	closedCommentRe = regexp.MustCompile(`<!--(?:-?>|.*?-->)`)
	readmeSepRe     = regexp.MustCompile(`^\|(?:\s*:?-+:?\s*\|)+$`)
)

// ParseReadmeRoles は、言語 lang で書いた Markdown のソース src の、先頭の2つの列が role と role の名前の表から、Role の列の role を
// 書かれた順で返します。
//
// コードフェンスの中の行は見ません。HTML コメントは1行の中で閉じるものだけを許し、行をまたぐものは [ErrReadmeParse] です。
// この制限は文書の全文の字面に掛け、コードフェンスとインラインコードの中の `<!--` も数えます。フェンスとコメントのどちらが先に開いたかを、インラインコードまで含めて読み分けることはせず、読み違えて別の表を読む形を
// 初めから無くします。表の行にコメントを置くこともできません。
//
// 見出しの行はちょうど1つで、その次の行は見出しと同じ列の数の区切りの行に限ります。表の行は区切りの行に続く `|` で始まる行で、
// `|` で終わり、列の数が見出しと同じものに限ります。Role の列は role の形で、重複してはいけません。これ以外の形と
// 0行は [ErrReadmeParse] です。読めた行数は、区切りの行から最初の空行までの行の数と突き合わせます（ADR-0031
// 決定15）。
func ParseReadmeRoles(lang doclang.Lang, src []byte) ([]string, error) {
	if at := openComment(src); at != 0 {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: HTML コメントは1行の中で閉じてください（コードの例の中も同じ）", at))
	}
	lines := outsideFence(src)
	heads := readmeHeads(lines, doclang.Pick(lang, readmeHeadRe, readmeHeadReJa))
	if len(heads) != 1 {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("role の表の見出しの行が %d 行です（1行を期待）", len(heads)))
	}
	h := heads[0]
	cols := len(tableCells(lines[h]))
	if cols == 0 {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: 見出しの行が | で終わりません", h+1))
	}
	if h+1 >= len(lines) || !readmeSepRe.MatchString(strings.TrimRight(lines[h+1], " \t")) {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: 見出しの次が区切りの行ではありません", h+2))
	}
	if sep := len(tableCells(lines[h+1])); sep != cols {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: 区切りの列 %d 個が見出しの %d 個と違います", h+2, sep, cols))
	}
	roles, err := readmeTableRoles(lines, h+2, cols)
	if err != nil {
		return nil, err
	}
	if len(roles) == 0 {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: role の表が0行です", h+1))
	}
	if n := linesUntilBlank(lines[h+2:]); n != len(roles) {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("区切りの行から空行までの行 %d 個 / 読めた role %d 個", n, len(roles)))
	}
	if n := slices.IndexFunc(lines[h:h+2+len(roles)], func(l string) bool { return strings.Contains(l, "<!--") }); n >= 0 {
		return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: role の表の行に HTML コメントがあります", h+n+1))
	}
	return roles, nil
}

// openComment は、HTML コメントを開いてその行の中で閉じない最初の行の番号（1始まり）を返します。無ければ 0。
func openComment(src []byte) int {
	for i, l := range strings.Split(string(src), "\n") {
		if strings.Contains(closedCommentRe.ReplaceAllString(l, ""), "<!--") {
			return i + 1
		}
	}
	return 0
}

// outsideFence は、src の行を、コードフェンスの行と中身を空の行にして返します。
func outsideFence(src []byte) []string {
	out := make([]string, strings.Count(string(src), "\n")+1)
	for _, l := range mdscan.Lines(src) {
		out[l.Number-1] = l.Text
	}
	return out
}

// readmeHeads は、role の表の見出しの行（head に当たる行）の位置（0始まり）を返します。
func readmeHeads(lines []string, head *regexp.Regexp) []int {
	var heads []int
	for i, l := range lines {
		if head.MatchString(l) {
			heads = append(heads, i)
		}
	}
	return heads
}

// tableCells は、表の行 l（末尾の空白を除く）が `|` で始まり `|` で終わるなら、その間を `|` で切った列を返します。そうで
// なければ nil。
func tableCells(l string) []string {
	l = strings.TrimRight(l, " \t")
	if !strings.HasPrefix(l, "|") || !strings.HasSuffix(l, "|") || len(l) < 2 {
		return nil
	}
	return strings.Split(l[1:len(l)-1], "|")
}

// readmeTableRoles は、lines の from 行目（0始まり）から続く `|` で始まる行の Role の列の role を、書かれた順で返します。
// 列の数が cols でない行、role の形でない Role の列、重複は [ErrReadmeParse]。
func readmeTableRoles(lines []string, from, cols int) ([]string, error) {
	var roles []string
	for i := from; i < len(lines) && strings.HasPrefix(lines[i], "|"); i++ {
		row := tableCells(lines[i])
		if len(row) != cols {
			return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: | で終わらないか、列の数が見出しの %d 個と違います", i+1, cols))
		}
		role := strings.TrimSpace(row[0])
		if !roleRe.MatchString(role) {
			return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: role %q を読めません", i+1, role))
		}
		if slices.Contains(roles, role) {
			return nil, xerrors.Wrap(ErrReadmeParse, fmt.Sprintf("%d 行目: role %s が重複しています", i+1, role))
		}
		roles = append(roles, role)
	}
	return roles, nil
}

// linesUntilBlank は、lines の先頭から最初の空行（空白だけの行を含む）の前までの行の数を返します。
func linesUntilBlank(lines []string) int {
	n := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSpace(l) == "" })
	if n < 0 {
		return len(lines)
	}
	return n
}

// checkReadmeRoles は README の role の表の role の集合 got が、登録簿の role の集合と過不足なく一致することを
// 見ます。一致しなければ [ErrReadmeRole] を返し、登録簿にだけ在る role と got にだけ在る role を分けて名指します。
func (r registry) checkReadmeRoles(got []string) error {
	want := r.roles()
	if len(want) == 0 {
		return xerrors.Wrap(errRegistry, "種別が1件もありません")
	}
	if len(got) == 0 {
		return xerrors.Wrap(ErrReadmeRole, "README の role の表が0行です")
	}
	var reasons []string
	if missing := slices.DeleteFunc(slices.Clone(want), func(role string) bool { return slices.Contains(got, role) }); len(missing) > 0 {
		reasons = append(reasons, "登録簿の role "+strings.Join(missing, ", ")+" が README の role の表にありません")
	}
	if extra := slices.DeleteFunc(slices.Clone(got), func(role string) bool { return slices.Contains(want, role) }); len(extra) > 0 {
		reasons = append(reasons, "README の role の表の role "+strings.Join(extra, ", ")+" は登録簿にありません")
	}
	if len(reasons) > 0 {
		return xerrors.Wrap(ErrReadmeRole, strings.Join(reasons, "。"))
	}
	return nil
}
