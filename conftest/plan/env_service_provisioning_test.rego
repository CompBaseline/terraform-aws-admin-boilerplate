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

service_decl := {"envs": ["dev", "stg"], "resources": listed, "moved_resources": [], "other_resources": [other]}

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

tree(admin, security, dev, stg) := [
	file("env-admin-identity", admin), file("env-security-identity", security),
	file("env-dev-identity", dev), file("env-stg-identity", stg),
]

whole := tree(common, common, begun, begun)

# whole の root の入力だけを、rcs に差し替える。
replace_root(root, rcs) := [g |
	some f in whole
	g := {true: file_of(root, rcs), false: f}[endswith(f.path, sprintf("/%s.json", [root]))]
]

msgs_with(inp, d, env) := msgs if {
	msgs := p.deny with input as inp with data.policy_plan as d with data.policy_env as env
}

all_begun := {"unprovisioned_envs": []}

without(env, waiting_envs) := {"unplaced_envs": [env], "unprovisioned_envs": waiting_envs}

msgs_of(inp) := msgs_with(inp, plan_decl, all_begun)

waiting_dev(inp) := msgs_with(inp, plan_decl, {"unprovisioned_envs": ["dev"]})

missing(root, address) := sprintf("[PLAN-ESP-01] root %s の入力に、払い出しの資源 %s がありません。別の address へ移したなら moved_resources にも足し、払い出しから外したなら service_provisioning.resources から外してください（外せる条件は conftest/plan/README.md）", [root, address])

early(root, address) := sprintf("[PLAN-ESP-02] 払い出しの始まっていないか、払い出す env でない root %s の入力に、払い出しの資源 %s が在ります", [root, address])

undeclared(root, address) := sprintf("[PLAN-ESP-03] root %s の %s は、払い出す env の identity root にだけ在りますが、宣言にありません。払い出しの資源なら service_provisioning.resources に、そうでなければ other_resources に足してください", [root, address])

test_pass_all_begun if msgs_of(whole) == set()

test_pass_one_env_waiting if waiting_dev(tree(common, common, not_begun, begun)) == set()

test_violation_begun_without_each_resource if {
	every a in listed {
		msgs_of(tree(common, common, [x | some x in begun; x != a], begun)) == {missing("env-dev-identity", a)}
	}
}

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

test_violation_ordinary_resource_listed if {
	d := with_service("resources", array.concat(listed, [common[0]]))
	msgs := msgs_with(whole, d, all_begun)
	msgs == {early("env-admin-identity", common[0]), early("env-security-identity", common[0])}
	w := with_service("resources", array.concat(listed, [registry]))
	early("env-dev-identity", registry) in msgs_with(tree(common, common, not_begun, begun), w, {"unprovisioned_envs": ["dev"]})
}

test_violation_stage_unknown if {
	stage := "[PLAN-ESP-00] 払い出しの始まっていない env の一覧 data.policy_env.unprovisioned_envs が無いか、文字列の配列ではありません"
	every env in [{}, {"unprovisioned_envs": null}, {"unprovisioned_envs": "dev"}, {"unprovisioned_envs": ["dev", 1]}, {"unprovisioned_envs": {"x": "dev"}}] {
		msgs_with(whole, plan_decl, env) == {stage}
		msgs_with(tree(common, common, not_begun, begun), plan_decl, env) == {stage} | {missing("env-dev-identity", a) | some a in listed}
	}
}

test_violation_unlisted_resource if {
	every a in [concat("", [oidc, "aws_iam_role.service[\"new\"]"]), concat("", [oidc, "aws_iam_policy.service_extra[0]"]), concat("", [backend, "aws_kms_key.extra"])] {
		msgs_of(tree(common, common, array.concat(begun, [a]), begun)) == {undeclared("env-dev-identity", a)}
	}
}

# resources に入れると、ほかの始まった env にも求める。
test_resource_of_a_single_env if {
	single := concat("", [oidc, "aws_iam_policy.only_dev"])
	inp := tree(common, common, array.concat(begun, [single]), begun)
	msgs_of(inp) == {undeclared("env-dev-identity", single)}
	msgs_with(inp, with_service("other_resources", [other, single]), all_begun) == set()
	msgs_with(inp, with_service("resources", array.concat(listed, [single])), all_begun) == {missing("env-stg-identity", single)}
}

test_violation_unlisted_resource_of_a_waiting_env if {
	a := concat("", [oidc, "aws_iam_policy.service_extra[0]"])
	waiting_dev(tree(common, common, array.concat(not_begun, [a]), begun)) == {undeclared("env-dev-identity", a)}
}

# 立ち上げの間は、管理アカウントの root が、メンバーの構成物を <usecase>_<env> の名前で持つ。
test_violation_resource_in_a_temporary_module if {
	every a in listed {
		every e in ["dev", "log_archive"] {
			temp := regex.replace(a, `^module\.([a-z_]+)\.`, sprintf("module.${1}_%s.", [e]))
			temp != a
			waiting_dev(tree(array.concat(common, [temp]), common, not_begun, begun)) == {early("env-admin-identity", temp)}
		}
	}
	plain := "module.state_backend_dev.module.s3.aws_s3_bucket.this"
	waiting_dev(tree(array.concat(common, [plain]), common, not_begun, begun)) == set()
}

# 移した先の名前が、一時の module と同じ形でも照らす。
test_violation_listed_resource_in_a_suffixed_module if {
	next := "module.state_backend_next.module.service_backend[0].aws_kms_key.state"
	d := with_service("resources", array.concat(listed, [next]))
	inp := tree(common, array.concat(common, [next]), array.concat(begun, [next]), array.concat(begun, [next]))
	msgs_with(inp, d, all_begun) == {early("env-security-identity", next)}
}

test_pass_no_other_resources if {
	bare := array.concat(common, listed)
	msgs_with(tree(common, common, bare, bare), with_service("other_resources", []), all_begun) == set()
}

test_moved_resource if {
	new := concat("", [oidc, "aws_iam_role.renamed[\"plan\"]"])
	moved := array.concat([a | some a in begun; a != role_plan], [new])
	d := with_service("resources", array.concat(listed, [new]))
	after := json.patch(d, [{"op": "replace", "path": "/service_provisioning/moved_resources", "value": [role_plan]}])
	msgs_with(tree(common, common, moved, moved), d, all_begun) == {missing("env-dev-identity", role_plan), missing("env-stg-identity", role_plan)}
	msgs_with(tree(common, common, moved, moved), after, all_begun) == set()
	left := msgs_with(tree(common, common, array.concat(moved, [role_plan]), moved), after, all_begun)
	left == {sprintf("[PLAN-ESP-05] root env-dev-identity の入力に、宣言 service_provisioning.moved_resources が移したとする %s が在ります", [role_plan])}
}

test_pass_replaced_resource if {
	every actions in [["delete", "create"], ["create", "delete"]] {
		replaced := object.union(object.remove(rc(bucket), ["change"]), {"change": {"actions": actions}})
		dev := array.concat([rc(a) | some a in begun; a != bucket], [replaced])
		msgs_of(replace_root("env-dev-identity", dev)) == set()
	}
}

test_pass_resource_without_mode if {
	msgs_of(replace_root("env-dev-identity", [object.remove(rc(a), ["mode"]) | some a in begun])) == set()
}

test_pass_resource_out_of_scope if {
	msgs_of(tree(common, common, array.concat(begun, ["module.elsewhere.aws_iam_role.only_dev"]), begun)) == set()
}

test_pass_resource_of_one_plain_root if {
	a := concat("", [oidc, "aws_iam_policy.some_roots"])
	every roots in [[array.concat(common, [a]), common], [common, array.concat(common, [a])]] {
		msgs_of(tree(roots[0], roots[1], array.concat(begun, [a]), begun)) == set()
	}
}

at(i) := sprintf("module.state_backend.module.extra[%d].aws_kms_key.this", [i])

# module の index が違う instance は、同じ資源として比べない。
test_violation_another_module_instance if {
	msgs_of(tree(array.concat(common, [at(0)]), common, array.concat(begun, [at(1)]), begun)) == {undeclared("env-dev-identity", at(1))}
}

test_pass_root_without_this_package if {
	d := json.patch(plan_decl, [{"op": "add", "path": "/env_mock_roots/env-extra-identity", "value": {"dir": "env/extra/identity", "namespaces": ["plan.env_other"]}}])
	msgs_with(array.concat(whole, [file("env-extra-identity", listed)]), d, all_begun) == set()
}

test_pass_new_key_of_a_common_resource if {
	msgs_of(tree(common, common, array.concat(begun, [concat("", [oidc, "aws_iam_policy.boundary[\"image-registry-app\"]"])]), begun)) == set()
}

test_pass_no_comparison_without_every_plain_root if {
	d := json.patch(plan_decl, [{"op": "remove", "path": "/env_mock_roots/env-security-identity"}])
	extra := array.concat(begun, [concat("", [oidc, "aws_iam_policy.service_extra[0]"])])
	msgs_with([file("env-admin-identity", common), file("env-dev-identity", extra), file("env-stg-identity", begun)], d, without("security", [])) == set()
}

test_violation_presence_without_every_plain_root if {
	d := json.patch(plan_decl, [{"op": "remove", "path": "/env_mock_roots/env-security-identity"}])
	lost := [a | some a in begun; a != bucket]
	inp := [file("env-admin-identity", common), file("env-dev-identity", array.concat(not_begun, [bucket])), file("env-stg-identity", lost)]
	msgs_with(inp, d, without("security", ["dev"])) == {early("env-dev-identity", bucket), missing("env-stg-identity", bucket)}
	overlap := json.patch(d, [{"op": "replace", "path": "/service_provisioning/other_resources", "value": [other, concat("", [oidc, "aws_iam_role.service"]), concat("", [oidc, "aws_iam_role.this"])]}])
	both := sprintf("[PLAN-ESP-04] %saws_iam_role.service が、宣言 service_provisioning の resources と other_resources の両方に在ります", [oidc])
	msgs_with([file("env-admin-identity", common), file("env-dev-identity", begun), file("env-stg-identity", begun)], overlap, without("security", [])) == {both}
}

test_violation_placed_root_not_compared if {
	message := "[PLAN-ESP-00] identity root env-security-identity が、宣言 env_mock_roots で plan.env_service_provisioning を掛ける root に在りません"
	unnamed := json.patch(plan_decl, [{"op": "replace", "path": "/env_mock_roots/env-security-identity/namespaces", "value": ["plan.env_other"]}])
	msgs_with(whole, unnamed, all_begun) == {message}
	msgs_with(whole, unnamed, without("security", [])) == {message}
	dropped := json.patch(plan_decl, [{"op": "remove", "path": "/env_mock_roots/env-security-identity"}])
	msgs_with(whole, dropped, all_begun) == {message}
	msgs_with(whole, dropped, without("security", [])) == set()
}

# 実物の宣言が並べる identity root が、すべてこの package の対象であること。
test_declared_identity_roots_are_compared if {
	placed := {r | some r, e in data.policy_plan.env_mock_roots; endswith(e.dir, "/identity")}
	count(placed) > 0
	placed - p.roots == set()
}

test_violation_unmatched_other_resource if {
	gone := concat("", [oidc, "aws_iam_policy.gone"])
	d := with_service("other_resources", [other, gone])
	message := sprintf("[PLAN-ESP-04] 宣言 service_provisioning.other_resources の %s は、払い出すどの env の root にもありません。宣言から外してください", [gone])
	msgs_with(whole, d, all_begun) == {message}
	without_dev := json.patch(d, [{"op": "remove", "path": "/env_mock_roots/env-dev-identity"}])
	msgs_with([f | some f in whole; not endswith(f.path, "/env-dev-identity.json")], without_dev, without("dev", [])) == set()
}

test_violation_other_resources_overlap if {
	both := msgs_with(whole, with_service("other_resources", [other, concat("", [oidc, "aws_iam_role.service"])]), all_begun)
	both == {sprintf("[PLAN-ESP-04] %saws_iam_role.service が、宣言 service_provisioning の resources と other_resources の両方に在ります", [oidc])}
	everywhere := msgs_with(whole, with_service("other_resources", [other, concat("", [oidc, "aws_iam_role.this"])]), all_begun)
	everywhere == {sprintf("[PLAN-ESP-04] 宣言 service_provisioning.other_resources の %saws_iam_role.this は、払い出す env でない root にも在ります。宣言から外してください", [oidc])}
}

shape := "[PLAN-ESP-00] 宣言 data.policy_plan.service_provisioning の"

says(msgs, prefix) if {
	some m in msgs
	startswith(m, prefix)
}

test_violation_declaration_shape if {
	every kv in [["envs", []], ["envs", ["dev", "dev"]], ["envs", ["Dev"]], ["resources", "x"], ["resources", [1]], ["moved_resources", null], ["moved_resources", [other]], ["other_resources", null], ["other_resources", [registry]]] {
		says(msgs_with(whole, with_service(kv[0], kv[1]), all_begun), shape)
	}
	says(msgs_with(whole, json.patch(plan_decl, [{"op": "add", "path": "/service_provisioning/extra", "value": 1}]), all_begun), shape)
	says(msgs_with(whole, object.remove(plan_decl, ["service_provisioning"]), all_begun), shape)
	numeric := json.patch(whole, [{"op": "replace", "path": sprintf("/%d/contents/plan_format_version", [i]), "value": 1} | some i in [0, 1, 2, 3]])
	says(msgs_with(numeric, object.union(plan_decl, {"plan_format_version": 1}), all_begun), shape)
}

test_violation_input if {
	says(msgs_of(array.slice(whole, 1, 4)), "[PLAN-ESP-00] identity root env-admin-identity の入力が 0 件です")
	says(msgs_of(array.concat(whole, [whole[0]])), "[PLAN-ESP-00] identity root env-admin-identity の入力が 2 件です")
	bad_rows := [
		[{"address": bucket}], [{"address": 1, "change": {"actions": ["create"]}}], [{"address": bucket, "change": {"actions": []}}],
		[{"address": bucket, "change": {"actions": [1]}}], [{"address": bucket, "change": {"actions": ["unknown"]}}], [{"address": bucket, "change": {"actions": ["delete", "delete"]}}], [{"address": bucket, "mode": 1, "change": {"actions": ["create"]}}],
	]
	every rcs in array.concat([null, []], bad_rows) {
		msgs := msgs_of(replace_root("env-stg-identity", rcs))
		says(msgs, "[PLAN-ESP-00] tmp/tf-policy/env/inputs/env-stg-identity.json: ")
		count(msgs) == 1
	}
	old := json.patch(whole, [{"op": "replace", "path": "/0/contents/plan_format_version", "value": "1.1"}])
	says(msgs_of(old), "[PLAN-ESP-00] tmp/tf-policy/env/inputs/env-admin-identity.json: ")
}

test_violation_no_identity_root if {
	d := json.patch(plan_decl, [{"op": "replace", "path": "/env_mock_roots", "value": {"env-security": mock_roots["env-security"]}}])
	says(msgs_with([], d, all_begun), "[PLAN-ESP-00] 宣言 env_mock_roots に")
}

waiting(root, address, envs) if lib.awaiting_provisioning(root, address) with data.policy_env as {"unprovisioned_envs": envs} with data.policy_plan as plan_decl

test_awaiting_provisioning if {
	waiting("env-dev-identity", bucket, ["dev"])
	every c in [["env-dev", bucket, ["dev"]], ["env-stg-identity", bucket, ["dev"]], ["env-dev-identity", common[0], ["dev"]], ["env-dev-identity", bucket, []]] {
		not waiting(c[0], c[1], c[2])
	}
}
