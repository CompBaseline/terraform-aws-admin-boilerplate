# ADR-0106: Place the ECS Container Insights default as `enhanced` in the regions in use of the six accounts

- Status: Accepted
- Date: 2026-12-27
- Scope: account-baseline
- Related: repository-wide/ADR-0204, repository-wide/ADR-0207, repository-wide/ADR-0209, account-baseline/ADR-0001, account-baseline/ADR-0101, account-baseline/ADR-0201, deployment-identity/ADR-0201

## Context

ECS has account settings. Each exists once per account x region, and applies to every principal that has no setting of its own (`PutAccountSettingDefault` in the ECS API Reference).

The default of `containerInsights` is `disabled`. AWS recommends Container Insights with enhanced observability over Container Insights (Amazon ECS Developer Guide). The setting applies only to clusters created after it is set.

Security Hub's ECS.12 (Medium) fails a cluster that has no Container Insights.

The Provider's `aws_ecs_account_setting_default` PUTs the value on create and update. It reads the value that applies to the calling principal. On delete, it PUTs `disabled` for `containerInsights`.

## Decision

1. Of the ECS account settings, it holds only `containerInsights`, with the value `enhanced`.
2. It is placed in the regions in use (`used_by_partition` of `modules/default-regions`) of the six accounts. The setting itself is free, but observation costs arise when a cluster that has it enabled runs. It is treated the same as the costly recording of repository-wide/ADR-0209 decision 1.
3. It holds no other ECS account setting.
   - Those whose default matches the recommendation, or that cannot be turned off: `defaultLogDriverMode`, `tagResourceAuthorization`, and the three long ARN settings
   - Those decided by requirements, with no single recommended value: `fargateTaskRetirementWaitPeriod`, `fargateFIPSMode`, `dualStackIPv6`, `awsvpcTrunking`, `fargateEventWindows`
   - The read-only one: `guardDutyActivate`
4. The value and the regions are not inputs. To change the value for one cluster, the service side writes it in the cluster's `settings`. The cluster's value wins over the account default. This use case does not stop that.
5. In the member accounts, only the CI apply role can change the account default and the per-principal overrides (account-baseline/ADR-0201 decision 8). SCPs do not apply to the management account, so it cannot be denied there.
6. The existing value is not imported. The first apply PUTs the declared value. The previous value does not appear in the plan, so a person reads the current value right before the first promotion of each account.

## Alternatives considered

### Option A: Set `enabled`

It departs from the AWS recommendation. There are fewer metrics, but each costs more (USD 0.30 against USD 0.07 per month in Tokyo).

### Option B: Place in the 17 regions enabled by default

In the member accounts, an SCP denies creating a cluster in a region not in use. Only permissions and network destinations increase.

### Option C: Place only in dev, stg and prd

Branches and checks for the exclusion increase. Placing it in an account without clusters costs nothing.

### Option D: Hold no setting, and leave it to the cluster declarations

A cluster that omits the setting leaves observation without anyone noticing.

### Evaluation

| Axis | Option A | Option B | Option C | Option D | Adopted |
| --- | --- | --- | --- | --- | --- |
| Security | Medium | High | High | Low | High |
| Testability | High | High | Medium (needs a declaration of the exclusion) | Low | High |
| Contract Clarity | Medium (departs from the recommendation) | Medium | Medium | Low | High |
| Maintainability | High | Medium (more permissions and destinations) | Low | High | High |
| Scope Control | High | Low | High | High | High |

For the definitions of the axes, see repository-wide/ADR-0101 (architecture-principles).

## What is deliberately given up

- Seeing the value before the first apply in the plan (replaced by a person's read)
- The setting outside the regions in use

## Guarantee scope

- Guaranteed: in the plans of the reference and of the workload roots of the six accounts, exactly one exists in each region in use, and the name and value are as in decision 1. The Policy Test stops a different value, a missing or extra one, and deletion and replacement
- Not guaranteed:
  - That a cluster created before the setting, or a cluster that turns it off in `settings`, is observed
  - That ECS.12 passes (the official documentation does not say that the account default makes it pass)
  - That no per-principal override made before the SCP exists. Only the root user and the principal itself can read another principal's value (`ListAccountSettings` in the ECS API Reference)
  - The cost of observation. It grows with the number of tasks and containers, and the service side pays it

## Verification

- Unit Test: `internal/ecs-account-defaults/tests/` confirms one per region, the name and value, and the rejection of an empty set. `tests/contract.tftest.hcl` confirms the presence in the management account and in member accounts, and that the set follows a non-default home region
- Policy Test (`make tf-policy`): `PLAN-ECSD-*` checks, in the plans of the reference and of the workload roots of the six accounts, that exactly one exists in each region in use (it fails on zero, missing, extra or duplicate), and checks the name and value. It fails if an attribute it checks is absent or unknown. `PLAN-STATE-*` stops deletion and replacement. `PLAN-ORG-09` checks the ECS statement of `deny-baseline-stop`
- drift 0: the plan run after the first apply of each account has no diff for this setting. The periodic plan (`terraform-drift.yaml`) checks it

## Consequences

- The plan and apply roles of the six accounts need to read this setting, and the apply role needs to write it. The write is limited to `containerInsights` by the condition key `ecs:account-setting` (deployment-identity/ADR-0201 decision 13)
- The ECS API destinations of the regions in use are added to the CI egress class `aws-baseline`
- Deleting the setting returns it to `disabled` with the same `ecs:PutAccountSettingDefault`. With the apply role's permissions, creation and deletion cannot be separated

## Conditions for revisiting

- When AWS changes the account default or the recommended value
- When the regions in use change
