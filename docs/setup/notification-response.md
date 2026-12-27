# Notification response runbook

## 1. Overview

Each account delivers platform notifications to a Slack channel ([`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md)). This document lists every kind of notification that reaches Slack, and says who does what after one arrives. Where another runbook already owns the procedure, this document only points to it.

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
| `<project>-security-sec-cloudtrail-logs-root-usage` | security | At once | 3.1 |
| `<project>-security-sec-cloudtrail-logs-break-glass-sign-in` | security | At once | 3.1 |
| `<project>-security-sec-cloudtrail-logs-break-glass-assume-role` | security | At once | 3.1 |
| `<project>-security-sec-cloudtrail-logs-break-glass-switch-role` | security | At once | 3.1 |
| `<project>-security-sec-cloudtrail-logs-assume-root` | security | At once | 3.1 |
| GuardDuty finding (rule `<project>-security-sec-guardduty`) | security, provider region only | By severity (3.2) | 3.2 |
| `<project>-security-sec-guardduty-failed` | security | Same day | 3.3 |
| `<project>-security-sec-guardduty-dlq-sent` | security | Same day | 3.3 |
| `<project>-security-sec-guardduty-dlq-failed` | security | Same day | 3.3 |
| `<project>-security-sec-guardduty-success-rate` | security | Same day | 3.3 |
| `<vault-bucket-name>-delivery-stalled` | log-archive | At once | 3.4 |
| `<project>-log-archive-audit-cfg-replication-failed` | log-archive | Same day | 3.5 |
| `<project>-log-archive-audit-cfg-replication-delayed` | log-archive | Same day | 3.5 |
| `<project>-log-archive-audit-gd-replication-<account>-failed` | log-archive | Same day | 3.5 |
| `<project>-log-archive-audit-gd-replication-<account>-delayed` | log-archive | Same day | 3.5 |
| Budget `<project>-<env>-monthly-cost`, actual over 85% | Every account | Same week | 3.6 |
| Budget `<project>-<env>-monthly-cost`, actual over 100% | Every account | Same week | 3.6 |
| Budget `<project>-<env>-monthly-cost`, forecast over 100% | Every account | Same week | 3.6 |
| Cost anomaly (subscription `<project>-<env>-immediate`) | Every account | Same day | 3.7 |
| Heartbeat `<project>-<env>-ops-heartbeat`, daily at 09:00 (Asia/Tokyo) | Every account | Same day, when it does **not** arrive | 3.8 |

- The alarms of security and log-archive also notify `OK` and `INSUFFICIENT_DATA`. `OK` says that the metric went back. It does not say that the cause is gone or that the response is finished. Close the response on what you read in 3, not on `OK`. For `INSUFFICIENT_DATA`, do the same reading as for `ALARM`
- While an alarm stays in `ALARM`, a second event does not add a notification. Read the whole period, not only the time of the notification
- In the organization used to develop this repository, GuardDuty findings and the replication alarms of the GuardDuty landing Bucket do not arrive while the enablement policy stops GuardDuty (3.2 of [`security-tooling.md`](security-tooling.md)). <!-- sample:line -->
- The bootstrap leaves a cost anomaly subscription in the management account that sends email, not Slack ([`bootstrap.md`](bootstrap.md)). Treat its email as in 3.7

## 3. What to do per notification

Read with the `read_only` profile of the account in "Sent from", unless the step names another one.

### 3.1 Root, break-glass or `sts:AssumeRoot` was used

The notification carries only the kind of event. Who did it, where and what they did is in CloudTrail.

1. In the security account's Log Group `<project>-security-sec-cloudtrail-logs`, read the principal, account, source IP, time and operation of the event. Read back from the time of the notification. Delivery from CloudTrail takes time
2. Look for a record of this use: the monthly test (3.6 of [`organization-baseline.md`](organization-baseline.md)), a confirmation that uses the break-glass role ([`security-tooling.md`](security-tooling.md), [`audit-evidence.md`](audit-evidence.md)), or a planned emergency use
3. If the principal, the time and the operation all match the record, add the notification to that record and finish
4. If there is no record, or one of the three does not match, go to 4. Do not wait for an answer from the person who may have used it

### 3.2 A GuardDuty finding arrived

The rule does not filter by severity, so every finding of the provider region arrives. The levels and their meanings are those of the GuardDuty User Guide ("Severity levels of GuardDuty findings"). The urgency is this repository's choice.

| Severity | Urgency |
| --- | --- |
| Critical (9.0-10.0), High (7.0-8.9) | At once |
| Medium (4.0-6.9) | Same day |
| Low (1.0-3.9) | Weekly review |
| Cannot be read | At once |

1. Read the type, severity, account, resource and time of the finding. If the notification is not readable, open the finding in the GuardDuty console of the security account
2. If it is the sample finding of the monthly test, add it to that record and finish
3. For Critical and High, go to 4
4. For Medium, find out what caused it and whether it was authorized. If you cannot tell either, treat the resource as compromised and go to 4
5. If the resource belongs to a service, tell the service side the type, resource, time and account. If it belongs to the platform, the platform owner decides the fix, and the fix goes through Git
6. For Low, look for repetition of the same type or the same resource in the weekly review

### 3.3 A finding could not be delivered

These four say that the path is broken, not what the finding was.

1. Run 3.1 of [`security-tooling.md`](security-tooling.md). It reads the whole path and the number of messages in the dead-letter queue
2. Read the findings that did not arrive, as follows

   | Alarm | Where the finding is |
   | --- | --- |
   | `-dlq-sent` | In the dead-letter queue. Read it with 3.3 of [`security-tooling.md`](security-tooling.md) |
   | `-dlq-failed` | Not in the queue. Read the findings of that period in the GuardDuty console of the security account |
   | `-failed` | If `-dlq-sent` also fired, as in its row. Otherwise, as in the row of `-dlq-failed` |
   | `-success-rate` | An attempt failed, but a retry may have delivered it. Compare the findings of that period in the GuardDuty console with the ones that reached Slack |

3. Handle each finding you found with 3.2
4. If the cause is in the declaration, fix it in a Pull Request. If someone changed the path by hand, go to 4

### 3.4 Delivery to the evidence vault stopped

The alarm says that nothing was written under `AWSLogs/` of the vault for one hour. It does not say which side stopped.

1. Look for a promotion to security or log-archive, or a change to `protect-log-vault`, just before the hour. For `protect-log-vault`, follow the end of 3.7 of [`organization-baseline.md`](organization-baseline.md)
2. Read the trail side: in the CloudTrail console of the security account, whether the organization trail is logging, and its latest delivery error
3. Read the vault side: run the confirmation of section 3 of [`audit-evidence.md`](audit-evidence.md), and read the Bucket Policy of the vault and the state of its key
4. If a change of this repository caused it, promote a change that returns it
5. If no change explains it, go to 4. Stopping the trail is also a way to hide other operations
6. After the fix, wait for the next hourly evaluation, run section 3 of [`audit-evidence.md`](audit-evidence.md) again, and confirm that the alarm is `OK`
7. Record the period with no delivery. This document has no step that recovers the records of that period

### 3.5 Replication to the vault failed or is late

- `-failed`: do section 4 of [`audit-evidence.md`](audit-evidence.md)
- `-delayed`: replication is more than one hour behind
  1. Read whether `-failed` of the same landing Bucket fired. If it did, do section 4 of [`audit-evidence.md`](audit-evidence.md)
  2. If it did not, read the replication status of the objects of that period in the landing Bucket. Go to section 4 of [`audit-evidence.md`](audit-evidence.md) only when you find `FAILED`
  3. If they are `PENDING`, wait and read again. If they are still `PENDING` the next day, the platform owner decides whether to contact AWS Support

### 3.6 The budget was exceeded

Use the `billing` profile of the account in the name.

1. In Cost Explorer, split the month by service and by day, and find the service and the day the cost rose
2. Find the reason: a planned change, growth in use, a resource left behind, or use nobody knows
3. For use nobody knows, go to 4
4. If the service side's resources caused it, tell the service side the service, the day and the amount
5. For a planned change or growth, the platform owner decides whether to change the budget. The value is an input of [`usecases/finops/README.md`](../../usecases/finops/README.md), so change it in a Pull Request

The budget only notifies. It does not stop anything. A forecast can go over because of a one-time cost at the start of the month, so read the breakdown before you act.

### 3.7 A cost anomaly was detected

Use the `billing` profile of the account in the name. The management account's monitor watches by account, and the other accounts' monitors watch by service.

1. Read the service or account, the start date and the amount of the anomaly in the Cost Anomaly Detection console
2. When it came from the management account, open Cost Explorer for the account it names
3. Continue from step 2 of 3.6

### 3.8 The heartbeat did not arrive

Compare the env in the bodies of the heartbeats with the six accounts, and do "What to check when the heartbeat does not arrive" of [`usecases/ops-notification/README.md`](../../usecases/ops-notification/README.md) for the missing one. While the heartbeat is missing, the other notifications of that account may be missing too. After it is back, read the state of that account's alarms for the missing period.

## 4. When you suspect a compromise

Do these in order.

1. **Keep the evidence.** Note the time and the name of the notification. Do not delete or stop resources, and do not delete records
2. **Tell the platform owner at once.** If they do not answer, tell the person your organization decided
3. **Identify the target by reading only.** Read the account, the principal, the kind of credential and the operations since it was first used. The organization trail is in the security account's Log Group `<project>-security-sec-cloudtrail-logs`. Records older than its retention are in the vault, and the `audit_reader` profile of the security account reads them ([security-tooling/ADR-0501](../../usecases/security-tooling/docs/adr/0501-audit-evidence-reader-role.md))
4. **The platform owner decides the containment, and a person who holds the permission carries it out.** Use the table below
5. **Keep reading the scope.** Read whether the principal created or changed other credentials, roles or trust policies. If it did, return to 3 for each of them
6. **Make the lasting fix through Git.** A change made by hand to a declared resource appears as drift. Declare it or return it in a Pull Request ([ADR-0601](../adr/0601-change-delivery-path.md) decision 13)

| Credential | How to stop it | Note |
| --- | --- | --- |
| Session of an IAM role | "Revoke active sessions" of the role in the IAM console | It denies every session issued before that time, including legitimate ones. New sessions are not stopped, so also stop whatever obtains them |
| IAM Identity Center user | In the management account, remove the user's assignments and groups, delete the active sessions, and disable the user | Sessions of permission set roles that were already issued keep working. The IAM console cannot revoke them, because these roles cannot be edited there. The IAM Identity Center User Guide ("Revoke user access") stops them with a Deny in an SCP that names the user. An SCP does not affect the management account |
| Break-glass IAM user | In the management account, remove the user's console password and MFA devices | Use the other break-glass user for the work. How to end the sessions it already has is not confirmed |
| Root of the management account | The root owner changes the password and checks the MFA devices and the email | Contact AWS Support if you cannot sign in |
| Service resource (instance role, application key) | The service side stops it | Tell the service side at once. The platform owner decides whether the platform side stops it first |

- In the management account, use `organization_admin`. If it cannot be used, or if it is the credential in question, use break-glass
- In a member account, use that account's break-glass role. Identity Center gives no write permission there. The SCPs still deny changing the account's safe-side settings, the evidence vault, the break-glass role and the Identity Center roles ([organization-baseline/ADR-0101](../../usecases/organization-baseline/docs/adr/0101-organizational-units-and-policies.md) decision 5)
- Root and `sts:AssumeRoot` are the last resort ([ADR-0301](../adr/0301-least-privilege-policy.md) decision 19)
- Record each use of break-glass with its time and purpose. It fires the alarms of 3.1, and the record is what closes them
- The steps in the table have not been tried in this repository's accounts

## 5. Record

Leave one record per notification, or one for several with the same cause.

| Where | What to write |
| --- | --- |
| A place only the people who need it can read, decided by your organization | The time, the name of the notification, what you read, what you did and who decided, and why you closed it |
| An issue in a public repository | The kind of notification, the date, and that it is closed. Do not write principals, account IDs, IP addresses or the content of findings |

If the same notification comes repeatedly and needs no action each time, fix its cause or its threshold in a Pull Request. Do not decide to ignore it.

## 6. When you add a notification

A change that adds an alarm, an EventBridge rule, a budget notification or another sender to the ops-notification Topic adds its row to 2 in the same change. A change that removes one removes its row.
