package main

import (
	"fmt"
	"regexp"
	"strings"

	"scripts/lib/xerrors"
)

// recordFile は、開始の木を作った元の、完成の木の tree の hash を持つ記録です。env を足すときに、外した中身をどの版から戻すかを
// これで決めます。完成の木は持ちません。
const recordFile = ".github/starting-tree.json"

const recordKey = "complete_tree"

var (
	errRecord = xerrors.New("❌ 完成の木の記録（" + recordFile + "）を使えません")

	objectID = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// recordShape は、鍵の重なりも拒む（JSON として読むと、後の値だけが残る）。空白は JSON のものだけ。
	recordShape = regexp.MustCompile(`^[ \t\r\n]*\{[ \t\r\n]*"` + recordKey + `"[ \t\r\n]*:[ \t\r\n]*"([0-9a-f]{40})"[ \t\r\n]*\}[ \t\r\n]*$`)
)

// addRecord は、HEAD の tree の hash を記録に足します。呼ぶ側が、作業ツリーに変更の無いことを確かめておきます。
func addRecord(t *tree) error {
	out, err := t.git("rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return err
	}

	id := strings.TrimSpace(out)
	if !objectID.MatchString(id) {
		return xerrors.Wrapf(errRecord, "HEAD の tree の hash を読めません: %q", id)
	}

	return t.create(recordFile, fmt.Sprintf("{\n  %q: %q\n}\n", recordKey, id))
}

// recorded は、記録した hash を返します。記録が無い、recordKey の1つだけでない、値が hash でない、のどれも errRecord です。
func recorded(t *tree) (string, error) {
	src, err := t.read(recordFile)
	if err != nil {
		return "", xerrors.Join(errRecord, err)
	}

	m := recordShape.FindStringSubmatch(src)
	if m == nil {
		return "", xerrors.Wrapf(errRecord, "%s に tree の hash が1つだけ在る形ではありません", recordKey)
	}

	return m[1], nil
}

// findComplete は、完成の木の commit を返します。given が空なら HEAD の祖先から記録の hash と一致するものを探し、空でなければ、
// その commit の tree が記録と一致することだけを確かめます（祖先でなくてよい）。
func findComplete(t *tree, given string) (string, error) {
	want, err := recorded(t)
	if err != nil {
		return "", err
	}

	if given != "" {
		if !objectID.MatchString(given) {
			return "", xerrors.Wrap(errUsage, "-complete は commit の40桁の hash で渡してください")
		}

		// tree や tag の hash も ^{tree} で同じ tree に解けるので、種類を先に見る。
		kind, err := t.git("cat-file", "-t", given)
		if err != nil {
			return "", xerrors.Join(errRecord, err)
		}

		if k := strings.TrimSpace(kind); k != "commit" {
			return "", xerrors.Wrapf(errRecord, "%s は commit ではなく %s です", given, k)
		}

		out, err := t.git("rev-parse", "--verify", given+"^{tree}")
		if err != nil {
			return "", xerrors.Join(errRecord, err)
		}

		if got := strings.TrimSpace(out); got != want {
			return "", xerrors.Wrapf(errRecord, "%s の tree は %s で、記録の %s と違います", given, got, want)
		}

		return given, nil
	}

	log, err := t.git("log", "--format=%H %T", "HEAD")
	if err != nil {
		return "", err
	}

	for line := range strings.Lines(log) {
		if commit, id, ok := strings.Cut(strings.TrimSpace(line), " "); ok && id == want {
			return commit, nil
		}
	}

	return "", xerrors.Wrapf(errRecord, "tree が %s の commit が HEAD の履歴にありません。開始の木を作ったリポジトリから fetch し、完成の木の commit を COMPLETE=<commit> で渡してください", want)
}
