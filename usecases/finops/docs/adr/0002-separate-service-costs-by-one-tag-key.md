# ADR-0002: Tell apart the costs of several services in one account by one tag key, and do not split budgets

- Status: Accepted
- Date: 2026-12-27
- Scope: finops
- Related: repository-wide/ADR-0008, repository-wide/ADR-0011, repository-wide/ADR-0027, repository-wide/ADR-0028, finops/ADR-0001, deployment-identity/ADR-0003, deployment-identity/ADR-0005

## Context

The dev, stg and prd accounts can hold several services from the service platform. The account total alone does not tell which service a cost belongs to.

A cost allocation tag takes effect on costs after it is activated. It can be applied back over the past 12 months, but not to costs incurred before the tag was attached (AWS Billing User Guide). Only the management account can activate one, and the activation API fails until the key appears in the billing data.

## Decision

1. The key of the tag that tells service costs apart is one: `<this repository's project>:service`.
2. The value is the logical name of the service (lowercase letters, digits and hyphens). Resources shared within the service platform use `shared`, and `shared` is not used as a service name.
3. Pass the key in the handover contract to the service platform (repository-wide/ADR-0028 (cross-account-values-via-shared-parameter) decision 8). This repository neither receives nor holds the list of service names and values.
4. This key separates costs for viewing only. Budgets and anomaly detection stay per account (finops/ADR-0001 decisions 2, 3 and 5).
5. `finops` in the management account holds the resource that activates the key as a cost allocation tag, because only the management account can activate it.
6. The boolean input `service_cost_tag_active` expresses the stage of activation (no default, not nullable, `true` only when `env` is `admin`). The activation API fails until a resource with the key appears in the billing data, so keep it `false` until then. `false` means "not managed here" and does not say that the key is inactive on the AWS side.
7. Attach the permissions for activation to the CI roles only while the same input is `true`. The update Action cannot be narrowed by key, so while they are attached the management account's apply role can also change the status of other keys.
8. After activation, stop deletion, deactivation and a change of the key at plan. To end it, make a change that allows only that deletion, with a reason, and remove the permissions after the apply.

## Alternatives considered

### Option A: Split budgets per service

This repository would hold the amounts, the destinations and the list of services. The same holds for a form that builds the filter internally from typed inputs.

### Option B: Use only `aws:ecs:serviceName`, which ECS attaches

It is attached only to ECS tasks and their volumes, and does not separate databases or load balancers.

### Option C: Group with Cost Categories

The rules need the list of services.

### Option D: Attach a common tag to every resource of this repository

The cost of the foundation is visible by subtracting the services' share from the account total. Every resource in six accounts would show a diff and need tag permissions.

### Option E: Make activation a manual procedure

If the key is set back to inactive, no diff shows it.

### Evaluation

| Axis | Option A | Option B | Option C | Option D | Option E | Adopted |
| --- | --- | --- | --- | --- | --- | --- |
| Security | Medium | High | Medium | Low (tag permissions per type) | High | Medium (the update Action cannot be narrowed by key) |
| Testability | Medium | Medium | Medium | Medium | Low (no diff) | High |
| Contract Clarity | Low (list of services) | Low (misses other resources) | Low (list of services) | Medium | Medium | High |
| Maintainability | Low | High | Low | Low | Medium | High |
| Scope Control | Low | High | Low | Low | Medium | High |

For the definitions of the axes, see repository-wide/ADR-0002 (architecture-principles).

## Guarantee scope

- Guaranteed: the key in the contract is as in decision 1. The key that is activated is the same one, it is placed only in the management account, and ending it after activation stops at plan
- Not guaranteed:
  - **That the service side attaches the tag. No check stops an omission.** The basic rules of tag policies do not stop creation without the tag (AWS Organizations User Guide)
  - Any distinction within the costs that have no key. The foundation, costs that do not support tags, and omissions are mixed
  - That the activation API succeeds. The Provider does not look at `Errors` in the response, so a person reads the status after the apply

## Verification

- Unit Test and Contract Test: `tests/` of `finops` confirms with a mock plan that the resource is absent while the input is `false`, that the key and status are as decided while it is `true`, and that `true` is refused outside `admin`. `tests/` of `deployment-identity` confirms the key in the contract and that the permissions exist only in the management account while the input is `true`
- Policy Test (`make tf-policy`): `PLAN-FINOPS-06` fails a cost allocation tag whose key or status differs from the declaration, or that is outside the management account's workload root. The declaration of protected types fails its deletion. The check of the handover contract fails a contract whose key differs from the same declaration
- Actual activation and its appearance in Cost Explorer are not checked by a test. The steps in `docs/setup/finops.md` have a person read them

## Consequences

The version of the handover contract goes up, and the receiving side needs to read the new version. The management account's CI roles need two more Cost Explorer Actions while the input is `true`.

## Conditions for revisiting

- When a use that incurs cost, such as ECS, is handed over to the service platform (this tag can be attached as a condition to the creation permission)
- When detecting overruns per service becomes necessary (decision 4)
