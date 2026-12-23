# Plan 3 Task 5 final gate: Staff engineer review

Scope: `master..go-migration` (500 commits, 369 files), focus `control-plane-go/` and `cp-ui/`. Reviewed 2026-12-23 at local HEAD `440394c` (47 commits ahead of `origin/go-migration`).

## Commands run

| Command | Result |
|---|---|
| `go build ./... && go vet ./...` | OK |
| `golangci-lint run` | `0 issues.` |
| `go test -race -p 2 -count=1 -timeout 20m ./...` | cmd/api, cmd/migrate, cmd/worker, internal/{api,auth,config,db,gitsrc,logging,logs,metrics} `ok`; then no output until the 30-minute background limit killed it (the next package never reported). See OBS-1. |
| Remaining packages one at a time, `go test -race -count=1 -timeout 12m ./internal/<pkg>/` | secrets, tickets, testutil, store, worker/build, worker/outbox, workflows `ok` (2-6 s each); runtime `ok` 65.4 s; migrations has no tests. Every package passes. |
| `cd cp-ui && npm run lint` | 0 errors, 5 `react-hooks/exhaustive-deps` warnings (pre-existing) |
| `cd cp-ui && npm run build` | OK (`built in 790ms`, chunk-size warning only) |
| `cd cp-ui && npm audit --omit=dev` | **2 high** (react-router / react-router-dom 7.0.0 - 7.18.4: GHSA-2rq8-3rm6-2w8f, GHSA-qhgm-jj2j-75wj) |
| `gh run list --branch go-migration` | The last CI run was 2026-10-14 (success). None of the 47 local commits, which include all Plan 3 work, has run in CI. |

## Architecture vs the spec

- **Package boundaries.** Only `internal/runtime` (exec.go, logstream.go) shells out. The one exception is `cmd/worker/main.go:70` (`git --version` at startup, required by spec §14), which is acceptable. App SQL lives in `internal/store`. The other SQL users are `db`/`migrate`/`testutil` (schema and goose), `logs/clickhouse.go` (ClickHouse, not app SQL) and `cmd/migrate/encrypt.go`, whose hits are comments only.
- **Workflow determinism.** `deploy.go` and the `TeardownWorkflow` function use only `workflow.*` APIs, have no map iteration, goroutines or I/O, and use constant timeouts. The `time.Now`, `os.OpenRoot` and `context.Background` calls in `teardown.go` all sit inside activities. A replay test exists (`replay_test.go` with `testdata/deploy_history.json`).
- **Timeouts and retries.** These follow spec §4. Build: StartToClose 30 m, heartbeat 1 m, ScheduleToClose 90 m. ClaimDeploy: retried every 5 s for 30 m. Run: 10 m, 3 attempts, WaitForCancellation. Health: 11 m, 1 attempt. Commit: disconnected, 30 m. Teardown: unlimited retries, capped at 5 m. The build heartbeat does not catch a stall (STAFF-2).
- **Idempotency.** Claim treats an "already in the target status" row as a win. ClaimDeploy treats "already deploying" as a win. RetirePrevious, RemoveContainer, RevertRoute (decided from the DB), EnsureCredentials (CAS) and TeardownService are re-runnable. MarkFailed never overwrites `deployed`. MarkDeployed's metric is best effort, as documented.
- **Outbox starter.** The claim, start and mark steps run in one transaction. Each Start is bounded at 10 s. A transient error requeues the rest of the batch. Shutdown is not counted as an attempt. Permanent errors go to `dead`. Already-started counts as success. The ID reuse policies match D2.
- **Teardown.** Cancels and waits for open deploys, fails open rows, removes containers by name and by label, marks rows stopped, removes the route, purges the volume only on literal `true`, then scrubs. The order matches spec §4.
- **Nginx reconcile.** Runs at startup only, supervised and time-budgeted (STAFF-6).
- **Log pipeline.** Cursor per deployment, cursor TTL refreshed on every pass, `XRANGE (cursor`, one flusher. This is correct; see STAFF-7 for a volume limit.
- **Graceful shutdown.**
  - API: streams end first, `srv.Shutdown` drains with a timeout, then metrics stop.
  - Worker: the signal cancels the root context, the supervisor waits for its loops, then `w.Stop()`, client close, store closes (LIFO defers verified).
  - The default `WorkerStopTimeout` cancels in-flight activities. A cancelled build is retried, which is acceptable.

## Cross-task consistency

- One `internal/config` serves the API, the worker and migrate. Secrets are redacted in the startup log, and both binaries log `envKeyFingerprint`.
- Error style is consistent: `NewNonRetryableApplicationError` with a type string, and no causes that could carry user data.
- Log fields use `deploymentId`/`serviceId`/`eventId`/`step` throughout.
- Metrics cover workflow outcomes, build and deploy duration, outbox status and lag, and teardown failures by step. The Temporal SDK metrics are missing (STAFF-5).
- Naming is consistent: `cp-<deploymentId>`, `svc-<serviceId>`, `cp-proj-<projectId>`, `cp-vol-<serviceId>`.

## Test quality

The important behaviours have tests that would fail if the behaviour broke:
- **Deploy failure paths** (`deploy_test.go`, 30 tests): health failure removes the container; a SwitchRoute error reverts the route and then removes the container; a failed revert keeps the container; MarkFailed runs last; cancellation still runs cleanup; MarkDeployed survives cancel; ServiceBusy retries and then expires; the repo URL never appears in activity inputs.
- **Teardown** (18 tests): purge, keeping only the password row, refusing a live service, symlinked legacy directory, heartbeats while waiting, retry policy.
- **Refresh-token rotation:** at both the store and API level, including the grace window, reuse after grace, concurrency and atomicity.
- **SSE tickets:** single redeem under concurrency, uniform rejection, never logged, ownership-store error.
- **Encryption:** round trip, fresh nonce, tamper and wrong key, plus the 1,370-line `encrypt-env` test.
- **Ownership:** a foreign 404 for projects, services, env, deploy, delete, canvas, connections (both ends), deployments, logs and stream.

Gaps:
- No test pins the ClaimDeploy staleness window against the worst-case deploy duration (STAFF-3).
- The combined `-p 2` run did not finish (OBS-1).

## Findings

```
[STAFF-1] severity: high
where: cp-ui/package.json:18 ("react-router-dom": "^7.18.4"); .github/workflows/ci.yml:73
problem: CI on go-migration will fail, and the Task 5 hand-off ("CI is green on go-migration") cannot be claimed. The CI step `npm audit --omit=dev --audit-level=high` now finds 2 high advisories. Also, the 47 local commits (all of Plan 3: Dockerfiles, prod compose, infra move, Caddy) have never run in CI; the last run was 2026-10-14.
evidence: `npm audit --omit=dev` -> "react-router 7.0.0 - 7.18.4 Severity: high ... GHSA-2rq8-3rm6-2w8f, GHSA-qhgm-jj2j-75wj ... 2 high severity vulnerabilities". `git status -sb` -> "ahead 47". Same class as backlog SEC-6/SEC-9 (medium, "bump before cutover"), still open.
fix: Bump react-router-dom (and react-router) to the first patched 7.x and re-run lint, build and a quick browser check of the routes. Then, with the user's approval, push go-migration and confirm CI is green before the PR. Reading the advisories as SSR/RSC-only does not help: the CI gate fails anyway.
```

```
[STAFF-2] severity: medium
where: control-plane-go/internal/workflows/activities.go:199; control-plane-go/internal/workflows/deploy.go:25; control-plane-go/internal/worker/build/builder.go:207
problem: A stalled build is not detected for 30 to 90 minutes. keepAlive heartbeats every 20 s whatever the build is doing, so the 1 m HeartbeatTimeout only detects a dead worker, not a hung `docker buildx build`. The buildx step has no timeout of its own (git steps have 5 m, push has 10 m). A hang therefore lasts until StartToClose (30 m), is retried, and can keep the row `building` until ScheduleToClose (90 m). The user sees nothing, because build output is not written to the deployment log (STAFF-4).
evidence: The Task 3 smoke run hung 940 s in buildx (task-3.md:13). Backlog line 407 asks for exactly this check and has no owner or phase.
fix: Run buildx under its own context timeout (e.g. `BUILD_TIMEOUT` default 20 m), and either set MaximumAttempts 2 for BuildImage or lower ScheduleToClose to ~45 m. Better still, heartbeat on build progress: stream `--progress plain` lines, so HeartbeatTimeout fires when output stops for N minutes. Add a builder test with a FakeRunner that blocks, asserting a timeout error.
```

```
[STAFF-3] severity: medium
where: control-plane-go/internal/store/deployments.go:77 (deployingStaleAfter = "1 hour")
problem: The ClaimDeploy lock treats a `deploying` row as abandoned after 1 h of unchanged updatedAt. Nothing refreshes updatedAt during the deploy phase, and the deploy phase's own retry budget can exceed 1 h:
- short activities: up to 6 x 2 m plus backoff, about 17 m;
- RunContainer: 3 x 10 m, about 31 m;
- WaitHealthy: 11 m;
- SwitchRoute: about 17 m;
- MarkDeployed: up to 30 m.
A second deployment of the same service can then claim while the first is still running. For a managed DB the effect is worse: RetirePrevious lists only rows with a containerId, and the in-flight run has none until MarkDeployed, so its container is not stopped. Two database processes can then share `cp-vol-<serviceId>`, which is the corruption spec §4.5 exists to prevent.
evidence: Option values in deploy.go:14-85; the staleness SQL in deployments.go:121-123. Needs a degraded Docker or Postgres to trigger, but it is reachable.
fix: Either derive the window from the options (e.g. 2 h, with a test asserting it exceeds the sum of the deploy-phase ScheduleToClose bounds), or touch updatedAt from the workflow (a cheap Touch activity) or from heartbeating activities. In RetirePrevious for managed services, also remove containers by the `cp.serviceId` label other than this deployment's own.
```

```
[STAFF-4] severity: low
where: control-plane-go/internal/worker/build/builder.go:207
problem: Build output (clone, buildx, push) never reaches the deployment's Redis log stream. A failed build shows `failed` in the UI with no reason; the scrubbed error exists only in the Temporal UI and worker logs. CLAUDE.md's pipeline description reads as though build logs stream.
evidence: No caller writes a `build` source entry (grep for logs Write in worker/build: none). buildx runs without `--progress plain`.
fix: Pipe scrubbed buildx output (`--progress plain`) to `logs.Redis.Write` with source `build`. This also gives STAFF-2 its progress heartbeat. Keep the repo-URL scrub.
```

```
[STAFF-5] severity: low
where: control-plane-go/cmd/worker/main.go:120 (client.Dial has no MetricsHandler)
problem: Spec §8 says the Temporal SDK metrics are "added in Plan 3 with the production compose". They are not wired; the backlog line (Plan 3 Task 3) has no owner or phase.
evidence: grep MetricsHandler -> no hits.
fix: Add the tally/prometheus handler on the worker registry, or record a decision that moves it to a named roadmap phase.
```

```
[STAFF-6] severity: low
where: control-plane-go/cmd/worker/main.go:198
problem: The nginx project-network reconcile runs once, at startup. If cp_nginx is recreated under a running worker, every app answers 502 until the worker restarts (the backlog's STAFF-R2-2 says "before real prod use"; it has no owner). The prod compose's `depends_on` plus a runbook line mitigates this; it does not fix it.
fix: Run the reconcile periodically (e.g. every 60 s) inside the existing supervisor loop, or after a docker events `container start` for the nginx container.
```

```
[STAFF-7] severity: low
where: control-plane-go/internal/logs/redis.go:18 (streamMaxLen = 10000, approximate trim); control-plane-go/cmd/worker/main.go:33 (flushInterval = 5 m)
problem: A deployment that logs more than about 10,000 lines between flushes loses the oldest lines to XADD trimming before they reach ClickHouse, and nothing records it. The cursor logic is correct (`XRANGE (cursor` resumes at what is left); the loss is silent.
fix: Flush every 30-60 s, or count a gap (the first ID read is greater than the successor of the cursor) as a metric or log line. Also consider pipelining XADD+PEXPIRE+PUBLISH (3 round trips per line today).
```

```
[STAFF-8] severity: low
where: SAAS_ROADMAP.md (untracked); tag node-final (local only)
problem: Two spec §1 criteria rest on state outside the branch. The roadmap file that records "Phase 2: Done (Go migration), except the per-user service limit (moved to Phase 5.3)" is untracked, so the PR will not carry it. The `node-final` tag exists locally but not on origin (`git ls-remote --tags origin node-final` is empty). decisions.md also defers items to "roadmap Phase 2 hardening" (per-email login limiter, decisions.md:462; SEC-4 tenant to host-port isolation, :377) while the roadmap marks Phase 2 done.
fix: With the user's approval, commit SAAS_ROADMAP.md (or move its Phase 2 status into a tracked doc) and push the tag. Re-home the "Phase 2 hardening" deferrals to a phase that is still open.
```

```
[OBS-1] severity: low (test infrastructure)
where: local run of `go test -race -p 2 -count=1 ./...`
problem: The combined run stalled for at least 18 minutes after internal/metrics (no further package reported, and the -timeout 20m panic never printed before the 30 m background limit killed it). Every remaining package passed in about 90 s when run alone. This is most likely testcontainers and Docker contention with the live dev stack (the API and worker are running locally). CI's earlier runs took about 3 minutes.
fix: Confirm on CI after the push (STAFF-1). If it reproduces, run with `-v` to find the stuck test, and give integration tests a per-test context deadline.
```

## Spec §1 done criteria

| Criterion | Status | Evidence |
|---|---|---|
| Only the Go API and Go worker run | **Met** | `pgrep`: `go run ./cmd/api`, `go run ./cmd/worker`; no Node api/worker process. `docker ps`: cp_nginx, cp_postgres, cp_clickhouse, cp_registry, cp_redis, cp_temporal only. |
| RabbitMQ and MinIO are gone | **Met** | No `rabbitmq`/`minio` in `control-plane-go/docker-compose*.yml`; no `amqp` in Go code; no such containers running. (The orphaned `control-plane_minio_data` volume is a pending user decision, Plan 3 Task 2 backlog.) |
| Node code stays in `control-plane/`, frozen, tagged `node-final`; Go in `control-plane-go/` | **Met locally** | `control-plane/FROZEN.md` present; `git tag -l node-final` exists; it is not on origin (push needs the user, STAFF-8). |
| Roadmap Phase 2 ("Security & Multi-Tenancy") done | **Met with caveats** | SAAS_ROADMAP.md:172 "Done (Go migration), except the per-user service limit (moved to Phase 5.3)"; 2.1 container-name prefix replaced by per-project networks (justified in the file). The file is untracked, and two deferrals still point at "Phase 2 hardening" (STAFF-8). |

## Open backlog review

Medium or higher with no owner or roadmap phase:
- Build-stall bound (backlog:407): no owner. This is STAFF-2.
- SEC-6/SEC-9 npm audit high (Plan 2 Task 15/16, "before cutover"): still open and now blocks CI. This is STAFF-1.
- Temporal `auto-setup` 1.29 end of line; move to `temporalio/server` plus the admin-tools schema job (Plan 3 Task 3, medium): no phase.
- Tenant HTTPS through Caddy on-demand TLS with an `ask` endpoint (Plan 3 Task 3, medium): no phase (Phase 1 production by implication; state it).
- IPv6 on the edge network before AAAA records (medium): gated on an event, no phase.
- Registry image swap: run by digest or add registry auth (Plan 3 Task 2 SEC-2, medium): "before multi-host", so Phase 6 by implication; state it.
- (Postgres credential rotation, medium, has roadmap Phase 1: fine.)

Stale items that are actually fixed:
- STAFF-R2-7 (backlog:407): CLAUDE.md now documents `LEGACY_VOLUME_ROOT=off` and the moved `NGINX_ROUTES_DIR` (.claude/CLAUDE.md:147-148).
- Plan 3 Task 1 STAFF-3 (buildx config volume): done, `worker_docker_config:/root/.docker` (docker-compose.prod.yml:188).
- Plan 3 Task 1 STAFF-4 (LEGACY_VOLUME_ROOT in container): done, `LEGACY_VOLUME_ROOT: "off"` (prod compose :181).
- Plan 3 Task 1 hardening (read_only, cap_drop, no-new-privileges): done (prod compose :124-126, :155-157, :209-211, :245).
- Plan 2 Task 14 SEC-3 (nginx `$proxy_add_x_forwarded_for` toward the API): obsolete, because Caddy now fronts the API and overwrites XFF (Caddyfile:49). The tenant route template still appends XFF, which is fine for tenants.
- Plan 3 Task 3 "API publishes plain HTTP on 0.0.0.0:8080": already struck through (resolved).
- The 2026-10-07 P1 T1 items marked "promoted"/"done" can be archived.

## Verdict

The engineering is sound. The boundaries hold, the workflows are deterministic and replay-tested, the failure and cleanup paths match spec §4 and are proven by tests, the security behaviours are covered, and build, vet, lint, every Go package and the UI build pass locally.

One item blocks the gate. STAFF-1: CI on go-migration will be red (npm audit high), and the Plan 3 commits have never run in CI, so the Task 5 hand-off cannot say "CI is green". STAFF-2 and STAFF-3 (medium) need a fix or an explicit CTO deferral with an owner.

RESULT: CHANGES REQUESTED (1 high, 2 medium, 5 low + 1 observation)

**NO-GO** from an engineering standpoint until STAFF-1 is fixed and CI is green on the pushed branch. It becomes **GO** once that is done and STAFF-2/STAFF-3 are either fixed or deferred by the CTO with an owner.
