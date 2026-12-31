package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_vaultFile(t *testing.T) {
	t.Parallel()

	files := realTree(t)
	if ledger, _ := ledgerOf(files, true); ledger == ledgerUnplaced || files[vaultMain] == "" {
		t.Skip("log-archive の監査の配線がそろっていない木")
	}

	for file, heads := range vaultWithheld {
		got, err := vaultFile(files[file], heads)
		require.NoError(t, err, file)
		assert.NotContains(t, got, "ops_ledger", file)

		_, err = blocks(got)
		require.NoError(t, err, file)

		for _, head := range heads {
			assert.NotContains(t, got, head, file)
		}
	}

	_, err := vaultFile("a\na\n", []string{"a\n"})
	require.ErrorIs(t, err, errHCL)
	_, err = vaultFile("a\n", []string{"b\n"})
	require.ErrorIs(t, err, errHCL)
}

func Test_vaultFindings(t *testing.T) {
	t.Parallel()

	const src = "a = 1\nb {\n  c = 1\n}\n"

	assert.Empty(t, vaultFindings("f", src, "# 注\na = 1\n", []string{"b {\n"}))
	assert.Len(t, vaultFindings("f", src, src, []string{"b {\n"}), 1)
	assert.Len(t, vaultFindings("f", src, src, []string{"x"}), 1)
}

func Test_chunkEnd(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		"a = 1\nb\n": "a = 1\n", "  a {\n    b {\n    }\n  }\n  c\n": "  a {\n    b {\n    }\n  }\n", "a {\n": "a {\n", "a": "a",
	} {
		assert.Equal(t, want, src[:chunkEnd(src)])
	}
}

func Test_withoutComments(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "a # x\nb\n", withoutComments("# y\na # x\n  # z\nb\n"))
}

func Test_vaultDecl(t *testing.T) {
	t.Parallel()

	src := encode(t, map[string]any{"policy_plan": sampleAudit(map[string]any{})})
	got, err := vaultDecl(src)
	require.NoError(t, err)

	want := auditTreeAt(t, auditVault, ledgerUnplaced, members...)

	var plan map[string]map[string]any
	require.NoError(t, json.Unmarshal([]byte(got), &plan))
	assert.Equal(t, map[string]any{"root": "env-log-archive", "unplaced": true}, plan["policy_plan"]["ops_ledger"])

	delete(plan["policy_plan"], "ops_ledger")

	var wantPlan map[string]map[string]any
	require.NoError(t, json.Unmarshal([]byte(want[policyDeclFile]), &wantPlan))
	delete(wantPlan["policy_plan"], "ops_ledger")
	assert.Equal(t, wantPlan, plan)

	for _, bad := range []string{"{", `{"policy_plan": {}}`} {
		_, err := vaultDecl(bad)
		require.Error(t, err)
	}
}
