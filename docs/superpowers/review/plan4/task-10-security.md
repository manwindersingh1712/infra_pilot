# Plan 4 Task 10: Security review

Reviewer: Security (brief `docs/superpowers/agents/security.md`). Scope: commit `519eb9a` (squashed into `c1523ec`) (HTTP health checks, restart policies, pre-deploy commands), with the Engineer record `task-10.md` (needs-CTO 1-6, look-hard list).

## Tools

From `control-plane-go/`:

```
govulncheck ./...                                  No vulnerabilities found.  (exit 0)
gitleaks detect --no-banner --log-opts="519eb9a^!" 1 commits scanned ... no leaks found  (exit 0)
gosec -quiet ./...                                 Files 82, Nosec 7, Issues 5 (exit 1)
```

gosec's 5 issues are all pre-existing and in files this commit does not touch:
- G101 `internal/worker/build/buildsecrets.go:23` `buildSecretEnvPrefix = "CP_BUILD_SECRET_"`: a variable-name prefix, not a credential (false positive, Task 7).
- G204 x4 `internal/runtime/exec.go:95,123,166`, `internal/runtime/logstream.go:65`: the runner itself; argv lists, no shell (accepted since Plan 1; `internal/runtime` is the one place that shells out).

Caveat: the local gosec (2.29.0) cannot read the toolchain's export data (`export data version 5 is greater than maximum supported version 4`) for 69 files, among them `runtime/docker.go`, `workflows/activities.go`, `workflows/predeploy.go` and `worker/build/logsink.go`, so its type-aware rules did not run there (the Engineer saw the same). The AST rules ran; `runtime/oneshot.go` type-checked. This is an environment gap, not a code finding; the diff was reviewed by hand below.

## Throwaway Docker checks (names `t10sec-*`, removed afterwards; dev stack untouched)

1. **busybox wget `-T 2` does not bound a header drip.** A busybox `httpd` CGI on a throwaway network answering `Content-Type` then `X-Drip: a` once a second; the probe argv of `HTTPProbe` (`--cap-drop ALL --security-opt no-new-privileges --read-only --user 65534:65534 busybox:1.36 wget -q -T 2 --spider http://t10sec-srv:8080/cgi-bin/x`) was still `Up About a minute` after more than 60 s. busybox sets its alarm per header line (`fgets_trim_sanitize`), so a server that sends one line every < 2 s keeps wget alive forever.
2. `timeout -s KILL 5 wget ...` alone did **not** stop it either (wget/timeout as PID 1 of the container ignores the signal); `--init` + `timeout -s KILL 5 wget ...` ended after 5 s with exit 137.
3. `docker run --rm busybox:1.36 sh -c 'echo tenant-stderr-SENTINEL >&2; exit 125'` → docker exits **125** and the container's stderr is on the CLI's stderr.

## Findings

```
[SEC-1] severity: medium
where: control-plane-go/internal/runtime/docker.go HTTPProbe (new), used by WaitHealthy's probe and discoverRound
problem: An app can keep every HTTP health probe container alive indefinitely. HTTPProbe bounds the
  docker CLI with probeTimeout (10 s) and the CLI is then killed, but killing an attached `docker run`
  does not stop the container (task-10.md says this itself for RunOnce). busybox wget's -T 2 is a
  per-line timeout, so an app that drips response header lines keeps wget, and the --rm probe container,
  running. The probe container has no name and no label: nothing removes it (not the deploy cleanup,
  not the teardown's RemoveServiceContainers by cp.serviceId). WaitHealthy starts a new probe every
  ~12 s (10 s timeout + 2 s interval) for up to healthcheckTimeout (600 s): ~50 orphans per deploy, plus
  the discovery-round probes. If the app later answers one probe quickly with 200 the deploy succeeds
  and the app keeps the dripping connections (and so the ~50 containers, each with its own
  containerd-shim) for its whole life; repeated across services and projects on a single VM this is a
  tenant-driven resource exhaustion of the Docker host. The TCP Probe (`nc -z -w 2`) has no such
  problem (connect only); this is new with HTTPProbe.
evidence: throwaway check 1 above (probe `Up About a minute` with `-T 2`); docker.go:
  ctx, cancel := context.WithTimeout(ctx, probeTimeout) ... d.R.Run(ctx, "", "docker", args...)
  args: "run", "--rm", "--network", network, ... d.ProbeImage, "wget", "-q", "-T", "2", "--spider", url
fix: bound the probe inside the container and outside it:
  (a) `--init` plus `timeout -s KILL 8 wget -q -T 2 --spider <url>` (busybox applet; verified: exit 137
      after the limit, only with --init), and classify 137/143 as ErrNoAnswer ("did not answer in time");
  (b) and/or give the probe a generated name (e.g. cp-probe-<random>) and a cp.serviceId/cp.deploymentId
      label, and `docker rm -f` it under context.WithoutCancel when ctx ends, as RunOnce does.
  (a) alone is enough for the drip; (b) also covers a killed worker. Add a test row (runner fake sees the
  timeout wrapper / the rm) and, ideally, a real-Docker test with a dripping server.
```

```
[SEC-2] severity: medium
where: control-plane-go/internal/runtime/oneshot.go:96-99 (RunOnce, `case xe.Code == 125`); reached from
  workflows/predeploy.go:165 (`return err // docker's failure ...`)
problem: Exit 125 is assumed to be docker's own failure ("the container never ran, so this stderr is
  docker's"), but `docker run` passes the container's exit code through, and the tenant command can
  exit 125 (sh -c '...; exit 125', or any tool that uses 125). RunStream's ExitError.Stderr is the last
  64 KiB of the CLI's stderr, which for an attached run IS the container's stderr. RunOnce then returns
  "docker run: exit status 125: <tenant stderr>" UNSCRUBBED (the scrubber is only on `out`). PreDeploy
  returns it as a plain error: it lands in the activity failure in Temporal history and in the worker log
  (Temporal SDK logs "Activity error." with the error, internal_task_handlers.go:2501). A migration that
  prints its connection string or a token on failure and exits 125 puts that secret into operator logs
  and history, against §5 ("secrets never in logs, error messages, Temporal ..."), and the tenant is
  told "could not be started on the server; this is not a problem with your app" for its own failure.
  The tenant's own log copy is scrubbed, so the leak is to operator surfaces, not to other tenants.
evidence: throwaway check 3 (`exit=125`, sentinel on stderr); exec.go RunStream:
  stderr := &tailBuffer{max: maxStderr}; cmd.Stderr = io.MultiWriter(stderr, w)
  oneshot.go: return -1, fmt.Errorf("docker run: exit status 125: %s", xe.Stderr)
fix: separate docker's failures from the container's: `docker create --rm ... <image> -c <cmd>` (its
  stderr is docker's alone; keep it in the error, never stream it to the tenant), then
  `docker start -a <name>` streamed to `out`, whose exit code, 125 included, is always the command's
  (→ predeploy_failed: exit 125). Cleanup on timeout/cancel stays `docker rm -f <name>`. If the split is
  not wanted now: never put xe.Stderr in the 125 error (fixed "docker run: exit status 125"), and say in
  the operator log only that docker or the command returned 125. Add a test: a fake RunStream that writes
  a sentinel to stderr and exits 125 → the sentinel is absent from the error and from the worker log.
```

```
[SEC-3] severity: low
where: control-plane-go/internal/workflows/deploy.go (cleanup `default:` branch, removes only
  ContainerName(id)); internal/runtime/oneshot.go (cleanup only while the worker lives)
problem: When the worker dies during PreDeploy (crash, OOM, a production `compose up -d --build` of the
  worker), the docker client dies with it but the `cp-pre-<deploymentId>` container keeps running the
  tenant command with no time limit: the 10 min cap exists only in the worker. HeartbeatTimeout fails the
  activity after a minute, the workflow marks the deployment failed and removes `cp-<id>` only; nothing
  removes `cp-pre-<id>` (no startup sweep; only a later teardown of the service finds it by cp.serviceId).
  The owner then redeploys and a second pre-deploy (migration) runs next to the orphan. Its env file
  (plaintext variable values, 0600) also stays in the worker's TMPDIR, and RunOnce holds that file for the
  whole run (up to 10 min) instead of the few seconds Run holds it (same pattern as Run; longer window).
evidence: grep shows PreDeployContainerName used only in predeploy.go:134; deploy.go default branch:
  markFailed(); ExecuteActivity(cleanup, a.RemoveContainer, ContainerName(deploymentID))
fix: (a) at worker startup (next to the nginx reattach / log-stream resume), remove `cp-pre-*` containers
  (label cp.deploymentId) whose deployment is not `building`/`deploying` with a live workflow, and
  delete stale `cp-env-*` files in TMPDIR; and/or (b) in the deploy cleanup branch also
  RemoveContainer(PreDeployContainerName(id)) behind the "predeploy" version (it is already recorded
  before PreDeploy). Backlog is acceptable for Plan 4 if (a) is scheduled before production use.
```

```
[SEC-4] severity: low
where: control-plane-go/internal/runtime/oneshot.go (RunStream merges docker CLI stderr into `out`);
  needs-CTO 6
problem: Docker's own client/daemon messages reach the tenant's `predeploy` log in every environment:
  e.g. "docker: Error response from daemon: Conflict. The container name ... is already in use by
  container <64-hex id>", network errors, "OCI runtime create failed: runc create failed: ...", "no space
  left on device" with daemon paths (/var/lib/docker/...), a pull's registry host. No secrets (the stream
  is scrubbed of the service's values; spec.Validate rules out the env-file parse errors that name the
  temp path), no other tenant's data, but host/daemon internals that tenants never see elsewhere, next
  to a sentence saying "this is not a problem with your app".
evidence: oneshot.go doc: "The container's stdout and stderr (and docker's own messages) go to out"
fix: the create/start split of SEC-2 fixes this too (create's stderr goes only to the operator error;
  start -a streams only the container). Otherwise accept and record it in decisions.md.
```

## Needs-CTO items (Security's view)

1. **Pre-deploy output in every environment: agree (no finding).** It is the tenant's own image running the tenant's command on the tenant's project network, with exactly the app's env (`appEnv`: tenant variables + `PORT`/`NODE_ENV`); the same trust level as the app's stdout/stderr, which production already serves. It cannot carry worker secrets: the docker CLI gets `baseEnv` only (CTO-2), and `writeEnvFile` always writes `KEY=VALUE` with keys `^[A-Za-z0-9_][A-Za-z0-9_.-]*$` and single-line values (validateEnv), so no env-file line is a bare `NAME` that docker would fill from the CLI's environment. No other tenant's data: no alias, no volume, only `cp-proj-<projectId>`. Metadata responses: the container can reach 169.254.169.254 exactly as the app can (a platform-wide egress question, FS-6 backlog), unlike SEC-5 (BuildKit/`railpack prepare` egress that the tenant does not otherwise have). Values under 8 bytes are not masked, as for builds. Caveat: SEC-4 (docker's own messages).
2. `system` vs `predeploy` sources for `[error]` lines: no security impact; both sources are owner-scoped by the logs API.
3. `--entrypoint sh`: no security impact. argv is `--entrypoint sh <image> -c <cmd>`: everything after the image is the container's argv, so a command starting with `-` cannot become a docker option; cmd[0] is refused if empty or `-`-prefixed; the command is one argv element (NUL refused by svcconfig, so exec never fails on it); no shell on the worker.
4. **Commands in Temporal history: accept, low risk, record it.** The command is a setting, not a variable value; it was already in history via `Job.Settings`/`BuildOutput.Settings` before this task. It is also visible to the host operator in `ps` (docker CLI argv) and `docker inspect` (Config.Cmd). Not stripping it is acceptable; the UI (Task 12) should say under the field "use variables for secrets, the command is stored as plain text" (Railway's own advice). If an owner inlines a secret, the operator surfaces see it; it never reaches another tenant.
5. `restartMaxRetries = 0` → `no`: correct and safer than docker's unlimited `on-failure:0`. Restart values are mapped from an enum, never passed through, and `RunSpec.check` re-validates with `^(unless-stopped|no|on-failure:([1-9][0-9]?|100))$`.
6. See SEC-4.

## Look-hard list: checked, no finding

- **RunOnce:** `--rm`, name `cp-pre-<deploymentId>` (generated ID, checkName), pre-`rm -f` of a leftover, `limitArgs` (memory, CPUs, PIDs), `--cap-drop ALL` + `TenantCaps` (same as the app), `no-new-privileges`, labels, project network only, aliases/published port/volume refused before docker; values only in a 0600 temp env file, deleted on return; timeout and caller cancel remove the container under `context.WithoutCancel` + 30 s; StartToClose expiry hits the same path (activity ctx deadline). Gaps: SEC-2, SEC-3.
- **PreDeploy:** the command is never logged or put in an error (only `predeploy_failed: exit <n>` / `timed out after <t>`); a failure's tenant line is a fixed sentence; spec/port failures use fixed sentences that never name a value; one attempt, HeartbeatTimeout 1 min, WaitForCancellation (a teardown waits for the container removal).
- **HTTPProbe:** the URL is one argv element `http://<checked host>:<range-checked port><path>`; the path is re-checked (`/`-prefixed printable ASCII, no space, ≤ 512 bytes), so `//evil.com`, `/@evil.com` stay paths and CR/LF cannot reach the request line; probe runs as nobody, read-only, no caps. Redirects are followed by busybox wget, but the probe sits only on the tenant's project network and only the status code (`\d{3}`) is kept, never the reason phrase or body: nothing the app could not reach itself. Gap: SEC-1.
- **healthError:** the docker-error variant gives the tenant `msgHealthProbeBroken`; the docker text stays in the returned error only (operator); the HTTP-status variant carries path, port, timeout and the code. Covered by `TestWaitHealthyFailureLine` and the Engineer's mutation.
- **Scrub list:** every decrypted variable value of the service (≥ 8 bytes, every escaped form), applied to the pre-deploy output and to the docker messages in the same stream; not applied to RunOnce's error (SEC-2).
- **Logs API:** `?sources=predeploy` only widens the allow-list; queries stay owner-scoped (`TestGetLogsIsOwnerScoped`).
- **Restart policy:** databases always `unless-stopped`; apps mapped as above.

RESULT: FINDINGS (critical 0, high 0, medium 2, low 2)
