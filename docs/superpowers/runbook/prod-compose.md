# Runbook: production compose (single VM)

Files: `control-plane-go/docker-compose.yml` (base) + `control-plane-go/docker-compose.prod.yml` (overlay) + `control-plane-go/.env.production` (yours, never committed). Needs Docker Engine with Compose v2.24.4 or newer (`!reset`/`!override`; checked with v5.5.1). Run every command from `control-plane-go/`. Shorthand used below:

```bash
alias dcp='docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production'
```

## What runs where

| Service | Listens on the host | Notes |
|---|---|---|
| nginx | `0.0.0.0:80` | Tenant apps at `http://<serviceId>.<SERVICE_BASE_DOMAIN>/` (wildcard DNS). Route files live in the `nginx_routes` volume, written by the worker. |
| api | `0.0.0.0:8080` | Plain HTTP. Put a TLS-terminating proxy in front and, if it forwards `X-Forwarded-For`, set `TRUSTED_PROXIES` to that proxy's address only. Read-only rootfs, all caps dropped. |
| worker | none | Mounts `/var/run/docker.sock`: root-equivalent on the host (spec §12). Read-only rootfs, all caps dropped; writable: `/work` (clones), `/root/.docker` (buildx builder list), `/routes`, `/tmp`. |
| registry | `127.0.0.1:5001` | Loopback on purpose: the worker's `docker push` and app image pulls run in the host daemon, which reaches the registry through this port. |
| temporal-ui | `127.0.0.1:8233` | No authentication. SSH tunnel only (below). |
| postgres, redis, clickhouse, temporal | none | Compose network only. Temporal stores its data in the shared Postgres (`temporal`, `temporal_visibility` databases). |
| migrate | none | One-shot `migrate up`; the API and worker start only after it exits 0. |

Metrics: the API on `:9090` and the worker on `:9091` inside the compose network only (not published).

## First bring-up

1. `cp .env.production.example .env.production && chmod 600 .env.production`, then fill in every value (the secrets ship empty; `dcp config` refuses to run until the Postgres and ClickHouse passwords are set, and the API/worker refuse an empty `JWT_SECRET` or `ENV_ENCRYPTION_KEY`):
   - `POSTGRES_PASSWORD`, `CLICKHOUSE_PASSWORD`: `openssl rand -hex 24` (hex: the password goes into `DATABASE_URL` unescaped).
   - `JWT_SECRET`, `ENV_ENCRYPTION_KEY`: `openssl rand -base64 32`. Store `ENV_ENCRYPTION_KEY` in your password manager now; without it stored env vars and managed-DB passwords cannot be decrypted.
   - `CORS_ORIGINS`, `SERVICE_BASE_DOMAIN`, `TRUSTED_PROXIES` as described in the file.
2. `dcp config >/dev/null && echo CONFIG_OK` (a missing required value fails here, before anything starts).
3. `dcp up -d --build`. Order: postgres (healthy) -> migrate (exits 0) and temporal (auto-setup creates its databases and the `default` namespace, then healthy) -> api, worker.
4. Check:
   ```bash
   dcp logs migrate | tail -3                      # goose: no migrations to run / OK lines
   curl -s localhost:8080/readyz                   # {"ok":true}
   dcp logs worker | grep -m1 '"msg":"worker up"'
   dcp exec temporal temporal operator namespace describe -n default
   ```

## Migrations

`migrate` runs `migrate up` on every `dcp up`; goose skips applied versions. To run it by hand (for example `status`):

```bash
dcp run --rm migrate status
dcp run --rm migrate up
```

A database that came from the Node era must be baselined first (`dcp run --rm migrate baseline`, see the cutover runbook). Until then `migrate up` fails and the API and worker do not start, which is the intended safe failure.

## Upgrades

`git pull && dcp up -d --build`. Compose recreates what changed; migrate runs before the new API and worker start.

## After recreating nginx, restart the worker

nginx joins each project's network only during a deploy. A recreated `cp_nginx` (config change, image update, `dcp up` that touched it) is on `cp_net` alone and every app answers 502 until its next deploy. The worker reattaches nginx to every running project's network at startup (STAFF-1), so:

```bash
dcp up -d nginx && dcp restart worker
```

## Temporal UI (SSH tunnel)

The UI is bound to `127.0.0.1:8233` on the server and has no login. From your machine:

```bash
ssh -N -L 8233:127.0.0.1:8233 <user>@<server>
# then open http://localhost:8233
```

Never publish it on a public interface. gRPC (7233) is not published at all; use `dcp exec temporal temporal ...` for CLI work.

## Backups

Run nightly and copy off the host:

```bash
ts=$(date +%F)
dcp exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -Fc control_plane' > control_plane-$ts.dump
dcp exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -Fc temporal' > temporal-$ts.dump
dcp exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -Fc temporal_visibility' > temporal_visibility-$ts.dump
```

Also back up: `.env.production` (above all `ENV_ENCRYPTION_KEY`), and, if you need them, the `registry_data` volume (images can be rebuilt by redeploying), the managed services' `cp-vol-<serviceId>` volumes (`docker run --rm -v cp-vol-<id>:/v:ro -v "$PWD":/b alpine tar czf /b/cp-vol-<id>.tgz -C /v .`) and `clickhouse_data` (historical logs). Route files are regenerated by deploys.

Restore `control_plane` with `pg_restore -U "$POSTGRES_USER" -d control_plane --clean` into a stopped-API stack (`dcp stop api worker`).

## Node-era managed-DB data (cutover only)

The worker reads `LEGACY_VOLUME_ROOT` itself but the HOST daemon bind-mounts the directory it names, so the path must be the same inside and outside the worker. The overlay sets `LEGACY_VOLUME_ROOT: "off"`, which disables the legacy copy and purge (an empty value is not "off": it means the default `/tmp/cp-volumes`). For a cutover from a Node host, add to the worker in a local override `LEGACY_VOLUME_ROOT: /tmp/cp-volumes` and the volume `- /tmp/cp-volumes:/tmp/cp-volumes`, and drop it again once every managed service has redeployed.

## Rules

- `.env.production` is never committed (`.gitignore` ignores `.env.*`; only `.env.production.example` is tracked). Check with `git check-ignore -v control-plane-go/.env.production`.
- Changing `POSTGRES_PASSWORD` after the first start does not change the database user's password: run `ALTER USER` in Postgres first, then update the file and `dcp up -d`.
- Do not run `down -v` on this project: it deletes the database, the registry and every log.
- To test the overlay on a workstation that runs the dev stack, use `scripts/smoke-prod.sh`: it runs an isolated project (`cp-prodsmoke`) with its own names, ports, network and volumes.
