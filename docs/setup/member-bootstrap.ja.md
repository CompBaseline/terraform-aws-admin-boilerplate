> このファイルは `member-bootstrap.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# メンバーアカウントの立ち上げ 手順書

## 1. 設定の概要

手順書をまたぐ順は、[管理アカウントの手順書](admin.md)と[メンバーアカウントの手順書](account.md)が持つ。

メンバーアカウント（第1波は security・log-archive、第2波は dev・stg・prd）に、その identity root の前提（`state-backend` と `deployment-identity`）を置く。resource は管理アカウントの identity root（`env/admin/identity`）が、立ち上げの中のアカウントへの provider で作り、admin への昇格で CI の apply-identity の role が apply する（[organization-baseline/ADR-0006](../../usecases/organization-baseline/docs/adr/0006-member-bootstrap-read-role.md)、[deployment-identity/ADR-0005](../../usecases/deployment-identity/docs/adr/0005-enumerated-permissions.md) 決定22）。

立ち上げの中のアカウントが在る間だけ、`env/admin/identity/providers.tf` がそのアカウントの provider と、引き受ける role を選ぶ仕組みを持つ。立ち上げの中のアカウントが無い間は、provider も仕組みも無い。新しいアカウントを立ち上げる変更が、次の規則で戻す。

- メンバーの provider は、呼び出し元の session の発行元（`aws_iam_session_context` の `issuer_arn`）が apply-identity の role の ARN と完全に一致するときだけ `OrganizationAccountAccessRole` を、それ以外の session（名前の近い role、path の違う role、発行元の無い主体を含む）では立ち上げの読み取りの role（`/bootstrap/<project>-bootstrap-read`）を引き受ける。分岐は `tests/bootstrap-providers.tftest.hcl` で固定する
- 引き受けた session の名前は `tabp-<env>-bootstrap-<apply|plan>` である。CloudTrail で、メンバーでの操作が CI の apply と plan のどちらによるものかを見分ける
- 立ち上げの中のアカウントは、`env/admin/identity/main.tf` の `bootstrapping` にあるものだけである。外したアカウントでは、SCP（`deny-bootstrap-role`）と管理アカウントの IAM の Allow の両方から引き受けが消える
- メンバーアカウントの identity root（`env/<env>/identity`）は、立ち上げで作った構成物を `import` block で取り込む。env のデプロイブランチ（`<branch>`）への昇格の merge で、その root の apply の job（`terraform-apply-<env>.yaml`）が取り込みを apply する
- 立ち上げの module が `env/admin/identity` に在る間は、新しいリポジトリの bootstrap の段2-4 を行えない（[ADR-0025](../adr/0025-bootstrap-and-ci-authentication.md) 決定8、[`bootstrap.md`](bootstrap.md) の 2-5）。`make setup-bootstrap-check-account` が、その間の木を NG にする

| 実施者 | 担当 |
| --- | --- |
| リポジトリの管理者 | environment・デプロイブランチ・保護設定の適用、昇格の Pull Request |
| 管理アカウントの管理者の資格情報（`organization_admin` の permission set か、それに代わるもの）を持つ人 | environment の secret `AWS_ACCOUNT_ID` の設定 |
| そのメンバーアカウントの break-glass の role（`/break-glass/<project>-break-glass`）へ切り替えられる人 | 最初の plan の前の、既定の VPC の削除と Slack の認可（3.3）と、購読の張り直し（3.4） |

[`organization-baseline.md`](organization-baseline.md) の 3.8 でアカウントを作り、3.5 の break-glass の role の確認を終えた後に行う。

## 2. 設定完了後の状態

- 各メンバーアカウントに、state Bucket・state の鍵・plan と apply の出力の Bucket・GitHub の OIDC provider・CI の5つの role が在る
- environment `<env>-plan`・`<env>-apply`・`<env>-apply-identity`・`<env>-unlock-identity`・`<env>-unlock` が在り、それぞれに secret `AWS_ACCOUNT_ID`（そのメンバーアカウントの ID）が在る
- env のデプロイブランチ `<branch>` が在り、ruleset が保護する。デプロイブランチを `.github/settings/branches.json` に足す Pull Request は、その ruleset `.github/settings/rulesets/<branch>.json` も足す（[`.github/settings/README.md`](../../.github/settings/README.md) の「rulesets/」）。`<branch>` は `.github/settings/branches.json` が env に対応づける名前で、security・log-archive は env と同じ、dev・stg・prd は `develop`・`staging`・`production` である
- 各メンバーアカウントの workload root（`env/<env>`）が `ops-notification` を置き、通知が管理アカウントと同じ Slack の channel に届く

## 3. 手順

### 3.1 立ち上げの Pull Request の merge の前

`env/admin/identity` にメンバーの `state-backend`・`deployment-identity` を足し、`.github/settings/` に environment とデプロイブランチを足す Pull Request は、`conftest/plan/decl.json` の `state_backend.instances` の `admin-identity` に、そのアカウントの2つの module の接頭辞と `creating`（理由）も足す。作成の plan では鍵の ARN が決まらず、`plan.state_backend_write_deny` が state Bucket の Bucket Policy と CI の role の IAM を読めないので、`creating` の間はその判定だけを止める（[`conftest/plan/README.md`](../../conftest/plan/README.md)）。

管理アカウントだけの木から始めた木では、2つの入口が変更を作る。それぞれを別の Pull Request にする。`make setup-member-tree ENV=<env> STAGE=1` がアカウントを開き（`bootstrapping`）、`STAGE=2` が上の段落の並べるものを足す。`CONFIRMED=1` が無ければ、先に人が確かめることを出し、何も書かない。`log-archive` の段1 には、確かめることが無い。2つを分けるのは、2つ目の CI の plan がメンバーアカウントを読み、それを1つ目の apply だけが許すためである。

リポジトリの管理者が、次を順に行う。`<env>` は立ち上げる env である。`repo-settings-check` は `env/` の下の `deployment-identity` の呼び出しから env を数えるので、environment とデプロイブランチの `env` の宣言は、メンバーの module を足す段2 の Pull Request に入る。

この手順書の昇格は、`admin` へのものも、昇格する head で取り除きの検証が成功していることを要る。昇格の Pull Request を開く前に、線の先頭で起動する（[`release.md`](release.md) の2節） <!-- remover:line -->

1. 所有者のほかに、リポジトリへ書き込めるものが無いことを確かめる。人、GitHub App、deploy key を見る。3.3 で `<branch>` を保護するまでは、書き込めるものはその名前のブランチを作れる
2. 段1 の Pull Request を merge して `admin` へ昇格し、apply が成功したことを確かめる。続けて、3.2 の 2 と、そのアカウントの break-glass の role で入れることと、`<branch>` が無いことを確かめる
3. 段2 の Pull Request を線へ merge する。まだ昇格しない
4. `make setup-environments-apply` で、宣言した environment を作り、`make bringing-up-approvers-check` で、その env の承認者が揃っていることを確かめる。承認者は、role を作る前に要る
5. 管理アカウントの資格情報で、各 environment に secret `AWS_ACCOUNT_ID` を置く。値は組織の `<project>-<env>` のアカウントの ID で、組織の一覧から読んで gh の標準入力へ渡すので、画面にも引数にも出ない。既に在る secret は書かず、置き直すときだけ `REPLACE=1` を付ける

   ```bash
   make setup-organization-baseline-member-env-secrets PROFILE=<管理アカウントの profile> ENVIRONMENTS=<env>-plan,<env>-apply,<env>-apply-identity,<env>-unlock-identity,<env>-unlock REPO=<owner>/<リポジトリ>
   ```

6. `make repo-settings-drift` で、宣言と実態のずれが次の2つだけであることを確かめ、その出力を Pull Request に書く。承認者数の例外（同じ節）と、`ruleset <branch>: 宣言の ruleset が実在しません` の行である。その ruleset は、3.3 でブランチを作った後に適用する
7. `<branch>` という名前の以前のブランチの run を、終わったものも含めてすべて消し、一覧が空になるまで読み直す。1つでも残っている間は、3.3 でブランチを作る入口が拒む

   ```bash
   gh api --paginate 'repos/{owner}/{repo}/actions/runs?branch=<branch>' --jq '.workflow_runs[].id'
   gh run delete <run の ID>
   ```

その後に、段2 の Pull Request を `admin` へ昇格する。

### 3.2 admin への昇格の後

1. 昇格の apply の job が成功したことを確かめる
2. `make setup-organization-baseline-stack-instances-check PROFILE=<管理アカウントの profile>` で、立ち上げの読み取りの StackSet の stack instance が、立ち上げの中のアカウントで `CURRENT` であることを確かめる
3. すぐに、`state_backend.instances` からそのアカウントの `creating` を外す Pull Request を作る。apply が途中で落ち、鍵を作り終えたアカウントと作っていないアカウントが混じったら、作り終えたアカウントの `creating` だけを先に外してから、残りを当て直す（作り終えた鍵に `creating` が残ると、当て直しの plan も下の理由で落ちる）。作成を終えた鍵に `creating` が残ると、すべての Pull Request の `plan-admin-identity` が `PLAN-SBW-11` で落ちる。その Pull Request の CI の `plan-admin-identity` が、変更を示さず、`plan.state_backend_write_deny` をすべて通ることを確かめ、Pull Request に書く
4. 昇格の apply が鍵の作成の後で落ちて、鍵が管理アカウントの state に taint されて残ると、次の `plan-admin-identity` は鍵の置換を示し、`PLAN-STATE-01` で落ちる。置換を許す宣言（`stateful_protection.allow`）は足さない。次の順で回復する（[ADR-0025](../adr/0025-bootstrap-and-ci-authentication.md) 決定13、[`usecases/state-backend/README.md`](../../usecases/state-backend/README.md) の故障モード）
   1. 管理アカウントのデプロイブランチから `gh workflow run terraform-reimport-admin-identity.yaml --ref admin` で、taint を外す入口を起動する。入口は、そのアカウントの `OrganizationAccountAccessRole` を引き受けて、同じ鍵が在り、有効で削除の予約が無いことを確かめてから、state の鍵の taint を外す。確かめられないか、回復の対象として宣言されていない taint があれば、何も変えずに止まる。止まったら走らせ直さず、出力と run を Pull Request に記録して所有者に返す
   2. 3 と同じ形の Pull Request で、そのアカウントの `creating` を外す。taint を外した鍵は作り直されないので、`creating` が残る間は `PLAN-SBW-11` で落ちる。この Pull Request の `plan-admin-identity` には、3 の「変更を示さず」を当てない。鍵の置換が消え、変更がそのアカウントの鍵の alias と Key Policy など残りの作成だけで、`plan.state_backend_write_deny` をすべて通ることを確かめ、Pull Request に書く。その Pull Request の `plan-admin-identity` が、そのアカウントの state Bucket か role の作成を示すとき（apply が鍵より前の resource でも途中で落ちた）は、`creating` を外すと Bucket か role の ARN が読めず `PLAN-SBW-00` で、残すと `PLAN-SBW-11` で落ちる。そのときは進まず、plan の行と run を Pull Request に記録して所有者に返す
   3. その Pull Request を昇格し、昇格の apply が残り（alias・Key Policy など）を作ることを確かめる
   4. 実環境で taint を起こして確かめてはいない。`OrganizationAccountAccessRole` が鍵を読めることは、作成の直後の既定の Key Policy に依る

### 3.3 両方の root を足す

先に木を作り、最初の plan が読むものを用意し、その後に Pull Request を開く。

`make setup-member-tree ENV=<env> STAGE=3` が、この Pull Request の変更を作る。`env/<env>/identity` と `env/<env>` と、それを動かす workflow を、この節が求める形（`import_bootstrap` は `true`、サービスの基盤への払い出しは無し）で足す。先に確かめることを出し、`CONFIRMED=1` を付けたときだけ変更を作る。手元の branch で走らせ、そこに commit する。下の入口はリージョンを env の root から読み、これより前の木にはその root が無い。

メンバーアカウントの workload root（`env/<env>`）は、`ops-notification`・`finops`・`account-baseline` と、`env/<env>/main.tf` が並べるほかのユースケースを呼ぶ。`chat.slack` は `env/admin/main.tf` と同じ workspace と channel を指し、通知は管理アカウントと同じ channel に届く。channel の用意と ID の控え（[`ops-notification.md`](ops-notification.md) の 3.1・3.3）は、管理アカウントで済んでいるので行わない。`<env>` は `security` と `log-archive` と `dev` と `stg` と `prd` のそれぞれで、`<branch>` はその env のデプロイブランチ（`.github/settings/branches.json`。dev・stg・prd は `develop`・`staging`・`production`）である。

メンバーアカウントへの割当は書き込みの権限を持たないので、そのアカウントでの書き込みの人手の作業は、そのアカウントの break-glass の role で行う。break-glass の role へは、[`organization-baseline.md`](organization-baseline.md) の 3.6 の手順1・2 で切り替える（CLI の profile は同 3.10）。使うたびに、使った日・アカウント・目的を記録し、同 3.6 の手順5 の出力と一緒に残す。break-glass の role で行うのは次に限る。

- Chatbot への Slack の workspace の認可（下の手順1。アカウントごとに1回）
- 既定の VPC の削除（下の手順3。アカウントごとに1回）
- 購読の張り直し（`make setup-ops-notification-resubscribe`。3.4 の手順8）
- account-baseline の代替の連絡先の parameter を置くこと（[`account-baseline.md`](account-baseline.md) の 3.2。アカウントごとに、workload root が account-baseline を呼ぶ変更の merge の前に1回と、連絡先を変えるとき）
- 鍵と Topic の人手の削除。CI の apply の role はそれらの削除の権限を持たず、`plan.stateful_protection` も削除の plan を落とす。戻すときは、`conftest/plan/decl.json` の `stateful_protection.allow` に address と理由を足す Pull Request を経てから消す（鍵は削除の予約で、30日待つ）

#### Pull Request を開く前

次の手順が用意するものは、この Pull Request の最初の plan が読むので、開く前に済ませる。その plan がほかに要るものは、メンバーアカウントの手順書の[最初の plan の前](account.md#before-the-first-plan-step-6)が並べる。`env/<env>/imports.tf` が在れば、先に、それぞれの取り込みが名指すものが在ることを確かめる。その Pull Request の最初の plan が、もうそれを読むためである。`env/security/imports.tf` は、使うリージョンごとの Macie の session を取り込む。その session が security のアカウントに在ることが要る。

手順1 には木が要らず、段3 は変更を作る前にその済みを求めるので、先に行う。ほかは段3 の木の中で行う。

1. そのメンバーアカウントの break-glass の role で、Chatbot に Slack の workspace を認可する（[`ops-notification.md`](ops-notification.md) の 3.2）。workspace は管理アカウントと同じものを選ぶ。使ったことを記録する
2. workspace と Chatbot の service-linked role を確かめる。workspace-check が出す team ID が、`env/<env>/main.tf` の `chat.slack` の `team_id` と同じであること。2つの入口は region を `env/<env>` の provider から読むので、`env/<env>` が在る木（workload root を足す Pull Request の branch）で走らせる。`ops-notification` は Chatbot の service-linked role を data source で読むので、手順1・2 はその Pull Request の CI の plan より前に済ませる（role が無いと `<env>-workload` の plan が落ちる）

   ```sh
   make setup-ops-notification-workspace-check PROFILE=<そのアカウントの profile> ENV=<env>
   make setup-ops-notification-chatbot-role-check PROFILE=<そのアカウントの profile> ENV=<env>
   ```

   2つの入口は読むだけなので、`PROFILE` には、そのアカウントへの割当の `read_only` の profile を渡す。Chatbot の API は、使うリージョンの外への要求の拒否の `NotAction` に在る（[`ops-notification.md`](ops-notification.md) の 3.2）。

3. そのアカウントの既定の VPC を消す。[`account-baseline.md`](account-baseline.md) の 3.6 の手順を、そのアカウントの break-glass の role の profile で行う。使うリージョンの外への要求の拒否（`deny-enable-region`）は、立ち上げの中のアカウントの break-glass の role だけを例外にする（[organization-baseline/ADR-0002](../../usecases/organization-baseline/docs/adr/0002-organizational-units-and-policies.md) 決定9）ので、立ち上げを閉じた後には行えない。1つでも残っている間は、workload root の最初の plan が落ちる。
   3.6 の 4 の出力（すべてのリージョンが「無い」）を、アカウントの ID を伏せて、段3 の Pull Request に書く

#### plan を読む

`env/<env>/identity` を足す Pull Request の CI の `plan-<env>-identity` が、取り込み（import）だけを示すことを確かめる。add と destroy は0、update は state の鍵（`module.state_backend.module.kms.aws_kms_key.this`）の1件だけである
import が読み戻さない属性（`deletion_window_in_days` と `bypass_policy_lockout_safety_check`）を state に書くだけで、API を呼ばない（AWS Provider の source で確かめた見込み）。そのほかの update が出たら、merge せず原因を調べる。件数と address を Pull Request に書く（読み方は [bootstrap 手順書](bootstrap.md#read-the-plan-of-a-promotion-pull-request) の「昇格の Pull Request の plan を読む」）。add が1件でもあれば merge しない。とくに鍵の取り込みが欠けると、新しい鍵ができる。CI の段 `ci-bootstrap-close` が次を機械で止める（[ADR-0027](../adr/0027-state-split-by-apply-role.md) 決定6）。管理アカウントの `plan-admin-identity` は、管理アカウントの state のそのメンバーの構成物が `env/<env>/identity` の `import` block に書かれていなければ落ちる（resource の block の単位。`for_each` の import の instance の一部の欠けは見ない）。メンバーの identity root の plan と apply の入口は、state が構成物を1件も持たない間（取り込みの前）、作成か削除を含む plan で落ちる。取り込みの apply が途中で落ちて state が構成物の一部を持つと、残りの作成はこれでは止まらない。この件数の確認は、それらが見ない update の中身を読むために行う。

CI の `plan-<env>-workload` が示すのが、`env/<env>/main.tf` の呼ぶ module の作成と、`env/<env>/imports.tf` が在ればそれが宣言する取り込みだけであることを確かめる。

同じ Pull Request で、`env/<env>/identity/imports.tf` の変数 `import_bootstrap` の `default` を `true` にする。`import` block は `true` の間だけ働き、この段でほかの値なら `root-check`（`RT403`）が落とす。`import` block は、2つの module が払い出しの前に作る資源をすべて覆う。欠けたものが在るか、ID が違うか（state の鍵とその Key Policy は、ID をどこから引いたかを、その env の `tests/imports.tftest.hcl` が見る）、メンバーの root と管理アカウントの一時の module の address が揃わなければ、Policy の `plan.env_bootstrap_imports` がこの Pull Request を落とす。

管理アカウントが `removed` block（`destroy = false`）で手放す前に、管理アカウントの plan の state に在るそのメンバーの資源の数と、メンバーの取り込みの plan が示す import の数が同じであることを突き合わせ、Pull Request に書く。足りなければ、`ci-bootstrap-close` の管理アカウントの照合と、メンバーの取り込みの前の plan の照合（作成を含む plan を落とす）が止める。

#### デプロイブランチを作る

その Pull Request の線への merge の後に、リポジトリの管理者が次を行う。[bootstrap 手順書の 0-3](bootstrap.md#0-3-create-the-deploy-branch-admin) の順を、`<env>` に読み替えたものである。

1. `<env>-apply`・`<env>-unlock` に secret `AWS_ACCOUNT_ID` が在ることを確かめる。無ければ 3.1 の手順5 の入口で置く（既に在る secret は書かない）

   ```bash
   make setup-organization-baseline-member-env-secrets PROFILE=<管理アカウントの profile> ENVIRONMENTS=<env>-apply,<env>-unlock REPO=<owner>/<リポジトリ>
   ```

2. `make bringing-up-approvers-check` で、承認者が揃っていることをもう一度確かめ、線の先頭の `line-gate` が成功するまで待つ。手順4 が済むまで、線へ push しない
   線の先頭で取り除きの検証も起動し、成功を待つ（[`release.md`](release.md) の2節） <!-- remover:line -->
3. ブランチを作り、すぐに ruleset を適用する

   ```bash
   git fetch origin
   make setup-deploy-branch-create DEPLOY_ENV=<env>
   make setup-branch-protection-apply
   ```

   作成は、apply の run を1つ起動する。**その job を承認せず、再実行せず、消さない。** 承認を待っていれば拒む。落ちていれば、そのままにする。最初の昇格が、この run を読む。実態の承認者数は、まだ下げない。宣言より低い間は、手順4 の2つのコマンドが落ちる
4. ブランチを確かめ、environment をもう一度適用する。検査が落ちたら先へ進まない。ブランチを作り直してよいかと、先に消すものが出る

   ```bash
   git fetch origin
   make deploy-branch-created-check DEPLOY_ENV=<env>
   make setup-environments-apply
   ```

5. ほかに承認できる人がいなければ、ここで実態の承認者数を下げる（[`.github/settings/README.md`](../../.github/settings/README.md) の「実態の承認者数だけを下げる」）
6. `.github/settings/branches.json` から、その env の印 `bringing_up` だけを外す Pull Request を線へ merge する。`bringing_up_reviewers` は残す

`make tag-*` と `make branch-*` は、`release_base` のブランチ（`admin`）を管理アカウントの初期化で作るまで落ちる。

### 3.4 昇格して確かめる

dev・stg・prd は dev → stg → prd の順に1つずつ昇格し、前の env で下の手順4〜9 を確かめてから次の env の昇格を開く。この順は手順で守る。検査が強制するのは一部だけで、prd への昇格が受け付けられるのは、同じ commit で dev か stg が既に成功しているときだけである（[ADR-0026](../adr/0026-branch-protection-and-required-checks.md) 決定43）。

1. prd では、これから昇格する head を、先に `develop` か `staging` へも昇格し、両方の root の apply が成功したことを確かめる。印を外す Pull Request で線が進んだので、dev と stg のそれまでの昇格は、この commit を持たない。その後、どの env でも、release から `<branch>` への昇格の Pull Request を開く。1回の昇格が両方の root を当てる。`plan-<env>-identity` と `plan-<env>-workload` が、3.3 と同じものを示すことを確かめる
2. `gh pr checks <番号> --required` の一覧に `plan-<env>-identity` と `plan-<env>-workload` が在ることを確かめ、その出力を Pull Request に書く。欠けていれば、3.3 の手順3 の ruleset が適用されておらず、その plan が赤でも昇格を merge できる
3. `make repo-settings-drift` で、宣言と実態に承認者数の例外（`.github/settings/README.md` の同じ節）のほかにずれが無いことを確かめ、その出力を Pull Request に書く
4. prd では、merge の直前に `make promotion-order-check PR=<番号> HEAD=<SHA>` を走らせ、最後の行が `promotion-order: verdict accept` のときだけ merge する。`develop` や `staging` が進んでも、Pull Request の検査は緑のまま残るためである。merge し、その merge が起動した run の apply の job を承認し、その run の同じ attempt で `apply-<env>-identity` と `apply-<env>-workload` がこの順に成功したことを確かめる
5. 立ち上げの承認者を外す。[立ち上げの承認者を外す](bootstrap.md#remove-the-bring-up-approvers)の手順を、`admin` を `<env>` に読み替えて行う。立ち上げる env は1度に1つなので、`bringing_up_reviewers` をすべて消しても、消えるのはこの env の分だけである
6. 次の Pull Request の CI の `plan-<env>-identity` が変更なしを示すことを確かめ、Pull Request に書く。立ち上げを閉じる Pull Request の CI も同じことを求める（3.5）
7. lock の解除を一度試す。[bootstrap 手順書](bootstrap.md#prepare-and-try-lock-release) の段5 の手順6 と同じ順で行い、`admin` を `<env>` に、workflow を `terraform-lock-hold-<env>.yaml`・`terraform-unlock-<env>.yaml`・`terraform-apply-<env>.yaml` に、job を `hold-<env>-identity`・`hold-<env>-workload`・`unlock-<env>-identity`・`unlock-<env>-workload` に読み替える。どちらの workflow も、両方の root の lock を扱う。run の URL を、立ち上げを閉じる Pull Request に書く
   1. `gh run list --workflow terraform-apply-<env>.yaml --branch <branch> --limit 5` で、走っている apply の run と待っている run が無いことを確かめる
   2. `gh workflow run terraform-lock-hold-<env>.yaml --ref <branch>` の run が緑で、2つの hold の job がどちらも成功し、それぞれのログに lock の ID と `Terraform Unlock が消せるのは <時刻> より後` の行が出ることを確かめる
   3. 2つの時刻の遅い方を過ぎるまで待つ。待たずに起動すると、`Terraform Unlock` は新しすぎる lock として外さずに落ちる
   4. `gh workflow run terraform-unlock-<env>.yaml --ref <branch>` の run が緑で、`unlock-<env>-identity` と `unlock-<env>-workload` のログに、root ごとに 2 と同じ lock の ID が出ることを確かめる。段5 の手順6 の 3（一時 IAM user で lock file を見る）は行わず、この ID の一致で lock が外れたことを確かめる
   5. `<branch>` の最新の apply の run を「Re-run all jobs」で再実行し、緑で plan の要約が `No changes.` であることを確かめる。3 の間に lock で落ちた run があれば、それも再実行する
8. 置いた Topic それぞれの購読を確かめる（[`ops-notification.md`](ops-notification.md) の 3.4 の手順1）。購読の無い Topic があれば、break-glass の role の profile で張り直し、使ったことを記録する

   ```sh
   make setup-ops-notification-subscriptions-check PROFILE=<そのアカウントの profile> ENV=<env>
   make setup-ops-notification-resubscribe PROFILE=<break-glass の role の profile> ENV=<env>
   ```

9. 次の 9時（Asia/Tokyo）に、channel に、そのアカウントが置いた Topic と同じ数の心拍が届くことを確かめ（`env/<env>/main.tf` が `notify_global_metric_alarms = true` を渡していなければ1通）、結果を Pull Request に書く。管理アカウントの心拍とは、本文の `env:` で区別する
10. 次の drift の run で、`drift-<env>-workload` が drift なしで終わることを確かめる

取り込みの apply から立ち上げを閉じるまで、同じ構成物を管理アカウントとメンバーアカウントの両方の state が持つ。この間に `usecases/state-backend`・`usecases/deployment-identity`・`modules/s3`・`modules/kms` を変える Pull Request を release へ merge すると、先に昇格した側の apply が当て、他方の plan と drift に差分が出る。この間は、それらを変える Pull Request を merge しない。merge したなら、admin とメンバーの両方へ昇格してから閉じる。2つの呼び出しの片方だけの引数も変えない。それは両方へ昇格しても収まらず、apply のたびに互いを戻し合う。2つの呼び出しを merge の前に比べる検査は無い。立ち上げを閉じる Pull Request は、メンバーの plan が変更なしであることを求めるので、そこで止まる。

### 3.5 立ち上げを閉じる

次がすべて成り立ってから始める。最初の昇格の同じ attempt で両方の root を当てた。その env の承認者と印が無い。両方の root で lock の解除を試した。メンバーの identity root の plan が変更なしである。既定の VPC が残っていない。メンバーへの昇格を待つ identity root の変更が無い。このうち、plan が変更なしであることと、既定の VPC が無いことは、この Pull Request の CI が求める（[ADR-0027](../adr/0027-state-split-by-apply-role.md) 決定6）。

- 管理アカウントの identity root に `removed` block があると、メンバーの identity root の plan の入口の段 `ci-bootstrap-close` が、そのメンバーの plan が変更なしで、取り込んだ `module.state_backend`・`module.deployment_identity`（添字を付けずに呼ぶ）の resource を持つことを求める。満たさなければ、リリース線の gate が `call-terraform-plan-<env>` で落ちる
- 同じ入口の段 `ci-bootstrap-close-vpc` は、そのメンバーを手放す `removed` block があるとき、メンバーの CI の plan の role で、既定で有効な全リージョン（`modules/default-regions`）の既定の VPC を数える。1つでも在るか、読めないリージョンがあれば、同じ gate で落ちる。ログにはリージョンと件数だけが出る。落ちたら、この Pull Request を merge せず、3.3 の手順3 をやり直す。立ち上げを閉じた後に残りに気づいても、`bootstrapping` に戻さない（戻すと `OrganizationAccountAccessRole` の統制まで開く）。
- 管理アカウントの plan の入口の同じ段は、手放す env のメンバーの plan が gate に数えられることを求める。`removed` block のファイルを変えたリリース線宛の Pull Request で gate が走らせる（`.github/settings/checks.json` と `.github/settings/branches.json`）、`plan_env` がその env の required の検査があり、`.makefiles/terraform/operation/ci.mk` に `ci-plan-<env>-identity` があること
- 管理アカウントの plan の入口の同じ段は、`removed` block の有無を問わず、メンバーの構成物（`module.<ユースケース>_<env>` の下）の削除と置換と、`moved` block でその module の外へ移すこと（メンバー同士の module の間も含む）を1件でも含む plan を落とす。手放しは `removed` block の管理からの除外（forget）であり、削除ではない。下の 1 で `removed` block に替えるはずの module が1つでも消えるだけだと、その module の resource は削除として plan に出る。管理アカウントの apply の入口（`ci-apply-admin-identity`）も、当てる直前の plan に同じ削除と移動の判定を掛ける（取り込みと順序は plan の入口だけが見る）
- 管理アカウントの plan の入口の同じ段は、立ち上げを閉じたメンバー（identity root を持ち、一時の module も `removed` block も残らない）のどれかに、`deny-bootstrap-role` がまだ付いていなければ落とす。例外は2つで、通して、ログに env の名前を出す。1つは、変更の全部がその付けの作成である plan。もう1つは、`removed` block が在る間だけの、付けの無いメンバーの全部にその付けを作り、どのメンバーからも外さない plan で、ほかの変更が混ざっていてもよい。付けが戻るまで、その root に変更の在るほかの plan は、次の env を開くものも含めて落ちる。直し方は、下の「閉じたアカウントに `deny-bootstrap-role` が付いていないとき」に在る。管理アカウントの plan と apply の両方の入口は、identity root を持つメンバーからその付けを外す plan を落とすので、閉じた env を `bootstrapping` へ戻さない
- 立ち上げるのは1度に1つの env だけにする。前の env の `removed` block と provider が消える前に次の env を開いた木は、`root-check`（`RT603`）が落とす
- `conftest/hcl/root/decl.json` の `pending_envs` から env を外すのは、その承認者（`bringing_up_reviewers`）と印（`bringing_up`）を外した後にする。どちらかが `pending_envs` に無い env を指す間は、`repo-settings-check` が落とす
- `removed` block の `from` は `module.<ユースケース>_<env>`（`-` は `_`）の module 1つ、`destroy` は `false` にする。管理アカウントの identity root のほかの形の `removed` block は、段が読めずに落とす
- `removed` block がある間（この Pull Request の merge から、3 の後片付けの merge まで）は、そのメンバーの identity root に差分を出す Pull Request と、そのメンバーへの昇格の Pull Request も、同じ段で落ちる。release にそのメンバーへ昇格していない identity root の変更があれば、先に昇格してから閉じる。閉じた後に詰んだら、admin へ昇格する前ならこの Pull Request を revert し、apply の後なら 3 の後片付けを先に merge する

閉じたアカウントに `deny-bootstrap-role` が付いていないとき（だれかが手で外したか、1 の apply が付ける前に止まったとき）は、Pull Request と `admin` への昇格で付け直す（[ADR-0024](../adr/0024-change-delivery-path.md) 決定13）。env を `bootstrapping` へ戻さない。

- だれかが手で外したときと、3 の後片付けの後に付けだけが残ったときは、その Pull Request は、`env/admin/identity` の plan に出るほかの変更を持たない。直す宣言が無ければ、その root のコメントだけを変える。plan に出るのが付けの作成だけで、段のログが env を名指すことを確かめる
- アカウントが Prod に在るなら、付けが無い間は、`conftest/plan/decl.json` の `organization_baseline.prod_without_preview` に `deny-bootstrap-role` の文 `DenyOrganizationAccountAccessRole` が要る（`PLAN-OBT-01`）。消した後なら足し、在れば残し、付けが戻った後に取り除く（`PLAN-OBT-03`）
- 1 の apply が止まり、`removed` block がまだ在るときは、先に、当て終えた項目だけを取り除く。`stateful_protection.allow` のうち state から外れた address（`PLAN-STATE-11`）と、当たっている policy がそのアカウントの break-glass の role をもう例外にしていないなら、文 `DenyUnusedRegions`（`PLAN-OBT-03`）である。文そのものは apply の前から policy に在るので、在ることは手がかりにならない。その Pull Request では、まだ当たっていない項目と、`removed` block と、provider を残す。plan に出るのが、1 の apply がやり残したことと付けの作成だけであることを確かめる。閉じる途中の env については、段のログは、付けを戻すとは述べない。その昇格が、残りを手放して policy を付ける。3 の後片付けは、その後にする
- `removed` block が在る間に、閉じ終えた別の env の付けが無いときは、同じ Pull Request で付け直す。plan には、1 の apply がやり残したことが一緒に出てよい。段のログがその env を名指すことと、plan が、付けの無い env の全部に付けを作ることを確かめる

管理アカウントだけの木から始めた木では、1 と 3 の変更を、入口が作業ツリーに作る。commit はしない。1 は `make setup-member-tree ENV=<env> STAGE=4`、3 は `STAGE=5` である。`CONFIRMED=1` が無ければ、先に人が確かめることを出し、何も書かない。確かめた後に `CONFIRMED=1` を付けてもう一度走らせる。`prd` の段4 には、`organization_baseline.prod_without_preview` の項目が名指す issue の番号 `ISSUE=<番号>` も要る。順は次のとおり。

- 段4 の前に、その env の 3.4 の手順1〜7 を終える。手順8〜10 は待たない。立ち上げを閉じるまで、2つの state が同じリソースを持つためである。手順8〜10 は、次の env を始める前に終える。その env の承認者（`bringing_up_reviewers`）か印（`bringing_up`）が在る間、段4 は何も書かない
- 段4 の Pull Request を `admin` へ昇格し、下の 4 を終えてから段5 を始める
- `dev`・`stg`・`prd` では、段5 は `env/<env>/identity` の払い出しも始める。その Pull Request を先に `admin` へ昇格し、`plan-admin-identity` が変更なしだったことを確かめてから、その env へ昇格する。`prd` では、先に同じ commit を `develop` か `staging` へ昇格し、apply が成功していることが要る（[ADR-0026](../adr/0026-branch-protection-and-required-checks.md) 決定43）。その env の plan には、払い出しの resource の作成と、いま在る plan と apply-identity の role の policy の一覧の更新が出る。その apply の後に、[`service-handoff.md`](service-handoff.md) へ進む

1. 1つの Pull Request で、次を同時に変える。`bootstrapping` から外すだけでは、provider と module が外したアカウントの ID を読めず、identity root の plan が落ちる
   - `bootstrapping` からそのアカウントの env を外す
   - そのアカウントの `module.state_backend_<env>`・`module.deployment_identity_<env>` を、`removed` block（`destroy = false`）に替える
   - そのアカウントの provider から `assume_role` を外し、alias だけを残す。`removed` の管理からの除外にも、state に記録した元の provider の設定が要る。除外はメンバーの API を呼ばないので、引き受けは要らない
   - `env/<env>/identity/imports.tf` の変数 `import_bootstrap` の `default` を `false` に戻す。`true` の間は、`root-check`（`RT403`）がこの Pull Request を落とす
   - alias だけを残した provider を、TFLint は未使用と報告する。未使用の検出の抑止を、理由と、3 の後片付けで消すことを添えて付ける
   - 使う先の無くなる、立ち上げの provider の仕組みを消す。`providers.tf` の locals の `bootstrap_session_kind`・`bootstrap_role`・`bootstrap_role_arns`・`bootstrap_session_names` と、それが読む data source の `aws_caller_identity`・`aws_partition`・`aws_iam_session_context`、`main.tf` の `member_break_glass_arns`、`tests/bootstrap-providers.tftest.hcl` である。新しいメンバーアカウントを立ち上げる変更が、仕組みとテストを戻す（[organization-baseline/ADR-0006](../../usecases/organization-baseline/docs/adr/0006-member-bootstrap-read-role.md)、[deployment-identity/ADR-0005](../../usecases/deployment-identity/docs/adr/0005-enumerated-permissions.md) 決定22）
   - `conftest/hcl/root/decl.json` の `pending_envs` から env を外す。配列が空になるなら、キーごと消す
   - `conftest/plan/decl.json` の `state_backend.instances` の `admin-identity` から、そのアカウントの要素を消す。配列が空になるなら `admin-identity` のキーごと、`instances` が空になるなら `instances` ごと消す
   - `conftest/plan/decl.json` の `stateful_protection.allow` の `admin-identity`（形は [`conftest/plan/README.md`](../../conftest/plan/README.md) の `stateful_protection` の行）に、`removed` にした保護の型の resource の address を、`actions` を `["forget"]` にし、理由を添えて足す。管理からの除外は、許可の宣言が無いと Policy Test（`plan.stateful_protection`）が落とす。閉じ終えた後の変更で、その項目を取り除く
   - `docs/setup/scripts/check-plan-bootstrapping.expected` から、そのアカウントの行を消す。立ち上げの中のアカウントが無くなれば、ファイルごと消す。[`scripts/check-plan.expected`](scripts/check-plan.expected) には、そのアカウントへの `deny-bootstrap-role` の付与（`aws_organizations_policy_attachment.this["deny-bootstrap-role/<env>"]`）を足す
   - アカウントが Prod に在るなら、`conftest/plan/decl.json` の `organization_baseline.prod_without_preview` に、`deny-enable-region` の文 `DenyUnusedRegions`（そのアカウントの break-glass の role の例外が無くなる）と、`deny-bootstrap-role` の文 `DenyOrganizationAccountAccessRole` を、それぞれ理由と issue の番号を添えて足す。どちらも予告の policy を通せず、宣言が無ければ Policy Test（`plan.organization_baseline_transition`）が落ちる。3 の後片付けで取り除く
2. その Pull Request の CI の `plan-admin-identity` が、そのアカウントの resource の削除を示さないことを確かめ、Pull Request に書く（削除と置換が出れば、上の段が落とす）
3. その Pull Request を admin へ昇格して apply した後、すぐに `removed` block、そのアカウントの provider と TFLint の抑止、`stateful_protection.allow` の `admin-identity` の項目、`organization_baseline.prod_without_preview` に足した項目を消す Pull Request を作る。その root のテストから、そのアカウントの mock の provider と、アカウントの ID の差し替えも消す。apply で管理からの除外が済むと、許可の宣言の address が state から無くなり、すべての Pull Request の `plan-admin-identity` が `PLAN-STATE-11` で落ちる。その Pull Request の CI の `plan-admin-identity` が変更なしを示すことを確かめ、Pull Request に書く
4. 1 の Pull Request の admin への昇格の apply の後に、外したアカウントで `OrganizationAccountAccessRole` を引き受けても API が拒まれることを確かめ、Pull Request に書く。break-glass の user は、group の policy が break-glass の role の引き受けだけを許すので、`OrganizationAccountAccessRole` を直に引き受けられない。そのため、管理アカウントの break-glass の role（`/break-glass/<project>-break-glass`。AdministratorAccess を持つ）を経由する。アカウントの ID は [organization-baseline 手順書](organization-baseline.md) の 1 の調べ方で確かめる
   1. 管理アカウントに break-glass の user でコンソールにサインインし、MFA を使う。「ロールの切り替え」で、管理アカウントの `break-glass/<project>-break-glass` へ切り替える
   2. そのセッションで CloudShell を開き、外したアカウントの `OrganizationAccountAccessRole` を引き受ける。引き受けは管理アカウントの側の呼び出しなので、SCP が掛からず通る

      ```sh
      eval "$(aws sts assume-role --role-arn arn:aws:iam::<アカウントの ID>:role/OrganizationAccountAccessRole --role-session-name bootstrap-close-check --query 'Credentials.[AccessKeyId,SecretAccessKey,SessionToken]' --output text | awk '{print "export AWS_ACCESS_KEY_ID="$1" AWS_SECRET_ACCESS_KEY="$2" AWS_SESSION_TOKEN="$3}')"
      ```

   3. `aws sts get-caller-identity --query Arn --output text` が `assumed-role/OrganizationAccountAccessRole/bootstrap-close-check` を返すことを確かめる。`GetCallerIdentity` は SCP で拒めないので、引き受けたことの確かめになる
   4. `aws iam list-account-aliases` が `AccessDenied` で拒まれ、文言に `with an explicit deny in a service control policy` が在ることを確かめる。拒むのは `deny-bootstrap-role` である
   5. `unset AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN` で資格情報を消す。Pull Request には 4 の文言の1行を、アカウントの ID を伏せて書く
