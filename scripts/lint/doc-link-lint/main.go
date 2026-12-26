// doc-link-lint は、git が追跡するすべての Markdown の、リポジトリの中を指すリンクのパスとアンカーが解決することを
// 検査します。何をリンクとして読み、どう解決するかは links.go が持ちます。
//
//	doc-link-lint [-root <リポジトリ直下>]
//
// 文書を読めない・文書が0件・パスを持つリポジトリの中へのリンクの使用が0件・抽出の件数が素朴な数えと食い違う
// （ADR-0702 決定15）は終了コード 2。どれにも当たらなければ、解決しないリンクと、参照の定義が定まらない文書は 1。
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"

	"scripts/lib/mddoc"
	"scripts/lib/xerrors"
)

const mdSuffix = ".md"

var (
	errUsage     = xerrors.New("使い方: doc-link-lint [-root <リポジトリ直下>]")
	errNoDocs    = xerrors.New("git の追跡する Markdown の文書が0件です")
	errNoLinks   = xerrors.New("パスを持つリポジトリの中へのリンクが0件です（リンクの抽出が何も拾っていません）")
	errLinkCount = xerrors.New("リンクの抽出の件数が、素朴な数えと食い違います（ADR-0702 決定15）")
	errFindings  = xerrors.New("解決しないリンクがあります")
)

// lister は、root の下で git が追跡するファイルを、root からの相対パスで返します。
type lister func(root string) ([]string, error)

func main() {
	log.SetFlags(0)
	err := run(os.Args[1:], os.Stdout, mddoc.TrackedFiles)
	if err != nil {
		log.Printf("❌ doc-link-lint: %v", err)
	}
	os.Exit(exitCode(err))
}

func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case xerrors.Is(err, errFindings):
		return 1
	default:
		return 2
	}
}

func run(args []string, out io.Writer, ls lister) error {
	fset := flag.NewFlagSet("doc-link-lint", flag.ContinueOnError)
	fset.SetOutput(io.Discard)
	root := fset.String("root", ".", "リポジトリ直下")
	if err := fset.Parse(args); err != nil || fset.NArg() > 0 {
		return errUsage
	}

	tracked, err := ls(*root)
	if err != nil {
		return err
	}
	docs := markdown(tracked)
	if len(docs) == 0 {
		return errNoDocs
	}
	r, err := checkLinks(*root, docs, tracked)
	if err != nil {
		return err
	}
	// 抽出が信じられないとき（件数の食い違い・0件）は終了コード 2 にし、それまでに見つけた問題も一緒に出す。
	if len(r.miscounts) > 0 {
		return xerrors.Wrapf(errLinkCount, "%s%s", strings.Join(r.miscounts, "\n  "), withFindings(r.findings))
	}
	if r.pathLinks == 0 {
		return xerrors.Wrapf(errNoLinks, "照らしたリンク %d 本%s", r.internal, withFindings(r.findings))
	}
	if len(r.findings) > 0 {
		return xerrors.Wrapf(errFindings, "%d 件\n  %s", len(r.findings), strings.Join(r.findings, "\n  "))
	}
	fmt.Fprintf(out, "✅ doc-link-lint: 文書 %d 件の、リポジトリの中を指すリンク %d 本が解決します\n", len(docs), r.internal)

	return nil
}

// markdown は、追跡されたファイルのうち Markdown を並べて返します。
func markdown(tracked []string) []string {
	var docs []string
	for _, f := range tracked {
		if strings.HasSuffix(f, mdSuffix) {
			docs = append(docs, f)
		}
	}
	slices.Sort(docs)

	return docs
}

// withFindings は、問題の一覧を、エラーの文に添える形で返します。無ければ空。
func withFindings(findings []string) string {
	if len(findings) == 0 {
		return ""
	}

	return fmt.Sprintf("\nほかに見つけた問題 %d 件:\n  %s", len(findings), strings.Join(findings, "\n  "))
}
