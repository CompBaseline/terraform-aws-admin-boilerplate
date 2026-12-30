# Rego のテストが組む最小の入力。形は terraform test -json -verbose の test_plan に合わせる。
package plan.fixture

import data.plan.lib

plan(rcs) := [{"path": "p.json", "contents": {"plan_format_version": "1.2", "resource_changes": rcs}}]

doc(type, address, attr, body) := {
	"address": address,
	"type": type,
	"change": {"actions": ["create"], "after": {attr: json.marshal(body)}, "after_unknown": {}},
}

role_policy(statements) := doc("aws_iam_role_policy", "module.x.aws_iam_role_policy.this[\"plan\"]", "policy", {"Statement": statements})

allow(action) := {"Effect": "Allow", "Action": action, "Resource": "arn:aws:s3:::b"}

has(prefix, msgs) if {
	some m in msgs
	startswith(m, prefix)
}

unwritten(type) := {
	"address": sprintf("module.x.%s.this", [type]),
	"type": type,
	"change": {"actions": ["create"], "after": lib.inline_arguments[type], "after_unknown": {}},
}

unwritten_all := [unwritten(type) | some type, _ in lib.inline_arguments]

# make tf-policy が Provider の schema から取り出す一覧の代わり。宣言した引数をそのまま非推奨の一覧とする。
provider_schema := {"deprecated_arguments": {type: [arg | some arg, _ in args] | some type, args in lib.inline_arguments}}

clean(rcs) := plan(array.concat(rcs, unwritten_all))

# with で data の下の object を差し替えると、既存の値と合わさる。宣言を丸ごと組み直して置き換える。
inline_declaration(d) := object.union(object.remove(data.policy_plan, ["inline_arguments"]), {"inline_arguments": d})

key_pair(module) := {"target": sprintf("%s.aws_kms_key.this", [module]), "policy": sprintf("%s.aws_kms_key_policy.this", [module])}

bucket_pair(module) := {"target": sprintf("%s.aws_s3_bucket.this", [module]), "policy": sprintf("%s.aws_s3_bucket_policy.this", [module])}

# log-archive の workload root の policy の組。実物の宣言は、立ち上げの途中の木では置いた分だけを持つ。
guardduty_pairs := {bucket_pair("module.audit_evidence.module.guardduty_landing[0]")}

ledger_pairs := {
	bucket_pair("module.ops_ledger.module.ledger"),
	bucket_pair("module.ops_ledger.module.local_ledger[0]"),
	key_pair("module.ops_ledger.module.ledger_key"),
	key_pair("module.ops_ledger.module.access_log_key"),
	key_pair("module.ops_ledger.module.local_ledger_key[0]"),
}

log_archive_pairs := ({
	bucket_pair("module.audit_evidence.module.archive"),
	bucket_pair("module.audit_evidence.module.config_landing[0]"),
	key_pair("module.audit_evidence.module.archive_key"),
	key_pair("module.audit_evidence.module.access_log_key"),
	key_pair("module.ops_notification.module.kms"),
} | guardduty_pairs) | ledger_pairs

log_archive_plan(pairs, ledger) := json.patch(data.policy_plan, [
	{"op": "add", "path": "/workload_roots/log-archive-workload", "value": {"resource_policies": [x | some x in pairs]}},
	{"op": "replace", "path": "/ops_ledger", "value": object.union(object.remove(data.policy_plan.ops_ledger, ["unplaced"]), ledger)},
])

# log-archive の workload root の組を、すべて置いた形にした宣言。
complete_plan := log_archive_plan(log_archive_pairs, {})

# 記録の Bucket をまだ置いていない段の宣言。
before_ledger_plan := log_archive_plan(log_archive_pairs - ledger_pairs, {"unplaced": true})

# 層の宣言の inline_owned_modules を owned に差し替えた宣言（組み直す理由は inline_declaration）。
layer_decl_owning(owned) := object.union(object.remove(data.layer_decl, ["inline_owned_modules"]), {"inline_owned_modules": owned})

# kms_key_policy.provisioned を decl に差し替えた policy_plan（組み直す理由は inline_declaration）。
policy_plan_provisioning(decl) := object.union(object.remove(data.policy_plan, ["kms_key_policy"]), {"kms_key_policy": object.union(object.remove(data.policy_plan.kms_key_policy, ["provisioned"]), {"provisioned": decl})})

# 払い出しの module（decl.json の kms_key_policy.provisioned の正規の接頭辞）の3つの Bucket。PLAN-ROLE-07 と PLAN-AIO-07 は、結合した
# 入力に払い出した Bucket が無いと 00 で落ちるので、その2つを通す入力はこれを持つ。
service_bucket_names := {
	"s3": "tabp-svc-dev-tfstate-123456789012-ap-northeast-1-an",
	"plan_output": "tabp-svc-dev-tfplan-123456789012-ap-northeast-1-an",
	"apply_output": "tabp-svc-dev-tfapply-123456789012-ap-northeast-1-an",
}

service_bucket(m, after) := {
	"address": sprintf("module.state_backend.module.service_backend[0].module.%s.aws_s3_bucket.this", [m]),
	"type": "aws_s3_bucket",
	"change": {"actions": ["create"], "after": after, "after_unknown": {}},
}

service_buckets := [service_bucket(m, {"arn": sprintf("arn:aws:s3:::%s", [n]), "bucket": n}) | some m, n in service_bucket_names]

# PLAN-ROLE-07 と PLAN-AIO-07 が共有するケース。払い出した Bucket の object に当たりうる Resource と、当たらない Resource。
service_bucket_arn(m) := sprintf("arn:aws:s3:::%s", [service_bucket_names[m]])

all_service_buckets := ["s3", "plan_output", "apply_output"]

# 当たりうる Resource と、それが当たる Bucket（service_bucket_names の key）。IAM の * と ? は "/" と ":" も越え、policy 変数は
# 任意の文字列と読み、欄の足りない ARN は * で補う。
service_object_reaches := {
	"arn:aws:s3": all_service_buckets,
	"arn:aws:s3:": all_service_buckets,
	"arn:aws:s3::": all_service_buckets,
	"arn:aws": all_service_buckets,
	"arn:aws:s3:*": all_service_buckets,
	"arn:aws:s3:::tabp-svc-dev-tfstate-123456789012-ap-northeast-1-an/workload/terraform.tfstate": ["s3"],
	"arn:aws:s3:::tabp-svc-dev-tfplan-123456789012-ap-northeast-1-an/pr/*": ["plan_output"],
	"arn:aws:s3:::tabp-svc-dev-tfapply-123456789012-ap-northeast-1-an/apply/*": ["apply_output"],
	"*": all_service_buckets,
	"arn:aws:s3:::*": all_service_buckets,
	"arn:aws:s3:::*/*": all_service_buckets,
	"arn:aws:s3:::tabp-svc-*/*": all_service_buckets,
	"arn:aws:s3:::tabp-*": all_service_buckets,
	"arn:aws:s3:::*-tfstate-*/x": all_service_buckets,
	"arn:*:s3:::tabp-svc-dev-tfplan-*": all_service_buckets,
	"arn:aws:s3:::tabp-svc-dev-tfstate-123456789012-ap-northeast-1-a?/*": ["s3"],
	"arn:aws:s3:::${aws:PrincipalTag/bucket}/*": all_service_buckets,
	"arn:aws:s3:::tabp-svc-${aws:PrincipalTag/env}-tfstate-123456789012-ap-northeast-1-an/x": all_service_buckets,
	"arn:${aws:partition}:s3:::tabp-svc-dev-tfapply-123456789012-ap-northeast-1-an/apply/x": all_service_buckets,
	"arn:aws:s3:::tabp-svc-dev-tfstate-123456789012-ap-northeast-1-an${aws:username}": ["s3"],
}

service_object_unreached_resources := [
	"arn:aws:sqs",
	"arn:aws:kms:ap-northeast-1",
	"arn:aws:s3:::tabp-admin-tfstate-123456789012-ap-northeast-1-an/identity/terraform.tfstate",
	"arn:aws:s3:::tabp-admin-tfplan-123456789012-ap-northeast-1-an/pr/*",
	"arn:aws:s3:::tabp-svc-dev-tfstate-123456789012-ap-northeast-1-an",
	"arn:aws:s3:::tabp-dev-*/*",
	"arn:aws:s3:::tabp-svc-stg-*/*",
	"arn:aws:s3:::tabp-svc-dev-tfstate-999999999999-*/*",
	"arn:aws:s3:::tabp-admin-tfstate-${aws:PrincipalAccount}/x",
	"arn:aws:s3:::tabp-svc-dev-tfstate-123456789012-ap-northeast-1-anx/*",
	"arn:aws:s3:::tabp-svc-dev-tfstate-123456789012-ap-northeast-1-a?",
]

service_object_actions := ["s3:GetObject", "S3:PUTOBJECT", "s3:DeleteObjectVersion", "s3:GetObjectVersionTorrent", "s3:ListMultipartUploadParts", "s3:RenameObject", "s3:ObjectOwnerOverrideToBucketOwner", "s3:GetIncompleteUpload", "s3:*Annotation", "s3:GetIncomplete*", "s3:*", "*", "s3:Get*", "s3:*Object", "s3:G?tObject", "s?:GetObject", "s3:*Tagging", "s3:List*", "s3:AbortMultipartUploa?"]

service_object_unrelated_actions := ["s3:ListBucket", "s3:GetBucketPolicy", "s3:GetBucketObjectLockConfiguration", "s3:ListAllMyBuckets", "kms:Decrypt", "s3:*BucketPolicy", "iam:*"]

# 組織の作成のときだけ書く信頼アクセス（organization-baseline/ADR-0001 決定5）の入力。plan.stateful_protection と plan.input の
# テストが同じ組を回す。state は落ちる規則の番号、input は PLAN-INPUT-09 で落ちるか。
org_address := "module.organization_baseline.module.organization.aws_organizations_organization.this"

org_pair := ["guardduty.amazonaws.com", "inspector2.amazonaws.com"]

org_many := array.concat(org_pair, ["config.amazonaws.com", "iam.amazonaws.com"])

org_values(principals) := {"feature_set": "ALL", "aws_service_access_principals": principals}

org_row(actions, before, after, after_unknown) := {
	"address": org_address,
	"mode": "managed",
	"type": "aws_organizations_organization",
	"change": {"actions": actions, "before": before, "after": after, "after_unknown": after_unknown},
}

org_creation(principals) := org_row(["create"], null, org_values(principals), {})

org_file(root, contents) := [{"path": sprintf("run/%s.json", [root]), "contents": object.union({"plan_format_version": "1.2"}, contents)}]

org_plan(rcs) := org_file("admin-identity", {"resource_changes": rcs})

org_prior := {"values": {"root_module": {"child_modules": [{"resources": [{"address": "module.old.aws_organizations_organization.this", "mode": "managed", "type": "aws_organizations_organization", "values": {}}]}]}}}

org_role := {
	"address": "module.x.aws_iam_role.this",
	"mode": "managed",
	"type": "aws_iam_role",
	"change": {"actions": ["create"], "before": null, "after": {"name": "x"}, "after_unknown": {}},
}

# resource の値の中に、組織の resource と読み違えうる object を持つ state。
org_prior_tags := {"values": {"root_module": {"resources": [{"address": "module.x.aws_iam_role.this", "mode": "managed", "type": "aws_iam_role", "values": {"tags": {"type": "aws_organizations_organization"}}}]}}}

org_old_row(actions) := object.union(org_row(actions, org_values(org_pair), null, {}), {"address": "module.old.aws_organizations_organization.this"})

org_access_cases := {
	"新しく作る": {"file": org_plan([org_creation(org_pair)]), "state": set(), "input": false},
	"順だけが違う": {"file": org_plan([org_creation(array.reverse(org_pair))]), "state": set(), "input": false},
	"reference で新しく作る": {"file": org_file("organization-baseline", {"resource_changes": [org_creation(org_pair)]}), "state": set(), "input": false},
	"mock の plan は before を持たない": {"file": org_plan([json.remove(org_creation(org_pair), ["/change/before"])]), "state": set(), "input": false},
	"ほかの型の resource も作る": {"file": org_plan([org_role, org_creation(org_pair)]), "state": set(), "input": false},
	"前の state のタグが組織の型の名前を持つ": {"file": org_file("admin-identity", {"resource_changes": [org_creation(org_pair)], "prior_state": org_prior_tags}), "state": set(), "input": false},
	"主体がすべて決まっている": {"file": org_plan([org_row(["create"], null, org_values(org_pair), {"aws_service_access_principals": [false, false]})]), "state": set(), "input": false},
	"決まらない印が真偽値でない": {"file": org_plan([org_row(["create"], null, org_values(org_pair), {"aws_service_access_principals": "true"})]), "state": {"08", "14"}, "input": true},
	"mode が読めない": {"file": org_plan([object.union(org_row(["create"], null, org_values(null), {}), {"mode": "invalid"})]), "state": {"14"}, "input": false},
	"組織が Terraform の外で消えている": {"file": org_file("admin-identity", {"resource_changes": [org_creation(org_pair)], "resource_drift": [org_old_row(["delete"])]}), "state": {"08", "14"}, "input": true},
	"別の root": {"file": org_file("dev-identity", {"resource_changes": [org_creation(org_pair)]}), "state": {"08", "14"}, "input": true},
	"別の address": {"address": "module.x.aws_organizations_organization.this", "file": org_plan([object.union(org_creation(org_pair), {"address": "module.x.aws_organizations_organization.this"})]), "state": {"08", "14"}, "input": true},
	"余分な主体": {"file": org_plan([org_creation(org_many)]), "state": {"08", "14"}, "input": true},
	"足りない主体": {"file": org_plan([org_creation(["guardduty.amazonaws.com"])]), "state": {"08", "14"}, "input": true},
	"別の2つの主体": {"file": org_plan([org_creation(["config.amazonaws.com", "guardduty.amazonaws.com"])]), "state": {"08", "14"}, "input": true},
	"同じ主体の重複": {"file": org_plan([org_creation(array.concat(org_pair, ["guardduty.amazonaws.com"]))]), "state": {"08", "14"}, "input": true},
	"配列でない": {"file": org_plan([org_creation({"a": "guardduty.amazonaws.com", "b": "inspector2.amazonaws.com"})]), "state": {"08", "14"}, "input": true},
	"空の一覧": {"file": org_plan([org_creation([])]), "state": {"08", "14"}, "input": true},
	"書かない": {"file": org_plan([org_creation(null)]), "state": {"14"}, "input": false},
	"全体が決まらない": {"file": org_plan([org_row(["create"], null, {"feature_set": "ALL"}, {"aws_service_access_principals": true})]), "state": {"14"}, "input": true},
	"値が在り一部が決まらない": {"file": org_plan([org_row(["create"], null, org_values(org_pair), {"aws_service_access_principals": [false, true]})]), "state": {"08", "14"}, "input": true},
	"消してから作る": {"file": org_plan([org_row(["delete", "create"], null, org_values(org_pair), {})]), "state": {"08", "14"}, "input": true},
	"作ってから消す": {"file": org_plan([org_row(["create", "delete"], org_values(org_pair), org_values(org_pair), {})]), "state": {"08", "14"}, "input": true},
	"前の値を持つ作成": {"file": org_plan([org_row(["create"], org_values(org_pair), org_values(org_pair), {})]), "state": {"14"}, "input": true},
	"address を移した作成": {"file": org_plan([object.union(org_creation(org_pair), {"previous_address": "module.old.aws_organizations_organization.this"})]), "state": {"08", "14"}, "input": true},
	"置換の残り": {"file": org_plan([object.union(org_creation(org_pair), {"deposed": "00000000"})]), "state": {"08", "14"}, "input": true},
	"別の組織を管理から外す": {"file": org_plan([org_old_row(["forget"]), org_creation(org_pair)]), "state": {"08", "14"}, "input": true},
	"別の組織を消す": {"file": org_plan([org_old_row(["delete"]), org_creation(org_pair)]), "state": {"08", "14"}, "input": true},
	"前の state に組織が在る": {"file": org_file("admin-identity", {"resource_changes": [org_creation(org_pair)], "prior_state": org_prior}), "state": {"08", "14"}, "input": true},
	"更新で2つに書き換える": {"file": org_plan([org_row(["update"], org_values(org_many), org_values(org_pair), {})]), "state": {"08"}, "input": true},
	"更新で足す": {"file": org_plan([org_row(["update"], org_values(org_pair), org_values(org_many), {})]), "state": {"08"}, "input": true},
	"更新で書き始める": {"file": org_plan([org_row(["update"], org_values(null), org_values(org_pair), {})]), "state": {"08"}, "input": true},
	"更新で決まらない": {"file": org_plan([org_row(["update"], org_values(org_pair), {"feature_set": "ALL"}, {"aws_service_access_principals": true})]), "state": {"08"}, "input": true},
	"更新で一覧が変わらない": {"file": org_plan([org_row(["update"], org_values(org_many), org_values(org_many), {})]), "state": set(), "input": true},
	"変更なし": {"file": org_plan([org_row(["no-op"], org_values(org_many), org_values(org_many), {})]), "state": set(), "input": true},
}

org_undeclared := object.remove(data.policy_plan, ["organization_baseline"])
