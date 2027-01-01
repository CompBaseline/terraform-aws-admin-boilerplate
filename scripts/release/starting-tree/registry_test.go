package main

import (
	"go/ast"
	"go/parser"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_editRegistry(t *testing.T) {
	t.Parallel()

	t.Run("運用の変更の3種別の値だけを替える", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, editRegistry(tr, deniedAlways, deniedLater))
		assert.Equal(t, strings.ReplaceAll(completeFiles()[registryFile], deniedAlways, deniedLater), tr.edits[registryFile])

		require.NoError(t, editRegistry(tr, deniedLater, deniedAlways))
		assert.Equal(t, completeFiles()[registryFile], tr.edits[registryFile], "逆に替えると、元の字面に戻る")
	})

	for name, change := range map[string]func(string) string{
		"種別が増えた": func(s string) string {
			return strings.Replace(s, `{Name: Plan, EnvRole: "x"}`, `{Name: Plan, AssumeDeniedFrom: DeniedAlways}`, 1)
		},
		"種別が減った":      func(s string) string { return strings.Replace(s, deniedAlways, deniedLater, 1) },
		"全部が先に替わっている": func(s string) string { return strings.ReplaceAll(s, deniedAlways, deniedLater) },
		"Go でない":      func(string) string { return "x" },
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			files := completeFiles()
			files[registryFile] = change(files[registryFile])
			require.ErrorIs(t, editRegistry(opened(t, files), deniedAlways, deniedLater), errShape)
		})
	}

	t.Run("件数が同じでも種別が違えば errShape", func(t *testing.T) {
		t.Parallel()
		files := completeFiles()
		files[registryFile] = strings.Replace(files[registryFile], "Name: OpsVerify", "Name: Plan", 1)
		require.NotEqual(t, completeFiles()[registryFile], files[registryFile])
		require.ErrorIs(t, editRegistry(opened(t, files), deniedAlways, deniedLater), errShape)
	})

	t.Run("文字列を key に持つほかの map は触らない", func(t *testing.T) {
		t.Parallel()
		const other = "\nvar other = map[string]string{\"x\": \"y\"}\n"

		files := completeFiles()
		files[registryFile] += other
		tr := opened(t, files)
		require.NoError(t, editRegistry(tr, deniedAlways, deniedLater))
		assert.Contains(t, tr.edits[registryFile], other)
	})
}

func Test_deniedFrom(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src, name string
		denied    bool
	}{
		"常に拒否を確かめる種別":            {`Kind{Name: OpsPlan, AssumeDeniedFrom: DeniedAlways}`, "OpsPlan", true},
		"後から確かめる種別":              {`Kind{Name: OpsPlan, AssumeDeniedFrom: DeniedAfterStage2}`, "OpsPlan", false},
		"拒否を持たない種別":              {`Kind{Name: Plan, EnvRole: "x"}`, "Plan", false},
		"後の値が読めない式なら、常に拒否とは読まない": {`Kind{Name: OpsPlan, AssumeDeniedFrom: DeniedAlways, AssumeDeniedFrom: (DeniedAfterStage2)}`, "OpsPlan", false},
		"key の無い要素は読まない":         {`Kind{DeniedAlways}`, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			e, err := parser.ParseExpr(c.src)
			require.NoError(t, err)

			lit, ok := e.(*ast.CompositeLit)
			require.True(t, ok)

			got, pos := deniedFrom(lit, deniedAlways)
			assert.Equal(t, c.name, got)
			assert.Equal(t, c.denied, pos.IsValid())
		})
	}
}
