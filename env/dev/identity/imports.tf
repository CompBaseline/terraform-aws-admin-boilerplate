# 管理アカウントの identity root が立ち上げで作った構成物を取り込む（repository-wide/ADR-0604 決定6）。ID は設定と data source から組む。
variable "import_bootstrap" {
  description = "立ち上げで作った構成物を取り込むか。true にするのは、管理アカウントの identity root がこの env の一時の module を持つ間だけで、conftest/hcl/root の RT403 が値を見る"
  type        = bool
  default     = false
  nullable    = false
}

locals {
  name_prefix = "${local.project}-${local.env}"
  iam_arn     = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}"
  bucket_names = {
    s3          = module.state_backend.bucket_name
    plan_output = module.state_backend.plan_output_bucket_name
    # apply の出力の Bucket は plan の出力と同じ internal の module が、名前の tfplan を tfapply に替えて組む。名前の output は無い。
    apply_output = replace(module.state_backend.plan_output_bucket_name, "-tfplan-", "-tfapply-")
  }
  role_names = {
    plan            = "${local.name_prefix}-ci-plan"
    apply           = "${local.name_prefix}-ci-apply"
    apply_identity  = "${local.name_prefix}-ci-apply-identity"
    unlock_identity = "${local.name_prefix}-ci-unlock-identity"
    unlock          = "${local.name_prefix}-ci-unlock"
    ops_plan        = "${local.name_prefix}-ci-ops-plan"
    ops_apply       = "${local.name_prefix}-ci-ops-apply"
    ops_verify      = "${local.name_prefix}-ci-ops-verify"
  }
  ci_role_names = { for k, n in local.role_names : k => n if k != "apply_identity" }
  policy_arns = {
    manage          = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-identity-manage"
    workload        = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-workload"
    workload_read   = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-workload-read"
    workload_2      = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-workload-2"
    workload_read_2 = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-workload-read-2"
    workload_3      = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-workload-3"
    # repository の論理名が在るときだけ在る（deployment-identity/ADR-0201 決定13）。
    image_registry      = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-image-registry"
    image_registry_read = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-image-registry-read"
    manage_2            = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-identity-manage-2"
    boundary_read       = "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-identity-boundary-read"
  }
  image_registry_policies = length(local.image_registry_repositories) > 0
  # 頁は論理名8件ごとに1枚（deployment-identity/ADR-0201 決定17）。
  image_registry_role_policy_arns = { for i, n in ["roles", "roles-2", "roles-3"] : n => "${local.iam_arn}:policy/${local.name_prefix}-ci-apply-image-registry-${n}" if i * 8 < length(local.image_registry_repositories) }
  # サービス基盤のリポジトリの push の role 専用の boundary（image-registry）は、払い出しの資源なので取り込まない。
  boundary_policy_arns = { for k in concat(["ops-notification"], [for n in local.image_registry_repositories : "image-registry-${n}"]) : k => "${local.iam_arn}:policy/${local.name_prefix}-ci-boundary-${k}" }
  attachments = {
    manage                   = "${local.role_names.apply_identity}/${local.policy_arns.manage}"
    workload                 = "${local.role_names.apply}/${local.policy_arns.workload}"
    workload_read            = "${local.role_names.apply}/${local.policy_arns.workload_read}"
    workload_2               = "${local.role_names.apply}/${local.policy_arns.workload_2}"
    workload_read_2          = "${local.role_names.apply}/${local.policy_arns.workload_read_2}"
    workload_3               = "${local.role_names.apply}/${local.policy_arns.workload_3}"
    plan_workload_read       = "${local.role_names.plan}/${local.policy_arns.workload_read}"
    plan_workload_read_2     = "${local.role_names.plan}/${local.policy_arns.workload_read_2}"
    image_registry           = "${local.role_names.apply}/${local.policy_arns.image_registry}"
    image_registry_read      = "${local.role_names.apply}/${local.policy_arns.image_registry_read}"
    plan_image_registry_read = "${local.role_names.plan}/${local.policy_arns.image_registry_read}"
    manage_2                 = "${local.role_names.apply_identity}/${local.policy_arns.manage_2}"
    boundary_read            = "${local.role_names.apply_identity}/${local.policy_arns.boundary_read}"
    plan_boundary_read       = "${local.role_names.plan}/${local.policy_arns.boundary_read}"
  }
  # count の index は数なので、ARN を key に、index を値に持つ。aws のほかの partition では role を作らない。
  chatbot_slr = data.aws_partition.current.partition == "aws" ? { "${local.iam_arn}:role/aws-service-role/management.chatbot.amazonaws.com/AWSServiceRoleForAWSChatbot" = 0 } : {}
}

# 鍵の ID は作るまで決まらない。module の state_key_arn は取り込み先の属性から来るので、import の id に使うと循環する。
data "aws_kms_alias" "state" {
  name = module.state_backend.state_key_alias_name
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket.this
  id       = local.bucket_names.s3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket_public_access_block.this
  id       = local.bucket_names.s3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket_ownership_controls.this
  id       = local.bucket_names.s3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket_versioning.this
  id       = local.bucket_names.s3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket_lifecycle_configuration.this
  id       = local.bucket_names.s3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket_server_side_encryption_configuration.this
  id       = local.bucket_names.s3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.s3.aws_s3_bucket_policy.this
  id       = local.bucket_names.s3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.plan_output.aws_s3_bucket.this
  id       = local.bucket_names.plan_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.plan_output.aws_s3_bucket_public_access_block.this
  id       = local.bucket_names.plan_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.plan_output.aws_s3_bucket_ownership_controls.this
  id       = local.bucket_names.plan_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.plan_output.aws_s3_bucket_versioning.this
  id       = local.bucket_names.plan_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.plan_output.aws_s3_bucket_lifecycle_configuration.this
  id       = local.bucket_names.plan_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.plan_output.aws_s3_bucket_server_side_encryption_configuration.this
  id       = local.bucket_names.plan_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.plan_output.aws_s3_bucket_policy.this
  id       = local.bucket_names.plan_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.apply_output.aws_s3_bucket.this
  id       = local.bucket_names.apply_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.apply_output.aws_s3_bucket_public_access_block.this
  id       = local.bucket_names.apply_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.apply_output.aws_s3_bucket_ownership_controls.this
  id       = local.bucket_names.apply_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.apply_output.aws_s3_bucket_versioning.this
  id       = local.bucket_names.apply_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.apply_output.aws_s3_bucket_lifecycle_configuration.this
  id       = local.bucket_names.apply_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.apply_output.aws_s3_bucket_server_side_encryption_configuration.this
  id       = local.bucket_names.apply_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.apply_output.aws_s3_bucket_policy.this
  id       = local.bucket_names.apply_output
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.kms.aws_kms_key.this
  id       = data.aws_kms_alias.state.target_key_id
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.kms.aws_kms_alias.this
  id       = module.state_backend.state_key_alias_name
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.state_backend.module.kms.aws_kms_key_policy.this
  id       = data.aws_kms_alias.state.target_key_id
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_openid_connect_provider.github
  id       = "${local.iam_arn}:oidc-provider/token.actions.githubusercontent.com"
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role.apply_identity
  id       = local.role_names.apply_identity
}

import {
  for_each = { for k, v in local.ci_role_names : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_role.this[each.key]
  id       = each.value
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy.apply_identity
  id       = "${local.role_names.apply_identity}:apply_identity"
}

import {
  for_each = { for k, v in local.ci_role_names : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy.this[each.key]
  id       = "${each.value}:${each.key}"
}

import {
  for_each = { for k, v in local.role_names : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policies_exclusive.this[each.key]
  id       = each.value
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.manage
  id       = local.policy_arns.manage
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.workload
  id       = local.policy_arns.workload
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.workload_read
  id       = local.policy_arns.workload_read
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.workload_2
  id       = local.policy_arns.workload_2
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.workload_read_2
  id       = local.policy_arns.workload_read_2
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.workload_3
  id       = local.policy_arns.workload_3
}

import {
  for_each = { for k, v in local.boundary_policy_arns : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.boundary[each.key]
  id       = each.value
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.manage
  id       = local.attachments.manage
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.workload
  id       = local.attachments.workload
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.workload_read
  id       = local.attachments.workload_read
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.workload_2
  id       = local.attachments.workload_2
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.workload_read_2
  id       = local.attachments.workload_read_2
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.workload_3
  id       = local.attachments.workload_3
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.plan_workload_read
  id       = local.attachments.plan_workload_read
}

import {
  for_each = var.import_bootstrap ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.plan_workload_read_2
  id       = local.attachments.plan_workload_read_2
}

import {
  for_each = { for k, v in local.role_names : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachments_exclusive.this[each.key]
  id       = each.value
}

import {
  for_each = { for k, v in local.chatbot_slr : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.service_linked_roles.aws_iam_service_linked_role.chatbot[each.value]
  id       = each.key
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.image_registry[0]
  id       = local.policy_arns.image_registry
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.image_registry_read[0]
  id       = local.policy_arns.image_registry_read
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.manage_2[0]
  id       = local.policy_arns.manage_2
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.boundary_read[0]
  id       = local.policy_arns.boundary_read
}

import {
  for_each = { for k, v in local.image_registry_role_policy_arns : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_policy.image_registry_roles[each.key]
  id       = each.value
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.image_registry[0]
  id       = local.attachments.image_registry
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.image_registry_read[0]
  id       = local.attachments.image_registry_read
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.plan_image_registry_read[0]
  id       = local.attachments.plan_image_registry_read
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.manage_2[0]
  id       = local.attachments.manage_2
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.boundary_read[0]
  id       = local.attachments.boundary_read
}

import {
  for_each = var.import_bootstrap && local.image_registry_policies ? toset(["this"]) : toset([])
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.plan_boundary_read[0]
  id       = local.attachments.plan_boundary_read
}

import {
  for_each = { for k, v in local.image_registry_role_policy_arns : k => v if var.import_bootstrap }
  to       = module.deployment_identity.module.github_oidc.aws_iam_role_policy_attachment.image_registry_roles[each.key]
  id       = "${local.role_names.apply}/${each.value}"
}
