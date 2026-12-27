# Account closure runbook

## 1. Overview

This document decides the order in which one env's account is retired and closed, and names what has to exist first. **It cannot be carried through with the present tree.** The parts in 4 do not exist, and they are made by the change that decides to close an account. No account has been closed with this procedure.

| Performed by | Responsibility |
| --- | --- |
| Platform owner | Decides to retire the env, and approves the one account to close |
| Repository administrator | The Pull Requests that take the env out, and the readings before and after |
| Service side | Decides which of its data to keep, and copies it |

- Covered: the accounts of dev, stg and prd
- Unsupported: the accounts of security and log-archive, and the management account. The other accounts depend on them for detection, evidence and the organization itself
- `organization_admin` is denied `organizations:CloseAccount`, and the SCP `deny-leave-and-close` denies it to members ([organization-baseline/ADR-0204](../../usecases/organization-baseline/docs/adr/0204-identity-center-permission-sets.md) decision 3). Neither stops the management account's root and break-glass role. Do not close an account with them outside this procedure

## 2. What closing does

From the AWS Organizations User Guide ("Close a member account"), the AWS Account Management Reference Guide ("Close an AWS account") and the `CloseAccount` API reference. Read them again before starting.

- The account becomes `SUSPENDED` and stays in the organization for 90 days. It counts toward the account quota during that time
- It can be reopened only within the 90 days, and charges for what remained in it start again. After that AWS deletes its content, and it cannot be reopened
- The account ID, and the email it had when it was closed, cannot be used for another account
- Outstanding Reserved Instances and Savings Plans stay payable. AWS Marketplace subscriptions are not cancelled
- A trail that a user created in the account can keep delivering unless it is deleted before closing
- The number of accounts that can be closed in a rolling 30 days, and at the same time, is limited

## 3. Before you start

Stop here unless all of these hold.

- An ADR by the platform owner decides to retire the env. Six accounts are fixed by [ADR-0604](../adr/0604-state-split-by-apply-role.md) decision 1, so that decision changes too. For prd, it also decides what replaces it as the starting point of a release
- Every part in 4 is made and promoted, or the ADR says why it is not needed
- You have read the table in 4 against the present tree. It says why the tree stopped when it was written

## 4. Parts to make when closing is decided

| Part | Why the tree stops without it |
| --- | --- |
| An OU for suspended accounts | The input validation of `deployment-identity` accepts four OU names |
| An SCP that freezes the account | `PLAN-ORG-04` refuses a denial of every request, because it would also deny the recovery sessions of `sts:AssumeRoot` |
| An RCP for the suspended OU | The RCP `data-perimeter-prod-principals` admits principals in the Prod OU, so attaching it to the suspended OU leaves access from Prod open. The SCP `data-perimeter-prod-resources`, which keeps NonProd away from Prod, matches the path of the Prod OU, so it stops covering a prd account that leaves that OU |
| SCPs that list the envs | The exceptions of `deny-enable-region` name five member envs, and `PLAN-ORG-15` fixes their number |
| Account ID list | The log-archive roots look up every env in the list that the management account shares, so they fail when one is missing |
| Reader of past operation records | `ops-ledger` builds its writers and readers from one list, so taking out the env also takes out the reader of its past records |
| Email parameter | Its keys must match the declared envs exactly, so a step that accepts one extra key is needed |
| The path that closes the account | Closing is a direct write, so it needs an exception in [ADR-0601](../adr/0601-change-delivery-path.md) decision 11 and an entry point that compares the ID with the approved one, and that can be rerun when the result is unknown |
| StackSets | Two StackSets target the Root. How they behave on a closed account is not confirmed |

## 5. Order

1. Tell the service side the date. The service side decides which data to keep and copies it
2. Read what depends on the account: delegated administrators, contracts and commitments, AWS Marketplace subscriptions, domains, keys, repositories and roles that other accounts refer to, and what it sends to the evidence vault. Read the closing quota
3. Take the env's CI and roots out of the declarations, and keep the resources and the state. While the env's plan is a required check, freezing the account makes that plan fail, and then even the Pull Request that undoes the freeze cannot be merged
4. Move the account to the suspended OU. To undo, move it back, and then revert 3
5. Confirm that nothing in the account produces findings any more and that the last delivery reached the vault, and then take it out of the senders of evidence. If you cannot confirm it, do this after closing
6. Remove the assignments and the policies attached directly to the account. Read that they are gone. In a separate promotion, take the account out of Terraform's management with a `removed` block and a permission limited to that address. **Do this before closing.** The Provider reads a closed account as one that does not exist, so if it is still managed, the next plan creates a new account
7. The platform owner approves the one account by its ID, and it is closed through the path in 4
8. Read that its state is `SUSPENDED`. Record the date, the last day it can be reopened, and the email that cannot be used again, in a place that is not public
9. Remove what was opened for this: the permission for the `removed` block right after 6, the extra key of the email parameter, and the permission to close

Do not destroy the resources with `terraform destroy` first, and do not remove the account from the organization. The first opens the protection of every stateful resource, and the second takes the SCPs off the account.

The retirement of the sandbox account (#2001, #2019, #2033) is a precedent for steps 3, 6 and 9. They were written against the tree of that time, so do not apply them as they are.
