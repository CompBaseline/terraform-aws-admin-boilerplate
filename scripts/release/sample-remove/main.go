// Package main は、boilerplate のサンプルと費用の掛かる道具を、区分ごとに派生リポジトリから取り除くツール。
//
//	check            印の形と manifest と、取り除いた後の木の検査の paths と取り除きの範囲の宣言と、取り除いたものの名前が残らないことを確かめる（書き換えなし・CI 用）
//	apply [--class=sample|licensed|language] [--only=a,b] [--lang=en|ja|both] [--dry-run]
//	                 選んだ区分の印の区間を取り除き、manifest のパスを消し、使われなくなった pin を外す
//	paths-apply      取り除いた後の木を検査する検査の paths と取り除きの範囲の宣言を、manifest と印から導いて書く
//
// 文書の言語（language）は、取り除くかどうかではなく、残す言語を --lang で選ぶ区分である（language.go）。
//
// 取り除くものは区分に分かれる。サンプルは派生リポジトリが自分の構成に差し替えるもの、licensed は private の
// リポジトリで費用が掛かる道具で、派生リポジトリは区分ごとに取り除くかを決める。ファイルごと消すものは manifest が、
// ファイルの一部だけを消すものは印が持つ。印の名前空間は、サンプルが `sample:`、licensed が domain の名前、取り除く
// 道具そのものが `remover:` である。印の形は lib/markers が持つ。
//
// apply は書く前にすべてを決める。印の解釈に失敗したら、作業ツリーへ何も書かない。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"scripts/lib/atomicwrite"
	"scripts/lib/checksdecl"
	"scripts/lib/markers"
	"scripts/lib/releasecheckdecl"
	"scripts/lib/removaltouch"
	"scripts/lib/removedtree"
	"scripts/lib/xerrors"
)

const (
	// pinFile は、GitHub Actions の pin の SSOT。
	pinFile    = ".github/actions-pin.toml"
	gitTimeout = 60 * time.Second
)

type domain struct {
	name string
	// class は区分（classSample・classLicensed・classRemover）。書かなければサンプル。
	class string
	// paths は、ファイルまたはディレクトリごと消すもの。リポジトリのルートからの相対パス。
	paths []string
	// actions は、この domain が持ち込んだ pin の action の名前。消したあとどこからも参照されなければ、
	// その action の pin をすべて外す。
	actions []string
	// checks は、この domain が gate の検査の宣言（checks.json）へ持ち込んだ検査の名前。usecase ごとの必須の検査の
	// 宣言（release-checks.json）に在れば、そこからも外す。
	checks []string
	// jsonKeys は、この domain が JSON の宣言へ持ち込んだ object のキー。取り除くと、そのキーの項を外す。
	jsonKeys []jsonKey
	// jsonElements は、この domain が、最上位が配列の JSON の宣言へ持ち込んだ要素。取り除くと、その要素を外す。
	jsonElements []jsonElement
	// words は、名前とパスのほかに、取り除いた後の木に残ってはならない言葉。取り除きの範囲の宣言には入れない —— 訳に触れる
	// 変更のたびに、取り除いた木の重い検査を走らせない（ADR-0603 決定17）。
	words []string
	// leftovers は、取り除いた後の木で、取り除いたものの名前が残ってよいファイルと、その理由。
	leftovers []leftover
	// restored は、この domain を取り除く木で照らす [restoredLine] の一覧。
	restored []restoredLine
	choice   choice
}

const pathOfDomain = "%s（%s）"

// translationSuffix は、正本の隣に置く日本語の訳の接尾辞です（ADR-0701 決定7）。
const translationSuffix = ".ja.md"

const (
	workflowsDir = ".github/workflows"
	gateWorkflow = workflowsDir + "/ci-gate.yaml"
)

const inRemovedTree = "%s を取り除く木"

const makefilesReadme = ".makefiles/README.md"

// makeRules は、make の入口ごとの許しの生成物。入口の名前が文書の言語の区分の名前を含む。
const makeRules = ".codex/rules/make-targets.rules"

const makeRulesLeftover = "make の入口の許しの生成物で、取り除いた後に agent-rules が残った宣言から作り直す"

// releaseNotes は、リリースノートの glob。過去のノートは派生リポジトリでは repo-setup が消すので、この許しは当たりが無くてもよい。
const releaseNotes = ".github/release/**"

const releaseNotesLeftover = "過去のリリースノートで、書いた時の木の形を述べる"

// makefilesReadmeLeftover は、make の入口の表の生成物を許す理由。印を持てず、取り除く道具が残る木では、その入口の行が
// licensed の domain の名前を持つ。
const makefilesReadmeLeftover = "make の入口の表の生成物で、取り除いた後に makefiles-readme が残った宣言から作り直す"

// manifest の classRemover の domain は、このツール自身を消す。
var manifest = []domain{
	{
		name:    "sonarcloud",
		class:   classLicensed,
		paths:   []string{".github/workflows/sonarcloud.yaml", ".github/workflows/sonarcloud-branch.yaml", "sonar-project.properties", "scripts/repo/sonar-findings", ".makefiles/github/sonarcloud.mk"},
		actions: []string{"SonarSource/sonarqube-scan-action"},
		checks:  []string{"sonarcloud"},
		leftovers: []leftover{
			{makefilesReadme, makefilesReadmeLeftover},
			{"scripts/workflow/release-checks-lint/main_test.go", "検査の名前の例として使う合成の宣言の文字列で、実在の検査や設定を名指さない"},
			{".trufflehog-exclude-paths-history.txt", "全履歴の走査の抑止の理由で、trufflehog の検出器の名前と、履歴の commit に残る文字列を名指す"},
		},
	},
	{
		// GitHub Code Security が要るもの。private では CodeQL・SARIF の送信・Dependency Review が使えない。
		name:    "github-code-security",
		class:   classLicensed,
		paths:   []string{".github/workflows/codeql.yaml", ".github/codeql", ".github/workflows/dependency-review.yaml"},
		actions: []string{"github/codeql-action", "actions/dependency-review-action"},
		checks:  []string{"dependency-review"},
		leftovers: []leftover{
			{makefilesReadme, makefilesReadmeLeftover},
			{releaseNotes, "過去のリリースノートで、派生リポジトリでは repo-setup の prune-release-notes が v0.0.0.md と README.md のほかを消す"},
			{".codex/skills/dep-vuln-upgrade/SKILL.md", "保護されたエージェントの設定の description で、印を置けない（YAML の折り返しの値の中）"},
		},
	},
	{
		// 検査の結果を待たない gate（ADR-0603 決定18 の例外）。
		name:  "ci-gate-compare",
		paths: []string{"scripts/release/ci-gate/compare.go", "scripts/release/ci-gate/compare_test.go"},
		leftovers: []leftover{
			{makefilesReadme, makefilesReadmeLeftover},
			{makeRules, makeRulesLeftover},
		},
		restored: []restoredLine{
			{gateWorkflow, "        run: make ci-gate-poll RUNNER_MODE=host"},
			{gateWorkflow, "          BASE_REF: ${{ github.base_ref }}"},
			{gateWorkflow, "          GITHUB_TOKEN: ${{ github.token }}"},
			{gateWorkflow, "    timeout-minutes: 70"},
			{gateWorkflow, "      actions: read"},
			{gateWorkflow, "      pull-requests: read"},
		},
	},
	{
		// このリポジトリの開発に使う組織の、security のアカウントの Security Hub CSPM の標準の購読
		// （security-tooling/ADR-0404 の「このリポジトリの運用（公式推奨からの逸脱）」）。
		name: "securityhub-standards",
		paths: []string{
			"usecases/security-tooling/securityhub-standards.tf",
			"usecases/security-tooling/internal/securityhub-standards",
			"usecases/security-tooling/tests/securityhub_standards.tftest.hcl",
		},
		jsonKeys: []jsonKey{
			{file: "conftest/hcl/infra_code/decl.json", object: []string{"infra_code_decl", "types"}, key: "resource.aws_securityhub_standards_subscription"},
			{file: "conftest/hcl/layer/decl.json", object: []string{"layer_decl", "not_attachments"}, key: "aws_securityhub_standards_subscription"},
		},
	},
	{
		// 退役の途中の旧の出力の鍵の守り（deployment-identity/ADR-0201 決定4）と、その退役の入口。鍵を持つのはこのリポジトリの
		// アカウントだけで、雛形から始める組織には在らない。
		name: "retired-tfoutput-kms",
		paths: []string{
			"scripts/aws/setup/outputkeyretire.go",
			"scripts/aws/setup/outputkeyretire_test.go",
			"scripts/release/starting-tree/retiring_key.go",
			"scripts/release/starting-tree/retiring_key_test.go",
			".makefiles/setup/state-backend.mk",
		},
		words: []string{
			"output_key_arn", "retiring_output_key", "ReadOutputKey", "DenyOutputKey", "ManageOutputKey", "module.output_kms",
			"aws_kms_key.output", "aws_kms_alias.output", `"tfoutput"`, "state-backend-output-key",
		},
		leftovers: []leftover{
			{makefilesReadme, makefilesReadmeLeftover},
			{releaseNotes, releaseNotesLeftover},
			{makeRules, makeRulesLeftover},
		},
	},
	{
		// 構成図のポータル（ADR-0704）。このリポジトリの見本の構成を公開するもので、派生リポジトリには残さない。
		name: "arch-portal",
		paths: []string{
			"docs/adr/0704-architecture-portal.md",
			"docs/portal",
			"scripts/repo/arch-portal",
			"python/terravision.in",
			"python/pylock.terravision.toml",
			".makefiles/portal.mk",
			".github/workflows/portal.yaml",
			"scripts/repo/repo-settings/pages.go",
			"scripts/repo/repo-settings/pages_test.go",
			"scripts/workflow/oidc-job-lint/pages.go",
			"scripts/workflow/oidc-job-lint/pages_test.go",
			"scripts/workflow/oidc-job-lint/pages-shape.yaml",
		},
		actions:      []string{"actions/deploy-pages"},
		jsonElements: []jsonElement{{file: ".github/settings/environments.json", name: "github-pages"}},
		words:        []string{"terravision", "portal_tools", "github-pages", "deploy-pages", "portal-site", "portal-released"},
		leftovers: []leftover{
			{makefilesReadme, makefilesReadmeLeftover},
			{".claude/settings.json", "許しの生成物で、取り除いた後に agent-rules が残った宣言から作り直す"},
		},
	},
	{
		// 文書の言語。消すパスは、片方の言語に畳むときだけ消す。
		name:  nsLanguage,
		class: classLanguage,
		paths: []string{"scripts/lint/doc-pair-lint", ".agents/doc-pair", ".claude/skills/canonicalize-doc", ".codex/skills/canonicalize-doc"},
		words: append([]string{nsPair, "canonicalize-doc", translationSuffix, "Japanese translation", "English canonical", "日本語の訳", "英語の正本"}, languageEntry...),
		leftovers: []leftover{
			{makefilesReadme, makefilesReadmeLeftover},
			{releaseNotes, releaseNotesLeftover},
			{makeRules, makeRulesLeftover},
			{"scripts/lib/mddoc/**", "リンクの読み取りのテストの入力で、名前が .ja.md で終わるファイルを例に使う"},
		},
	},
	{
		name:  "sample-remove",
		class: classRemover,
		paths: []string{
			"scripts/release/sample-remove",
			"scripts/lib/markers",
			".github/workflows/sample-remove-check.yaml",
			".github/workflows/removed-tree-verify.yaml",
			".github/workflows/removed-tree-rest.yaml",
			".github/actions/apply-sample-removal",
			"scripts/lib/removedtree",
			"scripts/lib/removaltouch",
			"scripts/release/ci-gate/removal.go",
			"scripts/release/ci-gate/removal_test.go",
			".github/workflows/sample-remove-scan.yaml",
			".github/workflows/removal-gate.yaml",
			".github/settings/removal-scope.json",
			"scripts/workflow/required-check-lint/removed.go",
			"scripts/workflow/required-check-lint/removed_test.go",
			".makefiles/github/operation/sample-remove.mk",
		},
		checks: []string{"sample-remove-check", "sample-remove-scan", "removed-tree-verify", "removed-tree-rest"},
		words:  []string{"setup-remove-"},
		leftovers: []leftover{
			{makefilesReadme, makefilesReadmeLeftover},
			{releaseNotes, releaseNotesLeftover},
			{makeRules, makeRulesLeftover},
		},
	},
}

var (
	errUsage   = xerrors.New("❌ usage: sample-remove <check|paths-apply|remaining|samples-removed|apply [--class=sample|licensed|language] [--only=a,b] [--lang=en|ja|both] [--dry-run]>")
	errNoFiles = xerrors.New("❌ git ls-files が1件も返しませんでした")
	// errNoTargets は、印が1つも無いことを表す。manifest のパスだけでは、印の解釈が壊れて何も拾わなく
	// なった状態と区別できない。
	errNoTargets       = xerrors.New("❌ 取り除く区分の印が1つも見つかりません")
	errMissingPath     = xerrors.New("❌ manifest のパスがありません")
	errMissingPin      = xerrors.New("❌ manifest の action の pin が " + pinFile + " にありません")
	errVersionedAction = xerrors.New("❌ manifest の action に版を書いています（版は " + pinFile + " が持ちます）")
	errBadMarker       = xerrors.New("❌ 印を解釈できません")
	errEmptiedPaths    = xerrors.New("❌ 取り除くと paths が空になり、常に走る検査に変わります")
	errMissingCheck    = xerrors.New("❌ manifest の検査が " + checksdecl.File + " にありません")
	errSamplesLeft     = xerrors.New("❌ サンプルが残っています。make setup-remove-samples か make setup-remove-all で取り除き、結果を commit してから、開始の木を作ってください")
	errNoRemaining     = xerrors.New("❌ 取り除く区分が1つも残っていないのに、取り除く道具が在ります")
	errRead            = xerrors.New("❌ ファイルを読めません")
	// errStillListed は、書き直した宣言に外したはずの検査が残ること。読み手はキーを大文字小文字を問わず欄へ当てるが、
	// 書き直しは字面で欄を選ぶので、字面の違うキーの欄は書き直されない。
	errStillListed = xerrors.New("❌ 外したはずの検査が宣言に残っています")
)

// plan は、apply が書き換えるものを書く前にすべて決めたもの。
type plan struct {
	writes  map[string]string
	deletes []string
	// translations は、言語を選んで消す訳。消すパスと違い、取り除きの範囲の宣言に入れない（ADR-0603 決定17）。
	translations  []string
	markerCount   int
	markedFiles   []string
	droppedPins   []string
	droppedChecks []string
	// droppedReleaseChecks は、usecase ごとの必須の検査の宣言から外した検査の名前。
	droppedReleaseChecks []string
	droppedJSONKeys      []string
}

func (p plan) gone(f string) bool { return under(f, p.deletes) || slices.Contains(p.translations, f) }

func main() {
	log.SetFlags(0)
	root, err := os.Getwd()
	if err != nil {
		log.Fatalf("❌ 作業ディレクトリを取得できません: %v", err)
	}
	if err := start(os.Args[1:], root, manifest, gitLsFiles, gitStatus, os.Stdout); err != nil {
		log.Fatalf("%v", err)
	}
}

// start は、作業ツリーを確かめてから run を走らせます。
func start(args []string, root string, ds []domain, list, status func(string) ([]string, error), w io.Writer) error {
	if err := requireClean(args, root, status); err != nil {
		return err
	}
	return run(args, root, ds, list, w)
}

// dirtyShown は、作業ツリーの変更を誤りに並べる件数の上限です。
const dirtyShown = 10

// requireClean は、言語だけを選んで木を書き換える起動なら、作業ツリーに変更が無いことを確かめます。make の入口が、その後の
// 変更をすべてこの道具の結果として commit に積むため。
func requireClean(args []string, root string, status func(string) ([]string, error)) error {
	if len(args) == 0 || args[0] != "apply" || !slices.Contains(args, "--class="+classLanguage) || slices.Contains(args, "--dry-run") {
		return nil
	}
	lines, err := status(root)
	if err != nil {
		return err
	}
	if n := len(lines); n > 0 {
		if n > dirtyShown {
			lines = append(lines[:dirtyShown:dirtyShown], fmt.Sprintf("ほか %d 件", n-dirtyShown))
		}
		return xerrors.Wrap(errDirty, "\n"+strings.Join(lines, "\n"))
	}
	return nil
}

// gitStatus は、作業ツリーの変更を、追跡していないファイルも含めて返します。
func gitStatus(root string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=all")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, xerrors.Wrap(err, "git status")
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == '\n' }), nil
}

func gitLsFiles(root string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, xerrors.Wrap(err, "git ls-files")
	}
	var files []string
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) == 0 {
			continue
		}
		// 取り除いた直後（index へ足す前）の木では、消したファイルも index に残る。
		if _, err := os.Lstat(filepath.Join(root, string(f))); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		files = append(files, string(f))
	}
	return files, nil
}

func run(args []string, root string, ds []domain, list func(string) ([]string, error), w io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch {
	case args[0] == "check" && len(args) == 1:
		return runCheck(root, ds, list, w)
	case args[0] == "paths-apply" && len(args) == 1:
		return runPathsApply(root, ds, list, w)
	case args[0] == "remaining" && len(args) == 1:
		return runRemaining(root, ds, list, w)
	case args[0] == "samples-removed" && len(args) == 1:
		return runSamplesRemoved(root, ds, list)
	case args[0] == "apply":
		return runApply(args[1:], root, ds, list, w)
	default:
		return errUsage
	}
}

// runApply は、args の選び方で取り除く計画を書き、--dry-run でなければ木へ反映します。
func runApply(args []string, root string, ds []domain, list func(string) ([]string, error), w io.Writer) error {
	a, err := parseApplyArgs(args, ds)
	if err != nil {
		return err
	}
	rest, err := remaining(root, ds, list, a.lang)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(rest, func(d domain) bool { return d.classOf() == classLanguage }) && a.lang != "" {
		if err := checkDecided(root, a.lang); err != nil {
			return err
		}
	}
	sel := selection(rest, a)
	if len(sel) == 0 {
		fmt.Fprintln(w, "取り除くものはありません（選んだ区分は取り除き済みです）")
		return nil
	}
	if slices.ContainsFunc(sel, func(d domain) bool { return d.classOf() == classLanguage }) && a.lang == "" {
		return errLanguageChoice
	}
	sel = withChoice(sel, a.lang)
	p, err := buildKeeping(root, sel, list, removerPaths(rest, sel), nsWithout(namespaces(rest), namespaces(sel)))
	if err != nil {
		return err
	}
	if err := checkUntracked(root, sel, list); err != nil {
		return err
	}
	reportSelection(w, sel)
	report(w, p)
	if a.dryRun {
		fmt.Fprintln(w, "（--dry-run のため何も書き換えていません）")
		return nil
	}
	return apply(root, p)
}

// remaining は、追跡されているファイルを一覧し、まだ取り除かれていない domain を返します。
func remaining(root string, ds []domain, list func(string) ([]string, error), lang choice) ([]domain, error) {
	files, err := list(root)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errNoFiles
	}
	return present(root, ds, files, lang)
}

// runPathsApply は、取り除いた後の木の検査の paths と、取り除きの範囲の宣言を導いて書きます。範囲を導けなければ、どちらも書かない。
func runPathsApply(root string, ds []domain, list func(string) ([]string, error), w io.Writer) error {
	rest, err := remaining(root, ds, list, "")
	if err != nil {
		return err
	}
	p, err := build(root, withChoice(rest, choiceEn), list)
	if err != nil {
		return err
	}
	scope, err := deriveScope(root, rest, p)
	if err != nil {
		return err
	}
	if err := writeDerivedPaths(root, p); err != nil {
		return err
	}
	if err := writeScope(root, scope); err != nil {
		return err
	}
	fmt.Fprintf(w, "✅ sample-remove paths-apply: %s の %s の paths と、%s を書きました\n", checksdecl.File, removedtree.Verify.Check+"・"+removedtree.Rest.Check, removaltouch.File)
	return nil
}

// runCheck は、残っている domain をすべて取り除く木で印・manifest・取り除いた後の木の検査の paths・取り除きの範囲の宣言を
// 確かめ、[scenarios] の取り除き方ごとに名前の残りを照らします。何も書き換えない。
func runCheck(root string, ds []domain, list func(string) ([]string, error), w io.Writer) error {
	rest, err := remaining(root, ds, list, "")
	if err != nil {
		return err
	}
	p, err := build(root, withChoice(rest, choiceEn), list)
	if err != nil {
		return err
	}
	files, err := list(root)
	if err != nil {
		return err
	}
	if err := checkScenarios(root, rest, list, files, p); err != nil {
		return err
	}
	if err := checkDerivedPaths(root, p); err != nil {
		return err
	}
	if err := checkScope(root, rest, p); err != nil {
		return err
	}
	fmt.Fprintf(w, "✅ sample-remove check: 印 %d 個（%d ファイル）、manifest のパス %d 件、pin の action %d 件を確認しました\n",
		p.markerCount, len(p.markedFiles), len(p.deletes), countActions(rest))
	return nil
}

// checkScenarios は、rest の取り除き方ごとの木に、名前が残らないことを照らします。英語だけを残して全部取り除く木は、計画 p を使う。
func checkScenarios(root string, rest []domain, list func(string) ([]string, error), files []string, p plan) error {
	var err error
	for _, sc := range scenarios(rest) {
		sp := p
		if len(sc.removed) != len(rest) || choiceOf(sc.removed) != choiceEn {
			others := nsWithout(namespaces(rest), namespaces(sc.removed))
			if sp, err = buildKeeping(root, sc.removed, list, nil, others); err != nil {
				return xerrors.Wrapf(err, inRemovedTree, sc.label)
			}
		}
		if err := checkLeftovers(root, sc.terms, files, sp); err != nil {
			return xerrors.Wrapf(err, inRemovedTree, sc.label)
		}
		if err := checkRestored(root, sc.removed, sp); err != nil {
			return xerrors.Wrapf(err, inRemovedTree, sc.label)
		}
	}
	return nil
}

// reportSelection は、取り除く domain と区分を書きます。
func reportSelection(w io.Writer, sel []domain) {
	names := make([]string, 0, len(sel))
	for _, d := range sel {
		class := d.classOf()
		if d.choice != "" {
			class += "=" + string(d.choice)
		}
		names = append(names, d.name+"（"+class+"）")
	}
	fmt.Fprintf(w, "取り除く domain: %s\n", strings.Join(names, "、"))
}

func countActions(ds []domain) int {
	n := 0
	for _, d := range ds {
		n += len(d.actions)
	}
	return n
}

// build は、manifest と追跡されているファイルから plan を作ります。何も書き換えません。
func build(root string, ds []domain, list func(string) ([]string, error)) (plan, error) {
	return buildKeeping(root, ds, list, nil, nil)
}

// removerPaths は、取り除く道具が残る（sel が取り除く道具の domain を含まない）とき、その消すパスのうち印を解釈しないもの
// （[uninterpreted]）を返します。
func removerPaths(rest, sel []domain) []string {
	if slices.ContainsFunc(sel, func(d domain) bool { return d.classOf() == classRemover }) {
		return nil
	}
	var out []string
	for _, d := range rest {
		if d.classOf() == classRemover {
			out = append(out, uninterpreted(d)...)
		}
	}
	return out
}

// uninterpreted は、domain d の消すパスのうち、残っている間に印を解釈しないものを返します。道具の workflow と make の入口は、
// 言語を選ぶ操作の記述を印で囲むので解釈する。
func uninterpreted(d domain) []string {
	paths := withTranslations(d.paths)
	if d.classOf() != classRemover {
		return paths
	}
	return slices.DeleteFunc(paths, func(p string) bool {
		return strings.HasPrefix(p, ".github/") || strings.HasPrefix(p, ".makefiles/")
	})
}

// withTranslations は、正本と一緒に消す訳を印の解釈から外すため、paths に足して返します。
func withTranslations(paths []string) []string {
	out := slices.Clone(paths)
	for _, p := range paths {
		if base, ok := strings.CutSuffix(p, ".md"); ok && !strings.HasSuffix(p, translationSuffix) {
			out = append(out, base+translationSuffix)
		}
	}
	return out
}

// buildKeeping は、build と同じだが、keep の下（残る取り除く道具のパス）の印を解釈しない。道具のテストは、解釈できない印を
// 例として持つ。書き換えるファイルは、残る名前空間 others の区間も含めて交差しないことを確かめる —— 名前空間をまたいで交差する
// 区間（sample:begin、sonarcloud:begin、sample:end、sonarcloud:end）は、片方を取り除くと他方の印を壊す。
func buildKeeping(root string, ds []domain, list func(string) ([]string, error), keep, others []string) (plan, error) {
	deletes, err := deletePaths(root, ds)
	if err != nil {
		return plan{}, err
	}
	p := plan{writes: map[string]string{}, deletes: deletes}
	files, err := list(root)
	if err != nil {
		return plan{}, err
	}
	if len(files) == 0 {
		return plan{}, errNoFiles
	}
	nss := namespaces(ds)
	lang := choiceOf(ds)
	var fold folding
	if lang != "" {
		if fold, err = seedLanguage(root, lang, files, &p); err != nil {
			return plan{}, err
		}
	}
	// 両方の言語を残すなら、訳を述べる文は中身を残して印だけを外す。
	var kept []string
	if lang == choiceBoth {
		kept = []string{nsPair}
	}
	for _, f := range files {
		if p.gone(f) || under(f, keep) {
			continue
		}
		content, n, err := stripFile(root, f, nss, others, kept, &p)
		if err != nil {
			return plan{}, err
		}
		if n == 0 {
			continue
		}
		p.writes[f] = content
		p.markerCount += n
		p.markedFiles = append(p.markedFiles, f)
	}
	if p.markerCount == 0 {
		return plan{}, errNoTargets
	}
	if lang != "" {
		if err := finishLanguage(root, fold, nss, files, &p); err != nil {
			return plan{}, err
		}
	}
	if err := dropDerived(root, ds, files, &p); err != nil {
		return plan{}, err
	}
	return p, nil
}

// deletePaths は、ds の消すパスと、そのうちの文書の root の下に在る訳を、manifest の順に返します。消すパスが root の下に
// 無ければ errMissingPath。
func deletePaths(root string, ds []domain) ([]string, error) {
	var out []string
	for _, d := range ds {
		for _, path := range d.paths {
			// リンク先をたどらない。先の無いリンクも消すパスである（present と同じ）。
			if _, err := os.Lstat(filepath.Join(root, path)); err != nil {
				return nil, xerrors.Wrapf(errMissingPath, pathOfDomain, path, d.name)
			}
			out = append(out, path)
			// 消す文書の訳（ADR-0701 決定7）も消す。訳だけが残ると、正本の無い訳になる。
			if ja, ok := existingTranslation(root, path); ok {
				out = append(out, ja)
			}
		}
	}
	return out, nil
}

// existingTranslation は、path が文書 X.md（訳 X.ja.md でない）で、root の下にその訳 X.ja.md が在れば、訳のパスを返します。
func existingTranslation(root, path string) (string, bool) {
	base, ok := strings.CutSuffix(path, ".md")
	if !ok || strings.HasSuffix(path, translationSuffix) {
		return "", false
	}
	ja := base + translationSuffix
	if _, err := os.Stat(filepath.Join(root, ja)); err != nil {
		return "", false
	}
	return ja, true
}

// stripFile は、root の下のファイル f から nss の名前空間の印の区間を取り除いた内容と印の数を返します。印があれば、
// 残る名前空間 others の区間も含めて交差しないことを確かめる。解釈できない印と交差は errBadMarker。p が f を書き換えていれば、その
// 上に重ねる。kept の名前空間は、区間の中身を残して印だけを外す。
func stripFile(root, f string, nss, others, kept []string, p *plan) (string, int, error) {
	b, err := plannedContent(root, f, p)
	if err != nil {
		return "", 0, err
	}
	content, n, err := stripAll(string(b), nss, kept...)
	if err != nil {
		return "", 0, xerrors.Join(errBadMarker, xerrors.Wrap(err, f))
	}
	if n == 0 {
		return content, 0, nil
	}
	if err := checkCrossing(f, string(b), slices.Concat(nss, others)); err != nil {
		return "", 0, err
	}
	return content, n, nil
}

// dropDerived は、ds を取り除いた後に参照されない action の pin（prunePins）と、ds の manifest が名指す gate の検査・
// usecase ごとの必須の検査・JSON のキーを外す書き換えを、この順に p へ加えます。files は追跡されているファイル。
func dropDerived(root string, ds []domain, files []string, p *plan) error {
	if err := prunePins(root, ds, files, p); err != nil {
		return err
	}
	if err := dropChecks(root, ds, p); err != nil {
		return err
	}
	if err := dropReleaseChecks(root, ds, p); err != nil {
		return err
	}
	if err := dropJSONKeys(root, ds, p); err != nil {
		return err
	}
	return dropJSONElements(root, ds, p)
}

// stripAll は、content から nss の名前空間の印の区間を順に取り除き、取り除いた内容と印の数を返します。名前空間の
// 違う区間は入れ子にしてよく、外側を先に取り除いても内側を先に取り除いても同じ内容になる。
// kept の名前空間は、区間の中身を残す。
func stripAll(content string, nss []string, kept ...string) (string, int, error) {
	total := 0
	for _, ns := range nss {
		m := markers.New(ns)
		n, err := m.Count(content)
		if err != nil {
			return "", 0, err
		}
		if n == 0 {
			continue
		}
		rewrite := m.Strip
		if slices.Contains(kept, ns) {
			rewrite = m.Keep
		}
		if content, err = rewrite(content); err != nil {
			return "", 0, err
		}
		total += n
	}
	return content, total, nil
}

// prunePins は、manifest の action のうち、取り除いたあとどの workflow / action からも参照されない
// ものの pin を lockfile からすべて外す書き換えを p へ加えます。
func prunePins(root string, ds []domain, files []string, p *plan) error {
	lockPath := filepath.Join(root, pinFile)
	b, err := os.ReadFile(filepath.Clean(lockPath))
	if err != nil {
		return readErr(pinFile, err)
	}
	lock := string(b)
	if s, ok := p.writes[pinFile]; ok {
		lock = s
	}
	lines := strings.Split(lock, "\n")
	for _, d := range ds {
		for _, action := range d.actions {
			if lines, err = pruneAction(root, d, action, files, lines, p); err != nil {
				return err
			}
		}
	}
	if len(p.droppedPins) > 0 {
		p.writes[pinFile] = strings.Join(lines, "\n")
	}
	return nil
}

// pruneAction は、domain d の action が、取り除いたあとどの workflow / action からも参照されなければ、lockfile の行 lines
// からその pin の行を外して返し、外した pin を p.droppedPins へ足します。参照されていれば lines をそのまま返す。
func pruneAction(root string, d domain, action string, files, lines []string, p *plan) ([]string, error) {
	if strings.Contains(action, "@") {
		return nil, xerrors.Wrapf(errVersionedAction, pathOfDomain, action, d.name)
	}
	prefix := `"` + action + `@`
	keys := pinKeys(lines, prefix)
	if len(keys) == 0 {
		return nil, xerrors.Wrapf(errMissingPin, pathOfDomain, action, d.name)
	}
	referenced, err := pinReferenced(root, action, files, p)
	if err != nil {
		return nil, err
	}
	if referenced {
		return lines, nil
	}
	p.droppedPins = append(p.droppedPins, keys...)
	return dropPrefixed(lines, prefix), nil
}

// pinKeys は、lockfile の行 lines のうち prefix で始まる行の、引用の中の鍵を返します。
func pinKeys(lines []string, prefix string) []string {
	var keys []string
	for _, line := range lines {
		if strings.HasPrefix(line, prefix) {
			key, _, _ := strings.Cut(strings.TrimPrefix(line, `"`), `"`)
			keys = append(keys, key)
		}
	}
	return keys
}

// dropPrefixed は、lines から prefix で始まる行を外した列を返します。lines の背後の配列を書き換える。
func dropPrefixed(lines []string, prefix string) []string {
	kept := lines[:0]
	for _, line := range lines {
		if !strings.HasPrefix(line, prefix) {
			kept = append(kept, line)
		}
	}
	return kept
}

// pinReferenced は、action を、取り除いたあとに残る workflow / action が `uses:` で参照しているかを
// 返します。
func pinReferenced(root, action string, files []string, p *plan) (bool, error) {
	uses := regexp.MustCompile(`uses:\s*["']?` + regexp.QuoteMeta(action) + `(/[^@\s]*)?@`)
	for _, f := range files {
		if !strings.HasPrefix(f, workflowsDir+"/") && !strings.HasPrefix(f, ".github/actions/") {
			continue
		}
		if p.gone(f) {
			continue
		}
		content, ok := p.writes[f]
		if !ok {
			b, err := os.ReadFile(filepath.Clean(filepath.Join(root, f)))
			if err != nil {
				return false, readErr(f, err)
			}
			content = string(b)
		}
		if uses.MatchString(content) {
			return true, nil
		}
	}
	return false, nil
}

// dropChecks は、manifest の検査を gate の検査の宣言から外す書き換えを p へ加えます。宣言は lib/checksdecl で
// 読み、外した後も同じ読み手で読め、木だけで決まる必須の検査（TreeChecks）が残ることを確かめてから書く。宣言に
// 無い名前は、外したつもりで残る経路になるのでエラーにする。複数の domain が名指す検査は1度だけ外す。残る検査の paths からは、
// ds が消すパスを落とす（[keptPaths]）。外す検査も落とす path も無ければ書かない。
func dropChecks(root string, ds []domain, p *plan) error {
	targets := checkTargets(ds)
	b, err := os.ReadFile(filepath.Clean(filepath.Join(root, checksdecl.File)))
	if len(targets) == 0 && os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return readErr(checksdecl.File, err)
	}
	decl, err := checksdecl.Parse(b)
	if err != nil {
		return xerrors.Join(errRead, xerrors.Wrap(err, checksdecl.File))
	}
	drop := map[string]bool{}
	for _, name := range targets {
		if !slices.Contains(decl.Names(), name) {
			return xerrors.Wrap(errMissingCheck, name)
		}
		drop[name] = true
	}
	kept, dropped, err := keptChecks(decl.Checks, drop, ds)
	if err != nil {
		return err
	}
	if len(targets) == 0 && !dropped {
		return nil
	}
	decl.Checks = kept
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(decl); err != nil {
		return readErr(checksdecl.File, err)
	}
	after, err := checksdecl.Parse(buf.Bytes())
	if err != nil {
		return xerrors.Join(errRead, xerrors.Wrapf(err, "%s を外した後", checksdecl.File))
	}
	if len(after.TreeChecks()) == 0 {
		return xerrors.Wrapf(checksdecl.ErrNoChecks, "❌ %s を外した後に scope が tree で required の検査がありません（木だけで決まる必須の検査が0件です）", checksdecl.File)
	}
	p.droppedChecks = append(p.droppedChecks, targets...)
	p.writes[checksdecl.File] = buf.String()
	return nil
}

// keptChecks は、checks から drop の検査を外し、残る検査とその部分の paths から ds が消すパスを落とします。dropped は、落とした path が
// 在るか。落とすと paths が空になる検査か部分は、常に走るものに変わるので [errEmptiedPaths]。
func keptChecks(checks []checksdecl.Check, drop map[string]bool, ds []domain) (kept []checksdecl.Check, dropped bool, err error) {
	for _, c := range checks {
		if drop[c.Name] {
			continue
		}
		paths := keptPaths(c.Paths, ds)
		if len(paths) != len(c.Paths) {
			if len(paths) == 0 {
				return nil, false, xerrors.Wrap(errEmptiedPaths, c.Name)
			}
			c.Paths, dropped = paths, true
		}
		parts, partDropped, err := keptParts(c, ds)
		if err != nil {
			return nil, false, err
		}
		c.Parts, dropped = parts, dropped || partDropped
		kept = append(kept, c)
	}
	return kept, dropped, nil
}

// keptParts は、検査 c の部分を、paths から ds が消すパスを落として返します。dropped と誤りは [keptChecks] と同じ。
func keptParts(c checksdecl.Check, ds []domain) (parts []checksdecl.Part, dropped bool, err error) {
	parts = slices.Clone(c.Parts)
	for i, part := range parts {
		paths := keptPaths(part.Paths, ds)
		if len(paths) == len(part.Paths) {
			continue
		}
		if len(paths) == 0 {
			return nil, false, xerrors.Wrap(errEmptiedPaths, checksdecl.PartRef(c.Name, part.Name))
		}
		parts[i].Paths, dropped = paths, true
	}
	return parts, dropped, nil
}

// keptPaths は、paths のうち、ds が消すパスかその下だけを指すもの（末尾の `/**` を除いて比べる）を除いて返します。
func keptPaths(paths []string, ds []domain) []string {
	var deletes []string
	for _, d := range ds {
		deletes = append(deletes, d.paths...)
	}
	return slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return under(strings.TrimSuffix(p, "/**"), deletes) })
}

// checkTargets は、manifest の検査の名前を、重ねずに manifest の順で返します。
func checkTargets(ds []domain) []string {
	var targets []string
	for _, d := range ds {
		for _, c := range d.checks {
			if !slices.Contains(targets, c) {
				targets = append(targets, c)
			}
		}
	}
	return targets
}

// dropReleaseChecks は、manifest の検査を usecase ごとの必須の検査の宣言（common_checks と other_checks）から外す
// 書き換えを p へ加えます。宣言は lib/releasecheckdecl で読み、外した後も同じ読み手で読めることを確かめてから
// 書く（common_checks が空になれば、その読み手が落とす）。release-checks-lint は、checks.json から消えた検査が
// ここに残ると落ちる。どちらの欄にも無い manifest の検査は、外す対象が無いだけなのでエラーにしない。
func dropReleaseChecks(root string, ds []domain, p *plan) error {
	targets := checkTargets(ds)
	if len(targets) == 0 {
		return nil
	}
	b, err := os.ReadFile(filepath.Clean(filepath.Join(root, releasecheckdecl.File)))
	if err != nil {
		return readErr(releasecheckdecl.File, err)
	}
	decl, err := releasecheckdecl.Parse(b)
	if err != nil {
		return xerrors.Join(errRead, xerrors.Wrap(err, releasecheckdecl.File))
	}
	var found []string
	for _, name := range targets {
		_, other := decl.OtherChecks[name]
		if slices.Contains(decl.CommonChecks, name) || other {
			found = append(found, name)
		}
	}
	if len(found) == 0 {
		return nil
	}
	out, err := rewriteReleaseChecks(b, found)
	if err != nil {
		return readErr(releasecheckdecl.File, err)
	}
	after, err := releasecheckdecl.Parse(out)
	if err != nil {
		return xerrors.Join(errRead, xerrors.Wrapf(err, "%s から外した後", releasecheckdecl.File))
	}
	for _, name := range found {
		if _, other := after.OtherChecks[name]; slices.Contains(after.CommonChecks, name) || other {
			return xerrors.Wrapf(errStillListed, "%s: %s", releasecheckdecl.File, name)
		}
	}
	p.droppedReleaseChecks = append(p.droppedReleaseChecks, found...)
	p.writes[releasecheckdecl.File] = string(out)
	return nil
}

// rewriteReleaseChecks は、宣言の common_checks と other_checks から drop の名前を外した写しを返します。触らない欄は
// 元の字面のまま残し、外した欄も元の並びで書く —— 構造体の map を通して書き直すと、キーが辞書順に並べ替わり、
// 取り除きに関わらない差分が下流の最初の commit に混ざる。
func rewriteReleaseChecks(raw []byte, drop []string) ([]byte, error) {
	top, err := topLevelFields(raw)
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(top))
	for _, f := range top {
		val := string(f.value)
		switch f.key {
		case "common_checks":
			val, err = dropFromArray(f.value, drop)
		case "other_checks":
			val, err = dropFromObject(f.value, drop)
		}
		if err != nil {
			return nil, xerrors.Wrap(err, f.key)
		}
		lines = append(lines, "  "+quote(f.key)+": "+val)
	}
	return []byte("{\n" + strings.Join(lines, ",\n") + "\n}\n"), nil
}

type rawField struct {
	key   string
	value json.RawMessage
}

// topLevelFields は、object の最上位のキーと値の元の字面を、書かれた順で返します。
func topLevelFields(raw []byte) ([]rawField, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, xerrors.New("object で始まりません")
	}
	var fields []rawField
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := t.(string)
		if !ok {
			return nil, xerrors.Newf("キーが文字列ではありません: %v", t)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		fields = append(fields, rawField{key: key, value: v})
	}
	return fields, nil
}

// dropFromArray は、文字列の配列 v から drop の名前を外し、宣言の字下げ（要素は4つ）で書きます。
func dropFromArray(v json.RawMessage, drop []string) (string, error) {
	var names []string
	if err := json.Unmarshal(v, &names); err != nil {
		return "", err
	}
	kept := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(drop, n) })
	if len(kept) == len(names) {
		return string(v), nil
	}
	if len(kept) == 0 {
		return "[]", nil
	}
	lines := make([]string, len(kept))
	for i, n := range kept {
		lines[i] = "    " + quote(n)
	}
	return "[\n" + strings.Join(lines, ",\n") + "\n  ]", nil
}

// dropFromObject は、値が文字列の object v から drop の名前のキーを外し、元の並びと宣言の字下げで書きます。
func dropFromObject(v json.RawMessage, drop []string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(v))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", xerrors.New("object ではありません")
	}
	var lines []string
	removed := false
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return "", err
		}
		k, ok := t.(string)
		if !ok {
			return "", xerrors.Newf("キーが文字列ではありません: %v", t)
		}
		var val string
		if err := dec.Decode(&val); err != nil {
			return "", err
		}
		if slices.Contains(drop, k) {
			removed = true
			continue
		}
		lines = append(lines, "    "+quote(k)+": "+quote(val))
	}
	if !removed {
		return string(v), nil
	}
	if len(lines) == 0 {
		return "{}", nil
	}
	return "{\n" + strings.Join(lines, ",\n") + "\n  }", nil
}

// quote は、s を HTML の文字を逃がさずに JSON の文字列として書きます。
func quote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // 文字列の encode は失敗しない
	return strings.TrimSuffix(buf.String(), "\n")
}

// readErr は、path を読めない・解釈できないことを errRead で包みます。
func readErr(path string, err error) error {
	return xerrors.Wrapf(errRead, "%s: %v", path, err)
}

// under は、path が prefixes のいずれか（またはその配下）に当たるかを返します。
func under(path string, prefixes []string) bool {
	for _, pre := range prefixes {
		if path == pre || strings.HasPrefix(path, pre+"/") {
			return true
		}
	}
	return false
}

func report(w io.Writer, p plan) {
	fmt.Fprintf(w, "消すパス（%d 件）:\n", len(p.deletes))
	for _, d := range p.deletes {
		fmt.Fprintf(w, "  - %s\n", d)
	}
	if len(p.translations) > 0 {
		fmt.Fprintf(w, "消す訳: %d 件\n", len(p.translations))
	}
	files := append([]string(nil), p.markedFiles...)
	sort.Strings(files)
	fmt.Fprintf(w, "印を取り除くファイル（%d 件、印 %d 個）:\n", len(files), p.markerCount)
	for _, f := range files {
		fmt.Fprintf(w, "  - %s\n", f)
	}
	fmt.Fprintf(w, "外す pin（%d 件）:\n", len(p.droppedPins))
	for _, k := range p.droppedPins {
		fmt.Fprintf(w, "  - %s\n", k)
	}
	fmt.Fprintf(w, "gate の検査から外すもの（%d 件）:\n", len(p.droppedChecks))
	for _, c := range p.droppedChecks {
		fmt.Fprintf(w, "  - %s\n", c)
	}
	fmt.Fprintf(w, "usecase ごとの必須の検査から外すもの（%d 件）:\n", len(p.droppedReleaseChecks))
	for _, c := range p.droppedReleaseChecks {
		fmt.Fprintf(w, "  - %s\n", c)
	}
	fmt.Fprintf(w, "JSON の宣言から外すキー（%d 件）:\n", len(p.droppedJSONKeys))
	for _, k := range p.droppedJSONKeys {
		fmt.Fprintf(w, "  - %s\n", k)
	}
}

// apply は、plan を作業ツリーへ反映します。書き換えをすべて済ませてから消します。
func apply(root string, p plan) error {
	changes := make(map[string]string, len(p.writes))
	for f, c := range p.writes {
		changes[filepath.Join(root, f)] = c
	}
	// 消す側の root は書き換えの前に開く。開けないまま書き換えだけが済む部分適用にしない。
	r, err := os.OpenRoot(root)
	if err != nil {
		return xerrors.Wrapf(err, "❌ %s を開けません", root)
	}
	defer func() { _ = r.Close() }()
	if err := atomicwrite.Apply(changes, 0o644); err != nil {
		return xerrors.Wrap(err, "❌ 書き換えに失敗しました")
	}
	for _, d := range slices.Concat(p.deletes, p.translations) {
		if err := r.RemoveAll(d); err != nil {
			return xerrors.Wrapf(err, "❌ %s を消せません。書き換えは済んでいるので、始める前に変更が無かった木なら git reset --hard HEAD で戻ります", d)
		}
	}
	return nil
}
