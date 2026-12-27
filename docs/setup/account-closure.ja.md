> このファイルは `account-closure.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# アカウントの閉鎖の手順書

## 1. 概要

この文書は、1つの env のアカウントを廃止して閉じる順序を決め、先に要るものを名指す。**今の木では、最後まで通せない。** 4 の部品は無く、アカウントを閉じると決める変更が作る。この手順で閉じたアカウントは無い。

| 実施者 | 担当 |
| --- | --- |
| 管理基盤の所有者 | env の廃止を決め、閉じる1つのアカウントを承認する |
| リポジトリの管理者 | env を外す Pull Request と、前後の読み取り |
| サービス側 | 残すデータを決め、写す |

- 対象: dev・stg・prd のアカウント
- unsupported: security と log-archive のアカウント、管理アカウント。ほかのアカウントが、検知・証跡・組織そのものをこれらに頼る
- `organization_admin` は `organizations:CloseAccount` を拒まれ、メンバーには SCP `deny-leave-and-close` がそれを拒む（[organization-baseline/ADR-0204](../../usecases/organization-baseline/docs/adr/0204-identity-center-permission-sets.md) 決定3）。どちらも、管理アカウントの root と break-glass の role を止めない。この手順の外で、それらを使ってアカウントを閉じない

## 2. 閉じると何が起こるか

AWS Organizations User Guide（"Close a member account"）、AWS Account Management Reference Guide（"Close an AWS account"）、`CloseAccount` の API reference による。始める前に読み直す。

- アカウントは `SUSPENDED` になり、90日のあいだ組織に残る。その間、アカウント数の上限に数えられる
- 再開できるのは90日以内だけで、残っていたものの課金がまた始まる。その後は AWS が中身を消し、再開できない
- アカウント ID と、閉じたときのメールは、ほかのアカウントに使えない
- 残っている Reserved Instances と Savings Plans の支払いは続く。AWS Marketplace の購読は取り消されない
- そのアカウントの中で user が作った trail は、閉じる前に消さなければ配信を続けることがある
- 30日の間に閉じられる数と、同時に閉じられる数に上限が在る

## 3. 始める前に

次の全部が揃わなければ、ここで止まる。

- 管理基盤の所有者の ADR が、env の廃止を決めている。6つのアカウントは [ADR-0604](../adr/0604-state-split-by-apply-role.md) 決定1 が固定しているので、その決定も変わる。prd なら、リリースの起点を何に替えるかも決める
- 4 の部品がすべて作られて昇格しているか、要らない理由を ADR が書いている
- 4 の表を、今の木と照らして読んだ。表が書くのは、書いた時点の木が止まる理由である

## 4. 閉じると決めたときに作る部品

| 部品 | 無いと木が止まる理由 |
| --- | --- |
| 停止したアカウントの OU | `deployment-identity` の入力の検証が、4つの OU の名前だけを受ける |
| アカウントを凍らせる SCP | `PLAN-ORG-04` が、すべての要求を拒む文を落とす。`sts:AssumeRoot` の回復のセッションも拒むからである |
| 停止した OU の RCP | RCP `data-perimeter-prod-principals` は Prod の OU の主体を通すので、停止した OU に付けると Prod からの到達が残る。NonProd を Prod から遠ざける SCP `data-perimeter-prod-resources` は Prod の OU のパスで当たるので、その OU を出た prd のアカウントを守らなくなる |
| env を並べる SCP | `deny-enable-region` の例外が5つのメンバーの env を名指し、`PLAN-ORG-15` がその数を固定する |
| アカウント ID の一覧 | log-archive の root が、管理アカウントの共有する一覧ですべての env を引くので、1つ欠けると落ちる |
| 過去の操作の記録の読み手 | `ops-ledger` は書き手と読み手を1つの一覧から作るので、env を外すと、過去の記録の読み手も外れる |
| メールの parameter | key が宣言した env と完全に一致しなければならないので、余る key を1つ受ける段が要る |
| アカウントを閉じる経路 | 閉鎖は直接の書き込みなので、[ADR-0601](../adr/0601-change-delivery-path.md) 決定11 の例外と、承認した ID と照らし、結果が分からないときに再実行できる入口が要る |
| StackSets | 2つの StackSet が Root を対象にする。閉じたアカウントでの動きは確かめていない |

## 5. 順序

1. サービス側へ日付を知らせる。残すデータはサービス側が決めて写す
2. そのアカウントに頼るものを読む。委任管理者、契約と予約、AWS Marketplace の購読、ドメイン、ほかのアカウントが参照する鍵・リポジトリ・role、証跡の保管庫へ送るもの。閉鎖の上限も読む
3. env の CI と root を宣言から外し、資源と state は残す。env の plan が必須の検査である間にアカウントを凍らせると、その plan が落ち、凍結を戻す Pull Request も merge できない
4. アカウントを停止した OU へ移す。戻すときは、OU を戻してから 3 を revert する
5. そのアカウントから finding が出なくなり、最後の配信が保管庫に届いたことを確かめてから、証跡の送り元から外す。確かめられなければ、閉じた後に行う
6. 割当と、アカウントに直接付けた policy を外す。消えたことを読む。別の昇格で、`removed` block と、その address に限った許可で、アカウントを Terraform の管理から外す。**閉じる前に行う。** Provider は閉じたアカウントを無いものと読むので、管理したままだと、次の plan が新しいアカウントを作る
7. 管理基盤の所有者が1つのアカウントを ID で承認し、4 の経路で閉じる
8. 状態が `SUSPENDED` であることを読む。日付、再開できる最後の日、もう使えないメールを、公開でない場所に記録する
9. このために開けたものを外す。`removed` block の許可は 6 の直後に、メールの parameter の余る key と、閉じる許可も外す

先に `terraform destroy` で資源を壊さない。アカウントを組織から外さない。前者は状態を持つ資源すべての保護を開け、後者はアカウントから SCP を外す。

sandbox のアカウントの廃止（#2001・#2019・#2033）が、手順 3・6・9 の前例である。その時点の木に対して書いたものなので、そのまま当てない。
