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

# address の index key。文字列の key は ] と、\ で逃がした " も含みうる。
address_index := `(?:\[(?:[0-9]+|"(?:[^"\\]|\\.)*")\])?`

address_shape := sprintf(`^(?:module\.[A-Za-z0-9_-]+%s\.)*(?:data\.)?[A-Za-z0-9_]+\.[A-Za-z0-9_-]+%s$`, [address_index, address_index])

# address が、names の順に入れ子にした module の下に在る。どの module の名前の後にも index key を許す。
under_module(address, names) if {
	is_string(address)
	regex.match(concat("", array.concat(["^"], [sprintf(`module\.%s%s\.`, [n, address_index]) | some n in names])), address)
}

# address として読めない値は、外に在るとも言えないので未定義にする。
outside_module(address, names) if {
	is_string(address)
	regex.match(address_shape, address)
	not under_module(address, names)
}
