# Plan 4 Task 9 — Round 2 review (Security + Staff combined)

Reviewer: Security + Staff (briefs `agents/security.md`, `agents/staff.md`), round 2. Fix commit `86466d0` (squashed into `92c9811`); round-1 records `task-9-{security,staff,product,verifier}.md`; "Fix round 1" section of `task-9.md`.

## Checks run (from `control-plane-go/`, non-race, logs in the scratchpad, throwaway files deleted)

```
go test -count=1 -p 2 ./internal/workflows/ -run 'WaitHealthy|PortDiscovery|OldWorker|Discovered|Replay|RoutesToTheDiscovered' -v   ok (4.2 s)
go test -count=1 -p 2 ./internal/runtime/ -run 'Parse|Listening|Probe|IsRunning|DockerIntegrationListening' -v                   ok (incl. TestDockerIntegrationListeningPorts on real Docker)
```

Probes (all reverted/deleted; `git status --short internal/` clean afterwards):
- Mutation `w.stopped >= 2` → `>= 1`: **survives** every `WaitHealthy` test (R2-3).
- Throwaway unit test: PORT bound on `127.0.0.1:8080`, one public port 9100 open → **routed to 9100** with the warning "App listens on port 9100, not on PORT=8080…" (R2-1).
- Throwaway container (`t9r2-crashloop`, busybox:1.36, `--restart unless-stopped`, `sh -c 'sleep 1; exit 1'`, removed after): `docker inspect -f {{.State.Running}}` is `true` in all 12 samples over ~18 s (RestartCount 1→7, `Restarting` true in 7 of them), while `docker run --network container:…` fails in 9 of 12 ("cannot join network namespace of container") (R2-2).

## Round-1 findings

| Finding | Status | Notes |
|---|---|---|
| PROD-1 | fixed | Sentence in `discoverRound` is exactly Product's D1 text; asserted verbatim in `TestWaitHealthyDiscovery` and `TestDeployRoutesToTheDiscoveredPort`; CLAUDE.md updated. |
| PROD-2 | fixed (see R2-1) | `runtime.Listening{Ports, Loopback}`; texts match D3 (`[::1]:8000` form, 3 then "and N more"). |
| PROD-3 | fixed | "could not read the app's ports (…)", `3000, 4000`, "port 3000 is open but did not answer" all match D4. Nit R2-4. |
| STAFF-1 / SEC-1(a) | fixed (gap R2-1) | A listing showing `in.Port` in `Ports` resets the candidate and does not discover; both test rows flipped/added. Does not cover `in.Port` bound on loopback. |
| STAFF-2 / SEC-2 | fixed | `probeTimeout` 10 s inside `Probe`; heartbeats at loop top, before `discoverRound`, after `ListeningPorts`, before the after-deadline listing. Longest gap between `RecordHeartbeat` calls is now one `ListeningPorts` (≤ 15 s), or `IsRunning`/candidate `Probe` (≤ 10 s) + the 2 s interval: well under 30 s, and the SDK's throttled flush keeps the server fed. (The record's "≤ 22 s" is conservative: the loop-top heartbeat sits between the candidate probe and the next expected probe.) StartToClose: ≤ 600 + 10 + 15 + 10 + 15 ≈ 650 s < 11 min; `IsRunning` has no own timeout (low, pre-existing pattern). |
| STAFF-3 | WARN flood fixed; early stop mostly inert (R2-2) | One WARN per wait, DEBUG after, test asserts 1 WARN over ≥ 3 failures. |
| STAFF-4 / SEC-1(c) | fixed | Candidate state: set on first sight, kept across a failed candidate probe while the listing still agrees, reset on failed listing / PORT listed / not exactly one port / a different port. `[3000] [] [3000] [4000] [3000] [3000]` → routed after 6th. Correct. SEC-1(b) (debugger deny-list) not done; acceptable given (a)+(c) and the inspector's Host check (round-1 SEC note), CTO may still want it. |
| STAFF-5 | fixed | `TestDeployOldWorkerWaitHealthyFallsBack` registers an error-only `WaitHealthy`; dropping the `res.Port < 1` guard would route port 0 and fail the test. |
| STAFF-6 | fixed | `binary.LittleEndian` + comment; comments corrected; `WaitResult.Warning` documented. |
| VER-1 | fixed | `TestDeployPortDiscoveryOldBranch` pins `DefaultVersion`, asserts exact `WaitInput` and route/stored port 3000 against an activity returning 4000. |

## New logic checked

- **Loopback classification** (`ParseListening`): address is decoded from fixed-width hex (8 or 32 digits, little-endian words), then `Unmap()`ed, so `::ffff:127.x.y.z` lands in IPv4 loopback, `::1` via `IsLoopback`, every 127/8 address kept; only `127.0.0.11` (incl. mapped) is dropped. `0.0.0.0`, `::`, and specific non-loopback addresses are reachable candidates. A tenant using `IP_FREEBIND` to list a fake non-loopback address only gets a candidate that the network probe must still answer, so nothing loopback-bound can ever be routed to: routing is always gated by a `Probe` from another container on the project network. Correct.
- **Failure-text injection**: the text holds `%d` ports and `netip.AddrPort.String()` of addresses built with `AddrFrom4`/`AddrFrom16` from parsed hex (no zone is ever set), so only digits, hex letters, `.`, `:`, `[`, `]`. Ports are `ParseUint(…,16,16)`, 1..65535. No tenant-controlled text reaches it. The non-`ErrNoAnswer` variant still carries the docker error for the operator; Task 10 carry-forward is in the plan. Lists capped at 64; text shows at most 3 loopback addresses.
- **Two-listing rule / expected-port skip**: see STAFF-4 row; state lives in `waitState` for one `WaitHealthy` call (one attempt, MaximumAttempts 1), so no cross-attempt carry is needed.
- **Workflow**: `deploy.go` changed only in a comment; no new version; activity I/O unchanged (`runtime.Listening` is internal). Replays pass.

## New findings

```
[R2-1] severity: medium (Security + Staff)
where: control-plane-go/internal/workflows/activities.go:973-978 (discoverRound) and :1016-1030 (healthError)
problem: The STAFF-1 rule checks only the reachable list. An app that binds PORT on
  loopback (the commonest first-deploy mistake per Product D3: uvicorn/Flask
  `--host 127.0.0.1 --port $PORT`) plus any one public listener (a Prometheus
  exporter on 0.0.0.0:9100, an admin/metrics port, `--inspect=0.0.0.0`) is
  routed to that side listener: the internet reaches an endpoint the tenant
  never chose, the deployment is `deployed`, and the stored warning says
  "App listens on port 9100, not on PORT=8080 … Set Target port to 9100",
  which is false and tells the owner to pin the wrong port. The PROD-2
  sentence that would actually help ("listens only on 127.0.0.1:8080") is
  never shown in this case, and even without discovery healthError prefers
  the Ports branch over the loopback one.
evidence: throwaway unit test (deleted): listening [9100], loopback [127.0.0.1:8080],
  open {9100}, Port 8080, Discover → port=9100, warning as above.
fix: treat in.Port as bound when it appears in either list:
  `slices.Contains(ports, in.Port) || slices.ContainsFunc(w.last.Loopback, func(ap netip.AddrPort) bool { return int(ap.Port()) == in.Port })`
  → no discovery this round. In healthError, when in.Port is loopback-bound,
  use the loopback sentence naming those addresses (e.g. "the app listens on
  127.0.0.1:8080, which cannot be reached from outside the container. Listen
  on 0.0.0.0, port 8080 …") ahead of the Ports branch. Add the test row
  above (expect: no route; that error). Activity-only, no workflow version.

[R2-2] severity: low (Staff)
where: activities.go:961-969 (discoverRound stop rule), WaitHealthy doc comment, .claude/CLAUDE.md
  ("if the container is then not running in two consecutive rounds the wait stops"), task-9.md STAFF-3 row
problem: App containers run with `--restart unless-stopped` (docker.go:286). Docker
  reports `.State.Running=true` while a container is in its restart loop
  (verified on a throwaway crash-looping container: true in 12/12 samples,
  RestartCount 1→7, listing failed 9/12). So for the case STAFF-3 named, an
  app that crashes on start, IsRunning never says false and the wait runs to
  HEALTH_TIMEOUT; the early stop fires only for a removed or explicitly
  stopped container. Nothing is wrong at the deadline (one WARN, then "could
  not read the app's ports (the container may have stopped…)"), but the
  comments, CLAUDE.md and the record claim a behaviour that does not happen.
fix: now: correct the comment/CLAUDE.md/record ("ends the wait when the
  container is gone or stopped; a crash-looping container (restart policy)
  waits for the timeout"). Behaviour (optional, Product call, fits Task 10
  with the restart policy): count `.State.Restarting` or a growing
  RestartCount as "not running" (a new runtime method; IsRunning's contract
  is used elsewhere), keeping the two-round rule.

[R2-3] severity: low (Staff, test gap)
where: activities_test.go TestWaitHealthyDiscovery "listing fails, container stopped"
problem: `stopped` is constant per row, so the two-round rule and its reset are
  untested: mutation `w.stopped >= 2` → `>= 1` passes every WaitHealthy test.
fix: a sequence row (flipDocker-style IsRunning: false, true, false, … then
  timeout) asserting no early stop, and false, false → the stop sentence
  after exactly two IsRunning calls.

[R2-4] severity: info (Product nit)
where: healthError, `len(l.Ports) == 1`
problem: "port 3000 is open but did not answer" is also printed when 3000 was
  seen in only the last listing before the deadline and therefore never probed.
fix: optional; e.g. track whether the candidate was probed and say "port 3000
  is open" otherwise. Not blocking.
```

## Verdict

**CHANGES REQUESTED** — R2-1 (medium) in this task: a one-line guard plus a healthError branch and a test row, activity-only. R2-2 (doc correction now; behaviour optional/Task 10) and R2-3 (test) are low and cheap enough to take in the same fix round. R2-4 info. Everything else from round 1 is fixed correctly; no security issue with the loopback parsing, the failure texts or the probe/heartbeat budget.
