# finops に渡す Topic は、provider の region の topic_arn である。us-east-1 の Topic は budgets と costalerts の
# 発行を許さない（ops-notification/ADR-0101 決定1）。取り違えれば、ARN でない us_east_1_topic_arn が finops の検査で落ちる。
mock_provider "aws" {
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-northeast-1" }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
}

override_module {
  target = module.ops_notification
  outputs = {
    topic_arn           = "arn:aws:sns:ap-northeast-1:123456789012:tabp-admin-ops-notification"
    us_east_1_topic_arn = "not-an-arn"
  }
}

# account-baseline の配線は account_baseline_wiring.tftest.hcl が見る。
override_data {
  target = data.aws_ssm_parameter.account_ids
  values = { insecure_value = "{\"log-archive\":\"210987654321\"}" }
}

override_data {
  target = data.aws_ssm_parameter.security_contact
  values = { value = "{}" }
}

override_module {
  target = module.account_baseline
}

run "finops_receives_the_provider_region_topic" {
  command = plan
}

# 2つの root の service_cost_tag_active の組は conftest/hcl/root の RT501 が見る。その宣言が在り、この env を管理アカウントとすること
# （Rego のテストは実際の宣言を読まない）。
run "service_cost_tag_inputs_are_declared" {
  command = plan

  assert {
    condition = (
      jsondecode(file("../../conftest/hcl/root/decl.json")).root_decl.management_env == local.env &&
      jsondecode(file("../../conftest/hcl/root/decl.json")).root_decl.cost_allocation_tag == { input = "service_cost_tag_active", permission = "deployment-identity", resource = "finops" }
    )
    error_message = "conftest/hcl/root/decl.json の cost_allocation_tag が、deployment-identity と finops の service_cost_tag_active を名指していないか、management_env がこの env ではありません。"
  }
}
