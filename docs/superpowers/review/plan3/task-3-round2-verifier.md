# Plan 3 Task 3 (production compose), fix round 1: Verifier

Range `415fa0e..98edf75` on `go-migration` (HEAD `98edf75a8cd0f1f96f96f64a97fa4c8bedbc33e7`). Date 2026-12-23.

```
RESULT: PASS
```

Commits checked: `50b69f3` (LEGACY_VOLUME_ROOT=off), `0c3d8ce` (pg_isready over TCP), `12ee2c2` (worker restarts when nginx is recreated), `09ae88a` (Temporal pool caps, max_connections=200), `9a7814d` (example env ships with empty secrets), `c33e429` (Caddy fronts the stack), `ea7f882` (smoke through Caddy), `0288fb4` (runbook), `98edf75` (backlog).

## 0. Tree
`git status --short` shows only the known untracked files plus files that are not part of this range: ` M docs/superpowers/review/decisions.md`, ` M public/assets/.DS_Store`, and the untracked review files `plan3/task-3-{security,staff,verifier}.md`. No Go, compose or script file is modified in the working tree.

## 1. Dev stack snapshot (before)
```
$ docker inspect -f '{{.Name}} {{.State.StartedAt}}' $(docker ps -q --filter name=cp_) | sort
/cp_clickhouse 2026-12-22T19:01:03.100764843Z
/cp_nginx 2026-12-22T19:07:46.186075751Z
/cp_postgres 2026-12-22T19:01:04.72642651Z
/cp_redis 2026-12-22T18:45:13.548631459Z
/cp_registry 2026-12-22T19:01:04.832982635Z
/cp_temporal 2026-12-22T18:45:14.402021459Z
$ docker volume ls -q | sort > vol-before            -> 69
$ docker network ls --format '{{.Name}}' | sort > net-before -> 13
$ ls control-plane-go/infra/nginx/conf.d/routes | wc -l  -> 72
$ curl -s localhost:8080/readyz                     -> {"ok":true}
$ curl -s -o /dev/null -w '%{http_code}' localhost:5173 -> 200
Docker Compose version v5.5.1
```

## 2. Full suite (`control-plane-go`, in the background with a log)
```
$ go build ./... && echo BUILD_OK && go vet ./... && echo VET_OK && golangci-lint run && echo LINT_OK
BUILD_OK
VET_OK
0 issues.
LINT_OK
STATIC_EXIT=0

$ go test -race -p 2 -count=1 -v ./...
ok  	infrapilot/cmd/api	14.585s
ok  	infrapilot/cmd/migrate	4.778s
ok  	infrapilot/cmd/worker	1.642s
ok  	infrapilot/internal/api	41.487s
ok  	infrapilot/internal/auth	3.296s
ok  	infrapilot/internal/config	1.139s
ok  	infrapilot/internal/db	7.860s
ok  	infrapilot/internal/gitsrc	1.137s
ok  	infrapilot/internal/logging	1.145s
ok  	infrapilot/internal/logs	12.467s
ok  	infrapilot/internal/metrics	1.394s
ok  	infrapilot/internal/runtime	66.360s
ok  	infrapilot/internal/secrets	2.132s
ok  	infrapilot/internal/store	3.755s
ok  	infrapilot/internal/testutil	2.513s
ok  	infrapilot/internal/tickets	4.250s
ok  	infrapilot/internal/worker/build	1.811s
ok  	infrapilot/internal/worker/outbox	4.241s
ok  	infrapilot/internal/workflows	5.461s
TEST_EXIT=0

$ grep -E -- '--- (PASS|FAIL|SKIP): (TestLoadLegacyVolumeRootOff|TestLegacyDirDisabledWhenRootEmpty)' test.log
--- PASS: TestLoadLegacyVolumeRootOff (0.00s)
--- PASS: TestLegacyDirDisabledWhenRootEmpty (0.01s)
```
11 tests are skipped: the real-Temporal `TestE2E*` tests, which are gated and run by `scripts/e2e-temporal.sh`. That is expected and is not part of this task. `cp-ui/` sources did not change (only `cp-ui/.dockerignore` was added). The smoke's Caddy image build runs `npm ci && npm run build` on cp-ui and succeeded.

## 3. Isolated smoke (`scripts/smoke-prod.sh`, in the background with a log, 25 min alarm)
```
$ cd control-plane-go && perl -e 'alarm 1500; exec @ARGV' scripts/smoke-prod.sh > smoke.log 2>&1; echo EXIT=$?
smoke: checking the merged config is isolated from the dev stack
smoke: container names: cp-prodsmoke-clickhouse cp-prodsmoke-nginx cp-prodsmoke-postgres cp-prodsmoke-redis cp-prodsmoke-registry cp-prodsmoke-temporal
smoke: networks: cp-prodsmoke_net cp-prodsmoke_default cp-prodsmoke_edge
smoke: volumes: cp-prodsmoke_build_work cp-prodsmoke_caddy_config cp-prodsmoke_caddy_data cp-prodsmoke_clickhouse_data cp-prodsmoke_cp_pgdata cp-prodsmoke_nginx_routes cp-prodsmoke_redis_data cp-prodsmoke_registry_data cp-prodsmoke_worker_docker_config
smoke: published: 127.0.0.1:18880 127.0.0.1:18443 127.0.0.1:15001 127.0.0.1:18233
CONFIG_OK
smoke: up --build (this builds the api, worker and caddy images)
migrate (one-shot): exit 0
readyz via Caddy (https://api.prodsmoke.test:18443): {"ok":true}
TLS issuer: issuer: CN=Caddy Local Authority - ECC Intermediate
http://api.prodsmoke.test/readyz -> 308 https://api.prodsmoke.test/readyz
CORS preflight: access-control-allow-origin: https://app.prodsmoke.test
UI index via Caddy (https://app.prodsmoke.test:18443): bundle /assets/index-RlQZaOhc.js
UI bundle calls https://api.prodsmoke.test: ok
SPA fallback /projects/some-id -> index.html 200: ok
worker: {"level":"INFO","msg":"worker up","taskQueue":"deployments","temporal":"temporal:7233","routesDir":"/routes"}
smoke: Temporal namespace default:
{"name":"default","state":"NAMESPACE_STATE_REGISTERED"}
smoke: hardening flags:
api readonly=true capdrop=[ALL] capadd=[] secopt=[no-new-privileges:true] user=nonroot:nonroot
worker readonly=true capdrop=[ALL] capadd=[] secopt=[no-new-privileges:true] user=
migrate readonly=true capdrop=[ALL] capadd=[] secopt=[no-new-privileges:true] user=nonroot:nonroot
caddy readonly=true capdrop=[ALL] capadd=[CAP_NET_BIND_SERVICE] secopt=[no-new-privileges:true] user=
worker rootfs write refused: ok
api ports: {"8080/tcp":null}  nginx ports: {"80/tcp":null}
smoke: register, project, nodejs service, deploy (through Caddy)
smoke: project=cmxz7hcta000201lymrgjoevm service=cmxz7hctj000301lyl8cxodcx deployment=cmxz7hcts000401ly2nu7oeiv
deployment status: deployed after 20s
app via Caddy http catch-all -> nginx: Hello World
smoke: log stream through Caddy
SSE: 200 first-byte=0.008530s content-type=text/event-stream events= 1 history
smoke: rate-limit keying (client, not Caddy)
login attempts through Caddy: 401 401 401 401 401 429
same request from Caddy's own address: HTTP/1.1 401 Unauthorized
SMOKE_OK
smoke: tearing down
smoke: DELETE service -> 202
EXIT=0
```
What this proves:
- **Isolation:** every published port is a smoke-only loopback port (18880, 18443, 15001, 18233). No `cp_*` container name, no `cp_net`, and every volume carries the `cp-prodsmoke_` prefix.
- **Migrate:** the one-shot container's `State.ExitCode` is 0, so the earlier N1 ambiguity is gone.
- **TLS:** curl trusts only the Caddy local CA root (`--cacert`), with `--resolve` for the host names. The chain and the host name are therefore verified.
- **Redirect:** plain HTTP to the API host answers 308 to HTTPS.
- **UI:** the index is served, the bundle has `VITE_API_BASE=https://api.prodsmoke.test` inlined, and `/projects/some-id` falls back to the SPA entry with 200.
- **API and nginx:** neither publishes a host port (`null` bindings).
- **Tenant path:** the tenant app answers through Caddy's plain-HTTP catch-all to nginx.
- **SSE:** the `history` event arrives through Caddy, first byte after 8 ms (no buffering).
- **Rate limits:** the limiter keys on the client from X-Forwarded-For, trusted only from Caddy's edge /32. The real-client bucket hits 429 while Caddy's own address still gets 401.

## 4. Production (non-smoke) merged config, scratch copy
I copied `docker-compose.yml`, `docker-compose.prod.yml` and `infra/` to a scratch dir. There I created `.env.production` from `.env.production.example`, filling the empty secrets with dummy values (`ACME_EMAIL=ops@example.com`). The scratch dir was deleted afterwards.
```
$ docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production config --format json
config exit=0
api:
caddy: 0.0.0.0:80->80/tcp 0.0.0.0:443->443/tcp 0.0.0.0:443->443/udp
clickhouse:
migrate:
nginx:
postgres:
redis:
registry: 127.0.0.1:5001->5000/tcp
temporal:
temporal-ui: 127.0.0.1:8233->8080/tcp
worker:
name=control-plane api TRUSTED_PROXIES=10.253.53.2/32 CORS=https://app.example.com worker LEGACY_VOLUME_ROOT=off caddy edge ip=10.253.53.2
pg cmd=["postgres","-c","max_connections=200"] pg hc=["CMD-SHELL","pg_isready -h 127.0.0.1 -U \"$$POSTGRES_USER\" -d control_plane"]
worker depends nginx: {"condition":"service_started","restart":true,"required":true}
temporal SQL: {"SQL_MAX_CONNS":"10","SQL_VIS_MAX_CONNS":"5"}
edge ipam: [{"subnet":"10.253.53.0/28","gateway":"10.253.53.1","ip_range":"10.253.53.8/29"}]
api networks: ["default","edge"] caddy networks: ["cp_net","edge"]
```
The published ports are exactly caddy 80/443 plus 443/udp, registry 127.0.0.1:5001 and temporal-ui 127.0.0.1:8233, and nothing else. The ip_range `.8/29` keeps dynamic addresses away from Caddy's `.2`.

Each of the four variables blanked in turn:
```
POSTGRES_PASSWORD empty -> exit=1 : error while interpolating services.postgres.environment.POSTGRES_PASSWORD: required variable POSTGRES_PASSWORD is missing a value: set POSTGRES_PASSWORD in the env file
CLICKHOUSE_PASSWORD empty -> exit=1 : error while interpolating services.clickhouse.environment.CLICKHOUSE_PASSWORD: required variable CLICKHOUSE_PASSWORD is missing a value: set CLICKHOUSE_PASSWORD in the env file
ACME_EMAIL empty -> exit=1 : error while interpolating services.caddy.environment.ACME_EMAIL: required variable ACME_EMAIL is missing a value: set ACME_EMAIL in the env file
API_HOST empty -> exit=1 : error while interpolating services.caddy.build.args.VITE_API_BASE: required variable API_HOST is missing a value: set API_HOST in the env file
error while interpolating services.caddy.environment.API_HOST: required variable API_HOST is missing a value: set API_HOST in the env file
```
The example used unmodified (SEC-2):
```
$ docker compose ... --env-file .env.production.example(copy) config -q; echo exit=$?
error while interpolating services.caddy.environment.ACME_EMAIL: required variable ACME_EMAIL is missing a value: set ACME_EMAIL in the env file
error while interpolating services.clickhouse.environment.CLICKHOUSE_PASSWORD: required variable CLICKHOUSE_PASSWORD is missing a value: set CLICKHOUSE_PASSWORD in the env file
error while interpolating services.postgres.environment.POSTGRES_PASSWORD: required variable POSTGRES_PASSWORD is missing a value: set POSTGRES_PASSWORD in the env file
unfilled example exit=1
```
`JWT_SECRET` and `ENV_ENCRYPTION_KEY` reach the API and worker through `env_file`, not through interpolation. Compose therefore does not refuse them; the Go config (`Config.RequireAPI` / `Load`) does. That matches the example's comment.

## 5. After the smoke: dev stack unchanged, nothing left over
```
$ diff started-before started-after && echo STARTED_IDENTICAL   -> STARTED_IDENTICAL
$ diff vol-before vol-after && echo VOLUMES_IDENTICAL           -> VOLUMES_IDENTICAL
$ diff net-before net-after && echo NETWORKS_IDENTICAL          -> NETWORKS_IDENTICAL
$ ls control-plane-go/infra/nginx/conf.d/routes | wc -l         -> 72
$ curl -s localhost:8080/readyz                                 -> {"ok":true}
$ curl -s -o /dev/null -w 'ui %{http_code}' localhost:5173      -> ui 200
$ docker ps -a --format '{{.Names}}' | grep -E 'prodsmoke|cmxz7hc'                       -> (none)
$ docker volume ls -q | grep -E 'prodsmoke|cmxz7hc'                                     -> (none)
$ docker network ls --format '{{.Name}}' | grep -E 'prodsmoke|cmxz7hcta000201lymrgjoevm' -> (none; cp-proj-<smoke project> removed)
$ docker buildx ls | grep prodsmoke                                                    -> (none)
$ docker images --format '{{.Repository}}:{{.Tag}}' | grep -E 'prodsmoke|15001'        -> (none)
$ ls -d $TMPDIR/cp-prodsmoke.*                                                         -> no matches (temp dir with secrets removed)
```
The `docker ps` list is the same seven containers as before. I removed nothing by hand.

## 6. Regression on the dev stack
The live Go worker runs from source. It was not restarted, so the `LEGACY_VOLUME_ROOT` change only reaches it at its next restart. I checked key names only, never values:
```
$ cut -d= -f1 control-plane-go/.env | grep -c '^LEGACY_VOLUME_ROOT$'  -> 0
$ cut -d= -f1 control-plane/.env    | grep -c '^LEGACY_VOLUME_ROOT$'  -> 0
```
The dev `.env` does not set `LEGACY_VOLUME_ROOT`, so the dev worker keeps the default `/tmp/cp-volumes` after a restart. `TestLoadLegacyVolumeRootOff` covers `""` → `/tmp/cp-volumes`. The dev API still answers readyz `{"ok":true}` and the UI answers 200 (section 5).

## Failures
None.

## Notes (not failures)
- N1 from the previous round is resolved: the smoke now prints `migrate (one-shot): exit 0`.
- N2 (info, unchanged): the guard's refusal paths were not executed this round either. Only the success path of the isolation check ran (CONFIG_OK above).
