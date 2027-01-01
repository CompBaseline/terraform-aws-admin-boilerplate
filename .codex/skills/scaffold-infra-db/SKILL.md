---
name: scaffold-infra-db
description: >-
  Scaffold an internal Terraform resource adapter from an approved module interface and provider schema (「内部のリソースを配線して」). Use for existing supported use cases, including state storage. Use $scaffold-domain for a new public module contract.
---

# scaffold-infra-db

## Confirm identity, scope and preconditions

Identify the calling use case, its module boundary, underlying AWS resource and registered reference fixture. Read the owning README, ADRs and installed or pinned provider documentation in the prescribed order. Check source, provider version, state owner, migration or moved-block requirements, and that an existing module or adapter can be reused. Stop when the spec, owner, or versioned schema cannot be verified.

## Derive the mapping and review the test plan

Map each exposed operation or output to the native resource, schema field, permissions and failure behavior. Trace identity and network conditions, immutability, idempotence, pre-existing resources, state moves, and concurrency assumptions. Have an independent read-only test reviewer check positive, missing, malformed and incompatible cases and which belong in a mock plan, reference contract or policy check. Mark each unsupported mapping explicitly.

## Approve, implement and verify

Show the mapping, known gaps, exact files and tests, then obtain plan approval. Write deterministic tests first and implement the approved wiring with explicit resource identity and least-privilege settings. Preserve existing state by the declared migration procedure. Use generators for their outputs. Do not mark a gap complete with a stub or a generic escape hatch. Confirm wiring without applying to a real environment. Leave CI checks to the applicable entry points. Return Japanese results with each unverified mapping, test result and next owner, and halt the parent stage on a blocking gap.
