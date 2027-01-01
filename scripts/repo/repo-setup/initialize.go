package main

import (
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/xerrors"
)

const (
	upstream = "upstream"
	// lineRuleCount は、このリポジトリの ruleset が線に課す検査の規則の数を出す式。組織の ruleset は、線の宣言を当てた証拠にならない。
	lineRuleCount = `[.[] | select(.type == "required_status_checks" and .ruleset_source_type == "Repository")] | length`
)

var (
	errNotOnLine   = xerrors.New("❌ 初期化の線を開いていないか、origin の線の先頭が HEAD と違います。何も変えていません。make setup-repo を始めから打ってください")
	errUnprotected = xerrors.New("❌ 線がまだ ruleset で保護されていないので、初期タグを打ちません。何も変えていません。make setup-repo を始めから打ってください")
)

// runTarget は、origin が指すリポジトリの owner/name を標準出力へ出します。
func runTarget(r runner) error {
	repo, err := resolveTarget(r)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(r.stdout, repo)

	return xerrors.Wrap(err, "宛先の出力")
}

// runReleaseNotes は、初期化の線を開いているときだけ、派生元のリリースノートを消して commit し、線へ push します。
func runReleaseNotes(r runner, s setup) error {
	if err := runReady(r, s); err != nil {
		return err
	}

	if err := onLine(r, s.base); err != nil {
		return err
	}

	if _, err := resolveTarget(r); err != nil {
		return err
	}

	if err := runPruneReleaseNotes(); err != nil {
		return err
	}

	return runCommitReleaseNotes(r, s)
}

// runResetTags は、線の先頭が origin に在り、線の ruleset が効いているときだけ、タグを初期化します。origin の初期タグは済んだ印なので、
// 打った後は、前の段を打ち直せない。
func runResetTags(r runner, s setup) error {
	if err := runReady(r, s); err != nil {
		return err
	}

	if err := onLine(r, s.base); err != nil {
		return err
	}

	origin, err := originRefs(r)
	if err != nil {
		return err
	}

	if head := commitOf(r, "HEAD"); origin.heads[s.base] != head {
		return xerrors.Wrapf(errNotOnLine, "origin の %s は %q、HEAD は %s", s.base, origin.heads[s.base], head)
	}

	repo, err := resolveTarget(r)
	if err != nil {
		return err
	}

	if err := lineProtected(r, repo, s.base); err != nil {
		return err
	}

	return resetTags(r)
}

// onLine は、線 line を開いていなければ errNotOnLine を返します。
func onLine(r runner, line string) error {
	current, err := r.output("git", "branch", "--show-current")
	if err != nil {
		return err
	}

	if got := strings.TrimSpace(current); got != line {
		return xerrors.Wrapf(errNotOnLine, "開いているブランチは %q", got)
	}

	return nil
}

// lineProtected は、このリポジトリの ruleset が線 line に検査を課していなければ errUnprotected を返します。
func lineProtected(r runner, repo, line string) error {
	out, err := r.output("gh", "api", "--hostname", githubHost, "repos/"+repo+"/rules/branches/"+line, "-q", lineRuleCount)
	if err != nil {
		return err
	}

	if n, err := strconv.Atoi(strings.TrimSpace(out)); err != nil || n < 1 {
		return xerrors.Wrapf(errUnprotected, "%s に検査を課す規則の数: %q", line, strings.TrimSpace(out))
	}

	log.Printf("✅ %s は ruleset で保護されています", line)

	return nil
}

func removeUpstream(r runner) error {
	out, err := r.output("git", "remote")
	if err != nil {
		return err
	}

	if !slices.Contains(parseLines(out), upstream) {
		return nil
	}

	return r.run(step{name: "git", args: []string{"remote", "remove", upstream}})
}
