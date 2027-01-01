> このファイルは `account.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# メンバーアカウント 手順書

## 1. 概要

1つのメンバーアカウントを、作成から、CI がその workload root を適用する状態まで進める。アカウントごとに1回行う。この手順書が持つのは順だけである。各段は、手順を持つ節へリンクする。

`<env>` は、このリポジトリが宣言する5つのアカウント `security`・`log-archive`・`dev`・`stg`・`prd` のどれかである。この5つの外のアカウントを足すことは扱わない。

| 実施者 | 担当 |
| --- | --- |
| リポジトリの管理者 | GitHub の environment、secret、デプロイブランチ、Pull Request、昇格 |
| 管理アカウントの profile を持つ人 | environment の secret と、組織の側の確認 |
| そのアカウントの break-glass の role を使う人 | アカウントの中の書き込み: 既定の VPC、代替の連絡先、Slack の認可 |

## 2. 実際の組織では試していないこと

> **重要**: この手順で実際の組織を立ち上げた人はいない。完了条件を満たさない手順が在れば、先へ進まない。分かっている失敗の扱いは5節に在る。ほかは、起きたことを Pull Request に記録し、所有者へ戻す。

手で起動する CI の run は、すべての段の宣言を、この手順書の順に作り、木と、段から段への移りを照らす。 段の木には、Terraform のテストと、mock の plan に対する Policy も掛ける。どの木にどの検査を掛けるかは、[Starting tree](../../.github/workflows/README.md#starting-tree) が持つ。この run は、完成の木で走らせるものである。立ち上げの途中の木では、成功しても何も確かめていない。

CI は、段が人に求める確認がすべて済んだものとして木を作る。その確認も、GitHub の承認と昇格も、AWS の apply・拒否・復旧も見ない。確かめていないと分かっているのは次である。手順の番号は、4節の2つ目の表のものである。

| 手順 | 確かめていないこと | 成り立たないとき |
| --- | --- | --- |
| 4 | state Bucket の鍵を作った後に apply が止まったときの復旧（[3.2](member-bootstrap.md#32-after-promotion-to-admin)） | 復旧の手順が同じ鍵だと確かめられたときだけ進む。ほかは止まる |
| 8 | デプロイブランチの作成が起動する apply の run が、承認待ちで止まるか落ちるか | 待っていれば拒み、落ちていればそのままにする（[3.3](member-bootstrap.md#33-adding-both-roots)）。再実行も削除もしない |
| 10 | 実際の run に対する、最初の昇格の受付 | bootstrap の手順書の[段5 の CI の apply が失敗した](bootstrap.md#stage-5-ci-apply-failed)に従う |
| 12 | 両方の root の lock の解除 | 止まる |
| 13 | 立ち上げを閉じた後に、SCP が `OrganizationAccountAccessRole` を明示の Deny で拒むこと | 止まる。この手順は終わっていない |

管理アカウントで確かめていないものは、[管理アカウントの手順書の 2](admin.md#2-not-tried-in-a-real-organization) が並べる。[ops-ledger の手順書の 3.5](ops-ledger.md#35-what-is-not-confirmed) と [security-tooling の手順書の 4](security-tooling.md#4-what-has-not-been-confirmed) は、それぞれが持つ作業で確かめていないものを並べる。

止まる所を抜けるために、検査を飛ばしたり、保護の設定を下げたりしない。

## 3. アカウントがどこに在るかを調べる

2つを見てから、そのアカウントの Pull Request と昇格で確かめる。表が示すのは見当だけで、証明にはならない。手順の番号は、4 の2つ目の表のものである。

| アカウントの CI の role | アカウントに付いた `deny-bootstrap-role` | 見当 |
| --- | --- | --- |
| 無い | 付いている | 手順2 の前 |
| 無い | 付いていない | 手順2〜4 |
| 在る | 付いていない | 手順5〜13 |
| 在る | 付いている | 手順14 以降 |

CI の role が無いのにアカウントの state Bucket が在るか、role の一部だけが在るなら、始めからやり直さない。先に何が起きたかを調べる。

## 4. 手順

上から順に行う。前の行の完了条件が成り立つまで、次の行を始めない。1つ目の表は、アカウントどうしの間の変更の順である。「立ち上げる」の行では、そのアカウントで2つ目の表を通して行う。

管理アカウントの最初の apply が、5つのアカウントをすべて作る（[3.8](organization-baseline.md#38-create-member-accounts)）。始める前に、そのアカウントが、宣言した OU で `ACTIVE` であることを確かめる。

次のアカウントは、このアカウントの心拍が翌朝に届いた後にだけ始める。そのため、1つのアカウントに少なくとも1日かかる。通知が届かなければ、次のアカウントの失敗にも気づけない。

### アカウントの間の順

| # | 変更 | 始める前 | 完了条件 |
| --- | --- | --- | --- |
| 1 | log-archive を立ち上げる。運用の台帳、GuardDuty の finding の受け、証跡の読み手は、まだ持たない | [管理アカウントの手順書](admin.md)が、その手順11 まで済んでいる | 2つ目の表の最後の行と、`make setup-audit-evidence-vault-check` が 0 で終わること。途絶の alarm が `ALARM` になるまで、1時間かかることがある（[audit-evidence の手順書の 2](audit-evidence.md#2-confirmation-before-the-writers)） |
| 2 | GuardDuty の finding の受けと、管理アカウントの AWS Config を足す: `make setup-audit-tree STEP=config DETECTORS_FILE=<ファイル>`、続けて同じものに `CONFIRMED=1` | `vault-check` と `make setup-audit-evidence-describe-key-check` が 0 で終わり、`ALARM` を一度見た。detector の ID をファイルに写した（[security-tooling の手順書の 3.12](security-tooling.md#312-read-the-guardduty-detector-ids)）。管理アカウントの手順書の[設定の後](admin.md#after-setup-step-12)の1つ目の項が成り立つ。昇格の直前に、detector の ID をもう一度照らす | log-archive、`admin` の順に昇格した。1つ目の後に `vault-check` が 0 で終わる。2つ目の後に `make setup-audit-evidence-writer-check` が 0 で終わる |
| 3 | security を立ち上げる | 最初の plan の前に、Macie の session、信頼されたアクセス、委任管理者を確かめた | 2つ目の表の最後の行と、`writer-check` が 0 で終わることと、[security-tooling の手順書](security-tooling.md)の 3.1・3.2・3.4・3.6〜3.10 が済んでいること。3.5 は行わない。委任管理者をより多くのリージョンで指定していた組織のためのもので、立ち上げを閉じた後にはできない |
| 4 | 証跡の読み手を足す: `make setup-audit-tree STEP=reader`、続けて `CONFIRMED=1` | 行3 が済み、書き出し先を置いた後の finding が、受けの Bucket と保管庫に届いている（[security-tooling の手順書の 3.6](security-tooling.md#36-confirm-the-guardduty-finding-export-destination)）。その finding がまだ無ければ待つ | log-archive へ昇格した。`make setup-audit-evidence-reader-check` と `vault-check` が 0 で終わり、昇格の後に始まった drift の run がずれを示さない |
| 5 | dev・stg・prd を、この順に1つずつ立ち上げる | 行4 が済んでいる | それぞれで、2つ目の表の最後の行と、`writer-check` が 0 で終わること |
| 6 | 運用の台帳を log-archive に置く: `make setup-audit-tree STEP=ledger`、続けて `CONFIRMED=1` | prd の立ち上げが閉じていて、ops-migrate の3つの role が6つのアカウントのすべてに在る（[ops-ledger の手順書の 3.1](ops-ledger.md#31-create-the-record-bucket-in-the-log-archive-workload-root)） | log-archive へ昇格して apply が成功し、`make setup-ops-ledger-stage2-check` が 0 で終わる |
| 7 | ほかの5つの identity root を台帳の鍵の引き当てへ替え、立ち上げを終える: `make setup-audit-tree STEP=ledger-key`、続けて `CONFIRMED=1` | 行6 が済んでいる | admin・security・dev・stg・prd の apply が成功し、`.github/starting-tree.json` が無い |

終了コードが 0 でも、`⚠️` で始まる行が出ることがある。その行も、結果と一緒に Pull Request へ写す。そこに並ぶものは、確かめていない。

行6 と 7 が済むまで、`ops-migrate` はどの env でも動かず、それを知らせて赤くなる検査も無い。起動しない。それより前に、あるアカウントで Terraform の外の操作が要るなら、止まって所有者に返す。

立ち上げが終わった後は、[audit-evidence の手順書](audit-evidence.md#2-confirmation-before-the-writers)の 2 を行わない。書き手の配信が始まった後の確認は、3 である。

### 1つのアカウントの中の順

| # | 段 | 手順 | 完了条件 |
| --- | --- | --- | --- |
| 1 | 書き込めるものを確かめる | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | 所有者のほかに、書き込めるものが無い。人、GitHub App、deploy key を見る |
| 2 | 立ち上げを開く | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | `admin` へ昇格した。stack instance が `CURRENT` で、break-glass の role で入れ、デプロイブランチが無い |
| 3 | env を GitHub に宣言する | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | 線へ merge した。environment・secret・承認者が宣言と合い、同じ名前のブランチの run が残っていない |
| 4 | 立ち上げの構成物を作る | [3.2](member-bootstrap.md#32-after-promotion-to-admin) | `admin` へ昇格し、`creating` を外す Pull Request が変更なしを示して merge されている。`creating` が残ると、管理アカウントの plan が `PLAN-SBW-11` で止まる |
| 5 | 両方の root を持つ木を、手元の branch に作る | [3.3](member-bootstrap.md#33-adding-both-roots) | `make setup-member-tree ENV=<env> STAGE=3 CONFIRMED=1` が成功した。Pull Request はまだ開かない |
| 6 | 最初の plan が読むものを用意する | 下の一覧。Slack の認可だけは、手順5 より前に行う | 一覧のすべてが成り立つ |
| 7 | 両方の root を線へ merge する | [3.3](member-bootstrap.md#33-adding-both-roots) | identity root の plan が、取り込みと、state の鍵の更新1件だけを示し、workload root の plan が、作成と、宣言した取り込みだけを示す |
| 8 | デプロイブランチを作って保護する | [3.3](member-bootstrap.md#33-adding-both-roots) | `make deploy-branch-created-check DEPLOY_ENV=<env>` が 0 で終わり、その後に environment を適用した |
| 9 | 印 `bringing_up` を外す | [3.3](member-bootstrap.md#33-adding-both-roots) | 線へ merge した |
| 10 | 初めて昇格する | [3.4](member-bootstrap.md#34-promoting-and-confirming) | 1つの run の同じ attempt で、`apply-<env>-identity` と `apply-<env>-workload` が成功した |
| 11 | 立ち上げの承認者を外す | [3.4](member-bootstrap.md#34-promoting-and-confirming) | `bringing_up_reviewers` がその env を名指さず、environment を適用した |
| 12 | lock の解除を試す | [3.4](member-bootstrap.md#34-promoting-and-confirming) | 両方の root で試した。メンバーの identity root の plan が変更なしを示し、昇格を待つ identity root の変更が無い |
| 13 | 立ち上げを閉じる | [3.5](member-bootstrap.md#35-closing-the-bootstrap) | `admin` へ昇格し、`OrganizationAccountAccessRole` が SCP の明示の Deny で拒まれる |
| 14 | 後片付けをする | [3.5](member-bootstrap.md#35-closing-the-bootstrap) | 変更なしで `admin` へ昇格し、続けてその env へ昇格した。dev・stg・prd だけ: 引き渡しの parameter を確かめた（[service-handoff](service-handoff.md)） |
| 15 | 残りを確かめる | 下の一覧 | 一覧のすべてが成り立つ |

既定の VPC を消せるのは、手順13 の前だけである。立ち上げを閉じた後は、既定の VPC が残っていても、アカウントを `bootstrapping` へ戻さない。

dev・stg・prd は、この順に1つずつ昇格する。prd への昇格が受け付けられるのは、同じ commit で dev か stg が既に成功しているときだけである（[ADR-0026](../adr/0026-branch-protection-and-required-checks.md) 決定43）。

### 最初の plan の前（手順6）

Pull Request の CI の plan がこれらを読むので、merge の前でなく、Pull Request を開く前に用意する。入口は、手順5 の木で打つ。入口はリージョンを env の root から読み、それより前の木にはその root が無い。

- [ ] どのリージョンにも既定の VPC が残っていない: [account-baseline の手順書の 3.6](account-baseline.md#36-delete-the-default-vpc-once)。そのアカウントの break-glass の role の profile で行う。1つでも残っていれば、workload root の最初の plan が落ちる
- [ ] 代替の連絡先（security）の parameter が在る: [3.2](account-baseline.md#32-place-the-alternate-contact-parameter)
- [ ] AWS Config の作成を止めるものが無い: [3.1](account-baseline.md#31-before-wiring-confirm-that-nothing-blocks-config-creation)
- [ ] anomaly monitor と subscription と予算が無い: [finops の手順書の 3.1](finops.md#31-before-wiring-confirm-there-is-no-anomaly-monitor-subscription-or-budget)。plan はこれを読まない。同じ木が要るので、ここに置く
- [ ] Slack の workspace が認可されていて、Chatbot の service-linked role が在る: メンバーアカウントの立ち上げの手順書の [3.3](member-bootstrap.md#33-adding-both-roots)
- [ ] dev・stg・prd だけ: 発行の environment が保護されている: [image-registry の手順書の 3.0〜3.3](image-registry.md#30-confirm-the-shape-of-the-triggering-sides-oidc-sub)

### 設定の後（手順15）

- [ ] 通知の Topic に購読が在り、翌朝に心拍が届く: [ops-notification の手順書の 3.4](ops-notification.md#34-confirm-after-apply)
- [ ] 次の drift の run がずれを示さない: [3.4](member-bootstrap.md#34-promoting-and-confirming)
- [ ] そのアカウントの手順書が済んでいる

  | アカウント | 手順書 |
  | --- | --- |
  | log-archive | [audit-evidence](audit-evidence.md) |
  | security | [security-tooling](security-tooling.md) の、1つ目の表の行3 が挙げる節 |
  | dev・stg・prd | [image-registry の 3.4](image-registry.md#34-after-the-apply-pass-values-to-the-triggering-side)、[service-handoff](service-handoff.md) |

## 5. 段が失敗したとき

| 場所 | 行き先 |
| --- | --- |
| アカウントは在るが state に無い | [3.8](organization-baseline.md#38-create-member-accounts) の取り込みの手順 |
| 手順4 の後に state の鍵の taint が残る | [3.2](member-bootstrap.md#32-after-promotion-to-admin) の手順4 |
| 取り込みの plan が追加を示す | merge しない。[3.3](member-bootstrap.md#33-adding-both-roots) |
| workload root の plan が `PLAN-LOGS-04` で落ちる | module の呼び出しに `depends_on` が無いかを見る。その先に未適用の変更が在る間、module の中の data は apply の後に読まれ、plan の `prior_state` に入らない |
| security の最初の apply が、組織の trail を作った直後の読み取りで落ちる | [`usecases/security-tooling/README.md`](../../usecases/security-tooling/README.md) の失敗の表 |
| 立ち上げを閉じられない | [3.5](member-bootstrap.md#35-closing-the-bootstrap) |
| 心拍が届かない | [ops-notification の手順書の 3.4](ops-notification.md#34-confirm-after-apply) |
