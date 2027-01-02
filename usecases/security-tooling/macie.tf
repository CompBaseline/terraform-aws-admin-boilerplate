# Amazon Macie（security-tooling/ADR-0012）。委任管理者の指定と同じ、使うリージョンに置く（repository-wide/ADR-0013 決定1）。
module "macie" {
  source = "./internal/macie"

  regions = module.default_regions.used_by_partition[data.aws_partition.current.partition]
}
