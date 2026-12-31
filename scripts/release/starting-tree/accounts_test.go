package main

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"
)

const devAccount = "arn:aws:organizations::123456789012:account/o-exampleorg/111111111111"

func Test_mockIDs(t *testing.T) {
	t.Parallel()

	t.Run("別名の無い mock の管理アカウントの ID と、run が env に与える ID と ARN を返す", func(t *testing.T) {
		t.Parallel()

		other := "# master_account_id = \"888888888888\"\nmock_provider \"aws\" {\n  alias = \"x\"\n  mock_resource \"aws_organizations_organization\" {\n    defaults = { master_account_id = \"999999999999\" }\n  }\n}\n"
		got, err := mockIDs(other+adminTest, "log-archive")
		require.NoError(t, err)
		assert.Equal(t, mockAccounts{
			management: "123456789012", member: "444444444444", memberARN: "arn:aws:organizations::123456789012:account/o-exampleorg/444444444444",
		}, got)
	})

	row := `values = { id = "111111111111", arn = "` + devAccount + `" }`

	for name, src := range map[string]string{
		"管理アカウントの ID が無い":   strings.Replace(adminTest, "master_account_id", "other", 1),
		"HCL を読めない":         adminTest + "run \"",
		"run が無い":           strings.Replace(adminTest, `run "admin_identity_center"`, `run "other"`, 1),
		"env の差し替えが無い":      strings.Replace(adminTest, `this["dev"]`, `this["stg"]`, 1),
		"env の差し替えが2つ在る":    strings.Replace(adminTest, `this["log-archive"]`, `this["dev"]`, 1),
		"ID が無い":            strings.Replace(adminTest, row, `values = { arn = "`+devAccount+`" }`, 1),
		"ARN が無い":           strings.Replace(adminTest, row, `values = { id = "111111111111" }`, 1),
		"ID と ARN が違う":      strings.Replace(adminTest, row, strings.Replace(row, `id = "111111111111"`, `id = "222222222222"`, 1), 1),
		"ARN がアカウントの形でない":   strings.Replace(adminTest, row, strings.Replace(row, ":account/", ":other/", 1), 1),
		"ID が管理アカウントと同じ":    strings.Replace(adminTest, row, strings.ReplaceAll(row, "111111111111", "123456789012"), 1),
		"values が無い":        strings.Replace(adminTest, row, "", 1),
		"values を定数として読めない": strings.Replace(adminTest, row, "values = local.x", 1),
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			require.NotEqual(t, adminTest, src)

			_, err := mockIDs(src, "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_defaultIDs(t *testing.T) {
	t.Parallel()

	t.Run("run の差し替えでなく、別名の無い mock の既定の ID と ARN を返す", func(t *testing.T) {
		t.Parallel()

		other := "mock_provider \"aws\" {\n  alias = \"x\"\n  mock_resource \"aws_organizations_account\" {\n    defaults = { id = \"999999999999\" }\n  }\n}\n"
		got, err := defaultIDs(other + policyInputTest())
		require.NoError(t, err)
		assert.Equal(t, mockAccounts{management: "123456789012", member: inputAccount, memberARN: inputARN}, got)
	})

	input, row := policyInputTest(), `defaults = { id = "`+inputAccount+`", arn = "`+inputARN+`" }`

	for name, src := range map[string]string{
		"HCL を読めない":       input + "run \"",
		"管理アカウントの ID が無い": strings.Replace(input, "master_account_id", "other", 1),
		"アカウントの mock が無い": strings.Replace(input, `mock_resource "aws_organizations_account"`, `mock_resource "other"`, 1),
		"ID が無い":          strings.Replace(input, row, `defaults = { arn = "`+inputARN+`" }`, 1),
		"ID が管理アカウントと同じ":  strings.Replace(input, row, strings.ReplaceAll(row, inputAccount, "123456789012"), 1),
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			require.NotEqual(t, input, src)

			_, err := defaultIDs(src)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_memberPair(t *testing.T) {
	t.Parallel()

	block := func(id string) *hclsyntax.Block {
		return source(t, "x {\n  values = { id = \""+id+"\", arn = \""+devAccount+"\" }\n}\n").body.Blocks[0]
	}

	t.Run("ID と ARN の組を返す", func(t *testing.T) {
		t.Parallel()

		got, err := memberPair(block("111111111111"), "values", "123456789012", "x")
		require.NoError(t, err)
		assert.Equal(t, mockAccounts{management: "123456789012", member: "111111111111", memberARN: devAccount}, got)
	})

	t.Run("ID と ARN が違えば、名指して errShape", func(t *testing.T) {
		t.Parallel()

		_, err := memberPair(block("222222222222"), "values", "123456789012", "名前")
		require.ErrorIs(t, err, errShape)
		assert.ErrorContains(t, err, "名前")
	})
}

func Test_defaultResource(t *testing.T) {
	t.Parallel()

	t.Run("別名の無い mock の、その種類の1つを返す", func(t *testing.T) {
		t.Parallel()

		got, err := defaultResource(source(t, adminTest).body.Blocks, "aws_organizations_account")
		require.NoError(t, err)
		assert.Equal(t, []string{"aws_organizations_account"}, got.Labels)
	})

	t.Run("その種類が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := defaultResource(source(t, adminTest).body.Blocks, "other")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_memberAccount(t *testing.T) {
	t.Parallel()

	t.Run("env を鍵にしたアドレスを返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, `module.organization_baseline.module.organization.aws_organizations_account.this["log-archive"]`, memberAccount("log-archive"))
	})
}

func Test_one(t *testing.T) {
	t.Parallel()

	isRun := func(b *hclsyntax.Block) bool { return b.Type == "run" }

	t.Run("当たる1つを返す", func(t *testing.T) {
		t.Parallel()

		got, err := one(source(t, "locals {}\nrun \"a\" {}\n").body.Blocks, "x", isRun)
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, got.Labels)
	})

	for name, src := range map[string]string{"無い": "locals {}\n", "2つ在る": "run \"a\" {}\nrun \"b\" {}\n"} {
		t.Run(name+"なら、名指して errShape", func(t *testing.T) {
			t.Parallel()

			_, err := one(source(t, src).body.Blocks, "探すもの", isRun)
			require.ErrorIs(t, err, errShape)
			require.ErrorContains(t, err, "探すもの")
		})
	}
}

func Test_managementID(t *testing.T) {
	t.Parallel()

	organization := func(id string) string {
		return "  mock_resource \"aws_organizations_organization\" {\n    defaults = { master_account_id = \"" + id + "\" }\n  }\n"
	}
	provider := func(body string) string { return "mock_provider \"aws\" {\n" + body + "}\n" }
	other := provider("  alias = \"x\"\n" + organization("999999999999"))

	t.Run("コメントと別名の provider の ID は読まない", func(t *testing.T) {
		t.Parallel()

		got, err := managementID(source(t, "# master_account_id = \"888888888888\"\n"+other+provider(organization("123456789012"))).body.Blocks)
		require.NoError(t, err)
		assert.Equal(t, "123456789012", got)
	})

	for name, src := range map[string]string{
		"別名の無い provider が無い": other,
		"組織の mock が無い":       provider(""),
		"組織の mock が2つ在る":     provider(organization("123456789012") + organization("123456789012")),
		"ID の形でない":           provider(organization("1234")),
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := managementID(source(t, src).body.Blocks)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_constant(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ values, want string }{
		"文字列を読む":        {`values = { id = "a", arn = "b" }`, "a"},
		"無い鍵は空":         {`values = { arn = "b" }`, ""},
		"文字列でない値は空":     {`values = { id = 1 }`, ""},
		"null は空":       {`values = { id = null }`, ""},
		"object でなければ空": {`values = "a"`, ""},
		"定数として読めなければ空":  {`values = { id = local.x }`, ""},
		"属性が無ければ空":      {``, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, constant(source(t, "override_resource {\n"+c.values+"\n}\n").body.Blocks[0], "values", "id"))
		})
	}
}

func Test_openMockedOutput(t *testing.T) {
	t.Parallel()

	const empty = "bootstrapping_account_ids = {}"

	t.Run("空の一覧だけを、env とその ID に替える", func(t *testing.T) {
		t.Parallel()

		got, err := openMockedOutput(adminTest, "log-archive")
		require.NoError(t, err)
		assert.Equal(t, strings.Replace(adminTest, empty, `bootstrapping_account_ids = { "log-archive" = "444444444444" }`, 1), got)
	})

	for name, src := range map[string]string{
		"env の ID を読めない": strings.Replace(adminTest, `this["dev"]`, `this["stg"]`, 1),
		"run が無い":        strings.Replace(adminTest, `run "without_identity_center"`, `run "other"`, 1),
		"差し替えの先が違う":      strings.Replace(adminTest, "target = module.organization_baseline\n", "target = module.other\n", 1),
		"出力が無い":          strings.Replace(adminTest, empty, "", 1),
		"既に入っている":        strings.Replace(adminTest, empty, `bootstrapping_account_ids = { stg = "1" }`, 1),
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			require.NotEqual(t, adminTest, src)

			_, err := openMockedOutput(src, "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_closeMockedOutput(t *testing.T) {
	t.Parallel()

	t.Run("入れた env のアカウントを外し、元の字面に戻す", func(t *testing.T) {
		t.Parallel()

		src, err := openMockedOutput(adminTest, "log-archive")
		require.NoError(t, err)
		got, err := closeMockedOutput(src, "log-archive")
		require.NoError(t, err)
		assert.Equal(t, adminTest, got)
	})

	t.Run("既に空か、別の env が入っていれば errShape", func(t *testing.T) {
		t.Parallel()

		_, err := closeMockedOutput(adminTest, "dev")
		require.ErrorIs(t, err, errShape)

		src, err := openMockedOutput(adminTest, "log-archive")
		require.NoError(t, err)
		_, err = closeMockedOutput(src, "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_swapMockedOutput(t *testing.T) {
	t.Parallel()

	t.Run("env のアカウントの ID を forms に渡し、from と同じ値だけを替える", func(t *testing.T) {
		t.Parallel()

		got, err := swapMockedOutput(adminTest, "log-archive", func(id string) (cty.Value, string) { return cty.EmptyObjectVal, "x" + id })
		require.NoError(t, err)
		assert.Contains(t, got, bootstrappingOutput+" = x444444444444")

		_, err = swapMockedOutput(adminTest, "log-archive", func(string) (cty.Value, string) { return cty.True, "x" })
		require.ErrorIs(t, err, errShape)
	})
}

func Test_rootSource_output(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, outputs string) (string, error) {
		t.Helper()

		r := source(t, "override_module {\n"+outputs+"\n}\n")

		e, err := r.output(r.body.Blocks[0], "x")
		if err != nil {
			return "", err
		}

		return r.text(e), nil
	}

	t.Run("名前の値の式を返す", func(t *testing.T) {
		t.Parallel()

		got, err := read(t, "outputs = {\n  y = 1\n  x = { a = 2 }\n}")
		require.NoError(t, err)
		assert.Equal(t, "{ a = 2 }", got)
	})

	for name, outputs := range map[string]string{"outputs が無い": "", "object でない": "outputs = local.x", "鍵が無い": "outputs = {}", "鍵が2つ在る": "outputs = {\n  x = 1\n  x = 2\n}"} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := read(t, outputs)
			require.ErrorIs(t, err, errShape)
		})
	}
}
