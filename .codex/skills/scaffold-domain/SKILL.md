---
name: scaffold-domain
description: >-
  Scaffold a Terraform module from its accepted responsibility, public interface and invariants (「モジュールのひな型を作って」). Use before wiring a use case. Use $verify-spec for review only.
---

# scaffold-domain

## Confirm the module identity and approved specification

Resolve the module path independently of the feature name. Read its nearest README, the owning ADRs and the reference module with the same kind of contract. Report missing inputs and stop before writing source. Classify the request and obtain the judgments AGENTS.md requires.

## Derive generated elements and tests

From the contract derive typed variables, validation, outputs, invariants, names, resource addresses, deterministic locals, and the permitted private errors or failure modes. Identify what existing code owns and reuse it. Ask a read-only test reviewer, independently of implementation, to propose one normal, boundary and rejected-input case for each behavior, including defaults, exclusivity and stability. Record which cases need contract, unit or policy coverage.

## Confirm the plan and write files

Present the public interface, resource topology, tests, file paths and unresolved judgments. Obtain approval of the scope before writing. Write contract tests and fixtures first, then variables, outputs and resources under the confirmed module. Keep provider configuration and environment state in their owners. Use a moved block for changed resource addresses in the approved scope. Generate documentation and mock-related assets through their existing mechanism. Report undefined operations and fail the parent stage while stubs remain.

## Verify and close

Inspect the resulting module interface and its consumers, check that it can be evaluated by the selected Terraform configuration, and let CI run the wired checks under AGENTS.md. Record generated files, confirmed tests, pending checks, unresolved TODO and the scope assessment. Return a success or failure status to the parent before wiring the next layer.
