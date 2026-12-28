// release-checks-lint は、usecase ごとの必須の検査の宣言（`.github/settings/release-checks.json`）を、木の実物と
// 突き合わせます（ADR-0702 決定13-16）。
//
// 解いている問題:
//
// 宣言の読み手は、宣言に載った usecase・検査・Policy の package だけを見ます。足した usecase や検査や package を
// 宣言へ振り忘れると、読み手はそれを見ないまま緑を返します。この lint は、次をそれぞれ宣言のどちらかの側（対象か、
// 理由を付けた対象外）にちょうど1回ずつ振っていることを確かめます。
//
//   - `usecases/` の下のディレクトリ
//   - `checks.json` の、木だけで決まる必須の検査（scope が tree で required、plan_env を持たない。checksdecl.TreeChecks）
//   - `conftest/plan` の、規則（行頭の `deny contains`）を持つ package
//
// あわせて、対象の usecase ごとに、宣言の envs と、module の source にその usecase を名指す env を両方向に照らします。宣言に在って
// 呼ばなくてもよいのは、root の無い env（lib/pendingenvs）と、conftest/hcl/root の宣言 required_callers の except の env だけです。
// 宣言の env の root がすべて在るのに呼び出しが0件なら、except が在っても落とします。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/checksdecl"
	"scripts/lib/lintreport"
	"scripts/lib/pendingenvs"
	"scripts/lib/policyresult"
	"scripts/lib/releasecheckdecl"
	"scripts/lib/xerrors"
)

const (
	usecasesDir = "usecases"
	policyDir   = "conftest/plan"
	// managementEnv は、いつも在る env です。
	managementEnv = "admin"
	// readErrFormat は、読み取れなかった宣言かディレクトリの名前を添える誤りの書式です。
	readErrFormat = "%s の読み取り"
)

var (
	errViolations = xerrors.New("宣言と木が食い違っています")
	errEmpty      = xerrors.New("突き合わせる対象がありません")
	errUsage      = xerrors.New("usage: release-checks-lint（引数を受けません）")
)

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:], os.Stdout, "."); err != nil {
		if xerrors.Is(err, errEmpty) {
			log.Printf("❌ release-checks-lint: %v", err)
			os.Exit(2)
		}
		log.Fatalf("❌ release-checks-lint: %v", err)
	}
}

// run は、root（リポジトリ直下）の宣言と木を突き合わせ、違反を out へ書きます。
func run(args []string, out io.Writer, root string) error {
	fsys := os.DirFS(root)

	fset := flag.NewFlagSet("release-checks-lint", flag.ContinueOnError)
	fset.SetOutput(out)
	if err := fset.Parse(args); err != nil {
		return err
	}
	if fset.NArg() > 0 {
		return errUsage
	}

	raw, err := fs.ReadFile(fsys, releasecheckdecl.File)
	if err != nil {
		return xerrors.Wrapf(err, readErrFormat, releasecheckdecl.File)
	}
	d, err := releasecheckdecl.Parse(raw)
	if err != nil {
		return err
	}

	rawChecks, err := fs.ReadFile(fsys, checksdecl.File)
	if err != nil {
		return xerrors.Wrapf(err, readErrFormat, checksdecl.File)
	}
	checks, err := checksdecl.Parse(rawChecks)
	if err != nil {
		return xerrors.Wrapf(err, "%s", checksdecl.File)
	}

	dirs, err := usecaseDirs(fsys)
	if err != nil {
		return err
	}

	pkgs, err := rulePackages(filepath.Join(root, policyDir))
	if err != nil {
		return err
	}

	roots, err := releasecheckdecl.CallingRoots(fsys)
	if err != nil {
		if xerrors.Is(err, releasecheckdecl.ErrNoCalls) {
			return xerrors.Wrap(errEmpty, err.Error())
		}
		return err
	}

	stage, err := readStage(root)
	if err != nil {
		return err
	}

	findings := slices.Concat(checkUsecases(d, dirs), checkCallers(d, roots, stage), checkChecks(d, checks), checkPackages(d, pkgs))

	if len(findings) > 0 {
		lintreport.Sort(findings)
		fmt.Fprintln(out, lintreport.Format(findings))
		return errViolations
	}

	fmt.Fprintf(out, "✅ release-checks-lint: usecase %d 件（対象 %d・対象外 %d）、検査 %d 件、package %d 件を、宣言のどちらかの側へ振っています\n",
		len(dirs), len(d.Usecases), len(d.ExcludedUsecases), len(checks.TreeChecks()), len(pkgs))

	return nil
}

// usecaseDirs は、usecases の直下のディレクトリの名前を返します。0件は errEmpty。
func usecaseDirs(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, usecasesDir)
	if err != nil {
		return nil, xerrors.Wrapf(err, readErrFormat, usecasesDir)
	}

	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}

	if len(out) == 0 {
		return nil, xerrors.Wrapf(errEmpty, "%s の下にディレクトリがありません", usecasesDir)
	}

	return out, nil
}

// rulePackages は、Policy の木（dir）の、規則を持つ package の名前を辞書順で返します。規則が1つも無い木は、
// policyresult.Rules が誤りとして返す。
func rulePackages(dir string) ([]string, error) {
	rules, err := policyresult.Rules(dir, os.ReadFile)
	if err != nil {
		return nil, xerrors.Wrapf(err, readErrFormat, policyDir)
	}

	var out []string
	for _, p := range slices.Sorted(maps.Keys(rules)) {
		if rules[p] > 0 {
			out = append(out, p)
		}
	}

	return out, nil
}

func finding(msg string, args ...any) lintreport.Finding {
	return lintreport.Finding{File: releasecheckdecl.File, Line: 1, Message: fmt.Sprintf(msg, args...)}
}

func checkUsecases(d releasecheckdecl.Decl, dirs []string) []lintreport.Finding {
	var out []lintreport.Finding
	for _, dir := range dirs {
		_, target := d.Usecases[dir]
		_, excluded := d.ExcludedUsecases[dir]
		if !target && !excluded {
			out = append(out, finding("usecase %s が usecases にも excluded_usecases にもありません", dir))
		}
	}

	for _, name := range slices.Concat(d.TargetNames(), slices.Sorted(maps.Keys(d.ExcludedUsecases))) {
		if !slices.Contains(dirs, name) {
			out = append(out, finding("usecase %s のディレクトリ %s/%s がありません", name, usecasesDir, name))
		}
	}

	return out
}

// envStage の unplaced は root の無い env、except は usecase ごとの、呼び出しを一時に外す env です。
type envStage struct {
	unplaced []string
	except   map[string][]string
}

// readStage は、root（リポジトリ直下）の conftest/hcl/root の宣言と env の root の有無から、env の段を読みます。
func readStage(root string) (envStage, error) {
	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, root)
	if err != nil {
		return envStage{}, err
	}

	raw, err := os.ReadFile(filepath.Clean(filepath.Join(root, filepath.FromSlash(pendingenvs.DeclFile))))
	if err != nil {
		return envStage{}, xerrors.Join(pendingenvs.ErrDecl, err)
	}

	var decl struct {
		Root struct {
			RequiredCallers map[string]struct {
				Except []string `json:"except"`
			} `json:"required_callers"`
		} `json:"root_decl"`
	}
	if err := json.Unmarshal(raw, &decl); err != nil {
		return envStage{}, xerrors.Join(pendingenvs.ErrDecl, err)
	}

	except := map[string][]string{}
	for name, c := range decl.Root.RequiredCallers {
		except[name] = c.Except
	}

	return envStage{unplaced: envs.Unplaced, except: except}, nil
}

// envOf は、env の root のディレクトリ（env/<env> か env/<env>/identity）の env の名前を返します。
func envOf(root string) string {
	env, _, _ := strings.Cut(strings.TrimPrefix(root, "env/"), "/")

	return env
}

// checkCallers は、対象の usecase ごとに、宣言の envs と実際に呼ぶ env を両方向に照らします。
func checkCallers(d releasecheckdecl.Decl, roots map[string][]string, stage envStage) []lintreport.Finding {
	var out []lintreport.Finding
	for _, name := range d.TargetNames() {
		declared := d.Usecases[name].Envs

		var calling []string
		for _, r := range roots[name] {
			calling = append(calling, envOf(r))
		}

		out = append(out, checkDeclaredEnvs(name, declared, calling, stage)...)

		for _, env := range slices.Compact(slices.Sorted(slices.Values(calling))) {
			if !slices.Contains(declared, env) {
				out = append(out, finding("env %s が usecase %s を呼びますが、usecases.%s.envs にありません", env, name, name))
			}
		}
	}

	return out
}

// checkDeclaredEnvs は、usecase name の宣言の envs（declared）が env の名前で、実際に呼ぶ env（calling）に在るかを照らします。root の
// 無い env と、呼ばないと宣言した env（except）は外します。except は、宣言の env の root がすべて在って呼び出しが0件なら効きません。
func checkDeclaredEnvs(name string, declared, calling []string, stage envStage) []lintreport.Finding {
	known := append([]string{managementEnv}, pendingenvs.Members()...)

	var except []string
	if len(calling) > 0 || slices.ContainsFunc(declared, func(env string) bool { return slices.Contains(stage.unplaced, env) }) {
		except = stage.except[name]
	}

	var out []lintreport.Finding
	for _, env := range declared {
		switch {
		case !slices.Contains(known, env):
			out = append(out, finding("usecases.%s.envs の %s は env の名前ではありません", name, env))
		case !slices.Contains(calling, env) && !slices.Contains(stage.unplaced, env) && !slices.Contains(except, env):
			out = append(out, finding("usecases.%s.envs の %s に、usecase %s を module の source に名指す root がありません", name, env, name))
		}
	}

	return out
}

func checkChecks(d releasecheckdecl.Decl, checks checksdecl.Decl) []lintreport.Finding {
	tree := checks.TreeChecks()

	var out []lintreport.Finding
	for _, c := range tree {
		_, other := d.OtherChecks[c]
		if !slices.Contains(d.CommonChecks, c) && !other {
			out = append(out, finding("検査 %s（木だけで決まる必須の検査）が common_checks にも other_checks にもありません", c))
		}
	}

	for _, c := range slices.Concat(d.CommonChecks, slices.Sorted(maps.Keys(d.OtherChecks))) {
		if !slices.Contains(tree, c) {
			out = append(out, finding("検査 %s は %s の、木だけで決まる必須の検査（scope が tree で required、plan_env を持たない）にありません", c, checksdecl.File))
		}
	}

	return out
}

func checkPackages(d releasecheckdecl.Decl, pkgs []string) []lintreport.Finding {
	owners := d.PackageOwners()

	var out []lintreport.Finding
	for _, p := range pkgs {
		_, owned := owners[p]
		_, excluded := d.ExcludedPackages[p]
		if !slices.Contains(d.CommonPackages, p) && !owned && !excluded {
			out = append(out, finding("package %s が common_packages にも usecases にも excluded_packages にもありません", p))
		}
	}

	declared := slices.Concat(d.CommonPackages, slices.Sorted(maps.Keys(owners)), slices.Sorted(maps.Keys(d.ExcludedPackages)))
	for _, p := range declared {
		if !slices.Contains(pkgs, p) {
			out = append(out, finding("package %s が %s の規則を持つ package にありません", p, policyDir))
		}
	}

	return out
}
