# Plan 4 Task 8 — Verifier report (`PORT` injection and target port)

Commits: `408200a` (squashed into `9b081a0`) (warning cap), `a1d4113` (squashed into `9b081a0`) (PORT / target port); records `4c85424` (squashed into `9b081a0`), `2ac4f43` (squashed into `9b081a0`). Branch `go-migration` at `2ac4f43` (squashed into `9b081a0`). Everything ran in detached worktrees of `2ac4f43` (squashed into `9b081a0`) (suite, mutations) and `4c85424` (squashed into `9b081a0`) (the "before" worker binary) in the session scratchpad; other agents share the main tree.

```
RESULT: PASS (suite, 7/7 mutations, real before/after legacy + PORT=9000 + PORT=abc run)
```

## 1. Suite

From the worktree's `control-plane-go/`, in the background, one package at a time (`go test -race -count=1 -p 2 ./<pkg>/`):

| Package | Result |
|---|---|
| `internal/store` | `ok infrapilot/internal/store 4.245s` |
| `internal/runtime` | `ok infrapilot/internal/runtime 74.394s` |
| `internal/workflows` | `ok infrapilot/internal/workflows 6.922s` |
| `cmd/worker` | `ok infrapilot/cmd/worker 1.641s` |
| `internal/api` | `ok infrapilot/internal/api 43.775s` |
| `go vet ./...` | exit 0, no output |
| `go test -count=1 -run Replay -v ./internal/workflows/` | `--- PASS: TestDeployWorkflowReplay (0.08s)`, `ok infrapilot/internal/workflows 1.950s` |

No workflow code changed in `a1d4113` (squashed into `9b081a0`) (only the `RunContainer` activity, `runtime.ExposedPorts`, tests), so no new history file is needed; both recorded histories replay.

**Suite: PASS.**

## 2. Mutation checks (separate worktree; each reverted with `git checkout <file>`; `git status --short` empty afterwards)

Targeted run: `go test -count=1 -run 'TestRunContainerPort|TestRunContainerPortWarningOnceOnRetry|TestRunContainerInvalidPortVariable|TestDeployNodeEnvFollowsBuildProviders' ./internal/workflows/` (M4: `-run TestAddDeploymentWarning ./internal/store/`).

| # | Claim | Mutation | Caught by |
|---|---|---|---|
| M1a | the owner's `PORT` wins in the env | `spec.Env = merge(base, env)` → `merge(env, base)` | `--- FAIL: TestRunContainerPort/target_beats_user_PORT`: `port 3000/3000 env PORT "3000" (set true), want 3000 "5000"` |
| M1b | the owner's `PORT` picks the port | `appContainerPort`: `v, ok := env["PORT"]` → `v, ok := "", false` | `--- FAIL: TestRunContainerPort/app_user_PORT`: `port 8080/8080 env PORT "5000" (set true), want 5000 "5000"`; `exposed_port_with_user_PORT`; `TestRunContainerInvalidPortVariable` |
| M2 | `PORT` is injected | `base["PORT"] = strconv.Itoa(appPort)` → `_ = strconv.Itoa(appPort)` | `--- FAIL: TestRunContainerPort/app_default`: `port 8080/8080 env PORT "" (set false), want 8080 "8080"`; `app_target_port`, `node_build`, … (12 FAIL lines) |
| M3a | an invalid `PORT` is non-retryable | `NewNonRetryableApplicationError(` → `NewApplicationError(` | `--- FAIL: TestRunContainerInvalidPortVariable`: `PORT="abc": err … invalid_port_variable: … (type: InvalidPortVariable, retryable: true)` |
| M3b | an invalid `PORT` is refused | after `parsePort` fails: `return DefaultAppPort, nil` | `--- FAIL: TestRunContainerInvalidPortVariable`: `PORT="abc": err <nil>` |
| M4 | at most 20 warnings | SQL `AND jsonb_array_length("warnings") < $4` → `AND $4::int > 0` | `--- FAIL: TestAddDeploymentWarningCapTruncateDedupe`: `deployments_test.go:665: warnings 32 [...]` |
| M5 | legacy types get no `PORT` | `if !legacy {…} else { base["PORT"] = "8080" }` | `--- FAIL: TestRunContainerPort/legacy_react_EXPOSE_80`: `port 80/80 env PORT "8080" (set true), want 80 ""`; `legacy_nodejs_no_EXPOSE`; `legacy_docker_keeps_NODE_ENV` |

**Mutations: PASS (7/7 caught).**

## 3. Real check (throwaway stack)

Different from the Engineer's D1–D3 (default 8080, target port 3000): a legacy service deployed **before and after** the change on one database, an owner `PORT=9000`, and an owner `PORT=abc`.

Setup (scratch `e2e.sh`, smoke-worker pattern): compose project `v8pt` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev server, registry:2), loopback ports 44001–44510 (registry `127.0.0.1:44001`, nginx `44080`), tmpfs data, scratch `.env` (`APP_ENV=development`, `BUILDER_NAME=v8ptbuilder` (new), `REGISTRY_HOST=localhost:44001`, `HEALTH_TIMEOUT_SECONDS=60`, `LEGACY_VOLUME_ROOT=off`), `migrate up` on the throwaway Postgres only. Two worker binaries under `env -i`: **old** from `4c85424` (squashed into `9b081a0`) (warning cap, no PORT code), **new** from `2ac4f43` (squashed into `9b081a0`). No migration changed between them. Services seeded by SQL, repo `docker/welcome-to-docker` @ `68c1b9f8` (Dockerfile, `EXPOSE 3000`, `serve -s build`, which honours `PORT`, so a wrongly injected `PORT` would move the listener and fail the probe). Owner env rows inserted as legacy plain text (`EnvVar`).

| | Worker | Service | Result |
|---|---|---|---|
| L1 | old | `docker` (legacy), no env | `deployed\|dockerfile\|3000\|[]`; container `exposed={"3000/tcp":{}}`, env `NODE_ENV=production`, `PORT` count 0; log `Accepting connections at http://localhost:3000`; HTTP 200 through nginx |
| L2 | new | same `docker` service, next deployment | `deployed\|dockerfile\|3000\|[]`; env `NODE_ENV=production`, `PORT` count 0; log `Accepting connections at http://localhost:3000`; route `http://cp-<L2>:3000`; HTTP 200. L1 retired (`stoppedAt` set, container gone). **Identical to L1: legacy behaviour unchanged.** |
| D9 | new | `app`, owner `PORT=9000` | `deployed\|dockerfile\|9000\|["Image exposes 3000 but the app was told PORT=9000."]`; env `PORT=9000` (one `PORT`, the owner's), no `NODE_ENV` (providers `[]`); log `Accepting connections at http://localhost:9000`; health ok; route `http://cp-<D9>:9000`; HTTP 200 |
| DX | new | `app`, owner `PORT=abc` | `failed`, `containerPort` NULL, warnings `[]`, no container. Temporal: `ActivityTaskFailed` `invalid_port_variable: the PORT variable must be a whole number from 1 to 65535`, `type: InvalidPortVariable`, `nonRetryable: True`; worker log `ActivityType=RunContainer Attempt=1` only (one attempt); `WorkflowExecutionFailed` cause the same |

Value-echo sweep for `abc` (DX): Temporal history JSON 0 hits (`"abc"`, `=abc`, word `abc`), new worker log 0, Redis `logs:stream:<DX>` 0, deployment row none. Postgres password and encryption key in both worker logs: 0.

Cleanup (trap): workers stopped, `cp-<id>` containers, compose project with volumes, `cp-proj-<id>`, `v8pt_default`, `v8ptbuilder` and its state volume, `localhost:44001/*` images, temp dir; worktrees and scratch files deleted. Docker snapshot before vs after (containers and states, volume/network/image counts, `docker buildx ls`): identical except one testcontainers `reaper_*` (a test run's reaper, removes itself); `cp_*` containers, `cp-builder`, dev DB/Redis untouched. Disk 21 GiB free.

**Real check: PASS.**

## Observations (no VER finding)

- **OBS-1:** the `invalid_port_variable` reason is visible only in Temporal and the worker log; the deployment row just says `failed` (no error column, no warning). Owners will need Task 9/12 surfacing to know why.
- **OBS-2:** the record says inspect errors in `warnExposedPort` are logged; in `a1d4113` (squashed into `9b081a0`) an `ExposedPorts` error returns silently (only the store error is logged). Harmless (advice only), but the record overstates it.
- **Scope:** this run verified `2ac4f43` (squashed into `9b081a0`). Fix-round commits landed meanwhile (`511cf88` (squashed into `9b081a0`) rewords the exposed-port warning, `d3f1e59` (squashed into `9b081a0`) filters EXPOSE keys; the working tree also has uncommitted edits to `activities.go`). They are not covered here; the D9 warning text above is the pre-fix wording.

```
RESULT: PASS — suite (5 packages, vet, replay), mutations 7/7 caught, real check L1/L2/D9/DX as specified.
```
