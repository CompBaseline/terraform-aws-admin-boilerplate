package root

# RT403。段ごとの木は pending_envs_test.rego の stage で作る。

switch_file(e) := sprintf("env/%s/identity/imports.tf", [e])

switch_block(file, expr) := {
	"file": file, "line": 1, "type": "variable", "labels": ["import_bootstrap"], "blocks": [],
	"attributes": [{"path": "default", "parent": -1, "line": 2, "expr": expr, "refs": []}],
}

switch_ref := {"root": "var", "steps": [{"kind": "attr", "name": "import_bootstrap"}], "within": [], "filter": false}

import_of(file, refs) := {
	"file": file, "line": 5, "type": "import", "labels": [], "blocks": [],
	"attributes": [{"path": "for_each", "parent": -1, "line": 6, "expr": {"kind": "traversal", "root": "var", "steps": [{"kind": "attr", "name": "import_bootstrap"}]}, "refs": refs}],
}

with_blocks(doc, file, blocks) := {"files": array.concat(doc.files, [{"path": file, "parsed": true}]), "blocks": array.concat(doc.blocks, blocks)}

with_switch(doc, e, expr) := with_blocks(doc, switch_file(e), [switch_block(switch_file(e), expr), import_of(switch_file(e), [switch_ref])])

switch_msg(e, want) := sprintf("RT403 [取り込みの切り替え] env/%s/identity の variable import_bootstrap がちょうど1つ在り、default がリテラルの %v である形ではありません（true は、env/admin/identity がこの env の一時の module を持つ間だけ）", [e, want])

prd_closed := stage({"placed": members, "removed": ["prd"]})

test_RT403_allow_value_of_each_stage if {
	every c in [
		[prd_handover, pending_decl(["prd"]), "prd", true],
		[prd_handover, pending_decl(["prd"]), "dev", false],
		[log_archive_handover, log_archive_decl, "log-archive", true],
		[prd_closed, full_decl, "prd", false],
		[complete, full_decl, "prd", false],
	] {
		pending_denies(with_switch(c[0], c[2], lit(c[3])), c[1]) == set()
	}
}

test_RT403_deny_value_of_another_stage if {
	every c in [
		[prd_handover, pending_decl(["prd"]), "prd", true],
		[prd_handover, pending_decl(["prd"]), "dev", false],
		[log_archive_handover, log_archive_decl, "log-archive", true],
		[prd_closed, full_decl, "prd", false],
		[complete, full_decl, "prd", false],
	] {
		pending_denies(with_switch(c[0], c[2], lit(not_value(c[3]))), c[1]) == {switch_msg(c[2], c[3])}
	}
}

not_value(v) := false if v

not_value(v) if not v

test_RT403_deny_not_a_literal_boolean if {
	every expr in [lit("false"), lit(null), lit(0), local_ref("import_bootstrap")] {
		pending_denies(with_switch(complete, "dev", expr), full_decl) == {switch_msg("dev", false)}
	}
}

test_RT403_deny_missing_or_duplicated_switch if {
	file := switch_file("dev")
	imported := import_of(file, [switch_ref])
	switch := switch_block(file, lit(false))
	no_default := object.union(object.remove(switch, ["attributes"]), {"attributes": []})
	other_name := object.union(switch, {"labels": ["other"]})
	every blocks in [[imported], [imported, switch, switch], [imported, no_default], [imported, other_name]] {
		pending_denies(with_blocks(complete, file, blocks), full_decl) == {switch_msg("dev", false)}
	}
	hidden := "env/dev/identity/.imports.tf"
	pending_denies(with_blocks(with_blocks(complete, file, [imported]), hidden, [switch_block(hidden, lit(false))]), full_decl) == {switch_msg("dev", false)}
}

# import を消しても、切り替えだけが true で残った木を落とす。
test_RT403_deny_switch_left_without_import if {
	file := switch_file("dev")
	pending_denies(with_blocks(complete, file, [switch_block(file, lit(true))]), full_decl) == {switch_msg("dev", false)}
}

test_RT403_allow_import_terraform_ignores if {
	hidden := "env/dev/identity/.imports.tf"
	pending_denies(with_blocks(complete, hidden, [import_of(hidden, [])]), full_decl) == set()
}

test_RT403_allow_management_import if {
	file := "env/admin/identity/imports.tf"
	pending_denies(with_blocks(complete, file, [import_of(file, [])]), full_decl) == set()
}

test_RT403_deny_import_without_switch if {
	file := switch_file("dev")
	other := object.union(object.remove(switch_ref, ["steps"]), {"steps": [{"kind": "attr", "name": "other"}]})
	bare := object.union(object.remove(import_of(file, []), ["attributes"]), {"attributes": []})
	message := "RT403 [取り込みの切り替え] env/dev/identity/imports.tf:5 の import の for_each が var.import_bootstrap を参照しません → 取り込む env の立ち上げの間だけ働く形にする"
	same_name := object.union(object.remove(switch_ref, ["root"]), {"root": "local"})
	only_id := json.patch(import_of(file, [switch_ref]), [{"op": "replace", "path": "/attributes/0/path", "value": "id"}])
	every b in [bare, import_of(file, []), import_of(file, [other]), import_of(file, [same_name]), only_id] {
		pending_denies(with_blocks(complete, file, [switch_block(file, lit(false)), b]), full_decl) == {message}
	}
}
