# Management account runbook

## 1. Overview

Take the management account from an empty AWS account to the state where CI applies every change. Perform this once per organization. This runbook owns only the order. Each step links to the section that owns the procedure.

| Performed by | Responsibility |
| --- | --- |
| Root owner | Steps 2 and 10 |
| Temporary IAM user | The AWS-side work of steps 2 to 8 |
| Repository administrator | GitHub environments, secrets, deploy branches, Pull Requests and promotions |
| Break-glass role holder | The writes of step 11, between the deletion of the temporary IAM user and the first `organization_admin` assignment |

To set up a member account, go to the [member account runbook](account.md) after step 11. Its steps use the management account's Identity Center profiles and break-glass role.

## 2. Not tried in a real organization

> **Important**: Nobody has brought up a real organization with these steps. If a step does not reach its completion condition, do not go on. Section 4 has what to do for the failures that are known. For any other, record what happened in the Pull Request and hand back to the owner. [2 of the member account runbook](account.md#2-not-tried-in-a-real-organization) says what CI checks and what it does not see.

The order of section 3 comes from reading the code and the declarations. It has not been tried in a real organization or on GitHub, and stops other than these may follow. The following are known to be unconfirmed.

| Step | Not confirmed | If it does not hold |
| --- | --- | --- |
| 1 | The points listed in [0-2](bootstrap.md#0-2-initialize-the-repository) | Follow what 0-2 says about a stop |
| 1 | Whether the apply run that the creation of `admin` starts waits for approval or fails | Reject it if it waits, and leave it if it failed. Do not re-run or delete it |
| 5 | Whether AWS accepts enabling the policy types for Inspector and GuardDuty right after the same apply enables their trusted access | Stop without redoing. There is no procedure to resume ([Stage 4 apply failed](bootstrap.md#stage-4-apply-failed)) |
| 6 | Whether the temporary IAM user can authorize Slack in the console of Chatbot | Stop |
| 7 | The admission of the first promotion against a real run | Follow [Stage 5 CI apply failed](bootstrap.md#stage-5-ci-apply-failed) |

Do not skip a check or lower a protection setting to get past a stop.

## 3. Procedure

Work from top to bottom. Do not start a step until the previous step's completion condition holds.

| # | Step | Procedure | Completion condition |
| --- | --- | --- | --- |
| 1 | Prepare the repository | [0-1 to 0-3](bootstrap.md#prepare-the-repository) | The deploy branch `admin` exists, `make deploy-branch-created-check DEPLOY_ENV=admin` exits 0, and the environments are applied after it |
| 2 | Prepare the account | [Account preparation](bootstrap.md#account-preparation) | `make setup-bootstrap-check-account` reports `NG 0 件`, and the three visual checks hold. You may go on to step 3 while waiting for Cost Explorer |
| 3 | Place the member account emails | [2-5](bootstrap.md#2-5-place-the-member-account-emails) | `make setup-organization-baseline-member-emails-check` exits 0 with no `❌`. Before the organization exists it also prints one `⚠️`: confirm by eye that no email is the management account's own |
| 4 | Create the state Bucket, reconcile with a plan and prepare the values | [Stages 1 to 3](bootstrap.md#stage-1-create-the-state-bucket) | The completion conditions of stages 1 to 3 |
| 5 | Apply from local | [Stage 4](bootstrap.md#stage-4-apply-from-local), up to the record in the Pull Request | The plan shows `No changes.`, and `STAGE=stage4` and `STAGE=permissions` report `NG 0 件` |
| 6 | Prepare what the workload root reads, then merge | The list below, then the merge of stage 4 | Every item of the list holds, and the Pull Request is merged |
| 7 | Move to CI apply | [Enable CI apply](bootstrap.md#enable-ci-apply), then [Remove the bring-up approvers](bootstrap.md#remove-the-bring-up-approvers) | `apply-admin-identity` and `apply-admin-workload` are green, and `bringing_up_reviewers` is gone |
| 8 | Set up break-glass | Steps 1 to 4 of [3.4](organization-baseline.md#34-set-up-break-glass-credentials), then steps 1 and 2 of [3.6](organization-baseline.md#36-test-break-glass-monthly) | `make setup-organization-baseline-break-glass-check` exits 0 with no `❌`, and you signed in with MFA and switched to the break-glass role of the management account |
| 9 | Finish stage 5 | [Apply the stage 5 changes](bootstrap.md#apply-the-stage-5-changes) except the one that denies the temporary IAM user's writes, then [Prepare and try lock release](bootstrap.md#prepare-and-try-lock-release), then that last change | All of the [stage 5 success conditions](bootstrap.md#stage-5-success-conditions) |
| 10 | Delete the temporary IAM user | [Delete the temporary IAM user](bootstrap.md#delete-the-temporary-iam-user) | The only IAM users are the two break-glass users |
| 11 | Enable Identity Center | [3.3](organization-baseline.md#33-enable-identity-center), then [3.12](organization-baseline.md#312-after-promotion-enter-through-identity-center) | Confirmations 1 to 6 and 8 of 3.12 hold. 7 and 9 need the member accounts, so leave them to step 12 |
| 12 | Confirm the rest | The list below | Every item of the list holds |

Step 5 stops once on purpose. The organization has to exist before trusted access and RAM sharing can be enabled. Enable them with [3.5](organization-baseline.md#35-enable-trusted-access-for-stacksets), [3.9](organization-baseline.md#39-enable-trusted-access-for-services) and [3.11](organization-baseline.md#311-enable-ram-sharing-with-the-organization), then redo stage 4 from its step 4 on the same commit.

Step 8 comes before step 10 so that an administrator's way in always remains. The rest of the test in 3.6 needs the notifications of the security account, so it is in step 12.

Step 12 finishes after the member accounts are up. The member account runbook does not wait for it.

### Before merging the stage 4 Pull Request (step 6)

The CI plan of a Pull Request to the release line covers the workload root of the management account too. Prepare these before the merge, not before the first promotion. When you add a commit for the Slack IDs, wait for the checks and the approval again.

- [ ] No default VPC remains: [3.6](account-baseline.md#36-delete-the-default-vpc-once) with `ENV=admin`
- [ ] If you went on without waiting for Cost Explorer, [2-4](bootstrap.md#2-4-tag-the-existing-anomaly-detection) is done
- [ ] The Slack workspace is authorized and its IDs are in `env/admin/main.tf`: [3.1 to 3.3 of the ops-notification runbook](ops-notification.md#31-prepare-the-channel-that-receives-notifications)

### After setup (step 12)

- [ ] Before the change that makes `env/admin` call `account-baseline`: the security contact parameter exists ([3.2 of the account-baseline runbook](account-baseline.md#32-place-the-alternate-contact-parameter)), and nothing blocks the creation of AWS Config ([3.1](account-baseline.md#31-before-wiring-confirm-that-nothing-blocks-config-creation)), both with `ENV=admin`. The starting tree leaves `account-baseline` out of the management account because it reads a key of log-archive. Row 2 of the [order across the accounts](account.md#order-across-the-accounts) makes that change
- [ ] The notification Topics have their subscriptions, and the heartbeat arrives the next morning: [3.4 of the ops-notification runbook](ops-notification.md#34-confirm-after-apply)
- [ ] The organization and its policies match the declaration: [3.2](organization-baseline.md#32-after-stage-5-check-the-organization-and-policies)
- [ ] The delegated administrators are only the security account: [3.9](organization-baseline.md#39-enable-trusted-access-for-services)
- [ ] The Inspector and GuardDuty enablement policies took effect, after the member accounts are up: [3.16](organization-baseline.md#316-confirm-after-attaching-the-inspector-enablement-policy) and [3.17](organization-baseline.md#317-confirm-after-attaching-the-guardduty-enablement-policy)
- [ ] The people who act on a notification are named: [1 of the notification response runbook](notification-response.md#1-overview)
- [ ] After the security account's workload root is up, the whole test of [3.6](organization-baseline.md#36-test-break-glass-monthly) succeeded once, and it is scheduled every month
- [ ] After both roots of every account are applied, confirmation 9 of [3.12](organization-baseline.md#312-after-promotion-enter-through-identity-center) holds

## 4. When a step fails

| Where | Go to |
| --- | --- |
| Preparing the repository | [0-2](bootstrap.md#0-2-initialize-the-repository) and [0-3](bootstrap.md#0-3-create-the-deploy-branch-admin) |
| Stage 1 | [NG in stage 1](bootstrap.md#ng-in-stage-1) |
| Stage 2 | [Stage 2 plan does not match](bootstrap.md#stage-2-plan-does-not-match) |
| Stage 4 | [Stage 4 apply failed](bootstrap.md#stage-4-apply-failed). When enabling a policy type failed, stop without redoing |
| Stage 5 | [Stage 5 CI apply failed](bootstrap.md#stage-5-ci-apply-failed) |
| The account ID list parameter disappeared | [3.19](organization-baseline.md#319-when-the-account-id-list-parameter-disappears) |
| No CI role can complete the apply that fixes the bootstrap artifacts | [3.14](organization-baseline.md#314-recover-when-no-ci-role-can-complete-the-apply-that-fixes-the-bootstrap-artifacts) |
