package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

var (
	errStageArg     = xerrors.New("STAGE に " + stageBefore + " か " + stageApply + " を渡してください（" + stageBefore + " は承認者を外す Pull Request の前、" + stageApply + " はその merge の後、make setup-environments-apply の直前）")
	errNotRemovable = xerrors.New("立ち上げの承認者を外せません（ADR-0603 決定49）")
	errUndecided    = xerrors.New("立ち上げの承認者を外してよいかを、自動では決められません（ADR-0603 決定49）")
	errStateMoved   = xerrors.New("確かめの間に、設定かブランチか run が変わりました。打ち直してください")
	errManyJobs     = xerrors.New("root の apply の入口を走らせる job か、その名前を報告する job が2つ以上あり、どれの成功を見るかを決められません")
)

// 立ち上げの承認者を外す確かめの段。宣言から名指しを外す前と後で、宣言と実態の正しい関係が逆になる。
const (
	stageBefore = "before"
	stageApply  = "apply"
)

const removableNotice = "確かめたのは GitHub の側だけです。立ち上げを諦めて外すときは、この env の role が AWS に無いことを、所有者が別に確かめてください"

// checkRemovable は、env d の立ち上げの承認者を外す条件（ADR-0603 決定49）のうち、GitHub から読めるものを、読み取りだけで確かめます。
// 満たさないものが在れば全部を出して errNotRemovable。ほかを満たし、両方の root の成功が、1つの run の別々の attempt でしか見つからなければ
// errUndecided。読み切れないか、読む間に変わったものが在れば、どちらとも言わずにその誤りを返す。証拠の commit の木を root の clone の
// git の object から読むので、呼び手は先に fetch しておく。
func checkRemovable(ctx context.Context, root string, c githubClient, repo string, d branchdecl.DeployBranch, stage string, out io.Writer) error {
	fmt.Fprintf(out, "段 %s: env %s の立ち上げの承認者を外せるかを確かめます\n", stage, d.Env)
	defer fmt.Fprintln(out, removableNotice)
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return err
	}
	settings, err := settingProblems(ctx, root, c, repo, d.Env, stage)
	if err != nil {
		return err
	}
	entryAt := func(sha string) (applyEntry, error) { return applyEntryAt(realGit.run, root, sha, d.Env) }
	state, err := readBranchState(a, d.Branch)
	if err != nil {
		return err
	}
	proof, runs, err := proofOf(a, repo, d, state, entryAt, out)
	if err != nil {
		return err
	}
	again, err := settingProblems(ctx, root, c, repo, d.Env, stage)
	if err != nil {
		return err
	}
	if !slices.Equal(settings, again) {
		return xerrors.Wrapf(errStateMoved, "設定")
	}
	// run は最後に読み直す。設定を読む間に再実行された run は、承認者を外した適用の後に、承認なしで進む。
	last, err := readBranchState(a, d.Branch)
	if err != nil {
		return err
	}
	if !state.same(last) {
		return xerrors.Wrapf(errStateMoved, "%s", d.Branch)
	}
	return reportRemovable(slices.Concat(settings, runs), proof, repo, d.Env, stage, out)
}

// reportRemovable は、満たさない条件 problems と証拠 proof を出し、[checkRemovable] の結果にします。
func reportRemovable(problems []string, proof applyProof, repo, env, stage string, out io.Writer) error {
	if proof.state == proofMissing {
		problems = append(problems, "昇格の merge が起動した apply で、両方の root が成功したものがありません")
	}
	for _, p := range problems {
		fmt.Fprintf(out, "❌ %s\n", p)
	}
	if proof.state == proofSplit {
		fmt.Fprintf(out, "❌ 自動では決められません: run %d は、2つの root が別々の attempt でしか成功していません。所有者が run を確かめてください。最後の昇格の run なら、すべての job を再実行し、同じ attempt で両方が成功してから打ち直せます: %s\n",
			proof.run, runURL(repo, proof.run))
	}
	switch {
	case len(problems) > 0:
		return xerrors.Wrapf(errNotRemovable, "段 %s、env %s: %d 件", stage, env, len(problems))
	case proof.state == proofSplit:
		return xerrors.Wrapf(errUndecided, "段 %s、env %s", stage, env)
	}
	fmt.Fprintf(out, "✅ %s: 段 %s: env %s は、昇格の run %d の attempt %d で両方の root の apply が成功しています\n", toolName, stage, env, proof.run, proof.attempt)
	return nil
}

// settingProblems は、宣言と GitHub の設定の実態のうち、段 stage で満たさないものを返します。読み取りの権限で観測できない欄が在れば
// errUnobserved。
func settingProblems(ctx context.Context, root string, c githubClient, repo, env, stage string) ([]string, error) {
	want, got, d, err := observe(ctx, root, c, repo)
	if err != nil {
		return nil, err
	}
	if len(d.Unobserved) > 0 {
		return nil, xerrors.Wrapf(errUnobserved, "%s", strings.Join(d.Unobserved, "・"))
	}
	for _, e := range want.Envs {
		if got.Envs[e.Name].WaitTimerMissing {
			return nil, xerrors.Wrapf(errUnobserved, "%s%s の待機時間", environmentLabel, e.Name)
		}
	}
	if stage == stageBefore {
		return declaredProblems(env, want, d), nil
	}
	if want.OwnerID, err = knownOwner(ctx, c, repo, want.OwnerID); err != nil {
		return nil, err
	}
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return nil, err
	}
	src, err := readCreateSource(a)
	if err != nil {
		return nil, err
	}
	unmerged, err := unmergedProblems(realGit.run, root, src)
	return append(unmerged, removalProblems(env, want, got, d)...), err
}

// unmergedProblems は、environment の適用が読む宣言のうち、手元の木のものがデフォルトブランチの先頭 src と違うものを返します。
// merge していない変更を手元に持つまま承認者を外すことを防ぐ。
func unmergedProblems(run func(dir string, args ...string) (string, error), root string, src createSource) ([]string, error) {
	files := []string{branchesFile, environmentsFile}
	tree, cleanup, err := commitRoot(run, root, src.sha, files)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	var out []string
	for _, f := range files {
		merged, err := os.ReadFile(filepath.Clean(filepath.Join(tree, f)))
		if err != nil {
			return nil, xerrors.Wrapf(err, readFailedFormat, f)
		}
		local, err := os.ReadFile(filepath.Clean(filepath.Join(root, f)))
		if err != nil {
			return nil, xerrors.Wrapf(err, readFailedFormat, f)
		}
		if string(merged) != string(local) {
			out = append(out, fmt.Sprintf("手元の %s が、%s の先頭 %s と違います。merge した線がデフォルトブランチのときに、その先頭を checkout して打ってください", f, src.line, src.sha))
		}
	}
	return out, nil
}

// knownOwner は、observe が、承認者を宣言した environment が無いために owner を 0 のまま返したときだけ、GitHub から所有者の ID を読みます。
func knownOwner(ctx context.Context, c githubClient, repo string, owner int64) (int64, error) {
	if owner != 0 {
		return owner, nil
	}
	return fetchOwner(ctx, c, repo)
}

// declaredProblems は、宣言が env を名指し、実態が宣言どおりであることのうち、満たさないものを返します。余分なパターンも数える ——
// 適用は、承認者を外した後に余分なパターンを消すので、残っていると、その間は承認の無いまま使える。
func declaredProblems(env string, want desired, d diff) []string {
	var out []string
	if want.BringingUp == nil || want.BringingUp.Env != env {
		out = append(out, fmt.Sprintf("宣言が、env %s を立ち上げ中と名指していません", env))
	}
	out = append(out, d.findings()...)
	for _, name := range d.withheld() {
		out = append(out, environmentLabel+name+": デプロイブランチをまだ許していません。make setup-environments-apply をもう一度打つ段が済んでいません")
	}
	return out
}

// removalProblems は、いま environment を適用すると起きる変更が、env の立ち上げの承認者を外すことちょうどであることのうち、
// 満たさないものを返します。宣言に常設の承認者を持つ environment は、外す側に数えない。
func removalProblems(env string, want desired, got live, d diff) []string {
	var out []string
	if want.BringingUp != nil {
		out = append(out, fmt.Sprintf("宣言が、まだ env %s を立ち上げ中と名指しています。名指しを外した線で打ってください", want.BringingUp.Env))
	}
	out = append(out, rulesetFindings(d)...)
	changes := map[string]envDiff{}
	for _, e := range d.Envs {
		changes[e.Name] = e
	}
	targets := bringup.ApproverEnvironments(env)
	for _, e := range want.Envs {
		ed := changes[e.Name]
		switch {
		case e.Reviewers || !slices.Contains(targets, e.Name):
			if p := changeOf(ed); p != "" {
				out = append(out, environmentLabel+e.Name+": 承認者を外すほかの変更が起きます: "+p)
			}
		case changeOf(ed) == "":
			out = append(out, environmentLabel+e.Name+": 承認者は既に付いていません")
		case !dropsOwnerOnly(ed, got.Envs[e.Name], want.OwnerID):
			out = append(out, environmentLabel+e.Name+": 所有者1人の承認者を外すだけの変更ではありません: "+changeOf(ed))
		}
		targets = slices.DeleteFunc(targets, func(name string) bool { return name == e.Name })
	}
	for _, name := range targets {
		out = append(out, environmentLabel+name+": 宣言がありません")
	}
	return out
}

// changeOf は、適用が environment に変更を起こさなければ空を返します。
func changeOf(e envDiff) string {
	all := slices.Clone(e.Findings)
	if e.Withheld {
		all = append(all, "デプロイブランチのパターンを足します")
	}
	return strings.Join(all, "、")
}

// dropsOwnerOnly は、e の変更が、実態 got に付いている所有者 owner 1人の承認者を外すことだけであるかを返します。
func dropsOwnerOnly(e envDiff, got liveEnv, owner int64) bool {
	return !e.Withheld && len(diffReviewers(true, got, owner)) == 0 && slices.Equal(e.Findings, diffReviewers(false, got, owner))
}

func rulesetFindings(d diff) []string {
	var out []string
	for _, r := range d.Rulesets {
		for _, f := range r.Findings {
			out = append(out, "ruleset "+r.Name+": "+f)
		}
	}
	return out
}

const (
	proofMissing = iota
	proofSplit
	proofFound
)

// applyProof は、両方の root の apply が成功した証拠。run は state が proofMissing なら 0、attempt は proofFound のときだけ持つ。
type applyProof struct {
	state   int
	run     int64
	attempt int
}

// proofOf は、読み切った state から、両方の root の成功の証拠と、run の満たさない条件を返します。entryAt は、commit の木の、env の
// apply の workflow と job を返す。
func proofOf(a ghactions.API, repo string, d branchdecl.DeployBranch, state branchState, entryAt func(sha string) (applyEntry, error), out io.Writer) (applyProof, []string, error) {
	var problems []string
	err := judgeBranchRuns(d, state.life, state.runs, func(sha string) (string, error) {
		e, err := entryAt(sha)
		return e.file, err
	}, out)
	switch {
	case xerrors.Is(err, errStrayRuns), xerrors.Is(err, errNoCreationRun):
		problems = append(problems, err.Error())
	case err != nil:
		return applyProof{}, nil, err
	}
	for _, r := range state.runs {
		if r.Status != runCompleted {
			problems = append(problems, fmt.Sprintf("run %d（%s）が終わっていません（%s）。承認者を外すと、承認を待たずに進みえます。承認を待っているなら拒み、走っているなら終わるのを待ってから、打ち直してください: %s",
				r.ID, r.Path, r.Status, runURL(repo, r.ID)))
		}
	}
	proof, err := proveApply(a, splitRuns(state.life, state.runs).promoted, entryAt)
	return proof, problems, err
}

// runURL は、リポジトリ repo の run の画面の URL を返します。
func runURL(repo string, id int64) string {
	return fmt.Sprintf("https://github.com/%s/actions/runs/%d", repo, id)
}

const runCompleted = "completed"

// branchState は、デプロイブランチの、いまの作成からの記録と、その名前の run。
type branchState struct {
	life branchLife
	runs []ghactions.Run
}

// readBranchState は、更新の記録の最後が、いまの先頭であることも求めます。違えば [ghactions.ErrAPI] —— 記録の応答は件数を持たず、
// 末尾の欠けを、それだけでは見分けられない。
func readBranchState(a ghactions.API, branch string) (branchState, error) {
	l, err := readLife(a, branch)
	if err != nil {
		return branchState{}, err
	}
	runs, err := ghactions.BranchRuns(a, branch)
	if err != nil {
		return branchState{}, err
	}
	tip, err := ghactions.Tip(a, branch)
	if err != nil {
		return branchState{}, err
	}
	last := l.created
	if n := len(l.updates); n > 0 {
		last = l.updates[n-1]
	}
	if last.After != tip {
		return branchState{}, xerrors.Wrapf(ghactions.ErrAPI, "%s の更新の記録が %s で終わっていて、いまの先頭 %s に届きません", branch, last.After, tip)
	}
	return branchState{life: l, runs: runs}, nil
}

// same は、作成と更新の記録が同じで、run の集まりと、その attempt・状態・結果も同じであるかを返します。
func (s branchState) same(o branchState) bool {
	key := func(r ghactions.Run) string {
		return fmt.Sprintf("%d/%d/%s/%s", r.ID, r.RunAttempt, r.Status, r.Conclusion)
	}
	keys := func(rs []ghactions.Run) []string {
		out := make([]string, 0, len(rs))
		for _, r := range rs {
			out = append(out, key(r))
		}
		slices.Sort(out)
		return out
	}
	return s.life.created == o.life.created && slices.Equal(s.life.updates, o.life.updates) && slices.Equal(keys(s.runs), keys(o.runs))
}

// proveApply は、昇格の merge が起動した run promoted のうち、env の apply のものを新しい順に見て、同じ attempt で両方の root の job が
// 成功したものを探します。
func proveApply(a ghactions.API, promoted []ghactions.Run, entryAt func(sha string) (applyEntry, error)) (applyProof, error) {
	applies, err := promotedApplies(promoted, entryAt)
	if err != nil {
		return applyProof{}, err
	}
	var split applyProof
	for _, r := range applies {
		p, err := proveRun(a, r)
		if err != nil || p.state == proofFound {
			return p, err
		}
		if split.state == proofMissing {
			split = p
		}
	}
	return split, nil
}

// promotedApply は、昇格の merge が起動した apply の run と、その commit の木で両方の root の apply の入口を走らせる job の名前。
type promotedApply struct {
	run  ghactions.Run
	jobs []string
}

// promotedApplies は、promoted のうち、その commit の木の apply の workflow の run を、新しい順に返します。どちらかの root の job を持たない
// 木の run は、両方の root の証拠になりえないので除く。同じ commit のものが2つ以上在れば、どれを証拠にするかを決められないので
// [ghactions.ErrManyApplies]。1つの root の job が2つ以上在れば errManyJobs。
func promotedApplies(promoted []ghactions.Run, entryAt func(sha string) (applyEntry, error)) ([]promotedApply, error) {
	entries := map[string]applyEntry{}
	seen := map[string]int64{}
	var out []promotedApply
	for _, r := range promoted {
		if _, ok := entries[r.HeadSHA]; !ok {
			e, err := entryAt(r.HeadSHA)
			if err != nil {
				return nil, err
			}
			entries[r.HeadSHA] = e
		}
		e := entries[r.HeadSHA]
		if r.Path != e.file {
			continue
		}
		if other, dup := seen[r.HeadSHA]; dup {
			return nil, xerrors.Wrapf(ghactions.ErrManyApplies, "%s の %s の run %d と %d", r.HeadSHA, r.Path, other, r.ID)
		}
		seen[r.HeadSHA] = r.ID
		jobs, err := e.proofJobs()
		if err != nil {
			return nil, xerrors.Wrapf(err, "%s の %s", r.HeadSHA, r.Path)
		}
		if jobs != nil {
			out = append(out, promotedApply{run: r, jobs: jobs})
		}
	}
	slices.SortFunc(out, func(x, y promotedApply) int {
		return cmp.Or(y.run.CreatedAt.Compare(x.run.CreatedAt), cmp.Compare(y.run.ID, x.run.ID))
	})
	return out, nil
}

// proofJobs は、root ごとに1つの job の名前を返します。job の無い root が在れば nil、root の job か、その名前を報告する job が2つ以上在れば
// errManyJobs。
func (e applyEntry) proofJobs() ([]string, error) {
	var out []string
	for _, r := range applyRoots {
		switch names := e.jobs[r]; len(names) {
		case 0:
			return nil, nil
		case 1:
			if n := e.reported[names[0]]; n > 1 {
				return nil, xerrors.Wrapf(errManyJobs, "%s: %q を %d 件の job が報告します", r, names[0], n)
			}
			out = append(out, names[0])
		default:
			return nil, xerrors.Wrapf(errManyJobs, "%s: %q", r, names)
		}
	}
	return out, nil
}

// proveRun は、apply の run の attempt を新しい順に見て、両方の root の成功の証拠を返します。終わっていない attempt は見ない。
func proveRun(a ghactions.API, p promotedApply) (applyProof, error) {
	succeeded := map[string]bool{}
	for at := p.run.RunAttempt; at >= 1; at-- {
		if at == p.run.RunAttempt && p.run.Status != runCompleted {
			continue
		}
		states, err := ghactions.AttemptJobs(a, p.run.ID, at, p.jobs)
		if err != nil {
			return applyProof{}, err
		}
		both := true
		for _, name := range p.jobs {
			ok := states[name] == ghactions.JobSuccess
			both = both && ok
			succeeded[name] = succeeded[name] || ok
		}
		if both {
			return applyProof{state: proofFound, run: p.run.ID, attempt: at}, nil
		}
	}
	for _, name := range p.jobs {
		if !succeeded[name] {
			return applyProof{}, nil
		}
	}
	return applyProof{state: proofSplit, run: p.run.ID}, nil
}
