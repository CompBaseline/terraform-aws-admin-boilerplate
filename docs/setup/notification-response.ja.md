> このファイルは `notification-response.md`（正本・英語）の日本語の訳です。直接直さず、正本を直してから合わせます。

# 通知を受けた後の手順書

## 1. 概要

アカウントごとに、基盤系の通知を Slack の channel へ届ける（[`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md)）。この文書は、Slack に届く通知の種類をすべて並べ、届いた後に誰が何をするかを書く。ほかの手順書が持つ手順は、書き写さずに指す。

| 役 | 担当 |
| --- | --- |
| 見る人 | channel を毎日見て、2 の行を探し、最初の読み取りをする |
| 管理基盤の所有者 | 封じ込め・権限の変更・費用を決める。その権限を持つ人に行わせる |
| サービス側 | 自分のサービスの資源を直す |

- 名前と、管理基盤の所有者が答えないときの連絡先は、このリポジトリを使う組織が決める。この文書は持たない
- 管理基盤の側は、何が・どこで・いつ起きたかをサービス側へ伝える。直し方は求めない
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
| `<project>-security-sec-cloudtrail-logs-root-usage` | security | すぐ | 3.1 |
| `<project>-security-sec-cloudtrail-logs-break-glass-sign-in` | security | すぐ | 3.1 |
| `<project>-security-sec-cloudtrail-logs-break-glass-assume-role` | security | すぐ | 3.1 |
| `<project>-security-sec-cloudtrail-logs-break-glass-switch-role` | security | すぐ | 3.1 |
| `<project>-security-sec-cloudtrail-logs-assume-root` | security | すぐ | 3.1 |
| GuardDuty の finding（rule `<project>-security-sec-guardduty`） | security。provider の region だけ | 重さによる（3.2） | 3.2 |
| `<project>-security-sec-guardduty-failed` | security | その日 | 3.3 |
| `<project>-security-sec-guardduty-dlq-sent` | security | その日 | 3.3 |
| `<project>-security-sec-guardduty-dlq-failed` | security | その日 | 3.3 |
| `<project>-security-sec-guardduty-success-rate` | security | その日 | 3.3 |
| `<vault-bucket-name>-delivery-stalled` | log-archive | すぐ | 3.4 |
| `<project>-log-archive-audit-cfg-replication-failed` | log-archive | その日 | 3.5 |
| `<project>-log-archive-audit-cfg-replication-delayed` | log-archive | その日 | 3.5 |
| `<project>-log-archive-audit-gd-replication-<account>-failed` | log-archive | その日 | 3.5 |
| `<project>-log-archive-audit-gd-replication-<account>-delayed` | log-archive | その日 | 3.5 |
| 予算 `<project>-<env>-monthly-cost`、実績が85%を超えた | 全アカウント | その週 | 3.6 |
| 予算 `<project>-<env>-monthly-cost`、実績が100%を超えた | 全アカウント | その週 | 3.6 |
| 予算 `<project>-<env>-monthly-cost`、予測が100%を超えた | 全アカウント | その週 | 3.6 |
| 費用の異常（subscription `<project>-<env>-immediate`） | 全アカウント | その日 | 3.7 |
| heartbeat `<project>-<env>-ops-heartbeat`、毎日 09:00（Asia/Tokyo） | 全アカウント | **届かない**とき、その日 | 3.8 |

- security と log-archive の alarm は、`OK` と `INSUFFICIENT_DATA` も通知する。`OK` は、metric が戻ったことを言う。原因が無くなったことも、対応が終わったことも言わない。対応は `OK` でなく、3 で読んだことで閉じる。`INSUFFICIENT_DATA` では、`ALARM` と同じ読み取りをする
- alarm が `ALARM` の間は、2つ目の事象が起きても通知は増えない。通知の時刻だけでなく、その期間の全体を読む
- このリポジトリの開発に使う組織では、有効化の policy が GuardDuty を止める間、GuardDuty の finding と、GuardDuty の受けの Bucket の複製の alarm は届かない（[`security-tooling.md`](security-tooling.md) の 3.2）。 <!-- sample:line -->
- bootstrap は、管理アカウントに、Slack でなくメールを送る費用の異常の subscription を残す（[`bootstrap.md`](bootstrap.md)）。そのメールは 3.7 と同じに扱う

## 3. 通知ごとにすること

手順がほかを名指さない限り、「送り元」のアカウントの `read_only` の profile で読む。

### 3.1 root・break-glass・`sts:AssumeRoot` が使われた

通知が運ぶのは事象の種類だけである。誰が・どこで・何をしたかは CloudTrail に在る。

1. security のアカウントの Log Group `<project>-security-sec-cloudtrail-logs` で、事象の主体・アカウント・送信元の IP・時刻・操作を読む。通知の時刻から遡って読む。CloudTrail からの配信には時間が掛かる
2. この使用の記録を探す。毎月の試験（[`organization-baseline.md`](organization-baseline.md) の 3.6）、break-glass の role を使う確かめ（[`security-tooling.md`](security-tooling.md)、[`audit-evidence.md`](audit-evidence.md)）、予定した緊急の使用のどれか
3. 主体・時刻・操作の3つとも記録に合えば、その記録に通知を書き足して終える
4. 記録が無いか、3つのうち1つでも合わなければ、4 へ進む。使ったかもしれない人の答えを待たない

### 3.2 GuardDuty の finding が届いた

rule は重さで絞らないので、provider の region の finding はすべて届く。重さの段とその意味は GuardDuty User Guide（"Severity levels of GuardDuty findings"）のものである。急ぎは、このリポジトリが選んだ。

| 重さ | 急ぎ |
| --- | --- |
| Critical（9.0-10.0）、High（7.0-8.9） | すぐ |
| Medium（4.0-6.9） | その日 |
| Low（1.0-3.9） | 週の見直し |
| 読めない | すぐ |

1. finding の種類・重さ・アカウント・資源・時刻を読む。通知から読めなければ、security のアカウントの GuardDuty のコンソールで開く
2. 毎月の試験の sample finding なら、その記録に書き足して終える
3. Critical と High は、4 へ進む
4. Medium は、何が起こしたかと、許された操作かを調べる。どちらかが分からなければ、その資源は侵害されたものとして扱い、4 へ進む
5. 資源がサービスのものなら、種類・資源・時刻・アカウントをサービス側へ伝える。管理基盤のものなら、直し方を管理基盤の所有者が決め、Git を通して直す
6. Low は、週の見直しで、同じ種類か同じ資源の繰り返しを見る

### 3.3 finding を届けられなかった

この4つは、経路が壊れたことを言う。finding が何だったかは言わない。

1. [`security-tooling.md`](security-tooling.md) の 3.1 を行う。経路の全体と、dead-letter queue の message の数を読む
2. 届かなかった finding を、次のとおり読む

   | alarm | finding の在りか |
   | --- | --- |
   | `-dlq-sent` | dead-letter queue に在る。[`security-tooling.md`](security-tooling.md) の 3.3 で読む |
   | `-dlq-failed` | queue には無い。その期間の finding を、security のアカウントの GuardDuty のコンソールで読む |
   | `-failed` | `-dlq-sent` も鳴っていれば、その行のとおり。鳴っていなければ、`-dlq-failed` の行のとおり |
   | `-success-rate` | 試行は失敗したが、再試行で届いたかもしれない。その期間の GuardDuty のコンソールの finding と、Slack に届いたものを比べる |

3. 見つけた finding を、それぞれ 3.2 で扱う
4. 原因が宣言に在れば、Pull Request で直す。誰かが経路を手で変えていたら、4 へ進む

### 3.4 証跡の保管庫への配信が止まった

この alarm は、保管庫の `AWSLogs/` の下に1時間書き込みが無かったことを言う。どちらの側で止まったかは言わない。

1. その1時間の直前に、security か log-archive への昇格か、`protect-log-vault` の変更が在ったかを見る。`protect-log-vault` なら、[`organization-baseline.md`](organization-baseline.md) の 3.7 の終わりに従う
2. trail の側を読む。security のアカウントの CloudTrail のコンソールで、組織の trail が記録中かと、最後の配信のエラーを見る
3. 保管庫の側を読む。[`audit-evidence.md`](audit-evidence.md) の 3 の確認を行い、保管庫の Bucket Policy と鍵の状態を読む
4. このリポジトリの変更が原因なら、それを戻す変更を昇格する
5. 説明のつく変更が無ければ、4 へ進む。trail を止めることは、ほかの操作を隠す手でもある
6. 直した後、次の1時間ごとの評価を待ち、[`audit-evidence.md`](audit-evidence.md) の 3 をもう1度行い、alarm が `OK` であることを確かめる
7. 配信の無かった期間を記録する。この文書は、その期間の記録を取り戻す手順を持たない

### 3.5 保管庫への複製が失敗したか、遅れている

- `-failed`: [`audit-evidence.md`](audit-evidence.md) の 4 を行う
- `-delayed`: 複製が1時間を超えて遅れている
  1. 同じ受けの Bucket の `-failed` が鳴ったかを見る。鳴っていれば、[`audit-evidence.md`](audit-evidence.md) の 4 を行う
  2. 鳴っていなければ、受けの Bucket で、その期間の object の複製の状態を読む。`FAILED` を見つけたときだけ、[`audit-evidence.md`](audit-evidence.md) の 4 へ進む
  3. `PENDING` なら、待って読み直す。翌日も `PENDING` なら、AWS Support に問い合わせるかを管理基盤の所有者が決める

### 3.6 予算を超えた

名前に在るアカウントの `billing` の profile を使う。

1. Cost Explorer で、その月をサービス別と日別に分け、費用が上がったサービスと日を見つける
2. 理由を見つける。予定した変更、使用の増加、残った資源、誰にも覚えの無い使用のどれか
3. 誰にも覚えの無い使用なら、4 へ進む
4. サービス側の資源が原因なら、サービス・日・金額をサービス側へ伝える
5. 予定した変更か使用の増加なら、予算を変えるかを管理基盤の所有者が決める。値は [`usecases/finops/README.md`](../../usecases/finops/README.md) の入力なので、Pull Request で変える

予算は知らせるだけで、何も止めない。月の初めの1回限りの費用で予測が超えることもあるので、動く前に内訳を読む。

### 3.7 費用の異常が見つかった

名前に在るアカウントの `billing` の profile を使う。管理アカウントの monitor はアカウント別に、ほかのアカウントの monitor はサービス別に見る。

1. Cost Anomaly Detection のコンソールで、異常のサービスかアカウント、始まった日、金額を読む
2. 管理アカウントから届いたときは、名指されたアカウントの Cost Explorer を開く
3. 3.6 の手順 2 から続ける

### 3.8 heartbeat が届かない

届いた heartbeat の本文の env を6つのアカウントと照らし、欠けたものについて、[`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md) の「心拍が来なかったときに見るもの」を行う。heartbeat が欠けている間は、そのアカウントのほかの通知も欠けているかもしれない。戻った後に、欠けていた期間のそのアカウントの alarm の状態を読む。

## 4. 侵害を疑うとき

次の順に行う。

1. **証拠を残す。** 通知の時刻と名前を控える。資源を消さず、止めず、記録を消さない
2. **管理基盤の所有者へすぐ知らせる。** 答えが無ければ、組織が決めた相手へ知らせる
3. **読み取りだけで対象を特定する。** アカウント、主体、資格情報の種類、最初に使われてからの操作を読む。組織の trail は、security のアカウントの Log Group `<project>-security-sec-cloudtrail-logs` に在る。その保持期間より古い記録は保管庫に在り、security のアカウントの `audit_reader` の profile で読む（[security-tooling/ADR-0501](../../usecases/security-tooling/docs/adr/0501-audit-evidence-reader-role.md)）
4. **封じ込めは管理基盤の所有者が決め、その権限を持つ人が行う。** 下の表を使う
5. **範囲を読み続ける。** その主体が、ほかの資格情報・role・信頼の policy を作ったか変えたかを読む。していれば、それぞれについて 3 へ戻る
6. **恒久の直しは Git を通す。** 宣言した資源への手での変更は drift として出る。Pull Request で宣言するか、戻す（[ADR-0601](../adr/0601-change-delivery-path.md) 決定13）

| 資格情報 | 止め方 | 注意 |
| --- | --- | --- |
| IAM role のセッション | IAM のコンソールで、その role の "Revoke active sessions" | その時刻より前に出したセッションを、正当なものも含めてすべて拒む。新しいセッションは止まらないので、それを得ている元も止める |
| IAM Identity Center の user | 管理アカウントで、その user の割当と group を外し、有効なセッションを消し、user を無効にする | 発行済みの permission set の role のセッションは動き続ける。この role は IAM のコンソールで編集できないので、そこからは取り消せない。IAM Identity Center User Guide（"Revoke user access"）は、user を名指す SCP の Deny で止める。SCP は管理アカウントに効かない |
| break-glass の IAM user | 管理アカウントで、その user のコンソールのパスワードと MFA の装置を外す | 作業には、もう1つの break-glass の user を使う。その user が既に持つセッションの終わらせ方は確かめていない |
| 管理アカウントの root | root の所有者がパスワードを変え、MFA の装置とメールを確かめる | サインインできなければ AWS Support に連絡する |
| サービスの資源（instance の role、アプリケーションの鍵） | サービス側が止める | サービス側へすぐ知らせる。管理基盤の側が先に止めるかは、管理基盤の所有者が決める |

- 管理アカウントでは `organization_admin` を使う。使えないか、それ自体が疑わしい資格情報なら、break-glass を使う
- メンバーアカウントでは、そのアカウントの break-glass の role を使う。Identity Center は、そこに書き込みの権限を与えない。アカウントの安全側の設定、証跡の保管庫、break-glass の role、Identity Center の role を変えることは、SCP が拒み続ける（[organization-baseline/ADR-0101](../../usecases/organization-baseline/docs/adr/0101-organizational-units-and-policies.md) 決定5）
- root と `sts:AssumeRoot` は最後の手段である（[ADR-0301](../adr/0301-least-privilege-policy.md) 決定19）
- break-glass を使うたびに、時刻と目的を記録する。使えば 3.1 の alarm が鳴り、それを閉じるのはこの記録である
- 表の手順は、このリポジトリのアカウントで試していない

## 5. 記録

通知1つにつき記録を1つ残す。原因が同じなら、まとめて1つでよい。

| 置き場 | 書くこと |
| --- | --- |
| 要る人だけが読める場所。組織が決める | 時刻、通知の名前、読んだもの、したことと決めた人、閉じた理由 |
| 公開のリポジトリの issue | 通知の種類、日付、閉じたこと。主体・アカウント ID・IP アドレス・finding の中身を書かない |

同じ通知が繰り返し届き、そのたびに何もしなくてよいなら、原因か閾値を Pull Request で直す。読まないことに決めない。

## 6. 通知を足すとき

alarm、EventBridge の rule、予算の通知など、ops-notification の Topic への送り手を足す変更は、同じ変更で 2 に行を足す。外す変更は、その行を外す。
