package plan.finops_test

import data.plan.finops as p
import data.plan.fixture

topic := "arn:aws:sns:ap-northeast-1:123456789012:tabp-dev-ops-notification"

notification(type, threshold) := {
	"notification_type": type,
	"comparison_operator": "GREATER_THAN",
	"threshold": threshold,
	"threshold_type": "PERCENTAGE",
	"subscriber_sns_topic_arns": [topic],
	"subscriber_email_addresses": null,
}

change(type, address, after) := {
	"address": address,
	"type": type,
	"change": {"actions": ["create"], "after": after, "after_unknown": {}},
}

budget(notifications) := change("aws_budgets_budget", "module.finops.module.budget.aws_budgets_budget.this", {"notification": notifications})

subscription(after) := change("aws_ce_anomaly_subscription", "module.finops.module.cost_anomaly.aws_ce_anomaly_subscription.this", after)

ok_budget := budget([notification("ACTUAL", 85), notification("ACTUAL", 100), notification("FORECASTED", 100)])

ok_subscription := subscription({"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": topic}]})

test_pass_notify_through_one_topic if {
	count(p.deny) == 0 with input as fixture.plan([ok_budget, ok_subscription])
}

test_pass_budget_action_being_deleted if {
	gone := {"address": "aws_budgets_budget_action.x", "type": "aws_budgets_budget_action", "change": {"actions": ["delete"], "after": null, "after_unknown": {}}}
	count(p.deny) == 0 with input as fixture.plan([ok_budget, ok_subscription, gone])
}

test_violation_no_declaration if {
	fixture.has("[PLAN-FINOPS-00]", p.deny) with input as fixture.plan([ok_budget, ok_subscription])
		with data.policy_plan.finops as null
}

test_violation_no_budget if {
	fixture.has("[PLAN-FINOPS-00]", p.deny) with input as fixture.plan([ok_subscription])
}

test_violation_no_subscription if {
	fixture.has("[PLAN-FINOPS-00]", p.deny) with input as fixture.plan([ok_budget])
}

test_violation_budget_action if {
	action := change("aws_budgets_budget_action", "aws_budgets_budget_action.stop", {})
	fixture.has("[PLAN-FINOPS-01]", p.deny) with input as fixture.plan([ok_budget, ok_subscription, action])
}

test_violation_email_subscriber if {
	n := object.union(notification("ACTUAL", 100), {"subscriber_email_addresses": ["ops@example.com"]})
	fixture.has("[PLAN-FINOPS-02]", p.deny) with input as fixture.plan([budget([n]), ok_subscription])
}

test_violation_no_topic if {
	n := object.union(notification("ACTUAL", 100), {"subscriber_sns_topic_arns": null, "subscriber_email_addresses": ["ops@example.com"]})
	msgs := p.deny with input as fixture.plan([budget([n]), ok_subscription])
	count([m | some m in msgs; startswith(m, "[PLAN-FINOPS-02]")]) == 2
}

test_violation_two_topics if {
	n := object.union(notification("ACTUAL", 100), {"subscriber_sns_topic_arns": [topic, "arn:aws:sns:ap-northeast-1:123456789012:other"]})
	fixture.has("[PLAN-FINOPS-02]", p.deny) with input as fixture.plan([budget([n]), ok_subscription])
}

test_violation_email_anomaly_subscriber if {
	s := subscription({"frequency": "IMMEDIATE", "subscriber": [{"type": "EMAIL", "address": "ops@example.com"}]})
	fixture.has("[PLAN-FINOPS-03]", p.deny) with input as fixture.plan([ok_budget, s])
}

test_violation_two_anomaly_subscribers if {
	s := subscription({"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": topic}, {"type": "SNS", "address": topic}]})
	fixture.has("[PLAN-FINOPS-03]", p.deny) with input as fixture.plan([ok_budget, s])
}

test_violation_daily_frequency if {
	s := subscription({"frequency": "DAILY", "subscriber": [{"type": "SNS", "address": topic}]})
	fixture.has("[PLAN-FINOPS-03]", p.deny) with input as fixture.plan([ok_budget, s])
}

test_violation_no_notification if {
	fixture.has("[PLAN-FINOPS-02]", p.deny) with input as fixture.plan([budget([]), ok_subscription])
}

test_violation_unknown_notification if {
	b := object.union(ok_budget, {"change": {"actions": ["create"], "after": {}, "after_unknown": {"notification": true}}})
	fixture.has("[PLAN-FINOPS-02]", p.deny) with input as fixture.plan([b, ok_subscription])
}

test_violation_subscriber_without_type if {
	s := subscription({"frequency": "IMMEDIATE", "subscriber": [{"address": topic}]})
	fixture.has("[PLAN-FINOPS-03]", p.deny) with input as fixture.plan([ok_budget, s])
}

test_violation_unknown_subscriber if {
	s := object.union(ok_subscription, {"change": {"actions": ["create"], "after": {"frequency": "IMMEDIATE"}, "after_unknown": {"subscriber": true}}})
	fixture.has("[PLAN-FINOPS-03]", p.deny) with input as fixture.plan([ok_budget, s])
}

test_violation_cost_filter if {
	b := budget([notification("ACTUAL", 100)])
	filtered := object.union(b, {"change": {"after": {"cost_filter": [{"name": "Service", "values": ["Amazon Elastic Compute Cloud - Compute"]}]}}})
	fixture.has("[PLAN-FINOPS-04]", p.deny) with input as fixture.plan([filtered, ok_subscription])
}

test_violation_unknown_filter_expression if {
	b := object.union(ok_budget, {"change": {"after_unknown": {"filter_expression": true}}})
	fixture.has("[PLAN-FINOPS-04]", p.deny) with input as fixture.plan([b, ok_subscription])
}

test_violation_budget_and_subscription_to_different_topics if {
	s := subscription({"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": "arn:aws:sns:ap-northeast-1:123456789012:other"}]})
	fixture.has("[PLAN-FINOPS-05]", p.deny) with input as fixture.plan([ok_budget, s])
}

test_pass_each_instance_to_its_own_topic if {
	other := "arn:aws:sns:ap-northeast-1:123456789012:tabp-admin-ops-notification"
	n := object.union(notification("ACTUAL", 100), {"subscriber_sns_topic_arns": [other]})
	b2 := change("aws_budgets_budget", "module.finops_admin.module.budget.aws_budgets_budget.this", {"notification": [n]})
	s2 := change("aws_ce_anomaly_subscription", "module.finops_admin.module.cost_anomaly.aws_ce_anomaly_subscription.this", {"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": other}]})
	count(p.deny) == 0 with input as fixture.plan([ok_budget, ok_subscription, b2, s2])
}

decl_without(key) := object.remove(data.policy_plan.finops, [key])

test_violation_declaration_without_budget_action if {
	fixture.has("[PLAN-FINOPS-00]", p.deny) with input as fixture.plan([ok_budget, ok_subscription])
		with data.policy_plan.finops as decl_without("budget_action")
}

test_violation_declaration_without_budget if {
	fixture.has("[PLAN-FINOPS-00]", p.deny) with input as fixture.plan([ok_budget, ok_subscription])
		with data.policy_plan.finops as decl_without("budget")
}

test_violation_declaration_without_anomaly_subscription if {
	fixture.has("[PLAN-FINOPS-00]", p.deny) with input as fixture.plan([ok_budget, ok_subscription])
		with data.policy_plan.finops as decl_without("anomaly_subscription")
}

test_violation_declaration_with_non_string_budget_action if {
	fixture.has("[PLAN-FINOPS-00]", p.deny) with input as fixture.plan([ok_budget, ok_subscription])
		with data.policy_plan.finops as object.union(data.policy_plan.finops, {"budget_action": 1})
}

test_pass_empty_lists_as_plan_writes_them if {
	n := object.union(notification("ACTUAL", 100), {"subscriber_email_addresses": []})
	b := budget([n])
	empty := object.union(b, {"change": {"after": {"cost_filter": [], "filter_expression": []}}})
	count(p.deny) == 0 with input as fixture.plan([empty, ok_subscription])
}

test_violation_filter_expression if {
	b := object.union(ok_budget, {"change": {"after": {"filter_expression": [{"dimensions": [{"key": "SERVICE", "values": ["Amazon Elastic Compute Cloud - Compute"]}]}]}}})
	fixture.has("[PLAN-FINOPS-04]", p.deny) with input as fixture.plan([b, ok_subscription])
}

test_violation_unknown_cost_filter if {
	b := object.union(ok_budget, {"change": {"after_unknown": {"cost_filter": true}}})
	fixture.has("[PLAN-FINOPS-04]", p.deny) with input as fixture.plan([b, ok_subscription])
}

test_violation_unknown_frequency if {
	s := subscription({"subscriber": [{"type": "SNS", "address": topic}]})
	unknown_frequency := object.union(s, {"change": {"after_unknown": {"frequency": true}}})
	msgs := p.deny with input as fixture.plan([ok_budget, unknown_frequency])
	some m in msgs
	contains(m, "frequency が plan で決まりません")
	not any_frequency_mismatch(msgs)
}

any_frequency_mismatch(msgs) if {
	some m in msgs
	contains(m, "頻度が IMMEDIATE ではありません")
}

test_violation_unknown_topic_in_notification if {
	b := object.union(ok_budget, {"change": {"after_unknown": {"notification": [{"subscriber_sns_topic_arns": true}]}}})
	fixture.has("[PLAN-FINOPS-02]", p.deny) with input as fixture.plan([b, ok_subscription])
}

test_violation_unknown_address_in_subscriber if {
	s := object.union(ok_subscription, {"change": {"after_unknown": {"subscriber": [{"address": true}]}}})
	fixture.has("[PLAN-FINOPS-03]", p.deny) with input as fixture.plan([ok_budget, s])
}

test_violation_notifications_to_different_topics if {
	other := object.union(notification("FORECASTED", 100), {"subscriber_sns_topic_arns": ["arn:aws:sns:ap-northeast-1:123456789012:other"]})
	fixture.has("[PLAN-FINOPS-05]", p.deny) with input as fixture.plan([budget([notification("ACTUAL", 100), other]), ok_subscription])
}

keyed(type, key, name, after) := change(type, sprintf("module.finops[%q].module.%s.%s.this", [key, name, type]), after)

test_pass_for_each_instances_to_their_own_topics if {
	a := "arn:aws:sns:ap-northeast-1:123456789012:a"
	b := "arn:aws:sns:ap-northeast-1:123456789012:b"
	na := object.union(notification("ACTUAL", 100), {"subscriber_sns_topic_arns": [a]})
	nb := object.union(notification("ACTUAL", 100), {"subscriber_sns_topic_arns": [b]})
	rcs := [
		keyed("aws_budgets_budget", "a.b", "budget", {"notification": [na]}),
		keyed("aws_ce_anomaly_subscription", "a.b", "cost_anomaly", {"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": a}]}),
		keyed("aws_budgets_budget", "c", "budget", {"notification": [nb]}),
		keyed("aws_ce_anomaly_subscription", "c", "cost_anomaly", {"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": b}]}),
	]
	count(p.deny) == 0 with input as fixture.plan(rcs)
}

test_violation_for_each_instance_to_different_topics if {
	rcs := [
		keyed("aws_budgets_budget", "a", "budget", {"notification": [notification("ACTUAL", 100)]}),
		keyed("aws_ce_anomaly_subscription", "a", "cost_anomaly", {"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": "arn:aws:sns:ap-northeast-1:123456789012:other"}]}),
	]
	fixture.has("[PLAN-FINOPS-05]", p.deny) with input as fixture.plan(rcs)
}

test_pass_same_instance_in_different_plans_to_their_own_topics if {
	other := "arn:aws:sns:ap-northeast-1:123456789012:other"
	n := object.union(notification("ACTUAL", 100), {"subscriber_sns_topic_arns": [other]})
	s := subscription({"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": other}]})
	second := [{"path": "q.json", "contents": {"plan_format_version": "1.2", "resource_changes": [budget([n]), s]}}]
	count(p.deny) == 0 with input as array.concat(fixture.plan([ok_budget, ok_subscription]), second)
}

test_violation_address_outside_usecase_module if {
	b := change("aws_budgets_budget", "aws_budgets_budget.this", {"notification": [notification("ACTUAL", 100)]})
	s := change("aws_ce_anomaly_subscription", "aws_ce_anomaly_subscription.this", {"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": "arn:aws:sns:ap-northeast-1:123456789012:other"}]})
	fixture.has("[PLAN-FINOPS-05]", p.deny) with input as fixture.plan([b, s])
}

test_violation_instance_without_subscription if {
	b2 := change("aws_budgets_budget", "module.finops_admin.module.budget.aws_budgets_budget.this", {"notification": [notification("ACTUAL", 100)]})
	fixture.has("[PLAN-FINOPS-05]", p.deny) with input as fixture.plan([ok_budget, ok_subscription, b2])
}

test_pass_usecase_as_root if {
	b := change("aws_budgets_budget", "module.budget.aws_budgets_budget.this", {"notification": [notification("ACTUAL", 100)]})
	s := change("aws_ce_anomaly_subscription", "module.cost_anomaly.aws_ce_anomaly_subscription.this", {"frequency": "IMMEDIATE", "subscriber": [{"type": "SNS", "address": topic}]})
	count(p.deny) == 0 with input as fixture.plan([b, s])
}

tag_address := "module.finops_admin.module.cost_allocation.aws_ce_cost_allocation_tag.service[0]"

tag(after) := change("aws_ce_cost_allocation_tag", tag_address, after)

ok_tag := tag({"tag_key": "tabp:service", "status": "Active"})

in_root(root, rcs) := [{"path": sprintf("tmp/%s.json", [root]), "contents": {"plan_format_version": "1.2", "resource_changes": array.concat([ok_budget, ok_subscription], rcs)}}]

test_pass_cost_allocation_tag_in_management_root if {
	every root in ["finops", "admin-workload"] {
		count(p.deny) == 0 with input as in_root(root, [ok_tag])
	}
}

test_violation_cost_allocation_tag_outside_management_root if {
	every root in ["admin-identity", "dev-workload", "p"] {
		msgs := p.deny with input as in_root(root, [ok_tag])
		count(msgs) == 1
		fixture.has(sprintf("[PLAN-FINOPS-06] tmp/%s.json: %s を、", [root, tag_address]), msgs)
	}
}

test_violation_cost_allocation_tag_value if {
	every pair in [
		["tag_key", {"tag_key": "tabp:registry-owner", "status": "Active"}],
		["tag_key", {"tag_key": "other:service", "status": "Active"}],
		["tag_key", {"tag_key": null, "status": "Active"}],
		["tag_key", {"status": "Active"}],
		["status", {"tag_key": "tabp:service", "status": "Inactive"}],
		["status", {"tag_key": "tabp:service", "status": true}],
		["status", {"tag_key": "tabp:service"}],
	] {
		[key, after] := pair
		msgs := p.deny with input as in_root("admin-workload", [tag(after)])
		count(msgs) == 1
		fixture.has(sprintf("[PLAN-FINOPS-06] tmp/admin-workload.json: %s の %s が", [tag_address, key]), msgs)
	}
}

test_violation_cost_allocation_tag_unknown if {
	every key in ["tag_key", "status"] {
		c := object.union(ok_tag, {"change": {"after_unknown": {key: true}}})
		msgs := p.deny with input as in_root("admin-workload", [c])
		fixture.has(sprintf("[PLAN-FINOPS-06] tmp/admin-workload.json: %s の %s が plan で決まりません", [tag_address, key]), msgs)
	}
}

# 有効にした後の plan（before を持つ行）。
existing_tag(actions, before, after) := object.union(ok_tag, {"change": {"actions": actions, "before": before, "after": after}})

active := {"tag_key": "tabp:service", "status": "Active"}

test_pass_cost_allocation_tag_unchanged_or_reactivated if {
	every c in [existing_tag(["no-op"], active, active), existing_tag(["update"], object.union(active, {"status": "Inactive"}), active)] {
		count(p.deny) == 0 with input as in_root("admin-workload", [c])
	}
}

test_violation_cost_allocation_tag_deactivated if {
	msgs := p.deny with input as in_root("admin-workload", [existing_tag(["update"], active, object.union(active, {"status": "Inactive"}))])
	count(msgs) == 1
	fixture.has(sprintf("[PLAN-FINOPS-06] tmp/admin-workload.json: %s の status が Inactive です", [tag_address]), msgs)
}

# 宣言の key も同時に変えた形。前の key は有効なまま管理から外れる。
test_violation_cost_allocation_tag_key_renamed if {
	msgs := p.deny with input as in_root("admin-workload", [existing_tag(["update"], object.union(active, {"tag_key": "old:service"}), active)])
	count(msgs) == 1
	fixture.has(sprintf("[PLAN-FINOPS-06] tmp/admin-workload.json: %s の tag_key を old:service から変えています", [tag_address]), msgs)
}

test_violation_two_cost_allocation_tags if {
	other := object.union(ok_tag, {"address": "module.finops_dev.module.cost_allocation.aws_ce_cost_allocation_tag.service[0]"})
	every root in ["finops", "admin-workload"] {
		msgs := p.deny with input as in_root(root, [ok_tag, other])
		msgs == {sprintf("[PLAN-FINOPS-06] tmp/%s.json: コスト配分タグが 2 件あります（組織に1件）", [root])}
	}
}

test_violation_reference_without_cost_allocation_tag if {
	msgs := p.deny with input as in_root("finops", [])
	msgs == {"[PLAN-FINOPS-06] tmp/finops.json: module.finops_admin にコスト配分タグがありません（この root では必ず作る）"}
	count(p.deny) == 0 with input as in_root("admin-workload", [])
}

# メンバー用の instance だけが作る形。件数・root・値の検査は通る。
test_violation_reference_with_tag_only_in_member_instance if {
	member := object.union(ok_tag, {"address": "module.finops_dev.module.cost_allocation.aws_ce_cost_allocation_tag.service[0]"})
	msgs := p.deny with input as in_root("finops", [member])
	msgs == {"[PLAN-FINOPS-06] tmp/finops.json: module.finops_admin にコスト配分タグがありません（この root では必ず作る）"}
}

test_violation_cost_allocation_tag_recreated_at_another_address if {
	old := object.union(existing_tag(["delete"], object.union(active, {"tag_key": "old:service"}), null), {"address": "module.finops.module.cost_allocation.aws_ce_cost_allocation_tag.old[0]"})
	msgs := p.deny with input as in_root("admin-workload", [old, ok_tag])
	count(msgs) == 1
	fixture.has(sprintf("[PLAN-FINOPS-06] tmp/admin-workload.json: %s を削除する plan に、%s が残っています", [old.address, tag_address]), msgs)
}

# key を終える plan。削除を許すかは plan.stateful_protection が見る。
test_pass_cost_allocation_tag_deleted if {
	count(p.deny) == 0 with input as in_root("admin-workload", [existing_tag(["delete"], active, null)])
}

test_violation_cost_allocation_tag_without_after if {
	every c in [{"actions": ["create"]}, {"actions": ["create"], "after": null}, {"actions": ["update"], "before": active, "after": []}] {
		rc := object.union(object.remove(ok_tag, ["change"]), {"change": c})
		msgs := p.deny with input as in_root("admin-workload", [rc])
		fixture.has(sprintf("[PLAN-FINOPS-06] tmp/admin-workload.json: %s の変更後の値を読めません", [tag_address]), msgs)
	}
}

test_violation_cost_allocation_tag_declaration_shape if {
	t := data.policy_plan.finops.cost_allocation_tag
	every bad in [
		null,
		object.remove(t, ["roots"]),
		object.union(t, {"roots": []}),
		object.union(t, {"roots": {"a": "finops"}}),
		object.union(t, {"roots": ["finops", 1]}),
		object.remove(t, ["required_instances"]),
		object.union(object.remove(t, ["required_instances"]), {"required_instances": {}}),
		object.union(t, {"required_instances": ["finops"]}),
		object.union(t, {"required_instances": {"other": "module.finops_admin"}}),
		object.union(t, {"required_instances": {"finops": 1}}),
		object.union(t, {"required_instances": {"finops": "finops_admin"}}),
		object.union(t, {"type": 1}),
		object.union(t, {"type": ""}),
		object.union(t, {"key": "service"}),
		object.union(t, {"extra": 1}),
	] {
		fixture.has("[PLAN-FINOPS-00] 宣言", p.deny) with input as in_root("admin-workload", [ok_tag])
			with data.policy_plan.finops as object.union(decl_without("cost_allocation_tag"), {"cost_allocation_tag": bad})
	}
}
