# Plan 4 Part 1 gate — Verifier report

Commit `9e379c6` (HEAD of `go-migration`), checked out as a detached worktree `g1wt` in the session scratchpad. The main tree was not used except for this file. Logs: scratchpad `g1logs/`. Disk at start: 47 GiB free.

(Written incrementally; sections fill in as each phase finishes.)

## 1. Suite

`go test -race -count=1 -p 2 <pkg>` one package at a time (`internal/runtime` last, alone), from `g1wt/control-plane-go`:

| Package | Result |
|---|---|
| cmd/api | `ok infrapilot/cmd/api 15.669s` |
| cmd/migrate | `ok infrapilot/cmd/migrate 5.486s` |
| cmd/worker | `ok infrapilot/cmd/worker 1.699s` |
| internal/api | `ok infrapilot/internal/api 44.023s` |
| internal/auth | `ok 3.459s` |
| internal/config | `ok 1.317s` |
| internal/convert | `ok 1.305s` |
| internal/db | `ok 8.958s` |
| internal/gitsrc | `ok 1.289s` |
| internal/logging | `ok 1.282s` |
| internal/logs | `ok 13.536s` |
| internal/metrics | `ok 1.539s` |
| internal/secrets | `ok 1.314s` |
| internal/store | `ok 4.870s` |
| internal/svcconfig | `ok 1.408s` |
| internal/testutil | `ok 3.110s` |
| internal/tickets | `ok 5.189s` |
| internal/worker/build | `ok 6.962s` |
| internal/worker/outbox | `ok 5.369s` |
| internal/workflows | `ok 12.961s` |
| migrations | `? [no test files]` |
| internal/runtime | `ok infrapilot/internal/runtime 118.977s` (started 15:47:57, returned 15:50:03: no OBS-1 hold this time) |

| Command | Result |
|---|---|
| `go vet ./...` | no output, rc 0 |
| `golangci-lint run` | `0 issues.` rc 0 |
| `gosec -quiet -exclude=G204 ./...` | rc 1, `Issues : 1`: G101 `internal/worker/build/buildsecrets.go:23` (`const buildSecretEnvPrefix = "CP_BUILD_SECRET_"`, Confidence LOW) — the known baseline since Task 6 (`e511293`; recorded in task-6a/7/8/9 security reviews), an env-name prefix, not a credential. Type loading still fails on this toolchain ("could not import context … internal error in importing", backlog FS-5), so type-aware rules did not run. Not new. |
| `perl -e 'alarm 180; …' govulncheck ./...` | `No vulnerabilities found.` rc 0 |
| cp-ui `npm ci` | rc 0 |
| cp-ui `npm run lint` | `✖ 4 problems (0 errors, 4 warnings)` (pre-existing `react-hooks/exhaustive-deps`) |
| cp-ui `npm run build` | `✓ built in 1.38s` (tsc -b clean) |
| cp-ui `npm run check:logic` | `ok: 97 checks passed` |

Replay histories (`go test -race -run Replay -v ./internal/workflows`): `TestDeployWorkflowReplay/{deploy_history, deploy_history_build_info, deploy_history_port_discovery, deploy_history_predeploy}.json` and `TestDetectWorkflowReplay/{detect_history, detect_history_failed}.json` all PASS (every file in `testdata/`).

`E2E_PROJECT=gate1e2e E2E_TEMPORAL_PORT=56233 scripts/e2e-temporal.sh` (run after the stack phase): `e2e: PASS`, rc 0. internal/workflows: PASS `TestE2EDetectWorkflow`, `TestE2EDetectWorkflowErrorPath`, `TestE2ETeardownRealDocker`, `TestE2ETeardownRestartsAfterFailureOnly`, `TestE2ETeardownRunningStartIsSwallowed`, `TestE2EKillWorkerMidDeploy`, `TestE2ECancelDuringRunContainer`, `TestE2ECancelDuringSwitchRoute`, `TestE2ETwoDeploymentsOfOneServiceQueued`, `TestE2EStarterRejectDuplicate` (the three `TestE2ERecord*` skip without their env flags, by design) → `ok infrapilot/internal/workflows 25.453s`; internal/worker/outbox: PASS `TestE2ERealUnavailableErrorIsTransient`, `TestE2ERealAlreadyStartedIsNotAnError`, `TestE2ETeardownRunbookRestart` → `ok 3.437s`; container `gate1e2e_temporal` torn down.

**Suite: PASS** (gosec's single finding is the documented baseline).

## 2. Fixture deploys (throwaway stack `gate1`)

Setup (scratch `gate1/`): compose project `gate1` (postgres:16, redis, clickhouse, registry:2, nginx:alpine, temporal dev; tmpfs data), loopback ports 56432/56379/56123/56601 (registry)/56081 (nginx)/56233; `migrate up` on that DB only (rc 0). `api`, `worker`, `migrate` built from the `g1wt` worktree, run under `env -i` from a scratch `.env`: `APP_ENV=development`, random `JWT_SECRET`/`ENV_ENCRYPTION_KEY`, `BUILDER_NAME=gate1builder` (new), `REGISTRY_HOST=localhost:56601`, `NGINX_CONTAINER=gate1_nginx`, `NGINX_PORT=56081`, `LEGACY_VOLUME_ROOT=off`, `RAILPACK_BIN=~/bin/railpack` (0.46.2). Logs: `api listening addr=127.0.0.1:56080 devLogin=true`, `worker up taskQueue=deployments temporal=127.0.0.1:56233`.

Per fixture (`gate1/fixture.sh`, sequential): `POST /services {projectId, name, repoUrl: https://github.com/manwindersingh1712/infra-pilot-fixtures}` → `PATCH /services/:id/settings {rootDirectory}` → `POST /services/:id/detect` + poll → `POST /services/:id/deploy` → poll `GET /deployments`; while `building`, `GET /logs/deployments/:id?sources=build` is polled to prove live build lines; then `curl -H 'Host: <id>.localhost' 127.0.0.1:56081/`.

| Fixture (rootDirectory) | Detect card (builder / providers / versions / install / build / start / warnings) | Deploy | Live build lines | Build lines total | HTTP via nginx |
|---|---|---|---|---|---|
| express (`express`) | railpack / node / node 22.24.0 / `mkdir -p /app/node_modules/.cache && npm install` / – / `npm run start` / [] | `deployed` 94 s, railpack, containerPort 8080, warnings [] | 1 at +3 s | 315 | `200 text/plain` `express ok` |
| nextjs (`nextjs`) | railpack / node / node 22.24.0 / npm install / `npm run build` / `npm run start` / [] | `deployed` 67 s, railpack, 8080, [] | 38 at +3 s | 150 | `200 text/html` (Next HTML) |
| vite-spa (`vite-spa`) | railpack / node / node 22.24.0, caddy 2.11.9 / npm install / `npm run build` / `caddy run --config /Caddyfile --adapter caddyfile 2>&1` / [] | `deployed` 31 s, railpack, 8080, [] | 14 at +3 s | 125 | `200 text/html` `<title>vite-spa</title>` |
| fastapi (`fastapi`) | railpack / python / python 3.13.18 / `python -m venv /app/.venv && pip install -r requirements.txt` / – / `uvicorn main:app --host 0.0.0.0 --port ${PORT:-8000}` / [] | `deployed` 45 s, railpack, 8080, [] | 28 at +3 s | 258 | `200 application/json` `{"ok":true}` |
| gohttp (`gohttp`) | railpack / golang / go 1.23.12 / `go mod download` / `go build -ldflags="-w -s" -o out` / `./out` / [] | `deployed` 28 s, railpack, 8080, [] | 14 at +4 s | 86 | `200 text/plain` `gohttp ok` |
| dockerfile (`dockerfile`) | dockerfile / – / – / – / – / – / [] | `deployed` 9 s, dockerfile, 8080, [] | 6 at +3 s | 45 | `200 text/html` `dockerfile ok` |
| monorepo (`monorepo/apps/api`) | railpack / node / node 22.24.0 / npm install / – / `npm run start` / [] | `deployed` 12 s, railpack, 8080, [] | 19 at +3 s | 110 | `200 text/plain` `monorepo apps/api ok` |
| ignores-port (`ignores-port`) | railpack / node / node 22.24.0 / npm install / – / `npm run start` / [] | `deployed` 25 s, railpack, **containerPort 5000**, warnings `["App listens on port 5000, not on PORT=8080; traffic was routed to 5000. Set Target port to 5000 in Settings to make this permanent."]` | 36 at +4 s | 111 | `200 text/plain` `ignores-port ok` |

The UI (headless Chrome, below) shows the ignores-port warning in the service panel with the **Set Target port to 5000** button (shot `ignores-port-warning`). All cards match the fixture README.

Note: the gate text says `rootDirectory=apps/api` for the monorepo; the fixture repo keeps the monorepo under `monorepo/`, so the equivalent is `monorepo/apps/api` (as the caller specified).

### `docker buildx du --builder gate1builder --verbose`

Every cache mount id has the form `<32 hex>-<name>`: `grep -o 'with id "[^"]*"' | grep -vcE 'with id "[0-9a-f]{32}-[a-z-]+"'` → `0`. Seven distinct prefixes for the seven Railpack services (the Dockerfile fixture has no cache mount). No service id appears anywhere in the output (`grep -c <serviceId>` → 0 for all eight). Sample lines:

```
cached mount /app/.next/cache from exec npm run build with id "518254cdfaf7b25aa0040496679c7944-next"
cached mount /root/.npm from exec npm install with id "518254cdfaf7b25aa0040496679c7944-npm-install"
cached mount /app/node_modules/.vite from exec npm run build with id "0c800bbed06c9fe25af36b3577e31ce2-vite"
cached mount /opt/pip-cache from exec python -m venv /app/.venv with id "1070303d3f517f84d7540840325195d3-pip"
cached mount /root/.cache/go-build from exec go mod download with id "8e4362b13adb79b75037dd1b2929e2f5-go-build"
cached mount /var/cache/apt from exec sh -c apt-get update && apt-get install -y libatomic1 with id "cbfd08c7dc2ce7a161afccd710393e0e-apt"
```

**CTO SEC-1 check: PASS.**

### Convert banner walk (headless Chrome over CDP, vite on `localhost:56173`)

Seed: two services created through the API and then, on the throwaway DB only, `UPDATE "Service" SET "serviceType"='docker'` (`legdock`, rootDirectory `dockerfile`) and `'nodejs'` (`legnode`, rootDirectory `express`). `legdock` deployed first on the legacy path: `deployed`, builder `dockerfile`, containerPort 8080, `200 text/html` `dockerfile ok`.

| Step | Result |
|---|---|
| Canvas | 10 nodes; `legdock / Online`, `legnode / Offline` (shot `00-canvas`) |
| `legdock` banner | "Built with the old Dockerfile builder. Switch to auto-detect to get a PORT variable, the Target port setting and port discovery. The image is still built the same way." + **Switch to auto-detect** (shot `legdock-1-banner`) |
| Switch | card "Dockerfile / Detect again"; step `ready`; **What changes**: "Target port will be set to 8080, the port your image declares." / "NODE_ENV=production will no longer be set; add it under Variables if your app needs it."; **Convert** (shot `legdock-2-what-changes`) |
| Convert | "Converted. Deploy to build it with the new builder." + **Deploy** (shot `legdock-3-converted`); DB `legdock|app|dockerfile|8080` |
| Deploy | banner gone after the click (VER-OBS-2 fix holds); new deployment `deployed`, builder `dockerfile`, containerPort 8080, warnings []; previous deployment `stoppedAt` set; `200 text/html` `dockerfile ok` (same as before) |
| `legnode` banner | "Built with the old Node/Next/React builder. Switch to auto-detect to get Railpack builds, build-time variables and the new settings." (shot `legnode-1-banner`) |
| `legnode` **Deploy Latest** | deployment `failed`, builder null; BuildImage `Attempt=1` only (non-retryable); build log `[error] This service uses the old Node/Next/React builder, which has been removed. Switch it to auto-detect (Switch to auto-detect on the service), then deploy again. [builder_removed]`; **View logs** → failure summary "Deployment failed / This service uses the old Node/Next/React builder, which has been removed. …" (shots `legnode-2-state`, `legnode-3-failure-summary`) |

Logs: `panic|nondetermin` 0 in worker and API; the only worker ERROR is the expected `builder_removed` BuildImage error.

**Walk: PASS.** Observation (Product, minor, VER-OBS-G1): for a legacy JS row the panel still offers an enabled **Deploy Latest**, and the deployment row shows only FAILED + "Legacy builder" badge; the reason appears only after **View logs**. The banner text does not say the service cannot deploy until switched. Acceptable (the failure summary is explicit), but Product may want the JS banner to say so up front. (The walk ran at `9e379c6`. The later fix round `5896b6b` says JS types now get 409 `builder_removed` on deploy, plus banner/UI changes. I did not walk the UI again at `5896b6b`.)

**Item 2: PASS.**

### Stack teardown

API, worker, vite and Chrome stopped (no process left). Removed: the 11 `cp-<deploymentId>` containers, `cp-proj-cmybessk20002pz3ngdhkesqo` (nginx disconnected first), all `localhost:56601/*` images (0 left), builder `gate1builder` and its state volume, compose project `gate1` (`down -v --remove-orphans`), scratch binaries, `.env`, token, build dir and Chrome profile. Kept: logs, detect JSON, build logs, `du.txt` and screenshots in scratchpad `gate1/`.

## 3. Worker image + smoke-prod

Per the coordinator, run at `5896b6b` (gate fix round, rewritten `smoke-prod.sh`) in a detached worktree `g1sp`, `SMOKE_PROJECT=gate1-smoke`, default loopback ports 18880/18443/15001/18233. `up --build` builds the api, worker (`cmd/worker/Dockerfile`, Railpack 0.46.2 + baked mise 2026.12.12) and caddy images.

| Run | Result |
|---|---|
| try 1 (`smoke-try1.log`) | `smoke: FAIL: compose up failed` — `[api build 4/6] go mod download`: `proxy.golang.org … stream error: stream ID 533; INTERNAL_ERROR; received from peer` (transient network error, not the code). Teardown clean (0 containers/volumes/networks). |
| try 2, script as committed (`smoke-try2.log`) | everything up to the clone-pin check passes, then **`smoke: FAIL: libcurl did not take the pin`**, rc 1. Teardown clean. |
| try 3, scratch copy with only the pin assertion widened (below) | `SMOKE_OK`, rc 0 |

### VER-G1 (FAIL, script bug, not a product bug): the clone-pin assertion does not match this image's libcurl

`smoke-prod.sh:373` requires the literal `Added github.com:443:127.0.0.1 to DNS cache`. The worker image ships `git 2.52.1-r0` / `libcurl 8.23.0-r0` (Alpine 3.23), whose trace says it differently. Run by hand in the built worker image (`docker run --read-only --tmpfs /tmp:noexec … -e GIT_TRACE_CURL=1 git -c http.curloptResolve=github.com:443:127.0.0.1 … ls-remote https://github.com/manwindersingh1712/infra-pilot-fixtures`):

```
== Info: [DNS] added github.com:443:127.0.0.1 to cache
== Info: Hostname github.com was found in DNS cache
== Info: IPv4: 127.0.0.1
== Info:   Trying 127.0.0.1:443...
== Info: connect to 127.0.0.1 port 443 from 127.0.0.1 port 56946 failed: Connection refused
fatal: unable to access 'https://github.com/manwindersingh1712/infra-pilot-fixtures/': Failed to connect to github.com:443 after 0 ms: Could not connect to server
```

So the **property holds** (libcurl takes the pin, tries only 127.0.0.1 and fails at once; STAFF-10 is proven for the Alpine git), but the committed script fails on it. Fix: match both spellings, e.g. `grep -qiE "added github.com:443:$PIN to (DNS )?cache"` (that is the one change in the scratch copy used for try 3; the copy was deleted afterwards).

### Try 3 (`smoke.log`), every check

| Check | Output |
|---|---|
| isolation | `CONFIG_OK`; names `gate1-smoke-*`, networks `gate1-smoke_{net,default,edge}`, all volumes `gate1-smoke_*`, published `127.0.0.1:18880 18443 15001 18233` |
| migrate / readyz / TLS / redirect / CORS / UI / SPA / edge headers | `migrate (one-shot): exit 0`; `readyz via Caddy: {"ok":true}`; `issuer: CN=Caddy Local Authority - ECC Intermediate`; `308 https://api.prodsmoke.test/readyz`; `access-control-allow-origin: https://app.prodsmoke.test`; bundle calls `https://api.prodsmoke.test`; SPA fallback 200; HSTS, frame-ancestors, no-cache, immutable, `/assets/nope.js` 404: ok |
| worker / Temporal / hardening | `worker up … temporal:7233 routesDir=/routes`; namespace `default` REGISTERED; api/worker/migrate `readonly=true capdrop=[ALL] no-new-privileges`; caddy adds only `CAP_NET_BIND_SERVICE`; worker rootfs write refused |
| **/tmp noexec** | `/proc/mounts`: `tmpfs /tmp tmpfs rw,nosuid,nodev,noexec,relatime,size=1048576k 0 0`; a busybox copied to `/tmp` → `exec: "/tmp/smoke-noexec": permission denied` |
| **baked mise** | `/tmp/railpack/mise/mise-2026.12.12 -> /opt/railpack/mise-2026.12.12 (worker arch aarch64)`; `worker build logs: summary mode` |
| **clone pin** | `pinned ls-remote tried: Trying 127.0.0.1:443...`; `in-image git honours http.curloptResolve: ok` |
| **detect in the image** | app service (Plan 4 body, root `express`) → `detect: {"status":"done","builder":"railpack","providers":["node"],"versions":{"node":"22.24.0"},"start":"npm run start"}` |
| **Railpack build in the image** | `deployed after 101s`, `{"status":"deployed","builder":"railpack","warnings":[]}`; `no download into /tmp: ok`; app via Caddy → nginx: `express ok` |
| **summary mode, one failing build** | deployment `failed after 15s`; Redis stream and `GET /logs/deployments/:id?sources=build` both hold exactly `[info] Build output is turned off on this server; only hints and the failure reason are shown.` and `[error] The build failed: a build step exited with an error. [build_failed]` — no marker, no `#n` BuildKit lines, no exit code |
| SSE / rate limit | `SSE: 200 … text/event-stream events= 1 history`; `login attempts through Caddy: 401 401 401 401 401 429`; from Caddy's own address `401` (separate bucket) |
| teardown | both services `DELETE … -> 202`; 0 project containers/volumes/networks left, smoke builder gone, built api/worker/caddy images removed by `down --rmi local` |

Afterwards I removed the two images compose pulled for the run (`temporalio/ui:2.61.0`, `temporalio/auto-setup:1.29.7`; neither was present before) and my hand-built `gate1-worker:pin`. Image and volume lists match the pre-run snapshot. The image builds left about 3.3 GB of build cache in `desktop-linux` (`docker system df`: Build Cache 3.284 GB, 2.517 GB reclaimable). I did not prune it (no prunes allowed); the user can decide.

**Item 3: FAIL as committed (VER-G1, a one-line script assertion); every gate property PASSES** (noexec /tmp, baked mise, detect + Railpack build in the image, summary mode, clone pin).

## Cleanup

Worktrees `g1wt` and `g1sp` removed (`git worktree prune`). `cp_*`, `cp-builder`, the dev DB/Redis and the user's dev processes were never touched. No prune. Free disk at the end: 43 GiB.

```
RESULT: PASS with one script failure (VER-G1)
1 Suite PASS: 22 packages race ok (internal/runtime 119 s, no hold); vet clean; golangci-lint 0 issues; gosec 1 = known G101 baseline; govulncheck none; e2e-temporal PASS (all E2E cases + 6 replay histories); cp-ui lint 0 errors/4 warnings, build ok, check:logic 97 ok.
2 Fixtures PASS: all 8 deployed, HTTP 200 via nginx, live build lines, cards as expected; ignores-port warning in API and UI; buildx du: every cache id <32hex>-<name>, 7 prefixes, no service id; banner walk: docker converts and redeploys (same 200), JS deploy fails with builder_removed and the failure summary says to switch.
3 smoke-prod @5896b6b: FAIL as committed at the clone-pin grep (libcurl 8.23 prints "[DNS] added … to cache"); with only that assertion widened: SMOKE_OK, so noexec /tmp, baked mise, in-image detect + Railpack build, summary mode and the clone pin all hold.
```
