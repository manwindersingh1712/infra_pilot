# Plan 4 Task 10 — Verifier report (HTTP health check, restart policy, pre-deploy command)

Commit `519eb9a` (squashed into `c1523ec`). Everything ran in detached worktrees in the session scratchpad: `v10suite` (`519eb9a` (squashed into `c1523ec`): suite, e2e, real-check "new" worker), `v10mut` (`519eb9a` (squashed into `c1523ec`): mutations), `v10old` (`92c9811` = `519eb9a^` (squashed into c1523ec): the pre-Task 10 "old" worker). Other agents share the main tree; it was not used.

## 1. Suite

From `v10suite/control-plane-go/`, in the background, one package at a time (`go test -race -count=1 -p 2 ./<pkg>/`):

| Package | Result |
|---|---|
| `internal/runtime` | `ok infrapilot/internal/runtime 76.717s` (incl. real-Docker integration tests) |
| `internal/workflows` | `ok infrapilot/internal/workflows 8.537s` |
| `internal/worker/build` | `ok infrapilot/internal/worker/build 6.587s` |
| `internal/api` | `ok infrapilot/internal/api 41.375s` |
| `internal/logs` | `ok infrapilot/internal/logs 13.414s` |
| `cmd/worker` | `ok infrapilot/cmd/worker 1.700s` |
| `go vet ./...` | exit 0, no output |
| `go test -count=1 -run Replay -v ./internal/workflows/` | `--- PASS: TestDeployWorkflowReplay/deploy_history.json`, `/deploy_history_build_info.json`, `/deploy_history_port_discovery.json`, `/deploy_history_predeploy.json`; `ok infrapilot/internal/workflows 1.927s` |
| `E2E_PROJECT=v10e2e E2E_TEMPORAL_PORT=48233 scripts/e2e-temporal.sh` (no `--record`) | `TestE2ETeardownRealDocker`, `…RestartsAfterFailureOnly`, `…RunningStartIsSwallowed`, `TestE2EKillWorkerMidDeploy`, `TestE2ECancelDuringRunContainer`, `TestE2ECancelDuringSwitchRoute`, `TestE2ETwoDeploymentsOfOneServiceQueued`, `TestE2EStarterRejectDuplicate` PASS (`TestE2ERecordDeployHistory` SKIP); `ok infrapilot/internal/workflows 27.291s`, `ok infrapilot/internal/worker/outbox 3.934s`, `e2e: PASS`, `v10e2e_temporal` removed (exit 0) |

**Suite: PASS.**

## 2. Mutation checks (worktree `v10mut`; each applied with a checked perl substitution, reverted from a copy; `git status --short` empty afterwards)

Run: `go test -count=1 ./internal/workflows/` (whole package) per mutation.

| # | Claim | Mutation | Result |
|---|---|---|---|
| M1 | pre-deploy has one attempt | `deploy.go` `preDeployOptions`: `MaximumAttempts: 1` → `3` | caught: `--- FAIL: TestActivityOptions` (`deploy_test.go:1007: predeploy = {… StartToCloseTimeout:15m0s HeartbeatTimeout:1m0s …}`), `--- FAIL: TestWorstCaseHelper` (`predeploy worst case = 45m3s`), `--- FAIL: TestDeployingStaleWindowExceedsDeployPhase` (`deploy-phase worst case 4h13m53s, stale window 4h0m0s`) |
| M2 | a pre-deploy failure stops the deploy before RunContainer | `deploy.go`: `return st, err` after `PreDeploy` → `_ = err` | caught: `--- FAIL: TestDeployPreDeployFailureKeepsTheOldDeployment` (`deploy_predeploy_test.go:93: err = <nil>`) |
| M3 | the restart policy reaches `docker run` | `activities.go` `RunContainer`: delete `spec.Restart = restartPolicy(job.Settings)` | caught: `--- FAIL: TestDeployRepoFileDeployKeysTakeEffect` (`restart ""`), `--- FAIL: TestRunContainerRestartPolicy` (`restart "", want "on-failure:10"` / `"no"` / `"unless-stopped"` / `"on-failure:4"`) |
| M4 | the discovery probe uses the health check path | `activities.go` `discoverRound`: `a.probe(ctx, in, p)` → `a.Docker.Probe(ctx, in.Network, in.Host, p)` (TCP) | **survived**: `ok infrapilot/internal/workflows 6.844s`. See VER-1 |
| M4x | (extra) the main probe uses the path | `waitForHealth`: `a.probe(ctx, in, in.Port)` → `a.Docker.Probe(…)` | caught: `TestDeployRepoFileDeployKeysTakeEffect` (`calls [… probe cp-…]`), `TestWaitHealthyHTTPPath` (`res {Port:8080 …} calls [probe cp-d1]`) |
| M5 | docker's error text never reaches the tenant `[error]` line (health) | `healthError`: `return msgHealthProbeBroken, …` → `return msg, …` | caught: `--- FAIL: TestWaitHealthyFailureLine` (`predeploy_test.go:359: log ["[error] health check failed: the probe of port 8080 did not succeed within 50ms: connection refused [health_check_failed]"]`) |
| M5b | (extra) same for pre-deploy | `PreDeploy` default branch: `"[error] "+msgPreDeployServer` → `"[error] "+err.Error()` | caught: `--- FAIL: TestPreDeployFailures` (`log […"[error] docker run: exit status 125: daemon"], want last "[error] The pre-deploy command could not be started on the server; …"`) |

**Mutations: 4 of the 5 requested caught; M4 survives (VER-1).**

## 3. Real check (throwaway stack)

Different from the Engineer's P1–P5: a **mixed-version rollout** across `GetVersion("predeploy")`, a **teardown** and a **direct workflow cancel** while a pre-deploy command runs, and a **worker SIGKILL** during a pre-deploy.

Setup (scratch `v10real.sh`, the Task 9 Verifier pattern): compose project `v10pd` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev server, registry:2), loopback ports 48001–48432 (registry 48001, nginx 48080, Temporal 48234), tmpfs data, scratch `.env` (`APP_ENV=development`, `BUILDER_NAME=v10pdbuilder` (never created), `REGISTRY_HOST=localhost:48001`, `HEALTH_TIMEOUT_SECONDS=40`, `LEGACY_VOLUME_ROOT=off`), `migrate up` on the throwaway Postgres only (no migration changed between the commits). Workers under `env -i`: **old** from `92c9811` (no `predeploy` change; it does record `port-discovery`), **new** from `519eb9a` (squashed into `c1523ec`). Fixture: busybox image (`httpd -f -p "$PORT"` serving `/health`, `/migrate.sh` printing `PORT`), built with `docker buildx --builder desktop-linux` (never `cp-builder`), pushed to the throwaway registry, local tag removed; `app` services seeded by SQL with `Deployment.image` set (no build).

### R1 mixed-version rollout (old → new), no non-determinism — PASS

Staging: throwaway nginx paused (X1's `SwitchRoute` retries); a blocker deployment of X2's service seeded `deploying` (X2's `ClaimDeploy` retries `ServiceBusy`). Old worker (pid 1168) started, both queued; when `temporal workflow describe` showed `X1 pending: SwitchRoute 2 / X2 pending: ClaimDeploy 2`, the old worker got SIGTERM, nginx was unpaused, the blocker set `failed`, and the new worker (pid 1352) started.

| | Settings | Who ran what (history identities) | Result |
|---|---|---|---|
| X1 | `preDeployCommand='echo X1-PREDEPLOY-MUST-NOT-RUN'`, `healthcheckPath='/missing'` | old: events 1–37 (`LoadJob`, `ClaimDeploy`, `EnsureNetwork`, `RunContainer`, marker 29 `Version "port-discovery"=1`, `WaitHealthy` (TCP), `SwitchRoute` scheduled); new: `SwitchRoute` (38) onwards, i.e. it **replayed a history that passed the `predeploy` GetVersion point with no marker** | `deployed`, port 8080, HTTP 200 via nginx. History: **no `predeploy` marker, no `PreDeploy` activity**, log stream has no `predeploy` line (the command never ran); `Restart=unless-stopped:0` (the old worker's `RunContainer`). `COMPLETED`, 0 `WORKFLOW_TASK_FAILED` |
| X2 | `preDeployCommand='sh /migrate.sh'`, `healthcheckPath='/health'` | old: `LoadJob`, `ClaimDeploy` scheduled (11); new: `ClaimDeploy` (12) on, then it **recorded the marker on a history the old worker began** (23 `Version "predeploy"=1`), `PreDeploy` (25–27), `RunContainer`, `port-discovery`=1, `WaitHealthy`… | `deployed`, port 8080, HTTP 200, `Restart=on-failure:10`. Log: `predeploy: [info] Running the pre-deploy command.`, `migrate: starting (PORT=8080)`, `migrate: done`, `[info] The pre-deploy command finished.` Docker events: `cp-pre-<X2>` create/start/die/destroy before `cp-<X2>` create. `COMPLETED`, 0 workflow task failures |

`grep -ciE 'nondetermin|panic'`: old worker log 0, new worker log 0.

### R2 teardown during a running pre-deploy (`echo T-pre-start; sleep 300; …`) — PASS (OBS-1)

`cp-pre-<T>` running; service soft-deleted + `teardown.requested` `{"serviceId":…,"purgeData":false}` at 23:16:14.
- History: `WORKFLOW_EXECUTION_CANCEL_REQUESTED` 17:46:15, `ACTIVITY_TASK_CANCEL_REQUESTED` 17:46:15, `ACTIVITY_TASK_CANCELED` **17:46:58**, then `MarkFailed`, `RemoveContainer`, `WORKFLOW_EXECUTION_CANCELED`.
- Docker events: `kill`/`die`/`destroy cp-pre-<T>` at 17:46:58; **no `cp-<T>` create ever**. `cp-pre-<T>` gone after 45 s; teardown workflow `COMPLETED` after 47 s.
- Deployment `failed`, no container, no route file. Log: `[info] Running the pre-deploy command.`, `T-pre-start`, nothing after (no `[error]` line on cancel, as designed).

### R2b direct `temporal workflow cancel` during a pre-deploy — PASS (OBS-1)

Same shape: cancel requested 17:47:07, `ACTIVITY_TASK_CANCELED` 17:47:50, `cp-pre-<C>` killed/destroyed 17:47:50 (gone after 44 s), no `cp-<C>` created, `failed`, `CANCELED`.

### R3 worker SIGKILL during a pre-deploy (`echo K-pre-start; sleep 300; echo K-pre-end`) — step fails in time; **an orphan remains** (VER-2)

`cp-pre-<K>` running; worker pid 1352 SIGKILLed at 23:18:02; a new worker started at 23:18:06.
- The `docker run` client survived the worker as an orphan process: `3782 docker run --rm --name cp-pre-<K> --network cp-proj-… --memory 512m --cpus 0.5 --pids-limit 256 --cap-drop ALL --cap-add CHOWN --cap-add SETUID --cap-add SETGID --security-opt no-new-privileges --label … --env-file /tmp/cp-env-870657332 --entrypoint sh localhost:48001/v10/fixture:1 -c echo K-pre-start; sleep 300; echo K-pre-end` (the command line is visible to `ps` on the host, as for every `docker run`).
- History: `PreDeploy` started 17:47:55, `ACTIVITY_TASK_TIMED_OUT activity Heartbeat timeout` **17:48:55** (one attempt, no retry), `MarkFailed`, `RemoveContainer` (of `cp-<K>`), `WORKFLOW_EXECUTION_FAILED activity error | activity Heartbeat timeout`. Deployment `failed` at +53 s after the kill.
- **What remained:** at the moment the deployment was `failed`, `cp-pre-<K>` was still `running Up 59 seconds`; it kept running the tenant's command until `sleep 300` ended and `--rm` removed it at **+296 s** (docker events `die`/`destroy` 17:52:56). No `cp-<K>` was ever created; no route. The orphan client exited then. The **env file `/tmp/cp-env-870657332` (mode 0600) was left on disk** (here only `PORT=…`; for a real service it holds the decrypted variables); I deleted it by hand.

### Other checks

- Worker logs (both): the commands (`MUST-NOT-RUN`, `migrate.sh`, `sleep 300`) 0 times; the Postgres password and encryption key 0 times.
- Leftover `cp-pre-*` containers at the end: 0 (R3's ended on its own).
- Cleanup (trap): workers, `docker events` watcher, `cp-*` containers by `cp.projectId`, compose project with volumes, `cp-proj-<id>`, fixture image, temp dir; plus the leaked env file. After: no `v10*` container/network/volume/image, no worker or `docker run` process. The before/after snapshot differed only by containers of **other agents** that stopped meanwhile (`reaper_…`, `t10sec-probe`, `t10sec-srv`, `zen_elbakyan`, one volume); `cp_*`, `cp-builder` and the dev DB/Redis untouched (still `Up`). No prune.

**Real check: R1 PASS, R2 PASS, R2b PASS, R3 PASS on "fails within ~1 min" (60 s heartbeat timeout), with an orphan `cp-pre-*` container and env file recorded as VER-2.**

## Findings

- **VER-1 (low, test gap):** M4 survives. With a health check path and port discovery on (app/image service, no target port), `discoverRound` probes a candidate port with `a.probe` (HTTP on the path); replacing that with a TCP probe passes every test. The only discovery-plus-path test (`TestWaitHealthyHTTPPath` second half, `predeploy_test.go:285`) is a failure case that never reaches a candidate. Under the mutation, an app listening on another port would be routed there when that port merely accepts TCP, without its path answering 2xx. Suggest a `WaitHealthy` row: `Path:"/health"`, `Discover:true`, expected port not answering, candidate port where `HTTPProbe` fails and `Probe` succeeds → not routed (and the inverse: `HTTPProbe` 200 → routed).
- **VER-2 (medium, robustness/security hygiene):** a worker killed during `PreDeploy` leaves the one-shot container running the tenant's command after the deployment is `failed` (R3: 4 more minutes; there is no bound, because the 10-min cap is enforced by the dead worker's `RunOnce`, so a command that never ends runs until a teardown removes it by label), and leaves the `--env-file` with the decrypted variables in `/tmp`. The `default:` cleanup removes `cp-<id>` only. Consequences: a re-deploy can start a second migration while the first still runs; the plaintext env file stays on disk. Suggest: the failure cleanup also removes `PreDeployContainerName(id)` (idempotent `docker rm -f`), and the worker's startup sweeps leftover `cp-pre-*` containers and `cp-env-*` files (or the env file lives in a directory the worker clears at start). The same env-file leak applies to any `docker run` interrupted by a SIGKILL (pre-existing for `RunContainer`, but there the window is seconds).
- **OBS-1 (low, for Staff):** a cancel reaches `PreDeploy` only on a heartbeat round-trip, and the SDK throttles heartbeats to 0.8 × `HeartbeatTimeout` = 48 s, so in R2/R2b the pre-deploy command kept running 43 s after the cancel (`RecordActivityHeartbeat with error` then `Activity error … context canceled` at +43 s). Teardown waits for it (correct, `WaitForCancellation`), but a teardown during a pre-deploy takes up to ~50 s and the migration keeps running in that window. A shorter `HeartbeatTimeout` (e.g. 20 s → ~16 s) would shorten it if Staff wants.
- **OBS-2:** X1 (a pre-Task 10 in-flight deploy finished by the new worker) keeps `unless-stopped`: the restart policy applies from the next deploy only, as the release note says.

```
RESULT: PASS with findings — suite PASS (6 packages -race, vet, 4 replays, isolated e2e); mutations 4/5 caught (M4 survives: VER-1; extras M4x, M5b caught); real check R1/R2/R2b PASS, R3 fails the step at the 60 s heartbeat timeout but leaves an orphan cp-pre-* container (ran 296 s) and a plaintext env file (VER-2).
```
