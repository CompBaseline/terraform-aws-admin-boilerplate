> このファイルは `0002-separate-service-costs-by-one-tag-key.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# ADR-0002: 1つのアカウントに載る複数のサービスの費用を、1つの tag の key で見分ける。予算は分けない

- Status: Accepted
- Date: 2026-12-27
- Scope: finops
- Related: repository-wide/ADR-0204, repository-wide/ADR-0207, repository-wide/ADR-0604, repository-wide/ADR-0605, finops/ADR-0001, deployment-identity/ADR-0003, deployment-identity/ADR-0201

## Context

dev・stg・prd のアカウントには、サービス基盤から複数のサービスが載りうる。アカウントの合計だけでは、どのサービスの費用か分からない。

コスト配分タグは、有効にした後の費用に効く。過去12か月へ遡れるが、tag が付く前の費用には付かない（AWS Billing User Guide）。有効にできるのは管理アカウントだけで、key が請求のデータに現れるまでは有効化の API が失敗する。

## Decision

1. サービスの費用を見分ける tag の key を、`<本リポジトリの project>:service` の1つにする。
2. 値は、そのサービスの論理名（英小文字・数字・ハイフン）とする。サービス基盤の中で共有する資源は `shared` とし、`shared` をサービスの名前に使わない。
3. key は、サービス基盤への引き渡しの契約（repository-wide/ADR-0605 (cross-account-values-via-shared-parameter) 決定8）に載せて渡す。サービスの名前と値の一覧は、本リポジトリが受け取らず、持たない。
4. この key で分けるのは、費用を見ることまでとする。予算と異常の検知は、アカウントの単位のままにする（finops/ADR-0001 決定2・3・5）。
5. key をコスト配分タグとして有効にする resource を、管理アカウントの `finops` が持つ。有効にできるのは管理アカウントだけのためである。
6. 有効にする段階を、真偽の入力 `service_cost_tag_active` で表す（既定なし、null 不可。`true` は `env` が `admin` のときだけ）。key の付いた資源が請求のデータに現れるまでは有効化の API が失敗するので、現れるまで `false` にする。`false` は「ここでは管理していない」の意味で、AWS の側で key が無効であることは表さない。
7. 有効化の権限は、同じ入力が `true` の間だけ CI の role に付ける。更新の Action は key で絞れないので、付いている間、管理アカウントの apply の role はほかの key の状態も変えられる。
8. 有効にした後の、削除・無効化・key の変更は plan で止める。やめるときは、その削除だけを理由つきで許す変更で行い、権限は apply の後に外す。

## 検討した代替案

### 案A: サービスごとに予算を分ける

額・宛先・サービスの一覧を本リポジトリが持つことになる。型付きの入力から内部で filter を組む形でも同じである。

### 案B: ECS が付ける `aws:ecs:serviceName` だけを使う

ECS の task とその volume にしか付かず、データベースやロードバランサーを分けられない。

### 案C: Cost Categories で束ねる

規則にサービスの一覧が要る。

### 案D: 本リポジトリの全資源に共通の tag を付ける

土台の費用は、アカウントの合計からサービスの分を引けば見える。6つのアカウントの全資源に差分が出て、tag の権限が要る。

### 案E: 有効化を人の手順にする

無効に戻されても、差分に出ない。

### 評価

| 評価軸 | 案A | 案B | 案C | 案D | 案E | 採用案 |
| --- | --- | --- | --- | --- | --- | --- |
| Security | 中 | 高 | 中 | 低（型ごとの tag の権限） | 高 | 中（更新の Action を key で絞れない） |
| Testability | 中 | 中 | 中 | 中 | 低（差分が出ない） | 高 |
| Contract Clarity | 低（サービスの一覧） | 低（ほかの資源が漏れる） | 低（サービスの一覧） | 中 | 中 | 高 |
| Maintainability | 低 | 高 | 低 | 低 | 中 | 高 |
| Scope Control | 低 | 高 | 低 | 低 | 中 | 高 |

評価軸の定義は repository-wide/ADR-0101 (architecture-principles) を参照する。

## 保証範囲

- 保証すること: 契約に載る key が決定1 のとおりであること。有効にする key がそれと同じで、管理アカウントにだけ置かれ、有効にした後の解除が plan で止まること
- 保証しないこと:
  - **サービスの側が tag を付けること。付け忘れを止める検査は無い。** tag policy の基本の規則は、tag の無い作成を止めない（AWS Organizations User Guide）
  - key の無い費用の中の区別。土台、tag に対応しない費用、付け忘れが混ざる
  - 有効化の API の成功。Provider は応答の `Errors` を見ないので、apply の後に人が状態を読む

## 検証方法

- Unit Test・Contract Test: `finops` の `tests/` が、入力が `false` の間は resource が無いこと、`true` の間は key と状態が決めたとおりであること、`admin` の外で `true` を拒むことを mock の plan で確かめる。`deployment-identity` の `tests/` が、契約の key と、権限が管理アカウントで入力が `true` の間だけ在ることを確かめる
- Policy Test（`make tf-policy`）: `PLAN-FINOPS-06` が、key か状態が宣言と違うコスト配分タグと、管理アカウントの workload root の外にあるコスト配分タグを落とす。保護する型の宣言が、その削除を落とす。引き渡しの契約の検査が、同じ宣言と違う key の契約を落とす
- 実際の有効化と、Cost Explorer に現れることは、テストで確かめない。`docs/setup/finops.md` の手順で人が読む

## 影響

引き渡しの契約の版が上がり、受け側が新しい版を読めるようになる必要がある。管理アカウントの CI の role に、入力が `true` の間、Cost Explorer の Action が2つ加わる。

## 見直し条件

- ECS など、費用の出る用途をサービス基盤へ払い出すとき（作成の権限に、この tag を条件として付けられる）
- サービスごとの超過の検知が要るようになったとき（決定4）
