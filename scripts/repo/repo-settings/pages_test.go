package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
)

func pagesBranches() branches {
	return branches{
		Deploy: []branchdecl.DeployBranch{{Branch: "admin", Env: "admin"}, {Branch: "main", Env: "prd", ReleaseBase: true}},
		Lines:  branchdecl.Lines{Release: "release/"},
	}
}

func Test_validatePagesEnvironment(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		env, from string
		wantErr   error
	}{
		"github-pages と release-base の組は通る": {pagesEnvironment, deployFromReleaseBase, nil},
		"どちらでもない environment は見ない":          {"copilot", deployFromAny, nil},
		"github-pages がほかの値を使えば拒む":          {pagesEnvironment, deployFromAny, errDeclaration},
		"github-pages が線を許す値を使えば拒む":         {pagesEnvironment, deployFromProtected, errDeclaration},
		"ほかの名前が release-base を使えば拒む":        {"copilot", deployFromReleaseBase, errDeclaration},
		"AWS の environment が使っても拒む":         {"prd-apply", deployFromReleaseBase, errDeclaration},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, validatePagesEnvironment(environment{Name: c.env, DeployFrom: c.from}), c.wantErr)
		})
	}

	t.Run("宣言の検証の経路が、承認者と管理者の迂回も拒む", func(t *testing.T) {
		t.Parallel()
		ok := environment{Name: pagesEnvironment, DeployFrom: deployFromReleaseBase, CanAdminsBypass: boolPtr(false)}
		require.NoError(t, validateEnvironment(ok))
		bypass := ok
		bypass.CanAdminsBypass = boolPtr(true)
		require.ErrorIs(t, validateEnvironment(bypass), errDeclaration)
		gated := ok
		gated.Reviewers = &[]string{reviewerRepositoryOwner}
		require.ErrorIs(t, validateEnvironment(gated), errDeclaration)
		other := ok
		other.DeployFrom = deployFromAny
		require.ErrorIs(t, validateEnvironment(other), errDeclaration)
	})
}

func Test_pagesPatterns(t *testing.T) {
	t.Parallel()

	t.Run("release_base のデプロイブランチだけに展開する", func(t *testing.T) {
		t.Parallel()
		b := pagesBranches()
		assert.Equal(t, []string{"main"}, pagesPatterns(b))
		assert.Equal(t, []string{"main"}, environmentPatterns(b, environment{Name: pagesEnvironment, DeployFrom: deployFromReleaseBase}))
	})

	t.Run("release_base の名前が main でなくても、その1本に展開する", func(t *testing.T) {
		t.Parallel()
		b := pagesBranches()
		b.Deploy[1].Branch = "production"
		assert.Equal(t, []string{"production"}, pagesPatterns(b))
		require.NoError(t, checkPagesPatterns(b, []string{"production"}))
		require.ErrorIs(t, checkPagesPatterns(b, []string{"main"}), errDeclaration)
	})

	t.Run("release_base が無ければ、制限なし（nil）でなく何も許さない", func(t *testing.T) {
		t.Parallel()
		got := pagesPatterns(branches{Deploy: []branchdecl.DeployBranch{{Branch: "admin"}}})
		assert.NotNil(t, got)
		assert.Empty(t, got)
	})
}

func Test_checkPagesEnvironments(t *testing.T) {
	t.Parallel()

	pages := []environment{{Name: "copilot", DeployFrom: deployFromAny}, {Name: pagesEnvironment, DeployFrom: deployFromReleaseBase}}

	t.Run("release_base の1本に展開すれば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkPagesEnvironments(pagesBranches(), pages))
	})

	t.Run("github-pages が無ければ見ない", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkPagesEnvironments(branches{}, pages[:1]))
	})

	t.Run("release_base が無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkPagesEnvironments(branches{}, pages), errDeclaration)
	})

	t.Run("展開が全ブランチなら落ちる", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, checkPagesEnvironments(pagesBranches(), []environment{{Name: pagesEnvironment, DeployFrom: deployFromAny}}), errDeclaration)
	})
}

// github-pages を宣言に足すと、release_base の1本だけを許す形で適用へ渡す。
func Test_loadDesired_pages(t *testing.T) {
	t.Parallel()

	t.Run("release_base のブランチだけを許す environment になる", func(t *testing.T) {
		t.Parallel()
		root := writeRepo(t, releaseFixture)
		writeFile(t, root, environmentsFile, strings.TrimSuffix(environmentsFixture, "\n]")+
			",\n  {\"name\": \"github-pages\", \"deploy_from\": \"release-base\", \"can_admins_bypass\": false}\n]")
		want, err := loadDesired(root)
		require.NoError(t, err)
		last := want.Envs[len(want.Envs)-1]
		assert.Equal(t, desiredEnv{Name: pagesEnvironment, Patterns: []string{"main"}}, last)
	})
}

func Test_checkPagesPatterns(t *testing.T) {
	t.Parallel()

	t.Run("release_base の1本なら通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkPagesPatterns(pagesBranches(), []string{"main"}))
	})

	for name, patterns := range map[string][]string{
		"制限なし":        nil,
		"欠け":          {},
		"余分":          {"main", "admin"},
		"線":           {"main", "release/*"},
		"線だけ":         {"release/*"},
		"タグ":          {"v*"},
		"ほかのデプロイブランチ": {"admin"},
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkPagesPatterns(pagesBranches(), patterns), errDeclaration)
		})
	}

	t.Run("release_base が2つなら落ちる", func(t *testing.T) {
		t.Parallel()
		b := pagesBranches()
		b.Deploy[0].ReleaseBase = true
		require.ErrorIs(t, checkPagesPatterns(b, []string{"admin", "main"}), errDeclaration)
	})
}
