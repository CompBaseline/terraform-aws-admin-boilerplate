---
name: scaffold-endpoint
description: >-
  Drive a Terraform feature from discovery or approved specs through independent validation, dependency-ordered scaffolding, runtime-quality verification, and reviews (「機能を端から端まで実装して」). Use the individual scaffold skills for a single layer.
---

# Scaffold Endpoint

## Phase 0. Confirm identity and detect the mode

Confirm the feature name, reusable module or storage boundary, use-case path and the root or roots that will use it in one request. Resolve the paths independently. If the approved module and use-case contracts, dependencies, provider schema, and reference fixtures already exist and the user requests generation from them, choose specs-ready mode. Use idea-first mode when a required contract is missing or still being designed. If ambiguous, ask which mode to use.

Read AGENTS.md and the closest owning readmes, the root ADR index, relevant use-case ADRs and wired test entry points. Stop at the human decision points prescribed there. Work in the confirmed scope.

## Phase 1. Discover and clarify the request

In idea-first mode, restate the need and expected responsibility. Ask about invariants, supported operations, input and output shape, validation, access and authorization, persistence and state ownership, retry and idempotence, limits, compatibility and what is intentionally out of scope. Use grouped questions and show the expected consequences of each choice. Carry the confirmed requirements to the next phase.

## Phase 2. Explore code and references

In idea-first mode, launch independent read-only exploration of three surfaces in parallel: the nearest existing flow from root through the use case into resources, reusable contracts and dependencies, and provider/identity/state plus the wiring and fixtures. Ask for concrete file and line references. Read these primary files yourself, use $graphify-code for structural evidence gathering, and report the applicable patterns and coverage before deciding the design.

## Phase 3. Compare architecture approaches

In idea-first mode, compare valid approaches within the dependency direction and ownership of this repository. Keep inputs at the public contract, lower-level invariants at their module, orchestration at the use case and environment decisions at the root. Show consequences for compatibility, state transitions, required permissions, and verification. Ask for the design choice at the repository's human gate and record the decision.

## Phase 4. Draft and prepare the inputs

In idea-first mode, draft the public module contract and use-case contract in their owning README and ADR locations. Include typed inputs, outputs, invariants, operations, dependency interfaces and examples. Draft the reference configuration and contract tests first, and identify the provider schema and migration or moved blocks where an address changes. Show the drafts to the user for review before generating implementation.

Use the approved schema and generators, and confirm that reference fixtures and dependency interfaces are present. Generated docs and lockfiles are changed by their generators. This stage does not create real infrastructure. If the step needs an undecided architecture change, stop before generating sources.

## Phase 5. Validate the specifications

Call $verify-spec with both paths from Phase 0. Require both requested specifications to be verified and a total of zero violations. Report missing specifications, unverified validators and blocking violations and stop the chain. Record suggestions as part of the plan.

## Phase 6. Run the child skills in dependency order

Pass each stage its own file identity and the status from the preceding stage. Each child skill checks its prerequisites, asks for its scoped plan confirmation, has an independent test perspective check the cases, writes tests and sources within the approved scope, and runs its verification before returning.

1. $scaffold-domain establishes the resource invariants and reusable contract.
2. $scaffold-infra-db maps the approved interface to the internal AWS resources and state ownership.
3. $scaffold-usecase composes the dependencies and pins its public contract.
4. $scaffold-controller binds the paths and values at the intended roots.
5. $scaffold-integration-test pins the end-to-end reference and environment wiring.

On any child failure, pass its TODO and evidence to the user and stop before going on. An operation lacking an implementation is a blocking result. Keep the parent informed of the status of every child.

## Phase 7. Verify integrated behavior

After all children report success, use the staged test path supported by this repository. Inspect the reference fixture, initialization prerequisites, provider and alias bindings, and mock inputs. Verify that the intended module is actually reached. Confirm the successful plan and outputs, missing and invalid inputs, the denial case for every promised access restriction, and the proposed resource or state change. Read the plan and policy output for one representative flow end to end, from root to the resource. For a shared contract change, list all references and verify every affected consumer.

The local runtime equivalent uses isolated fixtures and mocks. Read the owning design before applying changes that need a real environment. Follow the repository delivery path for real verification and record its owner and pending evidence. Apply local check constraints in AGENTS.md. On a failed check, return the output and remaining work before asking for a commit.

## Phase 8. Review the change

Present the expected return of the independent implementation and test reviews. Obtain or reuse the applicable approval and invoke $impl-review and $test-review independently. Run the architecture auditors on the touched module and use-case boundaries and invoke $settle-comments for the implementation. Report findings in severity order, then record which changes should be applied or deferred and verify any fix with the affected review. Keep finding detection read-only.

## Phase 9. Close with evidence

Report in Japanese the feature, mode, work from Phases 1 through 4 when applicable, validator totals, the result and files for each child, the verified integration cases, review results and the work remaining in CI or with an operator. Commit and update the PR through $commit and $submit-pr when requested.
