# Plan 3 Task 3 (production compose): Verifier

Commit `415fa0e4229d8390ec7bba3e2051b9e0843a6c0b` on `go-migration`. Date 2026-12-23.

```
RESULT: PASS
```

## 0. Tree
`git status --short` shows only the known untracked files (`README_NEW.md`, `SAAS_ROADMAP.md`, `agentdb.rvf*`, `ruvector.db`, `cp-ui/ruvector.db`, `.DS_Store` files, `public/assets/architecture.drawio.png`). HEAD = `415fa0e`.

## 1. Dev stack snapshot (before)
```
$ docker ps --format '{{.Names}} {{.Status}}'
cp_nginx Up 12 minutes
cp_postgres Up 19 minutes
cp_clickhouse Up 19 minutes
cp_registry Up 19 minutes
buildx_buildkit_cp-builder0 Up 34 minutes
cp_redis Up 35 minutes
cp_temporal Up 35 minutes
$ docker inspect -f '{{.Name}} {{.State.StartedAt}}' $(docker ps -q --filter name=cp_) | sort
/cp_clickhouse 2026-12-22T19:01:03.100764843Z
/cp_nginx 2026-12-22T19:07:46.186075751Z
/cp_postgres 2026-12-22T19:01:04.72642651Z
/cp_redis 2026-12-22T18:45:13.548631459Z
/cp_registry 2026-12-22T19:01:04.832982635Z
/cp_temporal 2026-12-22T18:45:14.402021459Z
vol-before: 69 volumes, net-before: 13 networks
$ ls control-plane-go/infra/nginx/conf.d/routes | wc -l
72
$ curl -s localhost:8080/readyz   -> {"ok":true}
$ curl -s -o /dev/null -w '%{http_code}' localhost:5173   -> 200
Docker Compose version v5.5.1
```

## 2. Isolated smoke (`scripts/smoke-prod.sh`, run in background with a log, 15 min alarm)
```
$ cd control-plane-go && scripts/smoke-prod.sh > smoke.log 2>&1; echo EXIT=$?
smoke: checking the merged config is isolated from the dev stack
smoke: container names: cp-prodsmoke-clickhouse cp-prodsmoke-nginx cp-prodsmoke-postgres cp-prodsmoke-redis cp-prodsmoke-registry cp-prodsmoke-temporal
smoke: networks: cp-prodsmoke_net cp-prodsmoke_default
smoke: volumes: cp-prodsmoke_build_work cp-prodsmoke_clickhouse_data cp-prodsmoke_cp_pgdata cp-prodsmoke_nginx_routes cp-prodsmoke_redis_data cp-prodsmoke_registry_data cp-prodsmoke_worker_docker_config
smoke: published: 127.0.0.1:18080 127.0.0.1:18081 127.0.0.1:15001 127.0.0.1:18233
CONFIG_OK
smoke: up --build (this builds the api and worker images)
smoke: migrate (one-shot) output:
readyz: {"ok":true}
worker: {"level":"INFO","msg":"worker up","taskQueue":"deployments","temporal":"temporal:7233","routesDir":"/routes"}
smoke: Temporal namespace default:
{"name":"default","state":"NAMESPACE_STATE_REGISTERED"}
smoke: hardening flags:
api readonly=true capdrop=[ALL] secopt=[no-new-privileges:true] user=nonroot:nonroot
worker readonly=true capdrop=[ALL] secopt=[no-new-privileges:true] user=
migrate readonly=true capdrop=[ALL] secopt=[no-new-privileges:true] user=nonroot:nonroot
worker rootfs write refused: ok
smoke: register, project, nodejs service, deploy
smoke: project=cmxz3a6mr000201ls3wyhroi3 service=cmxz3a6n4000301lsnrf1v171 deployment=cmxz3a6ne000401lsxvn55h7z
deployment status: deployed after 20s
app via smoke nginx: Hello World
SMOKE_OK
smoke: tearing down
smoke: DELETE service -> 202
EXIT=0
```
Migrate: the script dies unless the one-shot `migrate` container's `State.ExitCode` is 0, so reaching `readyz` proves exit 0. Its log block is empty because `migrate up` (`cmd/migrate/main.go` → `db.Migrate`) prints nothing on success (see note N1).

## 3. Failure path
```
$ SMOKE_CONFIG_ONLY=1 scripts/smoke-prod.sh; echo exit=$?
... (same isolation lines as above)
CONFIG_OK
exit=0
$ ls -d $TMPDIR/cp-prodsmoke.*   -> no matches (temp dir removed)
```
Guard (read from `scripts/smoke-prod.sh`): before any docker call it dies on a `SMOKE_PROJECT` outside `^[a-z][a-z0-9-]{2,30}$` or equal to `control-plane|controlplane|cp`, on any smoke port in `DEV_PORTS=(80 5001 5432 6380 7233 8080 8123 8233 9009 9090 9091)` or already in use, and on an existing compose project with that name. After `docker compose config --format json` and before `up` it dies (`die` → `exit 1`) if the project name differs, any `container_name` starts with `cp_`, the network `cp_net` is still referenced, a volume lacks the `<project>_` prefix, or a published port is not `127.0.0.1:*` or is a dev port. Cleanup runs `down -v` only after checking every project-labelled volume carries the `<project>_` prefix.

Not executed: I tried to run the guard's refusal paths (`SMOKE_PROJECT=control-plane`, `SMOKE_API_PORT=8080`, and scratch copies of the script with a `container_name` rename, a port or the network rename removed, all with `SMOKE_CONFIG_ONLY=1`). The Claude Code permission classifier denied that command, so the guard is proven by reading the code only, not by running it. I did not try another route. The user can approve that run if they want it executed.

## 4. Production (non-smoke) merged config
The overlay hard-codes `env_file: .env.production` for api and worker (plan text; the runbook names the file `.env.production`). An env file at any other path makes `config` fail (`env file .../control-plane-go/.env.production not found`). To avoid creating a file in the repo, I copied `docker-compose.yml` and `docker-compose.prod.yml` to a scratch dir with the example as `.env.production` there (deleted afterwards).
```
$ docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production config --format json
config exit=0
api: 0.0.0.0:8080->8080
clickhouse:
migrate:
nginx: 0.0.0.0:80->80
postgres:
redis:
registry: 127.0.0.1:5001->5000
temporal:
temporal-ui: 127.0.0.1:8233->8080
worker:
name=control-plane  nginx container_name=cp_nginx  worker NGINX_CONTAINER=cp_nginx  worker read_only=true cap_drop=["ALL"]
volumes: ["build_work","clickhouse_data","cp_pgdata","nginx_routes","redis_data","registry_data","worker_docker_config"]
```
The published ports match the expected set exactly (nginx 80, api 8080, registry 127.0.0.1:5001, temporal-ui 127.0.0.1:8233, nothing else).
```
$ (POSTGRES_PASSWORD line removed) docker compose ... --env-file nopw.env config
error while interpolating services.postgres.environment.POSTGRES_PASSWORD: required variable POSTGRES_PASSWORD is missing a value: set POSTGRES_PASSWORD in the env file
nopw exit=1
$ (CLICKHOUSE_PASSWORD line removed)
error while interpolating services.clickhouse.environment.CLICKHOUSE_PASSWORD: required variable CLICKHOUSE_PASSWORD is missing a value: set CLICKHOUSE_PASSWORD in the env file
noch exit=1
```

## 5. After the smoke: dev stack unchanged, nothing left over
```
$ diff started-before started-after && echo STARTED_IDENTICAL   -> STARTED_IDENTICAL
$ diff vol-before vol-after && echo VOLUMES_IDENTICAL           -> VOLUMES_IDENTICAL
$ diff net-before net-after && echo NETWORKS_IDENTICAL          -> NETWORKS_IDENTICAL
$ ls control-plane-go/infra/nginx/conf.d/routes | wc -l         -> 72
$ curl -s localhost:8080/readyz                                 -> {"ok":true}
$ curl -s -o /dev/null -w 'ui %{http_code}' localhost:5173      -> ui 200
$ docker ps -a | grep -E 'cp-prodsmoke|cmxz3a6'                 -> (none)
$ docker volume ls -q | grep cp-prodsmoke                       -> (none)
$ docker network ls | grep -E 'cp-prodsmoke|cmxz3a6mr000201ls3wyhroi3' -> (none; cp-proj-<smoke project> removed)
$ docker buildx ls | grep prodsmoke                             -> (none)
$ docker images | grep -E 'prodsmoke|15001'                     -> (none)
```
The `docker ps` list after the smoke is the same seven containers. I removed nothing by hand.

## 6. Regression suite
```
$ go build ./... && go vet ./... && golangci-lint run && go test -count=1 -run Compose ./cmd/worker/ -v
BUILD_OK
VET_OK
0 issues.
LINT_OK
--- PASS: TestComposeTemporalIsLoopbackOnly (0.00s)
--- PASS: TestComposePublishedPortsAreLoopbackOnly (0.00s)
ok  	infrapilot/cmd/worker	0.351s
EXIT=0
```
No Go code changed in this commit, so I did not run the full `go test -race ./...`. The task asked for the Compose tests only.

## Failures
None.

## Notes (not failures)
- N1 (low): the smoke prints `migrate (one-shot) output:` followed by nothing, because `migrate up` is silent on success. The exit-code check is what gates. A one-line "migrations up to date" log in `migrate up`, or dropping the empty log echo, would make the evidence clearer.
- N2 (info): the guard's refusal paths were proven by reading the code only. Running them was denied by the permission classifier (section 3).
- N3 (info): the prod `config` only works with the env file named `.env.production` in `control-plane-go/`, because of the fixed `env_file`. The runbook documents this name, so it is consistent.
