package main

import (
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
		require.NoError(t, editRegistry(tr))
		assert.Equal(t, strings.ReplaceAll(completeFiles()[registryFile], deniedAlways, deniedLater), tr.edits[registryFile])
	})

	for name, change := range map[string]func(string) string{
		"種別が増えた": func(s string) string {
			return strings.Replace(s, `{Name: Plan, EnvRole: "x"}`, `{Name: Plan, AssumeDeniedFrom: DeniedAlways}`, 1)
		},
		"種別が減った": func(s string) string { return strings.Replace(s, deniedAlways, deniedLater, 1) },
		"Go でない": func(string) string { return "x" },
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			files := completeFiles()
			files[registryFile] = change(files[registryFile])
			require.ErrorIs(t, editRegistry(opened(t, files)), errShape)
		})
	}

	t.Run("件数が同じでも種別が違えば errShape", func(t *testing.T) {
		t.Parallel()
		files := completeFiles()
		files[registryFile] = strings.Replace(files[registryFile], "Name: OpsVerify", "Name: Plan", 1)
		require.NotEqual(t, completeFiles()[registryFile], files[registryFile])
		require.ErrorIs(t, editRegistry(opened(t, files)), errShape)
	})

	t.Run("文字列を key に持つほかの map は触らない", func(t *testing.T) {
		t.Parallel()
		const other = "\nvar other = map[string]string{\"x\": \"y\"}\n"

		files := completeFiles()
		files[registryFile] += other
		tr := opened(t, files)
		require.NoError(t, editRegistry(tr))
		assert.Contains(t, tr.edits[registryFile], other)
	})
}
