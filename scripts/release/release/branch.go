package main

import (
	"flag"
	"log"
	"strings"

	"scripts/lib/branchdecl"
	"scripts/lib/publishedrelease"
	"scripts/lib/xerrors"
)

func runBranch(r runner, decl branchdecl.Branches, args []string) error {
	base, ok := decl.ReleaseBase()
	if !ok {
		return errNoReleaseBase
	}

	roles := strings.Join(branchdecl.Roles(), " / ")
	fs := flag.NewFlagSet("branch", flag.ContinueOnError)
	bumpKind := fs.String("bump", "", "patch / minor / major")
	role := fs.String("line", branchdecl.RoleRelease, "切る線の役割 ("+roles+")")

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	// 線の役割は、origin へ触れる前に確かめる。接頭辞の無い役割では線の名前を組めない。
	if prefix, ok := decl.Lines.Prefix(*role); !ok || prefix == "" {
		return xerrors.Wrapf(errUnknownLine, "%q（%s）", *role, roles)
	}

	target, err := resolveNext(r, *bumpKind)
	if err != nil {
		if xerrors.Is(err, errNoTag) {
			return errNoTagForBranch
		}

		return err
	}

	// 役割と接頭辞は上で確かめたので、LineName は必ず名前を返す。
	line, _ := decl.LineName(*role, target.next)

	log.Printf("🔖 origin の最新のタグ: 【 %s 】", target.latest.Name)
	log.Printf("🌱 線を切ります: %s → 【 %s 】", base.Branch, line)

	repo, err := publishedrelease.ResolveRepo(r.output)
	if err != nil {
		return err
	}

	// 線の名前は、作業ツリーの宣言から決めた。未コミットの宣言で、保護の対象でない名前の線を切らない。
	if err := checkWorktree(r); err != nil {
		return err
	}

	if err := checkWritePermission(r, repo); err != nil {
		return err
	}

	if err := r.run(step{name: "git", args: []string{"fetch", "origin", base.Branch}}); err != nil {
		return err
	}

	tip, err := baseTip(r, base.Branch)
	if err != nil {
		return err
	}

	return openLine(r, decl, lineTarget{repo: repo, base: base.Branch, sha: tip, line: line})
}

// openLine は、基点の先頭 t.sha の線 t.line をデフォルトブランチにする。線が無ければ作り、t.sha に在れば前の実行が
// 作ったものとして残りの段だけを行い、別の commit に在れば errLineHead で止まる。
func openLine(r runner, decl branchdecl.Branches, t lineTarget) error {
	head, found, err := r.remoteRef(headsPrefix + t.line)
	if err != nil {
		return err
	}

	switch {
	case !found:
		if err := createLine(r, t); err != nil {
			return err
		}
	case head != t.sha:
		return xerrors.Wrapf(errLineHead, lineHeadFormat+"。線を動かさずに止めました。この線をどうするかを人が決めてください", t.line, t.sha, head)
	default:
		def, err := readDefault(r, t.repo)
		if err != nil {
			return err
		}

		if def == t.line {
			return verifyLine(r, t.repo, t.line, t.sha)
		}

		if err := checkNotNewer(decl, def, t.line); err != nil {
			return err
		}

		log.Printf("ℹ️ 線 %s は既に基点の先頭 %s に在ります。デフォルトブランチの切り替えから続けます", t.line, t.sha)
	}

	if err := r.run(defaultStep(t.repo, t.line)); err != nil {
		return err
	}

	return verifyLine(r, t.repo, t.line, t.sha)
}

// checkNotNewer は、今のデフォルトブランチ def が、切り替え先の線 line と同じ役割の、より新しい線でないことを確かめる。
// 前の実行の続きのつもりで、後から切った線からデフォルトブランチを戻さない。
func checkNotNewer(decl branchdecl.Branches, def, line string) error {
	role, v, ok := decl.ParseLine(def)
	if !ok {
		return nil
	}

	lineRole, lineV, _ := decl.ParseLine(line)
	if role == lineRole && lineV.Less(v) {
		return xerrors.Wrapf(errNewerLine, "デフォルトブランチ %s・切り替え先 %s", def, line)
	}

	return nil
}
