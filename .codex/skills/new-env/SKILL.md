---
name: new-env
description: >-
  Plan and wire a new Terraform input or process environment variable through its declaration, conversion, fixture, consumers, CI and paired docs (「環境変数を足して」). Use when extending an existing subsystem and its public configuration.
---

# New Env

## Gather the specification

Ask the user the five groups below together. Resolve names against live declarations before asking for the final choice.

1. **Name and owning subsystem.** Search the target root and the called use-case and module interfaces. Confirm which existing root or module owns the input. For a process environment variable handled by Go tools, match the longest existing prefix used by its loader and trace that loader to its type and checks. Stop if the requested owner does not exist or the scope is production-only and the established entry point belongs to an owner.
2. **Type and default.** Offer a required string, a string with a default, a required typed value, or a typed value with a default. Confirm the actual Terraform type and nullable rules, or Go type for a process variable. Record the source of any proposed default and the exact behavior when missing or empty.
3. **Description and notes.** Accept an English or Japanese description and optional notes. Translate the missing side and show both in the plan. Record sensitivity, allowed values, ownership, and how the value is supplied.
4. **Values in each environment.** Ask whether all roots share a value or use the default, one root differs, or values differ individually. Read which roots actually take the input, including identity and workload roots where relevant. Show each affected root, and how the value arrives in CI and in fixtures. For a sensitive or operator-supplied value show its declared source or an approved placeholder, never a live value.
5. **Mock default.** Ask whether to add a matching shared fixture default or supply the value only in individual tests. Skipping a shared default still requires all parsing, default, invalid and wiring tests. Tests supply isolated config and fixtures at the existing injection boundary.

## Plan each insertion point

- **Input declaration.** Place the declaration by the owning module's variables. Preserve explicit type, sensitivity, validation and required/default behavior. When the input comes from CI or the process, read the existing declaration and forwarding path, map to the fixed input, and keep its existing naming and scoping rules. Do not add an unconstrained provider-shaped field.
- **Read or conversion.** Terraform uses explicit local values and module inputs. Keep an independent branch and test when converting formats or normalizing collections. For Go, add a getter or typed accessor only where the loader uses that pattern. Preserve immutable configuration and copy mutable values on both ingestion and return. Remove redundant raw inputs when a typed conversion is the established form.
- **Fixtures.** Add the expected value and the explicit test input to the existing fixture. For a shared fixture, clone mutable values in Go and use per-run Terraform inputs for variations. A fixture opt-out skips only the shared default.
- **Tests.** Extend the contract and reference fixtures for changes to requiredness or outputs. Add positive, missing and invalid-input cases and one case per exposed accessor or consumer. For conversions assert the typed result and test rejection. For collections assert absence of mutation across tests or between calls. For every root-specific value, test the exact forwarding and include an omitted-value case where defaults apply.
- **Environment wiring.** Add overrides only to roots that need them, reconcile explicit root values with the actual CI input, and show an operator placeholder only where that agrees with the owning instructions.
<!-- doc-pair:replace-begin -->
- **Documentation.** Update the public contract and the instructions that own input values. Use $canonicalize-doc to sync the approved descriptions and notes. Keep generated Terraform inputs and outputs owned by their generator.
<!-- doc-pair:replace-with -->
<!-- = - **Documentation.** Update the public contract and the instructions that own input values with the approved description and notes. Keep generated Terraform inputs and outputs owned by their generator. -->
<!-- doc-pair:replace-end -->

## Present and confirm the plan

Show the variable name, ownership, type, default or requiredness, both descriptions and notes, affected roots and fixture choice in Japanese. List the planned file edits in executable order and identify any file that only changes when conversion or copying is required. Obtain the user's approval to apply, revise or cancel the plan.

## Apply and verify

Edit the approved contract and corresponding tests first, followed by the declaration, conversion or accessor, fixtures, wiring and the documentation pair. After each insertion, confirm that it reached the intended owner. Use the existing generator for generated regions. If a file cannot be updated, report it with the edits already present.

Check the affected Terraform directory's configuration and the policy-allowed build or runtime confirmation for the affected Go packages. Apply the local check rules in AGENTS.md. CI verifies the relevant terraform checks or Go tests, lint and coverage. Confirm that each new branch and accessor has its required test and that each reference and root fixture is still in scope. Report the files, fixture choice, verification results and any pending acceptance.
