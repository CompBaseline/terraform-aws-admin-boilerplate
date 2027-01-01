package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var creatingMark = regexp.MustCompile(`,\s*"creating": \{[^{}]*\}`)

// rootsFiles は、段3 が読むものをそろえた完成の木です。
func rootsFiles() map[string]string {
	f := foundationFiles()

	for _, env := range []string{"security", "log-archive", "dev", "stg", "prd"} {
		dir := "env/" + env + "/identity/"
		main := f[dir+rootMain]

		// 段2 の見本の root は、払い出しの項目を、名前と同じ文字列の値で持つ。
		if provisions(env) {
			main = strings.NewReplacer(
				`provision_service = "provision_service"`, "provision_service = true",
				`service = "service"`, "service = { state_keys = local.service_state_keys }",
				`service_state_key_arn = "service_state_key_arn"`, "service_state_key_arn = module.state_backend.service_state_key_arn",
			).Replace(main) + "\nlocals {\n  service_state_keys = [\"service\"]\n  break_glass_arn = \"arn\"\n}\n"
			f[dir+rootImportsTest], f[dir+rootPolicyInput] = provisionedTest, provisionedInput
		} else {
			main = strings.ReplaceAll(main, `provision_service = "provision_service"`, "provision_service = false") + "\nlocals {\n  break_glass_arn = \"arn\"\n}\n"
			f[dir+rootImportsTest] = strings.Replace(notProvisionedTest, "security", env, 1)

			if env == "log-archive" {
				f[dir+rootImportsTest] += "\n" + findingRun
			}
			f[dir+rootPolicyInput] = "run \"input\" {}\n"
		}

		f[dir+rootMain] = strings.ReplaceAll(main, `ops_ledger_key_lookup = "ops_ledger_key_lookup"`, "ops_ledger_key_lookup = local.ops_ledger_key_lookup") + "\nlocals {\n  env = \"" + env + "\"\n}\n"

		for _, w := range workflowFiles(env) {
			if w != workflowDir+gateFile(env) {
				f[w] = "on: {}\njobs:\n  a:\n    runs-on: x\n"
			}
		}

		f[dir+"imports.tf"] = "variable \"import_bootstrap\" {\n  type = bool\n  default = false\n}\n\n" + f[dir+"imports.tf"]
	}

	return f
}

// foundedRepo は、keep の env を置き終え、env の段2 までと creating を外す変更を commit した木と、完成の木の commit です。
func foundedRepo(t *testing.T, env, keep string) (root, complete string) {
	t.Helper()

	return foundedRepoOf(t, rootsFiles(), env, keep)
}

// foundedRepoOf は、完成の木 files から作る [foundedRepo] です。
func foundedRepoOf(t *testing.T, files map[string]string, env, keep string) (root, complete string) {
	t.Helper()

	root = repo(t, files)
	complete = head(t, root)

	require.NoError(t, run([]string{"apply", "-keep", keep}, root, runGit(root), &bytes.Buffer{}))
	unnameAdmin(t, root)
	commitAll(t, root)
	wireNext(t, root, keep)
	require.NoError(t, run(startArgs(env), root, runGit(root), &bytes.Buffer{}))
	commitAll(t, root)
	require.NoError(t, run([]string{"stage", "-env", env, "-stage", "2", "-confirmed"}, root, runGit(root), &bytes.Buffer{}))
	writeAll(t, root, map[string]string{policyDeclFile: creatingMark.ReplaceAllString(readFile(t, root, policyDeclFile), "")})
	commitAll(t, root)

	return root, complete
}

func foundedStage(t *testing.T, env, keep string) (*tree, string) {
	t.Helper()

	root, complete := foundedRepo(t, env, keep)
	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)

	return tr, complete
}

// changed は、tr の file の from を to に替えます。from が無ければ落ちる。
func changed(t *testing.T, tr *tree, file, from, to string) {
	t.Helper()
	require.NoError(t, tr.edit(file, func(s string) (string, error) {
		require.Contains(t, s, from)

		return strings.Replace(s, from, to, 1), nil
	}))
}

func Test_foundationChecks(t *testing.T) {
	t.Parallel()

	t.Run("段2 を終えた木は、どの検査も通る", func(t *testing.T) {
		t.Parallel()

		tr, _ := foundedStage(t, "dev", "log-archive,security")
		for i, check := range foundationChecks() {
			bad, err := check(tr, "dev")
			require.NoError(t, err, i)
			assert.Empty(t, bad, i)
		}
	})
}

type problemCase struct {
	change func(*testing.T, *tree)
	want   string
}

// eachProblem は、段2 を終えた木を1か所ずつ変え、check がそれを名指すことを見ます。
func eachProblem(t *testing.T, check func(*tree, string) ([]string, error), cases map[string]problemCase) {
	t.Helper()

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tr, _ := foundedStage(t, "dev", "log-archive,security")
			c.change(t, tr)

			bad, err := check(tr, "dev")
			require.NoError(t, err)
			assert.Contains(t, strings.Join(bad, "\n"), c.want)

			// 段3 の入口がこの検査を呼んでいなければ、入口は通る。
			err = ready(tr, "dev", stageRoots)
			require.ErrorIs(t, err, errNotReady)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func Test_identityValueProblems(t *testing.T) {
	t.Parallel()

	eachProblem(t, identityValueProblems, map[string]problemCase{
		"Identity Center を入れていなければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, adminIdentity, "identity_center_enabled = true", "identity_center_enabled = false")
		}, "identity_center_enabled"},
		"実行者の名前が残っていれば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, adminIdentity, executorKey+" = null", executorKey+" = \"x\"")
		}, executorKey},
	})
}

func Test_temporaryProblems(t *testing.T) {
	t.Parallel()

	eachProblem(t, temporaryProblems, map[string]problemCase{
		"一時の module が無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, adminIdentity, `module "state_backend_dev"`, `module "other"`)
		}, "module.state_backend_dev が 0 個"},
		"別の env の module も在れば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, adminIdentity, `module "state_backend_dev"`, "module \"state_backend_stg\" {}\n\nmodule \"state_backend_dev\"")
		}, "dev の立ち上げのものでない"},
		"provider のテストが無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			require.NoError(t, tr.remove(bootstrapProvidersTest))
		}, bootstrapProvidersTest + " がありません"},
	})
}

func Test_placedInstanceProblems(t *testing.T) {
	t.Parallel()

	eachProblem(t, placedInstanceProblems, map[string]problemCase{
		"creating が残っていれば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, policyDeclFile, `"env": "dev"`, `"env": "dev", "creating": {}`)
		}, "creating が残っています"},
		"別の env の行なら所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, policyDeclFile, `"env": "dev"`, `"env": "stg"`)
		}, "段2 の置いた dev の1行だけではありません"},
		"mock の plan の行が無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, policyDeclFile, `"`+mockPlanRoot+`": [`, `"other": [`)
		}, mockPlanRoot + " が 0 個"},
		"別の env の module を指す行なら所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, policyDeclFile, `"module.state_backend_dev."`, `"module.state_backend_stg."`)
		}, "段2 の置いた dev の1行だけではありません"},
		"Policy の見る root を変える鍵が在れば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, policyDeclFile, `"env": "dev"`, `"env": "dev", "deployment_identity_root": "other"`)
		}, "段2 の置いた dev の1行だけではありません"},
		"鍵の大文字と小文字が違えば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, policyDeclFile, `"env": "dev"`, `"Env": "dev"`)
		}, "段2 の置いた dev の1行だけではありません"},
		"値が null の creating も残りに数える": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, policyDeclFile, `"env": "dev"`, `"env": "dev", "creating": null`)
		}, "creating が残っています"},
	})
}

func Test_markedBranchProblems(t *testing.T) {
	t.Parallel()

	eachProblem(t, markedBranchProblems, map[string]problemCase{
		"行が無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, branchesFile, `"env": "dev"`, `"env": "qa"`)
		}, "dev の行が 0 個"},
		"印が無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, branchesFile, `"bringing_up": true`, `"bringing_up": false`)
		}, "bringing_up: true がありません"},
		"ほかの行に印が在れば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, branchesFile, `"env": "admin"`, `"env": "admin", "bringing_up": true`)
		}, "admin の行に bringing_up が残っています"},
		"ruleset が無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			require.NoError(t, tr.remove(rulesetDir+"develop.json"))
		}, "develop.json がありません"},
	})
}

func Test_namedEnvironmentProblems(t *testing.T) {
	t.Parallel()

	eachProblem(t, namedEnvironmentProblems, map[string]problemCase{
		"行が欠けていれば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, environmentsFile, `"dev-plan"`, `"dev-other"`)
		}, "dev-plan の行が 0 個"},
		"名指しが無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			require.NoError(t, tr.edit(environmentsFile, func(s string) (string, error) {
				return regexp.MustCompile(`,\s*"bringing_up_reviewers": \[[^\]]*\]`).ReplaceAllString(s, ""), nil
			}))
		}, "で、dev ではありません"},
		"承認者の一部だけが無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			require.NoError(t, tr.edit(environmentsFile, func(s string) (string, error) {
				return regexp.MustCompile(`("name": "dev-apply-identity"[^{}]*?),\s*"bringing_up_reviewers": \[[^\]]*\]`).ReplaceAllString(s, "$1"), nil
			}))
		}, "dev-apply-identity の行の bringing_up_reviewers の有無"},
	})
}

func Test_unplacedRootProblems(t *testing.T) {
	t.Parallel()

	eachProblem(t, unplacedRootProblems, map[string]problemCase{
		"root のファイルが在れば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			require.NoError(t, tr.create("env/dev/main.tf", ""))
		}, "env/dev/main.tf が既に在ります"},
		"デプロイブランチの検査が無ければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			require.NoError(t, tr.remove(workflowDir+gateFile("dev")))
		}, gateFile("dev") + " がありません"},
		"plan の検査の行が在れば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, checksFile, `"plan_env": "admin"`, `"plan_env": "dev"`)
		}, "plan_env が dev の行が既に在ります"},
	})
}

func Test_trustProblems(t *testing.T) {
	t.Parallel()

	eachProblem(t, trustProblems, map[string]problemCase{
		"一時の module が別のリポジトリを信頼していれば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, adminIdentity, `owner = "now"`, `owner = "other"`)
		}, "管理アカウントのものと違います"},
		"別のファイルに在っても、別のリポジトリを信頼していれば所見": {func(t *testing.T, tr *tree) {
			t.Helper()

			src, err := tr.read(adminIdentity)
			require.NoError(t, err)

			at, end, err := blockLines(src, block{kind: "module", labels: []string{"deployment_identity_dev"}})
			require.NoError(t, err)
			require.NoError(t, tr.create(adminIdentityDir+"moved.tf", strings.Replace(src[at:end], `owner = "now"`, `owner = "other"`, 1)))
			changed(t, tr, adminIdentity, src[at:end], "")
		}, "module.deployment_identity_dev の github"},
		"env のアカウントの provider を使っていなければ所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, adminIdentity, "aws = aws.dev", "aws = aws")
		}, "dev のアカウントの provider を使っていません"},
	})

	t.Run("一時の module が、別のファイルの local から同じリポジトリを読んでいれば通る", func(t *testing.T) {
		t.Parallel()

		tr, _ := foundedStage(t, "dev", "log-archive,security")
		src, err := tr.read(adminIdentity)
		require.NoError(t, err)

		at, end, err := blockLines(src, block{kind: "module", labels: []string{"deployment_identity_dev"}})
		require.NoError(t, err)

		moved := regexp.MustCompile(`github\s*= \{[^}]*\}`).ReplaceAllString(src[at:end], "github = local.repo")
		require.Contains(t, moved, "local.repo")
		require.NoError(t, tr.create(adminIdentityDir+"moved.tf", moved))
		changed(t, tr, adminIdentity, src[at:end], "locals {\n  repo = { owner = \"now\" }\n}\n")

		bad, err := trustProblems(tr, "dev")
		require.NoError(t, err)
		assert.Empty(t, bad)
	})

	t.Run("一時の module が無ければ、ここでは返さない", func(t *testing.T) {
		t.Parallel()

		tr, _ := foundedStage(t, "dev", "log-archive,security")
		bad, err := trustProblems(tr, "stg")
		require.NoError(t, err)
		assert.Empty(t, bad)
	})
}

func Test_memberProviderProblems(t *testing.T) {
	t.Parallel()

	const providers = adminIdentityDir + "providers.tf"

	eachProblem(t, memberProviderProblems, map[string]problemCase{
		"別の env の role を引き受けていれば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, providers, `local.bootstrap_role_arns["dev"]`, `local.bootstrap_role_arns["stg"]`)
		}, "段2 の置いた形ではありません"},
		"role の ARN の作り方が違えば所見": {func(t *testing.T, tr *tree) {
			t.Helper()
			changed(t, tr, providers, "iam::${id}:", "iam::${data.aws_caller_identity.current.account_id}:")
		}, "段2 の置いた形ではありません"},
	})
}

func Test_rootSource_repository(t *testing.T) {
	t.Parallel()

	r, err := readSource("module \"a\" {\n  github = { owner = \"x\" }\n}\nmodule \"b\" {}\nmodule \"c\" {\n  github = var.x\n}\n")
	require.NoError(t, err)

	got, err := r.repository("a")
	require.NoError(t, err)
	assert.Equal(t, `{ owner = "x" }`, got)

	for _, name := range []string{"b", "c", "z"} {
		_, err := r.repository(name)
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_containsTokens(t *testing.T) {
	t.Parallel()

	const part = "a {\n  b = \"x y\"\n}\n"

	want, err := codeTokens(part)
	require.NoError(t, err)

	for src, in := range map[string]bool{
		"z {}\na { # 注\n  b   = \"x y\"\n}\n":       true,
		"a {\n  b = \"xy\"\n}\n":                    false,
		"/*\n" + part + "*/\na {\n  b = \"z\"\n}\n": false,
		"": false,
	} {
		got, err := codeTokens(src)
		require.NoError(t, err)
		assert.Equal(t, in, containsTokens(got, want), src)
	}
}

func Test_rootSource_attr(t *testing.T) {
	t.Parallel()

	r := source(t, "override_resource {\n  target = module.a.b\n}\nrun \"a\" {}\n")
	assert.Equal(t, "module.a.b", r.attr(r.body.Blocks[0].Body, "target"))
	assert.Empty(t, r.attr(r.body.Blocks[1].Body, "target"))
}

func Test_squeezed(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "{aws=aws.dev}", squeezed("{\n  aws = aws.dev\n}"))
	assert.NotEqual(t, squeezed("{ a = 1 }"), squeezed("{ a = 2 }"))
}

func Test_temporaryCounts(t *testing.T) {
	t.Parallel()

	tr, _ := foundedStage(t, "dev", "log-archive,security")
	got, err := temporaryCounts(tr)
	require.NoError(t, err)

	for _, name := range append(temporaryModules("dev"), "data."+bootstrapSessionData, "local."+bootstrapLocals[0]) {
		assert.Equal(t, 1, got[name], name)
	}

	assert.Zero(t, got["module.state_backend_stg"])
}
