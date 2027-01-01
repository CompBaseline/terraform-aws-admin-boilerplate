> このファイルは `README.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# Architecture Decision Records (audit-evidence)

`audit-evidence` ユースケースにだけ適用される設計判断。repository-wide の ADR は [`docs/adr/`](../../../../docs/adr/README.md) が持ち、配置と番号は [ADR-0001](../../../../docs/adr/0001-adr-process-and-placement.md) に従う。

## 一覧

### 配置

| ID | タイトル | Status |
| --- | --- | --- |
| [0001](0001-log-archive-placement.md) | 組織の証跡の保管庫を log-archive のアカウントに1つ置き、experimental で始める | Accepted |

### 保管の保護

| ID | タイトル | Status |
| --- | --- | --- |
| [0002](0002-object-lock-retention.md) | 証跡の各版を Object Lock の既定の保持でロックし、同じ日数で失効させる | Accepted |
| [0003](0003-archive-bucket-policy.md) | 保管の Bucket Policy は、主体の例外を持たない Deny と、型付きの書き手のサービスと調査用の role 1つへの Allow だけを持つ | Accepted |
| [0004](0004-deviations-replication-mfa-delete-notifications.md) | 保管の Bucket に、リージョン間の複製・MFA delete・event notification を持たせない | Accepted |
| [0005](0005-server-access-logs-to-cloudwatch.md) | 保管の Bucket の S3 サーバーアクセスログを、CloudWatch Logs へ配送する | Accepted |
| [0006](0006-vault-config-changed-only-by-ci-apply.md) | 保管庫の Bucket・鍵・配送・alarm は、log-archive の CI の apply の role の外から変えさせない | Accepted |
| [0007](0007-config-landing-bucket-and-replication.md) | Config の配信と GuardDuty の finding の書き出しは、書き手ごとの受けの Bucket で受け、同じリージョンの複製で保管庫へ運ぶ | Accepted |

### 鍵

| ID | タイトル | Status |
| --- | --- | --- |
| [0008](0008-archive-key-cross-account-services.md) | 証跡の鍵をこのユースケースが持ち、鍵の外のアカウントの trail と Config と GuardDuty に型付きで暗号化を許す | Accepted |

### 監視

| ID | タイトル | Status |
| --- | --- | --- |
| [0009](0009-delivery-stall-alarm.md) | 保管の Bucket への書き込みが1時間途絶えたら、同じアカウントの通知の Topic へ知らせる | Accepted |
