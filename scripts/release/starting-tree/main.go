// Package main は、完成の木（管理アカウントと、メンバーの env がすべて在る木）から、管理アカウントだけの開始の木を作るツールです。
// 新しい組織は、この木を最初の commit にして、env を1つずつ足します。
//
//	apply [-dry-run] [-keep <env,...>]
//	                  メンバーの env の root・workflow・宣言の行を外し、値を開始の木のものに替える。commit はしない。
//	                  -keep は、その env を置き終えた途中の木を作る。CI が、env を足す各段の木を検査するために使う
//	stage -env <env> -stage <1|2|3|4|5> [-dry-run] [-complete <commit>] [-confirmed] [-seen <commit>] [-issue <番号>]
//	                  メンバーの env を1つ足し、立ち上げを閉じて片付けるまでの段の変更を作る。commit はしない。段2 から後は、木から分からない条件を並べ、
//	                  -confirmed が無ければ書かない。-seen は、先に在る env のファイルの変更を見終えた commit。-issue は prd の段4 だけで要る
//	audit -step <config|reader|ledger|ledger-key> [-dry-run] [-complete <commit>] [-confirmed] [-detectors <ファイル>]
//	                  env の段と段の間と、すべての env の後に要る、監査の配線を足す変更を作る。config は GuardDuty の受けと管理アカウントの
//	                  Config、reader は証跡の読み手、ledger は運用の台帳。ledger-key は、各 env に台帳の鍵を引かせ、完成の木の記録を消して
//	                  立ち上げを終える。config は、detector の ID の行だけのファイルを -detectors で受ける
//	bring-up-values   開始の木に、bootstrap の段4 の間だけの値を入れる。CI が、その値の木を検査するために使う
//
// 生成物の作り直しは、入口の make target が後の段で行います。
//
// Policy・reference・usecase・module は消しません。まだ置いていない env は、宣言を読む側が pending_envs で見分けます
// （conftest/hcl/root/README.md）。作った木に残るべきものの一覧は starting-tree-check が持ち、このツールは読みません。
// 同じ一覧を読むと、外し過ぎが検査の期待も一緒に縮めます。
//
// 書く前にすべてを決めます。対象が見つからない、数が合わない、読めない宣言が在る場合は、作業ツリーへ何も書きません。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"scripts/lib/gitenv"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

const (
	keptEnv    = "admin"
	gitTimeout = 60 * time.Second
	restore    = "git restore --worktree -- ."
	// 書く途中で落ちたときは、足したファイルか一時ファイルを消せずに残すことがあり、git restore では消えない。
	restoreFailed = "元に戻す: " + restore + "（git status に追跡していないファイルが残れば消す）"
)

var (
	errUsage = xerrors.New("❌ 使い方: starting-tree apply [-dry-run] [-keep <env,...>] | stage -env <env> -stage <1|2|3|4|5> [-dry-run] [-complete <commit>] [-confirmed] [-seen <commit>] [-issue <番号>] | audit -step <config|reader|ledger|ledger-key> [-dry-run] [-complete <commit>] [-confirmed] [-detectors <ファイル>] | bring-up-values")
	errState = xerrors.New("❌ 完成の木ではないので、始めません")
	errDirty = xerrors.New("❌ 作業ツリーに変更が在るので、始めません")
	errShape = xerrors.New("❌ 外す対象が、想定した形ではありません")
	errWrite = xerrors.New("❌ 書き込みの途中で失敗しました")
)

// gitFunc は、リポジトリの直下で git を起動し、標準出力を返します。
type gitFunc func(args ...string) (string, error)

func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], ".", runGit("."), os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func runGit(root string) gitFunc {
	return func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
		defer cancel()

		env, err := gitenv.EnvContext(ctx, os.Environ())
		if err != nil {
			return "", err
		}

		cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // 引数はこのパッケージの固定の語と、git が返したパスだけ
		cmd.Dir, cmd.Env = root, env

		out, err := cmd.Output()
		if err != nil {
			return "", xerrors.Wrapf(err, "git %s", strings.Join(args, " "))
		}

		return string(out), nil
	}
}

func run(args []string, root string, git gitFunc, w io.Writer) error {
	if len(args) == 1 && args[0] == "bring-up-values" {
		return runBringUp(root, git, w)
	}

	if len(args) != 0 && args[0] == "stage" {
		o, err := stageArgs(args[1:])
		if err != nil {
			return err
		}

		return runStage(root, git, o, w)
	}

	if len(args) != 0 && args[0] == "audit" {
		o, err := auditArgs(args[1:])
		if err != nil {
			return err
		}

		return runAudit(root, git, o, w)
	}

	if len(args) == 0 || args[0] != "apply" {
		return errUsage
	}

	fset := flag.NewFlagSet("apply", flag.ContinueOnError)
	fset.SetOutput(io.Discard)

	dry := fset.Bool("dry-run", false, "")
	keep := fset.String("keep", "", "")
	if err := fset.Parse(args[1:]); err != nil || fset.NArg() != 0 {
		return errUsage
	}

	s, err := newScope(*keep)
	if err != nil {
		return err
	}

	created, err := classify(root)
	if err != nil {
		return err
	}

	if created {
		if len(s.kept) != 0 {
			return xerrors.Wrap(errState, "-keep で env を残せるのは、完成の木だけです")
		}

		if err := settled(git, pendingenvs.Members()); err != nil {
			return err
		}

		_, _ = fmt.Fprintln(w, "✅ 外すものはありません（管理アカウントだけの木です）")

		return nil
	}

	t, err := openTree(root, git)
	if err != nil {
		return err
	}

	if err := plan(t, s); err != nil {
		return err
	}

	t.report(w)

	if *dry {
		_, _ = fmt.Fprintln(w, "ℹ️ 計画だけを出しました。何も書いていません")

		return nil
	}

	if err := t.write(); err != nil {
		return xerrors.Join(errWrite, err, xerrors.New(restoreFailed))
	}

	_, _ = fmt.Fprintf(w, "✅ %sの木にしました。元に戻す: %s（足した %s は残るので消す）\n", s, restore, recordFile)

	return nil
}

func stageArgs(args []string) (stageOptions, error) {
	var o stageOptions

	fset := flag.NewFlagSet("stage", flag.ContinueOnError)
	fset.SetOutput(io.Discard)
	fset.StringVar(&o.env, "env", "", "")
	// make は段の番号を字のまま比べるので、同じ数の別の書き方（02 など）は受けない。
	fset.Func("stage", "", func(s string) error {
		n, err := strconv.Atoi(s)
		if err != nil || strconv.Itoa(n) != s {
			return errUsage
		}

		o.stage = n

		return nil
	})
	// make は、渡されなければ空で渡す。
	fset.Func("issue", "", func(s string) error {
		n, err := strconv.Atoi(s)
		if s != "" && (err != nil || n < 1 || strconv.Itoa(n) != s) {
			return errUsage
		}

		o.issue = n

		return nil
	})
	fset.StringVar(&o.complete, "complete", "", "")
	fset.StringVar(&o.seen, "seen", "", "")
	fset.BoolVar(&o.dry, "dry-run", false, "")
	fset.BoolVar(&o.confirmed, "confirmed", false, "")

	if err := fset.Parse(args); err != nil || fset.NArg() != 0 {
		return stageOptions{}, errUsage
	}

	return o, nil
}

// classify は、木が開始の木なら true、完成の木なら false を返します。途中の木と、どちらでもない木は errState。
func classify(root string) (bool, error) {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, root)
	if err != nil {
		return false, err
	}

	members := pendingenvs.Members()

	if len(envs.Pending) > 0 {
		if len(envs.Unplaced) == len(members) {
			err := haveRoots(root, keptEnv)

			return err == nil, err
		}

		return false, xerrors.Wrapf(errState, "立ち上げの途中の木です（pending_envs: %s）", strings.Join(envs.Pending, ", "))
	}

	// 記録が残る木は、env をすべて足し終えていても、まだ完成の木の値に戻していない。
	if _, err := os.Lstat(root + "/" + recordFile); err == nil {
		return false, xerrors.Wrapf(errState, "%s が残っています", recordFile)
	} else if !os.IsNotExist(err) {
		return false, err
	}

	return false, haveRoots(root, append([]string{keptEnv}, members...)...)
}

func haveRoots(root string, envs ...string) error {
	for _, env := range envs {
		for _, dir := range rootDirs(env) {
			if !hasTerraform(root, dir) {
				return xerrors.Wrapf(errState, "%s に root がありません", dir)
			}
		}
	}

	return nil
}

// identityRoot は、メンバーの env の identity root のディレクトリです。末尾に / を持つ。
func identityRoot(env string) string { return "env/" + env + "/identity/" }

func rootDirs(env string) []string { return []string{"env/" + env, "env/" + env + "/identity"} }

func hasTerraform(root, dir string) bool {
	entries, err := os.ReadDir(root + "/" + dir)

	return err == nil && slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".tf")
	})
}

// scope は、完成の木から外すメンバーの env（gone）と、置き終えたものとして残す env（kept）です。
type scope struct{ gone, kept []string }

// newScope は、keep が空なら、すべてのメンバーを外します。知らない env、重なり、env を足す順では作れない組、すべてを残す指定は
// errUsage。
func newScope(keep string) (scope, error) {
	s := scope{gone: pendingenvs.Members()}
	if keep == "" {
		return s, nil
	}

	for env := range strings.SplitSeq(keep, ",") {
		i := slices.Index(s.gone, env)
		if i < 0 {
			return scope{}, xerrors.Wrapf(errUsage, "-keep の %q は、メンバーの env でないか、2回書かれています", env)
		}

		s.gone = slices.Delete(s.gone, i, i+1)
		s.kept = append(s.kept, env)
	}

	if len(s.gone) == 0 {
		return scope{}, xerrors.Wrap(errUsage, "-keep がすべての env を残すので、外すものがありません")
	}

	for _, env := range s.kept {
		if bad := orderProblems(env, s.kept); len(bad) != 0 {
			return scope{}, xerrors.Wrapf(errUsage, "-keep の組は、env を足す順では作れません: %s", strings.Join(bad, "、"))
		}
	}

	return s, nil
}

func (s scope) String() string {
	if len(s.kept) == 0 {
		return "管理アカウントだけ"
	}

	return "管理アカウントと " + strings.Join(s.kept, "・") + " だけ"
}

// envs は、残る env を、管理アカウントを先頭にして返します。
func (s scope) envs() []string { return append([]string{keptEnv}, s.kept...) }

// plan は、外すものと替える値をすべて木の上で決めます。作業ツリーへは書きません。
func plan(t *tree, s scope) error {
	if err := takeApart(t, s); err != nil {
		return err
	}

	return addRecord(t)
}

// takeApart は、完成の木から s の外すものを外し、値を替えます。完成の木の記録は足しません。
func takeApart(t *tree, s scope) error {
	branches, err := deployBranches(t, s.gone)
	if err != nil {
		return err
	}

	for _, step := range []func() error{
		func() error { return dropRoots(t, s.gone) },
		func() error { return dropRulesets(t, branches) },
		func() error { return editDeclarations(t, s) },
		func() error { return dropWorkflows(t, s.gone) },
		func() error { return dropMakeTargets(t, s.gone) },
		func() error { return withholdKept(t, s) },
		func() error { return editLedgerLookup(t, s.envs(), false) },
		func() error { return editRegistry(t, deniedAlways, deniedLater) },
		// egress の宣言は、残る root と残る job の両方から決まるので、ほかの後に決める。
		func() error { return editJobDeclarations(t, s) },
	} {
		if err := step(); err != nil {
			return err
		}
	}

	return nil
}
