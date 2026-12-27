package plan.ecs_account_defaults_test

import data.plan.ecs_account_defaults as p

ob_decl := {"unused_regions": {"used_regions": ["ap-northeast-1", "us-east-1"]}}

ab_decl := {"regional": {"analyzer": "aws_accessanalyzer_analyzer"}}

reference_instances := {"module.account_baseline_dev": "dev", "module.account_baseline_admin": "admin"}

es_decl := {"type": "aws_ecs_account_setting_default", "name": "containerInsights", "value": "enhanced", "reference": {"root": "account-baseline", "instances": reference_instances}}

plan_of(path, rcs) := [{"path": path, "contents": {"plan_format_version": "1.2", "resource_changes": rcs}}]

setting(instance, region, after) := {
	"address": sprintf("%s.module.ecs_account_defaults.aws_ecs_account_setting_default.container_insights[%q]", [instance, region]),
	"mode": "managed",
	"type": "aws_ecs_account_setting_default",
	"change": {"actions": ["create"], "after": object.union({"region": region}, after), "after_unknown": {}},
}

good(instance, region) := setting(instance, region, {"name": "containerInsights", "value": "enhanced"})

analyzer(instance, env) := {
	"address": sprintf("%s.module.regional_controls.aws_accessanalyzer_analyzer.this[\"ap-northeast-1\"]", [instance]),
	"mode": "managed",
	"type": "aws_accessanalyzer_analyzer",
	"change": {"actions": ["create"], "after": {"analyzer_name": sprintf("tabp-%s-external", [env]), "region": "ap-northeast-1", "type": "ACCOUNT"}, "after_unknown": {}},
}

member(instance, env) := [analyzer(instance, env), good(instance, "ap-northeast-1"), good(instance, "us-east-1")]

reference := plan_of("tmp/tf-policy/account-baseline.json", array.concat(
	member("module.account_baseline_dev", "dev"),
	member("module.account_baseline_admin", "admin"),
))

denies(files) := msgs if {
	msgs := p.deny with input as files with data.policy_plan.organization_baseline as ob_decl with data.policy_plan.account_baseline as ab_decl with data.policy_plan.ecs_account_defaults as es_decl
}

only(id, msgs) if {
	count(msgs) > 0
	every m in msgs {
		startswith(m, id)
	}
}

# reference の宣言（PLAN-ECSD-05）に当たらない名前のファイル。1つの instance の分岐だけを見る。
ref_with(rcs) := plan_of("tmp/tf-policy/x.json", rcs)

reference_with(rcs) := plan_of("tmp/tf-policy/account-baseline.json", rcs)

test_pass_reference if {
	count(denies(reference)) == 0
}

# 実 plan（env の root）。apply の後の読み戻しは no-op で、after に値を持つ。
test_pass_real_plan_readback if {
	every env in ["admin", "security", "log-archive", "dev", "stg", "prd"] {
		rcs := [noop(r) | some r in member("module.account_baseline", env)]
		count(denies(plan_of(sprintf("tmp/ci-policy/%s-workload.json", [env]), rcs))) == 0
	}
}

noop(r) := object.union(r, {"change": object.union(r.change, {"actions": ["no-op"]})})

# apply の後の読み戻しでも、値が違えば落ちる（no-op を値の検査から外さない）。
test_violation_real_plan_readback_disabled if {
	bad := noop(setting("module.account_baseline", "us-east-1", {"name": "containerInsights", "value": "disabled"}))
	rcs := [noop(analyzer("module.account_baseline", "dev")), noop(good("module.account_baseline", "ap-northeast-1")), bad]
	msgs := denies(plan_of("tmp/ci-policy/dev-workload.json", rcs))
	only("[PLAN-ECSD-02]", msgs)
	some m in msgs
	contains(m, bad.address)
}

test_pass_with_other_usecase_plans if {
	other := plan_of("tmp/tf-policy/image-registry.json", [{"address": "module.x.aws_ecr_repository.this", "mode": "managed", "type": "aws_ecr_repository", "change": {"actions": ["create"], "after": {}, "after_unknown": {}}}])
	count(denies(array.concat(reference, other))) == 0
}

test_violation_member_missing_region if {
	only("[PLAN-ECSD-01]", denies(ref_with([analyzer("module.account_baseline_dev", "dev"), good("module.account_baseline_dev", "ap-northeast-1")])))
}

test_violation_member_zero if {
	only("[PLAN-ECSD-01]", denies(ref_with([analyzer("module.account_baseline_dev", "dev")])))
}

test_violation_member_extra_region if {
	only("[PLAN-ECSD-01]", denies(ref_with(array.concat(member("module.account_baseline_dev", "dev"), [good("module.account_baseline_dev", "eu-west-1")]))))
}

test_violation_member_duplicate_region if {
	dup := object.union(good("module.account_baseline_dev", "us-east-1"), {"address": "module.account_baseline_dev.module.other.aws_ecs_account_setting_default.container_insights[\"us-east-1\"]"})
	only("[PLAN-ECSD-01]", denies(ref_with(array.concat(member("module.account_baseline_dev", "dev"), [dup]))))
}

# 件数が合っていても、リージョンの集合が違えば落ちる。
test_violation_member_wrong_regions_same_count if {
	dup := object.union(good("module.account_baseline_dev", "us-east-1"), {"address": "module.account_baseline_dev.module.other.aws_ecs_account_setting_default.container_insights[\"us-east-1\"]"})
	every other in [dup, good("module.account_baseline_dev", "eu-west-1")] {
		only("[PLAN-ECSD-01]", denies(ref_with([analyzer("module.account_baseline_dev", "dev"), good("module.account_baseline_dev", "us-east-1"), other])))
	}
}

# 別の plan の同じ名前の instance の設定を、足りない分に数えない。
test_violation_member_zero_with_same_instance_in_other_file if {
	files := array.concat(ref_with([analyzer("module.account_baseline", "dev")]), plan_of("tmp/ci-policy/stg-workload.json", member("module.account_baseline", "stg")))
	msgs := denies(files)
	only("[PLAN-ECSD-01] tmp/tf-policy/x.json:", msgs)
	count(msgs) == 1
}

test_violation_values if {
	every after in [
		{"name": "containerInsights", "value": "enabled"},
		{"name": "containerInsights", "value": "disabled"},
		{"name": "containerInsights", "value": null},
		{"name": "containerInsights"},
		{"name": "awsvpcTrunking", "value": "enhanced"},
		{"name": null, "value": "enhanced"},
		{"value": "enhanced"},
	] {
		rcs := [analyzer("module.account_baseline_dev", "dev"), setting("module.account_baseline_dev", "ap-northeast-1", after), good("module.account_baseline_dev", "us-east-1")]
		msgs := denies(ref_with(rcs))
		only("[PLAN-ECSD-02]", msgs)
		count(msgs) == 1
	}
}

# 在る設定の更新も、値を見る。
test_violation_update if {
	updated := object.union(good("module.account_baseline", "us-east-1"), {"change": {"actions": ["update"], "after": {"name": "containerInsights", "value": "disabled", "region": "us-east-1"}, "after_unknown": {}}})
	unknown := json.patch(updated, [{"op": "remove", "path": "/change/after/value"}, {"op": "add", "path": "/change/after_unknown/value", "value": true}])
	rest := [noop(analyzer("module.account_baseline", "dev")), noop(good("module.account_baseline", "ap-northeast-1"))]
	only("[PLAN-ECSD-02]", denies(plan_of("tmp/ci-policy/dev-workload.json", array.concat(rest, [updated]))))
	only("[PLAN-ECSD-03]", denies(plan_of("tmp/ci-policy/dev-workload.json", array.concat(rest, [unknown]))))
}

# 期待するリージョンは宣言から読む。
test_regions_follow_declaration if {
	moved := {"unused_regions": {"used_regions": ["eu-west-1", "us-east-1"]}}
	rcs := [analyzer("module.account_baseline", "dev"), good("module.account_baseline", "eu-west-1"), good("module.account_baseline", "us-east-1")]
	files := plan_of("tmp/ci-policy/dev-workload.json", rcs)
	msgs := p.deny with input as files with data.policy_plan.organization_baseline as moved with data.policy_plan.account_baseline as ab_decl with data.policy_plan.ecs_account_defaults as es_decl
	count(msgs) == 0
	only("[PLAN-ECSD-01]", denies(files))
}

# 1つの root が account-baseline を2回呼ぶと、それぞれが正しくても落ちる。
test_violation_two_instances_in_one_root if {
	every env in ["dev", "stg"] {
		msgs := denies(plan_of("tmp/ci-policy/dev-workload.json", array.concat(member("module.account_baseline", "dev"), member("module.account_baseline_again", env))))
		only("[PLAN-ECSD-01]", msgs)
		count(msgs) == 1
	}
}

# 管理アカウントも外さない（account-baseline/ADR-0106 決定2）。
test_violation_admin_zero if {
	only("[PLAN-ECSD-01]", denies(ref_with([analyzer("module.account_baseline_admin", "admin")])))
}

test_violation_unknown if {
	every key in ["name", "value", "region"] {
		bad := object.union(good("module.account_baseline_dev", "ap-northeast-1"), {"change": object.union(good("module.account_baseline_dev", "ap-northeast-1").change, {"after_unknown": {key: true}})})
		fixture_has("[PLAN-ECSD-03]", denies(ref_with([analyzer("module.account_baseline_dev", "dev"), bad, good("module.account_baseline_dev", "us-east-1")])))
	}
}

# --- PLAN-ECSD-04 ---

# analyzer の無い instance の設定は、ほかの instance が正しくても検査の外に落とさない。
test_violation_config_without_instance if {
	orphan := setting("module.account_baseline_stg", "us-east-1", {"name": "containerInsights", "value": "disabled"})
	msgs := denies(plan_of("tmp/ci-policy/dev-workload.json", array.concat(member("module.account_baseline", "dev"), [orphan])))
	only("[PLAN-ECSD-04]", msgs)
	some m in msgs
	contains(m, orphan.address)
}

# 別の plan の同じ名前の instance の analyzer を、相手に数えない。
test_violation_config_with_same_instance_in_other_file if {
	orphan := setting("module.account_baseline", "us-east-1", {"name": "containerInsights", "value": "disabled"})
	msgs := denies(array.concat(plan_of("tmp/ci-policy/dev-workload.json", [orphan]), plan_of("tmp/ci-policy/stg-workload.json", member("module.account_baseline", "stg"))))
	only("[PLAN-ECSD-04] tmp/ci-policy/dev-workload.json:", msgs)
	count(msgs) == 1
}

# reference の plan は、宣言した instance と env の組がすべて在る。1つ欠けると落ちる。
test_violation_reference_instance_missing if {
	every missing in ["module.account_baseline_dev", "module.account_baseline_admin"] {
		rcs := [r | some r in reference[0].contents.resource_changes; not startswith(r.address, sprintf("%s.", [missing]))]
		msgs := denies(reference_with(rcs))
		only("[PLAN-ECSD-05]", msgs)
		some m in msgs
		contains(m, missing)
	}
}

# 欠けた instance を、別の plan の同じ名前の instance で埋めない。
test_violation_reference_instance_only_in_other_file if {
	files := array.concat(
		reference_with(member("module.account_baseline_admin", "admin")),
		ref_with(member("module.account_baseline_dev", "dev")),
	)
	msgs := denies(files)
	only("[PLAN-ECSD-05]", msgs)
	count(msgs) == 1
}

# 宣言に無い instance は、正しい設定を持っていても落ちる。
test_violation_reference_undeclared_instance if {
	msgs := denies(reference_with(array.concat(reference[0].contents.resource_changes, member("module.account_baseline_stg", "stg"))))
	only("[PLAN-ECSD-05]", msgs)
	count(msgs) == 1
}

# reference の instance の env が宣言と違えば落ちる。
test_violation_reference_instance_env_mismatch if {
	rcs := array.concat(
		member("module.account_baseline_dev", "stg"),
		member("module.account_baseline_admin", "admin"),
	)
	only("[PLAN-ECSD-05]", denies(reference_with(rcs)))
}

test_violation_no_instance if {
	only("[PLAN-ECSD-04]", denies(plan_of("tmp/ci-policy/dev-workload.json", [])))
}

# env を analyzer の名前から読めない instance は、どちらの期待にも当てない。
test_violation_env_unreadable if {
	every name in [{"analyzer_name": "other"}, {"analyzer_name": "tabp-qa-external"}, {"analyzer_name": 1}, {"analyzer_name": null}] {
		bad := object.union(analyzer("module.account_baseline_dev", "dev"), {"change": {"actions": ["create"], "after": object.union({"type": "ACCOUNT"}, name), "after_unknown": {}}})
		msgs := denies(ref_with([bad, good("module.account_baseline_dev", "ap-northeast-1"), good("module.account_baseline_dev", "us-east-1")]))
		only("[PLAN-ECSD-04] tmp/tf-policy/x.json: module.account_baseline_dev の analyzer の名前", msgs)
		count(msgs) == 1
	}
}

test_violation_decl_malformed if {
	every bad in [
		null, {"type": ""}, {"type": "aws_ecs_account_setting_default"},
		object.union(es_decl, {"type": ""}),
		object.union(es_decl, {"name": ""}),
		object.union(es_decl, {"name": 1}),
		object.union(es_decl, {"value": ""}),
		object.union(es_decl, {"value": 1}),
		object.remove(es_decl, ["reference"]),
		json.patch(es_decl, [{"op": "replace", "path": "/reference/instances", "value": {}}]),
		object.union(es_decl, {"reference": {"root": "", "instances": reference_instances}}),
		json.patch(es_decl, [{"op": "replace", "path": "/reference/instances", "value": {"module.account_baseline_dev": "nope"}}]),
	] {
		msgs := p.deny with input as reference with data.policy_plan.organization_baseline as ob_decl with data.policy_plan.account_baseline as ab_decl with data.policy_plan.ecs_account_defaults as bad
		fixture_has("[PLAN-ECSD-00]", msgs)
	}
	every bad_ob in [null, {"unused_regions": {"used_regions": []}}, {"unused_regions": {"used_regions": "us-east-1"}}, {"unused_regions": {"used_regions": ["us-east-1", 1]}}] {
		msgs := p.deny with input as reference with data.policy_plan.organization_baseline as bad_ob with data.policy_plan.account_baseline as ab_decl with data.policy_plan.ecs_account_defaults as es_decl
		fixture_has("[PLAN-ECSD-00]", msgs)
	}
	every bad_ab in [null, {"regional": {}}, {"regional": {"analyzer": ""}}, {"regional": {"analyzer": 1}}] {
		msgs := p.deny with input as reference with data.policy_plan.organization_baseline as ob_decl with data.policy_plan.account_baseline as bad_ab with data.policy_plan.ecs_account_defaults as es_decl
		only("[PLAN-ECSD-00]", msgs)
	}
}

test_declared if {
	data.policy_plan.ecs_account_defaults == es_decl
}

fixture_has(id, msgs) if {
	some m in msgs
	startswith(m, id)
}

# 組織を対象にする analyzer（security-tooling/ADR-0303）は、account-baseline の instance の目印にしない。security の workload の
# plan は、account-baseline の ACCOUNT の analyzer と、security-tooling の ORGANIZATION の analyzer を両方持つ。
org_analyzer(region, action) := {
	"address": sprintf("module.security_tooling.module.access_analyzer.aws_accessanalyzer_analyzer.this[%q]", [region]),
	"mode": "managed",
	"type": "aws_accessanalyzer_analyzer",
	"change": {"actions": [action], "after": {"analyzer_name": "tabp-organization-external", "region": region, "type": "ORGANIZATION"}, "after_unknown": {}},
}

security_workload(rcs) := plan_of("tmp/tf-policy/security-workload.json", rcs)

test_pass_account_and_organization_analyzers if {
	every action in ["create", "no-op"] {
		count(denies(security_workload(array.concat(member("module.account_baseline", "security"), [org_analyzer("ap-northeast-1", action), org_analyzer("us-east-1", action)])))) == 0
	}
}

test_violation_organization_analyzer_only if {
	msgs := denies(security_workload([org_analyzer("ap-northeast-1", "create"), good("module.account_baseline", "ap-northeast-1"), good("module.account_baseline", "us-east-1")]))
	"[PLAN-ECSD-04] 入力に account-baseline の instance（aws_accessanalyzer_analyzer の変更）がありません。ECS のアカウント設定の既定値を確かめる相手がいません" in msgs
	count({m | some m in msgs; contains(m, "tabp-organization-external")}) == 0
}

# type が ACCOUNT でない account-baseline の analyzer は目印にならず、設定は相手を欠く。
test_violation_account_baseline_analyzer_not_account_type if {
	a := json.patch(analyzer("module.account_baseline", "security"), [{"op": "replace", "path": "/change/after/type", "value": "ORGANIZATION"}])
	msgs := denies(security_workload([a, good("module.account_baseline", "ap-northeast-1"), good("module.account_baseline", "us-east-1")]))
	fixture_has(sprintf("[PLAN-ECSD-04] tmp/tf-policy/security-workload.json: %s に対応する account-baseline の instance", ["module.account_baseline.module.ecs_account_defaults.aws_ecs_account_setting_default.container_insights[\"ap-northeast-1\"]"]), msgs)
}

fixture_has(prefix, msgs) if {
	some m in msgs
	startswith(m, prefix)
}

# type が ACCOUNT でない analyzer（欄が無いもの、内部アクセスの analyzer）は目印にしない。目印が0件になり、両リージョンの設定に
# 対応する instance が無いことを報告する。
test_violation_non_account_types_not_markers if {
	every typed in [
		json.patch(analyzer("module.account_baseline", "security"), [{"op": "remove", "path": "/change/after/type"}]),
		json.patch(analyzer("module.account_baseline", "security"), [{"op": "replace", "path": "/change/after/type", "value": "ACCOUNT_INTERNAL_ACCESS"}]),
	] {
		msgs := denies(security_workload([typed, good("module.account_baseline", "ap-northeast-1"), good("module.account_baseline", "us-east-1")]))
		msgs == {
			"[PLAN-ECSD-04] 入力に account-baseline の instance（aws_accessanalyzer_analyzer の変更）がありません。ECS のアカウント設定の既定値を確かめる相手がいません",
			"[PLAN-ECSD-04] tmp/tf-policy/security-workload.json: module.account_baseline.module.ecs_account_defaults.aws_ecs_account_setting_default.container_insights[\"ap-northeast-1\"] に対応する account-baseline の instance（aws_accessanalyzer_analyzer の変更）がありません",
			"[PLAN-ECSD-04] tmp/tf-policy/security-workload.json: module.account_baseline.module.ecs_account_defaults.aws_ecs_account_setting_default.container_insights[\"us-east-1\"] に対応する account-baseline の instance（aws_accessanalyzer_analyzer の変更）がありません",
		}
	}
}
