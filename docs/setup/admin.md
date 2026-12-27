# Management account runbook

## 1. Overview

Take the management account from an empty AWS account to the state where CI applies every change. Perform this once per organization. This runbook owns only the order. Each step links to the section that owns the procedure.

| Performed by | Responsibility |
| --- | --- |
| Root owner | Steps 1 and 9 |
| Temporary IAM user | The AWS-side work of steps 1 to 7 |
| Repository administrator | GitHub environments, secrets, deploy branches, Pull Requests and promotions |
| Break-glass role holder | The writes of step 10, between the deletion of the temporary IAM user and the first `organization_admin` assignment |

To set up a member account, go to the [member account runbook](account.md) after step 10. Its steps use the management account's Identity Center profiles and break-glass role.

## 2. Known limitation: a new organization

> **Important**: A new organization cannot be brought up today by following the runbooks. The work stops at the steps below, and the runbooks do not say how to get past them. Do not start in a new organization until this section is gone.

| Step | Where it stops | Reason |
| --- | --- | --- |
| Before 4 | Creating the deploy branch `admin` | `make setup-repo` applies the rulesets while no deploy branch exists, and the ruleset of a deploy branch requires its checks at creation too ([ADR-0603](../adr/0603-branch-protection-and-required-checks.md) decision 35). GitHub is expected to refuse the creation |
| 4 | Before the local apply (step 5 of [stage 4](bootstrap.md#plan-and-approval)) | Every required check other than plan must have succeeded. `promotion-compat` reads the heads of all six deploy branches, and only `admin` exists at that point ([ADR-0603](../adr/0603-branch-protection-and-required-checks.md) decision 50). The tests of `env/admin/identity` expect Identity Center to be enabled, while stage 2 disables it |
| 5 | Authorizing Slack | [3.2 of the ops-notification runbook](ops-notification.md#32-authorize-the-slack-workspace-for-chatbot) asks for `organization_admin`, which does not exist until step 10 |
| 5 | Merging the stage 4 Pull Request | The CI plan fails for two reasons. The state Bucket's policy names the temporary IAM user, which `PLAN-SBW-01`, `02`, `04`, `05` and `07` do not allow. The workload root reads a key of the log-archive account. That key is created by the workload root of log-archive, which comes after this runbook, so the two wait for each other. The list of step 5 does not solve this |
| 6 | The first promotion to `admin` | The promotion is accepted only when the previous apply of `admin` succeeded, or the owner approved a recovery. The apply started by creating `admin` fails because its secret does not exist yet. The recovery approval is for a promotion that carries a code fix after a failure, and whether a first promotion counts as one is not decided ([ADR-0603](../adr/0603-branch-protection-and-required-checks.md) decisions 40 and 41) |

One order also contradicts itself: [3.4 of the organization-baseline runbook](organization-baseline.md#34-set-up-break-glass-credentials) asks for the break-glass credentials before the member accounts are created, but the apply of step 4 creates both.

This list comes from reading the code and the declarations. It has not been tried in a real organization, and other stops may follow. Do not skip a check or lower a protection setting to get past a stop. The steps after a stop show the intended order, not a path that has been walked.

## 3. Procedure

Work from top to bottom. Do not start a step until the previous step's completion condition holds.

| # | Step | Procedure | Completion condition |
| --- | --- | --- | --- |
| 1 | Prepare the account | [Account preparation](bootstrap.md#account-preparation) | `make setup-bootstrap-check-account` reports `NG 0 件`, and the three visual checks hold. You may go on to step 2 while waiting for Cost Explorer |
| 2 | Place the member account emails | [2-5](bootstrap.md#2-5-place-the-member-account-emails) | `make setup-organization-baseline-member-emails-check` exits 0 with no `❌`. Before the organization exists it also prints one `⚠️`: confirm by eye that no email is the management account's own |
| 3 | Create the state Bucket, reconcile with a plan and prepare the values | [Stages 1 to 3](bootstrap.md#stage-1-create-the-state-bucket) | The completion conditions of stages 1 to 3 |
| 4 | Apply from local | [Stage 4](bootstrap.md#stage-4-apply-from-local), up to the record in the Pull Request | The plan shows `No changes.`, and `STAGE=stage4` and `STAGE=permissions` report `NG 0 件` |
| 5 | Prepare what the workload root reads, then merge | The list below, then the merge of stage 4 | Every item of the list holds, and the Pull Request is merged |
| 6 | Move to CI apply | [Enable CI apply](bootstrap.md#enable-ci-apply) | `apply-admin-identity` and `apply-admin-workload` are green |
| 7 | Set up break-glass | Steps 1 to 4 of [3.4](organization-baseline.md#34-set-up-break-glass-credentials), then steps 1 and 2 of [3.6](organization-baseline.md#36-test-break-glass-monthly) | `make setup-organization-baseline-break-glass-check` exits 0 with no `❌`, and you signed in with MFA and switched to the break-glass role of the management account |
| 8 | Finish stage 5 | [Apply the stage 5 changes](bootstrap.md#apply-the-stage-5-changes) except the one that denies the temporary IAM user's writes, then [Prepare and try lock release](bootstrap.md#prepare-and-try-lock-release), then that last change | All of the [stage 5 success conditions](bootstrap.md#stage-5-success-conditions) |
| 9 | Delete the temporary IAM user | [Delete the temporary IAM user](bootstrap.md#delete-the-temporary-iam-user) | The only IAM users are the two break-glass users |
| 10 | Enable Identity Center | [3.3](organization-baseline.md#33-enable-identity-center), then [3.12](organization-baseline.md#312-after-promotion-enter-through-identity-center) | Confirmations 1 to 6 and 8 of 3.12 hold. 7 and 9 need the member accounts, so leave them to step 11 |
| 11 | Confirm the rest | The list below | Every item of the list holds |

Step 4 stops once on purpose. The organization has to exist before trusted access and RAM sharing can be enabled. Enable them with [3.5](organization-baseline.md#35-enable-trusted-access-for-stacksets), [3.9](organization-baseline.md#39-enable-trusted-access-for-services) and [3.11](organization-baseline.md#311-enable-ram-sharing-with-the-organization), then redo stage 4 from its step 4 on the same commit.

Step 7 comes before step 9 so that an administrator's way in always remains. The rest of the test in 3.6 needs the notifications of the security account, so it is in step 11.

Step 11 finishes after the member accounts are up. The member account runbook does not wait for it.

### Before merging the stage 4 Pull Request (step 5)

The CI plan of a Pull Request to the release line covers the workload root of the management account too. Prepare these before the merge, not before the first promotion. When you add a commit for the Slack IDs, wait for the checks and the approval again.

- [ ] The security contact parameter exists: [3.2 of the account-baseline runbook](account-baseline.md#32-place-the-alternate-contact-parameter) with `ENV=admin`
- [ ] Nothing blocks the creation of AWS Config: [3.1](account-baseline.md#31-before-wiring-confirm-that-nothing-blocks-config-creation) with `ENV=admin`
- [ ] No default VPC remains: [3.6](account-baseline.md#36-delete-the-default-vpc-once) with `ENV=admin`
- [ ] The Slack workspace is authorized and its IDs are in `env/admin/main.tf`: [3.1 to 3.3 of the ops-notification runbook](ops-notification.md#31-prepare-the-channel-that-receives-notifications)

### After setup (step 11)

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
| Stage 1 | [NG in stage 1](bootstrap.md#ng-in-stage-1) |
| Stage 2 | [Stage 2 plan does not match](bootstrap.md#stage-2-plan-does-not-match) |
| Stage 4 | [Stage 4 apply failed](bootstrap.md#stage-4-apply-failed). When enabling a policy type failed, stop without redoing |
| Stage 5 | [Stage 5 CI apply failed](bootstrap.md#stage-5-ci-apply-failed) |
| The account ID list parameter disappeared | [3.19](organization-baseline.md#319-when-the-account-id-list-parameter-disappears) |
| No CI role can complete the apply that fixes the bootstrap artifacts | [3.14](organization-baseline.md#314-recover-when-no-ci-role-can-complete-the-apply-that-fixes-the-bootstrap-artifacts) |
