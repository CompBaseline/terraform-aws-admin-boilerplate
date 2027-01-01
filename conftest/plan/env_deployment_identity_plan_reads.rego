# plan の role の Allow の Action を、policy の address ごと・identity root ごとの宣言と両方向に照らし、data を返す Action を持つ文を
# 文ごとの宣言の組と照らす（deployment-identity/ADR-0201 決定8）。identity root ごとの mock の plan を読む。
# この入力には plan.input を掛けないので、入力の形もここで見る。
package plan.env_deployment_identity_plan_reads

import data.plan.lib

default decl := null

decl := data.policy_plan.deployment_identity_plan_reads

# ARN の記号の値は、同じ mock の plan を読む PLAN-WCA の root_values と共有する（値は照らす policy から取らない）。
root_values := object.get(object.get(data.policy_plan, "deployment_identity_wildcard_allows", {}), "root_values", {})

env_roots := object.get(data.policy_plan, "env_mock_roots", {})

want_version := object.get(data.policy_plan, "plan_format_version", null)

plan_role := object.get(object.get(data.policy_plan, "deployment_identity", {}), "plan_role", {})

this_package := "plan.env_deployment_identity_plan_reads"

github_oidc_prefix := "module.deployment_identity.module.github_oidc."

relative(address) := trim_prefix(address, github_oidc_prefix) if {
	is_string(address)
	startswith(address, github_oidc_prefix)
}

plan_role_addresses := {relative(a) | some a in array.concat([object.get(plan_role, "policy", null)], object.get(plan_role, "managed_policies", [])); relative(a)}

strings_set(xs) if {
	is_array(xs)
	count(xs) > 0
	every x in xs { is_string(x) }
	count({x | some x in xs}) == count(xs)
}

action_shaped(x) if {
	is_string(x)
	regex.match(`^[a-z0-9-]+:[A-Za-z0-9]+$`, x)
}

# 小文字にして比べるので、小文字にした後も重ならないこと。
action_set_shaped(xs) if {
	strings_set(xs)
	every x in xs { action_shaped(x) }
	count({lower(x) | some x in xs}) == count(xs)
}

# 宣言の形は、ここで外す root も含めて全部の root で見る。
placed_roots := {r | some r in decl.roots; not lib.unplaced_root(r)}

wired_root(r) if {
	m := regex.find_all_string_submatch_n(`^env-([a-z]+(?:-[a-z]+)*)-identity$`, r, 1)[0]
	object.get(object.get(env_roots, r, {}), "dir", null) == sprintf("env/%s/identity", [m[1]])
	this_package in object.get(object.get(env_roots, r, {}), "namespaces", [])
}

well_formed_variant(v) if {
	is_object(v)
	object.keys(v) - {"paired_actions"} == {"roots", "actions"}
	strings_set(v.roots)
	every r in v.roots { r in decl.roots }
	action_set_shaped(v.actions)
	pairs := object.get(v, "paired_actions", [])
	is_array(pairs)
	every x in pairs { well_formed_pair(x) }
	action_set_shaped(array.concat(v.actions, [x.action | some x in pairs]))
}

# 段階の入力が true のときだけ付く Action。plan には入力の値が載らないので、同じ入力で apply の role の policy（with_address）に
# 付く Action（with_action）が在るかで、付くはずかを決める。
well_formed_pair(x) if {
	is_object(x)
	object.keys(x) == {"action", "with_address", "with_action"}
	is_string(x.with_address)
	x.with_address != ""
	not x.with_address in plan_role_addresses
	action_shaped(x.with_action)
}

well_formed_policy(variants) if {
	is_array(variants)
	count(variants) > 0
	every v in variants { well_formed_variant(v) }
	every r in decl.roots { count([v | some v in variants; r in v.roots]) <= 1 }
}

well_formed_condition_value(v) if is_string(v)

well_formed_condition_value(v) if strings_set(v)

well_formed_condition(null)

well_formed_condition(c) if {
	is_object(c)
	count(c) > 0
	every _, m in c {
		is_object(m)
		count(m) > 0
		every _, v in m { well_formed_condition_value(v) }
	}
}

data_action_set := {lower(a) | some a in decl.data_actions}

well_formed_data_statement(s) if {
	is_object(s)
	object.keys(s) == {"address", "sid", "roots", "actions", "resources", "condition"}
	s.address in object.keys(decl.policies)
	is_string(s.sid)
	s.sid != ""
	strings_set(s.roots)
	every r in s.roots { r in decl.roots }
	action_set_shaped(s.actions)
	count({lower(a) | some a in s.actions} & data_action_set) > 0
	strings_set(s.resources)
	well_formed_condition(s.condition)
}

# env_mock_roots に在る identity root は、すべて数える（宣言から外した root の plan を黙って読まないことを防ぐ）。
identity_roots := {r | some r, v in env_roots; regex.match(`^env/[a-z]+(?:-[a-z]+)*/identity$`, object.get(v, "dir", ""))}

well_formed_decl if {
	is_object(decl)
	object.keys(decl) == {"roots", "policies", "data_actions", "data_statements"}
	strings_set(decl.roots)
	every r in decl.roots { is_object(object.get(root_values, r, null)) }
	every r in placed_roots { wired_root(r) }
	count(placed_roots) > 0
	placed_roots == identity_roots
	is_object(decl.policies)
	object.keys(decl.policies) == plan_role_addresses
	every _, vs in decl.policies { well_formed_policy(vs) }
	action_set_shaped(decl.data_actions)
	is_array(decl.data_statements)
	every s in decl.data_statements { well_formed_data_statement(s) }
	is_string(want_version)
}

deny contains "[PLAN-PREAD-00] 宣言 data.policy_plan.deployment_identity_plan_reads が無いか、roots・policies・data_actions・data_statements の形が違います。roots は、置いていない env の root を除いて env_mock_roots の identity root（dir が env/<env>/identity）とちょうど同じで、各 root は env-<env>-identity の名前で、この package の namespaces を持ち、deployment_identity_wildcard_allows.root_values に値を持つこと。policies のキーは plan の role に付く policy の address（deployment_identity.plan_role の policy と managed_policies）とちょうど同じで、各 address の中で1つの root は1つの集合にだけ属すること。Action は wildcard を含まない <service>:<Action> で、小文字にして重ならないこと。data_statements の行は、data_actions の Action を1つ以上持つこと" if {
	not well_formed_decl
}

files_of(root) := [f | some f in input; lib.root_name(f.path) == root]

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	n := count(files_of(root))
	n != 1
	msg := sprintf("[PLAN-PREAD-00] identity root %s の入力が %d 件です（1件を期待）", [root, n])
}

well_formed_file(f) if {
	f.contents.plan_format_version == want_version
	is_array(f.contents.resource_changes)
}

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	some f in files_of(root)
	not well_formed_file(f)
	msg := sprintf("[PLAN-PREAD-00] %s: plan_format_version が宣言の %v でないか、resource_changes が配列ではありません", [f.path, want_version])
}

change_of(rc) := c if {
	c := object.get(rc, "change", null)
	is_object(c)
} else := {}

removing(rc) if object.get(change_of(rc), "actions", null) in {["delete"], ["forget"]}

policy_changes contains {"root": root, "path": f.path, "address": relative(rc.address), "rc": rc} if {
	well_formed_decl
	some root in placed_roots
	some f in files_of(root)
	well_formed_file(f)
	some rc in f.contents.resource_changes
	is_object(rc)
	relative(rc.address) in plan_role_addresses
}

deny contains msg if {
	some c in policy_changes
	not removing(c.rc)
	not is_object(object.get(change_of(c.rc), "after", null))
	msg := sprintf("[PLAN-PREAD-00] %s: %s の変更の after がありません", [c.path, c.address])
}

documents contains {"root": c.root, "path": c.path, "address": c.address, "after": change_of(c.rc).after} if {
	some c in policy_changes
	not removing(c.rc)
	is_object(object.get(change_of(c.rc), "after", null))
}

parsed(d) := body if {
	is_string(d.after.policy)
	body := json.unmarshal(d.after.policy)
	is_object(body)
}

statements_of(body) := xs if {
	xs := lib.as_array(body.Statement)
	count(xs) > 0
}

# not の中に関数の呼び出しを入れ子にすると、内側が未定義のときに規則ごと未定義になるので、2つに分ける。
deny contains msg if {
	some d in documents
	not parsed(d)
	msg := sprintf("[PLAN-PREAD-00] %s: %s の policy が plan で決まらないか、JSON の文書として読めません", [d.path, d.address])
}

deny contains msg if {
	some d in documents
	body := parsed(d)
	not statements_of(body)
	msg := sprintf("[PLAN-PREAD-00] %s: %s の policy に Statement がありません", [d.path, d.address])
}

# 同じ文が2つあっても1つに畳まないよう、添字を持たせる。立ち上げの読み取りの role の引き受けは、メンバーの立ち上げの間だけ
# 現れるので数えない（形は PLAN-ASSUME-01 が見る）。
allow_statements contains {"root": d.root, "path": d.path, "address": d.address, "index": i, "statement": s} if {
	some d in documents
	some i, s in statements_of(parsed(d))
	is_object(s)
	s.Effect == "Allow"
	not bootstrap_read_assume(d.root, d.address, s)
}

inline_address := relative(object.get(plan_role, "policy", null))

# 引き受けを持てるのは管理アカウントの plan の role だけである（決定22）。管理アカウントの identity root は env/admin/identity。
management_root := "env-admin-identity"

management_root_name(root) if root == management_root

bootstrap_read_assume(root, address, s) if {
	management_root_name(root)
	address == inline_address
	[x] := lib.as_array(object.get(s, "Action", []))
	is_string(x)
	lower(x) == "sts:assumerole"
	not "NotAction" in object.keys(s)
	resources := lib.as_array(object.get(s, "Resource", []))
	count(resources) > 0
	every r in resources {
		is_string(r)
		regex.match(lib.bootstrap_read_role_arn, r)
	}
}

# NotAction の Allow は、宣言の集合で数えられない補集合を許す。Action の要素が文字列でないと、小文字の集合から黙って落ちる。
deny contains msg if {
	some a in allow_statements
	not readable_actions(a.statement)
	msg := sprintf("[PLAN-PREAD-01] %s: %s の Allow %q の Action が、文字列か文字列の配列でないか、NotAction を持ちます", [a.path, a.address, object.get(a.statement, "Sid", "")])
}

readable_actions(s) if {
	"Action" in object.keys(s)
	not "NotAction" in object.keys(s)
	xs := lib.as_array(s.Action)
	count(xs) > 0
	every x in xs { is_string(x) }
}

actions_of(s) := {lower(x) | some x in lib.as_array(s.Action)}

pairs_of(root, address) := {x | some v in decl.policies[address]; root in v.roots; some x in object.get(v, "paired_actions", [])}

# 対になる文書の行。読めない行も数え、読める行との重複を1件に見せない。
pair_changes(root, address) := [rc |
	some f in files_of(root)
	well_formed_file(f)
	some rc in f.contents.resource_changes
	relative(rc.address) == address
	not removing(rc)
]

# Statement が無いか、Allow の Action を読めない文書は、付いていないと読まずに未定義にする。
pair_statements(root, address) := xs if {
	[rc] := pair_changes(root, address)
	xs := statements_of(parsed({"after": change_of(rc).after}))
	every s in xs { pair_statement_readable(s) }
}

pair_statement_readable(s) if {
	is_object(s)
	s.Effect == "Deny"
}

pair_statement_readable(s) if {
	is_object(s)
	s.Effect == "Allow"
	readable_actions(s)
}

pair_granted(root, x) if {
	some s in pair_statements(root, x.with_address)
	s.Effect == "Allow"
	lower(x.with_action) in actions_of(s)
}

paired_actions(root, address) := {lower(x.action) | some x in pairs_of(root, address); pair_granted(root, x)}

# 対になる文書を読めなければ、付くはずかを決められない。
deny contains msg if {
	well_formed_decl
	some address, _ in decl.policies
	some root in declared_roots(address)
	some x in pairs_of(root, address)
	count(files_of(root)) == 1
	not pair_statements(root, x.with_address)
	msg := sprintf("[PLAN-PREAD-00] 宣言の %s の paired_actions の %s が対にする %s の文書が、root %s の入力にちょうど1件ないか（%d 件）、その文の Action を読めません", [address, x.action, x.with_address, root, count(pair_changes(root, x.with_address))])
}

found_actions(root, address) := {x | some a in allow_statements; a.root == root; a.address == address; readable_actions(a.statement); some x in actions_of(a.statement)}

# sample:replace-begin
declared_actions(root, address) := {lower(x) | some v in decl.policies[address]; root in v.roots; some x in v.actions} | paired_actions(root, address) | lib.sample_plan_read_actions_for(address, root)
# sample:replace-with
# = declared_actions(root, address) := {lower(x) | some v in decl.policies[address]; root in v.roots; some x in v.actions} | paired_actions(root, address)
# sample:replace-end

# sample:begin
# サンプルだけが足す Action（lib.sample_plan_read_actions_for）を、宣言（JSON）の同じ address と root にも書くと、和で畳まれて重なりが
# 見えない。どちらか一方にだけ置く。
deny contains msg if {
	well_formed_decl
	some address, vs in decl.policies
	some v in vs
	some root in v.roots
	some x in v.actions
	lower(x) in lib.sample_plan_read_actions_for(address, root)
	msg := sprintf("[PLAN-PREAD-00] 宣言の %s の %s（root %s）は、サンプルの宣言（plan.lib の sample_plan_read_actions）にも在ります。どちらか一方にだけ置いてください", [address, x, root])
}
# sample:end

declared_roots(address) := {r | some v in decl.policies[address]; some r in v.roots}

deny contains msg if {
	some a in allow_statements
	readable_actions(a.statement)
	some x in actions_of(a.statement)
	not x in declared_actions(a.root, a.address)
	msg := sprintf("[PLAN-PREAD-01] %s: %s の Action %s が、data.policy_plan.deployment_identity_plan_reads.policies の %s の宣言にありません。宣言に足すなら、data を返すかを決めて data_actions を合わせてください", [a.path, a.address, x, a.root])
}

documents_of(root, address) := [d | some d in documents; d.root == root; d.address == address]

# Identity Center の割当と permission set を読む policy。管理アカウントの identity root が Identity Center を有効にする間だけ作られる。
identity_center_address := "aws_iam_policy.governance_read_2[0]"

identity_center_row(address, root) if {
	address == identity_center_address
	root == management_root
}

permission_set_rows := [rc |
	some f in files_of(management_root)
	some rc in f.contents.resource_changes
	is_object(rc)
	rc.type == "aws_ssoadmin_permission_set"
	object.get(rc, "mode", "managed") != "data"
	startswith(rc.address, "module.organization_baseline.")
	not removing(rc)
]

permission_set_readable(rc) if {
	object.get(rc, "mode", "managed") == "managed"
	is_object(object.get(change_of(rc), "after", null))
	actions := object.get(change_of(rc), "actions", null)
	is_array(actions)
	count(actions) > 0
	every a in actions { is_string(a) }
}

permission_sets := [rc.address | some rc in permission_set_rows; permission_set_readable(rc)]

deny contains msg if {
	well_formed_decl
	some rc in permission_set_rows
	not permission_set_readable(rc)
	msg := sprintf("[PLAN-PREAD-02] %s の mode か change を読めず、permission set が残るかを決められません", [rc.address])
}

# Identity Center を無効にできるのは、どのメンバーの root もまだ無い木だけ（conftest/hcl/root の RT602）。
members_unplaced if {
	every r in decl.roots {
		member_unplaced(r)
	}
}

member_unplaced(r) if r == management_root

member_unplaced(r) if lib.unplaced_root(r)

identity_center_off if {
	count(permission_sets) == 0
	members_unplaced
}

policy_not_expected(address, root) if {
	identity_center_row(address, root)
	identity_center_off
}

deny contains msg if {
	well_formed_decl
	some address, _ in decl.policies
	some root in declared_roots(address)
	identity_center_row(address, root)
	count(files_of(root)) == 1
	count(permission_sets) == 0
	not members_unplaced
	msg := sprintf("[PLAN-PREAD-02] root %s の入力に、module.organization_baseline の aws_ssoadmin_permission_set が1つもありません。Identity Center を無効にできるのは、どのメンバーの root もまだ無い木だけです", [root])
}

deny contains msg if {
	well_formed_decl
	some address, _ in decl.policies
	some root in declared_roots(address)
	policy_not_expected(address, root)
	count(documents_of(root, address)) > 0
	msg := sprintf("[PLAN-PREAD-02] root %s の入力に、module.organization_baseline の aws_ssoadmin_permission_set が1つも無いのに、Identity Center を読む %s があります", [root, address])
}

deny contains msg if {
	well_formed_decl
	some address, _ in decl.policies
	some root in declared_roots(address)
	count(files_of(root)) == 1
	not policy_not_expected(address, root)
	not lib.awaiting_provisioning(root, concat("", [github_oidc_prefix, address]))
	count(documents_of(root, address)) == 0
	msg := sprintf("[PLAN-PREAD-02] 宣言の %s が、root %s の入力にありません。その root で付けなくなったなら、宣言の集合からその root を外してください", [address, root])
}

deny contains msg if {
	well_formed_decl
	some address, _ in decl.policies
	some root in declared_roots(address)
	count(documents_of(root, address)) > 0
	some x in declared_actions(root, address)
	not x in found_actions(root, address)
	msg := sprintf("[PLAN-PREAD-02] 宣言の %s の Action %s が、root %s の Allow で使われていません。使わなくなったなら宣言から外してください", [address, x, root])
}

data_statement(a) if {
	readable_actions(a.statement)
	count(actions_of(a.statement) & data_action_set) > 0
}

declared_data(root, address, sid) := [s | some s in decl.data_statements; s.address == address; s.sid == sid; root in s.roots]

expand(t, root) := strings.replace_n({sprintf("{%s}", [k]): v | some k, v in root_values[root]}, t)

resource_set(s) := {r | some r in lib.as_array(s.Resource)} if {
	"Resource" in object.keys(s)
	not "NotResource" in object.keys(s)
	xs := lib.as_array(s.Resource)
	count(xs) > 0
	every x in xs { is_string(x) }
}

# Condition は、演算子とキーごとに、値を文字列の集合として読む（文字列と単要素の配列を同じに読む）。
condition_sets(c) := {op: {k: {x | some x in lib.as_array(v)} | some k, v in m} | some op, m in c}

observed_condition(s) := null if not "Condition" in object.keys(s)

observed_condition(s) := condition_sets(s.Condition) if {
	is_object(s.Condition)
	count(s.Condition) > 0
}

expected_condition(null, _) := null

expected_condition(c, root) := {op: {k: {expand(x, root) | some x in lib.as_array(v)} | some k, v in m} | some op, m in c} if c != null

matches(a, s) if {
	actions_of(a.statement) == {lower(x) | some x in s.actions}
	resource_set(a.statement) == {expand(r, a.root) | some r in s.resources}
	observed_condition(a.statement) == expected_condition(s.condition, a.root)
}

deny contains msg if {
	some a in allow_statements
	data_statement(a)
	object.get(a.statement, "Sid", "") == ""
	msg := sprintf("[PLAN-PREAD-03] %s: %s に、data を返す Action を持つ Sid の無い文があります。Sid を付けて data_statements に宣言してください", [a.path, a.address])
}

deny contains msg if {
	well_formed_decl
	some a in allow_statements
	data_statement(a)
	sid := object.get(a.statement, "Sid", "")
	sid != ""
	ds := declared_data(a.root, a.address, sid)
	count(ds) != 1
	msg := sprintf("[PLAN-PREAD-03] %s: %s の %s は data を返す Action を持ちますが、data_statements に root %s の行がちょうど1つありません（%d 件）", [a.path, a.address, sid, a.root, count(ds)])
}

deny contains msg if {
	well_formed_decl
	some a in allow_statements
	data_statement(a)
	sid := object.get(a.statement, "Sid", "")
	[s] := declared_data(a.root, a.address, sid)
	not matches(a, s)
	msg := sprintf("[PLAN-PREAD-03] %s: %s の %s（root %s）の Action・Resource・Condition が、data_statements の宣言の組と一致しません", [a.path, a.address, sid, a.root])
}

statements_with_sid(root, address, sid) := [a | some a in allow_statements; a.root == root; a.address == address; object.get(a.statement, "Sid", "") == sid]

deny contains msg if {
	well_formed_decl
	some s in decl.data_statements
	some root in s.roots
	root in placed_roots
	[a] := statements_with_sid(root, s.address, s.sid)
	not matches(a, s)
	msg := sprintf("[PLAN-PREAD-04] data_statements の %s の %s が、root %s の入力で、宣言の Action・Resource・Condition の組と一致しない Allow の文に置き換わっています", [s.address, s.sid, root])
}

deny contains msg if {
	well_formed_decl
	some s in decl.data_statements
	some root in s.roots
	root in placed_roots
	count(files_of(root)) == 1
	not lib.awaiting_provisioning(root, concat("", [github_oidc_prefix, s.address]))
	count(statements_with_sid(root, s.address, s.sid)) != 1
	msg := sprintf("[PLAN-PREAD-04] data_statements の %s の %s が、root %s の入力に Allow の文としてちょうど1つありません。直したなら、宣言の行からその root を外してください", [s.address, s.sid, root])
}

deny contains msg if {
	well_formed_decl
	some i, s in decl.data_statements
	some j, t in decl.data_statements
	i < j
	s.address == t.address
	s.sid == t.sid
	msg := sprintf("[PLAN-PREAD-04] data_statements に %s の %s の行が2つあります", [s.address, s.sid])
}

condition_values(null) := []

condition_values(c) := [x | some _, m in c; some _, v in m; some x in lib.as_array(v)] if c != null

deny contains msg if {
	well_formed_decl
	some s in decl.data_statements
	some root in s.roots
	some t in array.concat(s.resources, condition_values(s.condition))
	contains(expand(t, root), "{")
	msg := sprintf("[PLAN-PREAD-04] data_statements の %s の %s の %s を、root %s の root_values で置き換えられません", [s.address, s.sid, t, root])
}

# plan の role に実際に付く policy（排他の resource が残す集合）が、宣言の address の文書とちょうど同じであること。宣言の
# address の文書だけを数えると、別の policy が付いても見えない。mock の ARN は policy ごとに区別できないので、名前で照らす。
plan_role_name(root) := name if {
	some f in files_of(root)
	some rc in f.contents.resource_changes
	relative(rc.address) == relative(object.get(plan_role, "role", null))
	name := change_of(rc).after.name
	is_string(name)
}

exclusives(root, type, key) := [v |
	some f in files_of(root)
	some rc in f.contents.resource_changes
	is_object(rc)
	rc.type == type
	not removing(rc)
	object.get(object.get(change_of(rc), "after", {}), "role_name", null) == plan_role_name(root)
	v := object.get(change_of(rc).after, key, null)
]

# root のその address の文書の名前。名前が plan で決まらない文書は、期待の集合から黙って落ちないよう 05 で落とす。
document_name(d) := d.after.name if {
	is_string(d.after.name)
	d.after.name != ""
}

managed_documents(root) := {d | some d in documents; d.root == root; d.address != inline_address}

expected_managed_arns(root) := {sprintf("arn:%s:iam::%s:policy/%s", [root_values[root].partition, root_values[root].account_id, document_name(d)]) | some d in managed_documents(root)}

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	count(files_of(root)) == 1
	not plan_role_name(root)
	msg := sprintf("[PLAN-PREAD-05] root %s の入力に、plan の role（%s）の名前がありません", [root, object.get(plan_role, "role", "")])
}

# 2つの文書から同じ ARN が組み上がると、集合に畳まれて対の照合が1件の欠けを見落とす（名前の無い文書は別の規則が落とす）。
deny contains msg if {
	well_formed_decl
	some root in placed_roots
	named := {d | some d in managed_documents(root); document_name(d)}
	count(expected_managed_arns(root)) != count(named)
	msg := sprintf("[PLAN-PREAD-05] root %s の宣言の managed policy の文書 %d 件から、重ならない ARN が %d 件しか組めません", [root, count(named), count(expected_managed_arns(root))])
}

deny contains msg if {
	well_formed_decl
	some d in documents
	not document_name(d)
	msg := sprintf("[PLAN-PREAD-05] %s: %s の名前が plan で決まらないか空です", [d.path, d.address])
}

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	plan_role_name(root)
	some type in ["aws_iam_role_policy_attachments_exclusive", "aws_iam_role_policies_exclusive"]
	n := count(exclusives(root, type, "role_name"))
	n != 1
	msg := sprintf("[PLAN-PREAD-05] root %s の plan の role の %s が %d 件です（1件を期待）", [root, type, n])
}

strings_or_empty(xs) if {
	is_array(xs)
	every x in xs { is_string(x) }
}

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	[arns] := exclusives(root, "aws_iam_role_policy_attachments_exclusive", "policy_arns")
	not strings_or_empty(arns)
	msg := sprintf("[PLAN-PREAD-05] root %s の plan の role の managed policy の排他の policy_arns が、plan で決まる文字列の配列ではありません", [root])
}

# 排他が残す集合が、その root の宣言の managed policy の文書の ARN（partition・アカウント・名前）とちょうど同じであること。
deny contains msg if {
	well_formed_decl
	some root in placed_roots
	[arns] := exclusives(root, "aws_iam_role_policy_attachments_exclusive", "policy_arns")
	strings_or_empty(arns)
	{a | some a in arns} != expected_managed_arns(root)
	msg := sprintf("[PLAN-PREAD-05] root %s の plan の role の managed policy の排他 %v が、宣言の managed policy の文書の ARN %v とちょうど同じではありません", [root, sort(arns), sort([a | some a in expected_managed_arns(root)])])
}

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	[names] := exclusives(root, "aws_iam_role_policies_exclusive", "policy_names")
	inline_names := {document_name(d) | some d in documents; d.root == root; d.address == inline_address}
	{n | some n in lib.as_array(names)} != inline_names
	msg := sprintf("[PLAN-PREAD-05] root %s の plan の role の inline policy の排他 %v が、宣言の inline policy の名前 %v とちょうど同じではありません", [root, names, inline_names])
}

# 排他は付いた集合の上限を決めるが、付け先は inline の文書と個別の attachment が持つ。宣言の inline の文書は plan の role に付き、
# ほかの inline の文書（module の外のものを含む）は plan の role に付かず、plan の role への個別の attachment は、宣言の managed
# policy の文書と1つずつ対になること（mock の ARN は policy ごとの値にしてある）。
role_resources(root, type, key) := [{"address": rc.address, "after": change_of(rc).after} |
	some f in files_of(root)
	some rc in f.contents.resource_changes
	is_object(rc)
	rc.type == type
	not removing(rc)
	object.get(object.get(change_of(rc), "after", {}), key, null) == plan_role_name(root)
]

deny contains msg if {
	well_formed_decl
	some d in documents
	d.address == inline_address
	object.get(d.after, "role", null) != plan_role_name(d.root)
	msg := sprintf("[PLAN-PREAD-05] %s: %s が plan の role（%v）に付きません", [d.path, d.address, plan_role_name(d.root)])
}

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	some a in role_resources(root, "aws_iam_role_policy", "role")
	a.address != object.get(plan_role, "policy", null)
	msg := sprintf("[PLAN-PREAD-05] root %s の plan の role に、宣言の外の inline policy %v が付きます", [root, a.address])
}

attachment_arns(root) := [object.get(a.after, "policy_arn", null) | some a in role_resources(root, "aws_iam_role_policy_attachment", "role")]

deny contains msg if {
	well_formed_decl
	some root in placed_roots
	plan_role_name(root)
	arns := attachment_arns(root)
	not attachments_match(arns, expected_managed_arns(root))
	msg := sprintf("[PLAN-PREAD-05] root %s の plan の role への個別の attachment の policy_arn %v が、宣言の managed policy の文書の ARN %v と1つずつ対になりません", [root, arns, sort([a | some a in expected_managed_arns(root)])])
}

attachments_match(arns, expected) if {
	every a in arns { is_string(a) }
	count(arns) == count(expected)
	{a | some a in arns} == expected
}
