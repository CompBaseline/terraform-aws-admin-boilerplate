package main

import (
	"cmp"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
	"scripts/lib/publishedrelease"
	"scripts/lib/xerrors"
)

// cmdForEachRef は、手元の ref を読む git の副命令。
const cmdForEachRef = "for-each-ref"

// tagTarget は、打つ版 next と、それを決めたときの origin の最新のタグ latest。版として読めるタグが無ければ hasLatest は偽。
type tagTarget struct {
	next      version
	latest    publishedrelease.RemoteTag
	hasLatest bool
}

// newTag は、基点のブランチ base の先頭に新しいタグを打ち、Release を作り、-next の種別なら次の線を切る。
func newTag(r runner, decl branchdecl.Branches, base string, a tagArgs) error {
	if err := checkNext(decl, a.next, true); err != nil {
		return err
	}

	target, err := resolveTagVersion(r, a)
	if err != nil {
		return err
	}

	line, err := nextLine(decl, target.next, a.next)
	if err != nil {
		return err
	}

	next := target.next.String()
	if line == "" {
		log.Printf("🔖 タグ %s を打ちます（線を切らない）", next)
	} else {
		log.Printf("🔖 タグ %s を打ち、次の線 %s を切ります", next, line)
	}

	repo, err := publishedrelease.ResolveRepo(r.output)
	if err != nil {
		return err
	}

	missing, err := checkPrevious(r, repo, target, a)
	if err != nil {
		return err
	}

	// 公開を諦めた版は、待つ間の出力に埋もれないよう、終わりにも出す。
	if missing != "" {
		defer log.Printf("⚠️ %s は公開を終えないまま残っています。足りないもの: %s", target.latest.Name, missing)
	}

	if err := checkBeforeRecord(r, decl, lineTarget{repo: repo, base: base, line: line}, target, a); err != nil {
		return err
	}

	// 同じ版の実行を、記録の作成から公開まで1つに限る。公開する記録を、ほかの実行が書き換えない。
	unlock, err := lock(filepath.Join(recordDir, next))
	if err != nil {
		return err
	}
	defer unlock()

	// ロックを待たずに進んだ別の実行が、ここまでに同じ版を公開し始めていれば、その記録を書き換えない。
	// ほかの版も届いていても、欠けを足す入口を示せるよう、打つ版を先に見る。
	tags, err := checkUnmoved(r, target)
	if _, landed := findTag(tags, next); landed {
		return existsError(next)
	}

	if err != nil {
		return err
	}

	out, err := r.record(decl, base, next)
	if err != nil {
		return err
	}

	if err := checkPinned(r, base, out.SHA); err != nil {
		return err
	}

	if line != "" {
		if err := checkLine(r, decl, out.Repo, out.SHA, line); err != nil {
			return prePublishHint(err)
		}
	}

	if err := publishTag(r, target, out.SHA); err != nil {
		return err
	}

	if err := publishRelease(r, next, out); err != nil {
		return releaseError(err, next, a.next)
	}

	log.Printf("✅ タグを打ちました %s on %s（%s）", next, base, out.SHA)

	if line == "" {
		return nil
	}

	t := lineTarget{repo: out.Repo, base: base, sha: out.SHA, line: line}
	if err := cutLine(r, decl, t); err != nil {
		return settleLine(r, decl, t, next, a.next, err)
	}

	return nil
}

// checkBeforeRecord は、記録の workflow を起動する前に、タグを打てる見込みを確かめ、手元を基点 base の先頭へ合わせる。
// タグを打てない実行で run を待たない。t の commit はまだ固定していないので見ない。t.line が空なら線の見込みは見ない。
func checkBeforeRecord(r runner, decl branchdecl.Branches, t lineTarget, target tagTarget, a tagArgs) error {
	base := t.base

	// 基点への切り替えは、未コミットの変更を持ち越す。
	if err := checkWorktree(r); err != nil {
		return err
	}

	// 基点のブランチを最新へ合わせてからリリースノートの有無を見る。順序は入れ替えないこと。
	// タグは基点の HEAD に打つので、確かめるべきは「基点にノートがあるか」であり、
	// switch 前の作業ツリー（別ブランチ）にノートがあるかではない。
	log.Printf("🔄 %s ブランチの最新を取得中...", base)

	if err := syncBase(r, base); err != nil {
		return err
	}

	log.Printf("✅ 最新の %s を取得完了", base)

	tip, err := baseTip(r, base)
	if err != nil {
		return err
	}

	// 次の版のノートはまだ無いのが普通なので、ノートより先に見る。後に見ると、続きの入口を示せない。
	if a.set["bump"] && target.latest.Commit == tip {
		return repeatedError(target.latest.Name, tip, a.next)
	}

	next := target.next.String()
	if err := checkReleaseNote(notePath(next)); err != nil {
		return err
	}

	left, found, err := readLocalTag(r, next)
	if err != nil {
		return err
	}

	if found {
		if err := checkLocalTag(r, left, next, tip); err != nil {
			return err
		}

		log.Printf("ℹ️ 手元に残ったタグ %s は、打とうとするタグと同じです。作り直さずに使います", next)
	}

	// 固定した commit での確かめは、記録の後とタグの後に行う。
	if t.line != "" {
		if err := checkLine(r, decl, t.repo, remotePrefix+base, t.line); err != nil {
			return prePublishHint(err)
		}
	}

	return nil
}

// latestTag は、tags のうちリリースの版として読めるもので最新のタグを返す。比較は数値ごとに行うので、v1.9.0 より
// v1.10.0 が新しい。
func latestTag(tags []publishedrelease.RemoteTag) (version, publishedrelease.RemoteTag, bool) {
	type release struct {
		v   version
		tag publishedrelease.RemoteTag
	}

	var releases []release

	for _, t := range tags {
		if v, ok := branchdecl.ParseVersion(t.Name); ok {
			releases = append(releases, release{v: v, tag: t})
		}
	}

	if len(releases) == 0 {
		return version{}, publishedrelease.RemoteTag{}, false
	}

	last := slices.MaxFunc(releases, func(a, b release) int {
		return cmp.Or(cmp.Compare(a.v.Major, b.v.Major), cmp.Compare(a.v.Minor, b.v.Minor), cmp.Compare(a.v.Patch, b.v.Patch))
	})

	return last.v, last.tag, true
}

func findTag(tags []publishedrelease.RemoteTag, name string) (publishedrelease.RemoteTag, bool) {
	i := slices.IndexFunc(tags, func(t publishedrelease.RemoteTag) bool { return t.Name == name })
	if i < 0 {
		return publishedrelease.RemoteTag{}, false
	}

	return tags[i], true
}

// resolveNext は、origin の最新のタグから、種別 bumpKind で上げた次の版を決める。
func resolveNext(r runner, bumpKind string) (tagTarget, error) {
	tags, err := publishedrelease.RemoteTags(r.output)
	if err != nil {
		return tagTarget{}, err
	}

	current, latest, ok := latestTag(tags)
	if !ok {
		return tagTarget{}, errNoTag
	}

	next, err := bump(current, bumpKind)
	if err != nil {
		return tagTarget{}, err
	}

	return tagTarget{next: next, latest: latest, hasLatest: true}, nil
}

// existsError は、打つ版 tag が既に origin に在るときの誤りに、欠けを足す入口を添える。
func existsError(tag string) error {
	return xerrors.Wrapf(errVersionExists,
		"❌ %s（Release と記録の欠けは make tag-resume VERSION=%s、次の線の欠けは make tag-line-resume VERSION=%s NEXT=<種別> で足せます）", tag, tag, tag)
}

// resolveExplicit は、-version で指定された版 s を確かめて返す。形の検査は origin を読む前に行い、
// タグが1つも無ければ形だけを見る。
func resolveExplicit(r runner, s string) (tagTarget, error) {
	v, ok := branchdecl.ParseTag(s)
	// 先頭の 0 を正規化して受け付けると、打たれるタグ名が指定と食い違う。
	if !ok {
		return tagTarget{}, xerrors.Wrap(errVersionFormat, strconv.Quote(s))
	}

	tags, err := publishedrelease.RemoteTags(r.output)
	if err != nil {
		return tagTarget{}, err
	}

	if _, ok := findTag(tags, s); ok {
		return tagTarget{}, existsError(s)
	}

	current, latest, ok := latestTag(tags)
	if ok && !current.Less(v) {
		return tagTarget{}, xerrors.Wrap(errVersionNotNewer, "❌ "+s+"（最新: "+latest.Name+"）")
	}

	return tagTarget{next: v, latest: latest, hasLatest: ok}, nil
}

func resolveTagVersion(r runner, a tagArgs) (tagTarget, error) {
	if !a.set["version"] {
		target, err := resolveNext(r, a.bump)
		if err != nil {
			return tagTarget{}, err
		}

		log.Printf("🔖 origin の最新のタグ: %s", target.latest.Name)
		log.Printf("➡️ 次のリリースバージョンを作成: %s", target.next)

		return target, nil
	}

	if a.set["bump"] {
		return tagTarget{}, errVersionWithBump
	}

	target, err := resolveExplicit(r, a.version)
	if err != nil {
		return tagTarget{}, err
	}

	log.Printf("➡️ 指定のリリースバージョンを作成: %s", target.next)

	return target, nil
}

// checkPrevious は、最新のタグの Release が公開済みで、記録の asset を持つことを確かめる。欠けたまま次の版へ進むと、
// 打ち直しのつもりの実行が、公開の終わっていない版を残して別の版を公開する。-abandon がその版を名指していれば、
// 足りないものを返して進む。名指した版が最新のタグでないか、欠けが無ければ errAbandonTarget。
func checkPrevious(r runner, repo string, target tagTarget, a tagArgs) (string, error) {
	missing, before := "", ""

	if target.hasLatest {
		var err error
		if missing, before, err = previousGap(r.published(), repo, target.latest); err != nil {
			return "", err
		}
	}

	last := target.latest.Name

	switch {
	case a.set[flagAbandon] && (missing == "" || a.abandon != last):
		return "", xerrors.Wrapf(errAbandonTarget, "指定 %q・最新のタグ %q・足りないもの %q", a.abandon, last, missing)
	case a.set[flagAbandon]:
		log.Printf("⚠️ %s の公開を終えないまま、%s へ進みます。足りないもの: %s", last, target.next, missing)

		return missing, nil
	case missing == "":
		return "", nil
	}

	return "", xerrors.Wrapf(errPreviousIncomplete, "版: %s\n足りないもの: %s\n次に打つ命令: %smake tag-resume VERSION=%s\n（それでも揃えられないときだけ、人が決めて make tag-version VERSION=<打つ版> NEXT=<種別> ABANDON=%s）",
		last, missing, before, last, last)
}

// previousGap は、タグ latest の公開に足りないもの missing（揃っていれば空）と、それを足す前に人が決めること before を
// 返す。読めないことを、足りないことにも揃っていることにもしない。
func previousGap(r publishedrelease.Runner, repo string, latest publishedrelease.RemoteTag) (missing, before string, err error) {
	found, assets, err := publishedrelease.Lookup(r, repo, latest.Name)

	switch {
	case xerrors.Is(err, publishedrelease.ErrDraft):
		return "Release の公開（下書きのまま）", "下書きを公開するか消すかを決めてから ", nil
	case err != nil:
		return "", "", err
	case !found:
		return "Release と、記録の " + publishedrelease.RecordAsset, "", nil
	case !slices.Contains(assets, publishedrelease.RecordAsset):
		return "Release に添える記録の " + publishedrelease.RecordAsset, "", nil
	}

	rec, err := publishedrelease.ReadRecord(r, repo, latest.Name)
	if err == nil {
		// 前の版の commit は手元に無いことがあるので、木は形だけを見る。
		err = publishedrelease.CheckRecord(rec, latest.Name, latest.Commit, rec.Tree)
		if err == nil && !ghactions.FullSHA.MatchString(rec.Tree) {
			err = xerrors.Wrapf(publishedrelease.ErrRecord, "木が %q", rec.Tree)
		}
	}

	if xerrors.Is(err, publishedrelease.ErrRecord) {
		return fmt.Sprintf("このタグの達成の記録（添えてある %s は使えない: %v）", publishedrelease.RecordAsset, err), "添えてある記録を消すかを決めてから ", nil
	}

	return "", "", err
}

// checkUnmoved は、origin のタグを読み直し、打つ版のタグを除いた最新のタグが、版を決めたときのままであることを確かめて、
// 読んだ一覧を返す（変わっていても、誤りと一緒に返す）。前の版の確かめは版を決めたときの最新のタグだけを見たので、後から届いたタグが在れば続けない。
func checkUnmoved(r runner, target tagTarget) ([]publishedrelease.RemoteTag, error) {
	tags, err := publishedrelease.RemoteTags(r.output)
	if err != nil {
		return nil, err
	}

	name := target.next.String()
	others := slices.DeleteFunc(slices.Clone(tags), func(t publishedrelease.RemoteTag) bool { return t.Name == name })

	if _, latest, ok := latestTag(others); ok != target.hasLatest || latest != target.latest {
		return tags, xerrors.Wrapf(errTagsMoved, "決めたとき %q・いま %q", target.latest.Name, latest.Name)
	}

	return tags, nil
}

// repeatedError は、最新のタグ latest が基点の先頭 tip に在るときの誤りに、次に打つ入口を添える。
func repeatedError(latest, tip, kind string) error {
	guide := "次の線の段が残っているなら make tag-line-resume VERSION=" + latest + " NEXT=" + kind
	if kind == noLine {
		guide = "このタグの公開は終わっています"
	}

	return xerrors.Wrapf(errRepeated, "%s（%s）。%s。同じ commit に別の版を打つなら make tag-version で版を名指してください", latest, tip, guide)
}

// syncBase は、手元の基点のブランチ base を origin の先頭へ早送りで合わせる。手元にだけ在る commit があれば、名前を出して
// errLocalAhead で止まる。タグを取り直さないのは、手元に食い違うタグが在ると git がそこで失敗するため。線の追跡 ref は
// pre-push の hook が使うので、全部のブランチを取り直す。
func syncBase(r runner, base string) error {
	if err := r.run(step{name: "git", args: []string{"fetch", "origin"}}); err != nil {
		return err
	}

	local, remote := headsPrefix+base, "refs/remotes/"+remotePrefix+base

	refs, err := r.output("git", cmdForEachRef, "--format=%(refname)", local)
	if err != nil {
		return err
	}

	if slices.Contains(strings.Fields(refs), local) {
		ahead, err := r.output("git", "log", "--format=%h %s", remote+".."+local)
		if err != nil {
			return err
		}

		if ahead = strings.TrimSpace(ahead); ahead != "" {
			return xerrors.Wrapf(errLocalAhead, "%s:\n%s\n要る commit なら別のブランチへ移し、要らないなら取り除いてから打ち直してください", base, ahead)
		}
	}

	return r.runAll([]step{
		{name: "git", args: []string{"switch", base}},
		{name: "git", args: []string{"merge", "--ff-only", remote}},
	})
}

// baseTip は、取り直した origin の基点のブランチ base の先頭の commit を返す。
func baseTip(r runner, base string) (string, error) {
	out, err := r.output("git", cmdRevParse, flagVerify, remotePrefix+base)
	if err != nil {
		return "", err
	}

	tip := strings.TrimSpace(out)
	if !ghactions.FullSHA.MatchString(tip) {
		return "", xerrors.Wrapf(errBaseNotTip, "%s を読めません（%q）", remotePrefix+base, tip)
	}

	return tip, nil
}

// checkPinned は、記録を待つ間に、基点のブランチ base の先頭が、記録の commit sha から動いていないことを確かめる。
func checkPinned(r runner, base, sha string) error {
	if err := r.run(step{name: "git", args: []string{"fetch", "origin", base}}); err != nil {
		return err
	}

	tip, err := baseTip(r, base)
	if err != nil {
		return err
	}

	if tip != sha {
		return xerrors.Wrapf(errBaseMoved, "記録 %s・先頭 %s", sha, tip)
	}

	return nil
}

// localTag は、手元のタグの1つ。kind は ref の object の種類（annotated tag なら tag）。target と commit は剥がした先の
// 種類と object、name はタグの object の中の名前で、どれも annotated tag でなければ空。
type localTag struct {
	kind, object, target, commit, name string
}

// tagContentFormat は、署名と、署名を後ろに含む本文を、NUL で分けて出す。
const (
	localTagFormat   = "--format=%(refname)%09%(objecttype)%09%(objectname)%09%(*objecttype)%09%(*objectname)%09%(tag)"
	tagContentFormat = "--format=%(contents:signature)%00%(contents)"
)

// readLocalTag は、手元のタグ name を完全な ref 名で読む。無ければ found は偽。読めないことを「無い」にしない。
func readLocalTag(r runner, name string) (localTag, bool, error) {
	ref := tagsPrefix + name

	out, err := r.output("git", cmdForEachRef, localTagFormat, ref)
	if err != nil {
		return localTag{}, false, err
	}

	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Split(line, "\t")
		if f[0] != ref {
			continue
		}

		if len(f) != 6 {
			return localTag{}, false, xerrors.Wrapf(errLocalTag, "%s を読めません（%q）", name, line)
		}

		return localTag{kind: f[1], object: f[2], target: f[3], commit: f[4], name: f[5]}, true, nil
	}

	return localTag{}, false, nil
}

// checkLocalTag は、手元のタグ t が、commit sha に、その commit のノートを本文にして打った annotated tag であることを
// 確かめる。署名の有無は問わない。違えば、消さずに errLocalTag で止まる。
func checkLocalTag(r runner, t localTag, name, sha string) error {
	guide := fmt.Sprintf("要らないタグと確かめたら git tag -d %s で消し、同じ命令で打ち直してください", name)

	if t.target != "commit" || t.commit != sha {
		at := t.commit
		if at == "" {
			at = t.object
		}

		return xerrors.Wrapf(errLocalTag, "%s（種類 %s）は %s を指し、打つ commit は %s です。%s", name, t.kind, at, sha, guide)
	}

	if t.name != name {
		return xerrors.Wrapf(errLocalTag, "%s の中身は、別の名前 %q で打ったタグです。%s", name, t.name, guide)
	}

	out, err := r.output("git", cmdForEachRef, tagContentFormat, tagsPrefix+name)
	if err != nil {
		return err
	}

	signature, contents, _ := strings.Cut(strings.TrimRight(out, "\n"), "\x00")
	got := strings.TrimSuffix(contents, strings.TrimRight(signature, "\n"))

	want, err := r.output("git", "show", sha+":"+notePath(name))
	if err != nil {
		return err
	}

	if strings.TrimRight(got, "\n") != strings.TrimRight(want, "\n") {
		return xerrors.Wrapf(errLocalTag, "%s（%s）の本文が、その commit の %s と違います。%s", name, sha, notePath(name), guide)
	}

	return nil
}

// createTagStep は、commit sha に、ノート note を本文にした annotated tag を打つ手順を返す。既定の cleanup だと `#` で
// 始まる行を落とすので、ノートの見出しを残すよう verbatim で打つ。
func createTagStep(name, sha, note string) step {
	return step{name: "git", args: []string{"tag", "-a", name, sha, "--cleanup=verbatim", "-F", note}}
}

// pushTagStep は、タグ name だけを push する手順を返す。端末の push.followTags が真でも、ほかのタグを送らない。
func pushTagStep(name string) step {
	ref := tagsPrefix + name

	return step{name: "git", args: []string{"push", "--no-follow-tags", "origin", ref + ":" + ref}}
}

// publishTag は、commit sha に、打つ版 target.next のタグを origin に置く。手元に同じタグが残っていれば使い、無ければ作る。
// 記録を待つ間に同じ object が origin に届いていれば push しない。
func publishTag(r runner, target tagTarget, sha string) error {
	name := target.next.String()

	tags, err := checkUnmoved(r, target)
	if err != nil {
		return err
	}

	remote, landed := findTag(tags, name)

	local, found, err := readLocalTag(r, name)
	if err != nil {
		return err
	}

	if !found && landed {
		return xerrors.Wrapf(errTagObject, "%s は手元に無く、origin では %s です。ほかの実行が打ったかを確かめてください", name, remote.Object)
	}

	if !found {
		if err := r.run(createTagStep(name, sha, notePath(name))); err != nil {
			return err
		}

		if local, found, err = readLocalTag(r, name); err != nil {
			return err
		}

		if !found {
			return xerrors.Wrapf(errLocalTag, "作った %s を読み直せません", name)
		}
	}

	if err := checkLocalTag(r, local, name, sha); err != nil {
		return err
	}

	if landed {
		log.Printf("ℹ️ タグ %s は既に origin に在ります。push せずに確かめます", name)

		return confirmTag(tags, name, local.object)
	}

	pushErr := r.run(pushTagStep(name))

	tags, err = publishedrelease.RemoteTags(r.output)
	if err != nil {
		return xerrors.Join(pushErr, err, xerrors.Wrapf(errPushUnknown,
			"%s。手元のタグを消さず、origin を読めるようになってから同じ命令で打ち直してください", name))
	}

	if err := confirmTag(tags, name, local.object); err != nil {
		return xerrors.Join(pushErr, err)
	}

	if pushErr != nil {
		log.Printf("⚠️ push は失敗を返しましたが、タグ %s は origin に届いています。Release へ進みます（%v）", name, pushErr)
	}

	return nil
}

// confirmTag は、origin のタグの一覧 tags の name が、手元のタグの object と同じであることを確かめる。
func confirmTag(tags []publishedrelease.RemoteTag, name, object string) error {
	remote, ok := findTag(tags, name)

	switch {
	case !ok:
		return xerrors.Wrapf(errNotPushed, "%s。手元のタグは残しました。同じ命令で打ち直すと、このタグの push から続けます", name)
	case remote.Object != object:
		return xerrors.Wrapf(errTagObject, "%s 期待 %s・観測 %s（commit %s）。どちらを残すかを人が決めてください", name, object, remote.Object, remote.Commit)
	}

	return nil
}

// publishRelease は、記録 out の本文で Release を作り、記録を添えて読み戻す。
func publishRelease(r runner, tag string, out recordOut) error {
	if err := r.runAll([]step{createStep(out.Repo, tag, out.Notes), uploadStep(out.Repo, tag, out.Record)}); err != nil {
		return err
	}

	return verifyAsset(r, out.Repo, tag, out.Body)
}

// releaseError は、タグの公開の後の Release の段の失敗 err に、次に打つ入口を添える。線を切る種別 kind なら、続けて打つ
// tag-line-resume も示す。添えた記録が違うときは、tag-resume も置き換えないので、人の判断を求める。
func releaseError(err error, tag, kind string) error {
	if xerrors.Is(err, errAssetMismatch) {
		return xerrors.Join(err, xerrors.Wrapf(errReleaseIncomplete, "%s。タグを打ち直さず、添えた記録をどうするかを人が決めてください", tag))
	}

	guide := "make tag-resume VERSION=" + tag
	if kind != noLine {
		guide += " を打ち、続けて make tag-line-resume VERSION=" + tag + " NEXT=" + kind
	}

	return xerrors.Join(err, xerrors.Wrapf(errReleaseIncomplete, "%s。タグを打ち直さず、%s を打ってください", tag, guide))
}
