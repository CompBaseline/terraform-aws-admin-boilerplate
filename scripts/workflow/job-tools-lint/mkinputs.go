package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"scripts/lib/checksdecl"
	"scripts/lib/checkset"
	"scripts/lib/checktriggers"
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
	// evalInclude は、include の行に出ない読み込みです。
	evalInclude = regexp.MustCompile(`\$[({]eval\s+[-s]?include\b`)
	// ruleLine は、規則の行です。1つ目の組は入口の並び。
	ruleLine = regexp.MustCompile(`^([^=:#]*)::?(?:[^=:]|$)`)
	// specialName は、recipe の行に出ない形で走らせ方を変える、make の特別な入口の名前です。
	specialName = regexp.MustCompile(`^\.[A-Z][A-Z_]*$`)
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
	if c.mks, err = includes(makefileName, string(raw)); err != nil {
		return nil, err
	}
	if len(c.mks) == 0 {
		return nil, xerrors.Wrapf(errMkInputs, "%s が %s の定義を1つも読み込みません", makefileName, mkDir)
	}
	return c, nil
}

// includes は、定義 file の中身 src が読み込む定義を、読む順に返します。`include <定義>` の1行の形でない読み込みは errMkInputs。
func includes(file, src string) ([]string, error) {
	var out []string
	raw := strings.Split(src, "\n")
	for i, l := range joinContinued(src) {
		unread := xerrors.Wrapf(errMkInputs, "%s:%d: 読み込む定義を読めません: %s", file, i+1, l)
		// define の本文では # の行も recipe の行も展開されるので、行の種類によらず見る。
		if evalInclude.MatchString(l) {
			return nil, unread
		}
		if strings.HasPrefix(l, "\t") || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		// 継続の行に分けた include は、without が外せない。
		if m := includeLine.FindStringSubmatch(l); m != nil && l == raw[i] {
			out = append(out, m[1])
		} else if includeAny.MatchString(l) {
			return nil, unread
		}
	}
	return out, nil
}

// nestedInclude は、定義 Parent が読み込む定義 File です。
type nestedInclude struct{ Parent, File string }

// nested は、Makefile が読み込む定義の中の include を、入れ子も辿って返します。
func (c *mkComparer) nested() ([]nestedInclude, error) {
	var out []nestedInclude
	seen := map[string]bool{}
	for queue := slices.Clone(c.mks); len(queue) > 0; queue = queue[1:] {
		m := queue[0]
		if seen[m] {
			continue
		}
		seen[m] = true
		raw, err := os.ReadFile(filepath.Join(c.exp.repo, filepath.FromSlash(m)))
		if err != nil {
			return nil, xerrors.Wrapf(errMkInputs, "%v", err)
		}
		in, err := includes(m, string(raw))
		if err != nil {
			return nil, err
		}
		for _, n := range in {
			out = append(out, nestedInclude{Parent: m, File: n})
		}
		queue = append(queue, in...)
	}
	return out, nil
}

// splitNested は、入れ子の include in のうち paths に無い定義を分けます。kept は、paths に在る定義が読み込むもの（文で返す）——
// 比べる両側に残るので、比較では違いが出ない。dropped は、ほかの定義だけが読み込むもの。
func splitNested(paths []string, in []nestedInclude) (kept, dropped []string) {
	covered := func(p string) bool { return checksdecl.Covered(paths, checksdecl.PathInput(p)) }
	for _, n := range in {
		switch {
		case covered(n.File):
		case covered(n.Parent):
			kept = append(kept, n.Parent+" が読み込む "+n.File+" が paths にありません")
		default:
			dropped = append(dropped, n.File)
		}
	}
	slices.Sort(dropped)
	return kept, slices.Compact(dropped)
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
	for i, inv := range invs {
		if msgs[i] == "" {
			continue
		}
		causes, err := c.causes(ctx, full, drop, inv)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("make %s の%s。単独で違いを起こす定義: %s", strings.Join(inv.Args, " "), msgs[i], causes), nil
	}
	return "", nil
}

// diff は、inv をそのままの引数と、環境変数を記録する入口を先頭に足した引数の両方で比べます。足した方では、MAKECMDGOALS を元の
// 入口に固定する —— 固定しないと、MAKECMDGOALS で分かれる定義が別の枝で展開される。
func (c *mkComparer) diff(ctx context.Context, full, reduced string, inv makeInvocation) (string, error) {
	// 起動が MAKECMDGOALS を自分で渡していれば、後ろの引数が勝つ。
	probe := slices.Concat([]string{probeGoal, "MAKECMDGOALS=" + strings.Join(goalsOf(inv), " ")}, inv.Args)
	for _, v := range []makeInvocation{inv, {Args: probe, Env: inv.Env}} {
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

// goalsOf は、inv の引数のうち、入口だけを返します。
func goalsOf(inv makeInvocation) []string {
	var out []string
	for _, a := range inv.Args {
		if !strings.HasPrefix(a, "-") && !makeVarAssign.MatchString(a) {
			out = append(out, a)
		}
	}
	return out
}

// causeName は、定義 mk だけを除いた Makefile を置く名前です。expandWith は Makefile のパスごとに展開を覚えるので、検査をまたいでも
// 同じ名前は同じ中身を指すようにする。
func causeName(mk string) string { return "without-" + strings.ReplaceAll(mk, "/", "_") }

// causes は、drop のうち、それ1つを除くだけで inv の展開が変わる定義を並べます。
func (c *mkComparer) causes(ctx context.Context, full string, drop []string, inv makeInvocation) (string, error) {
	var out []string
	for _, m := range drop {
		p, err := c.without(causeName(m), []string{m})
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

// readDB は、定義 drop を除いた make のデータベースを読みます。
func (c *mkComparer) readDB(ctx context.Context, name string, drop []string) (makedb.DB, error) {
	p, err := c.without(name, drop)
	if err != nil {
		return makedb.DB{}, err
	}
	x, err := c.exp.database(ctx, p)
	if err != nil {
		return makedb.DB{}, err
	}
	db, err := makedb.Parse(x)
	if err != nil {
		return makedb.DB{}, xerrors.Join(errMkInputs, err)
	}
	return db, nil
}

// specialDiff は、make の特別な入口（.IGNORE・.SILENT など）とその前提の違いを文で返します。.PHONY は、reached に当たる前提だけを
// 比べる。計算した名前も見えるように、字面でなくデータベースで比べる。
func specialDiff(full, reduced makedb.DB, reached []string) []string {
	deps := func(db makedb.DB, name string) string {
		r, ok := db.Rules[name]
		if !ok {
			return "無し"
		}
		ds := slices.Clone(r.Deps)
		if name == ".PHONY" {
			ds = slices.DeleteFunc(ds, func(d string) bool { return !slices.Contains(reached, d) })
		}
		slices.Sort(ds)
		return "[" + strings.Join(slices.Compact(ds), " ") + "]"
	}
	var out []string
	for _, n := range slices.Sorted(maps.Keys(full.Rules)) {
		if a, b := deps(full, n), deps(reduced, n); specialName.MatchString(n) && a != b {
			out = append(out, fmt.Sprintf("特別な入口 %s の前提が違います（全部: %s、paths だけ: %s）", n, a, b))
		}
	}
	return out
}

// compareSpecial は、定義 drop を除いたときの、特別な入口の違いを文で返します。違いが在れば、1つだけ除いても違いを起こす定義を添える。
func (c *mkComparer) compareSpecial(ctx context.Context, name string, full makedb.DB, drop, names []string) ([]string, error) {
	reduced, err := c.readDB(ctx, name, drop)
	if err != nil {
		return nil, err
	}
	diffs := specialDiff(full, reduced, names)
	if len(diffs) == 0 {
		return nil, nil
	}
	var by []string
	for _, d := range drop {
		one, err := c.readDB(ctx, causeName(d), []string{d})
		if err != nil {
			return nil, err
		}
		if len(specialDiff(full, one, names)) > 0 {
			by = append(by, d)
		}
	}
	out := make([]string, 0, len(diffs))
	for _, d := range diffs {
		out = append(out, "paths に無い make の定義が検査を変えます: "+d+"。単独で違いを起こす定義: "+strings.Join(by, " "))
	}
	return out, nil
}

// reached は、db の中で、invs の入口から辿れる入口と前提の名前を返します。
func reached(db makedb.DB, invs []makeInvocation) ([]string, error) {
	var goals, passed []string
	for _, inv := range invs {
		for _, a := range goalsOf(inv) {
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
		case m == nil && definesSpecial(l):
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

// definesSpecial は、行 l が .PHONY でない特別な入口の規則かを返します。条件の中の規則は specialDiff のデータベースに現れないことが
// あるので、字面でも見る。
func definesSpecial(l string) bool {
	m := ruleLine.FindStringSubmatch(l)
	return m != nil && slices.ContainsFunc(strings.Fields(m[1]), func(t string) bool { return t != ".PHONY" && specialName.MatchString(t) })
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

// checkMkInputs は、宣言の make の定義を絞る検査と部分について、make の展開が名指す入力が paths に在ることと、paths に無い make の定義を読まなくても、
// 検査が起動する make の展開・環境変数・終了が変わらないことを確かめ、食い違いを所見で返します。2つ目の値は比べた起動の数。
func checkMkInputs(ctx context.Context, exp *expander, decl checksdecl.Decl, makes []stepMake, tracked []string, dir string) ([]lintreport.Finding, int, error) {
	c, err := newMkComparer(exp, dir)
	if err != nil {
		return nil, 0, err
	}
	var out []lintreport.Finding
	count := 0
	known := checksdecl.TrackedNames(tracked)
	for _, ck := range decl.MkNarrowed() {
		msgs, n, err := c.check(ctx, decl, ck, makes, known)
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
func (c *mkComparer) check(ctx context.Context, decl checksdecl.Decl, ck checksdecl.MkUnit, makes []stepMake, known map[string]string) ([]string, int, error) {
	own, err := checkMakes(c.exp.repo, decl, ck, makes)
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
		if rootsElsewhere(ck.Check) && slices.Contains(rootNames, n) {
			continue
		}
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
	hidden, err := c.hidden(ctx, ck.Check, drop, walked)
	if err != nil {
		return nil, 0, err
	}
	msgs = append(msgs, hidden...)
	msg, err := c.compare(ctx, ck.Name, drop, invs)
	if err != nil {
		return nil, 0, err
	}
	if msg != "" {
		msgs = append(msgs, "paths に無い make の定義が検査を変えます: "+msg)
	}
	return msgs, len(invs), nil
}

// hidden は、定義 drop が、起動 walked の展開に出ない形で検査 ck を変える所を文で返します。
func (c *mkComparer) hidden(ctx context.Context, ck checksdecl.Check, drop []string, walked []makeInvocation) ([]string, error) {
	nested, err := c.nested()
	if err != nil {
		return nil, err
	}
	msgs, inner := splitNested(ck.Paths, nested)
	full, err := c.readDB(ctx, "full", nil)
	if err != nil {
		return nil, err
	}
	names, err := reached(full, walked)
	if err != nil {
		return nil, err
	}
	special, err := c.compareSpecial(ctx, ck.Name, full, drop, names)
	if err != nil {
		return nil, err
	}
	msgs = append(msgs, special...)
	for _, m := range slices.Concat(drop, inner) {
		raw, err := os.ReadFile(filepath.Join(c.exp.repo, filepath.FromSlash(m)))
		if err != nil {
			return nil, xerrors.Wrapf(errMkInputs, "%v", err)
		}
		for _, h := range hiddenForms(m, string(raw), names) {
			msgs = append(msgs, "paths に無い make の定義が、展開に出ない形で検査を変えます: "+h)
		}
	}
	return msgs, nil
}

// checkMakes は、makes のうち、検査 ck の workflow から辿る workflow の起動を返します。部分なら、if: でその部分を選ぶ step の起動
// だけを返す。composite action が make を起動するか、
// 起動が1つも無ければ errMkInputs —— 比べる相手が無いまま通さない。
func checkMakes(repo string, decl checksdecl.Decl, ck checksdecl.MkUnit, makes []stepMake) ([]stepMake, error) {
	r, err := checktriggers.WalkCheck(repo, decl, ck.Check)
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
		if files[m.Point.Job.File] && (ck.Part == "" || strings.Contains(m.Point.Step.If, "'"+ck.Part+"'")) {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, xerrors.Wrapf(errMkInputs, "%s に make の起動がありません", ck.Workflow)
	}
	return out, nil
}
