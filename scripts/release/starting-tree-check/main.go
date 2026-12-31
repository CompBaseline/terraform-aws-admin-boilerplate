// Package main は、開始の木（管理アカウントだけの木）に、残るべきものが残り、変わってよいものだけが変わったことを確かめるツールです。
//
//	check [-base <commit>]  git の index の木を読み、段を決める。完成の木なら、写しの上で道具を建てて走らせ、結果を照らす。
//	                        途中の木なら、env ごとに、段の組が揃っているかを見る（中身は見ない）。監査の配線は、どの木でも段の形と照らし、
//	                        base を渡せば、その木からの移りが1段ずつかも見る
//	compare -base <commit>  作り直しまで済ませて index に載せた木を、base の完成の木と照らす
//	placed -env <env> -base <commit> -before <commit>
//	                        作り直しまで済ませて index に載せた env の段3 の木を、base の完成の木と、before の直前の木に照らす
//	stage                   git の index の木の段を、GITHUB_OUTPUT の行の形で出す
//	rows -event <種類>      起動の種類で走る段の木の検査の行を、GITHUB_OUTPUT の行の形で出す（木は読まない）
//	chain [-rows <JSON>]    HEAD の完成の木の写しの上で、開始の木から完成の木に戻るまでの変更を続けて作り、1つずつ照らす。rows を渡せば、
//	                        段ごとの行の木の hash とも照らす
//
// 残るべきものの一覧（decl.go）は、道具（starting-tree）と共有せず、道具のコードも import しません。共有すると、道具の外し過ぎと
// 一緒に期待も縮みます。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"scripts/lib/gitenv"
	"scripts/lib/pendingenvs"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

const cmdTimeout = 3 * time.Minute

var (
	errUsage   = xerrors.New("❌ 使い方: starting-tree-check check [-base <commit>] | compare -base <commit> | placed -env <env> -base <commit> -before <commit> | stage | rows -event <起動の種類> | chain [-rows <段ごとの行の出力の JSON>]")
	errStage   = xerrors.New("❌ 完成の木・開始の木・立ち上げの途中の木のどれでもありません")
	errRead    = xerrors.New("❌ 木を読めません")
	errDiffers = xerrors.New("❌ 木が、在るべきものの一覧と食い違っています")

	errRecordShape = xerrors.New("❌ 完成の木の記録の形が誤っています")

	objectID    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	recordShape = regexp.MustCompile(`^[ \t\r\n]*\{[ \t\r\n]*"complete_tree"[ \t\r\n]*:[ \t\r\n]*"([0-9a-f]{40})"[ \t\r\n]*\}[ \t\r\n]*$`)
)

// tree は、リポジトリ直下からのパスと、通常のファイルの中身（リンクなら link: と指す先）です。
type tree map[string]string

// runner は、dir で name を起動し、標準出力を返します。
type runner func(dir, name string, args ...string) (string, error)

func main() {
	log.SetFlags(0)

	// 別のグループの子には端末の割り込みが届かないので、受けて止め、一時の写しを片付けて終える。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	err := run(os.Args[1:], ".", under(ctx), os.Stdout)
	if err == nil {
		err = ctx.Err()
	}

	stop()

	if err != nil {
		log.Fatal(err)
	}
}

// shell は、続けて作る列の make だけが使います。
const shell = "sh"

func timeLimit(name string) time.Duration {
	if name == shell {
		return makeTimeout
	}

	return cmdTimeout
}

// inGroup は、時間の上限で、子の make が起動したものまで止め、残った出力の口を待ち続けないようにします。
func inGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
}

// under は、parent が終われば止まる runner を返します。終わった後の起動は、始めずに失敗します。
func under(parent context.Context) runner {
	return func(dir, name string, args ...string) (string, error) {
		if err := parent.Err(); err != nil {
			return "", xerrors.Wrap(err, filepath.Base(name))
		}

		return command(parent, dir, name, args...)
	}
}

func command(parent context.Context, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, timeLimit(name))
	defer cancel()

	env, err := gitenv.EnvContext(ctx, os.Environ())
	if err != nil {
		return "", err
	}

	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // git・go と、写しの上で建てた道具だけを起動する
	cmd.Dir, cmd.Env = dir, env

	if name == shell {
		inGroup(cmd)
	}

	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", xerrors.Wrapf(err, "%s: %s", filepath.Base(name), strings.TrimSpace(string(exit.Stderr)))
		}

		return "", xerrors.Wrap(err, filepath.Base(name))
	}

	return string(out), nil
}

// workPrefix は、木の写しを置く作業ディレクトリの名前の頭です。
const workPrefix = "starting-tree-check-"

// placeable は、段3 の木を照らす env と2つの commit の指定が揃い、ほかの指定 rest が無いかです。
func placeable(env, base, last, rest string) bool {
	return rest == "" && slices.Contains(members, env) && objectID.MatchString(base) && objectID.MatchString(last)
}

func run(args []string, root string, exe runner, w io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}

	fset := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fset.SetOutput(io.Discard)

	base := fset.String("base", "", "")
	event := fset.String("event", "", "")
	env := fset.String("env", "", "")
	last := fset.String("before", "", "")
	rows := fset.String("rows", "", "")
	if err := fset.Parse(args[1:]); err != nil || fset.NArg() != 0 {
		return errUsage
	}

	if args[0] == "placed" {
		if !placeable(*env, *base, *last, *event+*rows) {
			return errUsage
		}

		return runPlaced(root, *env, *base, *last, exe, w)
	}

	switch {
	case *env != "" || *last != "" || *rows != "" && args[0] != "chain":
		return errUsage
	case args[0] == "chain" && *base+*event == "":
		return runChain(root, *rows, chainSteps(), exe, w)
	case args[0] == "rows" && *base == "" && *event != "":
		return runRows(*event, w)
	case *event != "":
		return errUsage
	case args[0] == "check" && (*base == "" || objectID.MatchString(*base)):
		return runCheck(root, *base, exe, w)
	case args[0] == "compare" && objectID.MatchString(*base):
		return runCompare(root, *base, exe, w)
	case args[0] == "stage" && *base == "":
		return runStage(root, exe, w)
	default:
		return errUsage
	}
}

func runCheck(root, base string, exe runner, w io.Writer) error {
	work, cleanup, err := workdir.Temp("", workPrefix)
	if err != nil {
		return xerrors.Join(errRead, err)
	}

	defer cleanup()

	dir := filepath.Join(work, "tree")
	if err := writeIndex(root, dir, exe); err != nil {
		return err
	}

	before, err := readTree(dir)
	if err != nil {
		return err
	}

	kind, envs, err := stage(dir)
	if err != nil {
		return err
	}

	stages, bad := stagesOf(before, kind)

	if kind == stageStarting {
		bad = append(remaining(before), bad...)
	}

	audit, more := auditFindings(before, stages)
	if err := verdict(append(bad, more...)); err != nil {
		return err
	}

	if err := checkMove(root, base, before[recordFile], audit, kind, exe, w); err != nil {
		return err
	}

	switch kind {
	case stagePartial:
		stages = append(stages, "監査の配線: "+audit.step.String()+"（台帳: "+audit.ledger+"）")

		_, _ = fmt.Fprintf(w, "✅ 立ち上げの途中の木です（まだ置いていない env: %s）。段ごとの組が揃っているかだけを見ました。監査の配線のほかは、中身は見ていません\n   %s\n", orNone(envs), strings.Join(stages, "\n   "))

		return nil
	case stageStarting:
		message, err := startingMessage(before)
		if err != nil {
			return err
		}

		_, _ = fmt.Fprintln(w, message)

		return nil
	case stageComplete:
	}

	// 道具は、台帳の鍵を確かめ終えた形からだけ作れる。
	if audit.ledger == ledgerPlaced {
		_, _ = fmt.Fprintf(w, "✅ 運用の台帳を「%s」へ戻した完成の木です（docs/setup/ops-ledger.md の復旧）。監査の配線だけを見ました。開始の木は作っていません\n", ledgerPlaced)

		return nil
	}

	for _, args := range [][]string{
		{"init", "-q"}, {"add", "--all", "--force"},
		{"-c", "user.name=check", "-c", "user.email=check@example.invalid", "-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "base"},
	} {
		if _, err := exe(dir, "git", args...); err != nil {
			return xerrors.Join(errRead, err)
		}
	}

	id, err := treeID(dir, "HEAD", exe)
	if err != nil {
		return err
	}

	tool := filepath.Join(work, "tool")
	if _, err := exe(dir, "go", "-C", "scripts", "build", "-o", tool, "./release/starting-tree"); err != nil {
		return xerrors.Wrap(err, "❌ 道具を建てられません")
	}

	if _, err := exe(dir, tool, "apply"); err != nil {
		return xerrors.Wrap(err, "❌ 完成の木から開始の木を作れません")
	}

	after, err := readTree(dir)
	if err != nil {
		return err
	}

	if err := verdict(append(remaining(after), compare(before, after, id, false)...)); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(w, "✅ 完成の木から開始の木を作り、一覧と照らしました（%d ファイルから %d ファイル）\n", len(before), len(after))

	return nil
}

// stagesOf は、メンバーの env ごとの段の行と、所見です。完成の木では、どの env も置き終えているので見ません。
func stagesOf(t tree, kind stageKind) ([]string, []string) {
	if kind == stageComplete {
		return nil, nil
	}

	return memberFindings(t)
}

// checkMove は、base の木から、いまの木の監査の配線 after と記録 record への移りを確かめます。base が無ければ飛ばし、それを出力で述べます。base の commit を
// 読めなければ誤りです。base の木がどの段でもなければ、それを直す変更を止めないよう、比べません。
func checkMove(root, base, record string, after auditState, kind stageKind, exe runner, w io.Writer) error {
	if base == "" {
		_, _ = fmt.Fprintln(w, "ℹ️ 前の木を渡されていないので、監査の配線の段の移りは見ていません")

		return nil
	}

	src, was, err := loadTree(root, base, exe)
	if errors.Is(err, errStage) {
		_, _ = fmt.Fprintln(w, "⚠️ 前の木がどの段の木でもないので、監査の配線の段の移りは見ていません")

		return nil
	}

	if err != nil {
		return err
	}

	rewritten := recordMoves(src[recordFile], record, kind == stageStarting)
	stages, bad := stagesOf(src, was)

	before, more := auditFindings(src, stages)
	if len(bad)+len(more) != 0 {
		_, _ = fmt.Fprintln(w, "⚠️ 前の木の env か監査の配線がどの段の形でもないので、段の移りは見ていません")

		return verdict(rewritten)
	}

	return verdict(append(rewritten, moveFindings(before, after, kind == stageStarting)...))
}

// writeIndex は、root の git の index の木を dir へ書き出します。作業ツリーの書きかけは読みません。
func writeIndex(root, dir string, exe runner) error {
	if _, err := exe(root, "git", "checkout-index", "--all", "--prefix="+dir+"/"); err != nil {
		return xerrors.Join(errRead, err)
	}

	return nil
}

// writeCommit は、commit の木を dir へ書き出します。writeIndex と同じ形で読めるよう、root の index でなく、新しい index のファイルを通します。
func writeCommit(root, commit, index, dir string, exe runner) error {
	for _, args := range [][]string{{"read-tree", commit}, {"checkout-index", "--all", "--prefix=" + dir + "/"}} {
		if _, err := exe(root, "env", append([]string{"GIT_INDEX_FILE=" + index, "git"}, args...)...); err != nil {
			return xerrors.Join(errRead, err)
		}
	}

	return nil
}

// stageRecovering は、運用の台帳を鍵の確認前へ戻した完成の木を、stage が呼ぶ名前です。開始の木を作れるのは、鍵を確かめ終えた形からだけ。
const stageRecovering = "recovering"

var stageNames = map[stageKind]string{stageComplete: "complete", stagePartial: "partial", stageStarting: "starting"}

func runStage(root string, exe runner, w io.Writer) error {
	dir, cleanup, err := workdir.Temp("", workPrefix)
	if err != nil {
		return xerrors.Join(errRead, err)
	}

	defer cleanup()

	if err := writeIndex(root, dir, exe); err != nil {
		return err
	}

	kind, _, err := stage(dir)
	if err != nil {
		return err
	}

	name := stageNames[kind]

	if kind == stageComplete {
		t, err := readTree(dir)
		if err != nil {
			return err
		}

		// 台帳を読めない木は、check が落とす。
		if form, _ := ledgerOf(t, true); form == ledgerPlaced {
			name = stageRecovering
		}
	}

	_, _ = fmt.Fprintf(w, "stage=%s\n", name)

	return nil
}

func runCompare(root, base string, exe runner, w io.Writer) error {
	before, err := loadStage(root, base, stageComplete, exe)
	if err != nil {
		return err
	}

	id, err := treeID(root, base, exe)
	if err != nil {
		return err
	}

	after, err := loadStage(root, "", stageStarting, exe)
	if err != nil {
		return err
	}

	if err := verdict(append(remaining(after), compare(before, after, id, true)...)); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(w, "✅ 作り直しまで済ませた開始の木を、一覧と照らしました（%d ファイルから %d ファイル）\n", len(before), len(after))

	return nil
}

func treeID(dir, commit string, exe runner) (string, error) {
	out, err := exe(dir, "git", "rev-parse", "--verify", commit+"^{tree}")
	if err != nil {
		return "", xerrors.Join(errRead, err)
	}

	id := strings.TrimSpace(out)
	if !objectID.MatchString(id) {
		return "", xerrors.Wrapf(errRead, "%s の tree の hash を読めません: %q", commit, id)
	}

	return id, nil
}

// loadStage は、commit の木（空なら index の木）を読みます。段が want でなければ errStage。
func loadStage(root, commit string, want stageKind, exe runner) (tree, error) {
	t, kind, err := loadTree(root, commit, exe)
	if err != nil {
		return nil, err
	}

	if kind != want {
		return nil, xerrors.Wrapf(errStage, "%sのはずの木が%sです", want, kind)
	}

	return t, nil
}

// loadTree は、commit の木（空なら index の木）を写しに書き出して読み、段を決めます。
func loadTree(root, commit string, exe runner) (tree, stageKind, error) {
	work, cleanup, err := workdir.Temp("", workPrefix)
	if err != nil {
		return nil, "", xerrors.Join(errRead, err)
	}

	defer cleanup()

	dir := filepath.Join(work, "tree")

	if commit == "" {
		err = writeIndex(root, dir, exe)
	} else {
		err = writeCommit(root, commit, filepath.Join(work, "index"), dir, exe)
	}

	if err != nil {
		return nil, "", err
	}

	kind, _, err := stage(dir)
	if err != nil {
		return nil, "", err
	}

	t, err := readTree(dir)

	return t, kind, err
}

func verdict(findings []string) error {
	if len(findings) == 0 {
		return nil
	}

	return xerrors.Join(errDiffers, xerrors.Newf("  - %s\n合計 %d 件", strings.Join(findings, "\n  - "), len(findings)))
}

func orNone(xs []string) string {
	if len(xs) == 0 {
		return "無し"
	}

	return strings.Join(xs, ", ")
}

// readTree は、dir の下の .git を除く全部のファイルを読みます。リンクは、指す先の字面を中身として比べます。
func readTree(dir string) (tree, error) {
	out := tree{}

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}

			return nil
		}

		if d.Type()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(p)
			out[filepath.ToSlash(rel)] = "link:" + to

			return err
		}

		b, err := os.ReadFile(p) //nolint:gosec // 自分が書き出した写しの下だけを読む
		out[filepath.ToSlash(rel)] = string(b)

		return err
	})
	if err != nil {
		return nil, xerrors.Join(errRead, err)
	}

	if len(out) == 0 {
		return nil, xerrors.Wrap(errRead, "ファイルが0件です")
	}

	return out, nil
}

type stageKind string

const (
	stageComplete stageKind = "完成の木"
	stagePartial  stageKind = "立ち上げの途中の木"
	stageStarting stageKind = "開始の木"
)

// stage は、dir の木の段と、まだ置いていない env を返します。どの段でもなければ errStage。env をすべて足し終えても、完成の木の記録が
// 残る間は、値を完成の木のものに戻し終えていないので、途中の木です。
func stage(dir string) (stageKind, []string, error) {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, dir)
	if err != nil {
		return "", nil, xerrors.Join(errStage, err)
	}

	for _, env := range append([]string{"admin"}, envs.Placed(members)...) {
		for _, root := range []string{"env/" + env, identityRoot(env)} {
			entries, err := os.ReadDir(filepath.Join(dir, root))
			if err != nil || !slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".tf") }) {
				return "", nil, xerrors.Wrapf(errStage, "%s に root がなく、pending_envs にも載っていません", root)
			}
		}
	}

	marked, err := bringingUp(dir, envs.Unplaced)
	if err != nil {
		return "", nil, err
	}

	recorded, err := hasRecord(dir)
	if err != nil {
		return "", nil, err
	}

	switch {
	case len(envs.Pending) == 0 && recorded:
		return stagePartial, nil, nil
	case len(envs.Pending) == 0:
		return stageComplete, nil, nil
	case !recorded:
		return "", nil, xerrors.Wrapf(errStage, "env を足し終えていない木に、完成の木の記録（%s）がありません", recordFile)
	case len(envs.Unplaced) == len(members) && marked == "":
		return stageStarting, envs.Unplaced, nil
	default:
		return stagePartial, slices.Clone(envs.Unplaced), nil
	}
}

// hasRecord は、記録が在るかを返します。在るのに、tree の hash を1つだけ名指す形でなければ errStage です。hash が元の完成の木のもの
// かは、元の木を読む compareRecord が見ます。
func hasRecord(dir string) (bool, error) {
	info, err := os.Lstat(filepath.Join(dir, recordFile))

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, xerrors.Join(errStage, err)
	case !info.Mode().IsRegular():
		return false, xerrors.Wrapf(errStage, "%s は通常のファイルではありません", recordFile)
	}

	src, err := os.ReadFile(filepath.Join(dir, recordFile)) //nolint:gosec // 自分が書き出した写しの下だけを読む
	if err != nil {
		return false, xerrors.Join(errStage, err)
	}

	if _, err := recordedID(string(src)); err != nil {
		return false, xerrors.Join(errStage, err)
	}

	return true, nil
}

// bringingUp は、branches.json の行のうち、足している途中の印（bringing_up。ADR-0603 決定50）の在る行の env を返します。無ければ空。
// 印が true でない、2つ以上在る、メンバーの env の行でない、root の無い env（unplaced）の行に印が無い（同 決定12）のは errStage です。
func bringingUp(dir string, unplaced []string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, branchesFile)) //nolint:gosec // 自分が書き出した写しの下だけを読む
	if err != nil {
		return "", xerrors.Join(errStage, err)
	}

	// struct で受けると、大文字と小文字だけが違う鍵も印に読む。
	var decl struct {
		Deploy []json.RawMessage `json:"deploy"`
	}
	if err := json.Unmarshal(raw, &decl); err != nil {
		return "", xerrors.Wrapf(errStage, "%s: 読めません: %v", branchesFile, err)
	}

	marked := ""

	for _, src := range decl.Deploy {
		row, err := rowOf(src)
		if err != nil {
			return "", err
		}

		var env string
		if err := json.Unmarshal(row["env"], &env); err != nil {
			return "", xerrors.Wrapf(errStage, "%s: env を読めない行が在ります: %v", branchesFile, err)
		}

		mark, ok := row["bringing_up"]

		switch {
		case !ok && slices.Contains(unplaced, env):
			return "", xerrors.Wrapf(errStage, "%s: root の無い %s の行に、足している途中の印（bringing_up）がありません", branchesFile, env)
		case !ok:
			continue
		case string(mark) != "true" || !slices.Contains(members, env):
			return "", xerrors.Wrapf(errStage, "%s: %s の行の bringing_up が %s です。書けるのは、メンバーの env の行の true だけです", branchesFile, env, mark)
		case marked != "":
			return "", xerrors.Wrapf(errStage, "%s: bringing_up が %s と %s の2つの行に在ります", branchesFile, marked, env)
		}

		marked = env
	}

	return marked, nil
}

// rowOf は、object の鍵と値を返します。object でないか、同じ鍵が2つ在れば errStage です。json.Unmarshal は、重なった鍵の後の値だけを残す。
func rowOf(src []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(src))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, xerrors.Wrapf(errStage, "%s: object でない行が在ります", branchesFile)
	}

	out := map[string]json.RawMessage{}

	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, xerrors.Join(errStage, err)
		}

		key, _ := tok.(string)
		if _, ok := out[key]; ok {
			return nil, xerrors.Wrapf(errStage, "%s: 同じ鍵 %s が1つの行に2つ在ります", branchesFile, key)
		}

		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, xerrors.Join(errStage, err)
		}

		out[key] = v
	}

	return out, nil
}
