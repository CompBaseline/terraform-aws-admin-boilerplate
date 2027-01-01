---
name: verify-spec
description: >-
  Verify a module contract and use-case contract independently before generation, resolving dependencies and aggregating findings. Use for 「仕様を検証して」 or as the required phase of $scaffold-endpoint.
---

# Verify Spec

## Confirm the scope and discover the specifications

In standalone mode, confirm the requested package or directory and identify the matching module contract and use-case contract. Read the owning README and ADR index for each requested layer. If one contract exists, verify that one and list the absent contract. A use case may depend on modules with different names and may compose existing use cases by their declared interfaces. Resolve those contracts from the actual references.

When $scaffold-endpoint calls this skill, require both paths explicitly. Report a missing path or file back to the caller and stop before generating sources. If neither file exists in standalone mode, report that no specification was validated.

## Run the independent validators

Start the two applicable read-only validators in parallel. Give each one its own logical identity, contract file path, and the path to the governing ADR index. The domain validator checks the module boundary, inputs, outputs, invariants and verification for each promise. The use-case validator checks the public scope, wiring, type mappings, ownership and the contracts of the actual dependencies. Use the role instructions of the [module validator](../../agents/spec-validator-domain.toml) and the [use-case validator](../../agents/spec-validator-usecase.toml). If delegation is unavailable, run both procedures inline, module first.

Record the actual file and the validator's final summary. Missing, unreadable, or summaries that cannot be parsed leave that input unverified. Keep each layer's findings separate so the parent can identify which one blocked generation.

## Report and close

Use Japanese for the integrated report. Give the checked paths, violation and suggestion counts for each layer, and both totals. Identify any unverified file explicitly. Keep the work read-only.

When standalone, finish after the report. When chained, return success only when both requested specifications were checked and neither contained a violation. Suggestions may be carried to the implementation plan. Return the missing path or blocking finding to the parent before it opens any implementation file for writing.
