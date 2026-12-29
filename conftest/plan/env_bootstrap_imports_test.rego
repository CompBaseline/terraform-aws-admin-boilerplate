package plan.env_bootstrap_imports_test

import data.plan.env_bootstrap_imports as p

pkg := "plan.env_bootstrap_imports"

oidc := "module.deployment_identity.module.github_oidc."

backend := "module.state_backend.module."

account := "111111111111"

values(env) := {"account_id": account, "partition": "aws", "env": env}

mock_roots := {r: {"dir": d, "namespaces": [pkg]} |
	some r, d in {
		"env-admin-identity": "env/admin/identity", "env-security": "env/security",
		"env-log-archive-identity": "env/log-archive/identity", "env-dev-identity": "env/dev/identity",
	}
}

attachments := {
	"manage": {"role": "apply_identity", "policy": "manage"},
	"workload_read": {"role": "apply", "policy": "workload_read"},
	"plan_workload_read": {"role": "plan", "policy": "workload_read"},
	"image_registry_roles": {"role": "apply", "policy": "image_registry_roles"},
	"audit_evidence_read": {"role": "apply", "policy": "audit_evidence_read"},
}

service_key := "module.state_backend.module.service_backend[0].aws_kms_key.state"

registry_boundary := concat("", [oidc, "aws_iam_policy.boundary[\"image-registry\"]"])

plan_decl := {
	"plan_format_version": "1.2",
	"env_mock_roots": mock_roots,
	"bootstrap_imports": {"management_root": "env-admin-identity", "attachments": attachments},
	"service_provisioning": {"resources": [service_key, registry_boundary]},
	"deployment_identity_wildcard_allows": {"root_values": {"env-admin-identity": values("admin"), "env-log-archive-identity": values("log-archive"), "env-dev-identity": values("dev")}},
}

key_id := "1234abcd-12ab-34cd-56ef-1234567890ab"

policy_arn(name) := sprintf("arn:aws:iam::%s:policy/%s", [account, name])

row(address, after, id) := {
	"address": address, "type": split(regex.replace(address, `^(module\.[a-z0-9_]+(\[[^\[\]]*\])?\.)*`, ""), ".")[0], "mode": "managed",
	"change": {"actions": ["no-op"], "after": after, "importing": {"id": id}},
}

created(address) := object.union(object.remove(row(address, {}, "x"), ["change"]), {"change": {"actions": ["create"], "after": {}}})

in_oidc(address, after, id) := row(concat("", [oidc, address]), after, id)

in_backend(address, after, id) := row(concat("", [backend, address]), after, id)

bucket_rows(env, module_name, word) := [in_backend(sprintf("%s.%s.this", [module_name, type]), object.get({"aws_s3_bucket": {"bucket": name}}, type, {}), name) |
	name := sprintf("tabp-%s-%s-%s-ap-northeast-1-an", [env, word, account])
	some type in ["aws_s3_bucket", "aws_s3_bucket_policy", "aws_s3_bucket_versioning"]
]

role_rows(env, key, dashed) := [
	in_oidc(sprintf("aws_iam_role.%s", [at]), {"name": name}, name),
	in_oidc(sprintf("aws_iam_role_policy.%s", [at]), {"name": key}, sprintf("%s:%s", [name, key])),
	in_oidc(sprintf("aws_iam_role_policies_exclusive.this[%q]", [key]), {}, name),
	in_oidc(sprintf("aws_iam_role_policy_attachments_exclusive.this[%q]", [key]), {}, name),
] if {
	name := sprintf("tabp-%s-ci-%s", [env, dashed])
	at := object.get({"apply_identity": "apply_identity"}, key, sprintf("this[%q]", [key]))
}

policy_row(env, at, suffix) := in_oidc(sprintf("aws_iam_policy.%s", [at]), {"name": name}, policy_arn(name)) if name := sprintf("tabp-%s-ci-%s", [env, suffix])

attachment_row(env, at, role, suffix) := in_oidc(sprintf("aws_iam_role_policy_attachment.%s", [at]), {}, sprintf("tabp-%s-ci-%s/%s", [env, role, policy_arn(sprintf("tabp-%s-ci-%s", [env, suffix]))]))

common(env) := array.flatten([
	bucket_rows(env, "s3", "tfstate"), bucket_rows(env, "apply_output", "tfapply"),
	in_backend("kms.aws_kms_key.this", {}, key_id),
	in_backend("kms.aws_kms_key_policy.this", {}, key_id),
	in_backend("kms.aws_kms_alias.this", {"name": sprintf("alias/tabp-%s-tfstate", [env])}, sprintf("alias/tabp-%s-tfstate", [env])),
	in_oidc("aws_iam_openid_connect_provider.github", {}, sprintf("arn:aws:iam::%s:oidc-provider/token.actions.githubusercontent.com", [account])),
	role_rows(env, "apply_identity", "apply-identity"), role_rows(env, "apply", "apply"), role_rows(env, "plan", "plan"), role_rows(env, "ops_plan", "ops-plan"),
	policy_row(env, "manage", "apply-identity-manage"), policy_row(env, "workload_read", "apply-workload-read"),
	policy_row(env, "boundary[\"ops-notification\"]", "boundary-ops-notification"),
	attachment_row(env, "manage", "apply-identity", "apply-identity-manage"),
	attachment_row(env, "workload_read", "apply", "apply-workload-read"),
	attachment_row(env, "plan_workload_read", "plan", "apply-workload-read"),
	row(
		"module.deployment_identity.module.service_linked_roles.aws_iam_service_linked_role.chatbot[0]", {},
		sprintf("arn:aws:iam::%s:role/aws-service-role/management.chatbot.amazonaws.com/AWSServiceRoleForAWSChatbot", [account]),
	),
])

dev_rows := array.concat(common("dev"), [
	policy_row("dev", "image_registry_roles[\"roles\"]", "apply-image-registry-roles"),
	policy_row("dev", "image_registry_roles[\"roles-2\"]", "apply-image-registry-roles-2"),
	attachment_row("dev", "image_registry_roles[\"roles\"]", "apply", "apply-image-registry-roles"),
	attachment_row("dev", "image_registry_roles[\"roles-2\"]", "apply", "apply-image-registry-roles-2"),
	policy_row("dev", "boundary[\"image-registry-app\"]", "boundary-image-registry-app"),
])

log_archive_rows := array.concat(common("log-archive"), [
	policy_row("log-archive", "audit_evidence_read[0]", "apply-audit-evidence-read"),
	attachment_row("log-archive", "audit_evidence_read[0]", "apply", "apply-audit-evidence-read"),
])

admin_rows := [created("module.state_backend.module.s3.aws_s3_bucket.this"), created(concat("", [oidc, "aws_iam_policy.manage"]))]

file(root, rows) := {"path": sprintf("tmp/tf-policy/env/inputs/%s.json", [root]), "contents": {"plan_format_version": "1.2", "resource_changes": rows}}

tree(admin, log_archive, dev) := [file("env-admin-identity", admin), file("env-log-archive-identity", log_archive), file("env-dev-identity", dev), file("env-security", [])]

deny_with(inp, d, env) := msgs if {
	msgs := p.deny with input as inp with data.policy_plan as d with data.policy_env as env
}

msgs_of(inp) := deny_with(inp, plan_decl, {})

dev_msgs(rows) := msgs_of(tree(admin_rows, log_archive_rows, rows))

not_imported(root, address) := sprintf("[PLAN-EBI-01] root %s の %s に import がありません。env/<env>/identity/imports.tf に足してください（払い出しの資源なら service_provisioning.resources に足す）", [root, address])

wrong_id(address, id) := sprintf("[PLAN-EBI-03] root env-dev-identity の %s の import の ID %v が、型ごとの形と、同じ plan の名前から組んだ ID ではないか、この型の形を plan.env_bootstrap_imports が持ちません", [address, id])

# address の行を r に替える。
swapped(rows, address, r) := [x | some y in rows; x := {true: r, false: y}[y.address == address]]

with_id(r, id) := object.union(r, {"change": {"importing": {"id": id}}})

without_import(r) := object.union(object.remove(r, ["change"]), {"change": object.remove(r.change, ["importing"])})

test_pass_whole_tree if dev_msgs(dev_rows) == set()

test_pass_provisioned_resources_are_not_imported if {
	dev_msgs(array.concat(dev_rows, [created(service_key), created(registry_boundary)])) == set()
}

test_pass_resource_out_of_scope if {
	data_row := object.union(created("module.deployment_identity.data.aws_iam_policy_document.x"), {"mode": "data"})
	dev_msgs(array.concat(dev_rows, [data_row, created("module.elsewhere.aws_iam_role.x")])) == set()
}

test_violation_each_resource_without_import if {
	every r in dev_rows {
		not_imported("env-dev-identity", r.address) in dev_msgs(swapped(dev_rows, r.address, without_import(r)))
	}
	r := log_archive_rows[count(log_archive_rows) - 1]
	msgs_of(tree(admin_rows, swapped(log_archive_rows, r.address, without_import(r)), dev_rows)) == {not_imported("env-log-archive-identity", r.address)}
}

test_violation_import_null if {
	r := dev_rows[0]
	null_import := json.patch(r, [{"op": "replace", "path": "/change/importing", "value": null}])
	dev_msgs(swapped(dev_rows, r.address, null_import)) == {not_imported("env-dev-identity", r.address)}
}

test_violation_provisioned_resource_imported if {
	every address in [service_key, registry_boundary] {
		message := sprintf("[PLAN-EBI-02] root env-dev-identity の %s は払い出しの資源で、立ち上げの間は無いので、取り込めません。import を消してください", [address])
		dev_msgs(array.concat(dev_rows, [row(address, {"name": "x"}, "x")])) == {message}
	}
}

test_violation_each_wrong_id if {
	every r in dev_rows {
		wrong_id(r.address, "wrong") in dev_msgs(swapped(dev_rows, r.address, with_id(r, "wrong")))
	}
}

test_violation_swapped_ids if {
	manage := concat("", [oidc, "aws_iam_role_policy_attachment.manage"])
	read := concat("", [oidc, "aws_iam_role_policy_attachment.workload_read"])
	plan_read := concat("", [oidc, "aws_iam_role_policy_attachment.plan_workload_read"])
	page := concat("", [oidc, "aws_iam_role_policy_attachment.image_registry_roles[\"roles-2\"]"])
	manage_policy := concat("", [oidc, "aws_iam_policy.manage"])
	every c in [
		# 同じ role の別の policy、別の role の同じ policy、別の頁。
		[read, attachment_row("dev", "workload_read", "apply", "apply-identity-manage")],
		[plan_read, attachment_row("dev", "plan_workload_read", "apply", "apply-workload-read")],
		[page, attachment_row("dev", "image_registry_roles[\"roles-2\"]", "apply", "apply-image-registry-roles")],
		[manage, attachment_row("log-archive", "manage", "apply-identity", "apply-identity-manage")],
		# 別のアカウントと partition。
		[manage_policy, in_oidc("aws_iam_policy.manage", {"name": "tabp-dev-ci-apply-identity-manage"}, "arn:aws:iam::other-account:policy/tabp-dev-ci-apply-identity-manage")],
		[manage_policy, in_oidc("aws_iam_policy.manage", {"name": "tabp-dev-ci-apply-identity-manage"}, "arn:aws-cn:iam::111111111111:policy/tabp-dev-ci-apply-identity-manage")],
	] {
		dev_msgs(swapped(dev_rows, c[0], c[1])) == {wrong_id(c[0], c[1].change.importing.id)}
	}
}

# 払い出し専用の boundary の ID を、論理名の boundary に書いた取り違え。
test_violation_image_registry_boundary_mixed_up if {
	address := concat("", [oidc, "aws_iam_policy.boundary[\"image-registry-app\"]"])
	r := in_oidc("aws_iam_policy.boundary[\"image-registry-app\"]", {"name": "tabp-dev-ci-boundary-image-registry-app"}, policy_arn("tabp-dev-ci-boundary-image-registry"))
	dev_msgs(swapped(dev_rows, address, r)) == {wrong_id(address, policy_arn("tabp-dev-ci-boundary-image-registry"))}
}

test_violation_key_and_key_policy_differ if {
	other := "1234abcd-12ab-34cd-56ef-1234567890ac"
	address := "module.state_backend.module.kms.aws_kms_key_policy.this"
	dev_msgs(swapped(dev_rows, address, in_backend("kms.aws_kms_key_policy.this", {}, other))) == {wrong_id(address, other)}
}

test_violation_type_without_a_form if {
	every address in [concat("", [oidc, "aws_ssm_parameter.extra"]), concat("", [oidc, "aws_iam_service_linked_role.other[0]"]), concat("", [oidc, "aws_iam_role_policy_attachment.undeclared"])] {
		dev_msgs(array.concat(dev_rows, [row(address, {"name": "x"}, "x")])) == {wrong_id(address, "x")}
	}
}

test_violation_unknown_name if {
	address := concat("", [oidc, "aws_iam_policy.boundary[\"ops-notification\"]"])
	r := in_oidc("aws_iam_policy.boundary[\"ops-notification\"]", {}, policy_arn("tabp-dev-ci-boundary-ops-notification"))
	dev_msgs(swapped(dev_rows, address, r)) == {wrong_id(address, r.change.importing.id)}
}

temporary(rows, env) := [created(regex.replace(r.address, `^module\.(state_backend|deployment_identity)\.`, sprintf("module.${1}_%s.", [env]))) | some r in rows]

handover(held) := msgs_of(tree(array.concat(admin_rows, held), log_archive_rows, dev_rows))

test_pass_temporary_modules_match if {
	handover(array.concat(temporary(log_archive_rows, "log_archive"), temporary(dev_rows, "dev"))) == set()
}

test_violation_temporary_module_lacks_a_resource if {
	every address in [dev_rows[0].address, concat("", [oidc, "aws_iam_policy.image_registry_roles[\"roles-2\"]"])] {
		held := temporary([r | some r in dev_rows; r.address != address], "dev")
		handover(held) == {sprintf("[PLAN-EBI-04] root env-dev-identity の %s が、env-admin-identity の一時の module に在りません。2つの root が module に渡す値を揃えてください", [address])}
	}
}

test_violation_member_lacks_a_resource if {
	address := concat("", [oidc, "aws_iam_policy.image_registry_roles[\"roles-3\"]"])
	held := temporary(array.concat(dev_rows, [created(address)]), "dev")
	handover(held) == {sprintf("[PLAN-EBI-04] env-admin-identity の一時の module の %s が、root env-dev-identity に在りません。2つの root が module に渡す値を揃えてください", [address])}
}

test_violation_only_one_temporary_module if {
	held := temporary([r | some r in dev_rows; startswith(r.address, "module.state_backend.")], "dev")
	count(handover(held)) == count([r | some r in dev_rows; startswith(r.address, "module.deployment_identity.")])
}

# root のまだ無い env の一時の module は、比べる相手が無い。
test_pass_member_root_not_placed if {
	d := json.patch(plan_decl, [{"op": "remove", "path": "/env_mock_roots/env-dev-identity"}])
	inp := [file("env-admin-identity", array.concat(admin_rows, temporary(dev_rows, "dev"))), file("env-log-archive-identity", log_archive_rows)]
	deny_with(inp, d, {"unplaced_envs": ["dev"]}) == set()
	deny_with(inp, d, {"unplaced_envs": []}) == {"[PLAN-EBI-00] identity root env-dev-identity が、宣言 env_mock_roots で plan.env_bootstrap_imports を掛ける root に在りません"}
}

test_pass_management_only if {
	d := json.patch(plan_decl, [{"op": "replace", "path": "/env_mock_roots", "value": {"env-admin-identity": mock_roots["env-admin-identity"]}}])
	deny_with([file("env-admin-identity", admin_rows)], d, {"unplaced_envs": ["log-archive", "dev"]}) == set()
}

says(msgs, prefix) if {
	some m in msgs
	startswith(m, prefix)
}

test_violation_declaration_shape if {
	good := plan_decl.bootstrap_imports
	every bad in [
		null, {}, {"management_root": "env-admin-identity"},
		{"management_root": "env-none-identity", "attachments": attachments}, {"management_root": "env-admin-identity", "attachments": {}},
		{"management_root": "env-admin-identity", "attachments": {"manage": {"role": "apply"}}},
		{"management_root": "env-admin-identity", "attachments": {"manage": {"role": "", "policy": "manage"}}},
		object.union(good, {"extra": 1}),
	] {
		d := json.patch(plan_decl, [{"op": "replace", "path": "/bootstrap_imports", "value": bad}])
		says(deny_with(tree(admin_rows, log_archive_rows, dev_rows), d, {}), "[PLAN-EBI-00] 宣言 data.policy_plan.bootstrap_imports の")
	}
}

test_violation_input if {
	whole := tree(admin_rows, log_archive_rows, dev_rows)
	msgs_of(array.slice(whole, 1, 4)) == {"[PLAN-EBI-00] identity root env-admin-identity の入力が 0 件です（1件を期待）"}
	msgs_of(array.concat(whole, [whole[2]])) == {"[PLAN-EBI-00] identity root env-dev-identity の入力が 2 件です（1件を期待）"}
	every rows in [null, [{"address": 1, "type": "x", "change": {}}], [{"address": "a.b", "change": {}}], [{"address": "a.b", "type": "a", "mode": 1, "change": {}}], [{"address": "a.b", "type": "a"}]] {
		msgs := dev_msgs(rows)
		count(msgs) == 1
		says(msgs, "[PLAN-EBI-00] tmp/tf-policy/env/inputs/env-dev-identity.json: ")
	}
}

test_violation_member_without_a_usecase if {
	every prefix in ["module.state_backend.", "module.deployment_identity."] {
		message := sprintf("[PLAN-EBI-00] identity root env-dev-identity の入力に、%s の下の資源がありません", [prefix])
		message in dev_msgs([r | some r in dev_rows; not startswith(r.address, prefix)])
	}
}

# 実物の宣言が並べる identity root が、すべてこの package の対象であること。
test_declared_identity_roots_are_checked if {
	placed := {r | some r, e in data.policy_plan.env_mock_roots; endswith(e.dir, "/identity")}
	count(placed) > 0
	placed - p.roots == set()
}
