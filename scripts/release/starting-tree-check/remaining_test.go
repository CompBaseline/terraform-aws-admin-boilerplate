package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_remaining(t *testing.T) {
	t.Parallel()

	t.Run("開始の木に所見は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, remaining(sample(t, true)))
	})

	for name, c := range map[string]struct {
		change func(*testing.T, tree) tree
		want   string
	}{
		"identity root が消えた": {func(_ *testing.T, s tree) tree { return without(s, identityFile) }, "env の root: env/admin/identity がありません"},
		"メンバーの root が残った": {func(_ *testing.T, s tree) tree {
			s["env/dev/main.tf"] = ""

			return s
		}, "env の root: 一覧に無い env/dev が在ります"},
		"同じ数のまま、env の Policy が別の名前に入れ替わった": {func(t *testing.T, s tree) tree {
			t.Helper()

			return swap(t, s, policyDeclFile, "plan.env_ops_ledger", "plan.env_other")
		}, "掛ける Policy: plan.env_ops_ledger がありません"},
		"ci.mk の Policy が1つ消えた": {func(t *testing.T, s tree) tree { t.Helper(); return swap(t, s, makeFile, " plan.finops", "") }, "ci.mk の ADMIN_WORKLOAD の Policy: plan.finops がありません"},
		"usecase の呼び出しが1つ消えた": {func(t *testing.T, s tree) tree {
			t.Helper()

			return swap(t, s, "env/admin/main.tf", "../../usecases/finops", "./x")
		}, "env/admin が呼ぶ usecase: finops がありません"},
		"plan の検査が消えた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, checksFile, `"terraform-plan-admin"`, `"x"`)
		}, "plan の検査: terraform-plan-admin がありません"},
		"environment が消えた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, environmentsFile, `"admin-ops-approve"`, `"x"`)
		}, "environment: admin-ops-approve がありません"},
		"ruleset が消えた": {func(_ *testing.T, s tree) tree { return without(s, rulesetDir+"admin.json") }, "ruleset: admin がありません"},
		"起点を移し忘れた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, branchesFile, `"release_base": true`, `"release_base": false`)
		}, "昇格の起点の admin"},
		"鍵の参照を切り忘れた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, identityFile, "lookup = false", "lookup = true")
		}, "ops_ledger_key_lookup が false ではありません"},
		"種別の1つを替え忘れた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, registryFile, "DeniedAfterStage2", "DeniedAlways")
		}, "一覧に無い ops-plan=DeniedAlways"},
		"except を替え忘れた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, rootDeclFile, "\"except\": [\n          \"admin\"\n        ]", `"except": []`)
		}, "account-baseline の except: admin がありません"},
	} {
		t.Run(name+"木は、名指して落ちる", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, joined(remaining(c.change(t, sample(t, true)))), c.want)
		})
	}
}

func Test_sameSet(t *testing.T) {
	t.Parallel()

	t.Run("足りないもの・余るもの・重複を、それぞれ名指す", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, sameSet("x", []string{"a", "b"}, []string{"b", "a"}))
		assert.Equal(t, []string{"x: a がありません", "x: 一覧に無い c が在ります"}, sameSet("x", []string{"a"}, []string{"c"}))
		assert.Len(t, sameSet("x", []string{"a"}, []string{"a", "a"}), 1)
	})
}

func Test_rootsOf(t *testing.T) {
	t.Parallel()

	t.Run(".tf の在る env のディレクトリだけ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"env/a"}, rootsOf(tree{"env/a/x.tf": "", "env/a/tests/x.tftest.hcl": "", "usecases/b/x.tf": ""}))
	})
}

func Test_namesIn(t *testing.T) {
	t.Parallel()

	t.Run("前と後ろを外した名前", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a"}, namesIn(tree{"d/a.json": "", "d/b.md": "", "e/c.json": ""}, "d/", ".json"))
	})
}

func Test_decode(t *testing.T) {
	t.Parallel()

	t.Run("無いファイルと壊れた JSON は所見になる", func(t *testing.T) {
		t.Parallel()

		var v any
		assert.Len(t, decode(tree{}, "a", &v), 1)
		assert.Len(t, decode(tree{"a": "{"}, "a", &v), 1)
		assert.Empty(t, decode(tree{"a": "{}"}, "a", &v))
	})
}

func Test_remainingChecks(t *testing.T) {
	t.Parallel()

	t.Run("plan_env の無い terraform-plan の検査と、足りない context も名指す", func(t *testing.T) {
		t.Parallel()
		got := joined(remainingChecks(tree{checksFile: `{"checks": [{"name": "terraform-plan-admin", "contexts": ["plan-admin-identity"]}, {"name": "terraform-plan-x"}]}`}))
		assert.Contains(t, got, "一覧に無い terraform-plan-x")
		assert.Contains(t, got, "plan-admin-workload がありません")
		assert.Len(t, remainingChecks(tree{}), 1)
	})

	t.Run("残る plan の plan_env が別の env を指すか、plan の検査が無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, joined(remainingChecks(swap(t, sample(t, true), checksFile, `"plan_env": "admin"`, `"plan_env": "dev"`))), "admin ではありません（dev）")
		assert.Contains(t, joined(remainingChecks(tree{checksFile: `{"checks": []}`})), "terraform-plan-admin がありません")
	})

	t.Run("plan_env を持つ検査は、名前が違っても plan の検査に数える", func(t *testing.T) {
		t.Parallel()
		s := swap(t, sample(t, true), checksFile, `"name": "go-test"`, `"name": "other", "plan_env": "dev"`)
		assert.Contains(t, joined(remainingChecks(s)), "一覧に無い other")
	})
}

func Test_remainingEnvironments(t *testing.T) {
	t.Parallel()

	t.Run("読めなければ所見になる", func(t *testing.T) {
		t.Parallel()
		assert.Len(t, remainingEnvironments(tree{}), 1)
		assert.Contains(t, joined(remainingEnvironments(tree{environmentsFile: "[]"})), "admin-plan がありません")
		assert.Empty(t, remainingEnvironments(sample(t, true)))
	})
}

func Test_remainingBranches(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"読めない":       `{`,
		"行が無い":       `{"deploy": []}`,
		"branch が違う": `{"deploy": [{"branch": "dev", "env": "admin", "release_base": true}]}`,
		"env が違う":    `{"deploy": [{"branch": "admin", "env": "dev", "release_base": true}]}`,
		"後ろに余りが在る":   `{"deploy": [{"branch": "admin", "env": "admin", "release_base": true}, {"branch": "develop", "env": "dev"}]}`,
		"after が残った": `{"deploy": [{"branch": "admin", "env": "admin", "release_base": true, "after": ["develop"]}]}`,
	} {
		t.Run(name+"なら所見になる", func(t *testing.T) {
			t.Parallel()
			assert.Len(t, remainingBranches(tree{branchesFile: body}), 1)
		})
	}
}

func Test_remainingMock(t *testing.T) {
	t.Parallel()

	t.Run("dir の違いを名指す", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, joined(remainingMock(swap(t, sample(t, true), policyDeclFile, "env/admin/identity", "env/admin"))), "dir が env/admin です")
		assert.Len(t, remainingMock(tree{}), 1)
	})

	t.Run("root の key の名前だけが違っても名指す", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, joined(remainingMock(swap(t, sample(t, true), policyDeclFile, "\"env-admin-identity\"", "\"other\""))), "一覧に無い other")
	})
}

func Test_remainingCalls(t *testing.T) {
	t.Parallel()

	t.Run("読めない root の .tf は所見になる", func(t *testing.T) {
		t.Parallel()
		assert.Len(t, remainingCalls(tree{"env/admin/main.tf": "a {"}), 1)
	})

	t.Run(".tf でないファイルは読まない", func(t *testing.T) {
		t.Parallel()
		s := sample(t, true)
		want := remainingCalls(s)
		s["env/admin/README.md"] = "# a {"
		assert.Equal(t, want, remainingCalls(s))
	})
}

func Test_remainingPolicies(t *testing.T) {
	t.Parallel()

	t.Run("メンバーの一覧が残れば名指す", func(t *testing.T) {
		t.Parallel()
		s := sample(t, true)
		s[makeFile] += "POLICY_NAMESPACES_DEV_IDENTITY := plan.a\n"
		assert.Equal(t, "ci.mk の Policy の一覧: 一覧に無い DEV_IDENTITY が在ります", joined(remainingPolicies(s)))
	})

	t.Run("後ろで別の書き方で上書きすれば、2度の代入として落ちる", func(t *testing.T) {
		t.Parallel()
		s := sample(t, true)
		s[makeFile] += "override POLICY_NAMESPACES_ADMIN_WORKLOAD =\n"
		assert.Contains(t, joined(remainingPolicies(s)), "ADMIN_WORKLOAD に2度代入しています")
	})

	t.Run("一覧が1つも無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, joined(remainingPolicies(tree{})), "ADMIN_IDENTITY がありません")
	})

	t.Run("一覧を2度の代入に分ければ、後の1つだけを読んで落ちる", func(t *testing.T) {
		t.Parallel()
		s := sample(t, true)
		all := wantPolicies["ADMIN_IDENTITY"]
		s = swap(t, s, makeFile, strings.Join(all, " "), all[0]+"\nPOLICY_NAMESPACES_ADMIN_IDENTITY := "+strings.Join(all[1:], " "))
		got := joined(remainingPolicies(s))
		assert.Contains(t, got, "ADMIN_IDENTITY に2度代入しています")
		assert.Contains(t, got, all[0]+" がありません")
	})
}

func Test_remainingValues(t *testing.T) {
	t.Parallel()

	t.Run("pending_envs の不足と、ほかの usecase の except を名指す", func(t *testing.T) {
		t.Parallel()
		s := sample(t, true)
		s[rootDeclFile] = `{"root_decl": {"pending_envs": ["dev"], "required_callers": {"finops": {"except": ["admin"]}}}}`
		got := joined(remainingValues(s))
		assert.Contains(t, got, "pending_envs: prd がありません")
		assert.Contains(t, got, "finops の except: 一覧に無い admin")
		assert.Contains(t, got, "account-baseline がありません")
		assert.Contains(t, joined(remainingValues(tree{})), rootDeclFile+": 読めません")
	})

	t.Run("拒否を確かめ始める時点が1つも読めなければ、3種別を名指す", func(t *testing.T) {
		t.Parallel()
		s := sample(t, true)
		delete(s, registryFile)
		got := joined(remainingValues(s))
		assert.Contains(t, got, "ops-apply=DeniedAfterStage2 がありません")
		assert.Contains(t, got, "ops-verify=DeniedAfterStage2 がありません")
	})
}
