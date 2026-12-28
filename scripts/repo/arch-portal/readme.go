package main

import (
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"

	"scripts/lib/xerrors"
)

const (
	// readmeFile は、usecase の説明を引く文書です（ADR-0704 決定8）。無いときに、もう一方の言語の文書へ替えない。
	// doc-pair:replace-begin
	readmeFile = "README.ja.md"
	// doc-pair:replace-with
	// = readmeFile = "README.md"
	// doc-pair:replace-end
)

var (
	errReadme = xerrors.New("❌ README から usecase の説明を取れません")
	mdLink    = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
)

// readLead は、dir の usecase name の README の、本文の最初の段落の1文目を返します。
func readLead(dir, name string) (string, error) {
	file := path.Join(name, readmeFile)
	raw, err := fs.ReadFile(os.DirFS(dir), file)
	if err != nil {
		return "", xerrors.Join(errReadme, err)
	}
	s, ok := firstSentence(firstParagraph(string(raw)))
	if !ok {
		return "", xerrors.Wrapf(errReadme, "%s に、見出しの直後の本文か、その文の終わりがありません", file)
	}

	return s, nil
}

// firstParagraph は、最初の見出しの後の最初の段落を1行にして返します。その前に次の見出しか、段落でない物（箇条書き・表・
// コード）が来れば空。引用とコメントは本文に数えない。
func firstParagraph(doc string) string {
	var para []string
	titled := false
	for line := range strings.Lines(doc) {
		line = strings.TrimSpace(line)
		switch {
		case len(para) > 0 && line == "":
			return strings.Join(para, " ")
		case len(para) > 0:
			para = append(para, line)
		case line == "", strings.HasPrefix(line, ">"), strings.HasPrefix(line, "<!--"):
		case !titled:
			if !strings.HasPrefix(line, "# ") {
				return ""
			}
			titled = true
		case strings.HasPrefix(line, "#"), strings.HasPrefix(line, "- "), strings.HasPrefix(line, "|"), strings.HasPrefix(line, "```"):
			return ""
		default:
			para = append(para, line)
		}
	}

	return strings.Join(para, " ")
}

// firstSentence は、段落 s の1文目を、リンクを字だけにして返します。括弧とコードの中の終わりの印は数えない。
func firstSentence(s string) (string, bool) {
	s = strings.ReplaceAll(mdLink.ReplaceAllString(s, "$1"), "**", "")
	depth, code := 0, false
	for i, r := range s {
		switch {
		case r == '`':
			code = !code
		case code:
		case r == '(' || r == '（':
			depth++
		case r == ')' || r == '）':
			depth--
		case depth > 0:
		case r == '。':
			return s[:i+len("。")], true
		case r == '.' && (i+1 == len(s) || s[i+1] == ' '):
			return s[:i+1], true
		}
	}

	return "", false
}

// inline は、1文 s の `...` を code の要素にします。
func inline(s string) []element {
	var out []element
	for i, part := range strings.Split(s, "`") {
		switch {
		case part == "":
		case i%2 == 1:
			out = append(out, tag("code", words(part)))
		default:
			out = append(out, words(part))
		}
	}

	return out
}
