package main

import (
	_ "embed"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//go:embed testdata/release-checks.txt
var releaseChecks string

func Test_excludeUsecase(t *testing.T) {
	t.Parallel()

	got, err := excludeUsecase(releaseChecks, "ops-ledger")
	require.NoError(t, err)
	assert.JSONEq(t, `{
"usecases": {
"audit-evidence": {"envs": ["log-archive"], "packages": ["plan.audit_evidence", "plan.shared"]},
"state-backend": {"envs": ["admin"], "packages": ["plan.state_backend"]}
},
"excluded_usecases": {"dns-zone": "x", "ops-ledger": "すべての環境を足した後に置く usecase。まだどの環境も呼ばない"},
"excluded_packages": {"plan.env_ops_ledger": "まだどの環境も呼ばない usecase（ops-ledger）の package"}
}`, got, "ほかの usecase も持つ package は移さない")

	_, err = excludeUsecase(got, "ops-ledger")
	require.ErrorIs(t, err, errShape)
}

func Test_includeUsecase(t *testing.T) {
	t.Parallel()

	off, err := excludeUsecase(releaseChecks, "ops-ledger")
	require.NoError(t, err)

	got, err := includeUsecase(off, releaseChecks, "ops-ledger")
	require.NoError(t, err)
	assert.Equal(t, releaseChecks, got, "元の字面へ戻る")

	first := strings.Replace(releaseChecks, `"audit-evidence"`, `"swap"`, 1)
	first = strings.Replace(strings.Replace(first, `"ops-ledger"`, `"audit-evidence"`, 1), `"swap"`, `"ops-ledger"`, 1)
	first = strings.Replace(strings.Replace(strings.Replace(first, "plan.audit_evidence", "x", 1), "plan.env_ops_ledger", "plan.audit_evidence", 1), `"x"`, `"plan.env_ops_ledger"`, 1)
	off1, err := excludeUsecase(first, "ops-ledger")
	require.NoError(t, err)
	got, err = includeUsecase(off1, first, "ops-ledger")
	require.NoError(t, err)
	assert.Equal(t, first, got, "先頭の行も元の字面へ戻る")

	for name, src := range map[string]string{
		"既に対象に在る":     releaseChecks,
		"package が無い": strings.Replace(off, "plan.env_ops_ledger", "plan.other", 1),
	} {
		_, err := includeUsecase(src, releaseChecks, "ops-ledger")
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_ownedPackages(t *testing.T) {
	t.Parallel()

	got, err := ownedPackages(releaseChecks, "ops-ledger")
	require.NoError(t, err)
	assert.Equal(t, []string{"plan.env_ops_ledger"}, got)

	for _, name := range []string{"dns-zone", "none"} {
		_, err = ownedPackages(releaseChecks, name)
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_dropKeys(t *testing.T) {
	t.Parallel()

	got, err := dropKeys(`{"a": {"b": 1, "c": 2}}`, []string{"b"}, "a")
	require.NoError(t, err)
	assert.JSONEq(t, `{"a": {"c": 2}}`, got)

	got, err = dropKeys(`{"a": {"b": 1}}`, []string{"b"}, "a")
	require.NoError(t, err)
	assert.Equal(t, `{"a": {}}`, got)

	_, err = dropKeys(`{"a": {"b": 1}}`, []string{"b", "c"}, "a")
	require.ErrorIs(t, err, errShape)
}

func Test_callsUsecase(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{"ops-ledger": true, "dns-zone": false} {
		got, err := callsUsecase(releaseChecks, name)
		require.NoError(t, err)
		assert.Equal(t, want, got, name)
	}

	_, err := callsUsecase("{", "ops-ledger")
	require.ErrorIs(t, err, errShape)
}
