# Plan 4 Task 7 — Verifier report (live build logs)

Commits: `c35b455` (squashed into `46d7bad`) (A), `3bf0b49` (squashed into `46d7bad`) (B), `3df47e5` (squashed into `46d7bad`) (C), `ea29f25` (squashed into `46d7bad`) (D); records `5c83a33` (squashed into `46d7bad`), `886120e` (squashed into `46d7bad`). Branch `go-migration` at `886120e` (squashed into `46d7bad`). Everything ran in a detached worktree of `886120e` (squashed into `46d7bad`) in the session scratchpad (other agents share the main tree). Railpack `~/bin/railpack` is 0.46.2.

```
RESULT: PASS (suite, 6/6 mutations, real API+worker+Temporal run with live SSE build lines; one VER finding, VER-1, in the pre-existing hot-tier query path)
```

## 1. Suite

Run from the worktree's `control-plane-go/`, in the background, one package at a time (`go test -race -count=1 -p 2 ./<pkg>/`):

| Package | Result |
|---|---|
| `internal/runtime` | `ok infrapilot/internal/runtime 63.173s` |
| `internal/gitsrc` | `ok infrapilot/internal/gitsrc 1.486s` |
| `internal/worker/build` | `ok infrapilot/internal/worker/build 3.584s` |
| `internal/config` | `ok infrapilot/internal/config 1.322s` |
| `internal/testutil` | `ok infrapilot/internal/testutil 2.688s` |
| `internal/logs` | `ok infrapilot/internal/logs 12.832s` |
| `cmd/worker` | `ok infrapilot/cmd/worker 1.693s` |
| `internal/api` | `ok infrapilot/internal/api 41.053s` |
| `internal/workflows` | `ok infrapilot/internal/workflows 6.074s` |
| `go vet ./...` | exit 0, no output |
| `go test -count=1 -run Replay -v ./internal/workflows/` | `--- PASS: TestDeployWorkflowReplay`, `ok infrapilot/internal/workflows 1.716s` (exit 0) |
| `cp-ui`: `npm run lint` | exit 0, `✖ 5 problems (0 errors, 5 warnings)` (the pre-existing warnings, e.g. `ProjectCanvasPage.tsx 71:6 react-hooks/exhaustive-deps`) |
| `cp-ui`: `npm run build` | exit 0, `✓ built in 863ms` (only the usual chunk-size notice) |

**Suite: PASS.**

## 2. Mutation spot-checks (each reverted with `git checkout <file>`; worktree clean afterwards)

| # | Claim | Mutation | Caught by |
|---|---|---|---|
| M1 | every streamed line goes through the build scrubber | `logsink.go` `stepWriter.flush`: `w.sc.text(string(w.buf))` → `string(w.buf)` | `--- FAIL: TestBuildAndPushStreamsScrubbedBuildLog` (`missing "build: [clone] Cloning into '<repo>'..." in build: [clone] Cloning into '/var/folders/…/w/repo'...`, and the cache-key `id=0866b8…-npm-install` shows), `--- FAIL: TestStepWriterSplitsPrefixesScrubs` |
| M2 | `BUILD_LOGS=true` refused outside development | `config.go`: `if c.BuildLogs && appEnv != "development"` → `if false && …` | `--- FAIL: TestLoadErrors`: `build logs in production: expected an error`, `build logs with env unset: expected an error`, staging row misses the BUILD_LOGS text |
| M3a | NXDOMAIN → non-retryable `repo_unreachable` | `activities.go` `buildError`: `resolveErr.NotFound` → `false` | `--- FAIL: TestBuildImageDetectErrors/host_nxdomain`: `could not resolve the repository host (type: ResolveError, retryable: true)` |
| M3b | `NotFound` only for an authoritative NXDOMAIN | `hostguard.go`: `!de.IsTemporary` → `de.IsTemporary` | `--- FAIL: TestResolveRepoHostNotFound/{nxdomain,wrapped,temporary}` |
| M4 | worker log lines (resolver error, refused address) never reach the build log (SEC-R2-3) | `builder.go` `clone`: also write `re.Err` / the refused `addr` to `cloneOut` | `--- FAIL: TestRefusedHostWritesNoWorkerLogLines/{forbidden,lookup_failed,nxdomain}`: `build log got ["build: [clone] lookup failed: lookup  on 10.9.9.9:53: no such host"]` |
| M5 | `RunStream` uses `baseEnv` (Task 6 SEC-2) | `exec.go` `RunStream`: `append(baseEnv(os.Environ()), extra...)` → `append(os.Environ(), extra...)` | `--- FAIL: TestExecRunnerRunStreamUsesBaseEnv`: `child saw DATABASE_URL: …` |

**Mutations: PASS (6/6 caught).**

## 3. Real run (throwaway stack)

Script: scratch `e2e.sh` (t5rp pattern, from `review/plan4/task-5-verifier.md`): compose project `v7bl` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev server, registry:2) on loopback ports 41000–49091 (registry `127.0.0.1:45001`, API `127.0.0.1:48090`), tmpfs data, scratch `.env`, `migrate up` on the throwaway Postgres only, worker and API binaries built from the worktree and run under `env -i PATH=$HOME/bin:$PATH` with `APP_ENV=development` (no `BUILD_LOGS` set: the development default), builder `v7blbuilder` (new, so the first build is uncached). Everything through the API: `POST /dev/login`, `POST /projects`, `POST /services`, `POST /services/:id/env` (`PORT=3080`, `T7_SECRET=v7sentinel<16 hex>`), `POST /services/:id/deploy`. Only the service's `buildCommand` was set by SQL (no API for settings yet), to make a build step print the secret.

Worker startup: `msg="build logs on" source=build`, `config.buildLogs=true`.

### D1: `app`, fastapi fixture @ `4144aa6a…`, `buildCommand = echo leak:$T7_SECRET && echo done-build-step`

- Deploy response `{"deploymentId":"cmy9ninh7…","status":"queued"}`; stream ticket taken and the SSE stream opened at 10:15:06, before the build started.
- **Live over SSE** (curl `-N`, each line time-stamped on arrival): `event: history` (empty), then `[clone] Cloning into '<repo>'...` at 10:15:07, `[build] #0 building with "v7blbuilder" …` at 10:15:11, … `[build] #21 0.035 leak:[redacted]` at 10:16:18, `[push] …digest: sha256:449a7b…` before `deployed` at 10:16:36. 408 `build` events spread over the build (162 in 10:15, 246 in 10:16), then the container's `stderr` lines.
- **`GET /logs/deployments/<D1>?sources=build&limit=1000`** → 200, `meta.source=redis`, 412 entries; the same `[clone]`, `[build]`, `[push]` lines, `leak:[redacted]`. Without a token → `401`; `?sources=predeploy` → `400`.
- Status `deployed|railpack|http://<svc>.localhost:48080`; `curl -H "Host: <svc>.localhost" 127.0.0.1:48080/` → `{"ok":true} HTTP 200`.
- **ClickHouse after the 5-minute flush** (10:20): `container_logs` for D1: `build 408`, `stderr 4`, `stdout 1`; D2 `build 279` (a later flush would have copied the rest). The `leak:[redacted]` line is in ClickHouse.
- **Uncached build** (fresh builder, `CACHED` lines: 0): no cache mount ID shows in Railpack's `--progress plain` output at all, and no standalone 32-hex token (the `CacheKey` shape, `hex(HMAC)[:32]`) appears in any build log. `secrets-hash` 0 hits. A second uncached run, a Railpack **Node** build (`heroku/node-js-getting-started` @ `8225dc9a…`, `npm ci`, own fresh `v7blbuilder`, deployed, HTTP 200 through nginx): 351 live SSE `build` events, `CACHED` 0, no `type=cache,id=` line, no 32-hex token, `[hint] Procfile parsing has changed. See https://railpack.com/config/procfile#format`. So on real output the cache key never appears; masking it rests on the scrubber value (unit row, and M1 above shows the `…-npm-install` mount ID leaking when the line scrubber is removed).

### D2: same service, `buildCommand = echo fail:$T7_SECRET; exit 3` (real buildx failure)

`failed` after 6 attempts (10:16:39 → 10:22:10; the buildx error is retryable). Every attempt streams live and ends with an `[error]` line (6 in the SSE stream and the API):
```
[build] #16 0.031 fail:[redacted]
[build] #16 ERROR: process "sh -c echo fail:$T7_SECRET; exit 3" did not complete successfully: exit code: 3
[build] ERROR: failed to build: failed to solve: process "sh -c echo fail:$T7_SECRET; exit 3" did not complete successfully: exit code: 3
[error] docker buildx build: docker buildx: exit status 1: #0 building with "v7blbuilder" instance using docker-container driver  #1 resolve image config for … (the 2,000-byte stderr tail, one line)
```

### D3: `docker` service on the fastapi repo (no Dockerfile) → `detect_failed`

Temporal: `ActivityTaskFailed DetectFailed nonRetryable=true "No Dockerfile found at Dockerfile. Add one …"`, attempt 1. `GET ?sources=build`:
```
[clone] Cloning into '<repo>'...
[clone] From https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi
[clone]  * branch            4144aa6a… -> FETCH_HEAD
[clone] HEAD is now at 4144aa6 FastAPI fixture
[error] No Dockerfile found at Dockerfile. Add one to the repository, or change Dockerfile Path or the builder in Settings.
```
This is a real `BuildImage` `[error]` line for `detect_failed` written by the activity (STAFF-8 (2)). No public fixture with a `railway.json` `HEROKU` builder exists, so the missing-Dockerfile hint stood in for it; both go through the same `ErrDetectFailed` → one `[error]` line per hint path.

### D4: `app` with `https://nxdomain-v7verify.invalid/owner/repo`

`failed` 3 s after the deploy call. Temporal: `RepoUnreachable nonRetryable=true "repo_unreachable: repository host not found"`, one attempt. `GET ?sources=build` → exactly one line, `[error] repo_unreachable: repository host not found` (no resolver text, no DNS server address).

### Secret and path sweep

Sentinel `v7sentinel…` hits: 0 in every file: D1–D4 API responses (`sources=build` and unfiltered), both SSE captures, `XRANGE` of every `logs:stream:*` key in Redis, every ClickHouse row (`position(message, sentinel) > 0` → 0), the Temporal histories of D1–D4, the worker log and the API log. The work-dir path (`…/v7/run.*`) appears only in the operator-side worker/API logs (startup config, `routesDir`), never in Redis, ClickHouse, SSE or an API body. Postgres password and encryption key: 0 hits in both process logs.

### Production-like config

Worker binary with the same `.env` minus `APP_ENV`/`BUILD_LOGS`/`EXPOSE_MANAGED_PORTS`:
```
[APP_ENV=production BUILD_LOGS=true] exit=1 :: BUILD_LOGS=true is allowed only with APP_ENV=development until the host egress firewall exists (backlog FS-6)
[APP_ENV=staging BUILD_LOGS=true]    exit=1 :: same text (staging is also refused as an APP_ENV value)
[BUILD_LOGS=true APP_ENV=]           exit=1 :: same text
APP_ENV=production, BUILD_LOGS unset: starts, config.buildLogs=false, msg="build logs off" reason="BUILD_LOGS is false (development only until the host egress firewall exists, backlog FS-6)"
```

**Real run: PASS** (with VER-1 below).

## Findings

**[VER-1] `?sources=` is ignored on the Redis (hot) tier.** `GET /logs/deployments/<D1>?sources=build&limit=1000` returned `meta.source=redis` and 412 entries of sources `['build', 'stderr']`, the 4 container `stderr` lines included (`INFO:     Uvicorn running on http://0.0.0.0:3080 …`). Cause: `logs.Aggregator.Query` (`internal/logs/aggregator.go:63-70`) returns `a.Hot.Read(ctx, id, limit)` as is when Redis has lines; only `Clickhouse.Query` applies `q.Sources` (`clickhouse.go:129`). So for the first 10 minutes, which is when build logs are read, the filter does nothing (and `limit` counts lines of every source). Pre-existing code, not changed by Task 7, but Task 7 is where `build` becomes a filter value, and Task 12's build/deploy toggle will depend on it. No test covers `sources` on the hot path (`api/logs_test.go` checks parse + 200 only). Suggested: filter hot entries by source (and search) in the aggregator, with a test row; or record it as a Task 12 prerequisite.

## Observations (no VER finding)

- **OBS-1:** a deterministic build-step failure (D2, `exit 3`) retries: 6 attempts, ~5.5 min, and the build log holds the whole build 6 times plus 6 `[error]` lines (334 lines). Each `[error]` line is the 2,000-byte buildx stderr tail as one line (the record's needs-CTO item already asks Product about a short line). Classifying a BuildKit "process … did not complete successfully: exit code: N" as non-retryable would end it after one attempt.
- **OBS-2:** the SSE stream sends no `end` event when the deployment reaches a terminal state; it stays open until `MaxDuration`. Fine for the UI, but a client cannot tell "build finished" from the stream.
- **OBS-3 (test artefact):** the production-mode worker started for the gate check (no `BUILD_LOGS`) joined the throwaway stack, ran "resumed log streams" and re-read D1's container log from the start, so the still-open SSE capture got the 5 container lines a second time with new timestamps. Two workers on one stack is not a supported setup; noted only because a resume replays old container lines (pre-existing).
- Railpack's `prepare` printed nothing (`--hide-pretty-plan`), so no `[detect]` line appeared on the success paths, matching the Engineer's record.

## Cleanup

The first run's script hit the background time limit during the last gate step (the production-mode worker ignores `SIGALRM`), so its trap was cut short; the leftovers (`v7bl_clickhouse`, `v7bl_temporal`, `cp-proj-<id>`, `v7bl_default`, the pushed `localhost:45001/…` image, `v7blbuilder` and its state volume, the temp dir) were removed by hand. The second run's trap completed. Afterwards: no container, network, volume, image or builder matching `v7`, `45001` or the test IDs; no leftover `curl` or worker process. Dev-stack snapshot before vs after (container names and states, 71 volumes, 11 networks, image count, `docker buildx ls`): identical; `cp_*` containers and `cp-builder` untouched. The worktree and the scratch files (`v7/`) were deleted.
