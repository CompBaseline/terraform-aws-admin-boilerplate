> このファイルは `0106-ecs-container-insights-default.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# ADR-0106: ECS の Container Insights の既定値を、6つのアカウントの使うリージョンに `enhanced` で置く

- Status: Accepted
- Date: 2026-12-27
- Scope: account-baseline
- Related: repository-wide/ADR-0204, repository-wide/ADR-0207, repository-wide/ADR-0209, account-baseline/ADR-0001, account-baseline/ADR-0101, account-baseline/ADR-0201, deployment-identity/ADR-0201

## Context

ECS にはアカウント設定がある。それぞれアカウント×リージョンに1つで、個別の設定を持たない全ての主体に効く（ECS API Reference の `PutAccountSettingDefault`）。

`containerInsights` の既定は `disabled` である。AWS は Container Insights より、enhanced observability の付いた Container Insights を勧めている（Amazon ECS Developer Guide）。設定が効くのは、設定の後に作ったクラスタだけである。

Security Hub の ECS.12（Medium）は、Container Insights の無いクラスタを不合格にする。

Provider の `aws_ecs_account_setting_default` は、作成と更新で値を PUT する。読み取りは、呼んだ主体に効く値を読む。削除では、`containerInsights` に `disabled` を PUT する。

## Decision

1. ECS のアカウント設定のうち `containerInsights` だけを持ち、値を `enhanced` にする。
2. 6つのアカウントの使うリージョン（`modules/default-regions` の `used_by_partition`）に置く。設定自体に料金は無いが、有効なクラスタが動くと観測の費用が掛かる。repository-wide/ADR-0209 決定1 の、費用の掛かる記録と同じ扱いにする。
3. ほかの ECS のアカウント設定は持たない。
   - 既定のままで推奨と合うか、切れないもの: `defaultLogDriverMode`、`tagResourceAuthorization`、長い ARN の3つ
   - 要件で決まり、推奨の値が1つに定まらないもの: `fargateTaskRetirementWaitPeriod`、`fargateFIPSMode`、`dualStackIPv6`、`awsvpcTrunking`、`fargateEventWindows`
   - 読み取り専用のもの: `guardDutyActivate`
4. 値とリージョンを入力にしない。クラスタごとに変えるときは、サービスの側がクラスタの `settings` に書く。クラスタの値はアカウントの既定に勝つ。このユースケースはそれを止めない。
5. アカウントの既定と主体ごとの上書きを変えられるのは、メンバーのアカウントでは CI の apply の role だけにする（account-baseline/ADR-0201 決定8）。管理アカウントには SCP が効かないので、拒めない。
6. 既に在る値は取り込まない。最初の apply が宣言の値を PUT する。前の値は plan に出ないので、各アカウントの最初の昇格の直前に、人が今の値を読む。

## 検討した代替案

### 案A: `enabled` にする

AWS の推奨から外れる。指標の数は減るが、1つの単価は高い（東京で月0.30ドルと0.07ドル）。

### 案B: 既定で有効な17のリージョンに置く

使わないリージョンでクラスタを作ることを、メンバーのアカウントでは SCP が拒む。権限と通信の宛先だけが増える。

### 案C: dev・stg・prd だけに置く

除外の分岐と検査が増える。クラスタの無いアカウントに置いても費用は出ない。

### 案D: 設定を持たず、クラスタの宣言に任せる

書き忘れたクラスタが、気づかれないまま観測の外に出る。

### 評価

| 評価軸 | 案A | 案B | 案C | 案D | 採用案 |
| --- | --- | --- | --- | --- | --- |
| Security | 中 | 高 | 高 | 低 | 高 |
| Testability | 高 | 高 | 中（除外の宣言が要る） | 低 | 高 |
| Contract Clarity | 中（推奨から外れる） | 中 | 中 | 低 | 高 |
| Maintainability | 高 | 中（権限と宛先が増える） | 低 | 高 | 高 |
| Scope Control | 高 | 低 | 高 | 高 | 高 |

評価軸の定義は repository-wide/ADR-0101 (architecture-principles) を参照する。

## 意図的に捨てるもの

- 最初の apply の前の値を plan で見ること（人の読み取りで代える）
- 使うリージョンの外の設定

## 保証範囲

- 保証する: reference と6つのアカウントの workload root の plan で、使うリージョンごとにちょうど1つ在り、名前と値が決定1 のとおりであること。違う値、欠け、余り、削除、置換を Policy Test が止める
- 保証しないこと:
  - 設定の前に作ったクラスタと、`settings` で切ったクラスタが観測されること
  - ECS.12 が合格になること（アカウントの既定値で合格になるという記載は、公式の文書に無い）
  - SCP より前に作られた主体ごとの上書きが無いこと。ほかの主体の値を読めるのは、root とその主体だけである（ECS API Reference の `ListAccountSettings`）
  - 観測の費用。task とコンテナの数で増え、サービスの側が払う

## 検証方法

- Unit Test: `internal/ecs-account-defaults/tests/` が、リージョンごとに1つであること、名前と値、空の集合を拒むことを確かめる。`tests/contract.tftest.hcl` が、管理アカウントとメンバーのアカウントに在ることと、既定でない home のリージョンに集合が追随することを確かめる
- Policy Test（`make tf-policy`）: `PLAN-ECSD-*` が、reference と6つのアカウントの workload root の plan で、使うリージョンごとにちょうど1つ在ること（0件・欠け・余り・重複で落ちる）と、名前と値を見る。見る属性が無いか不明なら落ちる。`PLAN-STATE-*` が削除と置換を止める。`PLAN-ORG-09` が `deny-baseline-stop` の ECS の文を見る
- 差分0: 各アカウントの最初の apply の後に走る plan に、この設定の差分が無い。定期の plan（`terraform-drift.yaml`）が見る

## 影響

- 6つのアカウントの plan と apply の role にこの設定の読み取りが、apply の role に書き込みが要る。書き込みは条件キー `ecs:account-setting` で `containerInsights` に限る（deployment-identity/ADR-0201 決定13）
- 使うリージョンの ECS の API の宛先を、CI の egress の class `aws-baseline` に足す
- 設定を削除すると、同じ `ecs:PutAccountSettingDefault` で `disabled` に戻る。apply の role の権限では、作成と削除を分けられない

## 見直し条件

- AWS が、アカウントの既定値か推奨の値を変えたとき
- 使うリージョンが変わったとき
