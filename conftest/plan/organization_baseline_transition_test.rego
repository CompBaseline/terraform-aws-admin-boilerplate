package plan.organization_baseline_transition_test

import data.plan.organization_baseline_transition as p

base := "module.organization_baseline.module.organization."

org_addr := concat("", [base, "aws_organizations_organization.this"])

policy_addr(key) := sprintf("%saws_organizations_policy.this[%q]", [base, key])

ou_addrs := {
	"Security": concat("", [base, "aws_organizations_organizational_unit.top[\"Security\"]"]),
	"Workloads": concat("", [base, "aws_organizations_organizational_unit.top[\"Workloads\"]"]),
	"Prod": concat("", [base, "aws_organizations_organizational_unit.workloads[\"Prod\"]"]),
	"NonProd": concat("", [base, "aws_organizations_organizational_unit.workloads[\"NonProd\"]"]),
}

ou_ids := {"Security": "ou-ab12-sec00001", "Workloads": "ou-ab12-top00001", "Prod": "ou-ab12-prd00001", "NonProd": "ou-ab12-npd00001"}

decl := {"organization_baseline": {
	"organization": org_addr,
	"organizational_units": ou_addrs,
	"policies": {k: policy_addr(k) | some k in ["preview-scp", "preview-rcp", "owner-scp", "owner-rcp", "deny-bootstrap-role"]},
	"accounts": {env: {"address": account_addr(env), "ou": ou} | some env, ou in {"prd": "Prod", "dev": "NonProd", "new": "NonProd"}},
	"prod_without_preview": [],
}}

account_addr(env) := sprintf("%saws_organizations_account.this[%q]", [base, env])

with_exceptions(es) := object.union(decl, {"organization_baseline": {"prod_without_preview": es}})

exception := {"policy": "owner-scp", "statement": "New", "reason": "公開された弱点を塞ぐ", "issue": 1}

kept := {"Sid": "Kept", "Effect": "Deny", "Action": ["a:One", "a:Two"], "Resource": "*", "Condition": {"ArnNotLike": {"aws:PrincipalArn": ["arn:x", "arn:y"]}}}

new_statement := {"Sid": "New", "Effect": "Deny", "Action": "b:Stop", "Resource": "*"}

change(address, type, before, after) := {"address": address, "type": type, "mode": "managed", "change": {"actions": actions(before, after), "before": before, "after": after, "after_unknown": {}}}

actions(before, after) := ["no-op"] if before == after

actions(before, after) := ["create"] if {
	before == null
	after != null
}

actions(before, after) := ["delete"] if {
	before != null
	after == null
}

actions(before, after) := ["update"] if {
	before != null
	after != null
	before != after
}

policy_values(_, _, null) := null

policy_values(key, type, statements) := {"id": concat("", ["p-", key]), "type": type, "content": json.marshal({"Version": "2012-10-17", "Statement": statements})} if statements != null

policy(key, type, before, after) := change(policy_addr(key), "aws_organizations_policy", policy_values(key, type, before), policy_values(key, type, after))

scp(key, before, after) := policy(key, "SERVICE_CONTROL_POLICY", before, after)

rcp(key, before, after) := policy(key, "RESOURCE_CONTROL_POLICY", before, after)

attach(key, target) := attach_change(key, target, true, true)

attach_change(key, target, before, after) := attachment(key, target, attach_values(key, target, before), attach_values(key, target, after))

attachment(key, target, before, after) := object.union(
	change(sprintf("%saws_organizations_policy_attachment.this[%q]", [base, concat("/", [key, target])]), "aws_organizations_policy_attachment", before, after),
	{"index": concat("/", [key, target])},
)

attach_values(key, target, true) := {"policy_id": concat("", ["p-", key]), "target_id": object.get(ou_ids, target, target)}

attach_values(_, _, false) := null

same(address, type, values) := change(address, type, values, values)

frame := array.concat(
	[
		same(org_addr, "aws_organizations_organization", org_values),
		account("prd", "prd-account", "Prod"),
		account("dev", "dev-account", "NonProd"),
	],
	[same(a, "aws_organizations_organizational_unit", {"id": ou_ids[n]}) | some n, a in ou_addrs],
)

org_values := {"id": "o-exampleorg1", "master_account_id": "management-account", "roots": [{"id": "r-ab12"}]}

account(env, id, ou) := same(account_addr(env), "aws_organizations_account", {"id": id, "parent_id": ou_ids[ou]})

attached := [attach("preview-scp", "NonProd"), attach("preview-rcp", "NonProd"), attach("owner-scp", "Security"), attach("owner-scp", "Workloads"), attach("owner-rcp", "Workloads")]

previews_idle := [scp("preview-scp", [kept], [kept]), rcp("preview-rcp", [kept], [kept])]

owners_same := [scp("owner-scp", [kept], [kept]), rcp("owner-rcp", [kept], [kept])]

prior_of(changes) := {"values": {"root_module": {"child_modules": [{"resources": [
{"address": rc.address, "type": rc.type, "mode": "managed", "values": rc.change.before} |
	some rc in changes
	rc.change.before != null
]}]}}}

file(changes) := [{"path": "admin-identity.json", "contents": {"resource_changes": changes, "prior_state": prior_of(changes)}}]

plan(policies) := file(array.concat(array.concat(frame, attached), policies))

has(msgs, id) if {
	some m in msgs
	startswith(m, id)
}

only(msgs, id) if {
	count(msgs) > 0
	every m in msgs {
		startswith(m, id)
	}
}

test_pass_no_change if {
	count(p.deny) == 0 with input as plan(array.concat(previews_idle, owners_same)) with data.policy_plan as decl
}

test_pass_statement_added_to_preview if {
	in_plan := plan(array.concat([scp("preview-scp", [kept], [new_statement]), rcp("preview-rcp", [kept], [new_statement])], owners_same))
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}

test_pass_previewed_statement_added_to_owner if {
	in_plan := plan([
		scp("preview-scp", [new_statement], [new_statement]), rcp("preview-rcp", [new_statement], [new_statement]),
		scp("owner-scp", [kept], [kept, new_statement]), rcp("owner-rcp", [kept], [kept, new_statement]),
	])
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}

# Sid・1つだけの値の書き方・Action の大文字小文字が違っても、同じ文と読む。
test_pass_previewed_statement_in_another_spelling if {
	spelled := {"Sid": "Other", "Effect": "Deny", "Action": ["B:stop"], "Resource": ["*"]}
	in_plan := plan([scp("preview-scp", [spelled], [spelled]), previews_idle[1], scp("owner-scp", [kept], [new_statement, kept]), owners_same[1]])
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}

test_pass_preview_emptied_after_owner_holds_statement if {
	in_plan := plan([scp("preview-scp", [new_statement], [kept]), previews_idle[1], scp("owner-scp", [kept, new_statement], [kept, new_statement]), owners_same[1]])
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}

owner_change(before, after) := plan([previews_idle[0], previews_idle[1], scp("owner-scp", before, after), owners_same[1]])

test_violation_statement_without_preview if {
	only(p.deny, "[PLAN-OBT-01] admin-identity.json: owner-scp の文 \"New\"") with input as owner_change([kept], [kept, new_statement]) with data.policy_plan as decl
	renamed := object.union(new_statement, {"Sid": "Renamed"})
	only(p.deny, "[PLAN-OBT-01] admin-identity.json: owner-scp の文 \"Renamed\"") with input as owner_change([kept], [kept, renamed]) with data.policy_plan as decl
}

test_violation_rcp_statement_without_preview if {
	in_plan := plan([previews_idle[0], previews_idle[1], owners_same[0], rcp("owner-rcp", [kept], [kept, new_statement])])
	only(p.deny, "[PLAN-OBT-01]") with input as in_plan with data.policy_plan as decl
}

test_violation_previewed_in_the_other_type if {
	in_plan := plan([scp("preview-scp", [new_statement], [new_statement]), previews_idle[1], owners_same[0], rcp("owner-rcp", [kept], [kept, new_statement])])
	only(p.deny, "[PLAN-OBT-01]") with input as in_plan with data.policy_plan as decl
}

test_violation_added_to_preview_and_owner_together if {
	in_plan := plan([scp("preview-scp", [kept], [new_statement]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), owners_same[1]])
	only(p.deny, "[PLAN-OBT-01]") with input as in_plan with data.policy_plan as decl
}

test_violation_moved_from_preview_to_owner if {
	in_plan := plan([scp("preview-scp", [new_statement], [kept]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), owners_same[1]])
	only(p.deny, "[PLAN-OBT-02]") with input as in_plan with data.policy_plan as decl
}

test_violation_preview_not_attached_to_nonprod if {
	detached := [attach("preview-scp", "Security"), attach("preview-rcp", "NonProd"), attach("owner-scp", "Workloads"), attach("owner-rcp", "Workloads")]
	policies := [scp("preview-scp", [new_statement], [new_statement]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), owners_same[1]]
	only(p.deny, "[PLAN-OBT-01]") with input as file(array.concat(array.concat(frame, detached), policies)) with data.policy_plan as decl
}

test_violation_preview_detached_with_owner_change if {
	detached := [attach_change("preview-scp", "NonProd", true, false), attach("preview-rcp", "NonProd"), attach("owner-scp", "Workloads"), attach("owner-rcp", "Workloads")]
	policies := [scp("preview-scp", [new_statement], [new_statement]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), owners_same[1]]
	only(p.deny, "[PLAN-OBT-02]") with input as file(array.concat(array.concat(frame, detached), policies)) with data.policy_plan as decl
}

previewed_change(statement) := plan([scp("preview-scp", [statement], [statement]), previews_idle[1], scp("owner-scp", [kept], [kept, statement]), owners_same[1]])

with_target(part) := object.union(object.remove(new_statement, {"Resource"}), object.union({"Resource": "*"}, part))

# 場所を名指す文は、NonProd に当たるかを決められないので、予告の policy に在っても予告されていない。
test_violation_previewed_statement_names_a_place if {
	named := [
		{"Condition": {"StringEquals": {"aws:ResourceTag/owner": "management-account"}}},
		{"Condition": {"StringEquals": {"aws:ResourceTag/path": "o-exampleorg1/x"}}},
		{"Condition": {"StringLike": {"s3:prefix": "*/ou-ab12-prd00001/*"}}},
		{"Condition": {"StringLike": {"aws:PrincipalOrgPaths": "*prd00001/*"}}},
		{"Condition": {"StringLike": {"aws:ResourceAccount": "66*"}}},
		{"Resource": ["*", "arn:aws:iam::*:role/x-prd-y"]},
		{"Resource": "arn:aws:iam::dev-account:role/x"},
	]
	every part in named {
		only(p.deny, "[PLAN-OBT-01]") with input as previewed_change(with_target(part)) with data.policy_plan as decl
	}
	except_resource := object.union(object.remove(new_statement, {"Resource"}), {"NotResource": "x", "Condition": named[0].Condition})
	only(p.deny, "[PLAN-OBT-01]") with input as previewed_change(except_resource) with data.policy_plan as decl
	common := [
		{"Condition": {"ArnNotLike": {"aws:PrincipalArn": "arn:aws:iam::prd-account:role/x"}}},
		{"Condition": {"StringNotEquals": {"aws:PrincipalAccount": "x"}}},
		{"Condition": {"StringEquals": {"aws:PrincipalOrgID": "o-exampleorg1"}}},
		{"Condition": {"Null": {"aws:PrincipalAccount": "false"}}},
		{"Condition": {"Null": {"aws:PrincipalAccount": "true"}}},
		{"Condition": {"StringLike": {"s3:prefix": "o-reports/*"}}},
		{"Condition": {"StringEquals": {"aws:ResourceTag/team": "ou-sales-east"}}},
		{"Resource": "arn:aws:iam::*:role/x-prdx-dev"},
	]
	every part in common {
		count(p.deny) == 0 with input as previewed_change(with_target(part)) with data.policy_plan as decl
	}
}

# 予告の policy か付けを別の address に作り直す変更は、前のものが先に消えうる。
test_violation_preview_recreated_at_another_address if {
	renamed := object.union(attach_change("preview-scp", "NonProd", false, true), {"address": "x.aws_organizations_policy_attachment.renamed"})
	others := [attach_change("preview-scp", "NonProd", true, false), renamed, attach("preview-rcp", "NonProd"), attach("owner-scp", "Workloads"), attach("owner-rcp", "Workloads")]
	policies := [scp("preview-scp", [new_statement], [new_statement]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), owners_same[1]]
	only(p.deny, "[PLAN-OBT-02]") with input as file(array.concat(array.concat(frame, others), policies)) with data.policy_plan as decl
}

# 昇格の外で書き換わった予告は、予告の証拠にならない。
drifted(address) := json.patch(previewed_change(new_statement), [{"op": "add", "path": "/0/contents/resource_drift", "value": [{"address": address}]}])

test_violation_preview_drifted if {
	every address in [policy_addr("preview-scp"), attached[0].address] {
		only(p.deny, "[PLAN-OBT-02]") with input as drifted(address) with data.policy_plan as decl
	}
	every address in [policy_addr("preview-rcp"), policy_addr("owner-scp"), attached[1].address] {
		count(p.deny) == 0 with input as drifted(address) with data.policy_plan as decl
	}
}

replaced(rc) := object.union(rc, {"change": {"actions": ["delete", "create"]}})

# 予告の policy か付けを置き換える変更は、予告が途切れる。
test_violation_preview_replaced_with_owner_change if {
	preview := scp("preview-scp", [new_statement], [new_statement])
	owner := scp("owner-scp", [kept], [kept, new_statement])
	others := [attach("preview-rcp", "NonProd"), attach("owner-scp", "Workloads"), attach("owner-rcp", "Workloads"), previews_idle[1], owner, owners_same[1]]
	every pair in [[replaced(preview), attach("preview-scp", "NonProd")], [preview, replaced(attach("preview-scp", "NonProd"))]] {
		only(p.deny, "[PLAN-OBT-02]") with input as file(array.concat(array.concat(frame, others), pair)) with data.policy_plan as decl
	}
}

narrowed := {
	"removes_action": object.union(kept, {"Action": "a:One"}),
	"adds_exception": object.union(kept, {"Condition": {"ArnNotLike": {"aws:PrincipalArn": ["arn:x", "arn:y", "arn:z"]}}}),
	"other_case": object.union(object.remove(kept, {"Condition"}), {"Action": ["A:one", "a:TWO"], "Condition": {"arnnotlike": {"AWS:principalarn": ["arn:x", "arn:y"]}}}),
	"narrows_resource": object.union(kept, {"Resource": "arn:aws:s3:::x"}),
	"adds_condition": object.union(kept, {"Condition": {"Null": {"aws:AssumedRoot": "true"}}}),
}

test_pass_statement_narrowed if {
	every _, s in narrowed {
		count(p.deny) == 0 with input as owner_change([kept], [s]) with data.policy_plan as decl
	}
}

two := [
	{"Sid": "A", "Effect": "Deny", "Action": "c:One", "Resource": "r1"},
	{"Sid": "B", "Effect": "Deny", "Action": "c:Two", "Resource": "r2"},
	{"Sid": "C", "Effect": "Deny", "Action": "c:Two", "Resource": "r1"},
]

test_pass_statements_merged if {
	by_action := {"Sid": "M", "Effect": "Deny", "Action": ["c:One", "c:Two"], "Resource": "r1"}
	count(p.deny) == 0 with input as owner_change([two[0], two[2]], [by_action]) with data.policy_plan as decl
	by_resource := {"Sid": "M", "Effect": "Deny", "Action": "c:Two", "Resource": ["r1", "r2"]}
	count(p.deny) == 0 with input as owner_change([two[1], two[2]], [by_resource]) with data.policy_plan as decl
}

test_violation_merge_adds_a_pair if {
	merged := {"Sid": "M", "Effect": "Deny", "Action": ["c:One", "c:Two"], "Resource": ["r1", "r2"]}
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change(two, [merged]) with data.policy_plan as decl
}

test_pass_statement_removed if {
	count(p.deny) == 0 with input as owner_change([kept, new_statement], [kept]) with data.policy_plan as decl
}

widened := {
	"adds_action": object.union(kept, {"Action": ["a:One", "a:Two", "a:Three"]}),
	"replaces_exception": object.union(kept, {"Condition": {"ArnNotLike": {"aws:PrincipalArn": ["arn:x", "arn:z"]}}}),
	"changes_condition_key": object.union(object.remove(kept, {"Condition"}), {"Condition": {"ArnNotLike": {"aws:SourceArn": ["arn:x", "arn:y"]}}}),
	"removes_condition": object.remove(kept, {"Condition"}),
	"widens_pattern": object.union(kept, {"Action": ["a:O*", "a:Two"]}),
	"changes_principal": object.union(kept, {"Principal": "*"}),
	"changes_operator": object.union(object.remove(kept, {"Condition"}), {"Condition": {"StringNotEquals": {"aws:PrincipalArn": ["arn:x", "arn:y"]}}}),
	"action_to_not_action": object.union(object.remove(kept, {"Action"}), {"NotAction": ["a:One", "a:Two"]}),
}

test_violation_statement_changed_not_only_narrowed if {
	every _, s in widened {
		only(p.deny, "[PLAN-OBT-01]") with input as owner_change([kept], [s]) with data.policy_plan as decl
	}
}

on_resources(xs) := object.union(new_statement, {"Resource": xs})

test_resource_reads_as_a_set if {
	count(p.deny) == 0 with input as owner_change([on_resources(["r1", "r2"])], [on_resources(["r1"])]) with data.policy_plan as decl
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([on_resources(["r1"])], [on_resources(["r1", "r2"])]) with data.policy_plan as decl
}

except_actions(xs) := {"Sid": "Except", "Effect": "Deny", "NotAction": xs, "Resource": "*"}

test_not_action_reads_the_other_way if {
	count(p.deny) == 0 with input as owner_change([except_actions(["a:*"])], [except_actions(["a:*", "b:*"])]) with data.policy_plan as decl
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([except_actions(["a:*", "b:*"])], [except_actions(["a:*"])]) with data.policy_plan as decl
}

except_resources(xs) := {"Sid": "Except", "Effect": "Deny", "Action": "a:*", "NotResource": xs}

test_not_resource_reads_the_other_way if {
	count(p.deny) == 0 with input as owner_change([except_resources(["r1"])], [except_resources(["r1", "r2"])]) with data.policy_plan as decl
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([except_resources(["r1", "r2"])], [except_resources(["r1"])]) with data.policy_plan as decl
}

only_for(xs) := object.union(new_statement, {"Condition": {"StringEquals": {"aws:RequestedRegion": xs}}})

# pattern の中の記号と ? を、文字どおりか1字と読む。
pattern(x) := object.union(new_statement, {"Resource": x})

test_pattern_reading if {
	every pair in [["a.b*", "a.bc"], ["a?c*", "abcd"], ["a?c*", "a?c*"], ["*", "a*b"], ["a*c", "abc"], ["a*", "a?"], ["a/*", "a/${aws:PrincipalTag/team}/*"]] {
		count(p.deny) == 0 with input as owner_change([pattern(pair[0])], [pattern(pair[1])]) with data.policy_plan as decl
	}
	every pair in [["a.b*", "aXbc"], ["a?c*", "a*c"], ["a?c*", "abbc"], ["a*c", "abcd"], ["a?", "ab"], ["b*", "ab"], ["??????????*", "${aws:PrincipalTag/team}"], ["${aws:PrincipalTag/a}*", "${aws:PrincipalTag/a}b"], ["a*", "${aws:PrincipalTag/a}"]] {
		only(p.deny, "[PLAN-OBT-01]") with input as owner_change([pattern(pair[0])], [pattern(pair[1])]) with data.policy_plan as decl
	}
}

# 例外から外した主体が、Prod の外に居続けるアカウントのものなら、Prod の要求は新しく拒まれない。
except_principals(xs) := object.union(new_statement, {"Condition": {"ArnNotLike": {"aws:PrincipalArn": xs}}})

role_of(id) := sprintf("arn:aws:iam::%s:role/of-%s", [id, id])

by_string(xs) := object.union(new_statement, {"Condition": {"StringNotLike": {"aws:PrincipalArn": xs}}})

by_source(xs) := object.union(new_statement, {"Condition": {"ArnNotLike": {"aws:SourceArn": xs}}})

test_exception_removed_for_an_account_outside_prod if {
	all_roles := [role_of("dev-account"), role_of("prd-account"), "arn:aws:iam::*:role/any", "arn:aws:iam:*:dev-account:*/x"]
	count(p.deny) == 0 with input as owner_change([except_principals(all_roles)], [except_principals([all_roles[1], all_roles[2], all_roles[3]])]) with data.policy_plan as decl
	count(p.deny) == 0 with input as owner_change([except_principals(all_roles)], [except_principals(array.slice(all_roles, 0, 3))]) with data.policy_plan as decl
	every i in [1, 2] {
		only(p.deny, "[PLAN-OBT-01]") with input as owner_change([except_principals(all_roles)], [except_principals([r | some j, r in all_roles; j != i])]) with data.policy_plan as decl
	}
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([by_source(all_roles)], [by_source(array.slice(all_roles, 1, 4))]) with data.policy_plan as decl

	# 文字列の演算子の * は ARN の区切りを越えるが、アカウントまでが字面で決まる値は、ほかのアカウントの主体に当たらない。
	count(p.deny) == 0 with input as owner_change([by_string(all_roles)], [by_string([all_roles[1], all_roles[2], all_roles[3]])]) with data.policy_plan as decl
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([by_string(all_roles)], [by_string([all_roles[0], all_roles[1], all_roles[2]])]) with data.policy_plan as decl

	# RCP は、外のアカウントの主体が Prod の resource へ出す要求を新しく拒む。
	rcp_plan := plan([previews_idle[0], previews_idle[1], owners_same[0], rcp("owner-rcp", [except_principals(all_roles)], [except_principals(array.slice(all_roles, 1, 4))])])
	only(p.deny, "[PLAN-OBT-01]") with input as rcp_plan with data.policy_plan as decl
}

test_exception_removed_while_the_account_moves if {
	moving := change(account_addr("new"), "aws_organizations_account", {"id": "new-account", "parent_id": ou_ids.NonProd}, {"id": "new-account", "parent_id": ou_ids.Prod})
	policies := [scp("owner-scp", [except_principals([role_of("new-account"), "x"])], [except_principals(["x"])])]
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([attach("owner-scp", "Workloads"), moving], policies) with data.policy_plan as decl
}

test_pass_positive_condition_value_removed if {
	count(p.deny) == 0 with input as owner_change([only_for(["r1", "r2"])], [only_for(["r1"])]) with data.policy_plan as decl
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([only_for(["r1"])], [only_for([])]) with data.policy_plan as decl
}

# 肯定の条件の値を足すと、当たる要求が増える。
test_violation_positive_condition_value_added if {
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([only_for(["r1"])], [only_for(["r1", "r2"])]) with data.policy_plan as decl
}

test_pass_allow_statement_added if {
	count(p.deny) == 0 with input as owner_change([kept], [kept, object.union(new_statement, {"Effect": "Allow"})]) with data.policy_plan as decl
}

attachment_plan(attachments, policies) := file(array.concat(array.concat(frame, array.concat([attach("preview-scp", "NonProd"), attach("preview-rcp", "NonProd")], attachments)), array.concat(previews_idle, policies)))

owner_new := scp("owner-scp", [new_statement], [new_statement])

test_violation_attached_to_prod_path if {
	every target in ["r-ab12", "Workloads", "Prod", "prd-account", "ou-ab12-unknown1"] {
		only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([attach("owner-scp", "NonProd"), attach_change("owner-scp", target, false, true)], [owner_new]) with data.policy_plan as decl
	}
}

test_pass_attached_outside_prod if {
	every target in ["Security", "NonProd", "dev-account", "management-account"] {
		count(p.deny) == 0 with input as attachment_plan([attach_change("owner-scp", target, false, true)], [owner_new]) with data.policy_plan as decl
	}
}

test_pass_already_on_the_same_target_or_above if {
	count(p.deny) == 0 with input as attachment_plan([attach("owner-scp", "prd-account")], [owner_new]) with data.policy_plan as decl
	count(p.deny) == 0 with input as attachment_plan([attach("owner-scp", "Workloads"), attach_change("owner-scp", "prd-account", false, true)], [owner_new]) with data.policy_plan as decl
	count(p.deny) == 0 with input as attachment_plan([attach_change("owner-scp", "Workloads", true, false), attach_change("owner-scp", "Prod", false, true)], [owner_new]) with data.policy_plan as decl
}

test_pass_already_on_root_or_prod if {
	every above in ["r-ab12", "Prod"] {
		count(p.deny) == 0 with input as attachment_plan([attach("owner-scp", above), attach_change("owner-scp", "prd-account", false, true)], [owner_new]) with data.policy_plan as decl
	}
}

# アカウントは、変更の後に居る OU で読む。
test_violation_attached_to_account_moving_to_prod if {
	moving := change(account_addr("new"), "aws_organizations_account", {"id": "new-account", "parent_id": ou_ids.NonProd}, {"id": "new-account", "parent_id": ou_ids.Prod})
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([moving, attach_change("owner-scp", "new-account", false, true)], [owner_new]) with data.policy_plan as decl
}

test_violation_attached_account_moves_to_prod if {
	moving := change(account_addr("new"), "aws_organizations_account", {"id": "new-account", "parent_id": ou_ids.NonProd}, {"id": "new-account", "parent_id": ou_ids.Prod})
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([moving, attach("owner-scp", "new-account")], [owner_new]) with data.policy_plan as decl
}

# 文を別の policy へ移しても、Prod に届く文は増えない。
test_pass_statement_moved_between_policies if {
	in_plan := attachment_plan(
		[attach("owner-scp", "Workloads"), attach("deny-bootstrap-role", "Workloads")],
		[scp("owner-scp", [kept, new_statement], [kept]), scp("deny-bootstrap-role", [kept], [kept, new_statement])],
	)
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}

created(key, statement) := created_as(key, "SERVICE_CONTROL_POLICY", statement)

created_as(key, type, statement) := object.union(change(policy_addr(key), "aws_organizations_policy", null, object.remove(policy_values(key, type, [statement]), {"id"})), {"change": {"after_unknown": {"id": true}}})

created_attachment(key, target) := object.union(attachment(key, target, null, {"target_id": ou_ids[target]}), {"change": {"after_unknown": {"policy_id": true}}})

# 作る policy の ID は plan で決まらない。Prod に届く付けが在れば、作る policy の文は届くと読む。
test_violation_new_policy_with_unknown_id if {
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([created_attachment("owner-scp", "Workloads")], [created("owner-scp", new_statement)]) with data.policy_plan as decl
	count(p.deny) == 0 with input as attachment_plan([created_attachment("owner-scp", "NonProd")], [created("owner-scp", new_statement)]) with data.policy_plan as decl
}

test_new_rcp_with_unknown_id if {
	policies := [created_as("owner-rcp", "RESOURCE_CONTROL_POLICY", new_statement)]
	has(p.deny, "[PLAN-OBT-01] admin-identity.json: owner-rcp の文 \"New\"") with input as attachment_plan([created_attachment("owner-rcp", "Workloads")], policies) with data.policy_plan as decl
	count(p.deny) == 0 with input as attachment_plan([created_attachment("owner-rcp", "NonProd")], policies) with data.policy_plan as decl
}

# 既に在る policy の付けでも、付けの policy_id は plan で決まらないことがある。
test_violation_unknown_policy_id_of_existing_policy if {
	unknown_policy := attachment("owner-scp", "Workloads", null, {"target_id": ou_ids.Workloads})
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([unknown_policy], [owner_new]) with data.policy_plan as decl
}

# 決まらない ID どうしを、取り違えて結び付けない。
test_new_policies_matched_by_attachment_key if {
	policies := [created("owner-scp", new_statement), created("deny-bootstrap-role", kept), scp("other", [kept], [kept])]
	apart := [created_attachment("owner-scp", "NonProd"), created_attachment("deny-bootstrap-role", "Workloads"), attach("other", "Workloads")]
	count(p.deny) == 0 with input as attachment_plan(apart, policies) with data.policy_plan as decl
	crossed := [created_attachment("owner-scp", "Workloads"), created_attachment("deny-bootstrap-role", "NonProd"), attach("other", "Workloads")]
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan(crossed, policies) with data.policy_plan as decl
}

test_violation_attachment_without_policy if {
	no_index := object.remove(created_attachment("owner-scp", "Workloads"), {"index"})
	undeclared := created_attachment("undeclared", "Workloads")
	three_parts := object.union(created_attachment("owner-scp", "Workloads"), {"index": "owner-scp/workloads/x"})
	other_id := attachment("owner-scp", "Workloads", null, {"policy_id": "p-elsewhere", "target_id": ou_ids.Workloads})
	every a in [no_index, undeclared, three_parts, other_id] {
		only(p.deny, "[PLAN-OBT-00]") with input as attachment_plan([a], [created("owner-scp", kept)]) with data.policy_plan as decl
	}
}

new_account(ou) := change(account_addr("new"), "aws_organizations_account", null, {"parent_id": object.get(ou_ids, ou, null)})

account_attachment(env) := attachment("deny-bootstrap-role", env, null, {"policy_id": "p-deny-bootstrap-role"})

# 作るアカウントの ID は plan で決まらない。置く OU で読む。
test_new_account_read_by_its_ou if {
	bootstrap := scp("deny-bootstrap-role", [new_statement], [new_statement])
	every ou in ["NonProd", "Security"] {
		count(p.deny) == 0 with input as attachment_plan([new_account(ou), account_attachment("new")], [bootstrap]) with data.policy_plan as decl
	}
	every ou in ["Prod", "Workloads", "unknown"] {
		only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([new_account(ou), account_attachment("new")], [bootstrap]) with data.policy_plan as decl
	}

	# 既に在るアカウントの ID は決まっている。key の名前だけでは、Prod の外と読まない。
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([account_attachment("dev")], [bootstrap]) with data.policy_plan as decl
}

test_pass_previews_created if {
	changes := array.concat(
		array.concat(frame, [attach("owner-scp", "Workloads"), created_attachment("preview-scp", "NonProd"), created_attachment("preview-rcp", "NonProd")]),
		[owners_same[0], created("preview-scp", kept), created_as("preview-rcp", "RESOURCE_CONTROL_POLICY", kept)],
	)
	count(p.deny) == 0 with input as file(changes) with data.policy_plan as decl
}

test_violation_target_unknown if {
	unknown_target := change("x.aws_organizations_policy_attachment.y", "aws_organizations_policy_attachment", null, {"policy_id": "p-owner-scp"})
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([unknown_target], [owner_new]) with data.policy_plan as decl
}

test_pass_excepted_statement if {
	count(p.deny) == 0 with input as owner_change([kept], [kept, new_statement]) with data.policy_plan as with_exceptions([exception])
}

# Prod のアカウントの立ち上げを閉じる変更。閉じるアカウントの例外が region の文から外れ、強い role を拒む policy が付く。
closing_decl(es) := object.union(decl, {"organization_baseline": {
	"policies": object.union(decl.organization_baseline.policies, {"deny-enable-region": policy_addr("deny-enable-region")}),
	"prod_without_preview": es,
}})

closing_plan := attachment_plan(
	[attach("deny-enable-region", "Workloads"), attach("deny-bootstrap-role", "dev-account"), attach_change("deny-bootstrap-role", "prd-account", false, true)],
	[
		scp("deny-enable-region", [object.union(except_principals([role_of("prd-account"), "x"]), {"Sid": "DenyUnusedRegions"})], [object.union(except_principals(["x"]), {"Sid": "DenyUnusedRegions"})]),
		scp("deny-bootstrap-role", [object.union(new_statement, {"Sid": "DenyOrganizationAccountAccessRole"})], [object.union(new_statement, {"Sid": "DenyOrganizationAccountAccessRole"})]),
	],
)

test_closing_a_prod_account_needs_both_exceptions if {
	both := [
		object.union(exception, {"policy": "deny-enable-region", "statement": "DenyUnusedRegions"}),
		object.union(exception, {"policy": "deny-bootstrap-role", "statement": "DenyOrganizationAccountAccessRole"}),
	]
	count(p.deny) == 0 with input as closing_plan with data.policy_plan as closing_decl(both)
	every e in both {
		msgs := p.deny with input as closing_plan with data.policy_plan as closing_decl([e])
		only(msgs, "[PLAN-OBT-01]")
		count(msgs) == 1
	}
}

# 1つの宣言で、同じ Sid の違う文を2つ通さない。
test_violation_exception_matches_two_statements if {
	second := object.union(new_statement, {"Action": "b:Delete"})
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([kept], [kept, new_statement, second]) with data.policy_plan as with_exceptions([exception])
	one_previewed := plan([scp("preview-scp", [new_statement], [new_statement]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement, second]), owners_same[1]])
	only(p.deny, "[PLAN-OBT-01]") with input as one_previewed with data.policy_plan as with_exceptions([exception])
}

test_violation_exception_names_another_statement if {
	every e in [object.union(exception, {"statement": "Other"}), object.union(exception, {"policy": "owner-rcp"})] {
		msgs := p.deny with input as owner_change([kept], [kept, new_statement]) with data.policy_plan as with_exceptions([e])
		has(msgs, "[PLAN-OBT-01]")
		has(msgs, "[PLAN-OBT-03]")
	}
}

test_violation_exception_spent if {
	only(p.deny, "[PLAN-OBT-03]") with input as owner_change([kept, new_statement], [kept, new_statement]) with data.policy_plan as with_exceptions([exception])
}

# 予告を通った文に、予告を通さない宣言は要らない。
test_violation_exception_for_previewed_statement if {
	in_plan := plan([scp("preview-scp", [new_statement], [new_statement]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), owners_same[1]])
	only(p.deny, "[PLAN-OBT-03]") with input as in_plan with data.policy_plan as with_exceptions([exception])
}

test_violation_exception_does_not_allow_removal_from_preview if {
	in_plan := plan([scp("preview-scp", [new_statement], [kept]), previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), owners_same[1]])
	has(p.deny, "[PLAN-OBT-02]") with input as in_plan with data.policy_plan as with_exceptions([exception])
}

test_violation_exception_shape if {
	bad := [
		null, {}, ["owner-scp"], [exception, exception],
		[object.remove(exception, {"issue"})], [object.union(exception, {"reason": " "})], [object.union(exception, {"issue": 0})], [object.union(exception, {"issue": 1.5})],
		[object.union(exception, {"issue": "1"})], [object.union(exception, {"until": "x"})], [object.union(exception, {"policy": ""})], [object.union(exception, {"statement": ""})],
	]
	every es in bad {
		has(p.deny, "[PLAN-OBT-00]") with input as plan(array.concat(previews_idle, owners_same)) with data.policy_plan as with_exceptions(es)
	}
}

test_violation_declaration_missing if {
	every d in [{}, {"organization_baseline": []}] {
		has(p.deny, "[PLAN-OBT-00]") with input as plan(array.concat(previews_idle, owners_same)) with data.policy_plan as d
	}
	every key in ["preview-scp", "preview-rcp"] {
		without := json.patch(decl, [{"op": "remove", "path": ["organization_baseline", "policies", key]}])
		has(p.deny, sprintf("[PLAN-OBT-00] 宣言の policies に %s", [key])) with input as plan(array.concat(previews_idle, owners_same)) with data.policy_plan as without
	}
	every name, _ in ou_addrs {
		without := json.patch(decl, [{"op": "remove", "path": ["organization_baseline", "organizational_units", name]}])
		has(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: OU %s", [name])) with input as plan(array.concat(previews_idle, owners_same)) with data.policy_plan as without
	}
}

idle := plan(array.concat(previews_idle, owners_same))

index_of(address) := [i | some i, rc in idle[0].contents.resource_changes; rc.address == address][0]

patched(address, patches) := json.patch(idle, [object.union(q, {"path": sprintf("/0/contents/resource_changes/%d/change/%s", [index_of(address), q.path])}) | some q in patches])

test_violation_ou_id_unreadable_on_one_side if {
	every when, label in {"before": "前", "after": "後"} {
		only(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: OU Prod の変更の%s", [label])) with input as patched(ou_addrs.Prod, [{"op": "remove", "path": concat("/", [when, "id"])}]) with data.policy_plan as decl
	}
}

test_violation_two_ous_share_an_id if {
	same_address := object.union(decl, {"organization_baseline": {"organizational_units": {"NonProd": ou_addrs.Prod}}})
	has(p.deny, "[PLAN-OBT-00] admin-identity.json: 宣言の organizational_units") with input as idle with data.policy_plan as same_address
	has(p.deny, "[PLAN-OBT-00] admin-identity.json: 宣言の organizational_units") with input as patched(ou_addrs.NonProd, [{"op": "replace", "path": "after/id", "value": ou_ids.Prod}]) with data.policy_plan as decl
}

# 片側の値が欠けた変更を、消す・新しく在る変更と読まない。
test_violation_side_missing if {
	every address in [org_addr, policy_addr("owner-scp"), attached[3].address] {
		every when, label in {"before": "前", "after": "後"} {
			has(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: %s の変更の%sの値", [address, label])) with input as patched(address, [{"op": "replace", "path": when, "value": null}]) with data.policy_plan as decl
		}
	}
}

gone := [attach_change("deny-bootstrap-role", "Workloads", true, false), scp("deny-bootstrap-role", [new_statement], null)]

test_pass_policy_deleted if {
	count(p.deny) == 0 with input as plan(array.concat(array.concat(previews_idle, owners_same), gone)) with data.policy_plan as decl
}

# 管理から外しただけの付けと policy は、AWS に残って効き続ける。
test_violation_forgotten if {
	every i in [0, 1] {
		forgotten := json.patch(gone, [{"op": "replace", "path": sprintf("/%d/change/actions", [i]), "value": ["forget"]}])
		only(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: %s を、消さずに", [gone[i].address])) with input as plan(array.concat(array.concat(previews_idle, owners_same), forgotten)) with data.policy_plan as decl
	}
}

test_violation_attachment_before_unreadable if {
	every key in ["policy_id", "target_id"] {
		has(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: %s の変更の前の %s", [attached[3].address, key])) with input as patched(attached[3].address, [{"op": "remove", "path": concat("/", ["before", key])}]) with data.policy_plan as decl
	}
}

test_violation_organization_missing_from_prior if {
	full := array.concat(array.concat(frame, attached), array.concat(previews_idle, owners_same))
	without := [rc | some rc in full; rc.address != org_addr]
	has(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: %s に変更の前の値", [org_addr])) with input as [{"path": "admin-identity.json", "contents": {"resource_changes": full, "prior_state": prior_of(without)}}] with data.policy_plan as decl
	has(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: %s に変更の前の値", [policy_addr("owner-scp")])) with input as file(without) with data.policy_plan as decl
}

test_violation_document_unreadable if {
	valid := scp("owner-scp", [kept], [kept])
	every when in ["before", "after"] {
		every content in ["{", "[]", "{\"Statement\": []}", "{\"Statement\": [\"x\"]}", "{\"Statement\": [{\"Effect\": \"deny\"}]}", "{\"Statement\": [{\"Effect\": \"Deny\", \"Condition\": []}]}", "{\"Statement\": [{\"Effect\": \"Deny\", \"Condition\": {\"StringEquals\": \"x\"}}]}", null] {
			broken := json.patch(valid, [{"op": "replace", "path": ["change", when, "content"], "value": content}])
			has(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: policy %s の変更の%sの文書", [policy_addr("owner-scp"), {"before": "前", "after": "後"}[when]])) with input as plan([previews_idle[0], previews_idle[1], broken, owners_same[1]]) with data.policy_plan as decl
		}
	}
}

test_violation_policy_type_unknown if {
	untyped := json.patch(scp("owner-scp", null, [kept]), [{"op": "remove", "path": ["change", "after", "type"]}])
	has(p.deny, "[PLAN-OBT-00]") with input as plan([previews_idle[0], previews_idle[1], untyped, owners_same[1]]) with data.policy_plan as decl
}

test_violation_prior_missing_from_changes if {
	full := array.concat(array.concat(frame, attached), array.concat(previews_idle, owners_same))
	every address in [policy_addr("owner-scp"), attached[3].address] {
		cut := [rc | some rc in full; rc.address != address]
		has(p.deny, "[PLAN-OBT-00]") with input as [{"path": "admin-identity.json", "contents": {"resource_changes": cut, "prior_state": prior_of(full)}}] with data.policy_plan as decl
	}
	no_changes := [{"path": "admin-identity.json", "contents": {"prior_state": prior_of(full)}}]
	has(p.deny, "[PLAN-OBT-00]") with input as no_changes with data.policy_plan as decl
}

test_pass_moved_policy if {
	moved := object.union(scp("owner-scp", [kept], [kept]), {"previous_address": "old.aws_organizations_policy.this"})
	count(p.deny) == 0 with input as plan([previews_idle[0], previews_idle[1], moved, owners_same[1]]) with data.policy_plan as decl
}

# 置換の残りは、今の実体と同じ address で、変更の一覧と変更の前の state の両方に現れる。
test_deposed_object_not_read_as_current if {
	leftover := object.union(scp("owner-scp", [new_statement], null), {"deposed": "abcd1234"})
	changes := array.concat(array.concat(frame, attached), [previews_idle[0], previews_idle[1], scp("owner-scp", [kept], [kept, new_statement]), leftover, owners_same[1]])
	prior := prior_of([rc | some rc in changes; not rc.deposed])
	only(p.deny, "[PLAN-OBT-01]") with input as [{"path": "admin-identity.json", "contents": {"resource_changes": changes, "prior_state": prior}}] with data.policy_plan as decl
	in_state := {"address": "x.aws_organizations_policy.y", "type": "aws_organizations_policy", "mode": "managed", "values": {}, "deposed_key": "abcd1234"}
	with_leftover := json.patch(plan(array.concat(previews_idle, owners_same)), [{"op": "add", "path": "/0/contents/prior_state/values/root_module/child_modules/0/resources/-", "value": in_state}])
	count(p.deny) == 0 with input as with_leftover with data.policy_plan as decl
	has(p.deny, "[PLAN-OBT-00]") with input as json.patch(with_leftover, [{"op": "remove", "path": sprintf("/0/contents/prior_state/values/root_module/child_modules/0/resources/%d/deposed_key", [count(with_leftover[0].contents.prior_state.values.root_module.child_modules[0].resources) - 1])}]) with data.policy_plan as decl
}

test_violation_root_unreadable if {
	every roots in [[], [{"id": null}], [{"id": ""}], [{"id": "r-ab12"}, {"id": "r-cd34"}]] {
		changes := array.concat([same(org_addr, "aws_organizations_organization", object.union(org_values, {"roots": roots}))], array.slice(frame, 1, count(frame)))
		has(p.deny, "[PLAN-OBT-00]") with input as file(array.concat(array.concat(changes, attached), array.concat(previews_idle, owners_same))) with data.policy_plan as decl
	}
}

test_pass_new_organization if {
	changes := [change(org_addr, "aws_organizations_organization", null, org_values), created("owner-scp", new_statement), created_attachment("owner-scp", "Workloads")]
	count(p.deny) == 0 with input as [{"path": "admin-identity.json", "contents": {"resource_changes": changes}}] with data.policy_plan as decl
}

test_pass_other_policy_types_not_read if {
	guardduty := {"id": "p-gd", "type": "GUARDDUTY_POLICY", "content": "{\"guardduty\": {}}"}
	in_plan := plan(array.concat(array.concat(previews_idle, owners_same), [change(policy_addr("guardduty-enablement"), "aws_organizations_policy", null, guardduty)]))
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}
