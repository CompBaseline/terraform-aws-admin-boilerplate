> このファイルは `notification-response.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# 通知を受けた後の手順書

## 1. 概要

アカウントごとに、基盤系の通知を Slack の channel へ届ける（[`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md)）。この文書は、宣言が Slack へ送る通知の種類をすべて並べ、届いた後に誰が何をするかを書く。ほかの手順書が持つ手順は、書き写さずに指す。

| 役 | 担当 |
| --- | --- |
| 見る人 | channel を毎日見て、2 の行を探し、最初の読み取りをする |
| 管理基盤の所有者 | 封じ込め・権限の変更・費用を決める。その権限を持つ人に行わせる |
| サービス側 | 自分のサービスの資源を直す |

- 名前と、管理基盤の所有者が答えないときの連絡先は、このリポジトリを使う組織が決める。この文書は持たない
- 管理基盤の側は、何が・どこで・いつ起きたかをサービス側へ伝える。管理基盤の側から直し方は指示しない
- 急ぎは、見る人が通知を見つけた時から数える。この文書は当番の体制を約束しない

| 急ぎ | 意味 |
| --- | --- |
| すぐ | 見つけたら、ほかの作業より先に始める |
| その日 | 最初の読み取りを、その日のうちに終える |
| その週 | 最初の読み取りを、その週のうちに終える |
| 週の見直し | 週に1回、まとめて読む |

## 2. 通知の一覧

`<project>` と `<env>` は env の root が渡す値である。6つのアカウントはそれぞれの Topic から送る。channel を共有しているときは、名前でアカウントを見分ける。

| 通知 | 送り元 | 急ぎ | すること |
| --- | --- | --- | --- |
| `<project>-security-sec-cloudtrail-logs-root-usage` | security | すぐ | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[root-usage] --> |
| `<project>-security-sec-cloudtrail-logs-break-glass-sign-in` | security | すぐ | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[break-glass-sign-in] --> |
| `<project>-security-sec-cloudtrail-logs-break-glass-assume-role` | security | すぐ | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[break-glass-assume-role] --> |
| `<project>-security-sec-cloudtrail-logs-break-glass-switch-role` | security | すぐ | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[break-glass-switch-role] --> |
| `<project>-security-sec-cloudtrail-logs-assume-root` | security | すぐ | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[assume-root] --> |
| GuardDuty の finding（rule `<project>-security-sec-guardduty`） | security。provider の region だけ | 重さによる（3.2） | 3.2 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_event_target.this --> |
| `<project>-security-sec-guardduty-failed` | security | その日 | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.count[failed] --> |
| `<project>-security-sec-guardduty-dlq-sent` | security | その日 | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.count[dlq-sent] --> |
| `<project>-security-sec-guardduty-dlq-failed` | security | その日 | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.count[dlq-failed] --> |
| `<project>-security-sec-guardduty-success-rate` | security | その日 | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.success_rate --> |
| `<vault-bucket-name>-delivery-stalled` | log-archive | すぐ | 3.4 <!-- notification: audit-evidence/archive/aws_cloudwatch_metric_alarm.delivery_stalled --> |
| `<project>-log-archive-audit-cfg-replication-failed` | log-archive | その日 | 3.5 <!-- notification: audit-evidence/config_landing/aws_cloudwatch_metric_alarm.replication[failed] --> |
| `<project>-log-archive-audit-cfg-replication-delayed` | log-archive | その日 | 3.5 <!-- notification: audit-evidence/config_landing/aws_cloudwatch_metric_alarm.replication[delayed] --> |
| `<project>-log-archive-audit-gd-replication-<account>-failed` | log-archive | その日 | 3.5 <!-- notification: audit-evidence/guardduty_landing/aws_cloudwatch_metric_alarm.replication[failed] --> |
| `<project>-log-archive-audit-gd-replication-<account>-delayed` | log-archive | その日 | 3.5 <!-- notification: audit-evidence/guardduty_landing/aws_cloudwatch_metric_alarm.replication[delayed] --> |
| 予算 `<project>-<env>-monthly-cost`、実績が85%を超えた | 全アカウント | その週 | 3.6 <!-- notification: finops/budget/aws_budgets_budget.this[ACTUAL-85] --> |
| 予算 `<project>-<env>-monthly-cost`、実績が100%を超えた | 全アカウント | その週 | 3.6 <!-- notification: finops/budget/aws_budgets_budget.this[ACTUAL-100] --> |
| 予算 `<project>-<env>-monthly-cost`、予測が100%を超えた | 全アカウント | その週 | 3.6 <!-- notification: finops/budget/aws_budgets_budget.this[FORECASTED-100] --> |
| 費用の異常（subscription `<project>-<env>-immediate`）、影響が宣言した USD の額以上かつ40%以上 | 全アカウント | その日 | 3.7 <!-- notification: finops/cost_anomaly/aws_ce_anomaly_subscription.this --> |
| heartbeat `<project>-<env>-ops-heartbeat`、毎日 09:00（Asia/Tokyo） | 全アカウント | **届かない**とき、その日 | 3.8 <!-- notification: ops-notification/heartbeat/aws_scheduler_schedule.this --> |

- security と log-archive の alarm は、`OK` と `INSUFFICIENT_DATA` も通知する。`OK` は、alarm の条件に当たらなくなったことを言い、alarm によっては欠測も含む。原因が無くなったことも、対応が終わったことも言わない。対応は `OK` でなく、3 で読んだことで閉じる。`INSUFFICIENT_DATA` では、`ALARM` と同じ読み取りをする
- alarm が `ALARM` の間は、2つ目の事象が起きても通知は増えない。通知の時刻だけでなく、その期間の全体を読む
- このリポジトリの開発に使う組織では、有効化の policy が GuardDuty を止める間、新しい finding は作られず、書き出されない。GuardDuty の行は、新しい finding では鳴らない（[`security-tooling.md`](security-tooling.md) の 3.2）。 <!-- sample:line -->
- Slack への到達と表示を確かめたのは、ほかの手順書が試すものだけである。表の行は、宣言が送ることを言い、見えたことを言わない
- bootstrap は、管理アカウントに、Slack でなくメールを送る費用の異常の subscription を残す（[`bootstrap.md`](bootstrap.md)）。そのメールは 3.7 と同じに扱う

## 3. 通知ごとにすること

手順がほかを名指さない限り、「送り元」のアカウントの `read_only` の profile で読む。確認の入口は、鳴っている alarm の行を `❌` にし、0 でない終了コードで終わる。ここでは想定どおりなので、ほかの行を読んで先へ進む。

### 3.1 root・break-glass・`sts:AssumeRoot` が使われた

通知が運ぶのは事象の種類だけである。誰が・どこで・何をしたかは CloudTrail に在る。失敗した使用でも同じ alarm が鳴る。

1. security のアカウントの Log Group `<project>-security-sec-cloudtrail-logs` で、alarm の対象の期間に在る、その種類の事象をすべて読む。CloudTrail からの配信には時間が掛かるので、通知の時刻から遡って読む。事象ごとに、主体、対象のアカウントと role、時刻、操作、送信元の IP、結果を読む
2. 事象が無ければ、alarm の状態を直接変える試験（[`security-tooling.md`](security-tooling.md) の 3.9）の記録を探す。alarm の履歴に、変えた理由が在る。履歴と記録が合えば終える。合わなければこの文書の 4 へ進む
3. 事象ごとに記録を探す。毎月の試験（[`organization-baseline.md`](organization-baseline.md) の 3.6）、break-glass の role を使う確かめ（[`security-tooling.md`](security-tooling.md)、[`audit-evidence.md`](audit-evidence.md)）、予定した緊急の使用のどれか
4. すべての事象が、主体、対象のアカウントと role、時刻、操作、結果で記録に合えば、その記録に通知を書き足して終える
5. 1つでも合わなければ、この文書の 4 へ進む。使ったかもしれない人の答えを待たない

### 3.2 GuardDuty の finding が届いた

rule は重さで絞らない。抑制の rule が archive した finding は届かない。重さの段とその意味は GuardDuty User Guide（"Severity levels of GuardDuty findings"）のものである。急ぎは、このリポジトリが選んだ。

| 重さ | 急ぎ |
| --- | --- |
| Critical（9.0-10.0）、High（7.0-8.9） | すぐ |
| Medium（4.0-6.9） | その日 |
| Low（1.0-3.9） | 週の見直し |
| 読めない | すぐ |

1. finding の種類・重さ・アカウント・資源・時刻を読む。通知から読めなければ、security のアカウントの GuardDuty のコンソールで開く
2. 毎月の試験の sample finding なら、その記録に書き足して終える
3. Critical と High は、この文書の 4 へ進む
4. Medium は、何が起こしたかと、許された操作かを調べる。どちらかが分からなければ、その資源は侵害されたものとして扱い、この文書の 4 へ進む
5. 資源がサービスのものなら、種類・資源・時刻・アカウントをサービス側へ伝える。管理基盤のものなら、直し方を管理基盤の所有者が決め、Git を通して直す
6. Low は、週の見直しで、同じ種類か同じ資源の繰り返しを見る

### 3.3 finding を届けられなかった

この4つは、EventBridge から Topic までの経路が壊れたことを言う。finding が何だったかは言わない。Topic より後の、Chatbot と Slack での失敗は見ない。

1. 直るのを待たない。security のアカウントの GuardDuty のコンソールで、provider の region の finding を読み、Slack に届いたものと ID で照らす。時刻は Slack でなく CloudWatch の alarm の履歴から取る。通知そのものが欠けることがあるからである。この失敗で4つの alarm のそれぞれが `ALARM` か `INSUFFICIENT_DATA` に入った時刻を比べ、そのうち最も早い時刻の、2日前から読む。EventBridge は最大24時間再試行するので、finding は alarm より古いことがある。届かなかったものを、それぞれ 3.2 で扱う。4つのどれが鳴っても、この方法で足りる
2. [`security-tooling.md`](security-tooling.md) の 3.1 を行い、経路のどこが壊れたかを見つける。`ALARM` の alarm の行は `❌` になる
3. dead-letter queue に message が在ると出たら、[`security-tooling.md`](security-tooling.md) の 3.3 で、補助の証拠として読む。一時の `terraform_plan` の profile が要る。1回に読むのは最大10件で、消さないので、同じ message がまた出ることがある。読んだものを全部だと思わない。手順 1 の始まりより古い事象が message に在れば、その時刻から照らし直す
4. 原因が宣言に在れば、Pull Request で直す。誰かが経路を手で変えていたら、この文書の 4 へ進む

`-success-rate` は試行を数えるので、再試行で届いたかもしれない。`-dlq-failed` は、finding が queue にも無いことを言う。

### 3.4 証跡の保管庫への配信が止まった

この alarm は、保管庫の `AWSLogs/` の下に1時間書き込みが無かったか、metric が欠けていることを言う。どちらの側で止まったかは言わない。

1. その1時間の直前に、security か log-archive への昇格か、SCP `protect-log-vault` の変更が在ったかを見る。その SCP が変わったときだけ、[`organization-baseline.md`](organization-baseline.md) の 3.7 の終わりに従う
2. trail の側を読む。security のアカウントの CloudTrail のコンソールで、組織の trail が記録中かと、最後の配信のエラーと配信の時刻を見る
3. 保管庫の側を読む。保管庫の Bucket Policy と鍵の状態を見る。[`audit-evidence.md`](audit-evidence.md) の 3 も保管庫を読む。alarm が鳴っている間、その alarm の行は `❌` になる
4. このリポジトリの変更が原因なら、それを戻す変更を昇格する
5. 説明のつく変更が無ければ、この文書の 4 へ進む。trail を止めることは、ほかの操作を隠す手でもある
6. 直した後、CloudTrail のコンソールで trail の最後の配信の時刻が直した後であることと、保管庫に、`LastModified` が直した後の、組織の trail の object が在ることを確かめる。[`audit-evidence.md`](audit-evidence.md) の 3 ではこれが分からない。trail については古さを問わず object を1つ読むだけで、`SINCE` も当たらない
7. 次の1時間ごとの評価を待ち、alarm が `OK` であることを確かめる
8. 配信の無かった期間を記録する。この文書は、その期間の記録を取り戻す手順を持たない

### 3.5 保管庫への複製が失敗したか、遅れている

複製のルールごとに、alarm が1組在る。GuardDuty の受けの Bucket は finding のアカウントごとにルールを持つので、Bucket でなく、alarm の名前の `<account>` までで照らす。

- `-failed`: [`audit-evidence.md`](audit-evidence.md) の 4 を行う。原因を直すことから始まる
- `-delayed`: 複製が1時間を超えて遅れている
  1. 同じルールの metric `OperationsFailedReplication` を、その期間について読む。失敗が在れば、[`audit-evidence.md`](audit-evidence.md) の 4 を行い、alarm が鳴ったことという条件は満たしたものとして扱う。`-failed` の状態と通知では分からない。alarm は、欠測の間は最後の状態のままで、`ALARM` の間は通知し直さない
  2. 失敗が無ければ、ルールの prefix の下で、その期間の版の複製の状態を、現行も非現行も読む
  3. `PENDING` なら、待って読み直す。翌日も `PENDING` なら、AWS Support に問い合わせるかを管理基盤の所有者が決める
  4. metric に失敗が無いのに `FAILED` を見つけたら、job を作らない。管理基盤の所有者へ知らせる。metric に失敗が出ておらず、job の入口も `FAILED` の版が在るかを確かめないからである

### 3.6 予算を超えた

1. 名前に在るアカウントの `billing` の profile で Cost Explorer を開く。管理アカウントの予算は組織の全体を見るので、先に連結アカウント別に分け、それからそのアカウントのサービスを読む
2. その月をサービス別と日別に分け、費用が上がったサービスと日を見つける
3. 理由を見つける。予定した変更、使用の増加、残った資源、誰にも覚えの無い使用のどれか
4. 誰にも覚えの無い使用なら、この文書の 4 へ進む
5. サービス側の資源が原因なら、サービス・日・金額をサービス側へ伝える
6. 予定した変更か使用の増加なら、予算を変えるかを管理基盤の所有者が決める。値は [`usecases/finops/README.md`](../../usecases/finops/README.md) の入力なので、Pull Request で変える

予算は知らせるだけで、何も止めない。月の初めの1回限りの費用で予測が超えることもあるので、動く前に内訳を読む。

### 3.7 費用の異常が見つかった

送ったアカウントの `billing` の profile を使い、Cost Anomaly Detection のコンソールで異常を読む。

| 届き方 | monitor の分け方 | 最初にすること |
| --- | --- | --- |
| Slack、管理アカウントから | 連結アカウント別 | 名指されたアカウントを読み、Cost Explorer でそのアカウントのサービスを読む |
| Slack、ほかのアカウントから | サービス別 | 名指されたサービスを読む |
| メール、管理アカウントから | サービス別。組織の全体 | 名指されたサービスを読み、Cost Explorer でそのサービスを連結アカウント別に分ける |

その後、3.6 の手順 2 から続ける。どのアカウントの費用も管理アカウントから読める。メンバーアカウントの `billing` の profile に切り替えるのは、そのアカウント自身の見え方が要るときだけである。

### 3.8 heartbeat が届かない

1. 届いた heartbeat の本文の env と region を6つのアカウントと照らし、欠けた組を見つける。どのアカウントも provider の region から1つ送る。env の root が `notify_global_metric_alarms = true` とするアカウントは、us-east-1 からも1つ送る
2. そのアカウントについて、[`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md) の "What to check when the heartbeat does not arrive"（心拍が来なかったときに見るもの）を行う。確かめは読むだけである。購読の付け直しは書き込みなので、管理アカウントでは `organization_admin` を、メンバーアカウントではそのアカウントの break-glass の role を持つ人に渡す（[`ops-notification.md`](ops-notification.md) の 3.4）
3. heartbeat が欠けている間は、そのアカウントの同じ region を通るほかの通知も欠けているかもしれず、後から送り直されない。欠けていた期間について、その元を読む。us-east-1 なら、us-east-1 の alarm の履歴を読む。provider の region なら、そのアカウントの alarm の履歴、`billing` の profile で予算と費用の異常、security のアカウントでは 3.3 の手順 1 のとおり GuardDuty の finding を読む。始まりは、そのアカウントとその region から最後に届いた heartbeat の2日前とし、1度も届いていなければ、最初に届くはずだった時刻の2日前とする。ほかの region の heartbeat は、この region について何も示さない

## 4. 侵害を疑うとき

次の順に行う。

1. **証拠を残す。** 通知の時刻と名前を控える。資源を消さず、止めず、記録を消さない
2. **管理基盤の所有者へすぐ知らせる。** 答えが無ければ、組織が決めた相手へ知らせる
3. **読み取りだけで対象を特定する。** アカウント、主体、資格情報の種類、最初に使われてからの操作を読む。組織の trail は、security のアカウントの `read_only` の profile で、Log Group `<project>-security-sec-cloudtrail-logs` を読む。保管庫の本文が要るときだけ、security のアカウントの `audit_reader` の profile から `<project>-security-sec-audit-reader` を引き受ける（[security-tooling/ADR-0501](../../usecases/security-tooling/docs/adr/0501-audit-evidence-reader-role.md)）。どちらも、それぞれの env の root が宣言した日数だけ記録を持つ。保管庫により古い記録が在るとは限らず、在るのは配信されたものだけである。人が保管庫の本文を読めることは、実環境で確かめていない
4. **封じ込めは管理基盤の所有者が決め、その権限を持つ人が行う。** 下の表を使う。複数の人か job が共有する role を止める前に、ほかに誰がセッションを持ち、何が一緒に止まるかを読む
5. **範囲を読み続ける。** その主体が、ほかの資格情報・role・信頼の policy を作ったか変えたかを読む。していれば、それぞれについて 3 へ戻る
6. **恒久の直しは Git を通す。** 宣言した資源への手での変更は drift として出る。Pull Request で宣言するか、戻す（[ADR-0601](../adr/0601-change-delivery-path.md) 決定13）

| 資格情報 | 止め方 | 行う人 | 残るもの |
| --- | --- | --- | --- |
| メンバーアカウントに在る、管理基盤が持つ IAM role（例: CI の role）。アプリケーションの role、Identity Center の role、次の行の role は含まない | IAM のコンソールで、その role の "Revoke active sessions" | そのアカウントの break-glass の role | その時刻より前に出したセッションを、正当なものも含めてすべて拒む。新しいセッションは止まらないので、それを得ている元も止める |
| 管理アカウントの CI の role | 同じ | 管理アカウントの break-glass の role。`organization_admin` は拒まれる | 同じ。管理アカウントの CI が止まる |
| 管理アカウントの break-glass の role | 先に、引き受けた break-glass の user に `AWSDenyAll` を付ける（break-glass の IAM user の行のとおり）。それから、その role の "Revoke active sessions" を行い、`AWSDenyAll` がまだ付いていることを確かめる | `organization_admin` | もう1つの break-glass の user のセッションも拒まれ、その user は引き受け直す。この手順をしなければ、前に得たセッションは1時間以内に切れる |
| メンバーアカウントの break-glass の role | 引き受けた break-glass の user を止める（break-glass の IAM user の行） | その行のとおり | SCP `protect-governance-roles` が、アカウントの中からのセッションの取り消しを拒む。user を止める前に得たセッションは、1時間以内に切れる |
| SCP が守るほかの role: メンバーアカウントの bootstrap の読み取りの role と StackSets の実行の role、log-archive の証跡の保管庫の role | ここに手順は無い。管理基盤の所有者が決める | - | SCP `protect-governance-roles` と `protect-log-vault` が、そのアカウントの break-glass の role による変更を拒む |
| security に在る、CloudTrail が Log Group へ書く role と、Config の集約の role | ここに手順は無い。管理基盤の所有者が決める | - | セッションの取り消しは、サービスが role を引き受け直すまで、検知か配信を途切れさせることがある。信頼の policy がサービスを通さなくなれば、戻すまで引き受け直せず、検知か配信が止まることがある。これらの role を守るために書かれた SCP `deny-detection-stop` は付いていないので、当てにしない |
| break-glass の IAM user | 管理アカウントで、先に AWS 管理の policy `AWSDenyAll` をその user に付ける。それから、コンソールのパスワードと MFA の装置を外す | `organization_admin` か、もう1つの break-glass の user が引き受けた、管理アカウントの break-glass の role | IAM は policy を要求ごとに評価するので、user 自身のセッションと、新しい role のセッションは、数分で止まる見込みである。確かめてはいない。封じ込めたと言う前に、`organization_admin` が、管理アカウントの break-glass の role の行のとおり、その role のセッションも取り消す。その role のセッションは、付けた policy を外せるからである。trail の証拠に使うのは、policy を付けた後の、その user による break-glass の role の `AssumeRole` で、エラーが identity-based policy の explicit deny を示すものだけである。ほかの要求は、別の理由で拒まれることがある。無ければ、見続ける。既に得た role のセッションは動き続ける。その role の行を見る |
| IAM Identity Center の user と、その permission set の role のセッション | 管理アカウントで、その user への直接の割当を外し、group から抜き、user を無効にし、有効なセッションを消す。外部の IdP を使うなら、group の変更と user の無効化は IdP で行う。そうしないと、次の同期で戻る | `organization_admin` か、管理アカウントの break-glass の role。外部の IdP を使うなら、それを管理する人も | 発行済みの permission set の role のセッションは、期限まで動き続ける。どれが残るかを管理基盤の所有者へ知らせ、期限まで何をするかを読み続ける。IAM Identity Center User Guide（"Revoke user access"）は、user を名指す SCP の Deny で止める。ここの SCP にその文は無いので、Git を通す新しい変更になる。条件と効き目は確かめておらず、管理アカウントには効かない |
| 管理アカウントの root | パスワードを変え、MFA の装置とメールを確かめる | root の所有者 | サインインできなければ AWS Support に連絡する |
| サービスの資源（instance の role、アプリケーションの鍵） | サービス側が決める | サービス側。管理基盤の側が先に止めるかは、管理基盤の所有者が決める | サービス側へすぐ知らせる |

- 疑わしい資格情報を作業に使わない。それが `organization_admin` なら break-glass を使う
- メンバーアカウントでは、Identity Center は書き込みの権限を与えない。break-glass の role を使うが、アカウントの安全側の設定、証跡の保管庫、break-glass の role と Identity Center の role を変えることは、SCP が拒み続ける（[organization-baseline/ADR-0101](../../usecases/organization-baseline/docs/adr/0101-organizational-units-and-policies.md) 決定5）
- root と `sts:AssumeRoot` は最後の手段である（[ADR-0301](../adr/0301-least-privilege-policy.md) 決定19）
- break-glass を使うたびに、user、対象のアカウントと role、時刻、操作、結果、目的を記録する。使えば 3.1 の alarm が鳴り、3.1 の手順 4 がこれらを事象と照らす。毎月の試験とほかの確かめでも、同じ項目をその記録に足す。alarm の試験では、alarm の名前と、状態を変えた時刻を記録する
- 表の手順は、このリポジトリのアカウントで試していない

## 5. 記録

通知1つにつき記録を1つ残す。原因が同じなら、まとめて1つでよい。

| 置き場 | 書くこと |
| --- | --- |
| 要る人だけが読める場所。組織が決める | 時刻、通知の名前、読んだもの、したことと決めた人、閉じた理由 |
| 公開のリポジトリの issue | 通知の種類、日付、閉じたこと。主体・アカウント ID・IP アドレス・finding の中身を書かない |

同じ通知が繰り返し届き、そのたびに何もしなくてよいなら、原因か閾値を Pull Request で直す。読まないことに決めない。

## 6. 通知を足すとき

alarm、EventBridge の rule、予算の通知など、ops-notification の Topic への送り手を足す変更は、同じ変更で 2 に行を足す。外す変更は、その行を外す。行の印は、それを送る resource を名指し、`make notification-response-lint` が行と宣言を照らす。
