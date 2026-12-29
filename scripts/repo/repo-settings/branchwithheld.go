package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"scripts/lib/branchdecl"
	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

// 立ち上げ中の env のデプロイブランチは、作成を確かめるまで、どの env の plan の environment にも入れない（ADR-0603 決定35）。

// branchPresent は、branch が在るかを、ブランチの一覧を読み切って返します。デフォルトブランチの現れない一覧は、読み切れていないとして
// [ghactions.ErrAPI]。
func branchPresent(a ghactions.API, branch string) (bool, error) {
	def, err := defaultBranchOf(a)
	if err != nil {
		return false, err
	}
	names, err := ghactions.BranchNames(a)
	if err != nil {
		return false, err
	}
	if !names[def] {
		return false, xerrors.Wrapf(ghactions.ErrAPI, "ブランチの一覧に、デフォルトブランチ %s がありません", def)
	}
	return names[branch], nil
}

// patternsWithoutBranch は、立ち上げ中の env のデプロイブランチが無いのに、それを許す plan の environment を、所見として返します。
func patternsWithoutBranch(c githubClient, repo string, want desired, got live) ([]string, error) {
	var allowed []string
	for _, e := range want.Envs {
		if _, ok := got.Envs[e.Name].Patterns[e.Withheld]; ok && e.Withheld != "" {
			allowed = append(allowed, e.Name)
		}
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return nil, err
	}
	present, err := branchPresent(a, want.BringingUp.Branch)
	if err != nil || present {
		return nil, err
	}
	out := make([]string, 0, len(allowed))
	for _, name := range allowed {
		out = append(out, environmentLabel+name+": 無いブランチ "+want.BringingUp.Branch+" を許しています")
	}
	return out, nil
}

// holdRuleset は、立ち上げ中の env のデプロイブランチがまだ無ければ、その ruleset を作る差分を d から外して返します。ruleset は作成時にも
// 検査を求めるので、先に当てると、ブランチを作れなくなる。2つ目の戻り値は、ブランチが無いときに、適用の結果の最後に出す文。既に在る
// ruleset は外さず、消しもせずに、名前を出す。
func holdRuleset(c githubClient, repo string, want desired, d diff) (diff, string, error) {
	if want.BringingUp == nil {
		return d, "", nil
	}
	branch, env := want.BringingUp.Branch, want.BringingUp.Env
	i := slices.IndexFunc(d.Rulesets, func(r rulesetDiff) bool { return r.Name == branch })
	if i < 0 {
		return d, "", xerrors.Wrapf(errMissingRuleset, "%s", branch)
	}
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return d, "", err
	}
	present, err := branchPresent(a, branch)
	if err != nil || present {
		return d, "", err
	}
	if !d.Rulesets[i].Missing {
		return d, fmt.Sprintf("🟡 ブランチ %s が無いのに、ruleset %s（%d）が在ります。消していません。在る間は make setup-deploy-branch-create DEPLOY_ENV=%s が拒みます", branch, branch, d.Rulesets[i].ID, env), nil
	}
	d.Rulesets = slices.Delete(slices.Clone(d.Rulesets), i, i+1)
	return d, fmt.Sprintf("🟡 ruleset %s は、ブランチ %s がまだ無いので適用していません。次は make setup-deploy-branch-create DEPLOY_ENV=%s、その後に、もう一度 make setup-branch-protection-apply", branch, branch, env), nil
}

// addWithheld は、d のデプロイブランチの作成を [confirmCreated] で確かめ、通ったときだけ、それを許すパターンを envs の environment へ
// 足します。ブランチがまだ無ければ、足さずに成功する。
//
// 線の検証は root の clone の git の object も読むので、呼び手は先に fetch しておく。
func addWithheld(ctx context.Context, root string, c githubClient, repo string, d branchdecl.DeployBranch, envs []string, out io.Writer) error {
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return err
	}
	present, err := branchPresent(a, d.Branch)
	if err != nil {
		return err
	}
	if !present {
		fmt.Fprintf(out, "🟡 %s はまだ無いので、%s のパターンへ足していません\n", d.Branch, strings.Join(envs, ", "))
		return nil
	}
	if _, err := confirmCreated(ctx, root, c, repo, d, realGit, out); err != nil {
		return xerrors.Wrapf(err, "%s を %s のパターンへ足していません", d.Branch, strings.Join(envs, ", "))
	}
	reqs := make([]request, 0, len(envs))
	for _, name := range envs {
		reqs = append(reqs, patternRequest(reposPrefix+repo+"/environments/"+url.PathEscape(name), d.Branch))
	}
	if err := send(ctx, c, reqs, out); err != nil {
		return err
	}
	fmt.Fprintf(out, "✅ %s: 作成を確かめたので、%s を %d 件の environment のパターンへ足しました\n", toolName, d.Branch, len(reqs))
	return nil
}
