# 管理アカウントの identity root が立ち上げで作った構成物を、メンバーの identity root が過不足なく、正しい ID で取り込むこと
# （ADR-0604 決定6）。identity root ごとの、取り込みを働かせた mock の plan を読む。
package plan.env_bootstrap_imports

import data.plan.lib

default decl := null

decl := data.policy_plan.bootstrap_imports

env_roots := object.get(data.policy_plan, "env_mock_roots", {})

root_values := object.get(data.policy_plan, ["deployment_identity_wildcard_allows", "root_values"], {})

want_version := object.get(data.policy_plan, "plan_format_version", null)

this_package := "plan.env_bootstrap_imports"

github_oidc := "module.deployment_identity.module.github_oidc."

usecase_modules := {"module.state_backend.", "module.deployment_identity."}

non_empty_string(x) if {
	is_string(x)
	x != ""
}

well_formed_decl if {
	is_object(decl)
	object.keys(decl) == {"management_root", "attachments"}
	decl.management_root in object.keys(root_values)
	is_object(decl.attachments)
	count(decl.attachments) > 0
	every policy in decl.attachments { non_empty_string(policy) }
	non_empty_string(want_version)
}

deny contains "[PLAN-EBI-00] 宣言 data.policy_plan.bootstrap_imports の management_root が root_values の root の名前、attachments が policy の resource の名前を値に持つ空でないオブジェクトではないか、余分な key があります" if {
	not well_formed_decl
}

# 入力を結合して掛けるため、env_mock_roots は workload の root にもこの package を並べる。
roots := {r |
	some r, e in env_roots
	this_package in object.get(e, "namespaces", [])
	regex.match(`^env/[a-z]+(?:-[a-z]+)*/identity$`, object.get(e, "dir", ""))
}

deny contains msg if {
	some r in (object.keys(root_values) - roots)
	not lib.unplaced_root(r)
	msg := sprintf("[PLAN-EBI-00] identity root %s が、宣言 env_mock_roots で %s を掛ける root に在りません", [r, this_package])
}

files_of(root) := [f | some f in input; lib.root_name(f.path) == root]

deny contains msg if {
	some r in roots
	n := count(files_of(r))
	n != 1
	msg := sprintf("[PLAN-EBI-00] identity root %s の入力が %d 件です（1件を期待）", [r, n])
}

well_formed_file(f) if {
	f.contents.plan_format_version == want_version
	is_array(f.contents.resource_changes)
	every rc in f.contents.resource_changes {
		is_string(rc.address)
		is_string(rc.type)
		object.get(rc, "mode", "managed") in {"managed", "data"}
		is_object(rc.change)
		importing_readable(rc.change)
	}
	count({rc.address | some rc in f.contents.resource_changes}) == count(f.contents.resource_changes)
}

importing_readable(change) if object.get(change, "importing", null) == null

importing_readable(change) if non_empty_string(change.importing.id)

deny contains msg if {
	some r in roots
	some f in files_of(r)
	not well_formed_file(f)
	msg := sprintf("[PLAN-EBI-00] %s: plan_format_version が宣言の %v でないか、resource_changes の address・type・mode・change と import の ID を読めないか、address が重なります", [f.path, want_version])
}

readable if {
	well_formed_decl
	every r in roots {
		[f] := files_of(r)
		well_formed_file(f)
	}
}

resources[r] := {rc.address: rc |
	some rc in files_of(r)[0].contents.resource_changes
	object.get(rc, "mode", "managed") == "managed"
	some prefix in usecase_modules
	startswith(rc.address, prefix)
} if {
	readable
	some r in roots
}

member_roots := roots - {decl.management_root}

deny contains msg if {
	readable
	some r in roots
	some prefix in usecase_modules
	count([a | some a, _ in resources[r]; startswith(a, prefix)]) == 0
	msg := sprintf("[PLAN-EBI-00] identity root %s の入力に、%s の下の資源がありません", [r, prefix])
}

attachment_of(name) := sprintf("%saws_iam_role_policy_attachment.%s", [github_oidc, name])

# まだ置いていない root が在る間は、その root だけが使う行が在りうる。
deny contains msg if {
	readable
	object.keys(root_values) - roots == set()
	count(data.policy_env.unplaced_envs) == 0
	used := {regex.replace(a, `\[[^\[\]]*\]$`, "") | some r in member_roots; some a, _ in resources[r]; not a in provisioned}
	some name, _ in decl.attachments
	not attachment_of(name) in used
	msg := sprintf("[PLAN-EBI-00] 宣言 data.policy_plan.bootstrap_imports の attachments の %s が、どのメンバーの root にも在りません", [name])
}

provisioned := {a | some a in object.get(data.policy_plan, ["service_provisioning", "resources"], [])}

import_id(rc) := rc.change.importing.id

deny contains msg if {
	some r in member_roots
	some address, rc in resources[r]
	not address in provisioned
	not import_id(rc)
	msg := sprintf("[PLAN-EBI-01] root %s の %s に import がありません。env/<env>/identity/imports.tf に足してください（払い出しの資源なら service_provisioning.resources に足す）", [r, address])
}

deny contains msg if {
	some r in member_roots
	some address, rc in resources[r]
	address in provisioned
	import_id(rc)
	msg := sprintf("[PLAN-EBI-02] root %s の %s は払い出しの資源で、立ち上げの間は無いので、取り込めません。import を消してください", [r, address])
}

deny contains msg if {
	readable
	some r in member_roots
	some rc in files_of(r)[0].contents.resource_changes
	import_id(rc)
	not rc.address in object.keys(resources[r])
	msg := sprintf("[PLAN-EBI-02] root %s の %s は、立ち上げで作る2つの module の資源ではないので、取り込めません。import を消してください", [r, rc.address])
}

deny contains msg if {
	some r in member_roots
	some address, rc in resources[r]
	not address in provisioned
	got := import_id(rc)
	not expected_id(r, rc)
	msg := sprintf("[PLAN-EBI-03] root %s の %s の import の ID %v が、型ごとの形と、同じ plan の名前から組んだ ID ではないか、この型の形を %s が持ちません", [r, address, got, this_package])
}

# --- 期待する import の ID ---
#
# 照合に要る名前が plan で決まらず、ID を組めないときも、PLAN-EBI-03 で落ちる。

# want_id を not の中に直に書くと、呼び出しが not の外へ出され、ID を組めないときに規則ごと成り立たなくなって通る。
expected_id(r, rc) if import_id(rc) == want_id(r, rc)

planned(r, address, attr) := v if {
	v := resources[r][address].change.after[attr]
	non_empty_string(v)
}

arn(r, resource) := sprintf("arn:%s:iam::%s:%s", [root_values[r].partition, root_values[r].account_id, resource])

# address の、最後の resource の型を type に替える。
sibling(address, type) := regex.replace(address, `[a-z0-9_]+(\.[a-z0-9_]+(\[[^\[\]]*\])?)$`, sprintf("%s${1}", [type]))

role_address(key) := concat("", [github_oidc, "aws_iam_role.apply_identity"]) if key == "apply_identity"

role_address(key) := sprintf("%saws_iam_role.this[%q]", [github_oidc, key]) if key != "apply_identity"

index_of(address) := json.unmarshal(trim(regex.find_n(`\[[^\[\]]*\]$`, address, 1)[0], "[]"))

want_id(r, rc) := planned(r, sprintf("%s.aws_s3_bucket.this", [module_of(rc.address)]), "bucket") if startswith(rc.type, "aws_s3_bucket")

module_of(address) := regex.replace(address, `\.[a-z0-9_]+\.[a-z0-9_]+(\[[^\[\]]*\])?$`, "")

# 鍵の ID は作るまで決まらないので、形と、鍵と Key Policy が同じ鍵を指すことだけを見る。どこから引いたかは env の imports.tftest.hcl が見る。
want_id(r, rc) := id if {
	rc.type in {"aws_kms_key", "aws_kms_key_policy"}
	id := import_id(resources[r][sprintf("%s.aws_kms_key.this", [module_of(rc.address)])])
	regex.match(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`, id)
}

want_id(r, rc) := planned(r, rc.address, "name") if rc.type in {"aws_kms_alias", "aws_iam_role"}

want_id(r, rc) := arn(r, "oidc-provider/token.actions.githubusercontent.com") if rc.type == "aws_iam_openid_connect_provider"

want_id(r, rc) := arn(r, sprintf("policy/%s", [planned(r, rc.address, "name")])) if rc.type == "aws_iam_policy"

want_id(r, rc) := sprintf("%s:%s", [planned(r, sibling(rc.address, "aws_iam_role"), "name"), planned(r, rc.address, "name")]) if rc.type == "aws_iam_role_policy"

want_id(r, rc) := planned(r, role_address(index_of(rc.address)), "name") if {
	rc.type in {"aws_iam_role_policies_exclusive", "aws_iam_role_policy_attachments_exclusive"}
}

want_id(r, rc) := sprintf("%s/%s", [role, arn(r, sprintf("policy/%s", [policy]))]) if {
	rc.type == "aws_iam_role_policy_attachment"
	[_, name, index] := regex.find_all_string_submatch_n(`\.([a-z0-9_]+)(\[[^\[\]]*\])?$`, rc.address, 1)[0]
	role := planned(r, rc.address, "role")
	policy := planned(r, sprintf("%saws_iam_policy.%s%s", [github_oidc, decl.attachments[name], index]), "name")
}

want_id(r, rc) := arn(r, "role/aws-service-role/management.chatbot.amazonaws.com/AWSServiceRoleForAWSChatbot") if {
	rc.type == "aws_iam_service_linked_role"
	endswith(rc.address, ".aws_iam_service_linked_role.chatbot[0]")
}

# --- 管理アカウントの一時の module との対応 ---

env_name(r) := trim_suffix(trim_prefix(r, "env-"), "-identity")

# 一時の module の中の address を、メンバーの root での address に直したもの。
temporary(r) := {concat("", [prefix, substring(rc.address, count(held), -1)]) |
	some rc in files_of(decl.management_root)[0].contents.resource_changes
	object.get(rc, "mode", "managed") == "managed"
	some prefix in usecase_modules
	held := sprintf("%s_%s.", [trim_suffix(prefix, "."), replace(env_name(r), "-", "_")])
	startswith(rc.address, held)
}

deny contains msg if {
	readable
	some r in member_roots
	count(temporary(r)) > 0
	some address in (object.keys(resources[r]) - temporary(r))
	msg := sprintf("[PLAN-EBI-04] root %s の %s が、%s の一時の module に在りません。2つの root が module に渡す値を揃えてください", [r, address, decl.management_root])
}

deny contains msg if {
	readable
	some r in member_roots
	some address in (temporary(r) - object.keys(resources[r]))
	msg := sprintf("[PLAN-EBI-04] %s の一時の module の %s が、root %s に在りません。2つの root が module に渡す値を揃えてください", [decl.management_root, address, r])
}
