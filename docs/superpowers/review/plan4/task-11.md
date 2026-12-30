# Plan 4 Task 11 — Engineer record (API: create by repo, settings, detect preview, build info)

**Gate: PASSED 2026-12-31.** Squashed into one commit on `go-migration`.
- Round 1:
  - Security (mandatory): 2 low, 3 info.
  - Staff: 1 medium (STAFF-1, stale detect runs started late), 7 low.
  - Product: 1 high (PROD-1: repo URL and branch were not editable; orchestrator decision: add them to PATCH settings), 1 medium, 1 low.
  - Verifier: PASS. A full HTTP client flow in a throwaway stack (create by repo, detect in 1.7 s, PATCH, variable, deploy, HTTP 200); in production mode no raw hints were stored.
- Fix round 1 covered every finding.
- Round 2 (Security + Staff): APPROVED WITH NOTES, 4 low and 1 info.
- Fix round 2 fixed R2-1 (PATCH supersedes an unfinished detect), R2-3 and R2-4. R2-2 and R2-5 are in the backlog.
- Decisions for `decisions.md` (orchestrator, 2026-12-31):
  - The repo URL and branch are editable through PATCH settings.
  - The CTO-3 UI poll window is amended from 3 minutes to 5m15s.
  - Raw hints are filtered when the result is stored, on the worker.

One code commit (see the report for the SHA). This record is uncommitted (brief rule 11).

## What was built

- `POST /services` (`internal/api/services.go`): bodies `{projectId, repoUrl, branch?, name?}` → `app` (name = repo's last path segment without `.git`, slugified, ≤ 63 bytes, `app` when nothing is left); `{projectId, database, name?}` → managed type (name = type); `{projectId, image, name?}` → `image`. `image`/`postgres`/`mysql` stay `service_type_not_available` (STAFF-2/PROD-1). Legacy `serviceType` `docker|nodejs|nextjs|react` → 400 `service_type_retired`. Missing repo → `repo_url_required` (PROD-4). Repo URL: `ValidRepoURL` + `LiteralHostForbidden` → `invalid_repo_url` (Task 6a). More than one source, or a `serviceType` that disagrees with the source → `invalid_request`.
- `PATCH /services/:id/settings` (`internal/api/settings.go`): partial body (`map[string]json.RawMessage`; null clears), shape check before the lock (unknown key → `invalid_request`; wrong JSON type → `invalid_settings` + field), then in one `InTx`: `GetServiceForUpdate` (new, `SELECT … FOR UPDATE`, STAFF-4) → merge → `svcconfig.Normalize` → `svcconfig.Validate` → `UpdateServiceSettings` → `GetService`. 400 body `{error: "invalid_settings", field, message}`; `field` is `FieldError.Field` (STAFF-3); message `<field> <reason>`. Managed DB → 400 `settings_not_supported`. Legacy type + non-null `targetPort` → D4 message; null always allowed (Task 8).
- `svcconfig`: `healthcheckTimeout` reason now ends in " seconds" ("must be between 1 and 600 seconds"; Task 10 Product). Repo-file errors and Detect hints carry the same text (tests updated).
- `POST /services/:id/env`: `PORT` on `app`/`image` must pass `runtime.ParsePort` → else 400 `invalid_port_variable` (Task 8 PROD-3/STAFF-1a).
- `POST /services/:id/detect` (`internal/api/detect.go`): `ownedService` first (SEC-3), `detect_not_applicable` for a service without a repo, then `InTx{CreateDetectRun; if created → CreateOutboxEvent("detect.requested", {detectRunId})}` (STAFF-6) → 202 `{id, status: "queued"}`. Rate limit: `detectLimit` = `newIPLimiter(6, 10s)` keyed by `userID(r)` (wrapper `userLimited`, inside `s.private`); 429 + `Retry-After` (shared `writeRetryAfter`).
- `GET /services/:id/detect/:runId`: `ownedService` → `idShape` on runId → `GetDetectRunForOwner`; `queued`/`running` older than `store.DetectRunStale` → `failed`/`detect_timeout`; `done` → `result`; `failed` → `code` + `hints` (`[]` when none). The response is a map so `hints: []` is never omitted.
- Deployments: `builder`, `buildInfo`, `warnings` were already in `store.Deployment`; test pins legacy `null/null/[]` and a failed deployment keeping `builder`/`buildInfo` (OBS-5). STAFF-8 decision: the API treats every `buildInfo` key except `builder`/`providers` as optional (documented in CLAUDE.md), no change to the last-resort trim.
- Worker: `build.Builder.DetectRepo(ctx, RepoSpec)` (`internal/worker/build/detectrepo.go`): `gitsrc.Validate`, own work dir `<BUILD_WORKDIR>/detect-<runId>` (emptied, removed on return), clone through `b.clone` (the Task 6a guard: resolve, refuse, pin), then `Detect`. The clone is the only network git step and runs before `prepare` (SEC-R2-2); no fetch (detect is always the branch tip). Caps (`forDetect`): clone step ≤ `DetectCloneTimeout` 60 s, prepare ≤ `DetectPrepareTimeout` 2 min; `DetectBudget` = 5 s + 60 s + 2 min + 15 s = 3m20s. Errors are typed or scrubbed (`sc.untyped`).
- `internal/workflows/detect.go`: `DetectWorkflow(runID)` → `StartDetect` (false → done), `Detect`, `FinishDetect`. `Detect` reads run + service from the store (repo URL never in history), decrypts the variables in the activity, heartbeats, logs `detectRunId`, returns `DetectOutput{Status, Result}`; typed failures become a failed output with a code (Task 4 STAFF-4 table: `invalid_build_source` (symlink / gitsrc.ErrInvalid / no repo), `invalid_root_directory`, `repo_unreachable` (not found, redirect, forbidden host, NXDOMAIN; ruling 4), `detect_failed`, `worker_misconfigured`, `repo_too_large`) and the same tenant sentences as the build's `[error]` lines without the `[code]` tag; others are retryable. Workflow: an error after retries → `detect_unavailable`, timeout/cancel → `detect_timeout` (a cancel finishes the row on a disconnected context). `FinishDetect` treats `ErrNotFound` as superseded. Timeouts: Detect StartToClose = `DetectBudget`, ScheduleToClose +10 s, HeartbeatTimeout 30 s, 3 attempts; short activities 5 s / 15 s total; run timeout 4m30s < `DetectRunStale` 5 min (`TestDetectTimeoutsFitTheStaleWindow`).
- Starter: `detect.requested` → `{detectRunId}` must be a cuid (else `ErrOutboxPermanent`) → `DetectWorkflow` ID `detect-<runId>`, queue `deployments`, `REJECT_DUPLICATE`, `WorkflowRunTimeout` 4m30s; already-started is success.
- `cmd/worker`: `DetectWorkflow` registered; `activityDeps.Detector` (the same `build.Builder`), nil refused at startup.
- Raw hints (Task 7 ruling 2, carry-forward "Task 11 decides"): **the filter sits on the stored form.** In summary mode (`BUILD_LOGS` off) the worker drops raw hints before storing both the detect result and `buildInfo` (`DetectResult.WithoutRawHints`; `BuildImage` applies it too). A `detect_failed` with only raw hints stores "Railpack could not create a build plan for this app." Raw text therefore never reaches the database or the API outside development.
- Replay: `testdata/detect_history.json` recorded from a real Temporal dev server (`TestE2ERecordDetectHistory`, `RECORD_DETECT_HISTORY=1`), `TestDetectWorkflowReplay`; `TestE2EDetectWorkflow` runs it end to end. No existing workflow changed shape (BuildImage's change is activity-internal), so no `GetVersion`.
- `scripts/compare-api.sh`: Go-only fields `settings`, `builder`, `buildInfo`, `warnings` dropped in NORMALIZE (checked with jq on a sample).
- `.claude/CLAUDE.md` API Endpoints: create bodies, PATCH settings (units, null semantics, commands plain text / `$VAR`, pre-deploy `sh -c` without ENTRYPOINT, 10-minute limit, `restartMaxRetries` 0 = no restart, managed DBs ignore restart), detect POST/GET (codes, 5-minute poll window, summary-mode hint rule), env `PORT`, deployment fields.

## Deviations from the plan text

1. **`serviceType` for databases is still accepted** (`{serviceType: "redis"}`, today's `CreateServiceModal`). Only the four legacy build types are `service_type_retired`. The plan's "Legacy `{serviceType: "nodejs"|…}`" was read as the build types; the Task 0 note says only app creation breaks before Task 12.
2. **Derived names may be 1 character** (`y` per the plan's test) although an explicit `name` still needs 2–100 runes (`cleanName`).
3. **Timeouts**: the plan's "run timeout 3 min" cannot hold `clone + RailpackPrepareTimeout`; per the Task 4 carry-forward the detect clone and prepare are capped inside `DetectRepo` and the run timeout is derived (4m30s) and pinned under the 5-min stale window. Config is unchanged.
4. **Detect activity returns failures as data**, not errors, for the non-retryable classes; the workflow only maps Temporal errors (after retries / timeout / cancel).
5. **Failed result shape** `{code, hints}` (`store.DetectFailure`), GET answers `{id, status: "failed", code, hints}`.
6. Detect for a `docker` service uses `builder=dockerfile` like its build (`detectInput`); other legacy types detect as `app` (Task 13 preview).
7. `PATCH` on a managed service: 400 `settings_not_supported` (not in the plan; conservative).

## Needs CTO

- **Raw-hint filter location**: chosen stored form (worker, by `BUILD_LOGS`), not the API read path. Residual: a dev-mode (`BUILD_LOGS=true`) worker behind a production API would store raw hints that the API serves (same residual as ruling 3). An API-side filter would need hint origins persisted.
- **UI poll window**: CTO-3 said "poll every 2 s up to 3 min"; the server can now take up to 4m30s and answers `detect_timeout` after 5 min. Task 12's DetectCard should poll up to 5 min (CLAUDE.md says so).
- **Rate limit counts idempotent POSTs** (a second POST that returns the existing run still spends a token).

## Tests

See the report for exact commands. New: `internal/api/settings_test.go`, `internal/api/detect_test.go`, `internal/workflows/detect_test.go`, `internal/workflows/e2e_detect_test.go`, `internal/worker/build/detectrepo_test.go`, store `TestGetDetectRun`, `TestGetServiceForUpdateLocksTheRow`, starter `TestStarterStartsDetectWorkflow`, `TestDetectWorkflowReplay`.

## Real check (throwaway stack)

Scratch `t11real.sh`: compose project `t11dt` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev), loopback ports 49xxx, tmpfs data, scratch `.env` (`APP_ENV=development`, `BUILDER_NAME=t11dtbuilder` never created, `LEGACY_VOLUME_ROOT=off`), `migrate up` on the throwaway Postgres only; API and worker binaries from the working tree under `env -i` with `~/bin/railpack` 0.46.2 on PATH. Fixture: `https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi.git`, with a variable `API_KEY=<sentinel>`.

- R1 create by repo → `app`, name `infra-pilot-fixture-fastapi`, branch `main`, default settings; `serviceType: nodejs` → `service_type_retired`.
- R2 detect → 202 queued, a second POST returned the same id; `done` in ~2 s: `railpack`, providers `["python"]`, `python 3.13.18`, start `uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}`, `hints/ignored/warnings: []`, origins `default`; one `detect.requested` row `{"detectRunId": …}`; the work dir was gone afterwards.
- R3 PATCH `healthcheckTimeout: 900` → `invalid_settings` "healthcheckTimeout must be between 1 and 600 seconds"; PATCH `rootDirectory: nope` + `startCommand` → detect `failed` `invalid_root_directory` "Root Directory it does not exist, is not a directory or is outside the repository. Fix it in Settings."; PATCH `rootDirectory: null` → detect `done`, start command = the dashboard's, origin `dashboard`.
- R4 missing GitHub repo → `repo_unreachable` (not found sentence); `localtest.me` (resolves to 127.0.0.1) → `repo_unreachable` (merged host sentence).
- R5 another user: GET/POST detect and PATCH settings → 404; rate limit 429 after the bucket ran out.
- R6 worker log has `detectRunId`; the sentinel and the Postgres password appear in neither log; 0 `nondetermin|panic`; all five `detect-*` workflows `COMPLETED`.
- Cleanup: trap removed the processes, the compose project with volumes, any `cp-proj-t11*` network and the temp dir; container list before/after identical except a testcontainers `reaper_*` (own test runs); volume count unchanged; `cp_*`, `cp-builder`, dev DB/Redis untouched; no prune.

Observation for Product: the invalid-root sentence ("Root Directory it does not exist, …") comes from Task 7's `failureLines`; it reads oddly with that reason.

## Fix round 1 (2026-12-31)

Reviews: `task-11-{product,security,staff,verifier}.md`. One commit `fix(go): Plan 4 Task 11 fix round 1 (…)` (SHA in the report).

- **PROD-1** (orchestrator decision): `PATCH /services/:id/settings` takes `repoUrl` and `branch` (`takeSource` in `settings.go`): repo services only; `null` refused; `repoUrl` through `ValidRepoURL` + `LiteralHostForbidden` → `invalid_settings` field `repoUrl` "repoUrl must be a public https:// repository URL"; `branch` through `ValidBranch` → field `branch` "branch is not a valid branch name". Chosen for types: managed databases keep `settings_not_supported` for the whole PATCH; an `image` service answers `invalid_settings` "<field> applies only to services built from a repository". Written in the same locked transaction (`store.UpdateServiceSource`); the response masks credentials (`publicService`). Tests: `TestPatchSettingsSource`, `TestUpdateServiceSource`.
- **PROD-2**: git "Remote branch … not found" / "couldn't find remote ref" → `ReasonBranchNotFound` → non-retryable `repo_unreachable`; tenant sentence "Branch not found in the repository. Check the branch name in Settings. [repo_unreachable]" (detect hint without the tag); the branch is never echoed. Rows in `TestCloneRepoUnreachable`, the summary-mode `failureLines` table and `TestDetectActivityFailureCodes`. Backlog: default branch from the remote.
- **PROD-4**: `InvalidRootError` reason "does not exist, is not a directory or is outside the repository" → "Root Directory does not exist, … Fix it in Settings." (tests updated, new row).
- **STAFF-1**: `StartDetectRun(ctx, id, maxAge)` finishes a run older than `maxAge` as `failed` + `store.DetectTimeoutResult` in the same statement and returns false; the workflow passes `detectStartMaxAge` = `DetectRunStale` − Detect ScheduleToClose − FinishDetect budget (1m15s). `FinishDetectRun` stores `detect_timeout` for a run older than `DetectRunStale` (the API already answered it so). Tests: `TestDetectRunStaleRules`, `TestDetectWorkflowRefusesTooOldRunsAndCountsOutcomes`, the timeout-chain test.
- **STAFF-2**: `FinishDetect` always runs on a disconnected context (covers a cancel during Detect or FinishDetect). Documented in code and CLAUDE.md: a cancel/failure during `StartDetect` or a `FinishDetect` that fails after its retries falls back to the API's 5-min `detect_timeout`. Replay of the recorded happy history still passes (no command change).
- **STAFF-3**: `testdata/detect_history_failed.json` (error path: Detect fails non-retryably → FinishDetect `detect_unavailable`), recorded with `RECORD_DETECT_FAILED_HISTORY=1 E2E_PROJECT=t11fre2e E2E_TEMPORAL_PORT=49734 scripts/e2e-temporal.sh` (e2e PASS, container removed; `detect_history.json` not re-recorded). `TestDetectWorkflowReplay` replays both; `TestE2EDetectWorkflowErrorPath`.
- **STAFF-4**: the idempotent POST answers the existing run's real status (`queued`/`running`).
- **STAFF-5**: staleness is computed in SQL (`DetectRun.Stale`, database clock) and the GET uses it.
- **STAFF-6**: `cp_detect_runs_total{outcome}` (done or the failure code, bounded label set) counted in `FinishDetect`.
- **STAFF-7**: CLAUDE.md overview (Temporal runs detect previews), a "Detect preview flow" section (workflow ID, queue, timeouts, caps, the prepare-cap caveat from deviation 3, sweep, metric), wrong JSON type documented, POST status.
- **SEC-1**: `WithoutRawHints` also drops `versions` entries whose name or value fails `plainVersionRe` (detect and buildInfo share it).
- **SEC-2**: `sweepDetectDirs` at worker startup (before tasks) removes `BUILD_WORKDIR/detect-*` (direct entries only; a symlink is removed, not followed; assumes one worker per `BUILD_WORKDIR`). `TestSweepDetectDirs`.
- **SEC-3/STAFF-8, SEC-4, SEC-5, PROD-3/PROD-5**: carry-forwards (plan Task 12/13 notes, backlog "Plan 4 Task 11"), uncommitted.
- **For decisions.md (orchestrator):** CTO-3's UI poll window is amended from "up to 3 min" to "until terminal, up to 5m15s" (the server guarantees a terminal answer at `DetectRunStale` = 5 min); recorded in the plan's Task 12 carry-forward and CLAUDE.md.
- Not changed: a metric for a late finish counts the activity's status, while the store keeps `detect_timeout` (rare; noted).

## Fix round 2 (2026-12-31)

Review: `task-11-round2.md` (approved with notes). One commit `fix(go): Plan 4 Task 11 fix round 2 (R2-1, R2-3, R2-4)` (SHA in the report).

- **R2-1**: a successful `PATCH /services/:id/settings` deletes the service's queued/running `DetectRun` in the same transaction (`store.DeleteUnfinishedDetectRuns`); the workflow treats the missing row as superseded and the UI's poll 404 text covers the card. A refused PATCH deletes nothing; finished runs and other services' runs stay. Tests: `TestPatchSettingsSupersedesUnfinishedDetect`, `TestDeleteUnfinishedDetectRuns`.
- **R2-3**: `existingRunStatus`: a run deleted between `CreateDetectRun` and the status read answers `queued` (the poll's 404 follows), never a 404 for a live service. Test: `TestExistingRunStatus`.
- **R2-4**: `.claude/CLAUDE.md` (`BUILD_WORKDIR` entry and the detect flow) and `runbook/prod-compose.md` (worker row) say one worker per `BUILD_WORKDIR` because the startup sweep removes `detect-*` dirs.
- **R2-2, R2-5**: backlog (uncommitted).
