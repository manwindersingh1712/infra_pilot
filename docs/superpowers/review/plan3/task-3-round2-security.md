# Plan 3 Task 3 (production compose): Security review, round 2

Range: `415fa0e..98edf75` (9 commits, fix round 1). Reviewer: Security. Date: 2026-12-23.
Inputs: role brief `docs/superpowers/agents/security.md`, spec §5/§12, round-1 report `task-3-security.md`, user decision `decisions.md` "2026-12-23 Plan 3 Task 3: Caddy fronts the production stack".

## Tools

```
$ gitleaks git --redact --log-opts=415fa0e..98edf75        # repo root
INF 9 commits scanned.
INF scanned ~34367 bytes (34.37 KB) in 49ms
INF no leaks found

$ $(go env GOPATH)/bin/gosec -quiet -exclude=G204 ./...    # control-plane-go
(no output) exit 0

$ perl -e 'alarm 180; exec @ARGV or exit 127' "$(go env GOPATH)/bin/govulncheck" ./...
No vulnerabilities found.
exit=0

$ SMOKE_CONFIG_ONLY=1 control-plane-go/scripts/smoke-prod.sh
smoke: container names: cp-prodsmoke-clickhouse cp-prodsmoke-nginx cp-prodsmoke-postgres cp-prodsmoke-redis cp-prodsmoke-registry cp-prodsmoke-temporal
smoke: networks: cp-prodsmoke_net cp-prodsmoke_default cp-prodsmoke_edge
smoke: volumes: cp-prodsmoke_build_work cp-prodsmoke_caddy_config cp-prodsmoke_caddy_data cp-prodsmoke_clickhouse_data cp-prodsmoke_cp_pgdata cp-prodsmoke_nginx_routes cp-prodsmoke_redis_data cp-prodsmoke_registry_data cp-prodsmoke_worker_docker_config
smoke: published: 127.0.0.1:18880 127.0.0.1:18443 127.0.0.1:15001 127.0.0.1:18233
CONFIG_OK                     (exit 0; no cp-prodsmoke.* temp dir left behind; nothing started)
```

npm audit: not run (`cp-ui/package.json` unchanged; only `cp-ui/.dockerignore` added).

### Merged production config (temp env copy in the scratchpad, deleted afterwards)

Unedited `.env.production.example` is refused:
```
error while interpolating services.caddy.environment.ACME_EMAIL: required variable ACME_EMAIL is missing a value
error while interpolating services.clickhouse.environment... (POSTGRES/CLICKHOUSE passwords likewise)
```
With filled secrets (`config --format json`):

| Service | Published | Networks | Hardening |
|---|---|---|---|
| caddy | 0.0.0.0:80/tcp, 0.0.0.0:443/tcp, 0.0.0.0:443/udp | cp_net, edge (10.253.53.2) | read_only, cap_drop ALL, cap_add NET_BIND_SERVICE, no-new-privileges |
| api | none | default, edge | read_only, cap_drop ALL |
| nginx | none | cp_net | stock |
| registry | 127.0.0.1:5001 | default | - |
| temporal-ui | 127.0.0.1:8233 | default | - |
| postgres, redis, clickhouse, temporal, migrate, worker | none | default | migrate/worker hardened |

`edge`: subnet `10.253.53.0/28`, gateway `.1`, `ip_range 10.253.53.8/29`. API env: `TRUSTED_PROXIES=10.253.53.2/32`, `CORS_ORIGINS=https://app.example.com` (compose `environment:` overrides anything an operator puts in `env_file`).

## Round-1 findings

| ID | Status | Evidence |
|---|---|---|
| SEC-1 (medium, plain-HTTP API on 0.0.0.0:8080) | **Resolved** | API and nginx `ports: !reset []`; Caddy is the only public listener; HTTPS for API/APP hosts; smoke asserts api/nginx publish nothing (smoke-prod.sh:218-220). |
| SEC-2 (low, placeholder passwords) | **Resolved** | All four secrets and `ACME_EMAIL` empty in the example; `config` refuses the unedited file (above). |
| SEC-3 (low, one superuser role, env_file over-sharing) | **Backlogged** | backlog.md Plan 3 Task 3 entry, accepted. |
| SEC-4 (low, pre-28 loopback reachability) | **Resolved** | runbook prod-compose.md:6 requires Docker Engine 28.0+. |
| SEC-5 (info, trap order, argv secrets) | **Resolved** | trap installed before `mktemp` (smoke-prod.sh:145-148); bearer token, register/login bodies and the SSE ticket URL go through files in the 0700 dir (`-H @auth.hdr`, `--data @login.json`, `--config sse.cfg`). |

## Caddy edge: what was checked (throwaway `caddy:2.11.9-alpine` with the real Caddyfile, internal issuer, loopback ports, removed afterwards)

- **HTTP -> HTTPS redirect for API/APP hosts despite the `http://` catch-all.** Caddy inserts its auto-HTTPS redirects ahead of the catch-all:
  ```
  port80 Host=api.t.test   -> 308 https://api.t.test/x?ticket=abc
  port80 Host=app.t.test   -> 308 https://app.t.test/x?ticket=abc
  port80 Host=API.T.TEST   -> 308 https://API.T.TEST/x?ticket=abc
  port80 Host=api.t.test:80 -> 308 https://api.t.test/x
  port80 Host=api.t.test.  -> nginx (502 here, no nginx; in prod nginx's default_server 404)
  port80 Host=foo.t.test   -> nginx
  ```
  So plain HTTP never reaches `api:8080` or the UI. The trailing-dot variant lands on nginx, which has no route to the API (nginx is on `cp_net` + project networks only; the API is on `default` + `edge`), so it gets the default 404. The smoke also asserts the 308 (smoke-prod.sh:253-255).
- **Tenant catch-all -> API.** Not possible: the `http://` site proxies only to `nginx:80`, and nginx can't reach the API network. Route files proxy only to worker-generated `cp-svc-<id>` names (internal/runtime/nginx.go). Tenant containers sit on `cp-proj-*` networks (internal/runtime/docker.go:248), not `cp_net` or `edge`, so they can't reach Caddy's internal side or the API.
- **443 with a foreign host.** An unknown SNI fails the handshake (`curl rc=35`; no on-demand TLS, so no certificate issuance for arbitrary names). A known SNI with an unknown Host gets an empty 200. SNI `app` with Host `api` is routed to the API. That is harmless: both names are ours, served with valid certificates (see Info).
- **Headers to the API.** Caddy 2.11 ignores incoming `X-Forwarded-*` unless `trusted_proxies` is configured (not configured), so it sets `X-Forwarded-For` to the real peer. `requestClientKey` (internal/api/ratelimit.go:139-158) honours XFF only when the TCP peer is in `TRUSTED_PROXIES` (`.2/32`) and takes the right-most untrusted entry. A client-forged XFF is therefore discarded twice. The smoke checks the client keying (smoke-prod.sh:329-343).
- **Who can hold `.2` on `edge`.** Only `api` and `caddy` are on `edge`. Dynamic allocation is limited to `.8-.15` by `ip_range`, so `.2` can only be taken by an explicit `--ip` attach, which needs the Docker socket, i.e. host root (already game over). The host itself reaches containers from the gateway `.1`, which is not trusted. Correct use of a `/32`.
- **Headers to tenant apps.** Caddy -> nginx -> app. The app sees `X-Forwarded-For: <client>, <caddy cp_net ip>` (nginx `$proxy_add_x_forwarded_for`), and the client part comes from Caddy, so it is not spoofable. `X-Real-IP` is Caddy's address for every client, and `X-Forwarded-Proto: http`. Acceptable; tenants that rate-limit on `X-Real-IP` will see one client.
- **Caddy hardening.** `read_only`, tmpfs `/tmp`, `cap_drop: ALL` + `NET_BIND_SERVICE`, `no-new-privileges`. Started cleanly with exactly these flags. The admin API stays on `localhost:2019` inside the container's netns. It runs as uid 0 (image default), but with only NET_BIND_SERVICE in the bounding set. Acceptable.
- **Caddy image build context.** I exported the `cp-ui` context through BuildKit with the new `.dockerignore` (`FROM scratch; COPY . /`, `--output type=local`). The context contains only `index.html package.json package-lock.json tsconfig*.json vite.config.ts scripts/check-api-logic.ts` plus 26 files under `src/` and `public/`. A search for `.env*`, `*.db` (ruvector.db), `.claude`, `.DS_Store`, `node_modules` and `dist` found nothing. `cp-ui/.env` therefore cannot leak a dev `VITE_API_BASE` into the bundle. There is no `infra/caddy/Dockerfile.dockerignore` that would override it. Base images are pinned by tag (`node:22.24.0-alpine`, `caddy:2.11.9-alpine`).

## `LEGACY_VOLUME_ROOT=off` (internal/config/config.go:79-84,193; internal/workflows/activities.go:310-313)

No regression. `"off"` (case-insensitive, trimmed) maps to `""`, and empty keeps meaning the default `/tmp/cp-volumes`. `legacyDir` now returns `""` early, and `dirExists("")` is false. This removes the round-0 behaviour where `""` joined with the service ID gave a path relative to the worker's CWD. `removeLegacyData` (teardown.go:259) and `checkLegacyVolumeRoot` (cmd/worker/startup.go:59) already treat `""` as disabled. Any other value takes the existing symlink-resolved / `os.Root` path. Tests cover the config mapping and the nil/absolute/relative `VolumePath` cases.

## Smoke script (`control-plane-go/scripts/smoke-prod.sh`)

- **Trap and temp dir.** The trap is installed before `mktemp` (145-148). `cleanup` exits early while `TMP` is empty and keeps `rc`. INT/TERM go through the EXIT trap. Secrets are generated inside a heredoc under `umask 077` in the 0700 dir and passed to compose by path only. `config.json` and `login.json` stay in that dir and are removed on exit. `SMOKE_KEEP=1` deliberately keeps them, as documented.
- **No secrets in argv.** The token is read from `auth.hdr`, request bodies come from files, and the ticket URL comes from `--config`. One exception: the wrong password in the `wget` inside the Caddy container (340-341) is a literal dummy.
- **Destructive steps are limited to smoke-owned objects.** The project name is regex-checked and dev names are refused. The new label-based fallback (118-122) runs only on `SERVICE_ID`, which is assigned only after `id_ok` (`^[a-z0-9]{10,40}$`, 297-300). `docker ps --filter label=cp.serviceId=<id>` is an exact key=value match, and `cp-vol-<id>` / `cp-proj-<id>` / `localhost:$REG_PORT/<id>:` all use IDs the throwaway API minted, so they can't widen to dev objects (cuid IDs, separate fresh database). `down -v` runs only after every project-labelled volume is proven to carry the `${P}_` prefix. The leftover hints (78-82) use the exact `com.docker.compose.project=$P` label. The buildx removal is scoped to `${P}-builder`. Caddy's ports are `!override`n to two loopback TCP ports, which also drops the prod `0.0.0.0:443/udp` (verified in the config output).

## Runbook commands

- The password change uses interactive `\password cp` (client-side SCRAM, nothing in history or `ps`). Good.
- The restore loop gives `pg_restore --clean --if-exists --no-owner` fixed database names from a literal list, each paired with its own dump, with all consumers stopped. It is destructive by design and documented as such. Fine.
- Route seeding (`busybox cp -R` into `nginx_routes`, then `nginx -t` before reload) copies files verbatim, so an operator should seed only worker-generated `*.conf` files. `nginx -t` catches syntax errors only. Info, no change required.
- The drain check before takeover (`temporal workflow list --query 'ExecutionStatus="Running"'`) is a read-only command. Good.

## Findings

```
[R2-SEC-1] severity: low
where: control-plane-go/infra/caddy/Caddyfile:13-14; docs/superpowers/runbook/prod-compose.md:20,148
problem: The claim "Caddy writes no access log, so stream tickets are never recorded" is wrong.
  Without a `log` directive Caddy still emits `http.log.error` for every failed proxied request.
  That entry includes the full request URI, query string included. When the API is down,
  restarting or timing out, a `GET /logs/deployments/:id/stream?ticket=...` lands in
  `docker logs caddy` with the ticket in clear. The API never saw that request, so the ticket
  is still unconsumed and valid for up to 60 s. Spec §5 says tickets are never logged. Only
  people who can read container logs are exposed, hence low.
evidence: throwaway Caddy with the real Caddyfile, upstream unreachable:
  {"level":"error","logger":"http.log.error","msg":"dial tcp: lookup api ...","request":{...
   "host":"api.t.test:28443","uri":"/logs/deployments/d1/stream?ticket=TICKETSECRET",
   "headers":{"Authorization":["REDACTED"],"Cookie":["REDACTED"],...}}, "status":502}
  (Authorization and Cookie are redacted by Caddy; the query string is not.)
fix: Add to the Caddyfile global options block (verified on caddy:2.11.9-alpine; the error log then shows
  "uri":"/logs/deployments/d/stream?ticket=REDACTED&x=1"):
      log {
          format filter {
              request>uri query {
                  replace ticket REDACTED
              }
          }
      }
  Then correct the comment and runbook lines 20/148: "the default log redacts ?ticket=".
```

```
[R2-SEC-2] severity: low (reasoned from Docker's documented behaviour; not reproducible on Docker Desktop/macOS)
where: docs/superpowers/runbook/prod-compose.md:8; control-plane-go/.env.production.example:22;
  control-plane-go/docker-compose.prod.yml (edge / cp_net have no IPv6)
problem: The runbook and the example tell the operator to publish AAAA records. Neither `edge`
  nor `cp_net` has IPv6, so Docker serves the [::]:80/443 bindings with docker-proxy, which
  forwards to Caddy's IPv4 address with the bridge gateway as the source. Caddy then sets
  X-Forwarded-For to that gateway for every IPv6 client, and the API, which correctly trusts
  only .2, keys all IPv6 clients into one bucket. A few bad logins from any IPv6 address then
  return 429 on /auth/login and /auth/refresh for every IPv6 user (denial of service against
  login). The same collapse hits the stream-ticket limiter and tenant apps.
evidence: compose config shows no `enable_ipv6` on any network. requestClientKey keys on the
  right-most untrusted XFF entry (ratelimit.go:148-156), which here is the gateway address.
fix: Either recommend only A records until IPv6 is set up (simplest), or enable IPv6 on the
  network Docker uses for Caddy's port mappings. For example, `enable_ipv6: true` with a ULA
  subnet on `edge`, plus `gw_priority` on Caddy's edge attachment so the mappings target it.
  Native ip6tables DNAT then preserves the client's v6 address (the API already keys v6 by /64).
  The Verifier can confirm on a Linux host with `curl -6` and the API's request log.
```

```
[R2-SEC-3] severity: low
where: control-plane-go/infra/caddy/Caddyfile:21-25 (edge_tls snippet), :36-42 (APP_HOST)
problem: There is no HSTS on the API and APP hosts. A user's first `http://app...` visit is
  redirected, but an on-path attacker can strip that and serve a fake UI. The UI keeps the JWT
  and refresh token in localStorage and posts passwords, so a stripped first visit hands both
  over. The SPA also has no `X-Content-Type-Options` or `frame-ancestors`/`X-Frame-Options`
  (clickjacking of the dashboard).
evidence: Caddy sends no Strict-Transport-Security by default; the Caddyfile has no `header` directive.
fix: In `(edge_tls)` add `header Strict-Transport-Security "max-age=31536000"`. Do not use
  includeSubDomains or preload if APP_HOST/API_HOST share a parent with SERVICE_BASE_DOMAIN,
  because tenant apps are plain HTTP. In the APP_HOST site add
  `header { X-Content-Type-Options nosniff; Content-Security-Policy "frame-ancestors 'none'" }`
  (a full CSP can come later). Alternatively, backlog it alongside tenant TLS.
```

### Info (no action required)
- Host/SNI mismatch (SNI `app`, Host `api`) is routed by Host. Both are our own HTTPS sites, so this is harmless. `servers { strict_sni_host on }` in the global options would refuse it if you want strictness.
- Docker Engine 28 also blocks pre-28 direct routing from L2 neighbours to **unpublished** container IPs (Redis without a password, Temporal gRPC without auth, the plain-HTTP API on `edge`). That makes the runbook's 28.0 requirement more important than its loopback-only justification at line 6 suggests. Consider adding one sentence there.
- Caddy runs as uid 0 inside the container, with only NET_BIND_SERVICE, a read-only rootfs and no-new-privileges. Acceptable. A non-root variant would need `sysctls: net.ipv4.ip_unprivileged_port_start=0` plus a `user:`.
- `CADDY_TLS_ISSUER` is deliberately absent from the example (defaults to `acme`), so an operator won't copy `internal` into production by accident. Good.

## RESULT

RESULT: FINDINGS (low 3)

**APPROVE.** SEC-1 and SEC-2 are resolved, SEC-4 and SEC-5 are addressed, and SEC-3 is backlogged. The Caddy edge does what the user decision asks: only 80/443 are public, the API and nginx are unpublished, the redirect works despite the catch-all, there is no plain-HTTP path to the API or UI, and TRUSTED_PROXIES is a /32 that nothing else can take. R2-SEC-1 is a short, verified Caddyfile fix and worth taking now, since the current comment makes a false security claim. R2-SEC-2 and R2-SEC-3 can be fixed now or backlogged.
