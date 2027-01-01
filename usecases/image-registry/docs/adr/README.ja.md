> このファイルは `README.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# Architecture Decision Records (image-registry)

`image-registry` ユースケースにだけ適用される設計判断。repository-wide の ADR は [`docs/adr/`](../../../../docs/adr/README.md) が持ち、配置と番号は [ADR-0001](../../../../docs/adr/0001-adr-process-and-placement.md) に従う。

## 一覧

### 配置

| ID | タイトル | Status |
| --- | --- | --- |
| [0001](0001-workload-root-in-each-environment-account.md) | 各環境のアカウントの workload root に repository を置き、アカウントを越えて push・pull しない | Accepted |

### 発火側

| ID | タイトル | Status |
| --- | --- | --- |
| [0002](0002-publisher-trust.md) | push の role の信頼条件を、発火側の immutable 形式の environment の sub と ID で限定する | Accepted |
| [0003](0003-publish-permission-vocabulary.md) | push の role の権限を、push とスキャン結果の読み取りの語彙に固定する | Accepted |

### イメージの保護

| ID | タイトル | Status |
| --- | --- | --- |
| [0004](0004-customer-managed-key.md) | repository をアカウントに1本の CMK で暗号化する | Accepted |
| [0005](0005-repository-write-deny.md) | repository policy は Allow を持たず、push の role 以外の書き込みとイメージの削除を拒否する | Accepted |
| [0006](0006-count-based-lifecycle.md) | lifecycle はタグ付きのイメージを件数だけで消し、件数の短縮を取り返しのつかない変更とする | Accepted |

### スキャン

| ID | タイトル | Status |
| --- | --- | --- |
| [0007](0007-registry-scanning-owned-by-account-baseline.md) | registry のスキャンの設定を持たず、repository 単位の scan on push だけを置く | Accepted |
