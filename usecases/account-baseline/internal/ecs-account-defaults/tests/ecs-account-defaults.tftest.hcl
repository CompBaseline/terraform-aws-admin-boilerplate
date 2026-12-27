mock_provider "aws" {}

variables {
  regions = ["ap-northeast-1", "us-east-1"]
}

run "container_insights_enhanced_per_region" {
  command = plan

  assert {
    condition     = toset(keys(aws_ecs_account_setting_default.container_insights)) == var.regions && alltrue([for k, s in aws_ecs_account_setting_default.container_insights : s.region == k])
    error_message = "ECS のアカウント設定の既定値が、渡したリージョンのそれぞれにちょうど1つ置かれていません。"
  }

  assert {
    condition = jsonencode(output.settings) == jsonencode({
      for r in ["ap-northeast-1", "us-east-1"] : r => { name = "containerInsights", value = "enhanced" }
    })
    error_message = "ECS のアカウント設定の既定値が、containerInsights の enhanced になっていません（account-baseline/ADR-0106 決定1）。"
  }
}

# home が us-east-1 なら、使うリージョンは1つになる（modules/default-regions）。
run "single_region" {
  command = plan

  variables {
    regions = ["us-east-1"]
  }

  assert {
    condition     = keys(aws_ecs_account_setting_default.container_insights) == ["us-east-1"] && aws_ecs_account_setting_default.container_insights["us-east-1"].region == "us-east-1"
    error_message = "リージョンが1つの集合で、そのリージョンにちょうど1つ置かれていません。"
  }
}

run "empty_regions" {
  command = plan

  variables {
    regions = []
  }

  expect_failures = [var.regions]
}
