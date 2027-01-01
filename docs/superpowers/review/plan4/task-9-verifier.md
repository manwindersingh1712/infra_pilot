# Plan 4 Task 9 — Verifier report (listening-port discovery)

Commits: `8585bfb` (squashed into `92c9811`) (runtime: `ParseProcNetTCP`, `ListeningPorts`, `ErrNoAnswer`), `0102400` (discovery in `WaitHealthy`, `GetVersion("port-discovery")`); record `df1e29a` (squashed into `92c9811`). Everything ran in detached worktrees in the session scratchpad: `df1e29a` (squashed into `92c9811`) (suite, real-check "new" worker), a second `df1e29a` (squashed into `92c9811`) (mutations), `19e97c4` (squashed into `9b081a0`) = `8585bfb^` (squashed into 92c9811) (the pre-Task 9 "old" worker binary). Other agents share the main tree; it was not used.

## 1. Suite

From the worktree's `control-plane-go/`, in the background, one package at a time (`go test -race -count=1 -p 2 ./<pkg>/`):

| Package | Result |
|---|---|
| `internal/runtime` | `ok infrapilot/internal/runtime 71.983s` |
| `internal/workflows` | `ok infrapilot/internal/workflows 9.247s` |
| `cmd/worker` | `ok infrapilot/cmd/worker 1.684s` |
| `internal/store` | `ok infrapilot/internal/store 5.863s` |
| `go vet ./...` | exit 0, no output |
| `go test -count=1 -run Replay -v ./internal/workflows/` | `--- PASS: TestDeployWorkflowReplay/deploy_history.json`, `.../deploy_history_build_info.json`, `.../deploy_history_port_discovery.json`; `ok infrapilot/internal/workflows 1.888s` |
| `E2E_PROJECT=v9e2e E2E_TEMPORAL_PORT=46233 scripts/e2e-temporal.sh` (no `--record`) | `ok infrapilot/internal/workflows 87.243s`, `ok infrapilot/internal/worker/outbox 8.122s`, `e2e: PASS`, `v9e2e_temporal` removed |

**Suite: PASS.**

## 2. Mutation checks (separate worktree; each reverted with `git checkout <file>`; `git status --short` empty afterwards)

Targeted runs: workflows `-run 'TestDeployPortDiscoveryScope|TestDeployRoutesToTheDiscoveredPort|TestWaitHealthy|TestDeployWorkflowReplay'`; runtime `-run 'TestParseProcNetTCP|TestDockerIntegrationListeningPorts'` (M2), `-run 'TestListeningPorts|TestRejectsUnsafe'` (M5).

| # | Claim | Mutation | Result |
|---|---|---|---|
| M1 | a target port turns discovery off | `deploy.go`: drop `&& job.Settings.TargetPort == nil` | caught: `--- FAIL: TestDeployPortDiscoveryScope/app_with_a_target_port`: `deploy_test.go:1107: WaitHealthy input {… Port:3080 Discover:true …}` (also `other_port_without_discovery`) |
| M2 | loopback sockets are skipped | `netstat.go`: `ok && !addr.Unmap().IsLoopback()` → `ok && (addr.IsValid() \|\| …)` | caught: `--- FAIL: TestDockerIntegrationListeningPorts`: `ports=[3000 9229 37313]` (real Docker: the 127.0.0.1 listener and Docker's DNS port); `TestParseProcNetTCP/docker_DNS_127.0.0.11_skipped`: `got [40715], want []`; `127.0.0.1_skipped`, `::1_skipped`, `::ffff:127.0.0.1_skipped` |
| M3 | the discovered port reaches `MarkDeployed` | `deploy.go`: `ContainerPort: port` → `ContainerPort: run.ContainerPort` | caught: `--- FAIL: TestDeployRoutesToTheDiscoveredPort`: `route port 3000, stored port 8080; want 3000`; `TestDeployPortDiscoveryScope/app`, `/image`: `route 3000, stored 3080, want 3000` |
| M4a | the old `GetVersion` branch keeps the old command sequence | old branch: `return run.ContainerPort, workflow.ExecuteActivity(… WaitHealthy …).Get(ctx, nil)` → `return run.ContainerPort, nil` | caught: `--- FAIL: TestDeployWorkflowReplay/deploy_history.json`: `[TMPRL1100] lookup failed for scheduledEventID to activityID: scheduleEventID: 71`; same for `deploy_history_build_info.json` |
| M4b | (extra) old branch input unchanged | old branch: add `wait.Discover = true` | **survived** (`ok`). Replay does not compare activity inputs; no unit test runs the old branch |
| M4c | (extra) old branch routes the container port | old branch: `return 0, …` (route/MarkDeployed port 0) | **survived** (`ok`). See VER-1 |
| M4d | (extra) change ID stable | `"port-discovery"` → `"port-discovery-x"` | **survived** (`ok`): the SDK skips the unmatched `port-discovery` marker of the recorded history and the renamed `GetVersion` returns `DefaultVersion` on replay, so the v1 history replays down the old branch (same commands) |
| M4e | (extra) branch selection | `== workflow.DefaultVersion` → `!=` | caught by unit tests: `TestDeployRoutesToTheDiscoveredPort` (`nothing answered on port 8080`), `TestDeployPortDiscoveryScope/app` (`Discover:false`) |
| M5 | the probe container drops every capability | `docker.go` `ListeningPorts`: remove `"--cap-drop", "ALL"` | caught: `--- FAIL: TestListeningPortsArgvAndParse`: `docker_test.go:246: got [docker run --rm --network container:cp-d1 … --security-opt no-new-privileges --read-only --user 65534:65534 busybox:1.36 sh -c …]` |

**Mutations: PASS (the 5 requested, M1/M2/M3/M4a/M5, all caught; M4e caught).** M4b/M4c/M4d are extra probes of the old branch and survive: see VER-1.

## 3. Real check (throwaway stack)

Different from the Engineer's R1–R5: a **mixed-version rollout** (two workflows started by a pre-Task 9 worker and finished by the new one), an app that listens **only on IPv6 `::`** on a non-`PORT` port, and **legacy** services (good and mismatched EXPOSE).

Setup (scratch `v9real.sh`, smoke-worker pattern): compose project `v9pd` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev server, registry:2), loopback ports 46001–46432 (registry `127.0.0.1:46001`, nginx `46080`, Temporal `46234`), tmpfs data, scratch `.env` (`APP_ENV=development`, `BUILDER_NAME=v9pdbuilder` (never created: no build ran), `REGISTRY_HOST=localhost:46001`, `HEALTH_TIMEOUT_SECONDS=30`, `LEGACY_VOLUME_ROOT=off`), `migrate up` on the throwaway Postgres only (no migration changed between the two commits). Two worker binaries under `env -i`: **old** from `19e97c4` (squashed into `9b081a0`) (= `8585bfb^` (squashed into 92c9811), Task 8 code, no `port-discovery`), **new** from `df1e29a` (squashed into `92c9811`). Four busybox images built with `docker buildx build --builder desktop-linux` (never `cp-builder`) and pushed to the throwaway registry; deployments seeded with `Deployment.image` set, so the build is skipped:
- `honour`: `httpd -f -p "$PORT"`;
- `v6only`: `httpd -f -p '[::]:5000'` (ignores `PORT`);
- `legacyok`: `EXPOSE 4000`, `httpd -p 4000`;
- `legacybad`: `EXPOSE 4000`, `httpd -p 5000`.

How the rollout was staged:
1. Throwaway nginx paused (`docker pause v9pd_nginx`), so X1's `SwitchRoute` fails (`docker exec` on a paused container) and retries.
2. A blocker deployment of X2's service seeded as `deploying`, so X2's `ClaimDeploy` returns `ServiceBusy` and retries every 5 s.
3. Old worker started; both deployments queued. Waited until `temporal workflow describe` showed X1 `SwitchRoute` attempt 2 and X2 `ClaimDeploy` attempt 2.
4. Old worker stopped (SIGTERM), new worker started, nginx unpaused, blocker set to `failed`.

| | Service | Who ran what (history identities: old pid 51162, new 51398) | Result |
|---|---|---|---|
| X1 | `app` `honour`, started on the old worker | old: workflow tasks up to event 33, `WaitHealthy` (events 29/30) and the schedule of `SwitchRoute` (35); new: `SwitchRoute` (36) and every later task, i.e. it **replayed a history with `WaitHealthy` completed and no `port-discovery` marker** | `deployed`, `containerPort` 8080, warnings `[]`. History: **no marker**, `WaitHealthy` input `{"Network":…,"Host":…,"Port":8080}` (old shape), no result payload; `SwitchRoute` `Port 8080`, `MarkDeployed` `ContainerPort 8080` (old branch). `WORKFLOW_EXECUTION_STATUS_COMPLETED`, `WORKFLOW_TASK_FAILED` events: 0. Route `http://cp-<X1>:8080`; HTTP 200 `v9-ok` |
| X2 | `app` `v6only`, no target port, started on the old worker | old: `LoadJob`, the first workflow tasks, `ClaimDeploy` scheduled (event 11); new: `ClaimDeploy` win (12), then it **recorded the marker on a history the old worker began** (event 29 `Version`, `change-id="port-discovery"`, `version=1`) | `deployed`, `containerPort` **5000**, warnings `["App listens on port 5000, not $PORT (8080); routed to 5000. Set Target port to 5000 in Settings to silence this."]`. `WaitHealthy` input `{…,"Port":8080,"Discover":true,"DeploymentID":…,"ServiceID":…}`, result `{"Port":5000,"Warning":…}`; `SwitchRoute` and `MarkDeployed` both 5000. Worker: `routing to the discovered port … expected=8080 port=5000`. COMPLETED, 0 workflow task failures. Route `…:5000`; HTTP 200 `v9-ok` |
| L1 | legacy `docker` `legacyok` (new worker) | new only | `deployed`, port 4000, warnings `[]`; `WaitHealthy` input has **no `Discover`** (`{…,"Port":4000,"DeploymentID":…,"ServiceID":…}`), result `{"Port":4000}`; env `NODE_ENV=production`, no `PORT`; route `…:4000`; HTTP 200 |
| L2 | legacy `docker` `legacybad` (EXPOSE 4000, listens 5000) | new only | `failed`, no container, no route file, warnings `[]`. `ActivityTaskFailed`: `health check failed: nothing answered on port 4000 within 30s` (no "listening ports" suffix: no discovery for a legacy type, nothing rerouted) |

IPv6 evidence (X2's sockets, read by a separate hardened busybox in its netns): `/proc/net/tcp` holds only `0B00007F:921B … 0A` (Docker DNS, `127.0.0.11`, skipped); `/proc/net/tcp6` holds `00000000000000000000000000000000:1388 … 0A` (`[::]:5000`, LISTEN) plus nginx's TIME_WAIT connections over `::ffff:172.26.0.4`. So the port came from the tcp6 table only. (`::` here is dual-stack, as Linux binds by default; a true `IPV6_V6ONLY` socket cannot be made from inside a cap-dropped container, and would be listed but fail the IPv4 probe, so it would not be routed.)

Non-determinism: `grep -ciE 'nondetermin|panic'` old worker log 0, new worker log 0; `WORKFLOW_TASK_FAILED` events in all four histories: 0. Secrets: Postgres password and encryption key in both worker logs: 0.

Cleanup (trap): workers stopped, nginx unpaused, `cp-<id>` containers, compose project with its volumes, `cp-proj-<id>`, `v9pd_default`, the four `localhost:46001/v9/*` images, `v9pdbuilder` (never created), temp dir; worktrees and scratch files deleted afterwards. Docker snapshot before vs after (containers and states, volume/network/image counts, `docker buildx ls`): identical. `cp_*` containers, `cp-builder` and the dev DB/Redis untouched (no prune; the four tiny busybox layers built with `desktop-linux` remain only as build cache). Disk 19 GiB free.

**Real check: PASS.**

## Findings

- **VER-1 (low, test gap, no behaviour bug):** the body of the old `GetVersion("port-discovery")` branch is guarded only by replay, which checks the command sequence, not inputs or the returned port. M4c (old branch returns port 0, so an in-flight pre-Task 9 deploy would route to `:0` and store `containerPort` 0) and M4b (old branch turns discovery on) pass every test; M4d (renaming the change ID) also passes, because the SDK ignores an unmatched version marker and replays the v1 history down the old branch. Suggest one unit test that forces `DefaultVersion` (e.g. a test env with the `port-discovery` change pinned, or a replay test that asserts `SwitchRoute`/`MarkDeployed` inputs of `deploy_history_build_info.json`) and asserts route and stored port = `RunResult.ContainerPort`, no `Discover`. The real X1 run above shows today's old branch does the right thing.

## Observations (no VER finding)

- **OBS-1:** in the throwaway nginx (no `default_server`), a host with no route file (L2's service) is answered by the first route's server block (HTTP 200 from another app). This comes from the scratch nginx.conf, not from Task 9 code.
- **OBS-2:** L1's `WaitHealthy` input carries `DeploymentID`/`ServiceID` without `Discover`, as designed; the legacy path is otherwise byte-identical in route and stored port.

```
RESULT: PASS — suite (4 packages -race, vet, 3 replay histories, isolated e2e), requested mutations 5/5 caught (VER-1: three extra old-branch mutations survive), real check X1/X2/L1/L2 as specified.
```
