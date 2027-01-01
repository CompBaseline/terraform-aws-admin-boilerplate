# Architecture Decision Records (repository-wide)

This directory holds the design decisions that apply to the whole repository.

Design decisions that apply only to a specific use case go in `usecases/<use-case>/docs/adr/` instead, and that directory's `README.md` holds their list. Placement, numbering, promotion conditions and review points follow [ADR-0001](0001-adr-process-and-placement.md).

## Index

Numbers run consecutively from `0001` in each scope (ADR-0001 decisions 10 and 11).

### Operating ADRs

| ID | Title | Status |
| --- | --- | --- |
| [0001](0001-adr-process-and-placement.md) | Adopt ADRs and set their placement and ownership policy (sequential numbering and slug identity) | Accepted |

### Architecture principles and scope

| ID | Title | Status |
| --- | --- | --- |
| [0002](0002-architecture-principles.md) | Prefer guaranteeability over freedom | Accepted |
| [0003](0003-use-case-centric-scope.md) | Define scope per use case | Accepted |
| [0004](0004-infrastructure-code-gate.md) | Infrastructure holds no business logic, and the executable code the repository holds passes human judgment | Accepted |

### Public contract and design policy

| ID | Title | Status |
| --- | --- | --- |
| [0005](0005-public-interface-policy.md) | Public interfaces express intent and do not expose the Provider schema | Accepted |
| [0006](0006-internal-topology-as-implementation-detail.md) | Treat the internal AWS resource layout as an implementation detail | Accepted |
| [0007](0007-typed-configuration-policy.md) | Public settings are typed and finite; Raw JSON and untyped settings are prohibited | Accepted |
| [0008](0008-no-generic-escape-hatch.md) | Provide no Generic Escape Hatch | Accepted |
| [0009](0009-module-dependency-policy.md) | Do not depend on external Terraform modules | Accepted |
| [0010](0010-official-implementations-as-reference.md) | Use official implementations as reference implementations (Knowledge Source) | Accepted |
| [0011](0011-default-value-policy.md) | Decide setting values on the grounds of official best practices, and do not expose them to users | Accepted |
| [0012](0012-us-east-1-resources-by-region-argument.md) | Place resources that can only live in us-east-1 with the resource's region argument | Accepted |
| [0013](0013-default-regions-for-regional-controls.md) | Place per-region safe-side settings in every region enabled by default, limit costly detection and recording to the regions in use, and deny requests outside them | Accepted |
| [0014](0014-project-token-names-role-not-cloud.md) | The project token names the role and does not include the name of the cloud | Accepted |

### Security

| ID | Title | Status |
| --- | --- | --- |
| [0015](0015-least-privilege-policy.md) | Make least privilege the default, and do not make safe settings opt-in | Accepted |
| [0016](0016-secret-leak-detection.md) | Treat secrets leaking into history as an independent verification layer | Accepted |

### Testing

| ID | Title | Status |
| --- | --- | --- |
| [0017](0017-testing-policy.md) | Make tests a first-class design requirement | Accepted |
| [0018](0018-policy-test-scope-and-verification.md) | Define the scope of Policy Tests and how they are verified | Accepted |

### Tools and execution environment

| ID | Title | Status |
| --- | --- | --- |
| [0019](0019-development-tooling-composition.md) | Compose verification and operations tools from existing tools | Accepted |
| [0020](0020-execution-engine-selection.md) | Adopt Terraform as the execution engine, not OpenTofu | Accepted |
| [0021](0021-tool-execution-form.md) | Keep one declaration of tools, and split execution into three paths | Accepted |
| [0022](0022-credential-handling-tool-execution.md) | Run tools that handle real AWS credentials on the host | Accepted |
| [0023](0023-ci-runner-label-pinning.md) | Pin CI runner labels to a single declaration | Accepted |

### Change path and CI

| ID | Title | Status |
| --- | --- | --- |
| [0024](0024-change-delivery-path.md) | Limit the change path to Git, and apply through CI/CD after merge | Accepted |
| [0025](0025-bootstrap-and-ci-authentication.md) | Bootstrap with the CLI and import, and authenticate CI with OIDC | Accepted |
| [0026](0026-branch-protection-and-required-checks.md) | Manage branch patterns and protection settings in a single declaration, and set the criteria for required checks | Accepted |
| [0027](0027-state-split-by-apply-role.md) | Split state per applying role, with two roots per env: identity and workload | Accepted |
| [0028](0028-cross-account-values-via-shared-parameter.md) | Define how identifiers cross accounts and how handed-over values pass between repositories in one account | Accepted |
| [0029](0029-out-of-band-aws-operations.md) | Make AWS writes outside Terraform only through approved manifests, and record them | Accepted |

### Documents and operations substrate

| ID | Title | Status |
| --- | --- | --- |
| [0030](0030-documentation-ownership-and-language.md) | Decide the ownership and language of documents | Accepted |
| [0031](0031-repository-operations-substrate.md) | Make the repository operations substrate an independent area, implemented in Go | Accepted |
| [0032](0032-closed-loop-feedback.md) | Close the loop of observing agent work in the repository's own issue tracker | Accepted |
| [0033](0033-architecture-portal.md) | Publish the diagrams of the reference configurations to GitHub Pages by a manual start <!-- sample:line --> | Accepted |

## Reading order

ADR-0002 defines the evaluation axes and principles for the whole repository, and the other ADRs are decisions below it. On a first read, this order is recommended.

1. ADR-0002 (premises and evaluation axes)
2. ADR-0003 → ADR-0004 (the unit of scope, and what infrastructure does not hold)
3. ADR-0005 → ADR-0006 → ADR-0007 → ADR-0008 (public contract)
4. ADR-0009 → ADR-0010 → ADR-0011 (dependencies and the grounds for setting values)
5. ADR-0015 (security)
6. ADR-0017 → ADR-0019 → ADR-0018 → ADR-0016 (the verification layers, the tools that carry them, verifying the checks themselves, and the checks over history)
7. ADR-0024 → ADR-0025 → ADR-0026 → ADR-0027 → ADR-0028 → ADR-0029 (the path by which a change reaches the real environment, the bootstrap that makes it possible, the gates that guard merge, how state and roots are split, how identifiers are passed across accounts, and the path for writes outside Terraform)
8. ADR-0020 (choice of execution engine)
9. ADR-0031 → ADR-0021 → ADR-0022 → ADR-0023 → ADR-0032 (the operations machinery outside Terraform, the tool declaration and execution environments, the execution environment for tools that handle credentials, pinning the CI runners that run them, and the loop of observing agent work)
10. ADR-0001 → ADR-0030 (operating ADRs and the documents themselves)

## Dependencies

```text
repository-wide ADR
        |
        v
use-case ADR  (usecases/<use-case>/docs/adr/)
        |
        v
Terraform implementation
        |
        v
AWS resources
```

AWS resources are the result of design decisions, not the starting point of the ADR system. Dependencies run in this one direction only (ADR-0001 decisions 17-19).

## Adding a new ADR

1. Copy [template.md](template.md).
2. Judge the scope and decide the placement (ADR-0001 decisions 5-9, and the checklist in decision 20).
3. Compare the alternatives on ADR-0002's evaluation axes.
4. Write the verification. A decision that cannot be verified by machine is considered incomplete (ADR-0017 decision 3).
