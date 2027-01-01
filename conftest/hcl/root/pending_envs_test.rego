package root

# 立ち上げの終わっていない env（宣言 pending_envs）。fixture の pending_tree は、6つの env の root と、メンバーごとの一時の module
# （bootstrap_<env>.tf）と removed（removed_<env>.tf）をすべて持つ。段ごとの木は、そこから要らないファイルと呼び出しを除いて作る。

full_decl := {
	"management_env": "admin",
	"usecases": {"deployment-identity": "bootstrap", "organization-baseline": "control", "state-backend": "bootstrap"},
	"workload_bound": {"security-tooling": "security"},
	"required_callers": {"account-baseline": {"except": []}, "finops": {"except": []}, "ops-notification": {"except": []}},
	"shared_locals": [
		{"dirs": ["env/log-archive", "env/log-archive/identity"], "names": {"config_source_envs": "env_list"}},
		{"dirs": ["env/dev", "env/dev/identity"], "names": {"repositories": "name_list"}},
		{"dirs": ["env/prd", "env/prd/identity"], "names": {"repositories": "name_list"}},
		{"dirs": ["env/stg", "env/stg/identity"], "names": {"repositories": "name_list"}},
	],
	"local_arguments": [{"dirs": ["env/dev/identity", "env/prd/identity", "env/stg/identity"], "module": "deployment_identity", "argument": "repositories", "local": "repositories"}],
	"retired_envs": {"superset": "env/log-archive", "subset": "env/log-archive/identity", "name": "guardduty_retired_envs", "protected_envs": ["security"], "source": {"type": "aws_ssm_parameter", "name": "account_ids", "attribute": "insecure_value"}},
	"service_provisioning": {"envs": ["dev", "prd", "stg"], "backend": "state-backend", "identity": "deployment-identity"},
	"global_metric_alarms": {"notifier": "ops-notification", "input": "notify", "usecases": ["dns-zone"]},
	"uncalled_usecases": ["dns-zone"],
	"cost_allocation_tag": {"input": "cost_tag", "permission": "deployment-identity", "resource": "finops"},
}

members := ["dev", "log-archive", "prd", "security", "stg"]

pending_decl(envs) := object.union(full_decl, {"pending_envs": envs})

# except は usecase から env の名前の配列への対応。
excepting(d, except) := object.union(d, {"required_callers": {u: {"except": object.get(except, u, [])} | some u, _ in d.required_callers}})

# stage は段ごとの木。placed は root の在るメンバー、boot は bootstrapping の値、temps は一時の module を置く env、removed は
# removed を置く env、uncalled はどの workload root も呼ばない usecase。temps と removed の env の identity root は払い出しを受けない形に
# する。段と食い違う形は、provisioned（受ける）と unprovisioned（受けない）で名指す。
stage(o) := edit({"files": [f | some f in tree.files; kept(f.path, o)], "blocks": [phased(b, o) | some b in tree.blocks; kept(b.file, o); not uncalled_block(b, o)]}, admin_identity, "organization_baseline", "bootstrapping", {"kind": "literal", "value": object.get(o, "boot", [])}) if {
	tree := fx("pending_tree")
}

admin_identity := "env/admin/identity/main.tf"

phased(b, o) := b if not unprovisioned_call(b, o)

phased(b, o) := object.union(b, {"attributes": array.concat(
	[a | some a in b.attributes; not a.path in {"provision_service", "service"}],
	[{"path": "provision_service", "parent": -1, "line": b.line, "expr": lit(false), "refs": []}],
)}) if {
	unprovisioned_call(b, o)
}

unprovisioned_call(b, o) if {
	some k in ["temps", "removed", "unprovisioned"]
	some e in object.get(o, k, [])
	not e in object.get(o, "provisioned", [])
	is_member_call(b, e)
}

is_member_call(b, e) if {
	b.type == "module"
	b.file == sprintf("env/%s/identity/main.tf", [e])
	b.labels[0] in {"state_backend", "deployment_identity"}
}

kept(path, o) if {
	not startswith(path, "env/admin/identity/bootstrap_")
	not startswith(path, "env/admin/identity/removed_")
	not member_of(path)
}

kept(path, o) if member_of(path) in object.get(o, "placed", [])

kept(path, o) if {
	some e in object.get(o, "temps", [])
	path == sprintf("env/admin/identity/bootstrap_%s.tf", [e])
}

kept(path, o) if {
	some e in object.get(o, "removed", [])
	path == sprintf("env/admin/identity/removed_%s.tf", [e])
}

member_of(path) := e if {
	some e in members
	startswith(path, sprintf("env/%s/", [e]))
}

uncalled_block(b, o) if {
	b.type == "module"
	some u in object.get(o, "uncalled", [])
	b.labels == [replace(u, "-", "_")]
}

# 引数が無ければ足す。
edit(doc, file, name, argument, expr) := object.union(doc, {"blocks": [edited(b, file, name, argument, expr) | some b in doc.blocks]})

edited(b, file, name, argument, expr) := b if not is_module(b, file, name)

edited(b, file, name, argument, expr) := object.union(b, {"attributes": array.concat(
	[a | some a in b.attributes; a.path != argument],
	[{"path": argument, "parent": -1, "line": b.line, "expr": expr, "refs": []}],
)}) if {
	is_module(b, file, name)
}

is_module(b, file, name) if {
	b.type == "module"
	b.file == file
	b.labels == [name]
}

without_argument(doc, file, name, argument) := object.union(doc, {"blocks": array.concat(
	[b | some b in doc.blocks; not is_module(b, file, name)],
	[object.union(b, {"attributes": [a | some a in b.attributes; a.path != argument]}) | some b in doc.blocks; is_module(b, file, name)],
)})

# renamed_block は、module 1つだけを、新しいファイル to に移す。
renamed_block(doc, file, name, to) := {"files": array.concat(doc.files, [{"path": to, "parsed": true}]), "blocks": array.concat(
	[b | some b in doc.blocks; not is_module(b, file, name)],
	[object.union(b, {"file": to}) | some b in doc.blocks; is_module(b, file, name)],
)}

duplicated_module(doc, file, name, to) := object.union(renamed_block(doc, file, name, to), {"blocks": array.concat(doc.blocks, [object.union(b, {"file": to}) | some b in doc.blocks; is_module(b, file, name)])})

without_module(doc, file, name) := object.union(doc, {"blocks": [b | some b in doc.blocks; not is_module(b, file, name)]})

renamed_module(doc, file, from, to) := object.union(doc, {"blocks": array.concat(
	[b | some b in doc.blocks; not is_module(b, file, from)],
	[object.union(b, {"labels": [to]}) | some b in doc.blocks; is_module(b, file, from)],
)})

without_file(doc, path) := {"files": [f | some f in doc.files; f.path != path], "blocks": [b | some b in doc.blocks; b.file != path]}

renamed_file(doc, from, to) := {"files": [object.union(f, {"path": moved(f.path, from, to)}) | some f in doc.files], "blocks": [object.union(b, {"file": moved(b.file, from, to)}) | some b in doc.blocks]}

moved(path, from, to) := to if path == from

moved(path, from, _) := path if path != from

lit(v) := {"kind": "literal", "value": v}

local_ref(name) := {"kind": "traversal", "root": "local", "steps": [{"kind": "attr", "name": name}]}

pending_denies(doc, d) := denies_with(doc, listed_of(doc), counts_of(doc), d)

complete := stage({"placed": members})

admin_only := stage({"uncalled": ["account-baseline", "finops"]})

admin_only_decl := excepting(pending_decl(members), {"account-baseline": ["admin"], "finops": ["admin"]})

log_archive_handover := stage({"placed": ["log-archive"], "boot": ["log-archive"], "temps": ["log-archive"], "uncalled": ["account-baseline", "finops"]})

log_archive_except := {"account-baseline": ["admin", "log-archive"], "finops": ["admin", "log-archive"]}

log_archive_decl := excepting(pending_decl(members), log_archive_except)

prd_handover := stage({"placed": members, "boot": ["prd"], "temps": ["prd"]})

# --- 正しい途中の木は、どの規則にも当たらない ---

stages := {
	"admin だけ": {"doc": admin_only, "decl": admin_only_decl},
	"admin だけで finops を呼ぶ": {"doc": stage({"uncalled": ["account-baseline"]}), "decl": excepting(pending_decl(members), {"account-baseline": ["admin"]})},
	"log-archive の開始（一時の module 無し）": {"doc": stage({"boot": ["log-archive"], "uncalled": ["account-baseline", "finops"]}), "decl": admin_only_decl},
	"log-archive の開始（一時の module 1組）": {"doc": stage({"boot": ["log-archive"], "temps": ["log-archive"], "uncalled": ["account-baseline", "finops"]}), "decl": admin_only_decl},
	"log-archive の引き渡し中": {"doc": log_archive_handover, "decl": log_archive_decl},
	"log-archive を閉じた直後": {"doc": stage({"placed": ["log-archive"], "removed": ["log-archive"], "uncalled": ["account-baseline", "finops"]}), "decl": excepting(pending_decl(["dev", "prd", "security", "stg"]), log_archive_except)},
	"log-archive の片付けの後": {"doc": stage({"placed": ["log-archive"]}), "decl": pending_decl(["dev", "prd", "security", "stg"])},
	"security の開始": {"doc": stage({"placed": ["log-archive"], "boot": ["security"], "temps": ["security"]}), "decl": pending_decl(["dev", "prd", "security", "stg"])},
	"security の引き渡し中": {"doc": stage({"placed": ["log-archive", "security"], "boot": ["security"], "temps": ["security"]}), "decl": pending_decl(["dev", "prd", "security", "stg"])},
	"dev の引き渡し中": {"doc": stage({"placed": ["dev", "log-archive", "security"], "boot": ["dev"], "temps": ["dev"]}), "decl": pending_decl(["dev", "prd", "stg"])},
	"prd の引き渡し中": {"doc": prd_handover, "decl": pending_decl(["prd"])},
	"prd を閉じて鍵を消した木": {"doc": stage({"placed": members, "removed": ["prd"]}), "decl": full_decl},
	"完成の木": {"doc": complete, "decl": full_decl},
}

test_RT601_allow_every_stage if {
	{name: msgs | some name, s in stages; msgs := pending_denies(s.doc, s.decl); count(msgs) > 0} == {}
}

test_RT402_allow_temporary_modules_in_bootstrapping if {
	count(pending_denies(prd_handover, pending_decl(["prd"]))) == 0
}

# --- 宣言の形 ---

test_RT001_allow_pending_envs if {
	count(with_id(pending_denies(admin_only, admin_only_decl), "RT001")) == 0
}

test_RT001_deny_pending_envs_shapes if {
	every v in [null, "dev", {}, {"a": "prd"}, [], ["dev", "dev"], ["admin"], ["ghost"], ["dev", 1], ["dev", "ghost"]] {
		msgs := with_id(pending_denies(complete, object.union(object.remove(full_decl, ["pending_envs"]), {"pending_envs": v})), "RT001")
		some m in msgs
		contains(m, "pending_envs が、メンバーの env")
	}
}

# --- 段 ---

test_RT601_deny_finished_env_left_in_pending if {
	every e in members {
		pending_denies(complete, pending_decl([e])) == {sprintf("RT601 [立ち上げの段] %s は root が在り bootstrapping にありません。立ち上げが終わっているので、宣言 pending_envs から外す", [e])}
	}
}

test_RT601_deny_half_placed if {
	every kind in ["workload", "identity"] {
		gone := {"workload": ["env/security/main.tf", "env/security/backend.tf"], "identity": ["env/security/identity/main.tf", "env/security/identity/backend.tf"]}[kind]
		doc := without_file(without_file(stage({"placed": members, "boot": ["security"]}), gone[0]), gone[1])
		"RT601 [立ち上げの段] security の root が片方だけ在ります。workload root（env/security）と identity root（env/security/identity）は同じ変更で足す（宣言 pending_envs）" in pending_denies(doc, pending_decl(["security"]))
	}
}

test_RT601_deny_half_placed_before_bootstrapping if {
	every gone in [["env/security/main.tf", "env/security/backend.tf"], ["env/security/identity/main.tf", "env/security/identity/backend.tf"]] {
		doc := without_file(without_file(stage({"placed": members}), gone[0]), gone[1])
		"RT601 [立ち上げの段] security の root が片方だけ在ります。workload root（env/security）と identity root（env/security/identity）は同じ変更で足す（宣言 pending_envs）" in pending_denies(doc, pending_decl(["security"]))
	}
}

test_RT004_deny_only_identity_root if {
	doc := without_file(without_file(stage({"placed": members, "boot": ["security"], "temps": ["security"]}), "env/security/main.tf"), "env/security/backend.tf")
	"RT004 [宣言が実体を指さない] workload_bound.security-tooling の workload root（env/security）に .tf がありません" in pending_denies(doc, pending_decl(["security"]))
}

# 片方だけの root を「無い」と読むと、その env の実体の検査が外れる。
test_RT004_deny_half_placed if {
	doc := without_file(without_file(prd_handover, "env/prd/identity/main.tf"), "env/prd/identity/backend.tf")
	"RT004 [宣言が実体を指さない] service_provisioning.envs の prd の identity root（env/prd/identity）に .tf がありません" in pending_denies(doc, pending_decl(["prd"]))
}

bootstrapping_msg := "RT601 [立ち上げの段] env/admin/identity が organization-baseline に渡す bootstrapping が、ちょうど1つの count・for_each の無い呼び出しの、参照や関数の呼び出しを含まない、宣言 pending_envs の env だけの配列ではありません"

test_RT601_deny_unreadable_bootstrapping if {
	second := {"file": "env/admin/identity/other.tf", "line": 1, "type": "module", "labels": ["other"], "blocks": [], "attributes": [{"path": "source", "parent": -1, "line": 2, "expr": lit("../../../usecases/organization-baseline"), "refs": []}]}
	every doc in [
		edit(admin_only, admin_identity, "organization_baseline", "bootstrapping", local_ref("bootstrapping")),
		edit(admin_only, admin_identity, "organization_baseline", "bootstrapping", lit("dev")),
		edit(admin_only, admin_identity, "organization_baseline", "bootstrapping", lit(null)),
		edit(admin_only, admin_identity, "organization_baseline", "bootstrapping", lit({"a": "log-archive"})),
		without_argument(admin_only, admin_identity, "organization_baseline", "bootstrapping"),
		edit(admin_only, admin_identity, "organization_baseline", "count", lit(0)),
		edit(admin_only, admin_identity, "organization_baseline", "for_each", lit({"a": "a"})),
		renamed_block(admin_only, admin_identity, "organization_baseline", "env/admin/identity/.organization.tf"),
		without_module(admin_only, admin_identity, "organization_baseline"),
		{"files": array.concat(admin_only.files, [{"path": second.file, "parsed": true}]), "blocks": array.concat(admin_only.blocks, [second])},
	] {
		pending_denies(doc, admin_only_decl) == {bootstrapping_msg}
	}
}

test_RT601_deny_bootstrapping_outside_pending if {
	doc := stage({"placed": ["log-archive"], "boot": ["log-archive"]})
	pending_denies(doc, pending_decl(["dev", "prd", "security", "stg"])) == {bootstrapping_msg}
}

# --- 実体の無いことを許すのは、名指した env だけ ---

test_RT004_allow_unplaced_env if {
	count(with_id(pending_denies(admin_only, admin_only_decl), "RT004")) == 0
}

test_RT004_deny_missing_env_not_pending if {
	doc := stage({"placed": ["log-archive"]})
	msgs := pending_denies(doc, pending_decl(["prd", "stg"]))
	with_id(msgs, "RT004") == {
		"RT004 [宣言が実体を指さない] workload_bound.security-tooling の workload root（env/security）に .tf がありません",
		"RT004 [宣言が実体を指さない] service_provisioning.envs の dev の identity root（env/dev/identity）に .tf がありません",
	}
	count(with_id(msgs, "RT301")) == 2
	count(with_id(msgs, "RT302")) == 1
}

test_RT004_deny_except_naming_unplaced_env if {
	msgs := pending_denies(admin_only, excepting(pending_decl(members), {"account-baseline": ["admin", "dev"], "finops": ["admin"]}))
	msgs == {"RT004 [宣言が実体を指さない] required_callers.account-baseline.except の dev の workload root（env/dev）に .tf がありません"}
}

# --- 引き渡し中の root に当てる、ほかの規則 ---

local_edit(doc, file, name, v) := object.union(doc, {"blocks": [object.union(b, {"attributes": [local_attr_edit(b, a, file, name, v) | some a in b.attributes]}) | some b in doc.blocks]})

local_attr_edit(b, a, file, name, v) := object.union(a, {"expr": lit(v)}) if {
	b.type == "locals"
	b.file == file
	a.path == name
}

local_attr_edit(b, a, file, name, _) := a if not is_local(b, a, file, name)

is_local(b, a, file, name) if {
	b.type == "locals"
	b.file == file
	a.path == name
}

broken := {
	"RT301": local_edit(log_archive_handover, "env/log-archive/main.tf", "config_source_envs", ["admin"]),
	"RT303": local_edit(log_archive_handover, "env/log-archive/identity/main.tf", "guardduty_retired_envs", ["dev"]),
	"RT401": edit(log_archive_handover, "env/log-archive/identity/main.tf", "state_backend", "provision_service", lit(true)),
	"RT402": without_module(log_archive_handover, "env/log-archive/identity/main.tf", "state_backend"),
	"RT106": without_module(log_archive_handover, "env/log-archive/main.tf", "ops_notification"),
	"RT107": edit(log_archive_handover, "env/log-archive/main.tf", "ops_notification", "notify", lit(true)),
	"RT105": edit(log_archive_handover, "env/log-archive/main.tf", "ops_notification", "source", lit("../../usecases/security-tooling")),
	"RT201": without_file(log_archive_handover, "env/log-archive/backend.tf"),
	"RT501": edit(log_archive_handover, "env/log-archive/identity/main.tf", "deployment_identity", "cost_tag", lit(true)),
}

test_RT301_deny_mismatch_in_handover if {
	{id | some id, doc in broken; count(with_id(pending_denies(doc, log_archive_decl), id)) == 0} == set()
}

test_RT303_deny_retired_list_missing_in_placed_root if {
	doc := {"files": log_archive_handover.files, "blocks": [b | some b in log_archive_handover.blocks; not b.type == "data"]}
	count(with_id(pending_denies(doc, log_archive_decl), "RT303")) == 2
}

test_RT302_deny_in_handover if {
	doc := edit(prd_handover, "env/prd/identity/main.tf", "deployment_identity", "repositories", lit(["app"]))
	count(with_id(pending_denies(doc, pending_decl(["prd"])), "RT302")) == 1
}

# 名指した env でも、root が在れば、値の違いだけでなく、定義の欠けも落とす。
without_local(doc, file, name) := object.union(doc, {"blocks": [object.union(b, {"attributes": [a | some a in b.attributes; not is_local(b, a, file, name)]}) | some b in doc.blocks]})

test_RT301_deny_missing_local_in_handover if {
	doc := without_local(log_archive_handover, "env/log-archive/main.tf", "config_source_envs")
	count(with_id(pending_denies(doc, log_archive_decl), "RT301")) > 0
}

test_RT302_deny_missing_module_in_handover if {
	doc := without_module(prd_handover, "env/prd/identity/main.tf", "deployment_identity")
	count(with_id(pending_denies(doc, pending_decl(["prd"])), "RT302")) > 0
}

test_RT303_deny_missing_local_in_handover if {
	every file in ["env/log-archive/main.tf", "env/log-archive/identity/main.tf"] {
		doc := without_local(log_archive_handover, file, "guardduty_retired_envs")
		count(with_id(pending_denies(doc, log_archive_decl), "RT303")) > 0
	}
}

# 途中の木でも、読み漏れの検査は弱まらない。
test_RT002_deny_unread_in_pending if {
	listed_more := array.concat([p | some p in listed_of(admin_only)], ["env/admin/unread.tf"])
	count(with_id(denies_with(admin_only, listed_more, counts_of(admin_only), admin_only_decl), "RT002")) > 0
}

# --- まだ誰も呼ばない usecase ---

zero_callers(u) := sprintf("RT106 [求める呼び出し] required_callers.%s が見る workload root が0件です（except がすべてを外しているか、workload root が無い）", [u])

test_RT106_allow_uncalled_in_early_stage if {
	count(with_id(pending_denies(admin_only, admin_only_decl), "RT106")) == 0
	count(with_id(pending_denies(log_archive_handover, log_archive_decl), "RT106")) == 0
}

test_RT106_deny_uncalled_without_pending if {
	zero_callers("account-baseline") in pending_denies(admin_only, object.remove(admin_only_decl, ["pending_envs"]))
}

test_RT106_deny_uncalled_with_malformed_pending if {
	zero_callers("account-baseline") in pending_denies(admin_only, object.union(admin_only_decl, {"pending_envs": array.concat(members, ["ghost"])}))
}

test_RT106_deny_uncalled_after_early_stage if {
	all := array.concat(["admin"], members)
	doc := stage({"placed": members, "boot": ["prd"], "temps": ["prd"], "uncalled": ["account-baseline", "finops"]})
	pending_denies(doc, excepting(pending_decl(["prd"]), {"account-baseline": all, "finops": all})) == {
		zero_callers("account-baseline"),
		zero_callers("finops"),
		"RT501 [コスト配分タグの入力] 管理アカウントの root env/admin が usecases/finops を 0 回呼びます（1回を期待。宣言 cost_allocation_tag）",
	}
}

# 境目のすぐ後の、security の root を足した木。
test_RT106_deny_uncalled_at_first_later_root if {
	doc := stage({"placed": ["log-archive", "security"], "boot": ["security"], "temps": ["security"], "uncalled": ["account-baseline", "finops"]})
	except := {"account-baseline": ["admin", "log-archive", "security"], "finops": ["admin", "log-archive", "security"]}
	pending_denies(doc, excepting(pending_decl(["dev", "prd", "security", "stg"]), except)) == {zero_callers("account-baseline"), zero_callers("finops"), admin_finops_zero}
}

test_RT106_deny_uncalled_with_unknown_root if {
	base := stage({"placed": ["log-archive"], "uncalled": ["account-baseline", "finops"]})
	doc := json.unmarshal(replace(json.marshal(base), "env/log-archive", "env/sandbox"))
	msgs := pending_denies(doc, excepting(pending_decl(members), {"account-baseline": ["admin", "sandbox"], "finops": ["admin", "sandbox"]}))
	zero_callers("account-baseline") in msgs
	admin_finops_zero in msgs
}

test_RT106_deny_uncalled_with_unnamed_env if {
	every gone in ["dev", "prd", "security", "stg"] {
		named := [e | some e in members; e != gone]
		zero_callers("account-baseline") in pending_denies(admin_only, excepting(pending_decl(named), {"account-baseline": ["admin"], "finops": ["admin"]}))
	}
}

test_RT106_deny_uncalled_without_workload_root if {
	doc := without_file(without_file(admin_only, "env/admin/main.tf"), "env/admin/backend.tf")
	msgs := pending_denies(doc, admin_only_decl)
	zero_callers("account-baseline") in msgs
	admin_finops_zero in msgs
}

test_RT106_deny_uncalled_notifier if {
	doc := stage({"uncalled": ["account-baseline", "finops", "ops-notification"]})
	pending_denies(doc, excepting(admin_only_decl, {"account-baseline": ["admin"], "finops": ["admin"], "ops-notification": ["admin"]})) == {zero_callers("ops-notification")}
}

test_RT106_deny_excepted_root_that_calls if {
	doc := stage({"uncalled": ["finops"]})
	pending_denies(doc, admin_only_decl) == {zero_callers("account-baseline")}
}

# --- 立ち上げの間の一時の module ---

prd_bootstrap := "env/admin/identity/bootstrap_prd.tf"

own_calls(u, n) := sprintf("RT402 [払い出しの名前の出所] env/admin/identity が %s を %d 回呼びます（1回を期待）", [u, n])

stray_msg(file, name) := sprintf("RT402 [払い出しの名前の出所] %s の module.%s は、立ち上げ中の env の一時の module でも、env がリテラルの admin で providers の無い呼び出しでもありません → 終わった env のものなら消す", [file, name])

temporary_msg(e, got) := sprintf("RT402 [払い出しの名前の出所] env/admin/identity が、立ち上げ中の %s の一時の module の組（[\"deployment-identity\", \"state-backend\"] の <usecase>_<env>。env はリテラル、count・for_each 無し）を持ちません（在るのは %v）。立ち上げが終わったなら bootstrapping と宣言 pending_envs から外す", [e, got])

opened_without_pending := "RT603 [立ち上げの順] 宣言 pending_envs が無いのに、env/admin/identity が organization-baseline に渡す bootstrapping が、ちょうど1つの count・for_each の無い呼び出しの、空の配列のリテラルではありません → 立ち上げる env が在るなら宣言 pending_envs に書く"

opened_with_removed := `RT603 [立ち上げの順] env/admin/identity に removed（2 件）が残ったまま、bootstrapping に env が在ります（メンバーの env は ["prd"]）→ removed を手放した env の片付けを先に終える`

test_RT402_deny_temporary_module_without_pending if {
	doc := stage({"placed": members, "boot": ["prd"], "temps": ["prd"], "provisioned": ["prd"]})
	pending_denies(doc, full_decl) == {own_calls("state-backend", 2), own_calls("deployment-identity", 2), "RT501 [コスト配分タグの入力] 管理アカウントの root env/admin/identity が usecases/deployment-identity を 2 回呼びます（1回を期待。宣言 cost_allocation_tag）", opened_without_pending}
}

test_RT402_deny_listed_without_temporary_module if {
	doc := stage({"placed": members, "boot": ["prd"], "removed": ["prd"]})
	pending_denies(doc, pending_decl(["prd"])) == {temporary_msg("prd", []), opened_with_removed}
}

test_RT402_deny_one_temporary_module if {
	pending_denies(without_module(prd_handover, prd_bootstrap, "state_backend_prd"), pending_decl(["prd"])) == {temporary_msg("prd", ["deployment-identity"])}
	start := stage({"boot": ["log-archive"], "temps": ["log-archive"], "uncalled": ["account-baseline", "finops"]})
	pending_denies(without_module(start, "env/admin/identity/bootstrap_log-archive.tf", "state_backend_log_archive"), admin_only_decl) == {temporary_msg("log-archive", ["deployment-identity"])}
}

# 形の合わない一時の module は、その root 自身の余分な呼び出しに数える。
test_RT402_deny_malformed_temporary_module if {
	every doc in [
		edit(prd_handover, prd_bootstrap, "state_backend_prd", "count", lit(1)),
		edit(prd_handover, prd_bootstrap, "state_backend_prd", "for_each", lit({"a": "a"})),
		edit(prd_handover, prd_bootstrap, "state_backend_prd", "env", local_ref("env")),
		renamed_module(prd_handover, prd_bootstrap, "state_backend_prd", "state_backend_production"),
	] {
		name := {b.labels[0] | some b in doc.blocks; b.type == "module"; b.file == prd_bootstrap; startswith(b.labels[0], "state_backend")}
		some n in name
		pending_denies(doc, pending_decl(["prd"])) == {own_calls("state-backend", 2), temporary_msg("prd", ["deployment-identity"]), stray_msg(prd_bootstrap, n)}
	}
}

test_RT402_deny_temporary_module_with_other_env if {
	doc := edit(prd_handover, prd_bootstrap, "state_backend_prd", "env", lit("stg"))
	pending_denies(doc, pending_decl(["prd"])) == {own_calls("state-backend", 2), temporary_msg("prd", ["deployment-identity"]), stray_msg(prd_bootstrap, "state_backend_prd")}
}

test_RT402_deny_duplicated_temporary_module if {
	doc := duplicated_module(prd_handover, prd_bootstrap, "state_backend_prd", "env/admin/identity/again.tf")
	temporary_msg("prd", ["deployment-identity", "state-backend", "state-backend"]) in pending_denies(doc, pending_decl(["prd"]))
}

# 管理アカウント自身の呼び出しを消し、終わった env の一時の module を残すと、件数だけは1で合う。
test_RT402_deny_finished_temporary_module_standing_in if {
	doc := without_module(without_module(stage({"placed": ["log-archive", "security"], "boot": ["security"], "temps": ["log-archive", "security"]}), admin_identity, "state_backend"), admin_identity, "deployment_identity")
	file := "env/admin/identity/bootstrap_log-archive.tf"
	with_id(pending_denies(doc, pending_decl(["dev", "prd", "security", "stg"])), "RT402") == {stray_msg(file, "state_backend_log_archive"), stray_msg(file, "deployment_identity_log_archive")}
	renamed := edit(renamed_module(doc, file, "state_backend_log_archive", "state_backend"), file, "deployment_identity_log_archive", "env", local_ref("env"))
	with_id(pending_denies(renamed, pending_decl(["dev", "prd", "security", "stg"])), "RT402") == {stray_msg(file, "state_backend"), stray_msg(file, "deployment_identity_log_archive")}
	hidden := edit(edit(renamed_module(renamed_module(doc, file, "state_backend_log_archive", "a"), file, "deployment_identity_log_archive", "b"), file, "a", "env", local_ref("x")), file, "b", "env", local_ref("x"))
	with_id(pending_denies(hidden, pending_decl(["dev", "prd", "security", "stg"])), "RT402") == {stray_msg(file, "a"), stray_msg(file, "b")}
}

test_RT402_deny_own_call_with_providers if {
	doc := edit(prd_handover, admin_identity, "state_backend", "providers", {"kind": "object", "items": []})
	pending_denies(doc, pending_decl(["prd"])) == {stray_msg(admin_identity, "state_backend")}
}

test_RT402_deny_temporary_module_before_bootstrapping if {
	doc := stage({"boot": ["log-archive"], "temps": ["log-archive", "dev"], "uncalled": ["account-baseline", "finops"]})
	file := "env/admin/identity/bootstrap_dev.tf"
	with_id(pending_denies(doc, admin_only_decl), "RT402") == {own_calls("state-backend", 2), own_calls("deployment-identity", 2), stray_msg(file, "state_backend_dev"), stray_msg(file, "deployment_identity_dev")}
}

test_RT402_deny_only_temporary_modules if {
	doc := without_module(without_module(prd_handover, admin_identity, "state_backend"), admin_identity, "deployment_identity")
	with_id(pending_denies(doc, pending_decl(["prd"])), "RT402") == {own_calls("state-backend", 0), own_calls("deployment-identity", 0)}
}

test_RT402_deny_temporary_module_in_ignored_file if {
	doc := stage({"placed": members, "boot": ["prd"], "temps": ["prd"], "provisioned": ["prd"]})
	msgs := pending_denies(renamed_file(doc, prd_bootstrap, "env/admin/identity/.bootstrap_prd.tf"), pending_decl(["prd"]))
	with_id(msgs, "RT402") == {own_calls("state-backend", 2), own_calls("deployment-identity", 2), temporary_msg("prd", []), stray_msg("env/admin/identity/.bootstrap_prd.tf", "state_backend_prd"), stray_msg("env/admin/identity/.bootstrap_prd.tf", "deployment_identity_prd")}
}

test_RT402_deny_temporary_module_of_other_env if {
	doc := stage({"placed": members, "boot": ["prd"], "temps": ["prd", "stg"], "provisioned": ["stg"]})
	file := "env/admin/identity/bootstrap_stg.tf"
	with_id(pending_denies(doc, pending_decl(["prd"])), "RT402") == {own_calls("state-backend", 2), own_calls("deployment-identity", 2), stray_msg(file, "state_backend_stg"), stray_msg(file, "deployment_identity_stg")}
}

test_RT402_deny_temporary_module_in_member_root if {
	doc := renamed_file(stage({"placed": members, "boot": ["prd"], "temps": ["prd"], "provisioned": ["prd"]}), prd_bootstrap, "env/security/identity/bootstrap_prd.tf")
	msgs := with_id(pending_denies(doc, pending_decl(["prd"])), "RT402")
	msgs == {
		"RT402 [払い出しの名前の出所] env/security/identity が state-backend を 2 回呼びます（1回を期待）",
		"RT402 [払い出しの名前の出所] env/security/identity が deployment-identity を 2 回呼びます（1回を期待）",
		temporary_msg("prd", []),
	}
}

test_RT401_deny_temporary_module_provisioning if {
	doc := edit(prd_handover, prd_bootstrap, "state_backend_prd", "provision_service", lit(true))
	pending_denies(doc, pending_decl(["prd"])) == {provision_msg(prd_bootstrap, "state_backend_prd", false)}
}

# --- 払い出しの始まる前と後 ---

provision_msg(file, name, want) := sprintf("RT401 [払い出しの真偽値] %s の module.%s の provision_service が、参照や関数の呼び出しを含まない %v ではありません（true は、宣言 service_provisioning.envs の env で、env/admin/identity に一時の module も removed も無いときだけ）", [file, name, want])

root_calls_of(e) := {"file": sprintf("env/%s/identity/main.tf", [e]), "names": ["state_backend", "deployment_identity"]}

provision_msgs(e, want) := {provision_msg(root_calls_of(e).file, n, want) | some n in root_calls_of(e).names}

source_msgs(e) := {sprintf("RT402 [払い出しの名前の出所] env/%s/identity/main.tf の module.%s の service.%s が、同じ root の %s の出力 %s のただ1つの参照ではありません", array.concat([e], r)) | some r in [
	["deployment_identity", "bucket_names", "state-backend", "service_bucket_names"],
	["deployment_identity", "key_alias_names", "state-backend", "service_key_alias_names"],
	["state_backend", "provisioning_grant", "deployment-identity", "service_provisioning_grant"],
]}

before_stages := {
	"引き渡し中": {"tree": {"placed": members, "boot": ["prd"], "temps": ["prd"]}, "decl": pending_decl(["prd"])},
	"閉じた直後": {"tree": {"placed": members, "removed": ["prd"]}, "decl": full_decl},
}

test_RT401_deny_provisioning_before_start if {
	every s in before_stages {
		pending_denies(stage(object.union(s.tree, {"provisioned": ["prd"]})), s.decl) == provision_msgs("prd", false)
		every n in ["state_backend", "deployment_identity"] {
			doc := edit(stage(s.tree), "env/prd/identity/main.tf", n, "provision_service", lit(true))
			pending_denies(doc, s.decl) == {provision_msg("env/prd/identity/main.tf", n, false)}
		}
	}
}

test_RT401_deny_not_provisioning_after_start if {
	pending_denies(stage({"placed": members, "unprovisioned": ["prd"]}), full_decl) == provision_msgs("prd", true) | source_msgs("prd")
	every n in ["state_backend", "deployment_identity"] {
		doc := edit(complete, "env/prd/identity/main.tf", n, "provision_service", lit(false))
		pending_denies(doc, full_decl) == {provision_msg("env/prd/identity/main.tf", n, true)}
	}
}

# bootstrapping に在るだけでは、始まる前と読まない。
test_RT401_deny_bootstrapping_without_temporary_modules if {
	o := {"placed": members, "boot": ["prd"]}
	pending_denies(stage(o), pending_decl(["prd"])) == {temporary_msg("prd", [])}
	pending_denies(stage(object.union(o, {"unprovisioned": ["prd"]})), pending_decl(["prd"])) == ({temporary_msg("prd", [])} | provision_msgs("prd", true)) | source_msgs("prd")
}

# 始まる前に残った service は、usecase の変数の検証が落とす。名前の出所の検査は、始まった後だけに掛かる。
test_RT402_deny_dynamic_key_only_after_start if {
	service := {"kind": "object", "items": [{"key": local_ref("k"), "value": lit("v")}]}
	file := "env/prd/identity/main.tf"
	every s in before_stages {
		pending_denies(edit(stage(s.tree), file, "state_backend", "service", service), s.decl) == set()
	}
	msgs := pending_denies(edit(complete, file, "state_backend", "service", service), full_decl)
	"RT402 [払い出しの名前の出所] env/prd/identity/main.tf の module.state_backend の service が、リテラルでない key を持ちます（名前の出所を判定できません）" in msgs
}

# 1つの env の段は、ほかの env の期待を変えない。
test_RT401_deny_other_env_during_stage if {
	every s in before_stages {
		pending_denies(stage(object.union(s.tree, {"unprovisioned": ["dev"]})), s.decl) == provision_msgs("dev", true) | source_msgs("dev")
	}
}

test_RT401_deny_log_archive_provisioning_when_closed if {
	doc := edit(stage({"placed": members, "removed": ["log-archive"]}), "env/log-archive/identity/main.tf", "state_backend", "provision_service", lit(true))
	pending_denies(doc, full_decl) == {provision_msg("env/log-archive/identity/main.tf", "state_backend", false)}
}

test_RT401_deny_removed_outside_management_identity if {
	doc := renamed_file(stage({"placed": members, "removed": ["prd"]}), prd_removed, "env/admin/removed_prd.tf")
	pending_denies(doc, full_decl) == provision_msgs("prd", true) | source_msgs("prd")
}

# --- removed の形 ---

prd_removed := "env/admin/identity/removed_prd.tf"

closed := stage({"placed": members, "removed": ["prd"]})

# fixture の removed block の開始行。
removed_lines := {"state_backend_prd": 1, "deployment_identity_prd": 9}

removed_msg(file, line) := sprintf("RT402 [払い出しの名前の出所] %s:%d の removed が、root を持つメンバーの env の一時の module を手放す形（ラベル無し、from は module.<usecase>_<env>、usecase は [\"deployment-identity\", \"state-backend\"] のどちらか、入れ子は lifecycle 1つで destroy はリテラルの false）ではありません", [file, line])

pair_msg(e, got) := sprintf("RT402 [払い出しの名前の出所] env/admin/identity の %s の removed が、[\"deployment-identity\", \"state-backend\"] の一時の module の1組ではありません（在るのは %v）→ 2つの removed を同じ変更で足し、同じ変更で消す", [e, got])

held_msg(e, names) := sprintf("RT402 [払い出しの名前の出所] env/admin/identity が、%s の removed と一時の module（%v）を同時に持ちます → 手放すなら一時の module を消す", [e, names])

is_removed(b, name) if {
	b.type == "removed"
	some a in b.attributes
	a.path == "from"
	a.expr.steps[0].name == name
}

removed_with(doc, name, patch) := object.union(doc, {"blocks": array.concat(
	[b | some b in doc.blocks; not is_removed(b, name)],
	[object.union(b, patch) | some b in doc.blocks; is_removed(b, name)],
)})

removed_attribute(doc, name, path, expr) := removed_with(doc, name, {"attributes": [replaced(a, path, expr) | some a in removed_block(doc, name).attributes]})

removed_block(doc, name) := [b | some b in doc.blocks; is_removed(b, name)][0]

replaced(a, path, _) := a if a.path != path

# object.union は式の中まで混ぜるので、元の式を先に外す。
replaced(a, path, expr) := object.union(object.remove(a, ["expr", "refs"]), {"expr": expr, "refs": []}) if a.path == path

without_removed(doc, name) := object.union(doc, {"blocks": [b | some b in doc.blocks; not is_removed(b, name)]})

copied_removed(doc, name, to) := {
	"files": array.concat(doc.files, [{"path": to, "parsed": true} | not to in {f.path | some f in doc.files}]),
	"blocks": array.concat(doc.blocks, [object.union(removed_block(doc, name), {"file": to})]),
}

attr_step(name) := {"kind": "attr", "name": name}

module_ref(steps) := {"kind": "traversal", "root": "module", "steps": steps}

bad_from_values := {
	"文字列": lit("module.state_backend_prd"),
	"添字つき": module_ref([attr_step("state_backend_prd"), {"kind": "index", "index": {"form": "literal", "value": "a"}}]),
	"子の module": module_ref([attr_step("state_backend_prd"), attr_step("module"), attr_step("s3")]),
	"resource": {"kind": "traversal", "root": "aws_s3_bucket", "steps": [attr_step("state_backend_prd")]},
	"知らない env": module_ref([attr_step("state_backend_ghost")]),
	"知らない usecase": module_ref([attr_step("finops_prd")]),
	"管理アカウント自身": module_ref([attr_step("state_backend")]),
	"管理アカウントの env": module_ref([attr_step("state_backend_admin")]),
	"ハイフンのままの名前": module_ref([attr_step("state-backend-prd")]),
}

bad_destroys := {"true": lit(true), "文字列": lit("false"), "null": lit(null), "参照": local_ref("destroy")}

# 不正な側は数えないので、組の欠けとしても落ちる。
test_RT402_deny_malformed_removed if {
	docs := object.union(
		{name: doc | some name, e in bad_from_values; doc := removed_attribute(closed, "state_backend_prd", "from", e)},
		{concat(" ", ["destroy", name]): doc | some name, e in bad_destroys; doc := removed_attribute(closed, "state_backend_prd", "lifecycle.destroy", e)},
	)
	count(docs) == count(bad_from_values) + count(bad_destroys)
	{name: msgs | some name, doc in docs; msgs := pending_denies(doc, full_decl); msgs != {removed_msg(prd_removed, 1), pair_msg("prd", ["deployment-identity"])}} == {}
}

test_RT402_deny_removed_missing_parts if {
	b := removed_block(closed, "state_backend_prd")
	every patch in [
		{"attributes": [a | some a in b.attributes; a.path != "from"]},
		{"attributes": [a | some a in b.attributes; a.path != "lifecycle.destroy"]},
		{"attributes": [a | some a in b.attributes; a.path != "lifecycle.destroy"], "blocks": []},
		{"blocks": array.concat(b.blocks, b.blocks)},
		{"blocks": array.concat(b.blocks, [object.union(b.blocks[0], {"type": "dynamic", "labels": ["lifecycle"], "dynamic": true})])},
		{"labels": ["x"]},
	] {
		pending_denies(removed_with(closed, "state_backend_prd", patch), full_decl) == {removed_msg(prd_removed, 1), pair_msg("prd", ["deployment-identity"])}
	}
}

# 正しい1組が在っても、残りの1件を読み飛ばさない。
test_RT402_deny_malformed_removed_beside_pair if {
	extra := object.union(removed_block(removed_attribute(closed, "state_backend_prd", "lifecycle.destroy", lit(true)), "state_backend_prd"), {"file": "env/admin/identity/again.tf"})
	doc := {"files": array.concat(closed.files, [{"path": extra.file, "parsed": true}]), "blocks": array.concat(closed.blocks, [extra])}
	pending_denies(doc, full_decl) == {removed_msg(extra.file, 1)}
}

# どちらも読めなければ、段は「始まった後」に倒れる。形の検査が、期待する値によらず落とす。
test_RT402_deny_both_removed_malformed if {
	every o in [{}, {"provisioned": ["prd"]}] {
		base := stage(object.union({"placed": members, "removed": ["prd"]}, o))
		doc := removed_attribute(removed_attribute(base, "state_backend_prd", "lifecycle.destroy", lit(true)), "deployment_identity_prd", "lifecycle.destroy", lit(true))
		msgs := pending_denies(doc, full_decl)
		{removed_msg(prd_removed, n) | some n in removed_lines} - msgs == set()
		count(msgs) == {0: 7, 1: 2}[count(o)]
	}
}

test_RT402_deny_one_removed if {
	pending_denies(without_removed(closed, "state_backend_prd"), full_decl) == {pair_msg("prd", ["deployment-identity"])}
	pending_denies(without_removed(closed, "deployment_identity_prd"), full_decl) == {pair_msg("prd", ["state-backend"])}
}

test_RT402_deny_duplicated_removed if {
	every to in [prd_removed, "env/admin/identity/again.tf"] {
		once := copied_removed(closed, "state_backend_prd", to)
		pending_denies(once, full_decl) == {pair_msg("prd", ["deployment-identity", "state-backend", "state-backend"])}
		pending_denies(copied_removed(once, "deployment_identity_prd", to), full_decl) == {pair_msg("prd", ["deployment-identity", "deployment-identity", "state-backend", "state-backend"])}
	}
}

test_RT402_deny_removed_with_temporary_modules if {
	doc := stage({"placed": members, "boot": ["prd"], "temps": ["prd"], "removed": ["prd"]})
	pending_denies(doc, pending_decl(["prd"])) == {held_msg("prd", ["deployment_identity_prd", "state_backend_prd"]), opened_with_removed}
	one := without_module(doc, prd_bootstrap, "deployment_identity_prd")
	pending_denies(one, pending_decl(["prd"])) == {temporary_msg("prd", ["state-backend"]), held_msg("prd", ["state_backend_prd"]), opened_with_removed}
}

# メンバーの root に同じ名前の呼び出しが在っても、管理アカウントの一時の module とは数えない。
test_RT402_allow_removed_with_same_name_in_member_root if {
	doc := renamed_module(closed, "env/security/identity/main.tf", "state_backend", "state_backend_prd")
	msgs := pending_denies(doc, full_decl)
	count([m | some m in msgs; contains(m, "同時に持ちます")]) == 0
	count(with_id(msgs, "RT005")) == 0
}

# Terraform は読まないが、CI の plan の入口（scripts/lib/bootstrapclose）は読む。
test_RT402_deny_removed_in_ignored_file if {
	hidden := "env/admin/identity/.removed_prd.tf"
	doc := renamed_file(stage({"placed": members, "removed": ["prd"], "provisioned": ["prd"]}), prd_removed, hidden)
	pending_denies(doc, full_decl) == {removed_msg(hidden, n) | some n in removed_lines}
}

test_RT402_deny_removed_for_env_without_root if {
	want := {removed_msg("env/admin/identity/removed_dev.tf", n) | some n in removed_lines}
	doc := stage({"placed": ["log-archive"], "removed": ["dev"]})
	pending_denies(doc, pending_decl(["dev", "prd", "security", "stg"])) == want
	workload_only := without_file(without_file(stage({"placed": members, "removed": ["dev"]}), "env/dev/identity/main.tf"), "env/dev/identity/backend.tf")
	want - pending_denies(workload_only, full_decl) == set()
}

# --- コスト配分タグ ---

admin_finops_zero := "RT501 [コスト配分タグの入力] 管理アカウントの root env/admin が usecases/finops を 0 回呼びます（1回を期待。宣言 cost_allocation_tag）"

test_RT501_allow_uncalled_in_early_stage if {
	count(with_id(pending_denies(admin_only, admin_only_decl), "RT501")) == 0
}

test_RT501_deny_uncalled_in_complete_tree if {
	doc := without_module(complete, "env/admin/main.tf", "finops")
	pending_denies(doc, excepting(full_decl, {"finops": ["admin"]})) == {admin_finops_zero}
	admin_finops_zero in pending_denies(doc, full_decl)
}

test_RT501_deny_uncalled_after_early_stage if {
	doc := without_module(prd_handover, "env/admin/main.tf", "finops")
	pending_denies(doc, excepting(pending_decl(["prd"]), {"finops": ["admin"]})) == {admin_finops_zero}
}

test_RT501_deny_uncalled_after_log_archive_calls if {
	doc := without_module(stage({"placed": ["log-archive"]}), "env/admin/main.tf", "finops")
	pending_denies(doc, excepting(pending_decl(["dev", "prd", "security", "stg"]), {"finops": ["admin"]})) == {admin_finops_zero}
}

test_RT501_deny_missing_identity_call_in_early_stage if {
	doc := without_module(admin_only, admin_identity, "deployment_identity")
	with_id(pending_denies(doc, admin_only_decl), "RT501") == {"RT501 [コスト配分タグの入力] 管理アカウントの root env/admin/identity が usecases/deployment-identity を 0 回呼びます（1回を期待。宣言 cost_allocation_tag）"}
}

test_RT501_deny_uncalled_without_except if {
	admin_finops_zero in pending_denies(admin_only, excepting(pending_decl(members), {"account-baseline": ["admin"]}))
}

test_RT501_allow_excepted_call_without_pending if {
	count(pending_denies(complete, excepting(full_decl, {"finops": ["admin"]}))) == 0
}

test_RT501_deny_excepted_call_with_pending if {
	pending_denies(prd_handover, excepting(pending_decl(["prd"]), {"finops": ["admin"]})) == {"RT501 [コスト配分タグの入力] env/admin/main.tf が usecases/finops を呼ぶのに、required_callers.finops.except に admin が残っています → except から外す"}
}

test_RT501_deny_temporary_module_true if {
	doc := edit(prd_handover, prd_bootstrap, "deployment_identity_prd", "cost_tag", lit(true))
	pending_denies(doc, pending_decl(["prd"])) == {"RT501 [コスト配分タグの入力] env/admin/identity/bootstrap_prd.tf の一時の module.deployment_identity_prd の cost_tag が true です。立ち上げの間は false を渡す（宣言 cost_allocation_tag）"}
}

test_RT501_deny_temporary_module_not_literal if {
	doc := edit(prd_handover, prd_bootstrap, "deployment_identity_prd", "cost_tag", local_ref("x"))
	pending_denies(doc, pending_decl(["prd"])) == {cost_tag_not_literal(prd_bootstrap, "deployment_identity_prd")}
}

# 一時の module の true を、管理アカウント自身の権限と数えない。
test_RT501_deny_permission_only_in_temporary_module if {
	doc := edit(edit(prd_handover, prd_bootstrap, "deployment_identity_prd", "cost_tag", lit(true)), "env/admin/main.tf", "finops", "cost_tag", lit(true))
	count([m | some m in pending_denies(doc, pending_decl(["prd"])); contains(m, "apply の role が権限を持たないまま")]) == 1
}

test_RT501_deny_only_temporary_module if {
	doc := without_module(prd_handover, admin_identity, "deployment_identity")
	with_id(pending_denies(doc, pending_decl(["prd"])), "RT501") == {"RT501 [コスト配分タグの入力] 管理アカウントの root env/admin/identity が usecases/deployment-identity を 0 回呼びます（1回を期待。宣言 cost_allocation_tag）"}
}

# --- 完成の木では、宣言に偽の env を足しても検査を外せない ---

test_RT001_deny_ghost_env_opening_exceptions if {
	doc := without_module(complete, "env/admin/main.tf", "finops")
	d := object.union(excepting(pending_decl(["ghost"]), {"finops": ["admin"]}), {"service_provisioning": {"envs": ["dev", "ghost", "prd", "stg"], "backend": "state-backend", "identity": "deployment-identity"}})
	msgs := pending_denies(doc, d)
	admin_finops_zero in msgs
	"RT004 [宣言が実体を指さない] service_provisioning.envs の ghost の identity root（env/ghost/identity）に .tf がありません" in msgs
	count(with_id(msgs, "RT001")) == 1
}
