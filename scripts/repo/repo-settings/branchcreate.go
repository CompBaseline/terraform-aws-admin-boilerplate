package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/cientry"
	"scripts/lib/ghactions"
	"scripts/lib/workflow"
	"scripts/lib/xerrors"
)

var (
	errNotReady = xerrors.New("デプロイブランチを作る前の条件を満たしません（ADR-0603 決定35）")
	errMoved    = xerrors.New("確かめの間に、作る前の条件が変わりました。打ち直してください")
)

// createDeployBranch は、立ち上げ中の env のデプロイブランチを、デフォルトブランチの先頭から作ります。作る前の条件（ADR-0603
// 決定35）を1つでも満たさなければ、満たさないものをすべて出して errNotReady。読み切れないものが在れば、その誤りを返す。どちらも、
// 何も書かない。
//
// 作る commit の木を root の clone の git の object から読むので、呼び手は先に fetch しておく。
func createDeployBranch(ctx context.Context, root string, c githubClient, repo, env string, out io.Writer) error {
	want, err := loadDesired(root)
	if err != nil {
		return err
	}
	if want.BringingUp == nil || want.BringingUp.Env != env {
		return xerrors.Wrapf(errNotBringingUp, "%q を、%s の %s が名指していません", env, environmentsFile, bringup.ReviewersKey)
	}
	d := *want.BringingUp
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return err
	}
	if want.OwnerID, err = fetchOwner(ctx, c, repo); err != nil {
		return err
	}
	src, err := readCreateSource(a)
	if err != nil {
		return err
	}
	problems, err := createProblems(ctx, root, c, repo, want, src, realGit)
	if err != nil {
		return err
	}
	for _, p := range problems {
		fmt.Fprintf(out, "❌ %s\n", p)
	}
	if len(problems) > 0 {
		return xerrors.Wrapf(errNotReady, "%s: %d 件", d.Branch, len(problems))
	}
	if err := checkUnmoved(ctx, c, repo, a, want, src); err != nil {
		return err
	}
	body := map[string]string{"ref": "refs/heads/" + d.Branch, "sha": src.sha}
	if err := c.do(ctx, http.MethodPost, reposPrefix+repo+"/git/refs", body, nil); err != nil {
		return err
	}
	fmt.Fprintf(out, "✅ %s を %s の先頭 %s から作りました。続けて make setup-branch-protection-apply、make deploy-branch-created-check DEPLOY_ENV=%s を打ってください\n",
		d.Branch, src.line, src.sha, env)
	return nil
}

// createSource は、デプロイブランチを作る元。デフォルトブランチと、その先頭の commit。
type createSource struct{ line, sha string }

func readCreateSource(a ghactions.API) (createSource, error) {
	def, err := defaultBranchOf(a)
	if err != nil {
		return createSource{}, err
	}
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := a.One("/git/ref/heads/"+escapeSegments(def), &ref); err != nil {
		return createSource{}, err
	}
	if !sourceSHAFormat.MatchString(ref.Object.SHA) {
		return createSource{}, xerrors.Wrapf(ghactions.ErrAPI, "%s の先頭の sha %q", def, ref.Object.SHA)
	}
	return createSource{line: def, sha: ref.Object.SHA}, nil
}

// createProblems は、作る前の条件のうち、満たさないものを返します。
func createProblems(ctx context.Context, root string, c githubClient, repo string, want desired, src createSource, ops gitOps) ([]string, error) {
	d := *want.BringingUp
	a, err := newPromotionAPI(c, repo)
	if err != nil {
		return nil, err
	}
	line, err := lineProblem(root, a, d, src.line, src.sha, ops)
	if err != nil {
		return nil, err
	}
	var out []string
	if line != nil {
		out = append(out, fmt.Sprintf("作る commit %s が、昇格の head の条件を満たしません: %v", src.sha, line))
	}
	for _, read := range []func() ([]string, error){
		func() ([]string, error) { return treeProblems(ops.run, root, src.sha, d) },
		func() ([]string, error) { return environmentProblems(ctx, c, repo, want) },
		func() ([]string, error) { return leftovers(a, d.Branch) },
		func() ([]string, error) { return targetingRulesets(ctx, c, repo, d.Branch) },
	} {
		found, err := read()
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	return out, nil
}

// treeProblems は、commit sha の木が、d の宣言、その env の名指し、env の両 root、両 root の apply の job のうち、持たないものを
// 返します。作ったブランチの push は、この木の workflow で apply を起動する。
func treeProblems(run func(dir string, args ...string) (string, error), root, sha string, d branchdecl.DeployBranch) ([]string, error) {
	tree, cleanup, err := commitRoot(run, root, sha, append(slices.Clone(trustedFiles), environmentsFile))
	if err != nil {
		return nil, err
	}
	defer cleanup()
	b, err := readBranches(tree)
	if err != nil {
		return nil, xerrors.Wrapf(err, "%s の木", sha)
	}
	var out []string
	if got, ok := b.DeployForEnv(d.Env); !ok || !reflect.DeepEqual(got, d) {
		out = append(out, fmt.Sprintf("%s の木の %s の env %s の宣言が、手元と違います", sha, branchesFile, d.Env))
	}
	envs, err := os.ReadFile(filepath.Clean(filepath.Join(tree, environmentsFile)))
	if err != nil {
		return nil, xerrors.Wrapf(err, readFailedFormat, environmentsFile)
	}
	named, err := bringup.NamedEnv(envs)
	if err != nil {
		return nil, xerrors.Wrapf(err, "%s の木", sha)
	}
	if named != d.Env {
		out = append(out, fmt.Sprintf("%s の木の %s は、env %s を立ち上げ中と名指していません（名指し: %q）", sha, environmentsFile, d.Env, named))
	}
	for _, dir := range []string{envDir + "/" + d.Env + "/", envDir + "/" + d.Env + "/identity/"} {
		placed, err := holdsTerraform(run, root, sha, dir)
		if err != nil {
			return nil, err
		}
		if !placed {
			out = append(out, fmt.Sprintf("%s の木に root %s がありません", sha, dir))
		}
	}
	missing, err := missingApplyJobs(tree, d.Env)
	if err != nil {
		return nil, xerrors.Wrapf(err, "%s の木", sha)
	}
	for _, name := range missing {
		out = append(out, fmt.Sprintf("%s の木に、environment %s で apply の入口を走らせる job がありません", sha, name))
	}
	return out, nil
}

// holdsTerraform は、commit sha の木の dir（`/` で終わる）の直下に、.tf の通常のファイルが在るかを返します。
func holdsTerraform(run func(dir string, args ...string) (string, error), root, sha, dir string) (bool, error) {
	listing, err := run(root, "ls-tree", "-z", sha, "--", dir)
	if err != nil {
		return false, xerrors.Wrapf(errSourceGit, "%s の %s を読めません: %v", sha, dir, err)
	}
	return slices.ContainsFunc(strings.Split(listing, "\x00"), func(rec string) bool {
		return strings.HasPrefix(rec, "100") && strings.HasSuffix(rec, ".tf")
	}), nil
}

// missingApplyJobs は、env の root ごとの apply の environment のうち、root の木の env の apply の workflow に、それを使って、その root の
// apply の入口を走らせる job が無いものを返します。その workflow がちょうど1件でなければ errNoApplyFile。
func missingApplyJobs(root, env string) ([]string, error) {
	e, err := applyEntryOf(root, env)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range applyRoots {
		if len(e.jobs[r]) == 0 {
			out = append(out, applyEnvironment(env, r))
		}
	}
	return out, nil
}

// applyRoots は、env の apply が扱う root。
var applyRoots = []cientry.Root{cientry.RootIdentity, cientry.RootWorkload}

// applyEntry は、env の apply の workflow のファイルと、root ごとの、apply の入口を走らせる job が報告する名前。reported は、その
// workflow で、それぞれの名前を報告する job の数。
type applyEntry struct {
	file     string
	jobs     map[cientry.Root][]string
	reported map[string]int
}

// applyEnvironment は、env の root r の apply の job が使う environment の名前を返します。
func applyEnvironment(env string, r cientry.Root) string {
	apply, _ := cientry.Lookup(cientry.Apply)
	return env + "-" + apply.Role(r)
}

// applyEntryOf は、root の木の、env の apply の workflow と job を読みます。その workflow がちょうど1件でなければ errNoApplyFile。
func applyEntryOf(root, env string) (applyEntry, error) {
	file, err := applyFileOf(root, env)
	if err != nil {
		return applyEntry{}, err
	}
	src, err := os.ReadFile(filepath.Clean(filepath.Join(root, file)))
	if err != nil {
		return applyEntry{}, xerrors.Wrapf(err, readFailedFormat, file)
	}
	jobs := workflow.SplitJobs(string(src)).Jobs
	out := applyEntry{file: file, jobs: map[cientry.Root][]string{}, reported: map[string]int{}}
	for _, job := range jobs {
		out.reported[reportedName(job)]++
	}
	for _, r := range applyRoots {
		// 入口の名前を表示するだけの行を、走らせる行と数えない。
		entry := regexp.MustCompile(`^\s*(?:-\s+)?(?:run:\s*)?make\s+(?:[A-Z_]+=[^\s"']*\s+)*ci-` + cientry.Apply + `-` + regexp.QuoteMeta(env+"-"+string(r)) + `(?:\s|$)`)
		for _, job := range jobs {
			names, err := jobApplyEnvironments(job)
			if err != nil {
				return applyEntry{}, err
			}
			if slices.Contains(names, applyEnvironment(env, r)) && hasEntry(job, entry) {
				out.jobs[r] = append(out.jobs[r], reportedName(job))
			}
		}
	}
	return out, nil
}

// applyEntryAt は、[applyEntryOf] を commit sha の木で求めます。
func applyEntryAt(run func(dir string, args ...string) (string, error), root, sha, env string) (applyEntry, error) {
	tree, cleanup, err := commitRoot(run, root, sha, trustedFiles)
	if err != nil {
		return applyEntry{}, err
	}
	defer cleanup()
	return applyEntryOf(tree, env)
}

// environmentProblems は、立ち上げの承認者の不足と、作る前のブランチを許しうる plan の environment を返します。plan の
// environment は、宣言のパターンだけを許す形で、立ち上げ中のブランチも、宣言に無いパターンも持たないことを求める —— 宣言に無いパターンが
// ブランチの名前に一致するかは判定しない。
func environmentProblems(ctx context.Context, c githubClient, repo string, want desired) ([]string, error) {
	got, err := fetchEnvironments(ctx, c, repo)
	if err != nil {
		return nil, err
	}
	out := approverProblems(want, got)
	for _, e := range want.Envs {
		if e.Withheld == "" {
			continue
		}
		g, ok := got[e.Name]
		switch _, allowed := g.Patterns[e.Withheld]; {
		case !ok:
			out = append(out, environmentLabel+e.Name+": 実在しません")
			continue
		case g.Policy == nil || *g.Policy != customOnly:
			out = append(out, environmentLabel+e.Name+": deployment branch policy が宣言のパターンだけを許す形ではありません")
		case allowed:
			out = append(out, environmentLabel+e.Name+": 作る前のブランチ "+e.Withheld+" を既に許しています")
		}
		for name := range g.Patterns {
			if !slices.Contains(e.Patterns, name) {
				out = append(out, environmentLabel+e.Name+": 宣言に無いパターン "+name+" があります")
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// leftovers は、名前が branch のブランチと、その名前で前に行われたことの残り（merge 済みの Pull Request、run）を返します。
func leftovers(a ghactions.API, branch string) ([]string, error) {
	var out []string
	present, err := branchPresent(a, branch)
	if err != nil {
		return nil, err
	}
	if present {
		out = append(out, "ブランチ "+branch+" が既に在ります")
	}
	pulls, err := ghactions.MergedPulls(a, branch)
	if err != nil {
		return nil, err
	}
	if len(pulls) > 0 {
		out = append(out, fmt.Sprintf("%s は、前に昇格の merge を受けています（#%d ほか、合わせて %d 件）。この入口では作れません", branch, pulls[0], len(pulls)))
	}
	runs, err := ghactions.BranchRuns(a, branch)
	if err != nil {
		return nil, err
	}
	if len(runs) > 0 {
		out = append(out, fmt.Sprintf("%s の名前の run が残っています: %s", branch, strings.Join(runNumbers(lifeRuns{stray: runs}), "・")))
	}
	return out, nil
}

// targetingRulesets は、名前が branch のブランチに効く規則を持つ ruleset と、名前が branch の ruleset（無効のものを含む）を返します。
func targetingRulesets(ctx context.Context, c githubClient, repo, branch string) ([]string, error) {
	var out []string
	refs, err := fetchRepositoryRulesets(ctx, c, repo)
	if err != nil {
		return nil, err
	}
	for _, r := range refs {
		if r.Name == branch {
			out = append(out, fmt.Sprintf("ruleset %s（%d）が既に在ります", r.Name, r.ID))
		}
	}
	seen := map[int64]bool{}
	for page := 1; ; page++ {
		var rules *[]struct {
			RulesetID int64 `json:"ruleset_id"`
		}
		if err := c.do(ctx, http.MethodGet, pagedPath(reposPrefix+repo+"/rules/branches/"+escapeSegments(branch), page), nil, &rules); err != nil {
			return nil, err
		}
		if rules == nil {
			return nil, xerrors.Wrapf(errUnexpectedResponse, "%s に効く規則の一覧が null です", branch)
		}
		for _, r := range *rules {
			if !seen[r.RulesetID] {
				seen[r.RulesetID] = true
				out = append(out, fmt.Sprintf("ruleset %d の規則が、作る前の %s に効いています", r.RulesetID, branch))
			}
		}
		if len(*rules) < perPage {
			return out, nil
		}
	}
}

// checkUnmoved は、書く直前に、デフォルトブランチとその先頭、ブランチが無いこと、承認者、plan の environment を
// 読み直します。変わっていれば errMoved —— 確かめていない commit へ差し替えない。
func checkUnmoved(ctx context.Context, c githubClient, repo string, a ghactions.API, want desired, src createSource) error {
	p, err := environmentProblems(ctx, c, repo, want)
	if err != nil {
		return err
	}
	if len(p) > 0 {
		return xerrors.Wrapf(errMoved, "%s", strings.Join(p, "; "))
	}
	present, err := branchPresent(a, want.BringingUp.Branch)
	if err != nil {
		return err
	}
	if present {
		return xerrors.Wrapf(errMoved, "ブランチ %s が作られました", want.BringingUp.Branch)
	}
	now, err := readCreateSource(a)
	if err != nil {
		return err
	}
	if now != src {
		return xerrors.Wrapf(errMoved, "デフォルトブランチの先頭が %s の %s から %s の %s へ変わりました", src.line, src.sha, now.line, now.sha)
	}
	return nil
}
