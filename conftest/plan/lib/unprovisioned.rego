# 払い出しの始まっていない env の identity root では、service_provisioning.resources の address の資源だけを求めない（conftest/plan/README.md）。
package plan.lib

# data.policy_env は、env の root の plan を取った tf-policy が木から求めて渡す。無いか、文字列だけの配列でなければ、どの root も
# 始まっているものとして照らす。
default unprovisioned_envs := set()

unprovisioned_envs := {e | some e in data.policy_env.unprovisioned_envs} if unprovisioned_envs_ok

unprovisioned_envs_ok if {
	is_array(data.policy_env.unprovisioned_envs)
	every e in data.policy_env.unprovisioned_envs { is_string(e) }
}

unprovisioned_root(root) if {
	some e in unprovisioned_envs
	root == sprintf("env-%s-identity", [e])
}

# address は root からの完全な address。
awaiting_provisioning(root, address) if {
	unprovisioned_root(root)
	address in data.policy_plan.service_provisioning.resources
}
