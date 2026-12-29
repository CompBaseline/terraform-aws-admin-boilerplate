package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/cientry"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

var (
	errStageArg     = xerrors.New("STAGE に " + stageBefore + " か " + stageApply + " を渡してください（" + stageBefore + " は承認者を外す Pull Request の前、" + stageApply + " はその merge の後、make setup-environments-apply の直前）")
	errNotRemovable = xerrors.New("立ち上げの承認者を外せません（ADR-0603 決定49）")
	errUndecided    = xerrors.New("立ち上げの承認者を外してよいかを、自動では決められません（ADR-0603 決定49）")
	errRunsMoved    = xerrors.New("確かめの間に、ブランチか run が変わりました。打ち直してください")
)

// 立ち上げの承認者を外す確かめの段。宣言から名指しを外す前と後で、宣言と実態の正しい関係が逆になる。
const (
	stageBefore = "before"
	stageApply  = "apply"
)

// removableNotice は、この確かめが見ないものを述べる文。結果によらず出す。
const removableNotice = "確かめたのは GitHub の側だけです。立ち上げを諦めて外すときは、この env の role が AWS に無いことを、所有者が別に確かめてください"

// checkRemovable は、env d の立ち上げの承認者を外してよいか（ADR-0603 決定49）のうち、GitHub から読める条件を、読み取りだけで
// 確かめます。満たさないものが在れば全部を出して errNotRemovable、満たさないものは無いが、片方の root ずつ別の attempt でしか成功して
// いなければ errUndecided。読み切れないものが在れば、どちらとも言わずにその誤りを返す。applyFile は、commit の木の、env の apply の
// workflow を返す。
func checkRemovable(ctx context.Context, root string, c githubClient, repo string, d branchdecl.DeployBranch, stage string, applyFile func(sha string) (string, error), out io.Writer) error {
	fmt.Fprintf(out, "段 %s: env %s の立ち上げの承認者を外せるかを確かめます\n", stage, d.Env)
	defer fmt.Fprintln(out, removableNotice)
	problems, err := settingProblems(ctx, root, c, repo, d.Env, stage)
	if err != nil {
		return err
	}
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return err
	}
	proof, found, err := readProof(a, d, applyFile, out)
	if err != nil {
		return err
	}
	problems = append(problems, found...)
	if proof.state == proofMissing {
		problems = append(problems, "昇格の merge が起動した apply で、両方の root が成功したものがありません")
	}
	for _, p := range problems {
		fmt.Fprintf(out, "❌ %s\n", p)
	}
	if proof.state == proofSplit {
		fmt.Fprintf(out, "❌ 自動では決められません: run %d は、2つの root が別々の attempt でしか成功していません。所有者が確かめてください\n", proof.run)
	}
	switch {
	case len(problems) > 0:
		return xerrors.Wrapf(errNotRemovable, "段 %s、env %s: %d 件", stage, d.Env, len(problems))
	case proof.state == proofSplit:
		return xerrors.Wrapf(errUndecided, "段 %s、env %s", stage, d.Env)
	}
	fmt.Fprintf(out, "✅ %s: 段 %s: env %s は、昇格の run %d の attempt %d で両方の root の apply が成功しています\n", toolName, stage, d.Env, proof.run, proof.attempt)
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
	if stage == stageBefore {
		return declaredProblems(env, want, d), nil
	}
	if want.OwnerID, err = knownOwner(ctx, c, repo, want.OwnerID); err != nil {
		return nil, err
	}
	return removalProblems(env, want, got, d), nil
}

// knownOwner は、所有者の ID を返します。observe は、承認者を宣言した environment が無ければ読まずに 0 とするので、そのときだけ読む。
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
	out = append(out, rulesetFindings(d)...)
	for _, e := range d.Envs {
		for _, f := range e.Findings {
			out = append(out, environmentLabel+e.Name+": "+f)
		}
	}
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

// changeOf は、適用が environment に起こす変更を述べます。変更が無ければ空。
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

// 両方の root の apply が成功した証拠の状態。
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

// readProof は、env d のデプロイブランチの名前の run を読み切り、両方の root の成功の証拠と、満たさない条件を返します。読み終えてから
// ブランチの記録と run を読み直し、違えば errRunsMoved —— 証拠を、いまのブランチの作成に結び付けたままにする。
func readProof(a ghactions.API, d branchdecl.DeployBranch, applyFile func(sha string) (string, error), out io.Writer) (applyProof, []string, error) {
	before, err := readBranchState(a, d.Branch)
	if err != nil {
		return applyProof{}, nil, err
	}
	var problems []string
	err = checkBranchRuns(a, d, applyFile, out)
	switch {
	case xerrors.Is(err, errStrayRuns), xerrors.Is(err, errNoCreationRun):
		problems = append(problems, err.Error())
	case err != nil:
		return applyProof{}, nil, err
	}
	for _, r := range before.runs {
		if r.Status != runCompleted {
			problems = append(problems, fmt.Sprintf("run %d（%s）が終わっていません（%s）。承認者を外すと、承認を待たずに進みえます", r.ID, r.Path, r.Status))
		}
	}
	proof, err := proveApply(a, d.Env, splitRuns(before.life, before.runs).promoted, applyFile)
	if err != nil {
		return applyProof{}, nil, err
	}
	after, err := readBranchState(a, d.Branch)
	if err != nil {
		return applyProof{}, nil, err
	}
	if !before.same(after) {
		return applyProof{}, nil, xerrors.Wrapf(errRunsMoved, "%s", d.Branch)
	}
	return proof, problems, nil
}

// runCompleted は、終わった run の status。
const runCompleted = "completed"

// branchState は、デプロイブランチの、いまの作成からの記録と、その名前の run。
type branchState struct {
	life branchLife
	runs []ghactions.Run
}

func readBranchState(a ghactions.API, branch string) (branchState, error) {
	l, err := readLife(a, branch)
	if err != nil {
		return branchState{}, err
	}
	runs, err := ghactions.BranchRuns(a, branch)
	return branchState{life: l, runs: runs}, err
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
func proveApply(a ghactions.API, env string, promoted []ghactions.Run, applyFile func(sha string) (string, error)) (applyProof, error) {
	applies, err := promotedApplies(promoted, applyFile)
	if err != nil {
		return applyProof{}, err
	}
	var split applyProof
	for _, r := range applies {
		p, err := proveRun(a, env, r)
		if err != nil || p.state == proofFound {
			return p, err
		}
		if split.state == proofMissing {
			split = p
		}
	}
	return split, nil
}

// promotedApplies は、promoted のうち、その commit の木の apply の workflow の run を、新しい順に返します。同じ commit のものが2つ以上
// 在れば、どれを証拠にするかを決められないので [ghactions.ErrManyApplies]。
func promotedApplies(promoted []ghactions.Run, applyFile func(sha string) (string, error)) ([]ghactions.Run, error) {
	files := map[string]string{}
	seen := map[string]int64{}
	var out []ghactions.Run
	for _, r := range promoted {
		if _, ok := files[r.HeadSHA]; !ok {
			file, err := applyFile(r.HeadSHA)
			if err != nil {
				return nil, err
			}
			files[r.HeadSHA] = file
		}
		if r.Path != files[r.HeadSHA] {
			continue
		}
		if other, dup := seen[r.HeadSHA]; dup {
			return nil, xerrors.Wrapf(ghactions.ErrManyApplies, "%s の %s の run %d と %d", r.HeadSHA, r.Path, other, r.ID)
		}
		seen[r.HeadSHA] = r.ID
		out = append(out, r)
	}
	slices.SortFunc(out, func(x, y ghactions.Run) int { return cmp.Or(y.CreatedAt.Compare(x.CreatedAt), cmp.Compare(y.ID, x.ID)) })
	return out, nil
}

// proveRun は、apply の run r の attempt を新しい順に見て、両方の root の成功の証拠を返します。終わっていない attempt は見ない。
func proveRun(a ghactions.API, env string, r ghactions.Run) (applyProof, error) {
	jobs := []string{"apply-" + env + "-" + string(cientry.RootIdentity), "apply-" + env + "-" + string(cientry.RootWorkload)}
	succeeded := map[string]bool{}
	for at := r.RunAttempt; at >= 1; at-- {
		if at == r.RunAttempt && r.Status != runCompleted {
			continue
		}
		states, err := ghactions.AttemptJobs(a, r.ID, at, jobs)
		if err != nil {
			return applyProof{}, err
		}
		both := true
		for _, name := range jobs {
			ok := states[name] == ghactions.JobSuccess
			both = both && ok
			succeeded[name] = succeeded[name] || ok
		}
		if both {
			return applyProof{state: proofFound, run: r.ID, attempt: at}, nil
		}
	}
	if succeeded[jobs[0]] && succeeded[jobs[1]] {
		return applyProof{state: proofSplit, run: r.ID}, nil
	}
	return applyProof{}, nil
}
