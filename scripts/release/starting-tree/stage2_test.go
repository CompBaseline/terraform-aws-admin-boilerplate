package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/bringup"
	"scripts/lib/egressdecl"
	"scripts/lib/pendingenvs"
)

const (
	inputAccount = "777777777777"
	inputARN     = "arn:aws:organizations::123456789012:account/o-exampleorg/" + inputAccount
)

// policyInputTest は、mock の既定のアカウントが ID と ARN の両方を持つテストです。ID は、どの env の ID とも違います。
func policyInputTest() string {
	return strings.Replace(adminTest, `defaults = { arn = "`+devAccount+`" }`, `defaults = { id = "`+inputAccount+`", arn = "`+inputARN+`" }`, 1)
}

// foundationFiles は、段2 が読むものをそろえた完成の木です。
func foundationFiles() map[string]string {
	f := completeFiles()
	f[adminProvidersFile] = adminProviders
	f[adminIdentity] = strings.Replace(f[adminIdentity], "provider \"aws\" {\n\tregion = \"ap-northeast-1\"\n}\n", "", 1) +
		strings.Replace(moduleAdmin, "state-backend\"\n", "state-backend\"\n  project = \"x\"\n", 1) +
		strings.Replace(closedModule, "{\n", "{\n\tsource        = \"../../../usecases/organization-baseline\"\n", 1)
	f[adminImportsTest] = strings.Replace(allAccounts(), "run \"admin_identity_center\" {\n", "run \"admin_identity_center\" {\n  assert {\n    "+closedCondition+"\n    "+closedMessage+"\n  }\n", 1)
	f[adminPolicyInputTest], _, _ = strings.Cut(policyInputTest(), "run \"second\"")
	f[policyDeclFile] = strings.Replace(f[policyDeclFile], `"policy_plan": {`, `"policy_plan": { "state_backend": { "instances": { "state-backend": [{}] } },`, 1)
	f["usecases/organization-baseline/main.tf"] = "resource \"aws_iam_role\" \"r\" {}\n"
	f["usecases/state-backend/main.tf"] = f["usecases/organization-baseline/main.tf"]
	f["usecases/deployment-identity/main.tf"] = f["usecases/organization-baseline/main.tf"]
	f[adminGate], f[adminRuleset] = peerGate, peerRuleset
	f[expectedPlanFile] = "# 期待値\n"

	var egress strings.Builder

	egress.WriteString("[job.\"deploy-gate-admin.yaml:x\"]\nclasses = []\n\n")

	for _, env := range pendingenvs.Members() {
		f["env/"+env+"/identity/main.tf"] = memberMain(env)
		if env != "log-archive" {
			f["env/"+env+"/identity/main.tf"] += "\nlocals {\n\tops_ledger_key_lookup = true\n}\n"
		}

		f["env/"+env+"/identity/imports.tf"] = importLocals + importBlocks
		f[workflowDir+gateFile(env)] = strings.ReplaceAll(gateComplete(), "-dev", "-"+env)
		f[rulesetDir+branchOf[env]+".json"] = strings.ReplaceAll(peerRuleset, `"admin"`, `"`+branchOf[env]+`"`)
		f[expectedPlanFile] += strings.Replace(deniedLine, "%s", env, 1)

		for _, job := range []string{"deploy-source-check-" + env, "plan-" + env + "-identity", "plan-" + env + "-workload"} {
			egress.WriteString("[job.\"" + gateFile(env) + ":" + job + "\"]\nclasses = [\"aws\"]\n\n")
		}
	}

	f[egressdecl.File] = strings.TrimRight(f[egressdecl.File], "\n") + "\n\n" + strings.TrimRight(egress.String(), "\n") + "\n"
	f[branchesFile] = placeComplete

	return f
}

// allAccounts は、run がメンバーの env ごとに違う ID を与える、管理アカウントの root のテストです。
func allAccounts() string {
	out := adminTest

	for i, env := range []string{"security", "stg", "prd"} {
		id := fmt.Sprintf("%012d", i+1)
		out = strings.Replace(out, "run \"admin_identity_center\" {\n", "run \"admin_identity_center\" {\n  override_resource {\n    target = "+memberAccount(env)+
			"\n    values = { id = \""+id+"\", arn = \""+strings.Replace(devAccount, "/111111111111", "/"+id, 1)+"\" }\n  }\n", 1)
	}

	return out
}

// openedRepo は、keep の env を置き終え、env の段1 までを commit した木と、完成の木の commit です。
func openedRepo(t *testing.T, env, keep string) (root, complete string) {
	t.Helper()

	root = repo(t, foundationFiles())
	complete = head(t, root)

	require.NoError(t, run([]string{"apply", "-keep", keep}, root, runGit(root), &bytes.Buffer{}))
	unnameAdmin(t, root)
	commitAll(t, root)
	wireNext(t, root, keep)
	require.NoError(t, run(startArgs(env), root, runGit(root), &bytes.Buffer{}))
	commitAll(t, root)

	return root, complete
}

func placedFile(t *testing.T, tr *tree, file string) string {
	t.Helper()

	if body, ok := tr.created[file]; ok {
		return body
	}

	got, err := tr.read(file)
	require.NoError(t, err)

	return got
}

func openedStage(t *testing.T, env, keep string) (*tree, string) {
	t.Helper()

	root, complete := openedRepo(t, env, keep)
	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)

	return tr, complete
}

func Test_layFoundation(t *testing.T) {
	t.Parallel()

	for env, keep := range map[string]string{"log-archive": "", "security": "log-archive", "dev": "log-archive,security", "stg": "log-archive,security,dev", "prd": "log-archive,security,dev,stg"} {
		t.Run(env+" の土台とデプロイブランチの宣言だけを足す", func(t *testing.T) {
			t.Parallel()

			root, _ := openedRepo(t, env, keep)

			var out bytes.Buffer
			require.NoError(t, run([]string{"stage", "-env", env, "-stage", "2", "-confirmed"}, root, runGit(root), &out))

			assert.ElementsMatch(t, []string{
				" M " + egressdecl.File, " M " + branchesFile, " M " + environmentsFile, " M " + policyDeclFile, " M " + adminIdentity, " M " + adminProvidersFile,
				" M " + adminImportsTest, " M " + adminPolicyInputTest,
				"?? " + rulesetDir + branchOf[env] + ".json", "?? " + workflowDir + gateFile(env), "?? " + bootstrappingPlanFile, "?? " + bootstrapProvidersTest,
			}, strings.Split(strings.TrimRight(changedFiles(t, root), "\n"), "\n"))
			assert.Contains(t, out.String(), "段2 の変更を作りました")
		})
	}

	t.Run("確かめた印が無ければ、確かめることを並べて errUnconfirmed", func(t *testing.T) {
		t.Parallel()

		root, _ := openedRepo(t, "dev", "log-archive,security")

		var out bytes.Buffer
		require.ErrorIs(t, run([]string{"stage", "-env", "dev", "-stage", "2"}, root, runGit(root), &out), errUnconfirmed)
		assert.Contains(t, out.String(), "git/ref/heads/develop")
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("dry-run は、確かめた印が無くても計画を出し、何も書かない", func(t *testing.T) {
		t.Parallel()

		root, _ := openedRepo(t, "dev", "log-archive,security")

		var out bytes.Buffer
		require.NoError(t, run([]string{"stage", "-env", "dev", "-stage", "2", "-dry-run"}, root, runGit(root), &out))
		assert.Contains(t, out.String(), "足す:   "+bootstrapProvidersTest)
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("先に在る env のファイルが変わっていれば errPeers、見た commit を渡せば通る", func(t *testing.T) {
		t.Parallel()

		root, _ := openedRepo(t, "dev", "log-archive,security")
		appended(workflowDir+gateFile("log-archive"), "      - run: make more\n")(t, root)
		commitAll(t, root)

		args := []string{"stage", "-env", "dev", "-stage", "2", "-confirmed"}
		require.ErrorIs(t, run(args, root, runGit(root), &bytes.Buffer{}), errPeers)
		assert.Empty(t, changedFiles(t, root))

		var out bytes.Buffer
		require.NoError(t, run(append(args, "-seen", head(t, root)), root, runGit(root), &out))
		assert.Contains(t, out.String(), "まで見終えたものとして扱います")
	})

	t.Run("段1 が済んでいなければ errNotReady", func(t *testing.T) {
		t.Parallel()

		root := memberRepo(t, "log-archive,security")
		require.ErrorIs(t, run([]string{"stage", "-env", "dev", "-stage", "2", "-confirmed"}, root, runGit(root), &bytes.Buffer{}), errNotReady)
		assert.Empty(t, changedFiles(t, root))
	})
}

// saysUntried は、out が、実際の組織で試していないことを述べ、当てることを禁じてはいないかを見ます。
func saysUntried(t *testing.T, out string) {
	t.Helper()

	assert.Contains(t, out, "⚠️ この手順で実際の組織を立ち上げた人はいません。確かめていないことは docs/setup/account.md の 2 に在ります")
	assert.NotContains(t, out, "当てないでください")
}

func Test_unconfirmed(t *testing.T) {
	t.Parallel()

	t.Run("env とブランチの名前を入れて、実際の組織で試していないことも出す", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		unconfirmed(&out, "prd", "production")
		assert.Contains(t, out.String(), "prd のアカウント")
		assert.Contains(t, out.String(), "git/ref/heads/production'")
		saysUntried(t, out.String())
	})
}

func Test_completeFile(t *testing.T) {
	t.Parallel()

	tr, complete := openedStage(t, "dev", "log-archive,security")

	t.Run("いまの木に無いファイルも、完成の木から読む", func(t *testing.T) {
		t.Parallel()

		got, err := completeFile(tr, complete, "env/dev/identity/main.tf")
		require.NoError(t, err)
		assert.Equal(t, foundationFiles()["env/dev/identity/main.tf"], got)
	})

	t.Run("完成の木に無ければ誤りを返す", func(t *testing.T) {
		t.Parallel()

		_, err := completeFile(tr, complete, "none.tf")
		require.Error(t, err)
	})
}

func Test_placeModules(t *testing.T) {
	t.Parallel()

	t.Run("生成器の出力を、それぞれのファイルへ置く", func(t *testing.T) {
		t.Parallel()

		tr, complete := openedStage(t, "dev", "log-archive,security")
		require.NoError(t, placeModules(tr, complete, "dev"))

		for file, want := range map[string]string{
			adminProvidersFile: `alias  = "dev"`, adminIdentity: `module "state_backend_dev"`, adminImportsTest: `alias = "dev"`, adminPolicyInputTest: `alias = "dev"`,
			policyDeclFile: `"module.state_backend_dev."`, bootstrapProvidersTest: "member_modules_use_member_account", bootstrappingPlanFile: "add module.state_backend_dev.",
		} {
			assert.Contains(t, placedFile(t, tr, file), want, file)
		}
	})

	for _, env := range pendingenvs.Members() {
		t.Run(env+" の ID が mock・差し替え・立ち上げの中の一覧の3つで揃い、Policy の入力だけは mock の既定の ID になる", func(t *testing.T) {
			t.Parallel()

			files := foundationFiles()
			tr := opened(t, files)
			require.NoError(t, placeModules(tr, head(t, tr.root), env))

			want, err := mockIDs(files[adminImportsTest], env)
			require.NoError(t, err)

			got := placedFile(t, tr, adminImportsTest)
			kept, err := mockIDs(got, env)
			require.NoError(t, err)
			assert.Equal(t, want, kept, "run の差し替え")
			assert.Contains(t, got, bootstrappingOutput+` = { "`+env+`" = "`+want.member+`" }`)

			input := mockAccounts{member: inputAccount, memberARN: inputARN}
			for file, ids := range map[string]mockAccounts{adminImportsTest: want, adminPolicyInputTest: input, bootstrapProvidersTest: want} {
				body := placedFile(t, tr, file)
				assert.Contains(t, body, "alias = \""+env+"\"\n\n  mock_data \"aws_caller_identity\" {\n    defaults = { account_id = \""+ids.member+"\" }", file)
				assert.Contains(t, body, memberAccount(env)+"\n  override_during = plan\n  values          = { id = \""+ids.member+"\", arn = \""+ids.memberARN+"\" }", file)
			}
		})
	}

	t.Run("env の差し替えが無ければ、既定の ID で続けずに errShape", func(t *testing.T) {
		t.Parallel()

		files := foundationFiles()
		files[adminImportsTest] = adminTest
		tr := opened(t, files)
		require.ErrorIs(t, placeModules(tr, head(t, tr.root), "stg"), errShape)
		assert.Empty(t, tr.edits)
		assert.Empty(t, tr.created)
	})

	t.Run("Policy の入力の mock に既定のアカウントが無ければ、env の ID で続けずに errShape", func(t *testing.T) {
		t.Parallel()

		files := foundationFiles()
		files[adminPolicyInputTest] = strings.Replace(files[adminPolicyInputTest], `mock_resource "aws_organizations_account"`, `mock_resource "other"`, 1)
		tr := opened(t, files)
		require.ErrorIs(t, placeModules(tr, head(t, tr.root), "stg"), errShape)
		assert.Empty(t, tr.edits)
	})

	for _, file := range []string{"main.tf", "imports.tf"} {
		t.Run("完成の木に env の "+file+" が無ければ誤りを返す", func(t *testing.T) {
			t.Parallel()

			files := foundationFiles()
			delete(files, "env/dev/identity/"+file)
			tr := opened(t, files)
			require.Error(t, placeModules(tr, head(t, tr.root), "dev"))
		})
	}
}

func Test_adminNames(t *testing.T) {
	t.Parallel()

	t.Run("接頭辞と、既定の provider のリージョンの式を返す", func(t *testing.T) {
		t.Parallel()

		project, region, err := adminNames(opened(t, foundationFiles()))
		require.NoError(t, err)
		assert.Equal(t, "x", project)
		assert.Equal(t, `"ap-northeast-1"`, region)
	})

	for name, change := range map[string]func(map[string]string){
		"project が無い":       func(f map[string]string) { f[adminIdentity] = moduleAdmin },
		"state-backend が無い": func(f map[string]string) { f[adminIdentity] = closedModule },
		"既定の provider が無い":  func(f map[string]string) { f[adminProvidersFile] = "locals {}\n" },
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			files := foundationFiles()
			change(files)
			_, _, err := adminNames(opened(t, files))
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_placeDelivery(t *testing.T) {
	t.Parallel()

	t.Run("ruleset は完成の木のまま、workflow は仮の形で置き、ブランチと environment を立ち上げ中にする", func(t *testing.T) {
		t.Parallel()

		tr, complete := openedStage(t, "dev", "log-archive,security")
		require.NoError(t, placeDelivery(tr, complete, "dev", "develop"))

		read := func(file string) string { return placedFile(t, tr, file) }

		assert.Equal(t, foundationFiles()[rulesetDir+"develop.json"], read(rulesetDir+"develop.json"))
		assert.Equal(t, 2, strings.Count(read(workflowDir+gateFile("dev")), "root がまだありません"))
		assert.Contains(t, read(branchesFile), `"branch": "develop", "env": "dev", "from": ["release/"], "`+bringingUpKey+`": true`)
		assert.Contains(t, read(environmentsFile), `"name": "dev-plan"`)
		assert.Contains(t, read(environmentsFile), bringup.ReviewersKey)
		assert.Contains(t, read(egressdecl.File), "[job.\"deploy-gate-dev.yaml:plan-dev-identity\"]\nclasses = []\n")
	})

	for name, file := range map[string]string{"ruleset": rulesetDir + "develop.json", "workflow": workflowDir + "deploy-gate-dev.yaml", "ブランチの宣言": branchesFile} {
		t.Run("完成の木の "+name+" を読めなければ、その誤りを返す", func(t *testing.T) {
			t.Parallel()

			tr, complete := openedStage(t, "dev", "log-archive,security")
			git := tr.git
			tr.git = func(args ...string) (string, error) {
				if slices.Contains(args, complete+":"+file) {
					return "", assert.AnError
				}

				return git(args...)
			}

			require.ErrorIs(t, placeDelivery(tr, complete, "dev", "develop"), assert.AnError)
		})
	}
}

func Test_rootSource_asserted(t *testing.T) {
	t.Parallel()

	line := `condition = a == ["dev"]`

	t.Run("run が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := source(t, "run \"a\" {}\n").asserted(line)
		require.ErrorIs(t, err, errShape)
	})

	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"別の run は数えない":           {"run \"b\" {\n  assert {\n    " + line + "\n  }\n}\nrun \"admin_identity_center\" {}\n", 0},
		"run の assert を数える":      {"run \"admin_identity_center\" {\n  assert {\n    " + line + "\n  }\n  assert {\n    " + line + "\n  }\n}\n", 2},
		"コメントは数えない":              {"run \"admin_identity_center\" {\n  assert {\n    # " + line + "\n    condition = true\n  }\n}\n", 0},
		"assert でない block は数えない": {"run \"admin_identity_center\" {\n  other {\n    " + line + "\n  }\n}\n", 0},
		"condition が無ければ数えない":    {"run \"admin_identity_center\" {\n  assert {}\n}\n", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := source(t, c.src).asserted(line)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

func Test_openedProblems(t *testing.T) {
	t.Parallel()

	asserting := func(line string) string {
		return "run \"admin_identity_center\" {\n  assert {\n    " + line + "\n  }\n}\n"
	}

	t.Run("HCL を読めなければ誤りを返す", func(t *testing.T) {
		t.Parallel()
		_, err := openedProblems(opened(t, map[string]string{adminImportsTest: "run \"", expectedPlanFile: "\n"}), "dev")
		require.Error(t, err)
	})

	for name, c := range map[string]struct {
		imports, expected string
		want              []string
	}{
		"段1 を終えていれば所見が無い": {asserting(openedCondition("dev")), "", nil},
		"テストが閉じたまま":       {asserting(closedCondition), "", []string{adminImportsTest}},
		"条件がコメントにだけ残る":    {asserting("# " + openedCondition("dev") + "\ncondition = true"), "", []string{adminImportsTest}},
		"同じ条件が2つ在る":       {asserting(openedCondition("dev") + "\n  }\n  assert {\n    " + openedCondition("dev")), "", []string{adminImportsTest}},
		"期待値に行が残っている":     {asserting(openedCondition("dev")), deniedBootstrap("dev") + "\n", []string{expectedPlanFile}},
		"ほかの env の行は数えない": {asserting(openedCondition("dev")), deniedBootstrap("stg") + "\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := openedProblems(opened(t, map[string]string{adminImportsTest: c.imports, expectedPlanFile: "\n" + c.expected}), "dev")
			require.NoError(t, err)
			require.Len(t, got, len(c.want))

			for i, want := range c.want {
				assert.Contains(t, got[i], want)
			}
		})
	}
}
