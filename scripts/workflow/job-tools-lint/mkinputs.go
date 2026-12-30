package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"scripts/lib/checksdecl"
	"scripts/lib/checkset"
	"scripts/lib/lintreport"
	"scripts/lib/makedb"
	"scripts/lib/xerrors"
)

const (
	makefileName = "Makefile"
	mkDir        = ".makefiles/"
	// probeGoal は、比べる定義の末尾に足す入口です。recipe に $(MAKE) を含むので、-n でも記録の役が受けて、recipe に届く
	// 環境変数を記録する。
	probeGoal = "job-tools-lint-env-probe"
	probeRule = "\n.PHONY: " + probeGoal + "\n" + probeGoal + ":\n\t@" + envProbePrefix + "$(MAKE)\n"
	// dbGoal は、データベースだけを出させるための、どの規則にも無い入口です。
	dbGoal = "job-tools-lint-no-such-goal"
	// modeVar は、道具をホストとコンテナのどちらで走らせるかを選ぶ make の変数です。
	modeVar = "RUNNER_MODE"
)

var (
	errMkInputs = xerrors.New("検査の paths と make の定義を照らせません")

	includeLine = regexp.MustCompile(`^include\s+(\.makefiles/\S+\.mk)\s*(?:#.*)?$`)
	includeAny  = regexp.MustCompile(`^\s*[-s]?include\b`)
	// shellAssign は、記録の役（SHELL）が隠すので、展開を比べても見えない代入です。
	shellAssign = regexp.MustCompile(`(?:^|[\s:])\.?SHELL(?:FLAGS)?\s*(?:::?|[?+!])?=`)
	// targetVar は、入口ごとの変数の代入です。1つ目の組は入口の並び。
	targetVar = regexp.MustCompile(`^([^\t#=:][^#=:]*?)\s*::?\s*(?:(?:export|private|override|unexport)\s+)*[A-Za-z_.][A-Za-z0-9_.-]*\s*(?:::?|[?+!])?=`)
	// specialRule は、recipe の行に出ない形で走らせ方を変える特別な入口です。
	specialRule = regexp.MustCompile(`^\.[A-Z][A-Z_]*\s*:`)
)

// mkComparer は、検査の paths に無い make の定義を読まなくても、その検査が起動する make が同じになるかを比べます。
type mkComparer struct {
	exp *expander
	dir string
	// makefile は Makefile の行、mks はそれが読み込む定義を読む順に持つ。
	makefile []string
	mks      []string

	mu   sync.Mutex
	memo map[string]expansion
}

// newMkComparer は、Makefile の include を読みます。dir は、比べる定義を書く一時のディレクトリ。`include <定義>` の1行の形
// でない include は、何を読むかが字面で決まらないので errMkInputs。
func newMkComparer(exp *expander, dir string) (*mkComparer, error) {
	raw, err := os.ReadFile(filepath.Join(exp.repo, makefileName))
	if err != nil {
		return nil, xerrors.Wrapf(errMkInputs, "%v", err)
	}
	c := &mkComparer{exp: exp, dir: dir, makefile: strings.Split(string(raw), "\n"), memo: map[string]expansion{}}
	for i, l := range c.makefile {
		if m := includeLine.FindStringSubmatch(l); m != nil {
			c.mks = append(c.mks, m[1])
		} else if includeAny.MatchString(l) {
			return nil, xerrors.Wrapf(errMkInputs, "%s:%d: 読み込む定義を読めません: %s", makefileName, i+1, l)
		}
	}
	if len(c.mks) == 0 {
		return nil, xerrors.Wrapf(errMkInputs, "%s が %s の定義を1つも読み込みません", makefileName, mkDir)
	}
	return c, nil
}

// without は、定義 drop を読み込まない Makefile を書き、そのパスを返します。行の位置を保つために、include の行は空にする。
func (c *mkComparer) without(name string, drop []string) (string, error) {
	lines := slices.Clone(c.makefile)
	for i, l := range lines {
		if m := includeLine.FindStringSubmatch(l); m != nil && slices.Contains(drop, m[1]) {
			lines[i] = ""
		}
	}
	d := filepath.Join(c.dir, name)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", xerrors.Wrapf(errMkInputs, "%v", err)
	}
	p := filepath.Join(d, makefileName)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+probeRule), 0o600); err != nil {
		return "", xerrors.Wrapf(errMkInputs, "%v", err)
	}
	return p, nil
}

// expandWith は、定義 makefile で inv を展開します。定義のパスは Makefile に戻す。
func (c *mkComparer) expandWith(ctx context.Context, makefile string, inv makeInvocation) (expansion, error) {
	key := makefile + "\x1d" + invKey(inv)
	c.mu.Lock()
	x, ok := c.memo[key]
	c.mu.Unlock()
	if ok {
		return x, nil
	}
	e := *c.exp
	e.makefile = makefile
	x, err := e.expandAny(ctx, inv)
	if err != nil {
		return expansion{}, err
	}
	fix := func(s string) string { return strings.ReplaceAll(s, makefile, makefileName) }
	for i := range x.Lines {
		x.Lines[i] = fix(x.Lines[i])
	}
	for i := range x.Records {
		x.Records[i] = fix(x.Records[i])
	}
	x.Failure = fix(x.Failure)
	c.mu.Lock()
	c.memo[key] = x
	c.mu.Unlock()
	return x, nil
}

// modes は、inv を、道具をホストで走らせる形とコンテナで走らせる形の両方にして返します。
func modes(inv makeInvocation) []makeInvocation {
	var rest []string
	for _, a := range inv.Args {
		if !strings.HasPrefix(a, modeVar+"=") {
			rest = append(rest, a)
		}
	}
	out := make([]makeInvocation, 0, 2)
	for _, m := range []string{"host", "container"} {
		out = append(out, makeInvocation{Args: append(slices.Clone(rest), modeVar+"="+m), Env: inv.Env})
	}
	return out
}

// diffExpansion は、2つの展開の最初の違いを文で返します。同じなら空。
func diffExpansion(full, reduced expansion) string {
	if full.Failure != reduced.Failure {
		return fmt.Sprintf("終了が違います（全部: %q、paths だけ: %q）", full.Failure, reduced.Failure)
	}
	for _, p := range []struct {
		what string
		a, b []string
	}{{"recipe の行", full.Lines, reduced.Lines}, {"SHELL に渡るコマンドか環境変数", full.Records, reduced.Records}} {
		if l, r, ok := firstDiff(p.a, p.b); ok {
			return fmt.Sprintf("%sが違います（全部: %q、paths だけ: %q）", p.what, l, r)
		}
	}
	return ""
}

// firstDiff は、2つの並びの最初に違う要素を返します。複数行の要素は、違う行だけを返す。
func firstDiff(a, b []string) (l, r string, ok bool) {
	at := func(xs []string, i int) string {
		if i < len(xs) {
			return xs[i]
		}
		return ""
	}
	for i := range max(len(a), len(b)) {
		l, r := at(a, i), at(b, i)
		if l == r && i < len(a) && i < len(b) {
			continue
		}
		la, lb := strings.Split(l, "\n"), strings.Split(r, "\n")
		if len(la) > 1 || len(lb) > 1 {
			if l, r, ok := firstDiff(la, lb); ok {
				return l, r, true
			}
		}
		return l, r, true
	}
	return "", "", false
}

// compare は、invs の各起動を、全部の定義と drop を除いた定義で展開し、最初の違いを文で返します。違いがあれば、1つだけ除いても
// 違いを起こす定義を添える。同じなら空。
func (c *mkComparer) compare(ctx context.Context, name string, drop []string, invs []makeInvocation) (string, error) {
	full, err := c.without("full", nil)
	if err != nil {
		return "", err
	}
	reduced, err := c.without(name, drop)
	if err != nil {
		return "", err
	}
	msgs := make([]string, len(invs))
	errs := make([]error, len(invs))
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	var wg sync.WaitGroup
	for i, inv := range invs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			msgs[i], errs[i] = c.diff(ctx, full, reduced, inv)
		}()
	}
	wg.Wait()
	if err := xerrors.Join(errs...); err != nil {
		return "", err
	}
	for i, msg := range msgs {
		if msg == "" {
			continue
		}
		causes, err := c.causes(ctx, full, drop, invs[i])
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("make %s の%s。単独で違いを起こす定義: %s", strings.Join(invs[i].Args, " "), msg, causes), nil
	}
	return "", nil
}

// diff は、inv をそのままの引数と、環境変数を記録する入口を先頭に足した引数の両方で比べます。足した引数だけで比べると、
// MAKECMDGOALS で分かれる定義が別の枝で展開される。
func (c *mkComparer) diff(ctx context.Context, full, reduced string, inv makeInvocation) (string, error) {
	for _, v := range []makeInvocation{inv, {Args: append([]string{probeGoal}, inv.Args...), Env: inv.Env}} {
		a, err := c.expandWith(ctx, full, v)
		if err != nil {
			return "", err
		}
		b, err := c.expandWith(ctx, reduced, v)
		if err != nil {
			return "", err
		}
		if msg := diffExpansion(a, b); msg != "" {
			return msg, nil
		}
	}
	return "", nil
}

// causes は、drop のうち、それ1つを除くだけで inv の展開が変わる定義を並べます。
func (c *mkComparer) causes(ctx context.Context, full string, drop []string, inv makeInvocation) (string, error) {
	var out []string
	for i, m := range drop {
		p, err := c.without(fmt.Sprintf("cause-%d", i), []string{m})
		if err != nil {
			return "", err
		}
		msg, err := c.diff(ctx, full, p, inv)
		if err != nil {
			return "", err
		}
		if msg != "" {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return "なし（組み合わせで変わります）", nil
	}
	return strings.Join(out, "、"), nil
}

// reached は、invs の入口から辿れる入口と前提の名前を返します。
func (c *mkComparer) reached(ctx context.Context, invs []makeInvocation) ([]string, error) {
	x, err := c.exp.database(ctx)
	if err != nil {
		return nil, err
	}
	db, err := makedb.Parse(x)
	if err != nil {
		return nil, xerrors.Join(errMkInputs, err)
	}
	var goals, passed []string
	for _, inv := range invs {
		for _, a := range inv.Args {
			if strings.HasPrefix(a, "-") || makeVarAssign.MatchString(a) {
				continue
			}
			// 組のゴールは型の規則（check-set-passed/%: %）で、データベースの入口に名前が無い。
			t, ok := strings.CutPrefix(a, checkset.PassedPrefix)
			if ok {
				passed = append(passed, a)
			}
			goals = append(goals, t)
		}
	}
	r, err := db.Reach(goals, func(target string, recipe []string) ([]string, error) {
		if !strings.Contains(strings.Join(recipe, "\n"), "release/check-set") {
			return nil, nil
		}
		return checkset.Targets(target)
	})
	if err != nil {
		return nil, xerrors.Join(errMkInputs, err)
	}
	return append(r.Targets, passed...), nil
}

// hiddenForms は、定義 mk の中の、展開を比べても違いが見えない形を文で返します。reached は検査から辿れる入口。
func hiddenForms(mk, src string, reached []string) []string {
	var out []string
	for i, l := range joinContinued(src) {
		if strings.HasPrefix(l, "\t") || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		at := func(why string) { out = append(out, fmt.Sprintf("%s:%d: %s", mk, i+1, why)) }
		switch m := targetVar.FindStringSubmatch(l); {
		case m == nil && shellAssign.MatchString(l):
			at("SHELL か .SHELLFLAGS を変えます")
		case specialRule.MatchString(l) && !strings.HasPrefix(l, ".PHONY"):
			at("特別な入口を定義します")
		case m != nil:
			if t := touches(m[1], reached); t != "" {
				at("検査が走らせる入口 " + t + " の変数を定義します")
			}
		}
	}
	return out
}

// joinContinued は、src の行を、\ の継続をつないで返します。つないだ後ろの行は空にして、行の位置を保つ。
func joinContinued(src string) []string {
	lines := strings.Split(src, "\n")
	for i := len(lines) - 2; i >= 0; i-- {
		if strings.HasSuffix(lines[i], "\\") {
			lines[i] = strings.TrimSuffix(lines[i], "\\") + " " + strings.TrimSpace(lines[i+1])
			lines[i+1] = ""
		}
	}
	return lines
}

// touches は、入口の並び targets のうち、reached に当たるものを1つ返します。計算される名前は、何に当たるかが決まらないので
// そのまま返す。無ければ空。
func touches(targets string, reached []string) string {
	if strings.Contains(targets, "$") {
		return targets
	}
	for _, t := range strings.Fields(targets) {
		pre, post, pattern := strings.Cut(t, "%")
		if slices.ContainsFunc(reached, func(r string) bool {
			if !pattern {
				return r == t
			}
			return len(r) > len(pre)+len(post) && strings.HasPrefix(r, pre) && strings.HasSuffix(r, post)
		}) {
			return t
		}
	}
	return ""
}

// checkMkInputs は、宣言の絞る検査について、make の展開が名指す入力が paths に在ることと、paths に無い make の定義を読まなくても、
// 検査が起動する make の展開・環境変数・終了が変わらないことを確かめ、食い違いを所見で返します。2つ目の値は比べた起動の数。
func checkMkInputs(ctx context.Context, exp *expander, decl checksdecl.Decl, makes []stepMake, tracked []string, dir string) ([]lintreport.Finding, int, error) {
	c, err := newMkComparer(exp, dir)
	if err != nil {
		return nil, 0, err
	}
	var out []lintreport.Finding
	count := 0
	known := checksdecl.TrackedNames(tracked)
	for _, ck := range decl.Narrowed() {
		msgs, n, err := c.check(ctx, ck, makes, known)
		if err != nil {
			return nil, 0, xerrors.Wrapf(err, "検査 %s", ck.Name)
		}
		count += n
		for _, m := range msgs {
			out = append(out, lintreport.Finding{File: checksdecl.File, Line: 1, Message: "検査 " + ck.Name + ": " + m})
		}
	}
	return out, count, nil
}

// check は、検査 ck の paths に無い定義と、検査の make の展開が名指すのに paths に無い入力を、文で返します。2つ目の値は
// 比べた起動の数。
func (c *mkComparer) check(ctx context.Context, ck checksdecl.Check, makes []stepMake, known map[string]string) ([]string, int, error) {
	own, err := checkMakes(c.exp.repo, ck.Workflow, makes)
	if err != nil {
		return nil, 0, err
	}
	a := newAnalyzer(c.exp)
	for _, m := range own {
		if _, err := a.needsOf(ctx, m.Inv); err != nil {
			return nil, 0, err
		}
	}
	var walked, invs []makeInvocation
	var lines []string
	for _, w := range a.walked {
		walked = append(walked, w.Inv)
		invs = append(invs, modes(w.Inv)...)
		lines = append(lines, w.Lines...)
	}
	var msgs []string
	for _, n := range uncoveredInputs(ck.Paths, lineInputs(lines, known)) {
		msgs = append(msgs, "make の展開が名指す "+n+" が paths にありません")
	}
	if checksdecl.Covered(ck.Paths, checksdecl.PathInput(mkDir)) {
		return msgs, 0, nil
	}
	var drop []string
	for _, m := range c.mks {
		if !checksdecl.Covered(ck.Paths, checksdecl.PathInput(m)) {
			drop = append(drop, m)
		}
	}
	reached, err := c.reached(ctx, walked)
	if err != nil {
		return nil, 0, err
	}
	for _, m := range drop {
		raw, err := os.ReadFile(filepath.Join(c.exp.repo, filepath.FromSlash(m)))
		if err != nil {
			return nil, 0, xerrors.Wrapf(errMkInputs, "%v", err)
		}
		for _, h := range hiddenForms(m, string(raw), reached) {
			msgs = append(msgs, "paths に無い make の定義が、展開に出ない形で検査を変ええます: "+h)
		}
	}
	msg, err := c.compare(ctx, ck.Name, drop, invs)
	if err != nil {
		return nil, 0, err
	}
	if msg != "" {
		msgs = append(msgs, "paths に無い make の定義が検査を変えます: "+msg)
	}
	return msgs, len(invs), nil
}

// checkMakes は、makes のうち、workflow とそこから辿る再利用の workflow の起動を返します。composite action が make を起動するか、
// 起動が1つも無ければ errMkInputs —— 比べる相手が無いまま通さない。
func checkMakes(repo, workflow string, makes []stepMake) ([]stepMake, error) {
	r, err := checksdecl.WalkRun(repo, workflow)
	if err != nil {
		return nil, xerrors.Join(errMkInputs, err)
	}
	files := map[string]bool{}
	for _, f := range r.Files {
		if f.UsesMake && !strings.HasPrefix(f.File, defaultWorkflowsDir+"/") {
			return nil, xerrors.Wrapf(errMkInputs, "%s の make の起動は読めません", f.File)
		}
		files[f.File] = true
	}
	var out []stepMake
	for _, m := range makes {
		if files[m.Point.Job.File] {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, xerrors.Wrapf(errMkInputs, "%s に make の起動がありません", workflow)
	}
	return out, nil
}
