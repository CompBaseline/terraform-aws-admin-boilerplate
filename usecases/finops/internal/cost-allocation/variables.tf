variable "project" {
  description = "tag の key の前半（`<project>:service`）。"
  type        = string
  nullable    = false

  validation {
    condition     = can(regex("^[a-z0-9]+$", var.project))
    error_message = "project は英小文字と数字だけにしてください。"
  }
}

variable "active" {
  description = "key をコスト配分タグとして有効にするか。false は、ここでは管理しないことを表す（finops/ADR-0002 決定6）。"
  type        = bool
  nullable    = false
}
