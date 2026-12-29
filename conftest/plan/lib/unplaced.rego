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

# Terraform の識別子。英数字のほかの文字も受ける。
identifier := `[\p{L}\p{Nl}_][\p{L}\p{Nl}\p{Mn}\p{Mc}\p{Nd}\p{Pc}-]*`

# resource か data source の address。1つ目の組は resource の型。
address_shape := sprintf(`^(?:module\.%s%s\.)*(?:data\.)?(%s)\.%s%s$`, [identifier, address_index, identifier, identifier, address_index])

# address が、names の順に入れ子にした module の下に在る。どの module の名前の後にも index key を許す。
under_module(address, names) if {
	is_string(address)
	regex.match(concat("", array.concat(["^"], [sprintf(`module\.%s%s\.`, [n, address_index]) | some n in names])), address)
}

# 変更 rc が、names の module の外に在る。address を読めない変更は、外に在るとも言えないので未定義にする。rc.address を呼び手で
# 取り出すと、欄の無い変更では not の式ごと未定義になり、規則が黙る。
outside_module(rc, names) if {
	is_string(rc.address)
	some m in regex.find_all_string_submatch_n(address_shape, rc.address, 1)
	not m[1] in {"module", "data"}
	not under_module(rc.address, names)
}
