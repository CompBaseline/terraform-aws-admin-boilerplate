package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

// errWeakened は、base の宣言が必須とする検査を、外してよい印の無いまま Pull Request が必須でなくすることを表す。
var errWeakened = xerrors.New("外してよい印の無い検査が、必須でなくなっています")

// runCompare は、compare のサブコマンドの判定を行う。base と merge の結果の木の検査の宣言だけを比べ、検査の run は読まない
// （ADR-0603 決定18 の例外）。rest は flag でない引数の数。
func runCompare(o options, rest int, g gitReader, out io.Writer) error {
	if o.merge == "" || o.declRev != "" || o.base != "" || o.baseRef != "" || o.event != "" || o.ref != "" || o.output != "" || o.pr != "" || rest != 0 {
		return xerrors.Wrap(errUsage, "compare が受け取るのは --merge・--head・--summary だけで、--merge と --head が要ります")
	}
	rev, err := prBase(g, o.merge, o.head)
	if err != nil {
		return err
	}
	base, tree, err := readBoth(g, rev, o.merge)
	if err != nil {
		return err
	}
	notes, verdict := judgeDecls(base, tree)

	var b strings.Builder
	fmt.Fprint(&b, "## ci-gate\n\n")
	for _, n := range notes {
		fmt.Fprintf(&b, "%s\n\n", n)
	}
	if verdict != nil {
		fmt.Fprintf(&b, "❌ %v\n\n", verdict)
	} else {
		fmt.Fprintf(&b, "✅ base の宣言の検査 %d 件が、無断で外されていないことを確かめました\n\n", len(base.Checks))
	}
	fmt.Fprint(&b, "ℹ️ 検査の結果は読んでいません。merge の前に `make ci-verdict PR=<番号>` で確かめてください\n")
	fmt.Fprint(out, b.String())
	if err := appendSummary(o.summary, b.String()); err != nil {
		return err
	}
	return verdict
}

// readBoth は、base の版 base と、merge の結果の版 merge の、検査の宣言を読む。
func readBoth(g gitReader, base, merge string) (from, tree checksdecl.Decl, err error) {
	if from, err = readChecks(g, base); err != nil {
		return from, tree, xerrors.Wrap(err, "base の宣言")
	}
	if tree, err = readChecks(g, merge); err != nil {
		return from, tree, xerrors.Wrap(err, "merge の結果の木の宣言")
	}
	return from, tree, nil
}

// judgeDeclsAt は、[judgeDecls] を、版 base と merge の宣言に当てる。
func judgeDeclsAt(g gitReader, base, merge string) ([]string, error) {
	from, tree, err := readBoth(g, base, merge)
	if err != nil {
		return nil, err
	}
	return judgeDecls(from, tree)
}

// judgeDecls は、base の宣言の検査が、merge の結果の木の宣言 tree で外されるか必須でなくなることを判定する。添える行は、
// エラーのときも返す。
func judgeDecls(base, tree checksdecl.Decl) ([]string, error) {
	removed, removedErr := judgeRemoved(removedChecks(base, tree))
	weakened, weakenedErr := judgeWeakened(base, tree)
	return slices.Concat(removed, weakened), xerrors.Join(removedErr, weakenedErr)
}

// judgeWeakened は、base の宣言が必須とし、merge の結果の木の宣言 tree に在って必須でない検査を、[judgeRemoved] と同じ決まりで
// 判定する。tree に無い検査は judgeRemoved が受け持つ。
func judgeWeakened(base, tree checksdecl.Decl) ([]string, error) {
	var notes, unmarked, short []string
	for _, c := range base.Checks {
		i := slices.IndexFunc(tree.Checks, func(n checksdecl.Check) bool { return n.Name == c.Name })
		if !c.IsRequired() || i < 0 || tree.Checks[i].IsRequired() {
			continue
		}
		if c.Removable == "" {
			unmarked = append(unmarked, c.Name)
			continue
		}
		notes = append(notes, fmt.Sprintf("⚠️ この Pull Request は検査 %s を必須でなくします（base の宣言の理由: %s）", c.Name, c.Removable))
		if c.Successor == "" {
			continue
		}
		if gaps := checksdecl.HandoverGaps(c, tree); len(gaps) > 0 {
			short = append(short, fmt.Sprintf("%s → %s: %s", c.Name, c.Successor, strings.Join(gaps, "、")))
		}
	}
	var errs []error
	if len(unmarked) > 0 {
		errs = append(errs, xerrors.Wrapf(errWeakened, "%s（removable を足す Pull Request を先に入れてください）", checksdecl.JoinNames(unmarked)))
	}
	if len(short) > 0 {
		errs = append(errs, xerrors.Wrapf(errHandover, "%s", strings.Join(short, " / ")))
	}
	return notes, xerrors.Join(errs...)
}
