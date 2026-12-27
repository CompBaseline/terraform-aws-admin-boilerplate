mock_provider "aws" {}

variables {
  project = "acme"
  active  = true
}

run "activates_the_service_key" {
  command = plan

  assert {
    condition     = length(aws_ce_cost_allocation_tag.service) == 1 && aws_ce_cost_allocation_tag.service[0].tag_key == "acme:service" && aws_ce_cost_allocation_tag.service[0].status == "Active"
    error_message = "コスト配分タグの key が <project>:service でないか、状態が Active ではありません。"
  }

  assert {
    condition     = output.tag == { key = "acme:service", status = "Active" }
    error_message = "tag の出力が、有効にする key と状態になっていません。"
  }
}

run "creates_nothing_while_inactive" {
  command = plan

  variables {
    active = false
  }

  assert {
    condition     = length(aws_ce_cost_allocation_tag.service) == 0 && output.tag == null
    error_message = "active が false なのに、コスト配分タグを作っています。"
  }
}

run "rejects_project_with_separator" {
  command = plan

  variables {
    project = "acme:x"
  }

  expect_failures = [var.project]
}

run "rejects_project_empty" {
  command = plan

  variables {
    project = ""
  }

  expect_failures = [var.project]
}
