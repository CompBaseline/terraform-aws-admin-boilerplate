package main

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/atomicwrite"
	"scripts/lib/checksdecl"
	"scripts/lib/checkset"
	"scripts/lib/goimports"
	"scripts/lib/lintreport"
	"scripts/lib/makedb"
	"scripts/lib/xerrors"
)

// libPrefix は、検査の paths のうち導く部分の頭（導き方は [derivePaths]）。
const (
	libPrefix = "scripts/lib/"
	// scriptsDir は、道具の package のリポジトリ直下からの頭。
	scriptsDir = "scripts/"
	// dbSentinel は、make にデータベースだけを出させるための、どの規則にも無い入口。入口を名指すと、-q でも $(MAKE) を含む
	// recipe の行が実行される。
	dbSentinel = "__check_paths_db__"
)

// deriver は、検査 c の paths のあるべき並びを導き、導く途中で見つけた食い違いを文で返します。
type deriver func(repo string, c checksdecl.Check, db makedb.DB, tracked []string) (want, findings []string, err error)

var (
	toolGlob  = regexp.MustCompile(`^scripts/([a-z0-9-]+/[a-z0-9-]+)/\*\*$`)
	toolCall  = regexp.MustCompile(`(?:RUN|BUILD)_SCRIPT[A-Z_]*,([a-z0-9-]+/[a-z0-9-]+)`)
	toolPkg   = regexp.MustCompile(`^\./([a-z0-9-]+/[a-z0-9-]+)$`)
	errMakeDB = xerrors.New("make のデータベースを読めません")
)

// dbFunc は、リポジトリ repo の make のデータベースを返します。
type dbFunc func(repo string) (makedb.DB, error)

// makeDatabase は、`make -p -q RUNNER_MODE=host <dbSentinel>` の出力を読みます。入口が無いことによる終了だけを受け入れ、
// ほかの失敗は errMakeDB にする。
func makeDatabase(repo string) (makedb.DB, error) {
	cmd := exec.CommandContext(context.Background(), "make", "-p", "-q", runnerHost, dbSentinel)
	cmd.Dir = repo
	cmd.Env = childEnv(cmd.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil && !strings.Contains(stderr.String(), dbSentinel) {
		return makedb.DB{}, xerrors.Wrapf(errMakeDB, "%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	db, perr := makedb.Parse(stdout.String())
	if perr != nil {
		return makedb.DB{}, xerrors.Join(errMakeDB, perr)
	}
	return db, nil
}

// entryTargets は、workflow の make の起動の行 calls から、option と変数の代入を除いた入口を返します。
func entryTargets(calls []string) []string {
	var out []string
	for _, c := range calls {
		words := strings.Fields(c)
		for _, w := range words[1:] {
			if strings.HasPrefix(w, "-") || strings.Contains(w, "=") {
				continue
			}
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// checksetTargets は、recipe が検査の組の道具（release/check-set）を起動するとき、その組の入口を返します。組の名前は
// 規則の名前（-set $@）。
func checksetTargets(target string, recipe []string) ([]string, error) {
	if !strings.Contains(strings.Join(recipe, "\n"), "release/check-set") {
		return nil, nil
	}
	return checkset.Targets(target)
}

// derivePaths は、検査 c の paths を、手で書く部分（Terraform の木と scripts/lib の外）の並びのまま、検査が読む Terraform の木の
// 拡張子の glob（[planGlobs]）と、道具の import の閉包の scripts/lib の package を字の順に続けたものにして返します。道具は paths に名指したものと、
// workflow から辿った定義 walk の make の入口と go build が起動するもの。起動する道具が paths に無ければ、その文を findings に
// 返す —— 道具の入力が paths に無いと、その変更で検査が走らない。launched は起動する道具。make の定義は導かずに手で書き、
// 足りることは job-tools-lint が make の展開で確かめる。
func derivePaths(repo string, c checksdecl.Check, walk checksdecl.Run, db makedb.DB) (want, findings, launched []string, err error) {
	byTool, err := launchedTools(walk, db)
	if err != nil {
		return nil, nil, nil, err
	}
	launched = slices.Sorted(maps.Keys(byTool))
	manual, tools := splitManual(c.Paths)
	for _, t := range launched {
		if !slices.Contains(tools, t) {
			findings = append(findings, fmt.Sprintf("検査 %s の%s道具 %s が paths にありません（%s/** を足してください）", c.Name, byTool[t], t, t))
			tools = append(tools, t)
		}
	}
	if !slices.Contains(manual, "Makefile") {
		findings = append(findings, fmt.Sprintf("検査 %s は make の入口を起動するので、paths に Makefile が要ります", c.Name))
	}
	deps, err := goimports.Closure(repo, tools)
	if err != nil {
		return nil, nil, nil, xerrors.Join(errUnreadable, err)
	}
	globs, err := planGlobs(repo, c)
	if err != nil {
		return nil, nil, nil, err
	}
	want = append(slices.Clone(manual), globs...)
	for _, d := range deps {
		if strings.HasPrefix(d+"/", libPrefix) {
			want = append(want, d+"/**")
		}
	}
	return want, findings, launched, nil
}

// splitManual は、paths を、手で書く部分（Terraform の木と scripts/lib の外）と、そのうち名指した道具の package（scripts/<区分>/<道具>）に分けます。
func splitManual(paths []string) (manual, tools []string) {
	for _, p := range paths {
		if strings.HasPrefix(p, libPrefix) || isTreeGlob(p) {
			continue
		}
		manual = append(manual, p)
		if m := toolGlob.FindStringSubmatch(p); m != nil {
			tools = append(tools, scriptsDir+m[1])
		}
	}
	return manual, tools
}

// launchedTools は、workflow から辿った定義 walk の make の入口から辿った recipe と、go build が起動する道具の package を、起動の
// 仕方の文とともに返します。make の起動が1つも無ければ errUnreadable。
func launchedTools(walk checksdecl.Run, db makedb.DB) (map[string]string, error) {
	var runs, calls []string
	for _, f := range walk.Files {
		for _, r := range f.Runs {
			lines, err := makeCallLines(f.File, r)
			if err != nil {
				return nil, err
			}
			runs = append(runs, r)
			calls = append(calls, lines...)
		}
	}
	targets := entryTargets(calls)
	if len(targets) == 0 {
		return nil, xerrors.Wrapf(errUnreadable, "%s に make の起動がありません", walk.Files[0].File)
	}
	reach, err := db.Reach(targets, checksetTargets)
	if err != nil {
		return nil, xerrors.Join(errMakeDB, err)
	}
	launched := map[string]string{}
	for _, text := range reach.Texts {
		for _, m := range toolCall.FindAllStringSubmatch(text, -1) {
			launched[scriptsDir+m[1]] = "make の入口が起動する"
		}
	}
	for _, t := range goBuildTools(runs) {
		launched[t] = "workflow が go build で起動する"
	}
	return launched, nil
}

// derived は、ders の各検査の paths のあるべき並びを導き、導く途中の食い違いを blocking に、宣言と導いたものの違いを drift に
// 返します。
// 検査が宣言に無ければ errUnreadable —— 照らす相手が無いまま通さない。
func derived(repo string, decl checksdecl.Decl, db makedb.DB, tracked []string, ders map[string]deriver) (wants map[string][]string, blocking, drift []lintreport.Finding, err error) {
	wants = map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(ders)) {
		i := slices.IndexFunc(decl.Checks, func(c checksdecl.Check) bool { return c.Name == name })
		if i < 0 {
			return nil, nil, nil, xerrors.Wrapf(errUnreadable, "paths を導く検査 %s が宣言にありません", name)
		}
		want, msgs, err := ders[name](repo, decl.Checks[i], db, tracked)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, m := range msgs {
			blocking = append(blocking, lintreport.Finding{File: checksdecl.File, Line: 1, Message: m})
		}
		paths, err := comparedPaths(repo, decl.Checks[i], want)
		if err != nil {
			return nil, nil, nil, err
		}
		if !slices.Equal(paths, want) {
			drift = append(drift, lintreport.Finding{File: checksdecl.File, Line: 1, Message: fmt.Sprintf(
				"検査 %s の paths が、導いたものと違います（make check-paths-apply で書き直します）", name)})
		}
		wants[name] = want
	}
	return wants, blocking, drift, nil
}

// startingRecord は、立ち上げの間だけ木に在る、完成の木の記録です。
const startingRecord = ".github/starting-tree.json"

// comparedPaths は、検査 c の paths のうち、導いた並び want と比べるものを返します。立ち上げの途中の木では、root が呼ぶ usecase が
// 完成の木より少ないので、plan の検査の、want に余る拡張子の glob を除く。足りない glob は、途中の木でも違いになる。
func comparedPaths(repo string, c checksdecl.Check, want []string) ([]string, error) {
	if c.PlanEnv == "" {
		return c.Paths, nil
	}
	switch _, err := os.Stat(filepath.Join(repo, startingRecord)); {
	case xerrors.Is(err, os.ErrNotExist):
		return c.Paths, nil
	case err != nil:
		return nil, xerrors.Join(errUnreadable, err)
	}
	return slices.DeleteFunc(slices.Clone(c.Paths), func(p string) bool {
		return isTreeGlob(p) && !strings.HasSuffix(p, "/**") && !slices.Contains(want, p)
	}), nil
}

// apply は、wants が持つ各検査の paths をその値に替えて、宣言を書き直します。
func apply(repo string, decl checksdecl.Decl, wants map[string][]string) error {
	for i, c := range decl.Checks {
		if w, ok := wants[c.Name]; ok {
			decl.Checks[i].Paths = w
		}
	}
	raw, err := checksdecl.Format(decl)
	if err != nil {
		return err
	}
	if _, err := checksdecl.Parse(raw); err != nil {
		return xerrors.Join(errUnreadable, err)
	}
	if err := atomicwrite.Apply(map[string]string{filepath.Join(repo, checksdecl.File): string(raw)}, 0o644); err != nil {
		return xerrors.Wrapf(errUnreadable, "%s を書けません: %v", checksdecl.File, err)
	}
	return nil
}

// goBuildTools は、workflow の step の run のうち、コメントでない行の `go -C scripts build` が名指す package（./<区分>/<道具>）
// を、scripts からのパスで返します。1行に複数の package があれば全部を返す。
func goBuildTools(runs []string) []string {
	var out []string
	for _, run := range runs {
		for _, line := range strings.Split(run, "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "#") || !strings.Contains(t, "go -C scripts build") {
				continue
			}
			for _, w := range strings.Fields(t) {
				if m := toolPkg.FindStringSubmatch(w); m != nil && !slices.Contains(out, scriptsDir+m[1]) {
					out = append(out, scriptsDir+m[1])
				}
			}
		}
	}
	return out
}
