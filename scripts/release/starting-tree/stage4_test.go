package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

const protectedDecl = `"stateful_protection": { "protected_types": ["aws_s3_bucket", "aws_kms_key"], "allow": {} },` + "\n    " +
	`"organization_baseline": { "prod_without_preview": [] },`

// closableFiles は、env の段3 までを当て、承認者と立ち上げ中の印を外した木です。段2 の置くものは生成器で作ります。
func closableFiles(t *testing.T, env string) map[string]string {
	t.Helper()

	f := foundationFiles()
	f[policyDeclFile] = strings.Replace(f[policyDeclFile], `"policy_plan": {`, `"policy_plan": { `+protectedDecl, 1)
	f[pendingenvs.DeclFile] = strings.Replace(f[pendingenvs.DeclFile], `"management_env": "admin"`, `"management_env": "admin", "pending_envs": ["`+env+`"]`, 1)

	tr := opened(t, f)
	require.NoError(t, openAccount(tr, env))
	require.NoError(t, placeModules(tr, head(t, tr.root), env))
	require.NoError(t, tr.edit(identityRoot(env)+"imports.tf", func(s string) (string, error) {
		return s + "\nvariable \"import_bootstrap\" {\n  default = true\n}\n", nil
	}))
	require.NoError(t, tr.edit(policyDeclFile, func(s string) (string, error) {
		return regexp.MustCompile(`,\s*"creating": \{[^}]*\}`).ReplaceAllString(s, ""), nil
	}))

	for _, file := range tr.files(func(string) bool { return true }) {
		f[file] = placedFile(t, tr, file)
	}

	return f
}

// closableRepo は、完成の木の記録を持つ、env の段4 を始められる木です。
func closableRepo(t *testing.T, env string, change changeTree) (root, complete string) {
	t.Helper()

	root = repo(t, foundationFiles())
	complete = head(t, root)

	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)
	require.NoError(t, addRecord(tr))

	files := closableFiles(t, env)
	files[recordFile] = tr.created[recordFile]

	for file, body := range files {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, file)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(body), 0o600))
	}

	if change != nil {
		change(t, root)
	}

	commitAll(t, root)

	return root, complete
}

func replacedAll(file, from, to string) changeTree {
	return func(t *testing.T, root string) {
		t.Helper()

		src := readFile(t, root, file)
		require.Contains(t, src, from)
		written(file, strings.ReplaceAll(src, from, to))(t, root)
	}
}

func closableTree(t *testing.T, env string, change changeTree) *tree {
	t.Helper()

	root, _ := closableRepo(t, env, change)
	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)

	return tr
}

func closeArgs(env, complete string, more ...string) []string {
	args := []string{"stage", "-env", env, "-stage", "4", "-complete", complete}
	if env == promotionEnv {
		args = append(args, "-issue", "12")
	}

	return append(args, more...)
}

// protectedAdds は、期待する plan の src が足す resource のうち、protectedDecl の保護する型の数です。
func protectedAdds(t *testing.T, src string) int {
	t.Helper()

	n := 0

	for line := range strings.Lines(src) {
		address, ok := strings.CutPrefix(strings.TrimSpace(line), "add ")
		if !ok {
			continue
		}

		kind, err := resourceType(address)
		require.NoError(t, err)

		if kind == "aws_s3_bucket" || kind == "aws_kms_key" {
			n++
		}
	}

	return n
}

func Test_closeAccount(t *testing.T) {
	t.Parallel()

	for _, env := range pendingenvs.Members() {
		t.Run(env+" を閉じる変更だけを作り、残りは手放す間の removed と provider と許可だけになる", func(t *testing.T) {
			t.Parallel()

			root, complete := closableRepo(t, env, nil)

			protected := protectedAdds(t, readFile(t, root, bootstrappingPlanFile))
			require.NotZero(t, protected)

			var out bytes.Buffer
			require.NoError(t, run(closeArgs(env, complete, "-confirmed"), root, runGit(root), &out))

			assert.ElementsMatch(t, []string{
				" M " + pendingenvs.DeclFile, " M " + policyDeclFile, " M " + expectedPlanFile, " M " + adminIdentity, " M " + adminProvidersFile,
				" M " + adminImportsTest, " M " + identityRoot(env) + "imports.tf", " D " + bootstrapProvidersTest, " D " + bootstrappingPlanFile,
			}, strings.Split(strings.TrimRight(changedFiles(t, root), "\n"), "\n"))
			commitAll(t, root)

			tr, err := openTree(root, runGit(root))
			require.NoError(t, err)
			require.NoError(t, openedAccounts(tr, env, stageAccount))

			left, err := leftovers(tr, "")
			require.NoError(t, err)

			allowed := func(s string) bool { return strings.Contains(s, "stateful_protection.allow") }
			assert.Equal(t, protected, len(left)-len(slices.DeleteFunc(slices.Clone(left), allowed)))

			left = slices.DeleteFunc(left, allowed)
			want := []string{"removed", "removed", "provider の alias " + env}

			if env == promotionEnv {
				want = append(want, "DenyUnusedRegions", "DenyOrganizationAccountAccessRole")
			}

			require.Len(t, left, len(want))

			for i, w := range want {
				assert.Contains(t, left[i], w)
			}
		})
	}

	t.Run("確かめた印が無ければ、確かめることを並べて errUnconfirmed", func(t *testing.T) {
		t.Parallel()

		root, complete := closableRepo(t, "dev", nil)

		var out bytes.Buffer
		require.ErrorIs(t, run(closeArgs("dev", complete), root, runGit(root), &out), errUnconfirmed)
		saysUntried(t, out.String())
		assert.Contains(t, out.String(), "段3 の変更を develop へ昇格")
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("dry-run は、確かめた印が無くても計画を出し、何も書かない", func(t *testing.T) {
		t.Parallel()

		root, complete := closableRepo(t, "dev", nil)

		var out bytes.Buffer
		require.NoError(t, run(closeArgs("dev", complete, "-dry-run"), root, runGit(root), &out))
		assert.Contains(t, out.String(), "消す:   "+bootstrappingPlanFile)
		assert.Empty(t, changedFiles(t, root))
	})

	for name, args := range map[string][]string{
		"prd に issue が無い":      {"-env", "prd", "-stage", "4"},
		"prd の issue が 0":      {"-env", "prd", "-stage", "4", "-issue", "0"},
		"prd の issue が番号でない":   {"-env", "prd", "-stage", "4", "-issue", "x"},
		"prd の issue に余りの0が在る": {"-env", "prd", "-stage", "4", "-issue", "012"},
		"dev に issue が在る":      {"-env", "dev", "-stage", "4", "-issue", "12"},
		"段4 に -seen が在る":       {"-env", "dev", "-stage", "4", "-seen", "x"},
	} {
		t.Run(name+"なら errUsage", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(append([]string{"stage"}, args...), t.TempDir(), nil, &bytes.Buffer{}), errUsage)
		})
	}
}

func Test_readyToClose(t *testing.T) {
	t.Parallel()

	t.Run("段3 を終え、承認者と印を外した木では始められる", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, readyToClose(closableTree(t, "dev", nil), "dev"))
	})

	for name, c := range map[string]struct {
		change changeTree
		want   string
	}{
		"立ち上げに入っていない":       {replaced(adminIdentity, `bootstrapping = ["dev"]`, "bootstrapping = []"), bootstrappingName},
		"ほかの env が入っている":    {replaced(adminIdentity, `bootstrapping = ["dev"]`, `bootstrapping = ["stg"]`), bootstrappingName},
		"宣言に載っていない":         {replaced(pendingenvs.DeclFile, `, "pending_envs": ["dev"]`, ""), pendingKey},
		"creating が残る":      {replacedAll(policyDeclFile, `"env": "dev",`, `"env": "dev", "creating": {"reason": "x"},`), "creating"},
		"取り込みの切り替えが既に戻っている": {replaced("env/dev/identity/imports.tf", "default = true", "default = false"), "default が true ではありません"},
		"ほかの env の切り替えが残る":  {appended("env/stg/identity/imports.tf", "variable \"import_bootstrap\" {\n  default = true\n}\n"), "env/stg/identity/imports.tf"},
		"手放す removed が既に在る": {appended(adminIdentity, "removed {\n  from = module.state_backend_stg\n}\n"), "removed"},
		"立ち上げ中の印が残る":        {replaced(branchesFile, `"env": "dev"`, `"env": "dev", "bringing_up": true`), bringingUpKey},
		"承認者の名指しが残る":        {replaced(environmentsFile, `"name": "dev-ops-plan"`, `"name": "dev-ops-plan", "bringing_up_reviewers": ["repository-owner"]`), "を名指しています"},
		"plan の検査の行が無い":     {replaced(checksFile, `"plan_env": "dev"`, `"plan_env": "x"`), checksFile},
		"plan の入口が無い":       {replacedAll(makeFile, "ci-plan-dev-identity", "ci-plan-x-identity"), makeFile},
	} {
		t.Run(name+"なら、名指して errNotReady", func(t *testing.T) {
			t.Parallel()

			err := readyToClose(closableTree(t, "dev", c.change), "dev")
			require.ErrorIs(t, err, errNotReady)
			require.ErrorContains(t, err, c.want)
		})
	}

	t.Run("root が無ければ、段3 を先に終えるよう名指す", func(t *testing.T) {
		t.Parallel()

		tr := closableTree(t, "dev", func(t *testing.T, root string) {
			t.Helper()

			dir, err := os.OpenRoot(root)
			require.NoError(t, err)

			defer func() { require.NoError(t, dir.Close()) }()

			require.NoError(t, dir.RemoveAll("env/dev"))
		})
		err := readyToClose(tr, "dev")
		require.ErrorIs(t, err, errNotReady)
		require.ErrorContains(t, err, "段3 を先に")
	})
}

func Test_importedProblems(t *testing.T) {
	t.Parallel()

	variable := func(v string) string { return "variable \"import_bootstrap\" {\n  default = " + v + "\n}\n" }

	for name, c := range map[string]struct {
		dev, stg string
		want     []string
	}{
		"env だけが有効":     {"true", "false", nil},
		"env が戻っている":    {"false", "false", []string{"env/dev/identity/imports.tf"}},
		"ほかの env も有効":   {"true", "true", []string{"env/stg/identity/imports.tf"}},
		"ほかの env だけが有効": {"false", "true", []string{"env/stg/identity/imports.tf", "env/dev/identity/imports.tf"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := importedProblems(opened(t, map[string]string{"env/dev/identity/imports.tf": variable(c.dev), "env/stg/identity/imports.tf": variable(c.stg)}), "dev")
			require.NoError(t, err)
			require.Len(t, got, len(c.want))

			for i, want := range c.want {
				assert.Contains(t, got[i], want)
			}
		})
	}

	t.Run("env の imports.tf が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := importedProblems(opened(t, map[string]string{"x": "x"}), "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_countedProblems(t *testing.T) {
	t.Parallel()

	const checks, target = `{"checks": [{"name": "x"}, {"plan_env": "dev"}]}`, "ci-plan-dev-identity:\n"

	for name, c := range map[string]struct {
		checks, targets string
		want            int
	}{
		"行と入口が在る":      {checks, target, 0},
		"行が無い":         {`{"checks": [{"plan_env": "stg"}]}`, target, 1},
		"行が2つ在る":       {`{"checks": [{"plan_env": "dev"}, {"plan_env": "dev"}]}`, target, 1},
		"入口が無い":        {checks, "ci-plan-dev-workload:\n", 1},
		"入口の名前の後ろだけ合う": {checks, "x-ci-plan-dev-identity:\n", 1},
		"どちらも無い":       {`{"checks": []}`, "", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := countedProblems(opened(t, map[string]string{checksFile: c.checks, makeFile: c.targets}), "dev")
			require.NoError(t, err)
			assert.Len(t, got, c.want)
		})
	}
}

func Test_temporaryBlocks(t *testing.T) {
	t.Parallel()

	for _, env := range pendingenvs.Members() {
		t.Run(env+" の段2 が足した block を、過不足なく指す", func(t *testing.T) {
			t.Parallel()

			before := foundationFiles()[adminIdentity]
			after, err := addTemporaryModules(before, memberMain(env), env)
			require.NoError(t, err)

			got, err := dropBlocks(after, temporaryBlocks(env))
			require.NoError(t, err)
			assert.Equal(t, strings.TrimRight(before, "\n"), strings.TrimRight(got, "\n"))
		})
	}
}

func Test_releaseModules(t *testing.T) {
	t.Parallel()

	src := closableFiles(t, "log-archive")[adminIdentity]

	t.Run("一時の module を、実体を消さない removed に替え、立ち上げを空にする", func(t *testing.T) {
		t.Parallel()

		got, err := releaseModules(src, "log-archive")
		require.NoError(t, err)
		assert.Equal(t, foundationFiles()[adminIdentity]+fill(removedText, map[string]string{"env": "log-archive", "n": "log_archive"}), got)
		assert.Equal(t, 2, strings.Count(got, "destroy = false"))
	})

	for name, c := range map[string]struct {
		change [2]string
		want   error
	}{
		"立ち上げの中が別の env":  {[2]string{`["log-archive"]`, `["dev"]`}, errNotReady},
		"一時の module が無い": {[2]string{`module "state_backend_log_archive"`, `module "x"`}, errShape},
		"local に別の値が混ざる": {[2]string{"member_break_glass_arns = {", "other = 1\nmember_break_glass_arns = {"}, errShape},
	} {
		t.Run(name+"なら誤りを返す", func(t *testing.T) {
			t.Parallel()
			_, err := releaseModules(strings.Replace(src, c.change[0], c.change[1], 1), "log-archive")
			require.ErrorIs(t, err, c.want)
		})
	}
}

func Test_releaseProvider(t *testing.T) {
	t.Parallel()

	src, err := addMemberProvider(adminProviders, "x", "dev")
	require.NoError(t, err)

	t.Run("provider は role を引き受けない形で残し、role を選ぶ仕組みを消す", func(t *testing.T) {
		t.Parallel()

		got, err := releaseProvider(src, "dev")
		require.NoError(t, err)
		assert.Equal(t, strings.TrimRight(adminProviders, "\n")+"\n\n"+fill(releasedProviderText, map[string]string{"e": "dev", "r": `"ap-northeast-1"`}), got)
		assert.NotContains(t, got, "assume_role {")
	})

	for name, broken := range map[string]string{
		"別の env の provider しか無い": strings.Replace(src, `"dev"`, `"stg"`, 1),
		"provider に region が無い":  strings.Replace(src, "alias  = \"dev\"\n  region = \"ap-northeast-1\"", `alias = "dev"`, 1),
		"role を選ぶ仕組みが無い":         strings.Replace(src, `data "aws_iam_session_context"`, `data "x"`, 1),
		"HCL を読めない":              "provider \"",
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := releaseProvider(broken, "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_closeImportsTest(t *testing.T) {
	t.Parallel()

	src := closableFiles(t, "dev")[adminImportsTest]

	t.Run("閉じた形の assert と空の出力へ戻し、provider の mock は残す", func(t *testing.T) {
		t.Parallel()

		got, err := closeImportsTest(src, "dev")
		require.NoError(t, err)
		assert.Contains(t, got, closedCondition)
		assert.Contains(t, got, closedMessage)
		assert.Contains(t, got, bootstrappingOutput+" = {}")
		assert.Contains(t, got, `alias = "dev"`)
	})

	for name, gone := range map[string]string{"条件が無い": openedCondition("dev"), "文が無い": openedMessage("dev")} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := closeImportsTest(strings.Replace(src, gone, "", 1), "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_dropPending(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ env, pending, want string }{
		"先頭":    {"dev", `"x": 1, "pending_envs": ["dev", "stg"]`, `"x": 1, "pending_envs": ["stg"]`},
		"末尾":    {"prd", `"x": 1, "pending_envs": ["dev", "stg", "prd"]`, `"x": 1, "pending_envs": ["dev", "stg"]`},
		"最後の1つ": {"dev", `"x": 1, "pending_envs": ["dev"]`, `"x": 1`},
	} {
		t.Run(name+"の env を外す", func(t *testing.T) {
			t.Parallel()

			got, err := dropPending(`{"root_decl": {`+c.pending+`}}`, c.env)
			require.NoError(t, err)
			assert.Equal(t, `{"root_decl": {`+c.want+`}}`, got)
		})
	}

	for name, src := range map[string]string{
		"載っていない": `{"root_decl": {"pending_envs": ["stg"]}}`, "2つ在る": `{"root_decl": {"pending_envs": ["dev", "dev"]}}`, "鍵が無い": `{"root_decl": {}}`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := dropPending(src, "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_releasePolicy(t *testing.T) {
	t.Parallel()

	const src = `{"policy_plan": {` + protectedDecl + ` "state_backend": {"instances": {"admin-identity": [{}], "env-admin-identity": [{}], "state-backend": [{}]}}}}`

	const expected = "add module.state_backend_dev.module.s3.aws_s3_bucket.this\n"

	t.Run("dev は、instance の2行を外して許可を足し、予告の例外は足さない", func(t *testing.T) {
		t.Parallel()

		got, err := releasePolicy(src, expected, "dev", 0)
		require.NoError(t, err)
		assert.Contains(t, got, `"instances": {`+` "state-backend": [{}]}`)
		assert.Contains(t, got, `"actions": ["forget"]`)
		assert.Contains(t, got, `"prod_without_preview": []`)
	})

	t.Run("prd は、予告の例外も足す", func(t *testing.T) {
		t.Parallel()

		got, err := releasePolicy(src, strings.ReplaceAll(expected, "_dev.", "_prd."), "prd", 12)
		require.NoError(t, err)
		assert.Equal(t, 2, strings.Count(got, `"issue": 12`))
	})

	t.Run("instance の行が片方しか無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := releasePolicy(strings.Replace(src, `"env-admin-identity": [{}], `, "", 1), expected, "dev", 0)
		require.ErrorIs(t, err, errShape)
	})
}

func Test_releaseReason(t *testing.T) {
	t.Parallel()
	assert.Contains(t, releaseReason("log-archive"), "env/log-archive/identity")
}

func Test_allowForget(t *testing.T) {
	t.Parallel()

	const expected = "# 注\n\nadd module.state_backend_dev.module.kms.aws_kms_key.this\nadd module.state_backend_dev.module.kms.aws_kms_alias.this\n" +
		"add module.state_backend_dev.module.x[\"a.b\"].aws_s3_bucket.this[0]\n"

	decl := func(allow string) string {
		return `{"policy_plan": {"stateful_protection": {"protected_types": ["aws_s3_bucket", "aws_kms_key"], "allow": ` + allow + `}}}`
	}

	type row struct {
		Address string   `json:"address"`
		Actions []string `json:"actions"`
		Reason  string   `json:"reason"`
	}

	rows := func(t *testing.T, src string) map[string][]row {
		t.Helper()

		var v struct {
			Plan struct {
				Protected struct {
					Allow map[string][]row `json:"allow"`
				} `json:"stateful_protection"`
			} `json:"policy_plan"`
		}
		require.NoError(t, json.Unmarshal([]byte(src), &v))

		return v.Plan.Protected.Allow
	}

	want := []row{
		{"module.state_backend_dev.module.kms.aws_kms_key.this", []string{"forget"}, releaseReason("dev")},
		{`module.state_backend_dev.module.x["a.b"].aws_s3_bucket.this[0]`, []string{"forget"}, releaseReason("dev")},
	}

	t.Run("保護の対象の型だけを、管理から外すことだけの許可にする", func(t *testing.T) {
		t.Parallel()
		got, err := allowForget(decl(`{}`), expected, "dev")
		require.NoError(t, err)
		assert.Equal(t, map[string][]row{realPlanRoot: want}, rows(t, got))
	})

	t.Run("在る許可は残し、その後ろに足す", func(t *testing.T) {
		t.Parallel()
		got, err := allowForget(decl(`{"env-admin": [{"address": "y"}], "admin-identity": [{"address": "x"}]}`), expected, "dev")
		require.NoError(t, err)
		assert.Equal(t, map[string][]row{"env-admin": {{Address: "y"}}, realPlanRoot: append([]row{{Address: "x"}}, want...)}, rows(t, got))
	})

	for name, lines := range map[string]string{"保護の対象が1つも無い": "add module.a.aws_kms_alias.this\n", "アドレスを読めない": "add module.\n", "管理アカウント自身のものが混ざる": expected + "add module.state_backend.aws_s3_bucket.this\n", "ほかの env のものが混ざる": expected + "add module.state_backend_stg.aws_s3_bucket.this\n"} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := allowForget(decl(`{}`), lines, "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_exemptPreview(t *testing.T) {
	t.Parallel()

	got, err := exemptPreview(`{"policy_plan": {"organization_baseline": {"prod_without_preview": []}}}`, "prd", 12)
	require.NoError(t, err)

	var v struct {
		Plan struct {
			Baseline struct {
				Rows []map[string]any `json:"prod_without_preview"`
			} `json:"organization_baseline"`
		} `json:"policy_plan"`
	}
	require.NoError(t, json.Unmarshal([]byte(got), &v))
	require.Len(t, v.Plan.Baseline.Rows, 2)

	policies, err := os.ReadFile("../../../usecases/organization-baseline/internal/organization/policies.tf")
	require.NoError(t, err)

	for i, want := range [][2]string{{"deny-enable-region", "DenyUnusedRegions"}, {"deny-bootstrap-role", "DenyOrganizationAccountAccessRole"}} {
		row := v.Plan.Baseline.Rows[i]
		assert.Equal(t, want[0], row["policy"])
		assert.Equal(t, want[1], row["statement"])
		assert.Regexp(t, `(?m)^\s+Sid\s+= "`+want[1]+`"$`, string(policies), "実物の文の Sid")
		assert.InDelta(t, 12, row["issue"], 0)
		assert.NotEmpty(t, row["reason"])
		assert.Len(t, row, 4)
	}
}

func Test_resourceType(t *testing.T) {
	t.Parallel()

	for address, want := range map[string]string{
		"aws_s3_bucket.this":                           "aws_s3_bucket",
		"module.a.module.b.aws_kms_key.this":           "aws_kms_key",
		`module.a["x.y"].aws_iam_role.this["p.q"]`:     "aws_iam_role",
		"module.a.aws_iam_service_linked_role.this[0]": "aws_iam_service_linked_role",
	} {
		t.Run(address, func(t *testing.T) {
			t.Parallel()
			got, err := resourceType(address)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	for _, address := range []string{"", "module.a.b", "a..b", "module"} {
		t.Run(address+" は errShape", func(t *testing.T) {
			t.Parallel()
			_, err := resourceType(address)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_restoreLine(t *testing.T) {
	t.Parallel()

	const complete = "# 頭\n\na\nb\nc\n"

	for name, c := range map[string]struct{ src, line, want string }{
		"直前の行の後へ戻す":            {"# 頭\n\na\nc\n", "b", complete},
		"直前の行も無ければ、その前の行の後へ戻す": {"# 頭\n\na\n", "c", "# 頭\n\na\nc\n"},
		"前の行が1つも無ければ、後の行の前へ戻す": {"b\nc\n", "a", "a\nb\nc\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := restoreLine(c.src, complete, c.line)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, c := range map[string]struct{ src, complete, line string }{
		"既に在る":       {complete, complete, "b"},
		"完成の木に無い":    {"a\n", complete, "x"},
		"完成の木に2つ在る":  {"a\n", "a\nb\nb\n", "b"},
		"前後の行が1つも無い": {"z\n", complete, "b"},
		"前の行が2つ在るだけ": {"a\na\n", "a\nb\n", "b"},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := restoreLine(c.src, c.complete, c.line)
			require.ErrorIs(t, err, errShape)
		})
	}
}
