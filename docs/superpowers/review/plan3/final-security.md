# Plan 3 Task 5 final gate: Security review (master..go-migration)

Reviewer: Security (role brief `docs/superpowers/agents/security.md`). Scope: the whole migration, `master..go-migration` (369 files, +68,499/-1,296): `control-plane-go/`, `cp-ui/`, the compose files, the Caddy edge, scripts and runbooks. Read-only review; nothing committed.

## Tool runs

| Tool | Command | Result |
|---|---|---|
| gitleaks (full history, repo root) | `gitleaks git --redact --no-banner` | 574 commits, ~6.44 MB, **no leaks found**, exit 0 |
| gitleaks (migration range) | `gitleaks git --redact --no-banner --log-opts=master..go-migration` | 500 commits, ~3.82 MB, **no leaks found**, exit 0 |
| govulncheck | `perl -e 'alarm 180; ...' $(go env GOPATH)/bin/govulncheck ./...` (control-plane-go) | **No vulnerabilities found**, exit 0 (first try, no hang) |
| gosec | `$(go env GOPATH)/bin/gosec -quiet -exclude=G204 ./...` | **0 issues**, exit 0. Canary in the scratch dir (an `int64 -> int32` conversion plus `os.ReadFile(os.Args[1])`) fired G115 and G703, so the local binary (`Version: dev`, built 2026-10-10) runs the type-aware rules on go1.27. Every `#nosec` in non-test code has a written reason. |
| npm audit | `cd cp-ui && npm audit --omit=dev` | **2 high**, exit 1: react-router 7.0.0-7.18.4 (GHSA-2rq8-3rm6-2w8f SSR route-manifest DoS; GHSA-qhgm-jj2j-75wj prototype pollution in the vendored turbo-stream deserializer). Installed is 7.18.4; the latest is 7.18.8. See FS-1. |

Notes: the first gosec attempt failed because `timeout` is not installed on macOS (exit 127). I re-ran it under a perl alarm. The last CI run on `go-migration` was green (run 38634897512, 2026-10-14). The local branch is 47 commits ahead of `origin/go-migration`, and CI has not run since the new advisories were published.

## Review against spec §5, whole codebase

- **Route table and authentication** (`internal/api/server.go:106-160`). Only `/healthz`, `/readyz` and `/auth/{register,login,refresh,logout}` are public. `/dev/login` is registered only when `DevLogin` is set, and even then it is Host-checked to loopback only (`devHostOnly`, auth.go:238). Every other route is wrapped in `s.private`. The one exception is the SSE stream, which authenticates with a single-use ticket instead. **OK.**
- **Ownership, 404 for foreign IDs.** Every resource handler goes through an owner-scoped store call:
  - projects: `GetProjectForOwner` / `ListProjects(uid)`
  - services and env: `ownedService` → `GetServiceForOwner`; `ListServicesForOwner`
  - canvas: `ownedProjectID`, plus `UpdateServicePositionInProject(id, projectID)` for bulk updates
  - connections: `CreateConnectionForOwner` (both ends in the same project and owned, not a self-connection) and `GetConnectionForOwner` (both ends owned) before `DeleteConnection`
  - deployments: `ListDeploymentsForOwner`
  - logs and tickets: `GetDeploymentForOwner`. The stream re-checks ownership when the ticket is redeemed, and the ticket value must equal `<uid>:<path id>`.
  
  Soft-deleted services are excluded everywhere. **OK.**
- **Injection.**
  - Postgres SQL in `internal/store` uses only `$n` binds. The string concatenation is limited to constant column lists and fragments.
  - The ClickHouse `buildQuery` concatenates only `strconv.Itoa` ints. Values go in as `?` binds. The API clamps `limit` to 1000, caps search at 256 bytes and escapes ILIKE wildcards (`logs.go:60-97`).
  - Docker and git commands are argv lists. The CI grep forbids shell invocation. The only `sh -c` is a constant script in the `CopyIntoVolume` helper, which takes no user input and is disabled in prod (`LEGACY_VOLUME_ROOT=off`).
  - Nginx rendering validates the service ID and base domain (`checkRoute`, nginx.go:33) before anything is written.
  
  **OK.**
- **Containers.** Every run path adds `limitArgs()` (memory, cpus, pids), `--cap-drop ALL` and `no-new-privileges` (docker.go:247-270, 389, 406). The only `-p` is `127.0.0.1:<port>`, used for managed DBs when `EXPOSE_MANAGED_PORTS` is on; the prod compose sets it to `"false"`. **OK.**
- **Secrets.**
  - Env values are written with `Encrypt` (`enc:v1:`), lists are masked, and reveals are audit-logged without keys or values.
  - Startup logs only the key fingerprint.
  - A grep of every slog call for password, token, secret, ticket, DATABASE_URL and value found no leak.
  - The request log records the path, never the query. Stream errors pass through `redactTicket`.
  - The Caddy log filter rewrites `?ticket=`.
  
  **OK.**
- **JWT and refresh tokens.** HS256 only, `exp` required, 15-minute access tokens. Refresh tokens are 32 bytes from `crypto/rand`, stored as SHA-256 hashes and rotated in one transaction, with family revoke on replay and logout. **OK.**
- **SSE tickets.** 256-bit `crypto/rand` value, 60 s TTL, redeemed with `GETDEL`. The rate limiter runs before redemption, so a request over the limit does not burn the ticket. **OK.**
- **Rate limits and TRUSTED_PROXIES.** There are three per-IP buckets. In prod `TRUSTED_PROXIES` is Caddy's fixed `/32` on the `edge` subnet, and dynamic addresses can never take `.2`. **OK.** IPv6 keying is in the backlog.
- **CORS.** Exact-match allow-list, no credentials. Prod sets `https://APP_HOST`, and `Config.RequireAPI` refuses an empty list in production. **OK.**
- **Docker-socket trust boundary.** The worker mounts the host socket, which is root-equivalent. This is accepted in spec §12, and roadmap Phase 6 owns removing it. **Accepted.**
- **Prod compose and Caddy exposure.**
  - Only Caddy publishes ports (80, 443, 443/udp).
  - postgres, redis, clickhouse, temporal, nginx and api all have `ports: !reset []`.
  - The registry and the Temporal UI are on loopback only.
  - The ClickHouse and Postgres passwords are required (`:?`).
  - api, worker, migrate and caddy run with `read_only`, `cap_drop: [ALL]` and `no-new-privileges`.
  - HSTS is on the API and APP hosts, and the auto-HTTPS redirect works despite the `http://` catch-all (Task 3 round 2).
  - `.env.*` is git-ignored and the runbook says `chmod 600`.
  
  **OK.** Residual risks are listed below.
- **Images.** Both Go images build with golang 1.27.5 (`go.mod` says `go 1.27.5`). The API runs on distroless nonroot and the worker on alpine 3.23. This closes Plan 3 Task 1 SEC-1 and SEC-2 (medium).

## Findings

```
[FS-1] severity: medium
where: cp-ui/package.json:18 (react-router-dom ^7.18.4; lock resolves react-router 7.18.4)
problem: npm audit reports 2 new high advisories against react-router <= 7.18.4. CI runs
  `npm audit --omit=dev --audit-level=high` (.github/workflows/ci.yml:73), so the ui job will fail
  on the next push. That blocks the Task 5 hand-off condition "CI is green on go-migration".
  Real exposure is low: the UI is a BrowserRouter SPA (App.tsx:832) with no SSR and no data-router
  turbo-stream decoding, so neither advisory's code path is reachable.
evidence: "react-router 7.0.0 - 7.18.4 Severity: high ... GHSA-2rq8-3rm6-2w8f ... GHSA-qhgm-jj2j-75wj
  ... 2 high severity vulnerabilities" (npm audit exit 1); `npm view react-router-dom version` -> 7.18.8
fix: bump react-router-dom to ^7.18.8 (npm install react-router-dom@7.18.8), confirm that
  `npm audit --omit=dev` reports 0 and that `npm run build` and `check:logic` pass, then push and confirm CI is green before the PR.
```

```
[FS-2] severity: medium (open, owner "Plan 3" expires with this gate)
where: control-plane-go/internal/worker/build (clone into BUILD_WORKDIR; prod volume build_work)
problem: There is still no clone size cap and no disk quota (backlog P1 T22 SEC-2b medium, P1 gate SEC-4
  medium, both deferred to "Plan 3"). Per-step timeouts bound time, not bytes. A tenant repository can
  fill the build volume, which in prod is a named volume on the host disk, and with it the
  host disk shared by Postgres, so builds and the control plane can be denied for every tenant.
evidence: grep for a size or quota check in internal/worker/build finds only the package.json read cap
  (dockerfile.go:44-49) and the BuildKit CPU and memory limits (builder.go:69).
fix: post-clone `du` check against a BUILD_MAX_CLONE_BYTES limit (fail the build), plus a size-limited
  filesystem for build_work (a loop-mounted volume or an xfs project quota). If the work is not done now, the CTO must
  re-home it to a roadmap phase (Phase 2 hardening) explicitly.
```

```
[FS-3] severity: low (unowned)
where: control-plane-go/infra/caddy/Caddyfile:59
problem: The dashboard sends only `Content-Security-Policy: frame-ancestors 'none'`. Access and refresh
  tokens live in localStorage (cp-ui/src/lib/api.ts:12-22; backlog SEC-P2), so any XSS gives full
  account takeover, and there is no script-src defence in depth. No dangerouslySetInnerHTML or
  innerHTML exists in cp-ui/src today, and React escapes by default.
evidence: grep of the Caddyfile and the backlog finds no script-src or full CSP entry.
fix: in the {$APP_HOST} site set "default-src 'self'; script-src 'self'; connect-src 'self'
  https://{$API_HOST}; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none';
  base-uri 'none'; frame-ancestors 'none'" (inline styles need 'unsafe-inline' for style only),
  verify in a browser, or backlog it under roadmap Phase 2.
```

```
[FS-4] severity: low (unowned)
where: control-plane-go/docker-compose.prod.yml:47-50 (redis), :70-104 (temporal)
problem: The control-plane Redis (stream tickets, live logs) and Temporal gRPC run without authentication
  on the compose default network. They are not published, and tenants and Caddy are not on that network,
  so the exposure is a compromise of any infra container (clickhouse, temporal-ui, migrate). From there
  an attacker could redeem or mint log tickets or start or cancel workflows.
evidence: no `requirepass` / REDIS_URL password; no Temporal TLS/authorizer; noted in
  task-3-round2-security.md:165 but no backlog entry with an owner.
fix: Redis `--requirepass` from .env.production plus a password in REDIS_URL; Temporal mTLS or put
  temporal on its own network with only the worker. Backlog it under roadmap Phase 2 or Phase 6.
```

```
[FS-5] severity: low (tooling; backlog P1 gate SEC-3 never closed)
where: .github/workflows/ci.yml:53
problem: CI still installs gosec v2.29.0, which earlier reviews found cannot read go1.27 export data, so
  its type-aware rules (G115, G304, G703...) may silently not run in CI. CI uses -quiet, and the last CI log
  shows no gosec output to confirm either way. The local scan with a working build is clean, so no code
  issue is hidden today, but CI is not guarding new code.
evidence: CI step text; backlog.md:162 "bump gosec ... confirm type-aware rules fire (a deliberate
  G-rule canary)", with no closure entry; local canary fires G115/G703 with the dev build.
fix: pin CI to a gosec release built with an x/tools that supports go1.27 (or the commit used locally),
  add a canary step that must report G115 on a fixture outside ./..., then close the backlog item.
```

```
[FS-6] severity: low (ownership)
where: docs/superpowers/review/backlog.md:62-63, 131, 155, 164, 245
problem: Several security lows owned by "Plan 3 (hardening)" are still open, and Plan 3 ends with this
  gate. Without a new owner they have none:
  - SSRF-lite: repo hosts that resolve to private, loopback or link-local addresses
  - worker git inheriting HOME / system gitconfig (no GIT_CONFIG_NOSYSTEM)
  - no cap on resumed log streams
  - outbox events going `dead` after a Temporal outage with nothing to requeue them
  - write quotas on authenticated endpoints
  - pinning images by digest (builder, probe, base images, temporalio/*)
evidence: grep of internal/gitsrc and internal/ for private-range checks, GIT_CONFIG_NOSYSTEM or a
  max-streams cap finds nothing.
fix: CTO re-homes each item to a roadmap phase in backlog.md at this gate (suggested: Phase 2 hardening;
  digest pinning together with Renovate/Dependabot).
```

## Backlog security items: status

- **Fixed and verified in code during this review:**
  - Ownership checks on every route (P1 T7 watch items, P2 Task 1 SEC-1)
  - Log limit, offset and search clamps and escaping (T13/T14)
  - Request-ID sanitising
  - Loopback-only infra ports in the base compose and `!reset` in prod (P1 gate SEC-4, network half; P3 T2 SEC-1)
  - `.env.*` ignore (P3 T2 SEC-3)
  - Go toolchain and worker base image (P3 T1 SEC-1/SEC-2)
  - Caddy TLS edge (P3 T3 SEC-1)
  - Ticket log filter and HSTS (P3 T3 R2-SEC-1/3)
- **Open with an explicit owner or phase:**
  - Docker socket (Phase 6)
  - Rootless BuildKit (Phase 6)
  - Registry auth / run by digest (P3 T2 SEC-2, before any multi-host setup / Phase 6)
  - Tenant HTTPS via on-demand TLS with an `ask` endpoint (medium, backlog)
  - IPv6 edge (medium, before AAAA records)
  - Postgres password rotation (medium, roadmap Phase 1)
  - Temporal auto-setup end of line (medium, backlog with an upgrade path)
  - One superuser DB role (low)
  - URL path tokens (Phase 3, GitHub integration)
  - Per-service caps replacing the blanket TenantCaps (Plan 2 note / SAAS Phase 2/6)
- **Open without a valid owner:** FS-2 (medium), FS-6 (lows), FS-3 and FS-4 (new lows), FS-5 (tooling).

## Verdict

**CONDITIONAL GO from a security standpoint.**
- No critical or high finding is reachable in code.
- Every §5 rule is met across the codebase.
- gitleaks, govulncheck and gosec are clean.

Conditions:
1. FS-1: bump react-router-dom to 7.18.8 and confirm CI is green on the pushed branch before opening the PR. Until then the hand-off condition "CI green" cannot be met.
2. FS-2: either add the clone size cap and disk quota, or have the CTO record it with a roadmap phase. It is the only open medium with no live owner.

Residual risks accepted into the backlog, each with an owner:
- host Docker socket in the worker (Phase 6)
- unauthenticated loopback registry, images run by tag (Phase 6 / before multi-host)
- tenant apps on plain HTTP (on-demand TLS backlog)
- IPv4-only client keying (before AAAA records)
- Postgres superuser shared by all components and the rotation procedure (Phase 1)
- Temporal auto-setup 1.29 end of line (upgrade path in the backlog)
- refresh token in localStorage and no absolute session lifetime (SEC-P2)
- docker stderr in Temporal history (log redaction pass)
- plus FS-3 to FS-6 once the CTO assigns their phases.

RESULT: FINDINGS (medium 2, low 4)
