// Package main は、boilerplate を自分のリポジトリとして初期化する際の
// git / gh 操作を担うツール。
//
//	preflight            環境変数（DRY_RUN と、宛先を上書きするもの）を確かめる
//	ready                手元と origin が、初期化を進められる状態かを確かめる
//	target               origin が指すリポジトリの owner/name を出す
//	bootstrap            宛先を固定し、最初のリリース線を push してデフォルトブランチにし、元の線を消す
//	release-notes        派生元のリリースノートを消して commit し、線へ push する
//	detach-upstream      remote の upstream を外す
//	reset-tags           タグをすべて消し、初期タグを打つ
//	prune-release-notes  v0.0.0.md と README.md を残して、リリースノートを削除する（git は触らない）
//
// 順は make setup-repo が持つ（ADR-0702 決定24）。bootstrap・release-notes・reset-tags は、始めに git の側の前提を自分で確かめる。
// GitHub の設定は、デフォルトブランチ（bootstrap が、元の線を消す前に読む）と線の ruleset（reset-tags が読む）のほかは repo-settings の
// setup-ready と setup-settled が確かめるので、この道具を直に打つと確かめられない。
//
// 初期のデフォルトブランチ（最初のリリース線）と、初期化前に居たら消す線は、分岐のパターンの宣言
// （`.github/settings/branches.json`、ADR-0603 決定1）を直下から読む。デプロイブランチは作らない —— どれも env を持ち
// （ADR-0603 決定36。持たないものがある宣言は、書き込みの前に落とす）、そこへの merge が apply を起動するので、
// make setup-deploy-branch-create が作る。
//
// 取り消しの効かない操作（タグの一括削除 / デフォルトブランチの移動）を含むため make のレシピにしない。理由は scripts/README.md の
// repo-setup 行。
//
// git / gh はホストの認証情報を使うため、ツールランナーではなくホストで実行する。
package main

import (
	"context"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"scripts/lib/branchdecl"
	"scripts/lib/bringup"
	"scripts/lib/reporoot"
	"scripts/lib/xerrors"
)

const (
	// initialTag は、初期化後に唯一残るタグ。
	initialTag        = "v0.0.0"
	releaseNoteDir    = ".github/release"
	releaseNoteReadme = "README.md"
	// noFollowTags は、push.followTags の設定が在っても、名指した ref だけを push させる。
	noFollowTags = "--no-follow-tags"
	// commandTimeout は、commit と push が起動する hook の時間を含む。
	commandTimeout = 10 * time.Minute
)

// initialLine は、初期化後のデフォルトブランチのリリース線の版。initialTag の次の minor。
var initialLine = func() branchdecl.Version {
	v, _ := branchdecl.ParseVersion(initialTag)

	return branchdecl.Version{Major: v.Major, Minor: v.Minor + 1}
}()

var (
	errUsage             = xerrors.New("❌ usage: repo-setup <preflight|ready|target|bootstrap|release-notes|detach-upstream|reset-tags|prune-release-notes>")
	errUnknownSubcommand = xerrors.New("❌ unknown subcommand")
	errDefaultNotMoved   = xerrors.New("❌ デフォルトブランチが線へ変わっていません。元の線は消していません")
	errObsoleteMoved     = xerrors.New("❌ 消す元の線が、確かめた後に進みました。中身を取り込むか決めてから打ち直してください")
	errNoReleaseLine     = xerrors.New("❌ 宣言にリリース線の接頭辞がありません")
	errDryRun            = xerrors.New("❌ setup-repo は DRY_RUN 未対応です（ローカル/リモートを破壊的に変更します）。DRY_RUN を外して実行してください。")
	errTargetOverridden  = xerrors.New("が環境にあると、gh と make の宛先が origin に固定されません。外してから実行してください（例: env -u GH_REPO -u REPO_SETTINGS_REPO -u GITHUB_REPOSITORY make setup-repo）")
)

type setup struct {
	// base は、初期化後のデフォルトブランチ（最初のリリース線）。初期化で作る。
	base string
	decl branchdecl.Branches
	// bringingUp は、environment の宣言が名指す立ち上げ中の env。無ければ空。
	bringingUp string
}

func setupFromDecl(decl branchdecl.Branches) (setup, error) {
	line, ok := decl.LineName(branchdecl.RoleRelease, initialLine)
	if !ok {
		return setup{}, errNoReleaseLine
	}

	return setup{base: line, decl: decl}, nil
}

type step struct {
	name string
	args []string
}

// runner は、手順を実際に走らせる実行層。テストが差し替える継ぎ目（scripts/README.md の Test Strategy）。
type runner struct {
	run        func(s step) error
	output     func(name string, args ...string) (string, error)
	tryBranch  func(branch, sha string) error
	viewRemote func(remote string) (string, error)
	getenv     func(key string) string
	stdout     io.Writer
}

func main() {
	log.SetFlags(0)

	if err := start(hostRunner(), os.Args[1:], os.Getwd, reporoot.Toplevel); err != nil {
		log.Fatalf("%v", err)
	}
}

// start は、作業ディレクトリがリポジトリの直下であることを確かめ、分岐のパターンの宣言を直下から読んでから
// execute を呼びます。手順はリリースノートを直下からの相対パスで読む。宣言を読めないか初期化の対象を
// 決められなければ、手順を1つも実行しない。
func start(r runner, args []string, getwd, toplevel func() (string, error)) error {
	if err := reporoot.Require(getwd, toplevel); err != nil {
		return err
	}

	root, err := getwd()
	if err != nil {
		return xerrors.Wrap(err, "作業ディレクトリの取得")
	}

	decl, err := branchdecl.Read(filepath.Join(root, branchdecl.File))
	if err != nil {
		return err
	}

	if err := decl.RequireEnv(); err != nil {
		return err
	}

	s, err := setupFromDecl(decl)
	if err != nil {
		return err
	}

	src, err := os.ReadFile(filepath.Join(root, bringup.File)) //nolint:gosec // リポジトリの直下からの固定の位置
	if err != nil {
		return xerrors.Wrap(err, "environment の宣言の読み取り")
	}

	if s.bringingUp, err = bringup.NamedEnv(src); err != nil {
		return xerrors.Wrap(err, bringup.File)
	}

	return execute(r, s, args)
}

func execute(r runner, s setup, args []string) error {
	if len(args) != 1 {
		return errUsage
	}

	switch args[0] {
	case "preflight":
		return runPreflight(r.getenv)
	case "ready":
		return runReady(r, s)
	case "target":
		return runTarget(r)
	case "prune-release-notes":
		return runPruneReleaseNotes()
	}

	write, ok := map[string]func() error{
		"bootstrap":       func() error { return runBootstrap(r, s) },
		"release-notes":   func() error { return runReleaseNotes(r, s) },
		"detach-upstream": func() error { return removeUpstream(r) },
		"reset-tags":      func() error { return runResetTags(r, s) },
	}[args[0]]
	if !ok {
		return errUnknownSubcommand
	}

	if err := runPreflight(r.getenv); err != nil {
		return err
	}

	return write()
}

func (s step) String() string { return s.name + " " + strings.Join(s.args, " ") }

func parseLines(out string) []string {
	lines := make([]string, 0)

	for line := range strings.SplitSeq(out, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			lines = append(lines, t)
		}
	}

	return lines
}

func defaultBranchStep(repo, base string) step {
	return step{name: "gh", args: []string{"api", "--hostname", githubHost, "-X", "PATCH", "repos/" + repo, "-f", "default_branch=" + base}}
}

// README.md を残すのは、置き場ごと消えると、そこを名指すスキルの参照の検査（skill-lint）が落ちるため。
func releaseNotesToDelete(entries []string) []string {
	keep := []string{initialTag + ".md", releaseNoteReadme}
	targets := make([]string, 0, len(entries))

	for _, e := range entries {
		if !slices.Contains(keep, e) {
			targets = append(targets, e)
		}
	}

	return targets
}

// targetOverrides は、gh repo set-default による宛先の固定を迂回する変数。GH_REPO は gh が読み、
// REPO_SETTINGS_REPO と GITHUB_REPOSITORY は repo-settings.mk が gh より先に読む（make の引数で渡した値も
// レシピの環境に入る）。
var targetOverrides = []string{"GH_REPO", "REPO_SETTINGS_REPO", "GITHUB_REPOSITORY"}

func runPreflight(getenv func(string) string) error {
	log.Printf("🔧 設定を確認中...")

	// make の DRY_RUN は、コマンドラインで与えてもレシピの環境に入る。
	if getenv("DRY_RUN") != "" {
		return errDryRun
	}

	for _, key := range targetOverrides {
		if getenv(key) != "" {
			return xerrors.Wrap(errTargetOverridden, "❌ "+key)
		}
	}

	return nil
}

// runBootstrap は、[runReady] と宛先の確かめが通ったときだけ、線を push し、デフォルトブランチを線へ移します。
func runBootstrap(r runner, s setup) error {
	if err := runReady(r, s); err != nil {
		return err
	}

	if _, err := resolveTarget(r); err != nil {
		return err
	}

	// この後のすべての gh（make の連鎖の後段を含む）の宛先を origin に固定する。理由は scripts/README.md の repo-setup 行。
	if err := r.run(pinTargetStep()); err != nil {
		return err
	}

	if err := pushLine(r, s.base); err != nil {
		return err
	}

	return moveDefaultBranch(r, s)
}

// deleteRefStep は、origin の ref を、確かめた object sha のままのときだけ消す手順です。確かめた後に動いていれば、origin が拒む。
func deleteRefStep(ref, sha string) step {
	return step{name: "git", args: []string{"push", noFollowTags, "--force-with-lease=" + ref + ":" + sha, "origin", ":" + ref}}
}

func pinTargetStep() step {
	return step{name: "gh", args: []string{"repo", "set-default", "origin"}}
}

// resetTags は、手元に在るタグを origin と手元から消し、初期タグを HEAD に打って push します。origin の削除を先にするので、途中で
// 落ちても、手元の一覧が残りの記録になる。前の回が HEAD に打って push できなかった初期タグは、消さずに push する。
func resetTags(r runner) error {
	log.Printf("🔧 タグの初期化を開始します...")

	origin, err := originRefs(r)
	if err != nil {
		return err
	}

	out, err := r.output("git", "tag")
	if err != nil {
		return err
	}

	tagged := false

	for _, tag := range parseLines(out) {
		if tag == initialTag && commitOf(r, tagsPrefix+tag) == commitOf(r, "HEAD") {
			tagged = true

			continue
		}

		if err := deleteTag(r, origin, tag); err != nil {
			return err
		}
	}

	if !tagged {
		if err := r.run(step{name: "git", args: []string{"tag", "-a", initialTag, "-m", "Initial boilerplate tag"}}); err != nil {
			return err
		}
	}

	if err := r.run(step{name: "git", args: []string{"push", noFollowTags, "origin", tagsPrefix + initialTag}}); err != nil {
		return err
	}

	log.Printf("✅ 古いタグを削除し、%s を打ちました。", initialTag)

	return nil
}

// deleteTag は、タグ tag を、origin に在れば origin から消し、その後に手元から消します。
func deleteTag(r runner, origin refs, tag string) error {
	if sha, ok := origin.objects[tagsPrefix+tag]; ok {
		if err := r.run(deleteRefStep(tagsPrefix+tag, sha)); err != nil {
			return err
		}
	}

	return r.run(step{name: "git", args: []string{"tag", "-d", tag}})
}

// pushLine は、線 line を、無ければ HEAD から作って push します。
func pushLine(r runner, line string) error {
	if commitOf(r, headsPrefix+line) == "" {
		if err := r.run(step{name: "git", args: []string{"branch", line}}); err != nil {
			return err
		}
	}

	if err := r.run(step{name: "git", args: []string{"push", noFollowTags, "origin", headsPrefix + line}}); err != nil {
		return err
	}

	log.Printf("✅ %s を push しました。", line)

	return nil
}

// moveDefaultBranch は、デフォルトブランチを線へ移し、線へ switch し、初期化前に居たブランチが宣言の線なら消します。origin の側は
// switch の前に消す —— switch の後に落ちると、打ち直しから元の線の名前が分からなくなる。
func moveDefaultBranch(r runner, s setup) error {
	log.Printf("🔧 デフォルトブランチの設定を開始します...")

	repo, err := r.output("gh", "repo", "view", "--json", "name,owner", "-q", `.owner.login + "/" + .name`)
	if err != nil {
		return err
	}

	repo = strings.TrimSpace(repo)

	if err := r.run(defaultBranchStep(repo, s.base)); err != nil {
		return err
	}

	if err := r.run(step{name: "git", args: []string{"fetch", "--prune"}}); err != nil {
		return err
	}

	current, err := r.output("git", "branch", "--show-current")
	if err != nil {
		return err
	}

	original := strings.TrimSpace(current)
	obsolete := original != s.base && s.decl.IsLine(original)

	if obsolete {
		if err := deleteObsolete(r, repo, original, s.base); err != nil {
			return err
		}
	}

	if err := r.run(step{name: "git", args: []string{"switch", s.base}}); err != nil {
		return err
	}

	if obsolete {
		if err := r.run(step{name: "git", args: []string{"branch", "-D", original}}); err != nil {
			return err
		}
	}

	log.Printf("✅ デフォルトブランチを %s に設定しました。", s.base)

	return nil
}

func runPruneReleaseNotes() error {
	log.Printf("🔧 リリースノートの初期化を開始します...")

	entries, err := os.ReadDir(releaseNoteDir)
	if err != nil {
		if os.IsNotExist(err) {
			log.Printf("🟡 %s ディレクトリが存在しないためスキップします。", releaseNoteDir)

			return nil
		}

		return xerrors.Wrap(err, "failed to read "+releaseNoteDir)
	}

	names := make([]string, 0, len(entries))

	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}

	for _, name := range releaseNotesToDelete(names) {
		if err := os.Remove(filepath.Join(releaseNoteDir, name)); err != nil {
			return xerrors.Wrap(err, "failed to remove "+name)
		}
	}

	log.Printf("🧹 %s.md と %s を残して、リリースノートを削除しました。", initialTag, releaseNoteReadme)
	log.Printf("✅ リリースノートの初期化を終了します。")

	return nil
}

// deleteObsolete は、デフォルトブランチが線 line に変わったことを読み直し、origin の元の線 original が line の履歴に在ることを確かめて
// から、それを origin から消します。origin に無ければ何もしない。
func deleteObsolete(r runner, repo, original, line string) error {
	moved, err := r.output("gh", "api", "--hostname", githubHost, "repos/"+repo, "-q", ".default_branch")
	if err != nil {
		return err
	}

	if got := strings.TrimSpace(moved); got != line {
		return xerrors.Wrapf(errDefaultNotMoved, "%q", got)
	}

	origin, err := originRefs(r)
	if err != nil {
		return err
	}

	sha, ok := origin.heads[original]
	if !ok {
		return nil
	}

	if !contained(r, sha, headsPrefix+line) {
		return xerrors.Wrapf(errObsoleteMoved, "%s（%s）", original, sha)
	}

	return r.run(deleteRefStep(headsPrefix+original, sha))
}

// runCommitReleaseNotes は、リリースノートの置き場に変更が在れば commit し、origin の線の先頭が HEAD でなければ push します。
func runCommitReleaseNotes(r runner, s setup) error {
	out, err := r.output("git", "status", "--porcelain", "-z", "--untracked-files=normal", "--", releaseNoteDir)
	if err != nil {
		return err
	}

	if out != "" {
		for _, args := range [][]string{
			{"add", "-A", "--", releaseNoteDir},
			{"commit", "-m", "Chore: 派生元のリリースノートを消す", "--", releaseNoteDir},
		} {
			if err := r.run(step{name: "git", args: args}); err != nil {
				return err
			}
		}
	}

	origin, err := originRefs(r)
	if err != nil {
		return err
	}

	if origin.heads[s.base] == commitOf(r, "HEAD") {
		log.Printf("🟡 %s は既に push されています。", s.base)

		return nil
	}

	return pushLine(r, s.base)
}

func hostRunner() runner {
	return runner{run: run, output: output, tryBranch: tryBranch, viewRemote: viewRemote, getenv: os.Getenv, stdout: os.Stdout}
}

func run(s step) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, s.name, s.args...) //nolint:gosec // 引数は本ファイル内で組み立てた固定手順
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return xerrors.Wrap(err, "failed: "+s.String())
	}

	return nil
}

func output(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, name, args...).Output() //nolint:gosec // 引数は本ファイル内の固定値
	if err != nil {
		return "", xerrors.Wrap(err, "failed: "+name+" "+strings.Join(args, " "))
	}

	return string(out), nil
}
