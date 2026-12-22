# Plan 3 Task 2: Verifier report

Commits `bc4894e`, `12d5347`, `6636fab` (range `733124e..6636fab`), branch `go-migration`. Verified 2026-12-23 against the live dev stack (run from `control-plane-go/`), without stopping or recreating any `cp_*` container or Go process.

```
RESULT: PASS
```

## Tree

`git status --short` shows only the known untracked files (`README_NEW.md`, `SAAS_ROADMAP.md`, `agentdb.rvf*`, `ruvector.db`, `cp-ui/ruvector.db`, `.DS_Store`, `public/assets/architecture.drawio.png`). HEAD is `6636fab`.

## Suite (control-plane-go)

| Command | Result |
|---|---|
| `go build ./... && go vet ./... && golangci-lint run` | `BUILD_OK` / `VET_OK` / `0 issues.` / `LINT_OK` / `STATIC_EXIT=0` |
| `go test -race -p 2 ./...` (background) | all 19 packages `ok (cached)`, `TEST_EXIT=0` |
| `go test -race -count=1 -p 2 ./...` (background, uncached) | 19 `ok`, e.g. `internal/api 41.621s`, `internal/runtime 64.769s`, `internal/workflows 5.219s`, `cmd/worker 1.556s`; `?  infrapilot/migrations [no test files]`; `TEST_EXIT=0` |
| `go test -count=1 -run TestComposeTemporalIsLoopbackOnly -v ./cmd/worker/` | `=== RUN   TestComposeTemporalIsLoopbackOnly` / `--- PASS: TestComposeTemporalIsLoopbackOnly (0.00s)`. The test ran and was not skipped; it reads `../../docker-compose.yml`, which is `control-plane-go/docker-compose.yml`. |

`cp-ui/` did not change in the range, so the UI lint and build were not run.

## Feature: Plan Step 3 expectations

```
$ cd control-plane-go && docker compose config --services
clickhouse
nginx
postgres
redis
registry
temporal
$ docker compose ps --format '{{.Name}} {{.State}}'
cp_clickhouse running
cp_nginx running
cp_postgres running
cp_redis running
cp_registry running
cp_temporal running
$ docker volume ls --format '{{.Name}}' | grep control-plane_
control-plane_clickhouse_data
control-plane_cp_pgdata
control-plane_minio_data
control-plane_redis_data
control-plane_temporal_data
```
- There is no `rabbitmq` or `minio` service. `head -1 docker-compose.yml` is `name: control-plane`, so `control-plane_cp_pgdata` is reused.
- `control-plane_minio_data` is now an orphaned volume. Removing it is the user's call.

```
$ ls -a control-plane
.  ..  .DS_Store  .env  .gitignore  apps  FROZEN.md  node_modules  nodemon.json
package-lock.json  package.json  packages  prisma  prisma.config.ts  tsconfig.json
$ ls control-plane/infra
ls: control-plane/infra: No such file or directory
$ git diff --stat 733124e..6636fab -- control-plane/apps control-plane/packages control-plane/prisma
(empty, exit 0)
$ git diff -M --name-status 733124e..6636fab
M  control-plane-go/.gitignore
M  control-plane-go/cmd/worker/startup_test.go
R080 control-plane/docker-compose.yml  control-plane-go/docker-compose.yml
R100 control-plane/infra/nginx/conf.d/default.conf  control-plane-go/infra/nginx/conf.d/default.conf
R100 control-plane/infra/nginx/nginx.conf  control-plane-go/infra/nginx/nginx.conf
A  control-plane/FROZEN.md
M  docs/superpowers/START-HERE.md
M  docs/superpowers/runbook/teardown-stuck.md
$ git tag -l node-final ; git rev-list -n1 node-final
node-final
733124e7e6892198a523342381e6919618009351
$ git show node-final:control-plane/docker-compose.yml | head -3
services:
  postgres:
    image: postgres:16
```
- `control-plane/FROZEN.md` matches the Step 5 text word for word.
- `control-plane-go/.gitignore` ends with `infra/nginx/conf.d/routes/*.conf`. `git check-ignore -v` on a route file gives `control-plane-go/.gitignore:3:infra/nginx/conf.d/routes/*.conf`.
- `git status --short control-plane-go control-plane` shows only `?? control-plane/.DS_Store`.
- `.env` Step 4 check (the contents were not printed): `grep -cE '^(NGINX_ROUTES_DIR|AMQP_URL|S3_ENDPOINT|AWS_ACCESS_KEY_ID|AWS_SECRET_ACCESS_KEY|LOGS_BUCKET|PRISMA_CLIENT_ENGINE_TYPE)=' control-plane-go/.env` returns `0`.

## Feature: Step 6 end to end (throwaway data)

- **Login and project:** `POST /dev/login` returns `token`, `refreshToken` and `userId`. `POST /projects {"name":"vfy-p3t2v-1797965394"}` returns `{"id":"cmxz269j3000enh3n344fpuds",...}`.
- **Services:** created `vfy-redis` (`serviceType:"redis"`, id `cmxz26lem000hnh3n61znoj3l`) and `vfy-app2` (`serviceType:"nodejs"`, repo `https://github.com/fishcharlie/HelloWorldExpressServer`, branch `master`, id `cmxz26lev000inh3n3snmp52c`).
  - My first attempt sent `type` instead of `serviceType`. That created an undeployed `docker` service (`cmxz26h0y000fnh3noel3suwl`), which I deleted at once: `{"deleted":true} 202`.
- **Deploy:** `POST /services/:id/deploy` returned `{"deploymentId":"cmxz26ql9000jnh3nhhod02sh","status":"queued"}` (redis) and `{"deploymentId":"cmxz26qlj000lnh3n9jrpyv25","status":"queued"}` (app). Polling `GET /deployments?serviceId=` gave:
  ```
  1 redis=deployed app=deploying
  2 redis=deployed app=deployed
  ```
  The worker log shows `msg="building image" image=localhost:5001/cmxz26lev000inh3n3snmp52c:master`, then `pushing image`, then `log stream starting`.
- **App over nginx:** `curl -i http://cmxz26lev000inh3n3snmp52c.localhost/` returns `HTTP/1.1 200 OK`, `Server: nginx/1.31.6`, `X-Powered-By: Express` and the body `Hello World`.
- **Route file location:**
  ```
  $ find . -name "svc-cmxz26lev000inh3n3snmp52c.conf"
  ./control-plane-go/infra/nginx/conf.d/routes/svc-cmxz26lev000inh3n3snmp52c.conf
  $ ls control-plane/infra
  ls: control-plane/infra: No such file or directory
  $ docker inspect cp_nginx (mounts)
  .../control-plane-go/infra/nginx/conf.d -> /etc/nginx/conf.d
  .../control-plane-go/infra/nginx/nginx.conf -> /etc/nginx/nginx.conf
  ```
- **Logs (HTTP):** `GET /logs/deployments/cmxz26ql9000jnh3nhhod02sh` (redis) returns 7 lines, ending with `'message': '1:M 22 Dec 2026 18:50:18.072 * Ready to accept connections tcp'`.
  - The app deployment returns `{"logs":[],"meta":{"source":"clickhouse","count":0,...}}`, because the sample app writes nothing to stdout (`docker logs` is empty too) and build output is not sent to the log store (`builder.go:207` runs `docker buildx build` without streaming). That is existing behaviour, not a regression from this task.
- **Logs (SSE):**
  - `POST .../stream-ticket` returns a 43-character ticket.
  - `curl -N --max-time 4 .../stream?ticket=` on the app deployment returns `event: history` with `data: {"logs":[],...}`. On the redis deployment it returns `event: history` with `data: {"logs":[{"deploymentId":"cmxz26ql9000jnh3nhhod02sh","source":"stdout","message":"1:C ... Redis is starting ..."`.
  - Reusing a ticket returns `401`.
- **Env vars:**
  - `POST /services/:id/env {"key":"VFY_KEY","value":"s3cr3t-vfy"}` returns 200 with `"value":"********"`.
  - `GET` returns `[{"key":"VFY_KEY","value":"********",...}]`, and `?reveal=true` returns `"value":"s3cr3t-vfy"`.
  - A request without a token returns `401`.
- **Existing apps (Step 6.2):** none could be checked, because no app was running before this check.
  - `docker ps -a` showed no `cp-*` app containers before my deploy, running or exited. All 72 route files that existed before return `502`, while an unknown host returns `404`.
  - So nginx loads the moved routes, but their containers had already been removed. That condition was there before the task (the containers are not part of compose); this task did not cause it.
- **Teardown:**
  - `DELETE /services/:id?purgeData=true` on both returned `{"deleted":true} 202`. The worker logged two `type=teardown.requested` events.
  - 15 seconds later:
    - `docker ps -a --filter label=cp.projectId=cmxz269j3000enh3n344fpuds` lists nothing.
    - The route file count is `0`.
    - `curl http://cmxz26lev000inh3n3snmp52c.localhost/` returns `404`.
    - The volume `cp-vol-cmxz26lem000hnh3n61znoj3l` is gone (purged).

## Regression

| Check | Result |
|---|---|
| `GET /readyz` | `{"ok":true}` (before and after the e2e) |
| Worker routesDir | `msg="worker up" ... routesDir=/Users/manwindersingh/Desktop/infra-pilot/control-plane-go/infra/nginx/conf.d/routes` (pass) |
| ERROR lines since restart (00:15:37) | `grep -c level=ERROR`: `go-worker.log:0`, `go-api.log:0` (pass) |
| `docker exec cp_nginx nginx -t` | `syntax is ok` / `test is successful` (pass; there is also a pre-existing `variables_hash` warning) |
| Temporal UI `http://localhost:8233/` | `200` (pass) |

## Observations (not failures)

- [VER-OBS-1] At startup the worker logs `level=WARN msg="NGINX_ROUTES_DIR is relative; set an absolute path" value=infra/nginx/conf.d/routes`. The plan now relies on the relative default, which resolves correctly against the cwd, so the warning is just noise. Either soften it or drop it, or set an absolute path in `.env`.
- [VER-OBS-2] `control-plane-go/docker-compose.yml:48` still has the comment `# Native protocol (mapped to avoid conflict with MinIO)`, although MinIO is gone. It is cosmetic.
- [VER-OBS-3] `control-plane_minio_data` is now an orphaned volume. The user may remove it after confirming.
- [VER-OBS-4] `TestComposeTemporalIsLoopbackOnly` still calls `t.Skipf` when the compose file is missing. If the file moves again, the guard would skip silently rather than fail. Consider `t.Fatalf`.
- [VER-OBS-5] `.claude/CLAUDE.md:41` (`cd control-plane && docker compose up -d`), the `<repo>/control-plane/infra/...` example at line 207, and the README setup commands are now stale. Task 4 (docs) already covers them.
- [VER-OBS-6] The 72 stale route files (`502`) belong to service rows whose containers no longer exist. That predates this task and is a candidate for a reconcile or cleanup backlog item.

## Cleanup

- Both throwaway services were deleted through the API, the earlier mistyped service as well. Their containers, route file and redis volume are gone.
- I removed my local image `localhost:5001/cmxz26lev000inh3n3snmp52c:master` (`docker rmi`) and deleted `/tmp/verify-p3t2`.
- Three things remain:
  - The project row `cmxz269j3000enh3n344fpuds` (`vfy-p3t2v-1797965394`), which the API cannot delete.
  - The network `cp-proj-cmxz269j3000enh3n344fpuds`. `docker network rm` failed with `has active endpoints (name:"cp_nginx")`, and I did not disconnect `cp_nginx` because I was told not to touch `cp_*` containers.
  - The registry copy of the image.

Failures: none.
