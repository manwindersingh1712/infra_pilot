# Plan 3 Task 4 (update the docs): Product review

Reviewer: Product (brief `docs/superpowers/agents/product.md`)
Commit: `23e52c5` (`.claude/CLAUDE.md`, `README.md`, `docs/logging-service.md`, `docs/superpowers/agents/engineer.md`), plus the untracked `SAAS_ROADMAP.md` edit (compared with `scratchpad/SAAS_ROADMAP.orig.md`).
Date: 2026-12-23

Scope: docs only. No API, UI or response-shape changes, so brief checks 1 and 2 (UI contract, walking the UI) reduce to "do the docs describe the product correctly". I read the README first as a new developer and then as an operator, and checked each claim against the code. Read-only: I did not start an API or worker and ran no compose up/down or migrate up.

## What I checked (all OK unless a finding says otherwise)

New developer path (README only):
- Paths exist: `control-plane-go/cmd/{api,worker,migrate}`, `scripts/{smoke-worker,smoke-prod,e2e-temporal,compare-api}.sh`, `infra/{nginx,caddy}`, `.env.production.example`, `docs/superpowers/runbook/prod-compose.md`, `control-plane/FROZEN.md`.
- `docker compose -f control-plane-go/docker-compose.yml config --services` lists postgres, redis, registry, temporal, clickhouse, nginx. Eight published ports (5432, 5001, 80, 6380, 8123, 9009, 7233, 8233), all with `host_ip: 127.0.0.1`. That matches README:100-106 and the CLAUDE.md ports list.
- `go run ./cmd/migrate status` (read-only) works from `control-plane-go/` and shows 00001-00004 applied.
- Prerequisites: `go.mod` says `go 1.27.5` (README says 1.27+, correct; the plan's "1.24+" is out of date and the README is right to differ). Vite `^7.2.4` needs Node 20.19+/22.12+, which is correct.
- Every variable in the README `.env` example (README:145-153) is read by `internal/config/config.go`, under the same name. The defaults the example leaves out (ClickHouse URL/user/empty password, nginx routes dir) match the dev compose (`CLICKHOUSE_PASSWORD: ""`) and running the worker from `control-plane-go/`. `cmd/api`, `cmd/worker` and `cmd/migrate` all load `.env` with godotenv. `control-plane-go/.env` and `cp-ui/.env` are gitignored.
- On a fresh clone, the gitignored `infra/nginx/conf.d/routes/` is created by the worker (`runtime/nginx.go:86` MkdirAll), and the `cp-builder` buildx builder is created on demand (`worker/build/builder.go:66`). A new developer needs no hidden step for either.
- UI: `VITE_API_BASE` is the only key (`cp-ui/src/lib/api.ts:6`), with `http://localhost:8080` as the default. The UI has no dev-login button: it uses `/auth/register`, `/auth/login`, `/auth/refresh` and `/auth/logout`. The README correctly presents `/dev/login` as API-only and development-only.

Operator path: README:163-174 → `runbook/prod-compose.md`. The runbook has requirements, DNS, first bring-up and checks. `docker compose ... --env-file .env.production.example config` refuses to run on the empty `ACME_EMAIL`, `CLICKHOUSE_PASSWORD` and `POSTGRES_PASSWORD`, as the runbook says it should. `VITE_API_BASE: https://${API_HOST}` in `docker-compose.prod.yml:219` matches README:171.

User-facing accuracy, checked against the code:
- Routes in README/CLAUDE.md match `internal/api/server.go:110-155` one for one.
- Deploy returns `{deploymentId, status}` (`services.go`). A managed service deploys `latest`, a build deploys the branch tip.
- Delete returns 202 `{deleted:true}` and writes the `teardown.requested` outbox event in the same transaction as the soft delete. `purgeData` accepts true/false (but see PROD-1).
- Env values are masked, `?reveal=true` returns plain values, and the UI's Connection tab additionally uses `&keys=` (see PROD-6).
- Auth: `AccessTTL = 15 * time.Minute`, `RefreshTTL = 30 days`. Responses are `{token, refreshToken, user}`.
- Logs: Redis stream TTL 10 min, worker flush every 5 min, ClickHouse TTL 30 days, SSE ticket flow (`useLogs.ts:130`).
- nginx `server_name <serviceId>.<SERVICE_BASE_DOMAIN>` (`runtime/nginx.go:51`), so `http://<serviceId>.localhost/` is correct in development.
- "Desktop Required" exists (`cp-ui/src/App.tsx:94`).
- Service types `docker|nodejs|nextjs|react|mongodb|redis` and auto-generated Dockerfile behaviour are as described.
- `docs/logging-service.md` now carries a clear "Historical" banner. The `engineer.md` edit is accurate.

## Findings

[PROD-1] severity: low
where: README.md:240; .claude/CLAUDE.md:174 (also :101)
problem: The docs present `?purgeData=true|false` as optional. For a managed `mongodb`/`redis` service, a bare `DELETE /services/:id` is refused with 400 `purge_choice_required`, so an API user following the README gets an error they were not warned about.
evidence: `control-plane-go/internal/api/services.go:357-361`: "A managed database is only deleted on an explicit choice" → `writeError(w, 400, "purge_choice_required")`. The UI always sends it (`DeleteServiceDialog.tsx:108`), so only API users hit this.
fix: README:240 → `DELETE /services/:id?purgeData=true|false   # Delete a service (queues a teardown; purgeData is required for mongodb/redis)`. Add the same clause to CLAUDE.md:174.

[PROD-2] severity: low
where: README.md:88-136 (Setup, infra, migrate, start blocks)
problem: The blocks use paths relative to the repo root but never say so. Run literally in one shell, they fail: line 91 leaves you in `cp-ui/`, so line 97 `cd control-plane-go` fails, and line 112 `cd control-plane-go` fails again when you are already inside it.
evidence: The `cd cp-ui && npm install` → `cd control-plane-go` → `cd control-plane-go` sequence.
fix: Add one line under "Running Locally": "Each block starts from the repository root." Alternatively, write the first block as `(cd cp-ui && npm install)`.

[PROD-3] severity: low
where: README.md:77-161 (Running Locally)
problem: A new developer reaches a running stack but is not told how to use it. The UI has no dev-login, so the first step is signing up at `/signup`. The deployed app's address (`http://<serviceId>.localhost/`) appears only in the Notes at README:284, and the UI does not show an app URL anywhere (no runtime URL is rendered in `cp-ui/src/components`).
evidence: `cp-ui/src` has no `/dev/login` call. The only `.localhost` mention in the UI is on the landing page (`LandingPage.tsx:576`).
fix: Add a short "First run" list after Terminal 3: open `http://localhost:5173`, sign up, create a project, add a service (repo URL + branch), Deploy, watch the logs, then open `http://<serviceId>.localhost/`. Say that browsers resolve `*.localhost` to 127.0.0.1 without an `/etc/hosts` entry (curl needs `--resolve` or a hosts entry on some systems).

[PROD-4] severity: low
where: SAAS_ROADMAP.md:170 (Phase 2 status row), :70
problem: The status says "Done (Go migration)" while 2.3 "Limit total services per user" is still unticked. Leaving that item unticked is honest, because no per-user service limit exists (no match for a limit or `too_many_services` in `internal/api` or `internal/store`). The status row overstates it slightly.
evidence: Line 70 is unticked with the note "not done in the Go migration; belongs with Phase 5.3"; line 170 says "Done".
fix: `| Phase 2 | Done (Go migration), except the per-user service limit (moved to Phase 5) |`.

[PROD-5] severity: low
where: SAAS_ROADMAP.md:169 (Phase 1 status row) and 1.2-1.4
problem: The Phase 1 status should be updated. "Not started" is no longer true; much of Phase 1 exists in code but has never run on a real VM. The 1.2 component list is also stale (it lists RabbitMQ, MinIO and the Node.js API and worker).
evidence:
- 1.2: the production compose exists (`docker-compose.prod.yml`, with a one-shot `migrate` service and Temporal on Postgres).
- 1.3 Option B: Caddy was chosen (`decisions.md` 2026-12-23; `infra/caddy/`). Caddy gives HTTPS for the API and the UI only. Tenant apps stay plain HTTP through nginx, so "Verify `https://anything.yourdomain.com`" (line 35) and 1.5 "valid SSL at `https://service-id...`" (lines 48-49) are deliberately not done.
- 1.4: `SERVICE_BASE_DOMAIN` is configurable; `NGINX_PORT` stays 80 behind Caddy; the worker mounts `/var/run/docker.sock` (`docker-compose.prod.yml:184`); `/dev/login` is registered only when `APP_ENV=development`, which is a different variable from the roadmap's `NODE_ENV` (`server.go:120`); the prod compose sets `LOG_FORMAT: json` for the API and the worker (`docker-compose.prod.yml:138,165`).
- 1.1 and 1.5 are not done. `smoke-prod.sh` checks the overlay locally with Caddy's internal CA, not with a real domain.
fix:
- Tick the 1.4 items: the dev-login gate (note "APP_ENV"), JSON logs, the docker.sock item, and the `NGINX_PORT` "keep 80 + Caddy" item.
- Tick 1.3 Option B. Annotate line 32 and line 35 "API/UI only; tenant apps are HTTP (wildcard TLS deferred)".
- Rewrite the 1.2 list for Postgres, Redis, ClickHouse, Temporal, registry, nginx, Caddy, migrate, API (Go) and worker (Go), and tick "Create a production docker-compose".
- Status row: `| Phase 1 | Code ready (prod compose + Caddy edge); not yet deployed to a VM; tenant apps HTTP only |`.

[PROD-6] severity: low
where: SAAS_ROADMAP.md:110-111, 116-117, 172 (Phase 4)
problem: These items are done but left unticked, so the edit under-claims; nothing in it is ticked falsely. The Phase 4 status row is stale.
evidence:
- The Connection tab shows the MongoDB user `admin`, the password and the URL `mongodb://admin:<pw>@host:port/?authSource=admin` (`cp-ui/src/lib/serviceActions.ts:99-160`). That covers 4.2 lines 110-111. Line 112, a separate Compass string, is not done.
- A "Reveal secrets" / "Hide secrets" toggle exists (`ServiceDetailsPanel.tsx:477-478`), which covers 4.3 line 116.
- Generated passwords are stored AES-GCM encrypted as service env vars (`secrets.RandomPassword`, `enc:v1:`), which covers line 117.
fix: Tick lines 110, 111, 116 and 117, and set the status to "Mostly done (Compass string and tunnel section left)". This is optional; the task only asked for the 4.3 password item.

[PROD-7] severity: low
where: .claude/CLAUDE.md:222
problem: "Auth is JWT-based, stored in `localStorage` as `cp_token`" leaves out the refresh token. A developer debugging a forced logout looks only at `cp_token`.
evidence: `cp-ui/src/lib/api.ts:8-9` stores both `ACCESS_KEY = "cp_token"` and `REFRESH_KEY = "cp_refresh"`. `refresh.ts:93` uses a `cp_refresh_lock` cross-tab lock.
fix: "Access token in `localStorage` `cp_token` (15 min), refresh token in `cp_refresh`; a 401 triggers one refresh (`src/lib/refresh.ts`, cross-tab lock `cp_refresh_lock`)."

[PROD-8] severity: low
where: README.md:183-187, 246; .claude/CLAUDE.md:176
problem: Small API-doc gaps for direct API users:
- `/auth/logout` takes `{refreshToken}`, but the README shows no body.
- Register also accepts an optional `name`.
- The env list supports `&keys=a,b` to reveal only those keys, which is how the UI fetches just the DB password, and that is not documented.
evidence: `internal/api/auth.go:87,207-209`; `internal/api/services.go:229-231`; `cp-ui/src/lib/serviceActions.ts:171-173`.
fix: README:186 → `POST /auth/logout     # {refreshToken} -> revoke the refresh token family`. README:246 and CLAUDE.md:176: add "`&keys=A,B` reveals only those keys".

## Release-note lines

None needed: this task changes docs only. For the Plan 3 release note, one line could read: "Local development now runs entirely from `control-plane-go/` (`docker compose up -d`, `go run ./cmd/migrate up`, `go run ./cmd/api`, `go run ./cmd/worker`). The Node backend in `control-plane/` is frozen and must not be run."

## Verdict

All findings are low severity. The README takes a new developer from clone to a running stack, and an operator from the README to the production runbook, with correct commands, env names, ports and routes. The SAAS_ROADMAP ticks are honest: every ticked item is in the code, and the one unimplemented Phase 2 item was correctly left unticked. PROD-1, PROD-2 and PROD-5 are worth folding in before the Task 5 gate, but none of them blocks it.

RESULT: APPROVE
