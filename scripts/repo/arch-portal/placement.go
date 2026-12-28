package main

import (
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/orgdecl"
	"scripts/lib/releasecheckdecl"
	"scripts/lib/xerrors"
)

const (
	envDir = "env"
	// orgUsecase を呼ぶ root のアカウントが、管理アカウントである（ADR-0604 決定3）。
	orgUsecase = "organization-baseline"
	orgModule  = "usecases/" + orgUsecase + "/internal/organization"
	// identityRoot は、アカウントの2つの root のうち、identity の root のディレクトリの名前。
	identityRoot = "identity"
)

var errPlacement = xerrors.New("❌ アカウントと usecase の対応を、宣言から決められません")

// account は、1つのアカウントに置く usecase です。
type account struct {
	env string
	// ouPath は、組織の Root からの OU の並び。管理アカウントでは空。
	ouPath             []string
	identity, workload []string
}

// placement は、アカウントと usecase の対応です。accounts の先頭が管理アカウントで、残りは env の昇順。
type placement struct {
	accounts []account
	// calls は、usecase の名前から、それを呼ぶ root への写し。
	calls map[string][]string
}

// readPlacement は、env/ の module の呼び出しと、organization-baseline のアカウントの宣言から、対応を作ります。宣言の
// アカウントの集合が env/ のディレクトリの集合とちょうど一致しなければ落とす。
func readPlacement(root string) (placement, error) {
	fsys := os.DirFS(root)
	calls, err := releasecheckdecl.CallingRoots(fsys)
	if err != nil {
		return placement{}, xerrors.Join(errPlacement, err)
	}
	members, err := readMembers(fsys)
	if err != nil {
		return placement{}, xerrors.Join(errPlacement, err)
	}
	if len(calls[orgUsecase]) != 1 {
		return placement{}, xerrors.Wrapf(errPlacement, "%s を呼ぶ root が %d 個あります（管理アカウントの1個だけのはず）", orgUsecase, len(calls[orgUsecase]))
	}
	management, _, err := splitRoot(calls[orgUsecase][0])
	if err != nil {
		return placement{}, err
	}
	accounts := []account{{env: management}}
	for _, m := range members {
		accounts = append(accounts, account{env: m.Env, ouPath: m.OUPath})
	}
	if err := matchEnvs(fsys, accounts); err != nil {
		return placement{}, err
	}
	for _, u := range slices.Sorted(maps.Keys(calls)) {
		for _, r := range calls[u] {
			env, identity, err := splitRoot(r)
			if err != nil {
				return placement{}, err
			}
			i := slices.IndexFunc(accounts, func(a account) bool { return a.env == env })
			if identity {
				accounts[i].identity = append(accounts[i].identity, u)
			} else {
				accounts[i].workload = append(accounts[i].workload, u)
			}
		}
	}

	return placement{accounts: accounts, calls: calls}, nil
}

// splitRoot は、root のディレクトリ（`env/<名前>` か `env/<名前>/identity`）を、env の名前と identity の root かに分けます。
func splitRoot(dir string) (env string, identity bool, err error) {
	parts := strings.Split(dir, "/")
	switch {
	case len(parts) == 2 && parts[0] == envDir:
		return parts[1], false, nil
	case len(parts) == 3 && parts[0] == envDir && parts[2] == identityRoot:
		return parts[1], true, nil
	default:
		return "", false, xerrors.Wrapf(errPlacement, "root %s が、%s/<名前> でも %s/<名前>/%s でもありません", dir, envDir, envDir, identityRoot)
	}
}

// matchEnvs は、accounts と env/ のディレクトリの名前が、重複も過不足も無く一致することを確かめます。
func matchEnvs(fsys fs.FS, accounts []account) error {
	entries, err := fs.ReadDir(fsys, envDir)
	if err != nil {
		return xerrors.Join(errPlacement, err)
	}
	var dirs, declared []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	for _, a := range accounts {
		declared = append(declared, a.env)
	}
	slices.Sort(declared)
	if !slices.Equal(dirs, declared) {
		return xerrors.Wrapf(errPlacement, "宣言のアカウントは %s、%s/ は %s です", strings.Join(declared, "・"), envDir, strings.Join(dirs, "・"))
	}

	return nil
}

// readMembers は、組織のメンバーアカウントと、それぞれの OU を読みます。
func readMembers(fsys fs.FS) ([]orgdecl.Member, error) {
	ous, err := readHCL(fsys, path.Join(orgModule, "main.tf"))
	if err != nil {
		return nil, err
	}
	accounts, err := readHCL(fsys, path.Join(orgModule, "accounts.tf"))
	if err != nil {
		return nil, err
	}
	hierarchy, err := orgdecl.OUHierarchy(ous)
	if err != nil {
		return nil, err
	}

	return orgdecl.Members(accounts, hierarchy)
}

func readHCL(fsys fs.FS, name string) (*hclsyntax.Body, error) {
	src, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, xerrors.Wrap(err, name)
	}
	f, diags := hclsyntax.ParseConfig(src, name, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, xerrors.Wrapf(errPlacement, "%s を HCL として読めません: %s", name, diags.Error())
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil, xerrors.Wrapf(errPlacement, "%s の本体を読めません", name)
	}

	return body, nil
}
