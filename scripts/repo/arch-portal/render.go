package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

// 図の材料のファイル名の接尾辞。TerraVision は、graph を .tvg.json の名前で見分ける。
const (
	graphSuffix      = ".tvg.json"
	annotationSuffix = ".annotation.json"
	pagesFile        = "pages.json"
)

// subnetType は、中に部品が無いと TerraVision が描かない枠の種類です。
const subnetType = "aws_subnet"

// annotation は、TerraVision の注釈です。YAML として読まれるので、JSON で書く。
type annotation struct {
	Format  string                         `json:"format"`
	Title   string                         `json:"title"`
	Connect map[string][]map[string]string `json:"connect,omitempty"`
	Update  map[string]map[string]string   `json:"update,omitempty"`
}

// page は、図の外でページが使う、usecase 1つの材料です。
type page struct {
	Name string `json:"name"`
	Form string `json:"form"`
	Rows []row  `json:"rows,omitempty"`
	// Lines は、図の線の数。描いた画像と照らす。
	Lines int `json:"lines,omitempty"`
	// Parts と Links は、図の部品と線を文字にしたもの。図を見られない読み手のために、ページに並べる。
	Parts []string `json:"parts,omitempty"`
	Links []string `json:"links,omitempty"`
	// Omitted は、図にも表にも載せなかった resource の種類。
	Omitted []string `json:"omitted"`
}

// pageOf は、usecase u の描く物 g から、ページの材料を作ります。
func pageOf(u usecase, g drawing) page {
	out := page{Name: u.Name, Form: u.Form, Rows: g.rows, Lines: len(g.edges), Omitted: g.omitted}
	names := map[string]string{}
	for _, n := range g.nodes {
		_, id, _ := strings.Cut(n.id, ".")
		names[n.id] = cmp.Or(n.label, id)
		out.Parts = append(out.Parts, names[n.id])
	}
	for _, e := range g.edges {
		text := names[e.from] + " → " + names[e.to]
		if e.label != "" {
			text += "（" + e.label + "）"
		}
		out.Links = append(out.Links, text)
	}

	return out
}

// renderGraph は、描く物 d を TerraVision の graph と注釈の字面にします。
func renderGraph(d drawing) (graph, notes string, err error) {
	g := map[string][]string{}
	link := func(parent, child string) {
		if !slices.Contains(g[parent], child) {
			g[parent] = append(g[parent], child)
		}
	}
	update := map[string]map[string]string{}
	for _, n := range d.nodes {
		if g[n.id] == nil {
			g[n.id] = []string{}
		}
		chain := append(slices.Clone(n.in), n.id)
		for i := 1; i < len(chain); i++ {
			link(chain[i-1], chain[i])
		}
		u := map[string]string{}
		if n.label != "" {
			u["label"] = n.label
		}
		maps.Copy(u, n.attrs)
		if len(u) > 0 {
			update[n.id] = u
		}
	}
	connect := map[string][]map[string]string{}
	for _, e := range d.edges {
		link(e.from, e.to)
		if e.label == "" {
			continue
		}
		connect[e.from] = append(connect[e.from], map[string]string{e.to: e.label})
	}
	fillSubnets(g, d.nodes)
	if graph, err = jsonText(g); err != nil {
		return "", "", err
	}
	notes, err = jsonText(annotation{Format: "0.3", Title: d.usecase.Name, Connect: connect, Update: update})

	return graph, notes, err
}

// fillSubnets は、g に子も線の行き先も無い subnet へ、空の部品を1つずつ入れます。
func fillSubnets(g map[string][]string, nodes []node) {
	blank := 0
	for _, n := range nodes {
		if len(n.from) > 0 && n.from[0].Type == subnetType && len(g[n.id]) == 0 {
			blank++
			g[n.id] = []string{fmt.Sprintf("tv_blank.empty~%d", blank)}
		}
	}
}

func jsonText(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", xerrors.Wrap(err, "JSON の組み立て")
	}

	return string(b) + "\n", nil
}
