package main

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	adminProviders = `provider "aws" {
  region = "ap-northeast-1"
}

provider "aws" {
  alias  = "permission_set_owner"
  region = "us-east-1"
}
`

	adminTest = `# 先頭のコメント。
mock_provider "aws" {
  mock_resource "aws_organizations_organization" {
    defaults = {
      master_account_id = "123456789012"
    }
  }
  mock_resource "aws_organizations_account" {
    defaults = { arn = "arn:aws:organizations::123456789012:account/o-exampleorg/111111111111" }
  }
}

# run の説明。
run "first" {
  command = plan
}

run "second" {
  command = plan
}

run "admin_identity_center" {
  command = plan

  override_resource {
    target = module.organization_baseline.module.organization.aws_organizations_account.this["dev"]
    values = { id = "111111111111", arn = "arn:aws:organizations::123456789012:account/o-exampleorg/111111111111" }
  }
  override_resource {
    target = module.organization_baseline.module.organization.aws_organizations_account.this["log-archive"]
    values = { id = "444444444444", arn = "arn:aws:organizations::123456789012:account/o-exampleorg/444444444444" }
  }
}

run "without_identity_center" {
  override_module {
    target = module.organization_baseline
    outputs = {
      account_ids               = { dev = "999999999999" }
      bootstrapping_account_ids = {}
    }
  }
}
`
)

func blocks(t *testing.T, src, kind string) []*hclsyntax.Block {
	t.Helper()

	var out []*hclsyntax.Block

	for _, b := range source(t, src).body.Blocks {
		if b.Type == kind {
			out = append(out, b)
		}
	}

	return out
}

func Test_fill(t *testing.T) {
	t.Parallel()

	t.Run("鍵を値に替え、値の中の鍵は替えない", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "{b}-2 ${x}", fill("{a}-{b} ${x}", map[string]string{"a": "{b}", "b": "2"}))
	})
}

func Test_addMemberProvider(t *testing.T) {
	t.Parallel()

	t.Run("既に在る provider を変えずに、env の provider を足す", func(t *testing.T) {
		t.Parallel()

		got, err := addMemberProvider(adminProviders, "tabp", "log-archive")
		require.NoError(t, err)

		assert.True(t, strings.HasPrefix(got, adminProviders))

		ps := blocks(t, got, "provider")
		require.Len(t, ps, 3)

		r := source(t, got)
		assert.Equal(t, `"log-archive"`, r.text(ps[2].Body.Attributes["alias"].Expr))
		assert.Equal(t, `"ap-northeast-1"`, r.text(ps[2].Body.Attributes["region"].Expr))
		require.Len(t, ps[2].Body.Blocks, 1)

		role := ps[2].Body.Blocks[0].Body.Attributes
		assert.Equal(t, `local.bootstrap_role_arns["log-archive"]`, r.text(role["role_arn"].Expr))
		assert.Equal(t, `local.bootstrap_session_names["log-archive"]`, r.text(role["session_name"].Expr))
		assert.Contains(t, got, `"tabp-${env}-bootstrap-${local.bootstrap_session_kind}"`)
	})

	t.Run("始める条件が見る data source と local を、すべて置く", func(t *testing.T) {
		t.Parallel()

		got, err := addMemberProvider(adminProviders, "tabp", "dev")
		require.NoError(t, err)

		var names []string
		for _, b := range blocks(t, got, "locals") {
			for n := range b.Body.Attributes {
				names = append(names, n)
			}
		}

		for _, n := range bootstrapLocals {
			if n != "member_break_glass_arns" { // main.tf に置く
				assert.Contains(t, names, n)
			}
		}

		assert.Contains(t, got, `data "`+bootstrapSessionData+`" "current"`)
	})

	for name, src := range map[string]string{
		"data.*.current が既に在れば落ちる": adminProviders + "\ndata \"aws_partition\" \"current\" {}\n",
		"別名の無い provider が無ければ落ちる":  "provider \"aws\" {\n  alias = \"x\"\n  region = \"a\"\n}\n",
		"HCL として読めなければ落ちる":         "provider {",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := addMemberProvider(src, "tabp", "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_rootSource_defaultRegion(t *testing.T) {
	t.Parallel()

	t.Run("別名の無い provider の region の式を返す", func(t *testing.T) {
		t.Parallel()

		got, err := source(t, adminProviders).defaultRegion()
		require.NoError(t, err)
		assert.Equal(t, `"ap-northeast-1"`, got)
	})

	t.Run("2つ在れば落ちる", func(t *testing.T) {
		t.Parallel()

		_, err := source(t, adminProviders+adminProviders).defaultRegion()
		require.ErrorIs(t, err, errShape)
	})

	t.Run("region を持たなければ落ちる", func(t *testing.T) {
		t.Parallel()

		_, err := source(t, "provider \"aws\" {\n}\n").defaultRegion()
		require.ErrorIs(t, err, errShape)
	})
}

func Test_addMemberMock(t *testing.T) {
	t.Parallel()

	t.Run("最初の run とその説明の前に、env の mock とアカウントの ID を足す", func(t *testing.T) {
		t.Parallel()

		got, err := addMemberMock(adminTest, `"ap-northeast-1"`, "dev", mockAccounts{management: "123456789012", member: "111111111111", memberARN: devAccount})
		require.NoError(t, err)

		head, tail, ok := strings.Cut(got, "# run の説明。\n")
		require.True(t, ok)
		assert.True(t, strings.HasPrefix(tail, `run "first"`))

		mocks := blocks(t, head, "mock_provider")
		require.Len(t, mocks, 2)
		assert.Equal(t, `"dev"`, source(t, head).text(mocks[1].Body.Attributes["alias"].Expr))
		assert.Contains(t, head, `aws_organizations_account.this["dev"]`)
		assert.Contains(t, head, `values          = { id = "111111111111", arn = "`+devAccount+`" }`)
	})

	t.Run("run が無ければ落ちる", func(t *testing.T) {
		t.Parallel()

		withoutRuns, _, ok := strings.Cut(adminTest, "# run の説明。")
		require.True(t, ok)

		_, err := addMemberMock(withoutRuns, `"a"`, "dev", mockAccounts{})
		require.ErrorIs(t, err, errShape)
	})
}

func Test_firstRun(t *testing.T) {
	t.Parallel()

	t.Run("直前に続くコメントの先頭を返す", func(t *testing.T) {
		t.Parallel()

		at, err := firstRun(adminTest)
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(adminTest[at:], "# run の説明。\nrun \"first\""))
	})

	t.Run("ファイルの先頭の run でも止まる", func(t *testing.T) {
		t.Parallel()

		at, err := firstRun("run \"x\" {\n}\n")
		require.NoError(t, err)
		assert.Zero(t, at)
	})
}

func Test_memberProvidersTest(t *testing.T) {
	t.Parallel()

	t.Run("発行元ごとの run を作り、OrganizationAccountAccessRole は apply-identity だけにする", func(t *testing.T) {
		t.Parallel()

		ids, err := mockIDs(adminTest, "log-archive")
		require.NoError(t, err)

		mocked, err := addMemberMock(adminTest, `"ap-northeast-1"`, "log-archive", ids)
		require.NoError(t, err)

		got, err := memberProvidersTest(mocked, "tabp", "log-archive")
		require.NoError(t, err)

		runs := blocks(t, got, "run")
		require.Len(t, runs, len(issuerCases)+1)
		assert.Len(t, blocks(t, got, "mock_provider"), 2)

		var elevated []string

		for _, b := range runs {
			if strings.Contains(got[b.TypeRange.Start.Byte:b.CloseBraceRange.End.Byte], "role/OrganizationAccountAccessRole") {
				elevated = append(elevated, b.Labels[0])
			}
		}

		assert.Equal(t, []string{"apply_identity_assumes_organization_access_role"}, elevated)
		assert.Contains(t, got, `issuer_arn = "arn:aws:iam::123456789012:role/tabp-admin-ci-apply-identity"`)
		assert.Contains(t, got, "module.state_backend_log_archive.bucket_name")
		assert.NotContains(t, got, "# run の説明。")
		assert.NotRegexp(t, `[^$]\{[a-z]+\}`, got)
	})

	t.Run("env のアカウントの ID を読めなければ落ちる", func(t *testing.T) {
		t.Parallel()

		_, err := memberProvidersTest(adminTest, "tabp", "stg")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("mock_provider が無ければ落ちる", func(t *testing.T) {
		t.Parallel()

		_, err := memberProvidersTest(strings.Replace(adminTest, "mock_provider", "override_module", 1), "tabp", "dev")
		require.ErrorIs(t, err, errShape)
	})
}
