> このファイルは `admin.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# 管理アカウント 手順書

## 1. 概要

管理アカウントを、空の AWS アカウントから、CI がすべての変更を適用する状態まで進める。組織ごとに1回行う。この手順書が持つのは順だけである。各段は、手順を持つ節へリンクする。

| 実施者 | 担当 |
| --- | --- |
| root の持ち主 | 手順1 と 9 |
| 一時 IAM user | 手順1〜7 の AWS の側の作業 |
| リポジトリの管理者 | GitHub の environment、secret、デプロイブランチ、Pull Request、昇格 |
| break-glass の role を使う人 | 手順10 の書き込み。一時 IAM user を消してから、`organization_admin` の最初の割当ができるまでの間 |

メンバーアカウントを立ち上げるには、手順10 の後に[メンバーアカウントの手順書](account.md)へ進む。その手順は、管理アカウントの Identity Center の profile と break-glass の role を使う。

## 2. 既知の制限: 新しい組織

> **重要**: いまは、手順書どおりに進めても新しい組織を立ち上げられない。作業は下の段で止まり、そこを抜ける方法は手順書に無い。この節が無くなるまで、新しい組織で始めない。

| 段 | 止まる所 | 理由 |
| --- | --- | --- |
| 4 の前 | デプロイブランチ `admin` の作成 | `make setup-repo` は、デプロイブランチが1つも無いうちに ruleset を適用する。デプロイブランチの ruleset は、作成時にも検査を求める（[ADR-0603](../adr/0603-branch-protection-and-required-checks.md) 決定35）。GitHub は作成を拒む見込みである |
| 4 | 手元の apply の前（[段4](bootstrap.md#plan-and-approval) の手順5） | plan 以外の required の検査が、すべて成功している必要がある。`promotion-compat` は6つのデプロイブランチすべての先頭を読むが、この時点で在るのは `admin` だけである（[ADR-0603](../adr/0603-branch-protection-and-required-checks.md) 決定50）。`env/admin/identity` のテストは Identity Center が有効であることを期待するが、段2 はそれを無効にする |
| 5 | Slack の認可 | [ops-notification の手順書の 3.2](ops-notification.md#32-authorize-the-slack-workspace-for-chatbot) は `organization_admin` を求めるが、それは手順10 まで無い |
| 5 | 段4 の Pull Request の merge | CI の plan が、2つの理由で落ちる。state Bucket の policy が一時 IAM user を名指し、`PLAN-SBW-01`・`02`・`04`・`05`・`07` がそれを許さない。workload root は、log-archive のアカウントの鍵を読む。その鍵を作るのは log-archive の workload root で、始めるのは手順10 の後なので、2つは互いを待つ。手順5 の一覧では解けない |
| 6 | `admin` への最初の昇格 | 昇格が受け付けられるのは、`admin` の前の apply が成功したか、所有者が回復を承認したときだけである。`admin` を作って始まった apply は、secret がまだ無いので失敗する。回復の承認は、失敗の後にコードの直しを運ぶ昇格のためのもので、最初の昇格がそれに当たるかは決まっていない（[ADR-0603](../adr/0603-branch-protection-and-required-checks.md) 決定40・41） |

順が食い違う所も1つ在る。[organization-baseline の手順書の 3.4](organization-baseline.md#34-set-up-break-glass-credentials) は、メンバーアカウントを作る前に break-glass の資格情報を求めるが、手順4 の apply は両方を作る。

この一覧は、コードと宣言を読んで作った。実際の組織では試しておらず、ほかにも止まる所が続くかもしれない。止まる所を抜けるために、検査を飛ばしたり、保護の設定を下げたりしない。止まる所より後の段は、意図した順を示すもので、通ったことのある道ではない。

## 3. 手順

上から順に行う。前の段の完了条件が成り立つまで、次の段を始めない。

| # | 段 | 手順 | 完了条件 |
| --- | --- | --- | --- |
| 1 | アカウントを準備する | [アカウントの準備](bootstrap.md#account-preparation) | `make setup-bootstrap-check-account` が `NG 0 件` を出し、目で見る3つの確認が成り立つ。Cost Explorer を待つ間に手順2 へ進んでよい |
| 2 | メンバーアカウントのメールを置く | [2-5](bootstrap.md#2-5-place-the-member-account-emails) | `make setup-organization-baseline-member-emails-check` が `❌` を出さずに終了コード 0 で終わる。組織が無い間は `⚠️` も1つ出るので、管理アカウント自身のメールと重ならないことを目で確かめる |
| 3 | state Bucket を作り、plan で突合し、値を用意する | [段1〜3](bootstrap.md#stage-1-create-the-state-bucket) | 段1〜3 の完了条件 |
| 4 | 手元から apply する | [段4](bootstrap.md#stage-4-apply-from-local)。Pull Request への記録まで | plan が `No changes.` を示し、`STAGE=stage4` と `STAGE=permissions` が `NG 0 件` を出す |
| 5 | workload root が読むものを用意してから merge する | 下の一覧、その後に段4 の merge | 一覧のすべてが成り立ち、Pull Request が merge されている |
| 6 | CI の apply に移る | [CI の apply を有効にする](bootstrap.md#enable-ci-apply) | `apply-admin-identity` と `apply-admin-workload` が緑 |
| 7 | break-glass を設定する | [3.4](organization-baseline.md#34-set-up-break-glass-credentials) の手順1〜4、次に [3.6](organization-baseline.md#36-test-break-glass-monthly) の手順1 と 2 | `make setup-organization-baseline-break-glass-check` が `❌` を出さずに終了コード 0 で終わり、MFA でサインインして管理アカウントの break-glass の role へ切り替えられた |
| 8 | 段5 を終える | [段5 の変更を適用する](bootstrap.md#apply-the-stage-5-changes)のうち、一時 IAM user の書き込みを拒む変更を除くもの、次に [lock の解除を用意して試す](bootstrap.md#prepare-and-try-lock-release)、その後に残した変更 | [段5 の成功条件](bootstrap.md#stage-5-success-conditions)のすべて |
| 9 | 一時 IAM user を消す | [一時 IAM user の削除](bootstrap.md#delete-the-temporary-iam-user) | IAM user が break-glass の2つだけ |
| 10 | Identity Center を有効にする | [3.3](organization-baseline.md#33-enable-identity-center)、次に [3.12](organization-baseline.md#312-after-promotion-enter-through-identity-center) | 3.12 の確認1〜6 と 8 が成り立つ。7 と 9 はメンバーアカウントが要るので、手順11 に残す |
| 11 | 残りを確かめる | 下の一覧 | 一覧のすべてが成り立つ |

手順4 は、わざと1回止まる。信頼アクセスと RAM の共有は、組織が在って初めて有効にできる。[3.5](organization-baseline.md#35-enable-trusted-access-for-stacksets)・[3.9](organization-baseline.md#39-enable-trusted-access-for-services)・[3.11](organization-baseline.md#311-enable-ram-sharing-with-the-organization) で有効にしてから、同じ commit で段4 をその手順4 からやり直す。

手順7 を手順9 の前に置くのは、管理者の入る道を常に残すためである。3.6 の試験の残りは security のアカウントの通知が要るので、手順11 に置く。

手順11 が終わるのは、メンバーアカウントが立ち上がった後である。メンバーアカウントの手順書は、手順11 を待たない。

### 段4 の Pull Request を merge する前（手順5）

リリース線宛の Pull Request の CI の plan は、管理アカウントの workload root も対象にする。最初の昇格の前でなく、merge の前に用意する。Slack の ID のために commit を足したら、検査と承認をもう一度待つ。

- [ ] 代替の連絡先（security）の parameter が在る: [account-baseline の手順書の 3.2](account-baseline.md#32-place-the-alternate-contact-parameter) を `ENV=admin` で
- [ ] AWS Config の作成を止めるものが無い: [3.1](account-baseline.md#31-before-wiring-confirm-that-nothing-blocks-config-creation) を `ENV=admin` で
- [ ] 既定の VPC が残っていない: [3.6](account-baseline.md#36-delete-the-default-vpc-once) を `ENV=admin` で
- [ ] Slack の workspace が認可され、その ID が `env/admin/main.tf` に在る: [ops-notification の手順書の 3.1〜3.3](ops-notification.md#31-prepare-the-channel-that-receives-notifications)

### 設定の後（手順11）

- [ ] 通知の Topic に購読が在り、翌朝に心拍が届く: [ops-notification の手順書の 3.4](ops-notification.md#34-confirm-after-apply)
- [ ] 組織とその policy が宣言と一致する: [3.2](organization-baseline.md#32-after-stage-5-check-the-organization-and-policies)
- [ ] 委任管理者が security のアカウントだけである: [3.9](organization-baseline.md#39-enable-trusted-access-for-services)
- [ ] メンバーアカウントが立ち上がった後に、Inspector と GuardDuty の有効化の policy が効いている: [3.16](organization-baseline.md#316-confirm-after-attaching-the-inspector-enablement-policy) と [3.17](organization-baseline.md#317-confirm-after-attaching-the-guardduty-enablement-policy)
- [ ] 通知を受けて動く人の名前が決まっている: [通知を受けた後の手順書の 1](notification-response.md#1-overview)
- [ ] security のアカウントの workload root が立ち上がった後に、[3.6](organization-baseline.md#36-test-break-glass-monthly) の試験の全体が1回成功し、毎月の予定に入っている
- [ ] すべてのアカウントの両方の root を適用した後に、[3.12](organization-baseline.md#312-after-promotion-enter-through-identity-center) の確認9 が成り立つ

## 4. 段が失敗したとき

| 場所 | 行き先 |
| --- | --- |
| 段1 | [段1 で NG が出た](bootstrap.md#ng-in-stage-1) |
| 段2 | [段2 の plan が一致しない](bootstrap.md#stage-2-plan-does-not-match) |
| 段4 | [段4 の apply が失敗した](bootstrap.md#stage-4-apply-failed)。policy の型の有効化が失敗したときは、やり直さずに止まる |
| 段5 | [段5 の CI の apply が失敗した](bootstrap.md#stage-5-ci-apply-failed) |
| アカウントの ID の一覧の parameter が消えた | [3.19](organization-baseline.md#319-when-the-account-id-list-parameter-disappears) |
| CI の role で bootstrap の構成物を直す apply を完了できない | [3.14](organization-baseline.md#314-recover-when-no-ci-role-can-complete-the-apply-that-fixes-the-bootstrap-artifacts) |
