> このファイルは `README.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# Architecture Decision Records (dns-zone)

`dns-zone` ユースケースにだけ適用される設計判断。repository-wide の ADR は [`docs/adr/`](../../../../docs/adr/README.md) が持ち、配置と番号は [ADR-0001](../../../../docs/adr/0001-adr-process-and-placement.md) に従う。

## 一覧

### 配置

| ID | タイトル | Status |
| --- | --- | --- |
| [0001](0001-one-zone-per-environment-account.md) | 各環境のアカウントに公開の zone を1つ置き、prd を apex とする | Accepted |

### 委任と record

| ID | タイトル | Status |
| --- | --- | --- |
| [0002](0002-delegation-values-passed-by-input.md) | 委任の NS と DS の値を入力で受け、prd の apply だけが書く | Accepted |
| [0003](0003-records-written-by-target-owner.md) | record を、指す先を持つユースケースが書く | Accepted |

### zone の保護

| ID | タイトル | Status |
| --- | --- | --- |
| [0004](0004-zone-replacement-and-deletion-stopped.md) | zone の置換と削除を止め、force_destroy と accelerated recovery を false に固定する | Accepted |

### us-east-1 の観測と署名

| ID | タイトル | Status |
| --- | --- | --- |
| [0005](0005-query-logging-in-us-east-1.md) | 公開 DNS のクエリログを us-east-1 の、このユースケースの鍵で暗号化した Log Group へ送る | Accepted |
| [0006](0006-dnssec-with-own-key.md) | DNSSEC をこのユースケースの非対称の鍵で有効にし、2つの alarm を置く | Accepted |
| [0007](0007-us-east-1-by-region-argument.md) | us-east-1 の資源を、provider の alias ではなく resource の region 引数で置く | Accepted |
