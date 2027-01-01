# Plan 4 Task 1: Verifier report

Commit `9dfdc1a` (squashed into `abe3b03`) (`feat(go): service settings, new service types and build info columns (00005)`), branch `go-migration`. Verified 2026-12-29.

```
RESULT: PASS
```

Tree at start: `git status --short` showed only the known untracked files (plus the Product and Security review files written by other reviewers in this round).

## Suite

Run from `control-plane-go/` in the background with a log, one package at a time (no combined `./...` race run, per the dispatch).

```
go build ./...                      → BUILD_OK
go vet ./...                        → VET_OK
golangci-lint run                   → 0 issues.  (LINT_EXIT=0)
go test -race -count=1 -v <pkg>:
  ./internal/db/         EXIT 0  ok  infrapilot/internal/db         9.077s   PASS=45  FAIL=0 SKIP=0
  ./internal/store/      EXIT 0  ok  infrapilot/internal/store      9.272s   PASS=81  FAIL=0 SKIP=0
  ./internal/workflows/  EXIT 0  ok  infrapilot/internal/workflows  6.401s   PASS=115 FAIL=0 SKIP=9
  ./internal/api/        EXIT 0  ok  infrapilot/internal/api        55.093s  PASS=186 FAIL=0 SKIP=0
  ./cmd/api/             EXIT 0  ok  infrapilot/cmd/api             15.400s  PASS=10  FAIL=0 SKIP=0
  ./cmd/migrate/         EXIT 0  ok  infrapilot/cmd/migrate         4.921s   PASS=62  FAIL=0 SKIP=0
  ./cmd/worker/          EXIT 0  ok  infrapilot/cmd/worker          1.654s   PASS=13  FAIL=0 SKIP=0
```

The 9 workflow skips are the real-Temporal e2e tests (`e2e: TEMPORAL_E2E_ADDR is not set`), as before.

The new tests ran and passed:
```
--- PASS: TestMigration00005Railway (0.11s)
--- PASS: TestServiceSettingsDefaultsAndJSON / TestServiceSettingsRoundTrip / TestServiceSettingsCheckConstraints
--- PASS: TestEnumValuesAfterMigrate
--- PASS: TestMarkBuiltStoresBuildInfo / TestAddDeploymentWarning / TestMarkBuiltAndMarkDeployedReportMissingRows
--- PASS: TestDetectRunRoundTrip / TestPendingDetectRunMaxAge / TestCreateDetectRunDeletesOlderFinishedRuns
          TestCreateDetectRunNeedsLiveService / TestDetectRunCascadesOnServiceDelete / TestGetDetectRunForOwnerChecksOwnerAndService
--- PASS: TestDeleteManagedServiceRequiresExplicitPurgeChoice / TestDeleteServiceRejectsInvalidPurgeData   (api)
--- PASS: TestDeployPostgresMySQLFailsImageMissingUntilManagedEntry
          TestRunContainerPostgresMySQLWithoutManagedEntryFailImageMissing
          TestMarkBuiltAndMarkDeployedMissingRowAreNonRetryable                                           (workflows)
```

## Feature (real use on a throwaway copy of the dev DB)

### Copy the dev DB
```
docker exec cp_postgres pg_dump -U cp -Fc control_plane > <scratch>/dev.dump      → 31127 bytes
docker run -d --name vfy-p4t1-pg ... -p 127.0.0.1:39304:5432 postgres:16           (dev runs postgres:16, PG 16.13)
docker exec -i vfy-p4t1-pg pg_restore -U cp -d control_plane --no-owner < dev.dump → restore_exit=0
goose max version 4; Service 14 rows (react 2, mongodb 2, docker 4, redis 6); Deployment 38 rows
```

### Migrate up and status
```
DATABASE_URL=<throwaway> go run ./cmd/migrate status
  00004 00004_refresh_family.sql applied 2026-10-13T10:33:27Z
  00005 00005_railway.sql pending
DATABASE_URL=<throwaway> go run ./cmd/migrate up      → up_exit=0
DATABASE_URL=<throwaway> go run ./cmd/migrate status
  00005 00005_railway.sql applied 2026-12-29T16:28:23Z
```

### Existing rows got the defaults
```
 builder | restartPolicy | restartMaxRetries | count | rd | tp | img
 auto    | on_failure    |                10 |    14 |  0 |  0 |   0
 (Service: all 14 rows; rootDirectory/targetPort/image all NULL)

 count | b | bi | empty_warn
    38 | 0 |  0 |         38
 (Deployment: builder NULL, buildInfo NULL, warnings = '[]' on all 38)

enum_range("ServiceType") → {docker,nodejs,mongodb,redis,nextjs,react,app,image,postgres,mysql}
\d "DetectRun" → id/serviceId/status DEFAULT 'queued'/result jsonb/createdAt DEFAULT CURRENT_TIMESTAMP/updatedAt,
  PK, index DetectRun_serviceId_createdAt_idx (serviceId, createdAt),
  CHECK status IN (queued,running,done,failed), FK → Service(id) ON UPDATE CASCADE ON DELETE CASCADE
```

### Existing rows intact
md5 over every original column, ordered by id, throwaway (after 00005) vs. the live dev DB:
```
Deployment  throwaway: 8ea5f8982b807ece3b3718479146e2b8   dev: 8ea5f8982b807ece3b3718479146e2b8
Service     throwaway: 05f50e848b50c812f659a850786beaa4   dev: 05f50e848b50c812f659a850786beaa4
```
(The Deployment hash also equals the whole-row hash taken before `up`.)

### Down once, then up again
`cmd/migrate` has no `down` command (`migrate: unknown command "down" (want up|status|baseline|encrypt-env)`), so a throwaway helper in the scratch dir (a separate Go module with `replace infrapilot => control-plane-go`) ran `goose.NewProvider(DialectPostgres, db, migrations.FS).Down(ctx)`:
```
DOWN OK: OK    down 00005_railway.sql (4.67ms)
status → 00005 00005_railway.sql pending
new columns left (Service/Deployment builder, warnings, buildInfo, restartPolicy, image) → 1  (the pre-existing Deployment."image")
to_regclass('"DetectRun"') → <no DetectRun>;  Service 14, Deployment 38 rows still there
go run ./cmd/migrate up → status: 00005 00005_railway.sql applied 2026-12-29T16:29:14Z
information_schema.columns (93 rows: table, column, type, default, nullable) after first up vs after down+up → SCHEMA_IDENTICAL_AFTER_DOWN_UP
defaults again: auto|on_failure|10|14 ; Deployment warnings='[]' 38 of 38
```

### Go API against the throwaway DB
Built `./cmd/api`, started with the dev `.env` via godotenv (`APP_ENV=development`), overriding `DATABASE_URL`, `API_PORT=18081`, `API_METRICS_ADDR=127.0.0.1:19091`. Values were not printed. `readyz` → `{"ok":true}`. Logged in with `POST /dev/login` (the dev user owns the copied projects).

`GET /services?projectId=…` (5 existing services, every one has `settings`):
```
cmuy2a7v900013u3nbqos1e6s redis settings={"rootDirectory": null, "builder": "auto", "dockerfilePath": null, "buildCommand": null, "startCommand": null, "preDeployCommand": null, "healthcheckPath": null, "healthcheckTimeout": null, "restartPolicy": "on_failure", "restartMaxRetries": 10, "targetPort": null, "image": null}
cmv33hhkg0008pu3n3tprzv2b docker settings={... same defaults ...}
cmo1ujuuq00085j3nile889vw docker settings={... same defaults ...}
cmo1ufdhf00055j3niknps8ux mongodb settings={... same defaults ...}
cmo1u9y3p00025j3niwwdamo2 redis settings={... same defaults ...}
```

`GET /deployments?serviceId=…`:
```
cmv33hhlh0009pu3ny4psfptm failed   builder=null buildInfo=null warnings=[]
cmo1ujuw300095j3na6uzdytl deployed builder=null buildInfo=null warnings=[]
cmo1ufdht00065j3necujkq4f deployed builder=null buildInfo=null warnings=[]
cmo1u9y4800035j3nmlc1fwdv deployed builder=null buildInfo=null warnings=[]
cmv2gixl900008h3nffu26dhh deployed builder=null buildInfo=null warnings=[]
```

`DELETE /services/:id`:
```
existing redis   cmo1u9y3p00025j3niwwdamo2, no purgeData  → 400 {"error":"purge_choice_required"}
existing mongodb cmo1ufdhf00055j3niknps8ux, no purgeData  → 400 {"error":"purge_choice_required"}
redis, no Authorization header                            → 401 {"error":"unauthorized"}
(both refused rows still have deletedAt NULL afterwards)

new postgres / mysql / redis services (POST /services → 200, each with default settings):
  no purgeData            → 400 {"error":"purge_choice_required"}   (all three)
  purgeData=maybe         → 400 {"error":"invalid_purge_data"}      (all three)
  purgeData=false (owner) → 202 {"deleted":true}                    (all three)
second postgres, foreign owner (registered user vfy-p4t1-other@example.test):
  no purgeData            → 404 {"error":"service_not_found"}
  purgeData=true          → 404 {"error":"service_not_found"}
  owner, no purgeData     → 400 {"error":"purge_choice_required"}
  owner, purgeData=true   → 202 {"deleted":true}
OutboxEvent: 4 × teardown.requested pending, purgeData false,false,false,true
```
The API log has no `level=ERROR` or panic lines.

## Regression
```
curl -s localhost:8080/readyz → {"ok":true}                       (before and after)            pass
dev DB goose max(version_id) → 4                                  (before and after)            pass
dev DB Service."builder" column count → 0  (00005 not applied to the dev DB)                    pass
cp_nginx, cp_postgres, cp_clickhouse, cp_registry, cp_redis, cp_temporal → Up 6 days             pass
```
The throwaway API read the dev `.env`, so it used the dev Redis and ClickHouse for `readyz` and ClickHouse `Init`. No stream tickets were issued and no logs were written.

## Cleanup
Stopped the API on 18081 (`api shutting down`). Ran `docker rm -f vfy-p4t1-pg`, then removed its anonymous volume (`ee72d029…`, created 16:28:09Z, the only dangling volume from this run). `docker ps -a --filter name=vfy-p4t1` is empty. Deleted the scratch dump, the API binary, the tokens and the down helper.

## Failures
None.

## Notes (not failures)
- NOTE-1: The plan says the new columns reach "every list, owner and canvas query". `GET /services` (owner/list) includes `settings`, but `GET /projects/:id/canvas` does not, because `ListCanvasServices` uses its own `CanvasService` projection (id, name, serviceType, position, deploymentCount) and does not use `serviceCols`. This commit leaves that projection unchanged. Staff or CTO should decide whether the canvas needs `settings` (for example for Task 12 UI) or whether `GET /services` is enough.
- NOTE-2: `cmd/migrate` has no `down` subcommand, so the down/up check here used goose's provider directly. The `TestMigration00005Railway` integration test covers the same path with `MigrateDownTo`.
