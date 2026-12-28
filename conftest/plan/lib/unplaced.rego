# 立ち上げの終わっていない env のうち、root をまだ置いていない env（conftest/hcl/root/README.md の pending_envs）。宣言は全部の env の
# 姿のまま持ち、置いていない root だけを照合から外す。
package plan.lib

# data.policy_env は、env の root の plan を取った tf-policy が木から求めて渡す。無ければ、どの root も外さない。
unplaced_envs := {e | some e in data.policy_env.unplaced_envs; is_string(e)}

# plan を取る root の宣言（env_mock_roots）に在る root は、置いてあるものとして照らす。
unplaced_root(root) if {
	some e in unplaced_envs
	root in {sprintf("env-%s", [e]), sprintf("env-%s-identity", [e])}
	not root in object.keys(object.get(data.policy_plan, "env_mock_roots", {}))
}
