# Plan 4 Task 5: Product review (`c058e80` (squashed into `07e267b`), `0f507bf` (squashed into `07e267b`))

Reviewer: Product (`docs/superpowers/agents/product.md`). Scope: the STAFF-1 ruling (existing `docker` services now build through Detect) and the user-visible text in both commits. Read-only: no code changed, no commit. The dev DB was queried with SELECTs only, in a read-only session (`default_transaction_read_only=on`). Nothing else on the dev stack was touched.

## What a user can notice

- **No API or UI change.** The deployment JSON already had `builder` and `buildInfo` (Task 1), and the worker now fills them. Nothing in `cp-ui/src` reads them (`grep -rn "buildInfo\|builder" cp-ui/src`: no hits), so the UI contract holds.
- **`docker` services build through Detect.** These are STAFF-1 (a) to (e).
- **New failure reasons.** `detect_failed` (with hints), `invalid_root_directory: <reason>`, `invalid_build_source: symlink points outside the repository` and `worker_misconfigured`. Today they appear only in the Temporal UI and the worker log. A failed deployment still shows just `failed` in the app (Plan 3 release note, "Known gaps"). They reach the user in Task 7, as the build log's last `[error]` line, and in Tasks 11 and 12, on the detect card and through `errors.ts`.

## Exposure on the dev DB (read-only query, 2026-12-30)

`SELECT "serviceType", count(*) … FROM "Service" GROUP BY 1` (the column is `serviceType`, not `type`):

| serviceType | live | total |
|---|---|---|
| docker | 4 | 4 |
| mongodb | 2 | 2 |
| redis | 6 | 6 |
| react | 2 | 2 |

The 4 live `docker` services:
- 3 build `github.com/manwindersingh1712/portfolio@master`: `port`, `manwinder`, `portfolio`. Their last deployment is `deployed`.
- 1 is `cutover-broken-repo`, which points at `octocat/does-not-exist` and has already `failed`.

I listed the portfolio repo's root with `gh api …/contents?ref=master` (read-only). It has a `Dockerfile` and a `.dockerignore`, and no `railway.json`, `railway.toml`, `infrapilot.json` or `railpack.json`. So for every live `docker` service:
- (a) does not apply, because a Dockerfile is present.
- (b), (c) and (e) do not apply, because there is no config file.
- (d) does not apply, because no root directory or Dockerfile path is set.

These services build the same Dockerfile from the same context. Only the argv changes, to `-f <abs>/Dockerfile <abs>`, which is equivalent. Exposure today: zero services.

Side note for the Verifier (Step 5): `goose_db_version` on the dev DB is at **4**, and `"Service"` has no settings columns. `00005_railway.sql` (Task 1) has not been applied to the dev DB, so a worker built from `0f507bf` (squashed into `07e267b`) would fail `LoadJob` on it until `go run ./cmd/migrate up` runs. Take the `pg_dump` from Plan 4's prerequisites first.

## Decision on STAFF-1: ACCEPT (repo config wins for `docker`, as on Railway)

I accept all five effects with no code change: (a) and (d) as improvements, and (b), (c) and (e) as Railway parity. Do not pin `docker` to `builder=dockerfile` over the repo file. The reasons:

1. **This is what the plan promises users.** The plan's goal and its parity table say repo config files are honoured and the repo wins (Task 2: "a repo value overrides the dashboard (Railway behaviour)"). Someone who commits `railway.json` with `"builder": "RAILPACK"` asked for Railpack. Building their Dockerfile anyway would be the surprise.
2. **Pinning only moves the change, and the user would see two changes instead of one.** Task 13 converts `docker` to `app` with a *dashboard* `builder=dockerfile`, and from then on the repo file wins anyway. A pin now would add a type-specific rule that exists only between Task 5 and Task 13, and it would flip again at conversion with no new release note.
3. **Failures are loud, not silent.** (c) fails at once and does not retry. The message names the file and the key (`railway.json: build.builder must be DOCKERFILE, RAILPACK or NIXPACKS`), and the user fixes it by editing a file they own. (b) records `builder: "railpack"` in `buildInfo`, which the detect card and the deployment list show from Tasks 11 and 12.
4. **Exposure is zero today** (see above). Nothing that deploys now changes.

Conditions (plan text, no code):
- **Task 13 dry run.** STAFF-1 asks for a list of `docker` services whose repo config selects Railpack or fails to parse. Extend that list to cover **(e)** as well: services whose repo file sets a deploy key (`healthcheckPath`, `healthcheckTimeout`, `startCommand`, `preDeployCommand` or `restartPolicyType`/`restartPolicyMaxRetries`) that starts to take effect after Tasks 8 and 10. Each one gets a problem-column note such as "railway.json sets deploy.healthcheckPath=/health: deploys now wait for it". A service is still convertible; this is a notice, not a block.
- **Release note.** Add the text below to the Plan 4 release note (`docs/superpowers/release-note-plan4.md`, written at the Part 1 gate).
- **Record it.** Add a line to `review/decisions.md`: "2026-12-30 Product: `docker` follows the repo config file's builder (Railway parity); not pinned." Mark Task 5's as-built bullet "for `docker`, the repo config file's builder wins" as no longer pending.

## Findings

```
[PROD-1] severity: low
where: internal/worker/build/detect.go:186 (builder=dockerfile, Dockerfile missing); reached by every `docker` service
problem: A `docker` service with no Dockerfile fails with "builder is dockerfile but Dockerfile was not found". The
  user never picked a "builder": they picked the type "Docker" ("Custom Dockerfile" in CreateServiceModal.tsx:129),
  and no Settings tab exists yet. The text tells them neither where it looked nor what to do. The same applies when
  dockerfilePath points at a missing file.
evidence: TestBuildAndPush… docker without a Dockerfile → detect_failed "builder is dockerfile but Dockerfile was not found".
fix: Reword the hint to say what happened and what to do, with the path relative to the root directory (already scrubbed):
  "No Dockerfile found at <path>. Add one to the repository, or change Dockerfile Path or the builder in Settings."
  If the builder came from a repo file, name the file: "railway.json sets the builder to DOCKERFILE, but no
  Dockerfile was found at <path>." Do this in Task 7 (when it becomes visible) or Task 12 at the latest, with one
  test row each.
```

```
[PROD-2] severity: low
where: internal/workflows/activities.go:268-301 (buildError); first visible in Task 7's last `[error]` line
problem: The failure reasons mix two styles. Some are bare codes: `worker_misconfigured`, `invalid_build_source`,
  `invalid_root_directory`, `repoUrl_required_for_build`. Others are English sentences: the detect hints, and
  "repository checkout is larger than 500 MiB". Two of the codes are not useful to a tenant on their own:
  - `worker_misconfigured` does not say that the fault is on the operator's side and that a redeploy will not help.
  - `invalid_root_directory: must not contain ..` does not say which setting is wrong.
  `detect_failed` messages are just the hints joined with `\n`, with no code, so a UI that matches on the code
  cannot recognise them.
evidence: buildError, plus the Task 4/5 messages listed in the staff review.
fix: Carry-forward for Tasks 7 and 12, with no change to the Temporal error type or message:
  - Task 7 renders the `[error]` line as a sentence and keeps the code in brackets, one `[error]` line per hint:
    - worker_misconfigured → "The build server is misconfigured; this is not a problem with your app. Contact
      the operator. [worker_misconfigured]"
    - invalid_root_directory: <reason> → "Root Directory <reason>. Fix it in Settings. [invalid_root_directory]"
    - invalid_build_source: symlink… → "The repository has a symlink that points outside it; remove or fix the
      link. [invalid_build_source]"
    - detect_failed → each hint on its own `[error]` line.
  - Task 12's `humanizeApiError` matches the code prefix before `:` (`invalid_root_directory: …`), not the whole
    string.
```

```
[PROD-3] severity: low
where: deployment failure surfacing (Plan 3 known gap PROD-4 / backlog PROD-F1)
problem: Between this commit and Task 7, the new non-retryable failures show the user only `failed`. Examples: a
  repo config our parser rejects (STAFF-1 c), a missing Dockerfile, and a bad root directory. These are exactly the
  cases where the user must change something, and before Task 5 the first one built fine.
evidence: MarkFailed(ctx, deploymentID) stores no reason; DeploymentStageTracker.tsx shows only the status.
fix: None in Task 5, because exposure is zero (see above) and Task 7 closes it. The release note's "Known gaps"
  keeps saying where to find the reason (Temporal UI, workflow deploy-<deploymentId>) until Task 7 ships, and
  Task 7's Step 5 real run includes one detect_failed deploy (a repo whose railway.json has an unknown builder) to
  show the `[error]` line.
```

Other text I checked, which is fine as it is:
- `railway.json: build.builder must be DOCKERFILE, RAILPACK or NIXPACKS`, `… invalid JSON`, `… config file too large (max 64 KiB)`. Each names the file and the key, and none echoes content.
- The warning `NIXPACKS is treated as RAILPACK`.
- `Dockerfile is not a regular file (symlinks are not followed); building with Railpack` (auto), and the R2-1 behaviour that keeps it in front of Railpack's own hints. A user whose Railpack build fails then sees why their Dockerfile was skipped, which is good.
- `invalid_root_directory: it does not exist, is not a directory or is outside the repository`. It is clear once PROD-2 adds the setting's name.
- The hints `No start command found…`, `No lockfile found…`, `Could not detect a language…` and `Requested <pkg> <ver> is not available…` all say what to do. Several say "set … in Settings", and the Settings tab arrives in Task 12. Part 1 ships as a whole at the Task 13 gate, so this is acceptable.
- `CreateServiceModal.tsx:129` describes `docker` as "Custom Dockerfile". With (b) a repo file can make it build with Railpack. Task 12 replaces the create flow (legacy types → `service_type_retired`), so leave it.

## Release-note text (Plan 4 release note, "What changes for existing services")

> **Docker services now read config files in your repository, as Railway does.** A service of type Docker still builds your `Dockerfile` by default. If the repository (or its root directory) contains `infrapilot.json`, `railway.json` or `railway.toml`, the file's settings now apply, and they win over the dashboard, as on Railway:
> - `build.builder: "RAILPACK"` or `"NIXPACKS"` builds with Railpack instead of your Dockerfile. `NIXPACKS` is treated as `RAILPACK`.
> - `build.dockerfilePath` picks a different Dockerfile.
> - `deploy.healthcheckPath`, `healthcheckTimeout`, `startCommand`, `preDeployCommand` and `restartPolicyType` apply to your deployments.
>
> If a config file has a value Infra Pilot does not accept, the build stops at once with a message naming the file and the setting (for example `railway.json: build.builder must be DOCKERFILE, RAILPACK or NIXPACKS`). Fix the file, or remove it, and deploy again. Unknown keys (such as `deploy.numReplicas`) are ignored and listed.
>
> A Docker service whose repository has no Dockerfile now fails at once with a clear message. Before, it retried for several minutes and then failed.

## Release note (operator)

> Before the upgrade, run `go run ./cmd/migrate convert-services --dry-run` (Task 13). It lists every Docker service whose repository config file selects Railpack, fails to parse, or sets deploy settings that will start to apply. On the dev stack on 2026-12-30 there are none.
>
> Stop every old worker before you start the new one across this upgrade (STAFF-2).

RESULT: APPROVE. STAFF-1 is accepted as Railway parity, with no code change. The conditions are the Task 13 dry-run extension, the release note and the decisions line. PROD-1 to PROD-3 are low and carry forward to Tasks 7 and 12.
