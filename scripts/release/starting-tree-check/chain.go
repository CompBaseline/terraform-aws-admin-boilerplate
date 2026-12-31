package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

// makeTimeout は、段の変更なら、作り直しまでを含みます。
const makeTimeout = 10 * time.Minute

const (
	chainLine    = "line"
	chainChange  = "change"
	ownersFile   = ".github/CODEOWNERS"
	notesDir     = ".github/release"
	detectorFile = "tmp/detectors.txt"
	chainOwner   = "@example-owner"
	quiet        = "--quiet"
	revParse     = "rev-parse"
)

var errChain = xerrors.New("❌ 立ち上げのすべての段を続けて作れません")

// chain は、続けて作る列の途中の状態です。
type chain struct {
	// dir は変更を重ねる clone、side は木を照らすための、同じ clone の別の作業ツリー。
	dir, side string
	exe       runner
	w         io.Writer
	// base は元の完成の木、complete は所有者を替えた後の完成の木の commit。
	base, complete string
	user, origin   values
	// tips は、step ごとの、変更を入れる前と後の線の先端。
	tips map[string][2]string
}

// runChain は、root の HEAD の完成の木の写しの上で、開始の木から完成の木に戻るまでの変更を、手順書の順に1つずつ merge commit で重ね、変更ごとに照らします。
// root の木は変えません。rows が空でなければ、段ごとの行の木の hash とも照らします。
func runChain(root, rows string, steps []chainStep, exe runner, w io.Writer) error {
	if len(steps) == 0 {
		return xerrors.Wrap(errChain, "変更が0件です")
	}

	hashes, err := rowHashes(rows, allRows())
	if err != nil {
		return err
	}

	work, cleanup, err := workdir.Temp("", workPrefix)
	if err != nil {
		return xerrors.Join(errRead, err)
	}

	defer cleanup()

	c := &chain{dir: filepath.Join(work, "tree"), side: filepath.Join(work, "side"), exe: exe, w: w, tips: map[string][2]string{}}
	if err := c.open(root); err != nil {
		return err
	}

	for i, s := range steps {
		if err := c.add(s, wantState(steps, i)); err != nil {
			return xerrors.Wrapf(err, "%d 番目の変更（%s）", i+1, s)
		}
	}

	return c.settle(steps, hashes)
}

// settle は、すべての変更を入れた後の、履歴と、最後の木と、段ごとの行の木を照らします。
func (c *chain) settle(steps []chainStep, hashes map[string][2]string) error {
	if err := c.history(steps); err != nil {
		return err
	}

	if err := c.finish(); err != nil {
		return err
	}

	return c.compareRows(steps, hashes)
}

func (c *chain) git(args ...string) (string, error) {
	out, err := c.exe(c.dir, "git", args...)
	if err != nil {
		return "", xerrors.Join(errChain, err)
	}

	return strings.TrimSpace(out), nil
}

// make は、外側の make の変数と並列の指定を継がせずに、clone の入口を打ちます。
func (c *chain) make(args ...string) error {
	argv := append([]string{"-c", `exec "$@" >&2`, "sh", "env", "-u", "MAKEFLAGS", "-u", "MFLAGS", "-u", "MAKELEVEL"}, "make")
	argv = append(argv, args...)
	// *_BASE は、環境から継がれると、clone の外の木を整形し、照らす。
	argv = append(argv, "RUNNER_MODE=host", "TF_BASE=.", "RT_BASE=.", "RO_BASE=.", "IC_BASE=.")

	// 道具の検査の所見は、標準出力に出る。
	_, err := c.exe(c.dir, shell, argv...)
	if err != nil {
		return xerrors.Join(errChain, err)
	}

	return nil
}

func (c *chain) open(root string) error {
	if _, err := c.exe(root, "git", "clone", quiet, "--config", "core.hooksPath=/dev/null", ".", c.dir); err != nil {
		return xerrors.Join(errChain, err)
	}

	for _, args := range [][]string{
		{"config", "user.name", "chain"},
		{"config", "user.email", "chain@example.invalid"},
		{"config", "commit.gpgsign", "false"},
		{"config", "maintenance.auto", "false"},
		{"switch", quiet, "-C", chainLine},
		{"worktree", "add", quiet, "--detach", c.side},
	} {
		if _, err := c.git(args...); err != nil {
			return err
		}
	}

	base, err := c.git(revParse, "HEAD")
	if err != nil {
		return err
	}

	t, err := loadStage(c.dir, base, stageComplete, c.exe)
	if err != nil {
		return err
	}

	c.base = base
	c.origin, c.user, err = valuesOf(t)

	return err
}

// add は、変更 s を1つ作って線へ merge し、変わったものと、後の木の状態を照らします。
func (c *chain) add(s chainStep, want string) error {
	tip, err := c.git(revParse, "HEAD")
	if err != nil {
		return err
	}

	if _, err := c.git("switch", quiet, "-c", chainChange); err != nil {
		return err
	}

	if err := c.apply(s); err != nil {
		return err
	}

	for _, args := range [][]string{
		{"add", "--all"},
		{"commit", quiet, "-m", s.String()},
		{"switch", quiet, chainLine},
		{"merge", quiet, "--no-ff", "-m", s.String(), chainChange},
		{"branch", quiet, "-d", chainChange},
	} {
		if _, err := c.git(args...); err != nil {
			return err
		}
	}

	merged, err := c.git(revParse, "HEAD", "HEAD^1")
	if err != nil {
		return err
	}

	head, first, _ := strings.Cut(merged, "\n")
	if first != tip {
		return xerrors.Wrapf(errChain, "merge commit の第1親が %s で、直前の線の先端 %s と違います", first, tip)
	}

	if err := c.verify(s, tip, want); err != nil {
		return err
	}

	c.tips[s.String()] = [2]string{tip, head}
	if s.op == opOwners {
		c.complete = head
	}

	_, _ = fmt.Fprintf(c.w, "✅ %s\n", s)

	return nil
}

func (c *chain) verify(s chainStep, tip, want string) error {
	raw, err := c.exe(c.dir, "git", "-c", "core.quotePath=false", "diff-tree", "-r", "--raw", "--no-renames", "--no-abbrev", tip, "HEAD")
	if err != nil {
		return xerrors.Join(errChain, err)
	}

	changes, bad := parseRaw(raw)

	t, kind, err := loadTree(c.dir, "", c.exe)
	if err != nil {
		return err
	}

	got, more := stateOf(t, kind)
	bad = slices.Concat(bad, more, changeFindings(s, changes))

	if raw == "" {
		bad = append(bad, "変更したはずなのに、git の差分が0件です")
	}

	if len(more) == 0 && got != want {
		bad = append(bad, fmt.Sprintf("木の状態が違います\n      在るべき状態: %s\n      いまの状態:   %s", want, got))
	}

	bad = append(bad, c.origin.remains(t, c.user, c.done(s, "admin: "+opValues), c.done(s, logArchive+": "+opConfig))...)

	if c.done(s, "admin: "+opSlack) && !c.user.sendsTo(t[adminMainFile]) {
		bad = append(bad, adminMainFile+" の Slack の宛先が、利用者の値ではありません")
	}

	if err := verdict(bad); err != nil {
		return err
	}

	switch s.op {
	case opStart:
		if err := runCompare(c.dir, tip, c.exe, io.Discard); err != nil {
			return err
		}
	case stageOp(3):
		if err := runPlaced(c.dir, s.env, c.complete, tip, c.exe, io.Discard); err != nil {
			return err
		}
	}

	return runCheck(c.dir, tip, c.exe, io.Discard)
}

// done は、s の後の木が、変更 name を含むかです。
func (c *chain) done(s chainStep, name string) bool {
	_, ok := c.tips[name]

	return ok || s.String() == name
}

// history は、線の履歴に在る merge commit が、steps と同じ順で1つずつかを見ます。
func (c *chain) history(steps []chainStep) error {
	out, err := c.git("log", "--first-parent", "--reverse", "--format=%s", "--min-parents=2", c.base+".."+chainLine)
	if err != nil {
		return err
	}

	want := make([]string, 0, len(steps))
	for _, s := range steps {
		want = append(want, s.String())
	}

	if got := strings.Split(out, "\n"); !slices.Equal(got, want) {
		return xerrors.Wrapf(errChain, "線の履歴の変更が、手順書の順と違います\n在るべき順: %s\n履歴の順: %s", strings.Join(want, "、"), strings.Join(got, "、"))
	}

	return nil
}

func (c *chain) finish() error {
	want, err := c.sideTree(c.complete, func() error {
		if err := pruneNotes(c.side); err != nil {
			return err
		}

		return c.rewrite(c.origin, c.user, true, true)
	})
	if err != nil {
		return err
	}

	got, err := treeID(c.dir, "HEAD", c.exe)
	if err != nil {
		return err
	}

	if got != want {
		files, err := c.git("diff", "--name-status", "--no-renames", want, got)
		if err != nil {
			return err
		}

		return xerrors.Join(errDiffers, xerrors.Newf("最後の木が、利用者の変更だけを当てた完成の木と違います:\n%s", files))
	}

	_, _ = fmt.Fprintln(c.w, "✅ 最後の木は、利用者の変更だけを当てた完成の木と、すべてのファイルで同じです")

	return nil
}

func (c *chain) sideTree(commit string, edit func() error) (string, error) {
	if _, err := c.exe(c.side, "git", "checkout", quiet, "--force", "--detach", commit); err != nil {
		return "", xerrors.Join(errChain, err)
	}

	if err := edit(); err != nil {
		return "", err
	}

	if _, err := c.exe(c.side, "git", "add", "--all"); err != nil {
		return "", xerrors.Join(errChain, err)
	}

	out, err := c.exe(c.side, "git", "write-tree")
	if err != nil {
		return "", xerrors.Join(errChain, err)
	}

	return strings.TrimSpace(out), nil
}

// rewrite は、照らすための作業ツリーの from の値を to の値へ替えます。Slack の宛先は、どちらの向きでも替えます。
func (c *chain) rewrite(from, to values, owner, detectors bool) error {
	swap := from.to(to, owner, detectors)

	files, err := valueFiles(c.side)
	if err != nil {
		return err
	}

	for _, f := range files {
		if err := rewriteFile(filepath.Join(c.side, f), swap); err != nil {
			return err
		}
	}

	return rewriteFile(filepath.Join(c.side, adminMainFile), from.toSlack(to))
}

// rowKey は、段ごとの行の木の hash を、job の出力が持つ名前です。
func rowKey(r row) string {
	key := fmt.Sprintf("tree-%s-%d", r.Env, r.Stage)
	if r.Ledger {
		key += "-ledger"
	}

	return key
}

var rowValue = regexp.MustCompile(`^([0-9a-f]{40}) ([0-9a-f]{40})$`)

// rowHashes は、段ごとの行が出した、始まりの木と終わりの木の hash を読みます。1行でも欠けるか、知らない名前が在れば errRows です。空の入力は、照らさないという指定です。
func rowHashes(src string, all []row) (map[string][2]string, error) {
	if src == "" {
		return nil, nil
	}

	var in map[string]string
	if err := json.Unmarshal([]byte(src), &in); err != nil {
		return nil, xerrors.Wrapf(errRows, "段ごとの行の出力を読めません: %v", err)
	}

	out := map[string][2]string{}

	for _, r := range all {
		m := rowValue.FindStringSubmatch(in[rowKey(r)])
		if m == nil {
			return nil, xerrors.Wrapf(errRows, "%s の木の hash がありません: %q", r, in[rowKey(r)])
		}

		out[rowKey(r)] = [2]string{m[1], m[2]}
	}

	for key := range in {
		if _, ok := out[key]; !ok {
			return nil, xerrors.Wrapf(errRows, "知らない行の出力です: %s", key)
		}
	}

	return out, nil
}

// span は、行 r の始まりの木の直後の step と、終わりの木を作る step の名前です。
func (r row) span() (string, string) {
	first := chainStep{env: r.Env, op: stageOp(1)}

	switch r.Wire {
	case "config":
		first = chainStep{env: logArchive, op: opConfig}
	case "reader":
		first = chainStep{env: logArchive, op: opReader}
	}

	last := chainStep{env: r.Env, op: stageOp(r.Stage)}
	if r.Ledger {
		last = chainStep{env: logArchive, op: opLedger}
	}

	return first.String(), last.String()
}

// compareRows は、段ごとの行の木を、続けた列の同じ時点の木と照らします。行の木は利用者の値を一部しか持たないので、持たない値を元に戻してから比べます。
func (c *chain) compareRows(steps []chainStep, hashes map[string][2]string) error {
	if hashes == nil {
		_, _ = fmt.Fprintln(c.w, "⚠️ 段ごとの行の木の hash を渡されていないので、行の木とは照らしていません")

		return nil
	}

	var bad []string

	for _, r := range allRows() {
		first, last := r.span()

		// 始まりの木は検出器の ID を持たないか、完成の木の ID を持つ。
		for i, at := range []string{c.tips[first][0], c.tips[last][1]} {
			got, err := c.rowTree(at, r)
			if err != nil {
				return err
			}

			if want := hashes[rowKey(r)][i]; got != want {
				bad = append(bad, fmt.Sprintf("%s の%sの木が、続けた列の同じ時点の木と違います（行 %s、続けた列 %s）", r, []string{"始まり", "終わり"}[i], want, got))
			}
		}
	}

	if err := verdict(bad); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(c.w, "✅ 段ごとの行 %d 件の、始まりと終わりの木が、続けた列の同じ時点の木と同じです\nℹ️ 行の出した木と照らしていない時点: %s\n", len(allRows()), orNone(unseen(steps)))

	return nil
}

// unseen は、どの行の始まりの木でも終わりの木でもない時点の、step の名前です。
func unseen(steps []chainStep) []string {
	starts, ends := map[string]bool{}, map[string]bool{}

	for _, r := range allRows() {
		first, last := r.span()
		starts[first], ends[last] = true, true
	}

	var out []string

	for i, s := range steps {
		// 始まりの木は、次の step を入れる前の木。
		if ends[s.String()] || i+1 < len(steps) && starts[steps[i+1].String()] {
			continue
		}

		out = append(out, s.String())
	}

	return out
}

// rowTree は、続けた列の commit の木を、行 r の値に直した木の hash を返します。
func (c *chain) rowTree(commit string, r row) (string, error) {
	was, err := treeID(c.dir, c.complete, c.exe)
	if err != nil {
		return "", err
	}

	record, err := treeID(c.dir, c.base, c.exe)
	if err != nil {
		return "", err
	}

	return c.sideTree(commit, func() error {
		if _, err := c.exe(c.side, "git", "checkout", quiet, c.base, "--", ownersFile, notesDir); err != nil {
			return xerrors.Join(errChain, err)
		}

		if err := rewriteFile(filepath.Join(c.side, recordFile), func(s string) string { return strings.ReplaceAll(s, was, record) }); err != nil {
			return err
		}

		return c.rewrite(c.user, c.origin, !r.ownOwner(), r.Wire != "config")
	})
}

// ownOwner は、行 r の木が、管理のリポジトリの値を例の値に替えているかです。
func (r row) ownOwner() bool { return r.Env == logArchive && r.Stage >= 3 }

func rewriteFile(file string, swap func(string) string) error {
	src, err := os.ReadFile(file) //nolint:gosec // 自分が作った写しの下だけを読む
	if err != nil {
		return xerrors.Join(errChain, err)
	}

	out := swap(string(src))
	if out == string(src) {
		return nil
	}

	info, err := os.Stat(file)
	if err != nil {
		return xerrors.Join(errChain, err)
	}

	if err := os.WriteFile(file, []byte(out), info.Mode().Perm()); err != nil { //nolint:gosec // 自分が作った写しの下だけに書く
		return xerrors.Join(errChain, err)
	}

	return nil
}
