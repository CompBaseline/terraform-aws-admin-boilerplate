# root のまだ無い env の root を、照合から外す（宣言の扱いは conftest/plan/README.md）。
package plan.lib

# data.policy_env は、env の root の plan を取った tf-policy が木から求めて渡す。無いか、文字列だけの配列でなければ、どの root も外さない。
default unplaced_envs := set()

unplaced_envs := {e | some e in data.policy_env.unplaced_envs} if {
	is_array(data.policy_env.unplaced_envs)
	every e in data.policy_env.unplaced_envs { is_string(e) }
}

# plan を取る root の宣言（env_mock_roots）に在る root は、置いてあるものとして照らす。
unplaced_root(root) if {
	some e in unplaced_envs
	root in {sprintf("env-%s", [e]), sprintf("env-%s-identity", [e])}
	not root in object.keys(object.get(data.policy_plan, "env_mock_roots", {}))
}
