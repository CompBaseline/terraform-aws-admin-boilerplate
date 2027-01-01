> このファイルは `README.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# Architecture Decision Records (security-tooling)

`security-tooling` ユースケースにだけ適用される設計判断。repository-wide の ADR は [`docs/adr/`](../../../../docs/adr/README.md) が持ち、配置と番号は [ADR-0001](../../../../docs/adr/0001-adr-process-and-placement.md) に従う。

## 一覧

### 配置

| ID | タイトル | Status |
| --- | --- | --- |
| [0001](0001-security-account-delegated-admin.md) | 組織の検知を security のアカウントの委任管理者で持ち、experimental で始める | Accepted |

### 組織の trail と通知

| ID | タイトル | Status |
| --- | --- | --- |
| [0002](0002-organization-trail.md) | 組織の trail を、管理イベントの読み書きを全リージョンで記録し、audit-evidence と CloudWatch Logs へ送る形で置く | Accepted |
| [0003](0003-break-glass-and-root-usage-alarms.md) | break-glass・root・`sts:AssumeRoot` の使用を、組織の trail の Log Group の metric filter と alarm で通知する | Accepted |
| [0004](0004-guardduty-finding-notification.md) | GuardDuty の finding を、provider の region の1リージョンで、`ops-notification` の Topic へ送る | Accepted |
| [0005](0005-guardduty-finding-export.md) | GuardDuty の finding を、使うリージョンの委任管理者の detector から、log-archive の保管庫へ書き出す | Accepted |

### 検知を止める操作の拒否

| ID | タイトル | Status |
| --- | --- | --- |
| [0006](0006-detection-stop-denied-by-scp.md) | 組織の検知を止める操作と隠す操作を、security の CI の apply の role の外に SCP で拒む | Accepted |

### 構成の評価と集約

| ID | タイトル | Status |
| --- | --- | --- |
| [0007](0007-no-organization-config-rules.md) | AWS Config の組織のルールと conformance pack を配らない | Accepted |
| [0008](0008-organization-config-aggregator.md) | AWS Config の組織の aggregator を、provider の region に1つ置き、すべてのリージョンを集める | Accepted |
| [0009](0009-organization-access-analyzer.md) | IAM Access Analyzer の組織の外部アクセスの analyzer を、委任管理者の security の、使うリージョンに1つずつ置く | Accepted |

### 検知の有効化

| ID | タイトル | Status |
| --- | --- | --- |
| [0010](0010-inspector-scan-types-by-organizations-policy.md) | Inspector の scan type の有効・無効を Organizations の policy で配り、scan の設定と finding を委任管理者に残す | Accepted |
| [0011](0011-guardduty-enablement-by-organization-policy.md) | GuardDuty と保護プランを、Organizations の GuardDuty policy で組織のすべてのアカウントの使うリージョンに有効にする | Accepted |
| [0012](0012-macie-organization-configuration.md) | Macie を、使うリージョンの委任管理者の組織の設定で新しいアカウントに有効にし、security の session を取り込んで持ち、既に在るメンバーは所有者の入口で1回足す | Accepted |
| [0013](0013-security-hub-cspm-not-managed.md) | Security Hub CSPM の標準と組織の構成を Terraform で持たず、委任管理者の指定だけを持つ | Accepted |

### 証跡の読み取り

| ID | タイトル | Status |
| --- | --- | --- |
| [0014](0014-audit-evidence-reader-role.md) | 証跡の保管庫を、security のアカウントの調査用の role 1つから、読み取りだけで読む | Accepted |
