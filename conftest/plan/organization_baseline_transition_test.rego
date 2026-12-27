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

ou_ids := {"Security": "ou-ab12-sec00001", "Workloads": "ou-ab12-wrk00001", "Prod": "ou-ab12-prd00001", "NonProd": "ou-ab12-npd00001"}

decl := {"organization_baseline": {
	"organization": org_addr,
	"organizational_units": ou_addrs,
	"policies": {k: policy_addr(k) | some k in ["preview-scp", "preview-rcp", "owner-scp", "owner-rcp", "deny-bootstrap-role"]},
	"prod_without_preview": [],
}}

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

attach_change(key, target, before, after) := change(
	sprintf("%saws_organizations_policy_attachment.this[%q]", [base, concat("/", [key, target])]), "aws_organizations_policy_attachment",
	attach_values(key, target, before), attach_values(key, target, after),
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

account(env, id, ou) := same(sprintf("%saws_organizations_account.this[%q]", [base, env]), "aws_organizations_account", {"id": id, "parent_id": ou_ids[ou]})

attached := [attach("preview-scp", "NonProd"), attach("preview-rcp", "NonProd"), attach("owner-scp", "Security"), attach("owner-scp", "Workloads"), attach("owner-rcp", "Workloads")]

previews_idle := [scp("preview-scp", [kept], [kept]), rcp("preview-rcp", [kept], [kept])]

owners_same := [scp("owner-scp", [kept], [kept]), rcp("owner-rcp", [kept], [kept])]

# 変更の前の state は、変更の一覧の変更の前の値から組む。
prior_of(changes) := {"values": {"root_module": {"child_modules": [{"resources": [
{"address": rc.address, "type": rc.type, "mode": "managed", "values": rc.change.before} |
	some rc in changes
	rc.change.before != null
]}]}}}

file(changes) := [{"path": "admin-identity.json", "contents": {"resource_changes": changes, "prior_state": prior_of(changes)}}]

# frame と付けに、policy の変更を足した plan。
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

# Sid・並び順・1つだけの値の書き方・Action の大文字小文字が違っても、同じ文と読む。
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
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([kept], [kept, new_statement]) with data.policy_plan as decl
}

test_violation_rcp_statement_without_preview if {
	in_plan := plan([previews_idle[0], previews_idle[1], owners_same[0], rcp("owner-rcp", [kept], [kept, new_statement])])
	only(p.deny, "[PLAN-OBT-01]") with input as in_plan with data.policy_plan as decl
}

# SCP の予告は、RCP の文の予告にならない。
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

# 予告の policy が NonProd に付いていなければ、文は予告されていない。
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

narrowed := {
	"removes_action": object.union(kept, {"Action": "a:One"}),
	"adds_exception": object.union(kept, {"Condition": {"ArnNotLike": {"aws:PrincipalArn": ["arn:x", "arn:y", "arn:z"]}}}),
	"adds_condition": object.union(kept, {"Condition": {"Null": {"aws:AssumedRoot": "true"}}}),
}

test_pass_statement_narrowed if {
	every _, s in narrowed {
		count(p.deny) == 0 with input as owner_change([kept], [s]) with data.policy_plan as decl
	}
}

test_pass_statement_removed if {
	count(p.deny) == 0 with input as owner_change([kept, new_statement], [kept]) with data.policy_plan as decl
}

widened := {
	"adds_action": object.union(kept, {"Action": ["a:One", "a:Two", "a:Three"]}),
	"replaces_exception": object.union(kept, {"Condition": {"ArnNotLike": {"aws:PrincipalArn": ["arn:x", "arn:z"]}}}),
	"removes_condition": object.remove(kept, {"Condition"}),
	"changes_resource": object.union(kept, {"Resource": "arn:aws:s3:::x"}),
	"changes_principal": object.union(kept, {"Principal": "*"}),
	"changes_operator": object.union(object.remove(kept, {"Condition"}), {"Condition": {"StringNotEquals": {"aws:PrincipalArn": ["arn:x", "arn:y"]}}}),
	"action_to_not_action": object.union(object.remove(kept, {"Action"}), {"NotAction": ["a:One", "a:Two"]}),
}

test_violation_statement_changed_not_only_narrowed if {
	every _, s in widened {
		only(p.deny, "[PLAN-OBT-01]") with input as owner_change([kept], [s]) with data.policy_plan as decl
	}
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

# 肯定の条件の値を足すと、当たる要求が増える。
test_violation_positive_condition_value_added if {
	only(p.deny, "[PLAN-OBT-01]") with input as owner_change([only_for(["r1"])], [only_for(["r1", "r2"])]) with data.policy_plan as decl
}

test_pass_allow_statement_added if {
	count(p.deny) == 0 with input as owner_change([kept], [kept, object.union(new_statement, {"Effect": "Allow"})]) with data.policy_plan as decl
}

# 付け先だけを変えて Prod に届かせる変更。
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

# 文を別の policy へ移しても、Prod に届く文は増えない。
test_pass_statement_moved_between_policies if {
	in_plan := attachment_plan(
		[attach("owner-scp", "Workloads"), attach("deny-bootstrap-role", "Workloads")],
		[scp("owner-scp", [kept, new_statement], [kept]), scp("deny-bootstrap-role", [kept], [kept, new_statement])],
	)
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}

created(key, statement) := object.union(change(policy_addr(key), "aws_organizations_policy", null, object.remove(policy_values(key, "SERVICE_CONTROL_POLICY", [statement]), {"id"})), {"change": {"after_unknown": {"id": true}}})

created_attachment(key, target) := change(sprintf("%saws_organizations_policy_attachment.this[%q]", [base, concat("/", [key, target])]), "aws_organizations_policy_attachment", null, {"target_id": ou_ids[target]})

# 作る policy の ID は plan で決まらない。Prod に届く付けが在れば、作る policy の文は届くと読む。
test_violation_new_policy_with_unknown_id if {
	only(p.deny, "[PLAN-OBT-01]") with input as attachment_plan([created_attachment("owner-scp", "Workloads")], [created("owner-scp", new_statement)]) with data.policy_plan as decl
	count(p.deny) == 0 with input as attachment_plan([created_attachment("owner-scp", "NonProd")], [created("owner-scp", new_statement)]) with data.policy_plan as decl
}

# 予告の policy を初めて足す変更。
test_pass_previews_created if {
	changes := array.concat(
		array.concat(frame, [attach("owner-scp", "Workloads"), created_attachment("preview-scp", "NonProd"), created_attachment("preview-rcp", "NonProd")]),
		[owners_same[0], created("preview-scp", kept), created("preview-rcp", kept)],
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
		[object.remove(exception, {"issue"})], [object.union(exception, {"reason": " "})], [object.union(exception, {"issue": 0})],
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

test_violation_document_unreadable if {
	valid := scp("owner-scp", [kept], [kept])
	every when in ["before", "after"] {
		every content in ["{", "[]", "{\"Statement\": []}", "{\"Statement\": [\"x\"]}", "{\"Statement\": [{\"Effect\": \"deny\"}]}", null] {
			broken := json.patch(valid, [{"op": "replace", "path": ["change", when, "content"], "value": content}])
			has(p.deny, sprintf("[PLAN-OBT-00] admin-identity.json: policy %s", [policy_addr("owner-scp")])) with input as plan([previews_idle[0], previews_idle[1], broken, owners_same[1]]) with data.policy_plan as decl
		}
	}
}

test_violation_policy_type_unknown if {
	untyped := json.patch(scp("owner-scp", null, [kept]), [{"op": "remove", "path": ["change", "after", "type"]}])
	has(p.deny, "[PLAN-OBT-00]") with input as plan([previews_idle[0], previews_idle[1], untyped, owners_same[1]]) with data.policy_plan as decl
}

# 変更の前の state に在る policy か付けが、変更の一覧に無い plan。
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
	changes := array.concat(array.concat(frame, attached), [previews_idle[0], previews_idle[1], moved, owners_same[1]])
	prior := prior_of([object.union(rc, {"address": object.get(rc, "previous_address", rc.address)}) | some rc in changes])
	count(p.deny) == 0 with input as [{"path": "admin-identity.json", "contents": {"resource_changes": changes, "prior_state": prior}}] with data.policy_plan as decl
}

test_violation_root_unreadable if {
	every roots in [[], [{"id": "r-ab12"}, {"id": "r-cd34"}]] {
		changes := array.concat([same(org_addr, "aws_organizations_organization", object.union(org_values, {"roots": roots}))], array.slice(frame, 1, count(frame)))
		has(p.deny, "[PLAN-OBT-00]") with input as file(array.concat(array.concat(changes, attached), array.concat(previews_idle, owners_same))) with data.policy_plan as decl
	}
}

# 組織を作る plan は、変更の前の state に組織が無い。
test_pass_new_organization if {
	changes := [change(org_addr, "aws_organizations_organization", null, org_values), created("owner-scp", new_statement), created_attachment("owner-scp", "Workloads")]
	count(p.deny) == 0 with input as [{"path": "admin-identity.json", "contents": {"resource_changes": changes}}] with data.policy_plan as decl
}

test_pass_other_policy_types_not_read if {
	guardduty := {"id": "p-gd", "type": "GUARDDUTY_POLICY", "content": "{\"guardduty\": {}}"}
	in_plan := plan(array.concat(array.concat(previews_idle, owners_same), [change(policy_addr("guardduty-enablement"), "aws_organizations_policy", null, guardduty)]))
	count(p.deny) == 0 with input as in_plan with data.policy_plan as decl
}
