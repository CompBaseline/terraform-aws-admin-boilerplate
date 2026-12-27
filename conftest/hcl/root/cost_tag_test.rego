package root

# RT501（コスト配分タグを有効にする段階の入力の組）。mgmt が管理アカウントで、b2 が権限を付け、f が resource を作る。
cost_tag_decl := object.union(fixture_decl, {
	"required_callers": {"w": {"except": ["mgmt"]}, "f": {"except": []}},
	"cost_allocation_tag": {"input": "cost_tag", "permission": "b2", "resource": "f"},
})

cost_tag_all(name) := denies_with(fx(name), listed_of(fx(name)), counts_of(fx(name)), cost_tag_decl)

cost_tag_denies(name) := with_id(cost_tag_all(name), "RT501")

cost_tag_not_literal(path, name) := sprintf("RT501 [コスト配分タグの入力] %s の module.%s の cost_tag が無いか、参照や関数の呼び出しを含まない true か false ではありません（宣言 cost_allocation_tag）", [path, name])

cost_tag_outside(path, name) := sprintf("RT501 [コスト配分タグの入力] %s の module.%s の cost_tag が true です。true にできるのは管理アカウント（mgmt）の root だけです（宣言 cost_allocation_tag）", [path, name])

cost_tag_workload_only := "RT501 [コスト配分タグの入力] env/mgmt/main.tf の module.f の cost_tag が true なのに、env/mgmt/identity の b2 の呼び出しが true ではありません。apply の role が権限を持たないまま、作成か削除に進みます"

cost_tag_calls_msg(dir, usecase, n) := sprintf("RT501 [コスト配分タグの入力] 管理アカウントの root %s が usecases/%s を %d 回呼びます（1回を期待。宣言 cost_allocation_tag）", [dir, usecase, n])

test_RT501_allow_both_false if {
	count(cost_tag_all("RT501_allow_both_false")) == 0
}

# 有効にする前と終えた後の途中の形。置き去りになっても、この検査は落とさない。
test_RT501_allow_identity_only if {
	count(cost_tag_all("RT501_allow_identity_only")) == 0
}

test_RT501_allow_both_true if {
	count(cost_tag_all("RT501_allow_both_true")) == 0
}

test_RT501_deny_missing if {
	cost_tag_denies("RT501_deny_missing") == {
		cost_tag_not_literal("env/mem/identity/main.tf", "b2"),
		cost_tag_not_literal("env/mem/main.tf", "f"),
		cost_tag_not_literal("env/mgmt/identity/main.tf", "b2"),
		cost_tag_not_literal("env/mgmt/main.tf", "f"),
	}
}

test_RT501_deny_not_literal if {
	cost_tag_denies("RT501_deny_not_literal") == {
		cost_tag_not_literal("env/mem/identity/main.tf", "b2"),
		cost_tag_not_literal("env/mem/main.tf", "f"),
		cost_tag_not_literal("env/mgmt/identity/main.tf", "b2"),
		cost_tag_not_literal("env/mgmt/main.tf", "f"),
	}
}

test_RT501_deny_true_outside_management if {
	cost_tag_denies("RT501_deny_true_outside_management") == {
		cost_tag_outside("env/mem/identity/main.tf", "b2"),
		cost_tag_outside("env/mem/main.tf", "f"),
	}
}

test_RT501_deny_workload_only if {
	cost_tag_denies("RT501_deny_workload_only") == {cost_tag_workload_only}
}

test_RT501_deny_workload_true_identity_missing if {
	cost_tag_denies("RT501_deny_workload_true_identity_missing") == {
		cost_tag_not_literal("env/mgmt/identity/main.tf", "b2"),
		cost_tag_workload_only,
	}
}

test_RT501_deny_no_management_workload_root if {
	cost_tag_denies("RT501_deny_no_management_workload_root") == {cost_tag_calls_msg("env/mgmt", "f", 0)}
}

test_RT501_deny_management_workload_without_call if {
	cost_tag_denies("RT501_deny_management_workload_without_call") == {cost_tag_calls_msg("env/mgmt", "f", 0)}
}

# Terraform が構成として読まないファイルの呼び出しは数えない。
test_RT501_deny_management_workload_call_in_ignored_file if {
	cost_tag_denies("RT501_deny_management_workload_call_in_ignored_file") == {cost_tag_calls_msg("env/mgmt", "f", 0)}
}

test_RT501_deny_management_identity_without_call if {
	cost_tag_denies("RT501_deny_management_identity_without_call") == {cost_tag_calls_msg("env/mgmt/identity", "b2", 0)}
}

test_RT501_deny_two_management_identity_calls if {
	cost_tag_denies("RT501_deny_two_management_identity_calls") == {cost_tag_calls_msg("env/mgmt/identity", "b2", 2)}
}

# 宣言に cost_allocation_tag が無ければ、RT501 は何も見ない（実際の宣言に在ることは env/admin/tests/finops_wiring.tftest.hcl が見る）。
test_RT501_allow_without_decl if {
	count(with_id(denies(fx("RT501_deny_workload_only")), "RT501")) == 0
}

# --- RT001（cost_allocation_tag） ---

test_RT001_allow_cost_allocation_tag if {
	count(with_id(cost_tag_all("RT501_allow_both_false"), "RT001")) == 0
}

test_RT001_deny_cost_allocation_tag_shapes if {
	every v in [
		null,
		[],
		{},
		{"input": "cost_tag", "permission": "b2"},
		{"input": "cost_tag", "permission": "b2", "resource": "f", "extra": 1},
		{"input": "", "permission": "b2", "resource": "f"},
		{"input": 1, "permission": "b2", "resource": "f"},
		{"input": "cost_tag", "permission": "c", "resource": "f"},
		{"input": "cost_tag", "permission": "typo", "resource": "f"},
		{"input": "cost_tag", "permission": "b2", "resource": "typo"},
	] {
		doc := fx("RT501_allow_both_false")
		d := object.union(object.remove(cost_tag_decl, ["cost_allocation_tag"]), {"cost_allocation_tag": v})
		some m in with_id(denies_with(doc, listed_of(doc), counts_of(doc), d), "RT001")
		contains(m, "cost_allocation_tag が、input")
	}
}
