package main

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/xerrors"
	"scripts/lib/yamlnode"
)

// unit は、行の並びのうち、名前の付くひとかたまりです。名前の無い行は、key が空の1行ずつです。
type unit struct {
	key   string
	lines []string
}

// insertUnits は、complete の keys のかたまりを src へ字面のまま差し込みます。位置は、complete での並びで直前に在り、src にも在るかたまりの
// 後です。complete にちょうど1つ無い、src に既に在る、位置が決まらない、のどれも errShape です。
func insertUnits(src, complete []unit, keys []string) ([]unit, error) {
	out := slices.Clone(src)

	for _, k := range keys {
		if n := countUnits(complete, k); n != 1 {
			return nil, xerrors.Wrapf(errShape, "完成の木に %s が %d 個です", k, n)
		}

		if countUnits(src, k) != 0 {
			return nil, xerrors.Wrapf(errShape, "%s が既に在ります", k)
		}
	}

	for i, u := range complete {
		if u.key == "" || !slices.Contains(keys, u.key) {
			continue
		}

		at := lastPresent(out, complete[:i])
		if at < 0 {
			return nil, xerrors.Wrapf(errShape, "%s を差し込む位置が決まりません", u.key)
		}

		out = slices.Insert(out, at+1, u)
	}

	return out, nil
}

// lastPresent は、before の名前の在るかたまりを後ろから見て、最初に units にも在るものの、units での位置を返します。無ければ -1。
func lastPresent(units, before []unit) int {
	for _, b := range slices.Backward(before) {
		if b.key == "" {
			continue
		}

		if at := slices.IndexFunc(units, func(o unit) bool { return o.key == b.key }); at >= 0 {
			return at
		}
	}

	return -1
}

func countUnits(units []unit, key string) int {
	n := 0

	for _, u := range units {
		if u.key == key {
			n++
		}
	}

	return n
}

func joinUnits(units []unit) string {
	var lines []string
	for _, u := range units {
		lines = append(lines, u.lines...)
	}

	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
}

// restored は、足した後の after から足したものを外した back が、元の before に戻らなければ errShape です。
func restored(before, back string) error {
	if back != before {
		return xerrors.Wrap(errShape, "差し込んだものを外しても、元の中身に戻りません")
	}

	return nil
}

// placeMakeTargets は、env の入口の target の区間と、Policy の名前空間の一覧の行を差し込みます。
func placeMakeTargets(src, complete, env string) (string, error) {
	targets, lists := makeNames([]string{env})

	keys := slices.Collect(maps.Keys(targets))
	for l := range lists {
		keys = append(keys, policyKey+l)
	}

	units, err := insertUnits(makeUnits(src), makeUnits(complete), keys)
	if err != nil {
		return "", err
	}

	out := joinUnits(units)

	back, err := dropMakeSections(out, []string{env})
	if err != nil {
		return "", err
	}

	return out, restored(src, back)
}

const policyKey = "POLICY_NAMESPACES_"

// makeUnits は、Makefile を、target の区間（.PHONY の行から次の空行まで）と、Policy の一覧の行と、ほかの行に分けます。
func makeUnits(src string) []unit {
	var out []unit

	open := false

	for line := range strings.SplitSeq(src, "\n") {
		switch m := targetLine.FindStringSubmatch(line); {
		case m != nil:
			out, open = append(out, unit{m[1], []string{line}}), true
		case open:
			last := &out[len(out)-1]
			last.lines = append(last.lines, line)
			open = line != ""
		default:
			u := unit{lines: []string{line}}
			if p := policyList.FindStringSubmatch(line); p != nil {
				u.key = policyKey + p[1] + "_" + p[2]
			}

			out = append(out, u)
		}
	}

	return out
}

// placeChannels は、env の job の通知先の行を差し込みます。
func placeChannels(src, complete, env string) (string, error) {
	mine := envJob(env)
	from := channelUnits(complete)

	var keys []string

	for _, u := range from {
		if u.key != "" && mine(u.key) {
			keys = append(keys, u.key)
		}
	}

	if len(keys) == 0 {
		return "", xerrors.Wrapf(errShape, "完成の木の %s に %s の job の行がありません", channelsFile, env)
	}

	units, err := insertUnits(channelUnits(src), from, keys)
	if err != nil {
		return "", err
	}

	out := joinUnits(units)

	back, err := dropChannels(out, mine)
	if err != nil {
		return "", err
	}

	return out, restored(src, back)
}

func channelUnits(src string) []unit {
	var out []unit

	for line := range strings.SplitSeq(src, "\n") {
		u := unit{lines: []string{line}}
		if m := channelRow.FindStringSubmatch(line); m != nil {
			u.key = m[1] + ":" + m[2]
		}

		out = append(out, u)
	}

	return out
}

// placeJobs は、names の job を直前のコメントごと差し込み、残る job の needs のうち完成の木で names を待つものへ、その名前を戻します。
func placeJobs(src, complete string, names []string) (string, error) {
	from := jobUnits(complete)

	units, err := insertUnits(jobUnits(src), from, names)
	if err != nil {
		return "", err
	}

	for i := range units {
		u := &units[i]
		if u.key == "" || slices.Contains(names, u.key) {
			continue
		}

		if j := slices.IndexFunc(from, func(f unit) bool { return f.key == u.key }); j >= 0 {
			if err := placeNeeds(u, from[j], names); err != nil {
				return "", err
			}
		}
	}

	out := joinUnits(units)

	if err := sameNeeds(out, complete, names); err != nil {
		return "", err
	}

	back, err := dropJobs(out, names)
	if err != nil {
		return "", err
	}

	return out, restored(src, back)
}

// jobUnits は、workflow を、jobs の job（直前のコメントと、後の空行を含む）と、その前の行に分けます。どの job の終わりも空行1つにそろえる
// ので、最後の job の後にも差し込める。
func jobUnits(src string) []unit {
	var (
		out     []unit
		pending []string
		inJobs  bool
	)

	add := func(lines ...string) {
		if len(out) == 0 {
			out = append(out, unit{})
		}

		last := &out[len(out)-1]
		last.lines = append(last.lines, lines...)
	}

	for line := range strings.SplitSeq(strings.TrimRight(src, "\n")+"\n", "\n") {
		switch {
		case inJobs && strings.HasPrefix(line, "  #"):
			pending = append(pending, line)

			continue
		case inJobs && jobLine.MatchString(line):
			out = append(out, unit{strings.TrimSuffix(strings.TrimSpace(line), ":"), append(pending, line)})
		default:
			inJobs = inJobs || line == "jobs:"

			add(append(pending, line)...)
		}

		pending = nil
	}

	add(pending...)

	return out
}

// placeNeeds は、完成の木の同じ job from の needs に在る names を、u の needs へ、from での並びで直前の名前の後に足します。
func placeNeeds(u *unit, from unit, names []string) error {
	want := needsOf(from)
	if !slices.ContainsFunc(want, func(n string) bool { return slices.Contains(names, n) }) {
		return nil
	}

	at := slices.IndexFunc(u.lines, func(l string) bool { return needsLine.MatchString(l) })
	if at < 0 {
		return xerrors.Wrapf(errShape, "job %s に、1行の needs がありません", u.key)
	}

	have := needsOf(*u)

	for i, n := range want {
		if !slices.Contains(names, n) {
			continue
		}

		pos := 0

		for _, b := range slices.Backward(want[:i]) {
			if j := slices.Index(have, b); j >= 0 {
				pos = j + 1

				break
			}
		}

		have = slices.Insert(have, pos, n)
	}

	m := needsLine.FindStringSubmatch(u.lines[at])
	u.lines = slices.Clone(u.lines)
	u.lines[at] = m[1] + strings.Join(have, ", ") + m[3]

	return nil
}

func needsOf(u unit) []string {
	for _, l := range u.lines {
		if m := needsLine.FindStringSubmatch(l); m != nil && m[2] != "" {
			return strings.Split(m[2], ", ")
		}
	}

	return nil
}

// sameNeeds は、complete で names を待つ job がどれも out に在り、待つものも同じであることを、YAML として読んで確かめます。行の形が
// 変わると、上の行の書き換えは黙って足し損ねます。
func sameNeeds(out, complete string, names []string) error {
	got, err := waiting(out, names)
	if err != nil {
		return err
	}

	want, err := waiting(complete, names)
	if err != nil {
		return err
	}

	for job, needs := range want {
		have, ok := got[job]
		if !ok && len(needs) != 0 {
			return xerrors.Wrapf(errShape, "完成の木で %v を待つ job %s がありません", needs, job)
		}

		if ok && !slices.Equal(have, needs) {
			return xerrors.Wrapf(errShape, "job %s の needs に戻った名前が %v で、完成の木の %v と違います", job, have, needs)
		}
	}

	return nil
}

// waiting は、job ごとに、needs のうち names に在るものを名前の順に返します。
func waiting(src string, names []string) (map[string][]string, error) {
	doc, _, err := yamlnode.Document(src)
	if err != nil {
		return nil, xerrors.Join(errShape, err)
	}

	_, jobs := yamlnode.Lookup(doc, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return nil, xerrors.Wrap(errShape, "jobs を読めません")
	}

	out := map[string][]string{}

	for i := 0; i+1 < len(jobs.Content); i += 2 {
		var list []string

		if _, needs := yamlnode.Lookup(jobs.Content[i+1], "needs"); needs != nil {
			all, ok := yamlnode.Needs(needs)
			if !ok {
				return nil, xerrors.Wrapf(errShape, "job %s の needs を読めません", jobs.Content[i].Value)
			}

			list = slices.DeleteFunc(slices.Clone(all), func(n string) bool { return !slices.Contains(names, n) })
			slices.Sort(list)
		}

		out[jobs.Content[i].Value] = list
	}

	return out, nil
}

// placeEnvEgress は、env の root と job の表と、src に無い型の表のすべてを差し込み、仮の形の job の表を完成の形に替えます。足した型の名前も
// 返します。要るものだけを残すのは、root を読んだ後の dropTypes です。
func placeEnvEgress(src, complete, env string) (string, []string, error) {
	if err := errors.Join(checkSections(src), checkSections(complete)); err != nil {
		return "", nil, err
	}

	head, parts := splitParts(src)
	_, from := splitParts(complete)

	mine, gate := envJob(env), gatePlaceholders(env)

	var types []string

	for i, p := range from {
		at := partIndex(parts, p.kind, p.name)

		switch {
		case p.kind == "root" && slices.Contains(rootDirs(env), p.name), p.kind == "job" && mine(p.name) && !slices.Contains(gate, p.name):
			if at >= 0 {
				return "", nil, xerrors.Wrapf(errShape, "egress の宣言に %s %s の表が既に在ります", p.kind, p.name)
			}
		case p.kind == "job" && slices.Contains(gate, p.name):
			if at < 0 {
				return "", nil, xerrors.Wrapf(errShape, "egress の宣言に job %s の表がありません。段2 を先に終えてください", p.name)
			}

			parts[at].body = p.body

			continue
		case p.kind == "type" && at < 0:
			types = append(types, p.name)
		default:
			continue
		}

		pos := lastBefore(parts, from[:i], p.kind)
		if pos < 0 {
			return "", nil, xerrors.Wrapf(errShape, "%s %s の表を差し込む位置が決まりません", p.kind, p.name)
		}

		parts = slices.Insert(parts, pos+1, p)
	}

	return joinParts(head, parts), types, nil
}

// gatePlaceholders は、段2 が表を置いた job です。出所の検査の表は、段2 と完成の木で同じです。
func gatePlaceholders(env string) []string {
	out := append(make([]string, 0, 1+len(gateRoots)), gateFile(env)+":deploy-source-check-"+env)
	for _, root := range gateRoots {
		out = append(out, gateFile(env)+":plan-"+env+"-"+root)
	}

	return out
}

func dropTypes(src string, names []string) string {
	head, parts := splitParts(src)

	return joinParts(head, slices.DeleteFunc(parts, func(p part) bool { return p.kind == "type" && slices.Contains(names, p.name) }))
}

// undoneEgress は、env の表と、足した型の表 types を外し、仮の形の job のクラスを空に戻すと、元の before に戻ることを確かめます。
func undoneEgress(before, after, env string, types []string) error {
	head, parts := splitParts(dropTypes(after, types))
	mine, gate := envJob(env), gatePlaceholders(env)

	parts = slices.DeleteFunc(parts, func(p part) bool {
		return p.kind == "root" && slices.Contains(rootDirs(env), p.name) || p.kind == "job" && mine(p.name) && !slices.Contains(gate, p.name)
	})

	for i := range parts {
		if parts[i].kind == "job" && slices.Contains(gate[1:], parts[i].name) {
			parts[i].body = slices.Clone(parts[i].body)

			if err := parts[i].setList("classes", nil); err != nil {
				return err
			}
		}
	}

	return restored(before, joinParts(head, parts))
}
