---
name: scaffold-controller
description: >-
  Wire an approved Terraform use case at an environment root (「環境ルートへ配線して」), deriving mappings from the verified public contract. Use $scaffold-integration-test after the wiring.
---

# scaffold-controller

## Confirm target and prerequisites

Confirm each root, the identity or workload responsibility, the use-case contract and adjacent working examples. Check that all outputs and the required implementation exist. Resolve provider aliases, account and region, input sources, state ownership, and root tests. Stop if a required identity, permission, contract or fixture is missing.

## Derive bindings and review the test plan

Map each environment input to the named consumer and each output to the contract it serves. Trace optional inputs, provider aliases, errors, access denial and unchanged call sites. Have a separate read-only test reviewer inspect wiring coverage and unsafe default risks. Present all files, calls, fixture updates, and the cases that must verify failure as well as success. Confirm the plan before writing.

## Write and verify the root wiring

Add the wiring checks before source changes. Write the environment-root module calls and outputs with their checked schemas and bindings. Confirm root initialization requirements and that the module resolves using the selected provider aliases and mocks. Check protected production behavior through its declared CI path. Hand the resulting root and fixture identity to $scaffold-integration-test. Return mapping, runtime confirmation and CI status in Japanese and halt on a failing or missing required layer.
