# Plan 4 Task 11 — Verifier report (create by repo, settings, detect preview, build info)

Commit `4b05618` (squashed into `8e5d8d4`). Everything ran in detached worktrees in the session scratchpad: `v11suite` (suite, e2e, real-check binaries) and `v11mut` (mutations). The main tree (shared with other agents) was not used.

## 1. Suite

From `v11suite/control-plane-go/`, in the background, one package at a time (`go test -race -count=1 -p 2 ./<pkg>/`):

| Package | Result |
|---|---|
| `internal/store` | `ok infrapilot/internal/store 4.306s` |
| `internal/svcconfig` | `ok infrapilot/internal/svcconfig 1.394s` |
| `internal/worker/build` | `ok infrapilot/internal/worker/build 6.371s` |
| `internal/workflows` | `ok infrapilot/internal/workflows 9.844s` |
| `internal/api` | `ok infrapilot/internal/api 43.910s` |
| `cmd/worker` | `ok infrapilot/cmd/worker 1.666s` |
| `go vet ./...` | exit 0, no output |
| `go test -count=1 -run Replay -v ./internal/workflows/` | `--- PASS: TestDeployWorkflowReplay/deploy_history.json`, `/deploy_history_build_info.json`, `/deploy_history_port_discovery.json`, `/deploy_history_predeploy.json`, `--- PASS: TestDetectWorkflowReplay`; `ok infrapilot/internal/workflows 2.159s` |
| `E2E_PROJECT=v11e2e E2E_TEMPORAL_PORT=50233 scripts/e2e-temporal.sh` (no `--record`) | `TestE2EDetectWorkflow`, `TestE2ETeardownRealDocker`, `…RestartsAfterFailureOnly`, `…RunningStartIsSwallowed`, `TestE2EKillWorkerMidDeploy`, `TestE2ECancelDuringRunContainer`, `TestE2ECancelDuringSwitchRoute`, `TestE2ETwoDeploymentsOfOneServiceQueued`, `TestE2EStarterRejectDuplicate` PASS (`TestE2ERecordDetectHistory`, `TestE2ERecordDeployHistory` SKIP); `ok infrapilot/internal/workflows 75.462s`, `ok infrapilot/internal/worker/outbox 4.733s`, `e2e: PASS`, `v11e2e_temporal` removed, exit 0 |

**Suite: PASS.**

## 2. Mutation checks (worktree `v11mut`; each applied with a checked perl substitution and restored from a copy; `git status --short` empty afterwards)

Run per mutation: `go test -count=1 -p 1 ./<pkg>/` (whole package).

| # | Claim | Mutation | Result |
|---|---|---|---|
| M1a | ownership on GET detect run (handler) | `getDetect`: `ownedService` removed, `svc.ID` taken from the path | **survives** (`ok infrapilot/internal/api 10.354s`): the store query `GetDetectRunForOwner` still filters by owner (defense in depth), see OBS-1 |
| M1b | ownership on GET detect run (store) | `GetDetectRunForOwner`: `p."ownerUserId" = $3` → `$3::text IS NOT NULL` | caught: `--- FAIL: TestGetDetectRunForOwnerChecksOwnerAndService` (`detectruns_test.go:289: other user: err = <nil>, want ErrNotFound`, `:295: foreign run: <nil>`) |
| M1c | ownership on GET detect run (both layers removed) | M1a + M1b | caught: `--- FAIL: TestGetDetect` (`detect_test.go:200: foreign user: 200 {"code":"detect_failed","hints":[],"id":"…","status":"failed"}`) |
| M2 | `LiteralHostForbidden` on create | `services.go`: `\|\| gitsrc.LiteralHostForbidden(*body.RepoURL)` deleted | caught: `--- FAIL: TestCreateAndListServices` (`services_test.go:92: metadata host: status 200`, `loopback v4 host`, `loopback v6 host`, `decimal ip`, … 12 rows) and `--- FAIL: TestCreateServiceBodies` (`settings_test.go:81: literal ip: 200 {… "repoUrl":"https://10.0.0.1/x.git" …}`) |
| M3a | PATCH null clears (string fields) | `apply`: `*dst = nil` deleted in the string branch | caught: `--- FAIL: TestPatchSettingsMergesClearsAndNormalizes` (`settings_test.go:235: healthcheckPath = /healthz after null`, `dockerfilePath = docker/Dockerfile after null`, `preDeployCommand = npm run migrate after null`) |
| M3b | PATCH null clears (int fields) | same in the int branch | caught: same test (`targetPort = 8080 after null`, `healthcheckTimeout = 120 after null`, `restartMaxRetries 3`) |
| M4 | legacy `targetPort` refused (Product D4) | `has &&` → `false && has &&` | caught: `--- FAIL: TestPatchSettingsOwnershipAndTypes` (`settings_test.go:278: status 200, want 400; body {… "serviceType":"nodejs" … "targetPort":3000 …}`) |
| M5a | raw hints dropped from the stored detect result in summary mode | `detect.go`: `res = res.WithoutRawHints()` → `_ = …` | caught: `--- FAIL: TestDetectActivityDone` (`detect_test.go:123: full=false: hints [… warn: http://169.254.169.254 says SECRET]`) |
| M5b | raw hints dropped from `buildInfo` in summary mode | `activities.go`: `d = d.WithoutRawHints()` → `_ = …` | caught: `--- FAIL: TestBuildImageBuildInfoDropsRawHintsInSummaryMode` (`detect_test.go:363: full=false: info {… "hints":[…,"warn: http://169.254.169.254 says SECRET"] …}`) |
| M6 | detect rate limit | route `s.private(userLimited(s.detectLimit, s.startDetect))` → `s.private(s.startDetect)` | caught: `--- FAIL: TestStartDetectRateLimitPerUser` (`detect_test.go:111: status 202, want 429`) |

**Mutations: all six requested claims caught** (M1 caught at the store layer and with both layers removed; the handler-only removal is covered by the store's owner filter, OBS-1).

## 3. Real end-to-end (throwaway stack, HTTP only)

Setup (scratch `v11r/`): compose project `v11r` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev server, registry:2), loopback ports 50001–50432 (registry 50001, nginx 50081, Temporal 50234, API 50080, metrics 50090/50091, data plane 50200–50210), tmpfs data, scratch `.env` files (dev: `APP_ENV=development`; prod: `APP_ENV=production`, `CORS_ORIGINS=https://app.v11.invalid`; both `BUILDER_NAME=v11rbuilder` (new, created by the worker), `REGISTRY_HOST=localhost:50001`, `LEGACY_VOLUME_ROOT=off`, `HEALTH_TIMEOUT_SECONDS=90`), `migrate up` on the throwaway Postgres only. API, worker and migrate built from the `4b05618` (squashed into `8e5d8d4`) worktree, run under `env -i PATH=$HOME/bin:$PATH` (railpack 0.46.2). Every step below through `curl` against the API, like a client.

### R1 development mode (`config.buildLogs=true`) — PASS

| Step | Result |
|---|---|
| `POST /dev/login` → `POST /projects` | 200, token, project `cmyaoc02z…` |
| `POST /services {projectId, repoUrl: https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi}` | 200 `serviceType:"app"`, `name:"infra-pilot-fixture-fastapi"`, `branch:"main"`, default settings (`builder:"auto"`, `restartPolicy:"on_failure"`, `restartMaxRetries:10`) |
| `POST /services/:id/detect` twice | both 202 `{"id":"cmyaoc4h5…","status":"queued"}` (same id); one `OutboxEvent` `detect.requested` `{"detectRunId": "cmyaoc4h5…"}` → `published` |
| poll `GET /services/:id/detect/:runId` every 0.5 s | `0.046 s queued`, `0.584 s running`, `1.131 s running`, **`1.669 s done`**: `builder:"railpack"`, `providers:["python"]`, `versions:{"python":"3.13.18"}`, `startCommand:"uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}"`, `hints:[]`, `ignored:[]`, `warnings:[]`, `effective.origin` all `default` |
| `PATCH /settings` bad values | `{"healthcheckTimeout":900}` → 400 `{"error":"invalid_settings","field":"healthcheckTimeout","message":"healthcheckTimeout must be between 1 and 600 seconds"}`; `restartMaxRetries:101` → `"restartMaxRetries must be between 0 and 100"`; `restartPolicy:"sometimes"` → `"restartPolicy must be on_failure, always or never"`; unknown key → 400 `invalid_request` |
| `PATCH /settings {startCommand: "uvicorn main:app --host 0.0.0.0 --port $PORT", healthcheckPath: "/", restartPolicy: "always", healthcheckTimeout: 120}` then `{healthcheckTimeout: null}` | 200 each; the second returns `healthcheckTimeout:null` with the other three kept |
| `POST /services/:id/env` | `V11_SENTINEL=<sentinel>` → 200 (value `********`); `PORT=99999` → 400 `invalid_port_variable` |
| `POST /services/:id/deploy` (03:26:02) | `deployed` by 03:27:43 |
| `GET /deployments?serviceId=` | `builder:"railpack"`, `buildInfo` {`providers:["python"]`, `versions:{"python":"3.13.18"}`, `startCommand:"uvicorn main:app --host 0.0.0.0 --port $PORT"`, `hints:[]`, `effective.origin.startCommand/healthcheckPath/restartPolicy:"dashboard"`}, `warnings:[]`, `containerPort:8080`; no absolute path in the JSON |
| app via nginx `Host: <svc>.localhost` → `127.0.0.1:50081` | **HTTP 200** `{"ok":true}`; container `RestartPolicy=unless-stopped:0` (`always`), `Cmd=["uvicorn … --port $PORT"]`, `PORT=8080`, the variable present |

Ownership / validation over HTTP (second user from `POST /auth/register`): GET detect run, POST detect, PATCH settings of the owner's service → 404 `service_not_found`; create in the owner's project → 404; owner with a missing run id → 404 `detect_run_not_found`; no token → 401. Create: `https://127.0.0.1/x.git`, `https://169.254.169.254/x.git`, `https://localhost/x.git` → 400 `invalid_repo_url`; `serviceType:"nodejs"` (with or without repo) → 400 `service_type_retired`; `{projectId}` alone → `repo_url_required`; `image` and `database:"postgres"` → `service_type_not_available`; repo + database → `invalid_request`; `https://github.com/x/y.git` → `app` named `y`; `database:"redis"` → `redis`, whose PATCH → `settings_not_supported` and detect → `detect_not_applicable`.

Raw-hint baseline (dev): `POST /services {repoUrl: https://github.com/heroku/node-js-getting-started.git}` → detect `done` in ~2 s with `hints:["Procfile parsing has changed. See https://railpack.com/config/procfile#format"]` (a Railpack warn passed through = raw).

### R2 production-like mode — PASS

Worker and API restarted from the prod `.env`: both log `config.appEnv=production config.buildLogs=false`, worker `msg="build logs: summary mode"`, API `devLogin=false`, `addr=[::]:50080` (all interfaces, as documented); `POST /dev/login` → 404. New user via `POST /auth/register`, new project, same heroku repo:
- detect → `done` in ~2 s, `hints:[]`, `providers:["node"]`, `versions:{"node":"22.24.0"}`, `warnings:[]`. DB: `position('Procfile' in result::text)` = 13 for the dev run, **0** for the prod run.
- deploy → `deployed` in ~35 s, `buildInfo.hints:[]`, `builder:"railpack"`, `warnings:[]`; `position('Procfile' in "buildInfo")` = 0 for both deployments; app HTTP 200 via nginx.
- Rate limit over HTTP: 8 rapid POSTs by one user → 6 × 202, then `429 Too Many Requests`, `Retry-After: 10` ×2; another user's POST right after → 202 (per user).
- A new POST for the dev-era heroku service (its run `done`) created a fresh run and the old one was gone (`detect_run_not_found`); the new run, produced by the summary-mode worker, has `hints:[]`.

Other checks: Postgres password, encryption key and sentinel: 0 hits in all five process logs; `nondetermin|panic`: 0; Temporal: 3 `DetectWorkflow` (+1 after) and 2 `DeployWorkflow` all `Completed`; `BUILD_WORKDIR` empty at the end (detect work dirs removed).

### Cleanup

Processes stopped; `cp-<deploymentId>` ×2, compose project `v11r` with volumes, `cp-proj-<projectId>` ×2, both `localhost:50001/…` images, builder `v11rbuilder` (its state volume went with it), scratch dir, both worktrees and scratch scripts removed. Docker snapshot before vs after: no `v11*`/`cmyao*`/`50001` object left; `cp_*` containers, `cp-builder`, dev DB/Redis untouched; differences only from other agents' objects that stopped meanwhile (`exciting_wu`, three testcontainers `reaper_*`, one volume). No prune. Disk 16 GiB free.

## Findings

- **OBS-1 (low, test note):** M1a survives because ownership on GET detect is enforced twice (handler `ownedService`, then `GetDetectRunForOwner` filtering by owner); removing either alone keeps 404 for a foreign user (M1b is caught by the store test, M1c by `TestGetDetect`). Not a gap in behaviour; a handler test cannot distinguish the layers.
- **OBS-2 (as recorded by the Engineer):** the raw-hint filter sits on the stored form, so a run or deployment stored by a development-mode worker keeps its raw hints if later served by a production API. Seen only as the baseline here; a later detect POST replaces the run.
- **OBS-3:** each detect POST (including an idempotent one returning the existing run) spends a rate-limit token (needs-CTO item 3 in the record): 6 × 202 then 429 even though all six returned the same run.

```
RESULT: PASS — suite PASS (6 packages -race, vet, 5 replays, isolated e2e incl. TestE2EDetectWorkflow); mutations: all 6 claims caught (M1 at store and both-layers level; handler-only removal masked by the store owner filter, OBS-1); real end-to-end PASS in development (detect 1.7 s, PATCH, variable, deploy, builder/buildInfo/warnings, HTTP 200 via nginx) and production-like mode (no raw hints in detect result or buildInfo, per-user 429).
```
