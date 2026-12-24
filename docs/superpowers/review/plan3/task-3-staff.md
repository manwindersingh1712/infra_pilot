# Plan 3 Task 3 (production compose): Staff review

Commit: `415fa0e` (build: production compose with Temporal on Postgres).
Files: `control-plane-go/docker-compose.prod.yml`, `control-plane-go/.env.production.example`, `control-plane-go/scripts/smoke-prod.sh`, `docs/superpowers/runbook/prod-compose.md`, `docs/superpowers/review/backlog.md`.
Reviewer: Staff engineer, 2026-12-23.

## What I ran

- `go build -p 2 ./... && go vet -p 2 ./...` in `control-plane-go/`: OK. The commit has no Go changes, so I did not run golangci-lint.
- `bash -n scripts/smoke-prod.sh` with `/bin/bash` 3.2.57 (the macOS default): OK.
- `SMOKE_CONFIG_ONLY=1 scripts/smoke-prod.sh` (Compose v5.5.1): `CONFIG_OK`. Containers are `cp-prodsmoke-*`, networks `cp-prodsmoke_net` and `cp-prodsmoke_default`, all 7 volumes carry the `cp-prodsmoke_` prefix, and the published ports are only 127.0.0.1:18080/18081/15001/18233. The base `temporal_data` volume is dropped because nothing uses it any more.
- `docker compose -p cfgcheck -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production config`: I ran this with a temporary copy of the example file, deleted it afterwards and checked it was gone. Without that copy, config fails because `env_file: .env.production` is required, which is the intended behaviour. The merged result:
  - nginx publishes `*:80->80` only. Its volumes are nginx.conf:ro, default.conf:ro and `nginx_routes`:ro.
  - postgres, redis, clickhouse and temporal publish no ports.
  - The registry publishes 127.0.0.1:5001 and temporal-ui 127.0.0.1:8233.
  - The worker depends on migrate (completed_successfully), temporal (healthy), nginx, redis and clickhouse (started).
  - The api depends on migrate (completed_successfully), redis and clickhouse.
  - migrate depends on postgres (healthy).
- I read the code paths the compose relies on:
  - `config.str` (empty value means default)
  - `checkLegacyVolumeRoot`, `legacyDir`, `removeLegacyData`
  - `runtime/nginx.go` (reload is `docker exec <NGINX_CONTAINER> nginx -s reload`)
  - `cmd/migrate` and `db.Migrate`/`MarkBaseline`
  - `db.Connect` (one ping, no retry)
  - host-wide docker calls (`docker ps` is filtered by `cp.serviceId` label, so the smoke worker cannot touch dev containers)

## Binding carry-forwards

| Carry-forward | Status | Evidence |
|---|---|---|
| decisions.md 2026-12-23: isolated smoke, dev stack untouched | Met | Uses `-p cp-prodsmoke`, its own container_name, network, ports and builder, and passes the config isolation proof (above). |
| STAFF-R2-1 nginx `ports: !override ["80:80"]`; `!reset`/loopback for postgres, redis, clickhouse, registry, temporal | Met | prod.yml:24,33,39,49-50,83. The registry stays on loopback with a stated reason (host daemon push/pull). |
| STAFF-R2-2 worker `depends_on` nginx; runbook "restart the worker after recreating nginx" | Met | prod.yml:182-183, runbook:54-60. See STAFF-7 for `restart: true`. |
| buildx config at `/root/.docker` | Met | prod.yml:167 (`worker_docker_config`). The worker image has no `USER`, so HOME is /root. |
| `LEGACY_VOLUME_ROOT=""` or a same-path bind | Met in effect, but the comment is wrong | See STAFF-6. |
| Metrics addrs | Met | prod.yml:118,146 (0.0.0.0, not published). |
| `NGINX_CONTAINER` matches the nginx name | Met | prod.yml:154 `cp_nginx` = base `container_name`. The smoke overrides both (smoke:94,104). |
| Hardening (`read_only`, `cap_drop ALL`, `no-new-privileges`) | Met for api, worker, migrate | The worker runs as uid 0, so it owns the root-owned named volumes and the Linux `root:docker 0660` socket without DAC_OVERRIDE. Writable paths are `/work`, `/root/.docker`, `/routes` and a `/tmp` tmpfs. |
| ClickHouse password wired into the server and api/worker | Met | prod.yml:38 (`:?` required), 122-123, 150-151. The image rewrites `users.d` from the env on every start, so rotation is just edit and restart. |
| Postgres credentials from env | Met | prod.yml:22-23 (`:?`), and every DATABASE_URL interpolates them. The first-init-only caveat is in the env example and runbook:95. |

## Compose semantics

- `!override` on nginx `ports`/`volumes` is correct. A plain list would have kept the base `127.0.0.1:80` and the `./infra/nginx/conf.d` bind, and `!reset` alone would publish nothing. Replacing the `conf.d` bind with two file binds plus the routes volume is right: `nginx.conf` includes `conf.d/*.conf` and `conf.d/routes/*.conf`, and only `default.conf` lives in `conf.d`.
- Sharing the `nginx_routes` volume (worker rw at `/routes`, nginx `:ro` at `conf.d/routes`) works with the reload path. The worker writes into its own mount and then `docker exec cp_nginx nginx -s reload` makes nginx read the same volume.
  - This replaces the plan text's `./infra/nginx/conf.d/routes:/routes` bind. The deviation is justified: a root worker without DAC_OVERRIDE cannot write a host directory owned by the login user.
  - The cost is that existing route files do not follow the switch (STAFF-3).
- The `migrate` one-shot is gated with `service_completed_successfully` plus `restart: "no"`.
  - On every `dcp up`, compose starts the exited container again and goose skips applied versions.
  - `dcp up -d api` also pulls in migrate.
  - On a host reboot the daemon restarts api/worker directly with no gating. They crash-loop until Postgres answers, which `unless-stopped` covers. That is acceptable.
- Temporal auto-setup with `DB=postgres12` and the default `DBNAME=temporal`/`VISIBILITY_DBNAME=temporal_visibility` creates both databases in the same Postgres instance as `control_plane`.
  - This works because `POSTGRES_USER` is the image's superuser, so it has CREATEDB.
  - auto-setup also runs `update-schema` on every start, so patch upgrades within 1.29.x are covered.
  - Retention is auto-setup's 24h default, which is in the backlog as low. I agree with that.
  - The healthcheck (`temporal operator namespace describe -n default` with `TEMPORAL_ADDRESS=temporal:7233`) gates on the namespace existing, and that is the right readiness signal for the worker.
- The postgres healthcheck has a first-boot race (STAFF-1).

## Findings

```
[STAFF-1] severity: medium
where: control-plane-go/docker-compose.prod.yml:26
problem: The postgres healthcheck can report healthy during first-boot init. migrate then hits the restart gap and fails, and with it `dcp up` (api and worker never start).
evidence: `pg_isready` without `-h` uses the Unix socket. On a fresh volume the postgres entrypoint runs a temporary server with
  `-c listen_addresses=''` (socket only) while it creates POSTGRES_DB, then stops it and starts the real server.
  A probe in that window (`-d control_plane` already exists by then) passes. migrate connects over TCP to postgres:5432,
  and `db.Connect` pings once with no retry (internal/db/db.go:41-46), so it exits 1. `restart: "no"` plus
  `service_completed_successfully` then fails the whole `up`. The race is intermittent and the Verifier's single smoke run may not hit it.
fix: test: ["CMD-SHELL", "pg_isready -h 127.0.0.1 -U \"$$POSTGRES_USER\" -d control_plane"]. The temporary init server does
  not listen on TCP, so the probe only passes for the real server.
```

```
[STAFF-2] severity: medium  (Engineer open question 1; owner: user decision, Engineer implements)
where: control-plane-go/docker-compose.prod.yml:124-127; runbook prod-compose.md:14
problem: The API publishes plain HTTP on 0.0.0.0:8080. Passwords, refresh tokens and bearer tokens cross the network in clear text.
  Docker-published ports also bypass host firewalls such as ufw/firewalld (DOCKER chain), so "firewall it" is not a mitigation an operator can count on.
evidence: The plan text has "8080:8080". However, the example sets `CORS_ORIGINS=https://app.example.com`: an https UI cannot call
  http://host:8080 (mixed content), so a TLS terminator is required anyway, and once it exists the public 8080 is only an exposure.
fix: Publish "127.0.0.1:8080:8080" and say in the runbook that a host TLS proxy (Caddy/nginx) forwards to it.
  - With the default userland proxy, the API sees the bridge gateway (e.g. 172.18.0.1) as the peer, so TRUSTED_PROXIES must be
    that gateway's /32 when the proxy sets X-Forwarded-For. Document how to read it (`docker network inspect control-plane_default`).
  - If the user wants to keep the plan text, leave the backlog item as it is (medium) and state the firewall bypass in the runbook.
```

```
[STAFF-3] severity: medium
where: docs/superpowers/runbook/prod-compose.md:23-52, 84, 88-90
problem: The runbook covers only a fresh VM. Bringing up an existing host (dev/Plan 2 stack or a Node-era database) with the
  overlay hits three silent failures that it does not mention. The overlay keeps project `control-plane` and reuses
  `cp_pgdata`/`clickhouse_data`/`registry_data`, so this is the natural upgrade path.
evidence:
  (a) Routes now live in the new `nginx_routes` volume, which starts empty. The route files under
      infra/nginx/conf.d/routes are not copied, and the worker's startup reconcile only reattaches networks (cmd/worker/main.go:195-198),
      so every running app answers 404 until it is redeployed. Line 84 ("Route files are regenerated by deploys") is true but does not warn about this.
  (b) Postgres keeps the password from first init (`cp` for a dev/Node volume). A fresh hex POSTGRES_PASSWORD makes migrate,
      temporal and api fail auth. Line 95 covers rotation "after the first start" but not this case.
  (c) Workflows in the dev Temporal (SQLite, `temporal_data`) do not move to the Postgres Temporal. In-flight deploys and
      teardowns are lost unless they are drained first.
  (d) "see the cutover runbook" (line 48) names no file. The baseline steps are in docs/superpowers/release-note-plan1.md step 5.
fix: Add a short "From an existing host" section:
  - drain (no running workflows in the Temporal UI);
  - `ALTER USER cp PASSWORD '<new>'` (or keep `cp` until then);
  - copy the routes in with `docker run --rm -v control-plane_nginx_routes:/r -v "$PWD/infra/nginx/conf.d/routes":/s:ro alpine cp -a /s/. /r/`
    (or redeploy every service);
  - `dcp run --rm migrate status` and then `baseline` if needed, linking release-note-plan1.md.
  Alternatively, state at the top that the runbook is fresh-VM only and move the rest to the Task 4 docs.
```

```
[STAFF-4] severity: low
where: control-plane-go/scripts/smoke-prod.sh:120-128, 145
problem: Teardown removes the deployed app only through the API. If DELETE fails, the host-daemon-created resources outlive
  `down -v` because they carry no compose label: container `cp-<depId>`, volume `cp-vol-<serviceId>` for managed types, and
  network `cp-proj-<projectId>`, whose removal fails while the container is attached.
evidence: DELETE can fail when the API is dead (e.g. a crash is what triggered cleanup), and when the access token has expired.
  The token is issued once at register (line 211) and lasts 15 minutes. SMOKE_DEADLINE_SECONDS raised past about 13 minutes
  means the cleanup DELETE gets 401. Line 126 only warns.
fix: After the API attempt, fall back to the daemon:
  `docker ps -aq --filter label=cp.serviceId=$SERVICE_ID | xargs docker rm -f`, then `docker volume rm cp-vol-$SERVICE_ID`
  and the network rm. Optionally log in again in cleanup to get a fresh token.
```

```
[STAFF-5] severity: low
where: control-plane-go/scripts/smoke-prod.sh:57-59
problem: Re-running after a crash is not fully safe or self-explaining. The guard checks only containers. If a previous run left
  `cp-prodsmoke_*` volumes (e.g. a SIGKILL followed by `docker rm -f`, or the `down` without -v at line 141), the next run reuses
  `cp-prodsmoke_cp_pgdata`, which was initialised with the old random password. migrate/temporal then fail auth with an error that
  does not point at the cause. When the guard fires, it says "remove it" without saying how.
evidence: Lines 57-58 run `docker ps -aq --filter label=...project=$P` only. POSTGRES_PASSWORD is regenerated every run (line 73).
fix: Also check `docker volume ls -q --filter label=com.docker.compose.project=$P`. In both refusals print the exact command:
  `docker compose -p $P down -v --remove-orphans`, plus the builder rm.
```

```
[STAFF-6] severity: low
where: control-plane-go/docker-compose.prod.yml:157-160; runbook prod-compose.md:90
problem: `LEGACY_VOLUME_ROOT: ""` does not disable the feature, although both the comment ("Empty disables") and the runbook
  ("feature off") say it does.
evidence: internal/config/config.go:80-85: `str()` returns the default for an empty or blank value, so LegacyVolumeRoot is
  "/tmp/cp-volumes" (config.go:184). It behaves as "off" only because the worker's /tmp is a tmpfs: the directory never exists,
  so `dirExists` is false and `os.OpenRoot` returns ErrNotExist. Removing the tmpfs, or mounting anything at /tmp, silently re-enables it.
fix: Either set a path that is guaranteed absent and say so (e.g. `LEGACY_VOLUME_ROOT: /nonexistent/cp-volumes`), or make the
  config honour an explicitly empty value (os.LookupEnv). Correct the comment and the runbook line either way.
```

```
[STAFF-7] severity: low
where: control-plane-go/docker-compose.prod.yml:182-183
problem: `depends_on: nginx: {condition: service_started}` orders startup but does not restart the worker when compose recreates
  nginx. The runbook's upgrade line (`git pull && dcp up -d --build`, runbook:52) recreates nginx whenever its service definition
  changes, and every app then answers 502 until someone runs the manual restart.
evidence: Compose restarts dependants on a dependency recreate only with `restart: true` (Compose 2.17+, and the overlay already needs 2.24.4).
fix: Add `restart: true` under the worker's nginx dependency. Keep the runbook line for `docker restart cp_nginx` and similar cases outside compose.
```

```
[STAFF-8] severity: low
where: control-plane-go/docker-compose.prod.yml:59-85
problem: Temporal shares Postgres's default `max_connections=100` with the API and worker pools, and nothing caps its pools.
evidence: auto-setup's config template defaults `SQL_MAX_CONNS` to 20 per store. The single binary runs frontend, history, matching
  and worker, each with a default and a visibility store, so under load it can open well over 100 connections and hit
  "sorry, too many clients already" alongside pgx pools from api, worker and migrate. A light smoke test will not show this.
fix: Set `SQL_MAX_CONNS: "10"` and `SQL_MAX_IDLE_CONNS: "5"` on temporal, or raise Postgres `max_connections` (`command: ["postgres", "-c", "max_connections=200"]`).
```

```
[STAFF-9] severity: low  (Engineer open question 2)
where: docs/superpowers/review/backlog.md:398
problem: The upgrade item does not say that Temporal server upgrades must go one minor version at a time with the schema update
  at each step: 1.29 -> 1.30 -> 1.31 -> 1.32 -> 1.33, not 1.29 -> 1.33 directly.
evidence: This is Temporal's documented upgrade policy. The item reads as a single jump to server 1.33.
fix: Add: "switch to temporalio/server:1.29.x plus an admin-tools schema job first (same version), then step through each minor."
  I accept auto-setup 1.29.7 for now.
```

```
[STAFF-10] severity: low
where: docs/superpowers/runbook/prod-compose.md:86
problem: The restore instruction cannot be followed as written, and it is incomplete.
evidence: `pg_restore -U ... -d control_plane --clean` has no input: it needs `dcp exec -T postgres pg_restore ... < control_plane-<ts>.dump`.
  It also restores only control_plane. Restoring it without temporal and temporal_visibility from the same timestamp leaves
  Temporal holding workflows for deployments that the restored rows no longer match.
fix: Give the full command for each database. Say to restore all three from the same night with api, worker and temporal stopped.
```

```
[STAFF-11] severity: low
where: control-plane-go/.env.production.example:10,13; runbook prod-compose.md:29
problem: The placeholder `generate-with-openssl-rand-hex-24` is accepted for POSTGRES_PASSWORD and CLICKHOUSE_PASSWORD. Unlike
  JWT_SECRET, which the config refuses (config.go:75), a forgotten edit initialises Postgres with a password that is public in the
  repo. Compose network only, hence low.
fix: In runbook step 2 add `! grep -n 'generate-with\|example.com' .env.production` (or the same check in a tiny preflight) before `dcp up`.
```

## Engineer's open questions

1. **API on public plain HTTP.** Medium, STAFF-2. Owner: the user decides and the Engineer implements. I recommend loopback plus a host TLS proxy now, because an https UI needs TLS anyway. Otherwise it stays in the backlog as medium with the firewall-bypass note in the runbook.
2. **auto-setup 1.29.7 now vs server 1.33 + admin-tools.** Accept 1.29.7 for this task, with the backlog item kept at medium and STAFF-9 added. Switching now would add a schema-job service and a second image for no functional gain at this stage.
3. **`migrate up` on every `up`.** Accept. On a Node-era DB the failure mode is safe:
   - migration 00001 fails at `CREATE TYPE "DeploymentStatus"` inside its own transaction, so it rolls back;
   - api and worker do not start, and `dcp up` exits non-zero;
   - `MarkBaseline` copes with a `goose_db_version` table left by the failed `up` (internal/db/migrate.go:222-235), so `dcp run --rm migrate baseline` followed by `up` recovers.
   The runbook could quote the error text so operators recognise it (folded into STAFF-3).
4. **New committed smoke script.** Accept. decisions.md allows it, and it is well built:
   - `set -euo pipefail`;
   - an EXIT trap with INT/TERM going to exit 130;
   - a project-name regex and a dev-name denylist;
   - dev-port and in-use checks;
   - a config isolation proof before anything starts;
   - `down -v` guarded by a volume-prefix check;
   - a throwaway env file with umask 077;
   - it runs on macOS bash 3.2 (verified) and only uses GNU/BSD-common tools (`xargs -r` is accepted by both).
   STAFF-4 and STAFF-5 are the remaining robustness gaps.

## Runbook: can someone bring prod up from it alone?

On a fresh VM, yes, with the fixes for STAFF-1 (otherwise the first `up` can fail intermittently) and STAFF-2 (TLS). It covers the order of services, checks, migrations, the Temporal UI tunnel, backups, `ENV_ENCRYPTION_KEY` backup (step 1 and the Backups section), not running `down -v`, and the nginx/worker restart. It does not yet cover an existing host or a Node-era database (STAFF-3), and the restore steps are incomplete (STAFF-10).

RESULT: CHANGES REQUESTED (critical 0, high 0, medium 3, low 8)
