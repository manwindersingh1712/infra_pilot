# Plan 3 Task 3 (production compose): Staff review, round 2

Range: `415fa0e..98edf75` (9 commits: STAFF-6 Go change, STAFF-1, STAFF-7, STAFF-8, SEC-2/STAFF-11, Caddy edge, smoke hardening, runbook, backlog).
Reviewer: Staff engineer, 2026-12-23. Round-1 report: `task-3-staff.md`. Binding decision: decisions.md "2026-12-23 Plan 3 Task 3: Caddy fronts the production stack".

## What I ran

- `cd control-plane-go && go build -p 2 ./... && go vet -p 2 ./... && golangci-lint run` (`0 issues.`) and `go test -p 2 -count=1 ./internal/config/ ./internal/workflows/ ./internal/worker/...`: all `ok`, exit 0.
- `SMOKE_CONFIG_ONLY=1 scripts/smoke-prod.sh`: `CONFIG_OK`. Networks `cp-prodsmoke_net`, `_default` and `_edge`; 9 volumes, all with the `cp-prodsmoke_` prefix; published ports only 127.0.0.1:18880/18443/15001/18233.
- `docker compose -p cfgcheck ... config`. I used a temporary `.env.production` made from the example with dummy values. Nothing existed at that path before, and I deleted the file afterwards and checked it was gone. The merged result:
  - edge ipam: subnet `10.253.53.0/28`, gateway `.1`, ip_range `.8/29`;
  - caddy is on `cp_net` and on `edge` at `10.253.53.2`; api is on `default` and `edge`;
  - api `TRUSTED_PROXIES=10.253.53.2/32`;
  - caddy publishes 80/tcp, 443/tcp and 443/udp; the worker's nginx dependency has `restart: true`;
  - caddy builds from `../cp-ui` with `VITE_API_BASE=https://api.example.com`.
- `caddy validate` (image caddy:2.11.9-alpine) passes with `CADDY_TLS_ISSUER=acme` and with `internal`. `caddy adapt` shows:
  - srv0 on :443 has host routes for api and app; srv1 on :80 is the catch-all `reverse_proxy nginx:80`;
  - the TLS policy covers both hosts with an `acme` issuer and the global email.
- A throwaway Caddy container (`--rm`, loopback ports, no compose project, dev stack untouched) with the repo Caddyfile and `internal` issuer:
  - `Host: api.example.com` and `Host: app.example.com` on :80 answer `308 https://<host>/x`. Auto-HTTPS redirects take precedence over the `http://` catch-all.
  - `Host: abc.example.com` on :80 reaches the catch-all (502, since there is no nginx).
  - HTTPS for an unknown host or the bare IP fails the handshake (000), as expected.
  - See STAFF-R2-2 for what the error log recorded.
- Read: the full diff, the merged compose, the smoke script line by line (cleanup paths in particular), the runbook end to end, `cmd/worker/startup.go`, `workflows/{activities,teardown}.go` (every `LegacyVolumeRoot` use), `worker/build/builder.go` (`EnsureBuilder`), `runtime/nginx.go` (route template), cp-ui `package.json`/lockfile (vite 7.3.1 and plugin-react 5.1.2 need Node `^20.19 || >=22.12`), and the round-2 Verifier report (full smoke `SMOKE_OK`).

## Round-1 findings

| Finding | Status | Evidence |
|---|---|---|
| STAFF-1 pg healthcheck races first init | Resolved | prod.yml:39 `pg_isready -h 127.0.0.1 ...`; the temporary init server listens on the socket only. |
| STAFF-2 API on public plain HTTP | Resolved (user decision) | API and nginx publish nothing (prod.yml:61,146); Caddy owns 80/443; `TRUSTED_PROXIES` is Caddy's /32. See STAFF-R2-1 for the IPv6 gap. |
| STAFF-3 existing-host takeover | Mostly resolved | runbook:114-137 covers drain, password, baseline and routes. The route copy has a domain gap and an ordering ambiguity (STAFF-R2-3). |
| STAFF-4 teardown fallback | Resolved | smoke:115-122 removes by label `cp.serviceId` (matches activities.go:390), volume `cp-vol-<id>` (names.go:13) and network `cp-proj-<id>` (smoke:139, after `down` detaches nginx). It re-logs in on 401. The fallback was not exercised (the Verifier run's DELETE succeeded); I read it and it is correct. One nit: STAFF-R2-5. |
| STAFF-5 re-run safety | Resolved | smoke:76-84 also checks volumes and the builder, and prints the exact cleanup commands. |
| STAFF-6 `LEGACY_VOLUME_ROOT=""` not off | Resolved | See "Go change" below. |
| STAFF-7 worker restart on nginx recreate | Resolved | prod.yml:203-207 `restart: true`. |
| STAFF-8 Postgres connection budget | Resolved | prod.yml:34 `max_connections=200` and Temporal pools capped (83-86). Note: pgx defaults to `max(4, NumCPU)` per pool, so api + worker + migrate exceed 140 only on hosts with more than about 45 CPUs. That is acceptable for a single VM. |
| STAFF-9 Temporal minor-by-minor upgrades | Resolved | backlog line for auto-setup. |
| STAFF-10 restore | Resolved | runbook:100-112: all three databases from the same run, stdin redirect, services stopped. A remaining edge case is STAFF-R2-6. |
| STAFF-11 placeholder secrets accepted | Resolved | The example ships empty secrets. `${VAR:?}` fails on empty for the Postgres and ClickHouse passwords, API_HOST, APP_HOST and ACME_EMAIL, and the config refuses an empty JWT_SECRET or ENV_ENCRYPTION_KEY. |

## New design: assessment

**Caddyfile.**
- Site addresses come from env (`{$API_HOST}`, `{$APP_HOST}`), and compose guarantees both are non-empty. `issuer {$CADDY_TLS_ISSUER:acme}` is valid: env substitution with a default happens at parse time, and both values validate.
- The SPA fallback (`try_files {path} /index.html` + `file_server`) is correct (the Verifier's smoke checked `/projects/some-id` -> 200).
- Precedence is correct. The `http://` catch-all only takes port 80 for hosts that have no other site, and the automatic redirects for API_HOST and APP_HOST still win (verified above).
- SSE: `reverse_proxy` flushes `text/event-stream` immediately. Caddy's default server has no write timeout and `reverse_proxy` has no response timeout, so long streams are not cut. `encode` is only on the APP host, so SSE is never compressed. WebSockets are not needed and Caddy would pass them through anyway.
- Caddy replaces any client-supplied `X-Forwarded-For`, because it trusts no upstream proxies.

**Caddy Dockerfile.**
- `node:22.24.0-alpine` satisfies the lockfile's engines.
- `npm ci` uses the committed lockfile, and `--no-audit --no-fund` is fine.
- The `VITE_API_BASE` build arg is checked as non-empty, and compose always passes `https://${API_HOST}`.
- The `.dockerignore` allowlist covers everything `tsc -b && vite build` needs: `tsconfig.node.json` includes `scripts/`, which is allowlisted. It keeps `.env`, `node_modules`, `dist` and the untracked `apps/` out of the context.
- Images are pinned by tag, not digest, which matches the rest of the repo and is in the backlog for temporal.

**Edge network.**
- `.2` is static and outside the `.8/29` dynamic range. libnetwork accepts a static address anywhere in the subnet, and the Verifier's smoke proves it.
- Only api and caddy join `edge`, so nothing else can obtain `.2` without Docker access, which is root anyway.
- Caddy is not on `default`, so it cannot reach postgres, redis or clickhouse. That is good least privilege.
- A subnet clash with an existing Docker network fails visibly at `up` ("Pool overlaps"), and both the env example and the compose comment point at `EDGE_NET_PREFIX`.
- Changing `EDGE_NET_PREFIX` later changes the network config. Current Compose detects the diverged network and recreates it, and older Compose fails visibly on `ipv4_address`. Neither case is silent.
- IPv6 is not handled: STAFF-R2-1.

**Compose merge.**
- `networks: [default, edge]` on api and the `cp_net`/`edge` map on caddy merge as intended.
- `ports: !reset []` on api and nginx and the `restart: true` dependency show up correctly in the merged config.

**Go change (STAFF-6).**
- `legacyVolumeRoot` maps a case-insensitive, trimmed `off` to "". Every consumer handles "":
  - `checkLegacyVolumeRoot` (startup.go:60);
  - `legacyDir` (new guard, activities.go:311), whose only caller is `EnsureVolume`;
  - `removeLegacyData` (teardown.go:259).
- `TestLoadLegacyVolumeRootOff` covers `off`, ` OFF `, a path, and empty (meaning the default).
- `TestLegacyDirDisabledWhenRootEmpty` would fail without the guard: before the fix, root "" cleaned to ".", so the relative and nil cases resolved to `<cwd>/<id>`, which the test creates. It also asserts that `EnsureVolume` only creates the volume. The assertions are specific.
- The docs are not yet updated: STAFF-R2-7.

## Findings

```
[STAFF-R2-1] severity: medium
where: control-plane-go/.env.production.example (Public names block, "Both need DNS A/AAAA records");
       docs/superpowers/runbook/prod-compose.md:8; control-plane-go/docker-compose.prod.yml:251-261
problem: IPv6 clients reach Caddy with the source address of Docker's userland proxy, not their own. All of them then share
  one rate-limit bucket in the API, and the API logs show that one address for every IPv6 client. The env example and the
  runbook tell operators to add AAAA records, so this is the documented setup.
evidence: The compose networks are IPv4-only (no `enable_ipv6`). With Docker's defaults (ip6tables on, userland-proxy on),
  a port published on 0.0.0.0 also listens on [::], and docker-proxy forwards each IPv6 connection to the container's IPv4
  address. The container then sees the bridge gateway as the peer. Caddy sets X-Forwarded-For to that peer, and the API
  trusts Caddy's /32, so every IPv6 client is keyed on the gateway. One client spraying bad logins over IPv6 gets every IPv6
  user 429s on /auth/login and /auth/refresh. That undoes the decision's "rate limits key on the real client" for those users.
  Not exercised: the smoke test reaches Caddy over IPv4 loopback only.
fix: Smallest fix: in the env example and runbook:8, say "A records only (no AAAA) until IPv6 is enabled on the Caddy networks",
  and add a backlog item: `enable_ipv6: true` with a ULA /64 on `edge` and `cp_net` (Docker >= 27 NATs IPv6 natively, so
  docker-proxy is no longer in the path). Then verify that `X-Forwarded-For` carries a v6 client address.
```

```
[STAFF-R2-2] severity: low
where: control-plane-go/infra/caddy/Caddyfile:13-14; docs/superpowers/runbook/prod-compose.md:20,148
problem: "No `log` directive ... stream tickets are never recorded here" is not true. Caddy's error logger (`http.log.error`,
  default logger, written to stdout) records the full request URI, query string included, on every proxy error.
evidence: Throwaway Caddy with the repo Caddyfile, issuer internal, no upstream:
  GET https://api.example.com/logs/deployments/x/stream?ticket=SECRET123 -> 502, and `docker logs` shows
  "uri":"/logs/deployments/x/stream?ticket=SECRET123".
  When the first connect fails (API restarting during an upgrade), the ticket was never consumed and stays valid for up to
  60 s in `docker logs` and in any log shipper. Reading those needs host access, hence low.
fix: Redact in the global options block (verified with caddy:2.11.9-alpine: the same request then logs `?ticket=REDACTED`):
      log {
          format filter {
              request>uri query {
                  replace ticket REDACTED
              }
          }
      }
  Then correct the Caddyfile comment and runbook:20/148 ("access log off; error log redacts ?ticket=").
```

```
[STAFF-R2-3] severity: low
where: docs/superpowers/runbook/prod-compose.md:130-137
problem: Step 4 ("copy the existing route files in") does not restore routing in the usual dev -> prod takeover, and the
  section is ambiguous about when the copy runs relative to `dcp up`.
evidence: (a) Route files carry the base domain they were rendered with (runtime/nginx.go:51 `server_name <id>.<baseDomain>`).
  The files in infra/nginx/conf.d/routes on this host say `server_name <id>.localhost;`. With SERVICE_BASE_DOMAIN=example.com,
  requests for <id>.example.com never match them and fall to default.conf's 404. Copying only helps when SERVICE_BASE_DOMAIN
  is unchanged. Node-era route files may also differ in shape.
  (b) Step 4 says "After `dcp up -d`", but line 137 says to run `dcp up -d --build` after the four steps. An operator who
  follows the steps in order runs the `docker run -v control-plane_nginx_routes:...` before the first up. That creates an
  unlabelled volume, and compose then warns "already exists but was not created by Docker Compose".
fix: Move line 137 between steps 3 and 4 ("3b. dcp up -d --build"). In step 4 say: "Only if SERVICE_BASE_DOMAIN is unchanged;
  otherwise redeploy every service (the route is rendered at deploy time with the new domain)."
```

```
[STAFF-R2-4] severity: low
where: control-plane-go/infra/caddy/Caddyfile:36-43
problem: The UI has no cache policy, and the SPA fallback also covers /assets/*. After an upgrade, browsers that cached the
  old index.html request old hashed chunks. Those chunks are gone from the new image, so Caddy serves index.html for them
  with 200 text/html. The module load fails (MIME type) and users get a blank page until their cache expires.
evidence: The adapted config has no `header` handler. `try_files {path} /index.html` applies to every path. file_server
  sends Last-Modified set to the build time, so browsers use heuristic freshness: 10% of the file's age, which is about a
  day for a UI built 10 days earlier.
fix: Serve the assets without a fallback and with immutable caching, and the shell with no-cache:
    @assets path /assets/*
    header @assets Cache-Control "public, max-age=31536000, immutable"
    handle @assets { file_server }
    handle { header Cache-Control "no-cache"; try_files {path} /index.html; file_server }
```

```
[STAFF-R2-5] severity: low
where: control-plane-go/scripts/smoke-prod.sh:102-113
problem: Two problems in cleanup:
  - It waits up to 120 s for the app containers to disappear even when the DELETE did not return 202 (dead API: code 000).
    The label fallback that actually removes them only runs after that wait.
  - The 401 re-login runs after the rate-limit step has already put this client's login bucket at 429, so in the
    token-expired case it cannot succeed.
  The end state is still correct, because the fallback cleans up, but a failing run takes 2 minutes longer and prints
  misleading output.
evidence: The wait loop at lines 110-113 has no condition on `$code`. The re-login at line 105 goes to /auth/login after
  lines 329-337 deliberately drive it to 429.
fix: Wrap the wait in `if [[ "$code" == 202 ]]`. For the re-login, use /auth/refresh with the refresh token saved at register,
  which has its own bucket, or accept the fallback and drop the re-login.
```

```
[STAFF-R2-6] severity: low
where: docs/superpowers/runbook/prod-compose.md:105-108
problem: `pg_restore --clean --if-exists` into the existing database only drops objects that are in the dump. Restoring a
  backup taken before a goose migration leaves the newer tables, types and columns in place, while `goose_db_version` goes
  back to the old version. The next `dcp up` then fails `migrate up` with "already exists", and nothing starts.
evidence: `--clean` only emits DROP statements for objects contained in the archive.
fix: Recreate each database before restoring:
  `dcp exec -T postgres sh -c 'dropdb -U "$POSTGRES_USER" --if-exists '$db' && createdb -U "$POSTGRES_USER" '$db''`
  followed by `pg_restore -d $db --no-owner < $db-<ts>.dump`. Alternatively, say that restores across a migration need this.
```

```
[STAFF-R2-7] severity: low  (owner: Task 4 docs; tracking only)
where: .claude/CLAUDE.md:206 (and :208 for NGINX_ROUTES_DIR)
problem: The worker env list still reads `LEGACY_VOLUME_ROOT` [/tmp/cp-volumes]. It does not mention that `off` disables the
  legacy copy and purge, or that an empty value means the default. The NGINX_ROUTES_DIR example also still points at
  `<repo>/control-plane/infra/...`, but the infra moved to control-plane-go/.
evidence: grep. The runbook (line 141) is correct.
fix: In Task 4, add "`off` disables; empty = default" and fix the path example.
```

## Runbook: can an operator follow it alone?

- **Fresh VM:** yes. The prerequisites (Engine 28, Compose 2.24.4, DNS before first start, 80/443 open, ACME rate-limit warning), the env steps with a config gate, the bring-up order, the checks (including "certificate obtained"), migrations, upgrades, the nginx/worker restart, the SSH tunnel, backups (all three databases, `.env.production`, `caddy_data`) and restore are all present and accurate. STAFF-R2-1 changes one word of the DNS line.
- **Existing host:** follows in order. The `control-plane` project name and the reused `control-plane_*` volumes are explained, along with the fate of `temporal_data` and how to set the Postgres password without it ending up in history. Step 4 needs the STAFF-R2-3 correction.
- Not verified, but I expect no problem: with an empty `/root/.docker`, `EnsureBuilder` runs `buildx create --name cp-builder --bootstrap`. The docker-container driver should then find and start the existing `buildx_buildkit_cp-builder0` container left by a host-run worker rather than fail. The first deploy after the takeover would show it either way.

RESULT: CHANGES REQUESTED (critical 0, high 0, medium 1, low 6)
