package plan.env_guardduty_wiring_test

import data.plan.env_guardduty_wiring as policy
import data.plan.fixture

d := data.policy_plan.guardduty_wiring

version := data.policy_plan.plan_format_version

file(root, rcs) := {"path": sprintf("tmp/tf-policy/run/env/inputs/%s.json", [root]), "contents": {"plan_format_version": version, "resource_changes": rcs}}

destination(region, arn) := {
	"address": sprintf("%s[%q]", [d.destination, region]),
	"type": "aws_guardduty_publishing_destination",
	"change": {"actions": ["create"], "after": {"region": region, "destination_arn": arn}, "after_unknown": {}},
}

ok_destinations := [destination(r, d.destination_arn) | some r in d.regions]

write_statement(condition) := {"Sid": d.statement, "Effect": "Allow", "Action": "s3:PutObject", "Resource": "arn:aws:s3:::b/*", "Condition": condition}

ok_condition := {"StringEquals": {"aws:SourceAccount": d.source_account, "aws:SourceArn": d.source_arns}}

bucket_policy(statements) := {
	"address": d.bucket_policy,
	"type": "aws_s3_bucket_policy",
	"change": {"actions": ["create"], "after": {"policy": json.marshal({"Version": "2012-10-17", "Statement": statements})}, "after_unknown": {}},
}

location := {"Sid": "AWSGuardDutyGetBucketLocation", "Effect": "Allow", "Action": "s3:GetBucketLocation", "Resource": "arn:aws:s3:::b", "Condition": ok_condition}

ok_policy := bucket_policy([location, write_statement(ok_condition)])

# 途中の木では実物の env_mock_roots に root が無いので、照合に要る root をここで持つ。
mock_roots := {r: {"dir": replace(r, "env-", "env/"), "namespaces": ["plan.env_guardduty_wiring"]} | some r in ["env-security", "env-log-archive"]}

p := {"deny": msgs} if {
	msgs := policy.deny with data.policy_plan.env_mock_roots as mock_roots
}

inputs(dests, policies) := [file(d.security_root, dests), file(d.log_archive_root, policies)]

ok := inputs(ok_destinations, [ok_policy])

test_pass_both_roots_match_the_declaration if {
	count(p.deny) == 0 with input as ok
}

test_pass_destination_being_deleted_is_not_counted if {
	gone := {"address": sprintf("%s[%q]", [d.destination, "eu-west-1"]), "type": "aws_guardduty_publishing_destination", "change": {"actions": ["delete"], "after": null, "after_unknown": {}}}
	count(p.deny) == 0 with input as inputs(array.concat(ok_destinations, [gone]), [ok_policy])
}

test_violation_security_root_missing if {
	msgs := p.deny with input as [file(d.log_archive_root, [ok_policy])]
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 0 件", [d.security_root]), msgs)
	count(msgs) == 1
}

test_violation_log_archive_root_missing if {
	msgs := p.deny with input as [file(d.security_root, ok_destinations)]
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 0 件", [d.log_archive_root]), msgs)
	count(msgs) == 1
}

test_violation_reference_input_only if {
	msgs := p.deny with input as fixture.plan([ok_policy])
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 0 件", [d.security_root]), msgs)
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 0 件", [d.log_archive_root]), msgs)
}

test_violation_root_twice if {
	msgs := p.deny with input as array.concat(ok, [file(d.security_root, ok_destinations)])
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 2 件", [d.security_root]), msgs)
}

test_violation_plan_format_version if {
	old := {"path": sprintf("x/%s.json", [d.security_root]), "contents": {"plan_format_version": "0.1", "resource_changes": ok_destinations}}
	msgs := p.deny with input as [old, file(d.log_archive_root, [ok_policy])]
	fixture.has(sprintf("[PLAN-GDW-00] x/%s.json: plan_format_version が ", [d.security_root]), msgs)
	not fixture.has("[PLAN-GDW-01]", msgs)
}

test_violation_declaration_malformed if {
	msgs := p.deny with input as ok with data.policy_plan.guardduty_wiring as object.remove(d, ["statement"])
	fixture.has("[PLAN-GDW-00] 宣言 guardduty_wiring・env_mock_roots・plan_format_version の形が違います", msgs)
}

test_violation_declared_root_without_the_namespace if {
	msgs := policy.deny with input as ok with data.policy_plan.env_mock_roots as object.union(mock_roots, {"env-log-archive": {"dir": "env/log-archive", "namespaces": []}})
	fixture.has("[PLAN-GDW-00] 宣言 guardduty_wiring・env_mock_roots・plan_format_version の形が違います", msgs)
}

# sample:begin
# このリポジトリの開発に使う組織の止める形（security-tooling/ADR-0104 の「このリポジトリの運用」）: 送り手の plan に書き出し先が
# 無く、受け手は止める前の detector の ID を許したまま。
test_pass_sample_no_destination_while_stopped if {
	count(p.deny) == 0 with input as inputs([], [ok_policy])
}

# 止める apply の plan（書き出し先の削除だけ）も、書き出し先の無い形として受ける。
test_pass_sample_destinations_being_deleted_while_stopped if {
	gone := [{"address": sprintf("%s[%q]", [d.destination, r]), "type": "aws_guardduty_publishing_destination", "change": {"actions": ["delete"], "after": null, "after_unknown": {}}} | some r in d.regions]
	count(p.deny) == 0 with input as inputs(gone, [ok_policy])
}

# 止める形を受けても、受け手の照合は変わらない。
test_violation_sample_no_destination_with_bucket_policy_missing if {
	msgs := p.deny with input as inputs([], [])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s が 0 件", [d.log_archive_root, d.bucket_policy]), msgs)
	count(msgs) == 1
}

# 0 件を受けるのは送り手の plan の全体で数えたときだけ。宣言の外のリージョンにだけ在る形は、宣言のリージョンのすべての欠けと
# 宣言の外のリージョンで落ちる。
test_violation_sample_destination_only_outside_declared_regions if {
	msgs := p.deny with input as inputs([destination("eu-west-1", d.destination_arn)], [ok_policy])
	every r in d.regions {
		fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: リージョン %s の書き出し先（%s）が 0 件", [d.security_root, r, d.destination]), msgs)
	}
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: %s[\"eu-west-1\"] のリージョン", [d.security_root, d.destination]), msgs)
	count(msgs) == count(d.regions) + 1
}

# 型を欠くか違う書き出し先の変更は、書き出し先の0件と読まず、address を名指して落とす。宣言の外の module の address も同じ。
test_violation_sample_destination_type_missing_or_other if {
	every rc in [
		object.remove(destination(d.regions[0], d.destination_arn), ["type"]),
		object.union(destination(d.regions[0], d.destination_arn), {"type": "aws_s3_bucket"}),
		object.remove(object.union(destination(d.regions[0], d.destination_arn), {"address": "module.other.aws_guardduty_publishing_destination.x"}), ["type"]),
		object.remove(object.union(destination(d.regions[0], d.destination_arn), {"address": "module.other.aws_guardduty_publishing_destination.this[\"stage]blue\"]"}), ["type"]),
	] {
		msgs := p.deny with input as inputs([rc], [ok_policy])
		fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: %s の type が aws_guardduty_publishing_destination ではありません", [d.security_root, rc.address]), msgs)
		count(msgs) == 1
	}
}

# module の名前が書き出し先の型と同じ字面でも、resource の型の位置が違えば数えない。
test_pass_sample_module_named_like_destination_type if {
	other := {"address": "module.aws_guardduty_publishing_destination.aws_s3_bucket.logs", "type": "aws_s3_bucket", "change": {"actions": ["create"], "after": {}, "after_unknown": {}}}
	count(p.deny) == 0 with input as inputs([other], [ok_policy])
}

# 書き出し先の型を名指さない address の、ほかの型の変更は数えない。
test_pass_sample_other_type_without_destination_address if {
	other := {"address": "module.security_tooling.aws_s3_bucket.publishing_destination_x", "type": "aws_s3_bucket", "change": {"actions": ["create"], "after": {}, "after_unknown": {}}}
	count(p.deny) == 0 with input as inputs([other], [ok_policy])
}

# sample:end
test_violation_region_missing if {
	msgs := p.deny with input as inputs([destination(d.regions[0], d.destination_arn)], [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: リージョン %s の書き出し先", [d.security_root, d.regions[1]]), msgs)
	count(msgs) == 1
}

test_violation_region_not_declared if {
	msgs := p.deny with input as inputs(array.concat(ok_destinations, [destination("eu-west-1", d.destination_arn)]), [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: %s[\"eu-west-1\"] のリージョン", [d.security_root, d.destination]), msgs)
	count(msgs) == 1
}

test_violation_region_twice if {
	msgs := p.deny with input as inputs(array.concat(ok_destinations, [destination(d.regions[0], d.destination_arn)]), [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: リージョン %s の書き出し先（%s）が 2 件", [d.security_root, d.regions[0], d.destination]), msgs)
}

test_violation_destination_arn_mismatch if {
	vault := "arn:aws:s3:::tabp-log-archive-audit-123456789012-ap-northeast-1-an"
	msgs := p.deny with input as inputs([destination(d.regions[0], d.destination_arn), destination(d.regions[1], vault)], [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: %s[%q] の destination_arn が ", [d.security_root, d.destination, d.regions[1]]), msgs)
	count(msgs) == 1
}

test_violation_destination_arn_unknown if {
	unknown := {"address": sprintf("%s[%q]", [d.destination, d.regions[0]]), "type": "aws_guardduty_publishing_destination", "change": {"actions": ["create"], "after": {"region": d.regions[0]}, "after_unknown": {"destination_arn": true}}}
	msgs := p.deny with input as inputs([unknown, destination(d.regions[1], d.destination_arn)], [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: %s[%q] の destination_arn が ", [d.security_root, d.destination, d.regions[0]]), msgs)
}

test_violation_bucket_policy_missing if {
	msgs := p.deny with input as inputs(ok_destinations, [])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s が 0 件", [d.log_archive_root, d.bucket_policy]), msgs)
	count(msgs) == 1
}

test_violation_bucket_policy_unknown if {
	unknown := {"address": d.bucket_policy, "type": "aws_s3_bucket_policy", "change": {"actions": ["create"], "after": {}, "after_unknown": {"policy": true}}}
	msgs := p.deny with input as inputs(ok_destinations, [unknown])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の policy を読めません", [d.log_archive_root, d.bucket_policy]), msgs)
	count(msgs) == 1
}

test_violation_write_statement_missing if {
	msgs := p.deny with input as inputs(ok_destinations, [bucket_policy([location])])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の Sid %s の文が 0 件", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
	count(msgs) == 1
}

test_violation_write_statement_twice if {
	msgs := p.deny with input as inputs(ok_destinations, [bucket_policy([location, write_statement(ok_condition), write_statement(ok_condition)])])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の Sid %s の文が 2 件", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
}

test_violation_source_account_mismatch if {
	condition := {"StringEquals": {"aws:SourceAccount": "222222222222", "aws:SourceArn": d.source_arns}}
	msgs := p.deny with input as inputs(ok_destinations, [bucket_policy([location, write_statement(condition)])])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の %s の StringEquals の aws:SourceAccount が ", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
	count(msgs) == 1
}

test_violation_condition_missing if {
	msgs := p.deny with input as inputs(ok_destinations, [bucket_policy([location, object.remove(write_statement(ok_condition), ["Condition"])])])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の %s の StringEquals の aws:SourceAccount が ", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の %s の StringEquals の aws:SourceArn の集合 ", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
}

test_violation_extra_detector_arn if {
	extra := "arn:aws:guardduty:eu-west-1:333333333333:detector/0123456789abcdef0123456789abcdef"
	condition := {"StringEquals": {"aws:SourceAccount": d.source_account, "aws:SourceArn": array.concat(d.source_arns, [extra])}}
	msgs := p.deny with input as inputs(ok_destinations, [bucket_policy([location, write_statement(condition)])])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の %s の StringEquals の aws:SourceArn の集合 ", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
	count(msgs) == 1
}

test_violation_swapped_detector_ids if {
	swapped := [
		replace(d.source_arns[0], regex.find_n(`detector/.*$`, d.source_arns[0], 1)[0], regex.find_n(`detector/.*$`, d.source_arns[1], 1)[0]),
		replace(d.source_arns[1], regex.find_n(`detector/.*$`, d.source_arns[1], 1)[0], regex.find_n(`detector/.*$`, d.source_arns[0], 1)[0]),
	]
	condition := {"StringEquals": {"aws:SourceAccount": d.source_account, "aws:SourceArn": swapped}}
	msgs := p.deny with input as inputs(ok_destinations, [bucket_policy([location, write_statement(condition)])])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の %s の StringEquals の aws:SourceArn の集合 ", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
	count(msgs) == 1
}

test_violation_detector_arn_missing if {
	condition := {"StringEquals": {"aws:SourceAccount": d.source_account, "aws:SourceArn": [d.source_arns[0]]}}
	msgs := p.deny with input as inputs(ok_destinations, [bucket_policy([location, write_statement(condition)])])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の %s の StringEquals の aws:SourceArn の集合 ", [d.log_archive_root, d.bucket_policy, d.statement]), msgs)
	count(msgs) == 1
}

test_violation_declared_plan_format_version_not_a_string if {
	msgs := p.deny with input as ok with data.policy_plan.plan_format_version as 1
	fixture.has("[PLAN-GDW-00] 宣言 guardduty_wiring・env_mock_roots・plan_format_version の形が違います", msgs)
	count(msgs) == 1
}

test_violation_resource_changes_not_an_array if {
	keyed := {"path": sprintf("x/%s.json", [d.security_root]), "contents": {"plan_format_version": version, "resource_changes": {"a": ok_destinations[0], "b": ok_destinations[1]}}}
	msgs := p.deny with input as [keyed, file(d.log_archive_root, [ok_policy])]
	fixture.has(sprintf("[PLAN-GDW-00] x/%s.json: resource_changes が配列ではありません", [d.security_root]), msgs)
	not fixture.has("[PLAN-GDW-01]", msgs)
	count(msgs) == 1
}

test_violation_resource_changes_missing if {
	rcs_of := {d.security_root: ok_destinations, d.log_archive_root: [ok_policy]}
	every root, _ in rcs_of {
		missing := {"path": sprintf("x/%s.json", [root]), "contents": {"plan_format_version": version}}
		others := [file(r, rcs) | some r, rcs in rcs_of; r != root]
		msgs := p.deny with input as array.concat([missing], others)
		msgs == {sprintf("[PLAN-GDW-00] x/%s.json: resource_changes が配列ではありません", [root])}
	}
}

test_violation_destination_change_malformed if {
	broken := {"address": sprintf("%s[%q]", [d.destination, d.regions[0]]), "type": "aws_guardduty_publishing_destination", "change": {"actions": ["create"], "after": "x"}}
	msgs := p.deny with input as inputs([broken, destination(d.regions[1], d.destination_arn)], [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: リージョン %s の書き出し先", [d.security_root, d.regions[0]]), msgs)
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: %s[%q] の destination_arn が ", [d.security_root, d.destination, d.regions[0]]), msgs)
}

test_violation_bucket_policy_change_malformed if {
	broken := {"address": d.bucket_policy, "type": "aws_s3_bucket_policy"}
	msgs := p.deny with input as inputs(ok_destinations, [broken])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s の policy を読めません", [d.log_archive_root, d.bucket_policy]), msgs)
	count(msgs) == 1
}

test_violation_destination_at_another_address if {
	other := {
		"address": sprintf("module.other.aws_guardduty_publishing_destination.this[%q]", [d.regions[0]]),
		"type": "aws_guardduty_publishing_destination",
		"change": {"actions": ["create"], "after": {"region": d.regions[0], "destination_arn": d.destination_arn}, "after_unknown": {}},
	}
	msgs := p.deny with input as inputs(array.concat(ok_destinations, [other]), [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: リージョン %s の書き出し先（%s）が 2 件", [d.security_root, d.regions[0], d.destination]), msgs)
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: module.other.aws_guardduty_publishing_destination.this[%q] は、宣言の書き出し先の address", [d.security_root, d.regions[0]]), msgs)
}

test_violation_destination_only_at_another_address if {
	other := {
		"address": sprintf("module.other.aws_guardduty_publishing_destination.this[%q]", [d.regions[0]]),
		"type": "aws_guardduty_publishing_destination",
		"change": {"actions": ["create"], "after": {"region": d.regions[0], "destination_arn": d.destination_arn}, "after_unknown": {}},
	}
	msgs := p.deny with input as inputs([other, destination(d.regions[1], d.destination_arn)], [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: module.other.aws_guardduty_publishing_destination.this[%q] は、宣言の書き出し先の address", [d.security_root, d.regions[0]]), msgs)
	count(msgs) == 1
}

test_violation_empty_input if {
	msgs := p.deny with input as []
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 0 件", [d.security_root]), msgs)
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 0 件", [d.log_archive_root]), msgs)
	count(msgs) == 2
}

test_violation_region_unknown if {
	unknown := {"address": sprintf("%s[%q]", [d.destination, d.regions[0]]), "type": "aws_guardduty_publishing_destination", "change": {"actions": ["create"], "after": {"destination_arn": d.destination_arn}, "after_unknown": {"region": true}}}
	msgs := p.deny with input as inputs([unknown, destination(d.regions[1], d.destination_arn)], [ok_policy])
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: リージョン %s の書き出し先", [d.security_root, d.regions[0]]), msgs)
	fixture.has(sprintf("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/%s.json: %s[%q] のリージョン null は", [d.security_root, d.destination, d.regions[0]]), msgs)
	not fixture.has("[PLAN-GDW-01] tmp/tf-policy/run/env/inputs/env-security.json: module.security_tooling.module.finding_export.aws_guardduty_publishing_destination.this[\"ap-northeast-1\"] の destination_arn", msgs)
}

# 途中の木でも、guardduty_wiring の宣言には送り手と受け手の両方を残す。
placing(roots) := json.patch(data.policy_plan, [{"op": "replace", "path": "/env_mock_roots", "value": {r: e | some r, e in mock_roots; r in roots}}])

at_stage(inp, roots, unplaced) := msgs if {
	msgs := policy.deny with input as inp with data.policy_plan as placing(roots) with data.policy_env as {"unplaced_envs": unplaced}
}

test_pass_neither_root_placed if {
	count(at_stage([], [], ["security", "log-archive"])) == 0
}

test_violation_malformed_declaration_while_neither_placed if {
	broken := json.patch(placing([]), [{"op": "remove", "path": "/guardduty_wiring/statement"}])
	msgs := policy.deny with input as [] with data.policy_plan as broken with data.policy_env as {"unplaced_envs": ["security", "log-archive"]}
	fixture.has("[PLAN-GDW-00] 宣言", msgs)
}

# 受け手だけを置いた木でも、受け手の側の条件は照らす。
test_only_log_archive_placed if {
	roots := [d.log_archive_root]
	count(at_stage([file(d.log_archive_root, [ok_policy])], roots, ["security"])) == 0
	wrong := bucket_policy([location, write_statement({"StringEquals": {"aws:SourceAccount": "other", "aws:SourceArn": d.source_arns}})])
	fixture.has("[PLAN-GDW-02]", at_stage([file(d.log_archive_root, [wrong])], roots, ["security"]))
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 0 件", [d.log_archive_root]), at_stage([], roots, ["security"]))
}

elsewhere := {"address": "module.audit_evidence.module.archive.aws_s3_bucket_policy.this", "type": "aws_s3_bucket_policy", "change": {"actions": ["create"], "after": {}, "after_unknown": {}}}

# 受けの module の外に在る変更の、address の形。
outside_shapes := [
	{"address": `module.audit_evidence["a]b"].module.archive[0].aws_s3_bucket.this["c.d"]`, "type": "aws_s3_bucket"},
	{"address": "module.audit_evidence.data.aws_region.current", "mode": "data", "type": "aws_region"},
	{"address": "module.別名·x.data.aws_region.current", "mode": "data", "type": "aws_region"},
	{"address": `module.audit_evidence["a]\"b\\"].module.archive.aws_s3_bucket.this`, "type": "aws_s3_bucket"},
	{"address": "aws_s3_bucket.this", "deposed": "00000000", "type": "aws_s3_bucket", "change": {"actions": ["delete"]}},
]

test_pass_landing_not_placed_before_security if {
	every rcs in [[], [elsewhere], outside_shapes] {
		count(at_stage([file(d.log_archive_root, rcs)], [d.log_archive_root], ["security"])) == 0
	}
}

test_violation_landing_partly_placed_before_security if {
	every rc in [
		{"address": "module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["create"], "after": {}, "after_unknown": {}}},
		{"address": "module.audit_evidence.module.guardduty_landing.aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["create"], "after": {}, "after_unknown": {}}},
		{"address": "module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["delete"], "after": null, "after_unknown": {}}},
		{"address": "module.audit_evidence.module.guardduty_landing[0].data.aws_region.current", "mode": "data", "type": "aws_region", "change": {"actions": ["read"], "after": {}, "after_unknown": {}}},
		{"address": "module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["no-op"], "after": {}, "after_unknown": {}}},
		{"address": "module.audit_evidence[0].module.guardduty_landing[0].aws_s3_bucket.this", "type": "aws_s3_bucket"},
		{"address": `module.audit_evidence["a]b"].module.guardduty_landing["c]\"d"].aws_s3_bucket.this`, "type": "aws_s3_bucket"},
		{"type": "aws_s3_bucket"},
		{"address": ""},
		{"address": " "},
		{"address": "module.audit_evidence.module.guardduty_landing[0]"},
		{"address": "module.audit_evidence[0.module.guardduty_landing.aws_s3_bucket.this"},
		"x",
	] {
		every rcs in [[elsewhere, rc], [rc, elsewhere]] {
			msgs := at_stage([file(d.log_archive_root, rcs)], [d.log_archive_root], ["security"])
			fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s が 0 件です", [d.log_archive_root, d.bucket_policy]), msgs)
		}
	}
}

# 送り手を置いていない段でも、受け手の plan の件数と形は照らす。
test_violation_landing_input_shape_before_security if {
	f := file(d.log_archive_root, [])
	fixture.has(sprintf("[PLAN-GDW-00] 入力に root %s の plan が 2 件", [d.log_archive_root]), at_stage([f, f], [d.log_archive_root], ["security"]))
	every patch in [
		{"op": "replace", "path": "/contents/plan_format_version", "value": "0"},
		{"op": "replace", "path": "/contents/resource_changes", "value": {}},
	] {
		fixture.has("[PLAN-GDW-00] ", at_stage([json.patch(f, [patch])], [d.log_archive_root], ["security"]))
	}
}

test_violation_landing_policy_twice_before_security if {
	msgs := at_stage([file(d.log_archive_root, [ok_policy, ok_policy])], [d.log_archive_root], ["security"])
	fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s が 2 件です", [d.log_archive_root, d.bucket_policy]), msgs)
}

# plan を取る宣言に security が在る間は、置いていない env の一覧に在っても0件を受けない。
test_violation_landing_absent_after_security_placed if {
	every unplaced in [[], ["security"]] {
		msgs := at_stage(inputs(ok_destinations, [elsewhere]), object.keys(mock_roots), unplaced)
		fixture.has(sprintf("[PLAN-GDW-02] tmp/tf-policy/run/env/inputs/%s.json: %s が 0 件です", [d.log_archive_root, d.bucket_policy]), msgs)
	}
}

# 宣言の address を書き誤ると、受けの Bucket Policy を0件と数える。
test_violation_bucket_policy_declared_outside_the_landing_module if {
	every address in ["module.audit_evidence.module.guardduty_landings[0].aws_s3_bucket_policy.this", "module.audit_evidence.module.archive.aws_s3_bucket_policy.this"] {
		moved := json.patch(placing([d.log_archive_root]), [{"op": "replace", "path": "/guardduty_wiring/bucket_policy", "value": address}])
		msgs := policy.deny with input as [file(d.log_archive_root, [])] with data.policy_plan as moved with data.policy_env as {"unplaced_envs": ["security"]}
		fixture.has("[PLAN-GDW-00] 宣言", msgs)
	}
}

test_violation_only_security_placed if {
	msgs := at_stage([file(d.security_root, ok_destinations)], [d.security_root], ["log-archive"])
	fixture.has("[PLAN-GDW-00] 書き出しの送り手の env-security だけが在り", msgs)
	count(msgs) == 1
}

test_violation_placed_root_dropped_from_env_mock_roots if {
	msgs := policy.deny with input as ok with data.policy_plan as placing([d.log_archive_root]) with data.policy_env as {"unplaced_envs": []}
	fixture.has("[PLAN-GDW-00] 宣言", msgs)
}

# 宣言の root を置いていない env の root へ向けて、照合を外せない。
test_violation_declaration_points_at_another_root if {
	every key in ["security_root", "log_archive_root"] {
		moved := json.patch(placing(object.keys(mock_roots)), [{"op": "replace", "path": sprintf("/guardduty_wiring/%s", [key]), "value": "env-dev"}])
		msgs := policy.deny with input as ok with data.policy_plan as moved with data.policy_env as {"unplaced_envs": ["dev"]}
		fixture.has("[PLAN-GDW-00] 宣言", msgs)
	}
}
