# Plan 4 Task 13 Step 1 — Verifier report (convert existing services)

Commit `50cf67e` (squashed into `aaebbf8`). Everything ran in detached worktrees in the session scratchpad: `v13s1` (suite, scratch binaries, UI dev server for the walk) and `v13s1mut` (mutations). The main tree was not used except for this file. Docker baseline (containers, volumes, networks, images, builders) recorded before starting, for the cleanup diff.

## 1. Suite (worktree `v13s1`)

| Command | Result |
|---|---|
| `go test -race -count=1 -p 2 ./internal/convert` | `ok infrapilot/internal/convert 1.373s` |
| `go test -race -count=1 -p 2 ./internal/store` | `ok infrapilot/internal/store 4.910s` |
| `go test -race -count=1 -p 2 ./internal/api` | `ok infrapilot/internal/api 41.789s` |
| `go test -race -count=1 -p 2 ./cmd/migrate` | `ok infrapilot/cmd/migrate 5.545s` |
| `go test -race -count=1 -p 2 ./internal/workflows` | `ok infrapilot/internal/workflows 10.115s`; `-run Replay -v`: `TestDeployWorkflowReplay/{deploy_history, deploy_history_build_info, deploy_history_port_discovery, deploy_history_predeploy}.json` and `TestDetectWorkflowReplay/{detect_history, detect_history_failed}.json` all PASS (every history in `testdata/`) |
| `go test -race -count=1 -p 2 ./internal/worker/build` | `ok infrapilot/internal/worker/build 6.401s` |
| `go vet ./...` | no output, rc 0 |
| `npm ci` (cp-ui) | installed (dev-dependency audit notice only) |
| `npm run lint` | `✖ 4 problems (0 errors, 4 warnings)` (pre-existing `react-hooks/exhaustive-deps`) |
| `npm run build` | `✓ built in 935ms` (tsc -b clean) |
| `npm run check:logic` | `ok: 97 checks passed` |

**Suite: PASS.**

## 2. Mutations (worktree `v13s1mut`; each applied with a checked perl substitution, the named packages run with `go test -count=1 -p 2` (or `node scripts/check-api-logic.ts`), the file restored with `git checkout`; `git status --short` empty after each)

| # | Claim | Mutation | Result |
|---|---|---|---|
| M1a | gate re-checked on the row read under the lock | `convert.Run`: `tx.GetServiceForUpdate` → `tx.GetService` (no row lock) | **survives** (convert, api, cmd/migrate all `ok`) |
| M1b | … | `convert.Run`'s own type gate → `if false` | survives (expected: `Propose` re-gates on the same locked row) |
| M1c | gate only outside the lock (no gate on the locked row at all) | both `Run`'s and `Propose`'s gates → `if false` | caught: `--- FAIL: TestProposeProblems`, `--- FAIL: TestConvertService`, `--- FAIL: TestConvertServiceGates` |
| M2a | a failed / unfinished detect is never proposed | `Run`: `if run.Status != store.DetectDone` → `if false` | caught: `--- FAIL: TestConvertServiceGates` (internal/api) |
| M2b | CLI lists a failed detect as a problem | `cmd/migrate`: `case run.Status == store.DetectFailed:` → `case false:` | caught: `--- FAIL: TestConvertServices` |
| M3a | docker gets targetPort from the single EXPOSE | `Propose`: `s.TargetPort = ptr((*p)[0])` deleted (line kept) | caught: `--- FAIL: TestPropose/docker_with_one_EXPOSE_→_dockerfile_+_target_port`, `TestConvertService`, `TestConvertServices` |
| M3b | worker reads the EXPOSE into the detect result | `Detect`: `res.LegacyImagePorts = a.legacyImagePorts(...)` dropped | caught: `--- FAIL: TestDetectActivityLegacyImagePorts/{one_port,two_ports,none,inspect_fails}` |
| M4a | `dryRun:true` never applies | handler passes `apply=true` always (errDryRun rollback kept) | caught: `--- FAIL: TestConvertService` |
| M4b | … | handler passes `apply=true` and the `errDryRun` rollback removed | caught: `--- FAIL: TestConvertService` |
| M4c | … | `Run`: the `if !apply { return }` early return deleted | caught: `TestConvertService` (api), `TestConvertServices` (cmd/migrate); `internal/convert` alone `ok` |
| M5a | UI "What changes" shows the NODE_ENV line | `whatChangesLines`: `case "node_env_dropped"` removed | caught: `AssertionError … actual: [ 'Target port will be set to 3000, …' ]` |
| M5b | … exact Product text | `;` → `,` in `CHANGE_NODE_ENV` | caught: `Expected values to be strictly equal` |
| M5c | UI shows the PORT line for JS types | `port_variable` case pushes nothing | caught: `actual: []` |

**Mutations: 11 of 13 caught.** M1b survives by design (double gate). **M1a survives (VER-OBS-1):** no test proves the row lock; the "under the lock" claim rests on code reading. Backstop that does exist: `ConvertServiceType` is conditional on the old type (`WHERE "serviceType"::text = $2`), so a concurrent conversion of the same row turns into `ErrNotFound` rather than a double write; a concurrent settings PATCH between the read and the write is not covered by anything.

## 3. Real walk (throwaway stack, `APP_ENV=development`, headless Chrome over CDP)

Setup (scratch `v13r/`): compose project `v13r` (postgres:16, redis, clickhouse, registry:2 all on tmpfs; nginx:alpine; temporal dev on tmpfs), loopback ports 55001/55081/55123/55233/55379/55432; `migrate up` on that DB only (rc 0). `api`, `worker`, `migrate` built from the `50cf67e` (squashed into `aaebbf8`) worktree, run under `env -i` from a scratch `.env`: `APP_ENV=development`, `CORS_ORIGINS=http://localhost:55173`, random `JWT_SECRET`/`ENV_ENCRYPTION_KEY`, `BUILDER_NAME=v13rbuilder` (new), `REGISTRY_HOST=localhost:55001`, `NGINX_CONTAINER=v13r_nginx`, `NGINX_PORT=55081`, `LEGACY_VOLUME_ROOT=off`, `RAILPACK_BIN=~/bin/railpack` (0.46.2). API log: `api listening addr=127.0.0.1:55080 devLogin=true`. UI: `VITE_API_BASE=http://localhost:55080 vite --port 55173`. Chrome `--headless=new --remote-debugging-port=55222`, scratch profile; driver = the Task 12 CDP helper with the ports changed.

Seed: `POST /dev/login`, `POST /projects`, `POST /services` ×2 (`node` = `https://github.com/heroku/node-js-getting-started`, `dock` = `https://github.com/docker/welcome-to-docker`), then on the throwaway DB `UPDATE "Service" SET "serviceType"='nodejs'|'docker'`. Both deployed with `POST /services/:id/deploy` (legacy path).

### Before (legacy builders)

| Service | Deployment | `curl -sI -H 'Host: <id>.localhost' 127.0.0.1:55081/` |
|---|---|---|
| `dock` (docker) | `deployed`, builder `dockerfile`, containerPort 3000, container env `NODE_ENV=production` (no PORT) | `HTTP/1.1 200 OK`, `Content-Type: text/html; charset=utf-8`, `Content-Length: 651`; body sha256 `63d8265e…eba8` |
| `node` (nodejs) | **`failed`**: worker `ActivityType=BuildImage` 5× `node:22.x-alpine: failed to resolve source metadata … not found` (the legacy generator turns `engines.node` `"22.x \|\| 24.x \|\| 26.x"` into `FROM node:22.x-alpine`) | `HTTP/1.1 404 Not Found`, `Content-Type: application/json` (nginx default server: no route) |

The `node` failure is the known pre-existing **VFY-1** (`review/plan2/cutover-verification.md:42`, `backlog.md:371`), not Task 13: the legacy JS generator cannot build this repo at all, so there is no "before" status to match for `node`. Also seen once: the two first builds raced on `docker buildx create` (`existing instance for "v13rbuilder" but no append mode`); the activity retry recovered (pre-existing, first build on a new builder only).

### UI walk

| Step | Result |
|---|---|
| Canvas | `nodes: [ 'node / Offline', 'dock / Online' ]` (shot `00-canvas`) |
| `node` panel | banner `data-step=banner`: **"Built with the old Node/Next/React builder. Switch to auto-detect to get Railpack builds, build-time variables and the new settings."** + **Switch to auto-detect**; deployment row badge "Legacy builder" (shot `node-1-banner`) |
| Switch to auto-detect | DetectCard autoStart → `done`: "Railpack / Detected: Node 22.24.0 / Install mkdir -p /app/node_modules/.cache && npm install / Start node index.js / Procfile parsing has changed. … / Detect again"; step `ready`; **What changes**: "Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps." (no NODE_ENV line: providers `node`); **Convert** button (shot `node-2-what-changes`). DB after the dry run: `node|nodejs|auto|` (unchanged) |
| Convert | `data-step=converted`: **"Converted. Deploy to build it with the new builder."** + **Deploy**; header type "App"; "Legacy builder" gone (shot `node-3-converted`). DB: `node|app|auto|`; API `service converted … from=nodejs` at 14:45:38, no deployment row created by it |
| Deploy | new deployment (`HEAD`, 14:45:39) BUILDING in the list (shot `node-4-deploy-clicked`) → **`deployed`, builder `railpack`, containerPort 8080, warnings `[]`, providers `["node"]`** |
| `dock` panel | banner: **"Built with the old Dockerfile builder. Switch to auto-detect to get build-time variables and the new settings; your Dockerfile is still used."** (shot `dock-1-banner`) |
| Switch to auto-detect | card "Dockerfile / Detect again"; **What changes**: "Target port will be set to 3000, the port your image declares." / "NODE_ENV=production will no longer be set; add it under Variables if your app needs it."; **Convert** (shot `dock-2-what-changes`) |
| Convert → Deploy | "Converted. Deploy to build it with the new builder." (shot `dock-3-converted`); DB `dock|app|dockerfile|3000`; Deploy → **`deployed`, builder `dockerfile`, containerPort 3000, warnings `[]`**; previous container retired (`stoppedAt` set) |
| Reload, `dock` panel | no banner; Settings: Target port `{value: '3000', disabled: false}`, Builder `{value: 'dockerfile', disabled: false}` (shot `dock-5-settings-after`); canvas `node / Online`, `dock / Online` |

### After

| Service | `curl -sI` | Container env |
|---|---|---|
| `dock` | `HTTP/1.1 200 OK`, `Content-Type: text/html; charset=utf-8`, `Content-Length: 651`; body sha256 `63d8265e…eba8` (**identical to before**) | `PORT=3000`, no `NODE_ENV` |
| `node` | `HTTP/1.1 200 OK`, `Content-Type: text/html; charset=utf-8`, `Content-Length: 9109`, `<title>Node.js Getting Started on Heroku</title>` (before: 404, the legacy build never worked) | `NODE_ENV=production`, `PORT=8080` |

API extras on the converted `dock`: another user `POST /services/:id/convert` → `404 {"error":"service_not_found"}`; owner again → `409 {"error":"convert_not_applicable"}`; no token → `401`. Logs: `panic|nondetermin` 0 in worker and API; the start command `node index.js` appears 0 times in either log; no WARN/ERROR except the BuildImage retries above and the dev-login notice.

Screenshots: session scratchpad `v13r-shots/` (00, node-1..4, dock-1..5).

**Walk: PASS.** Both converted services reach `deployed` with the new builders; `dock` answers the same status, content type and bytes as before; `node` could not be compared (its legacy build fails on VFY-1) and now answers 200 text/html.

## Findings

- **VER-OBS-1 (low, test gap):** removing the row lock from `convert.Run` (`GetServiceForUpdate` → `GetService`, M1a) goes unnoticed by every test. The SEC-5 "re-check under the lock" property is real in the code but unproven; `ConvertServiceType`'s `WHERE "serviceType" = from` is a backstop only against a concurrent conversion, not against a settings PATCH between the read and `UpdateServiceSettings`. A store test that holds the row with `FOR UPDATE` in a second transaction and asserts `Run` blocks would close it.
- **VER-OBS-2 (Product, minor):** after **Deploy** in the "Converted." banner, the banner stays as it was ("Converted. Deploy to build it with the new builder." with an enabled Deploy button) while the new deployment is BUILDING below it (shots `node-4`, `dock-4`). A second click would request another deploy. Hiding the banner (or showing "Deploying…/Deployment started") after a successful deploy call would avoid that. Not checked whether a second click queues a duplicate.
- **Pre-existing, not Task 13:** VFY-1 (legacy JS generator `node:22.x-alpine`) makes the legacy `node` "before" impossible; the conversion is in fact the fix for that service. Concurrent first builds race on `docker buildx create` (one retry).
- Note for the record: the main tree shows uncommitted changes from a concurrent fix round (`internal/convert`, `cmd/migrate`, `ConvertBanner.tsx`, …) and the `task-13-step1-{product,security,staff}.md` files. This report verifies `50cf67e` (squashed into `aaebbf8`) only, not those edits.

## Cleanup

Processes (API, worker, vite, Chrome) stopped (`pgrep` empty). Removed: `cp-<deploymentId>` ×2 (the first `dock` container was already retired by the redeploy; the failed `node` deploy never ran one), nginx disconnected and `cp-proj-<projectId>` removed, the `localhost:55001/…` images (3 tags), builder `v13rbuilder`, compose project `v13r` (tmpfs, `down -v --remove-orphans`) with its network, worktrees `v13s1` and `v13s1mut` (`git worktree prune`), the scratch dir `v13r/` (binaries, `.env`, token, Chrome profile, scripts). Docker before/after diff: volumes, networks, images and builders identical; containers differ only by testcontainers `reaper_858a…`/`reaper_2ae4…` created at 14:47-14:48, after my last test run (another agent's tests). `cp_*`, `cp-builder`, the dev DB/Redis and the user's dev servers untouched. No prune. Free disk 16 GiB. Kept: screenshots and the worker/API logs in the session scratchpad `v13r-shots/`.

```
RESULT: PASS
1 Suite PASS: race ok for internal/convert, internal/store, internal/api, cmd/migrate, internal/workflows (4 deploy + 2 detect replay histories), internal/worker/build; go vet clean; cp-ui lint 0 errors / 4 pre-existing warnings, build ok, check:logic 97 ok.
2 Mutations: 11/13 caught. Survivors: M1b (by design, Propose re-gates) and M1a (row lock untested, VER-OBS-1). Gate-outside-lock (M1c), failed detect proposed (M2a/M2b), EXPOSE target port dropped (M3a/M3b), dryRun applies (M4a/b/c), NODE_ENV line missing (M5a/b) all caught.
3 Walk PASS: banner texts, Switch → detect card → What changes → Convert → "Converted. Deploy…" → Deploy for both; both deployed (railpack 8080 / dockerfile 3000); dock same 200 text/html 651 bytes, same body; node before = failed legacy build (VFY-1), after = 200 text/html.
```
