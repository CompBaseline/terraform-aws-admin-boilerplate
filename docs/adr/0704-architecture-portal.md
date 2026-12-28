# ADR-0704: Publish the diagrams of the reference configurations to GitHub Pages by a manual start

- Status: Accepted
- Date: 2026-12-28
- Scope: repository-wide
- Related: ADR-0302, ADR-0503, ADR-0601, ADR-0603, ADR-0701, ADR-0702

## Context

The configuration of this repository cannot be understood without reading the READMEs and the Terraform code. A first-time reader should be able to grasp from a diagram what is in which account and what flows from where to where.

A tool that draws diagrams automatically from a plan was tried on the references of the 13 use cases. Only one diagram was usable as it was, because there are many parts and unrelated lines are drawn. When a person chooses the parts and lines to draw and that choice is checked against the plan, eight become readable diagrams. The remaining five are easier to understand as tables than as diagrams.

This repository is public, and Pages is also a public surface. The plan and state of a real environment contain account identifiers and resource names.

## Decision

### What is published

1. What is published is one page of still images and tables only. Interactive diagrams and the contents of plans or state are not published.
2. The only material for the diagrams and tables of use cases is the plan of the references that hold fictitious values (`usecases/*/reference`). The mapping between accounts and use cases is made from the public declarations (`env/` and the account structure of the organization). The plan and state of a real environment are not read. The job that builds the page is not given AWS credentials.
3. The page states that it is made from the references and is not the state of a real environment.
4. The shapes and colors of the AWS icons are not changed. The page states that there is no affiliation with AWS and no endorsement by AWS.

### The declaration of the diagrams

5. The declaration (`docs/portal/`) holds whether a use case is a diagram or a table, the parts to draw, the lines and their meaning, and the types not drawn. Parts and counts are taken from the plan and are not copied into the declaration.
6. When the declaration and the plan disagree, generation fails. Every resource of the plan falls under exactly one of "drawn" and "not drawn, with a reason". The sets of names in the list of `usecases/`, the declaration and the plan match one to one. Generation also fails when there are zero targets to draw, and when an end of an inner line does not exist.
7. For a line that cannot be confirmed from the plan (a line to a part outside the use case), the declaration holds the reason.
<!-- doc-pair:replace-begin -->
8. The description of a use case quotes the first sentence of the first body paragraph of `README.ja.md` (excluding the translation note and headings). When it cannot be taken, generation fails. The page holds no description of its own. In a repository that collapsed its documents to one language, the sentence of the remaining `README.md` is quoted (when collapsed to English, that sentence is in English).
<!-- doc-pair:replace-with -->
<!-- = 8. The description of a use case quotes the first sentence of the first body paragraph of `README.md` (excluding headings). When it cannot be taken, generation fails. The page holds no description of its own. -->
<!-- doc-pair:replace-end -->

### When it is published

9. A person publishes by starting the workflow manually. The only trigger of the workflow is the manual start, and it is not started from a Pull Request, a push or another workflow. It is not made a required check.
10. A start does not publish by default. It only generates and checks, and places the page in an artifact. It is run once in this form before a release.
11. Only a released commit can be published. Publication happens only when exactly one non-draft GitHub Release exists; the commit its tag points to, the version, commit and tree of its attached check record (`release-record.json`), and the commit of the start all point to the same release; and the record states that the checks were met. When any of them is missing, unreadable or in disagreement, it fails. The judgement of the match is the same one the resumption of a release uses. The page shows that version and commit.
12. Generated output is not committed.

### Checks before publication

13. The set of files to publish matches exactly the set derived from the declaration. It fails when a file is missing and when there is an extra one. Only the directory that was checked is published, and plans and logs are not put in it.
14. It fails when the files to publish, or the source data of the text drawn in the diagrams, contain even one 12-digit number, ARN, e-mail address, resource ID, reference that loads something external, or script. Every run of the check first confirms that a bad sample of each kind of violation fails for that reason and that a good sample passes.

### Permissions

15. The job that builds holds only `contents: read`. The job that publishes holds only `pages: write` and `id-token: write`, does not run code of the repository, and publishes only the artifact checked in the same run. The check of workflows fixes the shape of this job (the condition of its start, its environment, its permissions and the actions it uses), that the job that builds cannot skip the match and the check before publication, and that it builds from the matched commit.
16. The environment of the job that publishes (`github-pages`) can be used only from the single deploy branch that is the source of releases (`release_base` in `branches.json`). It is not widened to all protected branches. A workflow on a newly cut line cannot publish. No AWS role trusts this environment.

### Tool

17. Diagrams are drawn with TerraVision. Its license is AGPL-3.0. It is not modified and not distributed, and only the drawn diagrams are published. When it is to be modified or distributed, this decision is revisited.

## Alternatives considered

- Drawing automatically from the plan: it takes no effort, but only one of the 13 diagrams was readable.
- Publishing on a push to a release line: the page is always new, but CI runs on every merge, and content from before the release is published.
- Publishing on a push of a tag: publishing cannot be forgotten. A mechanism that adds tags to the refs allowed to deploy is needed in the declaration (`environments.json`) and its tool.
- Committing the diagrams: CI needs no tool. Because they are not checked on a Pull Request, an old diagram remains without anyone noticing.

## What is deliberately given up

- That the page is always up to date. When publishing is forgotten, the previous version remains.
- Finding a drift in the Pull Request that changed the use case. It is found by the start before a release.

## Guarantee scope

- Guaranteed: when a condition of decisions 6, 11, 13 and 14 applies, it stops before publication.
- Not guaranteed: that the meaning of lines and the supplementary text are correct. They are looked at in the review of the Pull Request.
- Not guaranteed: that there is no secret that does not match the forms of decision 14. This is prevented by limiting the material to the references.
- Not guaranteed: that, in a repository that removed the portal, the already published site and environment disappear. An administrator stops them by hand.

## Verification

- Tests of `scripts/repo/arch-portal`: generation fails for each kind of disagreement between the declaration and the plan (decisions 5-7). It fails when the sentence of the description cannot be taken (decision 8). The check fails on a missing or extra file to publish, and on a bad sample for each kind of violation (decisions 13 and 14)
- Tests of the release match: nothing is published when any of the commit of the tag, the verification record and the commit of the start disagrees or is missing (decision 11)
- The check of workflows (`make oidc-job-lint`): the condition of the start is manual only, and the shape and permissions of the job that builds and the job that publishes (decisions 9 and 15)
- The check of declarations (`make repo-settings-check`): the environment allows only the one branch of `release_base` (decision 16). An administrator compares it with the actual state locally (ADR-0603 decision 4)
- Review: the wording of the page (decisions 3 and 4), the meaning of lines, and the reasons of lines that cannot be confirmed (decision 7)

## Consequences

- When a new type of resource is added to a use case, the start before the next release brings work to fix the declaration of the diagram
- The release procedure gains two manual starts (one that does not publish, and one that publishes)
- An administrator enables Pages and applies the environment by hand
- No job that starts automatically on a Pull Request or a push is added. The existing Go checks and the match of the lockfile take longer by the amount of the added targets

## Conditions for revisiting

- When fixing the declaration becomes heavy at every release
- When the version or the license of TerraVision changes
