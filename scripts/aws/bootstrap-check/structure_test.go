package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const structureAddress = oidcPrefix + "terraform_data.policy_structures[0]"

// structureDoc は、構造の input の1つの policy（Resource は配列）。
func structureDoc(resources ...any) map[string]any {
	return map[string]any{"Version": "2012-10-17", "Statement": []any{
		map[string]any{"Sid": "Read", "Effect": "Allow", "Action": "organizations:DescribeOrganizationalUnit", "Resource": resources},
	}}
}

func decodeAny(t *testing.T, s string) any {
	t.Helper()

	var v any
	require.NoError(t, json.Unmarshal([]byte(s), &v))

	return v
}

func Test_createdOrganizationResources(t *testing.T) {
	t.Parallel()

	changes := []planChange{
		{typ: "aws_organizations_organizational_unit", actions: []string{"create"}},
		{typ: "aws_organizations_account", actions: []string{"delete", "create"}},
		{typ: "aws_organizations_policy", actions: []string{"update"}},
		{typ: "aws_iam_policy", actions: []string{"create"}},
	}

	assert.Equal(t, 2, createdOrganizationResources(changes), "作る OU と置換で作るアカウントだけを数え、更新と組織の外の型は数えない")
	assert.Equal(t, 0, createdOrganizationResources(nil))
}

func Test_readStructureDecl(t *testing.T) {
	t.Parallel()

	got, err := readStructureDecl([]byte(`{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":{"k":{"address":"m.aws_iam_policy.k[0]","roles":["plan","apply-identity"]}}}}}}`))
	require.NoError(t, err)
	assert.Equal(t, structureDecl{structure: "s", policies: map[string]structurePolicy{"k": {address: "m.aws_iam_policy.k[0]", roles: []string{"plan", "apply-identity"}}}}, got)

	got, err = readStructureDecl([]byte(`{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":{}}}}}`))
	require.NoError(t, err)
	assert.Empty(t, got.policies, "構造を持つ policy が無い宣言は読める")

	for name, decl := range map[string]string{
		"JSON でない":              `x`,
		"宣言が無い":                 `{"policy_plan":{"deployment_identity":{}}}`,
		"structure が無い":         `{"policy_plan":{"deployment_identity":{"policy_structures":{"policies":{}}}}}`,
		"policies が object でない": `{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":[]}}}}`,
		"address が無い":           `{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":{"k":{"roles":["plan"]}}}}}}`,
		"roles が空":              `{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":{"k":{"address":"a","roles":[]}}}}}}`,
		"roles に文字列でない値":        `{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":{"k":{"address":"a","roles":[1]}}}}}}`,
		"address の名前が key と違う":  `{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":{"k":{"address":"m.aws_iam_policy.other[0]","roles":["plan"]}}}}}}`,
		"key が名前の形でない（[0] を含む）": `{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"s","policies":{"k[0]":{"address":"m.aws_iam_policy.k[0]","roles":["plan"]}}}}}}`,
	} {
		t.Run(name+"なら errPlanPermDecl", func(t *testing.T) {
			t.Parallel()

			_, err := readStructureDecl([]byte(decl))

			require.ErrorIs(t, err, errPlanPermDecl)
		})
	}
}

func Test_stringList(t *testing.T) {
	t.Parallel()

	got, ok := stringList([]any{"a", "b"})
	assert.True(t, ok)
	assert.Equal(t, []string{"a", "b"}, got)

	_, ok = stringList([]any{"a", ""})
	assert.False(t, ok, "空の文字列を受けない")

	_, ok = stringList("a")
	assert.False(t, ok, "配列でなければ受けない")
}

func Test_structureDecl_declaredStructure(t *testing.T) {
	t.Parallel()

	d := structureDecl{structure: "s", policies: map[string]structurePolicy{"governance_read_3": {address: oidcPrefix + "aws_iam_policy.governance_read_3[0]", roles: []string{"plan"}}}}

	key, ok := d.declaredStructure(planChange{address: oidcPrefix + "aws_iam_policy.governance_read_3[0]"})
	assert.True(t, ok)
	assert.Equal(t, "governance_read_3", key)

	_, ok = d.declaredStructure(planChange{address: oidcPrefix + "aws_iam_policy.governance[0]"})
	assert.False(t, ok, "宣言に無い policy は構造を持たない")
}

func Test_findChange(t *testing.T) {
	t.Parallel()

	got, ok := findChange([]planChange{{address: "a"}, {address: "b", typ: "t"}}, "b")
	assert.True(t, ok)
	assert.Equal(t, "t", got.typ)

	_, ok = findChange(nil, "b")
	assert.False(t, ok)
}

func Test_structureInput(t *testing.T) {
	t.Parallel()

	doc := structureDoc("a")
	s := planChange{after: map[string]any{"input": map[string]any{"governance_read_3": doc}}, unknown: map[string]any{"input": map[string]any{"governance_read_3": map[string]any{"x": true}}}}

	input, unknown, ok := structureInput(s, "governance_read_3")
	require.True(t, ok)
	assert.Equal(t, doc, input)
	assert.Equal(t, map[string]any{"x": true}, unknown)

	_, _, ok = structureInput(s, "other")
	assert.False(t, ok, "key が無ければ読めない")

	_, _, ok = structureInput(planChange{}, "governance_read_3")
	assert.False(t, ok, "削除される構造は読めない")
}

func Test_sameDocument(t *testing.T) {
	t.Parallel()

	doc := structureDoc("a")

	assert.True(t, sameDocument(`{"Statement":[{"Action":"organizations:DescribeOrganizationalUnit","Effect":"Allow","Resource":["a"],"Sid":"Read"}],"Version":"2012-10-17"}`, doc), "key の順によらず同じ値なら同じ")
	assert.False(t, sameDocument(`{"Statement":[{"Action":"organizations:DescribeOrganizationalUnit","Effect":"Allow","Resource":["b"],"Sid":"Read"}],"Version":"2012-10-17"}`, doc), "Resource が違えば違う")
	assert.False(t, sameDocument(`x`, doc), "JSON でなければ違う")
}

const unpairedPositions = " の構造の Statement の決まらない位置が、文と1つずつ対応する配列ではない"

func Test_structuredDocument(t *testing.T) {
	t.Parallel()

	addr := oidcPrefix + "aws_iam_policy.governance_read_3[0]"

	t.Run("決まらない Resource の要素を除き、除いた数を返す", func(t *testing.T) {
		t.Parallel()

		doc, pending, reason := structuredDocument(structureDoc("a", nil), map[string]any{"Statement": []any{map[string]any{"Resource": []any{false, true}}}}, 1, addr)

		require.Empty(t, reason)
		assert.Equal(t, 1, pending)
		assert.Equal(t, decodeAny(t, `{"Version":"2012-10-17","Statement":[{"Sid":"Read","Effect":"Allow","Action":"organizations:DescribeOrganizationalUnit","Resource":["a"]}]}`), decodeAny(t, doc))
	})

	t.Run("Resource がすべて決まらない文は除く", func(t *testing.T) {
		t.Parallel()

		doc, pending, reason := structuredDocument(structureDoc(nil), map[string]any{"Statement": []any{map[string]any{"Resource": []any{true}}}}, 1, addr)

		require.Empty(t, reason)
		assert.Equal(t, 1, pending)
		assert.Equal(t, decodeAny(t, `{"Version":"2012-10-17","Statement":[]}`), decodeAny(t, doc))
	})

	two := map[string]any{"Version": "2012-10-17", "Statement": []any{
		map[string]any{"Sid": "First", "Resource": []any{"a"}}, map[string]any{"Sid": "Second", "Resource": []any{"b", nil}}}}

	t.Run("2つの文に2つの位置が対応すれば、2つめの文から除く", func(t *testing.T) {
		t.Parallel()

		doc, pending, reason := structuredDocument(two, map[string]any{"Statement": []any{map[string]any{"Resource": []any{false}}, map[string]any{"Resource": []any{false, true}}}}, 1, addr)

		require.Empty(t, reason)
		assert.Equal(t, 1, pending)
		assert.Equal(t, decodeAny(t, `{"Version":"2012-10-17","Statement":[{"Sid":"First","Resource":["a"]},{"Sid":"Second","Resource":["b"]}]}`), decodeAny(t, doc))
	})

	for name, tc := range map[string]struct {
		input   map[string]any
		unknown any
		created int
		want    string
	}{
		"構造の全体が決まらない":      {structureDoc("a"), true, 1, addr + " の構造が plan で決まらない"},
		"Version が決まらない":   {structureDoc("a"), map[string]any{"Version": true}, 1, addr + " の構造の Version が plan で決まらない"},
		"Statement が決まらない": {structureDoc("a"), map[string]any{"Statement": true}, 1, addr + " の構造の Statement が plan で決まらない"},
		"文が決まらない":          {structureDoc("a"), map[string]any{"Statement": []any{true}}, 1, addr + " の構造の文 0 が plan で決まらない"},
		"Action が決まらない": {structureDoc("a"), map[string]any{"Statement": []any{map[string]any{"Action": true}}}, 1,
			addr + " の構造の文 0 の Action が plan で決まらない"},
		"Condition が決まらない": {structureDoc("a"), map[string]any{"Statement": []any{map[string]any{"Condition": map[string]any{"x": true}}}}, 1,
			addr + " の構造の文 0 の Condition が plan で決まらない"},
		"Resource が配列でないのに決まらない": {map[string]any{"Statement": []any{map[string]any{"Resource": nil}}}, map[string]any{"Statement": []any{map[string]any{"Resource": true}}}, 1,
			addr + " の構造の文 0 の Resource が、要素ごとに決まる配列ではない"},
		"決まらない要素の数が作る資源の数を超える": {structureDoc(nil, nil), map[string]any{"Statement": []any{map[string]any{"Resource": []any{true, true}}}}, 1,
			addr + " の構造の文 0 の決まらない Resource が 2 個で、この plan で作る組織の資源の 1 個を超える"},
		"作る資源が無いのに決まらない": {structureDoc(nil), map[string]any{"Statement": []any{map[string]any{"Resource": []any{true}}}}, 0,
			addr + " の構造の文 0 の決まらない Resource が 1 個で、この plan で作る組織の資源の 0 個を超える"},
		"決まらない位置の配列が文より長い": {structureDoc("a", nil), map[string]any{"Statement": []any{map[string]any{"Resource": []any{false, true}}, map[string]any{"Resource": []any{true, true}}}}, 1,
			addr + unpairedPositions},
		"決まらない位置の配列が文より短い": {structureDoc("a"), map[string]any{"Statement": []any{}}, 1, addr + unpairedPositions},
		"2つの文に位置が1つしか無い":   {two, map[string]any{"Statement": []any{map[string]any{"Resource": []any{false}}}}, 1, addr + unpairedPositions},
		"決まらない位置が配列でない":    {structureDoc("a"), map[string]any{"Statement": map[string]any{}}, 1, addr + unpairedPositions},
		"Statement が配列でない": {map[string]any{"Statement": "x"}, nil, 1, addr + " の構造の Statement が配列ではない"},
		"文が object でない":    {map[string]any{"Statement": []any{"x"}}, nil, 1, addr + " の構造の文 0 が object ではない"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, _, reason := structuredDocument(tc.input, tc.unknown, tc.created, addr)

			assert.Equal(t, tc.want, reason)
		})
	}
}

func Test_knownResources(t *testing.T) {
	t.Parallel()

	st := map[string]any{"Resource": []any{"a", nil, "c"}}

	known, dropped, reason := knownResources(st, map[string]any{"Resource": []any{false, true, false}}, "p", 0)
	require.Empty(t, reason)
	assert.Equal(t, []any{"a", "c"}, known)
	assert.Equal(t, 1, dropped)

	known, dropped, reason = knownResources(st, nil, "p", 0)
	require.Empty(t, reason)
	assert.Equal(t, []any{"a", nil, "c"}, known, "決まらない位置が無ければ、そのまま返す")
	assert.Zero(t, dropped)

	_, _, reason = knownResources(st, map[string]any{"Resource": []any{true}}, "p", 0)
	assert.Equal(t, "p の構造の文 0 の Resource が、要素ごとに決まる配列ではない", reason, "数が合わなければ読めない")

	_, _, reason = knownResources(st, map[string]any{"Resource": []any{false, "x", true}}, "p", 0)
	assert.Equal(t, "p の構造の文 0 の Resource の要素 1 が、要素ごとに決まる値ではない", reason)
}

func Test_asMap(t *testing.T) {
	t.Parallel()

	assert.Equal(t, map[string]any{"a": true}, asMap(map[string]any{"a": true}))
	assert.Nil(t, asMap(true))
}

func Test_elementAt(t *testing.T) {
	t.Parallel()

	assert.Equal(t, true, elementAt([]any{false, true}, 1))
	assert.Nil(t, elementAt([]any{false}, 1), "範囲の外は nil")
	assert.Nil(t, elementAt(true, 0), "配列でなければ nil")
}

func Test_cloneWith(t *testing.T) {
	t.Parallel()

	m := map[string]any{"a": 1, "b": 2}
	got := cloneWith(m, "b", 3)

	assert.Equal(t, map[string]any{"a": 1, "b": 3}, got)
	assert.Equal(t, 2, m["b"], "元の map を変えない")
}

func Test_pendingElements(t *testing.T) {
	t.Parallel()

	n := newNames(verifyOptions{project: testProject, region: testRegion}, testAccount)
	policies := map[string]rolePolicies{n.plan: {pending: map[string]int{"a": 2}}, n.applyIdentity: {pending: map[string]int{"a": 2, "b": 2}}, "other": {pending: map[string]int{"c": 9}}}

	assert.Equal(t, 4, pendingElements(policies, n), "CI の role の分だけを、2つの role に付く policy は1回だけ足す")
	assert.Zero(t, pendingElements(map[string]rolePolicies{n.plan: {}}, n))
}

func Test_roleDocuments_structure(t *testing.T) {
	t.Parallel()

	n := newNames(verifyOptions{project: testProject, region: testRegion}, testAccount)
	role := n.roleName(n.plan)
	unknownBody := setAfter(`{"name":"tabp-admin-ci-apply-workload-read"}`, `{"policy":true}`)
	structure := func(input map[string]any, unknown string) map[string]any {
		return planRC("terraform_data.policy_structures[0]", typeTerraformData, `["update"]`, jsonOf(map[string]any{"input": map[string]any{"workload_read": input}}), unknown)
	}
	createdOU := planRC("x", "aws_organizations_organizational_unit", `["create"]`, `{"name":"New"}`, `{"id":true,"arn":true}`)
	createdOU["address"] = "module.organization_baseline.module.organization.aws_organizations_organizational_unit.top[\"New\"]"
	oneUnknown := `{"input":{"workload_read":{"Statement":[{"Resource":[false,true]}]}}}`
	decl := structureDecl{structure: structureAddress, policies: map[string]structurePolicy{"workload_read": {address: oidcPrefix + "aws_iam_policy.workload_read", roles: []string{"plan"}}}, allowDeferral: true}

	t.Run("延期を許さない入口では、本文が決まらない policy は、作る資源の要素だけでも決められない", func(t *testing.T) {
		t.Parallel()

		changes := append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody), structure(structureDoc("a", nil), oneUnknown), createdOU)
		closed := decl
		closed.allowDeferral = false
		got := roleDocuments(mustChanges(t, changes), n, role, closed)

		assert.Equal(t, oidcPrefix+"aws_iam_policy.workload_read の文書が plan で決まらない（この入口は延期を許さない）", got.unresolved)
		assert.Empty(t, got.pending)
	})

	t.Run("本文が決まらず、決まらないのが作る OU の ARN の要素だけなら、決まる部分を文書にする", func(t *testing.T) {
		t.Parallel()

		changes := append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody), structure(structureDoc("a", nil), oneUnknown), createdOU)
		got := roleDocuments(mustChanges(t, changes), n, role, decl)

		require.Empty(t, got.unresolved)
		assert.Equal(t, map[string]int{oidcPrefix + "aws_iam_policy.workload_read": 1}, got.pending)
		assert.Contains(t, got.docs, `{"Statement":[{"Action":"organizations:DescribeOrganizationalUnit","Effect":"Allow","Resource":["a"],"Sid":"Read"}],"Version":"2012-10-17"}`)
	})

	for name, tc := range map[string]struct {
		changes []map[string]any
		want    string
	}{
		"作る資源が無いのに Resource が決まらない": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody), structure(structureDoc("a", nil), oneUnknown)),
			oidcPrefix + "aws_iam_policy.workload_read の構造の文 0 の決まらない Resource が 1 個で、この plan で作る組織の資源の 0 個を超える"},
		"Action が決まらない（由来の分からない unknown）": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDoc("a"), `{"input":{"workload_read":{"Statement":[{"Action":true}]}}}`), createdOU),
			oidcPrefix + "aws_iam_policy.workload_read の構造の文 0 の Action が plan で決まらない"},
		"本文が決まり、構造と違う": {append(identityPlanChanges(), structure(structureDoc("b"), `{}`)),
			oidcPrefix + "aws_iam_policy.workload_read の本文と構造（" + structureAddress + "）が同じ値ではない"},
		"構造の input に宣言した key が無い": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			planRC("terraform_data.policy_structures[0]", typeTerraformData, `["update"]`, `{"input":{"other":{}}}`, `{}`), createdOU),
			oidcPrefix + "aws_iam_policy.workload_read の構造（" + structureAddress + "）の input の workload_read を読めない"},
		"本文が決まっても、構造の input に宣言した key が無ければ決められない": {append(identityPlanChanges(),
			planRC("terraform_data.policy_structures[0]", typeTerraformData, `["update"]`, `{"input":{"other":{}}}`, `{}`)),
			oidcPrefix + "aws_iam_policy.workload_read の構造（" + structureAddress + "）の input の workload_read を読めない"},
		"本文が決まらないのに構造がすべて決まる（本文と構造が別の値）": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDoc("a"), `{}`), createdOU),
			oidcPrefix + "aws_iam_policy.workload_read の文書が plan で決まらないのに、構造（" + structureAddress + "）はすべて決まる（本文と構造が別の値から作られている）"},
		"構造が削除され、本文が決まらない": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			planRC("terraform_data.policy_structures[0]", typeTerraformData, `["delete"]`, `null`, `{}`), createdOU),
			oidcPrefix + "aws_iam_policy.workload_read の構造（" + structureAddress + "）の input の workload_read を読めない"},
		"宣言した policy の構造が plan に無ければ、本文が決まっても決められない": {identityPlanChanges(),
			oidcPrefix + "aws_iam_policy.workload_read の構造（" + structureAddress + "）が plan に無い"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := roleDocuments(mustChanges(t, tc.changes), n, role, decl)

			assert.Equal(t, tc.want, got.unresolved)
		})
	}
}

func Test_structurePlanReason(t *testing.T) {
	t.Parallel()

	n := newNames(verifyOptions{project: testProject, region: testRegion}, testAccount)
	policy := oidcPrefix + "aws_iam_policy.governance_read_3[0]"
	arn := "arn:aws:iam::" + testAccount + ":policy/tabp-admin-ci-governance-read-3"
	decl := structureDecl{structure: structureAddress, policies: map[string]structurePolicy{"governance_read_3": {address: policy, roles: []string{"plan"}}}}
	structure := func(after map[string]any, unknown any) planChange {
		return planChange{address: structureAddress, typ: typeTerraformData, after: after, unknown: unknown}
	}
	ok := structure(map[string]any{"input": map[string]any{"governance_read_3": map[string]any{}}}, nil)
	present := planChange{address: policy, typ: typeManagedPolicy, after: map[string]any{"arn": arn}}
	attached := func(arns ...any) planChange {
		return planChange{address: oidcPrefix + `aws_iam_role_policy_attachments_exclusive.this["plan"]`, typ: typeRoleAttachments,
			after: map[string]any{"role_name": "tabp-admin-ci-plan", "policy_arns": arns}}
	}

	assert.Empty(t, structurePlanReason([]planChange{ok, present, attached(arn)}, decl, n), "宣言の key と構造の key が同じで、policy が在り、宣言の role に付けば合う")
	assert.Empty(t, structurePlanReason(nil, structureDecl{structure: structureAddress}, n), "宣言も構造も無ければ合う")

	for name, tc := range map[string]struct {
		changes []planChange
		decl    structureDecl
		want    string
	}{
		"宣言が無いのに構造が在る": {[]planChange{ok}, structureDecl{structure: structureAddress},
			"構造（" + structureAddress + "）が plan に在るのに、構造を持つ policy の宣言が無い"},
		"構造が無い":    {[]planChange{present, attached(arn)}, decl, "構造（" + structureAddress + "）が plan に無いか、削除される"},
		"構造が削除される": {[]planChange{structure(nil, nil), present, attached(arn)}, decl, "構造（" + structureAddress + "）が plan に無いか、削除される"},
		"input が決まらない": {[]planChange{structure(map[string]any{"input": map[string]any{}}, map[string]any{"input": true}), present, attached(arn)}, decl,
			"構造（" + structureAddress + "）の input が plan で決まる object ではない"},
		"宣言から key が落ちた（構造に余分な key）": {[]planChange{structure(map[string]any{"input": map[string]any{"governance_read_3": map[string]any{}, "extra": map[string]any{}}}, nil), present, attached(arn)}, decl,
			"構造の input の key [extra governance_read_3] が、宣言の policy [governance_read_3] と合わない"},
		"決まらない値だけを持つ key も数える": {[]planChange{structure(map[string]any{"input": map[string]any{"governance_read_3": map[string]any{}}}, map[string]any{"input": map[string]any{"extra": true}}), present, attached(arn)}, decl,
			"構造の input の key [extra governance_read_3] が、宣言の policy [governance_read_3] と合わない"},
		"宣言の policy が plan に無い": {[]planChange{ok, attached(arn)}, decl, "宣言の policy governance_read_3（" + policy + "）が plan に無いか、削除される"},
		"宣言の address が managed policy ではない": {[]planChange{ok, {address: oidcPrefix + "x.aws_iam_policy.governance_read_3[0]", typ: typeTerraformData, after: map[string]any{}}, attached(arn)},
			structureDecl{structure: structureAddress, policies: map[string]structurePolicy{"governance_read_3": {address: oidcPrefix + "x.aws_iam_policy.governance_read_3[0]", roles: []string{"plan"}}}},
			"宣言の policy governance_read_3（" + oidcPrefix + "x.aws_iam_policy.governance_read_3[0]" + "）が aws_iam_policy ではない"},
		"宣言の role に付いていない": {[]planChange{ok, present, attached("arn:aws:iam::" + testAccount + ":policy/other")}, decl,
			"宣言の policy governance_read_3 が、role tabp-admin-ci-plan の付与（policy_arns）に無い"},
		"宣言の role の付与が無い": {[]planChange{ok, present}, decl,
			"宣言の policy governance_read_3 の role tabp-admin-ci-plan の aws_iam_role_policy_attachments_exclusive が 0 個（1個を期待）"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, structurePlanReason(tc.changes, tc.decl, n))
		})
	}
}

func Test_declaredAttachment(t *testing.T) {
	t.Parallel()

	n := newNames(verifyOptions{project: testProject, region: testRegion}, testAccount)
	arn := "arn:aws:iam::" + testAccount + ":policy/p"
	c := planChange{typ: typeManagedPolicy, after: map[string]any{"arn": arn}}
	attach := func(role string, arns ...any) planChange {
		return planChange{typ: typeRoleAttachments, after: map[string]any{"role_name": role, "policy_arns": arns}}
	}

	assert.Empty(t, declaredAttachment([]planChange{attach("tabp-admin-ci-plan", arn), attach("tabp-admin-ci-apply-identity", arn)}, c, "k", structurePolicy{roles: []string{"plan", "apply-identity"}}, n))
	assert.Empty(t, declaredAttachment([]planChange{attach("tabp-admin-ci-plan", nil), attach("tabp-admin-ci-apply-identity", arn)}, c, "k", structurePolicy{roles: []string{"plan", "apply-identity"}}, n),
		"policy_arns が plan で決まらない role は飛ばし、role の文書を組む段に残す")
	assert.Equal(t, "宣言の policy k の role other が CI の role ではない",
		declaredAttachment([]planChange{attach("tabp-admin-ci-other", nil)}, c, "k", structurePolicy{roles: []string{"other"}}, n),
		"CI の role の外の role は、付与が決まらなくても飛ばさない")
	assert.Equal(t, "宣言の policy k が、role tabp-admin-ci-apply-identity の付与（policy_arns）に無い",
		declaredAttachment([]planChange{attach("tabp-admin-ci-plan", arn), attach("tabp-admin-ci-apply-identity")}, c, "k", structurePolicy{roles: []string{"plan", "apply-identity"}}, n),
		"宣言のどの role も照らす")
}

func linesWith(out, prefix string) []string {
	return slices.DeleteFunc(strings.Split(out, "\n"), func(l string) bool { return !strings.HasPrefix(l, prefix) })
}

// simulatedKinds は、本文を渡す後ろの4つの引数を除いた、評価の呼び出しの種類の数。落ちるべき文書の1回を含む。
func simulatedKinds(calls [][]string) int {
	seen := map[string]bool{}

	for _, args := range calls {
		if slices.Contains(args, "simulate-custom-policy") {
			seen[strings.Join(args[:len(args)-4], " ")] = true
		}
	}

	return len(seen)
}

// denyFirstAllowed は、role の許可を期待する最初の1行だけを拒否にする、応答の差し替え。
func denyFirstAllowed(role string) func(simRow) string {
	flipped := false

	return func(r simRow) string {
		if flipped || r.role != role || r.want != "allowed" {
			return ""
		}

		flipped = true

		return implicitDeny
	}
}

// planRoleInputs は、評価の呼び出しのうち、先頭の文書が plan の role のもの（Sid が plan）に渡した本文の並び。
func planRoleInputs(t *testing.T, calls [][]string) [][]string {
	t.Helper()

	var out [][]string

	for _, args := range calls {
		i := slices.Index(args, "--policy-input-list")
		if i < 0 || i+1 >= len(args) {
			continue
		}

		var docs []string
		require.NoError(t, json.Unmarshal([]byte(args[i+1]), &docs))

		if len(docs) > 0 && strings.Contains(docs[0], `"Sid":"plan"`) {
			out = append(out, docs)
		}
	}

	return out
}

// assertStructureReason は、意図した理由で落ちたことを確かめる。role の行の理由（「の」で始まる）は、宣言の role（plan）の行に
// 在ることを求める。apply の role の同じ理由の行では足りない。
func assertStructureReason(t *testing.T, out string, err error, reason string) {
	t.Helper()

	if !strings.HasPrefix(reason, "の") {
		assert.Contains(t, out+err.Error(), reason, "意図した理由で落ちる")

		return
	}

	assert.True(t, slices.ContainsFunc(linesWith(out, "NG  plan:"), func(l string) bool { return strings.Contains(l, reason) }), "plan の role の NG の行に理由がある")
}

func Test_checkPlanPermissions_structure(t *testing.T) {
	t.Parallel()

	n := testNames("")
	opts := planPermOptions{plan: planPath, decl: declPath, project: testProject, region: testRegion, allowDeferral: true}
	declOf := func(policies string) string {
		return `{"policy_plan":{"deployment_identity":{"policy_structures":{"structure":"` + structureAddress + `","policies":` + policies + `}}}}`
	}
	declared := declOf(`{"workload_read":{"address":"` + oidcPrefix + `aws_iam_policy.workload_read","roles":["plan"]}}`)
	decl := structureDecl{structure: structureAddress, policies: map[string]structurePolicy{"workload_read": {address: oidcPrefix + "aws_iam_policy.workload_read", roles: []string{"plan"}}}, allowDeferral: true}
	unknownBody := setAfter(`{"name":"tabp-admin-ci-apply-workload-read"}`, `{"policy":true}`)
	structureDocWith := func(resource ...any) map[string]any {
		return map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{"Sid": "workloadread", "Effect": "Allow", "Action": "s3:GetObject", "Resource": resource}}}
	}
	structure := func(doc map[string]any, unknown string) map[string]any {
		return planRC("terraform_data.policy_structures[0]", typeTerraformData, `["update"]`, jsonOf(map[string]any{"input": map[string]any{"workload_read": doc}}), unknown)
	}
	createdOU := planRC("x", "aws_organizations_organizational_unit", `["create"]`, `{"name":"New"}`, `{"id":true,"arn":true}`)
	createdOU["address"] = "module.organization_baseline.module.organization.aws_organizations_organizational_unit.top[\"New\"]"
	runWith := func(t *testing.T, changes []map[string]any, declText string, override func(simRow) string) (string, [][]string, error) {
		t.Helper()

		policies := planDocuments(mustChanges(t, changes), n, decl)
		f := &fakeAWS{t: t, responses: map[string]awsResult{stsAccountKey: okResult(testAccount), jsonKey("kms", "describe-key", "--key-id", testAlias): okResult(describeKeyBody), listInstancesKey: okResult(listInstancesBody)},
			handler: nil}

		sim := planSimHandlerOf(t, n, policies, override)

		var calls [][]string

		f.handler = func(args []string) (awsResult, bool) {
			calls = append(calls, slices.Clone(args))

			return sim(args)
		}

		var out bytes.Buffer

		err := checkPlanPermissions(opts, &out, verifyDeps(f, map[string]string{planPath: planOf(changes), declPath: declText}))

		return out.String(), calls, err
	}
	run := func(t *testing.T, changes []map[string]any, declText string) (string, [][]string, error) {
		t.Helper()

		return runWith(t, changes, declText, nil)
	}

	deferredChanges := func() []map[string]any {
		return append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDocWith("*", nil), `{"input":{"workload_read":{"Statement":[{"Resource":[false,true]}]}}}`), createdOU)
	}
	determinedChanges := func() []map[string]any {
		doc := map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{"Sid": "tabpadminciapplyworkloadread", "Effect": "Allow", "Action": "s3:GetObject", "Resource": "*"}}}

		return append(identityPlanChanges(), structure(doc, `{}`))
	}
	t.Run("延期した本文でも、表のすべての行を評価する", func(t *testing.T) {
		t.Parallel()

		out, calls, err := run(t, deferredChanges(), declared)

		require.NoError(t, err)
		assert.Equal(t, []string{"# 結果: " + strconv.Itoa(planPermTotal) + " 件のうち NG 0 件"}, linesWith(out, "# 結果: "))
		assert.Equal(t, planPermTotal+1, simulatedKinds(calls))
		assert.Len(t, linesWith(out, "# 作る組織の資源の ARN の要素 1 個を、"), 1, "件数の行は1つだけ")
	})

	t.Run("延期した本文で1行だけ期待と違えば、件数を出したうえで、その1行を NG にする", func(t *testing.T) {
		t.Parallel()

		out, calls, err := runWith(t, deferredChanges(), declared, denyFirstAllowed(n.plan))

		require.ErrorIs(t, err, errMismatch)
		assert.Len(t, linesWith(out, "# 作る組織の資源の ARN の要素 1 個を、"), 1)
		assert.Len(t, linesWith(out, "NG  "), 1)
		assert.Equal(t, []string{"# 結果: " + strconv.Itoa(planPermTotal) + " 件のうち NG 1 件"}, linesWith(out, "# 結果: "))
		assert.Equal(t, planPermTotal+1, simulatedKinds(calls), "NG の後も残りの行を評価する")
	})

	t.Run("-allow-deferral が無ければ、作る OU の ARN だけが決まらない本文も評価できない", func(t *testing.T) {
		t.Parallel()

		changes := append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDocWith("*", nil), `{"input":{"workload_read":{"Statement":[{"Resource":[false,true]}]}}}`), createdOU)
		closedDecl := decl
		closedDecl.allowDeferral = false
		policies := planDocuments(mustChanges(t, changes), n, closedDecl)
		f := &fakeAWS{t: t, responses: map[string]awsResult{stsAccountKey: okResult(testAccount), jsonKey("kms", "describe-key", "--key-id", testAlias): okResult(describeKeyBody), listInstancesKey: okResult(listInstancesBody)},
			handler: planSimHandlerOf(t, n, policies, nil)}
		closed := opts
		closed.allowDeferral = false

		var out bytes.Buffer

		err := checkPlanPermissions(closed, &out, verifyDeps(f, map[string]string{planPath: planOf(changes), declPath: declared}))

		require.ErrorIs(t, err, errMismatch)
		assert.Contains(t, out.String(), "この入口は延期を許さない")
		assert.NotContains(t, out.String(), "# 作る組織の資源の ARN の要素 ", "延期を許さない入口は延期を出さない")
	})

	t.Run("作る OU の ARN だけが決まらない本文は、決まる部分で評価し、延期した数を出す", func(t *testing.T) {
		t.Parallel()

		changes := append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDocWith("*", nil), `{"input":{"workload_read":{"Statement":[{"Resource":[false,true]}]}}}`), createdOU)
		out, calls, err := run(t, changes, declared)

		require.NoError(t, err)
		assert.Contains(t, out, "# 作る組織の資源の ARN の要素 1 個を、apply の後と次の plan の確かめへ送った")

		// 決まる Resource を残し、決まらない要素だけを除いた本文。期待は planDocuments から作らない。
		want := map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{"Sid": "workloadread", "Effect": "Allow", "Action": "s3:GetObject", "Resource": []any{"*"}}}}
		planCalls := planRoleInputs(t, calls)

		for _, docs := range planCalls {
			assert.True(t, slices.ContainsFunc(docs, func(d string) bool { return sameDocument(d, want) }), "plan の role の評価に、決まる部分の本文が載る")
		}

		assert.NotEmpty(t, planCalls, "plan の role の評価が走る")
	})

	t.Run("延期を許す入口は、除いた要素が無くても、0 個と1行だけ出す", func(t *testing.T) {
		t.Parallel()

		out, _, err := run(t, determinedChanges(), declared)

		require.NoError(t, err)
		assert.Len(t, linesWith(out, "# 作る組織の資源の ARN の要素 "), 1)
		assert.Len(t, linesWith(out, "# 作る組織の資源の ARN の要素 0 個を、"), 1)
	})

	for name, tc := range map[string]struct {
		changes []map[string]any
		decl    string
		want    error
		reason  string
	}{
		"宣言が無い": {identityPlanChanges(), `{"policy_plan":{}}`, errPlanPermDecl, "policy_plan.deployment_identity.policy_structures が object ではない"},
		"宣言した policy の構造が plan に無い": {identityPlanChanges(), declared, errMismatch, "NG  構造の宣言と plan が合わない: 構造（" + structureAddress + "）が plan に無いか、削除される"},
		"構造の input が空":              {append(identityPlanChanges(), planRC("terraform_data.policy_structures[0]", typeTerraformData, `["update"]`, `{"input":{}}`, `{}`)), declared, errMismatch, "NG  構造の宣言と plan が合わない: 構造の input の key [] が、宣言の policy [workload_read] と合わない"},
		"構造が在るのに宣言の policy が0件":     {append(identityPlanChanges(), structure(structureDocWith("*"), `{}`)), declOf(`{}`), errMismatch, "NG  構造の宣言と plan が合わない: 構造（" + structureAddress + "）が plan に在るのに、構造を持つ policy の宣言が無い"},
		"Resource のほかの位置が決まらない": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDocWith("*", nil), `{"input":{"workload_read":{"Statement":[{"Action":true,"Resource":[false,true]}]}}}`), createdOU), declared, errMismatch, "の構造の文 0 の Action が plan で決まらない）"},
		"決まらない要素が作る資源の数を超える": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDocWith("*", nil, nil), `{"input":{"workload_read":{"Statement":[{"Resource":[false,true,true]}]}}}`), createdOU), declared, errMismatch,
			"の構造の文 0 の決まらない Resource が 2 個で、この plan で作る組織の資源の 1 個を超える）"},
		"決まらない位置の配列が文より長い": {append(withChange(identityPlanChanges(), "aws_iam_policy.workload_read", unknownBody),
			structure(structureDocWith("*", nil), `{"input":{"workload_read":{"Statement":[{"Resource":[false,true]},{"Resource":[true,true]}]}}}`), createdOU), declared, errMismatch,
			unpairedPositions + "）"},
		"本文が決まり、構造と違う": {append(identityPlanChanges(), structure(structureDocWith("other"), `{}`)), declared, errMismatch,
			"の本文と構造（" + structureAddress + "）が同じ値ではない）"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, _, err := run(t, tc.changes, tc.decl)

			require.ErrorIs(t, err, tc.want)
			assertStructureReason(t, out, err, tc.reason)
		})
	}
}

func Test_structureInputKeys(t *testing.T) {
	t.Parallel()

	got := structureInputKeys(map[string]any{"b": 1, "a": 2}, map[string]any{"c": true, "a": map[string]any{}})
	assert.Equal(t, []string{"a", "b", "c"}, got, "決まる値と決まらない位置の key の和を並べる")

	assert.Equal(t, []string{"a"}, structureInputKeys(map[string]any{"a": 1}, true), "決まらない位置が object でなければ、決まる値の key だけ")
	assert.Empty(t, structureInputKeys(nil, nil))
}

func Test_declaredPolicyReason(t *testing.T) {
	t.Parallel()

	n := newNames(verifyOptions{project: testProject, region: testRegion}, testAccount)
	arn := "arn:aws:iam::" + testAccount + ":policy/p"
	p := structurePolicy{address: "m.aws_iam_policy.k", roles: []string{"plan"}}
	policy := planChange{address: p.address, typ: typeManagedPolicy, after: map[string]any{"arn": arn}}
	attached := planChange{typ: typeRoleAttachments, after: map[string]any{"role_name": "tabp-admin-ci-plan", "policy_arns": []any{arn}}}

	for name, tc := range map[string]struct {
		changes []planChange
		want    string
	}{
		"plan に在り、宣言の role に付けば合う": {[]planChange{policy, attached}, ""},
		"plan に無い":            {[]planChange{attached}, "宣言の policy k（m.aws_iam_policy.k）が plan に無いか、削除される"},
		"削除される":               {[]planChange{{address: p.address, typ: typeManagedPolicy}, attached}, "宣言の policy k（m.aws_iam_policy.k）が plan に無いか、削除される"},
		"aws_iam_policy ではない": {[]planChange{{address: p.address, typ: typeTerraformData, after: map[string]any{}}, attached}, "宣言の policy k（m.aws_iam_policy.k）が aws_iam_policy ではない"},
		"宣言の role に付いていない":    {[]planChange{policy, {typ: typeRoleAttachments, after: map[string]any{"role_name": "tabp-admin-ci-plan", "policy_arns": []any{}}}}, "宣言の policy k が、role tabp-admin-ci-plan の付与（policy_arns）に無い"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, declaredPolicyReason(tc.changes, "k", p, n))
		})
	}
}

func Test_structuredStatements(t *testing.T) {
	t.Parallel()

	st := func(resources ...any) any {
		return map[string]any{"Effect": "Allow", "Resource": resources}
	}

	t.Run("決まらない Resource の要素を除き、要素が残らない文を落として、除いた数を合計する", func(t *testing.T) {
		t.Parallel()

		statements := []any{st("a", nil), st(nil), st("b")}
		unknown := []any{map[string]any{"Resource": []any{false, true}}, map[string]any{"Resource": []any{true}}, false}

		kept, pending, reason := structuredStatements(statements, unknown, 1, "p")

		require.Empty(t, reason)
		assert.Equal(t, []any{st("a"), st("b")}, kept)
		assert.Equal(t, 2, pending)
	})

	t.Run("決まらない位置が無ければ、文をそのまま残す", func(t *testing.T) {
		t.Parallel()

		kept, pending, reason := structuredStatements([]any{st("a")}, nil, 0, "p")

		require.Empty(t, reason)
		assert.Equal(t, []any{st("a")}, kept)
		assert.Zero(t, pending)
	})

	for name, tc := range map[string]struct {
		statements []any
		unknown    any
		reason     string
	}{
		"文が object でない":         {[]any{"x"}, nil, "p の構造の文 0 が object ではない"},
		"文が丸ごと決まらない":            {[]any{st("a")}, []any{true}, "p の構造の文 0 が plan で決まらない"},
		"Resource のほかが決まらない":    {[]any{st("a")}, []any{map[string]any{"Effect": true}}, "p の構造の文 0 の Effect が plan で決まらない"},
		"決まらない要素が作る組織の資源の数を超える": {[]any{st(nil, nil)}, []any{map[string]any{"Resource": []any{true, true}}}, "p の構造の文 0 の決まらない Resource が 2 個で、この plan で作る組織の資源の 1 個を超える"},
	} {
		t.Run(name+"なら理由を返す", func(t *testing.T) {
			t.Parallel()

			kept, pending, reason := structuredStatements(tc.statements, tc.unknown, 1, "p")

			assert.Nil(t, kept)
			assert.Zero(t, pending)
			assert.Equal(t, tc.reason, reason)
		})
	}
}
