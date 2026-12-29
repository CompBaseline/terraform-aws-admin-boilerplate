# サービス基盤のリポジトリへ払い出す資源が、払い出しの始まった env の identity root にだけ、宣言の一覧のとおりに在ること
# （state-backend/ADR-0002 決定10、deployment-identity/ADR-0003）。identity root ごとの mock の plan を読む。
package plan.env_service_provisioning

import data.plan.lib

default decl := null

decl := data.policy_plan.service_provisioning

env_roots := object.get(data.policy_plan, "env_mock_roots", {})

want_version := object.get(data.policy_plan, "plan_format_version", null)

this_package := "plan.env_service_provisioning"

github_oidc := "module.deployment_identity.module.github_oidc."

strings_set(xs) if {
	is_array(xs)
	every x in xs { is_string(x) }
	count({x | some x in xs}) == count(xs)
}

well_formed_decl if {
	is_object(decl)
	object.keys(decl) == {"envs", "resources", "moved_resources", "other_resources"}
	every key in ["envs", "resources"] { count(decl[key]) > 0 }
	every key in ["envs", "resources", "moved_resources", "other_resources"] { strings_set(decl[key]) }
	every e in decl.envs { regex.match(`^[a-z]+(-[a-z]+)*$`, e) }
	every a in decl.moved_resources { a in decl.resources }
	every a in decl.other_resources { base(a) == a }
	is_string(want_version)
}

deny contains "[PLAN-ESP-00] 宣言 data.policy_plan.service_provisioning の envs・resources が重ならない文字列の空でない配列、moved_resources（resources の中の address）・other_resources が重ならない文字列の配列ではないか、余分な key があるか、other_resources に index を持つ address があります" if {
	not well_formed_decl
}

deny contains "[PLAN-ESP-00] 払い出しの始まっていない env の一覧 data.policy_env.unprovisioned_envs が無いか、文字列の配列ではありません" if {
	not lib.unprovisioned_envs_ok
}

# 入力を結合して掛けるため、env_mock_roots はすべての root にこの package を並べる。
roots := {r |
	some r, e in env_roots
	this_package in object.get(e, "namespaces", [])
	regex.match(`^env/[a-z]+(?:-[a-z]+)*/identity$`, object.get(e, "dir", ""))
}

deny contains msg if {
	count(roots) == 0
	msg := sprintf("[PLAN-ESP-00] 宣言 env_mock_roots に %s を掛ける identity root がありません", [this_package])
}

identity_roots := object.keys(object.get(data.policy_plan, ["deployment_identity_wildcard_allows", "root_values"], {}))

# 木に在る root がこの package の対象から外れると、その root を見なくなるだけでなく、03 と 04 の比べる相手が欠けて差も取らなくなる。
deny contains msg if {
	some r in (identity_roots - roots)
	not lib.unplaced_root(r)
	msg := sprintf("[PLAN-ESP-00] identity root %s が、宣言 env_mock_roots で %s を掛ける root に在りません", [r, this_package])
}

files_of(root) := [f | some f in input; lib.root_name(f.path) == root]

deny contains msg if {
	some r in roots
	n := count(files_of(r))
	n != 1
	msg := sprintf("[PLAN-ESP-00] identity root %s の入力が %d 件です（1件を期待）", [r, n])
}

well_formed_file(f) if {
	f.contents.plan_format_version == want_version
	is_array(f.contents.resource_changes)
	count(f.contents.resource_changes) > 0
	every rc in f.contents.resource_changes {
		is_string(rc.address)
		object.get(rc, "mode", "managed") in {"managed", "data"}
		strings_set(rc.change.actions)
		count(rc.change.actions) > 0
		every action in rc.change.actions { action in {"no-op", "create", "read", "update", "delete", "forget"} }
	}
}

deny contains msg if {
	some r in roots
	some f in files_of(r)
	not well_formed_file(f)
	msg := sprintf("[PLAN-ESP-00] %s: plan_format_version が宣言の %v でないか、resource_changes が空か、address・mode・change.actions を読めない要素があります", [f.path, want_version])
}

readable if {
	well_formed_decl
	every r in roots {
		[f] := files_of(r)
		well_formed_file(f)
	}
}

removing(rc) if rc.change.actions in [["delete"], ["forget"]]

# root の plan の後に在る、managed の資源の address。
present[r] := {rc.address |
	some rc in files_of(r)[0].contents.resource_changes
	object.get(rc, "mode", "managed") == "managed"
	not removing(rc)
} if {
	readable
	some r in roots
}

target_roots := {sprintf("env-%s-identity", [e]) | some e in decl.envs}

provisioned_root(r) if {
	r in target_roots
	not lib.unprovisioned_root(r)
}

deny contains msg if {
	some r, addresses in present
	provisioned_root(r)
	some a in decl.resources
	not a in decl.moved_resources
	not a in addresses
	msg := sprintf("[PLAN-ESP-01] root %s の入力に、払い出しの資源 %s がありません。別の address へ移したなら moved_resources にも足し、払い出しから外したなら service_provisioning.resources から外してください（外せる条件は conftest/plan/README.md）", [r, a])
}

# 一時の module の中の address を、メンバーの root での address に直す。
member_address(address) := regex.replace(address, `^module\.(deployment_identity|state_backend)_[a-z_]+\.`, "module.$1.")

deny contains msg if {
	some r, addresses in present
	not provisioned_root(r)
	some a in addresses
	some listed in decl.resources
	listed in {a, member_address(a)}
	msg := sprintf("[PLAN-ESP-02] 払い出しの始まっていないか、払い出す env でない root %s の入力に、払い出しの資源 %s が在ります", [r, a])
}

# 別の module instance を同じ資源として比べないよう、module の index は残す。
base(address) := regex.replace(address, `\[[^\[\]]*\]$`, "")

listed_bases := {base(a) | some a in decl.resources}

other_bases := {a | some a in decl.other_resources}

plain_roots := roots - target_roots

plain_bases := {base(a) | some r in plain_roots; some a in present[r]}

# 比べる相手の root が欠けた木では、どの env にも在る資源まで払い出す env だけの資源に見える。
comparable if {
	readable
	every r in identity_roots - target_roots { r in plain_roots }
}

in_scope(address) if startswith(address, github_oidc)

in_scope(address) if startswith(address, "module.state_backend.")

deny contains msg if {
	comparable
	some r in target_roots
	some a in present[r]
	in_scope(a)
	not a in decl.resources
	not base(a) in plain_bases
	not base(a) in other_bases
	msg := sprintf("[PLAN-ESP-03] root %s の %s は、払い出す env の identity root にだけ在りますが、宣言にありません。払い出しの資源なら service_provisioning.resources に、そうでなければ other_resources に足してください", [r, a])
}

# 払い出しの資源と同じ resource を other_resources に置くと、足し忘れた index が 03 に当たらない。
deny contains msg if {
	well_formed_decl
	some a in (other_bases & listed_bases)
	msg := sprintf("[PLAN-ESP-04] %s が、宣言 service_provisioning の resources と other_resources の両方に在ります", [a])
}

deny contains msg if {
	comparable
	some a in (other_bases & plain_bases)
	msg := sprintf("[PLAN-ESP-04] 宣言 service_provisioning.other_resources の %s は、払い出す env でない root にも在ります。宣言から外してください", [a])
}

# 当たらない行が残ると、後から同じ address に足した払い出しの資源が 03 に当たらない。
deny contains msg if {
	readable
	every r in target_roots { r in roots }
	some a in other_bases
	not a in {base(b) | some r in target_roots; some b in present[r]}
	msg := sprintf("[PLAN-ESP-04] 宣言 service_provisioning.other_resources の %s は、払い出すどの env の root にもありません。宣言から外してください", [a])
}

# 移す前の address が残る root では、01 がその資源を求めなくなる。
deny contains msg if {
	some r, addresses in present
	some a in decl.moved_resources
	a in addresses
	msg := sprintf("[PLAN-ESP-05] root %s の入力に、宣言 service_provisioning.moved_resources が移したとする %s が在ります", [r, a])
}
