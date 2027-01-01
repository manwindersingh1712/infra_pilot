# Plan 4 Task 8: Security review (`PORT` injection and target port)

Reviewer: Security. Scope: `408200a` (squashed into `9b081a0`) (warnings cap/truncate/dedupe), `a1d4113` (squashed into `9b081a0`) (PORT injection, target port, `ExposedPorts`); records `4c85424` (squashed into `9b081a0`), `2ac4f43` (squashed into `9b081a0`) read for context. `29be5e7` (squashed into `9b081a0`) out of scope.

## Tools (from `control-plane-go/`)

- `govulncheck ./...` (180 s alarm): `No vulnerabilities found.` exit 0.
- `gosec -quiet ./...`: 5 issues, exit 1, all the known baseline, none in a changed file:
  - G204 `internal/runtime/exec.go:95`, `:123`, `:166`, `internal/runtime/logstream.go:65`: the runner is the one allowed exec point; argv lists, no shell. False positive by design (same as Task 7).
  - G101 `internal/worker/build/buildsecrets.go:23`: the `CP_BUILD_SECRET_` env-name prefix, not a credential. Pre-existing.
- `gitleaks detect --log-opts="408200a^..2ac4f43"` (squashed into 9b081a0): 5 commits scanned, no leaks found, exit 0.
- Throwaway probe test of `parseExposedPorts` (in `internal/runtime`, `-short`, deleted right after; `git status` clean):
  ```
  {"-5/tcp":{}}                 -> [-5]
  {"0/tcp":{}}                  -> [0]
  {"70000/tcp":{}}              -> [70000]
  {"80-90/tcp":{}}              -> [] no_exposed_ports_found
  {"+80/tcp":{}}                -> [80]
  {"53/udp":{}}                 -> [53]
  {"80/sctp":{},"80":{}}        -> [80]
  {"x\nproxy_pass evil;/tcp":{}} -> [] no_exposed_ports_found
  ```

## Checked and clean

- **docker run args.** The port never reaches `docker run` as text: app containers publish nothing (`PublishPort` stays 0), `PORT` goes into the 0600 env file as `strconv.Itoa(int)`, merged under the owner env and checked by `validateEnv` (no CR/LF, valid UTF-8). `ContainerPort` is used only as an int by `Probe` (`strconv.Itoa`, argv), `RenderRoute` (`strconv.Itoa`) and `MarkDeployed` (bound parameter).
- **Owner `PORT` parsing.** `parsePort` takes ASCII digits only, at most 5, 1..65535; `+80`, ` 80`, `-1`, `0`, `65536`, 20 digits, empty all refused. The error is fixed text (`invalid_port_variable: ...`), non-retryable, raised before the pull; `TestRunContainerInvalidPortVariable` asserts the value is not echoed. Nothing logs the value.
- **`targetPort` range.** Column `CHECK ("targetPort" BETWEEN 1 AND 65535)` (`migrations/00005_railway.sql:25`) and `svcconfig.Validate` (`between("targetPort", ..., 1, 65535)`, applied to config-as-code in `detect.go:169/294`). Port 0 cannot reach `appContainerPort` through either path (see SEC-2 for depth).
- **Ports below 1024 with `--cap-drop ALL`.** Tenant caps stay `CHOWN, SETUID, SETGID` (no `NET_BIND_SERVICE`). On current Docker the container netns has `net.ipv4.ip_unprivileged_port_start=0`, so a non-root app can bind 80 without the capability; on a daemon without that sysctl the bind fails and the deploy fails at `WaitHealthy`. Either way the bind is inside the tenant's own network namespace, nothing is published on the host, so it is not a privilege bypass.
- **Tenant isolation.** The route upstream is `cp-<deploymentId>:<port>`; the container name is ours, so an owner's port only selects a port of their own container. A wrong port fails the health check before the route switch.
- **nginx config.** The port is an `int` rendered with `strconv.Itoa`; no tenant text reaches the route file. An out-of-range int (only possible on the legacy path, SEC-1) yields an invalid config that the reload refuses and the writer rolls back; no directive can be injected.
- **Warning text.** The only caller (`warnExposedPort`) formats two ints with fixed wording. Image labels, EXPOSE protocol strings and other image metadata never reach it: `parseExposedPorts` keeps only the `strconv.Atoi` of the part before `/`; a key that is not a number (newlines, `;`, ranges `80-90`) is dropped. Warnings are served only through the owner-checked deployment routes.
- **`AddDeploymentWarning` SQL.** All four values are bound parameters (`$1` id, `$2` text, `$3`/`$4` constant ints). The data-modifying CTE runs even though the outer `SELECT` does not reference it. Under concurrent appends the row lock makes Postgres re-check the `WHERE` (`jsonb_array_length < 20`, `NOT @>`) on the latest row version, so the cap and dedupe hold. Worst-case growth is 20 x 500 characters (at most ~40 KB) per row. `left()` cuts on character boundaries, so no invalid UTF-8 is stored.
- **`ExposedPorts` DoS.** The `docker image inspect` stdout is capped at 1 MiB by the runner (`headBuffer`, `maxStdout`); a bigger EXPOSE map is truncated, fails JSON parsing, and the warning is skipped (logged at WARN with the deployment ID only). A 1 MiB map is at most tens of thousands of ints, sorted once. `53/udp` counts as port 53, as intended (only a warning).
- **Env merge order.** The platform base is only `PORT` and (node builds / legacy) `NODE_ENV`; the owner env is merged on top, so the owner can override exactly those two and nothing else the platform sets. Overriding `PORT` against a target port only breaks the owner's own health check. `job.Providers` comes from Detect over the owner's repo; it can only toggle `NODE_ENV` in the owner's own container.
- **Logging.** The new WARN logs `deploymentId` and a store/inspect error; neither carries env values.

## Findings

```
[SEC-1] severity: low
where: control-plane-go/internal/runtime/docker.go:82-102 (parseExposedPorts), used by DetectContainerPort (legacy path) and ExposedPorts (warning)
problem: EXPOSE keys come from the image config, which an attacker controls (a FROM base image or a pulled image can carry any ExposedPorts key; the daemon does not re-validate it on pull). parseExposedPorts keeps any Atoi result: 0, negatives, values over 65535, and a leading "+". On the legacy path the lowest is used as ContainerPort, so "-5/tcp" becomes the probe's last argv element ("nc -z -w 2 host -5", option-shaped, inside the cap-dropped throwaway probe container) and, if it ever got that far, an nginx route with an invalid port (reload refused, rolled back). On the app path it only shows up in warning text ("Image exposes -5 ..."). Impact is the owner's own deploy failing or a misleading warning; no injection or cross-tenant effect. The legacy behaviour predates Task 8 (slices.Min); Task 8 adds the warning exposure.
evidence: probe test above: {"-5/tcp":{}} -> [-5], {"0/tcp":{}} -> [0], {"70000/tcp":{}} -> [70000]
fix: in parseExposedPorts keep only ports with 1 <= p <= 65535 (and digits-only, e.g. reuse the parsePort rule), so a bad key is ignored like a non-numeric one; add the three rows to TestParseExposedPortsPicksLowest.
```

```
[SEC-2] severity: low (defence in depth)
where: control-plane-go/internal/workflows/activities.go:792-795 (appContainerPort)
problem: *target is returned as is. Today the DB CHECK and svcconfig.Validate keep it in 1..65535, but RunInput.Job.Settings is workflow input carried from LoadJob/BuildImage output, and the owner PORT gets an explicit range check while the target port does not. A future writer that skips Validate would pass 0 or a negative port straight into the probe argv and the route.
evidence: `if target != nil { return *target, nil }`
fix: apply the same 1..65535 check to *target (non-retryable `invalid_target_port`, fixed text), or assert the range once in RunSpec.check for ContainerPort when it is non-zero.
```

Not findings, for the CTO list: Needs-CTO item 3 in `task-8.md` (an invalid owner `PORT` passes through unchecked when a target port is set) has no security impact: the value is still `validateEnv`-checked and only reaches the owner's own process.

RESULT: FINDINGS (critical 0, high 0, medium 0, low 2)
