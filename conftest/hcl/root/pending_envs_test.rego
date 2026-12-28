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
# removed を置く env、uncalled はどの workload root も呼ばない usecase。
stage(o) := edit({"files": [f | some f in tree.files; kept(f.path, o)], "blocks": [b | some b in tree.blocks; kept(b.file, o); not uncalled_block(b, o)]}, admin_identity, "organization_baseline", "bootstrapping", {"kind": "literal", "value": object.get(o, "boot", [])}) if {
	tree := fx("pending_tree")
}

admin_identity := "env/admin/identity/main.tf"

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
	"2つの env の開始": {"doc": stage({"placed": ["dev", "log-archive", "security"], "boot": ["prd", "stg"], "temps": ["prd", "stg"]}), "decl": pending_decl(["prd", "stg"])},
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

test_RT402_deny_temporary_module_without_pending if {
	pending_denies(prd_handover, full_decl) == {own_calls("state-backend", 2), own_calls("deployment-identity", 2), "RT501 [コスト配分タグの入力] 管理アカウントの root env/admin/identity が usecases/deployment-identity を 2 回呼びます（1回を期待。宣言 cost_allocation_tag）"}
}

test_RT402_deny_listed_without_temporary_module if {
	doc := stage({"placed": members, "boot": ["prd"], "removed": ["prd"]})
	pending_denies(doc, pending_decl(["prd"])) == {temporary_msg("prd", [])}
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
	msgs := pending_denies(renamed_file(prd_handover, prd_bootstrap, "env/admin/identity/.bootstrap_prd.tf"), pending_decl(["prd"]))
	with_id(msgs, "RT402") == {own_calls("state-backend", 2), own_calls("deployment-identity", 2), temporary_msg("prd", []), stray_msg("env/admin/identity/.bootstrap_prd.tf", "state_backend_prd"), stray_msg("env/admin/identity/.bootstrap_prd.tf", "deployment_identity_prd")}
}

test_RT402_deny_temporary_module_of_other_env if {
	doc := stage({"placed": members, "boot": ["prd"], "temps": ["prd", "stg"]})
	file := "env/admin/identity/bootstrap_stg.tf"
	with_id(pending_denies(doc, pending_decl(["prd"])), "RT402") == {own_calls("state-backend", 2), own_calls("deployment-identity", 2), stray_msg(file, "state_backend_stg"), stray_msg(file, "deployment_identity_stg")}
}

test_RT402_deny_temporary_module_in_member_root if {
	doc := renamed_file(prd_handover, prd_bootstrap, "env/security/identity/bootstrap_prd.tf")
	msgs := with_id(pending_denies(doc, pending_decl(["prd"])), "RT402")
	msgs == {
		"RT402 [払い出しの名前の出所] env/security/identity が state-backend を 2 回呼びます（1回を期待）",
		"RT402 [払い出しの名前の出所] env/security/identity が deployment-identity を 2 回呼びます（1回を期待）",
		temporary_msg("prd", []),
	}
}

test_RT401_deny_temporary_module_provisioning if {
	doc := edit(prd_handover, prd_bootstrap, "state_backend_prd", "provision_service", lit(true))
	pending_denies(doc, pending_decl(["prd"])) == {"RT401 [払い出しの真偽値] env/admin/identity/bootstrap_prd.tf の module.state_backend_prd の provision_service が、参照や関数の呼び出しを含まない false ではありません（宣言 service_provisioning.envs）"}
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
