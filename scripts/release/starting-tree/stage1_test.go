package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/bringup"
	"scripts/lib/pendingenvs"
	"scripts/lib/testenv"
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
	files[adminIdentity] += strings.Replace(closedModule, "{\n", "{\n\tsource        = \"../../../usecases/organization-baseline\"\n", 1)
	files["usecases/organization-baseline/main.tf"] = "resource \"aws_iam_role\" \"r\" {}\n"
	files[adminImportsTest] = "run \"closed\" {\n  assert {\n    " + closedCondition + "\n    " + closedMessage + "\n  }\n}\n"
	files[policyDeclFile] = strings.Replace(files[policyDeclFile], `"policy_plan": {`, `"policy_plan": { "state_backend": { "instances": { "state-backend": [{}] } },`, 1)

	files[expectedPlanFile] = ""
	for _, env := range pendingenvs.Members() {
		files[expectedPlanFile] += strings.Replace(deniedLine, "%s", env, 1)
	}

	root := repo(t, files)
	require.NoError(t, run([]string{"apply", "-keep", keep}, root, runGit(root), &bytes.Buffer{}))
	unnameAdmin(t, root)
	commitAll(t, root)
	wireNext(t, root, keep)

	return root
}

// unnameAdmin は、管理アカウントの bootstrap を終えた後の木にする。
func unnameAdmin(t *testing.T, root string) {
	t.Helper()

	src := strings.ReplaceAll(readFile(t, root, environmentsFile), `, "`+bringup.ReviewersKey+`": ["`+bringup.Reviewer+`"]`, "")
	require.NotContains(t, src, bringup.ReviewersKey)
	require.NoError(t, os.WriteFile(filepath.Join(root, environmentsFile), []byte(src), 0o600)) //nolint:gosec // テストの木
}

func Test_runStage(t *testing.T) {
	t.Parallel()

	for env, keep := range map[string]string{"log-archive": "", "security": "log-archive", "dev": "log-archive,security", "prd": "log-archive,security,dev,stg"} {
		t.Run(env+" の段1 は、3つのファイルの1か所ずつだけを変える", func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, keep)
			identity, imports, expected := readFile(t, root, adminIdentity), readFile(t, root, adminImportsTest), readFile(t, root, expectedPlanFile)

			var out bytes.Buffer
			require.NoError(t, run(startArgs(env), root, runGit(root), &out))

			assert.Equal(t, "0\t1\t"+expectedPlanFile+"\n1\t1\t"+adminIdentity+"\n2\t2\t"+adminImportsTest+"\n", unstaged(t, root))
			assert.Equal(t, strings.Replace(identity, "bootstrapping = []", `bootstrapping = ["`+env+`"]`, 1), readFile(t, root, adminIdentity))
			assert.Equal(t, strings.NewReplacer("bootstrapping_account_ids) == []", `bootstrapping_account_ids) == ["`+env+`"]`,
				"が、立ち上げにアカウントを入れています（5つのメンバーアカウントはすべて閉じたまま）", "が立ち上げに入れるのは "+env+" だけです（ほかのメンバーアカウントは閉じたまま）").Replace(imports), readFile(t, root, adminImportsTest))
			assert.Equal(t, strings.Replace(expected, strings.Replace(deniedLine, "%s", env, 1), "", 1), readFile(t, root, expectedPlanFile))
			assert.Equal(t, " M "+expectedPlanFile+"\n M "+adminIdentity+"\n M "+adminImportsTest+"\n", changedFiles(t, root))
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
		"段が無い": {"-env", "log-archive"}, "知らない段": {"-env", "log-archive", "-stage", "6"}, "env が無い": {"-stage", "1"},
		"管理アカウント": {"-env", "admin", "-stage", "1"}, "知らない引数": {"-env", "log-archive", "-stage", "1", "x"},
		"段1 に -confirmed": {"-env", "log-archive", "-stage", "1", "-confirmed"}, "段1 に -seen": {"-env", "log-archive", "-stage", "1", "-seen", "x"},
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
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("作業ツリーに変更が在れば errDirty", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "")
		require.NoError(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("書きかけ"), 0o600))
		require.ErrorIs(t, run([]string{"stage", "-env", "log-archive", "-stage", "1"}, root, runGit(root), &bytes.Buffer{}), errDirty)
		assert.Equal(t, "書きかけ", readFile(t, root, "README.md"))
		assert.Equal(t, " M README.md\n", changedFiles(t, root))
	})

	t.Run("完成の木が履歴に無くても、-complete で渡せば作る", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "")
		git := runGit(root)
		complete, err := git("rev-parse", "HEAD~1")
		require.NoError(t, err)

		alone, err := git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit-tree", "HEAD^{tree}", "-m", "親の無い commit")
		require.NoError(t, err)
		_, err = git("update-ref", "HEAD", strings.TrimSpace(alone))
		require.NoError(t, err)

		args := []string{"stage", "-env", "log-archive", "-stage", "1"}
		require.ErrorIs(t, run(args, root, git, &bytes.Buffer{}), errRecord)
		assert.Empty(t, changedFiles(t, root))
		require.NoError(t, run(append(args, "-complete", strings.TrimSpace(complete)), root, git, &bytes.Buffer{}))
		assert.Contains(t, readFile(t, root, adminIdentity), `bootstrapping = ["log-archive"]`)
	})

	t.Run("始められない木では、何も書かずに errNotReady", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "")
		require.ErrorIs(t, run([]string{"stage", "-env", "dev", "-stage", "1"}, root, runGit(root), &bytes.Buffer{}), errNotReady)
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("最後に変えるファイルに行が無くても、先の2つを書かずに errShape", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "")
		rewrite(t, root, expectedPlanFile, strings.Replace(deniedLine, "%s", "log-archive", 1), "")
		commitAll(t, root)
		require.ErrorIs(t, run([]string{"stage", "-env", "log-archive", "-stage", "1"}, root, runGit(root), &bytes.Buffer{}), errShape)
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("書き込めなければ、何も変えずに errWrite と戻し方を返す", func(t *testing.T) {
		t.Parallel()
		testenv.RequireNonRoot(t, "root は権限の無いディレクトリにも書ける")

		root := memberRepo(t, "")
		dir := filepath.Join(root, filepath.Dir(expectedPlanFile))
		require.NoError(t, os.Chmod(dir, 0o500))       //nolint:gosec // 書けないディレクトリを作る
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // 片付けられるように戻す

		err := run([]string{"stage", "-env", "log-archive", "-stage", "1"}, root, runGit(root), &bytes.Buffer{})
		require.ErrorIs(t, err, errWrite)
		require.ErrorContains(t, err, restoreFailed)
		assert.Empty(t, changedFiles(t, root))
	})
}

func Test_startAccount(t *testing.T) {
	t.Parallel()

	for env, c := range map[string]struct {
		keep string
		want []string
	}{
		"security": {"log-archive", []string{"監査の段 config", "setup-audit-evidence-writer-check"}},
		"dev":      {"log-archive,security", []string{"監査の段 reader", "setup-audit-evidence-reader-check", "dev を足す"}},
	} {
		t.Run(env+" は、確かめた印が無ければ、確かめることを並べて errUnconfirmed", func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, c.keep)

			var out bytes.Buffer
			require.ErrorIs(t, run([]string{"stage", "-env", env, "-stage", "1"}, root, runGit(root), &out), errUnconfirmed)
			assert.Empty(t, changedFiles(t, root))

			for _, want := range c.want {
				assert.Contains(t, out.String(), want)
			}
		})
	}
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

func written(file, body string) changeTree {
	return func(t *testing.T, root string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(body), 0o600)) //nolint:gosec // テストの木
	}
}

func replaced(file, from, to string) changeTree {
	return func(t *testing.T, root string) { t.Helper(); rewrite(t, root, file, from, to) }
}

func checkProblems(t *testing.T, f func(*tree, string) ([]string, error), cases map[string]struct {
	change changeTree
	want   string
},
) {
	t.Helper()

	problems := func(t *testing.T, change changeTree) []string {
		t.Helper()

		root := memberRepo(t, "log-archive,security")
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
		"置き終えた env": {"dev", "log-archive,security,dev", nil, []string{"pending_envs に載っていません"}},
		"順に反する env": {"prd", "log-archive,security,dev", nil, []string{"prd より先に stg", "先行になる stg の行がありません"}},
		"残りの在る木": {"dev", "log-archive,security", func(t *testing.T, root string) {
			t.Helper()
			appended(adminIdentity, "removed {\n  from = module.x\n}\n")(t, root)
			appended(workflowDir+"terraform-plan-dev.yaml", "on: {}\n")(t, root)
		}, []string{"removed", "terraform-plan-dev.yaml"}},
		"どの検査の所見も落とさない木": {"dev", "log-archive,security", func(t *testing.T, root string) {
			t.Helper()
			rewrite(t, root, pendingenvs.DeclFile, `"pending_envs": [`, `"pending_envs": ["log-archive", `)
			appended(bootstrappingPlanFile, "x\n")(t, root)
			appended("env/log-archive/identity/imports.tf", "variable \"import_bootstrap\" {\n  default = true\n}\n")(t, root)
			rewrite(t, root, policyDeclFile, `"state-backend": [{}]`, `"state-backend": [{}], "admin-identity": []`)
			rewrite(t, root, policyDeclFile, `"bootstrap_executor_user_name": null`, `"bootstrap_executor_user_name": "x"`)
			rewrite(t, root, branchesFile, `"env": "log-archive"`, `"env": "log-archive", "bringing_up": true`)
			rewrite(t, root, environmentsFile, `"name": "log-archive-ops-plan"`, `"name": "log-archive-ops-plan", "bringing_up_reviewers": ["repository-owner"]`)
		}, []string{"pending_envs に残っています", bootstrappingPlanFile, "import_bootstrap", "instances に admin-identity", executorKey, "bringing_up が残っています", "を名指しています"}},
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

			err = ready(tr, c.env, 1)
			require.ErrorIs(t, err, errNotReady)

			for _, want := range c.want {
				require.ErrorContains(t, err, want)
			}
		})
	}
}

func Test_ready_unreadable(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		change changeTree
		want   error
	}{
		"pending_envs の宣言が壊れた木":       {replaced(pendingenvs.DeclFile, `"root_decl"`, `"x"`), pendingenvs.ErrDecl},
		"identity root の別の .tf が壊れた木": {appended(adminIdentityDir+"x.tf", "module \"\n"), errShape},
		"deploy が空の木":                 {written(branchesFile, `{"deploy": []}`), errShape},
		"承認者の名指しが空の配列の木":              {replaced(environmentsFile, `"name": "log-archive-ops-plan"`, `"name": "log-archive-ops-plan", "bringing_up_reviewers": []`), bringup.ErrDecl},
		"environment が0件の木":           {written(environmentsFile, "[]\n"), errShape},
	} {
		t.Run(name+"は、空と読まずに誤りを返す", func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, "log-archive,security")
			c.change(t, root)
			commitAll(t, root)

			tr, err := openTree(root, runGit(root))
			require.NoError(t, err)
			require.ErrorIs(t, ready(tr, "dev", 1), c.want)
		})
	}

	for _, f := range []string{adminIdentity, policyDeclFile, branchesFile, environmentsFile, checksFile} {
		t.Run(f+" が無ければ、名指して誤りを返す", func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, "log-archive,security")
			require.NoError(t, os.Remove(filepath.Join(root, f)))
			commitAll(t, root)

			tr, err := openTree(root, runGit(root))
			require.NoError(t, err)

			err = ready(tr, "dev", 1)
			require.ErrorIs(t, err, errShape)
			require.ErrorContains(t, err, f)
		})
	}
}

func Test_placedMembers(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		envs   pendingenvs.Envs
		change changeTree
		placed []string
		want   []string
	}{
		"root の有無が宣言と合う木":        {pendingenvs.Envs{Pending: []string{"stg", "prd"}}, nil, []string{"security", "log-archive", "dev"}, nil},
		"root の在る env が宣言に残る木":   {pendingenvs.Envs{Pending: []string{"stg", "prd", "dev"}}, nil, []string{"security", "log-archive", "dev"}, []string{"dev は root が在るのに"}},
		"root の無い env が宣言から外れた木": {pendingenvs.Envs{Pending: []string{"stg"}}, nil, []string{"security", "log-archive", "dev"}, []string{"prd は root がそろっていないのに"}},
		"identity root だけが欠けた木": {pendingenvs.Envs{Pending: []string{"stg", "prd"}}, func(t *testing.T, root string) {
			t.Helper()

			dir, err := os.OpenRoot(root)
			require.NoError(t, err)

			defer func() { require.NoError(t, dir.Close()) }()

			require.NoError(t, dir.RemoveAll("env/log-archive/identity"))
		}, []string{"security", "dev"}, []string{"log-archive は root がそろっていないのに"}},
		"追跡していない .tf だけが在る木": {pendingenvs.Envs{Pending: []string{"stg"}}, func(t *testing.T, root string) {
			t.Helper()

			for _, dir := range rootDirs("prd") {
				require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o750))
				appended(dir+"/override.tf", "locals {}\n")(t, root)
			}

			appended(".git/info/exclude", "\noverride.tf\n")(t, root)
		}, []string{"security", "log-archive", "dev"}, []string{"prd は root がそろっていないのに"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := memberRepo(t, "log-archive,security,dev")
			if c.change != nil {
				c.change(t, root)

				if changedFiles(t, root) != "" {
					commitAll(t, root)
				}
			}

			tr, err := openTree(root, runGit(root))
			require.NoError(t, err)

			placed, bad := placedMembers(tr, c.envs)
			assert.Equal(t, c.placed, placed)
			require.Len(t, bad, len(c.want))

			for i, want := range c.want {
				assert.Contains(t, bad[i], want)
			}
		})
	}
}

func Test_temporaryModules(t *testing.T) {
	t.Parallel()

	t.Run("env の名前のハイフンを下線に替える", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"module.state_backend_log_archive", "module.deployment_identity_log_archive"}, temporaryModules("log-archive"))
	})
}

func Test_bootstrapProblems(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		change changeTree
		want   string
	}{
		"provider のテストが残る木":               {appended(bootstrapProvidersTest, "run \"x\" {}\n"), bootstrapProvidersTest},
		"provider の data source が残る木":     {appended(adminIdentityDir+"data.tf", "data \"aws_iam_session_context\" \"current\" {\n  arn = \"x\"\n}\n"), "data.aws_iam_session_context.current"},
		"立ち上げの間の期待する plan が残る木":           {appended(bootstrappingPlanFile, "x\n"), bootstrappingPlanFile},
		"main.tf に provider の local が残る木": {appended(adminIdentity, "locals {\n  member_break_glass_arns = {}\n}\n"), "local.member_break_glass_arns"},
	}
	for _, name := range []string{"bootstrap_session_kind", "bootstrap_role", "bootstrap_role_arns", "bootstrap_session_names", "member_break_glass_arns"} {
		cases["providers.tf に "+name+" が残る木"] = struct {
			change changeTree
			want   string
		}{appended(adminIdentityDir+"providers.tf", "locals {\n  "+name+" = {}\n}\n"), "local." + name}
	}

	checkProblems(t, bootstrapProblems, cases)
}

func Test_importProblems(t *testing.T) {
	t.Parallel()

	const file = "env/log-archive/identity/imports.tf"

	checkProblems(t, importProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"切り替えが true のままの木":         {appended(file, "variable \"import_bootstrap\" {\n  default = true\n}\n"), "default が false ではありません"},
		"切り替えの default が式の木":       {appended(file, "variable \"import_bootstrap\" {\n  default = local.x\n}\n"), "default が false ではありません"},
		"別の .tf の切り替えが true のままの木": {appended("env/log-archive/identity/variables.tf", "variable \"import_bootstrap\" {\n  default = true\n}\n"), "variables.tf の variable import_bootstrap"},
		"切り替えに default が無い木":       {appended(file, "variable \"import_bootstrap\" {}\n"), "default がありません"},
	})

	t.Run("false に戻した切り替えと、別の variable の true では所見が無い", func(t *testing.T) {
		t.Parallel()

		got, err := importProblems(opened(t, map[string]string{file: "variable \"x\" {\n  default = true\n}\nvariable \"import_bootstrap\" {\n  default = false\n}\n"}), "dev")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func Test_policyProblems(t *testing.T) {
	t.Parallel()

	declared := func(s string) changeTree {
		return replaced(policyDeclFile, `"policy_plan": {`, `"policy_plan": { `+s+`,`)
	}

	checkProblems(t, policyProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"実行者の名前が残る木":       {replaced(policyDeclFile, `"bootstrap_executor_user_name": null`, `"bootstrap_executor_user_name": "x"`), executorKey},
		"手放しの許可が残る木":       {declared(`"stateful_protection": {"allow": {"admin-identity": [{"address": "module.state_backend_log_archive.module.s3.x"}]}}`), "module.state_backend_log_archive.module.s3.x"},
		"region の文の例外が残る木": {declared(`"organization_baseline": {"prod_without_preview": [{"policy": "deny-enable-region", "statement": "DenyUnusedRegions"}]}`), "DenyUnusedRegions"},
		"role の文の例外が残る木":   {declared(`"organization_baseline": {"prod_without_preview": [{"policy": "deny-bootstrap-role", "statement": "DenyOrganizationAccountAccessRole"}]}`), "DenyOrganizationAccountAccessRole"},
	})

	t.Run("実行者の名前の鍵が無ければ、null と読まずに名指す", func(t *testing.T) {
		t.Parallel()

		got, err := policyProblems(opened(t, map[string]string{policyDeclFile: `{"policy_plan": {}}`}), "dev")
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], executorKey)
	})

	t.Run("立ち上げと関わりの無い許可と例外では所見が無い", func(t *testing.T) {
		t.Parallel()

		got, err := policyProblems(opened(t, map[string]string{policyDeclFile: `{"policy_plan": {"bootstrap_executor_user_name": null, "stateful_protection": {"allow": {"admin-identity": [{"address": "module.state_backend.x"}], "env-admin": [{"address": "module.state_backend_dev.x"}]}}, "organization_baseline": {"prod_without_preview": [{"policy": "deny-enable-region", "statement": "DenyOther"}, {"policy": "deny-other", "statement": "DenyUnusedRegions"}, {"policy": "deny-other", "statement": ""}]}}}`}), "dev")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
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
		"段2 の置いた provider が残る木":      {appended(adminProvidersFile, fill(memberProviderText, map[string]string{"e": "log-archive", "p": "x", "r": "\"a\""})), "alias log-archive"},
		"main.tf に一時の provider が残る木": {appended(adminIdentity, "provider \"aws\" {\n  alias = \"log_archive\"\n}\n"), "alias log_archive"},
	})
}

func Test_openedAccounts(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		opened string
		stage  int
		want   error
	}{
		"段1 の前に閉じていれば通る":           {``, 1, nil},
		"段1 の前にほかの env が入っていれば落ちる": {`"stg"`, 1, errNotReady},
		"段1 をやり直そうとすれば落ちる":         {`"dev"`, 1, errNotReady},
		"段2 の前にその env だけなら通る":      {`"dev"`, 2, nil},
		"段2 の前に閉じていれば落ちる":          {``, 2, errNotReady},
		"段2 の前にほかの env も入っていれば落ちる": {`"dev", "stg"`, 2, errNotReady},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tr := opened(t, map[string]string{adminIdentity: strings.Replace(closedModule, "[]", "["+c.opened+"]", 1)})
			require.ErrorIs(t, openedAccounts(tr, "dev", c.stage), c.want)
		})
	}
}

func Test_instanceProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, instanceProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"一時の module の行が残る木": {replaced(policyDeclFile, `"state-backend": [{}]`, `"state-backend": [{}], "admin-identity": []`), "admin-identity が残っています"},
	})

	for name, rows := range map[string]string{"無ければ": `{}`, "空の配列なら": `{"state-backend": []}`, "配列でなければ": `{"state-backend": {"x": 1}}`} {
		t.Run("常に在るはずの例が"+name+" errShape", func(t *testing.T) {
			t.Parallel()
			_, err := instanceProblems(opened(t, map[string]string{policyDeclFile: `{"policy_plan": {"state_backend": {"instances": ` + rows + `}}}`}), "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_branchMarkProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, branchMarkProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"bringing_up が残る木":         {replaced(branchesFile, `"env": "log-archive"`, `"env": "log-archive", "bringing_up": true`), "log-archive の行に bringing_up"},
		"bringing_up が false で残る木": {replaced(branchesFile, `"env": "log-archive"`, `"env": "log-archive", "bringing_up": false`), "log-archive の行に bringing_up"},
	})
}

func Test_branchRowProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, branchRowProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"env の行が既に在る木": {replaced(branchesFile, `"deploy": [`, `"deploy": [{ "branch": "develop", "env": "dev" },`), "dev の行が既に在ります"},
	})

	for _, gone := range []string{"dev", "stg"} {
		t.Run(gone+" の行だけが無ければ、prd の先行に足りないと名指す", func(t *testing.T) {
			t.Parallel()

			rows := map[string]string{"dev": `{"env": "stg"}`, "stg": `{"env": "dev"}`}
			got, err := branchRowProblems(opened(t, map[string]string{branchesFile: `{"deploy": [{"env": "admin"}, ` + rows[gone] + `]}`}), "prd")
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], "先行になる "+gone+" の行がありません")
		})
	}
}

func Test_deployRows(t *testing.T) {
	t.Parallel()

	t.Run("行と env の名前を、書いた順に返す", func(t *testing.T) {
		t.Parallel()

		rows, names, err := deployRows(opened(t, map[string]string{branchesFile: `{"deploy": [{"env": "admin"}, {"env": "dev", "x": 1}]}`}))
		require.NoError(t, err)
		assert.Len(t, rows, 2)
		assert.Equal(t, []string{"admin", "dev"}, names)
	})

	for name, src := range map[string]string{"JSON でない": "{", "行が無い": `{"deploy": []}`, "env の無い行が在る": `{"deploy": [{"branch": "x"}]}`} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, _, err := deployRows(opened(t, map[string]string{branchesFile: src}))
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_reviewerProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, reviewerProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"承認者の名指しが残る木": {replaced(environmentsFile, `"name": "log-archive-ops-plan"`, `"name": "log-archive-ops-plan", "bringing_up_reviewers": ["repository-owner"]`), "log-archive を名指しています"},
	})
}

func Test_environmentRowProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, environmentRowProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"env の行が既に在る木": {replaced(environmentsFile, "[\n", "[\n{ \"name\": \"dev-ops-plan\" },\n"), "dev-ops-plan"},
	})
}

func Test_leftovers(t *testing.T) {
	t.Parallel()

	checkProblems(t, leftovers, map[string]struct {
		change changeTree
		want   string
	}{
		"手放す removed が残る木":  {appended(adminIdentity, "removed {\n  from = module.x\n}\n"), "removed"},
		"立ち上げの間の plan が残る木": {appended(bootstrappingPlanFile, "x\n"), bootstrappingPlanFile},
		"取り込みの切り替えが残る木":     {appended("env/log-archive/identity/imports.tf", "variable \"import_bootstrap\" {\n  default = true\n}\n"), importSwitch},
		"一時の module の行が残る木": {replaced(policyDeclFile, `"state-backend": [{}]`, `"state-backend": [{}], "admin-identity": []`), "instances に admin-identity"},
		"実行者の名前が残る木":        {replaced(policyDeclFile, `"bootstrap_executor_user_name": null`, `"bootstrap_executor_user_name": "x"`), executorKey},
		"立ち上げ中の印が残る木":       {replaced(branchesFile, `"env": "log-archive"`, `"env": "log-archive", "bringing_up": true`), bringingUpKey},
		"承認者の名指しが残る木":       {replaced(environmentsFile, `"name": "log-archive-ops-plan"`, `"name": "log-archive-ops-plan", "bringing_up_reviewers": ["repository-owner"]`), "を名指しています"},
	})
}

func Test_collect(t *testing.T) {
	t.Parallel()

	say := func(s string) func(*tree, string) ([]string, error) {
		return func(_ *tree, env string) ([]string, error) { return []string{s + env}, nil }
	}

	t.Run("所見を検査の順につなぐ", func(t *testing.T) {
		t.Parallel()
		got, err := collect(nil, "dev", []func(*tree, string) ([]string, error){say("a "), say("b ")})
		require.NoError(t, err)
		assert.Equal(t, []string{"a dev", "b dev"}, got)
	})

	t.Run("誤りを返した検査で打ち切る", func(t *testing.T) {
		t.Parallel()
		_, err := collect(nil, "dev", []func(*tree, string) ([]string, error){
			say("a "), func(*tree, string) ([]string, error) { return nil, assert.AnError }, func(*tree, string) ([]string, error) { panic("呼ばない") },
		})
		require.ErrorIs(t, err, assert.AnError)
	})
}

func Test_allClear(t *testing.T) {
	t.Parallel()

	found := []func(*tree, string) ([]string, error){func(*tree, string) ([]string, error) { return []string{"後"}, nil }}

	require.NoError(t, allClear(nil, "dev", nil, nil))

	err := allClear(nil, "dev", []string{"前"}, found)
	require.ErrorIs(t, err, errNotReady)
	require.ErrorContains(t, err, "- 前\n  - 後")
}

func Test_fragmentProblems(t *testing.T) {
	t.Parallel()

	checkProblems(t, fragmentProblems, map[string]struct {
		change changeTree
		want   string
	}{
		"workflow が既に在る木":                 {appended(workflowDir+"terraform-plan-dev.yaml", "on: {}\n"), "terraform-plan-dev.yaml が既に在ります"},
		"apply の workflow だけが既に在る木":       {appended(workflowDir+"terraform-apply-dev.yaml", "on: {}\n"), "terraform-apply-dev.yaml が既に在ります"},
		"mock の workload root の行だけが既に在る木": {replaced(policyDeclFile, `"env_mock_roots": {`, `"env_mock_roots": { "x": { "dir": "env/dev" },`), "dir が env/dev の行"},
		"検査の行が既に在る木":                      {replaced(checksFile, `"checks": [`, `"checks": [{ "name": "x", "plan_env": "dev" },`), "plan_env が dev"},
		"mock の root の行が既に在る木":            {replaced(policyDeclFile, `"env_mock_roots": {`, `"env_mock_roots": { "x": { "dir": "env/dev/identity" },`), "env/dev/identity"},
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

	t.Run("期待する plan の行が2つ在れば errShape", func(t *testing.T) {
		t.Parallel()

		broken := maps.Clone(files)
		broken[expectedPlanFile] += broken[expectedPlanFile]
		require.ErrorIs(t, openAccount(opened(t, broken), "dev"), errShape)
	})

	for name, body := range map[string]string{"error_message だけが無い": closedCondition, "condition だけが無い": closedMessage} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			broken := maps.Clone(files)
			broken[adminImportsTest] = body + "\n"
			require.ErrorIs(t, openAccount(opened(t, broken), "dev"), errShape)
		})
	}
}

func Test_openedCondition(t *testing.T) {
	t.Parallel()

	t.Run("閉じた条件の空の一覧を、env だけの一覧にする", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `condition     = keys(module.organization_baseline.bootstrapping_account_ids) == ["dev"]`, openedCondition("dev"))
	})
}

func Test_openedMessage(t *testing.T) {
	t.Parallel()
	assert.Contains(t, openedMessage("dev"), "立ち上げに入れるのは dev だけです")
}

func Test_deniedBootstrap(t *testing.T) {
	t.Parallel()

	t.Run("期待値のファイルの行と同じ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, strings.Replace(deniedLine, "%s", "dev", 1), deniedBootstrap("dev")+"\n")
	})
}

func Test_replaceOnce(t *testing.T) {
	t.Parallel()

	t.Run("ちょうど1つなら替える", func(t *testing.T) {
		t.Parallel()

		got, err := replaceOnce("a b", "a", "c")
		require.NoError(t, err)
		assert.Equal(t, "c b", got)
	})

	for name, src := range map[string]string{"無い": "", "2つ在る": "a a"} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := replaceOnce(src, "a", "c")
			require.ErrorIs(t, err, errShape)
		})
	}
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

func Test_bootstrappingRange(t *testing.T) {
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
			_, err := bootstrappingRange(c.src)
			require.ErrorIs(t, err, c.want)
		})
	}

	t.Run("立ち上げの中の env の一覧と同じなら、値の位置を返す", func(t *testing.T) {
		t.Parallel()

		src := strings.Replace(closedModule, "[]", `["dev"]`, 1)
		got, err := bootstrappingRange(src, "dev")
		require.NoError(t, err)
		assert.Equal(t, `["dev"]`, src[got.Start.Byte:got.End.Byte])
	})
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
		"log-archive の後の dev": {"dev", []string{"log-archive"}, 1},
		"security の後の dev":    {"dev", []string{"log-archive", "security"}, 0},
		"最初の prd":             {"prd", nil, 4},
		"dev と stg の後の prd":   {"prd", []string{"log-archive", "security", "dev", "stg"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Len(t, orderProblems(c.env, c.placed), c.want)
		})
	}
}

func Test_eachBlock(t *testing.T) {
	t.Parallel()

	t.Run("直下の .tf の block だけを、ファイルの順に渡す", func(t *testing.T) {
		t.Parallel()

		var got []string

		tr := opened(t, map[string]string{"d/b.tf": "locals {}\n", "d/a.tf": "removed {}\nmoved {}\n", "d/sub/c.tf": "x {}\n", "d/e.hcl": "x {}\n", "f/a.tf": "x {}\n"})
		require.NoError(t, eachBlock(tr, []string{"d"}, func(f string, b *hclsyntax.Block) { got = append(got, f+" "+b.Type) }))
		assert.Equal(t, []string{"d/a.tf removed", "d/a.tf moved", "d/b.tf locals"}, got)
	})

	t.Run("読めない .tf が在れば errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"d/a.tf": "module \"\n"})
		require.ErrorIs(t, eachBlock(tr, []string{"d"}, func(string, *hclsyntax.Block) {}), errShape)
	})
}

func Test_leftover(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ src, want string }{
		"手放す removed":               {"removed {}", "removed"},
		"メンバーの state_backend":       {`module "state_backend_log_archive" {}`, "module.state_backend_log_archive"},
		"メンバーの deployment_identity": {`module "deployment_identity_prd" {}`, "module.deployment_identity_prd"},
		"メンバーの provider":            {`provider "aws" { alias = "dev" }`, "provider の alias dev"},
		"管理アカウント自身の module":         {`module "state_backend" {}`, ""},
		"別の region の provider":      {`provider "aws" { alias = "us_east_1" }`, ""},
		"alias の無い provider":        {`provider "aws" {}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body, err := parseBody(c.src+"\n", "x.tf")
			require.NoError(t, err)
			require.Len(t, body.Blocks, 1)
			assert.Equal(t, c.want, leftover(body.Blocks[0]))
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

	})

	for name, src := range map[string]string{"一覧が無い": `{}`, "一覧が空": `{"a": []}`} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := appendRows(nil, src, "f", "n", []string{"x"}, "a")
			require.ErrorIs(t, err, errShape)
		})
	}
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

func Test_placedFragments(t *testing.T) {
	t.Parallel()

	tr := opened(t, completeFiles())

	got, err := placedFragments(tr, "dev", []string{workflowDir + "terraform-plan-dev.yaml", workflowDir + "none.yaml"})
	require.NoError(t, err)
	assert.Len(t, got, 3)
	assert.Contains(t, strings.Join(got, "\n"), "terraform-plan-dev.yaml が既に在ります")
	assert.Contains(t, strings.Join(got, "\n"), "env/dev/identity")

	got, err = placedFragments(tr, "qa", nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}
