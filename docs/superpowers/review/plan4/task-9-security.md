# Plan 4 Task 9: Listening-port discovery, Security review

Reviewer: Security. Scope: `8585bfb` (squashed into `92c9811`) (runtime: `ParseProcNetTCP`, `Docker.ListeningPorts`, `ErrNoAnswer`), `0102400` (`WaitHealthy` discovery, `GetVersion("port-discovery")`), record `df1e29a` (squashed into `92c9811`) (`review/plan4/task-9.md`).

## Tools (from `control-plane-go/`)

- `govulncheck ./...` (perl alarm 180): `No vulnerabilities found.` exit 0.
- `gosec -quiet ./...`: 5 issues, all pre-existing and none in a Task 9 file: G204 `internal/runtime/exec.go:95`, `:123`, `:166`, `internal/runtime/logstream.go:65` (the runner is the one allowed exec point, argv lists, no shell; false positive by design, as in Tasks 7 and 8), G101 `internal/worker/build/buildsecrets.go:23` (LOW confidence, a name and not a credential; the same finding as earlier reviews). CI runs `-exclude=G204`.
- `gitleaks detect --no-banner --log-opts="8585bfb^..df1e29a"` (squashed into 92c9811): `no leaks found`, exit 0.
- CI "Forbid shell invocation" grep: `sh` is an argument to `docker run` (the probe container's command), not the program the runner starts, so the grep does not match it. This is the plan's stated design and the same pattern as `CopyIntoVolume`.

## Tests run

- `go test -count=1 -run 'TestParseProcNetTCP|TestListeningPorts|TestProbeNoAnswer|TestRejectsUnsafe|TestDockerIntegrationListeningPorts' -v ./internal/runtime/`: all PASS. The real-Docker `TestDockerIntegrationListeningPorts` ran and was not skipped (4.6 s).
- `go test -count=1 -run 'WaitHealthy|PortDiscovery|DiscoveredPort|Replay' ./internal/workflows/`: ok.
- Throwaway parser fuzz test (`FuzzT9SecParse`: the result is sorted, has no duplicates, has at most 64 entries and every port is in 1..65535): 60 s, 545,032 execs, no failure. Throwaway stress test: 1 MiB of LISTEN lines plus `[output truncated]`, one 1 MiB line with no newline and 4 MiB of trailing garbage parse in 7.7 ms to 64 ports. Both files and the fuzz corpus were deleted at once; `git status` is clean.
- Real Docker check with throwaway containers (`t9sec-app`, removed): the probe argv from `ListeningPorts`, run against a busybox "app", shows `uid=65534`, `CapEff: 0000000000000000`, `NoNewPrivs: 1`, `touch /tmp/x: Read-only file system`, and its own PID namespace (`ps` lists only the probe's processes, and `docker exec` in the app does not show the probe). The tenant's `/etc/hosts`, `/etc/resolv.conf` and `/etc/hostname` are mounted read-only in the probe, which never reads them. Joining a missing container gives exit 125 (`joining network namespace of container: No such container`), so it is not mistaken for `ErrNoAnswer`. `docker ps -a --filter name=t9sec` afterwards: 0. The dev stack was not touched.

## Findings

```
[SEC-1] severity: low
where: control-plane-go/internal/workflows/activities.go (discovered, WaitHealthy discovery branch)
problem: Discovery can put a secondary listener on the public URL when the
  tenant never chose that port. Example: an app with a debug, admin or metrics
  listener on 0.0.0.0 (pprof on 6060, Jupyter, Spring management port, a
  bundled admin UI) that takes more than 10 s to bind $PORT (migrations at boot,
  JVM or Rails start-up) or never binds it. The sidecar is then "exactly one
  other port that answers". nginx routes the internet to it, the deployment is
  marked `deployed`, and the port is stored as containerPort. The only signal is
  a warning. The route cannot leave the tenant's own container (see "Verified"),
  so this is not cross-tenant. It is an unrequested exposure of the tenant's own
  internal surface, decided by the platform. The Node inspector itself is not
  reachable this way: nginx sends `Host: $host` and the inspector refuses
  non-IP/non-localhost Host headers. Other HTTP admin servers have no such check.
evidence: discovered(): `if len(others) != 1 || a.Docker.Probe(...) != nil { return ..., false }`;
  the "expected listed but closed plus one other → 3000" test row routes away from a
  bound $PORT; discoverAfter = min(10s, HealthTimeout/2).
fix (any of these, cheapest first): (a) do not discover while in.Port is in the
  listening list (the app did bind PORT; it is slow, not misconfigured);
  (b) skip well-known debugger/profiler ports (9229/9230, 5678, 6060, 5005) when
  choosing the single candidate; (c) require the same single candidate in two
  consecutive listings, so an app that binds PORT a moment later still wins.
  Otherwise record it as an accepted risk in decisions.md (CTO). Task 10's
  HTTP healthcheck, when configured, also narrows it.

[SEC-2] severity: low
where: control-plane-go/internal/workflows/activities.go (WaitHealthy loop) vs deploy.go healthOptions (HeartbeatTimeout 30 s)
problem: After DiscoverAfter, one loop iteration between heartbeats is
  Probe (no timeout of its own; nc -w 2 plus a docker run) + ListeningPorts
  (up to 15 s) + a second Probe for the candidate + the 2 s interval. On a slow
  or loaded Docker host (for example, load from other tenants' builds) this can
  pass 30 s. The single-attempt activity then fails on a heartbeat timeout, and
  the deployment fails even though the app may be healthy. This is an
  availability issue. Nothing leaks.
evidence: `activity.RecordHeartbeat(ctx, in.Host)` is called once per loop at the top;
  `listeningPortsTimeout = 15 * time.Second`; `HeartbeatTimeout: 30 * time.Second`.
fix: heartbeat again after ListeningPorts (and before the candidate Probe), or
  give Probe its own short context timeout (e.g. 10 s) as ListeningPorts has.

[SEC-3] severity: info
where: control-plane-go/internal/workflows/activities.go WaitHealthy; control-plane-go/internal/runtime/docker.go ListeningPorts
problem: For an app that never answers, discovery adds one `docker run` (and a
  possible PROBE_IMAGE pull) per poll after 10 s: about 150 more containers
  over a 600 s health timeout, on top of the ~300 Probe runs. This load can
  be triggered by any tenant deploy. Each run is bounded (limits, 15 s, --rm), and
  concurrency is bounded by the worker's activity slots. The image is the
  mutable tag `busybox:1.36` (open backlog item P1 T16 SEC-3, pin by digest),
  which now also runs inside tenant network namespaces.
fix: none required for this task. Keep the digest pin on the backlog. If
  needed, list ports less often (e.g. every 3rd poll) after the first listing.
```

Informational notes, no action required:
- `--network container:<name>`: the daemon resolves the name by full ID, then by name, then by ID prefix. Every caller passes `cp-<deploymentId>`, which is not hex, so it cannot match another container's ID prefix. `checkName` would allow an all-hex name, but no caller sends one. A `cp-` prefix check in `ListeningPorts` would make this explicit.
- The probe shares the tenant's hostname and its read-only `/etc/hosts`/`resolv.conf` mounts as well as the network namespace. busybox `cat` of `/proc/net/tcp*` does no name resolution, so nothing the tenant writes there is used.
- If the 15 s context kills the `docker run` CLI, a probe already started still exits on its own (`cat` of procfs ends) and `--rm` removes it. A kill during an image pull stops before the container is created.

## Verified (no finding)

- **Argv / option injection.** The only variable argv element is `container:` + the name, checked by `checkName` (`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`; the `--privileged` and empty rows are refused before docker runs). The command is the constant `readProcNetTCP`, and nothing from the tenant or the job reaches it. `sh -c` runs inside our probe image, not on the host. It is allowed by the CI grep, documented in the plan and the record, and follows the `CopyIntoVolume` precedent. The Go code never starts a shell.
- **Probe hardening.** `--memory/--cpus/--pids-limit`, `--cap-drop ALL`, `no-new-privileges`, `--read-only`, `--user 65534:65534`, no published ports, no `--pid`/`--ipc`/volume sharing, and its own 15 s timeout. The real check above confirmed the PID-namespace isolation and the effective privileges. Nothing runs inside the tenant container (no `docker exec`), so a tenant image cannot replace `cat`.
- **Tenant influence on the probe.** The tenant shares only the network namespace (plus hostname). The probe opens no sockets, so the tenant has nothing to connect to. It cannot signal or ptrace the probe (separate PID namespace) and cannot write to its stdout. The tenant controls only which sockets exist. `/proc/net/tcp*` is kernel-formatted, the parser reads it as hex integers only, and no tenant string reaches an error, a warning or a log.
- **Output bounds.** The runner keeps the first 1 MiB of stdout and the last 64 KiB of stderr (scrubbed). The parser ignores the `[output truncated]` note. A line cut at the 1 MiB boundary is rejected (wrong address or port length) or is still the same well-formed socket line. `seen` holds at most 65,535 keys. The result keeps the lowest 64 ports. A tenant that floods its own socket table only degrades its own discovery (the result is "unknown", or the ports are capped).
- **Parser.** Lengths are 8 or 32 hex digits for the address and 4 for the port. `ParseUint` in base 16 rejects signs, `0x` and `_`. Port 0 is refused. The state must be exactly `0A`, and the first field must end in `:`. Loopback-bound sockets (127/8, ::1, ::ffff:127/104) are skipped, so a localhost-only debug port is never a candidate. The NativeEndian decode is correct on the worker platforms. A misdecode on another platform would only make discovery fail closed, or keep 127.0.0.11, which then blocks discovery.
- **Routing target.** The route host is still `cp-<deploymentId>`, and only the port changes. A candidate must be in the tenant's own namespace's LISTEN list and must answer `Probe` from the tenant's project network, which is the same path nginx uses. App containers get no `--cap-add` (only managed images do, and discovery excludes managed types), so a tenant has no NET_ADMIN to redirect a port with iptables. A user-space proxy on the discovered port could reach only what the tenant's container can already reach on the expected port. The tenant could already choose any port with `targetPort`. No cross-project route or traffic is possible. Ports bound only on IPv6, or on an address the project network cannot reach, fail the probe and are not routed. The port goes into the nginx config as an int only.
- **Text.** The warning and the timeout error hold only ints, the configured timeout and fixed words. A `ListeningPorts` failure goes only to the worker log (IDs and the scrubbed runner error). The non-`ErrNoAnswer` path keeps the docker error for the operator, as before Task 9. `ErrNoAnswer` maps only exit 1 with a live context. Docker's own failures (125, confirmed above) keep their error.
- **Workflow.** `GetVersion("port-discovery")` is deterministic (`Discover` is computed from the job input). The old branch issues the same command as before. A result outside 1..65535 falls back to the container port (pre-Task 9 activity). A different port without `Discover` is the non-retryable `BadWaitResult`, raised before `routeAttempted`, so cleanup removes the new container and live traffic is not touched. The same `port` variable feeds `SwitchRoute` and `MarkDeployed`, so `RevertRoute` later points at the port that answered.
- No secrets in workflow inputs: `WaitInput` gains only a bool and two IDs.

RESULT: FINDINGS (low: 2, info: 1)
