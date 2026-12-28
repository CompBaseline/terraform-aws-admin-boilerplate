# kics-scan disable=e592a0c5-5bdb-414c-9066-5dba7cdea370
# e592a0c5（IAM Access Analyzer）: KICS はファイルごとに analyzer の宣言を求める。analyzer はアカウント単位の統制で account-baseline が持つ（usecases/account-baseline/README.md）。撤回: KICS がファイルの外の宣言を数えるようになったとき。

# サービスの費用を見分ける tag の key を、組織のコスト配分タグとして有効にする（finops/ADR-0002 決定5・6）。
# Provider は tag_key の変更を置換にせず、前の key を有効なまま残す。削除では Inactive を送る。
resource "aws_ce_cost_allocation_tag" "service" {
  count = var.active ? 1 : 0

  tag_key = "${var.project}:service"
  status  = "Active"

  lifecycle {
    prevent_destroy = true
  }
}
