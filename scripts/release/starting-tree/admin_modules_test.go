package main

import (
	_ "embed"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

//go:embed testdata/module-admin.txt
var moduleAdmin string

//go:embed testdata/module-audit.txt
var moduleAudit string

// memberMain は、env の root の main.tf の、段2 が読む部分を、引数の組が rules と同じになるように組む。
func memberMain(env string) string {
	call := func(name string, rules map[string]argRule) string {
		var b strings.Builder

		b.WriteString("module \"" + name + "\" {\n  source = \"" + usecaseSource(name) + "\"\n")

		for _, arg := range slices.Sorted(maps.Keys(rules)) {
			value := `"` + arg + `"`

			switch arg {
			case "env":
				value = `"` + env + `"`
			case "image_registry_repositories":
				value = "local.image_registry_repositories"
			case "github":
				value = `{ owner = "old" }`
			}

			b.WriteString("  " + arg + " = " + value + "\n")
		}

		return b.String() + "}\n\n"
	}

	src := call(stateBackend, stateBackendArgs(env)) + call(deploymentIdentity, deploymentIdentityArgs(env)) +
		"locals {\n  image_registry_repositories = [\"app\"]\n}\n"
	src += "locals {\n  retiring_output_key_id = \"key-" + env + "\"\n  retiring_output_key_arn = " + retiringKeyExpr + "\n}\n" // sample:line
	if env == "log-archive" {
		src += moduleAudit
	}

	return src
}

func source(t *testing.T, src string) rootSource {
	t.Helper()

	got, err := readSource(src)
	require.NoError(t, err)

	return got
}

func attribute(t *testing.T, src string) hclsyntax.Expression {
	t.Helper()

	e, err := source(t, "locals {\n  x = "+src+"\n}\n").local("x")
	require.NoError(t, err)

	return e
}

func Test_addTemporaryModules(t *testing.T) {
	t.Parallel()

	for _, env := range pendingenvs.Members() {
		t.Run(env+" の2つの module と、読む local を足し、元の中身は変えない", func(t *testing.T) {
			t.Parallel()

			got, err := addTemporaryModules(moduleAdmin, memberMain(env), env)
			require.NoError(t, err)

			added, ok := strings.CutPrefix(got, moduleAdmin)
			require.True(t, ok)

			r := source(t, got)
			for _, address := range temporaryModules(env) {
				name := strings.TrimPrefix(address, "module.")
				assert.Contains(t, added, `module "`+name+`" {`)
			}

			_, err = r.local("member_break_glass_arns")
			require.NoError(t, err)

			assert.Equal(t, 2, strings.Count(added, "provision_service = false\n"))
			assert.Contains(t, added, `github = { owner = "now" }`)
			assert.NotContains(t, added, "ops_ledger")
			assert.NotContains(t, added, "module.state_backend.")
			assert.Equal(t, env != "log-archive", strings.Contains(added, "log_archive_account_id = "))

			// Policy の入力はどのメンバーも同じ ID で読むので、参照先の取り違えはここでしか見つからない。
			if env != "log-archive" {
				b, err := one(r.body.Blocks, "一時の deployment-identity", func(b *hclsyntax.Block) bool {
					return b.Type == "module" && slices.Equal(b.Labels, []string{"deployment_identity_" + identifier(env)})
				})
				require.NoError(t, err)
				assert.Equal(t, `module.organization_baseline.account_ids["log-archive"]`, r.text(b.Body.Attributes["log_archive_account_id"].Expr))
			}

			assert.Equal(t, env == "log-archive", strings.Contains(added, "audit_evidence_sources = "))
			assert.Equal(t, env == "security", strings.Contains(added, "organization_id = "))
			assert.Equal(t, slices.Contains(serviceEnvs, env), strings.Contains(added, `image_registry_repositories = ["app"]`))
		})
	}

	for name, c := range map[string]struct{ src, complete string }{
		"いまの木を読めない":             {"x", memberMain("dev")},
		"完成の木を読めない":             {moduleAdmin, "x"},
		"state-backend の引数が増えた": {moduleAdmin, strings.Replace(memberMain("dev"), "  project =", "  new = 1\n  project =", 1)},
		"deployment-identity の引数が消えた": {
			moduleAdmin, strings.Replace(memberMain("dev"), "  state_key_arn = \"state_key_arn\"\n", "", 1),
		},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := addTemporaryModules(c.src, c.complete, "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

// 引数の組は上の合成の木と同じ表から作るので、表と実際の root のずれは、この木の root を読まないと見つからない。
func Test_addTemporaryModules_realTree(t *testing.T) {
	t.Parallel()

	const root = "../../.."

	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, root)
	require.NoError(t, err)

	admin, err := os.ReadFile(filepath.Join(root, adminIdentity))
	require.NoError(t, err)

	for _, env := range envs.Placed(pendingenvs.Members()) {
		t.Run(env+" の root の引数が、移し方を決めたものと同じ", func(t *testing.T) {
			t.Parallel()

			main, err := os.ReadFile(filepath.Join(root, "env", env, "identity", "main.tf")) //nolint:gosec // env は固定の一覧
			require.NoError(t, err)

			// 写す元は、払い出しを始めた完成の木である。始める前の root は、引数が少ない。
			call, err := source(t, string(main)).module(deploymentIdentity)
			require.NoError(t, err)

			if provisions(env) && source(t, string(main)).attr(call.Body, "provision_service") == "false" {
				t.Skip("サービスの基盤への払い出しを始めていない root")
			}

			_, err = addTemporaryModules(string(admin), string(main), env)
			require.NoError(t, err)
		})
	}
}

func Test_stateBackendArgs(t *testing.T) {
	t.Parallel()

	t.Run("サービスの引き渡しを持つ env だけ、service を書かない引数に数える", func(t *testing.T) {
		t.Parallel()

		for _, env := range pendingenvs.Members() {
			rule, ok := stateBackendArgs(env)["service"]
			assert.Equal(t, slices.Contains(serviceEnvs, env), ok, env)
			assert.Equal(t, ok, rule.how == argOmit, env)
		}
	})
}

func Test_deploymentIdentityArgs(t *testing.T) {
	t.Parallel()

	for env, want := range map[string][]string{
		"log-archive": {"audit_evidence_sources"},
		"security":    {"log_archive_account_id", "ops_ledger_key_account_id", "ops_ledger_key_lookup", "organization_id"},
		"dev": {
			"image_registry_repositories", "log_archive_account_id", "ops_ledger_key_account_id", "ops_ledger_key_lookup", "service", "service_state_key_arn",
		},
	} {
		t.Run(env+" に固有の引数", func(t *testing.T) {
			t.Parallel()

			common := []string{
				"provision_service", "service_cost_tag_active", "project", "env", "github", "state_bucket_arn", "state_key_arn",
				"output_key_arn", // sample:line
				"plan_output_bucket_arn", "apply_output_bucket_arn", "break_glass_arns", "management_account_id",
			}
			assert.ElementsMatch(t, slices.Concat(common, want), slices.Collect(maps.Keys(deploymentIdentityArgs(env))))
		})
	}
}

func Test_readSource(t *testing.T) {
	t.Parallel()

	t.Run("HCL として読めなければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := readSource("module \"")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_rootSource_text(t *testing.T) {
	t.Parallel()

	t.Run("式の字面をそのまま返す", func(t *testing.T) {
		t.Parallel()

		r := source(t, "locals {\n  a = [1,  2]\n}\n")
		e, err := r.local("a")
		require.NoError(t, err)
		assert.Equal(t, "[1,  2]", r.text(e))
	})
}

func Test_rootSource_module(t *testing.T) {
	t.Parallel()

	t.Run("名前の呼び出しを返す", func(t *testing.T) {
		t.Parallel()

		got, err := source(t, moduleAdmin).module(stateBackend)
		require.NoError(t, err)
		assert.Equal(t, []string{stateBackend}, got.Labels)
	})

	for name, src := range map[string]string{
		"呼び出しが無い":     "",
		"2つ在る":        moduleAdmin + moduleAdmin,
		"source が違う":  strings.Replace(moduleAdmin, "usecases/state-backend", "usecases/x", 1),
		"source が無い":  strings.Replace(moduleAdmin, `  source = "../../../usecases/state-backend"`, "", 1),
		"入れ子のブロックが在る": strings.Replace(moduleAdmin, `state-backend"`+"\n", `state-backend"`+"\n  x {}\n", 1),
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := source(t, src).module(stateBackend)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_usecaseSource(t *testing.T) {
	t.Parallel()

	t.Run("module の名前を usecase のディレクトリにする", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "../../../usecases/state-backend", usecaseSource(stateBackend))
	})
}

func Test_rootSource_local(t *testing.T) {
	t.Parallel()

	for name, src := range map[string]string{"無い": "x {\n  a = 1\n}\n", "2つ在る": "locals {\n  a = 1\n}\nlocals {\n  a = 1\n}\n"} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := source(t, src).local("a")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_rootSource_constant(t *testing.T) {
	t.Parallel()

	r := source(t, "locals {\n  a = [\"x\"]\n  b = local.a\n  c = data.x.y.z\n}\nm {\n  one = local.a\n  two = local.b\n  three = local.c\n  four = local.none\n  five = \"v\"\n}\n")
	args := r.body.Blocks[1].Body.Attributes

	for arg, want := range map[string]string{"one": `["x"]`, "five": `"v"`} {
		t.Run(arg+" は定数の字面を返す", func(t *testing.T) {
			t.Parallel()

			got, err := r.constant(args[arg].Expr)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	for _, arg := range []string{"two", "three", "four"} {
		t.Run(arg+" は定数でないので errShape", func(t *testing.T) {
			t.Parallel()

			_, err := r.constant(args[arg].Expr)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_temporaryModule(t *testing.T) {
	t.Parallel()

	t.Run("env の provider を渡し、アドレスの - を _ にする", func(t *testing.T) {
		t.Parallel()

		got, err := temporaryModule(source(t, memberMain("log-archive")), source(t, moduleAdmin), stateBackend, "log-archive", stateBackendArgs("log-archive"))
		require.NoError(t, err)
		assert.Contains(t, got, "module \"state_backend_log_archive\" {\nsource = \"../../../usecases/state-backend\"\nproviders = {\naws = aws.log-archive\n}\n")
		assert.Contains(t, got, "plan = module.deployment_identity_log_archive.plan_role_arn\n")
	})

	t.Run("管理アカウントの呼び出しに、いまの値が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		admin := source(t, strings.Replace(moduleAdmin, `  github = { owner = "now" }`, "", 1))
		_, err := temporaryModule(source(t, memberMain("dev")), admin, deploymentIdentity, "dev", deploymentIdentityArgs("dev"))
		require.ErrorIs(t, err, errShape)
	})
}

func Test_sameArgs(t *testing.T) {
	t.Parallel()

	args := []*hclsyntax.Attribute{{Name: "source"}, {Name: "a"}}

	t.Run("source を除いて同じなら通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, sameArgs(args, map[string]argRule{"a": {}}, "m"))
	})

	for name, rules := range map[string]map[string]argRule{"知らない引数": {}, "消えた引数": {"a": {}, "b": {}}} {
		t.Run(name+"が在れば errShape", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, sameArgs(args, rules, "m"), errShape)
		})
	}
}

func Test_argText(t *testing.T) {
	t.Parallel()

	r := source(t, moduleAdmin)
	admin, err := r.module(deploymentIdentity)
	require.NoError(t, err)

	t.Run("env の名前と識別子を埋める", func(t *testing.T) {
		t.Parallel()

		got, err := argText(argRule{argWrite, `m_{n}["{e}"]`}, r, nil, r, admin, "log-archive")
		require.NoError(t, err)
		assert.Equal(t, `m_log_archive["log-archive"]`, got)
	})

	t.Run("書かない引数の字面は求められない", func(t *testing.T) {
		t.Parallel()

		_, err := argText(argRule{how: argOmit}, r, &hclsyntax.Attribute{Name: "a"}, r, admin, "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_identifier(t *testing.T) {
	t.Parallel()

	t.Run("- を _ にする", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "log_archive", identifier("log-archive"))
	})
}

func Test_temporaryLocals(t *testing.T) {
	t.Parallel()

	for _, env := range []string{"dev", "log-archive"} {
		t.Run(env+" の break-glass の role の一覧を作り、証跡の送り元は log-archive だけに足す", func(t *testing.T) {
			t.Parallel()

			got, err := temporaryLocals(source(t, memberMain(env)), env)
			require.NoError(t, err)

			r := source(t, got)
			_, err = r.local("member_break_glass_arns")
			require.NoError(t, err)
			assert.Equal(t, env == "log-archive", strings.Contains(got, "audit_evidence_sources ="))
		})
	}
}

func Test_auditSources(t *testing.T) {
	t.Parallel()

	t.Run("選び方は写し、ID の取り先だけを替える", func(t *testing.T) {
		t.Parallel()

		got, err := auditSources(source(t, moduleAudit))
		require.NoError(t, err)
		assert.Contains(t, got, "account_ids = merge(module.organization_baseline.account_ids, { admin = data.aws_caller_identity.current.account_id })\n")
		assert.Contains(t, got, "config_source_envs = [\"admin\", \"log-archive\"]\n")
		assert.NotContains(t, got, "aws_ssm_parameter")
	})

	for name, src := range map[string]string{
		"選び方の local が無い": strings.Replace(moduleAudit, "guardduty_retired_envs        =", "x =", 1),
		"写さないものを参照している":  strings.Replace(moduleAudit, `["admin", "log-archive"]`, "var.envs", 1),
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := auditSources(source(t, src))
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_onlyAudit(t *testing.T) {
	t.Parallel()

	for src, ok := range map[string]bool{
		`["a"]`: true, "local.account_ids": true, "local.config_source_envs": true,
		"local.other": false, "var.account_ids": false, "local": false,
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()

			err := onlyAudit(attribute(t, src), "x")
			if ok {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, errShape)
		})
	}
}
