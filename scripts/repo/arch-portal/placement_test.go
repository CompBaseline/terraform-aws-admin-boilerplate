package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	orgOUs = `resource "aws_organizations_organizational_unit" "top" {
  for_each  = toset(["Work"])
  parent_id = local.root_id
}
resource "aws_organizations_organizational_unit" "sub" {
  for_each  = toset(["Prod"])
  parent_id = aws_organizations_organizational_unit.top["Work"].id
}
`
	orgAccounts = `locals {
  member_accounts = {
    prd = aws_organizations_organizational_unit.sub["Prod"].id
    dev = aws_organizations_organizational_unit.top["Work"].id
  }
}
`
)

func call(depth, usecase string) string {
	return "module \"" + usecase + "\" {\n  source = \"" + depth + "usecases/" + usecase + "\"\n}\n"
}

// putPlacement は、admin・dev・prd の3つのアカウントの宣言を root に置きます。prd は何も呼ばない。
func putPlacement(t *testing.T, root string) {
	t.Helper()
	put(t, root, orgModule+"/main.tf", orgOUs)
	put(t, root, orgModule+"/accounts.tf", orgAccounts)
	put(t, root, "env/README.md", "")
	put(t, root, "env/admin/identity/main.tf", call("../../../", orgUsecase))
	put(t, root, "env/admin/main.tf", call("../../", "tab"))
	put(t, root, "env/dev/main.tf", call("../../", "net")+call("../../", "tab"))
	put(t, root, "env/prd/versions.tf", "")
}

func Test_readPlacement(t *testing.T) {
	t.Parallel()

	t.Run("管理アカウントを先頭に、OU と2つの root の usecase を読む", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		putPlacement(t, root)
		got, err := readPlacement(root)
		require.NoError(t, err)
		assert.Equal(t, []account{
			{env: "admin", identity: []string{orgUsecase}, workload: []string{"tab"}},
			{env: "dev", ouPath: []string{"Work"}, workload: []string{"net", "tab"}},
			{env: "prd", ouPath: []string{"Work", "Prod"}},
		}, got.accounts)
	})

	// 今のアカウントの構成を固定する。増減や移動は、公開するページの変更として見直す。
	t.Run("リポジトリの宣言から、6つのアカウントと OU を読む", func(t *testing.T) {
		t.Parallel()
		got, err := readPlacement(filepath.Join("..", "..", ".."))
		require.NoError(t, err)
		ous := map[string][]string{}
		for _, a := range got.accounts {
			ous[a.env] = a.ouPath
			assert.NotEmpty(t, a.identity, a.env)
			assert.NotEmpty(t, a.workload, a.env)
		}
		assert.Equal(t, map[string][]string{
			"admin": nil, "security": {"Security"}, "log-archive": {"Security"},
			"dev": {"Workloads", "NonProd"}, "stg": {"Workloads", "NonProd"}, "prd": {"Workloads", "Prod"},
		}, ous)
		assert.Equal(t, "admin", got.accounts[0].env)
	})

	for name, spoil := range map[string]func(t *testing.T, root string){
		"env に、宣言に無いアカウントが在る": func(t *testing.T, root string) { t.Helper(); put(t, root, "env/new/main.tf", "") },
		"宣言のアカウントが env に無い": func(t *testing.T, root string) {
			t.Helper()
			require.NoError(t, os.Rename(filepath.Join(root, "env/prd"), filepath.Join(root, "gone")))
		},
		"組織の宣言を2つの root が呼ぶ": func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "env/dev/identity/main.tf", call("../../../", orgUsecase))
		},
		"組織の宣言をどこも呼ばない": func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "env/admin/identity/main.tf", call("../../../", "tab"))
		},
		"root の深さが違う": func(t *testing.T, root string) {
			t.Helper()
			put(t, root, "env/dev/a/b/main.tf", call("../../../../", "tab"))
		},
		"呼び出しが1つも無い": func(t *testing.T, root string) {
			t.Helper()
			for _, f := range []string{"env/admin/identity/main.tf", "env/admin/main.tf", "env/dev/main.tf"} {
				put(t, root, f, "")
			}
		},
		"アカウントの宣言が無い": func(t *testing.T, root string) { t.Helper(); put(t, root, orgModule+"/accounts.tf", "") },
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			putPlacement(t, root)
			spoil(t, root)
			_, err := readPlacement(root)
			require.ErrorIs(t, err, errPlacement)
		})
	}
}

func Test_splitRoot(t *testing.T) {
	t.Parallel()

	t.Run("2つの root を見分ける", func(t *testing.T) {
		t.Parallel()
		env, identity, err := splitRoot("env/dev")
		require.NoError(t, err)
		assert.Equal(t, "dev", env)
		assert.False(t, identity)
		env, identity, err = splitRoot("env/dev/identity")
		require.NoError(t, err)
		assert.Equal(t, "dev", env)
		assert.True(t, identity)
	})

	t.Run("ほかの形なら落ちる", func(t *testing.T) {
		t.Parallel()
		for _, dir := range []string{"env", "env/dev/other", "env/dev/identity/x", "x/dev", "x/dev/identity"} {
			_, _, err := splitRoot(dir)
			require.ErrorIs(t, err, errPlacement, dir)
		}
	})
}

func Test_matchEnvs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	put(t, root, "env/a/x", "")
	put(t, root, "env/b/x", "")

	t.Run("順が違っても、集合が同じなら通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, matchEnvs(os.DirFS(root), []account{{env: "b"}, {env: "a"}}))
	})

	t.Run("過不足か重複が在れば落ちる", func(t *testing.T) {
		t.Parallel()
		for _, as := range [][]account{nil, {{env: "a"}}, {{env: "a"}, {env: "b"}, {env: "c"}}, {{env: "a"}, {env: "b"}, {env: "b"}}} {
			require.ErrorIs(t, matchEnvs(os.DirFS(root), as), errPlacement)
		}
		require.ErrorIs(t, matchEnvs(os.DirFS(t.TempDir()), nil), errPlacement)
	})
}

func Test_readMembers(t *testing.T) {
	t.Parallel()

	t.Run("env の昇順で返す", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		putPlacement(t, root)
		got, err := readMembers(os.DirFS(root))
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "dev", got[0].Env)
	})

	t.Run("どちらかの宣言が無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		for _, f := range []string{"main.tf", "accounts.tf"} {
			root := t.TempDir()
			putPlacement(t, root)
			require.NoError(t, os.Remove(filepath.Join(root, orgModule, f)))
			_, err := readMembers(os.DirFS(root))
			require.ErrorIs(t, err, os.ErrNotExist)
		}
	})
}

func Test_readHCL(t *testing.T) {
	t.Parallel()

	t.Run("本体を返し、壊れた字面なら落ちる", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, root, "good.tf", "locals {}\n")
		put(t, root, "bad.tf", "locals {")
		body, err := readHCL(os.DirFS(root), "good.tf")
		require.NoError(t, err)
		assert.Len(t, body.Blocks, 1)
		_, err = readHCL(os.DirFS(root), "bad.tf")
		require.ErrorIs(t, err, errPlacement)
	})
}
