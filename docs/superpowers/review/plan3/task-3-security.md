# Plan 3 Task 3 (production compose): Security review

Commit: `415fa0e` (build: production compose with Temporal on Postgres)
Files: `control-plane-go/docker-compose.prod.yml`, `control-plane-go/.env.production.example`, `control-plane-go/scripts/smoke-prod.sh`, `docs/superpowers/runbook/prod-compose.md`, `docs/superpowers/review/backlog.md`.
Reviewer: Security. Date: 2026-12-23.

## Tools

```
$ gitleaks git --redact --log-opts=415fa0e^!        # from the repo root
INF 1 commits scanned.
INF scanned ~28804 bytes (28.80 KB) in 49.3ms
INF no leaks found
```

- govulncheck / gosec: not run. The commit changes no Go file (`git show --stat --format= 415fa0e | grep -c '\.go$'` = 0) and no dependency.
- npm audit: not run (`cp-ui/package.json` unchanged).
- `SMOKE_CONFIG_ONLY=1 control-plane-go/scripts/smoke-prod.sh`: `CONFIG_OK`. Container names all `cp-prodsmoke-*`, networks `cp-prodsmoke_net cp-prodsmoke_default`, all 7 volumes `cp-prodsmoke_*`, published `127.0.0.1:18080 127.0.0.1:18081 127.0.0.1:15001 127.0.0.1:18233`. The mktemp dir was removed afterwards (no `cp-prodsmoke.*` left in `$TMPDIR`). No container was started.

## Merged prod config (checked by hand)

`docker compose -f docker-compose.yml -f docker-compose.prod.yml -f <override pointing env_file at the temp copy> --env-file <temp copy of .env.production.example> config --format json` (the temp copy is deleted; the override was needed because `env_file: .env.production` is resolved against the project dir and that file does not exist in the repo, which is correct).

| Service | Published | Hardening |
|---|---|---|
| api | **0.0.0.0:8080** -> 8080 | read_only, cap_drop ALL, no-new-privileges, distroless nonroot |
| nginx | **0.0.0.0:80** -> 80 | none (stock image; expected) |
| registry | 127.0.0.1:5001 -> 5000 | none |
| temporal-ui | 127.0.0.1:8233 -> 8080 | none |
| postgres, redis, clickhouse, temporal, migrate, worker | none | migrate/worker: read_only, cap_drop ALL, no-new-privileges |

- Credentials: `POSTGRES_PASSWORD`, `POSTGRES_USER` and `CLICKHOUSE_PASSWORD` in the merged config come from the env file; the base file's `cp`/`cp` and empty ClickHouse password do not leak through (`${VAR:?}` replaces them; a missing or empty value aborts `config`). Temporal gets the same Postgres credentials. No service still uses a dev default credential.
- Networks: postgres, redis, clickhouse, temporal, registry, api, worker, migrate are on the compose `default` network only; nginx is on `cp_net` only (plus project networks at runtime). Tenant containers run on `cp-proj-<id>` networks, so they cannot reach Redis (no password), Temporal gRPC (no auth), Postgres, ClickHouse or the `0.0.0.0:9090/9091` metrics listeners. Good.
- Temporal UI is loopback-only; Temporal gRPC is unpublished. Good.
- `.env.production` is ignored (`control-plane-go/.gitignore:3:.env.*`), only the example is whitelisted; `.dockerignore` excludes `**/.env.*`, so the env file never enters the build context. Good.
- Images: `temporalio/auto-setup:1.29.7`, `temporalio/ui:2.61.0` pinned by tag; base still has `clickhouse/clickhouse-server:latest` (backlogged, low). Accepted.

## Engineer's deviations: security verdicts

- Isolated smoke via `scripts/smoke-prod.sh`: acceptable, see "Smoke script review" below. No path reaches dev objects.
- Registry on `127.0.0.1:5001` without auth: accepted as backlogged (low); see SEC-4 for a Docker version note.
- Routes in a named volume (`nginx_routes`, worker rw, nginx ro): good; removes the host bind and the uid coupling.
- Tag pins for Temporal images: acceptable (digest pinning backlogged).
- One-shot `migrate`: good (read_only, cap_drop, nonroot, no ports).
- `${VAR:?}` credentials, hex-only passwords: good, but see SEC-2 (placeholders pass the check).
- Worker `LEGACY_VOLUME_ROOT=""`, `/root/.docker`, `/work` volumes, tmpfs `/tmp`: fine. The worker's hardening flags are real but do not bound it: with the Docker socket it is root on the host (spec §12, documented in the compose and runbook). Accepted.
- API `8080:8080` plain HTTP: not acceptable as a default, see SEC-1. Answer to the open question: publish the API only on loopback (or not at all) and front it with a TLS proxy; never publish the plain-HTTP API publicly.

## Findings

```
[SEC-1] severity: medium
where: control-plane-go/docker-compose.prod.yml:124-127 (runbook docs/superpowers/runbook/prod-compose.md:14)
problem: The production API is published as plain HTTP on every host interface. Login/register
  passwords, 15-min bearer tokens, 30-day refresh tokens, `GET /services/:id/env?reveal=true`
  plaintext env values and SSE stream tickets all cross the network unencrypted. The "put a TLS
  proxy in front" note does not make the plain port go away: with a proxy in front the API is still
  reachable directly on :8080, bypassing the proxy (and, if TRUSTED_PROXIES is set to the proxy, the
  direct path is simply keyed by peer, so no forgery, but credentials still travel in clear). Docker
  publishes ports through its own iptables chains (DOCKER/DOCKER-USER), so a host firewall rule
  (ufw/firewalld INPUT) that the operator believes closes 8080 does not.
evidence: merged config: `api: ports=["0.0.0.0:8080->8080"]`; compose comment "Plain HTTP on every
  interface: put a TLS-terminating proxy in front (runbook)". No TLS terminator exists in the compose.
fix: Default to `ports: ["127.0.0.1:8080:8080"]` (the runbook's `curl -s localhost:8080/readyz`
  keeps working) and document the host TLS proxy (Caddy/nginx on 443 -> 127.0.0.1:8080). Note in the
  runbook and the example that a host proxy reaching a published port appears to the API as the
  compose network's bridge gateway (e.g. 172.18.0.1; both docker-proxy and the iptables path
  source the connection from it), so set TRUSTED_PROXIES to that exact /32 after checking the peer
  in the API's request log. Pin the compose default network's subnet if you rely on that address. Alternatively add a TLS proxy service on the compose network and drop the API's
  `ports` entirely (the backlog item already describes this). Either way update backlog line 401 to
  record the decision.
```

```
[SEC-2] severity: low
where: control-plane-go/.env.production.example:10,13
problem: The example ships non-empty placeholder passwords. `${POSTGRES_PASSWORD:?}` and
  `${CLICKHOUSE_PASSWORD:?}` only reject unset/empty values, so an operator who copies the example
  and forgets to edit it gets Postgres and ClickHouse running with a publicly known password
  (`generate-with-openssl-rand-hex-24`). Postgres is a superuser role (SEC-3). Unlike JWT_SECRET
  (refused by config.go:75 placeholderSecrets) and ENV_ENCRYPTION_KEY (fails base64 decode), nothing
  refuses these. Impact is limited because neither port is published.
evidence: merged config with the unedited example renders `POSTGRES_PASSWORD` and
  `CLICKHOUSE_PASSWORD` set to the placeholder; `config` exits 0.
fix: Leave both empty in the example (`POSTGRES_PASSWORD=` / `CLICKHOUSE_PASSWORD=` with the
  `openssl rand -hex 24` hint in the comment above), so `${VAR:?}` stops `docker compose` until a
  value is filled in. Same for JWT_SECRET/ENV_ENCRYPTION_KEY is optional (they are already refused).
```

```
[SEC-3] severity: low
where: control-plane-go/docker-compose.prod.yml:22-23, 68-69, 103, 119, 147
problem: One Postgres role serves everything: the `postgres` image makes POSTGRES_USER a superuser,
  and the API, worker, migrate and Temporal all connect with it. An SQL injection or a compromised
  API process gets superuser (e.g. `COPY ... TO PROGRAM` = command execution in the postgres
  container, read/write of the temporal databases). The API also receives POSTGRES_USER/
  POSTGRES_PASSWORD and the worker JWT_SECRET via `env_file: .env.production` though neither needs
  them (all of the env file is injected into both).
evidence: merged `api.environment` keys include `POSTGRES_PASSWORD, POSTGRES_USER` next to
  `DATABASE_URL`; temporal uses `POSTGRES_USER: ${POSTGRES_USER}`.
fix: Backlog (not blocking): an init script creating a non-superuser app role (owner of
  control_plane only) and a separate temporal role; keep the superuser for migrate/bootstrap only.
  Optionally split the env file (or list explicit `environment:` keys) so each service gets only
  its own secrets.
```

```
[SEC-4] severity: low
where: control-plane-go/docker-compose.yml:19 (registry), docker-compose.prod.yml:42-44, 91-92;
  runbook prod-compose.md:3
problem: The production design relies on `127.0.0.1:` port bindings for two unauthenticated
  services (registry push/pull, Temporal UI with terminate/signal/reset actions). On Docker Engine
  before 28.0, hosts on the same L2 segment could reach container ports published on 127.0.0.1 by
  routing packets addressed to 127.0.0.1 at the host (moby fix in 28.0, "published ports on
  loopback are reachable from the LAN"). On a cloud VM with shared L2 neighbours that would expose an
  unauthenticated registry (image poisoning of tenant apps) and the Temporal UI.
evidence: runbook states only "Compose v2.24.4 or newer"; no Docker Engine minimum.
fix: Add "Docker Engine 28.0 or newer" to the runbook requirements (and the existing backlog item on
  registry auth). No compose change needed.
```

```
[SEC-5] severity: info (no action required)
where: control-plane-go/scripts/smoke-prod.sh:63-108 vs 150; 211; 113
problem/notes:
  - The mktemp dir (mode 0700) holding the generated secrets is created at line 63 but the EXIT trap
    is installed at line 150; a failure in between (e.g. disk full on the heredoc) leaves the dir
    behind. Throwaway secrets in a 0700 dir: negligible. Moving `trap cleanup EXIT` right after the
    mktemp (cleanup already tolerates empty SERVICE_ID/TOKEN) would close it.
  - The throwaway register password (line 211) and bearer token (line 113) are passed in curl argv,
    visible to other local users via `ps`. Smoke-only, random, short-lived: acceptable.
  - `config.json` (line 155) contains every resolved secret (env_file values are inlined by
    `compose config`); it is written after `umask 022` but inside the 0700 mktemp dir and removed on
    exit. Fine.
```

No other findings. nginx (`0.0.0.0:80`, plain HTTP for tenant apps) is the intended public listener; tenant TLS is out of scope for this task.

## Smoke script review (`control-plane-go/scripts/smoke-prod.sh`)

Checked for anything that could hit dev objects or leak secrets:

- Project name: regex `^[a-z][a-z0-9-]{2,30}$` plus an explicit refusal of `control-plane|controlplane|cp`; refuses to run if the project already has containers. Ports: numeric-checked, refused if a dev port, refused if in use. These values are the only ones interpolated into the generated YAML, so no YAML injection.
- Isolation proof before anything starts: project name, no `cp_*` container names, no `cp_net`, every volume `${P}_*`, every published port loopback and not a dev port. Verified by running it.
- Secrets: generated with `openssl rand` inside a bash heredoc (no process argv), written under `umask 077` into a `mktemp -d` dir (0700); passed to compose as a path (`--env-file`, `env_file`), never as values. Nothing read from `control-plane*/.env*`. Printed output: container names, networks, volumes, ports, `readyz`, selected `worker up` fields (`level,msg,taskQueue,temporal,routesDir`), namespace name/state, hardening flags. No secret is echoed. On failure it tails `up.log` and service logs, which carry no secrets (Go API/worker never log them; spec §5).
- Teardown: `buildx rm` and `docker rm -f` / `volume rm` are scoped to `${P}-builder`; `down -v --rmi local` runs only after re-checking every project-labelled volume carries the `${P}_` prefix (else plain `down`); `--rmi local` removes only the project's untagged build images; `docker network rm cp-proj-$PROJECT_ID` and the `rmi` grep use IDs the smoke API itself returned (`localhost:$REG_PORT/$SERVICE_ID:`); `rm -rf "$TMP"` only on a mktemp-created path, set before the trap exists. `set +e` in cleanup, original exit code preserved, INT/TERM routed through the EXIT trap. No unsafe `rm`.
- Shared host daemon: the smoke worker uses the host Docker socket (as in prod). Its host-global operations are DB-driven (reattach nginx to its own projects, `docker ps --filter label=cp.serviceId=<its own id>`); the managed-port allocator (`docker ps --format {{.Ports}}`) is off (`EXPOSE_MANAGED_PORTS=false`). Nothing in the worker prunes or reconciles containers it does not own, so the dev stack is not touched.

## RESULT

RESULT: FINDINGS (medium 1, low 3, info 1)

**REQUEST CHANGES**: SEC-1 (bind the API to loopback by default / front with TLS; document TRUSTED_PROXIES for that setup). SEC-2 is a two-line fix worth taking in the same round. SEC-3 and SEC-4 can go to the backlog/runbook; SEC-5 needs no action.
