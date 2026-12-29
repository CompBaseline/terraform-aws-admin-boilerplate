> このファイルは `account.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# メンバーアカウント 手順書

## 1. 概要

1つのメンバーアカウントを、作成から、CI がその workload root を適用する状態まで進める。アカウントごとに1回行う。この手順書が持つのは順だけである。各段は、手順を持つ節へリンクする。

`<env>` は、このリポジトリが宣言する5つのアカウント `security`・`log-archive`・`dev`・`stg`・`prd` のどれかである。この5つの外のアカウントを足すことは扱わない。

| 実施者 | 担当 |
| --- | --- |
| リポジトリの管理者 | GitHub の environment、secret、デプロイブランチ、Pull Request、昇格 |
| 管理アカウントの profile を持つ人 | 手順1〜3 と、組織の側の確認 |
| そのアカウントの break-glass の role を使う人 | アカウントの中の書き込み: 既定の VPC、代替の連絡先、Slack の認可 |

## 2. 既知の制限: 新しい組織

> **重要**: いまは、手順書どおりに進めても新しい組織を立ち上げられず、その道ではどのメンバーアカウントにも届かない。

管理アカウントについては、[管理アカウントの手順書](admin.md#2-known-limitation-a-new-organization)が述べる。メンバーアカウントは、次の理由で止まる。

- アカウントどうしが互いに依存する。ほかの workload root は log-archive の鍵を読み、log-archive はほかのアカウントの role を名指す
- log-archive の最初の plan が落ちる。`env/log-archive/main.tf` は、既に在る security のアカウントの GuardDuty の detector の ID を持つ。加えて、GuardDuty の finding を受ける Bucket の policy は、同じ apply が作る鍵の ARN を要るので、`PLAN-AUDIT-07` が読めない
- [audit-evidence の手順書の 2](audit-evidence.md#2-confirmation-before-the-writers) の確認は、どのアカウントが配信を始めるより前に通る必要があるが、宣言は保管庫と配信を一度に有効にする
- security の最初の apply が、組織の trail を作った直後の読み取りで落ち、trail を taint で残す。回復は [`usecases/security-tooling/README.md`](../../usecases/security-tooling/README.md) の失敗の表が持つ
- [メンバーアカウントの立ち上げの手順書の 3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) の手順2 と 3 では、デプロイブランチを作れない。入口が作るのは `bringing_up_reviewers` が名指す env のブランチだけで、先にその承認者と両方の root を要る
- 4 の手順2 の Pull Request が通らない。CI の plan はメンバーアカウントを読むが、その前に、そのアカウントの `bootstrapping` を `admin` で apply しておく必要があり、手順書は2つの昇格を分けていない。加えて `root-check` は、管理アカウントの identity root が `state-backend` と `deployment-identity` を1回ずつ呼ぶことを求め（`RT402`）、メンバーの module は2回目の呼び出しになる
- アカウント自身の root への取り込みが足りない。`env/<env>/identity/imports.tf` は、いまの組織が取り込んだものの一覧で、module がいま作る資源のうち、ops-migrate の3つの role などを欠く。手順4 は追加を1つも許さない
- アカウントの最初の昇格には、そのデプロイブランチに両方の root が既に在る必要がある（[ADR-0603](../adr/0603-branch-protection-and-required-checks.md) 決定46）。手順4〜7 は、identity root を昇格した後に workload root を足す

これらを解く順は、まだ決まっていない。

これは、コードと宣言を読んだ結果である。実際の組織では試していない。

## 3. アカウントがどこに在るかを調べる

2つを見てから、そのアカウントの Pull Request と昇格で確かめる。表が示すのは見当だけで、証明にはならない。

| アカウントの CI の role | アカウントに付いた `deny-bootstrap-role` | 見当 |
| --- | --- | --- |
| 無い | 付いている | 手順2 の前 |
| 無い | 付いていない | 手順2。昇格の途中 |
| 在る | 付いていない | 手順3〜5 |
| 在る | 付いている | 手順6 以降 |

CI の role が無いのにアカウントの state Bucket が在るか、role の一部だけが在るなら、始めからやり直さない。先に何が起きたかを調べる。

## 4. 手順

上から順に行う。前の段の完了条件が成り立つまで、次の段を始めない。

| # | 段 | 手順 | 完了条件 |
| --- | --- | --- | --- |
| 1 | アカウントを作る | [3.8](organization-baseline.md#38-create-member-accounts) | アカウントが、宣言した OU で `ACTIVE` である。管理アカウントの最初の apply が5つとも作る |
| 2 | 立ち上げを開く | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | `make repo-settings-drift` が承認者数の例外のほかに差を示さず、Pull Request が `admin` へ昇格されている |
| 3 | 作成を確かめる | [3.2](member-bootstrap.md#32-after-promotion-to-admin) | stack instance が `CURRENT` で、`creating` を外す Pull Request が変更なしを示して merge されている。`creating` が残ると、管理アカウントの plan が `PLAN-SBW-11` で止まる |
| 4 | アカウント自身の root へ取り込む | [3.3](member-bootstrap.md#33-importing-into-the-member-accounts-identity-root) | 次の plan が変更なしを示し、lock の解除を試し、既定の VPC が残っていない |
| 5 | 立ち上げを閉じる | [3.4](member-bootstrap.md#34-closing-the-bootstrap) | 片付けの Pull Request が昇格され、`OrganizationAccountAccessRole` が拒まれる |
| 6 | workload root が読むものを用意する | 下の一覧 | 一覧のすべてが成り立つ |
| 7 | workload root を昇格する | [3.5](member-bootstrap.md#35-the-workload-root-path) | `apply-<env>-identity` と `apply-<env>-workload` が成功した |
| 8 | 残りを確かめる | 下の一覧 | 一覧のすべてが成り立つ |

既定の VPC を消せるのは、手順5 の前だけである。立ち上げを閉じた後は、既定の VPC が残っていても、アカウントを `bootstrapping` へ戻さない。

dev・stg・prd は、この順に1つずつ昇格する。prd への昇格が受け付けられるのは、同じ commit で dev か stg が既に成功しているときだけである（[ADR-0603](../adr/0603-branch-protection-and-required-checks.md) 決定43）。

### workload root の Pull Request の前（手順6）

workload root は、これらを plan の間に読む。merge の前でなく、Pull Request を開く前に用意する。

- [ ] 代替の連絡先（security）の parameter が在る: [account-baseline の手順書の 3.2](account-baseline.md#32-place-the-alternate-contact-parameter)
- [ ] AWS Config の作成を止めるものが無い: [3.1](account-baseline.md#31-before-wiring-confirm-that-nothing-blocks-config-creation)
- [ ] Slack の workspace が認可されている: [3.5](member-bootstrap.md#35-the-workload-root-path) の手順1 と 2
- [ ] dev・stg・prd だけ: 発行の environment が保護されている: [image-registry の手順書の 3.0〜3.3](image-registry.md#30-confirm-the-shape-of-the-triggering-sides-oidc-sub)

`make setup-finops-preflight-check` は、ここでは成功しない。この検査は通知の Topic でアカウントを見分けるが、その Topic と finops は同じ最初の apply が作る。

### 設定の後（手順8）

- [ ] 通知の Topic に購読が在り、翌朝に心拍が届く: [ops-notification の手順書の 3.4](ops-notification.md#34-confirm-after-apply)
- [ ] workload root で lock の解除を試し、次の drift の run がずれを示さない: [3.5](member-bootstrap.md#35-the-workload-root-path) の手順10 と 11
- [ ] そのアカウントの手順書が済んでいる

  | アカウント | 手順書 |
  | --- | --- |
  | log-archive | [audit-evidence](audit-evidence.md)、[ops-ledger](ops-ledger.md) |
  | security | [security-tooling](security-tooling.md) |
  | dev・stg・prd | [image-registry の 3.4](image-registry.md#34-after-the-apply-pass-values-to-the-triggering-side)、[service-handoff](service-handoff.md) |

## 5. 段が失敗したとき

| 場所 | 行き先 |
| --- | --- |
| アカウントは在るが state に無い | [3.8](organization-baseline.md#38-create-member-accounts) の取り込みの手順 |
| 手順2 の後に state の鍵の taint が残る | [3.2](member-bootstrap.md#32-after-promotion-to-admin) の手順4 |
| 取り込みの plan が追加を示す | merge しない。[3.3](member-bootstrap.md#33-importing-into-the-member-accounts-identity-root) |
| 立ち上げを閉じられない | [3.4](member-bootstrap.md#34-closing-the-bootstrap) |
| 心拍が届かない | [ops-notification の手順書の 3.4](ops-notification.md#34-confirm-after-apply) |
