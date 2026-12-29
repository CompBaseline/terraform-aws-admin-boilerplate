package main

import (
	"fmt"
	"io"

	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

var (
	errNoBranchRecord = xerrors.New("デプロイブランチの更新の記録がありません（make setup-deploy-branch-create で作ってください）")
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

// splitRuns は、run を、head の sha と作成の時刻で l の更新に当てます。同じ commit から作り直したブランチの前の run は、sha では
// 区別できないので、更新の記録より前に作られた run を、その更新の run に数えない。
func splitRuns(l branchLife, runs []ghactions.Run) lifeRuns {
	merged := map[string]ghactions.Activity{}
	for _, u := range l.updates {
		if u.Type == ghactions.ActivityMerge {
			merged[u.After] = u
		}
	}
	startedBy := func(r ghactions.Run, a ghactions.Activity) bool {
		return r.Event == pushEvent && r.HeadSHA == a.After && !r.CreatedAt.Before(a.At)
	}
	var out lifeRuns
	for _, r := range runs {
		m, ok := merged[r.HeadSHA]
		switch {
		case startedBy(r, l.created):
			out.created = append(out.created, r)
		case ok && startedBy(r, m):
			out.promoted = append(out.promoted, r)
		default:
			out.stray = append(out.stray, r)
		}
	}
	return out
}

// checkBranchRuns は、env のデプロイブランチの名前の run を読み切り、起動した更新ごとの件数を出します。どの更新にも当たらない run が
// 1件でも在れば、それを名指して errStrayRuns。ADR-0603 決定49 の、立ち上げの承認者を外す前の確かめの材料で、外してよいかは
// 判定しない。
func checkBranchRuns(a ghactions.API, d branchdecl.DeployBranch, out io.Writer) error {
	all, err := ghactions.Activities(a, d.Branch)
	if err != nil {
		return err
	}
	l, err := lifeOf(d.Branch, all)
	if err != nil {
		return err
	}
	runs, err := ghactions.BranchRuns(a, d.Branch)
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
	fmt.Fprintf(out, "✅ %s: %s の名前の run は、いまのブランチの作成と昇格の merge のものだけです\n", toolName, d.Branch)
	return nil
}
