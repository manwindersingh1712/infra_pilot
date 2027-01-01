# Plan 4 Task 10: Staff review

Scope: commit `519eb9a` (squashed into `c1523ec`) (HTTP health checks, restart policies, pre-deploy commands), against the plan's Task 10 text with its carry-forwards (Task 5 STAFF, Task 8 STAFF-1 (b) / STAFF-6, Task 9 `[error]` line), CTO-6 in `decisions.md`, and the Engineer record `review/plan4/task-10.md` (deviations 1-5, needs-CTO 1-6). Read-only review; nothing committed.

## Checks run (from `control-plane-go/`, logs in the session scratchpad)

```
go build ./... && go vet ./internal/... ./cmd/...                         ok
golangci-lint run ./internal/{runtime,workflows,worker/build,api,logs}/... 0 issues
go test -short -count=1 -p 2 ./internal/workflows/ ./internal/runtime/ ./internal/worker/build/   ok / ok / ok
go test -count=1 -run Replay -v ./internal/workflows/                     4 histories PASS
```

Throwaway containers only (busybox:1.36, `--rm`, named `t10staff-*`); the dev stack was not touched:
- `wget -q -T 2 --spider` sends `GET /health HTTP/1.1` (so CLAUDE.md's "HTTP GET" is right and an app that only routes GET passes).
- `docker run --rm --entrypoint sh busybox:1.36 -c 'echo SECRET_SENTINEL_XYZ >&2; exit 125'` → docker exits **125** and the sentinel is on stderr (basis of STAFF-1).

## Verified, no finding

- **`GetVersion("predeploy")` placement.** Called once, unconditionally, right after `EnsureNetwork` and before the managed branch, so every new run (managed too) records the marker at a fixed point. A history without the marker returns `DefaultVersion` without consuming an event; the old branch skips `PreDeploy` and leaves `WaitInput.Path`/`Timeout` empty, which is exactly the pre-Task-10 command sequence (`TestDeployPreDeployOldBranch`). A run upgraded while blocked before `EnsureNetwork` completes takes version 1 from there on, which is correct. (Strictly, `Path`/`Timeout` are activity input and would replay without a version; gating them is harmless and keeps old runs' behaviour stable.)
- **New history.** `testdata/deploy_history_predeploy.json` is a new file (no old history modified in the commit: `git diff 92c9811 519eb9a --stat -- testdata` (squashed into c1523ec) lists only it). It holds the `build-info`, `predeploy` and `port-discovery` markers (all version 1) and the sequence LoadJob, Claim, BuildImage, MarkBuilt, ClaimDeploy, EnsureNetwork, **PreDeploy (maximumAttempts 1, heartbeat 60 s)**, RunContainer, WaitHealthy, SwitchRoute, MarkDeployed, RetirePrevious, StartLogStream. The recorded StartToClose values read 600 s because the e2e run's `WorkflowExecutionTimeout` is 10 min and the server clamps activity timeouts to it (the older histories show the same); replay does not compare timeouts. All four histories replay.
- **Options.** `preDeployOptions()` = 1 attempt, StartToClose 15 min, HeartbeatTimeout 1 min, WaitForCancellation, no ScheduleToClose; pinned by `TestActivityOptions`. `keepAlive` beats every 20 s, well inside the 1 min heartbeat timeout, and also delivers cancels. The two additions over CTO-6 are justified (a lost worker fails the step in a minute; a teardown's cancel waits until `RunOnce` removed its container, and `CancelServiceDeploys` already waits for the deploy workflow to close).
- **Staleness.** `PreDeploy` is in `TestDeployingStaleWindowExceedsDeployPhase`: 3h28m50s + 15m = 3h43m50s < 4 h; `TestWorstCaseHelper` pins 15 min. Margin left: 16m10s.
- **Failure cleanup, the planned case.** A failed `PreDeploy` returns before `st.routeAttempted`, so the `default:` branch runs `MarkFailed` and `RemoveContainer cp-<id>` (absent, a no-op); no `RevertRoute`, no retire (`TestDeployPreDeployFailureKeepsTheOldDeployment`). The worker-loss case is STAFF-2.
- **Shared env/port helper (Task 8 STAFF-6).** `appEnv` is the old inline code moved verbatim (NODE_ENV rule, `appContainerPort`, `PORT`, owner's variables merged last). `RunContainer`'s `if legacy` → `if appPort == 0` is equivalent, since `appContainerPort` never returns 0 for a non-legacy service. `PreDeploy` fails `invalid_port_variable` / `invalid_target_port` / `InvalidSpec` before pulling or running. `containerLabels` shared; the `cp.serviceId` label means a teardown's `RemoveServiceContainers` removes a leftover `cp-pre-*` (the only label-based listing in the code base, so no other path mistakes a `cp-pre-*` container for an app container).
- **Restart mapping.** `always` → `unless-stopped`, `never` → `no`, `on_failure`/`""` → `on-failure:N` (default 10, `min(N,100)`), `N <= 0` → `no`; databases always `unless-stopped`; `RunSpec.Restart` validated by regex (`on-failure:1..100`), `""` keeps `unless-stopped` for any caller that does not set it. Deviation 2 (`0` → `no`) is right: moby's restart manager only stops when `max != 0 && count >= max`, so `on-failure:0` is unlimited. svcconfig bounds `restartMaxRetries` to 0..100, so the clamp is defence in depth.
- **Health timeout precedence.** Workflow sets `WaitInput.Timeout` only for a positive `healthcheckTimeout` on non-managed services; the activity uses it over `HEALTH_TIMEOUT_SECONDS`, both capped at 600 s; `DiscoverAfter` is capped at half of the effective timeout; `healthStartToClose` (11 min) still covers the cap. svcconfig bounds `healthcheckTimeout` to 1..600, so no Duration overflow is reachable. `TestHealthTimeout` covers 30 s honoured, 900 s → 600 s, global capped.
- **`HTTPProbe`.** One argv URL with a fixed authority, path re-validated (printable ASCII, no spaces, `/`-prefixed, ≤ 512 bytes), port range-checked, read-only nobody probe; exit 1 with `server returned error: HTTP/x NNN` → `HTTPStatusError{Code}`, other exit 1 → `ErrNoAnswer`, anything else is the probe's own failure and reaches the tenant only as `msgHealthProbeBroken`.
- **`RunOnce` writer design (deviation 1).** Passing an `io.Writer` keeps `runtime` free of the build sink and matches `RunStream`; values only in the 0600 env file; no alias/port/volume; timeout and cancel remove the container under `WithoutCancel` + 30 s. Good shape.
- **`[error]` line sources.** Health-check failures: the tenant line is the error's own text only when it is built from ports, loopback addresses, the owner's path and fixed words; the docker-error variant always becomes the fixed sentence (`TestWaitHealthyFailureLine`, mutation recorded by the Engineer). `RunContainer`'s non-retryable `InvalidPortVariable`/`InvalidTargetPort`/`InvalidSpec` write fixed sentences. Nothing writes when the activity was cancelled.
- **Docs.** `.claude/CLAUDE.md` deploy flow, health check, restart policy (with the behaviour change), pre-deploy argv and the log section match the code, except STAFF-4 and the worker-loss gap of STAFF-2. The CLAUDE.md "HTTP GET" claim holds (checked above).

## Findings

```
[STAFF-1] severity: high
where: control-plane-go/internal/runtime/oneshot.go:107-110 (RunOnce, `case xe.Code == 125`)
problem: Exit 125 is treated as "docker's own failure, so this stderr is docker's", but `docker run` (attached, no -d) exits with the container's own exit code, so a pre-deploy command that exits 125 is indistinguishable from a docker failure. RunOnce then returns `docker run: exit status 125: <xe.Stderr>`, where xe.Stderr is the last 2,000 chars of the CONTAINER's stderr, unscrubbed (the scrubber sits only on the `out` writer). PreDeploy returns that error unchanged (`case err != nil: return err`).
evidence: `docker run --rm --entrypoint sh busybox:1.36 -c 'echo SECRET_SENTINEL_XYZ >&2; exit 125'` → exit 125, sentinel on stderr. `exitError` (exec.go:246) fills ExitError.Stderr from the stderr tail; RunStream tees the container's stderr into it. The error lands in Temporal history (ActivityTaskFailed / WorkflowExecutionFailed, visible in the Temporal UI) and in the worker log via the SDK's `logger.Error("Activity error.", ..., tagError, err)` (sdk v1.49.0 internal_task_handlers.go:2501). So `sh -c 'echo "$DATABASE_URL" >&2; exit 125'` (or any migration tool that happens to exit 125 after printing a connection string) puts a plaintext variable value in the operator's logs and in history, contradicting "the error never holds the container's output" (oneshot.go doc) and the plan's "never put in an error". It also gives the tenant the wrong sentence ("could not be started on the server; this is not a problem with your app"). The test rows (oneshot_test.go:79, 188; predeploy_test.go:149) only cover a docker-authored 125.
fix: Smallest: never put xe.Stderr into the error (return `docker run: exit status 125` alone; docker's own text already reached the scrubbed tenant log through `out`, and the operator can find it there or re-run). Better: split the run into `docker create --rm ...` (its exit code and stderr are docker's alone) and `docker start -a <name>` (its exit code is the container's), so 125 from the command is reported as `predeploy_failed: exit 125` with the right sentence. Add a test row: container exits 125 with a sentinel on stderr → the sentinel is not in the returned error.
```

```
[STAFF-2] severity: medium
where: control-plane-go/internal/workflows/deploy.go:144-170 (DeployWorkflow default cleanup) and :223-230 (PreDeploy call)
problem: If the worker dies (or is restarted/upgraded) while the pre-deploy command runs, the `cp-pre-<id>` container keeps running: killing the docker client does not stop it, and the 10-min cap is enforced only by the dead worker's RunOnce. The heartbeat timeout (1 min) fails the activity, the default branch marks the deployment failed and removes `cp-<id>` only. The orphan migration then runs with no time limit, and a redeploy (the obvious next click after "failed") starts a second migration against the same database while the first is still going. Only a teardown (label `cp.serviceId`) ever removes it; there is no reconciler yet.
evidence: deploy.go default branch removes `ContainerName(deploymentID)` only; `PreDeployContainerName` is referenced only in predeploy.go:134 and names.go. CLAUDE.md says "A timeout or cancel removes the container", which is true only while the worker that started it lives.
fix: Set a stage flag before scheduling PreDeploy (e.g. `st.preDeployStarted = true`) and, in the `default:` branch, when it is set, also run `RemoveContainer(PreDeployContainerName(deploymentID))` on the disconnected cleanup context. This changes commands only on the failure path of version-1 runs, none of which exist outside dev yet (the recorded history is a success path, so replay is unaffected). Add a workflow test: PreDeploy fails with a heartbeat timeout → steps end with `failed`, `remove:cp-pre-d1`, `remove:cp-d1`. Mention the worker-loss case in CLAUDE.md.
```

```
[STAFF-3] severity: low
where: control-plane-go/internal/workflows/predeploy.go:157-160, 108-109
problem: The 10-min command cap starts after the Pull, which has no own bound inside the 15-min StartToClose. A slow pull (> 5 min) plus a long command reaches the activity deadline first: the ctx deadline fires, RunOnce removes the container and returns ctx's error, and PreDeploy's `ctx.Err() != nil` case writes nothing, so the tenant's log ends at "[info] Running the pre-deploy command." with no [error] line, and Temporal shows a StartToClose timeout rather than predeploy_failed.
fix: Bound the command by what is left: `timeout = min(a.preDeployTimeout(), time.Until(deadline) - 30s)` from `ctx.Deadline()` (refuse to start with a fixed [error] line when too little is left), so the ErrRunOnceTimeout branch and its sentence always win the race.
```

```
[STAFF-4] severity: low
where: control-plane-go/internal/workflows/predeploy.go:113-114; .claude/CLAUDE.md (Logs paragraph)
problem: The same failure writes to different sources depending on the step: `invalid_port_variable` / `invalid_target_port` / `invalid_spec` from RunContainer go to `system`, from PreDeploy (which now fails first whenever a command is set) to `predeploy`. CLAUDE.md says these lines are written "as source `system`", which is wrong for the PreDeploy case.
fix: Pick one rule (see needs-CTO 2 below) and make the code and CLAUDE.md say it; my suggestion is `system` for every Infra Pilot deploy-phase sentence whose cause is the service's variables/settings, `predeploy` only for the command's own lines.
```

```
[STAFF-5] severity: low
where: control-plane-go/internal/workflows/deploy_predeploy_test.go
problem: No workflow-level test of a cancel (teardown) while PreDeploy runs: that WaitForCancellation holds the workflow until the activity returns, then the default branch (MarkFailed, RemoveContainer) runs on the disconnected context and no route/revert happens. Also nothing covers PreDeploy failing by timeout (heartbeat/StartToClose) at workflow level, which is where STAFF-2 hides.
fix: Add a test-env case that cancels the workflow during a blocking PreDeploy mock and asserts the step list; add the heartbeat-timeout case with STAFF-2's fix.
```

```
[STAFF-6] severity: low
where: control-plane-go/internal/workflows/predeploy.go:126-147 with deploy.go preDeployOptions
problem: MaximumAttempts 1 (CTO-6) also covers everything before the command starts: `decryptedEnv` (Postgres), `Docker.Pull` (registry). A transient registry or DB blip now fails the whole deploy, while RunContainer retries the same Pull 3 times. Retrying these is safe because the command has not run.
fix: Either accept it (record it as a known trade-off of CTO-6) or retry the Pull inside the activity a couple of times with a short backoff, inside the 15-min budget (5 min left after the 10-min command cap). Not a blocker.
```

Informational (for Security, not counted): the command is one argv element of the worker's `docker run`, so while it runs it is visible in the worker host's process list (`ps`) and `docker inspect cp-pre-<id>` (Cmd), next to its presence in Temporal history (needs-CTO 4). A command with an inline secret (`DATABASE_URL=... npx prisma migrate deploy`) is exposed there; variables are not.

## Opinions on needs-CTO 1-6

1. **Pre-deploy output in every environment: agree.** It is output of the tenant's own container on the tenant's own network, the same trust level as the app's stdout/stderr that production already serves; `BUILD_LOGS`/SEC-5 are about BuildKit/`prepare` egress, which this path does not use. Hiding a failed migration's error from its owner would make the feature unusable. Keep the scrubber on it.
2. **`[error]` sources: keep three sources, but make the rule uniform.** Infra Pilot's own deploy-phase sentences caused by variables/settings or the health check under `system` (from whichever activity), the command's output and its `[info]`/exit/timeout lines under `predeploy`, build lines under `build`. Task 12 then reads the last `[error] … [code]` line (Infra Pilot lines all end with a bracketed code) across `build`, `predeploy` and `system`; the tag is what distinguishes our line from a tenant's own `[error]` text in the unprefixed predeploy output. Collapsing everything into `build` would put deploy-phase lines under the summary filter's rules and mislabel them.
3. **`--entrypoint sh`: accept for now, and say it.** Railpack images have no meaningful ENTRYPOINT, and for Dockerfile images an ENTRYPOINT that is a binary (`node`, `python`) would swallow `sh -c` if we kept it. Document "the pre-deploy command runs with `sh -c` and skips the image's ENTRYPOINT", and make exit 127 helpful in the tenant line ("the image may lack /bin/sh or the command") rather than a bare code. Revisit only if Railway parity on ENTRYPOINT is confirmed to differ.
4. **Commands in history: Security's call; Staff view:** this task adds one more Job copy (`PreDeployInput.Job`) per deploy with a command, a few KiB, so history size is not the issue; stripping is all-or-nothing across `LoadJob`, `BuildOutput.Settings`, `RunInput`, `MarkBuiltInput.Info` and now `PreDeployInput`, and should be a single follow-up task if Security wants it, not partial here.
5. **`restartMaxRetries = 0` → `no`: agree** (docker's `on-failure:0` is unlimited; "0 retries" meaning "restart forever" would be a surprising inversion). The UI copy should say "0 = never restart".
6. **Docker's client messages in the tenant's `predeploy` log: acceptable**, they pass through the same scrubber and name only the image/container. But note STAFF-1: the reverse direction (container output into the docker-error path) is the real leak and must be fixed.

## Result

RESULT: CHANGES REQUESTED (1 high, 1 medium, 4 low)

STAFF-1 and STAFF-2 should be fixed in this task's fix round; STAFF-3 to STAFF-6 can be fixed with them or recorded in the backlog.
