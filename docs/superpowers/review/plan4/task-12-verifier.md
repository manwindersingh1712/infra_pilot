# Plan 4 Task 12 — Verifier report (UI: New menu, detect card, Settings tab, build logs)

Commit `aaafcd6` (squashed into `695e935`). Everything ran in detached worktrees in the session scratchpad: `v12` (suite, scratch binaries, UI dev server for the walk) and `v12mut` (mutations). The main tree (shared with other agents) was not used except for this file.

## 1. Suite (worktree `v12/cp-ui`)

| Command | Result |
|---|---|
| `npm ci` | installed (dev-dependency audit notice only) |
| `npm run lint` | `✖ 4 problems (0 errors, 4 warnings)` (all `react-hooks/exhaustive-deps`, pre-existing per the Engineer) |
| `npm run build` | `✓ built in 797ms` (tsc -b clean) |
| `npm run check:logic` | `ok: 91 checks passed` |
| `npm audit --omit=dev --audit-level=high` | `found 0 vulnerabilities` |

**Suite: PASS.**

## 2. Mutations (worktree `v12mut`; each applied with a checked perl substitution, `node scripts/check-api-logic.ts` run, file restored with `git checkout`; `git status --short` empty afterwards)

| # | Claim | Mutation | Result |
|---|---|---|---|
| M1 | `nextPollStep` keeps polling on 5xx | `err.status >= 500` → `>= 600` (a 5xx stops) | caught: `AssertionError … strictly deep-equal` (exit 1) |
| M1b | keeps polling on a poll 429 | `err.status === 429 \|\|` removed | caught (exit 1) |
| M1c | 5m15s window | `5 * 60_000 + 15_000` → `3 * 60_000` | caught: `180000 !== 315000` |
| M2a | `settingsDiff` never sends read-only text fields | `readOnly.has(k) \|\|` removed in the `TEXT_FIELDS` loop | caught (exit 1) |
| M2b | … read-only number fields | same in the `NUMBER_FIELDS` loop | **survives**: `ok: 91 checks passed` |
| M2c | … read-only choice fields | same in the `CHOICE_FIELDS` loop | **survives**: `ok: 91 checks passed` |
| M3a | `failureSummary` never uses stdout/stderr | `SUMMARY_SOURCES` gains `"stdout", "stderr"` | caught (exit 1) |
| M3b | tagged `[error] … [code]` line beats a later untagged one | tag preference removed (pure "latest wins") | caught: expected the `… [health_check_failed]` line |
| M4a | `defaultView` = Build while `building` | `"building"` → `"xbuilding"` | caught: `'deploy' !== 'build'` |
| M4b | failed with no deploy-phase line opens on Build | that branch disabled | caught: `'deploy' !== 'build'` |
| M4c | Build while `queued` | `status === "queued" \|\|` removed | caught: `'deploy' !== 'build'` |

**Mutations: 9 of 11 caught; survivors M2b/M2c** (VER-OBS-1 below). Every claim the brief named (5xx, read-only fields, stdout lines, defaultView) is caught for at least the text fields.

## 3. Real walk (throwaway stack, production-like mode, headless Chrome over CDP)

Setup (scratch `v12r/`): compose project `v12r` (postgres:16 on tmpfs, redis, clickhouse, registry:2, nginx:alpine, temporal dev), loopback ports 52001/52081/52123/52233/52379/52432; `migrate up` on that DB only. `api`, `worker` and `migrate` built from the `aaafcd6` (squashed into `695e935`) worktree, **with one scratch change: `PATCH` added to `Access-Control-Allow-Methods` in `internal/api/middleware.go:77`** (the Engineer's CORS blocker; without it the browser cannot save Settings). Both run under `env -i` from a scratch `.env`: `APP_ENV=production`, `CORS_ORIGINS=http://localhost:52173`, random `JWT_SECRET`/`ENV_ENCRYPTION_KEY`, `BUILDER_NAME=v12rbuilder` (new, created by the worker), `REGISTRY_HOST=localhost:52001`, `NGINX_CONTAINER=v12r_nginx`, `LEGACY_VOLUME_ROOT=off`, `EXPOSE_MANAGED_PORTS=false`. Logs: worker `msg="build logs: summary mode"`, `config.buildLogs=false`; API `addr=[::]:52080 devLogin=false`. UI: `VITE_API_BASE=http://localhost:52080 vite --port 52173`. Chrome `--headless=new --remote-debugging-port=52222` with a scratch profile, driven by the Engineer's CDP helper with the ports changed.

**Fixture with a `railway.json`:** a local git server cannot be used, because the worker's host guard (`gitsrc.ResolveRepoHost`) refuses loopback and private addresses, and so does the API. Instead the walk used the public repo `https://github.com/railwayapp-templates/fastapi`. Its `railway.json` has `build.builder: "NIXPACKS"` and `deploy.startCommand: "hypercorn main:app --bind \"[::]:$PORT\""`. Nothing was created on GitHub.

| Step | Result |
|---|---|
| `POST /auth/register` (new user), `POST /dev/login` | 200 `{token, refreshToken, user}`; dev login **404** (production) |
| New → GitHub repo → URL above → Create | Name placeholder `fastapi`; detect card `done`: "Railpack · python 3.13.18 / Detected: Python 3.13.18 / Install python -m venv … / Start hypercorn main:app --bind "[::]:$PORT" / **Config: railway.json.** / **NIXPACKS is treated as RAILPACK** (amber) / Deploy, Settings, Detect again" (shot `01-detect-card-railway-json`) |
| Card → Settings | Panel opens on Settings, **no origin badges, Start command editable** (`{"start":"","dis":false}`, shot `02a-settings-before-preview`) until **Preview detection** is clicked or a build exists (VER-OBS-2) |
| Settings → Preview detection | `origin-builder` and `origin-startCommand` = **"set in railway.json"**; Start command `disabled: true`, Builder select `disabled: true`; notes "NIXPACKS is treated as RAILPACK" (shot `02-settings-railway-json-badge`). Read-only fields show the placeholder `(detected)` and the Builder shows `Auto`, not the railway.json value (VER-OBS-3) |
| Variables: `V12_SECRET=<random sentinel>` set over the API, eye button clicked | value shown on screen; `localStorage` keys `["cp_token","cp_refresh"]` only, `sessionStorage` empty, no cookie, `indexedDB.databases()` = `[]`; **sentinel in local/session storage or cookie: false** (shot `03-variables-revealed`); sentinel in api/worker/vite/chrome logs: 0 hits |
| Deployments → Deploy Latest → View logs (summary mode) | deployment `deployed` (~1m50s), `builder: railpack`, `buildInfo.warnings` has the NIXPACKS line. **Build view: exactly one line, kind `info`: `BLD [info] Build output is turned off on this server; only hints and the failure reason are shown.`** No raw build output. API `GET /logs/deployments/:id` agrees: the `build` source holds only that `[info]` line (shot `04-build-view-summary`). After the deploy the view switches to Deploy (the hypercorn `Running on http://[::]:8080` line, `stderr`) |
| App via nginx `Host: <svc>.localhost` → 52081 | **HTTP 200** `{"greeting":"Hello, World!","message":"Welcome to FastAPI!"}` (start command from railway.json, port 8080 injected) |
| Settings: Build command `echo v12-build-step && exit 3` → Save (PATCH through the scratch CORS) | "Saved. Changes apply to the next deployment."; the badges now come from the last build's `buildInfo` (same two) |
| Deploy Latest → failed build → View logs | Opens on **Build**. Top: **"Deployment failed / The build failed: a build step exited with an error. [build_failed]"**, placed above the log list (DOM order checked). Lines: `info` (the summary-mode notice) and `error` `[error] The build failed: … [build_failed]`. No exit code, no `echo` output (shot `06-failed-build-summary`). The previous version still answers HTTP 200 |
| Process logs | `panic\|nondetermin`: 0 |

Screenshots: session scratchpad `v12-shots/` (01, 02a, 02, 03, 04, 04x, 05, 06).

**Walk: PASS** for summary-mode build logs, the failed-deployment summary, the `railway.json` read-only badge (with a real public repo) and no revealed value in browser storage. This needed the scratch CORS fix; the committed API still refuses `PATCH` in a browser (the Engineer's blocker, confirmed in the code at `aaafcd6` (squashed into `695e935`)).

## 4. Product items PROD-5 and PROD-6 (asked by the coordinator)

- **PROD-5 (the canvas node stays "Offline" after a deploy): reproduced, and it is pre-existing.** After the first deploy finished (`deployed`, app HTTP 200), the node still read `fastapi Offline`. After `location.reload()` it read `fastapi Online`. Why: `ServiceNode.tsx:70` shows `deploymentCount > 0` from the canvas load, and nothing reloads the canvas after a deploy. The new menu calls `onCreated(id)` before `deployService` (`NewServiceMenu.tsx:201/206`). The deleted `CreateServiceModal.tsx` did the same at `aaafcd6^` (squashed into 695e935) (`onCreated(id)` at :290, then `/deploy` at :300), and the panel's Deploy Latest never refreshed the canvas. Also, "Online" means only "has a deployment": after the failed second deploy the node still says Online (true here only because the old container keeps serving).
- **PROD-6 ("Source: clickhouse (0 total)" while streaming): reproduced, and it is pre-existing.** During and after the first deploy the header read `Source: clickhouse (0 total)` while the REST call `GET /logs/deployments/:id` said `{'source': 'redis', 'count': 2}`. The `Source:` header was already in `LogViewer.tsx` at `aaafcd6^` (squashed into 695e935) (line 118). The value comes from the server: the SSE `history` event's `meta` is `logs.Aggregator`'s merged path (`internal/logs/aggregator.go:116`), which labels warm+hot results `Source: "clickhouse"` with `TotalCount` = the ClickHouse row count (0 before the first flush), although the lines came from Redis. It is a backend labelling issue (or the UI could hide the header in stream mode), not something Task 12 introduced. The failed deployment later showed `Source: redis`.

## Findings

- **VER-OBS-1 (low, test gap):** in `settingsDiff`, removing the read-only guard for number fields (M2b) or choice fields (M2c) goes unnoticed by `check:logic`. These fields can come from a repo file (`healthcheckTimeout`, `restartPolicy`, `restartMaxRetries`, `builder`: `svcconfig/repoconfig.go:314-315`), and the walk showed `builder` read-only. The UI disables those inputs, so the user cannot change them; only the second line of defence is untested. One `check:logic` case with `readOnly = {builder, healthcheckTimeout}` and both changed would close it.
- **VER-OBS-2 (Product):** the detect card in the New flow found `railway.json`, but its result does not reach the Settings tab. "Settings" from the card shows no origin badges and leaves Start command editable until the user clicks Preview detection or a build exists. A user can type a start command that railway.json will override. Passing the card's result as the Settings preview would fix it.
- **VER-OBS-3 (Product, cosmetic):** a field set in railway.json is disabled but shows the placeholder `(detected)` (Start command) or `Auto` (Builder), not the effective value from `effective.settings` (`hypercorn main:app …`, railpack).
- **Confirmed blocker (Engineer's):** CORS `Access-Control-Allow-Methods` at `aaafcd6` (squashed into `695e935`) has no `PATCH` (`internal/api/middleware.go:77`), so Settings and "Set Target port" cannot save from a browser. The fix round owns it.
- PROD-5 and PROD-6: pre-existing, details in §4.

## Cleanup

Processes (API, worker, vite, Chrome) stopped. Removed: `cp-<deploymentId>` ×2, `cp-proj-<projectId>` (nginx disconnected first), the `localhost:52001/…` image, builder `v12rbuilder`, compose project `v12r` with its volumes and network, worktrees `v12` and `v12mut` (`git worktree prune`), the scratch dir (binaries, `.env`, Chrome profile, scripts). A Docker before/after diff shows only the fix-round agent's `t12fr_*` containers, network and three anonymous volumes (owners checked: `t12fr_redis`, `t12fr_clickhouse`, `t12fr_registry`). `cp_*`, `cp-builder`, the dev DB/Redis and the dev server on 5173 were not touched. No prune. Free disk 16 GiB. Kept: screenshots in the session scratchpad `v12-shots/`.

```
RESULT: PASS (conditional on the fix round's CORS PATCH fix)
1 Suite PASS: lint 0 errors / 4 pre-existing warnings, build ok, check:logic 91 ok, audit 0.
2 Mutations: 9/11 caught; M2b/M2c (read-only number/choice fields in settingsDiff) survive, VER-OBS-1.
3 Walk PASS (production-like, scratch CORS PATCH): summary-mode Build view = only the [info] line; failed build summary on top, Build view, no exit code; railway.json badge + read-only via a real public repo; revealed value never in browser storage.
4 PROD-5 and PROD-6 reproduced, both pre-existing.
```
