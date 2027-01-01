package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_blocks(t *testing.T) {
	t.Parallel()

	t.Run("名前と、注釈を除かない字面を返す", func(t *testing.T) {
		t.Parallel()
		got, err := blocks("# 上\nrun \"a\" {\n  # 中\n}\n")
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "run.a", got[0].name)
		assert.Equal(t, "run \"a\" {\n  # 中\n}", got[0].text)
	})

	for name, src := range map[string]string{"壊れていれば": "a {", "直下に属性が在れば": "a = 1\n"} {
		t.Run(name+" errHCL", func(t *testing.T) {
			t.Parallel()
			_, err := blocks(src)
			require.ErrorIs(t, err, errHCL)
		})
	}
}

func Test_blockName(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		"data \"a\" \"b\" {}\n":                     "data.a.b",
		"locals {\n  b = 1\n  a = 1\n}\n":           "locals(a,b)",
		"override_data {\n  target = data.a.b\n}\n": "override_data(data.a.b)",
		"override_data {}\n":                        "override_data",
	} {
		t.Run("名前は "+want, func(t *testing.T) {
			t.Parallel()
			got, err := blocks(src)
			require.NoError(t, err)
			assert.Equal(t, want, got[0].name)
		})
	}
}

func Test_usecaseCalls(t *testing.T) {
	t.Parallel()

	t.Run("usecases を指す module だけ", func(t *testing.T) {
		t.Parallel()
		got, err := usecaseCalls("module \"a\" {\n  source = \"../../usecases/x\"\n}\nmodule \"b\" {\n  source = \"./y\"\n}\nresource \"r\" \"s\" {\n  source = \"/usecases/z\"\n}\n")
		require.NoError(t, err)
		assert.Equal(t, []string{"x"}, got)
	})

	for name, v := range map[string]string{"変数": "var.x", "数": "1", "null": "null"} {
		t.Run("source が"+name+"なら errHCL", func(t *testing.T) {
			t.Parallel()
			_, err := usecaseCalls("module \"a\" {\n  source = " + v + "\n}\n")
			require.ErrorIs(t, err, errHCL)
		})
	}

	t.Run("source の無い module は飛ばす", func(t *testing.T) {
		t.Parallel()
		got, err := usecaseCalls("module \"a\" {}\nmodule \"b\" {\n  source = \"../usecases/x\"\n}\n")
		require.NoError(t, err)
		assert.Equal(t, []string{"x"}, got)
	})
}

func Test_localValue(t *testing.T) {
	t.Parallel()

	t.Run("ちょうど1つのときだけ字面を返す", func(t *testing.T) {
		t.Parallel()
		got, err := localValue("locals {\n  a = !true\n}\n", "a")
		require.NoError(t, err)
		assert.Equal(t, "!true", got)
	})

	for name, src := range map[string]string{"無い": "locals {}\n", "2つ在る": "locals {\n  a = 1\n}\nlocals {\n  a = 1\n}\n", "HCL でない": "x {"} {
		t.Run(name+"なら errHCL", func(t *testing.T) {
			t.Parallel()
			_, err := localValue(src, "a")
			require.ErrorIs(t, err, errHCL)
		})
	}

	t.Run("locals の外の同じ名前は数えない", func(t *testing.T) {
		t.Parallel()
		got, err := localValue("locals {\n  a = false\n}\noutput \"x\" {\n  a = true\n}\n", "a")
		require.NoError(t, err)
		assert.Equal(t, "false", got)
	})
}
