// Package main は、同じリポジトリの Pull Request と Issue を Development 欄で紐付ける。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"scripts/lib/xerrors"
)

const linkIssue = `mutation($issue: ID!, $pr: ID!) { addCloseIssueReferences(input: {issueId: $issue, pullRequestIds: [$pr]}) { issue { id } } }`

const prQuery = `query($owner: String!, $repo: String!, $number: Int!) { repository(owner: $owner, name: $repo) { pullRequest(number: $number) { id url closingIssuesReferences(first: 10) { nodes { url } } } } }`
const issueQuery = `query($owner: String!, $repo: String!, $number: Int!) { repository(owner: $owner, name: $repo) { issue(number: $number) { id url } } }`

var githubOrigin = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)$`)

type reference struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

type pullRequest struct {
	reference
	ClosingIssues struct {
		Nodes []reference `json:"nodes"`
	} `json:"closingIssuesReferences"`
}

type invoke func(input []byte, step string) ([]byte, error)

func main() {
	if err := run(os.Args[1:], os.Stdout, call); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func call(input []byte, step string) ([]byte, error) {
	ctx := context.Background()
	var cmd *exec.Cmd
	switch step {
	case "origin":
		cmd = exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	case "pr", "issue", "link":
		cmd = exec.CommandContext(ctx, "gh", "api", "graphql", "--hostname", "github.com", "--input", "-")
	default:
		return nil, xerrors.New("pr-issue-link: 未定義の操作")
	}
	cmd.Stdin, cmd.Stderr = bytes.NewReader(input), os.Stderr
	return cmd.Output()
}

func run(args []string, out io.Writer, invoke invoke) error {
	if len(args) != 2 || !positiveNumber(args[0]) || !positiveNumber(args[1]) {
		return xerrors.New("pr-issue-link: 正の整数の PR 番号と Issue 番号が必要です")
	}
	origin, err := invoke(nil, "origin")
	if err != nil {
		return xerrors.Wrap(err, "origin を読めません")
	}
	match := githubOrigin.FindStringSubmatch(strings.TrimSuffix(strings.TrimSpace(string(origin)), ".git"))
	if match == nil {
		return xerrors.New("origin に github.com のリポジトリを指定してください")
	}
	repo := match[1]
	pr, err := readPR(invoke, repo, args[0])
	if err != nil {
		return err
	}
	issue, err := readIssue(invoke, repo, args[1])
	if err != nil {
		return err
	}
	if err := ensureLink(invoke, repo, args[0], pr, issue); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s → %s\n", pr.URL, issue.URL)
	return err
}

func ensureLink(invoke invoke, repo, number string, pr pullRequest, issue reference) error {
	if linked(pr, issue) {
		return nil
	}
	if len(pr.ClosingIssues.Nodes) >= 10 {
		return xerrors.New("PR の Development 欄は上限の10件に達しています")
	}
	if err := addLink(invoke, pr.ID, issue.ID); err != nil {
		return err
	}
	updated, err := readPR(invoke, repo, number)
	if err != nil {
		return err
	}
	if !linked(updated, issue) {
		return xerrors.New("Development 欄の紐付けを照合できません")
	}
	return nil
}

func positiveNumber(s string) bool {
	n, err := strconv.ParseUint(s, 10, 31)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == s
}

func readPR(invoke invoke, repo, number string) (pullRequest, error) {
	var response struct {
		Data struct {
			Repository struct {
				PR pullRequest `json:"pullRequest"`
			}
		}
	}
	data, err := readReference(invoke, "pr", prQuery, repo, number)
	if err != nil {
		return pullRequest{}, xerrors.Wrap(err, "PR を読めません")
	}
	if json.Unmarshal(data, &response) != nil {
		return pullRequest{}, xerrors.New("PR の応答を解釈できません")
	}
	pr := response.Data.Repository.PR
	if pr.ID == "" || pr.URL == "" || pr.ClosingIssues.Nodes == nil {
		return pullRequest{}, xerrors.New("PR または紐付けの一覧を取得できません")
	}
	return pr, nil
}

func readIssue(invoke invoke, repo, number string) (reference, error) {
	var response struct {
		Data struct {
			Repository struct {
				Issue reference
			}
		}
	}
	data, err := readReference(invoke, "issue", issueQuery, repo, number)
	if err != nil {
		return reference{}, xerrors.Wrap(err, "Issue を読めません")
	}
	if json.Unmarshal(data, &response) != nil {
		return reference{}, xerrors.New("Issue の応答を解釈できません")
	}
	issue := response.Data.Repository.Issue
	if issue.ID == "" || issue.URL == "" {
		return reference{}, xerrors.New("Issue を取得できません")
	}
	return issue, nil
}

func readReference(invoke invoke, step, query, repo, number string) ([]byte, error) {
	owner, name, _ := strings.Cut(repo, "/")
	payload, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": map[string]any{"owner": owner, "repo": name, "number": json.Number(number)},
	})
	if err != nil {
		return nil, err
	}
	return invoke(payload, step)
}

func linked(pr pullRequest, issue reference) bool {
	for _, ref := range pr.ClosingIssues.Nodes {
		if ref.URL == issue.URL {
			return true
		}
	}
	return false
}

func addLink(invoke invoke, prID, issueID string) error {
	payload, err := json.Marshal(map[string]any{
		"query":     linkIssue,
		"variables": map[string]string{"pr": prID, "issue": issueID},
	})
	if err != nil {
		return err
	}
	_, err = invoke(payload, "link")
	if err != nil {
		return xerrors.Wrap(err, "Development 欄を更新できません")
	}
	return nil
}
