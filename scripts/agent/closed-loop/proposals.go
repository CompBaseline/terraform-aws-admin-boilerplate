package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/xerrors"
)

const proposalReserveMarker = "<!-- closed-loop-proposal-sources:v1 "
const integrationLabel = "feedback-integration"

var proposalMarker = regexp.MustCompile(`^<!-- closed-loop-proposal:v1 ([0-9a-f]{64}):([1-9][0-9]*):([1-9][0-9]*) -->$`)

type proposedConcern struct {
	Sources    []int    `json:"sources"`
	Categories []string `json:"categories"`
	Title      string   `json:"title"`
	Problem    string   `json:"problem"`
	Change     string   `json:"change"`
}

type priorProposal struct {
	batch string
	index int
	total int
	issue draftIssue
}

func inspectProposal(item draftIssue, used map[int]bool) (priorProposal, bool, error) {
	if !trustedDraftAuthor(item) && (item.AuthorType != "Bot" || item.Author != "github-actions[bot]") {
		return priorProposal{}, false, nil
	}
	body := strings.ReplaceAll(item.Body, "\r\n", "\n")
	first, rest, _ := strings.Cut(body, "\n")
	if !strings.HasPrefix(first, "<!-- closed-loop-proposal:v1 ") {
		return priorProposal{}, false, nil
	}
	marker := proposalMarker.FindStringSubmatch(first)
	if marker == nil {
		return priorProposal{}, false, errDraft
	}
	index, indexErr := strconv.Atoi(marker[2])
	total, totalErr := strconv.Atoi(marker[3])
	if indexErr != nil || totalErr != nil || index > total || total > 10 {
		return priorProposal{}, false, errDraft
	}
	line, _, _ := strings.Cut(rest, "\n")
	raw, hasPrefix := strings.CutPrefix(line, proposalReserveMarker)
	raw, hasSuffix := strings.CutSuffix(raw, " -->")
	if !hasPrefix || !hasSuffix {
		return priorProposal{}, false, errDraft
	}
	for number := range strings.SplitSeq(raw, ",") {
		n, err := strconv.Atoi(number)
		if err != nil || n < 1 {
			return priorProposal{}, false, errDraft
		}
		used[n] = true
	}
	item.Body = body
	return priorProposal{batch: marker[1], index: index, total: total, issue: item}, true, nil
}

func proposalInputs(data []byte, batch string) (map[int][]string, map[int]priorProposal, error) {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	labels := map[int][]string{}
	prior := map[int]priorProposal{}
	covered := map[int]bool{}
	for {
		var item draftIssue
		if err := decoder.Decode(&item); err == io.EOF {
			break
		} else if err != nil || item.Number < 1 {
			return nil, nil, errDraft
		}
		if err := collectProposalInput(item, batch, labels, prior, covered); err != nil {
			return nil, nil, err
		}
	}
	for n := range covered {
		delete(labels, n)
	}
	return labels, prior, nil
}

func collectProposalInput(item draftIssue, batch string, labels map[int][]string, prior map[int]priorProposal, covered map[int]bool) error {
	reserved := map[int]bool{}
	stored, found, err := inspectProposal(item, reserved)
	if err != nil {
		return err
	}
	if found && stored.batch == batch {
		if _, duplicate := prior[stored.index]; duplicate {
			return errDraft
		}
		prior[stored.index] = stored
		return nil
	}
	for n := range reserved {
		covered[n] = true
	}
	trusted := trustedDraftAuthor(item)
	markDraftReferences(item, trusted, covered)
	if trusted {
		if candidate, ok := candidateFinding(item); ok {
			labels[item.Number] = candidate.Labels
		}
	}
	return nil
}

func decodeProposals(raw string) ([]proposedConcern, error) {
	var input struct {
		Groups []proposedConcern `json:"groups"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 32*1024 || dec.Decode(&input) != nil || input.Groups == nil || len(input.Groups) > 10 ||
		dec.Decode(new(any)) != io.EOF {
		return nil, errDraft
	}
	for i := range input.Groups {
		group := &input.Groups[i]
		group.Title, group.Problem, group.Change = strings.TrimSpace(group.Title), strings.TrimSpace(group.Problem), strings.TrimSpace(group.Change)
		if !validProposalText(group.Title, 180) || strings.Contains(group.Title, "\n") ||
			!validProposalText(group.Problem, 1000) || !validProposalText(group.Change, 1000) {
			return nil, errDraft
		}
	}
	return input.Groups, nil
}

func validProposalText(value string, limit int) bool {
	return value != "" && len([]rune(value)) <= limit && !strings.Contains(value, "#") &&
		workerText.MatchString(value) && !opaqueWorkerText.MatchString(value)
}

func validateConcern(group proposedConcern, eligible map[int][]string) error {
	if len(group.Sources) == 0 || len(group.Sources) > 10 || len(group.Categories) == 0 || len(group.Categories) > 10 {
		return errDraft
	}
	seen := map[int]bool{}
	available := map[string]bool{}
	for _, n := range group.Sources {
		if seen[n] || len(eligible[n]) == 0 {
			return errDraft
		}
		seen[n] = true
		for _, label := range eligible[n] {
			available[label] = true
		}
	}
	for _, label := range group.Categories {
		if !available[label] {
			return errDraft
		}
		delete(available, label)
	}
	return nil
}

func proposalBodies(groups []proposedConcern, batch string) []string {
	var numbers []int
	for _, g := range groups {
		numbers = append(numbers, g.Sources...)
	}
	slices.Sort(numbers)
	numbers = slices.Compact(numbers)
	reserved := make([]string, len(numbers))
	for i, n := range numbers {
		reserved[i] = strconv.Itoa(n)
	}
	bodies := make([]string, len(groups))
	for i, group := range groups {
		var b strings.Builder
		fmt.Fprintf(&b, "<!-- closed-loop-proposal:v1 %s:%d:%d -->\n%s%s -->\n", batch, i+1, len(groups),
			proposalReserveMarker, strings.Join(reserved, ","))
		fmt.Fprintf(&b, "\n## 課題\n\n%s\n\n## 修正案\n\n%s\n\n## 根拠\n", group.Problem, group.Change)
		for _, n := range group.Sources {
			fmt.Fprintf(&b, "\n- #%d", n)
		}
		bodies[i] = b.String() + "\n"
	}
	return bodies
}

func publishProposals(raw string, run runFunc, out io.Writer) error {
	groups, err := decodeProposals(raw)
	if err != nil {
		return err
	}
	repo, err := originRepo(run)
	if err != nil {
		return err
	}
	data, err := readDraftIssues(run, repo)
	if err != nil {
		return err
	}
	batch := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(raw))))
	eligible, prior, err := proposalInputs(data, batch)
	if err != nil {
		return err
	}
	bodies := proposalBodies(groups, batch)
	if err := checkProposalPlan(groups, bodies, eligible, prior); err != nil {
		return err
	}
	for i, group := range groups {
		if previous, ok := prior[i+1]; ok {
			fmt.Fprintf(out, "統合案 #%d を再利用しました。\n", previous.issue.Number)
			continue
		}
		number, err := createProposal(run, repo, group, bodies[i])
		if err != nil {
			return xerrors.Wrapf(err, "統合案 %d 件目の起票に失敗しました。同じ実行の起票ジョブを再実行してください", i+1)
		}
		fmt.Fprintf(out, "統合案 #%d を作成しました。\n", number)
	}
	return nil
}

func checkProposalPlan(groups []proposedConcern, bodies []string, eligible map[int][]string, prior map[int]priorProposal) error {
	for index, item := range prior {
		if item.total != len(groups) || index > len(groups) || strings.TrimSpace(item.issue.Body) != strings.TrimSpace(bodies[index-1]) ||
			item.issue.Title != "[feedback integration] "+groups[index-1].Title {
			return errDraft
		}
	}
	for i, group := range groups {
		if _, done := prior[i+1]; !done {
			if err := validateConcern(group, eligible); err != nil {
				return err
			}
		}
	}
	return nil
}

func createProposal(run runFunc, repo string, concern proposedConcern, body string) (int, error) {
	args := make([]string, 0, 10+2*len(concern.Categories))
	args = append(args, "issue", "create", "--repo", ghRepo(repo), "--title", "[feedback integration] "+concern.Title, "--body-file", "-", "--label", integrationLabel)
	for _, label := range concern.Categories {
		args = append(args, "--label", label)
	}
	created, err := run([]byte(body), "gh", args...)
	if err != nil {
		return 0, errDraft
	}
	return issueNumber(repo, strings.TrimSpace(string(created)))
}
