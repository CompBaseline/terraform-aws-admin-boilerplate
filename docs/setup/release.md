# Release runbook

## 1. Overview

Push the Release tag, and in the same run cut the next release line and make it the default branch. Before the tag, pin the head commit of the base branch (`production`). For that commit, confirm the results of the required checks declared per management-side use case (`.github/settings/release-checks.json`). Push the tag only when all of them are met ([ADR-0601](../adr/0601-change-delivery-path.md) decision 25). Attach the record to the Release as an asset, and put the met/unmet table in the body. Tag creation and line creation are one run so that no gap opens between publishing the Release and switching the line, in which a merge could land on the old line.

| Performed by | Responsibility |
| --- | --- |
| Owner | Prepare the release notes, align the deploy branches, run `make tag-*`, address the causes of unmet rows |

Agents do not start `make tag-*` or `make tag-line-resume`. Pushing the tag, creating the Release, creating the line, and switching the default branch cannot be undone.

Prerequisites:

- The local `gh` is authenticated as a user who can write to the target repository. `make tag-*` starts workflows (`gh workflow run`), creates the Release, and attaches assets. Before starting, it checks that the user can write to the repository and is an administrator (`permissions.push` and `permissions.admin`; only administrators can change the default branch). It does not check the token's scopes. If the token's permissions refuse the start, the run stops before the tag. If creating the Release or attaching the asset is refused, add it with the procedure in 5
- Every fetch and push URL of git's `origin` and the target of `gh` (including a `GH_REPO` override) are the same GitHub repository. If they differ, the run stops before starting
- `gh workflow run` prints the URL of the run it started. If it does not, the run cannot tell which run it started, so it stops after starting (the started run remains)
- The release notes for the version, `.github/release/<version>.md`, are at the head of `production` (create them with the `release-notes` skill)
- Docker is running locally, and the pre-push hook passes. Pushing the tag starts the pre-push hook like any other push (`make tag-*` and `make branch-<kind>` create the line through the API, which does not start it). A push is cut off after 10 minutes, and the time the hook takes counts toward that limit. Other heavy work on the same machine slows the hook, so stop it before starting
- Only one machine pushes tags. The lock and the record of a run are local to the machine, so a run on another machine sees neither
- The local working tree has no uncommitted changes, and the local `production` has no commit that is missing from origin. `make tag-*` switches to `production` and fast-forwards it to the origin head. If there are changes or such commits, it stops without switching
- The default branch is a release line (`release/vX.Y.Z`). If a hotfix line is still the default, close it and return to the release line before tagging
- Stop merges into the old release line from the start of `make tag-*` until the default branch is switched. Commits that land while waiting do not enter the new line, so if one is found after the tag, the run stops without cutting the line (see 5)

## 2. Align the six deploy branches

The drift check plans the head of each env's deploy branch. The record counts a root as met only when the tree of the commit that root actually planned equals the tree of the pinned commit. Therefore, before tagging, align the heads of the six deploy branches (`admin`, `security`, `log-archive`, `develop`, `staging`, `production`) to the same tree.

Merge the release notes for the version (`.github/release/<version>.md`) into the release line before you pin the commit to promote. The tag reads the notes from the head of `production`, so notes merged after the promotion need another promotion. From that merge until the tag, merge no other Pull Request into the line: when its changes are promoted they are in the version but not in the notes, and when they are not promoted the tag that also cuts the next line stops. If a fix is necessary, update the notes with it, and start over from pinning the commit.

Promote the same commit of the release line to all six envs, and tag only after all the promotion Pull Requests are merged. Pin the commit to promote only after that commit's line verification (`line-gate`) succeeds. If the next commit lands on the same line before that success, the line verification run of the previous commit is cancelled, and a promotion Pull Request whose head is that commit cannot satisfy required (ADR-0603 decision 37). Two destinations accept a promotion only under more conditions. [`.github/workflows/README.md`](../../.github/workflows/README.md) owns them.

- `admin`: the promotion must be the only open Pull Request targeting `admin`. Run `make promotion-lock-merge-check PR=<number> HEAD=<SHA>` just before the merge, and merge only when it returns 0
- `production`: promote after `develop` or `staging`, once both the identity and workload applies of that promotion have succeeded. Run `make promotion-order-check PR=<number> HEAD=<SHA>` just before the merge, and merge only when its last line is `promotion-order: verdict accept`

<!-- remover:begin -->
The checks on the tree after removal do not run on the push. Start them for the commit to promote, before opening the promotion Pull Requests. One run serves all six envs. Do not merge into the line from the start of that run until the promotion Pull Requests are merged: their head follows the line, and a new tip has no success of its own.

1. While that commit is the tip of the line, run `gh workflow run removal-gate.yaml --ref <line>`, and confirm that the run it created has that commit as its SHA. If the line moved first, start over from the new tip
2. Wait for both `line-gate` and that run to succeed. They run at the same time
3. Confirm the line is still at that commit, and open the promotion Pull Requests. If one was opened earlier, re-run its `deploy-source-check-<env>` after the success
4. If the run fails, merge a Pull Request that fixes the cause into the line, and start over from the new tip. To check the fix before the merge, start the same workflow with the work branch as `--ref`; that run does not count for a promotion

<!-- remover:end -->
Before starting, `make tag-*` compares the head trees of the six deploy branches with the tree of the pinned commit, and stops naming the branches that differ.

## 3. Push the tag

| How the version is chosen | Command |
| --- | --- |
| Bump patch, minor, or major | `make tag-patch NEXT=<kind>` / `make tag-minor NEXT=<kind>` / `make tag-major NEXT=<kind>` |
| Name the version (first time, no tag exists) | `make tag-version VERSION=vX.Y.Z NEXT=<kind>` |

`NEXT` names how to bump the next line's version from the version of the tag being pushed (`patch`, `minor`, `major`), or not to cut a line (`none`). For example, `make tag-version VERSION=v1.0.0 NEXT=minor` pushes v1.0.0 and cuts `release/v1.1.0`. `NEXT` is mandatory and only the command-line value is read (a value left in the environment is not read). If it is missing or invalid, the run stops before fetching tags or performing any remote operation. Use `none` when the next line already exists (such as a hotfix patch tag) and for the first tag while the default branch is not yet a release line; cut the line later with `make branch-<kind>`.

`make tag-*` proceeds in the following order. If it stops anywhere in 1-5, it does not push the tag.

1. Determine the version from the tags on origin (tags that exist only locally are not counted). Confirm the Release of the latest tag is published and has the met record of that tag; if not, stop (see "When the previous version is incomplete" below). Confirm the working tree has no changes, fast-forward `production` to the origin head, and check the release notes. `make tag-patch` and the like also stop when the latest tag is already at the head of `production`. If a tag of the same version remains locally, confirm it is the tag this run would create. Confirm no other run for the same version exists (create `tmp/release/<version>.lock`, held until the check in 10). Then read the tags on origin again, and stop if the latest tag changed or the version to push has arrived
2. Confirm git's `origin` and the target of `gh` are the same repository (right after the version is determined, before the checks in 1 that read GitHub), and that the user can write to it and is an administrator. If `NEXT` is a kind that cuts a line, also confirm, before starting the record workflows, that the next line can be cut (the check in 6, against the head of `production` before pinning)
3. Pin the head commit and tree of `production`, and compare the head trees of the six deploy branches. Read the declaration, the targets, and the notes from the tree of the pinned commit, not from the working tree (extract with `git archive`, and compare regular files, paths, and contents against `git ls-tree`)
4. Start scheduled-verify on `production` and drift on the default branch (the release line). Compare the runs `gh` returned against workflow, event, and ref (and the commit for scheduled-verify), then wait for completion. scheduled-verify takes about 10-20 minutes. Drift usually takes under 10 minutes, but it can take close to an hour when its jobs wait for a runner. The command stops if a run is still not complete when it is checked 90 minutes or more after the wait for it began
5. Collect the scheduled-verify jobs, the per-unit result artifacts, and the drift record artifact, and match them against the declaration. Write the record and the table to `tmp/release/<version>/`. Stop if anything is unmet
6. If `NEXT` is a kind that cuts a line, confirm the next line can be cut: the default branch is a release line older than the planned line, the old line has no commit unreachable from the pinned commit (an unpromoted commit), and the planned line does not exist on origin. If any of these fails, stop without pushing the tag
7. Confirm the head of `production` has not moved from the pinned commit and the latest tag on origin, other than the version to push, has not changed since 1, create the tag locally on that commit, push only that tag, and read origin to confirm the tag arrived. The push can arrive even if the command fails, so the state of origin decides: if the tag is there, proceed to 8. If it is not there, or origin cannot be read, stop and keep the local tag. Run the same command again in both cases (`make tag-patch` and the like do not advance to the next version while the tag is not on origin). If the push arrives late, that run stops and names `make tag-resume`. The next run uses the remaining local tag without recreating it. If the remaining tag is not the one the run would create (another commit, another body, made under another name, or not an annotated tag), the run stops and prints the `git tag -d` command; delete the tag only after reading what it points to. The signature is not compared, so a remaining tag is reused on a machine that signs tags (`tag.gpgSign`) too
8. Create the Release with a body of the notes followed by the met/unmet table, attach the record (`release-record.json`), read it back, and confirm it equals the judged record. If the run stops here, the pushed tag remains (add the rest with the procedure in 5)
9. If `NEXT` is a kind that cuts a line, run the check in 6 again together with confirming the base head is still the pinned commit, confirm through GitHub's compare API that the pinned commit is the head of `production` on origin, create the next line pointing at the pinned commit through GitHub's refs API (a create that fails if the line already exists; no local branch is created), and switch the default branch to that line. If the create fails with "already exists", read that line's head; if it equals the pinned commit, proceed as already created, otherwise stop. After creating the line, proceed to the switch without re-checking (if any step fails, the run stops there)
10. Re-read the default branch and the head of the line on origin, and confirm they are the planned line and the pinned commit. If not, print expected and actual and stop (nothing is rolled back automatically). The run leaves the local checkout on `production`. The last output names the commands that move to the new line: `git fetch origin`, then `git switch <line>`

**When the previous version is incomplete.** If the latest tag has no Release, a draft Release, a Release without its record, or a record that is not the met record of that tag, `make tag-*` stops before switching the local branch, and prints the version, what is missing, and the command to run next. Follow this order.

1. Run `make tag-resume VERSION=<that version>` (5). For a draft, first decide whether to publish or delete it. For a record that cannot be used, first decide whether to delete it from the Release (`tag-resume` does not replace an attached record)
2. Only when that cannot complete the version (for example, the local record is lost), leave it incomplete and proceed with `make tag-version VERSION=<version to push> NEXT=<kind> ABANDON=<that version>`. `make tag-version` is a command a person runs, and a person also decides the value of `ABANDON`

`ABANDON` skips only the check that the previous version is complete. Every other check runs as usual. It is accepted only when it names the latest tag and something is actually missing, and only the command-line value is read. The run prints the abandoned version and what is missing again at its end. The record of the new version does not mention it, so write it in the release notes if readers need to know.

Creating the line starts that line's `line-gate.yaml` (a ref created through the API also triggers push workflows; the same as 0-3 of `docs/setup/bootstrap.md`). Promote from the new line only after its first `line-gate` succeeds.
Start the removal verification of section 2 again for the commit to promote. <!-- remover:line -->

<!-- sonarcloud:begin -->
After cutting the line, and before merging the first Pull Request into the new line, rename the SonarCloud main branch to the new line's name, then start analysis of the new line with `workflow_dispatch` after the rename.

- Automatic analysis on push in `sonarcloud-branch.yaml` targets pushes to GitHub's default branch. The push that creates the line is an event before the default branch switches, so it is not analyzed. Therefore, start the first analysis after the rename by hand.
- If you push to the new line after the default branch switches to it but before the rename, that analysis may be treated as a non-main branch, or may be refused depending on the plan. Finish the rename first.

The procedure is as follows.

1. After confirming the default branch has switched to the new line, put the project key and the new line in variables.

   ```sh
   SONAR_PROJECT_KEY=$(sed -n 's/^sonar\.projectKey=//p' sonar-project.properties)
   NEW_LINE=$(gh repo view --json defaultBranchRef --jq .defaultBranchRef.name)
   ```

2. Rename the main branch. Do it in the SonarCloud project's Administration > Branches, or run the following with the token of a user who can administer the project (`SONAR_USER_TOKEN`).

   ```sh
   curl -sS --fail-with-body -X POST https://sonarcloud.io/api/project_branches/rename \
     -H "Authorization: Bearer $SONAR_USER_TOKEN" \
     --data-urlencode "project=$SONAR_PROJECT_KEY" \
     --data-urlencode "name=$NEW_LINE"
   ```

3. Read the list and confirm `isMain` of the new line is `true`. If it is not `true`, do not proceed to 4.

   ```sh
   curl -sS --fail-with-body --get https://sonarcloud.io/api/project_branches/list --data-urlencode "project=$SONAR_PROJECT_KEY"
   ```

4. Start analysis of the new line. Confirm the run succeeds and that `analysisDate` in the list from 3 is updated.

   ```sh
   gh workflow run sonarcloud-branch.yaml --ref "$NEW_LINE"
   ```

<!-- sonarcloud:end -->

If a previous run terminated abnormally and left `tmp/release/<version>.lock`, delete it after confirming no other run exists. If a file ending in `.atomicwrite.tmp` remains in `tmp/release/<version>/`, delete it at the same time: while it exists, a run that writes the same file stops.

## 4. When something is unmet

Read "未達の理由" in `tmp/release/<version>/table.unmet.md` and `reason` on each row of `tmp/release/<version>/release-record.unmet.json`. They are separate files, so an unmet run does not overwrite the met record that `make tag-resume` needs.

| Reason | Action |
| --- | --- |
| A job is not success (a job that only writes results to the Pull Request may be `skipped`), a unit is `failure` or `not-run` | Read the scheduled-verify run's log and fix the cause. Promote the fixing commit, then tag again |
| A unit's result or artifact is missing | Check whether the tree of the pinned commit contains the terraform-gates workflow that uploads unit results |
| The drift tree differs | Align the deploy branches with the procedure in 2, then tag again |
| The drift verdict is `drift`, `inconclusive`, or `failed` | Read the drift run's log. If `inconclusive` (it overlapped an apply), tag again after the apply finishes |
| The run cannot be determined from the start output, or the run does not match the start | Check the `gh` version and whether `gh workflow run` prints the run URL, then tag again |
| The run's attempt is not 1 | The run was re-run while waiting. A re-run attempt inherits the results of jobs that succeeded in the previous attempt, so it is not used for the record. Tag again |

Tag again with the same `make tag-*`. The record is rebuilt every time. If the run stopped at 6, fix the cause and tag again with the same command (no tag exists yet).

## 5. When the run stops after the tag

If creating the Release or attaching the asset fails after the tag is pushed, add what is missing with `make tag-resume VERSION=vX.Y.Z`. It stops without doing anything unless the local `tmp/release/<version>/release-record.json` is bound to that version and to the tag's commit and tree, the run is the first attempt, and every row is a met record. Whether the record's rows are all the rows the declaration requires was checked by the judgment that built the record; resume does not re-check it. It fetches the Release by name; if none exists, it creates one from the notes in the tag's commit and a table rebuilt from the record. If it is a draft, it stops, because a human decides whether to publish or delete it. If the asset is missing, it attaches it; if present, it reads it back without replacing it and compares it with the record. It does not push the tag again. `tag-resume` does not cut a line. After the Release and the asset are complete, cut the line with `make tag-line-resume` below.

**When only the line steps stopped after the Release was published**, add the missing steps with `make tag-line-resume VERSION=vX.Y.Z NEXT=<kind>`. The output at the stop names the command to run. Do not rerun `make tag-*` —— while the head of `production` is the tag's commit, `make tag-patch` and the like stop, but once it has moved they advance to the next version's tag.

`tag-line-resume` does not use the local record. It compares the tag's commit on origin with the record asset of the Release (which must not be a draft), confirms before writing that the user can write and is an administrator, determines the planned line from `NEXT`, and determines the missing steps from the state of origin. Like `make tag-*`, it stops if the working tree has changes, and it holds `tmp/release/<version>.lock` while it runs.

| State of origin | What it does |
| --- | --- |
| The planned line does not exist, the base head is the tag's commit, and there is no unpromoted commit | Creates the line, switches the default branch, and re-reads |
| The planned line is at the tag's commit, and the default branch is a release line older than planned | Switches the default branch and re-reads. It switches even if the base has moved. If the old line has commits unreachable from the tag's commit, it prints the count and the commits (carry them to the new line by Pull Request) |
| The planned line is at the tag's commit, and the default branch is that line | Only re-reads |
| The planned line does not exist, the default branch is not a release line newer than planned, and the base has moved or there is an unpromoted commit | Stops (the `make branch-<kind>` path below) |
| The planned line exists, and its head differs from the tag's commit | Stops. Prints the expected and actual commits. `make branch-*` cannot create a line with the same name either, so a human decides what to do |
| The planned line does not exist, and the default branch is not a release line | Stops (the `make branch-<kind>` path below) |
| The planned line does not exist, and the default branch is a release line newer than the planned line | Stops. A human decides what to do |
| The planned line is at the tag's commit, and the default branch is not a release line or is newer than the planned line | Stops. A human decides what to do |

**When the run stopped because the base or the old line moved after the tag** (the output names `make branch-<kind>`), the line cannot be cut from the tag's commit. Promote the old line's commits to align the six deploy branches, then cut the line from the base head with `make branch-<kind>` (`branch-*` determines the next version from the latest tag on origin, that is, the tag just pushed).

`make branch-<kind>` creates the line through the same API as `make tag-*`, after the same confirmation that the commit is the head of the base on origin. **If it stops partway, run the same command again.** Run it before another tag is pushed: the version of the line is counted from the latest tag, so after a new tag the same command names another line. If the line already exists at the base head, it proceeds to the switch of the default branch, or only re-reads when the switch is done. It stops when the line is at another commit (the base moved in between; a human decides what to do), or when the default branch is a newer line of the same role.

## 6. What the record does not show

- The record does not show a successful apply of the pinned commit's tree to the real environments. Confirm apply results in each env's apply run
- A met drift row shows only that there was no difference at the time of the plan. The drift plan does not apply Policy, so Policy results come from the tf-policy row (a mock plan)
- The record reads only the scheduled-verify and drift runs that `make tag-*` started. It does not read the results of scheduled runs or Pull Request runs

<!-- sample:begin -->
## 7. Publish the architecture diagrams

`.github/workflows/portal.yaml` builds the page of the architecture diagrams and publishes it to GitHub Pages ([ADR-0704](../adr/0704-architecture-portal.md)). Nothing starts it automatically.

| Performed by | Responsibility |
| --- | --- |
| Owner | Enable Pages once, and start the publication for each release |

**Once, before the first publication**: create the environment `github-pages` from the declaration with `make setup-environments-apply`, and confirm with `make repo-settings-drift` that it has no difference. Only then set the source of Pages to "GitHub Actions" in the repository's Settings > Pages. In the other order, GitHub can create the environment without protection.

After enabling Pages, run `make repo-settings-drift` again. Enabling it can add a branch pattern to `github-pages`. If the drift reports a pattern of `github-pages` that is not in the declaration, remove it with `make setup-environments-apply`, and confirm that the difference is gone.

For each release:

1. After the promotion to `production` and before the tag, start a preview and look at the page in the artifact `portal-preview`.

   ```sh
   gh workflow run portal.yaml --ref production
   ```

2. After `make tag-*` finishes, and before the next promotion to `production`, publish.

   ```sh
   gh workflow run portal.yaml --ref production -f publish=true
   ```

- A version can be published only while the head of `production` is the commit of its tag. Once the next promotion lands, that version can no longer be published; wait for the next release. The environment refuses a start on the tag itself
- When a publication fails, start it again with the same command. Re-running the failed run does not publish
- To stop publishing, unpublish the site in Settings > Pages first, and then delete the environment `github-pages`. Removing the sample removes only the files of this repository; the published page and the environment remain until they are removed this way

<!-- sample:end -->
