# Plan 3 Task 4 (update the docs): Verifier

Commit `23e52c5` (`docs: describe the Go + Temporal backend and the frozen Node reference`), branch `go-migration`. Docs-only commit: `.claude/CLAUDE.md`, `README.md`, `docs/logging-service.md`, `docs/superpowers/agents/engineer.md`. Verified on 2026-12-23.

```
RESULT: PASS (one pre-existing, non-regression finding: VER-1)
```

## 0. Tree

`git log -1 --oneline` → `23e52c5 docs: describe the Go + Temporal backend and the frozen Node reference`

`git status --short` → only the known items:
```
 M public/assets/.DS_Store
?? README_NEW.md
?? SAAS_ROADMAP.md
?? agentdb.rvf
?? agentdb.rvf.lock
?? control-plane/.DS_Store
?? cp-ui/ruvector.db
?? public/assets/architecture.drawio.png
?? ruvector.db
```

## 1. Extended stale-reference grep (Step 4 + STAFF-8)

```
$ grep -nE "RabbitMQ|rabbitmq|MinIO|minio|Socket\.io|socket\.io|Fastify|Prisma ORM|npm run (dev:api|dev:worker|prisma)|control-plane/docker-compose|control-plane/infra|cd control-plane &&" README.md .claude/CLAUDE.md docs/superpowers/agents/engineer.md
.claude/CLAUDE.md:19:- `control-plane/` is the **frozen Node reference** (`control-plane/FROZEN.md`, git tag `node-final`): never edit or run it. It still contains Prisma; do not run `npm run prisma:migrate`, `prisma migrate dev`, `prisma db push` or `prisma db pull` against the dev DB (Prisma sees `goose_db_version` as drift and `migrate dev` offers to wipe the database).
.claude/CLAUDE.md:113:... Log streams are reattached when the worker restarts. There is no S3/MinIO tier any more.
docs/superpowers/agents/engineer.md:12:3. Never touch anything under `control-plane/`, the frozen Node backend, ... (Plan 1 Task 26 edited `control-plane/docker-compose.yml`; since Plan 3 Task 2 the compose file and `infra/` live in `control-plane-go/`.)
EXIT=0
```
Three matches. Line 19 is about the frozen Node backend. Line 113 says MinIO is gone. engineer.md:12 is about the frozen backend and says the compose file has moved. README.md has no matches. **Pass.**

## 2. Commands from README.md and .claude/CLAUDE.md

Read-only or safe commands, run from the directory the docs give:

| Command | Result |
|---|---|
| `cd control-plane-go && go build ./...` | `BUILD_OK` |
| `go vet ./...` | `VET_OK` |
| `golangci-lint run` | `0 issues.` |
| `go test -short -p 2 ./...` | **FAIL** in 2 packages, see VER-1. Every other package is `ok` (cmd/api, cmd/worker, auth, config, db, gitsrc, logging, logs, metrics, runtime, secrets, store, testutil, tickets, worker/build, worker/outbox, workflows) |
| `cd cp-ui && npm run lint` | `✖ 5 problems (0 errors, 5 warnings)` (the existing react-hooks/exhaustive-deps warnings), exit 0 |
| `npm run build` | `✓ built in 857ms`, `UI_EXIT=0` |
| `go run ./cmd/migrate status` (read-only) | exit 0:<br>`00001 00001_baseline.sql applied 2026-10-07T12:28:02Z`<br>`00002 00002_deployment_stopped_at.sql applied 2026-10-08T02:21:50Z`<br>`00003 00003_api.sql applied 2026-10-11T14:42:43Z`<br>`00004 00004_refresh_family.sql applied 2026-10-13T10:33:27Z` |
| `docker compose -f docker-compose.yml config --services` | `postgres redis registry temporal clickhouse nginx` (matches the "postgres, redis, clickhouse, registry, nginx, temporal" comment in CLAUDE.md) |

Production command (`docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production up -d --build`): I did not run it. I validated its config instead. The overlay's `env_file: .env.production` (prod.yml:131, :162) resolves against the project directory. I copied `.env.production.example` into a scratch project directory, filled the empty keys with dummy values, and ran:
```
$ docker compose --project-directory $P -f docker-compose.yml -f docker-compose.prod.yml --env-file $P/.env.production config -q
CONFIG_Q_EXIT=0
```
I deleted the scratch directory afterwards (`ls` → `No such file or directory`). With the raw example file the command fails with `required variable ACME_EMAIL/CLICKHOUSE_PASSWORD/POSTGRES_PASSWORD is missing a value`. That is the intended guard, and it matches the docs' instruction to "fill in every value".

I did not run the state-changing commands (`docker compose up -d`, `migrate up`, `go run ./cmd/api|worker`, `scripts/*.sh`). I checked that everything they reference exists: the `cmd/api`, `cmd/worker` and `cmd/migrate` directories, both compose files, all four scripts and `.env.production.example`. In the prod overlay, `migrate` is built from `cmd/api/Dockerfile` with entrypoint `/usr/local/bin/migrate`, which is consistent with "each has a Dockerfile next to it where needed". `cmd/api/Dockerfile` and `cmd/worker/Dockerfile` exist.

Versions: `go.mod` contains `go 1.27.5`, and README says "Go 1.27+" (see note N1). The local toolchain is go1.27.1, and `GOTOOLCHAIN=auto` fetched go1.27.5 (the test traces show `toolchain@v0.0.1-go1.27.5`). Vite is `^7.2.4`, so README's "Node.js 20.19+ or 22.12+ (Vite 7)" is correct.

## 3. File paths named in the docs

I ran `ls` on each of these. All exist; **none are missing**:
`docs/superpowers/START-HERE.md`, `control-plane/FROZEN.md` (it says "Frozen at git tag `node-final`"; `git tag -l node-final` → `node-final`), `control-plane-go/{go.mod,cmd/api,cmd/worker,cmd/migrate,migrations,docker-compose.yml,docker-compose.prod.yml,.env.production.example}`, `control-plane-go/infra/nginx/{nginx.conf,conf.d,conf.d/routes}`, `control-plane-go/infra/caddy/{Caddyfile,Dockerfile}`, `control-plane-go/scripts/{smoke-worker.sh,smoke-prod.sh,e2e-temporal.sh,compare-api.sh}`, `control-plane-go/internal/{config/config.go,store,runtime,logs}`, `docs/superpowers/runbook/{prod-compose.md,api-cutover.md,encrypt-env.md,teardown-stuck.md}`, `docs/superpowers/plans`, `docs/superpowers/specs/2026-10-07-go-temporal-design.md`, `docs/superpowers/agents`, `docs/superpowers/review/{decisions.md,backlog.md}`, `docs/logging-service.md`, `docs/INFRA-PILOT-NODEJS.md`, `IMPLEMENTATION_PLAN.md`, `SAAS_ROADMAP.md`, `public/assets/{canvas.png,architecture.drawio.svg,proxy.drawio.svg}`, `cp-ui/src/{hooks/useLogs.ts,lib/logStream.ts,index.css,App.css}`.

The `internal/` list in CLAUDE.md matches `ls control-plane-go/internal` except that it omits `testutil` (trivial; see N2).

## 4. Ports

Dev compose (`docker compose -f docker-compose.yml config`, JSON):
```
clickhouse [127.0.0.1:8123->8123, 127.0.0.1:9009->9000]
nginx      [127.0.0.1:80->80]
postgres   [127.0.0.1:5432->5432]
redis      [127.0.0.1:6380->6379]
registry   [127.0.0.1:5001->5000]
temporal   [127.0.0.1:7233->7233, 127.0.0.1:8233->8233]
```
Live stack (`docker ps --format '{{.Names}} {{.Ports}}'`):
```
cp_nginx 127.0.0.1:80->80/tcp
cp_postgres 127.0.0.1:5432->5432/tcp
cp_clickhouse 127.0.0.1:8123->8123/tcp, 127.0.0.1:9009->9000/tcp
cp_registry 127.0.0.1:5001->5000/tcp
buildx_buildkit_cp-builder0
cp_redis 127.0.0.1:6380->6379/tcp
cp_temporal 127.0.0.1:7233->7233/tcp, 127.0.0.1:8233->8233/tcp
```
Metrics (`lsof -iTCP:9090 -iTCP:9091 -sTCP:LISTEN`): `api 127.0.0.1:9090` and `worker 127.0.0.1:9091`. The API is on :8080 and the UI on :5173 (§6).

Prod overlay (merged config):
```
caddy       [*:80/tcp, *:443/tcp, *:443/udp]
registry    [127.0.0.1:5001->5000]
temporal-ui [127.0.0.1:8233->8080]
api, clickhouse, migrate, nginx, postgres, redis, temporal, worker: []
```
Every port in CLAUDE.md "Infrastructure Ports", in README's "Services started" list and in the Production line ("only Caddy's 80/443 (+443/udp) are public; registry 127.0.0.1:5001 and Temporal UI 127.0.0.1:8233") matches. **Pass.**

## 5. Env vars vs `internal/config/config.go`

I grepped each name in config.go. All exist and every stated default matches:

| Var | config.go | Docs default |
|---|---|---|
| DATABASE_URL / JWT_SECRET / ENV_ENCRYPTION_KEY | L165 / L166 / L212 (must decode to 32 bytes, L217) | required ✓ |
| APP_ENV / NODE_ENV | L153 `str("APP_ENV", str("NODE_ENV", "production"))` | production ✓ |
| LOG_FORMAT | L162 `"text"` | text ✓ |
| WORKER_METRICS_ADDR | L170 `"127.0.0.1:9091"` | ✓ |
| API_PORT | L164 `"8080"` | ✓ |
| CORS_ORIGINS / CORS_ORIGIN | L154 fallback chain; L157 `"http://localhost:5173"`; L209 refuses `*` | ✓ |
| API_METRICS_ADDR | L169 `"127.0.0.1:9090"` | ✓ |
| TRUSTED_PROXIES | L223, empty by default | ✓ |
| TEMPORAL_HOST_PORT / TEMPORAL_NAMESPACE | L172 `localhost:7233` / L173 `default` | ✓ |
| REDIS_URL | L175 `redis://localhost:6379` | ✓ |
| CLICKHOUSE_URL / _USER / _PASSWORD | L176 `http://localhost:8123` / L177 `default` / L178 | ✓ |
| REGISTRY_HOST / BUILD_WORKDIR / BUILDER_NAME | L180 `localhost:5001` / L181 `/tmp/cp-builds` / L182 `cp-builder` | ✓ |
| BUILDER_MEMORY / BUILDER_CPUS / PROBE_IMAGE | L183 `2g` / L184 `2` / L194 `busybox:1.36` | ✓ |
| CONTAINER_MEMORY / _CPUS / _PIDS | L186 `512m` / L187 `0.5` / L188 `256` | ✓ |
| DEFAULT_CONTAINER_PORT | L189 `3080` | ✓ |
| HEALTH_TIMEOUT_SECONDS | L195 `60`, L69 `maxHealthTimeoutSeconds = 600` | 60, max 600 ✓ |
| EXPOSE_MANAGED_PORTS | L190 `appEnv == "development"`; L206 refused in production | ✓ |
| DATA_PLANE_PORT_RANGE_START/END | L191 `20000` / L192 `20100` | ✓ |
| LEGACY_VOLUME_ROOT | L193 `/tmp/cp-volumes`; L80 `off` disables | ✓ |
| NGINX_ROUTES_DIR / NGINX_CONTAINER / NGINX_PORT / SERVICE_BASE_DOMAIN | L198 `infra/nginx/conf.d/routes` / L199 `cp_nginx` / L197 `80` / L200 `localhost` | ✓ |

The JWT claims also hold: L75 `placeholderSecrets`, L259 refuses a placeholder, L262 requires `len(JWTSecret) < 32` to fail outside development. `RequireAPI` is at L251. **Pass.**

## 6. Regression: live dev stack

```
$ curl -s -w ' HTTP=%{http_code}\n' localhost:8080/readyz
{"ok":true} HTTP=200
$ curl -s -w ' HTTP=%{http_code}\n' localhost:8080/healthz
{"ok":true} HTTP=200
$ curl -s -o /dev/null -w 'UI HTTP=%{http_code}\n' http://localhost:5173/
UI HTTP=200
```
All seven dev containers are up (§4). **Pass.**

## 7. Commit contents and untracked-by-rule files

```
$ git show --stat 23e52c5
 .claude/CLAUDE.md                   | 287 ++++++++++++++----------------------
 README.md                           | 136 ++++++++++-------
 docs/logging-service.md             |   2 +
 docs/superpowers/agents/engineer.md |   2 +-
 4 files changed, 194 insertions(+), 233 deletions(-)
$ git show 23e52c5 --name-only --format= | grep -E "SAAS|ruvector|agentdb|README_NEW|\.env"
(no output, exit 1)
$ git status --short SAAS_ROADMAP.md
?? SAAS_ROADMAP.md
```
**Pass.** `SAAS_ROADMAP.md` is still untracked. Step 3 was applied on disk: L58 "Prefix container names..." is unticked with the per-project-network note, the other 2.1/2.2 items are `[x]`, L74 "Randomize default passwords" is `[x]`, and L170 reads `| Phase 2 | Done (Go migration) |`.

The two smaller diffs are also accurate. `docs/logging-service.md` gains a "Historical" banner ("no S3/MinIO, no Socket.io; logs reach the UI over SSE"), and `control-plane-go/internal/logs` exists. The `engineer.md` rule 3 parenthesis now points at `control-plane-go/`.

## Failures

**[VER-1] (pre-existing, not caused by this commit, non-blocking for a docs task)** `go test -short ./...`, which both README and CLAUDE.md document as "unit tests only", panics in two tests. Each test reads the package-level `pool`, which is nil under `-short`, before `testutil.NeedDB` can skip the test:
```
--- FAIL: TestRunEncryptEnvConnectErrorsAreRedacted (0.00s)
panic: runtime error: invalid memory address or nil pointer dereference [recovered, repanicked]
github.com/jackc/pgx/v5/pgxpool.(*Pool).Config(...)
infrapilot/cmd/migrate.TestRunEncryptEnvConnectErrorsAreRedacted(...)
	control-plane-go/cmd/migrate/encrypt_test.go:979 +0x2c
FAIL	infrapilot/cmd/migrate	0.332s
--- FAIL: TestDeployRacingADeleteIs404 (0.00s)
panic: runtime error: invalid memory address or nil pointer dereference [recovered, repanicked]
github.com/jackc/pgx/v5/pgxpool.(*Pool).Config(...)
infrapilot/internal/api.deleteAfterOwnershipCheck(...)
	control-plane-go/internal/api/services_test.go:701 +0x30
infrapilot/internal/api.TestDeployRacingADeleteIs404(...)
	control-plane-go/internal/api/services_test.go:735 +0x48
FAIL	infrapilot/internal/api	0.490s
```
Cause:
- `encrypt_test.go:979` calls `pool.Config()` with no `testing.Short()` or `NeedDB` guard.
- At `services_test.go:735`, `newHarnessWith(t, deleteAfterOwnershipCheck(t, &id))` evaluates its argument first. That argument calls `pool.Config()` at line 701, before `newHarnessWith` reaches `testutil.NeedDB` (api_test.go:137).
- `RunWithPostgres` leaves `pool` nil under `-short` (testutil/postgres.go:144).

The test files were last changed in `653c535` (2026-10-13), and `23e52c5` touches no Go code. Each test needs a `testutil.NeedDB(t, pool)` (or `if testing.Short() { t.Skip(...) }`) before it first uses `pool`. I recommend a backlog item or a one-line fix before the final gate, because the newly documented command currently fails.

## Notes (no action required)
- N1: README says "Go 1.27+", but `go.mod` requires `go 1.27.5`. With `GOTOOLCHAIN=auto` an older 1.27.x fetches 1.27.5 automatically, as happened here. "Go 1.27.5+" would be exact.
- N2: The `internal/` list in CLAUDE.md omits `testutil`.
- The full `go test -race ./...` (integration, testcontainers) was not run because this commit is docs-only. The orchestrator's scope was `-short`.

## Cleanup
The temporary prod env and project directory were deleted (verified above). The scratch logs (`go.log`, `ui.log`, `mig.log`) were in the session scratchpad and have been removed. No containers, networks or volumes were created, and the dev stack was not touched.
