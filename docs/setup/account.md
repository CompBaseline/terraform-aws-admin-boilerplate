# Member account runbook

## 1. Overview

Take one member account from creation to the state where CI applies its workload root. Perform this once per account. This runbook owns only the order. Each step links to the section that owns the procedure.

`<env>` is one of `security`, `log-archive`, `dev`, `stg` and `prd`, the five accounts this repository declares. Adding an account outside these five is not covered.

| Performed by | Responsibility |
| --- | --- |
| Repository administrator | GitHub environments, secrets, deploy branches, Pull Requests and promotions |
| A person with the management account's profile | Steps 1 to 3, and the checks on the organization side |
| A person with that account's break-glass role | The writes inside the account: the default VPC, the security contact and the Slack authorization |

## 2. Known limitation: a new organization

> **Important**: A new organization cannot be brought up today by following the runbooks, and no member account can be reached that way.

The [management account runbook](admin.md#2-known-limitation-a-new-organization) covers the management account. The member accounts stop for these reasons:

- The accounts depend on each other. The other workload roots read a key in log-archive, and log-archive names roles in the other accounts
- The first plan of log-archive fails. `env/log-archive/main.tf` holds the GuardDuty detector IDs of an existing security account, and the policy of the Bucket that receives GuardDuty findings needs the ARN of a key that the same apply creates, so `PLAN-AUDIT-07` cannot read it
- The checks of [2 of the audit-evidence runbook](audit-evidence.md#2-confirmation-before-the-writers) have to pass before any account starts to deliver, but the declaration turns on the vault and the delivery together
- The first apply of security fails in the read right after it creates the organization trail, and leaves the trail tainted. The failure table of [`usecases/security-tooling/README.md`](../../usecases/security-tooling/README.md) holds the recovery
- Steps 2 and 3 of [3.1 of the member account bootstrap runbook](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) do not create the deploy branch. The entry point creates only the branch of the env that `bringing_up_reviewers` names, and needs its approvers and both of its roots first
- The Pull Request of step 2 of section 4 cannot pass. The CI plan reads the member account, but `admin` has to apply `bootstrapping` for that account first, and the runbook does not separate the two promotions. `root-check` also expects the management account's identity root to call `state-backend` and `deployment-identity` once each (`RT402`), and the member's modules are a second call
- The import of an account's own root is incomplete. `env/<env>/identity/imports.tf` lists what the existing organization imported, and lacks resources that the modules create now, such as the three ops-migrate roles. Step 4 does not allow an addition
- The first promotion of an account needs both of its roots in the deploy branch already ([ADR-0603](../adr/0603-branch-protection-and-required-checks.md) decision 46), but steps 4 to 7 add the workload root after the identity root is promoted

The order that resolves these is not decided yet.

This comes from reading the code and the declarations. It has not been tried in a real organization.

## 3. Find where the account is

Look at two things, then confirm with the Pull Requests and promotions of that account. The table only suggests a place; it does not prove it.

| CI roles in the account | `deny-bootstrap-role` attached to the account | Likely place |
| --- | --- | --- |
| Absent | Attached | Before step 2 |
| Absent | Not attached | Step 2, while the promotion is in progress |
| Present | Not attached | Steps 3 to 5 |
| Present | Attached | Step 6 or later |

If the CI roles are absent but the account's state Bucket exists, or only some of the roles exist, do not start over. Find out what happened first.

## 4. Procedure

Work from top to bottom. Do not start a step until the previous step's completion condition holds.

| # | Step | Procedure | Completion condition |
| --- | --- | --- | --- |
| 1 | Create the account | [3.8](organization-baseline.md#38-create-member-accounts) | The account is `ACTIVE` in its declared OU. The first apply of the management account creates all five |
| 2 | Open the bootstrap | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | `make repo-settings-drift` shows no difference other than the approver-count exception, and the Pull Request is promoted to `admin` |
| 3 | Confirm the creation | [3.2](member-bootstrap.md#32-after-promotion-to-admin) | The stack instances are `CURRENT`, and the Pull Request that removes `creating` shows no changes and is merged. If `creating` stays, `PLAN-SBW-11` stops the plan of the management account |
| 4 | Import into the account's own root | [3.3](member-bootstrap.md#33-importing-into-the-member-accounts-identity-root) | The next plan shows no changes, the lock release was tried, and no default VPC remains |
| 5 | Close the bootstrap | [3.4](member-bootstrap.md#34-closing-the-bootstrap) | The cleanup Pull Request is promoted, and `OrganizationAccountAccessRole` is denied |
| 6 | Prepare what the workload root reads | The list below | Every item of the list holds |
| 7 | Promote the workload root | [3.5](member-bootstrap.md#35-the-workload-root-path) | `apply-<env>-identity` and `apply-<env>-workload` succeeded |
| 8 | Confirm the rest | The list below | Every item of the list holds |

The default VPC can be deleted only before step 5. After the bootstrap is closed, do not put the account back into `bootstrapping`, even if a default VPC remains.

Promote dev, stg and prd one at a time in this order. A promotion to prd is accepted only when dev or stg already succeeded with the same commit ([ADR-0603](../adr/0603-branch-protection-and-required-checks.md) decision 43).

### Before the workload root's Pull Request (step 6)

The workload root reads these during its plan, so prepare them before opening the Pull Request, not before merging it.

- [ ] The security contact parameter exists: [3.2 of the account-baseline runbook](account-baseline.md#32-place-the-alternate-contact-parameter)
- [ ] Nothing blocks the creation of AWS Config: [3.1](account-baseline.md#31-before-wiring-confirm-that-nothing-blocks-config-creation)
- [ ] The Slack workspace is authorized: steps 1 and 2 of [3.5](member-bootstrap.md#35-the-workload-root-path)
- [ ] dev, stg and prd only: the publish environments are protected: [3.0 to 3.3 of the image-registry runbook](image-registry.md#30-confirm-the-shape-of-the-triggering-sides-oidc-sub)

`make setup-finops-preflight-check` cannot succeed here. It identifies the account by the notification Topic, and the same first apply creates both the Topic and finops.

### After setup (step 8)

- [ ] The notification Topics have their subscriptions, and the heartbeat arrives the next morning: [3.4 of the ops-notification runbook](ops-notification.md#34-confirm-after-apply)
- [ ] The lock release was tried on the workload root, and the next drift run shows no drift: steps 10 and 11 of [3.5](member-bootstrap.md#35-the-workload-root-path)
- [ ] The runbooks of that account are done

  | Account | Runbooks |
  | --- | --- |
  | log-archive | [audit-evidence](audit-evidence.md), [ops-ledger](ops-ledger.md) |
  | security | [security-tooling](security-tooling.md) |
  | dev, stg, prd | [3.4 of image-registry](image-registry.md#34-after-the-apply-pass-values-to-the-triggering-side), [service-handoff](service-handoff.md) |

## 5. When a step fails

| Where | Go to |
| --- | --- |
| The account exists but is not in the state | The import steps of [3.8](organization-baseline.md#38-create-member-accounts) |
| The state key remains tainted after step 2 | Step 4 of [3.2](member-bootstrap.md#32-after-promotion-to-admin) |
| The import plan shows an addition | Do not merge. [3.3](member-bootstrap.md#33-importing-into-the-member-accounts-identity-root) |
| The bootstrap cannot be closed | [3.4](member-bootstrap.md#34-closing-the-bootstrap) |
| No heartbeat arrives | [3.4 of the ops-notification runbook](ops-notification.md#34-confirm-after-apply) |
