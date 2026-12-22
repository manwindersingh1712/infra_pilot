# Plan 3 Task 2, fix round 1: Staff re-review

Range `6636fab..f0c39d3` (9 commits). Reviewer: Staff. Read-only. The live stack was only inspected (`docker inspect`, `docker network ls`, `docker logs`, the worker log). The only Docker writes were a throwaway `cp-review-r2-ctr` busybox container and a `cp-review-r2-net` network, used to capture real CLI error text and removed straight afterwards.

## Verification run

- `go build ./... && go vet ./...` OK. `golangci-lint run ./...`: `0 issues.`
- `go test -count=1 -run 'TestReconcileNginxNetworks|TestResolveRoutesDir|TestCompose|TestSupervisor|TestResumeLoop' -v ./cmd/worker`: all PASS (not skipped).
- `go test -run 'TestAttachNginx|TestRejectsUnsafe|TestEnsureNetwork' ./internal/runtime`: PASS.
- `go test -run TestListRunningProjectIDs -v ./internal/store`: PASS against a real Postgres (testcontainers).
- Live worker log (`~/cp-logs/go-worker.log`, 00:38:02): `NGINX_ROUTES_DIR resolved ... level=INFO` (no WARN now), four `network does not exist, skipped` INFO lines, then `reconciled nginx project networks attached=3 skipped=4 failed=0 projects=7`. `docker inspect cp_nginx` now shows four `cp-proj-*` networks plus `cp_net` (it showed one in round 1). nginx port binding is `127.0.0.1:80`, both mounts are `rw=false`, and `cp_registry` mounts the named volume `control-plane_registry_data`.

## What I checked and found correct

- **`store.ListRunningProjectIDs`** (`internal/store/deployments.go:250`). The quoted Prisma names (`"Deployment"`, `"Service"`, `"projectId"`, `"serviceId"`, `"containerId"`, `"stoppedAt"`, `"deletedAt"`) match migrations 00001 to 00003. `Service.deletedAt` is the only soft-delete column; `Project` has none, so filtering on the service is the complete check. The predicate is the same as `ListRunningDeployments`, the list resume uses, plus the soft-delete filter. That is the right notion of "live": it is exactly the set of deployments the system believes own a serving container. `DISTINCT` plus `ORDER BY` give a stable, deduplicated list. Excluding soft-deleted services is correct, because their teardown is queued and they have no route to serve. The SQL stays in `store`.
- **`Docker.AttachNginx`** (`internal/runtime/docker.go:344`). I checked the error classification against the real docker 29.8.2 CLI:
  - `Error response from daemon: network cp-review-r2-missing not found` matches `errContains(err, "network "+name+" not found")`, which is case-insensitive.
  - `Error response from daemon: endpoint with name cp-review-r2-ctr already exists in network cp-review-r2-net` matches `"already exists"`, the same check `EnsureNetwork` already relies on.
  - `exec.go:39` puts the stderr tail into `err.Error()`, so both substrings reach the classifier.
  - A missing nginx container returns `No such container: ...`, which falls through to a plain error and is logged as WARN. That is correct.
  - `checkName` runs before any call, and the unsafe-argument table covers it. The method never creates a network. Only `runtime` shells out.
- **`reconcileNginxNetworks`** (`cmd/worker/startup.go:200`):
  - Network names come only from `workflows.NetworkName`, so the code never touches `cp_net` or the stray `t23-mongo-net-*`. A label sweep would have picked those up, so building the list from the DB is the better design.
  - Each attach gets 15 s and the whole pass gets 2 min, both derived from the worker ctx. Shutdown cancels the in-flight `exec.CommandContext` and the loop breaks.
  - It runs under the supervisor and then blocks on `<-ctx.Done()`, the same pattern as resume, so it never triggers "exited unexpectedly" and never delays "worker up" or the outbox starter.
  - Nothing is fatal. A failed `ListRunningProjectIDs` logs a WARN and the worker continues.
  - Races with a concurrent deploy are safe: deploy's `EnsureNetwork` and the reconcile's connect each treat "already exists" as success. Nothing in the codebase ever runs `docker network rm`, so there is no attach-vs-teardown race.
- **Tests prove the behaviour.**
  - `TestReconcileNginxNetworks` covers success, a generic failure, `ErrNoSuchNetwork` (asserts `skipped=1` and no attach-failed WARN for it), a hung call bounded by the per-call timeout, the overall budget stopping the loop (the next project is never attempted), and the empty list making no docker call.
  - `TestAttachNginxConnectsOnly` covers already-connected, missing network (one command, no create) and no nginx configured.
  - `TestListRunningProjectIDs` covers dedup, queued, stopped and soft-deleted rows against a real DB.
  - Removing the soft-delete, `stoppedAt` or `ErrNoSuchNetwork` branches each fails a test.
- **`resolveRoutesDir`.** The WARN fires only when the relative path resolves to a missing directory. An existing directory logs INFO with the resolved path. The test uses `t.Chdir(t.TempDir())` and checks both branches plus the absolute-path case. This is the fix I suggested for STAFF-3.
- **Compose.**
  - Every published port is `"127.0.0.1:..."`. The new guard (`TestComposePublishedPortsAreLoopbackOnly`) fails on any other form, including unquoted or long-form entries, by design. It also fails when it finds fewer than 5 ports, and it now uses `t.Fatalf` on a missing file (STAFF-7 fixed).
  - nginx `conf.d:ro` is safe. The worker writes routes on the host, and nginx only reads them. The only side effect is the harmless entrypoint line `10-listen-on-ipv6-by-default.sh: info: can not modify /etc/nginx/conf.d/default.conf (read-only file system?)`, and `default.conf` is repo-owned anyway.
  - The registry named volume closes STAFF-4, and the ClickHouse comment closes STAFF-6.
  - `.gitignore`: `.env.*` with `!.env.production.example` matches Task 3's example file name, and ignoring the whole `routes/` directory also covers the `.svc-*.tmp` files.

## Findings

```
[STAFF-R2-1] severity: medium   owner: Task 3 (add to the Task 3 brief / decisions ruling), not this round
where: control-plane-go/docker-compose.yml:28-29; docs/superpowers/plans/2026-10-07-go-plan3-cutover.md:196-250 (Engineer Q1)
problem: the base compose now publishes nginx only on 127.0.0.1:80. Task 3's prod overlay as
  written has no nginx block, so a production deploy would serve no tenant traffic. The obvious
  overlay fix is also a trap: compose MERGES `ports` lists, so adding `ports: ["80:80"]` gives
  both 127.0.0.1:80 and 0.0.0.0:80, which conflict. `!reset []` alone leaves no port at all.
  For dev, loopback-only is correct (*.localhost resolves to loopback, SEC-1 wanted it).
evidence: `docker inspect cp_nginx` PortBindings = {"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"80"}]};
  the 2026-12-23 decisions ruling lists `ports: !reset` for postgres/redis/clickhouse/registry/temporal
  but says nothing about publishing nginx.
fix: accept for dev. Add to the Task 3 ruling: the prod overlay must use
  `nginx: ports: !override ["80:80"]` (and 443 once TLS lands), not a plain list. Docker Compose
  here is v5.5.1, so `!override` is supported. Task 3's smoke must curl an app through the
  published port.

[STAFF-R2-2] severity: medium   owner: Task 3 (depends_on + runbook) and backlog (periodic reconcile, before real prod use)
where: control-plane-go/cmd/worker/main.go:194-202 (Engineer Q2)
problem: the reconcile runs once, from a snapshot taken at worker start. Two cases still 502 every app:
  (a) nginx is recreated while the worker keeps running (`compose up -d` after an nginx config
      change or image bump); it stays broken until the next worker restart or per-project deploy;
  (b) in Task 3's prod overlay the worker has no `depends_on: nginx`, so one `up -d` that
      recreates both can run the reconcile before cp_nginx exists. Every attach then fails with
      "No such container" (logged as N WARNs) and nothing retries.
  (a) is a runbook-level dev annoyance. (b) is a real prod first-boot hole.
evidence: reconcileNginxNetworks is called once and then blocks on <-ctx.Done(); the prod overlay
  (plan3-cutover.md:238-250) has depends_on: [postgres, redis, clickhouse, temporal] only.
fix: no timer needed in this round. Task 3: add `nginx` to the worker's depends_on in the prod
  overlay, and add the runbook line "after recreating cp_nginx, restart the worker". Backlog
  (Plan 3 hardening, before prod): run the same function on a timer (e.g. every(ctx, 2*time.Minute, ...)
  with a fresh ListRunningProjectIDs each pass; it is already idempotent). Log the summary at
  DEBUG when nothing changed so it does not spam INFO, or have AttachNginx report
  already-connected separately so "attached" means newly attached.

[STAFF-R2-3] severity: low   owner: backlog (Plan 3 reconciler); no manual cleanup now
where: dev DB, 4 Node-era Deployment rows (Engineer Q3); internal/store/deployments.go:239,250
problem: four rows are `deployed` with a containerId and no stoppedAt, but their project networks
  (and containers) are gone. They are harmless to the reconcile (INFO skip), but the same stale
  rows are retried by log-stream resume at every start, count as "live" for ListLiveDeployments /
  RetirePrevious, and can be chosen by RevertRoute (backlog line 154 already notes the
  "container alive" gap).
evidence: worker log 00:38:02, four "network does not exist, skipped" lines for cp-proj-cmo1u9u8x...,
  cmo5s54ys..., cmp4hnuet..., cmpcpt21q...
fix: backlog it under "Plan 3 (reconciler)": mark `deployed` rows whose container does not exist as
  stopped (MarkStopped), which fixes this and the RevertRoute gap in one place. Do not hand-edit the
  dev DB without the user's OK; it is real dev data and the rows are inert.

[STAFF-R2-4] severity: low   owner: backlog (nit)
where: control-plane-go/cmd/worker/startup.go:209-212, 219
problem: (a) a normal shutdown during the reconcile logs a WARN ("stopped early ... context canceled")
  plus an attach-failed WARN for the in-flight call, so a routine Ctrl-C looks like a fault.
  (b) "already connected" counts as `attached`, so attached=3 cannot tell a real repair from a no-op.
  (c) the store test cannot tell whether the `status = 'deployed'` predicate matters: the queued
  row is also excluded by `containerId IS NOT NULL`. A `failed` row with a containerId (the
  backlog line 64 case) would show it.
evidence: code reading; TestListRunningProjectIDs seeds only rows without a container for the
  non-deployed case.
fix: skip the WARN when the parent ctx (not the budget) is done; optionally return a
  distinct "already connected" result; add a failed-with-containerId row to the store test.
```

## Engineer open questions: rulings

| Q | Ruling | Finding |
|---|--------|---------|
| 1 nginx loopback in base compose | Acceptable for dev. Task 3 must use `ports: !override ["80:80"]`, not a merged list or `!reset` alone | STAFF-R2-1 (medium, Task 3) |
| 2 reconcile only at startup | Backlog the timer. Task 3 adds `depends_on: nginx` to the worker plus a runbook line | STAFF-R2-2 (medium, Task 3 + backlog) |
| 3 four stale Node-era `deployed` rows | Backlog to the Plan 3 reconciler (mark them stopped). No manual DB edit | STAFF-R2-3 (low) |

Round-1 status: STAFF-1 fixed (startup reconcile, verified live), STAFF-3 code part fixed (CLAUDE.md:207 remains Task 4), STAFF-4 fixed, STAFF-6 fixed, STAFF-7 fixed. STAFF-2/5/8/9 were not in this range's scope.

The fix round is correct and well tested. Nothing in the diff needs to change. The two mediums belong to Task 3's brief and the backlog.

RESULT: APPROVE (0 critical, 0 high, 2 medium carried to Task 3/backlog, 2 low backlog)
