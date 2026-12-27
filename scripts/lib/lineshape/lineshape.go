// Package lineshape は、commit の木が、線の検証と取り除きの検証をどの形で持つかを決める（ADR-0603 決定31）。デプロイ
// ブランチの受付と、線への Pull Request の互換の検査が、同じ判定を使う。
package lineshape

import (
	"encoding/json"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

// 形を決めるファイルの位置。
const (
	workflows = ".github/workflows/"
	// VerifyWorkflow は、取り除きの検査の結果も受け取る線の検証。
	VerifyWorkflow = "line-verify.yaml"
	// GateWorkflow は、取り除きの検証を別に持つ木の線の検証。
	GateWorkflow = "line-gate.yaml"
	// RemovalWorkflow は、取り除きの検査をまとめて走らせる workflow。
	RemovalWorkflow = "removal-gate.yaml"
)

// remover:replace-begin

// toolDirs は、取り除く道具の置き場。
var toolDirs = []string{"scripts/release/sample-remove/"}

// remover:replace-with
// = // toolDirs は、取り除く道具の置き場。空なので、取り除きの検証を別に持つ木は、どの形でもない。
// = var toolDirs []string
// remover:replace-end

// Shape は、木の形。ゼロ値はどの形でもない。
type Shape int

const (
	// Bundled は、VerifyWorkflow が取り除きの検査の結果も受け取る木と、その形で取り除く道具を外した木。
	Bundled Shape = iota + 1
	// Separate は、取り除きの検証を、線の検証と別に、手動の起動の run で持つ木。
	Separate
	// Stripped は、Separate から取り除く道具を外した木。
	Stripped
)

// ErrShape は、木がどの形でもないことを表す。
var ErrShape = xerrors.New("線の検証と取り除きの検証の形を決められない木です（ADR-0603 決定31）")

// ErrRead は、形を決めるファイルを木から読めないことを表す。
var ErrRead = xerrors.New("線の検証の形を決めるファイルを読めません")

// LineWorkflow は、形 s の木の線の検証の workflow のファイル名を返す。どの形でもなければ空。
func (s Shape) LineWorkflow() string {
	switch s {
	case Bundled:
		return VerifyWorkflow
	case Separate, Stripped:
		return GateWorkflow
	default:
		return ""
	}
}

// facts は、木から読んだ、形を決める事実。
type facts struct {
	verify, gate, removal, tool, selects bool
	push, dispatch                       bool
}

// shape は、事実の組から形を決める。どの形でもなければ ErrShape。
func (f facts) shape() (Shape, error) {
	bare := !f.tool && !f.removal && !f.selects
	switch {
	case f.verify && !f.gate && (bare || f.tool && f.removal && f.push && !f.dispatch):
		return Bundled, nil
	case f.gate && !f.verify && f.tool && f.removal && f.dispatch && !f.push:
		return Separate, nil
	case f.gate && !f.verify && bare:
		return Stripped, nil
	}
	return 0, xerrors.Wrapf(ErrShape, "%s %t・%s %t・%s %t（push %t・workflow_dispatch %t）・取り除く道具 %t・取り除きの検査の宣言 %t",
		VerifyWorkflow, f.verify, GateWorkflow, f.gate, RemovalWorkflow, f.removal, f.push, f.dispatch, f.tool, f.selects)
}

// Of は、commit sha の木の形を返す。run は git を起動して標準出力を返す。木か、形を決めるファイルを読めなければ ErrRead、
// どの形でもなければ ErrShape。
func Of(run func(args ...string) (string, error), sha string) (Shape, error) {
	listing, err := run("ls-tree", "-r", "-z", "--full-tree", sha)
	if err != nil {
		return 0, xerrors.Wrapf(ErrRead, "%s の木: %v", sha, err)
	}
	blobs, tool, err := entries(listing)
	if err != nil {
		return 0, err
	}
	f := facts{tool: tool}
	_, f.verify = blobs[workflows+VerifyWorkflow]
	_, f.gate = blobs[workflows+GateWorkflow]
	read := func(p string) (string, error) {
		body, err := run("cat-file", "blob", blobs[p])
		if err != nil {
			return "", xerrors.Wrapf(ErrRead, "%s: %v", p, err)
		}
		return body, nil
	}
	if _, f.removal = blobs[workflows+RemovalWorkflow]; f.removal {
		body, err := read(workflows + RemovalWorkflow)
		if err != nil {
			return 0, err
		}
		names, err := events(body)
		if err != nil {
			return 0, xerrors.Wrapf(ErrRead, "%s: %v", RemovalWorkflow, err)
		}
		f.push, f.dispatch = slices.Contains(names, "push"), slices.Contains(names, "workflow_dispatch")
	}
	if _, ok := blobs[checksdecl.File]; !ok {
		return 0, xerrors.Wrapf(ErrRead, "%s がありません", checksdecl.File)
	}
	body, err := read(checksdecl.File)
	if err != nil {
		return 0, err
	}
	if f.selects, err = hasSelect(body); err != nil {
		return 0, err
	}
	return f.shape()
}

// entries は、`git ls-tree -r -z` の出力から、形を決めるファイルの blob と、取り除く道具が在るかを返す。形を決めるファイルが
// 通常のファイルでないか、項目を読めなければ ErrRead。
func entries(listing string) (map[string]string, bool, error) {
	wanted := []string{workflows + VerifyWorkflow, workflows + GateWorkflow, workflows + RemovalWorkflow, checksdecl.File}
	blobs := map[string]string{}
	tool := false
	for _, rec := range strings.Split(strings.TrimSuffix(listing, "\x00"), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, false, xerrors.Wrapf(ErrRead, "木の項目 %q", rec)
		}
		tool = tool || slices.ContainsFunc(toolDirs, func(d string) bool { return strings.HasPrefix(name, d) })
		if !slices.Contains(wanted, name) {
			continue
		}
		if f[0] != "100644" && f[0] != "100755" {
			return nil, false, xerrors.Wrapf(ErrRead, "%s が通常のファイルではありません（mode %s）", name, f[0])
		}
		blobs[name] = f[2]
	}
	return blobs, tool, nil
}

// events は、workflow の本文 src の on: のイベントの名前を返す。on: の3つの書き方のどれでもなければ誤り。
func events(src string) ([]string, error) {
	var w struct {
		On yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal([]byte(src), &w); err != nil {
		return nil, err
	}
	var nodes []*yaml.Node
	switch w.On.Kind {
	case yaml.ScalarNode:
		nodes = []*yaml.Node{&w.On}
	case yaml.SequenceNode:
		nodes = w.On.Content
	case yaml.MappingNode:
		for i := 0; i < len(w.On.Content); i += 2 {
			nodes = append(nodes, w.On.Content[i])
		}
	default:
		return nil, xerrors.New("on: を読めません")
	}
	names := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
			return nil, xerrors.Newf("on: の %d 行目をイベントの名前として読めません", n.Line)
		}
		names = append(names, n.Value)
	}
	return names, nil
}

// hasSelect は、検査の宣言の本文 src に、取り除きに関わるかで選ぶ検査が在るかを返す。[checksdecl.Parse] を使わない。受付は
// デプロイブランチの先頭のコードで動くので、知らない鍵を拒むと、宣言に鍵を足した commit を昇格できなくなる。
func hasSelect(src string) (bool, error) {
	var d struct {
		Checks []struct {
			Select *json.RawMessage `json:"select"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(src), &d); err != nil {
		return false, xerrors.Wrapf(ErrRead, "%s: %v", checksdecl.File, err)
	}
	if len(d.Checks) == 0 {
		return false, xerrors.Wrapf(ErrRead, "%s に検査がありません", checksdecl.File)
	}
	for _, c := range d.Checks {
		if c.Select != nil {
			return true, nil
		}
	}
	return false, nil
}
