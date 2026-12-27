# Prod に新しく届く SCP・RCP の Deny の文が、変更の前から予告の policy で NonProd に効いていること（organization-baseline/ADR-0101
# 決定4）。予告を通らない文は、宣言 organization_baseline.prod_without_preview に理由と issue を添えて名指しする。
# 既に在る組織への変更だけを見る。組織を作る変更は、変更の前の state に組織が無い。
package plan.organization_baseline_transition

import data.plan.lib

raw_cfg := object.get(data.policy_plan, "organization_baseline", {})

cfg := raw_cfg if is_object(raw_cfg)

cfg := {} if not is_object(raw_cfg)

policy_addresses := object.get(cfg, "policies", {})

ou_addresses := object.get(cfg, "organizational_units", {})

exceptions := object.get(cfg, "prod_without_preview", null)

preview_policies := {"SERVICE_CONTROL_POLICY": "preview-scp", "RESOURCE_CONTROL_POLICY": "preview-rcp"}

required_ous := {"Security", "Workloads", "Prod", "NonProd"}

# 付いた文が Prod に届く OU。Root は組織の値から足す。
prod_path_ous := {"Workloads", "Prod"}

# 付いた文が Prod に届かない OU。
outside_ous := {"Security", "NonProd"}

files contains f if {
	some f in input
	some r in prior_resources(f)
	r.type == "aws_organizations_organization"
}

# 変更の前の state の managed resource（子の module を含む）。置換の残り（deposed）は、同じ address の今の実体と取り違えるので読まない。
prior_resources(f) := {r |
	walk(object.get(object.get(f.contents, "prior_state", {}), "values", {}), [_, r])
	is_object(r)
	is_string(object.get(r, "address", null))
	is_string(object.get(r, "type", null))
	object.get(r, "mode", "") == "managed"
	not "deposed_key" in object.keys(r)
}

changes(f, type) := [rc |
	some rc in object.get(f.contents, "resource_changes", [])
	rc.type == type
	object.get(rc, "mode", "managed") == "managed"
	not is_string(object.get(rc, "deposed", null))
]

# rc の、変更の前（before）か後（after）の値。無い側は空の object にする。
side(rc, when) := v if {
	v := object.get(rc.change, when, null)
	is_object(v)
}

side(rc, when) := {} if not is_object(object.get(rc.change, when, null))

exists(rc, when) if is_object(object.get(rc.change, when, null))

id_of(f, when, address) := id if {
	some rc in changes(f, "aws_organizations_organizational_unit")
	rc.address == address
	id := side(rc, when).id
	is_string(id)
}

root_ids(f) := {root.id |
	some r in prior_resources(f)
	r.type == "aws_organizations_organization"
	some root in object.get(r.values, "roots", [])
	nonempty(root.id)
}

management_ids(f) := {id |
	some r in prior_resources(f)
	r.type == "aws_organizations_organization"
	id := object.get(r.values, "master_account_id", null)
	is_string(id)
}

ou_id_set(f, when, names) := {id_of(f, when, ou_addresses[n]) | some n in names}

prod_path_ids(f, when) := root_ids(f) | ou_id_set(f, when, prod_path_ous)

# Prod に届かないと言い切れる付け先。ここに無い付け先は、ID が plan で決まらないものも含めて、Prod に届くと読む。
outside_ids(f, when) := (ou_id_set(f, when, outside_ous) | management_ids(f)) | outside_accounts(f, when)

outside_accounts(f, when) := {id |
	some rc in changes(f, "aws_organizations_account")
	v := side(rc, when)
	v.parent_id in ou_id_set(f, when, outside_ous)
	id := v.id
	is_string(id)
}

policy_key(address) := key if {
	some key, a in policy_addresses
	a == address
}

policy_key(address) := address if {
	every _, a in policy_addresses {
		a != address
	}
}

policies(f) := [rc |
	some rc in changes(f, "aws_organizations_policy")
	some when in ["before", "after"]
	side(rc, when).type in object.keys(preview_policies)
]

body(rc, when) := json.unmarshal(side(rc, when).content) if {
	is_string(side(rc, when).content)
	json.is_valid(side(rc, when).content)
}

deny_statements(rc, when) := {{"sid": object.get(s, "Sid", ""), "form": form(s)} |
	some s in lib.statements(body(rc, when))
	s.Effect == "Deny"
}

# 並び順、1つだけの値の書き方、Action と条件の演算子・key の大文字小文字、Sid の違いを消した、文の意味の形。
form(s) := object.union(
	{k: v | some k, v in s; not k in {"Sid", "Action", "NotAction", "Resource", "NotResource", "Condition"}},
	{
		"action": lowered(s, "Action"),
		"not_action": lowered(s, "NotAction"),
		"resource": listed(s, "Resource"),
		"not_resource": listed(s, "NotResource"),
		"condition": {[lower(op), lower(key), {v | some v in lib.as_array(values)}] |
			some op, keys in object.get(s, "Condition", {})
			some key, values in keys
		},
	},
)

listed(s, k) := {v | some v in lib.as_array(s[k])} if k in object.keys(s)

listed(s, k) := null if not k in object.keys(s)

lowered(s, k) := {lower(v) | some v in lib.as_array(s[k])} if k in object.keys(s)

lowered(s, k) := null if not k in object.keys(s)

# 付け a が policy rc を付けること。ID が plan で決まらない付けは、付けの key（<policy>/<付け先>）が名指す宣言の policy と読む。
attaches(a, rc, when) if {
	is_string(side(a, when).policy_id)
	side(a, when).policy_id == side(rc, when).id
}

attaches(a, rc, "after") if {
	exists(a, "after")
	not is_string(object.get(side(a, "after"), "policy_id", null))
	rc.address == policy_addresses[key_part(a, 0)]
}

key_part(a, i) := split(a.index, "/")[i] if {
	is_string(a.index)
	count(split(a.index, "/")) == 2
}

target_of(a, when) := object.get(side(a, when), "target_id", null)

# 変更の後の付け a が、Prod に届かないと言い切れること。
outside(f, a) if target_of(a, "after") in outside_ids(f, "after")

# この plan が作るアカウントは ID が決まらない。付けの key が名指す宣言のアカウントの、親の OU で読む。
outside(f, a) if {
	not is_string(target_of(a, "after"))
	some rc in changes(f, "aws_organizations_account")
	rc.address == object.get(cfg, "accounts", {})[key_part(a, 1)].address
	not is_string(object.get(side(rc, "after"), "id", null))
	side(rc, "after").parent_id in ou_id_set(f, "after", outside_ous)
}

# 変更の前に、付け先 target で効いていた文。
reached_before(f, type, targets) := {s.form |
	some rc in policies(f)
	side(rc, "before").type == type
	some a in changes(f, "aws_organizations_policy_attachment")
	attaches(a, rc, "before")
	target_of(a, "before") in targets
	some s in deny_statements(rc, "before")
}

# 変更の後に Prod に届く付け先で効く文。
reaching contains {"path": f.path, "policy": policy_key(rc.address), "type": side(rc, "after").type, "sid": s.sid, "form": s.form, "target": target_of(a, "after")} if {
	some f in files
	some rc in policies(f)
	exists(rc, "after")
	some a in changes(f, "aws_organizations_policy_attachment")
	attaches(a, rc, "after")
	not outside(f, a)
	some s in deny_statements(rc, "after")
}

# そのうち、変更の前に同じ付け先か Prod へ続く OU で、同じか、より広い文が効いていなかったもの。
added contains r if {
	some r in reaching
	f := file_of(r.path)
	before := reached_before(f, r.type, prod_path_ids(f, "before") | ({r.target} - outside_ids(f, "before")))
	not covered(r.form, before, exempt_accounts(f, r.type))
}

file_of(path) := f if {
	some f in files
	f.path == path
}

# SCP が拒むのは、主体のアカウントの要求だけである。変更の前も後も Prod の外に在るアカウントの主体を例外から外しても、Prod の要求は
# 新しく拒まれない。RCP は、外のアカウントの主体が Prod の resource へ出す要求を拒むので、そう読まない。
exempt_accounts(f, "SERVICE_CONTROL_POLICY") := outside_accounts(f, "before") & outside_accounts(f, "after")

exempt_accounts(_, "RESOURCE_CONTROL_POLICY") := set()

covered(form_after, before, exempt) if {
	form_after in before
} else if {
	some b in before
	no_wider(form_after, b, exempt)
} else if {
	# 文を併せただけの変更。Action と Resource の組ごとに、それを拒んでいた文が在る。
	every action in pieces(form_after.action) {
		every resource in pieces(form_after.resource) {
			some b in before
			no_wider(object.union(form_after, {"action": action, "resource": resource}), b, exempt)
		}
	}
}

pieces(null) := {null}

pieces(xs) := {{x} | some x in xs} if is_set(xs)

# n が拒む要求は、すべて b も拒む。Action と Resource を減らすか狭い pattern にする、NotAction と NotResource を足す、条件を足す、
# 否定の条件の値（例外）を足す、ほかの条件の値を減らす変更だけをそう読む。ほかの違いは広がったと読む。
no_wider(n, b, exempt) if {
	object.remove(n, narrowable) == object.remove(b, narrowable)
	fewer(n.action, b.action)
	fewer(n.resource, b.resource)
	fewer(b.not_action, n.not_action)
	fewer(b.not_resource, n.not_resource)
	every c in b.condition {
		some d in n.condition
		condition_no_wider(d, c, exempt)
	}
}

narrowable := {"action", "not_action", "resource", "not_resource", "condition"}

fewer(null, null) := true

fewer(xs, ys) if {
	is_set(xs)
	is_set(ys)
	every x in xs - ys {
		some y in ys
		within(x, y)
	}
}

# pattern y に当たる文字列が、pattern x に当たる文字列をすべて含む。x の * は、y の * にだけ含まれる。
# policy 変数（${...}）の値は要求の時に決まるので、含むと言わない。
within(x, y) if {
	contains(y, "*")
	not contains(concat(" ", [x, y]), "${")
	parts := [replace(regex.replace(part, `[^A-Za-z0-9?]`, `\$0`), "?", "[^*]") | some part in split(y, "*")]
	regex.match(sprintf("^%s$", [concat(".*", parts)]), x)
}

condition_no_wider(d, c, _) if d == c

condition_no_wider(d, c, exempt) if {
	d[0] == c[0]
	d[1] == c[1]
	negated(c[0])
	every v in c[2] - d[2] {
		d[1] == "aws:principalarn"
		some account in exempt
		regex.match(sprintf(`^arn:[a-z-]+:iam::%s:`, [account]), v)
	}
}

condition_no_wider(d, c, _) if {
	d[0] == c[0]
	d[1] == c[1]
	not negated(c[0])
	count(d[2]) > 0
	count(d[2] - c[2]) == 0
}

# 値を1つ足すほど当たる要求が減る演算子（StringNotEquals・ArnNotLike など）。
negated(op) if contains(op, "not")

# 変更の前か後に、NonProd に付いた予告の policy が持つ文。消す・置き換える変更は、予告が途切れるので、後に在ると読まない。
previewed(f, type, when) := {s.form |
	some rc in policies(f)
	rc.address == policy_addresses[preview_policies[type]]
	some a in changes(f, "aws_organizations_policy_attachment")
	attaches(a, rc, when)
	target_of(a, when) == id_of(f, when, ou_addresses.NonProd)
	not interrupted([rc, a], when)
	some s in deny_statements(rc, when)
	not bound_to_prod(f, s.form)
}

# NonProd の主体と resource には当たらない文。NonProd に付けても、何も予告しない（organization-baseline/ADR-0101 決定4）。
# 対象の側（Resource か、否定でない条件の1つ）の値が、どれも NonProd の外の場所を名指す文をそう読む。
bound_to_prod(f, form) if all_elsewhere(f, form.resource)

bound_to_prod(f, form) if {
	some c in form.condition
	not negated(c[0])
	all_elsewhere(f, c[2])
}

all_elsewhere(f, values) if {
	is_set(values)
	every v in values {
		elsewhere(f, v)
	}
}

elsewhere(f, v) if {
	some rc in changes(f, "aws_organizations_account")
	side(rc, "after").parent_id != id_of(f, "after", ou_addresses.NonProd)
	contains(v, side(rc, "after").id)
}

elsewhere(f, v) if {
	some id in management_ids(f)
	contains(v, id)
}

elsewhere(f, v) if {
	some id in regex.find_n(`\bou-[a-z0-9]+-[a-z0-9]+`, v, -1)
	not id in ou_id_set(f, "after", {"Workloads", "NonProd"})
}

elsewhere(_, v) if {
	some env, a in object.get(cfg, "accounts", {})
	a.ou == "Prod"
	env in regex.split(`[^A-Za-z0-9]+`, v)
}

interrupted(rcs, "after") if {
	some rc in rcs
	"delete" in rc.change.actions
}

# 別の address に作り直した policy か付け。前のものが先に消えうる。
interrupted(rcs, "after") if {
	some rc in rcs
	not exists(rc, "before")
}

unpreviewed contains r if {
	some r in added
	not r.form in previewed(file_of(r.path), r.type, "before")
}

# 宣言は文を1つだけ名指す。同じ Sid の違う文が並べば、どれも名指されていないと読む。
excepted(r) if {
	some e in exceptions
	e.policy == r.policy
	e.statement == r.sid
	count({u.form | some u in added; u.path == r.path; u.policy == r.policy; u.sid == r.sid}) == 1
}

exceptions_ok if {
	is_array(exceptions)
	every e in exceptions {
		is_object(e)
		object.keys(e) == {"policy", "statement", "reason", "issue"}
		nonempty(e.policy)
		nonempty(e.statement)
		nonempty(e.reason)
		is_number(e.issue)
		e.issue > 0
		e.issue == floor(e.issue)
	}
	count({[e.policy, e.statement] | some e in exceptions}) == count(exceptions)
}

nonempty(x) if {
	is_string(x)
	trim_space(x) != ""
}

read_types := {"aws_organizations_organization", "aws_organizations_policy", "aws_organizations_policy_attachment"}

# 変更の前の値が在るのに、変更の前の state に組織が無い plan。読む対象から外すと、何も見ずに通す。
deny contains msg if {
	some f in input
	not f in files
	some type in read_types
	some rc in changes(f, type)
	exists(rc, "before")
	msg := sprintf("[PLAN-OBT-00] %s: %s に変更の前の値が在りますが、変更の前の state に組織がありません", [f.path, rc.address])
}

# actions が在ると言う側の値が無ければ、消える・新しく在ると読み違える。
deny contains msg if {
	some f in files
	some type in read_types
	some rc in changes(f, type)
	some when, absent in {"before": {["create"]}, "after": {["delete"], ["forget"]}}
	not rc.change.actions in absent
	not exists(rc, when)
	msg := sprintf("[PLAN-OBT-00] %s: %s の変更の%sの値がありません", [f.path, rc.address, side_label[when]])
}

# 管理から外した policy と付けは AWS に残って効き続けるが、変更の後の値には現れない。
deny contains msg if {
	some f in files
	some type in read_types
	some rc in changes(f, type)
	"forget" in rc.change.actions
	msg := sprintf("[PLAN-OBT-00] %s: %s を、消さずに管理から外しています。残る付けが拒むものを読めなくなります", [f.path, rc.address])
}

deny contains msg if {
	some f in files
	some a in changes(f, "aws_organizations_policy_attachment")
	exists(a, "before")
	some key in ["policy_id", "target_id"]
	not nonempty(object.get(side(a, "before"), key, null))
	msg := sprintf("[PLAN-OBT-00] %s: %s の変更の前の %s を読めません", [f.path, a.address, key])
}

# 2つの OU が同じ ID なら、Prod の外の付け先に Prod が混ざる。
deny contains msg if {
	some f in files
	some when in ["before", "after"]
	every name in required_ous {
		id_of(f, when, object.get(ou_addresses, name, ""))
	}
	count(ou_id_set(f, when, required_ous)) != count(required_ous)
	msg := sprintf("[PLAN-OBT-00] %s: 宣言の organizational_units の %v が、変更の%sに同じ OU を指しています", [f.path, sort(required_ous), side_label[when]])
}

deny contains msg if {
	count(files) > 0
	not exceptions_ok
	msg := "[PLAN-OBT-00] 宣言 organization_baseline.prod_without_preview が、policy・statement・reason（空でない文字列）と issue（正の整数）だけを持つ、policy と statement の組の重ならない並びではありません"
}

deny contains msg if {
	count(files) > 0
	some _, key in preview_policies
	not nonempty(object.get(policy_addresses, key, null))
	msg := sprintf("[PLAN-OBT-00] 宣言の policies に %s がありません", [key])
}

deny contains msg if {
	some f in files
	some name in required_ous
	some when in ["before", "after"]
	not id_of(f, when, object.get(ou_addresses, name, ""))
	msg := sprintf("[PLAN-OBT-00] %s: OU %s の変更の%sの ID を読めません", [f.path, name, side_label[when]])
}

side_label := {"before": "前", "after": "後"}

deny contains msg if {
	some f in files
	count(root_ids(f)) != 1
	msg := sprintf("[PLAN-OBT-00] %s: 変更の前の state から、組織の Root の ID を1つに決められません", [f.path])
}

# 変更の前の state に在る policy と付けは、変更の一覧にも変更の前の値を持って現れる。欠ければ、変更の前を読み違える。
deny contains msg if {
	some f in files
	some r in prior_resources(f)
	r.type in {"aws_organizations_policy", "aws_organizations_policy_attachment"}
	not in_changes(f, r)
	msg := sprintf("[PLAN-OBT-00] %s: 変更の前の state の %s を、resource_changes の変更の前の値から読めません", [f.path, r.address])
}

in_changes(f, r) if {
	some rc in changes(f, r.type)
	rc.address == r.address
	exists(rc, "before")
}

# 付ける policy を決められない付けは、文を読めない。
deny contains msg if {
	some f in files
	some a in changes(f, "aws_organizations_policy_attachment")
	exists(a, "after")
	not outside(f, a)
	count({rc.address | some rc in changes(f, "aws_organizations_policy"); attaches(a, rc, "after")}) != 1
	msg := sprintf("[PLAN-OBT-00] %s: %s が付ける policy を、この plan の policy の1つに決められません。新しい policy なら宣言の policies に足してください", [f.path, a.address])
}

deny contains msg if {
	some f in files
	some rc in changes(f, "aws_organizations_policy")
	exists(rc, "after")
	not is_string(object.get(side(rc, "after"), "type", null))
	msg := sprintf("[PLAN-OBT-00] %s: policy %s の種類が plan で決まりません", [f.path, rc.address])
}

deny contains msg if {
	some f in files
	some rc in policies(f)
	some when in ["before", "after"]
	exists(rc, when)
	not readable(rc, when)
	msg := sprintf("[PLAN-OBT-00] %s: policy %s の変更の%sの文書が plan で決まらないか、JSON の文の並びとして読めません", [f.path, rc.address, side_label[when]])
}

readable(rc, when) if {
	is_object(body(rc, when))
	count(lib.statements(body(rc, when))) > 0
	every s in lib.statements(body(rc, when)) {
		is_object(s)
		s.Effect in {"Allow", "Deny"}
		is_object(object.get(s, "Condition", {}))
		every _, keys in object.get(s, "Condition", {}) {
			is_object(keys)
		}
	}
}

deny contains msg if {
	some r in unpreviewed
	not excepted(r)
	msg := sprintf("[PLAN-OBT-01] %s: %s の文 %q は Prod に新しく届きますが、変更の前に NonProd の %s に在りません。先の昇格で予告するか、予告できない文なら宣言 prod_without_preview に理由と issue を足してください", [r.path, r.policy, r.sid, preview_policies[r.type]])
}

deny contains msg if {
	some r in added
	f := file_of(r.path)
	r.form in previewed(f, r.type, "before")
	not r.form in previewed(f, r.type, "after")
	msg := sprintf("[PLAN-OBT-02] %s: %s の文 %q を足す変更が、同じ文を %s から外しています。外すのは、足した後の別の昇格にしてください", [r.path, r.policy, r.sid, preview_policies[r.type]])
}

# 昇格の外で書き換わった予告の policy と付けは、先の昇格で予告した証拠にならない。
deny contains msg if {
	some r in added
	f := file_of(r.path)
	r.form in previewed(f, r.type, "before")
	some rc in array.concat(changes(f, "aws_organizations_policy"), changes(f, "aws_organizations_policy_attachment"))
	previews(f, rc, r.type)
	some d in object.get(f.contents, "resource_drift", [])
	d.address == rc.address
	msg := sprintf("[PLAN-OBT-02] %s: %s の文 %q の予告を持つ %s が、Terraform の外で変わっています。宣言の値に戻す昇格を先にしてください", [r.path, r.policy, r.sid, rc.address])
}

previews(_, rc, type) if rc.address == policy_addresses[preview_policies[type]]

previews(f, a, type) if {
	some rc in changes(f, "aws_organizations_policy")
	rc.address == policy_addresses[preview_policies[type]]
	attaches(a, rc, "before")
}

deny contains msg if {
	some f in files
	some e in exceptions
	not exception_used(f, e)
	msg := sprintf("[PLAN-OBT-03] %s: 宣言 prod_without_preview の %s の文 %q が、この plan で予告を通らずに Prod へ届く文に当たりません。当て終えた宣言なら取り除いてください", [f.path, e.policy, e.statement])
}

exception_used(f, e) if {
	some r in unpreviewed
	r.path == f.path
	r.policy == e.policy
	r.sid == e.statement
}
