package root

# RT602（立ち上げの段1〜4 の間だけの値）。木は pending_envs_test.rego の stage が作る。

null_expr := {"kind": "literal", "value": null}

name_expr := {"kind": "literal", "value": "bootstrap-executor"}

bool_expr(b) := {"kind": "literal", "value": b}

not_stage_locals(b) if b.type != "locals"

not_stage_locals(b) if b.file != admin_identity

with_stage(doc, attrs) := object.union(doc, {"blocks": array.concat(
	[b | some b in doc.blocks; not_stage_locals(b)],
	[stage_block(admin_identity, attrs)],
)})

with_values(doc, executor, enabled) := with_stage(doc, [
	stage_local("bootstrap_executor_user_name", executor),
	stage_local("identity_center_enabled", enabled),
])

rt602(doc, d) := with_id(denies_with(doc, listed_of(doc), counts_of(doc), d), "RT602")

no_members := stage({})

all_pending := pending_decl(members)

complete_tree := stage({"placed": members})

test_RT602_allow_complete_tree if {
	count(rt602(complete_tree, full_decl)) == 0
}

test_RT602_allow_starting_tree if {
	count(rt602(with_values(no_members, null_expr, bool_expr(false)), all_pending)) == 0
	count(rt602(with_values(no_members, null_expr, bool_expr(true)), all_pending)) == 0
}

test_RT602_allow_executor_in_starting_tree if {
	count(rt602(with_values(no_members, name_expr, bool_expr(false)), all_pending)) == 0
}

# 立ち上げを始めて root をまだ置いていないメンバーが在る木も、メンバーの root の無い木である。
test_RT602_allow_bootstrapping_without_member_roots if {
	started := stage({"boot": ["log-archive"], "temps": ["log-archive"]})
	count(rt602(with_values(started, name_expr, bool_expr(false)), all_pending)) == 0
}

# 同じ名前の local は、管理アカウントの identity root のものだけを読む。
test_RT602_allow_same_local_in_other_roots if {
	others := [stage_block(f, [
		stage_local("bootstrap_executor_user_name", name_expr),
		stage_local("identity_center_enabled", bool_expr(false)),
	]) | some f in ["env/admin/main.tf", "env/dev/identity/main.tf"]]
	doc := object.union(complete_tree, {"blocks": array.concat(complete_tree.blocks, others)})
	count(rt602(doc, full_decl)) == 0
}

# どのメンバーのどちらの root でも、1つ在るだけで2つの値の両方を落とす。
test_RT602_deny_any_member_root if {
	every e in members {
		every kind in ["", "/identity"] {
			doc := with_file(with_values(no_members, name_expr, bool_expr(false)), sprintf("env/%s%s/main.tf", [e, kind]))
			count(rt602(doc, all_pending)) == 2
		}
	}
}

# 宣言が知らない env の root も、管理アカウントの外の root として数える。
test_RT602_deny_unknown_env_root if {
	doc := with_file(with_values(no_members, name_expr, bool_expr(false)), "env/extra/main.tf")
	count(rt602(doc, all_pending)) == 2
}

with_file(doc, path) := object.union(doc, {"files": array.concat(doc.files, [{"path": path, "parsed": true}])})

test_RT602_deny_partial_pending if {
	every e in members {
		some_pending := pending_decl([m | some m in members; m != e])
		count(rt602(with_values(no_members, name_expr, bool_expr(false)), some_pending)) == 2
	}
}

test_RT602_deny_without_pending if {
	count(rt602(with_values(no_members, name_expr, bool_expr(false)), full_decl)) == 2
}

test_RT602_deny_complete_tree_disabled if {
	msgs := rt602(with_values(complete_tree, null_expr, bool_expr(false)), full_decl)
	count(msgs) == 1
	some m in msgs
	contains(m, "local.identity_center_enabled が false です")
}

test_RT602_deny_executor_with_identity_center if {
	msgs := rt602(with_values(no_members, name_expr, bool_expr(true)), all_pending)
	count(msgs) == 1
	some m in msgs
	contains(m, "local.bootstrap_executor_user_name が null ではありません")
}

unreadable_exprs := [
	{"kind": "traversal", "root": "var", "steps": [{"kind": "attr", "name": "x"}]},
	{"kind": "literal", "value": 1},
	{"kind": "literal", "value": []},
	{"kind": "literal", "value": {}},
]

test_RT602_deny_unreadable_values if {
	every e in array.concat(unreadable_exprs, [name_expr, null_expr]) {
		count(rt602(with_values(no_members, null_expr, e), all_pending)) == 1
	}
	every e in array.concat(unreadable_exprs, [bool_expr(false)]) {
		count(rt602(with_values(no_members, e, bool_expr(false)), all_pending)) == 1
	}
}

test_RT602_deny_executor_with_unreadable_enabled if {
	count(rt602(with_values(no_members, name_expr, unreadable_exprs[0]), all_pending)) == 2
}

test_RT602_deny_missing_locals if {
	msgs := rt602(with_stage(complete_tree, []), full_decl)
	count(msgs) == 2
	every m in msgs {
		contains(m, "ちょうど1つではありません（0 個）")
	}
}

test_RT602_deny_duplicate_locals if {
	msgs := rt602(
		with_stage(no_members, [
			stage_local("bootstrap_executor_user_name", null_expr),
			stage_local("bootstrap_executor_user_name", name_expr),
			stage_local("identity_center_enabled", bool_expr(true)),
			stage_local("identity_center_enabled", bool_expr(false)),
		]),
		all_pending,
	)
	count(msgs) == 2
	every m in msgs {
		contains(m, "ちょうど1つではありません（2 個）")
	}
}

# object の中の同じ名前の鍵は、local ではない。
test_RT602_allow_same_name_inside_object if {
	inner := object.union(stage_local("identity_center_enabled", bool_expr(false)), {"parent": 0})
	doc := with_stage(complete_tree, [
		stage_local("bootstrap_executor_user_name", null_expr),
		stage_local("identity_center_enabled", bool_expr(true)),
		inner,
	])
	count(rt602(doc, full_decl)) == 0
}

test_RT602_deny_locals_only_in_ignored_file if {
	ignored := "env/admin/identity/.main.tf"
	doc := with_file(with_values(no_members, null_expr, bool_expr(true)), ignored)
	moved := object.union(doc, {"blocks": [moved_block(b, ignored) | some b in doc.blocks]})
	count(rt602(moved, all_pending)) == 2
}

moved_block(b, file) := object.union(b, {"file": file}) if not not_stage_locals(b)

moved_block(b, _) := b if not_stage_locals(b)
