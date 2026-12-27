# finops runbook

## 1. Overview

The order across the runbooks is owned by the [management account runbook](admin.md) and the [member account runbook](account.md).

Each account keeps a resident monthly budget and cost anomaly detection ([`usecases/finops/README.md`](../../usecases/finops/README.md)). The configuration is created when the account's workload root calls finops and CI applies it. A person does two things: a check before applying the change that makes a member account's root call finops, and the activation and the ending of the tag key that tells service costs apart, in the management account.

| Performed by | Responsibility |
| --- | --- |
| A person who holds the account's read-only profile | The check before wiring |
| The repository administrator | The Pull Request that makes the root call finops, and those that activate and end the key |
| A person who holds the management account's read-only profile | The checks around activation (3.2, 3.3) |

Perform 3.1 in each member account that wires finops (security, log-archive, dev, stg, prd), with that account's read-only profile. The management account is out of scope of 3.1. It is correct for the management account to hold the AWS services monitor and subscription as bootstrap artifacts ([`bootstrap.md`](bootstrap.md) 2-4, finops/ADR-0001 decision 4).

The account's workload root must already call ops-notification and be applied. finops notifies the ops-notification Topic in the same account, and the entry point of this runbook also uses that Topic to confirm which account it is looking at. The entry point reads the region from the provider region of the `ENV` workload root (`env/<ENV>`). It does not work for an env that has no such root.

## 2. State after setup

- At the point before wiring, a member account that wires finops has no anomaly monitor, no anomaly subscription, and no budget. The later finops apply creates all of them
- After 3.2, the key `<project>:service` is `Active` as a cost allocation tag in the management account, and Cost Explorer can group costs by it

## 3. Procedure

### 3.1 Before wiring, confirm there is no anomaly monitor, subscription, or budget

In a member account, do this before the merge into its deploy branch.

1. Run the entry point below. It prints every item as `✅` or `❌`. If any item is NG, it ends NG

   ```sh
   make setup-finops-preflight-check PROFILE=<そのアカウントの読み取りの profile> ENV=<env>
   ```

   - The env's ops-notification Topic exists in the credentials' account. An empty list comes back from any account, so a Topic that carries the env name confirms which account is being looked at. If it is absent, the entry point ends NG without reading the anomaly and budget lists
   - No anomaly monitor exists. A member account can have at most one AWS managed monitor, and if one exists, creating the finops monitor fails. A custom monitor created by hand also counts as a leftover you must know about before wiring
   - No anomaly subscription exists
   - No budget exists. If a budget with the same name exists, creating the finops budget fails. A budget created by hand under a different name also counts as a leftover you must know about before wiring

   The account confirmation goes only as far as the Topic with the env's name existing in the credentials' account. The entry point cannot detect a mix-up where you pass the profile of another account that holds a Topic with the same project and env name (such as an old account before it was recreated).

   The entry point only reads. It reads the Topic name from the `usecases/ops-notification` Terraform on every run. The output is only counts and monitor types; it does not print account IDs, ARNs, or names. In an account with no budget, the aws CLI prints nothing for the budget list and exits with code 0. The entry point uses `--query` to extract two values, the list and the continuation token, and reads a list the aws CLI prints as `null` (a field absent from the response) as zero items. When nothing is printed at all, it fails instead of reading zero items. The aws CLI also prints the same `null` for a response that has only unknown fields and for a body that cannot be parsed as JSON, so the entry point cannot tell those apart from a response with no budget.

2. If the heading line (`# env <env> のアカウントの…`) and the item lines are not printed, and the entry point ends after printing only a single diagnostic line starting with `❌`, nothing has been confirmed. When you pass the management account (`admin`) as `ENV`, the diagnostic says it is out of scope. When you pass a name that has no workload root (`env/<ENV>`), the entry point cannot read the region and stops with a diagnostic that the root's `backend.tf` is missing. When a list cannot be read or interpreted, check the credentials' expiry, the read permissions (`sns:GetTopicAttributes`, `ce:GetAnomalyMonitors`, `ce:GetAnomalySubscriptions`, `budgets:ViewBudget`), and that Cost Explorer is available in the account, then redo 1

3. If NG, do not wire. If the Topic line is NG, either the profile belongs to another account or ops-notification has not been applied yet. If the monitor, subscription, or budget line is NG, confirm what created it, decide whether to delete or keep it, then redo 1. finops does not import existing monitors, subscriptions, or budgets

### 3.2 Activate the key that tells service costs apart

Do this in the management account after a resource with the tag `<project>:service` exists in some account of the organization. Until the key appears in the billing data (up to 24 hours), the activation API fails ([finops/ADR-0002](../../usecases/finops/docs/adr/0002-separate-service-costs-by-one-tag-key.md) decision 6).

1. Confirm that the key has appeared. Exactly one entry comes back, `TagKey` matches including case, and `Status` is `Inactive`. If the list is empty, wait and repeat. If it is already `Active`, find out who activated it before going on. The profile needs `ce:ListCostAllocationTags`

   ```sh
   aws ce list-cost-allocation-tags --profile <管理アカウントの読み取りの profile> --tag-keys <project>:service
   ```

2. Confirm that there is room. An organization can have at most 500 active keys. If the command fails and prints no number, do not go on

   ```sh
   aws ce list-cost-allocation-tags --profile <管理アカウントの読み取りの profile> --status Active --output json --query 'length(CostAllocationTags)'
   ```

3. Make one Pull Request that sets `service_cost_tag_active` to `true` in both `env/admin/identity/main.tf` (deployment-identity) and `env/admin/main.tf` (finops). Promote it once to the management account. The identity root is applied first, so the permissions are attached before the workload root uses them
4. In the plan of the promotion, confirm that the workload root only creates one `aws_ce_cost_allocation_tag`, and that the identity root only adds `ce:ListCostAllocationTags` and `ce:UpdateCostAllocationTagsStatus`
5. After the apply, run the command of 1 again and confirm that `Status` is `Active`. The Provider does not report an error the API returns inside a successful response, so a green apply alone does not show the activation. If it is still `Inactive`, the next plan shows the difference; confirm 1 and 2, then apply again. Up to 24 hours after `Active`, open Cost Explorer in the management account, group by this tag, and confirm that new costs are split by it
6. If the workload root failed with `AccessDenied` right after the identity root attached the permissions, a propagation delay is likely. Re-run the failed job once
7. Costs before the activation are not split by the key. If they are needed, a person requests a backfill once in the management account's Billing console. CI has no permission for it

While `service_cost_tag_active` is `true`, the management account's apply role can also change the status of other cost allocation tags. The update Action cannot be narrowed by key.

### 3.3 End the key

Deleting the resource sends `Inactive` for the key, and Cost Explorer stops splitting new costs by it. Never set both inputs to `false` in one Pull Request: the identity root is applied first, so the permissions would be gone before the workload root deletes the resource.

1. The first Pull Request deletes the resource
   - Set `service_cost_tag_active` of finops to `false` in `env/admin/main.tf`. Leave the one of deployment-identity `true`
   - Remove `prevent_destroy` from `usecases/finops/internal/cost-allocation/main.tf`
   - In `stateful_protection.allow` of `conftest/plan/decl.json`, allow only the address `module.finops.module.cost_allocation.aws_ce_cost_allocation_tag.service[0]` of the root `admin-workload`, with the reason and `"actions": ["delete"]`. Without `actions`, a replacement and a removal from management pass too. Do not remove the type from `protected_types`
2. Promote it to the management account, and after the apply confirm with the command of 3.2 step 1 that `Status` is `Inactive`. If it is still `Active`, do not go on to 3: the Provider does not report an error inside a successful response, so the resource can be gone from the state while the key stays active. Make a Pull Request that sets the input of finops back to `true`, puts `prevent_destroy` back and removes the entry of `stateful_protection.allow`, apply it, and start again from 1
3. The second Pull Request removes the permissions and closes the exception
   - Set `service_cost_tag_active` of deployment-identity to `false` in `env/admin/identity/main.tf`
   - Remove the entry added to `stateful_protection.allow`, and put `prevent_destroy` back
4. Promote it to the management account, and confirm in the plan that the identity root only removes the two Actions. An entry left in `stateful_protection.allow` fails the next plan (`PLAN-STATE-11`), but no check fails when the input of deployment-identity or `prevent_destroy` is not put back. If the input is forgotten, the permission to change the status of every cost allocation tag stays
