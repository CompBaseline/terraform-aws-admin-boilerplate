# mock の provider は、override の無い資源の import を失敗させる。override を置かずに plan し、import が1つも働かないことを見る。
variables {
  import_bootstrap = false
}

mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "111111111111" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-northeast-1" }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
  mock_data "aws_organizations_organization" {
    defaults = { master_account_id = "999999999999", id = "o-abcdefghij" }
  }
  mock_data "aws_ssm_parameter" {
    defaults = { insecure_value = "{\"log-archive\":\"333333333333\",\"security\":\"111111111111\"}" }
  }
  mock_data "aws_kms_alias" {
    defaults = { target_key_id = "1234abcd-12ab-34cd-56ef-1234567890ab" }
  }
  # 段2 の記録の鍵の読み（deployment-identity の postcondition）を通すため、log-archive のアカウントの有効な鍵にする。
  mock_data "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:ap-northeast-1:333333333333:key/abcdef01-2345-6789-abcd-ef0123456789", aws_account_id = "333333333333", enabled = true, key_state = "Enabled" }
  }
  # attachment の policy_arn は ARN の形を検証するので、mock の policy の ARN を ARN の形にする。
  mock_resource "aws_iam_policy" {
    defaults = { arn = "arn:aws:iam::111111111111:policy/mock" }
  }
}

run "imports_off" {
  command = plan
}
