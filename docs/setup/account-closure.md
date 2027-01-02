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
- `organization_admin` is denied `organizations:CloseAccount`, which closes a member from the management account. The SCP `deny-leave-and-close` denies `account:CloseAccount`, with which a member closes itself ([organization-baseline/ADR-0007](../../usecases/organization-baseline/docs/adr/0007-identity-center-permission-sets.md) decision 3). Neither stops the management account's root and break-glass role. Do not close an account with them outside this procedure

## 2. What closing does

From the AWS Organizations User Guide ("Close a member account", "Reopen a member account", "Monitor the state of your AWS accounts"), the AWS Account Management Reference Guide ("Close an AWS account") and the Organizations API reference. Read them again before starting.

- The request is processed in the background. The account's `State` is `PENDING_CLOSURE` while it is processed, and the account still works. It then becomes `CLOSED`. The older `Status` field shows `SUSPENDED` for a closed account and is being retired, so read `State`
- The account stays in the organization for 90 days from the day it was closed, and counts toward the account quota during that time
- It can be reopened only within the 90 days, by a request to AWS Support from the management account. Charges for what remained in it start again. After that AWS deletes its content, and it cannot be reopened
- The account ID, and the email it had when it was closed, cannot be used for another account
- Outstanding Reserved Instances and Savings Plans stay payable. AWS Marketplace subscriptions are not cancelled
- A trail that a user created in the account can keep delivering unless it is deleted before closing
- The number of accounts that can be closed in a rolling 30-day period, and at the same time, is limited

## 3. Before you start

Stop here unless all of these hold.

- An ADR by the platform owner decides to retire the env. Six accounts are fixed by [ADR-0027](../adr/0027-state-split-by-apply-role.md) decision 1, so that decision changes too
- The same decision says how the remaining envs are promoted. The promotion of prd is accepted only after dev or stg (`after` in `.github/settings/branches.json`). [ADR-0026](../adr/0026-branch-protection-and-required-checks.md) decision 43 has the condition. To retire prd, it also names the branch that takes over `release_base`, where a release starts
- Every part in 4 is made and promoted, or the ADR says why it is not needed
- You have read the table in 4 against the present tree. It says why the tree stopped when it was written

## 4. Parts to make when closing is decided

| Part | Why the tree stops without it |
| --- | --- |
| An OU for suspended accounts | The input validation of `deployment-identity` accepts four OU names. `PLAN-OBP-*` requires that the permission to move into and out of the OU was already applied, and `PLAN-ORG-*` compares each account's OU and each policy's targets with the declaration in `conftest/plan/decl.json` |
| An SCP that freezes the account | `PLAN-ORG-04` refuses a denial of every request, because it would also deny the recovery sessions of `sts:AssumeRoot`. An SCP does not apply to service-linked roles, so a freeze alone does not stop detection and delivery |
| Policies of the suspended OU | An account that leaves Workloads loses every SCP and RCP attached there. Decide which of them the suspended OU keeps. The RCP `data-perimeter-prod-principals` admits principals in the Prod OU, so it does not close access from Prod. For prd, the SCP `data-perimeter-prod-resources` on NonProd matches only resources in the Prod OU, so it stops covering prd after the move |
| Account ID kept outside the account resource | The shared list of account IDs is built from the managed accounts. Taking the account out of management removes its ID, and then the log-archive roots stop at plan. `deny-enable-region` and `PLAN-ORG-15` read the ID from the account resource and not from the list, so each of them has to change too |
| A way to stop the account as a source of findings and records | Step 6 of section 5 takes the account out of the senders of evidence only after the source has stopped. The freeze does not stop it, and reading the versions that already arrived does not show that no more will come |
| Reader of past operation records | `ops-ledger` builds its writers and readers from one list, and the reader is a role in the retired account |
| Email parameter | Its keys must match the declared envs exactly, so a step that accepts one extra key is needed |
| The path and the principal that close the account | `ops-migrate` may write to a resource removed from the state ([ADR-0024](../adr/0024-change-delivery-path.md) decision 11, [ADR-0029](../adr/0029-out-of-band-aws-operations.md) decision 1), but the operations it accepts do not include closing an account. `PLAN-DIORG-02` refuses the permission in the governance role. Only the management account's break-glass role holds it, without a limit to one account. Decide the path and a principal limited to this account |
| StackSets | Two StackSets target the Root. How they behave on a closed account is not confirmed. Decide what result to expect after the move, which 5 reads before closing, and after closing |

## 5. Order

1. Tell the service side the date. The service side decides which data to keep and copies it
2. Read what depends on the account: delegated administrators, contracts and commitments (Reserved Instances, Savings Plans), AWS Marketplace subscriptions, domains, keys, repositories and roles that other accounts refer to, and what it sends to the evidence vault. Read the closing quota
3. Copy what can be read only from inside the account, and confirm that it can be read from another account: the state of the platform side and of the service side, and the operation records. After the freeze or the closing, a role in the account may no longer read them
4. Take the env out of the promotion path, and promote every remaining env once with the changed declaration. If prd remains, this includes prd itself, after the env that now comes before it. Go on only when each was accepted and applied. Then remove its required check, its workflows and its roots, in this order, and keep the resources and the state. While the env's plan is a required check, freezing the account makes that plan fail, and then even the Pull Request that undoes the freeze cannot be merged
5. Promote the suspended OU and the permission to move accounts first, then its policies. Attach an RCP in a promotion of its own ([organization-baseline/ADR-0002](../../usecases/organization-baseline/docs/adr/0002-organizational-units-and-policies.md) decision 4), read the policy and its targets right after it, and go on only when the CI plan and apply of every remaining env have succeeded after it. Move the account in a later promotion, together with the declaration of the check. Then read the result of the two StackSets
6. Stop the account as a source of findings and records, and confirm that it stopped. If you cannot confirm it, stop here and keep the receiving side, the replication rules and the ID as they are. Then take the account out of the senders of evidence, while its ID is still in the shared list. For GuardDuty, do section 6 of [`audit-evidence.md`](audit-evidence.md) to the end. That the last delivery arrived is not enough, because versions that were never replicated can remain. For Config there is no such procedure, so the change that decides to close makes one. The organization trail needs no change
7. Remove the assignments and the policies attached directly to the account, and read that they are gone. Confirm that everything that needs the ID reads the kept one. In a separate promotion, take the account out of Terraform's management: a `moved` block to a single address, a `removed` block with `destroy = false`, and an entry in the allow list of `conftest/plan/decl.json` that has the new address, `previous_address` and `actions = ["forget"]`. An entry with only the address also lets a deletion through. **Do this before closing.** The Provider reads a closed account as one that does not exist, so if it is still managed, the next plan proposes a new account
8. Confirm that the next plan has no creation of an account. Do not go on while it has one
9. The platform owner approves the plan of the path in 4, which names this account ID and the closing and nothing else, and it is closed through that path with exactly the approved plan. If the result is unknown, do not send the request again. Read the account's `State` and the operation record, and stop until you know whether the request was accepted. Only when it was not accepted, plan again and ask for a new approval
10. Read with `DescribeAccount` until `State` is `CLOSED`. Record the date, the last day it can be reopened, and the email that cannot be used again, in a place that is not public
11. Remove what was opened for this: the permission for the `removed` block right after 7, the extra key of the email parameter, the kept ID, and the permission to close. Remove the kept ID last, when nothing refers to it: Config, `ops_envs`, the exceptions of `deny-enable-region`, and the retired lists of both log-archive roots. An env that leaves a retired list while its ID is still shared becomes a finding account again, and an ID that leaves first stops the plan of both roots. So neither order works with the present declaration. The part of 4 that keeps the ID has to make the finding accounts independent of it. Until then, keep the ID and the retired lists. Before you remove them, confirm that the plans of both log-archive roots do not add the account back

To undo, do these in order, and skip what you had not reached.

1. Settle whether the closing was requested and accepted. While `State` is `PENDING_CLOSURE`, or while you do not know, change nothing. An account that still shows `ACTIVE` is not proof that no request was accepted, so read the operation record too. If it is `CLOSED`, ask AWS Support to reopen it within the 90 days, and wait for `ACTIVE`
2. If 7 was done, import the account with the same ID, and confirm that the plan has neither a creation nor a replacement. Do not only revert, because the plan would propose a new account
3. If 6 was started, restore the receiving side, the replication rules and the lists of the evidence vault, and then the source
4. Move the account back to its OU, and then revert step 4 of the order above

Do not destroy the resources with `terraform destroy` first, and do not remove the account from the organization. The first opens the protection of every stateful resource, and the second takes the SCPs off the account.

The retirement of the sandbox account (#2001, #2019, #2033) is a precedent for steps 4, 7 and 11. They were written against the tree of that time, so do not apply them as they are.
