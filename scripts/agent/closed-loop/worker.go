package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/closedloop"
)

const (
	workerSinkLabel     = "feedback-worker-observations"
	workerSinkMarker    = "<!-- closed-loop-worker-sink:v1 -->"
	workerCommentMarker = "<!-- closed-loop-worker-observation:v1 -->\n"
)

var (
	workerText       = regexp.MustCompile(`^[\p{L}\p{M}\p{N} \t.,!?()。、！？「」（）#\n-]+$`)
	opaqueWorkerText = regexp.MustCompile(`[A-Za-z0-9_-]{20,}|[\p{N}]{12,}`)
	workerClose      = regexp.MustCompile(`(?m)^closed_at: ([0-9]{1,10})$`)
	workerCounts     = regexp.MustCompile(`(?m)^tool_calls: ([0-9]{1,6})\ntool_failures: ([0-9]{1,6})\ninterrupts: ([0-9]{1,6})$`)
)

type workerObservation struct {
	closed int64
	counts counts
}

func findingCategories(cfg closedloop.Config) []string {
	labels := make([]string, 0, len(cfg.Rules))
	for _, rule := range cfg.Rules {
		labels = append(labels, rule.Label)
	}
	return labels
}

func approvedFinding(w closedloop.Window, labels []string) (string, string) {
	if !w.FindingApproved {
		return "", ""
	}
	return workerFinding(w.Checkpoint, labels)
}

func workerFinding(note string, labels []string) (string, string) {
	note = strings.TrimSpace(strings.ReplaceAll(note, "\r\n", "\n"))
	category, rest, ok := strings.Cut(note, "\n")
	category, named := strings.CutPrefix(category, "kind: ")
	label := "feedback/" + category
	if !ok || !named || !slices.Contains(labels, label) || len(note) > 4096 {
		return "", ""
	}
	headings := []string{"## Friction", "## Evidence", "## Suggested Improvement"}
	var finding strings.Builder
	for i, heading := range headings {
		value, ok := strings.CutPrefix(strings.TrimSpace(rest), heading+"\n")
		if !ok {
			return "", ""
		}
		if i+1 < len(headings) {
			value, rest, ok = strings.Cut(value, "\n"+headings[i+1]+"\n")
			if !ok {
				return "", ""
			}
			rest = headings[i+1] + "\n" + rest
		}
		value = strings.TrimSpace(value)
		if value == "" || strings.Contains(value, "##") || strings.HasPrefix(value, "該当なし") ||
			!workerText.MatchString(value) || opaqueWorkerText.MatchString(value) {
			return "", ""
		}
		fmt.Fprintf(&finding, "\n%s\n\n%s\n", heading, value)
	}
	return label, finding.String()
}

func workerSink(run runFunc, repo string) (int, error) {
	path := "repos/" + repo + "/issues?state=open&labels=" + workerSinkLabel + "&per_page=100"
	data, err := run(nil, "gh", "api", ghHostFlag, ghHost, "--paginate", path,
		"--jq", ".[] | select(.pull_request == null) | {number, body}")
	if err != nil {
		return 0, errUnknown
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	number := 0
	for {
		var item struct {
			Number int    `json:"number"`
			Body   string `json:"body"`
		}
		if err := dec.Decode(&item); err == io.EOF {
			return number, nil
		} else if err != nil || item.Number < 1 {
			return 0, errUnknown
		}
		first, _, _ := strings.Cut(item.Body, "\n")
		if strings.TrimRight(first, "\r") == workerSinkMarker {
			if number != 0 {
				return 0, errUnknown
			}
			number = item.Number
		}
	}
}

func workerObservations(run runFunc, repo string, number int) (map[string]workerObservation, error) {
	path := fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", repo, number)
	data, err := run(nil, "gh", "api", ghHostFlag, ghHost, "--paginate", path,
		"--jq", ".[] | {body, association: .author_association}")
	if err != nil {
		return nil, errUnknown
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	out := map[string]workerObservation{}
	for {
		var item struct {
			Body        string `json:"body"`
			Association string `json:"association"`
		}
		if err := dec.Decode(&item); err == io.EOF {
			return out, nil
		} else if err != nil {
			return nil, errUnknown
		}
		if !slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, item.Association) {
			continue
		}
		body, ok := strings.CutPrefix(item.Body, workerCommentMarker)
		fields := bodyForm.FindStringSubmatch(body)
		if !ok || fields == nil || validate("[feedback] "+fields[1], body) != nil {
			continue
		}
		closed, _ := strconv.ParseInt(workerClose.FindStringSubmatch(body)[1], 10, 64)
		if _, exists := out[fields[1]]; closed <= 0 || exists {
			continue
		}
		observation := workerObservation{closed: closed}
		if m := workerCounts.FindStringSubmatch(body); m != nil {
			observation.counts.known = true
			observation.counts.toolCalls, _ = strconv.Atoi(m[1])
			observation.counts.toolFailures, _ = strconv.Atoi(m[2])
			observation.counts.interrupts, _ = strconv.Atoi(m[3])
		}
		out[fields[1]] = observation
	}
}

func (sd sender) workerMetrics(w closedloop.Window, sink int) error {
	id := w.ID
	number, err := workerSink(sd.run, sd.repo)
	if err != nil {
		return err
	}
	if number == 0 {
		return nil
	}
	if sink != 0 && sink != number {
		return errUnknown
	}
	seen, err := workerObservations(sd.run, sd.repo, number)
	if err != nil {
		return err
	}
	if _, ok := seen[id]; !ok {
		title, body := render(summarize(w, sd.cfg))
		if err := validate(title, body); err != nil {
			return err
		}
		if err := sd.record(id, indexEntry{State: stateSending, WorkerSink: number}); err != nil {
			return err
		}
		_, err := sd.run([]byte(workerCommentMarker+body), "gh", "issue", "comment", strconv.Itoa(number),
			"--repo", ghRepo(sd.repo), "--body-file", "-")
		if err != nil {
			return errSend
		}
	}
	return sd.record(id, indexEntry{State: stateSent, WorkerSink: number})
}
