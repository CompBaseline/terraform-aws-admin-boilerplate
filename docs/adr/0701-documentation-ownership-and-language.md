# ADR-0701: Decide the ownership and language of documents

- Status: Accepted
- Date: 2026-10-21
- Scope: repository-wide
- Related: ADR-0001, ADR-0102, ADR-0206, ADR-0401, ADR-0501

## Context

This repository holds documents of different kinds.

- ADRs (records of design decisions)
- Working conventions for AI coding agents
- Use case descriptions (supported / unsupported, public contract)
- Records of the official implementations consulted (ADR-0206 decision 8)
- The input / output lists that terraform-docs generates (ADR-0501 decision 25)

When one rule is copied into several documents, only one copy stays current. Readers cannot tell which copy is right, and the rule stops working. ADR-0001 decided the placement and ownership of ADRs, but not of other documents.

The language must be decided too. Agents load documents into their working context, and Japanese costs about 1.5 to 2 times as many tokens as English. External readers need English documents. On the other hand, a translation placed beside the original can drift from it. If the drift hits a security rule, an implementer who read only the translation breaks the invariant.

## Decision

### Ownership

1. One document owns each rule. Other documents refer to it and do not restate it.
2. Ownership is assigned as follows.

   | Subject | Owning document |
   | --- | --- |
   | Design decisions and their grounds | ADRs (placed per ADR-0001) |
   | Working conventions for AI coding agents | `AGENTS.md` |
   | A use case's responsibility boundary and supported / unsupported | `usecases/<use-case>/README.md` (ADR-0102 decision 2) |
   | Records of the official implementations consulted | The location ADR-0206 decision 8 defines |
   | The points of contact with the outside of the repository and their relations (the context map) | `docs/context-map.md` |
   | A module's input / output list | The terraform-docs generated region |
   | The make targets listed and their descriptions | The `.PHONY: <name> ## <description>` declarations in `Makefile` and the files reached from it by `include`. The generated regions of `.makefiles/README.md` and `make help` are generated from these declarations |
   | Development history and change history | git |
   | The page of diagrams to publish (the architecture portal) | ADR-0704. The declaration of the diagrams is in `docs/portal/`. The body of the page is generated and is not edited by hand <!-- sample:line --> |

3. Document bodies do not record change history or how they came to be. A decision is written in its current form; git holds the history.
4. Generated regions are not edited. A document with a generated region separates it from the human-written part with a machine-readable boundary (markers the generator defines).
5. `AGENTS.md` does not restate architecture rules. As the entry point agents read, it points to which ADR owns what.

### Language

<!-- doc-pair:replace-begin -->
6. The canonical version of a document is in English. "Document" means the Markdown the repository holds (ADRs, `README.md`, `docs/**`, skill and agent definitions, `AGENTS.md`, and the rest).
7. Each canonical document has a Japanese translation in the same directory, named `<name>.ja.md`. The translation has the same heading structure, code blocks, link targets, generated regions and markers as the canonical, and names the canonical at its top. The canonical does not point to the translation. A document without a translation is declared with its reason (`CLAUDE.md`, release notes, the Pull Request template, generated files). A change to a document changes both the canonical and the translation in the same change. The canonical is written first, and the translation follows it.
<!-- doc-pair:replace-with -->
<!-- = 6. Documents are in English. "Document" means the Markdown the repository holds (ADRs, `README.md`, `docs/**`, skill and agent definitions, `AGENTS.md`, and the rest). Release notes and the Pull Request template are in Japanese. -->
<!-- = 7. A document exists in one language. No translation is placed beside it. -->
<!-- doc-pair:replace-end -->
8. Only the following are written in English.

   - HCL identifiers (block labels, the names of `variable` / `output` / `local`)
   - File names and directory names
   - The prefix of a commit message
   - Technical terms (AWS service names, API names, command names, HTTP status code names, and so on)

   This list of "what is written in English" decides the language of prose outside documents. Documents follow decision 6.

9. Prose outside documents is written in Japanese. This covers the `description` of `variable` / `output`, code comments, the subject and body of commit messages, and the title and body of Pull Requests.
10. The `run` block label of `terraform test` is an HCL identifier and is in English per decision 8. What the test asserts is explained in Japanese in that block's comment or `error_message`.
<!-- doc-pair:replace-begin -->
11. Documents intended for external publication follow decisions 6 and 7. Exemption from translation is by the declaration of decision 7.
<!-- doc-pair:replace-with -->
<!-- = 11. Documents intended for external publication follow decisions 6 and 7. -->
<!-- doc-pair:replace-end -->

<!-- sample:begin -->
The page of the architecture portal (ADR-0704) is outside the scope of decision 11. It is written only in Japanese, and no English version is placed. The reason is that the page is generated output and each `README.md` holds the canonical description of the use case.
<!-- sample:end -->

### Writing discipline

12. Documents do not declare rules that have no means of checking. Claims that cannot be checked are not written as guarantees (ADR-0401 decision 3).
13. Tools or commands that are not wired are not described as if they exist. When writing that something is not wired, say so explicitly.

## Alternatives considered

<!-- doc-pair:replace-begin -->
### Adopted: English canonical with a Japanese translation beside it

The canonical that agents read and the documents external readers read are both in English. Japanese costs about 1.5 to 2 times as many tokens as English, so an English canonical keeps the working context small. Translation sync is checked by machine up to the 1:1 match of heading structure, code blocks, link targets, generated regions and markers. The match of meaning between the sentences cannot be checked, so it is not guaranteed.

### Option B: Japanese canonical with an English translation beside it

Easier for Japanese readers, but the canonical agents read stays Japanese, and the context cost remains. The maintenance load doubles, as with the adopted option.

### Option C: Choose the language per document (conventions in English, ADRs in Japanese)

Each document can use the best language. But a new rule is needed to decide the language of each document, and mixing spreads without a record of the grounds. The language switches with every reference.

### Rejected: Japanese only

One canonical, and no extra maintenance load. But the canonical agents read and the documents external readers read are limited to Japanese, and the working context keeps paying the Japanese token cost.

### Evaluation

| Axis | Adopted: English canonical + translation | Option B: Japanese canonical + translation | Option C: per document | Japanese only |
| --- | --- | --- | --- | --- |
| Security | Medium (drift of meaning in the translation cannot be checked; agents read only the canonical) | Medium (same; agents also read the non-translation side) | Medium | High (one canonical) |
| Testability | Medium (the 1:1 structure of the pair can be checked by machine; the match of meaning cannot) | Medium (same) | Medium | High (the absence of translations can be checked) |
| Contract Clarity | High (one canonical, in English) | High | Low (which side is canonical changes per document) | High |
| Scope Control | Low (twice as many documents) | Low (same) | Medium | High |
| Cognitive Load | Medium (Japanese readers read the translation) | Medium | High | Low |
| Readability for external readers | High | High | Medium | Low |
| Cost to the agent's context | Low | High | Medium | High |
<!-- doc-pair:replace-with -->
<!-- = ### Adopted: one language -->
<!-- = -->
<!-- = Each document is written once, and no translation can drift from it. -->
<!-- = -->
<!-- = ### Rejected: a canonical with a translation beside it -->
<!-- = -->
<!-- = Readers of both languages are served. But every change is written twice, and whether the two mean the same cannot be checked by machine. -->
<!-- = -->
<!-- = ### Evaluation -->
<!-- = -->
<!-- = | Axis | Adopted: one language | Rejected: a canonical with a translation | -->
<!-- = | --- | --- | --- | -->
<!-- = | Security | High (one canonical) | Medium (a drift in the translation's meaning cannot be checked) | -->
<!-- = | Testability | High (there is no second text to match) | Medium (the structure can be checked, the meaning cannot) | -->
<!-- = | Contract Clarity | High | High | -->
<!-- = | Scope Control | High | Low (twice the documents) | -->
<!-- = | Readability for readers of the other language | Low | High | -->
<!-- doc-pair:replace-end -->

## What is deliberately given up

<!-- doc-pair:replace-begin -->
- Keeping the documents to maintain to a single copy
- A machine guarantee that the translation's sentences mean the same as the canonical
<!-- doc-pair:replace-with -->
<!-- = - Readability for readers who do not read the language of the documents -->
<!-- doc-pair:replace-end -->

## Guarantee scope

<!-- doc-pair:replace-begin -->
- Guaranteed: each rule has exactly one canonical. Documents' canonicals are in English. A translation has the same structure as its canonical (the sequence of headings, code blocks, link targets, generated regions and markers)
- Not guaranteed: that the translation's sentences mean the same as the canonical. The correctness of a generated region's content (the generator guarantees it)
<!-- doc-pair:replace-with -->
<!-- = - Guaranteed: each rule has exactly one canonical -->
<!-- = - Not guaranteed: that every document is in the language of decision 6. The correctness of a generated region's content (the generator guarantees it) -->
<!-- doc-pair:replace-end -->

## Verification

- Static Analysis (doc-pair-lint): each target document has a translation. No orphan translation exists. Exemption declarations have reasons and are not stale. The sequence of heading levels, code blocks, link targets, generated regions and markers match. The translation note is present. Translations of skills and agents have no frontmatter (decision 7) <!-- doc-pair:line -->
- Static Analysis: the markers of generated regions exist in pairs and match the generator's output (decision 4)
- Static Analysis: each use case has a `README.md` (the same check as in ADR-0102's verification is enough)
<!-- doc-pair:replace-begin -->
- Review: decision 1 (no restatement), decisions 12 and 13, and the match of meaning in translations cannot be judged by machine. They are review points for Pull Requests that add or change documents
<!-- doc-pair:replace-with -->
<!-- = - Review: decision 1 (no restatement), decisions 6 and 7 (the language), and decisions 12 and 13 cannot be judged by machine. They are review points for Pull Requests that add or change documents -->
<!-- doc-pair:replace-end -->

## Consequences

- The Japanese of existing documents moves to `<name>.ja.md`, and an English canonical is written. <!-- doc-pair:line -->
- Agents do not read `*.ja.md` (`AGENTS.md`). <!-- doc-pair:line -->
- A change that fixes a document fixes both sides. <!-- doc-pair:line -->
- Before adding a document, first confirm that no existing document owns its content.
- Test names in `terraform test` are in English, with their explanations in Japanese.

## Conditions for revisiting

- When the cost of maintaining translations exceeds the gains in external readability and agent context <!-- doc-pair:line -->
- When translation drift that machines cannot check is found repeatedly in review <!-- doc-pair:line -->
- When documents with generated regions increase, and checking the markers alone can no longer keep the boundaries
<!-- doc-pair:replace-begin -->
<!-- doc-pair:replace-with -->
<!-- = - When readers who need documents in another language appear -->
<!-- doc-pair:replace-end -->
