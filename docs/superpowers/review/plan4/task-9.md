# Plan 4 Task 9: Listening-port discovery

**Gate: PASSED 2026-12-30.** Squashed into one commit on `go-migration` (the pre-squash SHAs below live only in the local backup tag `backup/go-migration-pre-squash-20261230` and the local reflog).
- Round 1:
  - Security: 2 low, 1 info.
  - Staff: 2 medium, 4 low.
  - Product: changes requested.
  - Verifier: PASS. Its real check ran a mixed-version rollout: a deploy started on a worker built before Task 9 and finished on the new worker without non-determinism, and an IPv6-only app was discovered.
- Fix round 1 covered every round-1 finding, plus VER-1.
- Round 2 (Security + Staff) found 1 medium (R2-1, PORT bound on loopback plus one public listener) and 3 low. Fix round 2 fixed them; the Engineer reports race tests, vet, lint and gosec clean, and 5 mutations caught.
- Open:
  - SEC-1(b): debugger-port deny-list, CTO's call, before first VM deploy.
  - SEC-3: pin busybox by digest (already in the backlog).
  - Task 10 and Task 12 carry-forwards are in the plan.

Engineer record. Review gate: Security (code that reads a tenant container's sockets), Staff, Verifier, Product (warning and error wording).

## Sub-part 1: reading the listening ports

Commit `8585bfb` (squashed into `92c9811`) `feat(go): read a container's listening ports from its network namespace`.

- `internal/runtime/netstat.go`: `ParseProcNetTCP(content string) []int`. Lines of `/proc/net/tcp` and `/proc/net/tcp6` (concatenated), state `0A` (LISTEN) only, IPv4 (8 hex digits) and IPv6 (32) local addresses, port 4 hex digits from 1 to 65535; sorted, deduplicated, at most 64 ports (`maxListeningPorts`). Anything that is not a well-formed socket line is ignored.
- **Deviation 1 (needed, not in the plan): sockets bound to a loopback address are skipped** (`127.0.0.0/8`, `::1`, `::ffff:127.x`). Every container on a user-defined Docker network has a LISTEN socket on `127.0.0.11:<random port>` (Docker's embedded DNS, found by the integration test and confirmed with a bare `busybox` on a throwaway network). Counted as a port, it would make "exactly one other listening port" never true, so discovery would never fire. A loopback-only socket can never be reached from nginx anyway. Addresses are decoded word by word in host byte order (`binary.NativeEndian`), as the kernel prints them.
- `internal/runtime/docker.go`:
  - `(Docker) ListeningPorts(ctx, containerName) ([]int, error)`: `docker run --rm --network container:<name> <limits> --cap-drop ALL --security-opt no-new-privileges --read-only --user 65534:65534 <PROBE_IMAGE> sh -c 'cat /proc/net/tcp; cat /proc/net/tcp6 2>/dev/null; true'`.
    - Nothing runs inside the tenant container (no `docker exec`; a tenant image could replace `cat`). The probe container is our pinned busybox; it shares only the network namespace, so its `/proc/net/tcp` (`/proc/self/net`) shows the tenant's sockets.
    - The command is a constant (`readProcNetTCP`); the only variable argv element is the container name, checked by `checkName` (`cp-<deploymentId>` in practice; `-…` is refused before docker runs, test row).
    - Bounds: own 15 s timeout (`listeningPortsTimeout`), the runner's 1 MiB stdout cap, the 64-port cap, the usual container limits.
    - `--read-only` and `--user 65534:65534` are additions to the plan's argv (defence in depth; `/proc/net/tcp*` is world-readable).
    - `sh -c` is an argument to `docker run` (the container's command), allowed by the CI grep, like `CopyIntoVolume`.
  - `runtime.ErrNoAnswer`: `Probe` returns `port <p>: nothing answered` (wrapping `ErrNoAnswer`) when `nc` ran and exited 1. Docker's own failures (125-127), other errors and a cancelled context keep their error.
- Tests:
  - `TestParseProcNetTCP` (22 rows): golden v4 sample with LISTEN on `0BB8` plus ESTABLISHED/TIME_WAIT → `[3000]`; tcp6 `:::8080` → `[8080]`; both sorted; duplicates; garbage; bad lengths; port 0; `FFFF`; lower case; non-LISTEN states; Docker DNS `0B00007F:9F0B` (real capture) skipped; 127.0.0.1, `::1`, `::ffff:127.0.0.1` skipped; `::ffff:10.0.0.5` and 10.0.0.5 kept; signs in hex refused; CRLF.
  - `TestParseProcNetTCPCapsThePortCount`.
  - `TestListeningPortsArgvAndParse`: exact argv, parse, a deadline of at most 15 s on the runner's context, a docker error returned.
  - `TestProbeNoAnswer`: exit 1 → `ErrNoAnswer` naming the port; exit 125 and other errors → not.
  - `TestRejectsUnsafeArgumentsBeforeDocker`: `listening ports` (`--privileged`) and `listening empty` rows, no docker call.
  - Integration `TestDockerIntegrationListeningPorts` (real Docker, the package's existing style: skipped under `-short`, without docker or without a local `busybox:1.36`; **deviation 2**: the plan says `-tags integration`, the package has no such tag): a busybox "app" with `nc -lk -p 3000` and `nc -lk -p 9229 -s 127.0.0.1` on a throwaway network → `ListeningPorts` = `[3000]`; `Probe` 3000 ok; 8080 and 9229 (loopback only) → `ErrNoAnswer`; a missing container → error. Cleans up its container and network.

## Sub-part 2: discovery in `WaitHealthy` and the workflow

Commit `0102400` `feat(go): route to the port the app really listens on`.

- `ContainerRuntime` gains `ListeningPorts`. `ActivityConfig.DiscoverAfter` (default 10 s; not an env var).
- `WaitInput` gains `Discover bool`, `DeploymentID`, `ServiceID` (`omitempty`). `WaitResult{Port int; Warning string}`. `WaitHealthy` returns `(WaitResult, error)`.
- `WaitHealthy` per poll: probe the expected port, return it on success. With `Discover`, once it has failed for `DiscoverAfter` (capped at half of `HEALTH_TIMEOUT_SECONDS`, **deviation 3**: with a timeout of 10 s or less, the plan's fixed 10 s would never discover), call `ListeningPorts`; exactly one listening port other than the expected one that also passes `Probe` → return it, record the warning with `AddDeploymentWarning` (capped, deduped) and log at INFO with IDs and ports. No ports, several, or a silent one → keep waiting. A `ListeningPorts` error is logged (WARN, deployment and service ID) and the wait goes on.
- Warning text (**deviation 4**, wording aligned with Task 8 PROD-1): `App listens on port 3000, not $PORT (8080); routed to 3000. Set Target port to 3000 in Settings to silence this.` (plan: "App listens on <p>, not $PORT (<expected>); routed to <p>. Set a target port in Settings to silence this."). Ports and fixed words only.
- Timeout error (Task 5 OBS-2):
  - nothing answered: `health check failed: nothing answered on port 8080 within 1m0s`;
  - another probe failure keeps its cause for the operator: `health check failed: the probe of port 8080 did not succeed within 1m0s: <docker error>`;
  - with discovery, plus `; listening ports: [3000 4000] (set Target port in Settings to choose one)`, `; listening ports: [3000]`, `; listening ports: none (the app must listen on 0.0.0.0, port 8080 from the PORT variable; a server bound to localhost cannot be reached)`, or `; listening ports: unknown` (the listing failed; its error is only in the worker log).
- `deploy.go`: `waitHealthy()` behind `GetVersion("port-discovery", DefaultVersion, 1)`.
  - Old branch: as before (`WaitInput` without the new fields, result ignored, the container port is routed).
  - New branch: `Discover = !IsManaged && !IsLegacyBuildType && Settings.TargetPort == nil`, plus the IDs; the returned port goes to `RouteInput.Port` and `DeployedInput.ContainerPort` (so `RevertRoute` later re-points to the port that answered).
  - Guards: a result with no valid port (an activity that ran on a pre-Task 9 worker during the upgrade returns nothing) falls back to the container port; a different port without discovery is a non-retryable `BadWaitResult` (cannot happen with this code).
  - `healthOptions()` unchanged, so `TestDeployingStaleWindowExceedsDeployPhase` is unchanged. Worst-case overrun of one poll past the health deadline: probe (~2 s + docker) + `ListeningPorts` (≤ 15 s) + interval, well inside `healthStartToClose` (11 min) for the 600 s maximum.
- Replay: `recordedHistory` → `testdata/deploy_history_port_discovery.json`, recorded with `E2E_PROJECT=t9e2e E2E_TEMPORAL_PORT=45233 scripts/e2e-temporal.sh --record` (e2e PASS, workflows 25.9 s, outbox 3.5 s; its Temporal container removed). It holds the `build-info` and `port-discovery` markers (version 1) and `WaitHealthy` → `{"Port":3000}`. `replayedHistories` now lists all three files; none of the old ones was re-recorded. The script's header comment names the new file.
- Tests:
  - `TestWaitHealthy` (result `{Port: 3000}`; a non-`ErrNoAnswer` failure keeps its cause).
  - `TestWaitHealthyDiscovery` (8 rows, real Postgres for the warning): expected answers (no listing); one other port answers → 3000, warning returned and stored; expected listed but closed plus one other → 3000; two others → error with `[3000 4000]` and "choose one"; none → "none (…0.0.0.0…)"; a silent listed port → `[3000]`; listing fails → "unknown", the cause not in the error; no discovery → no `ListeningPorts` call and no "listening" in the error. No warning is stored on any failure.
  - `TestWaitHealthyDiscoveryTiming`: no listing before `DiscoverAfter`; a 50 ms health timeout still discovers (half-timeout cap); a listing error logs WARN with `deploymentId`/`serviceId`.
  - `TestDeployRoutesToTheDiscoveredPort` (Temporal test env, real `RunContainer` and `WaitHealthy` on the fake runtime, real Postgres): an `app` told `PORT=8080` that listens on 3000 → `WaitInput.Discover`, route port 3000, `MarkDeployed` port 3000, the warning stored.
  - `TestDeployPortDiscoveryScope` (9 rows): `Discover` true for `app`/`image` without a target port, false with a target port, for `nodejs`, `docker`, `redis`; the returned port reaches the route and `MarkDeployed`; an empty result falls back; a different port without discovery fails before the route.
  - Fakes: `fakeDocker` gains `open`/`listening`/`listenErr`; `fakeActs.WaitHealthy` (e2e) and every `WaitHealthy` mock in `deploy_test.go` return `WaitResult`.
- `.claude/CLAUDE.md`: health check and discovery paragraph (scope, timing, the hardened probe container, loopback skip, warning text, error text).

## Real check (throwaway stack)

Scratch script modelled on `scripts/smoke-worker.sh` and `task-8-verifier.md`: compose project `t9pd` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev server, registry:2), loopback ports 45001–45432 (registry `127.0.0.1:45001`, nginx `45080`, Temporal `45233`), tmpfs data, scratch `.env` (`APP_ENV=development`, `BUILDER_NAME=t9pdbuilder` (new), `REGISTRY_HOST=localhost:45001`, `HEALTH_TIMEOUT_SECONDS=40`, `LEGACY_VOLUME_ROOT=off`), `migrate up` on the throwaway Postgres only, worker binary from `0102400` under `env -i`. Five `app` services seeded by SQL, one deployment + `deploy.requested` each, no service env.

**Deviation 5:** the plan's `ignores-port` fixture is not in a public repo (creating one is an external action). Instead: a prebuilt `nginx:alpine` image (listens on 80, ignores `PORT`) and the existing public fastapi fixture (`infra-pilot-fixture-fastapi`, Railpack) with a dashboard `startCommand` that ignores `PORT`. The Part 1 gate still deploys `ignores-port` itself.

| | Service | Result |
|---|---|---|
| R1 | `app`, deployment image `nginx:alpine`, no target port | `deployed`, `containerPort` **80**, warnings: Task 8's EXPOSE warning and `App listens on port 80, not $PORT (8080); routed to 80. Set Target port to 80 in Settings to silence this.`; route `http://cp-<R1>:80`; HTTP 200 through nginx. Worker: `routing to the discovered port … expected=8080 port=80` ~19 s after start |
| R2 | same image, `targetPort = 80` | `deployed`, port 80, warnings `[]` (no discovery); HTTP 200 |
| R3 | fastapi, `startCommand = uvicorn main:app --host 0.0.0.0 --port 8000` | `deployed`, builder `railpack`, port **8000**, discovery warning only; route `…:8000`; HTTP 200 |
| R4 | fastapi, `--host 127.0.0.1 --port 8000` | `failed`, no warning. `WaitHealthy` error: `health check failed: nothing answered on port 8080 within 40s; listening ports: none (the app must listen on 0.0.0.0, port 8080 from the PORT variable; a server bound to localhost cannot be reached)` |
| R5 | fastapi, `python -m http.server 7000 & uvicorn … --port 8000` | `failed`. Error: `health check failed: nothing answered on port 8080 within 40s; listening ports: [7000 8000] (set Target port in Settings to choose one)` |

The R4 row also proves the loopback skip on real Docker: uvicorn on 127.0.0.1 and Docker's DNS listener are both absent from the list.

The script stopped early on its own bug (it read R4's route file, which does not exist for a failed deployment, under `set -e`), after the table above was collected and before its own secret grep; the R4/R5 errors come from the worker log. The worker log redacts the database URL (`smoke:xxxxx`); no other secret was configured. The trap cleaned up: worker, `cp-<id>` containers, the compose project with its volumes, `cp-proj-<id>`, `t9pd_default`, `t9pdbuilder` and its state, the `localhost:45001/*` images, the temp dir. `docker ps -a` (names and states), volume (72), network (11) and image (15) counts and `docker buildx ls` before vs after: identical. `cp_*`, `cp-builder` and the dev DB/Redis untouched.

## Checks

From `control-plane-go/`, each in the background:
```
go test -race -count=1 -p 2 ./internal/workflows/   ok  infrapilot/internal/workflows  8.101s
go test -race -count=1 -p 2 ./internal/runtime/     ok  infrapilot/internal/runtime    72.086s
go test -count=1 -run Replay -v ./internal/workflows/   3 histories PASS
go test -count=1 ./cmd/worker/                      ok
E2E_PROJECT=t9e2e E2E_TEMPORAL_PORT=45233 scripts/e2e-temporal.sh --record   e2e: PASS
go vet ./...                                        exit 0
golangci-lint run ./internal/workflows/... ./internal/runtime/...   0 issues.
gosec -quiet -exclude=G204 ./internal/runtime/... ./internal/workflows/...   exit 0, no output
```

## Not done here (carry or out of scope)

- Task 6 PROD-1 ("Task 9's Dockerfile parse"): this task has no Dockerfile parse (discovery reads sockets, not the Dockerfile), so the `ARG K` hint stays with its other owner (Task 7 / Task 12 per the plan text). Not touched.
- Task 10 STAFF-1 (b): the health-check failure is not written as a tenant-visible `[error]` line here; Task 10 adds fixed-text `[error]` lines for deploy-phase failures and should include this one (the error holds ports and fixed words only, so it can go out as is).
- Task 12: show the discovery warning (amber, insertion order, per Task 8 Product).

## Needs CTO

1. Loopback sockets are excluded from the listening-port list (deviation 1). Needed for discovery to work at all (Docker's DNS listener), but it means the timeout error cannot say "the app listens on 127.0.0.1:8000"; it gives the localhost hint whenever nothing is reachable instead. Conservative alternative (not built): return loopback ports separately for the error text, excluding only `127.0.0.11`.
2. Discovery runs for an `image` service too (plan: "app/image"). An image service's own port is unknowable without EXPOSE, so this is the intended rescue; noted because Part 2 Task 7 builds image services.
3. A discovered port is not remembered: every deploy of a service that ignores `PORT` waits ~10 s and re-discovers, and gets the warning again. Railway-like behaviour would be the same; saving the port as `targetPort` automatically would be a behaviour change the owner did not ask for.

## Reviewers, look hard at

- `Docker.ListeningPorts` argv: `--network container:<name>` joins a tenant namespace; confirm nothing else is shared (no pid/ipc), the command is constant, and the output bound (runner 1 MiB, parser 64 ports, 15 s).
- `ParseProcNetTCP`'s host-byte-order decode (`binary.NativeEndian`): correct on amd64/arm64 (both little endian, the only worker platforms); the tests use little-endian strings.
- `deploy.go` `waitHealthy`: the old branch must be byte-for-byte the old command sequence; the port used for route and `MarkDeployed` must be the same variable; `BadWaitResult` happens before `routeAttempted`, so the cleanup is the `default:` branch.
- `WaitHealthy` time budget at `HEALTH_TIMEOUT_SECONDS=600` with discovery on (one extra `ListeningPorts` per poll after 10 s).

## Fix round 1

Reviews: Product (CHANGES REQUESTED: PROD-1..4), Staff (CHANGES REQUESTED: STAFF-1..6), Security (FINDINGS: SEC-1..3, low/info), Verifier (PASS, VER-1). One commit (user rule): `86466d0` (squashed into `92c9811`) `fix(go): Plan 4 Task 9 fix round 1 (PROD-1, PROD-2, PROD-3, STAFF-1..6, SEC-1, SEC-2, VER-1)`. This record is left uncommitted for the gate.

| Finding | Change |
|---|---|
| PROD-1 | Warning is now exactly `App listens on port <p>, not on PORT=<e>; traffic was routed to <p>. Set Target port to <p> in Settings to make this permanent.` (code, `TestWaitHealthyDiscovery`, `TestDeployRoutesToTheDiscoveredPort` (exact match), `.claude/CLAUDE.md`). |
| PROD-2 (needs-CTO 1, decided) | `runtime.Listening{Ports []int; Loopback []netip.AddrPort}` from the new `runtime.ParseListening`; `ParseProcNetTCP` = `ParseListening(...).Ports` (unchanged contract). Loopback sockets (127/8, `::1`, mapped loopback, shown unmapped) are listed apart, sorted, deduplicated, capped at 64; only Docker's DNS address `127.0.0.11` (also `::ffff:127.0.0.11`) is dropped. `Docker.ListeningPorts` returns `Listening`. Loopback addresses are never candidates. Failure texts (Product D3): only loopback → `; the app listens only on 127.0.0.1:8000, [::1]:8000, which cannot be reached from outside the container. Listen on 0.0.0.0, port 8080 from the PORT variable.` (at most 3 addresses, then `and N more`); nothing → `; nothing is listening. The app may have exited or still be starting; check the deploy logs. It must listen on 0.0.0.0, port 8080 from the PORT variable.` When reachable ports exist, loopback is not appended (Product: optional). |
| PROD-3 | `unknown` → `; could not read the app's ports (the container may have stopped; check the deploy logs)`; lists written `3000, 4000`; a single listed port → `; listening ports: 3000; port 3000 is open but did not answer`. |
| PROD-4 | Carry-forward to Task 12 (plan text). |
| STAFF-1 / SEC-1(a) | A round whose listing contains the expected port does not discover (and resets the candidate). Test rows: expected listed and closed + one other open → keeps waiting, error lists `3000, 8080`; expected listed, opens on a later probe → 8080, no warning. Mutation (the old "delete expected, one other" rule) fails both rows. |
| STAFF-4 / SEC-1(c) | The same single candidate must appear in two consecutive listings before it is probed and routed. `TestWaitHealthyDiscoveryNeedsTwoAgreeingListings` (listings `[3000] [] [3000] [4000] [3000] [3000]` → routed after the 6th); every routed row asserts ≥ 2 listings. Mutation (route on first sight) fails both. SEC-1(b) (skip debugger ports) not done: (a)+(c) cover the slow-start case; noted for the CTO if wanted. |
| STAFF-3 | A listing failure is logged at WARN once per `WaitHealthy`, later ones at DEBUG (test: 1 WARN over ≥ 3 failed listings). After a failed listing `Docker.IsRunning` (added to `ContainerRuntime`) is asked; not running in two consecutive rounds ends the wait at once with `health check failed: the app's container stopped before anything answered on port 8080. The app may have crashed or exited; check the deploy logs.` (two, not one, so a `--restart` bounce between rounds does not end it). |
| STAFF-2 / SEC-2 | `Probe` has its own 10 s timeout (`probeTimeout`, test via `deadlineRunner`). Heartbeats: top of each round, before the discovery round, after `ListeningPorts`, before the after-deadline listing. Per-step budget against the 30 s heartbeat timeout: longest step between heartbeats is `ListeningPorts` (≤ 15 s) plus `IsRunning` (one `docker inspect`), or the candidate `Probe` (≤ 10 s) then the next round's expected `Probe` (≤ 10 s) + the 2 s interval: ≤ 22 s worst case. StartToClose unchanged (600 s + one round ≤ ~40 s < 11 min). |
| STAFF-5 | `TestDeployOldWorkerWaitHealthyFallsBack`: an error-only function registered as activity `WaitHealthy` (`DisableAlreadyRegisteredCheck`, mocks via the new `mockActivities(..., skipWait)`) → no payload → route and `MarkDeployed` on the container port. The `TestDeployPortDiscoveryScope` row is renamed "zero result"; the guard comment cites the SDK behaviour and the test. |
| STAFF-6 | `binary.LittleEndian` with the "every supported Docker host is little endian" comment; comment reflow; `list` comment says "logged with the IDs"; `WaitResult.Warning` documented as informational. |
| VER-1 | `TestDeployPortDiscoveryOldBranch`: `OnGetVersion("port-discovery", …).Return(DefaultVersion)` for an `app` job; asserts the `WaitInput` is exactly `{Network, Host, Port}` (no `Discover`, no IDs) and route and stored port equal `RunResult.ContainerPort` (3000) although the activity returns 4000. Mutations applied and reverted: M4b (old branch sets `Discover=true`) fails at `deploy_test.go:1208` (input has `Discover:true`); M4c (old branch returns port 0) fails at `:1211` (`route 0 stored 0`). |
| SEC-3 (info) | Carry-forward note in Task 12's list; busybox digest pin stays on the backlog (P1 T16 SEC-3). |
| Carry-forwards | Plan text: Task 10 (one fixed-text `[error]` line for a failed health check, the Task 9 sentences only, never the docker-error variant: Product's "the health probe could not run" sentence instead); Task 12 (warnings amber as stored in insertion order, PROD-4 button, Target port help sentence, last `[error]` line in the failed view, SEC-3 note). As-built note updated. |

No workflow code path changed shape: `deploy.go` changed only in a comment, so no new `GetVersion` and no new history; the three histories replay. Activity inputs/outputs unchanged (`runtime.Listening` is internal to the activity).

Checks (from `control-plane-go/`, background):
```
go test -race -count=1 -p 2 ./internal/workflows/   ok  infrapilot/internal/workflows  10.134s (incl. replay of the 3 histories)
go test -race -count=1 -p 2 ./internal/runtime/     ok  infrapilot/internal/runtime    97.229s (incl. the real-Docker integration test)
go test -count=1 ./cmd/worker/                      ok  infrapilot/cmd/worker          0.949s
go vet ./...                                  exit 0
golangci-lint run ./internal/workflows/... ./internal/runtime/...   0 issues.
gosec -quiet -exclude=G204 (same packages)    exit 0, no output
```
Not re-run: the throwaway-stack real check (the routing path is unchanged; the texts and the two-listing rule are covered by the fake-runtime tests and the runtime integration test, which now also asserts `Loopback == [127.0.0.1:9229]` on real Docker).

## Fix round 2

Review: `task-9-round2.md` (Security + Staff, CHANGES REQUESTED: R2-1 medium, R2-2/R2-3 low, R2-4 info). One commit: `8f6b3e0` (squashed into `92c9811`) `fix(go): Plan 4 Task 9 fix round 2 (R2-1..R2-4)`. Record left uncommitted.

**Correction to round 1's STAFF-3 row:** as built in `86466d0` (squashed into `92c9811`), the early stop relied on `IsRunning`, which stays `true` through a `--restart unless-stopped` crash loop (reviewer's throwaway check: Running true 12/12, RestartCount 1→7). So in round 1 it fired only for a removed or explicitly stopped container, not for the "app crashes on start" case. Round 2 fixes the behaviour (R2-2 below).

| Finding | Change |
|---|---|
| R2-1 | `waitState.portBound`: the expected port counts as bound when it is in the reachable list **or** in `Loopback`, so such a round does not discover. `healthError` checks this before the port lists: when PORT itself is on loopback (and not reachable) it says `; the app listens on 127.0.0.1:8080, which cannot be reached from outside the container. Listen on 0.0.0.0, port 8080 from the PORT variable.` (only the loopback addresses with that port, at most 3). Test row "PORT on loopback, one public port" (loopback `127.0.0.1:8080`, `127.0.0.1:9229`; public 9100 open) → no route, no warning, that text. Mutations: guard back to the reachable list only → row fails; text branch disabled → row fails. |
| R2-2 (behaviour fixed, the reviewer's optional path) | New `runtime.Docker.State(ctx, name) (ContainerState{Exists, Running, Restarting, RestartCount}, error)`: one `docker inspect -f '{{.State.Running}} {{.State.Restarting}} {{.RestartCount}}'`, 10 s timeout, missing container = `Exists:false` without error, malformed output = error (quoted, capped). It replaces `IsRunning` on `ContainerRuntime` (`IsRunning` itself is unchanged for its other callers). Every discovery round now inspects the container, listing success or not: down = gone, not running, restarting, or a restart count above the highest seen (the container is new, so any restart counts). Down in two consecutive rounds ends the wait with `health check failed: the app's container stopped or keeps restarting before anything answered on port 8080. The app may have crashed or exited; check the deploy logs.` A failed inspect counts as not down. A single restart followed by a stable count does not stop the wait. Comments and `.claude/CLAUDE.md` updated. Tests: `TestContainerState` (argv, parse, missing, malformed rows, daemon error, unsafe name); the real-Docker integration test now also runs a crash-looping busybox (`sleep 1; exit 1` under the run spec's restart policy) and sees `RestartCount ≥ 2` or `Restarting`, and a missing container as `Exists:false`. |
| R2-3 | `TestWaitHealthyStopsOnlyAfterTwoDownRounds` (State sequences): down,down → stop after exactly 2 `State` calls; up,down,down → after 3; gone → 2; restarting → 2; running with RestartCount 1 then 2 → 2; alternating down/up → no early stop (timeout error); one restart then stable → no stop. Mutations: `>= 2` → `>= 1` fails 3 rows (and more); ignoring the restart-count growth fails the crash-loop row. |
| R2-4 | `waitState.probed` records candidate ports that were probed. "port X is open but did not answer" only when X is the expected port or was probed; otherwise just `; listening ports: X`. `TestWaitHealthyErrorNamesOnlyProbedPortsAsSilent` (both forms); mutation (always print) fails it. |

Heartbeat budget unchanged in shape: one more docker step per round (`State`, ≤ 10 s) with a heartbeat after it; the longest gap is still one `ListeningPorts` (≤ 15 s). StartToClose: one extra ≤ 10 s step per round past the deadline, still far inside 11 min. No workflow code, activity input or output changed; replays pass.

Checks (from `control-plane-go/`, background):
```
go test -race -count=1 -p 2 ./internal/workflows/   ok  infrapilot/internal/workflows  8.035s (incl. 3 replays)
go test -race -count=1 -p 2 ./internal/runtime/     ok  infrapilot/internal/runtime    73.261s (incl. the real-Docker crash-loop check)
go test -count=1 ./cmd/worker/                      ok  infrapilot/cmd/worker          0.620s
go vet ./...                                        exit 0
golangci-lint run ./internal/workflows/... ./internal/runtime/...   0 issues.
gosec -quiet -exclude=G204 (same packages)          exit 0, no output
```
Left for the CTO: SEC-1(b), the debugger-port deny-list (unchanged since round 1).
