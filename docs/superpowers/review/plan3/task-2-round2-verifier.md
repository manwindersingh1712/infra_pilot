# Plan 3 Task 2, fix round 1: Verifier

Range `6636fab..f0c39d3`, HEAD `f0c39d3f98c55f5ae9d328c6e28aa96b08269fa3`, branch `go-migration`. Date 2026-12-23.

```
RESULT: PASS
```

Tree: `git status --short` shows only the known modified docs, `.DS_Store` and untracked files (README_NEW.md, SAAS_ROADMAP.md, agentdb.rvf*, ruvector.db, plan3 review files). No repository code edited.

## Suite (control-plane-go)

| Command | Result |
|---|---|
| `go build ./... && go vet ./...` | `BUILD_VET_OK` |
| `golangci-lint run` | `0 issues.` / `LINT_EXIT=0` |
| `go test -race -p 2 -count=1 -v ./...` (background, log `/tmp/verify-p3t2r/test.log`) | `TEST_EXIT=0`, 0 `--- FAIL` |

Package lines: `ok` for cmd/api, cmd/migrate, cmd/worker, internal/api, auth, config, db, gitsrc, logging, logs, metrics, runtime (62.1s), secrets, store, testutil, tickets, worker/build, worker/outbox, workflows.

New tests in the range, all run (none skipped):
```
--- PASS: TestComposeTemporalIsLoopbackOnly (0.00s)
--- PASS: TestComposePublishedPortsAreLoopbackOnly (0.00s)
--- PASS: TestResolveRoutesDirWarnsOnlyWhenRelativeDirIsMissing (0.00s)
--- PASS: TestReconcileNginxNetworks (0.10s)
--- PASS: TestAttachNginxConnectsOnly (0.00s)
--- PASS: TestListRunningProjectIDs (0.01s)
```
The 11 skips are the env-gated real-Temporal `TestE2E*` tests (worker/outbox, workflows), which are covered by `scripts/e2e-temporal.sh` and were not changed in this range.

## Live config

`docker ps --format '{{.Names}} {{.Ports}}'`:
```
cp_nginx 127.0.0.1:80->80/tcp
cp_postgres 127.0.0.1:5432->5432/tcp
cp_clickhouse 127.0.0.1:8123->8123/tcp, 127.0.0.1:9009->9000/tcp
cp_registry 127.0.0.1:5001->5000/tcp
cp_redis 127.0.0.1:6380->6379/tcp
cp_temporal 127.0.0.1:7233->7233/tcp, 127.0.0.1:8233->8233/tcp
```
No `0.0.0.0` on any `cp_*` container. PASS.

`docker volume ls | grep registry_data` → `local     control-plane_registry_data`; `docker inspect cp_registry` mounts → `volume control-plane_registry_data /var/lib/registry`. PASS.

`docker exec cp_nginx touch /etc/nginx/conf.d/x` →
```
touch: /etc/nginx/conf.d/x: Read-only file system
touch exit=1
```
Mounts: `/etc/nginx/conf.d rw=false`, `/etc/nginx/nginx.conf rw=false`. PASS.

gitignore:
```
$ git check-ignore -v control-plane-go/.env.production
control-plane-go/.gitignore:3:.env.*	control-plane-go/.env.production        (exit 0: ignored)
$ git check-ignore -v control-plane-go/.env.production.example
control-plane-go/.gitignore:4:!.env.production.example	...                  (negation rule matched)
$ git check-ignore -q control-plane-go/.env.production.example; echo $?
1                                                                        (not ignored)
```
PASS. (The `.env.production.example` file does not exist yet; the rule is in place for it.)

## End to end (throwaway data)

- `POST /dev/login` `{"email":"vfy-p3t2r@example.com"}` → token.
- `POST /projects` → `{"id":"cmxz2sh6v0009mn3ny5c30rzv","name":"vfy-p3t2r-1797966431",...}`
- `POST /services` nodejs `https://github.com/fishcharlie/HelloWorldExpressServer` branch `master` → `cmxz2soo3000cmn3nxa40e4ul`; redis → `cmxz2sooa000dmn3nb5erswfo`.
  (My first attempt sent `type` instead of `serviceType`, so a `docker`-type service `cmxz2skhc000amn3n1tz8i7yz` was created; it was never deployed and was deleted right away: `del misnamed 202`.)
- `POST /services/:id/deploy` → `{"deploymentId":"cmxz2sr9c000emn3nlqp9o960","status":"queued"}` and `{"deploymentId":"cmxz2sr9l000gmn3nz65jatgt","status":"queued"}`
- Poll: `1 app=deploying redis=deployed` → `2 app=deployed redis=deployed`
- `curl http://cmxz2soo3000cmn3nxa40e4ul.localhost/` → `Hello World` / `HTTP 200`
- `curl -s localhost:5001/v2/cmxz2soo3000cmn3nxa40e4ul/tags/list` → `{"name":"cmxz2soo3000cmn3nxa40e4ul","tags":["master"]}`
- Containers: `cp-cmxz2sr9c000emn3nlqp9o960 localhost:5001/cmxz2soo3000cmn3nxa40e4ul:master 3000/tcp`, `cp-cmxz2sr9l000gmn3nz65jatgt redis:7-alpine 127.0.0.1:20007->6379/tcp`, both labelled `cp.projectId/cp.serviceId/cp.deploymentId`. Route file `svc-cmxz2soo3000cmn3nxa40e4ul.conf` proxies to `http://cp-cmxz2sr9c000emn3nlqp9o960:3000` with resolver `127.0.0.11`.

PASS.

## Reconcile (STAFF-1)

Before: nginx networks `['cp-proj-cmo5zmyju000a1k3ni3vbmpl1', 'cp-proj-cmuy2a1mw00003u3n546iezzm', 'cp-proj-cmxz2neb10002mn3nh2xtmsai', 'cp-proj-cmxz2sh6v0009mn3ny5c30rzv', 'cp_net']`.

```
$ cd control-plane-go && docker compose up -d --force-recreate nginx
 Container cp_nginx Recreated / Starting / Started
networks: ['cp_net']
after recreate HTTP 502
```
Worker restarted (SIGTERM to `go run` 23208 and child 23310, both exited; new `go run ./cmd/worker` pid 25157 in `~/cp-logs/go-worker.pid`). New log:
```
level=INFO msg="NGINX_ROUTES_DIR resolved" value=infra/nginx/conf.d/routes resolved=/Users/manwindersingh/Desktop/infra-pilot/control-plane-go/infra/nginx/conf.d/routes
level=INFO msg="nginx network reconcile: network does not exist, skipped" network=cp-proj-cmo1u9u8x00015j3ncx50k7zg
level=INFO msg="nginx network reconcile: network does not exist, skipped" network=cp-proj-cmo5s54ys00011k3nyiri4qcn
level=INFO msg="nginx network reconcile: network does not exist, skipped" network=cp-proj-cmp4hnuet0002zp3nvem7w20q
level=INFO msg="nginx network reconcile: network does not exist, skipped" network=cp-proj-cmpcpt21q0000093ngyip00o1
level=INFO msg="reconciled nginx project networks" attached=3 skipped=4 failed=0 projects=7
level=INFO msg="resumed log streams" count=2
```
After: nginx networks `['cp-proj-cmo5zmyju000a1k3ni3vbmpl1', 'cp-proj-cmuy2a1mw00003u3n546iezzm', 'cp-proj-cmxz2sh6v0009mn3ny5c30rzv', 'cp_net']`; `curl http://cmxz2soo3000cmn3nxa40e4ul.localhost/` → `Hello World` / `HTTP 200`.

(`cp-proj-cmxz2neb10002...` was not reattached because that project's last service was being torn down at 00:34 and has no running deployment now. This is correct.)

Log hygiene: `grep -cE 'level=(WARN|ERROR)' ~/cp-logs/go-worker.log` → `0`. The pre-restart log segment also has 0 WARN/ERROR. No routes-dir WARN (the resolved relative dir exists, so it logs at INFO, as intended by edb0101). PASS.

## Teardown

```
DELETE cmxz2soo3000cmn3nxa40e4ul 202
DELETE cmxz2sooa000dmn3nb5erswfo 202
containers left=0          (docker ps -a --filter label=cp.projectId=cmxz2sh6v0009mn3ny5c30rzv)
route grep exit=1          (no svc-cmxz2so* file in routes dir)
URL HTTP 404
vol grep exit=1            (no volume left for the redis service)
```
PASS.

## Regressions

| Check | Output | Result |
|---|---|---|
| `curl localhost:8080/readyz` | `{"ok":true} HTTP 200` | pass |
| `curl localhost:8080/healthz` | `{"ok":true} HTTP 200` | pass |
| `docker exec cp_nginx nginx -t` | `syntax is ok` / `test is successful` | pass |
| `curl localhost:8233` | `temporal UI 200` | pass |
| `curl http://localhost:5173/` | `UI 5173 200` | pass |

`nginx -t` also prints `[warn] could not build optimal variables_hash, you should increase either variables_hash_max_size: 1024 or variables_hash_bucket_size: 64`. This comes from about 70 leftover `svc-*.conf` route files (each defines its own `$upstream_*` variable). It is older than this range and not a failure; worth a backlog note (stale route files from older dev runs, or raise `variables_hash_max_size`).

## Cleanup

- Both services deleted with `purgeData=true` (containers, route, volume gone); the mistyped service was deleted too.
- Project network removed: `docker network disconnect cp-proj-cmxz2sh6v0009mn3ny5c30rzv cp_nginx && docker network rm cp-proj-cmxz2sh6v0009mn3ny5c30rzv`.
- Local image `localhost:5001/cmxz2soo3000cmn3nxa40e4ul:master` removed.
- Left behind: project row `cmxz2sh6v0009mn3ny5c30rzv` (`vfy-p3t2r-1797966431`, no delete endpoint), the soft-deleted service rows, and the tag `cmxz2soo3000cmn3nxa40e4ul:master` in the registry volume (no registry delete enabled).
- `cp_nginx` was recreated and the Go worker restarted (both allowed); both are running. API, UI and other `cp_*` containers were not touched.
- `/tmp/verify-p3t2r/` (logs) is deleted after this report.

## Failures

None.
