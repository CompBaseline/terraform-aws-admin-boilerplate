# 委任管理者の指定が使うリージョンごとに有効にした、このアカウントの Macie の session を取り込む（security-tooling/ADR-0403 決定3）。
# session は作れない（CI の role は EnableMacie を持たない）。ID はアカウントの ID で、リージョンは @ の後に書く（AWS Provider の
# Enhanced Region Support）。
locals {
  macie_account_import_ids = { for r in module.security_tooling.macie_regions : r => "${data.aws_caller_identity.current.account_id}@${r}" }
}

import {
  for_each = local.macie_account_import_ids

  to = module.security_tooling.module.macie.aws_macie2_account.this[each.key]
  id = each.value
}
