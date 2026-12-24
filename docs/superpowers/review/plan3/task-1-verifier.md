# Plan 3 Task 1: Verifier report (commit 524b40b)

```
RESULT: PASS
```

Date: 2026-12-22. Branch `go-migration`, HEAD `524b40b7c33fa54bb1f1cf31ee12f1d15da53fb8`. Disk before the run: `/System/Volumes/Data` 14Gi free.

## Tree
`git status --short` lists only the known items (`M docs/superpowers/START-HERE.md`, `M public/assets/.DS_Store`, plus the known untracked files). `control-plane-go/` is clean.

The committed files match the plan text except for one change: both build stages use `FROM golang:1.27.2-alpine` where the plan says `golang:1.24-alpine`. The change is correct and needed, because `go.mod` declares `go 1.27.2` and a 1.24 toolchain cannot build the module.

## Suite (control-plane-go)
- `go build ./... && go vet ./... && golangci-lint run` → `BUILD_OK`, `VET_OK`, `0 issues.`, `LINT_OK`, `EXIT=0`
- `go test -race -p 2 ./...` (run in the background with a log) → 19 packages `ok` and 0 `FAIL` lines. The last lines:
  ```
  ok  	infrapilot/internal/runtime	96.561s
  ok  	infrapilot/internal/secrets	1.409s
  ok  	infrapilot/internal/store	3.287s
  ok  	infrapilot/internal/testutil	2.326s
  ok  	infrapilot/internal/tickets	4.355s
  ok  	infrapilot/internal/worker/build	2.039s
  ok  	infrapilot/internal/worker/outbox	4.214s
  ok  	infrapilot/internal/workflows	5.503s
  EXIT=0
  ```
- cp-ui did not change, so the UI lint and build were not run.

## Feature: Step 2 checks, re-run
Commands: `docker build -f cmd/api/Dockerfile -t infrapilot/api:dev .` and `docker build -f cmd/worker/Dockerfile -t infrapilot/worker:dev .`, both from `control-plane-go/`. This was a normal rebuild, so layers came from the cache. The `COPY . .` and `go build` layers were cache hits, which shows the build context equals the committed tree that the implementer built.
- `API_EXIT=0`, `WORKER_EXIT=0`
- `docker run --rm infrapilot/api:dev 2>&1 | head -1` →
  `2026/12/22 18:13:31 ERROR api exited err="config: missing required env: DATABASE_URL"` (the exit code is 1)
- `docker run --rm --entrypoint sh infrapilot/worker:dev -c 'docker --version && docker buildx version && git --version'` →
  ```
  Docker version 26.1.5, build a72d7cdbeb991662bf954bfb8d02274124af21e3
  github.com/docker/buildx v0.14.0 171fcbeb69d67c90ba7f44f41a9e418f6a6ec1da
  git version 2.45.4
  ```
- `docker image inspect infrapilot/api:dev -f '{{.Config.User}}'` → `nonroot:nonroot`
- Image sizes: api 46.1MB (11.3MB content), worker 203MB (49.6MB content).
- The bundled migrate binary: `docker run --rm --entrypoint /usr/local/bin/migrate infrapilot/api:dev --help` → `migrate: DATABASE_URL is required`

## Feature: real use against a throwaway stack
The throwaway stack ran on network `vfy-p3t1-net` with these containers, each published on 127.0.0.1 at a high port: `vfy-p3t1-pg` (postgres:16-alpine, :45432), `vfy-p3t1-redis` (redis:7-alpine, :46379), `vfy-p3t1-ch` (clickhouse 24.8-alpine, :48123) and `vfy-p3t1-temporal` (`temporalio/temporal:latest`, run as `temporal server start-dev --ip 0.0.0.0 --headless`, :47233). None of the `cp_*` containers or the `control_plane` DB were used.

1. `docker run --rm --network vfy-p3t1-net -e DATABASE_URL=postgres://v:***@vfy-p3t1-pg:5432/vfy --entrypoint /usr/local/bin/migrate infrapilot/api:dev up` → exit 0. Then `... status` →
   ```
   00001 00001_baseline.sql applied 2026-12-22T18:13:47Z
   00002 00002_deployment_stopped_at.sql applied 2026-12-22T18:13:47Z
   00003 00003_api.sql applied 2026-12-22T18:13:47Z
   00004 00004_refresh_family.sql applied 2026-12-22T18:13:47Z
   ```
2. The API container `vfy-p3t1-api` (`-p 127.0.0.1:48080:8080`) ran with JWT_SECRET and ENV_ENCRYPTION_KEY from `openssl rand -base64 32`, `APP_ENV=production` and `CORS_ORIGINS=http://localhost:5173`, with Redis and ClickHouse pointed at the throwaway containers.
   - Log: `msg="api listening" addr=[::]:8080 devLogin=false ... config.appEnv=production config.appEnvSource=APP_ENV ... config.databaseURL="postgres://v:xxxxx@..." config.jwtSecretSet=true`
   - `curl localhost:48080/healthz` → `{"ok":true} HTTP 200`
   - `curl localhost:48080/readyz` → `{"ok":true} HTTP 200`
   - With Redis stopped, `/readyz` → `{"ok":false} HTTP 503`. After Redis restarted → `{"ok":true} HTTP 200`
   - `docker top` → `USER 65532 ... /usr/local/bin/api` (nonroot)
   - `GET /projects` without a token → `{"error":"unauthorized"} HTTP 401`
   - `POST /auth/register` → 200 with `{token, refreshToken, user}` (tokens redacted). `POST /projects` with the bearer token → `{"id":"cmxz0w7da...","name":"vfy-proj",...} HTTP 200`. `GET /projects` returns the new project.
   - A CORS preflight from `Origin: http://localhost:5173` → `HTTP/1.1 204`, `Access-Control-Allow-Origin: http://localhost:5173`
   - SIGTERM (`docker stop`) → `msg="api shutting down"`, `ExitCode=0`
3. The worker container `vfy-p3t1-worker` ran with `-v /var/run/docker.sock:/var/run/docker.sock` and `TEMPORAL_HOST_PORT=vfy-p3t1-temporal:7233`. It used the throwaway DB, Redis and ClickHouse, a throwaway routes dir, and a nonexistent nginx container name. Logs:
   ```
   msg="git found" version=2.45.4
   msg="Started Worker" Namespace=default TaskQueue=deployments WorkerID=1@243df2f23e61@
   msg="outbox starter running"
   msg="worker up" taskQueue=deployments temporal=vfy-p3t1-temporal:7233 routesDir=/tmp/vfy-routes config.appEnv=production ...
   msg="resumed log streams" count=0
   msg="metrics listening" addr=127.0.0.1:9091
   ```
   - `docker exec vfy-p3t1-worker docker ps --filter name=vfy-p3t1` lists all 6 `vfy-p3t1-*` containers, so the socket works from inside the image. `docker buildx ls` shows `default* docker ... running v0.33.1`.
   - `temporal task-queue describe --task-queue deployments` on the throwaway server shows workflow and activity pollers `1@243df2f23e61@`.
   - SIGTERM → `msg="Stopped Worker"`, `ExitCode=0`

## Regression
- `curl -s localhost:8080/readyz` on the live dev stack → `{"ok":true}` (HTTP 200), both before and after the suite. Pass.
- All 8 `cp_*` containers are Up. They started at 18:06:20Z, before this verification began (the first throwaway container started at about 18:13Z). This run did not restart or touch them.

## Cleanup
- I ran `docker rm -f -v` on all 6 `vfy-p3t1-*` containers, which also removed their anonymous volumes, and `docker network rm vfy-p3t1-net`. Afterwards `docker ps -a --filter name=vfy-p3t1` shows 0 and `docker network ls --filter name=vfy-p3t1` shows 0. I pruned nothing.
- `/tmp/verify-p3t1/` (build and test logs) was deleted.
- The `infrapilot/api:dev` and `infrapilot/worker:dev` images stay, as Step 2 produces them. The worker's startup pull of `busybox:1.36` (the probe image) may have touched that host image. The live worker uses the same image.

## Failures
None.

## Observations (not failures; for Task 2 compose and the Staff/Security reviewers)
- OBS-1: The metrics listeners default to loopback inside the container: API `127.0.0.1:9090`, worker `127.0.0.1:9091`. Prometheus in another container cannot scrape them unless compose sets `API_METRICS_ADDR` and `WORKER_METRICS_ADDR` (for example `0.0.0.0:9090`) on an internal network.
- OBS-2: The worker image runs as root (`uid=0(root)`). This is the documented choice because the worker drives the host Docker socket (the Dockerfile comment points to spec §12). The API image is nonroot as required.
- OBS-3: The worker starts even when `NGINX_ROUTES_DIR` does not exist and the nginx container is absent. Compose must mount the real routes dir and set `NGINX_CONTAINER`, or the first deploy fails at the routing step.
