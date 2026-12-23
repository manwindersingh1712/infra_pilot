# Plan 3 Task 4 (update the docs): Staff review

Commit `23e52c5` (`.claude/CLAUDE.md`, `README.md`, `docs/logging-service.md`, `docs/superpowers/agents/engineer.md`) plus the untracked `SAAS_ROADMAP.md` (diffed against the scratchpad `SAAS_ROADMAP.orig.md`).

## What I checked

- `go build ./... && go vet ./...`: clean. `golangci-lint run`: `0 issues.`
- `go test -short -p 2 ./...`: **two packages FAIL** (see STAFF-2).
- Extended stale-reference grep (STAFF-8 backlog regex): three hits, all acceptable: `.claude/CLAUDE.md:19` (Prisma warning about the frozen Node tree), `.claude/CLAUDE.md:113` ("There is no S3/MinIO tier any more"), `docs/superpowers/agents/engineer.md:12` (historical Plan 1 Task 26 note that says the files moved). No `cd control-plane &&`, no `control-plane/infra`, no RabbitMQ/Fastify/Socket.io.
- Verified against code, all correct: workflow IDs `deploy-<id>` / `teardown-<serviceId>`, task queue `deployments` (`internal/workflows/names.go`, `teardown.go:26`); network/alias/container/volume names; outbox `MaxAttempts = 10` and permanent errors to dead (`internal/worker/outbox/publisher.go:23,99`); limits, `--cap-drop ALL`, `no-new-privileges`, loopback-only `-p` (`internal/runtime/docker.go:115,255-265`); route file `svc-<id>.conf`, rollback on failed reload, resolver `127.0.0.11` (`internal/runtime/nginx.go`); Redis stream TTL 10 min (`internal/logs/redis.go:20`), ClickHouse `TTL ... + INTERVAL 30 DAY` (`clickhouse.go:27`), flush every 5 min (`cmd/worker/main.go:33`), log-stream resume and nginx network reconcile at worker start; every env var name, default, range and required-ness in `internal/config/config.go` (incl. `LEGACY_VOLUME_ROOT=off`, `EXPOSE_MANAGED_PORTS` refused in production, `*` refused in `CORS_ORIGINS`, JWT placeholder/32-byte rule, `CORS_ORIGINS` required by `RequireAPI` only); access 15 min / refresh 30 days / grace 10 s; deployments `LIMIT 50`; env value 32 KiB; all 22 routes + `/healthz` `/readyz` listed in CLAUDE.md exist in `internal/api/server.go:110-155` and none is missing; dev-only `/dev/login` and loopback bind (`cmd/api/main.go:54,176`); both compose files' ports; prod section vs `docker-compose.prod.yml` (Caddy 80/443/443udp, `!reset` ports, `127.0.0.1:5001` registry, `127.0.0.1:8233` UI, one-shot `migrate`, `TRUSTED_PROXIES` = Caddy's fixed `.2/32`, `LEGACY_VOLUME_ROOT: "off"`, `nginx_routes` volume); `go.mod` `go 1.27.5` (README "Go 1.27+" is the right deviation from the plan's 1.24+), Vite `^7.2.4` (Node 20.19+/22.12+ right); referenced files exist (runbooks, `FROZEN.md`, tag `node-final`, `.env.production.example`, scripts).
- Kept from the old CLAUDE.md: TRUSTED_PROXIES guidance (rewritten for Caddy), "open the UI as localhost", the never-commit list (now also naming `SAAS_ROADMAP.md`), the Prisma-wipe warning, `ENV_ENCRYPTION_KEY` backup note. Nothing still true was lost that matters (the old nginx `proxy_set_header X-Forwarded-For` rule no longer applies: Caddy is the proxy and sets XFF itself).

## Findings

```
[STAFF-1] severity: medium
where: .claude/CLAUDE.md:95
problem: The failure path is described wrongly. "On failure the deployment is marked failed, the route is reverted if it was switched, and the new container is removed." The code does the opposite for a switched route: once the route switched (or MarkDeployed may have committed) the container is KEPT and the route is NOT reverted; the revert only runs when the switch was attempted but its outcome is unknown, and the container is removed only if that revert succeeded. A failure after MarkDeployed (retire / log stream) keeps the deployment `deployed` and only fails the workflow run. An agent reading this would "fix" correct behaviour.
evidence: internal/workflows/deploy.go:117-121 `if st.deployed { // The deployment is live. Keep it, fail the run ...`; :131-134 `case st.routeSwitched || st.committing: // The new container is serving ... keep it ... markFailed()`; :135-147 `case st.routeAttempted: ... RevertRoute ... else if ... RemoveContainer`; :148-152 `default: markFailed(); RemoveContainer`.
fix: "On failure before the route switch the deployment is marked failed and the new container removed. If the switch was attempted but its result is unknown, the route is reverted first and the container removed only if the revert succeeded. If the route already switched, the container is kept (marked failed; the reconciler cleans up). A failure after MarkDeployed keeps the deployment live and only fails the workflow run."
```

```
[STAFF-2] severity: medium
where: .claude/CLAUDE.md:58, README.md:139 (documented command); root cause internal/api/services_test.go:701, cmd/migrate/encrypt_test.go:979
problem: The documented `go test -short ./...  # unit tests only` fails: two tests dereference the package-level testcontainers `pool`, which is nil under -short, and panic instead of skipping. The doc is right about intent, but the advertised command is red, and the role brief requires integration tests to skip cleanly under -short. Pre-existing (not introduced by this commit), but it surfaces here because the docs now point every new contributor at it.
evidence:
  --- FAIL: TestDeployRacingADeleteIs404 ... nil pointer dereference
      internal/api/services_test.go:701  `cfg := pool.Config().Copy()`  (deleteAfterOwnershipCheck)
  --- FAIL: TestRunEncryptEnvConnectErrorsAreRedacted ... nil pointer dereference
      cmd/migrate/encrypt_test.go:979  `cc := pool.Config().ConnConfig`
  FAIL infrapilot/internal/api; FAIL infrapilot/cmd/migrate (all other packages ok).
fix: Code fix (separate small commit before the Task 5 final gate, or backlog with an owner): start both tests with the same short-skip the other integration tests use (e.g. `if testing.Short() { t.Skip("needs Postgres") }` or the testutil helper) before touching `pool`. Then `go test -short ./...` is green and the doc line stands as written.
```

```
[STAFF-3] severity: low
where: .claude/CLAUDE.md:94, :108
problem: Two details of the activity list do not match the code. (a) Build is `docker buildx build --builder cp-builder --load` followed by a separate `docker push`, not `--push`. (b) Order after MarkDeployed is retire previous (apps) then start the log stream, not stream then retire; for managed DBs RetirePrevious runs BEFORE RunContainer (two DB processes must never share a data dir), so "old containers are retired after [the health check]" is only true for apps.
evidence: internal/worker/build/builder.go:207 `"docker", "buildx", "build", "--builder", b.Name, "--load", "-t", s.ImageTag, "."` and :213 `"docker", "push", s.ImageTag`; internal/workflows/deploy.go:202-207 (managed RetirePrevious before RunContainer), :251-260 (RetirePrevious then StartLogStream).
fix: ":... build the image and push it (`docker buildx build --builder cp-builder --load`, then `docker push`) ... mark deployed, retire the previous containers, start the log stream. Managed DBs retire the previous container before the new one starts (shared data volume)." and adjust line 108 the same way.
```

```
[STAFF-4] severity: low
where: .claude/CLAUDE.md:121-122
problem: The two boundary rules are stated as absolutes but have real exceptions an agent will trip over: `internal/db` runs SQL (goose migrations and baseline checks against `_prisma_migrations`), `internal/logs` writes ClickHouse SQL, and `cmd/worker` execs `git --version` directly. (`internal/worker/build` shells out, but through `runtime.Runner`, which is fine.)
evidence: internal/db/migrate.go:254,268,295 (`SELECT ... FROM goose_db_version`, `"_prisma_migrations"`); internal/logs/clickhouse.go (DDL/INSERT); cmd/worker/main.go:70 `exec.CommandContext(ctx, "git", "--version").Output()`; internal/worker/build/builder.go:33 `R runtime.Runner`.
fix: "Only `internal/store` queries the application tables (`internal/db` owns migrations; `internal/logs` owns ClickHouse). Only `internal/runtime` shells out, and others go through its `Runner` (one exception: the worker's startup `git --version` check)."
```

```
[STAFF-5] severity: low
where: .claude/CLAUDE.md:174, :176; README.md:240
problem: Two API rules missing. (a) DELETE of a managed service (`mongodb`/`redis`) without an explicit `purgeData=true|false` answers 400 `purge_choice_required`; a bad or repeated value is 400 `invalid_purge_data`. The doc reads as if the parameter is optional for every type. (b) `GET /services/:id/env?reveal=true` also takes `keys=A,B` to reveal only those keys (the UI's Connection tab uses it). Also: the stream-ticket/stream routes are rate limited too, not only auth/refresh (line 158).
evidence: internal/api/services.go:357-361 `if !set && (svc.ServiceType == store.TypeMongoDB || svc.ServiceType == store.TypeRedis) { writeError(w, http.StatusBadRequest, "purge_choice_required")`; services.go:226-231 (`keys=A,B narrows a reveal`); server.go:153 (stream limiter).
fix: "`purgeData` is required for managed services (400 `purge_choice_required` without it)"; add "`&keys=A,B` reveals only those keys"; "Auth, refresh and log-stream routes are rate limited per client IP".
```

```
[STAFF-6] severity: low
where: .claude/CLAUDE.md:228
problem: "after `cp_nginx` is recreated outside compose, restart the worker" is backwards for dev. In dev the worker is `go run`, not a compose service, so ANY recreation of cp_nginx (including `docker compose up -d` after a config change, the case the code comment names) needs a worker restart. Only in prod does compose restart the worker automatically (`depends_on.nginx.restart: true`).
evidence: cmd/worker/startup.go:192-194 "a recreated cp_nginx (compose up after a config change) is on cp_net alone and every running app answers 502 until its next deploy"; docker-compose.prod.yml worker `depends_on: nginx: ... restart: true`.
fix: "Whenever `cp_nginx` is recreated (e.g. `docker compose up -d` after a config change), restart the worker so it reattaches nginx (until then apps answer 502). In production compose restarts the worker for you."
```

```
[STAFF-7] severity: low
where: .claude/CLAUDE.md:222
problem: Kept UI section is now incomplete: the UI also stores the refresh token and silently refreshes on 401.
evidence: cp-ui/src/lib/api.ts:8-9 `ACCESS_KEY = "cp_token"`, `REFRESH_KEY = "cp_refresh"`; :148 refresh-on-401.
fix: "Auth: access token in `localStorage` `cp_token`, refresh token in `cp_refresh`; `src/lib/api.ts` refreshes once on a 401."
```

```
[STAFF-8] severity: low
where: .claude/CLAUDE.md:135-137 vs :201-204
problem: Concision. Required vars, CORS_ORIGINS and TRUSTED_PROXIES are each described twice (the "Environment variables" block and "Go API environment"), with slightly different wording (one says "leave empty when nothing proxies the API", the other gives the full /32 guidance). Two sources drift.
evidence: line 135 "The API also needs `JWT_SECRET`" + line 202 "Required: `DATABASE_URL`, `JWT_SECRET` ..."; line 137 and line 203 both define TRUSTED_PROXIES.
fix: Fold "Go API environment" into the env section (keep the JWT placeholder/32-byte rule, `CORS_ORIGIN` fallback, `*` refused, the Redis/ClickHouse-at-startup note and `envKeyFingerprint`) and delete the duplicate subsection.
```

```
[STAFF-9] severity: low
where: .claude/CLAUDE.md:232, :242-244
problem: "Dev compose binds every port to 127.0.0.1:" heads a list that includes 8080, 9090/9091 and 5173, which are not compose ports. 8080 is loopback only when APP_ENV=development (otherwise the API binds all interfaces).
evidence: docker-compose.yml publishes 5432, 5001, 80, 6380, 8123, 9009, 7233, 8233 only; cmd/api/main.go:54 `return "127.0.0.1:" + port` only for development.
fix: Split: "Dev compose (all 127.0.0.1): ..." then "Host processes: 8080 API (loopback with APP_ENV=development), 9090/9091 metrics (loopback), 5173 UI."
```

```
[STAFF-10] severity: low
where: README.md:24
problem: "Go Temporal worker that runs build, deploy and teardown workflows": there is no build workflow; the build is an activity inside DeployWorkflow.
evidence: cmd/worker/startup.go:85 registers DeployWorkflow and TeardownWorkflow; BuildImage is an activity (internal/workflows/deploy.go:177).
fix: "runs the deploy (build + run) and teardown workflows".
```

```
[STAFF-11] severity: low (backlog candidate, code not docs)
where: control-plane-go/.gitignore:5; .claude/CLAUDE.md:143
problem: The whole routes dir is ignored and nothing in it is tracked, so on a fresh clone `infra/nginx/conf.d/routes` does not exist and a worker started correctly from `control-plane-go/` logs the WARN "the resolved directory does not exist; start the worker from control-plane-go or set an absolute path" on first start (it then MkdirAll's it and works). The doc's "WARNs only when that directory is missing" is accurate, but the first-run experience contradicts "the default is right".
evidence: `git ls-files control-plane-go/infra/nginx` lists only nginx.conf and conf.d/default.conf; cmd/worker/startup.go:249-252; internal/runtime/nginx.go:86 `os.MkdirAll(n.RoutesDir, ...)`.
fix: Track `infra/nginx/conf.d/routes/.gitkeep` (gitignore `routes/*` + `!routes/.gitkeep`), or add "(a fresh clone warns once; the worker creates the directory)" to line 143. Either is fine; backlog is fine.
```

```
[STAFF-12] severity: low
where: SAAS_ROADMAP.md (untracked) Phase 2 status row, 4.3
problem: (a) Status row says "Done (Go migration)" while "Limit total services per user" stays unticked. The Engineer's deviation from the plan ("tick every Phase 2 item except the prefix") is justified: no per-user service cap exists in the Go code (grep for any service limit in internal/ finds nothing). But the row should say so. (b) 4.3 "Store credentials in the database (encrypted or hashed)" is done: the generated password is stored AES-256-GCM encrypted (`enc:v1:`) as a service env var.
evidence: SAAS_ROADMAP.md diff lines 70, 115, 170; internal/workflows EnsureCredentials + store env vars encrypted via internal/secrets.
fix: Status row "Done (Go migration; the per-user service cap moved to Phase 5.3)". Tick 4.3 "Store credentials ..." with "(encrypted, AES-256-GCM, as a service env var)". "Show password in Connection tab with toggle visibility" and the 4.2 MongoDB connection items look implemented in cp-ui (`src/lib/serviceActions.ts:100,172`); Product should confirm before ticking.
```

## Engineer's open questions

1. **SAAS_ROADMAP Phase 1:** leave the checkboxes alone. Nothing has been deployed to a VM, so 1.1, 1.2, 1.5 are honestly not done, and Task 4 only scoped Phase 2 and 4.3. Optional, user's call (it is their untracked file): change the Phase 1 status row to "Not started (prerequisites in the repo: prod compose with Caddy, `/dev/login` gated, `LOG_FORMAT=json`)" so the table is not misleading; 1.2's RabbitMQ/MinIO/Node list is stale but harmless in a plan document.
2. **Dead line `control-plane/.gitignore:8`:** leave it. `control-plane/` is frozen (never edit), the line is harmless, and `control-plane-go/.gitignore:5` already covers the live path.
3. **4.3 "Store credentials in the database (encrypted)":** tick it (STAFF-12b).

## Verdict

The docs are accurate on almost everything spot-checked: names, IDs, env vars, routes, ports, TTLs, prod topology. The two mediums: STAFF-1 is a factual error about failure handling that an agent could act on, a one-paragraph fix. STAFF-2 is a pre-existing test-hygiene bug that makes the documented `go test -short ./...` fail. It needs a two-line code fix, or a backlog entry with an owner, before the Task 5 gate. The lows can go in the same fix round.

RESULT: CHANGES REQUESTED (0 critical, 0 high, 2 medium, 10 low)
