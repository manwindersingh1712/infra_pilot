# Plan 4 Part 2 gate walk: Verifier, 2027-01-01 (HEAD 895d410)

RESULT: PASS (all five gate criteria, the rename notice and the log check pass; no VER failures)

User-approved on 2027-01-01 to run on the dev stack (registry rollout: `part2-dev-registry-rollout.md`).
Scope: the dev-stack walk part of the "Part 2 gate" bullet (plan `2026-10-11-go-plan4-railway.md`, Task 7).
The suite items of that bullet (`go test -race`, gosec, govulncheck, `e2e-temporal.sh`, cp-ui lint/build/check:logic)
are covered by `part2-gate-fixes.md` / the Staff and Security gate records, not rerun here. No migration, no prisma.
No password or secret value is recorded in this file.

## 1. Rebuild and restart

| Step | Result |
|---|---|
| `go build` of `./cmd/api` and `./cmd/worker` at 895d410 (tree clean apart from untracked `cp-ui/ruvector.db`) into `~/cp-logs/bin/{api,worker}` | PASS |
| SIGTERM to pids 99122 (API) / 99123 (worker) from the pid files; both stopped within 1 s. Restarted from `control-plane-go/` with the same command lines (`~/cp-logs/bin/api`, `RAILPACK_BIN=$HOME/bin/railpack ~/cp-logs/bin/worker`), logs appended after a `--- restart … HEAD 895d410 (gate walk)` marker | PASS: API pid 6187, worker pid 6188 |
| `GET /readyz` | `{"ok":true}` |
| Worker startup | `msg="internal registry login ok" registryHost=localhost:5001`, `msg="internal registry refuses anonymous requests" registryHost=localhost:5001`, `railpack found version=0.46.2`, `worker up`, `reconciled nginx project networks attached=6 … failed=0`; no WARN/ERROR at startup |

## 2. Gate criteria (project "test", services created in the UI unless noted)

Services: `gate-pg` (postgres, `cmycn7sz20004rv3n36hkgd31`), `gate-my` (mysql, `cmycn8cmz0007rv3nsw6jqlqj`),
`gate-whoami` (image `traefik/whoami`, `cmycn8p89000arv3nh25a2ie8`), `gate-app-a` / `gate-app-b`
(repo `manwindersingh1712/infra-pilot-fixture-fastapi`, `cmycn98ge000drv3nbqf7u2k3` / `cmycnbhcm000hrv3nnk8ivmdj`).
The fixture does not read a database, so per the brief the row was seeded with the DB's own client and read from
inside the app container with the app's resolved `DATABASE_URL` (pure-Python drivers pip-installed into the
container's `/tmp`; gone with the container).

| # | Criterion | Result | Evidence |
|---|---|---|---|
| a | App with `DATABASE_URL=${{gate-pg.DATABASE_URL}}` connects to managed Postgres and reads a row | **PASS** | Variable entered in the UI through the reference autocomplete (`${{gate-` → service list → `DATABASE_URL` "published"), stored `"reference":true,"references":["gate-pg.DATABASE_URL"]`. Deployed from the UI (Railpack, Python 3.13.18, port 8080). In the app container `DATABASE_URL` = `postgresql://<masked>@gate-pg.internal:5432/app`. `docker exec <pg> psql -U postgres -d app -c "CREATE TABLE gate_probe…; INSERT … 'hello-from-gate-pg'"` → `INSERT 0 1`; pg8000 in the app container with that URL → `host gate-pg.internal rows [[1, 'hello-from-gate-pg']]` |
| b | Same against MySQL | **PASS** | First try `${{gate-my.DATABASE_URL}}` (my mistake: MySQL publishes `MYSQL_URL`, Railway's name) failed fast and clearly: system log `[error] Variable DATABASE_URL references gate-my.DATABASE_URL, but the service gate-my has no variable DATABASE_URL. Fix the reference in Variables. [unknown_reference]` (deployment `failed`, no container started). With `DATABASE_URL=${{gate-my.MYSQL_URL}}`: deployed; in the container `mysql://<masked>@gate-my.internal:3306/app`; row seeded with `mysql` in the DB container (`MYSQL_PWD` from its env, not printed); PyMySQL in gate-app-b → `scheme mysql host gate-my.internal rows ((1, 'hello-from-gate-my'),)` |
| c | Image service deploys, pinned by digest, reachable at `http://<id>.localhost/` | **PASS** | Deployment `image: traefik/whoami@sha256:c4717a8d1f0134a7444e24f881160e033991f23027c6c5a9a3f8fd22e70d1d44`, container `cp-cmycn8p8k000brv3no644yo14` runs image id `c4717a8d1f01`; no target port, discovery routed to 80 (`containerPort: 80`, warning "App listens on port 80, not on PORT=8080; traffic was routed to 80…"). `curl http://cmycn8p89000arv3nh25a2ie8.localhost/` → `Hostname: 48da8cb313b8 … GET / HTTP/1.1` |
| d | Two apps, one calls the other at `http://<slug>.internal:<port>` | **PASS** | gate-app-b has `APP_A_HOST=${{gate-app-a.INFRAPILOT_PRIVATE_DOMAIN}}` → `gate-app-a.internal`. From gate-app-b: `http://gate-app-a.internal:8080/` → `b'{"ok":true}'`; `http://gate-whoami.internal:80/` → `Hostname: 48da8cb313b8`. From gate-app-a: `http://gate-app-b.internal:8080/` → `b'{"ok":true}'`. Aliases on `cp-proj-cmo1u9u8x00015j3ncx50k7zg`: `['svc-cmycn98ge000drv3nbqf7u2k3', 'gate-app-a.internal']`. Isolation: a throwaway `busybox:1.36 --rm` on another project's network (`cp-proj-cmuy2a1mw…`): `server can't find gate-app-a.internal: NXDOMAIN`, `wget: bad address` |
| e | Shared variable set in the Shared variables dialog and referenced `${{shared.X}}` in both apps is visible in both containers | **PASS** | Dialog: `GATE_SHARED` saved ("Saved GATE_SHARED. Services that reference ${{shared.GATE_SHARED}} get it on their next deploy."), listed masked. `GATE_X=${{shared.GATE_SHARED}}` in both apps (UI for a, API for b). `printenv`-style check: gate-app-a `GATE_X=gateSentinel7f3a9c21`, gate-app-b `GATE_X=gateSentinel7f3a9c21` (a test sentinel, not a secret) |

### Also walked

| Item | Result | Evidence |
|---|---|---|
| Rename of a referenced service lists the referencing services (GATE-STAFF-1) | **PASS** | Settings of gate-pg → rename to `gate-db`. Before: "Renaming changes the private domain from gate-pg.internal to gate-db.internal… Other services that use ${{gate-pg.…}} or gate-pg.internal must be updated…". After: "Renamed. The private domain becomes gate-db.internal on the next deploy; until then the running service keeps gate-pg.internal. Update the references to ${{gate-pg.…}} in gate-app-a to ${{gate-db.…}}; they reach gate-db.internal only after this service is redeployed." gate-app-a's Variables tab then flags the row: "No service "gate-pg" in this project. The deploy will fail with unknown_reference." |
| Connect tab (postgres) | PASS | Private network `gate-pg.internal:5432`, local dev `127.0.0.1:20002`, masked local URL, variables `DATABASE_URL`, `PGHOST`…`PGDATABASE` (password masked, Reveal values), terminal `psql -h 127.0.0.1 -p 20002 -U postgres app`. MySQL connect API: `MYSQL_URL`, `MYSQLHOST`…`MYSQLDATABASE`, host `gate-my.internal` |
| Deployment titles | PASS (with PROD note) | DB card "postgres:16"; image card "traefik/whoami@sha256:c4717a8d1f01"; repo build card "HEAD" (UI deploy sends `commitSha: "HEAD"`; API deploy without body records `main`). See product record PROD-3 |
| Detect preview on create | PASS | "Service created" card: Railpack, "Detected: Python 3.13.18", install and start commands, Deploy / Settings / Detect again |

## 3. Logs: no DB password or shared sentinel

Passwords read into shell variables from the DB containers' env (never printed; both 32 chars), sentinel
`gateSentinel7f3a9c21`. Searched with `grep -cF`:

| Where | postgres pw | mysql pw | sentinel |
|---|---|---|---|
| `GET /logs/deployments/:id?limit=5000` for every deployment of the 5 gate services (643 lines: build 540, stdout 50, stderr 52, redis 6, system 1) | 0 | 0 | 0 |
| `~/cp-logs/go-worker.log` (since restart / whole file) | 0 / 0 | 0 / 0 | 0 / 0 |
| `~/cp-logs/go-api.log` (since restart / whole file) | 0 / 0 | 0 / 0 | 0 / 0 |
| `~/cp-logs/cp-ui.log` | 0 | 0 | 0 |

WARN/ERROR since restart: worker one ERROR, the expected `unknown_reference: DATABASE_URL -> gate-my.DATABASE_URL`
activity error from (b)'s first try; API only the dev-login WARN. API statuses since restart: 146×200, 4×202.

## 4. Cleanup

- `DELETE /services/:id` → 202 for gate-app-b, gate-app-a, gate-whoami; `DELETE …?purgeData=true` → 202 for
  gate-db (ex gate-pg) and gate-my. `DELETE /projects/<test>/variables/GATE_SHARED` → 200; `GET …/variables` → `[]`.
- 25 s later, for each of the 5 ids: containers 0 (`label=cp.serviceId`), volume `cp-vol-<id>` 0, route file 0.
- Project "test" lists only cutover-broken-repo, port, mongo, redis (untouched). Infra containers (`cp_*`,
  buildx builder) have the same IDs as before the walk; the routes directory equals the recorded one.
- Volume diff: besides the gate volumes (created and removed), three hex-named anonymous volumes present before
  the walk are gone. They were not cp volumes (teardown only removes `cp-vol-<serviceId>`); they belonged to the
  testcontainers runs of another session that was testing at the same time (reaper and `cp-it-reg-*` containers
  seen at the start).
- Local image tags `localhost:5001/cmycnbhcm…:main` and `localhost:5001/cmycn98ge…:HEAD` removed (`docker rmi`).
  Their registry copies remain (teardown never deletes registry images; no registry GC was run).
  `traefik/whoami:latest` left in the local image cache.

## Observations (not failures)

- OBS-1: the pre-existing services redis, mongo and port show "Online" on the canvas while no `cp-` app container
  runs (none ran before the walk either, per the registry rollout record): the node status follows the last
  deployment row, not the container. Pre-existing, not from Part 2.
- OBS-2: teardown leaves registry images behind (disk growth over time); backlog candidate if not already listed.

## Stack state

API pid 6187, worker pid 6188 (`~/cp-logs/bin`, pid files updated), UI `npm run dev` pid 34258 untouched; all
running. `/readyz` `{"ok":true}`. Browser tab closed.
