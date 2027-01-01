package main

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// notInID は、部品の id の名前の側に使えない字。
var notInID = regexp.MustCompile(`[^A-Za-z0-9_]`)

type node struct {
	id    string
	label string
	attrs map[string]string
	in    []string
	// from は、部品の元の resource。usecase の外の部品では空。
	from []resource
}

type edge struct{ from, to, label string }

// drawing は、usecase 1つを plan と照らした結果です。
type drawing struct {
	usecase usecase
	nodes   []node
	edges   []edge
	rows    []row
	omitted []string
}

// row の数は plan から数える。
type row struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

// draw は、usecase u の宣言を plan の resource all と照らし、描く物を返します。食い違いは p に足す。common のうち当たった
// 種類は used に印を付ける。
func draw(p *problems, u usecase, all []resource, common []omission, used map[string]bool) drawing {
	rs, unread := scope(p, u, all)
	known := slices.Concat(rs, unread)
	d := drawing{usecase: u}
	owners := map[string][]string{}
	own := func(who string, hit []resource) {
		for _, r := range hit {
			owners[r.Address] = append(owners[r.Address], who)
		}
	}
	groups := map[string][]node{}
	for _, t := range u.Parts {
		hit := selectAll(rs, t.Match)
		if len(hit) == 0 {
			p.add("%s: 部品 %s に当たる resource が plan にありません", u.Name, t.Match)

			continue
		}
		own("部品 "+t.ID+t.Label, hit)
		if u.Form == formTable {
			d.rows = append(d.rows, row{Label: t.Label, Count: len(hit)})

			continue
		}
		groups[t.ID] = partNodes(p, u.Name, t, hit)
		d.nodes = append(d.nodes, groups[t.ID]...)
	}
	for _, o := range u.Outside {
		n := node{id: o.ID, label: o.Label}
		groups[o.ID] = []node{n}
		d.nodes = append(d.nodes, n)
	}
	checkNodeIDs(p, u.Name, d.nodes)
	evidence := map[string]bool{}
	for _, l := range u.Lines {
		d.edges = append(d.edges, lineEdges(p, u.Name, l, groups, rs, evidence)...)
	}
	omit := map[string]bool{}
	for _, o := range u.Omit {
		hit := selectAll(known, selector{Type: o.Type, Address: o.Address})
		if len(hit) == 0 {
			p.add("%s: omit の %s に当たる resource が plan にありません", u.Name, selector{Type: o.Type, Address: o.Address})
		}
		own("omit "+o.Type+" "+o.Address, hit)
		omit[o.Type] = true
	}
	for _, o := range common {
		if hit := selectAll(known, selector{Type: o.Type}); len(hit) > 0 {
			own("共通の omit "+o.Type, hit)
			used[o.Type], omit[o.Type] = true, true
		}
	}
	checkOwners(p, u.Name, known, owners, evidence)
	d.omitted = slices.Sorted(maps.Keys(omit))

	return d
}

// checkOwners は、resource rs のどれもが、宣言 owners か線の根拠 evidence に当たることを確かめます。2つ以上の宣言に当たる物と、
// 根拠なのに描かないと宣言した物も p に足す。
func checkOwners(p *problems, name string, rs []resource, owners map[string][]string, evidence map[string]bool) {
	for _, r := range rs {
		switch who := owners[r.Address]; {
		case len(who) == 0 && !evidence[r.Address]:
			p.add("%s: %s を、描くとも描かないとも宣言していません", name, r.Address)
		case len(who) > 1:
			p.add("%s: %s が、2つ以上の宣言に当たります（%s）", name, r.Address, strings.Join(who, "、"))
		case len(who) == 1 && evidence[r.Address] && strings.Contains(who[0], "omit "):
			p.add("%s: %s を、線の根拠として描き、%s でも描かないと宣言しています", name, r.Address, who[0])
		}
	}
}

// scope は、all のうち、宣言した呼び出しの中の resource in と、その外に在って in に同じ物が無い resource unread を返します。
// unread は、描かないと宣言しない限り食い違いになる —— 読まない呼び出しにだけ在る部品を、黙って落とさない。
// in に同じ物が在る resource は in の分類が代表し、omit の重なりを照らさない。
func scope(p *problems, u usecase, all []resource) (in, unread []resource) {
	var out []resource
	hit := map[string]bool{}
	for _, r := range all {
		i := slices.IndexFunc(u.Calls, r.inCall)
		if i < 0 {
			out = append(out, r)

			continue
		}
		hit[u.Calls[i]] = true
		in = append(in, r)
	}
	for _, c := range u.Calls {
		if !hit[c] {
			p.add("%s: 呼び出し module.%s が plan にありません", u.Name, c)
		}
	}
	if (len(out) > 0) != (strings.TrimSpace(u.OtherCalls) != "") {
		p.add("%s: calls の外の resource は %d 件です。在るときだけ、読まない理由を other_calls に書きます", u.Name, len(out))
	}
	for _, r := range out {
		same := func(x resource) bool { return x.pathInCall() == r.pathInCall() }
		if !slices.ContainsFunc(in, same) {
			unread = append(unread, r)
		}
	}

	return in, unread
}

// partNodes は、部品の宣言 t と、当たった resource hit から、図の部品を作ります。
func partNodes(p *problems, name string, t part, hit []resource) []node {
	if t.Each == nil {
		n := node{id: t.ID, label: t.Label, in: t.In, from: hit, attrs: partAttrs(p, name, t, hit)}
		if len(hit) > 1 {
			n.label = fmt.Sprintf("%s x%d", t.Label, len(hit))
		}

		return []node{n}
	}
	re := regexp.MustCompile(t.Each.Pattern)
	var out []node
	for _, r := range hit {
		v, ok := r.eachValue(t.Each.Value)
		m := re.FindStringSubmatchIndex(v)
		if !ok || m == nil {
			p.add("%s: %s の %s（%q）が、部品 %s の each の形に当たりません", name, r.Address, t.Each.Value, v, t.ID)

			continue
		}
		expand := func(s string, clean bool) string {
			got := string(re.ExpandString(nil, s, v, m))
			if !clean {
				return got
			}
			kind, name, _ := strings.Cut(got, ".")

			return kind + "." + notInID.ReplaceAllString(name, "_")
		}
		n := node{id: expand(t.ID, true), label: expand(t.Label, false), from: []resource{r}, attrs: partAttrs(p, name, t, []resource{r})}
		for _, f := range t.In {
			n.in = append(n.in, expand(f, true))
		}
		out = append(out, n)
	}

	return out
}

func partAttrs(p *problems, name string, t part, hit []resource) map[string]string {
	if len(t.Attrs) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, a := range t.Attrs {
		v, ok := hit[0].After[a].(string)
		if !ok || len(hit) > 1 {
			p.add("%s: 部品 %s の属性 %s を、plan の1つの resource から文字列で読めません", name, t.ID, a)

			continue
		}
		out[a] = v
	}

	return out
}

// checkNodeIDs は、作った部品の名前が重ならないことを確かめます。
func checkNodeIDs(p *problems, name string, ns []node) {
	seen := map[string]bool{}
	for _, n := range ns {
		if seen[n.id] {
			p.add("%s: 部品 %s が2つできました", name, n.id)
		}
		seen[n.id] = true
	}
}

// lineEdges は、線の宣言 l を部品の組ごとの線に広げ、根拠を plan と照らします。根拠の resource は evidence に足す。
func lineEdges(p *problems, name string, l line, groups map[string][]node, rs []resource, evidence map[string]bool) []edge {
	out := make([]edge, 0, len(groups[l.From])*len(groups[l.To]))
	markEvidence(p, name, l, rs, evidence)
	for _, f := range groups[l.From] {
		for _, t := range groups[l.To] {
			for _, c := range l.Proof {
				if msg := prove(c, map[string][]resource{endFrom: f.from, endTo: t.from}, rs); msg != "" {
					p.add("%s: 線 %s → %s を plan で確かめられません: %s", name, f.id, t.id, msg)
				}
			}
			out = append(out, edge{from: f.id, to: t.id, label: l.Label})
		}
	}

	return out
}

// markEvidence は、線 l の根拠が種類と address で選ぶ resource を evidence に足します。1つも当たらない根拠は p に足す。
func markEvidence(p *problems, name string, l line, rs []resource, evidence map[string]bool) {
	for _, c := range l.Proof {
		if c.Match == nil {
			continue
		}
		hit := selectAll(rs, *c.Match)
		if len(hit) == 0 {
			p.add("%s: 線 %s の根拠 %s が plan にありません", name, l, c.Match)
		}
		for _, r := range hit {
			evidence[r.Address] = true
		}
	}
}

// prove は、条件 c が成り立たなければ理由を返します。根拠の resource はどれも端の resource のどれかを名指し、端の resource は
// どれも名指されていなければならない。
func prove(c clause, ends map[string][]resource, rs []resource) string {
	from := ends[c.In]
	if c.Match != nil {
		from = selectAll(rs, *c.Match)
	}
	named := map[string]bool{}
	for _, r := range from {
		texts := r.leaves(c.Path)
		if c.Text != "" {
			if !anyNames(texts, c.Text) || c.Every && slices.ContainsFunc(texts, func(s string) bool { return !namesValue(s, c.Text) }) {
				return fmt.Sprintf("%s の %s が、%q を名指していません", r.Address, c.Path, c.Text)
			}

			continue
		}
		if !markNamed(named, ends[c.Names], c.Attr, texts) {
			return fmt.Sprintf("%s の %s が、端の %s を名指していません", r.Address, c.Path, c.Attr)
		}
	}
	for _, target := range ends[c.Names] {
		if !named[target.Address] {
			return fmt.Sprintf("%s を名指す %s がありません", target.Address, c.Path)
		}
	}

	return ""
}

// anyNames は、texts のどれかが v を名指すかを返します。
func anyNames(texts []string, v string) bool {
	return slices.ContainsFunc(texts, func(s string) bool { return namesValue(s, v) })
}

// markNamed は、targets のうち、属性 attr の値を texts が名指すものを named に足し、1つでも在ったかを返します。
func markNamed(named map[string]bool, targets []resource, attr string, texts []string) bool {
	ok := false
	for _, t := range targets {
		if slices.ContainsFunc(t.leaves(attr), func(v string) bool { return anyNames(texts, v) }) {
			named[t.Address], ok = true, true
		}
	}

	return ok
}
