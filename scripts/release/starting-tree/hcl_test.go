package main

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"
)

func Test_block_String(t *testing.T) {
	t.Parallel()

	t.Run("種類とラベルか属性か target を出す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "data a.b", block{kind: "data", labels: []string{"a", "b"}}.String())
		assert.Equal(t, "locals  x,y", block{kind: "locals", attrs: []string{"x", "y"}}.String())
	})
}

func Test_editAdmin(t *testing.T) {
	t.Parallel()

	t.Run("account-baseline のブロックと専用のテストを外し、ほかは残す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, editAdmin(tr))
		assert.Equal(t, "provider \"aws\" {\n\tregion = \"ap-northeast-1\"\n}\n\nresource \"aws_sns_topic\" \"keep\" {}\n", tr.edits[adminMain])
		assert.Equal(t, "output \"keep\" {\n  value = 1\n}\n", tr.edits[adminOutputs])
		assert.Equal(t, "mock_provider \"aws\" {}\n\nrun \"keep\" {\n\tcommand = plan\n}\n", tr.edits[adminTestFile])
		assert.True(t, tr.removed[baselineTest])
	})

	t.Run("残るテストが0件なら errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		delete(files, adminTestFile)
		require.ErrorIs(t, editAdmin(opened(t, files)), errShape)
	})

	t.Run("override を持たないテストが在れば errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files[adminTests+"other.tftest.hcl"] = "run \"x\" {}\n"
		require.ErrorIs(t, editAdmin(opened(t, files)), errShape)
	})

	t.Run("消す専用のテストが無ければ errShape", func(t *testing.T) {
		t.Parallel()
		files := completeFiles()
		delete(files, baselineTest)
		require.ErrorIs(t, editAdmin(opened(t, files)), errShape)
	})
}

func Test_parseHCL(t *testing.T) {
	t.Parallel()

	t.Run("読めなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := parseHCL("a {")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_dropBlocks(t *testing.T) {
	t.Parallel()

	a := []block{{kind: "data", labels: []string{"x", "a"}}}

	t.Run("すぐ上に続くコメントを一緒に外し、空行を挟んだコメントは残す", func(t *testing.T) {
		t.Parallel()
		got, err := dropBlocks("# 全体の説明\n\n# a の説明\n# 続き\ndata \"x\" \"a\" {}\n\ndata \"x\" \"b\" {}\n", a)
		require.NoError(t, err)
		assert.Equal(t, "# 全体の説明\n\ndata \"x\" \"b\" {}\n", got)
	})

	for name, src := range map[string]string{
		"0個":        "data \"x\" \"b\" {}\n",
		"2個":        "data \"x\" \"a\" {}\ndata \"x\" \"a\" {}\n",
		"種類だけが違うもの": "resource \"x\" \"a\" {}\n",
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := dropBlocks(src, a)
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("HCL でなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := dropBlocks("data \"x\" \"a\" {", a)
		require.ErrorIs(t, err, errShape)
	})

	t.Run("末尾に改行の無い最後のブロックも外す", func(t *testing.T) {
		t.Parallel()
		got, err := dropBlocks("data \"x\" \"b\" {}\ndata \"x\" \"a\" {}", a)
		require.NoError(t, err)
		assert.Equal(t, "data \"x\" \"b\" {}\n", got)
	})
}

func Test_block_matches(t *testing.T) {
	t.Parallel()

	first := func(t *testing.T, src string) *hclsyntax.Block {
		t.Helper()
		body, err := parseHCL(src)
		require.NoError(t, err)

		return body.Blocks[0]
	}

	t.Run("locals は属性の集合が同じときだけ当たる", func(t *testing.T) {
		t.Parallel()
		b := block{kind: "locals", attrs: []string{"a", "b"}}
		assert.True(t, b.matches("", first(t, "locals {\n  b = 1\n  a = 1\n}\n")))
		assert.False(t, b.matches("", first(t, "locals {\n  a = 1\n}\n")))
		assert.False(t, b.matches("", first(t, "locals {\n  a = 1\n  b = 1\n  c = 1\n}\n")))
	})

	t.Run("provider は alias が同じときだけ当たる", func(t *testing.T) {
		t.Parallel()
		b := block{kind: "provider", labels: []string{"aws"}, alias: "dev"}
		for src, want := range map[string]bool{
			"provider \"aws\" {\n  alias = \"dev\"\n}\n":   true,
			"provider \"aws\" {\n  alias = \"stg\"\n}\n":   false,
			"provider \"aws\" {\n  alias = local.dev\n}\n": false,
			"provider \"aws\" {}\n":                        false,
		} {
			assert.Equal(t, want, b.matches(src, first(t, src)), src)
		}
	})

	t.Run("removed は from が同じときだけ当たる", func(t *testing.T) {
		t.Parallel()
		b := block{kind: "removed", target: "module.a"}
		for src, want := range map[string]bool{
			"removed {\n  from = module.a\n}\n":   true,
			"removed {\n  from = module.ab\n}\n":  false,
			"removed {\n  target = module.a\n}\n": false,
		} {
			assert.Equal(t, want, b.matches(src, first(t, src)), src)
		}
	})

	t.Run("override は target が同じときだけ当たる", func(t *testing.T) {
		t.Parallel()
		b := block{kind: "override_module", target: "module.a"}
		for src, want := range map[string]bool{
			"override_module {\n  target = module.a\n}\n":  true,
			"override_module {\n  target = module.ab\n}\n": false,
			"override_module {}\n":                         false,
		} {
			assert.Equal(t, want, b.matches(src, first(t, src)), src)
		}
	})

	t.Run("locals は、数が同じでも名前が違えば当たらない", func(t *testing.T) {
		t.Parallel()
		b := block{kind: "locals", attrs: []string{"a", "b"}}
		src := "locals {\n  a = 1\n  c = 1\n}\n"
		assert.False(t, b.matches(src, first(t, src)))
	})
}

func Test_setLocal(t *testing.T) {
	t.Parallel()

	const src = "locals {\n  a                     = true\n  ops_ledger_key_lookup = true # 注\n}\n"

	t.Run("値だけを false に替える", func(t *testing.T) {
		t.Parallel()
		got, err := setLocal(src, ledgerLookupName, cty.True, "false")
		require.NoError(t, err)
		assert.Equal(t, strings.Replace(src, "lookup = true", "lookup = false", 1), got)
	})

	for name, s := range map[string]string{
		"既に false": strings.Replace(src, "lookup = true", "lookup = false", 1),
		"式":        strings.Replace(src, "lookup = true", "lookup = var.x", 1),
		"無い":       "locals {}\n",
		"2つ在る":     src + src,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := setLocal(s, ledgerLookupName, cty.True, "false")
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("null の値を、字面に替える", func(t *testing.T) {
		t.Parallel()
		got, err := setLocal("locals {\n  a = null\n}\n", "a", cty.NullVal(cty.DynamicPseudoType), `"x"`)
		require.NoError(t, err)
		assert.Equal(t, "locals {\n  a = \"x\"\n}\n", got)
	})

	t.Run("HCL でなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := setLocal("locals {", ledgerLookupName, cty.True, "false")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("locals の外の同じ名前は替えない", func(t *testing.T) {
		t.Parallel()
		other := "module \"m\" {\n  ops_ledger_key_lookup = true\n}\n"
		got, err := setLocal(other+src, ledgerLookupName, cty.True, "false")
		require.NoError(t, err)
		assert.Equal(t, other+strings.Replace(src, "lookup = true", "lookup = false", 1), got)
	})
}

func Test_onlyBlock(t *testing.T) {
	t.Parallel()

	const src = "output \"a\" {}\noutput \"b\" {}\noutput \"b\" {}\n"

	body, err := parseHCL(src)
	require.NoError(t, err)

	got, err := onlyBlock(src, body, block{kind: "output", labels: []string{"a"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, got.Labels)

	for name, label := range map[string]string{"無ければ拒む": "c", "2つ在れば拒む": "b"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := onlyBlock(src, body, block{kind: "output", labels: []string{label}})
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_editLedgerLookup(t *testing.T) {
	t.Parallel()

	t.Run("残る env の identity root の値を false にし、台帳を置く env と、外す env は触らない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, editLedgerLookup(tr, []string{"admin", "log-archive", "dev"}, false))
		assert.ElementsMatch(t, []string{adminIdentity, "env/dev/identity/main.tf"}, slices.Collect(maps.Keys(tr.edits)))
		assert.Contains(t, tr.edits[adminIdentity], "ops_ledger_key_lookup = false")
		assert.Contains(t, tr.edits["env/dev/identity/main.tf"], "ops_ledger_key_lookup = false")

		require.NoError(t, editLedgerLookup(tr, []string{"admin", "dev"}, true))
		assert.Equal(t, completeFiles()[adminIdentity], tr.edits[adminIdentity], "逆に替えると、元の字面に戻る")
	})

	t.Run("値を持たない root が在れば errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files["env/dev/identity/main.tf"] = "# root\n"
		require.ErrorIs(t, editLedgerLookup(opened(t, files), []string{"admin", "dev"}, false), errShape)
	})
}
