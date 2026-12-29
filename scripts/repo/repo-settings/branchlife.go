package main

import (
	"fmt"
	"io"
	"slices"

	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

var (
	errNoBranchRecord = xerrors.New("デプロイブランチの更新の記録がありません（make setup-deploy-branch-create で作ってください）")
	errNoCreationRun  = xerrors.New("いまのブランチの作成が起動した apply の run が残っていません（ADR-0603 決定35 は残すことを求めます）")
	errStrayRuns      = xerrors.New("いまのブランチの作成と昇格の merge のどちらにも当たらない run があります")
)

// pushEvent は、ブランチの作成と昇格の merge が起動する run のイベント。
const pushEvent = "push"

// branchLife は、デプロイブランチの、最後の作成と、その後の更新の記録。
type branchLife struct {
	created ghactions.Activity
	updates []ghactions.Activity
	// promoted は、この名前のブランチが、消える前のものも含めて、Pull Request の merge を受けたこと。
	promoted bool
}

// lifeOf は、[ghactions.Activities] が読み切った記録 all から、いまのブランチの記録を取り出します。記録が無いか、最後の記録が
// 削除なら errNoBranchRecord。
func lifeOf(branch string, all []ghactions.Activity) (branchLife, error) {
	var l branchLife
	exists := false
	for _, a := range all {
		switch a.Type {
		case ghactions.ActivityCreation:
			l.created, l.updates, exists = a, nil, true
			continue
		case ghactions.ActivityDeletion:
			exists = false
		case ghactions.ActivityMerge:
			l.promoted = true
		}
		l.updates = append(l.updates, a)
	}
	if !exists {
		return branchLife{}, xerrors.Wrapf(errNoBranchRecord, "%s", branch)
	}
	return l, nil
}

// lifeRuns は、ブランチの名前の run を、起動した更新で分けたもの。
type lifeRuns struct {
	created  []ghactions.Run // いまのブランチの作成の push
	promoted []ghactions.Run // その後の昇格の merge の push
	stray    []ghactions.Run // それ以外（消える前のブランチの run と、手で起動した run を含む）
}

// splitRuns は、push の run を、head の sha が同じで、run より前の、最後の更新に当てます。作り直しや、前の commit へ戻す push が
// 在ると、同じ sha の更新が複数になるので、sha だけでは当てない。
func splitRuns(l branchLife, runs []ghactions.Run) lifeRuns {
	all := append([]ghactions.Activity{l.created}, l.updates...)
	var out lifeRuns
	for _, r := range runs {
		by := -1
		for i, a := range all {
			if r.Event == pushEvent && r.HeadSHA == a.After && !r.CreatedAt.Before(a.At) {
				by = i
			}
		}
		switch {
		case by == 0:
			out.created = append(out.created, r)
		case by > 0 && all[by].Type == ghactions.ActivityMerge:
			out.promoted = append(out.promoted, r)
		default:
			out.stray = append(out.stray, r)
		}
	}
	return out
}

// checkBranchRuns は、env のデプロイブランチの名前の run を読み切り、起動した更新ごとの件数を出します。どの更新にも当たらない run が
// 1件でも在れば、それを名指して errStrayRuns。作成が起動した apply の run が無ければ
// errNoCreationRun。applyFile は、作成した commit の木の、env の apply の workflow を返す。ADR-0603 決定49 の、立ち上げの承認者を外す
// 前の確かめの材料で、外してよいかは判定しない。
func checkBranchRuns(a ghactions.API, d branchdecl.DeployBranch, applyFile func(sha string) (string, error), out io.Writer) error {
	l, err := readLife(a, d.Branch)
	if err != nil {
		return err
	}
	runs, err := ghactions.BranchRuns(a, d.Branch)
	if err != nil {
		return err
	}
	return judgeBranchRuns(d, l, runs, applyFile, out)
}

// judgeBranchRuns は、[checkBranchRuns] の判定を、読み切った記録 l と run の一覧 runs で行います。
func judgeBranchRuns(d branchdecl.DeployBranch, l branchLife, runs []ghactions.Run, applyFile func(sha string) (string, error), out io.Writer) error {
	file, err := applyFile(l.created.After)
	if err != nil {
		return err
	}
	s := splitRuns(l, runs)
	fmt.Fprintf(out, "%s: いまのブランチの作成（%s、%s）の run %d 件、昇格の merge の run %d 件、それ以外 %d 件\n",
		d.Branch, l.created.After, l.created.At.UTC().Format("2006-01-02T15:04:05Z"), len(s.created), len(s.promoted), len(s.stray))
	for _, r := range s.stray {
		fmt.Fprintf(out, "- run %d: %s（%s、%s、%s）\n", r.ID, r.Path, r.Event, r.HeadSHA[:7], r.Status)
	}
	if len(s.stray) > 0 {
		return xerrors.Wrapf(errStrayRuns, "%s: %d 件", d.Branch, len(s.stray))
	}
	if !slices.ContainsFunc(s.created, func(r ghactions.Run) bool { return r.Path == file }) {
		return xerrors.Wrapf(errNoCreationRun, "%s: %s", d.Branch, file)
	}
	fmt.Fprintf(out, "✅ %s: %s の名前の run は、いまのブランチの作成と昇格の merge のものだけです\n", toolName, d.Branch)
	return nil
}
