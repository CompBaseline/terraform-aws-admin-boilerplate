package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_retiringKeyLocals(t *testing.T) {
	t.Parallel()

	t.Run("鍵の ARN を、その env の一時の module の出力から組む", func(t *testing.T) {
		t.Parallel()

		got, err := retiringKeyLocals(source(t, memberMain("log-archive")), "log-archive")
		require.NoError(t, err)
		assert.Contains(t, got, "member_retiring_output_key_id = \"key-log-archive\"\n")
		assert.Contains(t, got, `member_retiring_output_key_arn = "${split("key/", module.state_backend_log_archive.state_key_arn)[0]}key/${local.member_retiring_output_key_id}"`)
	})

	for name, c := range map[string]struct{ from, to string }{
		"鍵の ID が定数でない": {`"key-dev"`, "data.x.y.z"},
		"鍵の式が違う":       {"split(", "join("},
		"鍵の ID が無い":    {"retiring_output_key_id =", "other ="},
		"鍵の ARN が無い":   {"retiring_output_key_arn =", "other ="},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			src := memberMain("dev")
			broken := strings.Replace(src, c.from, c.to, 1)
			require.NotEqual(t, src, broken)

			_, err := retiringKeyLocals(source(t, broken), "dev")
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("生成器の出力に入り、一時の deployment-identity が読む", func(t *testing.T) {
		t.Parallel()

		got, err := addTemporaryModules(moduleAdmin, memberMain("dev"), "dev")
		require.NoError(t, err)

		r := source(t, got)
		for _, name := range []string{"member_" + retiringKeyID, "member_" + retiringKeyARN} {
			_, err := r.local(name)
			require.NoError(t, err)
		}

		call, err := one(r.body.Blocks, "一時の deployment-identity", func(b *hclsyntax.Block) bool {
			return b.Type == "module" && slices.Equal(b.Labels, []string{deploymentIdentity + "_dev"})
		})
		require.NoError(t, err)
		require.Contains(t, call.Body.Attributes, "output_key_arn")
		assert.Equal(t, "local.member_"+retiringKeyARN, r.text(call.Body.Attributes["output_key_arn"].Expr))
	})
}

func Test_warnRetiringKey(t *testing.T) {
	t.Parallel()

	t.Run("当てられない理由と、始める木を出す", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		warnRetiringKey(&out)
		assert.Contains(t, out.String(), "output_key_arn")
		assert.Contains(t, out.String(), "サンプルを外した木")
	})
}
