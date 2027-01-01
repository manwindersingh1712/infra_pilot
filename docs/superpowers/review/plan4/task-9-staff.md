# Plan 4 Task 9 Staff review: listening-port discovery

Reviewer: Staff. Scope: `8585bfb` (squashed into `92c9811`) (parser, `ListeningPorts`, `ErrNoAnswer`), `0102400` (discovery in `WaitHealthy`, `GetVersion("port-discovery")`, replay history), record `df1e29a` (squashed into `92c9811`). Read against the Task 9 text (incl. the Task 5 carry-forwards) and `task-9.md` (deviations 1-6, needs-CTO 1-3, look-hard list).

## Commands (from `control-plane-go/`, HEAD `df1e29a` (squashed into `92c9811`))

```
go build ./... && go vet ./...                       ok
golangci-lint run ./internal/workflows/... ./internal/runtime/...   0 issues.
go test -count=1 -p 2 -run 'Replay|WaitHealthy|PortDiscovery|DiscoveredPort|ActivityOptions|StaleWindow' -v ./internal/workflows/
  ok  infrapilot/internal/workflows  3.179s  (replay: deploy_history.json, deploy_history_build_info.json, deploy_history_port_discovery.json all PASS)
go test -count=1 -run 'ParseProcNetTCP|ListeningPorts|ProbeNoAnswer|RejectsUnsafe' -v ./internal/runtime/
  ok  infrapilot/internal/runtime    6.598s  (incl. TestDockerIntegrationListeningPorts against real Docker, 6.28s)
```

Plus two throwaway Docker checks (own names, removed): `docker run --network container:<exited container> …` fails with exit 125 "cannot join network namespace of a non running container"; busybox `nc -z` to a name that does not resolve exits 1 ("bad address"). Not re-run: `-race`, the full suite, the e2e, the real check.

## What I checked

- **Determinism.** `waitHealthy` does no I/O, time or randomness; `store.IsManaged`/`IsLegacyBuildType` are pure; `GetVersion` is called before the activity and creates no command of its own. No goroutines or map iteration in workflow code.
- **Old branch is the old command sequence.** `DefaultVersion` path: same `WaitInput{Network, Host, Port}` (the three new fields are `omitempty`, so the input payload is byte-identical), same `WithActivityOptions(ctx, healthOptions())`, `.Get(ctx, nil)`, route and `MarkDeployed` get `run.ContainerPort` (returned as `port`). The pre-Task 5 and `build-info` histories replay unchanged; neither file was touched by `0102400` (`git log -- testdata/`).
- **New history.** `deploy_history_port_discovery.json` has the `build-info` marker (event 17) and the `port-discovery` marker version 1 (event 49) right before `WaitHealthy` (event 51, input with `DeploymentID`/`ServiceID`, no `Discover`: the recorded service is not app/image-without-target), result `{"Port":3000}`, then `SwitchRoute` and `MarkDeployed` with port 3000. Replay checks commands, not inputs, so the recorded run not taking the discovery branch does not weaken it: the command sequence is the same whether `Discover` is true or not. `recordedHistory`, `replayedHistories` and the e2e script header all name the new file. Carry-forward (own file, never re-record) satisfied.
- **Payload compatibility, both directions.**
  - Old (pre-Task 9) workflow code / old history on a new worker: the activity decodes a `WaitInput` without the new fields (`Discover=false`, so no discovery) and returns `{"Port":p}`, which `.Get(ctx, nil)` ignores. Fine.
  - New workflow (v1) whose `WaitHealthy` ran on an old worker: the old activity returns only `error`, so the completion has no payload. SDK v1.49.0 `decodeFutureImpl.Get` → `CompositeDataConverter.FromPayloads(nil, …)` returns nil and leaves `res` zero, so the `res.Port < 1` guard falls back to `run.ContainerPort`. Correct (read from the SDK source; see STAFF-5 on the test). JSON decode of the extra input fields on an old worker: unknown fields are ignored.
  - Rollback of the worker binary (old code replaying a v1 history): the Go SDK skips version markers in its determinism check (`skipDeterministicCheckForEvent`), so an in-flight v1 deploy would continue on old code and route/store `run.ContainerPort`, not the discovered port. Same property as `build-info`; single-VM compose replaces the worker rather than mixing, so it is informational only.
- **Route and row use one variable.** `port` from `waitHealthy` feeds `RouteInput.Port` and `DeployedInput.ContainerPort`; `RevertRoute` re-points from the stored port, so a later rollback goes to the port that answered. `BadWaitResult` is returned before `st.routeAttempted = true`, so cleanup is the "before route switch" path (mark failed, remove container). Right.
- **Scope.** `Discover = !IsManaged && !IsLegacyBuildType && TargetPort == nil` matches "app/image without an explicit targetPort"; `TestDeployPortDiscoveryScope` covers app, image, target port, nodejs, docker, redis.
- **StartToClose budget.** Worst case past the deadline: one poll of Probe + `ListeningPorts` (≤ 15 s) + the candidate Probe + 2 s interval, then, if no listing ever succeeded, one more listing (≤ 15 s): roughly 600 + 40 s, inside `healthStartToClose` (11 min). `healthOptions()` unchanged, so `TestDeployingStaleWindowExceedsDeployPhase` holds. The heartbeat budget is a separate question (STAFF-2).
- **Parser.** Decode verified by hand against the kernel format (`%08X` of each `__be32`/`s6_addr32` word read as a host integer; port `%04X` of `ntohs`): `0B00007F` → 127.0.0.11, `…01000000` → ::1, `0000000000000000FFFF00000100007F` → ::ffff:127.0.0.1, all with `binary.NativeEndian.PutUint32` at byte offset `i/2`. `Unmap().IsLoopback()` covers 127/8, ::1 and IPv4-mapped loopback; `0.0.0.0`/`::` are kept. `ParseUint(…, 16, …)` refuses signs and underscores; port 0 refused; state compared as `0A` (the kernel prints upper case). Map growth is bounded by the runner's 1 MiB stdout cap (~7k lines) before the 64-port cut. Tests cover every one of these, with a real DNS capture.
- **`ListeningPorts` argv.** Constant command, only the container name varies and goes through `checkName`; `--network container:` shares the network namespace only (no `--pid`/`--ipc`/`--volumes-from`); `--read-only`, `--user 65534:65534`, `--cap-drop ALL`, `no-new-privileges`, limits; 15 s own timeout. The integration test proves loopback and the DNS listener are left out on real Docker.
- **`ErrNoAnswer`.** Only exit 1 with a live context; Docker's 125-127 keep their error. Note that `nc` also exits 1 when the name does not resolve (the container exited and left DNS), which reads as "nothing answered": acceptable wording, but see STAFF-3.
- **Docs.** The `.claude/CLAUDE.md` paragraph matches the code (scope, 10 s / half-timeout, the probe container's hardening, loopback skip, warning text, error text). The plan's as-built note matches the record.

## Findings

```
[STAFF-1] severity: medium
where: control-plane-go/internal/workflows/activities.go:925 (discovered); activities_test.go TestWaitHealthyDiscovery row "expected listed but closed, one other"
problem: Discovery routes away from the expected port even when the listing shows the expected port listening. A LISTEN socket on a non-loopback address answers the TCP probe at kernel level, so "expected port listed but the probe failed" almost always means the app bound it between the probe and the listing (about one docker run apart). If the app also has any second listener (Node inspector, metrics, admin), "others" is exactly that one port and the deploy is routed and stored on it, with a warning that tells the owner to pin the wrong port.
evidence: others := slices.DeleteFunc(slices.Clone(ports), func(p int) bool { return p == in.Port }) ; the test row open=[3000], listening=[3000 8080] asserts port 3000.
fix: when in.Port is in the listing, do not discover in this round (keep polling; the next Probe of in.Port will succeed). Flip that test row to expect 8080 (with 8080 opening on the next probe) or "keep waiting", and add a row "expected listed, one other listed, expected opens next poll → expected".
```

```
[STAFF-2] severity: low
where: control-plane-go/internal/workflows/activities.go:865-904 (WaitHealthy loop); deploy.go:86 (HeartbeatTimeout 30 s)
problem: The record checks the StartToClose budget but not the heartbeat one. Heartbeats are recorded once per loop; a discovery round is Probe (no own timeout) + ListeningPorts (up to 15 s) + the candidate Probe + 2 s, and the after-deadline path adds another listing of up to 15 s with no heartbeat in between. Normal rounds are a few seconds, but on a slow daemon (several seconds per container start) the gap can pass 30 s and the activity fails with a heartbeat timeout (MaximumAttempts 1) instead of the health error the owner needs.
evidence: activity.RecordHeartbeat(ctx, in.Host) is the only heartbeat, at the top of the loop.
fix: also RecordHeartbeat after the ListeningPorts call (e.g. inside a.listeningPorts) and before the candidate Probe. Cheap; no workflow change.
```

```
[STAFF-3] severity: medium
where: control-plane-go/internal/workflows/activities.go:909-921 (listeningPorts), 947-969 (healthError)
problem: The most common failing deploy, an app that crashes on start, now logs one WARN per poll and ends with a weaker error. Once the container has exited, every ListeningPorts call fails ("cannot join network namespace of a non running container", exit 125, verified), so from DiscoverAfter to the deadline the worker writes a WARN every ~3 s: ~15 lines at the default 60 s, ~190 at 600 s, per deployment. The timeout error then reads "nothing answered on port 8080 within 1m0s; listening ports: unknown" (Probe gets nc exit 1 from the unresolvable name), which hides the real cause: the container is not running.
evidence: listeningPorts logs a.Log.Warn on every error; no state is kept between polls. Throwaway check: docker run --network container:<exited> → exit 125.
fix: log the listing failure at WARN once per WaitHealthy (count the rest, or DEBUG). When a listing fails, ask Docker.IsRunning (already on the interface) and, if the container is not running, say so in the error ("the container exited before it answered on port 8080; see its logs") and stop waiting; at least make the error text say it instead of "unknown". The early stop is a behaviour change worth taking here or with Task 10's restart policy; the log flood should be fixed in this task.
```

```
[STAFF-4] severity: low (design note for the CTO)
where: control-plane-go/internal/workflows/activities.go:865-904
problem: An app that ignores nothing but starts slowly (longer than DiscoverAfter = 10 s: JVM, Rails with assets, a large Next.js app) and opens an auxiliary listener first is routed to that listener for this deployment. Worst realistic case: a Node app started with --inspect=0.0.0.0:9229 that is slow to bind PORT gets the inspector routed to the public hostname (code execution in the tenant container from the internet). The warning shows, but the route is live first.
evidence: one listing with exactly one other port that answers is enough; no stability check.
fix (pick one, cheap): require the same single candidate in two consecutive listings, and/or start discovery at max(DiscoverAfter, ...) only after the expected port is absent from the listing in two rounds (STAFF-1 makes the second natural). Optionally never discover well-known debugger ports (9229, 5005, 5678). Not blocking.
```

```
[STAFF-5] severity: low
where: control-plane-go/internal/workflows/deploy_test.go TestDeployPortDiscoveryScope row "result without a port"
problem: The row meant to prove the mixed-fleet fallback ("an activity that ran on a pre-Task 9 worker returns no result") returns WaitResult{}, which encodes as {"Port":0}: a payload, not the absent payload an error-only activity produces. The absent-payload path works (SDK v1.49.0 FromPayloads(nil) is a no-op, checked in the source) but nothing in the suite would catch an SDK or converter change there.
fix: add a test that registers an error-only function under the activity name "WaitHealthy" (activity.RegisterOptions{Name: "WaitHealthy"}) in a fresh test environment, or at least cite the SDK behaviour in the guard's comment and keep the row's comment honest ("a zero result").
```

```
[STAFF-6] severity: low (nits)
where: netstat.go:69; activities.go:860, 907; activities.go WaitResult.Warning
problem / fix:
- binary.NativeEndian encodes the worker's byte order, but the words were printed by the Docker host's kernel. Identical on every supported pair (linux/amd64, linux/arm64 worker container; darwin/arm64 worker with Docker Desktop's arm64 VM), so no bug; binary.LittleEndian with a one-line "every supported Docker host is little endian" comment states the real assumption.
- activities.go:860 is a reflow leftover (one line ~110 characters in an otherwise wrapped comment).
- listeningPorts' comment says "a failure is logged (IDs only)" but it also logs the docker error (correctly, worker log only); say "with IDs".
- WaitResult.Warning is never read by the workflow (the activity already stored it). Harmless (ports and fixed words, visible in history); a comment saying it is informational would stop a later reader looking for the consumer.
```

## Tests: do they prove the plan's claims?

Yes for the parser (golden v4/v6, garbage, dedupe, cap, loopback incl. the real DNS capture), the argv and deadline, `ErrNoAnswer` (1 vs 125 vs other), unsafe names, the real-Docker listing, each `WaitHealthy` outcome with its exact error suffix and "no warning stored on failure", `DiscoverAfter` and the half-timeout cap, WARN with IDs, scope per type, and route + `MarkDeployed` on the discovered port through the real `RunContainer`/`WaitHealthy`. Gaps: STAFF-1's row asserts the questionable behaviour; STAFF-5's row does not test what its comment says; nothing covers a listing failure for an exited container (STAFF-3). Timing tests use wall-clock milliseconds but only lower bounds; not flaky in practice.

## Needs-CTO opinions

1. **Loopback exclusion.** Agree it is required (Docker's DNS listener would defeat "exactly one other port"). But the conservative alternative is worth building soon, because a server bound to `127.0.0.1` is the most common "ignores PORT" failure (R4 in the record: uvicorn's default). Exclude `127.0.0.11` by exact address (it is Docker's fixed resolver address; the port is random), return other loopback ports separately, and let the error say "listening on localhost only: 8000 (bind 0.0.0.0)". Never route to them. Follow-up (backlog or with Task 10's error lines), not blocking.
2. **Discovery for `image` services.** Agree: an image service is exactly where the app's port is unknown and `PORT` is often ignored (R1: `nginx:alpine`). STAFF-4's auxiliary-port risk applies a bit more there; the stability check covers it.
3. **Not remembering the port.** Agree with not writing `targetPort` automatically (silent config change). The 10 s per deploy and the repeated warning are the right nudge; a one-click "Use port 3000" in Task 12's warning UI would close the loop without a hidden write.

## Verdict

The versioning, payload compatibility, replay histories, port plumbing and parser are correct, and the tests pin them. Two medium issues: STAFF-1 (a race that can route away from a port that just opened, and a test row that asserts it) and STAFF-3 (WARN flood and an "unknown" error for apps that crash on start). Both are local to `activities.go` and need no new workflow version.

RESULT: CHANGES REQUESTED (critical 0, high 0, medium 2, low 4)
