# bootstrap の段4 の実行者（path の無い一時 IAM user）の宣言 bootstrap_executor_user_name（state-backend/ADR-0104 決定7、
# organization-baseline/ADR-0102 決定3）。state の Bucket Policy の例外（PLAN-SBW-13）と EC2 の report の鍵の管理の文
# （PLAN-KMS-17）が、同じ1つの宣言を読む。
package plan.lib

# 実行者が在りうるのは、管理アカウントの identity root だけ。
bootstrap_executor_root := "admin-identity"

bootstrap_executor_raw := object.get(data.policy_plan, "bootstrap_executor_user_name", "")

bootstrap_executor_well_formed if bootstrap_executor_raw == null

bootstrap_executor_well_formed if {
	is_string(bootstrap_executor_raw)
	regex.match(`^[A-Za-z0-9+=,.@_-]{1,64}$`, bootstrap_executor_raw)
}

bootstrap_executor_shape_errors contains msg if {
	not bootstrap_executor_well_formed
	msg := "data.policy_plan.bootstrap_executor_user_name が宣言に無いか、null でも path の無い IAM user の名前（英数字と +=,.@_- の64文字まで）でもありません"
}

# 宣言した名前。その root の plan だけの入力でしか決まらないので、ほかの入力では、実行者を名指す文は例外にならない。
bootstrap_executor_user_name := bootstrap_executor_raw if {
	bootstrap_executor_well_formed
	is_string(bootstrap_executor_raw)
	count(input) == 1
	input_roots == {bootstrap_executor_root}
}
