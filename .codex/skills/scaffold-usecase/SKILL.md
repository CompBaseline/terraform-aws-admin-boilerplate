---
name: scaffold-usecase
description: >-
  Scaffold a Terraform use case from its approved public specification and module dependencies (「ユースケースの実装を作って」). Use after $verify-spec and before environment wiring.
---

# scaffold-usecase

## Resolve identity and read the specification

Confirm the use-case directory independently of the feature and module names. Read its README and ADR index, public contracts of all dependencies, and the nearest working reference and test fixtures. Check the planned operations, dependencies and responsible state, then check that any required lower-layer input or output already exists. Stop and report missing interfaces or missing human decisions before writing.

## Plan the workflow and its verification

Derive inputs, outputs, orchestration, conditional branches, preconditions, error behavior, retry and state semantics from the accepted spec. Map each private value and external boundary to its owner. Ask an independent read-only test reviewer to identify normal, invalid, unhandled and combined caller cases. Show the approved dependency order, exact files, testing layers and what is intentionally outside the use-case contract. Obtain the user's confirmation.

## Write tests, source and generated assets

Write the contract, validation and reference tests before implementing the declared orchestration. Use only confirmed local dependencies and expose only approved variables and outputs. Retain invariants at the owning layer, and map inputs explicitly. Preserve compatibility for earlier callers. Regenerate docs and any fixture-generated data through their established generators. Confirm the source can be evaluated, then leave full tests and lint to CI. Stop on an unresolved error and return a Japanese summary with files, tests, TODO and feedback to the parent.
