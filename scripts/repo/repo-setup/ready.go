package main

import (
	"context"
	"log"
	"net/url"
	"os/exec"
	"path"
	"slices"
	"strings"

	"scripts/lib/bringup"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

const (
	githubHost  = "github.com"
	headsPrefix = "refs/heads/"
	tagsPrefix  = "refs/tags/"
	peeled      = "^{}"
	// statusHead は、`git status --porcelain` の1件の、パスの前の長さ（状態の2文字と空白）。
	statusHead = 3
)

var (
	errNotReady   = xerrors.New("❌ 初期化を進められません。この段では、ブランチ・タグ・設定を何も変えていません")
	errOriginRefs = xerrors.New("❌ origin のブランチとタグの一覧に、読めない行が在ります")
	errWorktrees  = xerrors.New("❌ worktree の一覧を読めません")
	errTargetHost = xerrors.New("❌ origin が指すリポジトリを github.com のものとして解決できません")
)

// refs は、origin のブランチとタグの名前から commit を引く表。注釈付きのタグは、指す commit を持つ。objects は、ref の完全な名前から、
// それが直に指す object を引く表。
type refs struct{ heads, tags, objects map[string]string }

// originRefs は、origin のブランチとタグを、手元の ref へ書かずに読みます。1行でも形が違うか、同じ ref が2回現れれば errOriginRefs。
func originRefs(r runner) (refs, error) {
	out, err := r.output("git", "ls-remote", "--heads", "--tags", "origin")
	if err != nil {
		return refs{}, err
	}

	got := refs{heads: map[string]string{}, tags: map[string]string{}, objects: map[string]string{}}

	for _, line := range parseLines(out) {
		sha, name, _ := strings.Cut(line, "\t")
		head, isHead := strings.CutPrefix(name, headsPrefix)
		tag, isTag := strings.CutPrefix(name, tagsPrefix)

		if _, seen := got.objects[name]; sha == "" || seen || (!isHead && !isTag) || name == headsPrefix || name == tagsPrefix || strings.Contains(name, "\t") {
			return refs{}, xerrors.Wrapf(errOriginRefs, "%q", line)
		}

		got.objects[name] = sha

		if isHead {
			got.heads[head] = sha

			continue
		}

		tag, isPeeled := strings.CutSuffix(tag, peeled)
		if _, seen := got.tags[tag]; !seen || isPeeled {
			got.tags[tag] = sha
		}
	}

	return got, nil
}

// commitOf は、手元の ref の指す commit を返します。commit を指さない ref なら、それが指す object。無ければ空。
func commitOf(r runner, ref string) string {
	for _, rev := range []string{ref + "^{commit}", ref} {
		if out, err := r.output("git", "rev-parse", "--verify", "--quiet", rev); err == nil {
			return strings.TrimSpace(out)
		}
	}

	return ""
}

// startingTreeProblems は、environment の宣言が、立ち上げ中の env を名指していないことを返します。
func startingTreeProblems(s setup) []string {
	if s.bringingUp != "" {
		return nil
	}

	return []string{bringup.File + " が、立ち上げ中の env を名指していません。make setup-starting-tree で開始の木を作り、commit を先に打ってください"}
}

// runReady は、手元と origin が、初期化を始められるか、途中で落ちた回を続けられる状態かを確かめます。進められない理由を全部出して
// errNotReady。どの場合も、手元と origin のブランチ・タグ・設定を変えない。
func runReady(r runner, s setup) error {
	head := commitOf(r, "HEAD")
	if head == "" {
		return xerrors.Wrap(errNotReady, "HEAD の commit がありません")
	}

	origin, err := originRefs(r)
	if err != nil {
		return err
	}

	current, err := r.output("git", "branch", "--show-current")
	if err != nil {
		return err
	}

	current = strings.TrimSpace(current)

	var found []string

	for _, read := range []func() ([]string, error){
		func() ([]string, error) { return startingTreeProblems(s), nil },
		func() ([]string, error) { return treeProblems(r) },
		func() ([]string, error) { return localLineProblems(r, s.base, head), nil },
		func() ([]string, error) { return worktreeProblems(r, s.base, current) },
		func() ([]string, error) { return originProblems(r, s, origin, current, head), nil },
		func() ([]string, error) { return tagProblems(r, origin, head), nil },
	} {
		problems, err := read()
		if err != nil {
			return err
		}

		found = append(found, problems...)
	}

	for _, f := range found {
		log.Printf("❌ %s", f)
	}

	if len(found) > 0 {
		return xerrors.Wrapf(errNotReady, "%d 件", len(found))
	}

	log.Printf("✅ 手元と origin は、初期化を進められる状態です")

	return nil
}

// treeProblems は、commit していない変更を返します。[runPruneReleaseNotes] が消すノートの削除だけは、途中で落ちた回の残りなので返さない。
func treeProblems(r runner) ([]string, error) {
	out, err := r.output("git", "status", "--porcelain", "-z", "--untracked-files=normal")
	if err != nil {
		return nil, err
	}

	var changed []string

	for rec := range strings.SplitSeq(out, "\x00") {
		if rec != "" && !isPrunedNote(rec) {
			changed = append(changed, rec)
		}
	}

	if len(changed) == 0 {
		return nil, nil
	}

	return []string{"commit していない変更が在ります。開始の木の commit を先に打ってください: " + strings.Join(changed, ", ")}, nil
}

func isPrunedNote(rec string) bool {
	if len(rec) <= statusHead || (rec[:statusHead] != " D " && rec[:statusHead] != "D  ") {
		return false
	}

	dir, name := path.Split(rec[statusHead:])

	return dir == releaseNoteDir+"/" && len(releaseNotesToDelete([]string{name})) > 0
}

// localLineProblems は、手元の線 line が HEAD と違う commit を指すか、その名前で作れないことを返します。
func localLineProblems(r runner, line, head string) []string {
	switch sha := commitOf(r, headsPrefix+line); sha {
	case head:
		return nil
	case "":
	default:
		return []string{"手元のブランチ " + line + "（" + sha + "）が、HEAD（" + head + "）と違います。HEAD から作った線ではないので、名前を変えるか消すかを決めてください"}
	}

	if err := r.tryBranch(line, head); err != nil {
		return []string{"手元にブランチ " + line + " を作れません（名前の衝突か、壊れた ref）: " + err.Error()}
	}

	return nil
}

// worktreeProblems は、線 line を開いている、ほかの worktree を返します。current は、ここで開いているブランチ。一覧に worktree が
// 1つも無ければ errWorktrees（ここ自身が必ず現れる）。
func worktreeProblems(r runner, line, current string) ([]string, error) {
	if line == current {
		return nil, nil
	}

	out, err := r.output("git", "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}

	var found []string

	dir := ""

	for _, l := range parseLines(out) {
		if p, ok := strings.CutPrefix(l, "worktree "); ok {
			dir = p
		}

		if l == "branch "+headsPrefix+line {
			found = append(found, "別の worktree "+dir+" が "+line+" を開いています")
		}
	}

	if dir == "" {
		return nil, errWorktrees
	}

	return found, nil
}

// contained は、commit sha が head の履歴に在るかを返します。手元に無い commit は、在らないと数える。
func contained(r runner, sha, head string) bool {
	_, err := r.output("git", "merge-base", "--is-ancestor", sha, head)

	return err == nil
}

// originProblems は、origin にブランチが1つも無い、origin の線が HEAD の祖先でない、線の名前が衝突する、初期化が消す元の線が HEAD に無い commit を持つ、のどれかを
// 返します。
func originProblems(r runner, s setup, origin refs, current, head string) []string {
	if len(origin.heads) == 0 {
		return []string{"origin にブランチが在りません"}
	}

	var found []string

	if sha, ok := origin.heads[s.base]; ok && !contained(r, sha, head) {
		found = append(found, "origin のブランチ "+s.base+"（"+sha+"）が、HEAD の履歴に在りません")
	}

	for name := range origin.heads {
		if strings.HasPrefix(name, s.base+"/") || strings.HasPrefix(s.base, name+"/") {
			found = append(found, "origin のブランチ "+name+" の名前が、"+s.base+" と衝突します")
		}
	}

	if sha, ok := origin.heads[current]; ok && current != s.base && s.decl.IsLine(current) && !contained(r, sha, head) {
		found = append(found, "初期化が消す origin のブランチ "+current+"（"+sha+"）が、HEAD に無い commit を持っています")
	}

	return found
}

// tagProblems は、origin に初期タグが在るか、手元の初期タグが HEAD の履歴に無いものを指すことを返します。HEAD より古い初期タグは、
// ノートの commit の前に打たれたものなので、[resetTags] が打ち直す。
func tagProblems(r runner, origin refs, head string) []string {
	if sha, ok := origin.tags[initialTag]; ok {
		return []string{"origin にタグ " + initialTag + "（" + sha + "）が在ります。このリポジトリの初期化は済んでいます。Private Vulnerability Reporting だけが残っていれば make setup-vulnerability-reporting-apply を打ってください"}
	}

	if sha := commitOf(r, tagsPrefix+initialTag); sha != "" && !contained(r, sha, head) {
		return []string{"手元のタグ " + initialTag + "（" + sha + "）が、HEAD（" + head + "）の履歴に在りません"}
	}

	return nil
}

// resolveTarget は、origin が指す github.com のリポジトリの owner/name を返します。読み取りと push の URL が別のリポジトリへ解決されれば
// errTargetHost。
func resolveTarget(r runner) (string, error) {
	var remotes []string

	for _, args := range [][]string{{"remote", "get-url", "origin"}, {"remote", "get-url", "--push", "--all", "origin"}} {
		got, err := r.output("git", args...)
		if err != nil {
			return "", err
		}

		remotes = append(remotes, parseLines(got)...)
	}

	slices.Sort(remotes)

	var names []string

	for _, remote := range slices.Compact(remotes) {
		name, err := repositoryOf(r, remote)
		if err != nil {
			return "", err
		}

		names = append(names, name)
	}

	slices.Sort(names)

	if names = slices.Compact(names); len(names) != 1 {
		return "", xerrors.Wrapf(errTargetHost, "読み取りと push の URL が、1つのリポジトリに揃っていません: %s", strings.Join(names, ", "))
	}

	return names[0], nil
}

func repositoryOf(r runner, remote string) (string, error) {
	resolved, err := r.viewRemote(remote)
	if err != nil {
		return "", xerrors.Join(errTargetHost, err)
	}

	u, err := url.Parse(strings.TrimSpace(resolved))
	if err != nil {
		return "", xerrors.Join(errTargetHost, err)
	}

	name := strings.Trim(u.Path, "/")
	if u.Host != githubHost || strings.Count(name, "/") != 1 {
		return "", xerrors.Wrapf(errTargetHost, "解決した相手: %q", strings.TrimSpace(resolved))
	}

	return name, nil
}

// tryBranch は、ブランチ branch を commit sha に作れるかを、作らずに確かめます。
func tryBranch(branch, sha string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader("start\ncreate " + headsPrefix + branch + " " + sha + "\nprepare\nabort\n")

	if out, err := cmd.CombinedOutput(); err != nil {
		return xerrors.Wrap(err, strings.TrimSpace(string(out)))
	}

	return nil
}

// viewRemote は、URL が remote のリポジトリを gh が解決した先の URL を返します。gh は、ほかの remote と、その固定の設定が在ると
// そちらを選びうるので、remote を1つだけ持つ一時のリポジトリで問う。
func viewRemote(remote string) (string, error) {
	dir, cleanup, err := workdir.Temp("", "repo-setup-target-*")
	if err != nil {
		return "", xerrors.Wrap(err, "一時ディレクトリの作成")
	}
	defer cleanup()

	if _, err := output("git", "init", "--quiet", dir); err != nil {
		return "", err
	}

	if _, err := output("git", "-C", dir, "remote", "add", "origin", remote); err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "gh", "repo", "view", "--json", "url", "-q", ".url")
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		return "", xerrors.Wrap(err, "failed: gh repo view")
	}

	return string(out), nil
}
