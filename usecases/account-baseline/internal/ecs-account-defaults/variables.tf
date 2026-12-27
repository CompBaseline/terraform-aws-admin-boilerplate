variable "regions" {
  description = "ECS のアカウント設定の既定値を置くリージョンの集合（使うリージョン）。"
  type        = set(string)
  nullable    = false

  validation {
    condition     = length(var.regions) > 0
    error_message = "regions は空にできません。"
  }
}
