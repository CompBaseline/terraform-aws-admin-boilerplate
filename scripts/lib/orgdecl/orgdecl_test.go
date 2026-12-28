package orgdecl

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const ouMainTF = `resource "aws_organizations_organization" "this" {
	feature_set          = "ALL"
	enabled_policy_types = ["SERVICE_CONTROL_POLICY", "RESOURCE_CONTROL_POLICY"]
}

resource "aws_iam_organizations_features" "this" {
	enabled_features = ["RootCredentialsManagement", "RootSessions"]
}

locals {
	root_id = "r"
}

resource "aws_organizations_organizational_unit" "top" {
	for_each  = toset(["Security", "Workloads"])
	name      = each.key
	parent_id = local.root_id
}

resource "aws_organizations_organizational_unit" "workloads" {
	for_each  = toset(["Prod", "NonProd"])
	name      = each.key
	parent_id = aws_organizations_organizational_unit.top["Workloads"].id
}
`

func parseBody(t *testing.T, src string) *hclsyntax.Body {
	t.Helper()

	f, diags := hclsyntax.ParseConfig([]byte(src), "x.tf", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())

	body, ok := f.Body.(*hclsyntax.Body)
	require.True(t, ok)

	return body
}

func testHierarchy(t *testing.T) map[string]map[string][]string {
	t.Helper()

	h, err := OUHierarchy(parseBody(t, ouMainTF))
	require.NoError(t, err)

	return h
}

func TestOUHierarchy(t *testing.T) {
	t.Parallel()

	t.Run("Root からの OU の並びを resource と OU の名前ごとに返す", func(t *testing.T) {
		t.Parallel()

		h := testHierarchy(t)
		assert.Equal(t, []string{"Security"}, h["top"]["Security"])
		assert.Equal(t, []string{"Workloads", "NonProd"}, h["workloads"]["NonProd"])
		assert.Len(t, h["top"], 2)
		assert.Len(t, h["workloads"], 2)
	})

	t.Run("3階層目の OU でも Root からの全部の並びを返す", func(t *testing.T) {
		t.Parallel()

		h, err := OUHierarchy(parseBody(t, ouMainTF+`
resource "aws_organizations_organizational_unit" "team" {
	for_each  = toset(["Core"])
	parent_id = aws_organizations_organizational_unit.workloads["Prod"].id
}
`))
		require.NoError(t, err)
		assert.Equal(t, []string{"Workloads", "Prod", "Core"}, h["team"]["Core"])
	})

	bad := map[string]string{
		"OU の resource が無ければ ErrOUShape": `locals {}`,
		"for_each が無ければ ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	parent_id = local.root_id
}`,
		"for_each が toset でなければ ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = var.ous
	parent_id = local.root_id
}`,
		"for_each に重複があれば ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = toset(["X", "X"])
	parent_id = local.root_id
}`,
		"for_each が空なら ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = toset([])
	parent_id = local.root_id
}`,
		"parent_id が無ければ ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each = toset(["X"])
}`,
		"parent_id が参照でなければ ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = toset(["X"])
	parent_id = "r-1"
}`,
		"parent_id が別の local なら ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = toset(["X"])
	parent_id = local.other
}`,
		"親の resource が無ければ ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = toset(["X"])
	parent_id = aws_organizations_organizational_unit.b["Y"].id
}`,
		"親の OU が for_each に無ければ ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = toset(["X"])
	parent_id = local.root_id
}
resource "aws_organizations_organizational_unit" "b" {
	for_each  = toset(["Y"])
	parent_id = aws_organizations_organizational_unit.a["Z"].id
}`,
		"parent_id が循環すれば ErrOUShape": `resource "aws_organizations_organizational_unit" "a" {
	for_each  = toset(["X"])
	parent_id = aws_organizations_organizational_unit.b["Y"].id
}
resource "aws_organizations_organizational_unit" "b" {
	for_each  = toset(["Y"])
	parent_id = aws_organizations_organizational_unit.a["X"].id
}`,
	}
	for name, src := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := OUHierarchy(parseBody(t, src))
			require.ErrorIs(t, err, ErrOUShape)
		})
	}
}

func Test_isRootRef(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		expr string
		want bool
	}{
		"local.root_id は Root":       {"local.root_id", true},
		"local の別の名前は Root でない":      {"local.other", false},
		"var.root_id は Root でない":     {"var.root_id", false},
		"local.root_id.x は Root でない": {"local.root_id.x", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			e, diags := hclsyntax.ParseExpression([]byte(tc.expr), "x", hcl.InitialPos)
			require.False(t, diags.HasErrors())

			st, ok := e.(*hclsyntax.ScopeTraversalExpr)
			require.True(t, ok)
			assert.Equal(t, tc.want, isRootRef(st.Traversal))
		})
	}
}

func Test_ouRef(t *testing.T) {
	t.Parallel()

	traversal := func(t *testing.T, expr string) hcl.Traversal {
		t.Helper()

		e, diags := hclsyntax.ParseExpression([]byte(expr), "x", hcl.InitialPos)
		require.False(t, diags.HasErrors())

		st, ok := e.(*hclsyntax.ScopeTraversalExpr)
		require.True(t, ok)

		return st.Traversal
	}

	t.Run("resource の名前と OU の名前を返す", func(t *testing.T) {
		t.Parallel()

		res, ou, err := ouRef(traversal(t, `aws_organizations_organizational_unit.top["Security"].id`))
		require.NoError(t, err)
		assert.Equal(t, "top", res)
		assert.Equal(t, "Security", ou)
	})

	bad := map[string]string{
		"別の resource なら errNotOURef": `aws_s3_bucket.top["Security"].id`,
		".id でなければ errNotOURef":      `aws_organizations_organizational_unit.top["Security"].arn`,
		"添字が文字列でなければ errNotOURef":    `aws_organizations_organizational_unit.top[0].id`,
		"添字が空文字なら errNotOURef":       `aws_organizations_organizational_unit.top[""].id`,
		"添字が無ければ errNotOURef":        `aws_organizations_organizational_unit.top.id`,
		"5つの段を持てば errNotOURef":       `aws_organizations_organizational_unit.top["S"].id.x`,
	}
	for name, expr := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, _, err := ouRef(traversal(t, expr))
			require.ErrorIs(t, err, errNotOURef)
		})
	}
}

func TestLiteralSet(t *testing.T) {
	t.Parallel()

	attr := func(t *testing.T, expr string) *hclsyntax.Attribute {
		t.Helper()

		return parseBody(t, "a = "+expr+"\n").Attributes["a"]
	}

	t.Run("toset の文字列を並びのまま返す", func(t *testing.T) {
		t.Parallel()

		got, err := LiteralSet(attr(t, `toset(["B", "A"])`))
		require.NoError(t, err)
		assert.Equal(t, []string{"B", "A"}, got)
	})

	t.Run("属性が無ければ ErrNotLiteralSet", func(t *testing.T) {
		t.Parallel()

		_, err := LiteralSet(nil)
		require.ErrorIs(t, err, ErrNotLiteralSet)
	})

	bad := map[string]string{
		"toset でなければ ErrNotLiteralSet":  `tolist(["A"])`,
		"tuple でなければ ErrNotLiteralSet":  `toset(var.a)`,
		"空なら ErrNotLiteralSet":          `toset([])`,
		"文字列でない要素があれば ErrNotLiteralSet": `toset([1])`,
		"空文字の要素があれば ErrNotLiteralSet":   `toset([""])`,
		"重複があれば ErrNotLiteralSet":       `toset(["A", "A"])`,
		"引数が2つなら ErrNotLiteralSet":      `toset(["A"], ["B"])`,
	}
	for name, expr := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := LiteralSet(attr(t, expr))
			require.ErrorIs(t, err, ErrNotLiteralSet)
		})
	}
}

func TestMembers(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, src string) ([]Member, error) {
		t.Helper()

		return Members(parseBody(t, src), testHierarchy(t))
	}

	t.Run("対応表の行を env の昇順で、OU の階層を付けて返す", func(t *testing.T) {
		t.Parallel()

		got, err := read(t, `locals {
	other = 1
}
locals {
	member_accounts = {
		stg           = aws_organizations_organizational_unit.workloads["NonProd"].id
		security      = aws_organizations_organizational_unit.top["Security"].id
		"log-archive" = aws_organizations_organizational_unit.top["Security"].id
	}
}
`)
		require.NoError(t, err)
		assert.Equal(t, []Member{
			{Env: "log-archive", OUPath: []string{"Security"}},
			{Env: "security", OUPath: []string{"Security"}},
			{Env: "stg", OUPath: []string{"Workloads", "NonProd"}},
		}, got)
	})

	cases := map[string]struct {
		src  string
		want error
	}{
		"空の入力なら ErrNoMembers":                {"", ErrNoMembers},
		"member_accounts が無ければ ErrNoMembers": {"locals {\n  x = 1\n}\n", ErrNoMembers},
		"行が0件なら ErrNoMembers":                {"locals {\n  member_accounts = {}\n}\n", ErrNoMembers},
		"object の構文でなければ ErrMembersShape":    {"locals {\n  member_accounts = merge({}, {})\n}\n", ErrMembersShape},
		"良い行と形の悪い行が混ざれば ErrMembersShape": {
			"locals {\n  member_accounts = {\n    a = aws_organizations_organizational_unit.top[\"Security\"].id\n    b = \"ou-1\"\n  }\n}\n",
			ErrMembersShape,
		},
		"2つの locals に在れば ErrMembersShape": {
			"locals {\n  member_accounts = { a = aws_organizations_organizational_unit.top[\"Security\"].id }\n}\nlocals {\n  member_accounts = { b = aws_organizations_organizational_unit.top[\"Security\"].id }\n}\n",
			ErrMembersShape,
		},
		"env が重複すれば ErrMembersShape": {
			"locals {\n  member_accounts = {\n    a = aws_organizations_organizational_unit.top[\"Security\"].id\n    \"a\" = aws_organizations_organizational_unit.top[\"Workloads\"].id\n  }\n}\n",
			ErrMembersShape,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := read(t, tc.src)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func Test_readMember(t *testing.T) {
	t.Parallel()

	item := func(t *testing.T, line string) hclsyntax.ObjectConsItem {
		t.Helper()

		expr, diags := hclsyntax.ParseExpression([]byte("{\n"+line+"\n}"), "x", hcl.InitialPos)
		require.False(t, diags.HasErrors(), diags.Error())

		obj, ok := expr.(*hclsyntax.ObjectConsExpr)
		require.True(t, ok)
		require.Len(t, obj.Items, 1)

		return obj.Items[0]
	}

	t.Run("裸の key と OU の参照を読み、階層を付ける", func(t *testing.T) {
		t.Parallel()

		got, err := readMember(item(t, `prd = aws_organizations_organizational_unit.workloads["Prod"].id`), testHierarchy(t))
		require.NoError(t, err)
		assert.Equal(t, Member{Env: "prd", OUPath: []string{"Workloads", "Prod"}}, got)
	})

	shapes := map[string]string{
		"key が式なら読まない":                      `(var.x) = aws_organizations_organizational_unit.top["Security"].id`,
		"key が空なら読まない":                      `"" = aws_organizations_organizational_unit.top["Security"].id`,
		"key が数なら読まない":                      `1 = aws_organizations_organizational_unit.top["Security"].id`,
		"値が文字列なら読まない":                       `a = "ou-1"`,
		"値が別の resource の参照なら読まない":           `a = aws_s3_bucket.top["Security"].id`,
		"main.tf に無い OU の resource なら読まない":  `a = aws_organizations_organizational_unit.other["X"].id`,
		"resource の for_each に無い OU なら読まない": `a = aws_organizations_organizational_unit.top["Prod"].id`,
	}
	for name, line := range shapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := readMember(item(t, line), testHierarchy(t))
			require.ErrorIs(t, err, ErrMembersShape)
		})
	}
}

func Test_readOUResources(t *testing.T) {
	t.Parallel()

	t.Run("OU の resource ごとに for_each の名前を返す", func(t *testing.T) {
		t.Parallel()

		got, err := readOUResources(parseBody(t, ouMainTF))
		require.NoError(t, err)
		assert.Equal(t, []string{"Security", "Workloads"}, got["top"].names)
		assert.Equal(t, []string{"Prod", "NonProd"}, got["workloads"].names)
		assert.Len(t, got, 2)
	})

	for name, src := range map[string]string{
		"OU の resource が無ければ": `locals {}`,
		"for_each が無ければ":      "resource \"aws_organizations_organizational_unit\" \"a\" {\n\tparent_id = local.root_id\n}\n",
		"parent_id が無ければ":     "resource \"aws_organizations_organizational_unit\" \"a\" {\n\tfor_each = toset([\"X\"])\n}\n",
	} {
		t.Run(name+"、ErrOUShape を返す", func(t *testing.T) {
			t.Parallel()

			_, err := readOUResources(parseBody(t, src))
			require.ErrorIs(t, err, ErrOUShape)
		})
	}
}

func Test_resolveOUParents(t *testing.T) {
	t.Parallel()

	resources := func(t *testing.T, src string) map[string]ouResource {
		t.Helper()

		r, err := readOUResources(parseBody(t, src))
		require.NoError(t, err)

		return r
	}

	t.Run("Root の直下なら空を、その下なら Root からの親の並びを返す", func(t *testing.T) {
		t.Parallel()

		r := resources(t, ouMainTF)

		top, err := resolveOUParents(r, "top", nil)
		require.NoError(t, err)
		assert.Empty(t, top)

		under, err := resolveOUParents(r, "workloads", nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"Workloads"}, under)
	})

	for name, src := range map[string]string{
		"parent_id が循環すれば": "resource \"aws_organizations_organizational_unit\" \"a\" {\n\tfor_each  = toset([\"X\"])\n\tparent_id = aws_organizations_organizational_unit.b[\"Y\"].id\n}\n" +
			"resource \"aws_organizations_organizational_unit\" \"b\" {\n\tfor_each  = toset([\"Y\"])\n\tparent_id = aws_organizations_organizational_unit.a[\"X\"].id\n}\n",
		"親の resource が無ければ":  "resource \"aws_organizations_organizational_unit\" \"a\" {\n\tfor_each  = toset([\"X\"])\n\tparent_id = aws_organizations_organizational_unit.none[\"Y\"].id\n}\n",
		"parent_id が参照でなければ": "resource \"aws_organizations_organizational_unit\" \"a\" {\n\tfor_each  = toset([\"X\"])\n\tparent_id = \"r-1\"\n}\n",
		"親の OU が for_each に無ければ": "resource \"aws_organizations_organizational_unit\" \"a\" {\n\tfor_each  = toset([\"X\"])\n\tparent_id = aws_organizations_organizational_unit.b[\"Z\"].id\n}\n" +
			"resource \"aws_organizations_organizational_unit\" \"b\" {\n\tfor_each  = toset([\"Y\"])\n\tparent_id = local.root_id\n}\n",
	} {
		t.Run(name+"、ErrOUShape を返す", func(t *testing.T) {
			t.Parallel()

			_, err := resolveOUParents(resources(t, src), "a", nil)
			require.ErrorIs(t, err, ErrOUShape)
		})
	}
}
