# 段4 の実行者の例外（PLAN-SBW-13。state-backend/ADR-0104 決定7）のテスト。入力は、CI が渡す1つの root の plan の形で組む。
package plan.state_backend_write_deny_test

import data.plan.fixture
import data.plan.state_backend_write_deny as p

executor_name := "tabp-bootstrap"

executor := user_arn("tabp-bootstrap")

# user_arn は、apply の role と同じアカウントの、名前（path を含んでよい）が name の user の ARN。
user_arn(name) := strings.replace_n({"role/tabp-admin-ci-apply": sprintf("user/%s", [name])}, a)

other_user := user_arn("other")

policy_address := "module.s.module.s3.aws_s3_bucket_policy.this"

encryption_except(arn) := json.patch(other_than_kms, [{"op": "add", "path": "/Condition/ArnNotEquals", "value": {"aws:PrincipalArn": arn}}])

encryption_except_source := json.patch(encryption_except(executor), [{"op": "add", "path": "/Condition/ArnNotEquals/aws:SourceArn", "value": executor}])

# modules/s3 が bootstrap_executor を受けたときの文の並び。末尾の2つが実行者を閉じ込める文。
executor_statements_for(arn) := array.concat(
	replace(replace(valid_statements, 1, others([a, ai, u, wu, arn])), 8, encryption_except(arn)),
	[outside(arn, identity_keys), actions_of(arn, identity_keys, apply_denied)],
)

executor_statements := executor_statements_for(executor)

outside_at := count(valid_statements)

# object.union は入れ子も合わせるので、置き換える key は先に外す。
with_change(rc, change) := object.union(object.remove(rc, ["change"]), {"change": change})

changed_at(rc, address, _) := rc if rc.address != address

changed_at(rc, address, values) := with_change(rc, object.union(object.remove(rc.change, object.keys(values)), values)) if rc.address == address

with_values(rcs, address, values) := [changed_at(rc, address, values) | some rc in rcs]

root_rcs(statements, actions) := with_values(
	[rc |
		some f in input_with(statements, valid_key_statements)
		some rc in f.contents.resource_changes
	],
	policy_address, {"actions": actions},
)

root_plan(file, rcs) := [{"path": file, "contents": {"plan_format_version": "1.2", "resource_changes": rcs}}]

executor_messages(name, inp) := executor_messages_with(name, inp, decl)

executor_messages_with(name, inp, base) := msgs if {
	d := object.union(object.remove(data.policy_plan, ["deployment_identity", "state_backend", "bootstrap_executor_user_name"]), object.union(base, {"bootstrap_executor_user_name": name}))
	msgs := p.deny with input as inp with data.policy_plan as d
}

admin_messages(name, statements, actions) := executor_messages(name, root_plan("input/admin-identity.json", root_rcs(statements, actions)))

test_pass_executor_declared_unchanged if {
	count(admin_messages(executor_name, executor_statements, ["no-op"])) == 0
}

test_pass_executor_absent if {
	every actions in [["no-op"], ["update"], ["create"]] {
		count(admin_messages(null, valid_statements, actions)) == 0
	}
}

# 宣言が null なら、変更の無い plan でも落ちる。
test_violation_executor_undeclared if {
	every actions in [["no-op"], ["update"], ["create"]] {
		msgs := admin_messages(null, executor_statements, actions)
		fixture.has("[PLAN-SBW-01]", msgs)
		fixture.has("[PLAN-SBW-02]", msgs)
		fixture.has("[PLAN-SBW-04]", msgs)
		fixture.has("[PLAN-SBW-07]", msgs)
	}
}

test_violation_executor_declared_but_absent if {
	msgs := admin_messages(executor_name, valid_statements, ["no-op"])
	fixture.has("[PLAN-SBW-13] state Bucket の Bucket Policy で IAM user を名指す文が 0 件です", msgs)
	fixture.has("[PLAN-SBW-01]", msgs)
	fixture.has("[PLAN-SBW-04]", msgs)
	fixture.has("[PLAN-SBW-07]", msgs)
}

changed := "[PLAN-SBW-13] 段4 の実行者 \"tabp-bootstrap\" を宣言している間は、state Bucket の Bucket Policy"

# 例外を足し直す変更も、例外を変えない変更も、宣言している間は受けない。
test_violation_executor_policy_changed if {
	every actions in [["update"], ["create"], ["delete", "create"], ["create", "delete"], ["read"], ["forget"], [], null, "no-op", ["no-op", "update"]] {
		fixture.has(changed, admin_messages(executor_name, executor_statements, actions))
	}
}

test_violation_executor_policy_rows if {
	rcs := root_rcs(executor_statements, ["no-op"])
	row := [rc | some rc in rcs; rc.address == policy_address][0]
	without_row := [rc | some rc in rcs; rc.address != policy_address]
	every broken in [
		without_row,
		array.concat(rcs, [row]),
		array.concat(rcs, [with_change(row, {"actions": ["delete"], "before": {}, "after": null, "after_unknown": {}})]),
		array.concat(rcs, [with_change(row, object.union(object.remove(row.change, ["actions"]), {"actions": ["update"]}))]),
		array.concat(without_row, [object.remove(row, ["change"])]),
		array.concat(without_row, [with_change(row, object.remove(row.change, ["actions"]))]),
	] {
		fixture.has(changed, executor_messages(executor_name, root_plan("input/admin-identity.json", broken)))
	}
}

# no-op でも、文書を読めなければ落ちる。
test_violation_executor_policy_unreadable if {
	rcs := root_rcs(executor_statements, ["no-op"])
	without_row := [rc | some rc in rcs; rc.address != policy_address]
	row := [rc | some rc in rcs; rc.address == policy_address][0]
	every after in [{}, {"policy": null}, {"policy": "not json"}] {
		broken := array.concat(without_row, [with_change(row, {"actions": ["no-op"], "after": after, "after_unknown": {"policy": true}})])
		fixture.has("[PLAN-SBW-00]", executor_messages(executor_name, root_plan("input/admin-identity.json", broken)))
	}
}

confined_elsewhere := executor_statements_for(other_user)

rule_of := {1: "[PLAN-SBW-01]", 8: "[PLAN-SBW-07]", outside_at: "[PLAN-SBW-04]", outside_at + 1: "[PLAN-SBW-04]"}

# 4つの文のどれか1つだけの、欠け・別人・余分な user。
test_violation_executor_one_statement_differs if {
	every i, s in {
		1: [others([a, ai, u, wu]), others([a, ai, u, wu, other_user]), others([a, ai, u, wu, executor, other_user])],
		8: [other_than_kms, encryption_except(other_user), encryption_except([executor, other_user]), encryption_except([executor, a]), encryption_except_source],
		outside_at: [outside(other_user, identity_keys), outside([executor, other_user], identity_keys)],
		outside_at + 1: [actions_of(other_user, identity_keys, apply_denied), actions_of([executor, other_user], identity_keys, apply_denied)],
	} {
		every x in s {
			fixture.has(rule_of[i], admin_messages(executor_name, replace(executor_statements, i, x), ["no-op"]))
		}
	}
	every i in [1, 8, outside_at, outside_at + 1] {
		msgs := admin_messages(executor_name, remove(executor_statements, i), ["no-op"])
		fixture.has(rule_of[i], msgs)
		fixture.has("[PLAN-SBW-13] state Bucket の Bucket Policy で IAM user を名指す文が 3 件です", msgs)
	}
}

# 同じ文を2つ置く形は、文の集合を読む規則からは見えない。
test_violation_executor_statement_repeated if {
	every i in [1, 8, outside_at, outside_at + 1] {
		msgs := admin_messages(executor_name, array.concat(executor_statements, [executor_statements[i]]), ["no-op"])
		fixture.has("[PLAN-SBW-13] state Bucket の Bucket Policy で IAM user を名指す文が 5 件です", msgs)
	}
}

# user を名指す場所は aws:PrincipalArn に限らない。
test_violation_executor_user_outside_principal_arn if {
	extra := {"Sid": "Extra", "Effect": "Deny", "Principal": "*", "Action": "s3:PutObject", "Resource": sprintf("%s/*", [b]), "Condition": {"ArnEquals": {"aws:SourceArn": other_user}}}
	msgs := admin_messages(executor_name, array.concat(executor_statements, [extra]), ["no-op"])
	fixture.has("[PLAN-SBW-13] state Bucket の Bucket Policy で IAM user を名指す文が 5 件です", msgs)
	fixture.has("[PLAN-SBW-13] state Bucket の Bucket Policy が、宣言した段4 の実行者", msgs)
}

test_violation_executor_other_users if {
	every arn in [
		other_user,
		user_arn("bootstrap/tabp-bootstrap"),
		strings.replace_n({split(executor, ":")[4]: strings.reverse(split(executor, ":")[4])}, executor),
		strings.replace_n({"arn:aws:": "arn:aws-cn:"}, executor),
		user_arn("tabp-*"),
		user_arn("Tabp-bootstrap"),
	] {
		msgs := admin_messages(executor_name, executor_statements_for(arn), ["no-op"])
		fixture.has("[PLAN-SBW-13] state Bucket の Bucket Policy が、宣言した段4 の実行者", msgs)
		fixture.has("[PLAN-SBW-02]", msgs)
	}
}

# 実行者が書けるのは identity の state と lock だけで、操作は apply の role と同じ。
test_violation_executor_scope if {
	every pair in [
		[outside(executor, workload_keys), actions_of(executor, workload_keys, apply_denied)],
		[outside(executor, array.concat(identity_keys, workload_keys)), actions_of(executor, array.concat(identity_keys, workload_keys), apply_denied)],
		[outside(executor, lock_keys), actions_of(executor, lock_keys, apply_denied)],
		[outside(executor, identity_keys), actions_of(executor, identity_keys, unlock_denied)],
		[outside(executor, identity_keys), actions_of(executor, identity_keys, ["s3:ReplicateObject"])],
	] {
		s := replace(replace(executor_statements, outside_at, pair[0]), outside_at + 1, pair[1])
		fixture.has("[PLAN-SBW-04]", admin_messages(executor_name, s, ["no-op"]))
	}
	fixture.has("[PLAN-SBW-05]", admin_messages(executor_name, replace(executor_statements, outside_at, outside(executor, workload_keys)), ["no-op"]))
}

test_violation_executor_instead_of_role if {
	fixture.has("[PLAN-SBW-01]", admin_messages(executor_name, replace(executor_statements, 1, others([a, u, wu, executor])), ["no-op"]))
}

# 例外は管理アカウントの state の Bucket だけのもので、同じ plan の中のメンバーの Bucket には無い。
test_violation_executor_in_member_instance if {
	count(member_executor_messages(valid_statements)) == 0
	fixture.has("[PLAN-SBW-02]", member_executor_messages(executor_statements))
}

# member_noop はアカウントもメンバーのものに替えるので、管理アカウントの実行者の ARN に戻す。
test_violation_management_executor_in_member_instance if {
	rcs := json.unmarshal(strings.replace_n({member_of(executor): executor}, json.marshal(member_noop(executor_statements, valid_key_statements))))
	fixture.has("[PLAN-SBW-02]", member_rcs_messages(rcs))
}

member_executor_messages(statements) := member_rcs_messages(member_noop(statements, valid_key_statements))

member_rcs_messages(rcs) := executor_messages_with(
	executor_name,
	[admin_identity(array.concat(root_rcs(executor_statements, ["no-op"]), rcs))],
	with_instances([security]),
)

# 宣言が在っても、管理アカウントの identity root の plan 1件だけの入力のほかでは、例外を受けない。
test_violation_executor_in_other_input if {
	rcs := root_rcs(executor_statements, ["no-op"])
	every inp in [
		root_plan("input/dev-identity.json", rcs),
		root_plan("input/admin-workload.json", rcs),
		root_plan("env-admin-identity.json", rcs),
		array.concat(root_plan("input/admin-identity.json", rcs), root_plan("input/dev-identity.json", [])),
		array.concat(root_plan("a/admin-identity.json", rcs), root_plan("b/admin-identity.json", [])),
		input_with(executor_statements, valid_key_statements),
	] {
		msgs := executor_messages(executor_name, inp)
		fixture.has("[PLAN-SBW-01]", msgs)
		fixture.has("[PLAN-SBW-02]", msgs)
	}
}

# 宣言が在っても、実行者のいない別の root と reference の判定は変わらない。
test_pass_executor_declared_other_input if {
	count(executor_messages(executor_name, input_with(valid_statements, valid_key_statements))) == 0
	count(executor_messages(executor_name, root_plan("input/dev-identity.json", root_rcs(valid_statements, ["update"])))) == 0
}

test_violation_executor_declaration_malformed if {
	every v in ["", "a/b", executor, "a*", 1, true, false, [executor_name], {"name": executor_name}] {
		msgs := admin_messages(v, executor_statements, ["no-op"])
		fixture.has("[PLAN-SBW-13] data.policy_plan.bootstrap_executor_user_name", msgs)
		fixture.has("[PLAN-SBW-02]", msgs)
	}
	without := object.union(object.remove(data.policy_plan, ["deployment_identity", "state_backend", "bootstrap_executor_user_name"]), decl)
	msgs := p.deny with input as input_with(valid_statements, valid_key_statements) with data.policy_plan as without
	msgs == {"[PLAN-SBW-13] data.policy_plan.bootstrap_executor_user_name が宣言に無いか、null でも path の無い IAM user の名前（英数字と +=,.@_- の64文字まで）でもありません"}
}

test_violation_executor_account_unreadable if {
	rcs := with_values(root_rcs(executor_statements, ["no-op"]), "module.d.aws_iam_role.apply_identity", {"after": {}})
	fixture.has("[PLAN-SBW-13] 段4 の実行者 \"tabp-bootstrap\" の ARN を組むアカウントを", executor_messages(executor_name, root_plan("input/admin-identity.json", rcs)))
}
