# Plan 4 Task 5 — Verifier report (build with Railpack in the isolated builder; store build info)

Commits: `c058e80` (squashed into `07e267b`) (Task 4 round 2 carry-forwards, the "First step"), `0f507bf` (squashed into `07e267b`) (Task 5). Branch `go-migration`. The tree is clean apart from the known untracked files (and the untracked Task 5 Security/Staff review files written in parallel). Railpack `~/bin/railpack` is 0.46.2.

```
RESULT: PASS (every checklist item has a test; the real Railpack and Dockerfile deploys reach `deployed`; no VER finding)
```

## Suite

Run from `control-plane-go/`, in the background with logs, one package at a time:

| Command | Result |
|---|---|
| `go test -race -count=1 ./internal/worker/build/` | `ok infrapilot/internal/worker/build 2.290s` |
| `go test -race -count=1 ./internal/workflows/` | `ok infrapilot/internal/workflows 5.864s` |
| `go test -race -count=1 ./internal/config/` | `ok infrapilot/internal/config 1.301s` |
| `go test -race -count=1 ./cmd/worker/` | `ok infrapilot/cmd/worker 1.683s` |
| `RAILPACK_BIN=$HOME/bin/railpack go test -tags integration -race -count=1 ./internal/worker/build/ -run TestDetectReal -v` | `--- PASS: TestDetectReal (0.55s)`, all 13 fixtures PASS (express, nextjs, vite-spa, fastapi, gohttp, dockerfile, monorepo, ignores-port, mise-plugin, no-lockfile, no-start, empty, bad-version); `--- PASS: TestDetectRealRefusesSymlinkEscape` |
| `go vet ./...` | EXIT 0 |
| `golangci-lint run ./...` | `0 issues.` |
| `gosec -quiet -exclude=G204 ./...` | EXIT 0, no output |
| `go run go.temporal.io/sdk/contrib/tools/workflowcheck@v0.6.0 ./internal/workflows/...` (as CI runs it) | EXIT 0, no output |

`scripts/e2e-temporal.sh` was not re-run by the Verifier (not in this assignment). `testdata/deploy_history_build_info.json` is a real-server recording: it has the `Version` marker (`change-id "build-info"`, `version 1`) and a `BuildImage` result `{"Image":…,"Builder":"railpack","Info":{…},"Providers":["node"],"Settings":{…}}`. `testdata/deploy_history.json` is not changed by either commit.

## Checklist (plan "Task 5", carry-forwards and First step)

| Item | Test / evidence |
|---|---|
| **First step R2-1**: Railpack failure keeps Detect's earlier hints in front | `TestDetectKeepsEarlierHintsOnRailpackFailure` (no-start, exit 1 + info) |
| **First step STAFF-11**: `Effective` doc comment says it holds the owner's own commands unscrubbed | `detect.go` `DetectResult.Effective` comment (c058e80 (squashed into 07e267b)) |
| **First step SEC-R2-1**: dangling link with a `..` element refused | `TestDetectSymlinkGuard` rows "dangling nested with dotdot elements", "dangling with a dotdot element inside"; negative rows in `TestDetectInRepoSymlinksAreFine` (`dangling-in-sub`, `..foo/missing`) |
| Nothing creates files in the clone between `checkRepoTree` and the end of the build | Detect branch: Railpack writes to `<WorkDir>/detect` (`detectInput`), outside the clone. Legacy branch: only `writeDockerfile` (pre-existing, `os.Root` + `O_EXCL`, root `Dockerfile` only; a dangling link through it would need a `..`, now refused). No test pins "no writes" as such (see OBS-4) |
| `build.Builder.RailpackFrontend` | `builder.go`; `cmd/worker/main.go` passes `cfg.RailpackFrontend()`; `TestRailpackOverrides`/defaults row `RailpackFrontend` |
| `build.Spec` gains `Settings`, `ServiceID`, `BuildEnv` (+ `DeploymentID`) | `builder.go`; used by `appSpec` in `builder_detect_test.go` |
| `BuildAndPush` returns `(BuildResult, error)`; `ImageBuilder` interface updated | compile + every `pushErr` caller; `TestBuildImageReturnsBuildOutputAndMarkBuiltStoresIt` |
| `BuildOutput{Image, Builder, Info, Providers, Settings}`; `MarkBuiltInput{DeploymentID, Image, Builder, Info}` | `TestBuildImageReturnsBuildOutputAndMarkBuiltStoresIt`, `TestMarkBuiltLegacyStoresNull` |
| Exact argv, railpack path (frontend tag from config, `cache-key=<serviceId>`, context = root dir) | `TestBuildAndPushRailpackArgv` |
| Exact argv, dockerfile path (`-f <ContextDir>/<Dockerfile>`, absolute; root dir + dockerfilePath) | `TestBuildAndPushDockerfileArgv` (rows: app auto picks Dockerfile, docker type, root dir and dockerfile path) |
| `docker` behaves like `app` with `builder=dockerfile` | `TestBuildAndPushDockerTypeNeedsADockerfile`, `TestBuildAndPushRepoConfigBuilderWinsForDocker`; e2e D3 (`effective.origin.builder = "dashboard"`) |
| Legacy `react` still writes the generated Dockerfile | `TestBuildAndPushLegacyReactKeepsGeneratedDockerfile` (+ the existing `TestBuildAndPushCreatesBuilderAndGeneratesDockerfile` for nodejs) |
| Missing frontend → `worker_misconfigured` | `TestBuildAndPushRailpackNeedsTheFrontend`; `TestBuildImageDetectErrors` row "no frontend" |
| `BuildImage` stores the builder and info | `TestBuildImageReturnsBuildOutputAndMarkBuiltStoresIt`; e2e D1/D2/D3 rows |
| Info JSON holds no `BuildEnv` sentinel, no absolute work-dir path | `TestBuildAndPushBuildInfoIsScrubbed`; e2e D2 (sentinel and path absent from the row, Temporal history and the worker log) |
| `BUILD_TIMEOUT` as before on both paths | `TestBuildAndPushRailpackBuildTimesOut` (railpack), legacy `TestBuildImageTimeoutIsNonRetryable`; the dockerfile-builder branch shares the same `R.Run`/`bctx` code (no own row, OBS-3) |
| `MAX_REPO_BYTES` and symlink guard on both branches (STAFF-7) | `TestBuildAndPushRejectsOversizedRepo`, `TestBuildAndPushRefusesEscapingSymlinks` (both loop `guardTypes = nodejs, docker, app`) |
| Error mappings: `ErrSymlinkEscape` before `gitsrc.ErrInvalid`; `ErrInvalidRoot` → `invalid_root_directory`; `ErrDetectFailed` → `detect_failed` with hints joined by `\n`; `RAILPACK_VERBOSE`/no frontend → `worker_misconfigured`; all without a cause | `TestBuildImageDetectErrors` (7 rows), `TestBuildImageInvalidSourceIsNonRetryableWithoutCause` |
| `BuildTimeout`, `RepoTooLarge` unchanged | `TestBuildImageTimeoutIsNonRetryable`, `TestBuildImageRepoTooLargeIsNonRetryable`, `TestBuildImagePassesOtherBuilderErrorsThrough` |
| Timeout budget: prepare + build ≤ 27 min (STAFF-6) | `TestRailpackErrors` two rows; `TestRailpackOverrides` (10 + 17 = 27 allowed) |
| `DetectInput.ServiceID`/`DeploymentID` set (STAFF-13) | `TestBuildAndPushBuildInfoIsScrubbed` ("the IDs reach Detect"); e2e worker log lines carry `serviceId=… deploymentId=…` |
| `GetVersion("build-info")`, old and new histories replay | `TestDeployWorkflowReplay/deploy_history.json`, `/deploy_history_build_info.json`; `TestDeployDefaultVersionKeepsTheOldBuildPath`; `TestLegacyBuildResultDecodes` (string or BuildOutput) |
| Providers and Settings reach `RunContainer`/`WaitHealthy` through the build output | `TestDeployCarriesBuildOutputToTheDeployPhase` (Temporal test env, `HealthcheckPath == "/health"`) |
| railway.json `healthcheckPath: "/health"` + empty dashboard → job has it | `TestBuildImageWithRealBuilderCarriesRepoFileSettings` |
| `LoadJob` normalizes; managed job `startCommand: "  "` → nil | `TestLoadJobNormalizesSettings` |
| `buildInfo` ≤ 64 KiB (drop hints, then versions, say so in one hint) | `TestBuildInfoCap` |
| workflowcheck clean | see Suite |
| Step 5 real run (fastapi fixture → `deployed`) | Part B below |

No item is MISSING.

## Feature: real end-to-end deploy (plan Step 5)

Script: scratch `t5-e2e.sh` in the session scratchpad, modelled on `scripts/smoke-worker.sh`: throwaway compose project `t5rp` (postgres:16, redis, clickhouse, nginx, temporal dev, **registry:2 on 127.0.0.1:35001**), all on loopback ports 35001–39091; scratch `.env` in a temp dir; migrations (incl. 00005) run only against that Postgres; worker run under `env -i PATH=$HOME/bin:$PATH`; `BUILDER_NAME=t5rpbuilder`, `REGISTRY_HOST=localhost:35001`, `HEALTH_TIMEOUT_SECONDS=45`. User, project and services seeded by SQL; each deployment is a `Deployment` row + `deploy.requested` `OutboxEvent` in one transaction (as smoke-worker does).

Worker start: `railpack found version=0.46.2 frontend=ghcr.io/railwayapp/railpack-frontend:v0.46.2`.

### D1 — `app` service, `https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi` @ `4144aa6a…`, no service env

```
detect: running railpack prepare serviceId=t5r2e7… deploymentId=t5r0af…
detect: building with railpack … providers=[python]
creating buildx builder name=t5rpbuilder
building image image=localhost:35001/t5r2e7…:4144aa6a… builder=railpack      03:06:24
pushing image …                                                              03:07:40
ActivityType=WaitHealthy Error="cp-t5r0af…:3080 not reachable after 45s: docker run: exit status 1: "
```
Row: `failed|railpack|localhost:35001/t5r2e7…:4144aa6a…`, buildInfo stored (same content as D2). Expected (Task 8 not done): the Railpack image has `ExposedPorts=null`, so `RunContainer` falls back to `DEFAULT_CONTAINER_PORT` 3080, while the start command `uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}` listens on 8000. Build, push and container start all worked. Not fixed (out of scope).

### D2 — same service, service env `PORT=3080` and `T5_SECRET=<sentinel>`

Status **`deployed`**, row `deployed|railpack|localhost:35001/t5r2e7…:4144aa6a…|3080|http://t5r2e7….localhost:38080`. The rebuild took ~6 s (BuildKit cache, `cache-key=<serviceId>`).

`buildInfo`:
```json
{"hints": [], "builder": "railpack", "ignored": [], "versions": {"python": "3.13.18"}, "warnings": [],
 "effective": {"origin": {… all "default"}, "settings": {"builder": "auto", "restartPolicy": "on_failure", "restartMaxRetries": 10, … null}},
 "providers": ["python"],
 "startCommand": "uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}",
 "installCommand": "python -m venv /app/.venv && pip install -r requirements.txt"}
```
No absolute path, no secret:
```
buildInfo rows with sentinel or abs path: 0
sentinel hits in D2 temporal history json: 0          (no temp-dir path in the history either)
sentinel hits in worker log: 0 / pg pass hits: 0 / enc key hits: 0
```
Container:
```
cp-t5r2667… localhost:35001/t5r2e7…:4144aa6a… Up
CapDrop=[ALL] CapAdd=[CAP_CHOWN CAP_SETGID CAP_SETUID] SecurityOpt=[no-new-privileges] Privileged=false
Mem=536870912 NanoCpus=500000000 Pids=256 Ports={} User= Cmd=["uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}"] Entrypoint=["/bin/bash","-c"]
Networks: cp-proj-t5r35a… aliases [svc-t5r2e7…]
```
Route file `svc-t5r2e7….conf`: `resolver 127.0.0.11`, `proxy_pass http://cp-t5r2667…:3080`. Through the throwaway nginx:
```
$ curl -H "Host: t5r2e7….localhost" http://127.0.0.1:38080/
{"ok":true}
HTTP 200
container log: Uvicorn running on http://0.0.0.0:3080 … "GET / HTTP/1.1" 200 OK
```

### D3 — `docker` service, `https://github.com/docker/welcome-to-docker` @ `68c1b9f8…`

`detect: building with the Dockerfile` → **`deployed`**, row `deployed|dockerfile|…|3000|…`, buildInfo `{"builder":"dockerfile","dockerfile":"Dockerfile","providers":[],"versions":{},"hints":[],"ignored":[],"warnings":[],"effective":{"origin":{"builder":"dashboard",…},"settings":{"builder":"dockerfile",…}}}`. Container `CapDrop=[ALL] SecurityOpt=[no-new-privileges] Mem=536870912 Pids=256 Ports={}`; `curl` through nginx → `HTTP 200 bytes 651`.

### Teardown and dev-stack check

The trap removed the worker, `cp-<dep>` containers, the compose project (`down -v`), `cp-proj-<id>`, `t5rp_default`, the `t5rpbuilder` builder (`docker buildx rm`), every `localhost:35001/*` image and the temp dir. Afterwards: no container, network, volume, image or builder matching `t5r`/`35001`. Before/after snapshot identical: same running containers (`cp_nginx`, `cp_postgres`, `cp_clickhouse`, `cp_registry`, `buildx_buildkit_cp-builder0`, `cp_redis`, `cp_temporal`, … all with unchanged uptimes), `cp-builder` still running, volume count 71, network count 11, image count 84, dev registry `:5001` catalog unchanged (4 repositories).

## Observations (no VER finding)

- **OBS-1 (Task 8, expected):** a Railpack image exposes no port, so without `PORT` the app listens on Railpack's default (8000 for FastAPI) and the 3080 health probe fails (D1). Task 8's `PORT` injection closes it; D2 shows that once `PORT` matches, the path works end to end.
- **OBS-2:** the probe's failure text is `docker run: exit status 1: ` (empty stderr), which does not tell the owner that nothing listens on the port. Worth a clearer message when Task 9/10 touch health checks.
- **OBS-3:** `BUILD_TIMEOUT` has its own test row on the railpack branch and on the legacy branch, but not on the Detect dockerfile branch (it shares the same code, so low risk).
- **OBS-4:** the Railpack-built image runs as root (`User=` empty). The container is still hardened (cap-drop ALL with a small add-back, no-new-privileges, limits); noted for the Plan 4 security pass, not a Task 5 item.
- **OBS-5:** a failed deployment (D1) keeps its `builder` and `buildInfo` (MarkBuilt runs before the deploy phase). That looks intended (the detect card can show what was built) but is worth confirming for Task 11/12.
