# Plan 4 Task 1: Staff engineer review

Commit `9dfdc1a` (squashed into `abe3b03`) "feat(go): service settings, new service types and build info columns (00005)".
Reviewed against plan Task 1 (and its consumers: Tasks 2, 4, 5, 8, 10, 11, 13, P2-4, P2-7), the Global Constraints, the CTO rulings of 2026-12-29 (CTO-3 in particular) and `review/plan4/task-0.md`.

## Checks run (from `control-plane-go/`)

- `go build ./... && go vet ./... && golangci-lint run`: clean (`0 issues.`).
- `go test -race -count=1 -p 2 ./internal/db/ ./internal/store/`: `ok` (db 11.1 s, store 6.1 s). A `-v` re-run confirmed the new tests execute against Postgres and are not skipped: `TestMigration00005Railway`, `TestDetectRun*`, `TestPendingDetectRunMaxAge`, `TestCreateDetectRun*`, `TestServiceSettings*`, `TestEnumValuesAfterMigrate`, `TestMarkBuiltStoresBuildInfo`, `TestGetJobProvidersToleratesOddBuildInfo`, `TestGetJobReadsSettingsAndSourceImage`, `TestAddDeploymentWarning` all PASS.
- `go test -race -count=1 -p 2 ./internal/workflows/ ./internal/api/`: `ok` (workflows 6.1 s, api 46.5 s). This includes the replay test, so the new `Job` fields decode from the old histories.

## What matches the plan

- Migration columns, CHECK ranges, defaults and the Down are the plan's SQL verbatim. `DetectRun` follows CTO-3 (FK cascade, status CHECK, `result` jsonb, `("serviceId","createdAt")` index), with Prisma-style names (`DetectRun_pkey`, `DetectRun_serviceId_fkey`, `DetectRun_serviceId_createdAt_idx`), and `updatedAt` without a default like the other tables.
- **NO TRANSACTION + StatementBegin atomicity claim: verified.** goose v3.28 runs a no-tx file statement by statement through `database/sql` `ExecContext` with no arguments; pgx v5.11 `stdlib.Conn.ExecContext` → `Conn.Exec`, and `conn.go:524` forces `QueryExecModeSimpleProtocol` when there are no arguments. The whole StatementBegin block is therefore one simple-query message, which Postgres runs as one implicit transaction. A failed Up leaves the four `ADD VALUE IF NOT EXISTS` (idempotent) and nothing else, so a re-run succeeds. (Strictly, PG 16 lets `ADD VALUE` run inside a transaction as long as the new value isn't used in it, so the NO TRANSACTION isn't required. It's harmless and the comment is accurate about the general rule.)
- Existing rows get `builder='auto'`, `restartPolicy='on_failure'`, `restartMaxRetries=10`, `warnings='[]'` (PG 11+ fast defaults, no table rewrite; the CHECKs scan once under the block's lock). The test pins this, and also checks down → schema equals 00004 (columns, indexes, constraints) and down + up → identical to the first up.
- `CreateDetectRun` without a `tx` parameter is a justified deviation: `InTx` hands out a tx-bound `*Store` (`store.go:37`). This is the house pattern (`deployService` uses `tx.CreateDeployment` + `tx.CreateOutboxEvent`), and `TestDetectRunRoundTrip` exercises it inside `InTx`.
- The data-modifying CTE in `CreateDetectRun` runs even though nothing references it. It doesn't delete the row it inserts (that row is queued, and both sides share one snapshot), and a missing or soft-deleted service inserts nothing → `ErrNotFound`. `FinishDetectRun` is first-write-wins and tells "already finished" (nil) apart from "missing" (`ErrNotFound`). `StartDetectRun` is idempotent for a retried activity. These semantics fit Task 11's activities.
- `GetJob` providers: `jsonb_typeof(...)='array'` guard plus `ELSE '{}'`, `[]` (never nil) in Go, and the odd shapes (`{}`, `null`, a string, a top-level array, an object) are tested.
- `deleteService` uses `IsManaged`, and the API test covers Postgres/MySQL both without a choice (400) and with one (202).
- The Postgres/MySQL `image_not_built_yet` pin exists in both `activities_test.go` (real `RunContainer`, no container started) and `deploy_test.go`.
- Deployment JSON: `builder`/`buildInfo` are `null` and `warnings` is `[]` (tested at the store and API level). `AddDeploymentWarning` binds a `$2::text` → `to_jsonb`, so a quote or backslash can't splice into the JSON, and a test pins that.
- No SQL outside `store`, no shell-outs, comment density matches the existing code.

## Findings

[STAFF-1] severity: medium
where: internal/store/deployments.go:308,316-329 (interface for plan Task 8, `docs/superpowers/plans/2026-10-11-go-plan4-railway.md:369`)
problem: `Job.Providers` can't do what the plan says Task 8 needs it for. `DeployWorkflow` loads the job once, before the build (`deploy.go:104` `LoadJob`), then `BuildImage` → `MarkBuilt` writes `buildInfo`, and `RunContainer` receives that same pre-build `Job` (`deploy.go:215` `RunInput{Job: job}`, `activities.go:388` `job := in.Job`). So for every normal build-then-deploy run, `Job.Providers` is `[]`, and Task 8's rule "`NODE_ENV=production` only when `Job.Providers` include `node`" would silently drop `NODE_ENV` for every Railpack Node app. Providers are only non-empty when a workflow starts on an already-built deployment.
evidence: `deploy.go:175-186` sets only `job.Image = &image` after `MarkBuilt`; nothing re-reads the job. `TestMarkBuiltStoresBuildInfo` calls `GetJob` after `MarkBuilt`, which is not the order the workflow uses.
fix: Keep the `GetJob` join, since it's correct for a re-run. Amend the plan now so Task 5/8 don't build on the wrong assumption. Either Task 5's `BuildOutput` carries `Providers []string` and the workflow sets `job.Providers = out.Providers` next to `job.Image` (deterministic, because it comes from an activity result; this is a history change, so put it under Task 5's `GetVersion`), or `RunContainer` reads the providers from the store itself. Add a Task 8 workflow-level test: build → run with `providers:["node"]` → `NODE_ENV` set. Record the choice in `review/plan4/task-1.md`.

[STAFF-2] severity: low
where: internal/api/services.go:84-104 (via store/models.go:64 `ValidServiceType`)
problem: (Engineer's open question 1.) Widening `ValidServiceType` also widens `POST /services`: `app`, `image`, `postgres` and `mysql` are accepted from today, five tasks before Task 11 defines how they are created. Each one fails closed, but they leave half-usable services on the canvas. `postgres`/`mysql` deploy into `image_not_built_yet`. `image` has no way to set its image and fails with `repoUrl_required_for_build`. `app` silently takes the legacy Dockerfile path. The 400 text "repoUrl required for docker/nodejs/nextjs/react services" is also now wrong for `app`.
evidence: `createService` gates only on `store.ValidServiceType(typ)` and `NeedsRepo`. Tasks 5 and 10 have real dev-stack runs, which restart the API with this code.
fix: Yes, refuse them at create until Task 11. Keep the store helpers as they are, and in `createService` accept only the pre-Plan-4 set (`IsLegacyBuildType(typ) || typ == TypeMongoDB || typ == TypeRedis`), with an api test that the four new types get 400 `invalid_request`. Task 11 replaces the handler anyway.

[STAFF-3] severity: low
where: migrations/00005_railway.sql:47-59
problem: (Engineer's open question 3.) The Down only documents that rows of the new types "must be removed before Down". If they aren't, the 00004 binary sees `app` as neither managed nor a repo type, and `postgres`/`mysql` as non-managed (so it tries a build with no repo). Every service's settings and every deployment's `buildInfo`/`warnings` are dropped without a word. Nothing stops an operator from doing this by accident.
evidence: Down is a bare `DROP`. The migration test deletes its new-type rows before going down, so this path is never exercised.
fix: Put a guard at the top of the Down StatementBegin block (the block is atomic, see above): `DO $$ BEGIN IF EXISTS (SELECT 1 FROM "Service" WHERE "serviceType"::text IN ('app','image','postgres','mysql')) THEN RAISE EXCEPTION '00005 down: convert or delete app/image/postgres/mysql services first'; END IF; END $$;`. Add a test that Down fails with such a row and the schema stays at 5. Losing settings data on Down can stay, but say so in the comment.

[STAFF-4] severity: low
where: internal/store/models.go:94-114 (`ServiceSettings`); consumer: Task 2 `svcconfig.Merge` origins, Task 11 PATCH
problem: (The pointer vs NOT NULL question.) The three NOT NULL columns are typed inconsistently: `Builder *string` and `RestartMaxRetries *int`, but `RestartPolicy string`. All three are always set when read. The type follows the plan's interface list literally, but the inconsistency has a real consequence for Task 2: `Merge` records `"default"` only when neither the dashboard nor the repo set a field, and with these NOT NULL columns the dashboard always has a value. So builder, restart policy and retries will always show origin `"dashboard"`, even for a service nobody touched. Also, `UpdateServiceSettings` is a full replace, so Task 11's partial PATCH has to read-modify-write. Two concurrent PATCHes (two tabs) lose one update.
evidence: `TestServiceSettingsDefaultsAndJSON` pins `builder:"auto"`, `restartPolicy:"on_failure"`, `restartMaxRetries:10` on an untouched service.
fix: Pick one rule before Task 2 and write it down. Either (a) make the three columns nullable (NULL = default; the API shows the effective default with origin `"default"`), which is cleanest for Merge, or (b) keep NOT NULL, type all three the same way (`*string`/`*int`, or plain `string`/`int`), and have Task 2 label a value equal to the column default as `"default"`. For Task 11, do the PATCH read-modify-write in `InTx` with `SELECT ... FOR UPDATE` on the service row, or add a partial-update store call.

[STAFF-5] severity: low
where: internal/store/deployments.go:321-323
problem: The providers expression copes with a non-array, but not with a bad element inside one. `jsonb_array_elements_text` returns SQL NULL for a JSON `null` element, and pgx refuses to scan a NULL array element into `[]string`. So `{"providers":["node",null]}` makes `GetJob` fail, and with it `LoadJob` and every deploy of that deployment. Numbers and objects come through as their JSON text (`"1"`, `{"a":1}`). `buildInfo` is written only by our worker (Task 5), so the risk is low, but this function exists to be tolerant.
evidence: The test table covers `{}`, `null`, a string, `[]` and an object. It has no array containing a `null` or a non-string element.
fix: `ARRAY(SELECT e #>> '{}' FROM jsonb_array_elements(d."buildInfo"->'providers') e WHERE jsonb_typeof(e) = 'string')`. Add `{"providers":["node",null,1]}` → `["node"]` to `TestGetJobProvidersToleratesOddBuildInfo`.

[STAFF-6] severity: low
where: internal/store/detectruns.go:47-60 (`CreateDetectRun`), :63-71 (`PendingDetectRun`); consumer: Task 11 per CTO-3
problem: Two gaps against how Task 11 will use this.
(a) Unfinished runs are never cleaned up. A `queued` run whose outbox event died, or a `running` run whose workflow hit its 3-min run timeout (nothing calls `FinishDetectRun` then), stays unfinished forever. Once it's older than 3 min, `PendingDetectRun` stops returning it and the next POST inserts another, so stale rows pile up per service. CTO-3 says "the insert deletes the service's older runs", not only finished ones. If the worker recovers later, it may still run a stale queued run.
(b) The idempotency is check-then-insert under READ COMMITTED. Two concurrent POSTs both see no pending run and create two runs and two events.
evidence: `TestCreateDetectRunDeletesOlderFinishedRuns` asserts that the `open` run survives, which pins (a).
fix: (a) Have the CTE also delete unfinished runs older than the GET's 5-min `detect_timeout` horizon (`OR "createdAt" < now() - interval '5 minutes'`). `FinishDetectRun` already answers `ErrNotFound` for a deleted run, so the detect activity must treat that as "superseded, done" (note this for Task 11). Also note for Task 11 that a `running` row older than the workflow timeout should be reported like `queued` > 5 min (`detect_timeout`). (b) In Task 11, take `SELECT 1 FROM "Service" WHERE "id"=$1 FOR UPDATE` in the same `InTx` before `PendingDetectRun`, or add a partial unique index on `("serviceId") WHERE "status" IN ('queued','running')` with a conflict fallback. Either is acceptable. Record it for Task 11.

[STAFF-7] severity: low
where: internal/store/deployments.go:303-307 (`Job.Settings`), internal/workflows/activities.go:144-153 (`LoadJob`)
problem: `Job` is a workflow value (a `LoadJob` result, the `RunInput.Job` input), so every deploy's Temporal history now contains the service's commands: `startCommand`, `buildCommand`, `preDeployCommand`. They aren't in the Global Constraints' secret list, but users do paste credentials into commands (`DATABASE_URL=postgres://u:p@… node migrate.js`), and `LoadJob` already strips `RepoURL` for the same reason. Before Task 1, history held no user-written free text.
evidence: `LoadJob` nils only `RepoURL`.
fix: Not blocking for Task 1. Raise it with Security at Task 10/11 (mandatory there anyway). Either strip the command fields in `LoadJob` and have `PreDeploy`/`RunContainer` read them from the store (as `BuildImage` does for the repo URL), or accept the risk and have the Settings tab say "use variables for secrets".

[STAFF-8] severity: low
where: internal/workflows/deploy_test.go:187-191
problem: The new test was inserted between the existing doc comment "// Failure path 1: before SwitchRoute the new container is removed and the row marked failed." and its function `TestHealthFailureRemovesContainer`. That comment now heads the new Postgres/MySQL test, and the health-failure test has no doc comment. The workflow-level test also mocks `RunContainer` with its own copy of the `Managed`/`Image` rule, so it tests the workflow wiring, not the activity. That's fine, since `activities_test.go` covers the real activity.
evidence: `deploy_test.go:187` "Failure path 1 …" followed by `:188` "Plan 4 Task 1: a postgres/mysql deploy …".
fix: Move the "Failure path 1" line back above `TestHealthFailureRemovesContainer`.

## Engineer's open questions

1. **Should create refuse the new types until Task 11?** Yes (STAFF-2). It's a one-line gate in `createService` plus a test. The store helpers stay widened.
2. **`restartPolicy` default `on_failure` vs the actual `--restart unless-stopped` until Task 10.** Keep the column default as planned (Railway parity, and the plan already flags it for Product). Two notes:
   - From today until Task 10, the API reports `settings.restartPolicy: "on_failure"` for every service while containers run `unless-stopped`. No UI shows it before Task 12, so this is acceptable. Put it in the Task 1 record.
   - For Task 10/Product: when Task 10 ships, existing services switch to `on-failure:10` on their next deploy. Check in Task 10's real run that an `on-failure` container comes back after a Docker daemon restart or host reboot. Docker restarts `on-failure` containers only after a non-zero exit, and a graceful daemon stop can leave a clean exit. If it doesn't come back, either backfill existing rows with `always`, keeping today's behaviour (add the column with `DEFAULT 'always'`, then `ALTER COLUMN ... SET DEFAULT 'on_failure'` in the same block), or document the change. That choice belongs to Product/CTO, not this commit.
3. **Down with new-type rows.** Make Down refuse (STAFF-3) instead of relying on the comment.

## Verdict

No critical or high findings. The migration is correct, its atomicity claim holds, and the tests prove the behaviour, including failure paths: missing and soft-deleted services, CHECK bounds on both sides, double finish, an invalid final status, owner isolation, and cascade. STAFF-1 is an interface flaw that hurts Task 8 later rather than a defect in this commit. Fixing it is a plan amendment plus a test in Task 5/8, so it doesn't need a code change here. Fix STAFF-2, STAFF-3, STAFF-5 and STAFF-8 in a small follow-up commit before Task 2. Hand STAFF-4 to Task 2 and STAFF-6/STAFF-7 to Task 11 (with Security), and note each in `review/plan4/task-1.md`.

RESULT: APPROVE (0 critical, 0 high, 1 medium, 7 low). Condition: STAFF-1 is recorded as a plan amendment for Tasks 5/8 before Task 5 starts.
