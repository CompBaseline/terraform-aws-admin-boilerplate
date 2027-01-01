---
name: scaffold-integration-test
description: >-
  Add Terraform reference and root wiring integration cases for an approved change (「統合テストを作って」). Use with an implemented module and use case or after $scaffold-controller.
---

# scaffold-integration-test

## Resolve the targets and test prerequisites

Confirm the use case, reference tree, affected roots and the public interfaces they exercise. Read the owning README, accepted testing ADRs, CI entry points and related fixtures. Confirm that the provider schema, reference dependencies and expected outputs exist. Use isolated inputs and mocks. Stop if a proposed case needs a real AWS write.

## Plan one case per operation

For each operation derive success, required-input rejection, authorization denial and the observable state or plan result. Test the root with its actual module and provider bindings, not only the implementation in isolation. List each consumer of any shared input or output. Use existing stable fixtures, and define ownership of preparation and cleanup. Ask a separate read-only test reviewer to check degenerate cases, coverage, and observable assertions. Present the matrix and confirm the plan before writing.

## Write, verify and report

Write the approved tests, keep naming and case structure consistent with the test policy, and use the reference fixture or root test layer indicated by the matrix. Confirm that mocks and declared variables match the real contract, that checks distinguish success from omission or denial, and that reference fixtures still exercise all claimed behavior. CI runs the relevant checks. In accordance with AGENTS.md, scope any needed local verification to the affected case once. Return the exact scope, result, and blocked acceptance cases in Japanese.
