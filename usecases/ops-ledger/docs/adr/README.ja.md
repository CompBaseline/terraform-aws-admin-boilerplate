> このファイルは `README.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# Architecture Decision Records (ops-ledger)

`ops-ledger` ユースケースにだけ適用される設計判断。repository-wide の ADR は [`docs/adr/`](../../../../docs/adr/README.md) が持ち、配置と番号は [ADR-0001](../../../../docs/adr/0001-adr-process-and-placement.md) に従う。

## 一覧

### 配置

| ID | タイトル | Status |
| --- | --- | --- |
| [0001](0001-log-archive-placement.md) | 記録の Bucket を log-archive のアカウントに経路ごとに1つずつ置く | Accepted |

### 保管の保護

| ID | タイトル | Status |
| --- | --- | --- |
| [0002](0002-object-lock-retention.md) | 記録の各版を Object Lock の既定の保持でロックし、現在の版を失効させない | Accepted |
| [0003](0003-ledger-bucket-policy.md) | Bucket Policy は、主体の例外を持たない Deny と、env ごとの書き手と読み手への Allow だけを持つ | Accepted |
| [0004](0004-server-access-logs-to-cloudwatch.md) | 記録の Bucket の S3 サーバーアクセスログを、CloudWatch Logs へ配送する | Accepted |
| [0005](0005-deviations-replication-mfa-delete-notifications.md) | 記録の Bucket に、リージョン間の複製・MFA delete・event notification を持たせない | Accepted |
| [0006](0006-ledger-config-changed-only-by-ci-apply.md) | 記録の Bucket・鍵・配送は、log-archive の CI の apply の role の外から変えさせない | Accepted |

### 鍵

| ID | タイトル | Status |
| --- | --- | --- |
| [0007](0007-ledger-key.md) | 記録の鍵をこのユースケースが持ち、plan の書き手にデータ鍵の生成だけを、apply の書き手に生成と復号を、読み手に復号だけを許す | Accepted |
