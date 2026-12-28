output "tag" {
  description = "有効にする key と状態の宣言。有効にしないときは null。usecase の Contract Test が、公開入力の届き先を確かめるのに使う。"
  value       = one([for t in aws_ce_cost_allocation_tag.service : { key = t.tag_key, status = t.status }])
}
