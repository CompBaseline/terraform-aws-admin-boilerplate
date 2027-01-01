package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/closedloop"
	"scripts/lib/xerrors"
)

const draftMarker = "<!-- closed-loop-integration:v1 "

var errDraft = xerrors.New("統合案の入力または送出先を確認できません")

type draftFeedback struct {
	Number int      `json:"number"`
	Body   string   `json:"body"`
	Labels []string `json:"categories"`
}

type draftIssue struct {
	Number                          int
	Body, State, Title, Association string
	Author, AuthorType              string
	Labels                          []string
}

func draftSources(run runFunc, repo string) ([]draftFeedback, map[int]bool, error) {
	data, err := readDraftIssues(run, repo)
	if err != nil {
		return nil, nil, err
	}
	return parseDraftSources(data)
}

func readDraftIssues(run runFunc, repo string) ([]byte, error) {
	visibility, err := run(nil, "gh", "repo", "view", ghRepo(repo), "--json", "visibility", "--jq", ".visibility")
	if err != nil || strings.TrimSpace(string(visibility)) != "PUBLIC" {
		return nil, errDraft
	}
	path := "repos/" + repo + "/issues?state=all&per_page=100"
	data, err := run(nil, "gh", "api", ghHostFlag, ghHost, "--paginate", path,
		"--jq", ".[] | select(.pull_request == null) | {number, body, state, title, association: .author_association, author: .user.login, authorType: .user.type, labels: [.labels[].name]}")
	if err != nil {
		return nil, errDraft
	}
	return data, nil
}

func parseDraftSources(data []byte) ([]draftFeedback, map[int]bool, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	sources := make([]draftFeedback, 0)
	used := map[int]bool{}
	for {
		var item draftIssue
		if err := dec.Decode(&item); err == io.EOF {
			break
		} else if err != nil || item.Number < 1 {
			return nil, nil, errDraft
		}
		trusted := trustedDraftAuthor(item)
		markDraftReferences(item, trusted, used)
		if _, _, err := inspectProposal(item, used); err != nil {
			return nil, nil, err
		}
		if trusted {
			if source, ok := candidateFinding(item); ok {
				sources = append(sources, source)
			}
		}
	}
	sources = slices.DeleteFunc(sources, func(s draftFeedback) bool { return used[s.Number] })
	if len(sources) > 25 {
		sources = sources[:25]
	}
	return sources, used, nil
}

func trustedDraftAuthor(item draftIssue) bool {
	return slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, item.Association)
}

func markDraftReferences(item draftIssue, trusted bool, used map[int]bool) {
	if !trusted && (item.AuthorType != "Bot" || item.Author != "github-actions[bot]") {
		return
	}
	first, _, _ := strings.Cut(item.Body, "\n")
	token, marked := strings.CutPrefix(strings.TrimRight(first, "\r"), draftMarker)
	token, complete := strings.CutSuffix(token, " -->")
	if !marked || !complete {
		return
	}
	for _, part := range strings.Split(token, ",") {
		if n, err := strconv.Atoi(part); err == nil && n > 0 {
			used[n] = true
		}
	}
}

func candidateFinding(item draftIssue) (draftFeedback, bool) {
	if item.State != "open" || !slices.Contains(item.Labels, closedloop.BaseLabel) || len(item.Body) > 8192 {
		return draftFeedback{}, false
	}
	body := strings.ReplaceAll(item.Body, "\r\n", "\n")
	facts, finding, ok := strings.Cut(body, "\n"+fence+"\n")
	if !ok || validate(item.Title, facts+"\n"+fence+"\n") != nil {
		return draftFeedback{}, false
	}
	source := draftFeedback{Number: item.Number, Body: finding}
	for _, label := range item.Labels {
		if !strings.HasPrefix(label, "feedback/") {
			continue
		}
		note := "kind: " + strings.TrimPrefix(label, "feedback/") + "\n" + finding
		if _, checked := workerFinding(note, item.Labels); checked == finding {
			source.Labels = append(source.Labels, label)
		}
	}
	return source, len(source.Labels) != 0
}

func integrationDrafts(action, proposal string, run runFunc, out io.Writer) error {
	repo, err := originRepo(run)
	if err != nil {
		return err
	}
	sources, used, err := draftSources(run, repo)
	if err != nil {
		return err
	}
	if action == "draft-prompt" {
		if len(sources) == 0 {
			return nil
		}
		return json.NewEncoder(out).Encode(sources)
	}

	groups, err := parseDraftGroups(proposal, sources, used)
	if err != nil {
		return err
	}
	for _, group := range groups {
		if slices.ContainsFunc(group, func(n int) bool { return used[n] }) {
			continue
		}
		number, err := createIntegrationDraft(run, repo, group)
		if err != nil {
			return err
		}
		for _, n := range group {
			used[n] = true
		}
		fmt.Fprintf(out, "統合案 #%d を作成しました。\n", number)
	}
	return nil
}

func parseDraftGroups(proposal string, sources []draftFeedback, used map[int]bool) ([][]int, error) {
	var input struct {
		Groups [][]int `json:"groups"`
	}
	dec := json.NewDecoder(strings.NewReader(proposal))
	dec.DisallowUnknownFields()
	if len(proposal) > 4096 || dec.Decode(&input) != nil || input.Groups == nil || len(input.Groups) > 10 ||
		dec.Decode(new(any)) != io.EOF {
		return nil, errDraft
	}
	eligible := make(map[int][]string, len(sources))
	for _, source := range sources {
		eligible[source.Number] = source.Labels
	}
	for _, group := range input.Groups {
		if !validDraftGroup(group, eligible, used) {
			return nil, errDraft
		}
	}
	return input.Groups, nil
}

func validDraftGroup(group []int, eligible map[int][]string, used map[int]bool) bool {
	if len(group) < 2 || len(group) > 10 {
		return false
	}
	seen := map[int]bool{}
	common := slices.Clone(eligible[group[0]])
	for _, n := range group {
		if seen[n] || (len(eligible[n]) == 0 && !used[n]) {
			return false
		}
		seen[n] = true
		common = slices.DeleteFunc(common, func(label string) bool { return !slices.Contains(eligible[n], label) })
	}
	return len(common) != 0 || slices.ContainsFunc(group, func(n int) bool { return used[n] })
}

func createIntegrationDraft(run runFunc, repo string, group []int) (int, error) {
	slices.Sort(group)
	display := make([]string, len(group))
	ids := make([]string, len(group))
	for i, n := range group {
		ids[i] = strconv.Itoa(n)
		display[i] = "- #" + ids[i]
	}
	body := draftMarker + strings.Join(ids, ",") + " -->\n\n## 統合候補\n\n" + strings.Join(display, "\n") +
		"\n\n共通する課題と修正の範囲を確認し、統合するかを判断してください。\n"
	created, err := run([]byte(body), "gh", "issue", "create", "--repo", ghRepo(repo),
		"--title", "[feedback integration] #"+ids[0]+" ほか", "--body-file", "-")
	if err != nil {
		return 0, errDraft
	}
	number, err := issueNumber(repo, strings.TrimSpace(string(created)))
	if err != nil {
		return 0, errDraft
	}
	return number, nil
}
