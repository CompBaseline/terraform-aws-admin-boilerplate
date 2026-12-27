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
- `organization_admin` は、管理アカウントからメンバーを閉じる `organizations:CloseAccount` を拒まれる。SCP `deny-leave-and-close` は、メンバーが自分を閉じる `account:CloseAccount` を拒む（[organization-baseline/ADR-0204](../../usecases/organization-baseline/docs/adr/0204-identity-center-permission-sets.md) 決定3）。どちらも、管理アカウントの root と break-glass の role を止めない。この手順の外で、それらを使ってアカウントを閉じない

## 2. 閉じると何が起こるか

AWS Organizations User Guide（"Close a member account"、"Reopen a member account"、"Monitor the state of your AWS accounts"）、AWS Account Management Reference Guide（"Close an AWS account"）、Organizations の API reference による。始める前に読み直す。

- 要求は裏で処理される。処理の間、アカウントの `State` は `PENDING_CLOSURE` で、アカウントはまだ動く。その後 `CLOSED` になる。古い `Status` の欄は、閉じたアカウントに `SUSPENDED` を示し、廃止の予定なので、`State` を読む
- アカウントは、閉じた日から90日のあいだ組織に残り、その間、アカウント数の上限に数えられる
- 再開できるのは90日以内だけで、管理アカウントから AWS Support へ依頼する。残っていたものの課金がまた始まる。その後は AWS が中身を消し、再開できない
- アカウント ID と、閉じたときのメールは、ほかのアカウントに使えない
- 残っている Reserved Instances と Savings Plans の支払いは続く。AWS Marketplace の購読は取り消されない
- そのアカウントの中で user が作った trail は、閉じる前に消さなければ配信を続けることがある
- 直近の30日間に閉じられる数と、同時に閉じられる数に上限が在る

## 3. 始める前に

次の全部が揃わなければ、ここで止まる。

- 管理基盤の所有者の ADR が、env の廃止を決めている。6つのアカウントは [ADR-0604](../adr/0604-state-split-by-apply-role.md) 決定1 が固定しているので、その決定も変わる
- 同じ決定が、残る env をどう昇格するかを書いている。prd の昇格は、先に dev か stg で成功していることを求め（`.github/settings/branches.json` の `after`）、prd はリリースの起点である
- 4 の部品がすべて作られて昇格しているか、要らない理由を ADR が書いている
- 4 の表を、今の木と照らして読んだ。表が書くのは、書いた時点の木が止まる理由である

## 4. 閉じると決めたときに作る部品

| 部品 | 無いと木が止まる理由 |
| --- | --- |
| 停止したアカウントの OU | `deployment-identity` の入力の検証が、4つの OU の名前だけを受ける。`PLAN-OBP-*` は、その OU へ入れる・出す権限が先に適用されていることを求め、`PLAN-ORG-*` は、各アカウントの OU と各 policy の付け先を `conftest/plan/decl.json` の宣言と照らす |
| アカウントを凍らせる SCP | `PLAN-ORG-04` が、すべての要求を拒む文を落とす。`sts:AssumeRoot` の回復のセッションも拒むからである。SCP は service-linked role に効かないので、凍結だけでは検知と配信は止まらない |
| 停止した OU の policy | Workloads を出たアカウントは、そこに付く SCP と RCP をすべて失う。停止した OU がどれを保つかを決める。RCP `data-perimeter-prod-principals` は Prod の OU の主体を通すので、Prod からの到達を閉じない |
| アカウントの resource の外に置くアカウント ID | 共有するアカウント ID の一覧は、管理しているアカウントから作る。管理から外すと ID も消え、log-archive の root、`deny-enable-region` の例外、`PLAN-ORG-15` がそれを参照できない |
| 過去の操作の記録の読み手 | `ops-ledger` は書き手と読み手を1つの一覧から作り、読み手は廃止するアカウントの中の role である |
| メールの parameter | key が宣言した env と完全に一致しなければならないので、余る key を1つ受ける段が要る |
| アカウントを閉じる主体 | アカウントが state から外れた後なら、書き込みは `ops-migrate` を通せる（[ADR-0601](../adr/0601-change-delivery-path.md) 決定11、[ADR-0606](../adr/0606-out-of-band-aws-operations.md) 決定1）。その権限を持つ role は無く、統制の role へ足すと `PLAN-DIORG-02` が落とす。どの主体が、この1つのアカウントについてだけ持つかを決める |
| StackSets | 2つの StackSet が Root を対象にする。閉じたアカウントでの動きは確かめていない。移した後と閉じた後に、どういう結果を期待するかを決める |

## 5. 順序

1. サービス側へ日付を知らせる。残すデータはサービス側が決めて写す
2. そのアカウントに頼るものを読む。委任管理者、契約と利用の約束（Reserved Instances、Savings Plans）、AWS Marketplace の購読、ドメイン、ほかのアカウントが参照する鍵・リポジトリ・role、証跡の保管庫へ送るもの。閉鎖の上限も読む
3. そのアカウントの中からしか読めないものを写し、ほかのアカウントから読めることを確かめる。管理基盤とサービス側の state、操作の記録である。凍結か閉鎖の後は、そのアカウントの中の role で読めなくなることがある
4. env を昇格の経路から外し、残る env がまだ昇格できることを確かめる。それから、必須の検査、workflow、root の順に外し、資源と state は残す。env の plan が必須の検査である間にアカウントを凍らせると、その plan が落ち、凍結を戻す Pull Request も merge できない
5. 停止した OU と、アカウントを移す権限を先に昇格し、次にその policy を昇格する。RCP は、それだけの昇格で付ける（[organization-baseline/ADR-0101](../../usecases/organization-baseline/docs/adr/0101-organizational-units-and-policies.md) 決定4）。アカウントは、その後の昇格で、検査の宣言と一緒に移す
6. ID が共有の一覧に在る間に、アカウントを証跡の送り元から外す。GuardDuty は、[`audit-evidence.md`](audit-evidence.md) の 6 を最後まで行う。最後の配信が届いただけでは足りない。複製されなかった版が残りうるからである。Config には同じ手順が無いので、閉じると決める変更が作る。組織の trail は変えなくてよい
7. 割当と、アカウントに直接付けた policy を外し、消えたことを読む。別の昇格で、アカウントを Terraform の管理から外す。単独の address への `moved` block、`destroy = false` の `removed` block、その address に限った許可を使う。**閉じる前に行う。** Provider は閉じたアカウントを無いものと読むので、管理したままだと、次の plan が新しいアカウントの作成を示す
8. 次の plan がアカウントの作成を示さないことを確かめる。示す間は進まない
9. 管理基盤の所有者が1つのアカウントを ID で承認し、4 の経路で閉じる。結果が分からなければ、要求を送り直さない。先にアカウントの `State` と操作の記録を読み、それでも分からなければ、止めて承認を取り直す
10. `State` が `CLOSED` になるまで `DescribeAccount` で読む。日付、再開できる最後の日、もう使えないメールを、公開でない場所に記録する
11. このために開けたものを外す。`removed` block の許可は 7 の直後に、メールの parameter の余る key、何も参照しなくなった後の残した ID、閉じる許可も外す

7 より前に戻すときは、アカウントを元の OU へ戻してから 4 を revert する。7 の後は、revert だけをしない。plan が新しいアカウントの作成を示すからである。先に同じ ID のアカウントを import し、plan が作成も置換も示さないことを確かめる。

先に `terraform destroy` で資源を壊さない。アカウントを組織から外さない。前者は状態を持つ資源すべての保護を開け、後者はアカウントから SCP を外す。

sandbox のアカウントの廃止（#2001・#2019・#2033）が、手順 4・7・11 の前例である。その時点の木に対して書いたものなので、そのまま当てない。
