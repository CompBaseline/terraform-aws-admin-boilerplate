# kics-scan disable=e592a0c5-5bdb-414c-9066-5dba7cdea370
# e592a0c5（IAM Access Analyzer）: KICS はファイルごとに analyzer の宣言を求める。analyzer はアカウント単位の統制で account-baseline が持つ（usecases/account-baseline/README.md）。撤回: KICS がファイルの外の宣言を数えるようになったとき。

# 削除時に Provider は disabled を PUT する（account-baseline/ADR-0106）。削除と置換は PLAN-STATE-* の保護対象。
resource "aws_ecs_account_setting_default" "container_insights" {
  for_each = var.regions

  region = each.key
  name   = "containerInsights"
  value  = "enhanced"
}
