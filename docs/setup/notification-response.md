# Notification response runbook

## 1. Overview

Each account delivers platform notifications to a Slack channel ([`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md)). This document lists every kind of notification the declarations send to Slack, and says who does what after one arrives. Where another runbook already owns the procedure, this document only points to it.

| Role | Responsibility |
| --- | --- |
| Watcher | Looks at the channel every day, finds the row in 2, and does the first reading |
| Platform owner | Decides containment, permission changes and spending. Has someone who holds the permission carry it out |
| Service side | Fixes the resources of its own service |

- The organization that uses this repository fills in the names, and the person to contact when the platform owner does not answer. This document does not hold them
- The platform side tells the service side what happened, where and when. It does not tell the service side how to fix it
- Urgency counts from when the watcher sees the notification. This document does not promise an on-call rotation

| Urgency | Meaning |
| --- | --- |
| At once | Start when you see it, ahead of other work |
| Same day | Finish the first reading by the end of the day |
| Same week | Finish the first reading by the end of the week |
| Weekly review | Read them together once a week |

## 2. Notifications

`<project>` and `<env>` are the values the env root passes. All six accounts send from their own Topic. When they share one channel, tell the account by the name.

| Notification | Sent from | Urgency | What to do |
| --- | --- | --- | --- |
| `<project>-security-sec-cloudtrail-logs-root-usage` | security | At once | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[root-usage] --> |
| `<project>-security-sec-cloudtrail-logs-break-glass-sign-in` | security | At once | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[break-glass-sign-in] --> |
| `<project>-security-sec-cloudtrail-logs-break-glass-assume-role` | security | At once | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[break-glass-assume-role] --> |
| `<project>-security-sec-cloudtrail-logs-break-glass-switch-role` | security | At once | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[break-glass-switch-role] --> |
| `<project>-security-sec-cloudtrail-logs-assume-root` | security | At once | 3.1 <!-- notification: security-tooling/log_group/aws_cloudwatch_metric_alarm.this[assume-root] --> |
| GuardDuty finding (rule `<project>-security-sec-guardduty`) | security, provider region only | By severity (3.2) | 3.2 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_event_target.this --> |
| `<project>-security-sec-guardduty-failed` | security | Same day | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.count[failed] --> |
| `<project>-security-sec-guardduty-dlq-sent` | security | Same day | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.count[dlq-sent] --> |
| `<project>-security-sec-guardduty-dlq-failed` | security | Same day | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.count[dlq-failed] --> |
| `<project>-security-sec-guardduty-success-rate` | security | Same day | 3.3 <!-- notification: security-tooling/finding_notification/aws_cloudwatch_metric_alarm.success_rate --> |
| `<vault-bucket-name>-delivery-stalled` | log-archive | At once | 3.4 <!-- notification: audit-evidence/archive/aws_cloudwatch_metric_alarm.delivery_stalled --> |
| `<project>-log-archive-audit-cfg-replication-failed` | log-archive | Same day | 3.5 <!-- notification: audit-evidence/config_landing/aws_cloudwatch_metric_alarm.replication[failed] --> |
| `<project>-log-archive-audit-cfg-replication-delayed` | log-archive | Same day | 3.5 <!-- notification: audit-evidence/config_landing/aws_cloudwatch_metric_alarm.replication[delayed] --> |
| `<project>-log-archive-audit-gd-replication-<account>-failed` | log-archive | Same day | 3.5 <!-- notification: audit-evidence/guardduty_landing/aws_cloudwatch_metric_alarm.replication[failed] --> |
| `<project>-log-archive-audit-gd-replication-<account>-delayed` | log-archive | Same day | 3.5 <!-- notification: audit-evidence/guardduty_landing/aws_cloudwatch_metric_alarm.replication[delayed] --> |
| Budget `<project>-<env>-monthly-cost`, actual over 85% | Every account | Same week | 3.6 <!-- notification: finops/budget/aws_budgets_budget.this[ACTUAL-85] --> |
| Budget `<project>-<env>-monthly-cost`, actual over 100% | Every account | Same week | 3.6 <!-- notification: finops/budget/aws_budgets_budget.this[ACTUAL-100] --> |
| Budget `<project>-<env>-monthly-cost`, forecast over 100% | Every account | Same week | 3.6 <!-- notification: finops/budget/aws_budgets_budget.this[FORECASTED-100] --> |
| Cost anomaly (subscription `<project>-<env>-immediate`), impact at or over the declared USD amount and 40% | Every account | Same day | 3.7 <!-- notification: finops/cost_anomaly/aws_ce_anomaly_subscription.this --> |
| Heartbeat `<project>-<env>-ops-heartbeat`, daily at 09:00 (Asia/Tokyo) | Every account | Same day, when it does **not** arrive | 3.8 <!-- notification: ops-notification/heartbeat/aws_scheduler_schedule.this --> |

- The alarms of security and log-archive also notify `OK` and `INSUFFICIENT_DATA`. `OK` says that the alarm's condition no longer holds, which for some alarms includes missing data. It does not say that the cause is gone or that the response is finished. Close the response on what you read in 3, not on `OK`. For `INSUFFICIENT_DATA`, do the same reading as for `ALARM`
- While an alarm stays in `ALARM`, a second event does not add a notification. Read the whole period, not only the time of the notification
- In the organization used to develop this repository, no new GuardDuty finding is created or exported while the enablement policy stops GuardDuty, so the GuardDuty rows do not fire for new findings (3.2 of [`security-tooling.md`](security-tooling.md)). <!-- sample:line -->
- Arrival and display in Slack are confirmed only for what the other runbooks test. A row says that the declaration sends it, not that it was seen
- The bootstrap leaves a cost anomaly subscription in the management account that sends email, not Slack ([`bootstrap.md`](bootstrap.md)). Treat its email as in 3.7

## 3. What to do per notification

Read with the `read_only` profile of the account in "Sent from", unless the step names another one. A confirmation entry point prints `❌` for an alarm that is firing and exits with a non-zero code. That is expected here, so read its other lines and go on.

### 3.1 Root, break-glass or `sts:AssumeRoot` was used

The notification carries only the kind of event. Who did it, where and what they did is in CloudTrail. The same alarm fires for a use that failed.

1. In the security account's Log Group `<project>-security-sec-cloudtrail-logs`, read every event of that kind in the period the alarm covers. Read back from the time of the notification, because delivery from CloudTrail takes time. For each event, read the principal, the target account and role, the time, the operation, the source IP and the result
2. If there is no event, look for a record of the alarm test (3.9 of [`security-tooling.md`](security-tooling.md)), which changes the alarm's state directly. The alarm's history holds the reason of the change. If the history and the record match, finish. If they do not, go to section 4 of this document
3. Look for a record of each event: the monthly test (3.6 of [`organization-baseline.md`](organization-baseline.md)), a confirmation that uses the break-glass role ([`security-tooling.md`](security-tooling.md), [`audit-evidence.md`](audit-evidence.md)), or a planned emergency use
4. If every event matches a record in its principal, target account and role, time, operation and result, add the notification to that record and finish
5. If even one event does not match, go to section 4 of this document. Do not wait for an answer from the person who may have used it

### 3.2 A GuardDuty finding arrived

The rule does not filter by severity. A finding that a suppression rule archives does not arrive. The levels and their meanings are those of the GuardDuty User Guide ("Severity levels of GuardDuty findings"). The urgency is this repository's choice.

| Severity | Urgency |
| --- | --- |
| Critical (9.0-10.0), High (7.0-8.9) | At once |
| Medium (4.0-6.9) | Same day |
| Low (1.0-3.9) | Weekly review |
| Cannot be read | At once |

1. Read the type, severity, account, resource and time of the finding. If the notification is not readable, open the finding in the GuardDuty console of the security account
2. If it is the sample finding of the monthly test, add it to that record and finish
3. For Critical and High, go to section 4 of this document
4. For Medium, find out what caused it and whether it was authorized. If you cannot tell either, treat the resource as compromised and go to section 4 of this document
5. If the resource belongs to a service, tell the service side the type, resource, time and account. If it belongs to the platform, the platform owner decides the fix, and the fix goes through Git
6. For Low, look for repetition of the same type or the same resource in the weekly review

### 3.3 A finding could not be delivered

These four say that the path from EventBridge to the Topic is broken, not what the finding was. They do not see a failure after the Topic, in Chatbot or Slack.

1. Do not wait for the fix. In the GuardDuty console of the security account, provider region, read the findings and compare their IDs with the ones that reached Slack. Take the time from the history of the alarm in CloudWatch, not from Slack, because the notification itself can be missing. Start from two days before the earliest time in this failure at which any of the four alarms entered `ALARM` or `INSUFFICIENT_DATA`. EventBridge retries for up to 24 hours, so a finding can be older than the alarm. Handle each one that did not arrive with 3.2. This works whichever of the four fired
2. Run 3.1 of [`security-tooling.md`](security-tooling.md) to find where the path is broken. It is `❌` for an alarm that is in `ALARM`
3. If it reports messages in the dead-letter queue, read them with 3.3 of [`security-tooling.md`](security-tooling.md) as additional evidence. This needs the temporary `terraform_plan` profile. One run reads at most 10 messages and does not delete them, so the same message can appear again. Do not take what you read as all of them. If a message holds an event older than where you started in step 1, compare again from that time
4. If the cause is in the declaration, fix it in a Pull Request. If someone changed the path by hand, go to section 4 of this document

`-success-rate` counts attempts, so a retry may have delivered the finding. `-dlq-failed` says that the finding is not in the queue either.

### 3.4 Delivery to the evidence vault stopped

The alarm says that nothing was written under `AWSLogs/` of the vault for one hour, or that the metric is missing. It does not say which side stopped.

1. Look for a promotion to security or log-archive, or a change to the SCP `protect-log-vault`, just before the hour. Only when that SCP changed, follow the end of 3.7 of [`organization-baseline.md`](organization-baseline.md)
2. Read the trail side: in the CloudTrail console of the security account, whether the organization trail is logging, and its latest delivery error and delivery time
3. Read the vault side: the Bucket Policy of the vault and the state of its key. Section 3 of [`audit-evidence.md`](audit-evidence.md) also reads the vault, and its alarm line is `❌` while the alarm fires
4. If a change of this repository caused it, promote a change that returns it
5. If no change explains it, go to section 4 of this document. Stopping the trail is also a way to hide other operations
6. After the fix, confirm in the CloudTrail console that the trail's latest delivery time is after the fix, and in the vault that an object of the organization trail with a `LastModified` after the fix exists. Section 3 of [`audit-evidence.md`](audit-evidence.md) does not show this, because for the trail it reads one object of any age and `SINCE` does not apply to it
7. Wait for the next hourly evaluation, and confirm that the alarm is `OK`
8. Record the period with no delivery. This document has no step that recovers the records of that period

### 3.5 Replication to the vault failed or is late

Each replication rule has its own pair of alarms. The GuardDuty landing Bucket has one rule per finding account, so match the alarm by its name down to `<account>`, not by the Bucket.

- `-failed`: do section 4 of [`audit-evidence.md`](audit-evidence.md). It starts from fixing the cause
- `-delayed`: replication is more than one hour behind
  1. Read the metric `OperationsFailedReplication` of the same rule for that period. If it has a failure, do section 4 of [`audit-evidence.md`](audit-evidence.md), and treat its condition that the alarm fired as met. The state and the notifications of `-failed` do not tell, because the alarm keeps its last state while data is missing and does not notify again while it is in `ALARM`
  2. If it has none, read the replication status of the versions of that period under the rule's prefix, current and noncurrent
  3. If they are `PENDING`, wait and read again. If they are still `PENDING` the next day, the platform owner decides whether to contact AWS Support
  4. If you find `FAILED` with no failure in the metric, do not create the job. Tell the platform owner, because the metric did not show the failure, and the job's entry point does not check for `FAILED` versions

### 3.6 The budget was exceeded

1. Open Cost Explorer with the `billing` profile of the account in the name. The budget of the management account covers the whole organization, so split it by linked account first, and then read that account's services
2. Split the month by service and by day, and find the service and the day the cost rose
3. Find the reason: a planned change, growth in use, a resource left behind, or use nobody knows
4. For use nobody knows, go to section 4 of this document
5. If the service side's resources caused it, tell the service side the service, the day and the amount
6. For a planned change or growth, the platform owner decides whether to change the budget. The value is an input of [`usecases/finops/README.md`](../../usecases/finops/README.md), so change it in a Pull Request

The budget only notifies. It does not stop anything. A forecast can go over because of a one-time cost at the start of the month, so read the breakdown before you act.

### 3.7 A cost anomaly was detected

Use the `billing` profile of the account that sent it, and read the anomaly in the Cost Anomaly Detection console.

| Arrived as | What the monitor splits by | First step |
| --- | --- | --- |
| Slack, from the management account | Linked account | Read which account it names, then that account's services in Cost Explorer |
| Slack, from another account | Service | Read which service it names |
| Email, from the management account | Service, over the whole organization | Read which service it names, then split that service by linked account in Cost Explorer |

After the first step, continue from step 2 of 3.6. The cost data of every account can be read from the management account. Switch to the member account's `billing` profile only when you need its own view.

### 3.8 The heartbeat did not arrive

1. Compare the env and the region in the bodies of the heartbeats with the six accounts, and find the missing pair. Every account sends one from the provider region. An account whose env root sets `notify_global_metric_alarms = true` also sends one from us-east-1
2. Do "What to check when the heartbeat does not arrive" of [`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md) for that account. Its checks only read. Reattaching the subscription is a write, so hand it to a person who holds `organization_admin` in the management account, or that account's break-glass role in a member account (3.4 of [`ops-notification.md`](ops-notification.md))
3. While the heartbeat is missing, the other notifications of that account through the same region may be missing too, and they are not sent again. For the missing period, read their sources. For us-east-1, read the history of the alarms in us-east-1. For the provider region, read the history of that account's alarms, the budget and the cost anomalies with the `billing` profile, and in the security account the GuardDuty findings as in step 1 of 3.3. Start from two days before the last heartbeat that arrived from that account and that region, or two days before the first one was expected when none ever arrived. A heartbeat of another region says nothing about this one

## 4. When you suspect a compromise

Do these in order.

1. **Keep the evidence.** Note the time and the name of the notification. Do not delete or stop resources, and do not delete records
2. **Tell the platform owner at once.** If they do not answer, tell the person your organization decided
3. **Identify the target by reading only.** Read the account, the principal, the kind of credential and the operations since it was first used. Read the organization trail with the `read_only` profile of the security account, in the Log Group `<project>-security-sec-cloudtrail-logs`. Only when you need the body of the vault, use the `audit_reader` profile of the security account to assume `<project>-security-sec-audit-reader` ([security-tooling/ADR-0501](../../usecases/security-tooling/docs/adr/0501-audit-evidence-reader-role.md)). Both keep records for the number of days their env root declares, so the vault does not necessarily hold older ones, and it holds only what was delivered. That a person can read a body there has not been confirmed in the real environment
4. **The platform owner decides the containment, and a person who holds the permission carries it out.** Use the table below. Before stopping a role that several people or jobs share, read who else has a session and what stops with it
5. **Keep reading the scope.** Read whether the principal created or changed other credentials, roles or trust policies. If it did, return to 3 for each of them
6. **Make the lasting fix through Git.** A change made by hand to a declared resource appears as drift. Declare it or return it in a Pull Request ([ADR-0601](../adr/0601-change-delivery-path.md) decision 13)

| Credential | How to stop it | Who | What remains |
| --- | --- | --- | --- |
| IAM role that the platform owns in a member account (a CI role, for example). Not an application's role, an Identity Center role, or a role of the next rows | "Revoke active sessions" of the role in the IAM console | That account's break-glass role | It denies every session issued before that time, including legitimate ones. New sessions are not stopped, so also stop whatever obtains them. |
| CI role of the management account | The same | Break-glass role of the management account. `organization_admin` is denied | The same. CI of the management account stops |
| Break-glass role of the management account | First attach `AWSDenyAll` to the break-glass user that assumed it, as in the break-glass IAM user row. Then "Revoke active sessions" of the role, and confirm that `AWSDenyAll` is still attached | `organization_admin` | The sessions of the other break-glass user are denied too, and that user has to assume the role again. Without this step, what was obtained before ends within one hour |
| Break-glass role of a member account | Stop the break-glass user that assumed it (the break-glass IAM user row) | As in that row | The SCP `protect-governance-roles` denies revoking its sessions from inside the account. What it obtained before the user was stopped ends within one hour |
| Other roles that an SCP protects: the bootstrap read role and the StackSets execution role of a member account, and the roles of the evidence vault in log-archive | No step here. The platform owner decides | - | The SCPs `protect-governance-roles` and `protect-log-vault` deny that account's break-glass role changing them |
| The role with which CloudTrail writes its Log Group and the role of the Config aggregator, in security | No step here. The platform owner decides | - | Revoking the sessions can interrupt detection or delivery until the service assumes the role again. If the trust policy no longer lets the service in, it cannot assume the role again until the policy is returned, and detection or delivery can stop. The SCP written to protect these roles, `deny-detection-stop`, is not attached, so do not count on it |
| Break-glass IAM user | In the management account, attach the AWS managed policy `AWSDenyAll` to the user first. Then remove the user's console password and MFA devices | `organization_admin`, or the management account's break-glass role assumed by the other break-glass user | IAM evaluates the policy on each request, so it is expected to stop the user's own sessions and new role sessions within minutes. This is not confirmed. Before you call it contained, `organization_admin` also revokes the sessions of the management account's break-glass role as in that row, because a session of that role can detach the policy. As evidence in the trail, use only an `AssumeRole` of that user for a break-glass role, made after the policy was attached, whose error names an explicit deny in an identity-based policy. Other requests can be denied for other reasons. If there is none, keep watching. Role sessions it already obtained keep working: see the rows of those roles |
| IAM Identity Center user, and the sessions of its permission set roles | In the management account, remove the user's direct assignments and take the user out of the groups, disable the user, and delete the active sessions. With an external IdP, change the groups and disable the user in the IdP, or the next sync brings them back | `organization_admin`, or the management account's break-glass role. With an external IdP, also the person who administers it | Sessions of permission set roles that were already issued keep working until they expire. Tell the platform owner which ones remain, and keep reading what they do until then. The IAM Identity Center User Guide ("Revoke user access") stops them with a Deny in an SCP that names the user. No SCP here has that statement, so it is a new change through Git whose condition and effect are not confirmed, and it does not affect the management account |
| Root of the management account | Change the password, and check the MFA devices and the email | The root owner | Contact AWS Support if you cannot sign in |
| Service resource (instance role, application key) | The service side decides how | The service side. The platform owner decides whether the platform side stops it first | Tell the service side at once |

- Do not use the credential in question for the work. If it is `organization_admin`, use break-glass
- In a member account, Identity Center gives no write permission. The break-glass role is used, and the SCPs still deny it changing the account's safe-side settings, the evidence vault, and the break-glass and Identity Center roles ([organization-baseline/ADR-0101](../../usecases/organization-baseline/docs/adr/0101-organizational-units-and-policies.md) decision 5)
- Root and `sts:AssumeRoot` are the last resort ([ADR-0301](../adr/0301-least-privilege-policy.md) decision 19)
- Record each use of break-glass with the user, the target account and role, the time, the operation, the result and the purpose. It fires the alarms of 3.1, and step 4 of 3.1 compares these with the event. For the monthly test and the other confirmations, add the same items to their records. For the alarm test, record the name of the alarm and the time of the change
- The steps in the table have not been tried in this repository's accounts

## 5. Record

Leave one record per notification, or one for several with the same cause.

| Where | What to write |
| --- | --- |
| A place only the people who need it can read, decided by your organization | The time, the name of the notification, what you read, what you did and who decided, and why you closed it |
| An issue in a public repository | The kind of notification, the date, and that it is closed. Do not write principals, account IDs, IP addresses or the content of findings |

If the same notification comes repeatedly and needs no action each time, fix its cause or its threshold in a Pull Request. Do not decide to ignore it.

## 6. When you add a notification

A change that adds an alarm, an EventBridge rule, a budget notification or another sender to the ops-notification Topic adds its row to 2 in the same change. A change that removes one removes its row. The marker in a row names the resource that sends it, and `make notification-response-lint` compares the rows with the declarations.
