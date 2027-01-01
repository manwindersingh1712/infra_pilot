# Plan 4 Task 11 — Staff review (commit 4b05618 (squashed into 8e5d8d4))

Scope: `4b05618` (squashed into `8e5d8d4`) "create services from a repo, edit settings and preview detection", against the plan's Task 11 text and its carry-forwards, the Engineer record `review/plan4/task-11.md` (deviations 1–7, Needs CTO) and CTO-3 (decisions.md).

## Checks run

- `go build ./... && go vet ./... && golangci-lint run` (control-plane-go): clean, `0 issues`.
- `go test -p 2 -count=1 ./internal/workflows/ ./internal/worker/build/ ./internal/api/ ./internal/store/ ./internal/svcconfig/ ./cmd/worker/`: all `ok` (testcontainers integration tests ran and did not skip; I checked `TestDetectWorkflowCancelRecordsTimeout`, `TestDetectWorkflowReplay`, `TestStarterStartsDetectWorkflow` and `TestGetServiceForUpdateLocksTheRow` with `-v`). No race runs, no e2e (real Temporal) runs, dev stack not touched. Logs: scratchpad `t11staff-lint.log`, `t11staff-tests.log`.

## Summary

The design follows CTO-3. The API holds no Temporal client. POST is get-or-create in one transaction, and the outbox event is written only on create (STAFF-6). Ownership is checked before any store call (SEC-3). PATCH reads, merges, normalizes, validates and writes under `SELECT … FOR UPDATE`, with a real two-writer test (STAFF-4). The detect workflow input is the run ID only. Failures the same source would repeat come back as data. The timeout chain is pinned by a test. Only `internal/store` touches tables, and only `runtime` shells out (DetectRepo goes through `b.clone`/`gitStep`, the Task 6a guard). DeployWorkflow's code and payload types are unchanged: the summary-mode raw-hint drop in `BuildImage` only changes the contents of an activity result that is already recorded, so replay is unaffected (the deploy replay tests pass). No critical or high findings.

## Findings

[STAFF-1] severity: medium
where: internal/store/detectruns.go `StartDetectRun`; internal/workflows/detect.go:113; outbox publisher backoff
problem: The worker does not use the same stale rule as the API. `StartDetectRun` moves any `queued`/`running` run to `running`, however old it is. The outbox retries a failed start for up to 10 attempts with backoff of up to 60 s each, and when the worker comes back after an outage it starts every pending event. So a run that the API has already answered as `failed`/`detect_timeout` (older than `DetectRunStale`) can still be cloned and prepared and then written as `done`/`failed`. The GET answer then changes from `failed`/`detect_timeout` to `done`, and the worker does a full clone plus `railpack prepare` for a preview nobody is polling. `TestDetectTimeoutsFitTheStaleWindow` allows 30 s for outbox lag (4m30 + 15 s ≤ 5 min, measured from `createdAt`), but nothing enforces that.
evidence: `UPDATE "DetectRun" SET "status"='running' … WHERE "id"=$1 AND "status" IN ('queued','running')` has no age condition. The publisher's `BackoffSeconds` reaches 60 s, and `MaxAttempts` is 10.
fix: In `StartDetectRun`, add `AND "createdAt" > now() - <DetectRunStale - DetectRunTimeout>` (or the stale window itself), and finish a too-old run as `failed`/`detect_timeout` in the same statement. StartDetect then returns false, and the API and worker agree on the outcome. Add a store test with an old `createdAt`.

[STAFF-2] severity: low
where: internal/workflows/detect.go:84-108
problem: A cancel or an activity failure outside the Detect step leaves the row unfinished until the 5-minute fallback. A cancel during `StartDetect` or during `FinishDetect` (on the normal `short` ctx) returns without recording anything. A `StartDetect`/`FinishDetect` failure after its 4 attempts (Postgres blip) fails the workflow with the row `queued`/`running`. The UI then polls for the full 5 min. The disconnected-context path only covers a cancel that arrives while `Detect` runs.
fix: Optional. Wrap the tail so that any error after `StartDetect` returned true still attempts `FinishDetect(detect_unavailable|detect_timeout)` on a disconnected ctx. Today nothing in the product cancels `detect-*` workflows (teardown cancels only `deploy-*`), so this is about robustness, not a current path. Alternatively, record it as accepted in the code comment.

[STAFF-3] severity: low
where: internal/workflows/testdata/detect_history.json; replay_test.go `TestDetectWorkflowReplay`
problem: The recorded history covers only the happy path (StartDetect → Detect done → FinishDetect). The error branch (code mapping, the `ctx.Err()` checks, the disconnected-context FinishDetect) and the `!started` early return are not replay-guarded. A later edit there (adding an activity or a timer) would not fail replay.
fix: Record a second history in which Detect fails non-retryably (the e2e fake can return an error) and, optionally, a cancelled one. Replay both. Same file-naming rule as the existing ones.

[STAFF-4] severity: low
where: internal/api/detect.go:62
problem: The idempotent POST always answers `status: "queued"`, even when the returned run is already `running`. The response does not match the GET.
fix: Return the run's real status (`CreateDetectRun` can return it with the id), or document that POST's `status` is always `queued`. The UI ignores it either way.

[STAFF-5] severity: low
where: internal/api/detect.go:93, 110
problem: Staleness on GET uses the API host's `time.Now()` against the DB's `createdAt`, while `CreateDetectRun` judges staleness with DB `now()`. Under clock skew (an API and DB on different hosts) the GET can say `detect_timeout` while POST still returns the same "unfinished" run, or the other way round. On the single-VM prod compose the clocks match, so this does not show up in practice.
fix: Compute `stale` in SQL (`now() - "createdAt" > interval`) in `GetDetectRunForOwner` and pass it to `detectResponse`. Alternatively, note the single-clock assumption in a comment.

[STAFF-6] severity: low
where: internal/workflows/detect.go:94-108
problem: A detect that fails after retries, times out or is cancelled still completes the workflow successfully (FinishDetect returns nil). The Temporal UI shows COMPLETED for every failure, and no worker metric counts detect outcomes. The only signal is the Warn log line `detect failed … detectRunId`. That line is enough to debug, but there is no aggregate view.
fix: Optional: a `detect_runs_total{status,code}` counter in `FinishDetect`. Do not return an error just to make the workflow fail (that would only add retries and noise).

[STAFF-7] severity: low
where: .claude/CLAUDE.md "Project Overview" ("Temporal runs deployments and teardowns as workflows") and "Architecture"
problem: The docs never mention DetectWorkflow (ID `detect-<runId>`, queue `deployments`, run timeout 4m30s, started from `detect.requested`), although the API section describes the endpoints. Two smaller gaps in the API section: a JSON value of the wrong type is 400 `invalid_settings` with `field`, which is not documented, and the POST `status` is always `queued` (STAFF-4).
fix: Add one line to the overview and a short "Detect preview flow" paragraph next to the Deploy and Delete flows.

[STAFF-8] severity: low (backlog)
where: cmd/worker/main.go:211 (`worker.Options` without `MaxConcurrentActivityExecutionSize`)
problem: Detect activities share the `deployments` task queue and the worker's activity slots with deploys, and the SDK default allows about 1000 concurrent activities. Each user can start 6 detects per minute (one unfinished run per service, but any number of services), each a clone of up to 500 MiB plus `railpack prepare`. With open registration, previews can crowd out builds. Builds have the same exposure today, so detect adds load but no new class of problem.
fix: Add a backlog item: a concurrency cap for clone-heavy activities (a semaphore in the Builder, or a separate `detect` task queue with a small `MaxConcurrentActivityExecutionSize`). Security may want to weigh in.

## Deviations (record 1–7)

1. Database `serviceType` still accepted: agree. It keeps today's modal working until Task 12. Only the four build types are retired.
2. One-character derived names: acceptable, because the plan's own test asks for `y`. A later rename endpoint must not reject an existing derived name for being too short (note it for Task 12/13).
3. Derived timeouts (4m30s run, capped clone 60 s and prepare 2 min): agree. This is the Task 4 carry-forward's option. One caveat: a repo whose prepare needs more than 2 min but less than `RAILPACK_PREPARE_TIMEOUT_SECONDS` builds fine yet previews as `detect_timeout`/`detect_unavailable`. That is acceptable, but give it one line in the API docs. See STAFF-1 for the outbox-lag side.
4. Failures as data: agree. Non-retryable source errors never burn retries, and the code mapping matches the Task 4 STAFF-4 table, with a test for every row.
5. `{code, hints}` failed shape: agree. It is consistent with `DetectFailure`, and `hints` is never null.
6. A `docker` service detects with `builder=dockerfile`: agree. It matches what its build would do.
7. `settings_not_supported` for managed databases: agree (conservative). It is consistent with "managed databases ignore restart settings".

## Needs CTO (opinions)

- **Raw-hint filter on the stored form**: agree. Filtering at write time means the database never holds the raw text, and it needs no hint-origin column. The residual (a `BUILD_LOGS=true` worker writing to a production database) needs a misconfiguration that config already refuses (`BUILD_LOGS` only with `APP_ENV=development`). A side effect worth stating: rows written while a worker ran in full mode keep their raw hints if the database is later served by a production API.
- **UI poll window**: the UI should poll until a terminal status, and for at least 5 min plus a margin (for example 5m15s), because the server guarantees a terminal answer at `DetectRunStale` (5 min). CTO-3's "up to 3 min" should be amended for Task 12.
- **Rate limit counts idempotent POSTs**: fine as is. The UI should not re-POST while polling. Charging only on create would mean reading before taking the token, which adds complexity for no real gain.

## Tests

The tests prove the claims: create bodies and codes; PATCH validation table, merge, null and normalize, ownership, D4, and two concurrent writers (10 rounds); POST get-or-create with event count, refusals, per-user limit, and the GET states including stale `queued`/`running`; activity failure codes per row, summary vs full hints, workflow done/failed/unavailable/timeout/cancel/superseded; starter options and permanent payloads; timeout chain; DetectRepo guard, caps and scrubbing; replay. Gaps: STAFF-3 (replay of the error branch), STAFF-1 (no stale-start test). The plan's "buildInfo has no absolute paths" is not re-proven at the API layer (the test stores hand-written JSON). It relies on Task 5's scrubber tests, which is acceptable.

RESULT: CHANGES REQUESTED (0 critical, 0 high, 1 medium, 7 low). Only STAFF-1 blocks; it is a small store change plus a test. STAFF-2 to STAFF-8 can go to the backlog or be noted.
