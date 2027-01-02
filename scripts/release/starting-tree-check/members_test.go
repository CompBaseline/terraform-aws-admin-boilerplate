package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realTree は、memberFindings が読むファイルだけを、このリポジトリから読んだ木です。
func realTree(t *testing.T) tree {
	t.Helper()

	const root = "../../.."

	out := tree{}

	for _, dir := range []string{"env", ".github/workflows", ".github/settings", ".github/egress.toml", ".github/notify-channels.toml", ".makefiles/terraform", "conftest", registryFile} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if d.IsDir() {
				if d.Name() == ".terraform" {
					return filepath.SkipDir
				}

				return nil
			}

			body, err := os.ReadFile(p) //nolint:gosec // このリポジトリのファイル
			if err != nil {
				return err
			}

			rel, err := filepath.Rel(root, p)
			out[filepath.ToSlash(rel)] = string(body)

			return err
		}))
	}

	// 記録は、立ち上げの途中の木にだけ在る。
	if body, err := os.ReadFile(filepath.Join(root, recordFile)); err == nil {
		out[recordFile] = string(body)
	} else {
		require.ErrorIs(t, err, fs.ErrNotExist)
	}

	return out
}

func set(items ...[]string) map[string]bool {
	out := map[string]bool{}
	for _, i := range slices.Concat(items...) {
		out[i] = true
	}

	return out
}

func Test_foundationItems(t *testing.T) {
	t.Parallel()

	assert.Contains(t, foundationItems("stg"), "environment stg-ops-approve")
	assert.NotContains(t, foundationItems("dev"), "environment dev-ops-approve")
	assert.NotContains(t, foundationItems("prd"), "昇格の起点 prd")
	assert.NotContains(t, foundationItems("stg"), "昇格の起点 stg")
	assert.Contains(t, foundationItems("dev"), rulesetDir+"develop.json")
}

func Test_rootItems(t *testing.T) {
	t.Parallel()

	assert.Contains(t, rootItems("security"), "mock の plan env/security")
	assert.NotContains(t, rootItems("dev"), "mock の plan env/dev")
	assert.Contains(t, rootItems("dev"), ".github/workflows/deploy-gate-dev.yaml の job detect-infra-code")
	assert.Contains(t, rootItems("log-archive"), "Policy の一覧 LOG_ARCHIVE_IDENTITY")

	for _, env := range members {
		all := slices.Concat(foundationItems(env), rootItems(env))
		assert.Len(t, set(all), len(all), env)
	}
}

func Test_memberFindings(t *testing.T) {
	t.Parallel()

	t.Run("このリポジトリの木は、どの env も在ってよい段に在る", func(t *testing.T) {
		t.Parallel()

		stages, bad := memberFindings(realTree(t))
		assert.Empty(t, bad)
		assert.Len(t, stages, len(members))
	})

	t.Run("1つの行を抜けば、名指して落ちる", func(t *testing.T) {
		t.Parallel()

		files := realTree(t)
		if stages, _ := memberFindings(files); !slices.Contains(stages, "log-archive: 立ち上げを終えた") {
			t.Skip("log-archive を置き終えていない木")
		}

		files[makeFile] = strings.Replace(files[makeFile], ".PHONY: ci-plan-log-archive-identity ##", ".PHONY: x ##", 1)

		_, bad := memberFindings(files)
		assert.Equal(t, []string{"log-archive: 段3 の組のうち、make ci-plan-log-archive-identity がありません"}, bad)
	})

	t.Run("段3 の後の途中の形は、承認者を外す順によらず通る", func(t *testing.T) {
		t.Parallel()

		for _, admin := range []string{adminTemporary, adminRemoved, adminNone} {
			for _, marks := range []string{marksNamed, marksNone} {
				assert.NotEmpty(t, allowedStages[memberStage{filesRoots, admin, marks}], "%s・%s", admin, marks)
			}
		}
	})

	t.Run("読めない宣言が在れば、段を述べずに落ちる", func(t *testing.T) {
		t.Parallel()

		stages, bad := memberFindings(tree{branchesFile: "{"})
		assert.Empty(t, stages)
		assert.NotEmpty(t, bad)
	})

	t.Run("組が揃っていても、在ってはならない組み合わせなら落ちる", func(t *testing.T) {
		t.Parallel()

		files := swap(t, sample(t, true), identityFile, "", "module \"state_backend_dev\" {}\nmodule \"deployment_identity_dev\" {}\nprovider \"aws\" {\n  alias = \"dev\"\n}\n")
		_, bad := memberFindings(files)
		require.Len(t, bad, 1)
		assert.Contains(t, bad[0], "dev: 立ち上げのどの段の形でもありません")
	})
}

func Test_filesOf(t *testing.T) {
	t.Parallel()

	foundation, roots := foundationItems("dev"), rootItems("dev")

	for want, have := range map[string]map[string]bool{filesNone: {}, filesFoundation: set(foundation), filesRoots: set(foundation, roots)} {
		got, bad := filesOf(have, "dev")
		assert.Equal(t, want, got)
		assert.Empty(t, bad)
	}

	t.Run("どの1つを抜いても、それだけを名指して落ちる", func(t *testing.T) {
		t.Parallel()

		for stage, all := range map[string][]string{"段2": foundation, "段3": slices.Concat(foundation, roots)} {
			for _, gone := range all {
				have := set(all)
				delete(have, gone)

				got, bad := filesOf(have, "dev")
				assert.Empty(t, got, gone)
				assert.Equal(t, []string{"dev: " + stage + " の組のうち、" + gone + " がありません"}, bad)
			}
		}
	})

	t.Run("段3 の1つだけが在っても落ちる", func(t *testing.T) {
		t.Parallel()

		_, bad := filesOf(set(foundation, roots[:1]), "dev")
		assert.Len(t, bad, len(roots)-1)
	})
}

func Test_missingItems(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"dev: 段2 の組のうち、a がありません"}, missingItems("dev", "段2", []string{"a"}))
	assert.Empty(t, missingItems("dev", "段2", nil))
}

func Test_adminOf(t *testing.T) {
	t.Parallel()

	modules := []string{"module.state_backend_log_archive", "module.deployment_identity_log_archive"}
	provider := []string{"provider log-archive"}
	removed := []string{"removed module.state_backend_log_archive", "removed module.deployment_identity_log_archive"}

	for want, have := range map[string]map[string]bool{adminNone: {}, adminTemporary: set(modules, provider), adminRemoved: set(provider, removed)} {
		got, bad := adminOf(have, "log-archive")
		assert.Equal(t, want, got)
		assert.Empty(t, bad)
	}

	for name, have := range map[string]map[string]bool{
		"provider だけが残る":          set(provider),
		"provider が無い":            set(modules),
		"module が1つ欠ける":           set(modules[:1], provider),
		"手放すのに provider が無い":      set(removed),
		"removed が1つ欠ける":          set(provider, removed[:1]),
		"module と removed の両方が在る": set(modules, provider, removed),
	} {
		got, bad := adminOf(have, "log-archive")
		assert.Empty(t, got, name)
		assert.Len(t, bad, 1, name)
	}
}

func Test_marksOf(t *testing.T) {
	t.Parallel()

	mark, named := []string{"bringing_up dev"}, []string{"bringing_up_reviewers dev"}
	assert.Equal(t, marksNone, marksOf(set(), "dev"))
	assert.Equal(t, marksBoth, marksOf(set(mark, named), "dev"))
	assert.Equal(t, marksNamed, marksOf(set(named), "dev"))
	assert.Equal(t, marksOnly, marksOf(set(mark), "dev"))
	assert.Equal(t, marksNone, marksOf(set(mark, named), "stg"))
}

func Test_presentItems(t *testing.T) {
	t.Parallel()

	have, bad := presentItems(sample(t, false))
	require.Empty(t, bad)
	assert.True(t, have["root env/dev/identity"])
	assert.True(t, have["env/dev/main.tf"])
	assert.False(t, have["root env/qa"])

	_, bad = presentItems(tree{})
	assert.NotEmpty(t, bad)
}

func Test_presentRows(t *testing.T) {
	t.Parallel()

	files := tree{
		branchesFile:     `{"deploy": [{"branch": "develop", "env": "dev", "bringing_up": true}, {"branch": "production", "env": "prd", "release_base": true}]}`,
		environmentsFile: `[{"name": "dev-plan", "bringing_up_reviewers": ["repository-owner"]}]`,
		checksFile:       `{"checks": [{"name": "x", "plan_env": "dev", "contexts": ["plan-dev-identity"]}]}`,
		policyDeclFile:   `{"policy_plan": {"env_mock_roots": {"a": {"dir": "env/dev/identity"}}}}`,
	}

	have := map[string]bool{}

	assert.Contains(t, strings.Join(presentRows(files, have), "\n"), "dev-apply-identity がありません")

	for _, item := range []string{
		"デプロイブランチ develop（dev）", "bringing_up dev", "昇格の起点 prd", "environment dev-plan", "bringing_up_reviewers dev",
		"plan の検査 dev の plan-dev-identity", "mock の plan env/dev/identity",
	} {
		assert.True(t, have[item], item)
	}

	assert.False(t, have["bringing_up prd"])
	assert.False(t, have["昇格の起点 dev"])

	for _, f := range slices.Sorted(maps.Keys(files)) {
		broken := maps.Clone(files)
		broken[f] = "{"
		assert.NotEmpty(t, presentRows(broken, map[string]bool{}), f)
	}
}

func Test_approverFindings(t *testing.T) {
	t.Parallel()

	rows := make([]string, 0, len(wantApprovers))
	for _, name := range wantApprovers {
		rows = append(rows, `{"name": "dev`+strings.TrimPrefix(name, "admin")+`", "bringing_up_reviewers": ["repository-owner"]}`)
	}

	all := func(rows []string) string { return "[" + strings.Join(rows, ",") + `, {"name": "dev-plan"}]` }

	assert.Empty(t, approverFindings(all(rows), "dev"))
	assert.NotEmpty(t, approverFindings(all(rows[1:]), "dev"))
	assert.NotEmpty(t, approverFindings("{", "dev"))
}

func Test_presentJobs(t *testing.T) {
	t.Parallel()

	const gate = workflowDir + "deploy-gate-dev.yaml"

	files := tree{driftFile: "jobs:\n  a: {}\n  report:\n    needs: [a]\n", planGateFile: "jobs:\n  b:\n    needs: a\n", gate: "jobs:\n  c: {}\n"}

	have := map[string]bool{gate: true}
	require.Empty(t, presentJobs(files, have))
	assert.True(t, have[driftFile+" の job a"])
	assert.True(t, have[driftFile+" の job report の needs a"])
	assert.True(t, have[planGateFile+" の job b"])
	assert.True(t, have[gate+" の job c"])

	assert.NotEmpty(t, presentJobs(tree{driftFile: "{"}, map[string]bool{}))
}

func Test_presentLines(t *testing.T) {
	t.Parallel()

	have := map[string]bool{}
	presentLines(tree{
		makeFile:     "POLICY_NAMESPACES_DEV_IDENTITY := a\n.PHONY: ci-plan-dev-identity ## x\n# .PHONY: ci-no ## x\n",
		channelsFile: "\"job:a.yaml:b\" = \"c\"\n# \"job:no\"\n",
		egressFile:   "[root.\"env/dev\"]\njobs = []\n[type.x]\n",
	}, have)
	assert.Equal(t, set([]string{"Policy の一覧 DEV_IDENTITY", "make ci-plan-dev-identity", "通知の宛先 a.yaml:b", "egress の root env/dev"}), have)
}

func Test_presentAdmin(t *testing.T) {
	t.Parallel()

	have := map[string]bool{}
	require.Empty(t, presentAdmin(tree{
		identityFile:                "module \"a\" {}\nprovider \"aws\" {}\n",
		identityDir + "/other.tf":   "provider \"aws\" {\n  alias = \"dev\"\n}\nremoved {\n  from = module.b\n}\n",
		"env/admin/main.tf":         "module \"no\" {}\n",
		identityDir + "/tests/x.tf": "module \"no\" {}\n",
	}, have))
	assert.Equal(t, set([]string{"module.a", "provider dev", "removed module.b"}), have)

	assert.NotEmpty(t, presentAdmin(tree{identityFile: "a {"}, map[string]bool{}))
}

func Test_attrText(t *testing.T) {
	t.Parallel()

	const src = "removed {\n  from = module.a.b\n}\n"

	bs, err := blocks(src)
	require.NoError(t, err)
	assert.Equal(t, "module.a.b", attrText(src, bs[0], "from"))
}

func Test_identityRoot(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "env/dev/identity", identityRoot("dev"))
}
