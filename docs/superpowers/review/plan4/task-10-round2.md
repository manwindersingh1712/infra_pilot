# Plan 4 Task 10: Security + Staff review, round 2

Reviewer: combined Security + Staff (briefs `docs/superpowers/agents/security.md`, `staff.md`). Scope: fix commit `98e4bf0` (squashed into `c1523ec`) against the round-1 records (`task-10-security.md`, `task-10-staff.md`, `task-10-product.md`, `task-10-verifier.md`) and the "Fix round 1" table in `task-10.md`. Read-only review; nothing committed.

## Checks run

From `control-plane-go/`, in the background, logs in the session scratchpad (deleted afterwards):

```
go test -race -count=1 -p 2 -run 'RunOnce|HTTPProbe|Sweep|DockerIntegrationRunOnce|RunRestart' ./internal/runtime/   ok  22.3s (incl. real-Docker TestDockerIntegrationRunOnceAndHTTPProbe)
go test -race -count=1 -p 2 ./internal/workflows/                                                             ok   9.8s (incl. 4 replays)
go test -race -count=1 -run Sweep ./cmd/worker/                                                               ok   1.4s
git diff 519eb9a 98e4bf0 --stat -- internal/workflows/testdata                                                (empty: no history re-recorded)
```

Throwaway Docker checks (busybox:1.36, label `t10r2`, removed; dev stack and other agents' containers untouched; afterwards no `t10r2`, `cp-it-*` or `cp-probe-*` container left):

1. `docker create --entrypoint nosuchbin-xyz busybox:1.36 -c …` then `docker start`: **exit 1**, stderr `Error response from daemon: … exec: "nosuchbin-xyz": executable file not found in $PATH` + `failed to start containers: …`. `docker inspect`: `created 127`. `docker logs -f` exit 0 (nothing). **`docker wait` prints `127`.**
2. `create --entrypoint sh … -c 'echo out; echo err >&2; exit 125'`, `start`, `logs -f`: `out`, `err`, logs exit 0; `wait` → `125`.
3. A running container removed by `docker rm -f` from elsewhere while `logs -f` / `wait` follow it: logs exit 0, **`wait` prints `137`**.

Temporal SDK v1.49.0 (`internal_task_handlers.go:2597`, `Heartbeat` at 2186): the heartbeat throttle is 0.8 × HeartbeatTimeout (capped by `MaxHeartbeatThrottleInterval`, default 60 s); a successful heartbeat RPC opens a batching window of that length, and beats inside it are only buffered.

## Round-1 findings

| Finding | Status | Evidence |
|---|---|---|
| STAFF-1 / SEC-2 (exit 125 carries container stderr into the error) | **Fixed** | `RunOnce` is now create / start / `logs -f` / wait / `rm -f`. The exit code comes from `docker wait` (check 2: 125 is the command's); the `logs -f` error is discarded, so its stderr tail (= container stderr) never reaches an error; create/start/wait errors carry only docker's text (`firstArg` names the subcommand, never the command). Test rows with a stderr sentinel; real-Docker test passes. |
| SEC-4 (docker's own messages in the tenant log) | **Fixed for create/start/wait**, residual in R2-4 | Only `logs -f` is streamed. |
| SEC-1 (dripping app keeps HTTP probes alive) | **Fixed** | `--init` + `timeout -s KILL 8 wget …`, 137/143 → `ErrNoAnswer`, named `cp-probe-<16 hex>` (crypto/rand), label `cp.oneshot=probe`, `docker rm -f` under `WithoutCancel` when the client times out or ctx ends; on every other path `--rm` removes it (and even when the worker dies the probe ends by itself within 8 s and `--rm` cleans it up). Real-Docker drip test passes. Residual budget note in R2-5. |
| STAFF-2 / SEC-3 (orphan `cp-pre-<id>` after worker loss) | **Fixed**, but the startup sweep is over-broad: R2-2 | `stage.preDeployStarted` set right before PreDeploy is scheduled; `default:` cleanup removes `cp-pre-<id>` then `cp-<id>`. Replay-safe: recorded histories are success paths (cleanup never ran); for an in-flight failure-path history the extra `RemoveContainer` has the same activity type (Temporal does not compare inputs), so at worst one extra command at the end, no nondeterminism. Env file now lives only for the `create` call (seconds), not the whole run. |
| STAFF-3 (command cap vs activity deadline) | **Fixed** | `commandTimeout = min(10 min, deadline − 30 s)`; below 30 s refuses with the server sentence + `PreDeployFailed`. `TestCommandTimeout`. |
| STAFF-4 (log source rule) | **Fixed** | Variables/settings sentences → `system` from PreDeploy too (`deployFailureLine`), command lines → `predeploy`; CLAUDE.md matches. |
| STAFF-5 (cancel / heartbeat-timeout workflow tests) | **Fixed** | `TestDeployPreDeployCancelAndHeartbeatTimeout` ends `failed, remove:cp-pre-d1, remove:cp-d1`, no run/route/revert; `TestDeployFailureWithoutPreDeployRemovesOnlyTheApp`. |
| STAFF-6 (pull not retried) | **Fixed** | `pullWithRetry`: 3 pulls, 5 s / 10 s waits, ctx-aware, strictly before `RunOnce`; the command itself is never retried. |
| OBS-1 (cancel latency) | **Partly**: R2-3 | 5 s beats, 20 s HeartbeatTimeout; see the SDK throttle. |

Sentences (PROD-1..3, checked for safety only): `humanDuration`, capitalised health line, `[hint]` lines are fixed text; the HTTP-status line carries path, port, duration and code only; no value, command or docker text reaches a tenant line.

## New findings

```
[R2-1] severity: medium (Staff; tenant-facing regression from the create/start split)
where: control-plane-go/internal/runtime/oneshot.go:116-121 (docker start error branch); predeploy.go default notice
problem: When the image has no `sh` (distroless, FROM scratch: e.g. a Go app whose migration is
  `./app migrate`), or the entrypoint is not executable, the attached `docker run` of round 0 exited
  127/126 and the tenant got "exited with code 127" plus the 127 hint written for exactly this case
  ("the image needs sh"). With create + detached start, the daemon refuses at `docker start` (exit 1,
  check 1), RunOnce returns "docker start: …", and PreDeploy writes msgPreDeployServer: "could not be
  started on the server; this is not a problem with your app. Try deploying again." That is wrong
  (it is the app's image), the retry it suggests fails identically every time, and the 126/127 hints
  are unreachable for the most likely cause of 127.
evidence: check 1: start exit 1 with the daemon text; State.ExitCode 127; `docker wait` prints 127.
fix: on a `docker start` failure that is not ctx/timeout, run `docker wait <name>` (bounded) or
  `docker inspect -f '{{.State.ExitCode}}'`; if it is 126 or 127 (the daemon's codes for
  "not executable" / "not found"), return (code, nil) so PreDeploy reports `predeploy_failed: exit 127`
  with the hint; otherwise keep the docker error. Test row: start fails + wait "127" → (127, nil);
  start fails + wait "128"/error → docker error. A real-Docker row with a missing entrypoint is cheap
  (busybox + `--entrypoint` of a missing binary, as in check 1).
```

```
[R2-2] severity: medium (Security + Staff; isolation)
where: control-plane-go/internal/runtime/oneshot.go:146 SweepOneShots (`docker ps -a --filter label=cp.oneshot`),
  cmd/worker/main.go:196-200, startup.go sweepLeftovers; CLAUDE.md "(one worker per Docker host)"
problem: The startup sweep removes every cp.oneshot container on the Docker host. "One worker per
  Docker host" holds for the production compose, but not for how this repo is run: the dev worker,
  scripts/smoke-worker.sh (builds and starts the real worker binary), scripts/smoke-prod.sh (the prod
  worker image with the host socket), and Engineer/Verifier throwaway stacks (t10pd and the like) all
  share one Docker daemon, often concurrently across agents. Starting any of them kills the other
  stacks' in-flight pre-deploy commands (a migration cut mid-run) and probes. smoke-prod.sh is
  documented as "never touches the dev stack", and the team rule is never to touch other agents'
  containers; this sweep breaks both. The victim deploy then fails with "exited with code 137" and
  the out-of-memory hint (check 3), which is misleading.
fix: scope the sweep to this stack. Preferred: list `cp.oneshot=true` containers with their
  `cp.deploymentId` label (`docker ps -a --filter label=cp.oneshot=true --format '{{.ID}} {{.Label "cp.deploymentId"}}'`)
  and remove only those whose deployment exists in this worker's database (deployment IDs are
  generated, unique across stacks; one worker per stack, so none of this stack's is live at
  startup). Alternative: a `cp.stack=<id>` label on every one-shot container, from a per-installation
  value (not the env key fingerprint: throwaway stacks may copy the dev key). Drop probes from the
  sweep: with --init + timeout 8 + --rm they end and vanish by themselves within ~8 s even when the
  worker dies. Fix the CLAUDE.md sentence accordingly. Until fixed, at least do not run a second
  worker on a host with a live stack.
```

```
[R2-3] severity: low (Staff)
where: control-plane-go/internal/workflows/deploy.go preDeployOptions (HeartbeatTimeout 20 s);
  predeploy.go keepAlive 5 s; deploy.go comment and CLAUDE.md "a cancel arrives within seconds"
problem: The SDK throttles heartbeats to 0.8 x HeartbeatTimeout = 16 s: after a successful RPC the 5 s
  beats are only buffered, so the server hears from PreDeploy every ~16 s and a teardown's cancel
  arrives after up to ~16 s, not "within seconds". The server times the activity out 20 s after the
  last heartbeat it received, leaving a 4 s margin for the next RPC; PreDeploy has one attempt, so one
  slow heartbeat RPC (Temporal on the shared Postgres under build load) fails the deploy and the
  cleanup kills a running migration. This is the tightest margin of any activity (WaitHealthy 30 s,
  others 60 s).
fix: either HeartbeatTimeout back to 45-60 s and set worker.Options.MaxHeartbeatThrottleInterval
  (e.g. 5 s) so the 5 s beats really reach the server (cancel within ~5 s, large margin), or accept
  ~16 s cancel latency with a larger timeout (e.g. 60 s). Correct the comment and CLAUDE.md.
```

```
[R2-4] severity: low (Security; residual of SEC-4)
where: oneshot.go:124 `sr.RunStream(runCtx, "", nil, out, "docker", "logs", "-f", s.Name)`; exec.go RunStream
  (cmd.Stderr = io.MultiWriter(stderr, w))
problem: RunStream merges the docker CLI's stderr into out, and `docker logs` writes the container's
  stderr to its own stderr, so the CLI's own failure text for `logs` (e.g. "Error response from
  daemon: No such container: cp-pre-…", "configured logging driver does not support reading") also
  reaches the tenant's predeploy log. No secrets, no other tenant's data; but CLAUDE.md and the
  RunOnce doc say docker's own errors never reach the tenant log.
fix: accept and reword the doc ("except a `docker logs` failure message"), or record it in
  decisions.md. Splitting is not possible on stream alone.
```

```
[R2-5] severity: low (Staff)
where: docker.go HTTPProbe timeout branch (rm under oneShotCleanupTimeout = 30 s); activities.go
  WaitHealthy "Heartbeat budget" comment
problem: The budget comment says a probe takes at most 10 s against a 30 s HeartbeatTimeout; the
  timeout path can now add up to 30 s of `docker rm -f` on a slow daemon (10 + 30 > 30). Rare and
  WaitHealthy retries, but the comment is no longer true.
fix: bound the probe's rm to a few seconds (the container removes itself anyway: --rm + timeout 8),
  or update the budget.
```

## Look-hard list: checked, no finding

- **Env file vs start:** docker reads `--env-file` client-side during `create`; `start` never needs it, so deleting it right after `create` (also when `create` was killed) has no race. The file is removed on every path past `writeEnvFile`.
- **Every exit path removes the container:** the deferred `rm -f` is registered right after `create` (before its error check), under `WithoutCancel` + 30 s: create failure (a killed create may still have created it), start failure, logs/wait failure, timeout, ctx cancel, and a panic in the activity (the SDK recovers activity panics, so defers run). A killed worker process is covered by the workflow cleanup (`cp-pre-<id>`) and the sweep (R2-2 for its scope). No `--rm` on the create, so there is no autoremove race with `docker wait`.
- **Exit codes:** from `docker wait` (125, 137 as the command's; negative or non-numeric output refused with a bounded `%.20q`). Exception: R2-1.
- **No container output in any error:** `logs -f`'s error is discarded; create/start/wait stderr is docker's; `exitError` names only the subcommand.
- **Stage flag:** set unconditionally before the PreDeploy call inside the version-1, non-managed, command-set branch; no effect on old branches or recorded histories (all 4 replay).
- **Command cap / pull retry / log-source rule / sentences:** as in the table; no value, command or docker text in any tenant line or Temporal error.
- **SweepEnvFiles:** `ReadDir` types come from lstat, so symlinks and directories are skipped; `os.Remove` unlinks and never follows; 10 min is far above the file's lifetime (seconds for `Run` and `RunOnce`); prod `/tmp` is a tmpfs inside the worker container; failures are logged, never fatal.

## Result

RESULT: CHANGES REQUESTED (critical 0, high 0, medium 2, low 3). All round-1 findings are fixed. R2-1 (start-failure classification) and R2-2 (scope the startup sweep) should be fixed in this task; R2-3 to R2-5 can go with them or to the backlog.
