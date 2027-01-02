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
- `organization_admin` は、管理アカウントからメンバーを閉じる `organizations:CloseAccount` を拒まれる。SCP `deny-leave-and-close` は、メンバーが自分を閉じる `account:CloseAccount` を拒む（[organization-baseline/ADR-0007](../../usecases/organization-baseline/docs/adr/0007-identity-center-permission-sets.md) 決定3）。どちらも、管理アカウントの root と break-glass の role を止めない。この手順の外で、それらを使ってアカウントを閉じない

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

- 管理基盤の所有者の ADR が、env の廃止を決めている。6つのアカウントは [ADR-0027](../adr/0027-state-split-by-apply-role.md) 決定1 が固定しているので、その決定も変わる
- 同じ決定が、残る env をどう昇格するかを書いている。prd の昇格は、dev か stg の後にだけ受け付けられる（`.github/settings/branches.json` の `after`）。条件は [ADR-0026](../adr/0026-branch-protection-and-required-checks.md) 決定43 が持つ。prd を廃止するなら、リリースの起点である `release_base` を引き継ぐブランチも名指す
- 4 の部品がすべて作られて昇格しているか、要らない理由を ADR が書いている
- 4 の表を、今の木と照らして読んだ。表が書くのは、書いた時点の木が止まる理由である

## 4. 閉じると決めたときに作る部品

| 部品 | 無いと木が止まる理由 |
| --- | --- |
| 停止したアカウントの OU | `deployment-identity` の入力の検証が、4つの OU の名前だけを受ける。`PLAN-OBP-*` は、その OU へ入れる・出す権限が先に適用されていることを求め、`PLAN-ORG-*` は、各アカウントの OU と各 policy の付け先を `conftest/plan/decl.json` の宣言と照らす |
| アカウントを凍らせる SCP | `PLAN-ORG-04` が、すべての要求を拒む文を落とす。`sts:AssumeRoot` の回復のセッションも拒むからである。SCP は service-linked role に効かないので、凍結だけでは検知と配信は止まらない |
| 停止した OU の policy | Workloads を出たアカウントは、そこに付く SCP と RCP をすべて失う。停止した OU がどれを保つかを決める。RCP `data-perimeter-prod-principals` は Prod の OU の主体を通すので、Prod からの到達を閉じない。prd では、NonProd に付く SCP `data-perimeter-prod-resources` が Prod の OU に在る資源にだけ当たるので、移した後の prd を守らなくなる |
| アカウントの resource の外に置くアカウント ID | 共有するアカウント ID の一覧は、管理しているアカウントから作る。管理から外すと ID も消え、log-archive の root が plan で止まる。`deny-enable-region` と `PLAN-ORG-15` は、一覧でなくアカウントの resource から ID を読むので、それぞれも変える |
| アカウントが finding と記録を出すのを止める手段 | 5 の手順 6 がアカウントを証跡の送り元から外すのは、送り元が止まった後だけである。凍結では止まらず、既に届いた版を読んでも、もう来ないことは分からない |
| 過去の操作の記録の読み手 | `ops-ledger` は書き手と読み手を1つの一覧から作り、読み手は廃止するアカウントの中の role である |
| メールの parameter | key が宣言した env と完全に一致しなければならないので、余る key を1つ受ける段が要る |
| アカウントを閉じる経路と主体 | `ops-migrate` は、state から外した資源へ書き込める（[ADR-0024](../adr/0024-change-delivery-path.md) 決定11、[ADR-0029](../adr/0029-out-of-band-aws-operations.md) 決定1）が、受け付ける操作にアカウントの閉鎖は無い。統制の role にその権限を足すと `PLAN-DIORG-02` が落とす。権限を持つのは管理アカウントの break-glass の role だけで、1つのアカウントに限られていない。経路と、このアカウントに限った主体を決める |
| StackSets | 2つの StackSet が Root を対象にする。閉じたアカウントでの動きは確かめていない。移した後（5 で閉じる前に読む）と閉じた後に、どういう結果を期待するかを決める |

## 5. 順序

1. サービス側へ日付を知らせる。残すデータはサービス側が決めて写す
2. そのアカウントに頼るものを読む。委任管理者、契約と利用の約束（Reserved Instances、Savings Plans）、AWS Marketplace の購読、ドメイン、ほかのアカウントが参照する鍵・リポジトリ・role、証跡の保管庫へ送るもの。閉鎖の上限も読む
3. そのアカウントの中からしか読めないものを写し、ほかのアカウントから読めることを確かめる。管理基盤とサービス側の state、操作の記録である。凍結か閉鎖の後は、そのアカウントの中の role で読めなくなることがある
4. env を昇格の経路から外し、変えた宣言のもとで、残る env をすべて1回ずつ昇格する。prd が残るなら、先行になった env の後に、prd 自身も昇格する。どれも受け付けられて適用されたときにだけ進む。それから、必須の検査、workflow、root の順に外し、資源と state は残す。env の plan が必須の検査である間にアカウントを凍らせると、その plan が落ち、凍結を戻す Pull Request も merge できない
5. 停止した OU と、アカウントを移す権限を先に昇格し、次にその policy を昇格する。RCP は、それだけの昇格で付ける（[organization-baseline/ADR-0002](../../usecases/organization-baseline/docs/adr/0002-organizational-units-and-policies.md) 決定4）、直後に policy と付け先を読み、その後に、残る env すべてで CI の plan と apply が成功したときにだけ進む。アカウントは、その後の昇格で、検査の宣言と一緒に移す。その後、2つの StackSet の結果を読む
6. アカウントが finding と記録を出すのを止め、止まったことを確かめる。確かめられなければここで止まり、受け口、複製の規則、ID をそのまま残す。それから、ID が共有の一覧に在る間に、アカウントを証跡の送り元から外す。GuardDuty は、[`audit-evidence.md`](audit-evidence.md) の 6 を最後まで行う。最後の配信が届いただけでは足りない。複製されなかった版が残りうるからである。Config には同じ手順が無いので、閉じると決める変更が作る。組織の trail は変えなくてよい
7. 割当と、アカウントに直接付けた policy を外し、消えたことを読む。ID を要するものがすべて、残した ID を読むことを確かめる。別の昇格で、アカウントを Terraform の管理から外す。単独の address への `moved` block、`destroy = false` の `removed` block、`conftest/plan/decl.json` の許可の項目を使う。項目には、新しい address、`previous_address`、`actions = ["forget"]` を揃える。address だけの項目は、削除も通してしまう。**閉じる前に行う。** Provider は閉じたアカウントを無いものと読むので、管理したままだと、次の plan が新しいアカウントの作成を示す
8. 次の plan にアカウントの作成が無いことを確かめる。在る間は進まない
9. 管理基盤の所有者が、4 の経路の計画を承認し、承認した計画そのものを、その経路で実行して閉じる。計画は、このアカウントの ID と閉鎖だけを名指す。結果が分からなければ、要求を送り直さない。アカウントの `State` と操作の記録を読み、要求が受け付けられたかが分かるまで止まる。受け付けられていないと分かったときにだけ、計画し直して承認を取り直す
10. `State` が `CLOSED` になるまで `DescribeAccount` で読む。日付、再開できる最後の日、もう使えないメールを、公開でない場所に記録する
11. このために開けたものを外す。`removed` block の許可は 7 の直後に、メールの parameter の余る key、残した ID、閉じる許可も外す。残した ID は、何も参照しなくなってから最後に外す。参照するのは、Config、`ops_envs`、`deny-enable-region` の例外、log-archive の2つの root の退役の一覧である。ID が共有されたまま退役の一覧から env を消すと、その env は finding のアカウントに戻り、ID を先に消すと、2つの root の plan が止まる。そのため、いまの宣言では、どちらの順も通らない。4 の ID を残す部品が、finding のアカウントの集合を、残した ID から切り離す。それまでは、ID と退役の一覧を残す。外す前に、log-archive の2つの root の plan が、アカウントを足し直さないことを確かめる

戻すときは、次の順に行い、まだ進んでいなかった段は飛ばす。

1. 閉鎖を要求したか、受け付けられたかを定める。`State` が `PENDING_CLOSURE` の間と、分からない間は、何も変えない。`ACTIVE` のままでも、要求が受け付けられていない証拠にはならないので、操作の記録も読む。`CLOSED` なら、90日のうちに AWS Support へ再開を依頼し、`ACTIVE` になるのを待つ
2. 7 を済ませていれば、同じ ID のアカウントを import し、plan に作成も置換も無いことを確かめる。revert だけをしない。plan が新しいアカウントの作成を示すからである
3. 6 を始めていれば、証跡の保管庫の受け口、複製の規則、一覧を戻し、それから送り元を戻す
4. アカウントを元の OU へ戻してから、上の順序の手順 4 を revert する

先に `terraform destroy` で資源を壊さない。アカウントを組織から外さない。前者は状態を持つ資源すべての保護を開け、後者はアカウントから SCP を外す。

sandbox のアカウントの廃止（#2001・#2019・#2033）が、手順 4・7・11 の前例である。その時点の木に対して書いたものなので、そのまま当てない。
