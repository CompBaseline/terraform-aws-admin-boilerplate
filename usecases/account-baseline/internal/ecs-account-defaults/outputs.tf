output "settings" {
  description = "リージョンごとの ECS のアカウント設定の既定値（名前と値）。usecase の Contract Test が、置くリージョンと値を確かめるのに使う。"
  value       = { for k, s in aws_ecs_account_setting_default.container_insights : k => { name = s.name, value = s.value } }
}
