# Plan 4 Task 10 Product review: HTTP health check, restart policy, pre-deploy command

Reviewer: Product. Commit `519eb9a` (squashed into `c1523ec`). Read-only: the task text (plan "### Task 10"), the Engineer record `task-10.md` (needs-CTO 1-6, release note), `internal/workflows/predeploy.go`, `activities.go` (`RunContainer`, `restartPolicy`, `WaitHealthy`, `healthError`, the Task 7 sentence block), `internal/api/logs.go` (sources, summary filter), `internal/svcconfig` (ranges), `cp-ui/src/components/LogViewer.tsx`, the Task 7/8/9 Product reviews and the Task 7 CTO rulings.

No API response shape, status code or UI file changes. Users notice: the restart-policy change on the next deploy, new `[error]` lines in a failed deployment's log, the `predeploy` log source, and the health check path/timeout.

## Railway comparison (docs read 2026-12-30)

| | Railway | Infra Pilot (as built) |
|---|---|---|
| Health check | HTTP path; any 2xx passes; default timeout 300 s; Railway now also keeps checking after go-live and restarts unresponsive replicas | HTTP path (2xx) or TCP; timeout = `healthcheckTimeout` or `HEALTH_TIMEOUT_SECONDS` (default 60 s), max 600 s; checked only during the deploy |
| Restart policy | `ON_FAILURE` (default, 10 retries), `ALWAYS`, `NEVER`; on failure = crash / non-zero exit | same three; `on_failure` → docker `on-failure:N` (N default 10, max 100); `always` → `unless-stopped`; DBs always |
| Pre-deploy | separate container, app's env vars, private network, no volume, not persisted; failure is not retried and the deploy does not proceed; no time limit by default (optional 1-3600 s) | same, except a fixed 10 min cap; runs `sh -c <command>` with the image ENTRYPOINT replaced |
| Entrypoint | the start command replaces the image ENTRYPOINT (exec form, no shell); the pre-deploy docs say nothing about it | ENTRYPOINT replaced by `sh` |

Docker fact checked in moby `daemon/internal/restartmanager` `ShouldRestart`: the `on-failure` count is never reset (only the back-off delay resets after 10 s of uptime), and `on-failure:0` means unlimited. So "up to 10 restarts" covers the container's whole life, not "10 in a row". An app that crashes once a day stays down after about 10 days, until the next deploy. A clean exit (code 0) is never restarted. Railway works the same way (it shows "Crashed" and sends an email). Infra Pilot has no crashed status and no notification yet: the deployment stays `deployed` and nginx answers 502.

## Decisions

### D1. needs-CTO 1: show the pre-deploy output in full, in every environment (agree with the Engineer)
The pre-deploy container is the tenant's own image on the tenant's own project network. That is the same trust position as the app's stdout/stderr, which production already serves. The SEC-5 summary-mode reason (BuildKit and `railpack prepare` egress) does not apply. A migration that fails with its output hidden is useless to the owner, and Railway shows pre-deploy logs. Keep the exit code in the `[error]` line. Task 7 ruling 1 hid build exit codes because a `RUN` step could leak data through them. Here the full output is already visible, so the code adds nothing, and 127/137 are the most useful facts for the user (D5).

### D2. needs-CTO 2: keep the sources (`predeploy` for the command, `system` for other deploy-phase lines)
The user does not care about sources. What matters is that the failed-deployment summary finds the line. Separate sources also let the Task 12 Build/Deploy toggle put pre-deploy lines in the Deploy view. Putting them under `build` would hide them behind the build toggle, and in production the API's `source=build` summary filter would apply to them. Task 12 rule (exact):
- The summary is the **last `[error]` line among sources `build`, `predeploy` and `system`**, by timestamp. Never `stdout`/`stderr`: an app can print `[error] ...` itself.
- Residual, accepted: the pre-deploy output has no prefix, so a migration that prints `[error] ...` could become the summary of a deploy that later fails with no `[error]` line of its own (route switch, MarkDeployed). The owner can only confuse their own view. Task 12 can narrow this by preferring a line that ends in a known code tag (`[predeploy_failed]`, `[health_check_failed]`, `[invalid_*]`, the Task 7 codes).

### D3. needs-CTO 3: keep `--entrypoint sh`, and say so plainly
This matches Railway's documented rule for the start command: the image ENTRYPOINT is replaced. Running the command through `sh -c` is friendlier than Railway's exec form, because `&&`, `$VAR` and `railway.json` arrays (joined with `&&`) all work. The alternative (keep the ENTRYPOINT, pass `sh -c` as CMD) breaks every image whose ENTRYPOINT is a binary (`node`, `python`, `java -jar`), and those are more common than entrypoint scripts that only export variables. What to tell users (Task 12 help text, see below): the image needs `sh` (distroless and `scratch` images cannot use a pre-deploy command), and an entrypoint script that prepares the environment must be called explicitly, for example `docker-entrypoint.sh npm run migrate`. Exit 127 gets a hint (D5).

### D4. needs-CTO 5: `restartMaxRetries = 0` means never restart (agree)
"Restart up to 0 times" can only mean "do not restart". Docker's literal `on-failure:0` would restart forever, the opposite of what the user typed. Task 11 keeps accepting 0..100. The Task 12 help text says "0 means do not restart (same as Never)".

### D5. Sentence fixes (PROD-1, PROD-2, PROD-3; this task's fix round)
These lines become tenant-visible with this task. Fix them now, before stored log rows hold the old text.
1. **Durations** (PROD-1). `%s` on a `time.Duration` prints `1m0s` for the default `HEALTH_TIMEOUT_SECONDS=60` and `10m0s` for the pre-deploy cap. Use one helper: whole seconds below 2 minutes (`within 60s`, `within 15s`), whole minutes otherwise (`10 minutes`, `within 5 minutes`), with seconds kept if not whole (`within 150s`). This applies to the health texts (all variants) and the pre-deploy timeout line. The Temporal/worker error may share the helper.
2. **Health line style** (PROD-2). Every other `[error]` sentence starts with a capital letter and says what to do, ending with `[code]`. In the tenant line (not necessarily the Go error), use `Health check failed: …`. Replace `msgHealthProbeBroken` with the phrasing already used by `push_failed` / `predeploy`: `Health check failed: the health probe could not run; this is not a problem with your app. Try deploying again.` Then add ` [health_check_failed]` as now. Add an action to the HTTP-status sentence: `Health check failed: /health on port 8080 did not answer with a 2xx status within 15s (last answer: HTTP 404). Make the app answer 2xx there, or change Healthcheck path in Settings.`
3. **`invalid_target_port`** (PROD-3, low). Say "a whole number from 1 to 65535", as the PORT sentence and Task 8 D6 do. Today it says "a number".
4. **Pre-deploy exit hints** (PROD-3, low). After the `[error]` line, write one fixed `[hint]` line for the well-known codes (fixed text only, no output):
   - 126 or 127: `[hint] Exit code 127 means a command was not found (126: not executable). The pre-deploy command runs as sh -c in your image, without its ENTRYPOINT: the image needs sh, and the command must be on its PATH.` (Use the real code in the first sentence.)
   - 137: `[hint] Exit code 137 means the command was killed, usually because it ran out of memory (the container memory limit applies).`

The rest is approved as written: `Running the pre-deploy command.` / `finished.`, the `exited with code <n>` + not-started suffix, the server sentence, `invalid_port_variable`, `invalid_spec` (it names no key or value, and it says what is allowed).

### D6. Restart-policy default change for existing services: accept, with an honest release note (PROD-4)
The dind check shows the main risk (daemon or host restart) is fine. The remaining difference from the old behaviour is the lifetime count (see above), and today it is invisible. Keep Railway parity, which the plan and Task 1 PROD-3 already decided, but the release note must say it. Backlog (medium, owner CTO): show a "crashed / not running" state for a `deployed` deployment whose container has stopped (the missing reconciler), because then a Railway default without Railway's crash signal becomes acceptable. If the CTO does not want that on the backlog before Part 1 ships, the fallback is a one-time migration that sets `restartPolicy='always'` on app services existing at upgrade time (safe: no UI could set the field yet). Product prefers the backlog item.

### D7. Pre-deploy 10 min cap and health limits vs Railway (low, document)
Railway has no pre-deploy limit by default and a 300 s health default. Ours are 10 min and 60 s. Both go into the help text. A `railway.json` with `healthcheckTimeout` above 600 (or `restartPolicyMaxRetries` above 100) fails the build with `railway.json: deploy.healthcheckTimeout must be between 1 and 600`. That is clear, but a Railway user's existing file stops building. Backlog: clamp repo-file values with a deployment warning instead of failing (`healthcheckTimeout 900 is above the 600 s maximum; 600 s is used`). Also backlog: a configurable pre-deploy timeout (Railway's 1-3600 s).

## Findings

```
[PROD-1] severity: medium
where: healthError / predeploy timeout line (activities.go:1175-1212, predeploy.go:163)
problem: Go durations reach tenants: "within 1m0s" with the default HEALTH_TIMEOUT_SECONDS=60, "ran longer than 10m0s".
evidence: time.Duration(60*time.Second).String() == "1m0s"; the real check used 40 and 15, which hid it.
fix: D5.1 helper; test rows for 60 s, 15 s, 600 s, 10 min.
```

```
[PROD-2] severity: low
where: WaitHealthy tenant line, msgHealthProbeBroken, HTTP-status sentence
problem: lower-case "health check failed:" next to capitalized sentences; the probe-broken text uses a different "not your app" phrasing; the 404 case gives no action.
fix: D5.2.
```

```
[PROD-3] severity: low
where: msgInvalidTargetPort; PreDeploy exit 126/127/137
problem: "a number" vs "a whole number"; exit 127 (no sh / command not on PATH) and 137 (OOM) leave the user guessing.
fix: D5.3, D5.4 (fixed [hint] lines, tested: no output and no command in them).
```

```
[PROD-4] severity: medium (release note now; backlog item)
where: restartPolicy default on_failure:10 for existing apps
problem: docker's on-failure count is per container lifetime; after 10 crashes over any period the app stays down until a redeploy, and nothing in the UI says so (deployment still "deployed", 502).
evidence: moby ShouldRestart (restartCount never reset; only the back-off timeout resets after 10 s).
fix: release note below; backlog "crashed state for a stopped deployed container" (D6).
```

```
[PROD-5] severity: low (Task 12)
where: LogViewer.tsx sourceColors/sourceLabels
problem: a repo railway.json with preDeployCommand already produces "predeploy" lines; until Task 12 the current UI shows them with no label or colour.
fix: Task 12 adds predeploy (label e.g. "PRE"); no change needed here.
```

## What Task 11 must carry
- `healthcheckTimeout` 1..600, `restartMaxRetries` 0..100: the 400 `invalid_settings` messages give the unit and the limit ("must be between 1 and 600 seconds").
- API docs (CLAUDE.md "API Endpoints"): the pre-deploy command is stored in plain text, visible to the owner, runs as `sh -c` in the new image without its ENTRYPOINT, with a 10 min limit. 0 retries = no restart. Managed DBs ignore restart settings.
- If the D7 clamp is taken, Detect's preview shows the warning.

## What Task 12 must carry (help text, use verbatim)
- **Pre-deploy command**: "Runs once in the new image before it starts, for example database migrations. It gets your variables and can reach your databases, but not volumes; files it writes are not kept. Runs as `sh -c "<command>"` without the image's ENTRYPOINT, so the image needs `sh` (call an entrypoint script yourself if you need it). Limit: 10 minutes. If it fails, the deploy stops and the running version keeps serving." Plus the STAFF-7 line: "Visible to project owners and stored in plain text. Keep secrets in Variables and use $VAR."
- **Healthcheck path**: "The deploy waits until this path answers with a 2xx status before switching traffic. Without a path, Infra Pilot waits until the port accepts connections. Checked only during a deploy."
- **Healthcheck timeout**: "Seconds to wait, at most 600. Empty uses the server default (60 s unless the operator changed it)."
- **Restart policy**: "On failure (default): restart after a crash, up to N times over the life of this deployment; after that it stays stopped until you deploy again. Always: restart whenever it stops. Never: do not restart. 0 retries means do not restart." Databases show "Always (managed)" (Task 1 PROD-3).
- Failed-deployment summary: D2 rule. The `predeploy` source label and colour (PROD-5). `lib/errors.ts`: `predeploy_failed` → "The pre-deploy command failed; the new version was not started. See the pre-deploy lines in the log." `health_check_failed` → "The app did not pass its health check; see the deploy log."

## Release-note lines (Part 1 gate, `release-note-plan4.md`)
- "Apps now use Railway's restart policy: after a crash they are restarted up to 10 times, counted over the life of the deployment; after that the app stays stopped until the next deploy. Before, apps always restarted. Pick **Always** under Settings → Deploy → Restart policy to keep the old behaviour. Databases still always restart. The new policy applies from each service's next deploy."
- "Pre-deploy command (for example migrations): runs once in the new image, with your variables and your private network, before the new version starts. Its output is in the deploy log. If it fails or runs longer than 10 minutes, the deploy stops and the running version keeps serving. It runs as `sh -c` without the image's ENTRYPOINT."
- "Health check path: the deploy waits for a 2xx answer on that path (default timeout 60 s, at most 600 s) before switching traffic. A failed check now says why in the deploy log."

RESULT: CHANGES REQUESTED (PROD-1..3 in this task's fix round; PROD-4 release note + backlog; PROD-5 to Task 12)
