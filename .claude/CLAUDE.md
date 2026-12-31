# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

> **Go + Temporal migration:** complete, pending the Plan 3 final gate (Task 5). Status, plans, role briefs and review logs: `docs/superpowers/START-HERE.md`. Never delete code in `control-plane/` (the Node backend is kept as a frozen reference).

## Project Overview

Infra Pilot is a minimal control plane + UI for managing projects, services and deployments.

- **Go backend** in `control-plane-go/` (module `infrapilot`): `cmd/api` (HTTP API), `cmd/worker` (Temporal worker, outbox starter, log flush), `cmd/migrate` (goose schema migrations, `encrypt-env` and `convert-services`).
- **Temporal** runs deployments, teardowns and detect previews as workflows.
- **Postgres** for state; the schema is owned by goose (`control-plane-go/migrations`).
- **Redis** for hot logs (10 minutes), log pub/sub and one-time stream tickets.
- **ClickHouse** for log history (30 days).
- **Docker** builds images (`docker buildx`, builder `cp-builder`) and runs containers; a local registry stores images.
- **nginx** routes `<serviceId>.<SERVICE_BASE_DOMAIN>` to tenant containers. In production **Caddy** is the public edge in front of the API, the UI and nginx.
- **UI**: `cp-ui/`, React 19 + Vite.
- `control-plane/` is the **frozen Node reference** (`control-plane/FROZEN.md`, git tag `node-final`): never edit or run it. It still contains Prisma; do not run `npm run prisma:migrate`, `prisma migrate dev`, `prisma db push` or `prisma db pull` against the dev DB (Prisma sees `goose_db_version` as drift and `migrate dev` offers to wipe the database).

## Repository Structure

```
control-plane-go/           # Go backend (module infrapilot)
├── cmd/api|worker|migrate  # binaries (each has a Dockerfile next to it where needed)
├── internal/               # api, auth, config, db, gitsrc, logging, logs, metrics,
│                           # runtime, secrets, store, testutil, tickets, worker, workflows
├── migrations/             # goose SQL migrations
├── infra/nginx/            # nginx.conf, conf.d (routes/ is written by the worker; only .gitkeep is tracked)
├── infra/caddy/            # Caddyfile + Dockerfile (Caddy with the built UI; prod only)
├── scripts/                # install-railpack.sh, smoke-worker.sh, smoke-prod.sh, e2e-temporal.sh, compare-api.sh
├── docker-compose.yml      # dev infrastructure (every port on 127.0.0.1)
└── docker-compose.prod.yml # production overlay (Caddy edge, Temporal on Postgres, migrate)

cp-ui/                      # React 19 + Vite frontend (port 5173)
control-plane/              # FROZEN Node backend (reference only)
```

## Development Commands

All backend commands run from `control-plane-go/`.

```bash
cd control-plane-go
docker compose up -d          # postgres, redis, clickhouse, registry, nginx, temporal (dev server)
go run ./cmd/migrate status   # read-only
go run ./cmd/migrate up       # apply migrations
go run ./cmd/api              # API on :8080
go run ./cmd/worker           # worker; Temporal UI at http://localhost:8233
```

The worker needs the pinned Railpack CLI: `scripts/install-railpack.sh 0.46.2 "$HOME/bin"` (sha256-checked against the release's `checksums.txt`), then put `~/bin` on `PATH` or set `RAILPACK_BIN`. `scripts/smoke-worker.sh` needs it on `PATH`.

`cmd/api`, `cmd/worker` and `cmd/migrate` read `control-plane-go/.env` (godotenv). `go run ./cmd/migrate baseline` is only for a Node-era database (needs `_prisma_migrations`).

Tests and lint:

```bash
go test ./...                              # full suite; integration tests need Docker (testcontainers)
go test -short ./...                       # unit tests only
go test ./internal/store/ -run TestName    # one test
golangci-lint run
scripts/smoke-worker.sh                    # throwaway compose project smoke test of the worker
scripts/e2e-temporal.sh                    # real-Temporal e2e (kill-worker, cancel, queued pair, reject-duplicate)
```

UI:

```bash
cd cp-ui
npm run dev       # http://localhost:5173 (open it as localhost, not 127.0.0.1: CORS)
npm run lint      # eslint
npm run build     # tsc -b && vite build (this is also the typecheck)
```

### Production (single VM, Caddy edge)

```bash
cd control-plane-go
cp .env.production.example .env.production   # fill in every value; never commit it
docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production up -d --build
```

- **Caddy** owns the only public ports, 80 and 443 (Let's Encrypt): `https://API_HOST` → `api:8080`, `https://APP_HOST` → the built UI (baked into the Caddy image with `VITE_API_BASE=https://API_HOST`), every other host over plain HTTP → `nginx:80` (tenant apps). The API, nginx, Postgres, Redis, ClickHouse and Temporal publish no host port; the registry and the Temporal UI stay on `127.0.0.1` (Temporal UI through an SSH tunnel).
- Temporal runs on the shared Postgres (`temporalio/auto-setup`), not the SQLite dev server.
- A one-shot **`migrate`** service runs `migrate up` before the API and the worker start (a Node-era DB must be baselined first).
- `scripts/smoke-prod.sh` tests the overlay on a dev machine in an isolated compose project (own names, volumes, loopback ports, Caddy's local CA); it never touches the dev stack.
- Runbook (requirements, DNS, first bring-up, migrations, upgrades, backups): `docs/superpowers/runbook/prod-compose.md`.

## Architecture

### Deploy flow

1. The API receives `POST /services/:id/deploy` and writes a `Deployment` row and an `OutboxEvent` in one transaction.
2. The worker's **outbox starter** claims pending events (`FOR UPDATE SKIP LOCKED`) and starts a Temporal workflow per event (failed starts retry with backoff; after 10 attempts the event is `dead`).
3. `DeployWorkflow` (workflow ID `deploy-<deploymentId>`, task queue `deployments`) runs activities: load the job, claim it (conditional status update), build the image (its output goes to the build log when `BUILD_LOGS` is on; a missing or private repo, a refused redirect and an NXDOMAIN repo host fail non-retryable `repo_unreachable`) (clone first: the repo host is resolved and refused, non-retryable `repo_host_forbidden`, when any address is private, loopback, link-local/metadata or otherwise non-public, and git is pinned to the checked address with redirects off; then `docker buildx build --builder cp-builder --load` and `docker push`; managed databases (`mongodb`, `redis`, `postgres`, `mysql`) skip the build), claim the deploy, ensure the project network, run the pre-deploy command when the service has one (workflow version `predeploy`), run the container, wait until healthy, switch the nginx route, mark deployed, retire the previous containers, start the log stream. Managed DBs ensure credentials and the volume and retire the previous container *before* the new one runs (two DB processes must never share a data directory); they have no route.
4. On failure (`internal/workflows/deploy.go`):
   - before the route switch: the deployment is marked `failed` and the new container removed;
   - switch attempted but its outcome unknown: the route is reverted first, the container is removed only if the revert succeeded, then the deployment is marked `failed`;
   - route already switched (or `MarkDeployed` may have committed): the container is kept and the route is not reverted; the deployment is marked `failed` (never overwriting a `deployed` row); no container reconciler exists yet (backlog), so a leftover container needs manual cleanup;
   - after `MarkDeployed` (retire, log stream): the deployment stays `deployed`; only the workflow run fails.

Deployment states: `queued → building → deploying → deployed`, or `failed`; retired deployments get `stoppedAt`.

### Delete flow

`DELETE /services/:id?purgeData=true|false` (`purgeData` is required for managed databases (`mongodb`, `redis`, `postgres`, `mysql`): 400 `purge_choice_required` without it) soft-deletes the service and writes a `teardown.requested` outbox event; the starter runs `TeardownWorkflow` (ID `teardown-<serviceId>`), which cancels in-flight `deploy-<id>` workflows, removes containers and the route, and with `purgeData=true` erases the managed volume. Runbook for stuck teardowns: `docs/superpowers/runbook/teardown-stuck.md`.

### Detect preview flow

`POST /services/:id/detect` writes a `DetectRun` row and a `detect.requested` outbox event (payload `{detectRunId}`) in one transaction; the starter runs `DetectWorkflow` (ID `detect-<runId>`, task queue `deployments`, run timeout 4m30s): `StartDetect` (queued → running; a run older than about 1m15s, which could not finish inside the API's 5-minute window, is finished as `detect_timeout` instead), `Detect` (reads the service from the store, clones the branch tip through the build's SSRF guard into `<BUILD_WORKDIR>/detect-<runId>`, runs Detect without building, removes the dir; clone step capped at 60 s and `railpack prepare` at 2 min, so a repo whose prepare needs longer builds fine but previews as `detect_timeout`/`detect_unavailable`), `FinishDetect` (stores the public result or `{code, hints}`; always on a disconnected context; a run finished after the 5-minute window is stored as `detect_timeout`). Worker startup removes leftover `detect-*` work dirs (so run one worker per `BUILD_WORKDIR`). Metric: `cp_detect_runs_total{outcome}`.

### Containers and networks

- Per-project network `cp-proj-<projectId>`; each service has the alias `svc-<serviceId>` on it; nginx joins every project network (the worker reattaches it at startup).
- Private networking (Plan 4 P2-3): every service's container (apps and managed databases) also gets the alias `<slug>.internal` (`workflows.PrivateDomain`), never the bare slug, so other services of the same project reach it at `http://<slug>.internal:<port>`; another project's network cannot resolve it. Aliases are checked as DNS names (labels of letters, digits and inner hyphens, 1-63 characters; a leading digit is fine). The slug is the one the deploy loaded at its start (`LoadJob`): `BuildInput` carries the name and slug to `BuildImage`, so the build's `INFRAPILOT_PRIVATE_DOMAIN` agrees with the container's alias when the service is renamed mid-deploy (a pre-P2-3 history sends neither and the build reads the store). A rename takes effect on the next deploy; a service deployed before P2-3 gets the domain on its next deploy. Before `docker run`, `RunContainer` calls `Docker.ReleaseAlias`: any container on the project network of **another** service that still holds `<slug>.internal` (a renamed service not redeployed since, a deleted one whose teardown has not removed it yet) is disconnected and reconnected with its other aliases, so it keeps `svc-<id>` and loses only the domain (a brief network blip for that stale container); the service's own previous container keeps it until it is retired, like `svc-<id>`. The reconnect runs detached from the activity's cancel (30 s, 3 tries); when it still fails the worker logs ERROR with the service id, the container id and the `docker network connect …` command to run by hand, since the next attempt no longer sees that container (no reconciler yet). First `RunContainer` re-reads the service (`GetJob`): if it was renamed since the deploy started (its slug differs from the start snapshot) or deleted, the container gets `svc-<id>` only and nothing is released (INFO line), so a stale deploy never takes the domain from the service that owns it now; `INFRAPILOT_*` keep the start snapshot until the next deploy. A failed release fails the run attempt (retryable). Settings > Networking always adds "Active once the service is deployed under this name…" under the domain. Data inside the existing activity: no workflow version.
- Container `cp-<deploymentId>`; managed data volume `cp-vol-<serviceId>`.
- Every container gets limits (`CONTAINER_MEMORY`, `CONTAINER_CPUS`, `CONTAINER_PIDS`), `--cap-drop ALL` plus an allow-listed add-back, and `no-new-privileges`. App containers publish no ports; managed DB ports are published on 127.0.0.1 only in development (`EXPOSE_MANAGED_PORTS`).
- Container port: `app`/`image` services listen on the `targetPort` setting, else the service's own `PORT` variable (digits, 1 to 65535; anything else fails the deploy as non-retryable `invalid_port_variable`), else 8080 (`workflows.DefaultAppPort`); the container gets `PORT=<that port>` unless the owner set `PORT`. Without a target port, an image that EXPOSEs exactly one other port adds the deployment warning "Image declares port 80 (EXPOSE); the app was given PORT=8080. This is fine if the app reads PORT. If it does not answer, set Target port to 80 in Settings." `NODE_ENV=production` is added only for a build whose providers include `node`. A legacy `docker` service keeps the Node-era rule until converted (`nodejs`/`nextjs`/`react` rows no longer deploy): the lowest EXPOSEd port, else `DEFAULT_CONTAINER_PORT`, no `PORT` injected, always `NODE_ENV=production`. Deployment warnings are capped at 20 per deployment, 500 characters each, duplicates dropped.
- A health check runs before the route switch: a TCP probe from a `PROBE_IMAGE` container on the project network, or, when the service's `healthcheckPath` is set (dashboard or repo file), an HTTP GET of `http://cp-<id>:<port><path>` with busybox `wget --spider` (one argv element, no shell; nobody, read-only, no capabilities) that must answer 2xx. The HTTP probe container is named `cp-probe-<random>` (label `cp.oneshot=probe`) and runs `--init` + `timeout -s KILL 8 wget …`, because wget's `-T 2` is per header line and an app that drips headers would keep it alive; the docker client has a 10 s timeout, after which the container is removed (`rm -f` bounded to 5 s; it also ends by itself within 8 s, `--rm`). With a path, discovery checks its candidate port over HTTP too. It waits the service's `healthcheckTimeout` when set, else `HEALTH_TIMEOUT_SECONDS`, never more than 600 s. App containers are retired after `MarkDeployed`; a managed DB's old container is retired before the new one starts.
- Restart policy (Plan 4 Task 10, from the service settings): `on_failure` (the default) → `--restart on-failure:<restartMaxRetries>` (default 10; 0 → `no`, because docker reads `on-failure:0` as unlimited), `always` → `unless-stopped`, `never` → `no`. Managed databases always use `unless-stopped`. Behaviour change: app services used `unless-stopped` before Task 10 and move to `on-failure:10` on their next deploy.
- Pre-deploy command (`preDeployCommand`, e.g. a migration; workflow version `predeploy`): after `EnsureNetwork`, before `RunContainer`, `PreDeploy` pulls the new image (up to 3 tries inside the activity: the command has not run yet) and runs it as `cp-pre-<deploymentId>` (labels `cp.oneshot=true`, `cp.stack=<installation>`, `cp.serviceId`): `docker create … --entrypoint sh <image> -c <command>` (project network, no network alias, the app's env through an env file deleted right after create, same `PORT`/`NODE_ENV`, the usual limits, `--cap-drop ALL` + tenant caps, `no-new-privileges`), `docker start`, `docker logs -f` (streams the container's output; only a failure message of `docker logs` itself can also reach the log, never a variable value), `docker wait` (the exit code is always the command's, 125 included; docker's create/start/wait errors never reach the tenant log, the container's output never reaches an error), then `docker rm -f`. An image without `sh` (or another missing entrypoint) fails at `docker start`; its state's 127/126 is reported as the command's exit code. The command is capped at 10 min, and never closer than 30 s to the activity deadline (activity: one attempt, 15 min StartToClose, CTO-6; 60 s heartbeat timeout, beats every 5 s, and the worker caps the SDK's heartbeat batching at 5 s (`MaxHeartbeatThrottleInterval`), so a teardown's cancel arrives within about 5 s). Exit 0 continues; any other exit is non-retryable `predeploy_failed: exit <n>`, the deployment fails before anything is started or switched (the previous deployment keeps serving). The failure cleanup also removes `cp-pre-<id>` (a dead worker leaves it running), and at startup, before it takes tasks, the worker removes the `cp.oneshot=true` containers carrying its own `cp.stack` label (a hash of the database host, port and name, so the dev, smoke and throwaway stacks sharing one Docker host never touch each other's; probes are not swept, they end by themselves) and `cp-env-*` files older than 10 min in its temp dir (they live for seconds, so another stack's file is never in use at that age). The worker never logs the command. The image needs `sh`; an image ENTRYPOINT is skipped.
- Listening-port discovery (`app`/`image` without a target port; workflow version `port-discovery`): once the expected port has not answered for 10 s (at most half of `HEALTH_TIMEOUT_SECONDS`), each probe round also reads what the container listens on with a hardened `PROBE_IMAGE` container that joins its network namespace (`--network container:cp-<id>`, read-only, user nobody, no capabilities, fixed `cat /proc/net/tcp{,6}`, 15 s timeout; nothing runs inside the tenant container; `Probe` has a 10 s timeout). Loopback-bound sockets are kept apart and never routed to (Docker's DNS on 127.0.0.11 is dropped). A round whose listing shows the expected port (reachable or on loopback) does not discover; the same single other reachable port in two consecutive listings that also answers the probe is routed to and stored as the deployment's `containerPort`, with the warning "App listens on port 3000, not on PORT=8080; traffic was routed to 3000. Set Target port to 3000 in Settings to make this permanent." A failed listing is logged at WARN once per wait. Each discovery round also inspects the container (`Docker.State`): gone, not running, restarting, or a restart count that grew (Docker reports `Running=true` through a restart-policy crash loop) is "down", and down in two consecutive rounds ends the wait at once ("the app's container stopped or keeps restarting before anything answered on port <p>…"). The timeout error says "nothing answered on port <p> within <timeout>" and, with discovery, adds what it found: "listening ports: 3000, 4000 (set Target port in Settings to choose one)", "listening ports: 3000; port 3000 is open but did not answer" (only for a port that was probed), "the app listens on 127.0.0.1:8080, which cannot be reached…" (PORT itself on loopback, named first), "the app listens only on 127.0.0.1:8000, which cannot be reached from outside the container…", "nothing is listening…", or "could not read the app's ports (the container may have stopped; check the deploy logs)".
- Managed DBs (`mongodb`, `redis`, `postgres`, `mysql`) get a generated password, stored encrypted as a service env var on first deploy (`REDIS_PASSWORD`, `MONGO_INITDB_ROOT_PASSWORD`, `POSTGRES_PASSWORD`, `MYSQL_ROOT_PASSWORD`; the env API refuses to write or delete it, 400 `reserved_env_var`). The image switches that would turn auth off (`POSTGRES_HOST_AUTH_METHOD` for `postgres`, `MYSQL_ALLOW_EMPTY_PASSWORD` and `MYSQL_RANDOM_ROOT_PASSWORD` for `mysql`; review SEC-2, `store.AuthDisablingEnvKey`) cannot be set either (400 `reserved_env_var`; an older row can still be deleted), and `RunContainer` drops such a row with a WARN naming the key, never the value. A non-empty stored password is kept, except (Plan 4 P2-4, SEC-1) a `postgres`/`mysql` password that no other deployment of the service could have used: while no other deployment ever left `queued`, `EnsureCredentials` replaces it with a generated one and logs a WARN naming the key, never the value.
- Managed Postgres and MySQL (Plan 4 P2-4): `postgres:16` (port 5432, `POSTGRES_USER=postgres`, `POSTGRES_DB=app`, `PGDATA=/var/lib/postgresql/data/pgdata` inside the volume mounted at `/var/lib/postgresql/data`; caps `CHOWN SETUID SETGID DAC_READ_SEARCH`) and `mysql:8.4` (port 3306, root, `MYSQL_DATABASE=app`, volume at `/var/lib/mysql`; caps `SETUID SETGID DAC_READ_SEARCH`); the cap sets were found against the real images (`internal/runtime/docker_managed_sql_integration_test.go`). Health: the TCP probe, then the image's ready command through `docker exec` (10 s per try) until it exits 0: `pg_isready -U postgres -h 127.0.0.1`, or `mysqladmin ping -h 127.0.0.1 --silent` (no shell and no password, review SEC-1: `mysqladmin ping` exits 0 whenever the server answers, even with "Access denied", and non-zero while nothing listens; over TCP because both entrypoints' init servers listen on the socket only). Never ready within the health timeout: "Health check failed: the database accepts connections on port <p> but did not report ready within <t>; check the deploy logs". `WaitInput.ServiceType` carries the type (an activity input, no workflow version).

### Logs

The worker streams `docker logs -f` into Redis Streams (10-minute TTL) and Redis pub/sub. `PreDeploy` writes the command's output (scrubbed of the service's variable values of 8+ bytes, unprefixed, capped like a build attempt) and its own lines (`[info]` running/finished, `[error]` exit code/timeout/could not start, `[hint]` for exit 126/127/137) as source `predeploy`, in every environment (it is tenant container output, like the app's own logs). Infra Pilot's sentences about the service's variables or settings (`invalid_port_variable`, `invalid_target_port`, `invalid_spec`) and about a failed health check go to source `system`, whichever step failed: fixed sentences, the health check's own text (ports, loopback addresses, the path, fixed words; capitalised, with human durations such as `60s` or `10 minutes`) with ` [health_check_failed]`, or "Health check failed: the health probe could not run; this is not a problem with your app. Try deploying again." when the probe itself failed; never a variable value or docker's error. `BuildImage` also writes a build log into the same deployment's stream as source `build`, in one of two modes. **Full** (`BUILD_LOGS` on, development only): the tool output, prefixed `[clone]`, `[detect]` (Railpack prepare), `[build]` (buildx `--progress plain`), `[push]`, plus Infra Pilot's own `[info]`, `[hint]` and `[error]` lines. **Summary** (`BUILD_LOGS` off, i.e. every non-development worker, until the FS-6 host egress firewall exists): only Infra Pilot's own lines: one `[info] Build output is turned off on this server; …` line per attempt, `[hint]` lines Infra Pilot wrote or matched (raw Railpack messages and prepare's stderr are dropped) and the `[error]` sentence. Attempts after the first start with `[info] Attempt N of M`. `[error]` lines are short fixed sentences with the code in brackets (`[repo_unreachable]`, `[build_failed]`, `[detect_failed]`, …), ` Retrying.` when a retry follows; never a stderr tail or an exit code. A failed build step (`did not complete successfully: exit code`) is non-retryable `build_failed` (exit 137 is retried once). Every line goes through the build's scrubber (variable values of 8+ bytes in every escaped form, the token, repo URL credentials, the cache-key and secrets-hash, worker paths) and is cut at 8 KiB; tool output is capped at 10,000 lines per attempt (the `[info]`/`[error]` lines are not), writes are async (dropped lines are counted), and a Redis failure never fails the build. Worker log lines never go there. Outside development the API also serves `source=build` lines only when they start with `[info] `, `[hint] ` or `[error] ` (getLogs and SSE). A flush loop in the worker (every 5 minutes) copies Redis logs into ClickHouse with a per-deployment cursor. The API serves `GET /logs/deployments/:id` (Redis for recent lines, ClickHouse for older) and the SSE stream (events `history`, `log`, `end`). Log streams are reattached when the worker restarts. There is no S3/MinIO tier any more.

### Service slugs and shared variables (Plan 4 P2-1, migration 00006)

- `Service."slug"` (NOT NULL) is `store.Slugify(name)`: ASCII letters lowercased (no other case mapping), every run of other characters one dash, at most 40 characters, dashes trimmed, `svc` when nothing is left; or `SlugCandidate(base, n)` (`base-n`, base cut to stay within 40 characters) for a backfilled duplicate, a defaulted name with a suffix, or a rename that kept the slug. It is unique among a project's live services (partial unique index `Service_projectId_slug_key` `WHERE "deletedAt" IS NULL`). `shared` is reserved (the `${{shared.VAR}}` namespace, P2-6): a typed name whose slug is `shared` is 400 `name_reserved` ("This name is reserved."). A typed name that clashes is 409 `name_taken`; a defaulted name (create without `name`) takes the first free, unreserved candidate and for `n >= 2` the stored name is that slug too (`redis-2`; at most 5 attempts on a race, then 409). A rename keeps the stored slug when it is a candidate of the new name's base slug (`web` → `Web` keeps a backfilled `web-2`); otherwise the slug becomes the base slug (no suffix on rename). CTO rulings: decisions.md "2026-12-31 Plan 4 P2-1 rulings".
- `ProjectVariable` (`projectId` FK cascade, `key`, `value`, `createdAt`, unique `(projectId, key)`): shared variables of a project, always stored as `enc:v1:` ciphertext (so `encrypt-env` does not scan them). Store calls: `SetProjectVar`, `DeleteProjectVar`, `ProjectVarMap` (encrypted values), `ListProjectVarsForOwner` (masked). No API route or worker use yet (P2-6 adds `${{shared.VAR}}` and the shared-variables screen).

### Service types

`app` (built from a repository through Detect: the repo's Dockerfile, or Railpack when there is none; `builder` setting auto/dockerfile/railpack), and the managed `mongodb`, `redis`, `postgres` and `mysql` (no build). The Node-era build types are retired for new services (API 400 `service_type_retired`) and are converted to `app` (below). The old JS Dockerfile generators were removed in Plan 4 Task 13 step 5:
- a leftover `nodejs`/`nextjs`/`react` row no longer builds: `BuildAndPush` refuses it before cloning (`build.ErrBuilderRemoved`), and the deployment fails non-retryable `builder_removed` with the build-log line "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again." (`POST /services/:id/deploy` already answers 409 `builder_removed` for these types and writes nothing) Its owner converts it from the banner (or `convert-services`);
- a legacy `docker` service (one is left on the dev stack, its repo gone) still builds and deploys: it goes through Detect with the builder forced to `dockerfile` (a repo config file still wins) and keeps the Node-era port rules (see Container port) until converted.

Converting legacy services (Plan 4 Task 13): `go run ./cmd/migrate convert-services` needs `DATABASE_URL`, `ENV_ENCRYPTION_KEY` (it decrypts an existing `PORT` variable to validate it) and a running Go worker (in production the `worker` service must be up). The prod `migrate` service has only `DATABASE_URL`, so pass the key: `export ENV_ENCRYPTION_KEY=…` (the value from `.env.production`), then `docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production run --rm -e ENV_ENCRYPTION_KEY migrate convert-services …`; without it the command stops with "ENV_ENCRYPTION_KEY is required" before connecting. It has no Temporal client: for each live `docker`/`nodejs`/`nextjs`/`react` service, one at a time, it writes a `DetectRun` and its `detect.requested` outbox event (the API's store calls) and polls the row (up to 5m15s; after the first `detect_timeout` it stops and lists the remaining services as not detected: "Is a Go worker running?"). Each service's outcome (clean, converted, or its first problem) is printed as soon as it is decided. The default `--dry-run` converts nothing (it writes only detect runs and their events) and prints a table: service id, name, type, detected builder, providers, start command (quoted), proposed settings, problems; then each service's "What changes" lines. `--apply --ids a,b` or `--apply --all-clean` converts the services whose detect had no problem, one transaction each (`serviceType=app` plus the proposal), and never redeploys; `--apply --ids` exits 3 when a named service was not converted; the apply summary counts converted and unconverted services and lists the ids with problems (so does the dry-run summary). Proposal (`internal/convert`): `nodejs`/`nextjs`/`react` keep `builder` (auto) and no target port; `docker` gets `builder=dockerfile`, as every legacy docker build and its detect preview force it today (a repo config file still wins; a docker repo without a Dockerfile and without a config file fails its detect, today and in the preview, and is not converted); a saved Builder other than auto/dockerfile (ignored by the old builder) gets the line "Builder will be set to Dockerfile, …"; and `targetPort` = the last deployed image's EXPOSEd port when it EXPOSEs exactly one (the detect preview of a legacy `docker` service carries `legacyImagePorts`, read by the worker with `docker image inspect`, one pull if the image is gone). Lines: target port / "no single port" (PORT=8080), "NODE_ENV=production will no longer be set" (unless the detect found a node provider), the PORT line for JS types without a PORT variable, and repo config notices (deploy keys set in `railway.json` etc.; a docker repo whose config selects Railpack). Problems (not converted): a failed or unfinished detect (`detect failed: <code>` with its hints, `detect_timeout`), an invalid `PORT` variable, stored settings that fail `svcconfig.Validate`, no repo URL.

Build-time variables (Plan 4 Task 6): builds get the service's variables as BuildKit secrets (`--secret id=<KEY>,env=CP_BUILD_SECRET_<n>`; the value travels only in the buildx process env, never an argv or a build arg) plus `--build-arg secrets-hash=<HMAC>` (key `DeriveKey(ENV_ENCRYPTION_KEY, "build-secrets-hash")`). A Dockerfile build gets every valid variable and reads one with `RUN --mount=type=secret,id=KEY,env=KEY` (or the file `/run/secrets/KEY`); `ARG KEY` stays empty (unlike Railway). `railpack prepare` gets the variables by name (`--env KEY`, value in its env) minus `prepareDenied` names and names outside `[A-Za-z0-9_+-]` (`internal/worker/build/buildsecrets.go`), plus `GITHUB_TOKEN`; Railpack makes each `--env` name (the worker's `RAILPACK_BUILD_CMD`/`RAILPACK_START_CMD` included) and each `railpack.json` `secrets` entry a required plan secret, and buildx gets exactly the plan's secrets. So a name withheld from prepare does NOT reach Railpack's build steps; only a Dockerfile build and the running container get it. A plan secret the service has no variable for fails Detect (`detect_failed`, naming the key). Build, push and builder errors are scrubbed of the values (8+ bytes) and the token. (A `nodejs`/`nextjs`/`react` row does not build at all; see Service types.)

System variables (Plan 4 P2-2, `internal/workflows/vars.go` `SystemVars`): every deployment sets `INFRAPILOT_SERVICE_ID`, `INFRAPILOT_SERVICE_NAME` (control characters of a Node-era name become spaces), `INFRAPILOT_PROJECT_ID`, `INFRAPILOT_DEPLOYMENT_ID`, `INFRAPILOT_PRIVATE_DOMAIN` (`<slug>.internal`; resolvable once P2-3 adds the alias), and for routed services (`app`/`image`/legacy) `INFRAPILOT_PUBLIC_DOMAIN` (`<serviceId>.<SERVICE_BASE_DOMAIN>`, host only, no scheme or port); services built from a repo also get `INFRAPILOT_GIT_BRANCH` (the branch the build used: the configured branch when the requested ref is empty, that branch, `HEAD`, the legacy `main` default or a hex commit; another requested ref is itself the branch; absent when the name fails `gitsrc.ValidBranch`) and `INFRAPILOT_GIT_COMMIT_SHA` (the commit the build checked out with `git rev-parse HEAD`, carried to the deploy phase in `BuildOutput.CommitSha` → `Job.GitCommitSha`; without a build, the requested ref only when it is a hex commit). A variable that does not apply is absent, not empty (managed DBs: no public domain, no git variables; `image`: no git variables). They reach the running container, the pre-deploy container and the build (Dockerfile: BuildKit secrets like the owner's variables; Railpack: `prepare --env`, so they are plan secrets), always set by the worker: a Node-era row in the `INFRAPILOT_` namespace (any letter case; the API refuses new ones) is ignored with a WARN naming the key. They are not secrets: never scrubbed from logs, and not in the build's `secrets-hash` (`Spec.SystemEnv`, kept apart from `BuildEnv`), so a new deployment or commit does not rerun cached Railpack steps; a cached step can therefore see an older deployment's values (read them at run time when that matters). The detect preview gets none. Computed inside the activities (`Activities.systemVars`; a job from a pre-P2-2 history has no name/slug and they are re-read from the store); no workflow-shape change.

## Conventions

- Only `internal/store` queries the application tables (`internal/db` owns goose migrations and the baseline checks; `internal/logs` owns the ClickHouse SQL). Table and column names are the quoted Prisma names (`"Deployment"`, `"serviceId"`); `"updatedAt"` is set by hand.
- Only `internal/runtime` shells out; other packages (e.g. `internal/worker/build`) go through its `Runner`. The one exception is the worker's startup `git --version` check (`cmd/worker/main.go`). Never via `sh`/`bash`. Files in a cloned repo are opened only through `os.OpenRoot`.
- Workflow code is deterministic (no I/O, time or randomness outside activities); replay tests guard it.
- Env var values are encrypted with AES-256-GCM (`enc:v1:` prefix, `ENV_ENCRYPTION_KEY`) and masked in API responses (`?reveal=true` for the owner, `&keys=A,B` to reveal only those keys).
- Every route checks ownership; another user's resource answers 404.

## Execution process

Plans live in `docs/superpowers/plans/`; the team orchestration (Engineer, Security, Staff, Product, Verifier, CTO) is in spec §13 (`docs/superpowers/specs/2026-10-07-go-temporal-design.md`); role briefs are in `docs/superpowers/agents/`; decisions and deferred findings are in `docs/superpowers/review/decisions.md` and `backlog.md`.

## Environment variables (`internal/config/config.go`; defaults in brackets)

Dev `.env` lives in `control-plane-go/.env`; production uses `control-plane-go/.env.production` (see `.env.production.example`; the prod compose sets the in-network URLs, `CORS_ORIGINS` and `TRUSTED_PROXIES` itself).

- Required: `DATABASE_URL`, `ENV_ENCRYPTION_KEY` (base64, 32 bytes: `openssl rand -base64 32`; back it up, it decrypts env values and generated managed-DB passwords). The API also needs `JWT_SECRET` (outside development a known placeholder is refused and it must be at least 32 bytes).
- App/log: `APP_ENV` or `NODE_ENV` [production], `LOG_FORMAT` [text], `WORKER_METRICS_ADDR` [127.0.0.1:9091]. `BUILD_LOGS` [true only when APP_ENV=development; refused with any other APP_ENV until the host egress firewall exists (backlog FS-6): a build step can reach private addresses and the metadata service, and the build log would make the answers readable] turns the full build log on; off means summary mode (hints and the failure reason only). Lifting it is a CTO item at the FS-6 firewall task (`BUILD_LOGS_EGRESS_FIREWALL=confirmed`, criteria in decisions.md "Plan 4 Task 7 rulings", ruling 5). The API and worker log a WARN when the mode comes from the `NODE_ENV` fallback.
- API: `API_PORT` [8080], `API_METRICS_ADDR` [127.0.0.1:9090]. `CORS_ORIGINS` [http://localhost:5173 in development; singular `CORS_ORIGIN` is the fallback; `*` is refused; open the UI as `localhost`, not `127.0.0.1`] is required when `APP_ENV=production` (`Config.RequireAPI` refuses to start the API without it; the worker and `migrate` do not need it). The API also needs Redis (stream tickets, readiness) and ClickHouse (log queries; `Init` runs at startup) reachable, and logs `envKeyFingerprint` at startup.
- API behind a proxy, `TRUSTED_PROXIES` [empty; leave it empty when nothing proxies the API]: comma-separated IPs or CIDRs of the reverse proxies whose `X-Forwarded-For` the API honours (right-most untrusted entry is the client). Empty means every client is keyed by its TCP peer, so behind a proxy all clients would share one login/refresh/stream rate-limit bucket. List ONLY the proxy's own address (a `/32`), not a Docker subnet: any other container on a listed subnet could forge the header. The prod compose sets it to Caddy's fixed edge address. With `APP_ENV=development` the API binds `127.0.0.1` only (dev login is on); otherwise it binds all interfaces.
- Temporal: `TEMPORAL_HOST_PORT` [localhost:7233], `TEMPORAL_NAMESPACE` [default].
- Stores: `REDIS_URL` [redis://localhost:6379; the dev stack uses redis://localhost:6380], `CLICKHOUSE_URL` [http://localhost:8123], `CLICKHOUSE_USER` [default], `CLICKHOUSE_PASSWORD`.
- Build/registry: `REGISTRY_HOST` [localhost:5001], `BUILD_WORKDIR` [/tmp/cp-builds; one worker per BUILD_WORKDIR: the startup sweep removes `detect-*` dirs in it], `BUILDER_NAME` [cp-builder], `BUILDER_MEMORY` [2g], `BUILDER_CPUS` [2], `BUILD_TIMEOUT` [20m; a Go duration from 1m to 25m: a `docker buildx build` running longer fails the deployment without a retry], `MAX_REPO_BYTES` [524288000 = 500 MiB; bytes, 1 MiB to 1 TiB: a checkout (`.git` included, symlinks not followed) larger than this fails the build without a retry], `PROBE_IMAGE` [busybox:1.36].
- Railpack (repos without a Dockerfile): `RAILPACK_BIN` [railpack], `RAILPACK_VERSION` [0.46.2; must equal the built-in pin (config refuses any other value: the frontend digest is pinned per version); the worker refuses to start unless `railpack --version` is exactly this; the BuildKit frontend is `ghcr.io/railwayapp/railpack-frontend:v<version>@<railpackFrontendDigest>`, pinned by digest], `RAILPACK_PREPARE_TIMEOUT_SECONDS` [120, max 600], `RAILPACK_MISE_BIN` [empty; set by the worker image to `/opt/railpack/mise-2026.12.12`: startup links it into `/tmp/railpack/mise` so Railpack never downloads mise; empty on the dev Mac], `RAILPACK_GITHUB_TOKEN` [empty; secret, a token with no scopes; only `railpack prepare` gets it, as `GITHUB_TOKEN`; never logged; every other exec'd command gets an allow-listed base env without it]. A non-development worker without `RAILPACK_MISE_BIN` logs a WARN. The image pins (`cmd/worker/Dockerfile` `ARG RAILPACK_VERSION` + `RAILPACK_SHA256_*`, `ARG MISE_VERSION` + `MISE_SHA256_*`) must match the config default, `build.RailpackMiseVersion` and the prod compose `RAILPACK_MISE_BIN` (`internal/config` and `cmd/worker` tests check); full bump list in `runbook/prod-compose.md`.
- Containers: `CONTAINER_MEMORY` [512m], `CONTAINER_CPUS` [0.5], `CONTAINER_PIDS` [256], `DEFAULT_CONTAINER_PORT` [3080; legacy service types only, `app`/`image` default to 8080], `HEALTH_TIMEOUT_SECONDS` [60, max 600], `EXPOSE_MANAGED_PORTS` [true only when APP_ENV=development; refused in production], `DATA_PLANE_PORT_RANGE_START/END` [20000/20100].
- `LEGACY_VOLUME_ROOT` [/tmp/cp-volumes]: where the Node worker kept managed Redis data, copied once into `cp-vol-<serviceId>` on first deploy. `LEGACY_VOLUME_ROOT=off` disables the legacy copy/purge (the prod compose sets it); an empty value means the default.
- Nginx: `NGINX_ROUTES_DIR` [infra/nginx/conf.d/routes]: a relative path resolves against the worker's working directory, so the default is right when the worker runs from `control-plane-go/` (the dev nginx mounts `control-plane-go/infra/nginx/conf.d`); the worker logs the resolved path and WARNs only when that directory is missing. Set an absolute path when running from elsewhere. `NGINX_CONTAINER` [cp_nginx], `NGINX_PORT` [80], `SERVICE_BASE_DOMAIN` [localhost].

Never commit `ruvector.db`, `agentdb.rvf*`, `README_NEW.md`, `SAAS_ROADMAP.md` (intentionally untracked) or any `.env`; stage by explicit path.

**cp-ui/.env:**
```
VITE_API_BASE=http://localhost:8080
```

## Other Docs

`docs/` has deeper write-ups (`logging-service.md` and `INFRA-PILOT-NODEJS.md` describe the Node era; diagrams). Runbooks: `docs/superpowers/runbook/` (`prod-compose.md`, `api-cutover.md`, `encrypt-env.md`, `teardown-stuck.md`). `IMPLEMENTATION_PLAN.md` and the untracked `SAAS_ROADMAP.md` describe planned work, not current behavior.

## API Endpoints

The Go API (`control-plane-go/cmd/api`, default port 8080) replaced the Node API. All routes except `/healthz`, `/readyz`, `/auth/*` and `/dev/login` need `Authorization: Bearer <access token>`. Resources of another user answer 404. Auth, refresh/logout, log-stream (ticket and SSE) and log-history (`GET /logs/deployments/:id`, 120/min, burst 30) routes are rate limited per client IP, each class in its own bucket (429 with `Retry-After`). Environment variables: see "Environment variables" above.

### Auth
- `POST /auth/register`, `POST /auth/login` - `{email, password}` (bcrypt, 8 to 72 bytes; register also takes an optional `name`). Returns `{token, refreshToken, user}`. The access token lasts 15 minutes.
- `POST /auth/refresh` - `{refreshToken}`: exchange a refresh token for a new access + refresh pair (rotating; 30 day lifetime, a short grace window for concurrent tabs)
- `POST /auth/logout` - `{refreshToken}`: revoke that refresh token's family
- `POST /dev/login` - Dev auth (auto-creates user); only registered when `APP_ENV=development`, and then the API binds loopback only

### Projects
- `POST /projects` - Create project
- `GET /projects` - List projects
- `GET /projects/:id` - Get one project

### Services
- `POST /services` - Create service. Bodies: `{projectId, repoUrl, branch?, name?}` → `app` (built with the repo's Dockerfile or Railpack; `branch` defaults to `main`; `name` defaults to the repo's last path segment without `.git`, slugified); `{projectId, database: "postgres"|"mysql"|"redis"|"mongodb", name?}` → that managed database (name defaults to the type; postgres and mysql since Plan 4 P2-4); `{projectId, image, name?}` answers 400 `service_type_not_available` until P2-7. `serviceType` is still read (`app`, `postgres`, `mysql`, `redis`, `mongodb`); the Node-era build types `docker`/`nodejs`/`nextjs`/`react` answer 400 `service_type_retired` for new services. A typed `name` whose slug another live service of the project has is 409 `name_taken`, one whose slug is reserved (`shared`) 400 `name_reserved`; a defaulted name gets `-2`, `-3`, … instead, name included (`redis-2`) (P2-1). A repo service without `repoUrl` is 400 `repo_url_required`; more than one of `repoUrl`/`image`/`database` is 400 `invalid_request`. `repoUrl`: https only; the host must be a DNS name: IP literals, `localhost` and `*.localhost`, a leading or trailing dot, a numeric last label (`127.1`), more than one `@`, and non-ASCII names (enter punycode) are 400 `invalid_repo_url`
- `GET /services?projectId=` - List services (each with `settings` and `slug`)
- `PATCH /services/:id` - Rename (Plan 4 P2-1, CTO-5): body `{name}` only (any other key, a missing, null or non-string name, or a name outside 2-100 characters after trimming is 400 `invalid_request`); owner-checked (404 `service_not_found`). The slug is recomputed in the same transaction (kept on a rename that keeps the base, see "Service slugs"); 409 `name_taken` when another live service of the project has the new slug, 400 `name_reserved` for a reserved one. Answers 200 with the service. The private domain (`<slug>.internal`, P2-3) changes on the next deploy
- `PATCH /services/:id/settings` - Partial update of the build/deploy settings: `rootDirectory`, `builder` (`auto`|`dockerfile`|`railpack`), `dockerfilePath`, `buildCommand`, `startCommand`, `preDeployCommand`, `healthcheckPath`, `healthcheckTimeout` (1–600 seconds), `restartPolicy` (`on_failure`|`always`|`never`), `restartMaxRetries` (0–100; 0 = no restart), `targetPort` (1–65535). JSON `null` clears a field (`builder`, `restartPolicy`, `restartMaxRetries` go back to `auto`, `on_failure`, 10); `""` counts as null and paths are cleaned (`./apps//api/` → `apps/api`). Read, merge and write run in one transaction with the row locked; the same transaction deletes every detect run of the service. Also `repoUrl` and `branch` (repo services only; same checks as create; `null` refused): 400 `invalid_settings` with field `repoUrl` ("repoUrl must be a public https:// repository URL") or `branch` ("branch is not a valid branch name"); on an image service "… applies only to services built from a repository". Answers 200 with the service (repo URL credentials masked); a bad value or a value of the wrong JSON type is 400 `{error: "invalid_settings", field, message}` (the message gives the limit and unit, never the value), an unknown key 400 `invalid_request`, a managed database 400 `settings_not_supported`, a non-null `targetPort` on a legacy type 400 `invalid_settings` (`field: "targetPort"`). A repo config file (`infrapilot.json`, `railway.json`, `railway.toml`) overrides these at build time. Commands are stored in plain text and shown to the owner: keep secrets in Variables and reference them as `$VAR`. The pre-deploy command runs as `sh -c` in the new image without its ENTRYPOINT (the image needs `sh`), once, before the new container starts, with a 10-minute limit; managed databases ignore restart settings
- `POST /services/:id/detect` - Detect preview (async): writes a `DetectRun` and a `detect.requested` outbox event in one transaction and answers 202 `{id, status: "queued"}`; while the service has an unfinished run (younger than 5 min) that run's id and real status (`queued` or `running`) are returned and no new event is written. The worker clones the branch tip (same SSRF guard as a build) and runs Detect (Dockerfile or `railpack prepare`), without building. 6 per minute per user (429 with `Retry-After`); a service without a repo is 400 `detect_not_applicable`
- `GET /services/:id/detect/:runId` - `{id, status}` (`queued`|`running`); `done` adds `result` (builder, providers, versions, commands, hints, `effective.settings` and `effective.origin`, `configFile`, `railpackConfig`, `ignored`, `warnings`); `failed` adds `code` (`detect_failed`, `invalid_root_directory`, `invalid_build_source`, `repo_unreachable`, `repo_too_large`, `worker_misconfigured`, `detect_unavailable`, `detect_timeout`) and `hints`. A run still unfinished after 5 min (database clock) is answered as `failed`/`detect_timeout`. Poll until a terminal status, for up to 5m15s. A branch that does not exist is `repo_unreachable` with "Branch not found in the repository. Check the branch name in Settings." (builds say the same). Outside development (`BUILD_LOGS` off) hints hold only Infra Pilot's own text: raw Railpack messages, and `versions` entries that are not plain version strings, are dropped before the result is stored (the same rule applies to `buildInfo`). Another user's service or run is 404
- `POST /services/:id/convert` - `{detectRunId, dryRun?}` (Plan 4 Task 13): convert one owned legacy service (`docker`, `nodejs`, `nextjs`, `react`) to `app` with the proposal computed from that detect run (see "Converting legacy services"); the row is locked and the type re-checked under the lock, the run must be a `done` run of this service that finished less than 1 h ago, an existing `PORT` variable must be a port, and the proposed settings pass Normalize/Validate. `dryRun: true` writes nothing. Answers 200 `{service, proposal: {settings, changes: [{code, port?, text}]}, applied}` (change codes `target_port`, `no_single_port`, `node_env_dropped`, `port_variable`, `builder_dockerfile`, `repo_config`); 404 `service_not_found` (another user's, deleted, malformed) or `detect_run_not_found` (missing, malformed or another service's run); 409 `convert_not_applicable` (not a legacy type), `detect_not_done` (queued, running or failed), `detect_stale`; 400 `invalid_port_variable` or `invalid_settings` (with `field`). A settings PATCH deletes every detect run of the service (finished ones too), so a preview of older settings cannot convert it (404 `detect_run_not_found`). Never redeploys. The UI shows a banner on legacy services: Switch to auto-detect → detect card → dry run ("What changes") → Convert → "Converted. Deploy to build it with the new builder."
- `DELETE /services/:id?purgeData=true|false` - Soft delete; returns 202 and queues a teardown (`purgeData=true` also erases a managed service's volume). `purgeData` is required for managed databases (400 `purge_choice_required` without it); a bad or repeated value is 400 `invalid_purge_data`
- `POST /services/:id/deploy` - Trigger deployment (optional `commitSha`; without it a build uses the service's configured branch, managed services use `latest`); a legacy `nodejs`/`nextjs`/`react` service answers 409 `builder_removed` (convert it first)
- `GET /services/:id/env` - List env vars (values masked; `?reveal=true` returns plain values; `?reveal=true&keys=A,B` reveals only those keys)
- `POST /services/:id/env` - Set env var (values stored AES-GCM encrypted; key charset restricted, value capped at 32 KiB). For `app`/`image` services `PORT` must be a port number (ASCII digits, 1–65535), else 400 `invalid_port_variable`. A key starting with `INFRAPILOT_` (any letter case) is 400 `reserved_variable` on every service type (system variables, Plan 4 P2-2); `DELETE` still removes such a Node-era row
- `DELETE /services/:id/env/:key` - Delete env var

### Deployments
- `GET /deployments?serviceId=` - List deployments (newest 50). Each has `builder` (`dockerfile`|`railpack`, null for a legacy build), `buildInfo` (null for a legacy build; otherwise the detect result: only `builder` and `providers` are guaranteed, every other key is optional; a failed deployment keeps it) and `warnings` (`[]` when none)

### Canvas
- `GET /projects/:id/canvas` - Get services and connections
- `PUT /projects/:id/canvas` - Save node positions `{services: [{id, positionX, positionY}]}`
- `POST /projects/:id/canvas/auto-layout` - Compute and save a layout
- `POST /services/:id/position` - Update node position `{positionX, positionY}`
- `POST /services/connections` - Create connection `{sourceId, targetId}`
- `DELETE /services/connections/:id` - Delete connection

### Logs
- `GET /logs/deployments/:id` - Get deployment logs (`limit`, `search`, `after`, `before`, `sources=stdout,stderr,system,build,predeploy`; Redis for recent lines, ClickHouse for older; on Redis a `sources` filter scans at most 2,000 entries / 8 MiB and returns what it found)
- `POST /logs/deployments/:id/stream-ticket` - Issue a single-use stream ticket (60 s)
- `GET /logs/deployments/:id/stream?ticket=` - Stream logs over SSE (EventSource cannot send headers, so the ticket is the credential; never logged)
- `GET /logs/health` - The caller's own open log streams

### Health
- `GET /healthz` - Always returns `{ok: true}`
- `GET /readyz` - Checks Postgres and Redis, returns 503 if either is unreachable

## UI Architecture

- **React 19** with **Vite** (no CRA)
- **React Router v7** for routing
- **@xyflow/react** (React Flow) for the interactive canvas showing service topology
- **EventSource (SSE)** for real-time log streaming (`src/hooks/useLogs.ts`, pure helpers in `src/lib/logStream.ts`)
- **Inline styles only** — no Tailwind, no CSS-in-JS library. Components are styled via `style={{...}}` objects; `src/index.css` and `src/App.css` exist only for global/base rules.
- Animations use the `motion` library.
- Mobile users are shown a "Desktop Required" screen

Routes:
- `/` → Landing page (or redirects to `/projects` if authenticated)
- `/login`, `/signup` → Auth pages
- `/projects` → Project list (protected)
- `/projects/:projectId` → Canvas view with service topology (protected)

Auth: the access token (15 min) is in `localStorage` `cp_token`, the refresh token in `cp_refresh`. `src/lib/api.ts` refreshes once on a 401 (`src/lib/refresh.ts`; cross-tab Web Lock `cp-refresh`, with the localStorage lock `cp_refresh_lock` as the fallback). Only a rejected refresh ends the session; a 429, 5xx or network error keeps it and the request fails with 503 `refresh_unavailable`.

## Nginx Routing

Services are accessible via `http://<serviceId>.localhost/` in development (`http://<serviceId>.<SERVICE_BASE_DOMAIN>/` through Caddy in production; requires an `/etc/hosts` entry, local DNS or wildcard DNS). The worker writes one route file per service, `svc-<serviceId>.conf`, into `NGINX_ROUTES_DIR` (dev: `control-plane-go/infra/nginx/conf.d/routes/`, mounted read-only into `cp_nginx`; prod: the `nginx_routes` volume) and reloads nginx; a failed reload rolls the file back.

The route config uses Docker's embedded DNS resolver (`127.0.0.11`) to resolve container names at request time, not just at reload time. This is critical because containers may be recreated with new IPs while the nginx config remains the same. nginx joins each project network during a deploy, and the worker reattaches it to every project network at startup. In development, whenever `cp_nginx` is recreated (e.g. `docker compose up -d` after a config change), restart the worker (until then apps answer 502). In production compose restarts the worker for you (`depends_on: nginx: restart: true`).

## Infrastructure Ports

Dev compose (`control-plane-go/docker-compose.yml`), every port bound to `127.0.0.1`:

- `5432` - PostgreSQL
- `5001` - Docker Registry
- `6380` - Redis (`cp_redis`; 6379 is left to a host Redis)
- `8123` - ClickHouse HTTP
- `9009` - ClickHouse Native (mapped to avoid conflict)
- `7233` - Temporal gRPC
- `8233` - Temporal Web UI
- `80` - Nginx reverse proxy

Host processes:

- `8080` - API server (`go run ./cmd/api`; binds `127.0.0.1` with `APP_ENV=development`, all interfaces otherwise)
- `9090` / `9091` - API / worker metrics (`127.0.0.1` by default: `API_METRICS_ADDR`, `WORKER_METRICS_ADDR`)
- `5173` - UI dev server (`npm run dev`)

Production: only Caddy's `80`/`443` (+ `443/udp`) are public; registry `127.0.0.1:5001` and Temporal UI `127.0.0.1:8233` are loopback only.
