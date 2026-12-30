package root

# 前の env の立ち上げを閉じ終えるまで、次の env を開かないこと（RT603）。段ごとの木は pending_envs_test.rego の stage が作る。

order_msgs(doc, d) := with_id(pending_denies(doc, d), "RT603")

# placed_blocks は、管理アカウントの identity root のファイル file に block を足す。
placed_blocks(doc, file, blocks) := {
	"files": array.concat(doc.files, [{"path": file, "parsed": true} | not file in {f.path | some f in doc.files}]),
	"blocks": array.concat(doc.blocks, [object.union(b, {"file": file}) | some b in blocks]),
}

member_provider(alias, nested) := {
	"line": 1, "type": "provider", "labels": ["aws"],
	"blocks": [{"path": t, "type": t, "labels": [], "dynamic": false, "parent": -1, "line": 4} | some t in nested],
	"attributes": [
		{"path": "alias", "parent": -1, "line": 2, "expr": lit(alias), "refs": []},
		{"path": "region", "parent": -1, "line": 3, "expr": lit("ap-northeast-1"), "refs": []},
	],
}

providers_file := "env/admin/identity/providers.tf"

prd_closed_tree := stage({"placed": members, "removed": ["prd"]})

# 段ごとの木に、その段で在る provider を足したもの。どの規則にも当たらない。
staged_providers := {
	"段1（provider 無し）": {"doc": stage({"boot": ["log-archive"], "uncalled": ["account-baseline", "finops"]}), "decl": admin_only_decl},
	"段2": {
		"doc": placed_blocks(stage({"placed": ["log-archive"], "boot": ["security"], "temps": ["security"]}), providers_file, [member_provider("security", ["assume_role"])]),
		"decl": pending_decl(["dev", "prd", "security", "stg"]),
	},
	"段3": {"doc": placed_blocks(prd_handover, providers_file, [member_provider("prd", ["assume_role"])]), "decl": pending_decl(["prd"])},
	"段3 で alias が識別子の形": {"doc": placed_blocks(log_archive_handover, providers_file, [member_provider("log_archive", ["assume_role"])]), "decl": log_archive_decl},
	"段4": {"doc": placed_blocks(prd_closed_tree, providers_file, [member_provider("prd", [])]), "decl": full_decl},
	"段5": {"doc": complete, "decl": full_decl},
	"メンバーのものでない alias": {"doc": placed_blocks(complete, providers_file, [member_provider("permission_set_owner", ["default_tags"])]), "decl": full_decl},
}

test_RT603_allow_every_stage if {
	{name: msgs | some name, s in staged_providers; msgs := pending_denies(s.doc, s.decl); count(msgs) > 0} == {}
}

test_RT603_deny_two_envs_open if {
	doc := stage({"placed": ["dev", "log-archive", "security"], "boot": ["prd", "stg"], "temps": ["prd", "stg"]})
	msgs := pending_denies(doc, pending_decl(["prd", "stg"]))
	count(msgs) == 1
	some m in with_id(msgs, "RT603")
	contains(m, `2 個の env が在ります（メンバーの env は ["prd", "stg"]）`)
}

test_RT603_deny_open_before_cleanup if {
	doc := stage({"placed": members, "removed": ["dev"], "boot": ["stg"], "temps": ["stg"]})
	msgs := pending_denies(doc, pending_decl(["stg"]))
	count(msgs) == 1
	some m in with_id(msgs, "RT603")
	contains(m, "removed（2 件）が残ったまま")
}

# 手放す env に解けない removed も、残りに数える。
test_RT603_deny_open_with_unresolved_removed if {
	stray := {"line": 1, "type": "removed", "labels": [], "blocks": [], "attributes": []}
	base := stage({"placed": ["log-archive"], "boot": ["security"], "temps": ["security"]})
	every file in ["env/admin/identity/stray.tf", "env/admin/identity/.stray.tf"] {
		msgs := order_msgs(placed_blocks(base, file, [stray]), pending_decl(["dev", "prd", "security", "stg"]))
		some m in msgs
		contains(m, "removed（1 件）が残ったまま")
	}
}

test_RT603_deny_two_envs_closing if {
	msgs := pending_denies(stage({"placed": members, "removed": ["prd", "stg"]}), full_decl)
	count(msgs) == 1
	some m in with_id(msgs, "RT603")
	contains(m, `2 個の env（["prd", "stg"]）を手放します`)
}

test_RT603_deny_open_without_pending if {
	every doc in [
		stage({"placed": members, "boot": ["prd"]}),
		edit(complete, admin_identity, "organization_baseline", "bootstrapping", local_ref("opened")),
		edit(complete, admin_identity, "organization_baseline", "bootstrapping", lit(null)),
		edit(complete, admin_identity, "organization_baseline", "bootstrapping", lit("prd")),
		edit(complete, admin_identity, "organization_baseline", "count", lit(1)),
		without_argument(complete, admin_identity, "organization_baseline", "bootstrapping"),
		without_module(complete, admin_identity, "organization_baseline"),
		duplicated_module(complete, admin_identity, "organization_baseline", "env/admin/identity/other.tf"),
	] {
		some m in order_msgs(doc, full_decl)
		contains(m, "宣言 pending_envs が無いのに")
	}
}

# 完成の木に残った provider と、別の env の段に紛れた provider。
test_RT603_deny_leftover_provider if {
	every c in [
		{"doc": complete, "decl": full_decl, "alias": "log-archive", "env": "log-archive"},
		{"doc": complete, "decl": full_decl, "alias": "log_archive", "env": "log-archive"},
		{"doc": prd_closed_tree, "decl": full_decl, "alias": "stg", "env": "stg"},
		{"doc": prd_handover, "decl": pending_decl(["prd"]), "alias": "dev", "env": "dev"},
	] {
		msgs := pending_denies(placed_blocks(c.doc, providers_file, [member_provider(c.alias, [])]), c.decl)
		count(msgs) == 1
		some m in with_id(msgs, "RT603")
		contains(m, sprintf("%s のアカウントへ入る provider が残っています", [c.env]))
	}
}

test_RT603_deny_assume_role_after_release if {
	msgs := pending_denies(placed_blocks(prd_closed_tree, providers_file, [member_provider("prd", ["assume_role"])]), full_decl)
	count(msgs) == 1
	some m in with_id(msgs, "RT603")
	contains(m, "prd の provider が、手放した後も assume_role を持ちます")
}

# Terraform が読まない名前のファイルの provider は、働かない。
test_RT603_allow_provider_in_ignored_file if {
	count(pending_denies(placed_blocks(complete, "env/admin/identity/.providers.tf", [member_provider("prd", ["assume_role"])]), full_decl)) == 0
}

# テストだけの provider は、root の plan に出ない。構成ファイルの一覧（root_files）は `.tftest.hcl` を含まない。
test_RT603_allow_provider_in_tftest if {
	doc := placed_blocks(complete, "env/admin/identity/tests/x.tftest.hcl", [member_provider("prd", ["assume_role"])])
	count(denies_with(doc, listed_of(complete), counts_of(complete), full_decl)) == 0
}

test_RT603_deny_dynamic_assume_role_after_release if {
	p := member_provider("prd", [])
	dynamic := object.union(p, {"blocks": [
		{"path": "dynamic", "type": "dynamic", "labels": ["assume_role"], "dynamic": true, "parent": -1, "line": 4},
		{"path": "assume_role", "type": "content", "labels": [], "dynamic": false, "parent": 0, "line": 5},
	]})
	some m in order_msgs(placed_blocks(prd_closed_tree, providers_file, [dynamic]), full_decl)
	contains(m, "手放した後も assume_role を持ちます")
}

# メンバーの env でない値は、所見に写さない。
test_RT603_deny_without_printing_values if {
	every o in [
		{"placed": members, "boot": ["prd", "not-an-env"], "temps": ["prd"]},
		{"placed": members, "boot": ["not-an-env"], "removed": ["dev"]},
	] {
		msgs := order_msgs(stage(o), pending_decl(["prd"]))
		count(msgs) == 1
		every m in msgs {
			not contains(m, "not-an-env")
		}
	}
}

# 宣言に organization-baseline を持たない木は、開く入力を持たない。
test_RT603_allow_without_opening_usecase if {
	d := object.union(object.remove(full_decl, ["usecases"]), {"usecases": object.remove(full_decl.usecases, ["organization-baseline"])})
	count(order_msgs(without_module(complete, admin_identity, "organization_baseline"), d)) == 0
}
