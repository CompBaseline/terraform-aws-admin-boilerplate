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

	"scripts/lib/egressdecl"
)

// placedStatus は、env の段3 の後の git status の行です。
func placedStatus(env string) []string {
	want := []string{
		" M " + egressdecl.File, " M " + checksFile, " M " + policyDeclFile, " M " + driftFile, " M " + planGateFile, " M " + makeFile, " M " + channelsFile,
		" M " + workflowDir + gateFile(env), "?? env/" + env + "/main.tf",
	}
	for _, f := range []string{rootMain, "imports.tf", rootImportsTest, rootPolicyInput} {
		want = append(want, "?? env/"+env+"/identity/"+f)
	}
	for _, f := range workflowFiles(env) {
		if f != workflowDir+gateFile(env) {
			want = append(want, "?? "+f)
		}
	}

	if env == "log-archive" {
		want = append(want, " M "+releaseChecksFile)

		for f := range auditFixture() {
			if strings.HasPrefix(f, ledgerWorkload) && f != ledgerMain && f != ledgerIdentityTest && f != ledgerGroup.files[0] {
				want = append(want, "?? "+f)
			}
		}
	}

	return want
}

func Test_placeRoots(t *testing.T) {
	t.Parallel()

	for env, keep := range map[string]string{"log-archive": "", "security": "log-archive", "dev": "log-archive,security", "stg": "log-archive,security,dev", "prd": "log-archive,security,dev,stg"} {
		t.Run(env+" の root と、それを動かす CI だけを足す", func(t *testing.T) {
			t.Parallel()

			root, _ := foundedRepo(t, env, keep)

			var out bytes.Buffer
			require.NoError(t, run([]string{"stage", "-env", env, "-stage", "3", "-confirmed"}, root, runGit(root), &out))

			if env == "log-archive" {
				assert.Equal(t, groupNames(auditGroups), groupNames(withheldIn(t, root)))
			}

			assert.ElementsMatch(t, placedStatus(env), strings.Split(strings.TrimRight(changedFiles(t, root), "\n"), "\n"))
			assert.Contains(t, out.String(), "段3 の変更を作りました")
			assert.Contains(t, out.String(), "退役中の鍵の ARN") // sample:line
			assert.Equal(t, keep == "", strings.Contains(out.String(), "ほかの env と比べていません"))
			assert.Equal(t, env == "security", strings.Contains(out.String(), "委任管理者"))
		})
	}

	t.Run("確かめた印が無ければ、確かめることを並べて errUnconfirmed", func(t *testing.T) {
		t.Parallel()

		root, _ := foundedRepo(t, "dev", "log-archive,security")

		var out bytes.Buffer
		require.ErrorIs(t, run([]string{"stage", "-env", "dev", "-stage", "3"}, root, runGit(root), &out), errUnconfirmed)
		saysUntried(t, out.String())
		assert.Contains(t, out.String(), "environment dev-plan")
		assert.Contains(t, out.String(), "git/ref/heads/develop")
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("段2 の前なら、何も書かずに errNotReady", func(t *testing.T) {
		t.Parallel()

		root, _ := openedRepo(t, "dev", "log-archive,security")
		require.ErrorIs(t, run([]string{"stage", "-env", "dev", "-stage", "3", "-confirmed"}, root, runGit(root), &bytes.Buffer{}), errNotReady)
		assert.Empty(t, changedFiles(t, root))
	})
}

func Test_checkRootPeers(t *testing.T) {
	t.Parallel()

	const placed = "env/log-archive/main.tf"

	t.Run("先に在る env の root が変わっていれば、名指して errPeers。見た commit を渡せば通る", func(t *testing.T) {
		t.Parallel()

		root, complete := foundedRepo(t, "dev", "log-archive,security")
		writeAll(t, root, map[string]string{placed: "resource \"aws_sns_topic\" \"new\" {}\n"})
		commitAll(t, root)

		tr, err := openTree(root, runGit(root))
		require.NoError(t, err)

		err = checkRootPeers(tr, stageOptions{env: "dev"}, complete, &bytes.Buffer{})
		require.ErrorIs(t, err, errPeers)
		require.ErrorContains(t, err, placed)

		var out bytes.Buffer
		require.NoError(t, checkRootPeers(tr, stageOptions{env: "dev", seen: head(t, root)}, complete, &out))
		assert.Contains(t, out.String(), "見終えたものとして扱います")
	})

	t.Run("先に在る env のファイルを消した変更も、見た commit を渡せば通り、その後に消せばまた名指す", func(t *testing.T) {
		t.Parallel()

		root, complete := foundedRepo(t, "dev", "log-archive,security")
		check := func(seen string) error {
			tr, err := openTree(root, runGit(root))
			require.NoError(t, err)

			return checkRootPeers(tr, stageOptions{env: "dev", seen: seen}, complete, &bytes.Buffer{})
		}

		const note = "env/log-archive/identity/note.md"

		require.NoError(t, os.Remove(filepath.Join(root, "env/log-archive/identity/"+rootPolicyInput)))
		writeAll(t, root, map[string]string{note: "HCL ではない { 本文"})
		commitAll(t, root)

		seen := head(t, root)
		require.ErrorIs(t, check(""), errPeers)
		require.NoError(t, check(seen))

		require.NoError(t, os.Remove(filepath.Join(root, note)))
		commitAll(t, root)
		require.ErrorContains(t, check(seen), note)
	})

	t.Run("読めない見た commit は errUsage", func(t *testing.T) {
		t.Parallel()

		tr, complete := foundedStage(t, "dev", "log-archive,security")
		require.ErrorIs(t, checkRootPeers(tr, stageOptions{env: "dev", seen: "HEAD"}, complete, &bytes.Buffer{}), errUsage)
	})
}

func Test_completeEntries(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"a/x": "1", "a/b/y": "2", "l/z": "3", "e/run": "4"})
	require.NoError(t, os.Symlink("x", filepath.Join(root, "l/link")))
	require.NoError(t, os.Chmod(filepath.Join(root, "e/run"), 0o700)) //nolint:gosec // 実行の印の在るファイル
	commitAll(t, root)

	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)

	got, err := completeEntries(tr, head(t, root), "a/")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a/x", "a/b/y"}, got)

	for _, dir := range []string{"l/", "e/", "none/"} {
		_, err := completeEntries(tr, head(t, root), dir)
		require.ErrorIs(t, err, errShape, dir)
	}
}

func Test_placeRootFiles(t *testing.T) {
	t.Parallel()

	t.Run("dev は、取り込みを入れ、払い出しと運用の記録の鍵を止め、いまの管理のリポジトリを信頼する", func(t *testing.T) {
		t.Parallel()

		tr, complete := foundedStage(t, "dev", "log-archive,security")
		require.NoError(t, placeRootFiles(tr, complete, "dev"))

		main := placedFile(t, tr, "env/dev/identity/main.tf")
		assert.Contains(t, main, "ops_ledger_key_lookup = false")
		assert.NotContains(t, main, "provision_service = true")
		assert.Contains(t, main, `owner = "now"`)
		assert.NotContains(t, main, `owner = "old"`)
		assert.Contains(t, placedFile(t, tr, "env/dev/identity/imports.tf"), "default = true")
		assert.Equal(t, rootsFiles()["env/dev/main.tf"], placedFile(t, tr, "env/dev/main.tf"))
	})

	t.Run("log-archive は、記録の鍵の値を持たないので替えない", func(t *testing.T) {
		t.Parallel()

		tr, complete := foundedStage(t, "log-archive", "")
		require.NoError(t, placeRootFiles(tr, complete, "log-archive"))
		assert.NotContains(t, placedFile(t, tr, "env/log-archive/identity/main.tf"), "ops_ledger_key_lookup = ")
	})

	t.Run("完成の木に片方の root が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"env/dev/identity/main.tf": ""})
		require.ErrorIs(t, placeRootFiles(tr, head(t, tr.root), "dev"), errShape)
	})
}

func Test_ownRoot(t *testing.T) {
	t.Parallel()

	const main = `locals {
	env                   = "dev"
	ops_ledger_key_lookup = true
}
module "state_backend" {
	source = "../../../usecases/state-backend"
	env    = "dev"
}
module "deployment_identity" {
	source                = "../../../usecases/deployment-identity"
	env                   = local.env
	ops_ledger_key_lookup = local.ops_ledger_key_lookup
}
`

	check := func(t *testing.T, env, src string) error {
		t.Helper()

		return ownRoot(opened(t, map[string]string{"env/" + env + "/identity/main.tf": src}), env)
	}

	require.NoError(t, check(t, "dev", main))
	require.NoError(t, check(t, "log-archive", strings.NewReplacer(`"dev"`, `"log-archive"`, "\tops_ledger_key_lookup = local.ops_ledger_key_lookup\n", "").Replace(main)))

	for name, c := range map[string]struct{ from, to string }{
		"local.env が別の env":  {"\tenv                   = \"dev\"", "\tenv = \"stg\""},
		"module が別の env":     {"\tenv    = \"dev\"", "\tenv = \"stg\""},
		"module に env が無い":   {"\tenv                   = local.env\n", ""},
		"鍵を引くかを local で決めない": {"= local.ops_ledger_key_lookup", "= true"},
		"鍵を引くかを渡さない":         {"\tops_ledger_key_lookup = local.ops_ledger_key_lookup\n", ""},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			require.Contains(t, main, c.from)
			require.ErrorIs(t, check(t, "dev", strings.Replace(main, c.from, c.to, 1)), errShape)
		})
	}
}

func Test_withholdRoot(t *testing.T) {
	t.Parallel()

	const imports = "env/dev/identity/" + rootImportsTest

	files := rootsFiles()

	t.Run("置いた root を止めた形にする", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, files)
		require.NoError(t, withholdRoot(tr, head(t, tr.root), "dev"))
		assert.Contains(t, placedFile(t, tr, imports), "dev に、払い出しがあります。")
	})

	t.Run("ほかの .tf が払い出しの値を読んでいれば errShape", func(t *testing.T) {
		t.Parallel()

		more := maps.Clone(files)
		more["env/dev/identity/outputs.tf"] = "output \"x\" {\n  value = (module.deployment_identity).service_handoff\n}\n"

		tr := opened(t, more)
		require.ErrorContains(t, withholdRoot(tr, head(t, tr.root), "dev"), "outputs.tf")
	})

	t.Run("見本の run が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{
			"env/dev/identity/" + rootMain: files["env/dev/identity/"+rootMain], imports: provisionedTest,
			"env/dev/identity/" + rootPolicyInput: provisionedInput, "env/log-archive/identity/" + rootImportsTest: "run \"x\" {}\n",
		})
		require.ErrorIs(t, withholdRoot(tr, head(t, tr.root), "dev"), errShape)
	})
}

func Test_trustCurrent(t *testing.T) {
	t.Parallel()

	const file = "env/dev/identity/main.tf"

	for name, c := range map[string]struct{ now, want string }{
		"違えば、いまの値にする": {`{ owner = "new" }`, `{ owner = "new" }`},
		"同じなら変えない":    {`{ owner = "old" }`, `{ owner = "old" }`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tr := opened(t, map[string]string{adminIdentity: "module \"deployment_identity\" {\n  github = " + c.now + "\n}\n", file: provisionedMain})
			require.NoError(t, trustCurrent(tr, file))
			assert.Equal(t, strings.Replace(provisionedMain, `{ owner = "old" }`, c.want, 1), placedFile(t, tr, file))
		})
	}

	t.Run("管理アカウントの値を読めなければ errShape", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{adminIdentity: "locals {}\n", file: provisionedMain})
		require.ErrorIs(t, trustCurrent(tr, file), errShape)
	})
}

func Test_setDefault(t *testing.T) {
	t.Parallel()

	const src = "variable \"a\" {\n  default = false\n}\nvariable \"b\" {}\n"

	got, err := setDefault(src, "a", cty.False, "true")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(src, "false", "true", 1), got)

	for name, c := range map[string]struct {
		variable string
		from     cty.Value
	}{"変数が無い": {"z", cty.False}, "既定値が無い": {"b", cty.False}, "前の値でない": {"a", cty.True}} {
		_, err := setDefault(src, c.variable, c.from, "true")
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_placeWorkflows(t *testing.T) {
	t.Parallel()

	t.Run("仮の形の検査を完成の形に替え、ほかの workflow を足す", func(t *testing.T) {
		t.Parallel()

		tr, complete := foundedStage(t, "dev", "log-archive,security")
		require.NoError(t, placeWorkflows(tr, complete, "dev"))

		for _, f := range workflowFiles("dev") {
			assert.Equal(t, rootsFiles()[f], placedFile(t, tr, f), f)
		}
	})

	t.Run("知らない種類の workflow が完成の木に在れば errShape", func(t *testing.T) {
		t.Parallel()

		files := rootsFiles()
		files[workflowDir+"new-kind-dev.yaml"] = "on: {}\n"

		tr := opened(t, files)
		require.ErrorIs(t, placeWorkflows(tr, head(t, tr.root), "dev"), errShape)
	})
}

func Test_samePlaceholder(t *testing.T) {
	t.Parallel()

	complete := gateComplete()
	src, err := placeholderGate(complete, "dev")
	require.NoError(t, err)

	require.NoError(t, samePlaceholder(src, complete, "dev"))
	require.NoError(t, samePlaceholder(strings.ReplaceAll(src, "runs-on: x", "runs-on: y"), complete, "dev"))
	require.ErrorIs(t, samePlaceholder(strings.Replace(src, "exit 1", "exit 0", 1), complete, "dev"), errNotReady)
	require.ErrorIs(t, samePlaceholder(complete, complete, "dev"), errNotReady)
}

func Test_placeRootDeclarations(t *testing.T) {
	t.Parallel()

	tr, complete := foundedStage(t, "dev", "log-archive,security")
	require.NoError(t, placeRootFiles(tr, complete, "dev"))
	require.NoError(t, placeRootDeclarations(tr, complete, "dev"))

	for file, want := range map[string]string{
		checksFile: `"plan_env": "dev"`, policyDeclFile: `"dir": "env/dev/identity"`, driftFile: "drift-target-log-archive, drift-infra-code-gate-log-archive",
		planGateFile: "  call-terraform-plan-dev:\n", makeFile: ".PHONY: ci-opsplan-dev ##", channelsFile: `"job:terraform-apply-dev.yaml:apply"`, egressdecl.File: `[root."env/dev/identity"]`,
	} {
		assert.Contains(t, placedFile(t, tr, file), want, file)
	}

	assert.Contains(t, placedFile(t, tr, driftFile), "drift-dev-workload]")
}

func Test_placeMockRoots(t *testing.T) {
	t.Parallel()

	const (
		admin    = `"admin": { "dir": "env/admin" }`
		identity = `"identity": { "dir": "env/dev/identity" }`
		workload = `"workload": { "dir": "env/dev" }`
	)

	decl := func(rows ...string) string {
		return "{\n  \"policy_plan\": {\n    \"env_mock_roots\": {\n      " + strings.Join(rows, ",\n      ") + "\n    }\n  }\n}\n"
	}

	for name, rows := range map[string][]string{"identity root だけの env": {admin, identity}, "workload root の行も在る env": {admin, identity, workload}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := placeMockRoots(decl(admin), decl(rows...), "dev")
			require.NoError(t, err)
			assert.JSONEq(t, decl(rows...), got)
		})
	}

	t.Run("identity root の行が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeMockRoots(decl(admin), decl(admin, workload), "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_placeRootEgress(t *testing.T) {
	t.Parallel()

	t.Run("足した型の表は、置いた root が使うものだけを残す", func(t *testing.T) {
		t.Parallel()

		tr, complete := foundedStage(t, "dev", "log-archive,security")
		require.NoError(t, tr.edit(egressdecl.File, func(s string) (string, error) { return dropTypes(s, []string{"aws_iam_", "aws_kms_"}), nil }))
		require.NoError(t, placeRootFiles(tr, complete, "dev"))
		require.NoError(t, placeRootEgress(tr, complete, "dev"))

		got := placedFile(t, tr, egressdecl.File)
		assert.Contains(t, got, "[type.aws_iam_]")
		assert.NotContains(t, got, "[type.aws_kms_]")
	})
}
