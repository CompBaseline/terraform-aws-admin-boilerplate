// Package main は、usecase の見本（reference）の plan から、公開する構成図を作るツール（ADR-0033）。
//
//	graph  図の宣言（docs/portal/diagrams.json）を plan と照らし、TerraVision の graph と注釈と、ページの材料を書く
//	draw   graph を、網につながないコンテナへ写して描き、画像を取り出す
//	page   図の材料、描いた図、README、アカウントの宣言から、公開するページを1枚の HTML に組む
//	check  見本を見分けられることを確かめてから、ページの形と値を検査し、検査したバイト列を公開の tar に入れる
//	released  起動の commit が公開済みの Release の1つであることを確かめ、版と commit を書く
//
// plan から部品を自動で選ぶと、線と部品が多すぎて読めない図になる。描く部品と線は人が宣言で選び、部品の数と属性は plan
// から取る。宣言と plan の食い違い（usecase の過不足、どちらとも宣言していない resource、plan で成り立たない線）は、
// 1つでも在れば何も書かずに落ちる。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"scripts/lib/atomicwrite"
	"scripts/lib/publishedrelease"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

const (
	toolName  = "arch-portal"
	filePerm  = 0o644
	planExt   = ".json"
	reference = "reference"
)

var errUsage = xerrors.New("usage: arch-portal graph -decl <file> -usecases <dir> -inputs <dir> -out <dir> | draw -graphs <dir> -iidfile <file> -out <dir> | page -graphs <dir> -images <dir> -usecases <dir> -publish true|false -release <file> -out <dir> | check -decl <file> -site <dir> -publish true|false -release <file> -out <file> | released -out <file>")

// deps は、ツールの外の依存です。root はリポジトリのルート。
type deps struct {
	root    string
	out     io.Writer
	log     io.Writer
	tool    toolFunc
	environ []string
	release publishedrelease.Runner
	// samples は、公開前の検査の見本。1つも無ければ、検査は落ちる。
	samples []sample
}

func main() {
	log.SetFlags(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], deps{root: ".", out: os.Stdout, log: os.Stderr, tool: command, environ: os.Environ(), release: publishedrelease.Host(""), samples: samples()})
	stop()
	if err != nil {
		log.Fatalf("%s: %v", toolName, err)
	}
}

func run(ctx context.Context, args []string, d deps) error {
	if len(args) == 0 {
		return errUsage
	}
	fs := flag.NewFlagSet(toolName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	values := map[string]*string{}
	names := map[string][]string{
		"graph":    {"decl", "usecases", "inputs", "out"},
		"draw":     {"graphs", "iidfile", "out"},
		"page":     {"graphs", "images", "usecases", "publish", "release", "out"},
		"check":    {"decl", "site", "publish", "release", "out"},
		"released": {"out"},
	}[args[0]]
	for _, n := range names {
		values[n] = fs.String(n, "", "")
	}
	if err := fs.Parse(args[1:]); err != nil || len(names) == 0 || fs.NArg() > 0 {
		return errUsage
	}
	for _, v := range values {
		if *v == "" {
			return errUsage
		}
	}
	switch args[0] {
	case "graph":
		return runGraph(d, *values["decl"], *values["usecases"], *values["inputs"], *values["out"])
	case "draw":
		return runDraw(ctx, d, *values["graphs"], *values["iidfile"], *values["out"])
	case "page":
		return runPage(d, *values["graphs"], *values["images"], *values["usecases"], *values["publish"], *values["release"], *values["out"])
	case "check":
		return runCheck(d, *values["decl"], *values["site"], *values["publish"], *values["release"], *values["out"])
	default:
		return runReleased(d, *values["out"])
	}
}

// runGraph は、宣言と plan を照らし、食い違いが無ければ図の材料を out に書きます。
func runGraph(d deps, declFile, usecases, inputs, out string) error {
	dc, err := readDecl(filepath.Join(d.root, declFile))
	if err != nil {
		return err
	}
	dirs, err := usecaseNames(filepath.Join(d.root, usecases))
	if err != nil {
		return err
	}
	plans, err := planNames(filepath.Join(d.root, inputs))
	if err != nil {
		return err
	}
	var p problems
	matchNames(&p, dc, dirs, plans)
	if err := p.err(errPlan); err != nil {
		return err
	}
	files, err := buildAll(dc, filepath.Join(d.root, inputs))
	if err != nil {
		return err
	}
	dst, err := workdir.Recreate(d.root, out)
	if err != nil {
		return xerrors.Join(errUsage, err)
	}
	changes := map[string]string{}
	graphs := 0
	for name, body := range files {
		changes[filepath.Join(dst, name)] = body
		if strings.HasSuffix(name, graphSuffix) {
			graphs++
		}
	}
	if err := atomicwrite.Apply(changes, filePerm); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "✅ %s graph: usecase %d 件を見本の plan と照らし、図 %d 件と表 %d 件の材料を %s に書きました\n",
		toolName, len(dc.Usecases), graphs, len(dc.Usecases)-graphs, out)

	return nil
}

// buildAll は、宣言の usecase をすべて plan と照らし、書くファイルの名前と中身を返します。食い違いはまとめて返す。
func buildAll(dc decl, inputs string) (map[string]string, error) {
	var p problems
	files := map[string]string{}
	pages := make([]page, 0, len(dc.Usecases))
	used := map[string]bool{}
	for _, u := range dc.Usecases {
		rs, err := readPlan(filepath.Join(inputs, u.Name+planExt))
		if err != nil {
			return nil, err
		}
		g := draw(&p, u, rs, dc.Omit, used)
		pages = append(pages, pageOf(u, g))
		if u.Form != formDiagram {
			continue
		}
		graph, notes, err := renderGraph(g)
		if err != nil {
			return nil, err
		}
		files[u.Name+graphSuffix], files[u.Name+annotationSuffix] = graph, notes
	}
	if len(files) == 0 {
		p.add("図にする usecase が1つもありません")
	}
	for _, o := range dc.Omit {
		if !used[o.Type] {
			p.add("共通の omit の %s は、どの usecase の plan にもありません", o.Type)
		}
	}
	if err := p.err(errPlan); err != nil {
		return nil, err
	}
	text, err := jsonText(pages)
	files[pagesFile] = text

	return files, err
}

func usecaseNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, xerrors.Join(errInput, xerrors.Wrap(err, dir))
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}

	return out, nil
}

func planNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, xerrors.Join(errInput, xerrors.Wrap(err, dir))
	}
	var out []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), planExt)
		if !ok || !e.Type().IsRegular() {
			return nil, xerrors.Wrapf(errInput, "%s に、plan でない %s があります", dir, e.Name())
		}
		out = append(out, name)
	}

	return out, nil
}

// matchNames は、usecase の一覧・宣言・plan の名前が1対1で一致することを確かめます。
func matchNames(p *problems, dc decl, dirs, plans []string) {
	if len(plans) == 0 {
		p.add("見本の plan が1件もありません")
	}
	declared := make([]string, 0, len(dc.Usecases))
	for _, u := range dc.Usecases {
		declared = append(declared, u.Name)
	}
	for _, c := range []struct {
		what        string
		names, want []string
	}{
		{"usecase %s が、図の宣言にありません", dirs, declared},
		{"図の宣言の %s が、usecase の一覧にありません", declared, dirs},
		{"usecase %s の見本（" + reference + "）の plan がありません", declared, plans},
		{"plan の %s が、図の宣言にありません", plans, declared},
	} {
		for _, n := range c.names {
			if !slices.Contains(c.want, n) {
				p.add(c.what, n)
			}
		}
	}
}
