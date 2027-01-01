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

func draftSources(run runFunc, repo string) ([]draftFeedback, map[int]bool, error) {
	visibility, err := run(nil, "gh", "repo", "view", ghRepo(repo), "--json", "visibility", "--jq", ".visibility")
	if err != nil || strings.TrimSpace(string(visibility)) != "PUBLIC" {
		return nil, nil, errDraft
	}
	path := "repos/" + repo + "/issues?state=all&per_page=100"
	data, err := run(nil, "gh", "api", ghHostFlag, ghHost, "--paginate", path,
		"--jq", ".[] | select(.pull_request == null) | {number, body, state, title, association: .author_association, author: .user.login, authorType: .user.type, labels: [.labels[].name]}")
	if err != nil {
		return nil, nil, errDraft
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	sources := make([]draftFeedback, 0)
	used := map[int]bool{}
	for {
		var item struct {
			Number                          int
			Body, State, Title, Association string
			Author, AuthorType              string
			Labels                          []string
		}
		if err := dec.Decode(&item); err == io.EOF {
			break
		} else if err != nil || item.Number < 1 {
			return nil, nil, errDraft
		}
		trusted := slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, item.Association)
		first, _, _ := strings.Cut(item.Body, "\n")
		token, marked := strings.CutPrefix(strings.TrimRight(first, "\r"), draftMarker)
		if marked && (trusted || (item.AuthorType == "Bot" && item.Author == "github-actions[bot]")) {
			if token, ok := strings.CutSuffix(token, " -->"); ok {
				for _, part := range strings.Split(token, ",") {
					if n, err := strconv.Atoi(part); err == nil && n > 0 {
						used[n] = true
					}
				}
			}
		}
		if !trusted || item.State != "open" || !slices.Contains(item.Labels, closedloop.BaseLabel) || len(item.Body) > 8192 {
			continue
		}
		body := strings.ReplaceAll(item.Body, "\r\n", "\n")
		facts, finding, ok := strings.Cut(body, "\n"+fence+"\n")
		if !ok || validate(item.Title, facts+"\n"+fence+"\n") != nil {
			continue
		}
		categories := make([]string, 0, len(item.Labels))
		for _, label := range item.Labels {
			if !strings.HasPrefix(label, "feedback/") {
				continue
			}
			note := "kind: " + strings.TrimPrefix(label, "feedback/") + "\n" + finding
			if _, checked := workerFinding(note, item.Labels); checked == finding {
				categories = append(categories, label)
			}
		}
		if len(categories) != 0 {
			sources = append(sources, draftFeedback{Number: item.Number, Body: finding, Labels: categories})
		}
	}
	sources = slices.DeleteFunc(sources, func(s draftFeedback) bool { return used[s.Number] })
	if len(sources) > 25 {
		sources = sources[:25]
	}
	return sources, used, nil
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
		if len(sources) < 2 {
			return nil
		}
		return json.NewEncoder(out).Encode(sources)
	}

	var input struct {
		Groups [][]int `json:"groups"`
	}
	dec := json.NewDecoder(strings.NewReader(proposal))
	dec.DisallowUnknownFields()
	if len(proposal) > 4096 || dec.Decode(&input) != nil || input.Groups == nil || len(input.Groups) > 10 ||
		dec.Decode(new(any)) != io.EOF {
		return errDraft
	}
	eligible := make(map[int][]string, len(sources))
	for _, source := range sources {
		eligible[source.Number] = source.Labels
	}
	for _, group := range input.Groups {
		if len(group) < 2 || len(group) > 10 {
			return errDraft
		}
		seen := map[int]bool{}
		common := slices.Clone(eligible[group[0]])
		for _, n := range group {
			if seen[n] || (len(eligible[n]) == 0 && !used[n]) {
				return errDraft
			}
			seen[n] = true
			common = slices.DeleteFunc(common, func(label string) bool { return !slices.Contains(eligible[n], label) })
		}
		if len(common) == 0 && !slices.ContainsFunc(group, func(n int) bool { return used[n] }) {
			return errDraft
		}
	}
	for _, group := range input.Groups {
		if slices.ContainsFunc(group, func(n int) bool { return used[n] }) {
			continue
		}
		slices.Sort(group)
		display := make([]string, len(group))
		ids := make([]string, len(group))
		for i, n := range group {
			ids[i] = strconv.Itoa(n)
			display[i] = "- #" + ids[i]
			used[n] = true
		}
		body := draftMarker + strings.Join(ids, ",") + " -->\n\n## 統合候補\n\n" + strings.Join(display, "\n") +
			"\n\n共通する課題と修正の範囲を確認し、統合するかを判断してください。\n"
		created, err := run([]byte(body), "gh", "issue", "create", "--repo", ghRepo(repo),
			"--title", "[feedback integration] #"+ids[0]+" ほか", "--body-file", "-")
		if err != nil {
			return errDraft
		}
		number, err := issueNumber(repo, strings.TrimSpace(string(created)))
		if err != nil {
			return errDraft
		}
		fmt.Fprintf(out, "統合案 #%d を作成しました。\n", number)
	}
	return nil
}
