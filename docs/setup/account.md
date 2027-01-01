# Member account runbook

## 1. Overview

Take one member account from creation to the state where CI applies its workload root. Perform this once per account. This runbook owns only the order. Each step links to the section that owns the procedure.

`<env>` is one of `security`, `log-archive`, `dev`, `stg` and `prd`, the five accounts this repository declares. Adding an account outside these five is not covered.

| Performed by | Responsibility |
| --- | --- |
| Repository administrator | GitHub environments, secrets, deploy branches, Pull Requests and promotions |
| A person with the management account's profile | The secrets of the environments, and the checks on the organization side |
| A person with that account's break-glass role | The writes inside the account: the default VPC, the security contact and the Slack authorization |

## 2. Not tried in a real organization

> **Important**: Nobody has brought up a real organization with these steps. If a step does not reach its completion condition, do not go on. Section 5 has what to do for the failures that are known. For any other, record what happened in the Pull Request and hand back to the owner.

The manual CI run builds the declarations of every stage in the order of this runbook, and compares the trees and the moves between stages. It also runs Terraform's own tests and the Policies on the trees of the stages, against mock plans. [Starting tree](../../.github/workflows/README.md#starting-tree) says which checks run on which tree. That run needs the complete tree. In the middle of a bring-up it checks nothing, even when it succeeds.

CI makes those trees as if a person had confirmed everything that a stage asks for. It sees neither those confirmations, nor the approvals and promotions on GitHub, nor the applies, denials and recoveries in AWS. The following are known to be unconfirmed. The step numbers are those of the second table of section 4.

| Step | Not confirmed | If it does not hold |
| --- | --- | --- |
| 4 | Recovery when the apply stops after creating the key of the state Bucket ([3.2](member-bootstrap.md#32-after-promotion-to-admin)) | Go on only when the recovery confirms the same key. Otherwise stop |
| 8 | Whether the apply run that the creation of the deploy branch starts waits for approval or fails | Reject it if it waits, and leave it if it failed ([3.3](member-bootstrap.md#33-adding-both-roots)). Do not re-run or delete it |
| 10 | The admission of the first promotion against a real run | Follow [Stage 5 CI apply failed](bootstrap.md#stage-5-ci-apply-failed) of the bootstrap runbook |
| 12 | The lock release on both roots | Stop |
| 13 | That an SCP refuses `OrganizationAccountAccessRole` with an explicit deny after the bootstrap is closed | Stop. The step is not complete |

[2 of the management account runbook](admin.md#2-not-tried-in-a-real-organization) lists what is not confirmed in the management account. [3.5 of the ops-ledger runbook](ops-ledger.md#35-what-is-not-confirmed) and [4 of the security-tooling runbook](security-tooling.md#4-what-has-not-been-confirmed) list what is not confirmed in the work they own.

Do not skip a check or lower a protection setting to get past a stop.

## 3. Find where the account is

Look at two things, then confirm with the Pull Requests and promotions of that account. The table only suggests a place; it does not prove it. The step numbers are those of the second table of section 4.

| CI roles in the account | `deny-bootstrap-role` attached to the account | Likely place |
| --- | --- | --- |
| Absent | Attached | Before step 2 |
| Absent | Not attached | Steps 2 to 4 |
| Present | Not attached | Steps 5 to 13 |
| Present | Attached | Step 14 or later |

If the CI roles are absent but the account's state Bucket exists, or only some of the roles exist, do not start over. Find out what happened first.

## 4. Procedure

Work from top to bottom. Do not start a row until the completion condition of the previous row holds. The first table orders the changes across the accounts. Each "Bring up" row runs the whole second table for that account.

The first apply of the management account creates all five accounts ([3.8](organization-baseline.md#38-create-member-accounts)). Before you start, confirm that the account is `ACTIVE` in its declared OU.

The next account starts only after the heartbeat of this one arrived the next morning, so each account takes at least one day. If notifications do not arrive, a failure in the next account goes unnoticed too.

### Order across the accounts

| # | Change | Before you start | Completion condition |
| --- | --- | --- | --- |
| 1 | Bring up log-archive. It has no operations ledger, no receiver of GuardDuty findings and no audit reader yet | The [management account runbook](admin.md) is done through its step 11 | The last row of the second table, and `make setup-audit-evidence-vault-check` exits 0. The delivery-gap alarm can take up to one hour to become `ALARM` ([2 of the audit-evidence runbook](audit-evidence.md#2-confirmation-before-the-writers)) |
| 2 | Add the receiver of GuardDuty findings, and AWS Config in the management account: `make setup-audit-tree STEP=config DETECTORS_FILE=<file>`, then the same with `CONFIRMED=1` | `vault-check` and `make setup-audit-evidence-describe-key-check` exit 0, and `ALARM` was seen once. The detector IDs are copied into the file ([3.12 of the security-tooling runbook](security-tooling.md#312-read-the-guardduty-detector-ids)). The first item of [After setup](admin.md#after-setup-step-12) of the management account runbook holds. Compare the detector IDs again right before the promotion | Promoted to log-archive first and to `admin` second. After the first, `vault-check` exits 0. After the second, `make setup-audit-evidence-writer-check` exits 0 |
| 3 | Bring up security | Before the first plan: the Macie session, the trusted access and the delegated administrators are confirmed | The last row of the second table, `writer-check` exits 0, and 3.1, 3.2, 3.4 and 3.6 to 3.10 of the [security-tooling runbook](security-tooling.md) are done. Leave out 3.5: it is for an organization that once designated the delegated administrators in more regions, and it cannot be done after the bootstrap is closed |
| 4 | Add the audit reader: `make setup-audit-tree STEP=reader`, then with `CONFIRMED=1` | Row 3 is done, and a finding from after the export destination was placed has reached the receiving Bucket and the vault ([3.6 of the security-tooling runbook](security-tooling.md#36-confirm-the-guardduty-finding-export-destination)). While there is no such finding, wait | Promoted to log-archive. `make setup-audit-evidence-reader-check` and `vault-check` exit 0, and a drift run that started after the promotion shows no drift |
| 5 | Bring up dev, stg and prd, one at a time in this order | Row 4 is done | For each: the last row of the second table, and `writer-check` exits 0 |
| 6 | Place the operations ledger in log-archive: `make setup-audit-tree STEP=ledger`, then with `CONFIRMED=1` | prd is closed, and the three ops-migrate roles exist in all six accounts ([3.1 of the ops-ledger runbook](ops-ledger.md#31-create-the-record-bucket-in-the-log-archive-workload-root)) | Promoted to log-archive with a successful apply, and `make setup-ops-ledger-stage2-check` exits 0 |
| 7 | Switch the five other identity roots to the ledger key and finish the bring-up: `make setup-audit-tree STEP=ledger-key`, then with `CONFIRMED=1` | Row 6 is done | The applies of admin, security, dev, stg and prd succeeded, and `.github/starting-tree.json` is gone |

An exit code of 0 can come with a line that starts with `⚠️`. Copy that line into the Pull Request together with the results. What it lists has not been confirmed.

Until rows 6 and 7 are done, `ops-migrate` does not work in any env, and no check turns red to say so. Do not dispatch it. If an account needs an out-of-band operation before then, stop and hand back to the owner.

After the bring-up is finished, do not run section 2 of the [audit-evidence runbook](audit-evidence.md#2-confirmation-before-the-writers). Section 3 is the confirmation once the writers deliver.

### Order inside one account

| # | Step | Procedure | Completion condition |
| --- | --- | --- | --- |
| 1 | Confirm who can write | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | Nobody but the owner has write access: people, GitHub Apps and deploy keys |
| 2 | Open the bootstrap | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | Promoted to `admin`. The stack instances are `CURRENT`, the break-glass role can be entered, and the deploy branch does not exist |
| 3 | Declare the env on GitHub | [3.1](member-bootstrap.md#31-before-merging-the-bootstrap-pull-request) | Merged into the line. The environments, secrets and approvers match the declaration, and no run of a branch of the same name is left |
| 4 | Create the bootstrap resources | [3.2](member-bootstrap.md#32-after-promotion-to-admin) | Promoted to `admin`, and the Pull Request that removes `creating` shows no changes and is merged. If `creating` stays, `PLAN-SBW-11` stops the plan of the management account |
| 5 | Build the tree that has both roots, on a local branch | [3.3](member-bootstrap.md#33-adding-both-roots) | `make setup-member-tree ENV=<env> STAGE=3 CONFIRMED=1` succeeded. No Pull Request yet |
| 6 | Prepare what the first plan reads | The list below. The Slack authorization comes before step 5 | Every item of the list holds |
| 7 | Merge both roots into the line | [3.3](member-bootstrap.md#33-adding-both-roots) | The plan of the identity root shows only imports and the one update of the state key, and the plan of the workload root shows only creations and the imports it declares |
| 8 | Create and protect the deploy branch | [3.3](member-bootstrap.md#33-adding-both-roots) | `make deploy-branch-created-check DEPLOY_ENV=<env>` exits 0, and the environments are applied after it |
| 9 | Remove the mark `bringing_up` | [3.3](member-bootstrap.md#33-adding-both-roots) | Merged into the line |
| 10 | Promote for the first time | [3.4](member-bootstrap.md#34-promoting-and-confirming) | `apply-<env>-identity` and `apply-<env>-workload` succeeded in the same attempt of one run |
| 11 | Remove the bring-up approvers | [3.4](member-bootstrap.md#34-promoting-and-confirming) | `bringing_up_reviewers` no longer names the env, and the environments are applied |
| 12 | Try the lock release | [3.4](member-bootstrap.md#34-promoting-and-confirming) | Tried on both roots. The member's identity plan shows no changes, and no identity change waits for promotion |
| 13 | Close the bootstrap | [3.5](member-bootstrap.md#35-closing-the-bootstrap) | Promoted to `admin`, and `OrganizationAccountAccessRole` is refused with an explicit deny of an SCP |
| 14 | Clean up | [3.5](member-bootstrap.md#35-closing-the-bootstrap) | Promoted to `admin` with no changes, then to the env itself. dev, stg and prd only: the hand-over parameter is confirmed ([service-handoff](service-handoff.md)) |
| 15 | Confirm the rest | The list below | Every item of the list holds |

The default VPC can be deleted only before step 13. After the bootstrap is closed, do not put the account back into `bootstrapping`, even if a default VPC remains.

Promote dev, stg and prd one at a time in this order. A promotion to prd is accepted only when dev or stg already succeeded with the same commit ([ADR-0026](../adr/0026-branch-protection-and-required-checks.md) decision 43).

### Before the first plan (step 6)

The CI plan of the Pull Request reads these, so prepare them before you open it, not before the merge. Run the entry points in the tree of step 5: they read the region from the roots of the env, and no earlier tree has them.

- [ ] No default VPC remains in any region: [3.6 of the account-baseline runbook](account-baseline.md#36-delete-the-default-vpc-once), with the profile of that account's break-glass role. The first plan of the workload root fails if one is left
- [ ] The security contact parameter exists: [3.2](account-baseline.md#32-place-the-alternate-contact-parameter)
- [ ] Nothing blocks the creation of AWS Config: [3.1](account-baseline.md#31-before-wiring-confirm-that-nothing-blocks-config-creation)
- [ ] No anomaly monitor, subscription or budget exists: [3.1 of the finops runbook](finops.md#31-before-wiring-confirm-there-is-no-anomaly-monitor-subscription-or-budget). The plan does not read this; it is here because it needs the same tree
- [ ] The Slack workspace is authorized, and the Chatbot service-linked role exists: [3.3](member-bootstrap.md#33-adding-both-roots) of the member account bootstrap runbook
- [ ] dev, stg and prd only: the publish environments are protected: [3.0 to 3.3 of the image-registry runbook](image-registry.md#30-confirm-the-shape-of-the-triggering-sides-oidc-sub)

### After setup (step 15)

- [ ] The notification Topics have their subscriptions, and the heartbeat arrives the next morning: [3.4 of the ops-notification runbook](ops-notification.md#34-confirm-after-apply)
- [ ] The next drift run shows no drift: [3.4](member-bootstrap.md#34-promoting-and-confirming)
- [ ] The runbooks of that account are done

  | Account | Runbooks |
  | --- | --- |
  | log-archive | [audit-evidence](audit-evidence.md) |
  | security | [security-tooling](security-tooling.md), the sections that row 3 of the first table names |
  | dev, stg, prd | [3.4 of image-registry](image-registry.md#34-after-the-apply-pass-values-to-the-triggering-side), [service-handoff](service-handoff.md) |

## 5. When a step fails

| Where | Go to |
| --- | --- |
| The account exists but is not in the state | The import steps of [3.8](organization-baseline.md#38-create-member-accounts) |
| The state key remains tainted after step 4 | Step 4 of [3.2](member-bootstrap.md#32-after-promotion-to-admin) |
| The import plan shows an addition | Do not merge. [3.3](member-bootstrap.md#33-adding-both-roots) |
| The plan of a workload root fails with `PLAN-LOGS-04` | Look for a `depends_on` on the module call. While its target has pending changes, the data sources inside the module are read after apply and are missing from the plan's `prior_state` |
| The first apply of security fails in the read right after it creates the organization trail | The failure table of [`usecases/security-tooling/README.md`](../../usecases/security-tooling/README.md) |
| The bootstrap cannot be closed | [3.5](member-bootstrap.md#35-closing-the-bootstrap) |
| No heartbeat arrives | [3.4 of the ops-notification runbook](ops-notification.md#34-confirm-after-apply) |
