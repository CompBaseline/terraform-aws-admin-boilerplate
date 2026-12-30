package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"
)

const (
	importLocals = `locals {
  accounts = merge(jsondecode(data.aws_ssm_parameter.account_ids.insecure_value), { admin = data.aws_organizations_organization.this.master_account_id })
  alarms   = length(toset([for e, id in local.accounts : id if !contains([], e)])) > 0
  repos    = []
  registry = length(local.repos) > 0
  roles    = { plan = "p", apply = "a" }
  output   = replace(module.state_backend.name, "-tfplan-", "-tfapply-")
  slr      = data.aws_partition.current.partition == "aws" ? { "${data.aws_caller_identity.current.account_id}:chatbot" = 0 } : {}
  looped   = local.looped
}
`

	importBlocks = `
import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket.this
  id       = local.output
}

import {
  for_each = { for k, v in local.roles : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_role.this[each.key]
  id       = each.value
}

import {
  for_each = { for k, v in local.slr : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.service_linked_roles.aws_iam_service_linked_role.chatbot[each.value]
  id       = each.key
}

import {
  for_each = var.import_bootstrap && local.alarms ? toset(["this"]) : toset([])
  to       = module.deployment_identity.aws_iam_policy.alarms[0]
  id       = "x"
}

import {
  for_each = var.import_bootstrap && local.registry ? toset(["this"]) : toset([])
  to       = module.deployment_identity.aws_iam_policy.registry[0]
  id       = "x"
}
`
)

func evaluator(t *testing.T, src string) *importEval {
	t.Helper()

	data, err := importData()
	require.NoError(t, err)

	return &importEval{src: source(t, src), data: data, locals: map[string]cty.Value{}}
}

func Test_importData(t *testing.T) {
	t.Parallel()

	t.Run("アカウントの ID の一覧は、env ごとに違う値を持つ", func(t *testing.T) {
		t.Parallel()

		v, err := importData()
		require.NoError(t, err)

		var ids map[string]string
		require.NoError(t, json.Unmarshal([]byte(v.GetAttr("aws_ssm_parameter").GetAttr("account_ids").GetAttr("insecure_value").AsString()), &ids))
		assert.Equal(t, "log-archive", ids["log-archive"])
		assert.Equal(t, "dev", ids["dev"])
		assert.NotContains(t, ids, "admin")
	})
}

func Test_expectedPlan(t *testing.T) {
	t.Parallel()

	t.Run("有効な import だけを、一時の module のアドレスにして並べる", func(t *testing.T) {
		t.Parallel()

		got, err := expectedPlan(importLocals+importBlocks, "log-archive")
		require.NoError(t, err)

		rows, ok := strings.CutPrefix(got, expectedHead)
		require.True(t, ok)
		assert.Equal(t, `add module.deployment_identity_log_archive.aws_iam_policy.alarms[0]
add module.deployment_identity_log_archive.module.github_oidc.aws_iam_role.this["apply"]
add module.deployment_identity_log_archive.module.github_oidc.aws_iam_role.this["plan"]
add module.deployment_identity_log_archive.module.service_linked_roles.aws_iam_service_linked_role.chatbot[0]
add module.state_backend_log_archive.module.s3.aws_s3_bucket.this
`, rows)
	})

	t.Run("拒む", func(t *testing.T) {
		t.Parallel()

		one := func(to string) string {
			return "import {\n  for_each = toset([\"this\"])\n  to = " + to + "\n  id = \"x\"\n}\n"
		}

		for name, src := range map[string]string{
			"import が無い":            importLocals,
			"HCL として読めない":           "import {",
			"取り込み先がほかの module":      one("module.other.aws_iam_role.this"),
			"同じ取り込み先が2つ在る":          one("module.state_backend.aws_s3_bucket.this") + one("module.state_backend.aws_s3_bucket.this"),
			"for_each を評価できない":      importLocals + strings.Replace(one("module.state_backend.aws_s3_bucket.this"), `toset(["this"])`, "local.none", 1),
			"取り込み先の添字が決まらない":        one("module.state_backend.aws_s3_bucket.this[local.none]"),
			"for_each が module の出力": strings.Replace(one("module.state_backend.aws_s3_bucket.this"), `toset(["this"])`, "module.state_backend.names", 1),
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := expectedPlan(src, "dev")
				require.ErrorIs(t, err, errShape)
			})
		}
	})
}

func Test_importEval_addresses(t *testing.T) {
	t.Parallel()

	t.Run("無効な import は、アドレスを持たない", func(t *testing.T) {
		t.Parallel()

		ev := evaluator(t, "import {\n  for_each = toset([])\n  to = module.a.b.c\n}\n")

		got, err := ev.addresses(ev.src.body.Blocks[0])
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("for_each と to のどちらかが無ければ拒む", func(t *testing.T) {
		t.Parallel()

		for _, body := range []string{"to = module.a.b.c", `for_each = toset(["this"])`} {
			ev := evaluator(t, "import {\n  "+body+"\n}\n")

			_, err := ev.addresses(ev.src.body.Blocks[0])
			require.ErrorIs(t, err, errShape)
		}
	})
}

func Test_importEval_address(t *testing.T) {
	t.Parallel()

	expr := func(t *testing.T, to string) (*importEval, hclsyntax.Expression) {
		t.Helper()

		ev := evaluator(t, "x = "+to+"\n")

		return ev, ev.src.body.Attributes["x"].Expr
	}

	for name, c := range map[string]struct {
		to   string
		want string
	}{
		"添字なし":       {"module.a.b.c", "module.a.b.c"},
		"数の添字":       {"module.a.b.c[0]", "module.a.b.c[0]"},
		"each.key":   {"module.a.b.c[each.key]", `module.a.b.c["k"]`},
		"each.value": {"module.a.b.c[each.value]", "module.a.b.c[3]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ev, to := expr(t, c.to)

			got, err := ev.address(to, cty.StringVal("k"), cty.NumberIntVal(3))
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, to := range map[string]string{
		"アドレスでない式":    `"module.a.b.c"`,
		"真偽の添字":       "module.a.b.c[each.key == \"k\"]",
		"読めない名前を使う添字": "module.a.b.c[local.x]",
	} {
		t.Run(name+"は拒む", func(t *testing.T) {
			t.Parallel()

			ev, e := expr(t, to)

			_, err := ev.address(e, cty.StringVal("k"), cty.NumberIntVal(3))
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_importEval_value(t *testing.T) {
	t.Parallel()

	t.Run("module の出力は未確定、取り込みの切り替えは有効", func(t *testing.T) {
		t.Parallel()

		ev := evaluator(t, "a = module.state_backend.name\nb = var.import_bootstrap\n")

		a, err := ev.value(ev.src.body.Attributes["a"].Expr)
		require.NoError(t, err)
		assert.False(t, a.IsKnown())

		b, err := ev.value(ev.src.body.Attributes["b"].Expr)
		require.NoError(t, err)
		assert.True(t, b.True())
	})

	t.Run("知らない関数と、与えていない data source は拒む", func(t *testing.T) {
		t.Parallel()

		for _, e := range []string{`upper("a")`, "data.aws_region.current.region"} {
			ev := evaluator(t, "a = "+e+"\n")

			_, err := ev.value(ev.src.body.Attributes["a"].Expr)
			require.ErrorIs(t, err, errShape)
		}
	})
}

func Test_importEval_local(t *testing.T) {
	t.Parallel()

	t.Run("local を通して評価する", func(t *testing.T) {
		t.Parallel()

		v, err := evaluator(t, importLocals).local("alarms")
		require.NoError(t, err)
		assert.True(t, v.True())
	})

	t.Run("自分を読む定義と、無い名前は拒む", func(t *testing.T) {
		t.Parallel()

		for _, n := range []string{"looped", "none"} {
			_, err := evaluator(t, importLocals).local(n)
			require.ErrorIs(t, err, errShape)
		}
	})
}

func Test_addPlanInstances(t *testing.T) {
	t.Parallel()

	const decl = `{
  "policy_plan": {
    "state_backend": {
      "instances": {
        "state-backend": [
          { "name": "dev" }
        ]
      }
    }
  }
}
`

	t.Run("本物の plan の行にだけ creating を付け、元の字面を変えない", func(t *testing.T) {
		t.Parallel()

		got, err := addPlanInstances(decl, "log-archive")
		require.NoError(t, err)

		assert.Equal(t, strings.Replace(decl, `        "state-backend"`, `        "admin-identity": [
          {
            "name": "log-archive",
            "env": "log-archive",
            "state_backend": "module.state_backend_log_archive.",
            "deployment_identity": "module.deployment_identity_log_archive.",
            "creating": {
              "reason": "`+creatingReason+`"
            }
          }
        ],
        "env-admin-identity": [
          {
            "name": "log-archive",
            "env": "log-archive",
            "state_backend": "module.state_backend_log_archive.",
            "deployment_identity": "module.deployment_identity_log_archive."
          }
        ],
        "state-backend"`, 1), got)
	})

	t.Run("ほかの root の行が残っていれば拒む", func(t *testing.T) {
		t.Parallel()

		for _, rows := range []string{`{}`, `{"admin-identity": [{}], "state-backend": [{}]}`, `{"other": [{}]}`} {
			_, err := addPlanInstances(`{"policy_plan": {"state_backend": {"instances": `+rows+`}}}`, "dev")
			require.ErrorIs(t, err, errShape)
		}
	})
}
