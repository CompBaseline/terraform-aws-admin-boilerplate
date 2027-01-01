> このファイルは `README.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# Architecture Decision Records (repository-wide)

このディレクトリは、リポジトリ全体へ適用される設計判断を管理する。

特定ユースケースにのみ適用される設計判断は、ここではなく `usecases/<use-case>/docs/adr/` へ配置し、その一覧は同ディレクトリの `README.md` が持つ。配置・番号体系・昇格条件・レビュー観点は [ADR-0001](0001-adr-process-and-placement.md) に従う。

## 一覧

番号は scope ごとに `0001` から連番で採る（ADR-0001 決定10・11）。

### ADR の運用

| ID | タイトル | Status |
| --- | --- | --- |
| [0001](0001-adr-process-and-placement.md) | ADRの採用と配置・所有権ポリシー（連番と slug による identity） | Accepted |

### アーキテクチャ原則とスコープ

| ID | タイトル | Status |
| --- | --- | --- |
| [0002](0002-architecture-principles.md) | 保証可能性を自由度より優先する | Accepted |
| [0003](0003-use-case-centric-scope.md) | ユースケース単位でスコープを定義する | Accepted |
| [0004](0004-infrastructure-code-gate.md) | インフラは業務ロジックを持たず、リポジトリが持つ実行コードを人の判断に通す | Accepted |

### 公開契約と設計方針

| ID | タイトル | Status |
| --- | --- | --- |
| [0005](0005-public-interface-policy.md) | 公開インターフェースは意図を表現し、Provider schemaを露出しない | Accepted |
| [0006](0006-internal-topology-as-implementation-detail.md) | 内部のAWS resource構成を実装詳細として扱う | Accepted |
| [0007](0007-typed-configuration-policy.md) | 公開設定は型付きかつ有限とし、Raw JSONと非型付き設定を禁止する | Accepted |
| [0008](0008-no-generic-escape-hatch.md) | Generic Escape Hatchを提供しない | Accepted |
| [0009](0009-module-dependency-policy.md) | 外部Terraform moduleへ依存しない | Accepted |
| [0010](0010-official-implementations-as-reference.md) | 公式実装を参照実装（Knowledge Source）として利用する | Accepted |
| [0011](0011-default-value-policy.md) | 設定値は公式ベストプラクティスを根拠に決定し、利用者へ公開しない | Accepted |
| [0012](0012-us-east-1-resources-by-region-argument.md) | us-east-1 にしか置けない資源は、resource の region 引数で置く | Accepted |
| [0013](0013-default-regions-for-regional-controls.md) | リージョンごとの安全側の設定は既定で有効な全リージョンに置き、費用の掛かる検知と記録は使うリージョンに限り、その外への要求を拒む | Accepted |
| [0014](0014-project-token-names-role-not-cloud.md) | project の token は役割を名指し、クラウドの種類の名前を含めない | Accepted |

### セキュリティ

| ID | タイトル | Status |
| --- | --- | --- |
| [0015](0015-least-privilege-policy.md) | 最小権限をdefaultとし、安全な設定をopt-inにしない | Accepted |
| [0016](0016-secret-leak-detection.md) | 履歴への秘密の混入を独立した検証レイヤーとして扱う | Accepted |

### テスト

| ID | タイトル | Status |
| --- | --- | --- |
| [0017](0017-testing-policy.md) | テストを第一級の設計要件とする | Accepted |
| [0018](0018-policy-test-scope-and-verification.md) | Policy Testの適用範囲と、その検証方法を定める | Accepted |

### 道具と実行環境

| ID | タイトル | Status |
| --- | --- | --- |
| [0019](0019-development-tooling-composition.md) | 検証と運用の道具を既存ツールの組み合わせで構成する | Accepted |
| [0020](0020-execution-engine-selection.md) | 実行エンジンにTerraformを採用し、OpenTofuを採らない | Accepted |
| [0021](0021-tool-execution-form.md) | 道具の宣言を1つに保ち、実行環境を3経路に分ける | Accepted |
| [0022](0022-credential-handling-tool-execution.md) | 実AWSの資格情報を扱う道具をホストで実行する | Accepted |
| [0023](0023-ci-runner-label-pinning.md) | CIランナーの label を単一の宣言へ固定する | Accepted |

### 変更の経路と CI

| ID | タイトル | Status |
| --- | --- | --- |
| [0024](0024-change-delivery-path.md) | 変更経路をGitに限定し、applyをmerge後のCI/CDで行う | Accepted |
| [0025](0025-bootstrap-and-ci-authentication.md) | bootstrapをCLIとimportで立ち上げ、CI認証をOIDCとする | Accepted |
| [0026](0026-branch-protection-and-required-checks.md) | 分岐のパターンと保護設定を単一の宣言で管理し、required checkの基準を定める | Accepted |
| [0027](0027-state-split-by-apply-role.md) | state を apply する role ごとに分け、env ごとに identity と workload の2つの root とする | Accepted |
| [0028](0028-cross-account-values-via-shared-parameter.md) | アカウントをまたぐ識別子と、同一アカウントのリポジトリ間の払い出し値の受け渡しを定める | Accepted |
| [0029](0029-out-of-band-aws-operations.md) | Terraform の外の AWS の書き込みを、承認した manifest だけで行い、記録する | Accepted |

### 文書と運用機構

| ID | タイトル | Status |
| --- | --- | --- |
| [0030](0030-documentation-ownership-and-language.md) | 文書の所有と言語を定める | Accepted |
| [0031](0031-repository-operations-substrate.md) | リポジトリ運用機構を独立した区分とし、Goで実装する | Accepted |
| [0032](0032-closed-loop-feedback.md) | エージェントの作業の観測を、そのリポジトリの issue tracker で閉じる循環にする | Accepted |
| [0033](0033-architecture-portal.md) | 見本の構成図を、手動の起動で GitHub Pages に公開する <!-- sample:line --> | Accepted |

## 読む順序

ADR-0002 がリポジトリ全体の評価軸と原則を定義し、他のADRはその下位決定にあたる。初読時は次の順序を推奨する。

1. ADR-0002（前提と評価軸）
2. ADR-0003 → ADR-0004（スコープの単位、インフラが持たないもの）
3. ADR-0005 → ADR-0006 → ADR-0007 → ADR-0008（公開契約）
4. ADR-0009 → ADR-0010 → ADR-0011（依存と設定値の根拠）
5. ADR-0015（セキュリティ）
6. ADR-0017 → ADR-0019 → ADR-0018 → ADR-0016（検証のレイヤー、それを担う道具、検査そのものの検証、履歴に対する検査）
7. ADR-0024 → ADR-0025 → ADR-0026 → ADR-0027 → ADR-0028 → ADR-0029（変更が実環境へ届く経路、それを成立させるbootstrap、mergeを守るゲート、stateとrootの分け方、アカウントをまたぐ識別子の配り方、Terraform の外の書き込みの経路）
8. ADR-0020（実行エンジンの選定）
9. ADR-0031 → ADR-0021 → ADR-0022 → ADR-0023 → ADR-0032（Terraformの外側にある運用の機構、道具の宣言・実行環境、資格情報を扱う道具の実行環境、それらを実行するCIランナーの固定、そしてエージェントの作業の観測の循環）
10. ADR-0001 → ADR-0030（ADRと文書自体の運用）

## 依存関係

```text
repository-wide ADR
        |
        v
use-case ADR  (usecases/<use-case>/docs/adr/)
        |
        v
Terraform implementation
        |
        v
AWS resources
```

AWS resourceは設計判断の結果であり、ADR体系の起点ではない。依存の向きはこの一方向に限る（ADR-0001 決定17-19）。

## 新規ADRの追加

1. [template.md](template.md) を複製する。
2. 適用範囲を判断し、配置先を決める（ADR-0001 決定5-9、決定20のチェックリスト）。
3. 代替案を ADR-0002 の評価軸で比較する。
4. 検証方法を記述する。機械検証できない決定は、決定として不完全とみなす（ADR-0017 決定3）。
