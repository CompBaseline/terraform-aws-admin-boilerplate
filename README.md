# terraform-aws-admin-boilerplate

**A reference implementation that encodes a limited set of AWS architectures and use cases into Terraform in a safe and
reproducible form.** It is not a general-purpose Terraform module collection; **it puts assurability ahead of freedom**
([ADR-0101](docs/adr/0101-architecture-principles.md)).

Having no opening that accepts anything is the nature of this repository. Configuration is typed and finite
([ADR-0203](docs/adr/0203-typed-configuration-policy.md)), there is no escape hatch that passes arbitrary values
([ADR-0204](docs/adr/0204-no-generic-escape-hatch.md)), and nothing depends on external Terraform modules
([ADR-0205](docs/adr/0205-module-dependency-policy.md)). Each of these is guarded by checks, and the conventions are
written down as ADRs instead of being left as tacit knowledge.

## Scope of responsibility

**This repository owns the management platform: it hands over AWS accounts whose foundation is settled, and it governs them.**
It owns neither the resources that run a service nor business logic.

| Owner | What it owns |
| --- | --- |
| This repository (management platform) | The organization and its accounts, account-level and region-level settings, detection, audit evidence, billing, CI authentication, and the handover to the service platform |
| The service platform repository | The service resources inside the environment accounts ([ADR-0604](docs/adr/0604-state-split-by-apply-role.md) decision 14) |
| Application repositories | Business logic, presentation, and business data ([ADR-0103](docs/adr/0103-infrastructure-code-gate.md)) |

The responsibilities of this repository are the following.

1. Settle the initial settings of an account, so that the service side can build on them as a foundation.
2. Handle up front the problems that benchmarks such as CIS raise repeatedly. Deleting the default VPC is one example.
3. Manage the settings of the accounts it hands over as IaC.
4. Oversee security, audit evidence, billing, and audit in one place.
5. Decide the entry points and the upper limits of permissions: CI authentication, human access, break-glass, and the boundaries of the roles handed to the service side.
6. Keep the handover to the service side as a versioned contract ([ADR-0605](docs/adr/0605-cross-account-values-via-shared-parameter.md)).
7. Own the account lifecycle, from creation to closure.

**This repository does not directly request changes to individual services.** This is a limit it places on itself, not a lack of ability:
organization policies and permission boundaries also take effect on the service side.

Among the settings that can exist only once per account or region, those needed whatever service runs on the account belong here, together
with their initialization. A setting needed only when a particular AWS service is used belongs to the service platform, even if it exists once
per account. Individual resources built on top of them also belong to the service platform. The three network use cases
`network-foundation`, `private-aws-access`, and `dns-zone`, together with `modules/vpc/`, are declared here but belong to the service platform side of this line.

## Current state

**The Terraform implementation consists only of the bootstrap use cases `state-backend` and `deployment-identity`, the use cases `finops` and `network-foundation`, `private-aws-access` for VPC Endpoints, `dns-zone` for the public Hosted Zone, `audit-evidence` that stores the organization trail, `ops-notification` for notifications, the resident-layer use case `image-registry`, `account-baseline` for the safe-side settings of accounts and Regions, and the general modules `modules/s3/`, `modules/kms/`, `modules/log-group/`, `modules/vended-log-group/`, `modules/sns/`, `modules/vpc/`, `modules/default-regions/`, and `modules/project-token/`.** `state-backend` and `deployment-identity` each hold only the part for bootstrap stages 1-4. `state-backend` calls `modules/s3/` and `modules/kms/`; `network-foundation` calls `modules/kms/`, `modules/log-group/`, and `modules/vpc/`; `audit-evidence` calls `modules/kms/` and `modules/vended-log-group/`; `ops-notification` calls `modules/kms/` and `modules/sns/`; and `image-registry` calls `modules/kms/`. `account-baseline` and `deployment-identity` call `modules/default-regions/`. Every use case root that has `variable "project"` (13) calls `modules/project-token/`. The log-archive workload root calls `audit-evidence`; the management, security, log-archive, dev, stg, and prd workload roots call `finops` and `account-baseline`; the dev, stg, and prd workload roots call `image-registry`; and no env calls `network-foundation`, `private-aws-access`, or `dns-zone`. Everything else that exists is the decisions (`docs/adr/`) and the mechanisms that guard them.

| Area | State |
| --- | --- |
| `docs/adr/` | Repository-wide Accepted ADRs. `docs/adr/README.md` owns the list, and `make adr-lint` checks structure and cross-references |
| `.github/workflows/` | CI definitions. `.github/settings/rulesets/` and `.github/settings/checks.json` own the required checks |
| `.makefiles/` | Check definitions. `RUNNER_MODE` switches between host and container |
| `scripts/` | Repository operations tooling (Go). Tests pin the gates themselves |
| `docker/` | Images that provide the tools. The only source of versions is `mise.toml` |
| `conftest/` | Conftest Rego and declarations. `plan/` is the Policy Test ([`conftest/plan/README.md`](conftest/plan/README.md)) |
| `modules/` | Only the general modules `s3/`, `kms/`, `log-group/`, `vended-log-group/`, `sns/`, `vpc/`, `default-regions/`, and `project-token/` |
| `usecases/` | Only `state-backend/` and `deployment-identity/` (the part for bootstrap stages 1-4), `ops-notification/`, `finops/`, and `account-baseline/` called by each account's workload root (`admin/`, `security/`, `log-archive/`, `dev/`, `stg/`, `prd/`), `audit-evidence/` called by the log-archive workload root, `security-tooling/` called by the security workload root, `image-registry/` called by the dev, stg, and prd workload roots, and `network-foundation/`, `private-aws-access/`, and `dns-zone/` (called by no root) |
| `env/` | Only the identity roots (`<env>/identity/`) and workload roots (`<env>/`) of the management account and of the member accounts `security`, `log-archive`, `dev`, `stg`, and `prd` |
| `providers/` | The canonical provider versions (`providers.toml` and the `.terraform.lock.hcl` built from it). Each root's lock is a copy of it ([`providers/README.md`](providers/README.md)) |
| Terraform-side checks | fmt / validate / TFLint / `terraform test` / Policy Test (Conftest, input is the plan), and the Conftest checks for in-infrastructure code detection, resource creation order, layer rules, and root composition and backend configuration invariants (input is JSON built from the HCL source), are wired into `make` and CI |

## Usage

[`mise.toml`](mise.toml) declares the tools in one place. All three execution paths read this file
([ADR-0503](docs/adr/0503-tool-execution-form.md) decision 1).

```sh
mise install                 # ホストへ道具を導入する（mise.toml の全エントリ。npm: の道具は除く。エージェント向けの rtk も入る）
make setup-host-tools-install      # うち、手元での実行がホストのものだけ（terraform / AWS CLI / pnpm）。mise.lock の照合値で確かめて入れる
make help                    # 検査とターゲットの一覧
make md-lint                 # 既定は RUNNER_MODE=container（docker compose 経由）
make md-lint RUNNER_MODE=host  # ホストで実行する（npm の道具は起動のたびに lockfile から入れる）
```

`make setup-host-tools-install` verifies against checksums only the artifacts it newly installs. If a plain
`mise install` installed the same version first, a later successful `make setup-host-tools-install` does not mean the
checksum was verified. To install with verification, use `make setup-host-tools-install` from a state where that version
is not installed. On a platform that has no entry in `mise.lock` (Intel Macs and others), `make setup-host-tools-install`
installs no tools.

Do not create a per-environment definition for the same check. `.makefiles/` holds the definition in one place, and
differences between execution environments are expressed only by the launch prefix (decision 8 of the same).

## Reading order

1. [`docs/adr/README.md`](docs/adr/README.md) —— **the only place where the list of repository-wide accepted decisions exists.**
   The first two digits of a number are the concern group, and the last two digits are the slot within the group.
2. [`AGENTS.md`](AGENTS.md) —— how to work in this repository. It is written for AI coding agents, but it also holds
   as conventions when a human reads it.
3. [`scripts/README.md`](scripts/README.md) —— what the operations tooling checks.
4. [`.github/workflows/README.md`](.github/workflows/README.md) —— CI trigger conditions and constraints specific to
   GitHub Actions.

## Deriving from this repository

<!-- remover:begin -->
Remove the samples first. What they are is described later in this section. While samples remain, `make setup-starting-tree` stops without changing the tree.

```sh
make setup-remove-samples   # サンプルを取り除く。確かめて commit してから次へ
```

<!-- remover:end -->
```sh
make setup-starting-tree    # 管理アカウントだけの開始の木を作る。確かめて commit してから次へ
make setup-repo             # ブランチ・environment・ルールセット・ラベル・タグ・Private Vulnerability Reporting を初期化する
```

**Nobody has brought up a real AWS organization with these runbooks.** They cover the work from the management account to the member accounts.
Section 2 of [`docs/setup/account.md`](docs/setup/account.md) says what CI checks and what it does not see, and lists with section 2 of
[`docs/setup/admin.md`](docs/setup/admin.md) what is not confirmed. If a step does not reach its completion condition, do not go on.

`make setup-repo` initializes the repository once. To apply a changed declaration to an initialized repository, use `make setup-environments-apply` and
`make setup-branch-protection-apply`. [`docs/setup/bootstrap.md`](docs/setup/bootstrap.md#prepare-the-repository) owns the whole order.

**`make setup-repo` includes irreversible operations** (bulk tag deletion, moving the default branch). Before running it, read what
[`scripts/repo/repo-setup/`](scripts/repo/repo-setup/) does.

<!-- remover:begin -->
What is removed from this repository falls into two categories, and a derived repository decides per category whether to remove it.

- Samples: what a derived repository replaces with its own configuration. Every derived repository removes them
- Paid tools: tools that are free to use in a public repository but need a fee or an external contract in a private repository. A derived repository used as private removes them

```sh
make setup-remove-samples DRY_RUN=1    # 取り除くものを表示するだけ（setup-remove-licensed も同じ）
make setup-remove-samples              # サンプルを取り除く。commit はしない
make setup-remove-licensed             # 費用の掛かる道具を取り除く。ONLY= で下の domain に絞れる
make setup-remove-all                  # 残っている区分をすべて取り除く。commit はしない
```

A tree with a category left keeps the tooling to remove it later. Removing every category also removes the tooling itself.
The `sample-remove/` row of [`scripts/README.md`](scripts/README.md) owns what belongs to which category and how markers are placed.

| domain | What is removed | What a private repository needs |
| --- | --- | --- |
| `github-code-security` | CodeQL (`codeql.yaml`), Dependency Review (`dependency-review.yaml`), and the upload of each scan's SARIF to code scanning. Scorecard and Image Scan remain, and their results remain in artifacts and job summaries | GitHub Code Security. It is purchasable on the Team or Enterprise plan, at $30 per active committer per month. Unless under paid GitHub Advanced Security, the CodeQL CLI license does not permit analyzing non-OSS code or generating databases in CI |
| `sonarcloud` | The SonarCloud scan (`sonarcloud.yaml`, `sonar-project.properties`, `scripts/repo/sonar-findings`) | A SonarCloud organization and project, and `SONAR_TOKEN`. Private projects are free up to 50k lines; beyond that a paid plan is required (from $34 per month) |

The prices were confirmed on 2026-12-24 on GitHub's Security plans page, the GitHub Docs pages "About code scanning" and
"About dependency review", `LICENSE.md` of `github/codeql-cli-binaries`, and SonarQube Cloud's pricing page. Prices and
terms can change. The figures were read as summaries of the pages and were not checked character by character against the page text.

The `SONAR_TOKEN` secret and the project on the SonarCloud side remain after removal. A human deletes them.

<!-- doc-language:begin -->
A derived repository also chooses the language of its documents. This repository keeps each document as an English canonical `X.md` and a Japanese translation `X.ja.md`.

```sh
make setup-remove-doc-language LANG_CHOICE=en      # 英語だけを残す。X.ja.md を消す
make setup-remove-doc-language LANG_CHOICE=ja      # 日本語だけを残す。X.ja.md を X.md へ移す
make setup-remove-doc-language LANG_CHOICE=both    # 両方を残すと決め、選ぶための印と道具だけを外す
```

It can run before or after the other categories. **Unlike the other entry points, it commits the result as one commit** (it does not push), so it starts only from a clean working tree. The language is chosen once, and this entry point disappears in that commit. `DRY_RUN=1` only prints the plan.
`make setup-remove-all` also needs `LANG_CHOICE` while the language is not chosen, and does not commit.
<!-- doc-language:end -->
<!-- remover:end -->

<!-- sonarcloud:begin -->
To keep SonarCloud, create a project on SonarCloud and register `SONAR_TOKEN` as an Actions secret. Until it is
registered, the scan only writes "NOT RUN" on the Pull Request and does not fail. If findings newly reported by the
Pull Request analysis include a BLOCKER or HIGH impact severity, the findings job in `sonarcloud.yaml` fails.
Suppressions are placed in `sonar-project.properties` with a reason. Marking a finding Accept or False positive in the
SonarCloud UI is not a suppression; it is still counted.
<!-- sonarcloud:end -->

### Prerequisites for use in a private repository

Even with the tools removed, the following three fall under GitHub plan conditions in a private repository.

- **Actions run time.** In a public repository, runs on standard runners are free. In a private repository, usage beyond the plan's
  free quota is billed (the GitHub Docs page "GitHub Actions billing"). This repository runs many checks on every Pull Request and
  every push to a line, so it easily exceeds the quota. The free quota is expressed differently depending on the page. GitHub's pricing page
  says 2,000 minutes per month on Free and 3,000 minutes per month on Team, and GitHub Docs says the equivalent of $12 per month on Free and $18 per month on Team.
- **Environment approvers and wait timers.** On the GitHub Free, Pro, and Team plans, approvers (required reviewers) and wait timers are
  available only in public repositories. On GitHub Free, a private repository cannot have environments at all (the GitHub Docs pages
  "Deployments and environments" and "Managing environments for deployment"). This repository places approvers on environments through
  `reviewers` in `.github/settings/environments.json`, so a private repository needs
  GitHub Enterprise. Without it, the approval stage has no effect.
- **Rulesets and protected branches.** In a GitHub Free organization they are available only in public repositories; a private repository needs GitHub Team or
  higher (GitHub's pricing page, the GitHub Docs page "About protected branches"). This repository's protection settings (`.github/settings/`) are
  placed as rulesets.

The conditions above were confirmed on each page on 2026-12-24 and can change. They were read as summaries of the pages and were not checked character by character against the page text.

## License

[MIT](LICENSE)
