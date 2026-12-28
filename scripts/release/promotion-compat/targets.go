package main

import (
	"fmt"
	"slices"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/xerrors"
)

// state は、宣言1つの中での、env を持つデプロイブランチの状態。
type state int

const (
	undeclared state = iota
	unmarked
	marked
)

func (s state) String() string {
	return [...]string{"宣言なし", "印なし", "印つき"}[s]
}

// outcome は、対象1つの扱い。
type outcome int

const (
	// refused は、その組み合わせを認めないこと。ゼロ値なので、決めていない対象は拒否になる。
	refused outcome = iota
	examined
	leftOut
)

// decide は、ADR-0603 決定50 の表です。base と merge の宣言での状態と、ブランチの有無から扱いを決め、表が検査か除外としない組は
// どれも拒否にします。
func decide(base, merge state, exists bool) outcome {
	switch {
	case exists && base != undeclared && merge == unmarked:
		return examined
	case !exists && base == undeclared && merge == marked:
		return leftOut
	case !exists && base == marked && merge != unmarked:
		return leftOut
	default:
		return refused
	}
}

// target は、照らすデプロイブランチ1つ。reason は、検査しない対象の扱いの理由。tip と scripts は、検査する対象だけが持つ。
type target struct {
	branch, env, tip, scripts string
	outcome                   outcome
	reason                    string
}

// targetsOf は、base か merge の宣言で env を持つデプロイブランチを、base の宣言の順、次に merge だけに在るものの順に、扱いを
// 決めて返します。先頭は、remote と手元で一致を確かめた SHA に固定する。宣言か remote を読み切れない、2つの宣言を合わせて印の
// 付いたブランチが2つ以上在る、検査する対象の先頭か scripts の木を読めない、対象が0件 —— は誤り。
func targetsOf(d deps, dir, tmp, base, merge string) ([]target, error) {
	bd, err := declAt(d, dir, tmp, base)
	if err != nil {
		return nil, err
	}
	md, err := declAt(d, dir, tmp, merge)
	if err != nil {
		return nil, err
	}
	names := unionNames(bd, md)
	if len(names) == 0 {
		return nil, errEmpty
	}
	if err := oneMark(bd, md); err != nil {
		return nil, err
	}
	named, err := namedEnv(d, dir, merge, md)
	if err != nil {
		return nil, err
	}
	tips, err := agreedTips(d, dir, names)
	if err != nil {
		return nil, err
	}
	out := make([]target, 0, len(names))
	for _, name := range names {
		t := classify(name, bd, md, tips[name], named)
		if t.outcome == examined {
			if t.scripts, err = scriptsOf(d, dir, name, t.tip); err != nil {
				return nil, err
			}
		}
		out = append(out, t)
	}
	return out, nil
}

// classify は、デプロイブランチ name の扱いを決めます。tip は先頭の SHA（無ければ空）、named は merge の木の environment の宣言が
// 名指す、足している途中の env。
func classify(name string, base, merge branchdecl.Branches, tip, named string) target {
	b, inBase := base.DeployForBranch(name)
	m, inMerge := merge.DeployForBranch(name)
	t := target{branch: name, env: m.Env, tip: tip}
	if !inMerge {
		t.env = b.Env
	}
	if inBase && inMerge && b.Env != m.Env {
		t.reason = fmt.Sprintf("env が、base の宣言（%s）と merge の木の宣言（%s）で違います", b.Env, m.Env)
		return t
	}
	from, to := stateOf(b, inBase), stateOf(m, inMerge)
	if to == marked && m.Env != named {
		t.reason = fmt.Sprintf("印の付いた env %s を、merge の木の %s の %s が名指していません（名指し: %q）", m.Env, bringup.File, bringup.ReviewersKey, named)
		return t
	}
	t.outcome = decide(from, to, tip != "")
	if t.outcome != examined {
		exists := "在ります"
		if tip == "" {
			exists = "在りません"
		}
		t.reason = fmt.Sprintf("base は%s、merge の木は%sで、ブランチは%s（ADR-0603 決定50 の表）", from, to, exists)
	}
	return t
}

func stateOf(b branchdecl.DeployBranch, declared bool) state {
	switch {
	case !declared:
		return undeclared
	case b.BringingUp:
		return marked
	default:
		return unmarked
	}
}

// unionNames は、どちらかの宣言で env を持つデプロイブランチの名前を、重ねずに返します。
func unionNames(base, merge branchdecl.Branches) []string {
	var out []string
	for _, b := range []branchdecl.Branches{base, merge} {
		for _, name := range b.DeployNames() {
			if _, ok := b.DeployForBranch(name); ok && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// oneMark は、2つの宣言を合わせて、印の付いたデプロイブランチが1つまでであることを確かめます。1つの宣言の中の数は
// [branchdecl.Validate] が見る。
func oneMark(base, merge branchdecl.Branches) error {
	b, inBase := base.BringingUp()
	m, inMerge := merge.BringingUp()
	if inBase && inMerge && b.Branch != m.Branch {
		return xerrors.Wrapf(errCompat, "base の宣言は %s、merge の木の宣言は %s に印を付けています。足している途中の env は、2つの宣言を合わせて1つまでです。先に %s の印を外してください", b.Branch, m.Branch, b.Branch)
	}
	return nil
}

// namedEnv は、merge の宣言 md に印が在るとき、merge の木の environment の宣言が名指す env を返します。印が無ければ読まず、空を返す
// —— 印を外した後も、足した承認者は残る（ADR-0603 決定49）。
func namedEnv(d deps, dir, merge string, md branchdecl.Branches) (string, error) {
	if _, ok := md.BringingUp(); !ok {
		return "", nil
	}
	src, err := d.git(dir, "show", merge+":"+bringup.File)
	if err != nil {
		return "", xerrors.Wrapf(errDecl, "%s: %v", bringup.File, err)
	}
	named, err := bringup.NamedEnv(src)
	if err != nil {
		return "", xerrors.Join(xerrors.Wrapf(errDecl, "%s", bringup.File), err)
	}
	return named, nil
}

// scriptsOf は、デプロイブランチ name の先頭 tip が commit であることを確かめ、その scripts の木を返します。
func scriptsOf(d deps, dir, name, tip string) (string, error) {
	commit, err := revParse(d, dir, tip+"^{commit}")
	if err != nil {
		return "", xerrors.Wrapf(err, "デプロイブランチ %s の先頭 %s", name, tip)
	}
	scripts, err := revParse(d, dir, commit+":scripts")
	return scripts, xerrors.Wrapf(err, "デプロイブランチ %s の先頭 %s の scripts", name, tip)
}
