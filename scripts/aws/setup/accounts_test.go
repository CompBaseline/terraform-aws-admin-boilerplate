package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"

	"scripts/lib/orgdecl"
)

func parseBody(t *testing.T, src string) *hclsyntax.Body {
	t.Helper()

	f, diags := hclsyntax.ParseConfig([]byte(src), "x.tf", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())

	body, ok := f.Body.(*hclsyntax.Body)
	require.True(t, ok)

	return body
}

func Test_readOrganization(t *testing.T) {
	t.Parallel()

	t.Run("3つのファイルから、対応表・OU の階層・メールの形・break-glass の名前を読む", func(t *testing.T) {
		t.Parallel()

		org := testOrg(t)
		assert.Equal(t, []orgdecl.Member{
			{Env: "log-archive", OUPath: []string{"Security"}},
			{Env: "security", OUPath: []string{"Security"}},
		}, org.members)
		assert.Equal(t, "tabp-break-glass", org.breakGlass)
		assert.True(t, org.emailPattern.MatchString("a@b.c"))
		assert.False(t, org.emailPattern.MatchString("a@b"))
	})

	// 写しと正本のずれを落とす検査なので、リポジトリの実物を読む（ADR-0702 決定17 の但し書き）。
	t.Run("実際の organization-baseline を読め、parameter とアカウントと break-glass の名前が Go の組み方と一致する", func(t *testing.T) {
		t.Parallel()

		_, self, _, ok := runtime.Caller(0)
		require.True(t, ok)

		dir := filepath.Join(filepath.Dir(self), "..", "..", "..", "usecases", "organization-baseline")
		org, err := readOrganization(os.ReadFile, dir, testProject)
		require.NoError(t, err)
		assert.NotEmpty(t, org.members)
		assert.Equal(t, testProject+"-break-glass", org.breakGlass)

		ctx := &hcl.EvalContext{Variables: map[string]cty.Value{
			"var":  cty.ObjectVal(map[string]cty.Value{"project": cty.StringVal(testProject)}),
			"each": cty.ObjectVal(map[string]cty.Value{"key": cty.StringVal("security")}),
		}}
		eval := func(t *testing.T, body *hclsyntax.Body, typ string, labels ...string) string {
			t.Helper()

			for _, b := range body.Blocks {
				if b.Type == typ && slices.Equal(b.Labels, labels) {
					v, diags := b.Body.Attributes["name"].Expr.Value(ctx)
					require.False(t, diags.HasErrors(), diags.Error())

					return v.AsString()
				}
			}

			require.Failf(t, "block が無い", "%s %v", typ, labels)

			return ""
		}

		src, err := os.ReadFile(filepath.Join(dir, accountsFile))
		require.NoError(t, err)

		accounts := parseBody(t, string(src))
		assert.Equal(t, emailsParameter(testProject), eval(t, accounts, "data", "aws_ssm_parameter", "member_account_emails"))
		assert.Equal(t, accountName(testProject, "security"), eval(t, accounts, "resource", "aws_organizations_account", "this"))

		main, err := os.ReadFile(filepath.Join(dir, usecaseFile))
		require.NoError(t, err)

		var roleName hcl.Traversal

		for _, b := range parseBody(t, string(main)).Blocks {
			if b.Type == "module" && slices.Equal(b.Labels, []string{"break_glass"}) {
				st, ok := b.Body.Attributes["role_name"].Expr.(*hclsyntax.ScopeTraversalExpr)
				require.True(t, ok)

				roleName = st.Traversal
			}
		}

		require.Len(t, roleName, 2)
		assert.Equal(t, "local", roleName.RootName())
		assert.Equal(t, hcl.TraverseAttr{Name: breakGlassNameLocal, SrcRange: roleName[1].SourceRange()}, roleName[1])
	})

	missing := map[string]string{
		"usecase の main.tf が読めなければ errHCL":      usecaseFile,
		"accounts.tf が読めなければ errHCL":            accountsFile,
		"organization の main.tf が読めなければ errHCL": ouFile,
	}
	for name, file := range missing {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := fixtureFiles(usecaseMainTF, ouMainTF, accountsTF)
			delete(files, testUsecase+"/"+file)

			_, err := readOrganization(readFiles(files), testUsecase, testProject)
			require.ErrorIs(t, err, errHCL)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}

	t.Run("break-glass の名前が無ければ errBreakGlassName", func(t *testing.T) {
		t.Parallel()

		_, err := readOrganization(readFiles(fixtureFiles("locals {\n  x = 1\n}\n", ouMainTF, accountsTF)), testUsecase, testProject)
		require.ErrorIs(t, err, errBreakGlassName)
	})

	t.Run("OU の resource が無ければ ErrOUShape", func(t *testing.T) {
		t.Parallel()

		_, err := readOrganization(readFiles(fixtureFiles(usecaseMainTF, "locals {\n  root_id = \"r\"\n}\n", accountsTF)), testUsecase, testProject)
		require.ErrorIs(t, err, orgdecl.ErrOUShape)
	})

	t.Run("メールの正規表現が無ければ errEmailRegex", func(t *testing.T) {
		t.Parallel()

		accounts := strings.Replace(accountsTF, `can(regex("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$", local.member_account_emails[each.key]))`, "true", 1)
		_, err := readOrganization(readFiles(fixtureFiles(usecaseMainTF, ouMainTF, accounts)), testUsecase, testProject)
		require.ErrorIs(t, err, errEmailRegex)
	})
}

func Test_parseFile(t *testing.T) {
	t.Parallel()

	t.Run("HCL の body を返す", func(t *testing.T) {
		t.Parallel()

		body, err := parseFile(readFiles(map[string]string{"a.tf": "locals {}\n"}), "a.tf")
		require.NoError(t, err)
		assert.Len(t, body.Blocks, 1)
	})

	t.Run("構文が壊れていれば errHCL", func(t *testing.T) {
		t.Parallel()

		_, err := parseFile(readFiles(map[string]string{"a.tf": "locals {"}), "a.tf")
		require.ErrorIs(t, err, errHCL)
	})

	t.Run("読めなければ、元のエラーを残して errHCL", func(t *testing.T) {
		t.Parallel()

		_, err := parseFile(readFiles(nil), "a.tf")
		require.ErrorIs(t, err, errHCL)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

func Test_readBreakGlassName(t *testing.T) {
	t.Parallel()

	t.Run("var.project を入れて評価する", func(t *testing.T) {
		t.Parallel()

		got, err := readBreakGlassName(parseBody(t, usecaseMainTF), "p")
		require.NoError(t, err)
		assert.Equal(t, "p-break-glass", got)
	})

	bad := map[string]string{
		"無ければ errBreakGlassName":                  "locals {\n  a = 1\n}\n",
		"2つの locals に在れば errBreakGlassName":       "locals {\n  break_glass_role_name = \"a\"\n}\nlocals {\n  break_glass_role_name = \"b\"\n}\n",
		"var.project 以外の参照を使えば errBreakGlassName": "locals {\n  break_glass_role_name = \"${var.other}-x\"\n}\n",
		"文字列でなければ errBreakGlassName":              "locals {\n  break_glass_role_name = 1\n}\n",
		"空文字なら errBreakGlassName":                 "locals {\n  break_glass_role_name = \"\"\n}\n",
	}
	for name, src := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := readBreakGlassName(parseBody(t, src), "p")
			require.ErrorIs(t, err, errBreakGlassName)
		})
	}
}

func Test_envs(t *testing.T) {
	t.Parallel()

	t.Run("env を並びのまま返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"log-archive", "security"}, envs(testOrg(t).members))
	})
}

func Test_readEmailPattern(t *testing.T) {
	t.Parallel()

	t.Run("ただ1つの regex のリテラルを、HCL のエスケープを解いて正規表現にする", func(t *testing.T) {
		t.Parallel()

		re, err := readEmailPattern(parseBody(t, accountsTF))
		require.NoError(t, err)
		assert.Equal(t, `^[^@\s]+@[^@\s]+\.[^@\s]+$`, re.String())
	})

	bad := map[string]string{
		"regex が無ければ errEmailRegex":       "locals {\n  a = 1\n}\n",
		"regex が2つなら errEmailRegex":       "locals {\n  a = regex(\"a\", \"x\")\n  b = regex(\"b\", \"x\")\n}\n",
		"regex がリテラルでなければ errEmailRegex":  "locals {\n  a = regex(var.p, \"x\")\n}\n",
		"regex の引数が1つなら errEmailRegex":    "locals {\n  a = regex(\"a\")\n}\n",
		"Go の正規表現として壊れていれば errEmailRegex": "locals {\n  a = regex(\"(\", \"x\")\n}\n",
	}
	for name, src := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := readEmailPattern(parseBody(t, src))
			require.ErrorIs(t, err, errEmailRegex)
		})
	}
}
