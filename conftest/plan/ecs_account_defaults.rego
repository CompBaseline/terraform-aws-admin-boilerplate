# ECS のアカウント設定の既定値の件数と値を検査する。削除と置換は plan.stateful_protection が扱う（conftest/plan/README.md の plan.ecs_account_defaults）。
package plan.ecs_account_defaults

import data.plan.lib

default decl := null

decl := data.policy_plan.ecs_account_defaults

default used_region_list := null

# 使うリージョンの写しは organization-baseline の SCP の条件と同じもの（repository-wide/ADR-0209 決定6）。
used_region_list := data.policy_plan.organization_baseline.unused_regions.used_regions

default anchor_type := null

anchor_type := data.policy_plan.account_baseline.regional.analyzer

well_formed_decl if {
	is_object(decl)
	is_string(decl.type)
	decl.type != ""
	is_string(decl.name)
	decl.name != ""
	is_string(decl.value)
	decl.value != ""
	is_object(decl.reference)
	is_string(decl.reference.root)
	decl.reference.root != ""
	is_object(decl.reference.instances)
	count(decl.reference.instances) > 0
	every _, e in decl.reference.instances {
		e in envs
	}
	is_string(anchor_type)
	anchor_type != ""
	is_array(used_region_list)
	count(used_region_list) > 0
	every r in used_region_list {
		is_string(r)
	}
}

used_regions := {r | some r in used_region_list}

instance_of(address) := regex.find_n(`^module\.[^.\[]+(\[[^\]]*\])?`, address, 1)[0]

# env は analyzer の名前（<project>-<env>-external。account-baseline の README）の env の token から読む。
envs := ["admin", "security", "log-archive", "dev", "stg", "prd"]

env_of(name) := e if {
	is_string(name)
	some e in envs
	endswith(name, sprintf("-%s-external", [e]))
}

# account-baseline の analyzer は type が ACCOUNT のもの（account-baseline/ADR-0101）。同じ型の、組織を対象にする analyzer
# （security-tooling/ADR-0303。type が ORGANIZATION）は、instance の目印にしない。
instances contains {"path": c.path, "instance": instance_of(c.rc.address), "name": object.get(c.rc.change.after, "analyzer_name", null)} if {
	some c in lib.changes
	c.rc.type == anchor_type
	is_object(c.rc.change.after)
	object.get(c.rc.change.after, "type", null) == "ACCOUNT"
}

configs(path, instance) := [c |
	some c in lib.changes
	c.path == path
	c.rc.type == decl.type
	instance_of(c.rc.address) == instance
]

region_of(c) := object.get(object.get(c.rc.change, "after", {}), "region", null)

unknown(c, key) if lib.unknown_value(object.get(object.get(c.rc.change, "after_unknown", {}), key, false))

deny contains msg if {
	not well_formed_decl
	msg := "[PLAN-ECSD-00] 宣言 ecs_account_defaults（type・name・value・reference）か、account_baseline.regional.analyzer か、organization_baseline.unused_regions.used_regions が無いか、形が違います"
}

deny contains msg if {
	well_formed_decl
	count(instances) == 0
	msg := sprintf("[PLAN-ECSD-04] 入力に account-baseline の instance（%s の変更）がありません。ECS のアカウント設定の既定値を確かめる相手がいません", [anchor_type])
}

deny contains msg if {
	well_formed_decl
	some i in instances
	not env_of(i.name)
	msg := sprintf("[PLAN-ECSD-04] %s: %s の analyzer の名前 %v から env を読めません（<project>-<env>-external）", [i.path, i.instance, i.name])
}

deny contains msg if {
	well_formed_decl
	some i in instances
	env := env_of(i.name)
	cs := configs(i.path, i.instance)
	found := [region_of(c) | some c in cs]
	not exactly_once(found, used_regions)
	msg := sprintf("[PLAN-ECSD-01] %s: %s（env %s）の ECS のアカウント設定の既定値のリージョン %v が、使うリージョンのそれぞれにちょうど1つではありません（期待 %v。account-baseline/ADR-0106 決定2）", [i.path, i.instance, env, found, sort(used_regions)])
}

# 件数は instance ごとに数えるので、1つの root が account-baseline を2回呼ぶと、同じ設定が2つ在っても上の規則は通る。
deny contains msg if {
	well_formed_decl
	some f in input
	lib.root_name(f.path) != decl.reference.root
	found := {i.instance | some i in instances; i.path == f.path}
	count(found) > 1
	msg := sprintf("[PLAN-ECSD-01] %s: account-baseline の instance が %v の %d つ在ります。1つの root では1回だけ呼んでください（account-baseline/ADR-0106 決定2）", [f.path, sort(found), count(found)])
}

# 設定は在るが、同じ file と instance の analyzer が無い。instance の env を読めないので、期待に当てられない。
deny contains msg if {
	well_formed_decl
	some c in lib.changes
	c.rc.type == decl.type
	not has_instance(c.path, instance_of(c.rc.address))
	msg := sprintf("[PLAN-ECSD-04] %s: %s に対応する account-baseline の instance（%s の変更）がありません", [c.path, c.rc.address, anchor_type])
}

has_instance(path, instance) if {
	some i in instances
	i.path == path
	i.instance == instance
}

# reference の plan（root の名前が宣言の root）は、宣言した instance と env の組をすべて持つ。1つ欠けると、その env の
# 期待を一度も確かめずに通る。
deny contains msg if {
	well_formed_decl
	some f in input
	lib.root_name(f.path) == decl.reference.root
	some instance, env in decl.reference.instances
	not reference_instance(f.path, instance, env)
	msg := sprintf("[PLAN-ECSD-05] %s: 宣言した reference の instance %s（env %s）の analyzer がありません", [f.path, instance, env])
}

deny contains msg if {
	well_formed_decl
	some i in instances
	lib.root_name(i.path) == decl.reference.root
	not i.instance in object.keys(decl.reference.instances)
	msg := sprintf("[PLAN-ECSD-05] %s: reference の instance %s が宣言に在りません", [i.path, i.instance])
}

reference_instance(path, instance, env) if {
	some i in instances
	i.path == path
	i.instance == instance
	env_of(i.name) == env
}

exactly_once(found, want) if {
	count(found) == count(want)
	{r | some r in found} == want
}

deny contains msg if {
	well_formed_decl
	some i in instances
	some c in configs(i.path, i.instance)
	some key in ["name", "value"]
	not unknown(c, key)
	got := object.get(c.rc.change.after, key, null)
	got != decl[key]
	msg := sprintf("[PLAN-ECSD-02] %s: %s の %s が %v です（期待 %s。account-baseline/ADR-0106 決定1）", [c.path, c.rc.address, key, got, decl[key]])
}

deny contains msg if {
	well_formed_decl
	some i in instances
	some c in configs(i.path, i.instance)
	some key in ["name", "value", "region"]
	unknown(c, key)
	msg := sprintf("[PLAN-ECSD-03] %s: %s の %s が plan で決まりません", [c.path, c.rc.address, key])
}
