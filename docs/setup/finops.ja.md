> このファイルは `finops.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# finops 手順書

## 1. 設定の概要

手順書をまたぐ順は、[管理アカウントの手順書](admin.md)と[メンバーアカウントの手順書](account.md)が持つ。

アカウントごとに、月次の予算と費用の異常検知を常駐させる（[`usecases/finops/README.md`](../../usecases/finops/README.md)）。設定は、そのアカウントの workload root が finops を呼び、CI が apply して作る。人が行うのは2つで、メンバーアカウントの root が finops を呼ぶ変更を apply するより前の確認と、管理アカウントでの、サービスの費用を見分ける tag の key の有効化と終了である。

| 実施者 | 担当 |
| --- | --- |
| そのアカウントの読み取りの profile を持つ人 | 配線の前の確認 |
| リポジトリの管理者 | root が finops を呼ぶ Pull Request と、key を有効にする・終える Pull Request |
| 管理アカウントの読み取りの profile を持つ人 | 有効化の前後の確認（3.2・3.3） |

finops を配線するメンバーアカウント（security・log-archive・dev・stg・prd）のそれぞれで、そのアカウントの読み取りの profile で 3.1 を行う。管理アカウントは 3.1 の対象にしない。管理アカウントは、bootstrap の構成物の AWS services monitor と subscription を持つのが正しい（[`bootstrap.md`](bootstrap.md) の 2-4、finops/ADR-0001 決定4）。

そのアカウントの workload root が、ops-notification を呼んで apply されていること。finops の通知の宛先は同じアカウントの ops-notification の Topic で、この手順書の入口も、その Topic で見ているアカウントを確かめる。入口は、region を `ENV` の workload root（`env/<ENV>`）の provider の region から読む。その root が無い env では動かない。

## 2. 設定完了後の状態

- finops を配線するメンバーアカウントに、配線の前の時点で、anomaly monitor と anomaly subscription と予算が1つも無い。どれも、この後の finops の apply が作る
- 3.2 の後は、管理アカウントで key `<project>:service` がコスト配分タグとして `Active` で、Cost Explorer がその key で費用を分けられる

## 3. 手順

### 3.1 配線の前に、anomaly monitor と subscription と予算が無いことを確かめる

メンバーアカウントでは、そのデプロイブランチへの merge の前に行う。

1. 次の入口が、すべての項目を `✅`・`❌` で出す。1つでも NG なら NG で終わる

   ```sh
   make setup-finops-preflight-check PROFILE=<そのアカウントの読み取りの profile> ENV=<env>
   ```

   - 資格情報のアカウントに、その env の ops-notification の Topic が在ること。空の一覧はどのアカウントでも返るので、env の名前を持つ Topic で、見ているアカウントを確かめる。無ければ、anomaly と予算の一覧を読まずに NG で終わる
   - anomaly monitor が無いこと。メンバーアカウントの AWS managed monitor は1つまでで、在れば finops の monitor の作成が落ちる。手で作った custom monitor も、配線の前に知るべき残りとして数える
   - anomaly subscription が無いこと
   - 予算が無いこと。同じ名前の予算が在れば finops の予算の作成が落ちる。手で作った別の名前の予算も、配線の前に知るべき残りとして数える

   アカウントの確かめは、その env の名前の Topic が資格情報のアカウントに在ることまでである。同じ project と env の名前の Topic を持つ別のアカウント（作り直す前の古いアカウントなど）の profile を渡した取り違えは、入口では見分けられない。

   入口は読み取りだけを行う。Topic の名前は、入口が `usecases/ops-notification` の Terraform から毎回読む。出力は件数と monitor の種類だけで、アカウントの ID・ARN・名前を出さない。予算の無いアカウントでは、aws CLI は予算の一覧を何も出力せずに終了コード 0 で終わる。入口は `--query` で一覧と続きの token の2つを取り出し、aws CLI が `null` で出す一覧（応答に無い field）を0件として読む。何も出力されなかったときは、0件にせず失敗にする。aws CLI は、知らない field だけの応答と JSON として読めない本文にも同じ `null` を出すので、入口はそれらを予算が無い応答から分けられない。

2. 見出しの行（`# env <env> のアカウントの…`）と項目の行が出ず、入口が `❌` で始まる診断の1行だけを出して終わったときは、確かめられていない。`ENV` に管理アカウント（`admin`）を渡したときは、診断が対象の外と述べる。workload root（`env/<ENV>`）の無い名前を渡したときは、入口は region を読めずに、その root の `backend.tf` が無いという診断で止まる。一覧を読めないか解釈できないときは、資格情報の期限、読み取りの権限（`sns:GetTopicAttributes`・`ce:GetAnomalyMonitors`・`ce:GetAnomalySubscriptions`・`budgets:ViewBudget`）、そのアカウントで Cost Explorer を使えることを見てから、1 をやり直す

3. NG なら配線しない。Topic の行が NG なら、profile が別のアカウントのものか、ops-notification がまだ apply されていない。monitor か subscription か予算の行が NG なら、何が作ったかを確かめ、消すか残すかを決めてから 1 をやり直す。finops は既存の monitor と subscription と予算を取り込まない

### 3.2 サービスの費用を見分ける key を有効にする

組織のどれかのアカウントに tag `<project>:service` を持つ resource ができた後に、管理アカウントで行う。key が請求のデータに現れるまで（最大24時間）は、有効化の API が失敗する（[finops/ADR-0002](../../usecases/finops/docs/adr/0002-separate-service-costs-by-one-tag-key.md) 決定6）。

1. key が現れたことを確かめる。ちょうど1件が返り、`TagKey` が大文字小文字まで一致し、`Status` が `Inactive` であること。一覧が空なら、待ってやり直す。既に `Active` なら、誰が有効にしたかを確かめてから進む。profile には `ce:ListCostAllocationTags` が要る

   ```sh
   aws ce list-cost-allocation-tags --profile <管理アカウントの読み取りの profile> --tag-keys <project>:service
   ```

2. 空きが在ることを確かめる。組織で有効にできる key は500までである。コマンドが失敗して数字が出なければ、先へ進まない

   ```sh
   aws ce list-cost-allocation-tags --profile <管理アカウントの読み取りの profile> --status Active --output json --query 'length(CostAllocationTags)'
   ```

3. `env/admin/identity/main.tf`（deployment-identity）と `env/admin/main.tf`（finops）の両方で `service_cost_tag_active` を `true` にする Pull Request を1つ作り、管理アカウントへ1回で昇格する。identity root が先に apply されるので、workload root が使う前に権限が付く
4. 昇格の plan で、workload root が `aws_ce_cost_allocation_tag` を1つ作るだけであること、identity root が `ce:ListCostAllocationTags` と `ce:UpdateCostAllocationTagsStatus` を足すだけであることを確かめる
5. apply の後に 1 のコマンドをもう一度実行し、`Status` が `Active` であることを確かめる。Provider は、成功した応答の中で API が返す誤りを報せないので、apply が緑であるだけでは有効になったと言えない。`Inactive` のままなら次の plan に差分が出る。1 と 2 を確かめてから apply をやり直す。`Active` になってから24時間以内を目安に、管理アカウントの Cost Explorer でこの tag を group by に選び、新しい費用が分かれて見えることを確かめる
6. identity root が権限を付けた直後に workload root が `AccessDenied` で落ちたなら、伝播の遅れが疑わしい。落ちた job を1回だけ再実行する
7. 有効にする前の費用は、この key で分かれない。要るなら、人が管理アカウントの Billing のコンソールで遡っての反映（backfill）を1回依頼する。CI はその権限を持たない

`service_cost_tag_active` が `true` の間、管理アカウントの apply の role は、ほかのコスト配分タグの状態も変えられる。更新の Action は key で絞れない。

### 3.3 key を終える

resource を削除すると key に `Inactive` が送られ、Cost Explorer は新しい費用をその key で分けなくなる。1つの Pull Request で両方の入力を `false` にしない。identity root が先に apply されるので、workload root が resource を削除する前に権限が無くなる。

1. 1つ目の Pull Request で resource を削除する
   - `env/admin/main.tf` の finops の `service_cost_tag_active` を `false` にする。deployment-identity の側は `true` のまま残す
   - `usecases/finops/internal/cost-allocation/main.tf` から `prevent_destroy` を外す
   - `conftest/plan/decl.json` の `stateful_protection.allow` で、root `admin-workload` の address `module.finops.module.cost_allocation.aws_ce_cost_allocation_tag.service[0]` だけを、理由と `"actions": ["delete"]` を添えて許す。`actions` を書かないと、置換と管理からの除外も通る。型を `protected_types` から外さない
2. 管理アカウントへ昇格し、apply の後に 3.2 の 1 のコマンドで `Status` が `Inactive` であることを確かめる。`Active` のままなら 3 へ進まない。Provider は成功した応答の中の誤りを報せないので、key が有効なまま resource だけが state から消えていることがある。finops の入力を `true` に戻し、`prevent_destroy` を戻し、`stateful_protection.allow` の項目を消す Pull Request を作って apply し、1 からやり直す
3. 2つ目の Pull Request で権限を外し、例外を閉じる
   - `env/admin/identity/main.tf` の deployment-identity の `service_cost_tag_active` を `false` にする
   - `stateful_protection.allow` に足した項目を消し、`prevent_destroy` を戻す
4. 管理アカウントへ昇格し、identity root が2つの Action を外すだけであることを plan で確かめる。`stateful_protection.allow` に項目を残せば次の plan が落ちるが（`PLAN-STATE-11`）、deployment-identity の入力と `prevent_destroy` の戻し忘れを落とす検査は無い。入力を忘れると、すべてのコスト配分タグの状態を変えられる権限が残る
