// Package githeads は、git が出すブランチの一覧（git ls-remote --heads と git for-each-ref）を、読み切れたときだけ名前 → 先頭の
// SHA として返します。**ブランチが無いことは、一覧を読み切って初めて言える**ので、途中で切れた一覧も0件も誤りにします。git の起動は
// 呼び出し元が持ちます。
package githeads

import (
	"regexp"
	"strings"

	"scripts/lib/xerrors"
)

// Prefix は、git ls-remote --heads が返す ref の接頭辞。
const Prefix = "refs/heads/"

// ErrUnreadable は、ブランチの一覧を読み切れないこと。
var ErrUnreadable = xerrors.New("ブランチの一覧を読み切れません")

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Parse は、`<SHA><sep><prefix><名前>` の行の一覧を読みます。読めない行、ASCII の空白か制御文字を含む名前、改行で終わらない
// 一覧（名前の途中で切れていても見分けられない）、同じ名前の重複、0件は [ErrUnreadable]。
func Parse(out, sep, prefix string) (map[string]string, error) {
	body, ok := strings.CutSuffix(out, "\n")
	if !ok {
		return nil, xerrors.Wrapf(ErrUnreadable, "一覧が改行で終わりません（%d バイト）", len(out))
	}
	refs := map[string]string{}
	for _, l := range strings.Split(body, "\n") {
		sha, ref, _ := strings.Cut(l, sep)
		name, ok := strings.CutPrefix(ref, prefix)
		if !ok || name == "" || strings.ContainsFunc(name, notRefRune) || !fullSHA.MatchString(sha) {
			return nil, xerrors.Wrapf(ErrUnreadable, "行 %q を読めません", l)
		}
		if _, dup := refs[name]; dup {
			return nil, xerrors.Wrapf(ErrUnreadable, "%s が重複しています", ref)
		}
		refs[name] = sha
	}

	return refs, nil
}

// notRefRune は、r が、git check-ref-format の拒む ASCII の空白か制御文字かを返します。ASCII の外の空白は、git が名前に許す。
func notRefRune(r rune) bool { return r <= ' ' || r == 0x7f }
