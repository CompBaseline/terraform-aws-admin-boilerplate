package plan.env_service_provisioning_test

import data.plan.env_service_provisioning as p
import data.plan.lib

pkg := "plan.env_service_provisioning"

oidc := "module.deployment_identity.module.github_oidc."

backend := "module.state_backend.module.service_backend[0]."

role_plan := concat("", [oidc, "aws_iam_role.service[\"plan\"]"])

role_backend := concat("", [oidc, "aws_iam_role.service[\"backend\"]"])

registry_boundary := concat("", [oidc, "aws_iam_policy.boundary[\"image-registry\"]"])

bucket := concat("", [backend, "module.s3.aws_s3_bucket.this"])

listed := [role_plan, role_backend, registry_boundary, bucket]

other := concat("", [oidc, "aws_iam_policy.image_registry"])

common := [concat("", [oidc, "aws_iam_role.this[\"plan\"]"]), concat("", [oidc, "aws_iam_policy.boundary[\"ops-notification\"]"]), "module.state_backend.module.s3.aws_s3_bucket.this"]

service_decl := {"envs": ["dev", "stg"], "resources": listed, "other_resources": [other]}

mock_roots := {r: {"dir": d, "namespaces": [pkg]} |
	some r, d in {
		"env-admin-identity": "env/admin/identity", "env-security": "env/security", "env-security-identity": "env/security/identity",
		"env-dev-identity": "env/dev/identity", "env-stg-identity": "env/stg/identity",
	}
}

plan_decl := {
	"plan_format_version": "1.2",
	"env_mock_roots": mock_roots,
	"service_provisioning": service_decl,
	"deployment_identity_wildcard_allows": {"root_values": {"env-admin-identity": {}, "env-security-identity": {}, "env-dev-identity": {}, "env-stg-identity": {}}},
}

with_service(key, value) := json.patch(plan_decl, [{"op": "replace", "path": sprintf("/service_provisioning/%s", [key]), "value": value}])

rc(address) := {"address": address, "mode": "managed", "change": {"actions": ["create"]}}

file_of(root, rcs) := {"path": sprintf("tmp/tf-policy/env/inputs/%s.json", [root]), "contents": {"plan_format_version": "1.2", "resource_changes": rcs}}

file(root, addresses) := file_of(root, [rc(a) | some a in addresses])

registry := concat("", [other, "[0]"])

begun := array.concat(common, array.concat(listed, [registry]))

not_begun := array.concat(common, [registry])

# admin・security・dev・stg の順の、identity root の入力。
tree(admin, security, dev, stg) := [
	file("env-admin-identity", admin), file("env-security-identity", security),
	file("env-dev-identity", dev), file("env-stg-identity", stg),
]

whole := tree(common, common, begun, begun)

deny_with(inp, d, env) := msgs if {
	msgs := p.deny with input as inp with data.policy_plan as d with data.policy_env as env
}

msgs_of(inp) := deny_with(inp, plan_decl, {"unprovisioned_envs": []})

waiting_dev(inp) := deny_with(inp, plan_decl, {"unprovisioned_envs": ["dev"]})

missing(root, address) := sprintf("[PLAN-ESP-01] root %s の入力に、払い出しの資源 %s がありません。払い出しから外したなら、宣言 service_provisioning.resources から外してください（外せる条件は conftest/plan/README.md）", [root, address])

early(root, address) := sprintf("[PLAN-ESP-02] 払い出しの始まっていないか、払い出す env でない root %s の入力に、払い出しの資源 %s が在ります", [root, address])

undeclared(root, address) := sprintf("[PLAN-ESP-03] root %s の %s は、払い出す env の identity root にだけ在りますが、宣言にありません。払い出しの資源なら service_provisioning.resources に、そうでなければ other_resources に足してください", [root, address])

test_pass_all_begun if msgs_of(whole) == set()

test_pass_one_env_waiting if waiting_dev(tree(common, common, not_begun, begun)) == set()

test_violation_begun_without_each_resource if {
	every a in listed {
		msgs_of(tree(common, common, [x | some x in begun; x != a], begun)) == {missing("env-dev-identity", a)}
	}
}

# 残らない変更は、在るものに数えない。
test_violation_begun_resource_removed if {
	every action in ["delete", "forget"] {
		gone := object.union(object.remove(rc(bucket), ["change"]), {"change": {"actions": [action]}})
		dev := array.concat([rc(a) | some a in begun; a != bucket], [gone])
		msgs_of([file("env-admin-identity", common), file("env-security-identity", common), file_of("env-dev-identity", dev), file("env-stg-identity", begun)]) == {missing("env-dev-identity", bucket)}
	}
}

test_pass_data_source_is_not_a_resource if {
	data_row := object.union(object.remove(rc(bucket), ["mode"]), {"mode": "data"})
	msgs_of([file("env-admin-identity", common), file_of("env-security-identity", array.concat([rc(a) | some a in common], [data_row])), file("env-dev-identity", begun), file("env-stg-identity", begun)]) == set()
}

test_violation_waiting_env_with_each_resource if {
	every a in listed {
		waiting_dev(tree(common, common, array.concat(not_begun, [a]), begun)) == {early("env-dev-identity", a)}
	}
}

test_violation_other_root_with_each_resource if {
	every a in listed {
		msgs_of(tree(common, array.concat(common, [a]), begun, begun)) == {early("env-security-identity", a)}
	}
}

# 一覧に普通の資源を足すと、始まっていない env と対象外の env の root に現れる。
test_violation_ordinary_resource_listed if {
	d := with_service("resources", array.concat(listed, [common[0]]))
	msgs := deny_with(whole, d, {"unprovisioned_envs": []})
	msgs == {early("env-admin-identity", common[0]), early("env-security-identity", common[0])}
	w := with_service("resources", array.concat(listed, [registry]))
	early("env-dev-identity", registry) in deny_with(tree(common, common, not_begun, begun), w, {"unprovisioned_envs": ["dev"]})
}

# 一覧が無いか、文字列だけの配列でなければ、どの env も始まっているものとして照らす。
test_violation_stage_unknown_means_begun if {
	every env in [{}, {"unprovisioned_envs": null}, {"unprovisioned_envs": "dev"}, {"unprovisioned_envs": ["dev", 1]}, {"unprovisioned_envs": {"x": "dev"}}] {
		deny_with(tree(common, common, not_begun, begun), plan_decl, env) == {missing("env-dev-identity", a) | some a in listed}
	}
}

test_violation_unlisted_resource if {
	every a in [concat("", [oidc, "aws_iam_role.service[\"new\"]"]), concat("", [oidc, "aws_iam_policy.service_extra[0]"]), concat("", [backend, "aws_kms_key.extra"])] {
		msgs_of(tree(common, common, array.concat(begun, [a]), begun)) == {undeclared("env-dev-identity", a)}
	}
}

# 1つの env だけが持つ資源は、other_resources にだけ宣言できる。
test_resource_of_a_single_env if {
	single := concat("", [oidc, "aws_iam_policy.only_dev"])
	inp := tree(common, common, array.concat(begun, [single]), begun)
	msgs_of(inp) == {undeclared("env-dev-identity", single)}
	deny_with(inp, with_service("other_resources", [other, single]), {}) == set()
	deny_with(inp, with_service("resources", array.concat(listed, [single])), {}) == {missing("env-stg-identity", single)}
}

test_pass_new_key_of_a_common_resource if {
	msgs_of(tree(common, common, array.concat(begun, [concat("", [oidc, "aws_iam_policy.boundary[\"image-registry-app\"]"])]), begun)) == set()
}

# 比べる相手の root が欠けた木では、差を取らない。
test_pass_no_comparison_without_every_plain_root if {
	d := json.patch(plan_decl, [{"op": "remove", "path": "/env_mock_roots/env-security-identity"}])
	extra := array.concat(begun, [concat("", [oidc, "aws_iam_policy.service_extra[0]"])])
	deny_with([file("env-admin-identity", common), file("env-dev-identity", extra), file("env-stg-identity", begun)], d, {}) == set()
}

test_violation_other_resources_overlap if {
	both := deny_with(whole, with_service("other_resources", [other, concat("", [oidc, "aws_iam_role.service"])]), {})
	both == {sprintf("[PLAN-ESP-04] %saws_iam_role.service が、宣言 service_provisioning の resources と other_resources の両方に在ります", [oidc])}
	everywhere := deny_with(whole, with_service("other_resources", [other, concat("", [oidc, "aws_iam_role.this"])]), {})
	everywhere == {sprintf("[PLAN-ESP-04] 宣言 service_provisioning.other_resources の %saws_iam_role.this は、払い出す env でない root にも在ります。宣言から外してください", [oidc])}
}

shape := "[PLAN-ESP-00] 宣言 data.policy_plan.service_provisioning の"

says(msgs, prefix) if {
	some m in msgs
	startswith(m, prefix)
}

test_violation_declaration_shape if {
	every kv in [["envs", []], ["envs", ["dev", "dev"]], ["envs", ["Dev"]], ["resources", "x"], ["resources", [1]], ["other_resources", []], ["other_resources", [registry]]] {
		says(deny_with(whole, with_service(kv[0], kv[1]), {}), shape)
	}
	says(deny_with(whole, json.patch(plan_decl, [{"op": "add", "path": "/service_provisioning/extra", "value": 1}]), {}), shape)
	says(deny_with(whole, object.remove(plan_decl, ["service_provisioning"]), {}), shape)
}

test_violation_input if {
	says(msgs_of(array.slice(whole, 1, 4)), "[PLAN-ESP-00] identity root env-admin-identity の入力が 0 件です")
	says(msgs_of(array.concat(whole, [whole[0]])), "[PLAN-ESP-00] identity root env-admin-identity の入力が 2 件です")
	every rcs in [null, [{"address": bucket}], [{"address": 1, "change": {"actions": []}}]] {
		says(msgs_of(array.concat(array.slice(whole, 0, 3), [file_of("env-stg-identity", rcs)])), "[PLAN-ESP-00] tmp/tf-policy/env/inputs/env-stg-identity.json: ")
	}
	old := json.patch(whole, [{"op": "replace", "path": "/0/contents/plan_format_version", "value": "1.1"}])
	says(msgs_of(old), "[PLAN-ESP-00] tmp/tf-policy/env/inputs/env-admin-identity.json: ")
}

test_violation_no_identity_root if {
	d := json.patch(plan_decl, [{"op": "replace", "path": "/env_mock_roots", "value": {"env-security": mock_roots["env-security"]}}])
	says(deny_with([], d, {}), "[PLAN-ESP-00] 宣言 env_mock_roots に")
}

waiting(root, address, envs) if lib.awaiting_provisioning(root, address) with data.policy_env as {"unprovisioned_envs": envs} with data.policy_plan as plan_decl

test_awaiting_provisioning if {
	waiting("env-dev-identity", bucket, ["dev"])
	every c in [["env-dev", bucket, ["dev"]], ["env-stg-identity", bucket, ["dev"]], ["env-dev-identity", common[0], ["dev"]], ["env-dev-identity", bucket, []]] {
		not waiting(c[0], c[1], c[2])
	}
}
