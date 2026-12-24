# Plan 3 Task 2: Staff review

Range `733124e..6636fab` (`bc4894e`, `12d5347`, `6636fab`). Reviewer: Staff. Read-only; the live stack was not touched (only `docker inspect` / `docker network inspect` / `docker compose config`).

## What I checked and found correct

- **Compose edit matches Step 3 exactly.** Diff is `name: control-plane` added, `rabbitmq:` and `minio:` services and `minio_data:` removed; nothing else changed (the `nginx`, `registry`, `temporal` blocks are byte-identical, `infra/nginx/*.conf` are 100% renames).
- `docker compose -f control-plane-go/docker-compose.yml config` is valid. Services: `postgres registry nginx redis clickhouse temporal`. Bind sources resolve to `/Users/.../control-plane-go/infra/nginx/nginx.conf` and `.../conf.d`. Volumes resolve to `control-plane_cp_pgdata`, `control-plane_redis_data`, `control-plane_clickhouse_data`, `control-plane_temporal_data` (same names as before, because the old project name came from the `control-plane` directory). `cp_net` keeps its explicit name.
- `.gitignore`: `git check-ignore -v` on a moved route file matches `control-plane-go/.gitignore:3`; `git status --ignored` shows `infra/nginx/conf.d/routes/` as ignored. The 17 route files moved with `mv`.
- `control-plane-go/.env`: none of the seven keys from Step 4 remain (checked key names only, values not printed).
- `cmd/worker/startup_test.go`: `../../docker-compose.yml` from `cmd/worker` is `control-plane-go/docker-compose.yml`. The test runs and PASSES (not skipped): `go test -run 'TestComposeTemporalIsLoopbackOnly|TestResolveRoutesDir' -v ./cmd/worker`.
- No other Go test or script reads the old location. The only `../../../control-plane/` readers are `internal/db/migrate_test.go:13` and `migrate_integration_test.go:27` (Prisma migrations, which did not move). `scripts/smoke-worker.sh` uses its own throwaway compose; `scripts/e2e-temporal.sh` and `.github/workflows/ci.yml` do not reference the compose file or `control-plane/` (CI has no Node job, matching spec D4).
- `FROZEN.md` text matches Step 5 verbatim. `node-final` is an annotated local tag on `733124e`; `git show node-final:control-plane/docker-compose.yml` works and still has `rabbitmq`/`minio`.
- `go build ./... && go vet ./...` OK; `golangci-lint run ./...` 0 issues.
- Running worker log: `routesDir=/Users/manwindersingh/Desktop/infra-pilot/control-plane-go/infra/nginx/conf.d/routes` (correct dir).

## Findings

```
[STAFF-1] severity: medium   owner: backlog (must land before any prod use; Task 3 smoke will hit it)
where: control-plane-go/internal/runtime/docker.go:315-333, cmd/worker/main.go:187 (Engineer Q4)
problem: nginx is attached to a project network only inside EnsureNetwork, which runs during a deploy.
  Any recreate of cp_nginx (Task 2's down/up, a compose image bump, Task 3's prod `up -d`) leaves it
  on cp_net only, so every running app 502s until its project gets a new deploy. The worker has no
  startup reconcile: the only startup loop is the log-stream Resume.
evidence: right now `docker inspect cp_nginx` shows networks `cp-proj-cmxz218za0002nh3nupvgron8 cp_net`;
  the other three cp-proj-* networks exist but nginx is not on them. (No app containers are running at
  the moment, so there is no live outage, and Step 6.2 "existing apps still answer" could not have
  exercised an app on those networks.)
fix: in the worker, after startup (next to the resume loop), for every running deployment (the same
  list resumeList uses) call Docker.EnsureNetwork(projectNetwork) — it is already idempotent
  ("already exists" ignored). Optionally also on a timer, which covers an nginx recreate while the
  worker keeps running. Add a test with a fake runner. Until then, add one line to the reboot/teardown
  runbook and Task 3: "after recreating cp_nginx, run
  `for n in $(docker network ls -q --filter label=cp.managed=true); do docker network connect $n cp_nginx; done`".

[STAFF-2] severity: high   owner: Task 3 (not a defect of this commit, a consequence of `name: control-plane`)
where: control-plane-go/docker-compose.yml:1 + fixed container_name on every service; plan3 Task 3 Step 2
problem: Task 3's prod compose layers on this base file. Same project name and fixed container names
  mean `docker compose -f docker-compose.yml -f docker-compose.prod.yml ... up -d --build` in Step 2 runs
  against the LIVE dev stack: it recreates cp_postgres/cp_temporal/cp_nginx etc. with prod settings,
  points Temporal at the dev Postgres (creating temporal DBs in it), detaches temporal_data (dev
  workflow history), starts a containerised worker against the dev DB alongside the host-run worker,
  and publishes 8080 which the host Go API already holds. `-p other` does not help: the container
  names collide. This breaks the "never touch the real dev stack" rule and also triggers STAFF-1.
fix: Task 3 must smoke-test in isolation: either give the prod override its own `name:`/container
  names (prod file sets `container_name` per service) and different host ports, or run the smoke in a
  throwaway copy with a different project name and the container_name lines stripped (as
  smoke-worker.sh does), or get the user's explicit approval to stop the dev stack first.

[STAFF-3] severity: low   owner: Task 4 (docs) + backlog (code)
where: control-plane-go/cmd/worker/startup.go:193-203; .claude/CLAUDE.md:207 (Engineer Q1)
problem: the WARN is noisy now that the plan relies on the relative default, but it is not wrong:
  the relative default resolves against the CWD, and Nginx.upsertRoute does os.MkdirAll
  (internal/runtime/nginx.go:86). A worker started from any other directory silently creates a new
  routes dir, writes routes nginx never reads, reloads successfully, and marks the deploy deployed.
  CLAUDE.md:207 still says "set an absolute path, e.g. <repo>/control-plane/infra/..." (old path), and
  Step 4 removed the absolute value from .env, so docs and env now disagree.
fix: keep the guard but make it precise: if the path is relative and the resolved dir does not exist,
  log WARN (or refuse to start); if it exists, log INFO with the resolved path. Update the existing
  test. Alternatively set NGINX_ROUTES_DIR to the absolute control-plane-go path in .env again. Task 4
  must fix CLAUDE.md:207 either way.

[STAFF-4] severity: low   owner: backlog (Task 3 may add it to the prod compose)
where: control-plane-go/docker-compose.yml:15-21 (Engineer Q2)
problem: registry:2 stores into its anonymous VOLUME /var/lib/registry; every recreate gets a new
  empty anonymous volume and orphans the old one. Impact today is small: BuildAndPush uses
  `buildx --load` then `docker push` (internal/worker/build/builder.go:207,213), so images also live
  in the local Docker store, and every deploy rebuilds (deploy.go:171, job.Image is nil for API
  deploys). It matters if local images are pruned, for a multi-host data plane, and for any future
  rollback/redeploy-without-build feature. Orphaned anonymous volumes also leak disk on a tight Mac.
fix: add `registry_data:/var/lib/registry` named volume (and to `volumes:`). Pair with the registry GC
  item already in backlog.md ("Plan 3 (reconciler)").

[STAFF-5] severity: low   owner: this task (fix-up commit)
where: docs/superpowers/START-HERE.md:32, the "Live processes" and "DISK / DOCKER INCIDENT" bullets (Engineer Q5)
problem: line 32 says "see control-plane/FROZEN.md once Plan 3 adds it" (it exists now). The commit
  edited the Live-processes reboot command but left "Node API ... `cd control-plane && nohup npm run
  dev:api`" and the incident bullet's "then restart the Node API". Following that after a reboot
  starts the frozen Node API, which needs AMQP (now gone) and port 8080 (the Go API's). The newer
  "PLAN 2 CUTOVER DONE" bullet has the correct commands, so the tracker contradicts itself.
fix: drop "once Plan 3 adds it"; mark the Live-processes bullet as superseded (or replace it with a
  pointer to the Plan 2 cutover bullet); in the incident bullet say "restart the Go API and worker".

[STAFF-6] severity: low   owner: this task (fix-up) or Task 3 if it touches the base file
where: control-plane-go/docker-compose.yml:48 (Engineer Q3)
problem: `"9009:9000"   # Native protocol (mapped to avoid conflict with MinIO)` — MinIO is gone.
fix: reword to "mapped to 9009 to keep host port 9000 free" (keep the mapping; CLAUDE.md documents 9009).

[STAFF-7] severity: low   owner: this task (fix-up)
where: control-plane-go/cmd/worker/startup_test.go:147-150
problem: the compose file is now in the same module and always present, but a missing file still
  t.Skipf's. A future move/rename would turn the loopback guard into a silent skip, which is exactly
  the failure mode this path fix repaired.
fix: t.Fatalf("read compose file: %v", err).

[STAFF-8] severity: low   owner: Task 4
where: .claude/CLAUDE.md:41,207; docs/superpowers/release-note-plan1.md:33; docs/superpowers/agents/engineer.md:12; README.md:89-127; docs/logging-service.md:279-331
problem: these still say `cd control-plane && docker compose up -d`, `control-plane/infra/...`, or
  "Plan 1 Task 26 edits control-plane/docker-compose.yml". Task 4's verification grep
  (`RabbitMQ|rabbitmq|MinIO|Socket.io|Fastify|Prisma ORM|npm run (dev:api|...)`) would not catch the
  path references. Also root `.gitignore:8` (`infra/nginx/conf.d/routes/*.conf`) is anchored at the
  repo root and has matched nothing since before this task; harmless but dead. Historical review/plan
  files and api-cutover.md's Node rollback line are records and should stay.
fix: extend Task 4's grep with `control-plane/docker-compose|control-plane/infra|cd control-plane &&`
  and fix the hits listed above; drop the dead root .gitignore line.

[STAFF-9] severity: low   owner: user / orchestrator
where: control-plane/FROZEN.md:6-8
problem: `node-final` is local only (`git ls-remote --tags origin node-final` is empty). FROZEN.md's
  instruction only works on this clone until the tag is pushed (Step 1 says ask the user).
fix: ask the user to approve `git push origin node-final`; no text change needed.
```

## Engineer open questions: summary

| Q | Finding | Severity | Owner |
|---|---------|----------|-------|
| 1 relative NGINX_ROUTES_DIR WARN | STAFF-3 | low | Task 4 docs + backlog code |
| 2 registry has no volume | STAFF-4 | low | backlog (or Task 3) |
| 3 stale MinIO comment | STAFF-6 | low | this task fix-up |
| 4 nginx loses cp-proj-* networks on recreate | STAFF-1 | medium | backlog, before prod; runbook line now |
| 5 START-HERE stale lines | STAFF-5 | low | this task fix-up |

Nothing in this commit range is wrong against the task text; STAFF-2 is the important carry-forward
and must be resolved in Task 3's plan before its Engineer starts.

RESULT: APPROVE (0 critical, 0 high in this task's diff; 1 high carried to Task 3, 1 medium backlog, 7 low)
