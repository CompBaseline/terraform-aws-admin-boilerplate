package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/bringup"
	"scripts/lib/pendingenvs"
)

const (
	closedModule = "\nmodule \"organization_baseline\" {\n\tbootstrapping = []\n}\n"
	deniedLine   = "add module.organization_baseline.module.organization.aws_organizations_policy_attachment.this[\"deny-bootstrap-role/%s\"]\n"
)

func head(t *testing.T, root string) string {
	t.Helper()

	out, err := runGit(root)("rev-parse", "HEAD")
	require.NoError(t, err)

	return strings.TrimSpace(out)
}

func commitAll(t *testing.T, root string) {
	t.Helper()

	git := runGit(root)
	_, err := git("add", "-A")
	require.NoError(t, err)
	_, err = git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "commit", "-q", "-m", "x")
	require.NoError(t, err)
}

// memberRepo は、keep の env だけを置き終え、管理アカウントの立ち上げを閉じた木を commit したリポジトリを返す。
func memberRepo(t *testing.T, keep string) string {
	t.Helper()

	files := completeFiles()
	files[adminIdentity] += closedModule
	files[adminImportsTest] = "run \"closed\" {\n  assert {\n    " + closedCondition + "\n    " + closedMessage + "\n  }\n}\n"
	files[policyDeclFile] = strings.Replace(files[policyDeclFile], `"policy_plan": {`, `"policy_plan": { "state_backend": { "instances": { "state-backend": [] } },`, 1)

	files[expectedPlanFile] = ""
	for _, env := range pendingenvs.Members() {
		files[expectedPlanFile] += strings.Replace(deniedLine, "%s", env, 1)
	}

	root := repo(t, files)
	require.NoError(t, run([]string{"apply", "-keep", keep}, root, runGit(root), &bytes.Buffer{}))
	unnameAdmin(t, root)
	commitAll(t, root)

	return root
}

// unnameAdmin は、管理アカウントの bootstrap を終えたときに人が外す、admin の承認者の名指しを外す。
func unnameAdmin(t *testing.T, root string) {
	t.Helper()

	src := strings.ReplaceAll(readFile(t, root, environmentsFile), `, "`+bringup.ReviewersKey+`": ["`+bringup.Reviewer+`"]`, "")
	require.NotContains(t, src, bringup.ReviewersKey)
	require.NoError(t, os.WriteFile(filepath.Join(root, environmentsFile), []byte(src), 0o600)) //nolint:gosec // テストの木
}

func Test_runStage(t *testing.T) {
	t.Parallel()

	for env, keep := range map[string]string{"log-archive": "", "security": "log-archive", "dev": "log-archive", "prd": "log-archive,dev,stg"} {
		t.Run(env+" の段1 は、3つのファイルの1か所ずつだけを変える", func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, keep)

			var out bytes.Buffer
			require.NoError(t, run([]string{"stage", "-env", env, "-stage", "1"}, root, runGit(root), &out))

			assert.Equal(t, "0\t1\t"+expectedPlanFile+"\n1\t1\t"+adminIdentity+"\n2\t2\t"+adminImportsTest+"\n", unstaged(t, root))
			assert.Contains(t, readFile(t, root, adminIdentity), `bootstrapping = ["`+env+`"]`)
			assert.Contains(t, readFile(t, root, adminImportsTest), `bootstrapping_account_ids) == ["`+env+`"]`)
			assert.NotContains(t, readFile(t, root, expectedPlanFile), "deny-bootstrap-role/"+env+`"`)
			assert.Contains(t, out.String(), restore)
		})
	}

	t.Run("dry-run は計画を出し、何も書かない", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "")

		var out bytes.Buffer
		require.NoError(t, run([]string{"stage", "-env", "log-archive", "-stage", "1", "-dry-run"}, root, runGit(root), &out))
		assert.Contains(t, out.String(), "変える: "+adminIdentity)
		assert.Empty(t, changedFiles(t, root))
	})

	for name, args := range map[string][]string{
		"段が無い": {"-env", "log-archive"}, "まだ作れない段": {"-env", "log-archive", "-stage", "2"}, "env が無い": {"-stage", "1"},
		"管理アカウント": {"-env", "admin", "-stage", "1"}, "知らない引数": {"-env", "log-archive", "-stage", "1", "x"},
	} {
		t.Run(name+"なら errUsage", func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, "")
			require.ErrorIs(t, run(append([]string{"stage"}, args...), root, runGit(root), &bytes.Buffer{}), errUsage)
			assert.Empty(t, changedFiles(t, root))
		})
	}

	t.Run("完成の木では、記録が無いので errRecord", func(t *testing.T) {
		t.Parallel()
		root := repo(t, completeFiles())
		require.ErrorIs(t, run([]string{"stage", "-env", "dev", "-stage", "1"}, root, runGit(root), &bytes.Buffer{}), errRecord)
	})

	t.Run("作業ツリーに変更が在れば errDirty", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "")
		require.NoError(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("書きかけ"), 0o600))
		require.ErrorIs(t, run([]string{"stage", "-env", "log-archive", "-stage", "1"}, root, runGit(root), &bytes.Buffer{}), errDirty)
	})
}

type changeTree func(*testing.T, string)

func appended(file, s string) changeTree {
	return func(t *testing.T, root string) {
		t.Helper()

		body := ""
		if _, err := os.Stat(filepath.Join(root, file)); err == nil {
			body = readFile(t, root, file)
		}

		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(body+s), 0o600)) //nolint:gosec // テストの木
	}
}

func replaced(file, from, to string) changeTree {
	return func(t *testing.T, root string) { t.Helper(); rewrite(t, root, file, from, to) }
}

// checkProblems は、log-archive だけを置き終えた木に変更を1つずつ当て、dev を足す前の検査 f が、それを1件だけ名指すことを見る。
func checkProblems(t *testing.T, f func(*tree, string) ([]string, error), cases map[string]struct {
	change changeTree
	want   string
},
) {
	t.Helper()

	problems := func(t *testing.T, change changeTree) []string {
		t.Helper()

		root := memberRepo(t, "log-archive")
		change(t, root)
		commitAll(t, root)

		tr, err := openTree(root, runGit(root))
		require.NoError(t, err)
		got, err := f(tr, "dev")
		require.NoError(t, err)

		return got
	}

	t.Run("足せる木では所見が無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, problems(t, appended("README.md", "x\n")))
	})

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := problems(t, c.change)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], c.want)
		})
	}
}

func Test_ready(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		env, keep string
		change    changeTree
		want      []string
	}{
		"置き終えた env": {"dev", "log-archive,dev", nil, []string{"pending_envs に載っていません"}},
		"順に反する env": {"prd", "log-archive,dev", nil, []string{"prd より先に stg", "先行になる stg の行がありません"}},
		"残りの在る木": {"dev", "log-archive", func(t *testing.T, root string) {
			t.Helper()
			appended(adminIdentity, "removed {\n  from = module.x\n}\n")(t, root)
			appended(workflowDir+"terraform-plan-dev.yaml", "on: {}\n")(t, root)
		}, []string{"removed", "terraform-plan-dev.yaml"}},
	} {
		t.Run(name+"は、足りないものをすべて名指して errNotReady", func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, c.keep)
			if c.change != nil {
				c.change(t, root)
				commitAll(t, root)
			}

			tr, err := openTree(root, runGit(root))
			require.NoError(t, err)

			err = ready(tr, c.env)
			require.ErrorIs(t, err, errNotReady)

			for _, want := range c.want {
				require.ErrorContains(t, err, want)
			}
		})
	}
}

func Test_identityProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, identityProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"Identity Center が無効の間":      {replaced(adminIdentity, "identity_center_enabled = true", "identity_center_enabled = false"), "identity_center_enabled"},
		"実行者の名前が残る間":                 {replaced(adminIdentity, executorKey+" = null", executorKey+` = "x"`), executorKey},
		"別のファイルに一時の module が残る木":     {appended(adminIdentityDir+"bringup.tf", "module \"state_backend_log_archive\" {}\n"), "module.state_backend_log_archive"},
		"main.tf に一時の provider が残る木": {appended(adminIdentity, "provider \"aws\" {\n  alias = \"log_archive\"\n}\n"), "alias log_archive"},
	})

	t.Run("ほかの env の立ち上げの途中なら errNotReady", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "log-archive")
		rewrite(t, root, adminIdentity, "bootstrapping = []", `bootstrapping = ["stg"]`)
		commitAll(t, root)

		tr, err := openTree(root, runGit(root))
		require.NoError(t, err)
		_, err = identityProblems(tr, "dev")
		require.ErrorIs(t, err, errNotReady)
	})
}

func Test_instanceProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, instanceProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"一時の module の行が残る木": {replaced(policyDeclFile, `"state-backend": []`, `"state-backend": [], "admin-identity": []`), "admin-identity が残っています"},
	})
}

func Test_branchProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, branchProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"bringing_up が残る木": {replaced(branchesFile, `"env": "log-archive"`, `"env": "log-archive", "bringing_up": true`), "log-archive の行に bringing_up"},
		"env の行が既に在る木":     {replaced(branchesFile, `"deploy": [`, `"deploy": [{ "branch": "develop", "env": "dev" },`), "dev の行が既に在ります"},
	})
}

func Test_environmentProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, environmentProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"env の行が既に在る木": {replaced(environmentsFile, "[\n", "[\n{ \"name\": \"dev-ops-plan\" },\n"), "dev-ops-plan"},
		"承認者の名指しが残る木":  {replaced(environmentsFile, `"name": "log-archive-ops-plan"`, `"name": "log-archive-ops-plan", "bringing_up_reviewers": ["repository-owner"]`), "log-archive を名指しています"},
	})
}

func Test_fragmentProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, fragmentProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"workflow が既に在る木":      {appended(workflowDir+"terraform-plan-dev.yaml", "on: {}\n"), "terraform-plan-dev.yaml が既に在ります"},
		"検査の行が既に在る木":           {replaced(checksFile, `"checks": [`, `"checks": [{ "name": "x", "plan_env": "dev" },`), "plan_env が dev"},
		"mock の root の行が既に在る木": {replaced(policyDeclFile, `"env_mock_roots": {`, `"env_mock_roots": { "x": { "dir": "env/dev/identity" },`), "env/dev/identity"},
	})
}

func Test_openAccount(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		adminIdentity:    closedModule,
		adminImportsTest: closedCondition + "\n" + closedMessage + "\n",
		expectedPlanFile: strings.Replace(deniedLine, "%s", "dev", 1),
	}

	for name, file := range map[string]string{"assert が無い": adminImportsTest, "期待する plan の行が無い": expectedPlanFile, "呼び出しが無い": adminIdentity} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			broken := maps.Clone(files)
			broken[file] = "# 空\n"
			require.ErrorIs(t, openAccount(opened(t, broken), "dev"), errShape)
		})
	}
}

func Test_replaceOnce(t *testing.T) {
	t.Parallel()

	t.Run("ちょうど1つのときだけ替える", func(t *testing.T) {
		t.Parallel()

		got, err := replaceOnce("a b", "a", "c")
		require.NoError(t, err)
		assert.Equal(t, "c b", got)

		for _, src := range []string{"", "a a"} {
			_, err = replaceOnce(src, "a", "c")
			require.ErrorIs(t, err, errShape)
		}
	})
}

func Test_setBootstrapping(t *testing.T) {
	t.Parallel()

	t.Run("organization_baseline の値だけを替える", func(t *testing.T) {
		t.Parallel()

		got, err := setBootstrapping("module \"x\" {\n\tbootstrapping = []\n}\n"+closedModule, "dev")
		require.NoError(t, err)
		assert.Equal(t, "module \"x\" {\n\tbootstrapping = []\n}\n\nmodule \"organization_baseline\" {\n\tbootstrapping = [\"dev\"]\n}\n", got)
	})
}

func Test_emptyBootstrapping(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want error
	}{
		"空の一覧":       {closedModule, nil},
		"env が入っている": {`module "organization_baseline" { bootstrapping = ["dev"] }`, errNotReady},
		"式で組み立てている":  {`module "organization_baseline" { bootstrapping = local.x }`, errNotReady},
		"null":       {`module "organization_baseline" { bootstrapping = null }`, errNotReady},
		"引数が無い":      {`module "organization_baseline" {}`, errShape},
		"呼び出しが無い":    {``, errShape},
		"HCL を読めない":  {`module "`, errShape},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := emptyBootstrapping(c.src)
			require.ErrorIs(t, err, c.want)
		})
	}
}

func Test_orderProblems(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		env    string
		placed []string
		want   int
	}{
		"最初の log-archive":     {"log-archive", nil, 0},
		"最初の security":        {"security", nil, 1},
		"log-archive の後の dev": {"dev", []string{"log-archive"}, 0},
		"最初の prd":             {"prd", nil, 3},
		"dev と stg の後の prd":   {"prd", []string{"log-archive", "dev", "stg"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Len(t, orderProblems(c.env, c.placed), c.want)
		})
	}
}

func Test_leftover(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		"removed {}": "removed", `module "state_backend_log_archive" {}`: "module.state_backend_log_archive", `module "deployment_identity_prd" {}`: "module.deployment_identity_prd",
		`provider "aws" { alias = "dev" }`: "provider の alias dev", `module "state_backend" {}`: "", `provider "aws" { alias = "us_east_1" }`: "", `provider "aws" {}`: "",
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()

			body, err := parseBody(src+"\n", "x.tf")
			require.NoError(t, err)
			require.Len(t, body.Blocks, 1)
			assert.Equal(t, want, leftover(body.Blocks[0]))
		})
	}
}

func Test_appendRows(t *testing.T) {
	t.Parallel()

	t.Run("値の一致する行だけを、前の所見の後ろに足す", func(t *testing.T) {
		t.Parallel()

		got, err := appendRows([]string{"前"}, `{"a": [{"n": "x"}, {"n": "y"}, {"m": "x"}]}`, "f", "n", []string{"x"}, "a")
		require.NoError(t, err)
		assert.Equal(t, []string{"前", "f に、n が x の行が既に在ります"}, got)

		_, err = appendRows(nil, `{}`, "f", "n", []string{"x"}, "a")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_parseBody(t *testing.T) {
	t.Parallel()

	t.Run("読めなければ errShape", func(t *testing.T) {
		t.Parallel()

		body, err := parseBody("a = 1\n", "x.tf")
		require.NoError(t, err)
		v, diags := body.Attributes["a"].Expr.Value(nil)
		require.False(t, diags.HasErrors())
		assert.True(t, v.RawEquals(cty.NumberIntVal(1)))

		_, err = parseBody("a = ", "x.tf")
		require.ErrorIs(t, err, errShape)
	})
}
