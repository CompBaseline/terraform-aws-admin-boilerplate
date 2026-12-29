package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// kindEvent は、受付が GitHub で run を問う起動のイベントを述べる契約の行の種類。
const kindEvent = "event"

// eventRequired は、起動のイベントの行を必ず求める受付の道具（ADR-0603 決定50）。ここに無い道具の先頭が行を1つも出さなければ、
// 失敗にせず event-unchecked として名指す。その道具の起動のイベントは確かめられていない。
var eventRequired = map[string]bool{toolSettings: true}

// eventRow は、契約の event の行1つ。
type eventRow struct{ workflow, event string }

// toolResult は、対象1つに道具1つを当てた結果。unchecked は、読めた契約が起動のイベントの行を1つも持たないこと。
type toolResult struct {
	reasons   []string
	unchecked bool
}

// splitEvents は、道具 tool の契約の行を、event の行とそれ以外に分けます。読めない event の行と重複は理由にする。
func splitEvents(tool string, lines []string) (events []eventRow, rest, reasons []string) {
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) == 0 || f[0] != kindEvent {
			rest = append(rest, l)
			continue
		}
		if len(f) != 3 {
			reasons = append(reasons, fmt.Sprintf("%s の契約の行 %q を読めません", tool, l))
			continue
		}
		e := eventRow{workflow: f[1], event: f[2]}
		if slices.Contains(events, e) {
			reasons = append(reasons, fmt.Sprintf("%s の契約の行 %q が2つ以上あります", tool, l))
			continue
		}
		events = append(events, e)
	}
	return events, rest, reasons
}

// workflowsAtField は、契約の行の at 番目の欄の workflow の名前を、重複を除いて返します。欄の足りない行は飛ばす。
func workflowsAtField(lines []string, at int) []string {
	var names []string
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > at && !slices.Contains(names, f[at]) {
			names = append(names, f[at])
		}
	}
	return names
}

// eventResult は、道具 tool の event の行を merge の木の workflow の on: と照らします。named は、受付がその道具で探す workflow の
// 名前で、event の行の workflow と過不足なく一致することを求める。
func eventResult(tool string, events []eventRow, named []string, wf *workflows) toolResult {
	if len(events) == 0 {
		if eventRequired[tool] {
			return toolResult{reasons: []string{fmt.Sprintf("先頭の %s が、起動のイベントの行を1つも出しません", tool)}}
		}
		return toolResult{unchecked: true}
	}
	var reasons []string
	for _, name := range named {
		if !slices.ContainsFunc(events, func(e eventRow) bool { return e.workflow == name }) {
			reasons = append(reasons, fmt.Sprintf("先頭の %s が、%s の起動のイベントの行を出しません", tool, name))
		}
	}
	for _, e := range events {
		if !slices.Contains(named, e.workflow) {
			reasons = append(reasons, fmt.Sprintf("先頭の %s の起動のイベントの行の %s が、ほかの契約の行にありません", tool, e.workflow))
		}
		file, err := wf.get(e.workflow)
		if err != nil {
			reasons = append(reasons, err.Error())
			continue
		}
		if !file.hasEvent(e.event) {
			reasons = append(reasons, fmt.Sprintf("merge の木の %s が、先頭の %s が探す %s で起動しません", e.workflow, tool, e.event))
		}
	}
	return toolResult{reasons: reasons}
}

// readRow は、promotion-egress read の木1つの行。末尾の workflow と起動のイベントの組は、base の行だけが持てる。
var readRow = regexp.MustCompile(`^promotion-egress: read (\S+) (base|head) ([0-9a-f]{40}) jobs [1-9][0-9]*(?: event (\S+) (\S+))?$`)

// readResult は、成功した promotion-egress read の出力 out が、env と2つの SHA について base の行・head の行・受理の結論を
// この順に1つずつ持つことを確かめ、base の行の起動のイベントを照らします。
func readResult(out, env, baseSHA, headSHA string, wf *workflows) toolResult {
	var rows []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, toolEgress+": ") {
			rows = append(rows, l)
		}
	}
	unreadable := toolResult{reasons: []string{fmt.Sprintf("先頭の promotion-egress read の出力を読めません: %q", rows)}}
	if len(rows) != 3 || rows[2] != toolEgress+": verdict accept" {
		return unreadable
	}
	base, head := readRow.FindStringSubmatch(rows[0]), readRow.FindStringSubmatch(rows[1])
	if base == nil || head == nil ||
		!slices.Equal(base[1:4], []string{env, "base", baseSHA}) ||
		!slices.Equal(head[1:], []string{env, "head", headSHA, "", ""}) {
		return unreadable
	}
	var events []eventRow
	if base[4] != "" {
		events = []eventRow{{workflow: base[4], event: base[5]}}
	}
	return eventResult(toolEgress, events, []string{base[4]}, wf)
}
