# Runbook: production compose (single VM)

Files: `control-plane-go/docker-compose.yml` (base) + `control-plane-go/docker-compose.prod.yml` (overlay) + `control-plane-go/.env.production` (yours, never committed) + `control-plane-go/infra/caddy/` (Caddyfile, Caddy image with the built UI). Run every command from `control-plane-go/`; the Caddy image is built from `../cp-ui`, so check out the whole repository.

Requirements:
- **Docker Engine 28.0 or newer.** The registry and the Temporal UI are published on `127.0.0.1` only and have no authentication. Before Engine 28.0, hosts on the same L2 segment could reach ports published on 127.0.0.1 (fixed in moby 28.0), which on a cloud VM with shared L2 neighbours exposes both. Engine 28 also stops L2 neighbours from routing straight to **unpublished** container IPs (Redis without a password, Temporal gRPC, the plain-HTTP API on `edge`), which matters even more. Check with `docker version --format '{{.Server.Version}}'`.
- Docker Compose v2.24.4 or newer (`!reset`/`!override`; checked with v5.5.1).
- DNS: **A records only (no AAAA) until IPv6 is enabled** for `API_HOST`, `APP_HOST` and a wildcard `*.<SERVICE_BASE_DOMAIN>` (tenant apps), pointing at the VM. The compose networks are IPv4-only, so Docker forwards IPv6 connections through its userland proxy and every IPv6 client reaches Caddy (and the API's rate limiter) as the bridge gateway: one IPv6 client spraying bad logins would lock every IPv6 user out of `/auth/login`. Enabling IPv6 on the edge network is in the backlog. Ports 80 and 443 (TCP, plus 443/UDP for HTTP/3) open to the internet: Caddy gets the Let's Encrypt certificates over them on first start.

Shorthand used below:

```bash
alias dcp='docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production'
```

## What runs where

| Service | Listens on the host | Notes |
|---|---|---|
| caddy | `0.0.0.0:80`, `0.0.0.0:443` (+ `443/udp`) | The only public listener. `https://API_HOST` -> api:8080; `https://APP_HOST` serves the built cp-ui (baked into the image, `VITE_API_BASE=https://API_HOST`); any other host over plain HTTP -> nginx:80 (tenant apps). Let's Encrypt certificates, kept in the `caddy_data` volume. The API and APP hosts send `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains`: tenant apps are plain HTTP) and `X-Content-Type-Options: nosniff`; the UI also sends `Content-Security-Policy: frame-ancestors 'none'`. UI caching: `/assets/*` (hashed bundles) `immutable` for a year with no SPA fallback (a missing chunk is a 404), `index.html` and client routes `no-cache`. No access log; the error log (failed proxied requests) is kept, and a global log filter rewrites `?ticket=` to `ticket=REDACTED` in every entry (stream tickets travel in the query string). Read-only rootfs, all caps dropped except `NET_BIND_SERVICE`. Fixed address `<EDGE_NET_PREFIX>.2` on the internal `edge` network. |
| nginx | none | Tenant apps at `http://<serviceId>.<SERVICE_BASE_DOMAIN>/` through Caddy (wildcard DNS). Route files live in the `nginx_routes` volume, written by the worker. |
| api | none | Reached only by Caddy over the `edge` network. `TRUSTED_PROXIES` is Caddy's /32 and `CORS_ORIGINS` is `https://APP_HOST` (both set by the compose file), so rate limits key on the real client. Read-only rootfs, all caps dropped. |
| worker | none | Mounts `/var/run/docker.sock`: root-equivalent on the host (spec §12). Read-only rootfs, all caps dropped; writable: `/work` (clones), `/root/.docker` (buildx builder list), `/routes`, `/tmp` (a `noexec` tmpfs). Carries the pinned Railpack CLI (`/usr/local/bin/railpack`) and its mise (`/opt/railpack/mise-<ver>`); see "Railpack toolchain". Run one worker per `BUILD_WORKDIR` (`/work/builds`): the startup sweep removes the `detect-*` preview dirs there. |
| registry | `127.0.0.1:5001` | Loopback on purpose: the worker's `docker push` and app image pulls run in the host daemon, which reaches the registry through this port. Requires a login (htpasswd, `REGISTRY_USER`/`REGISTRY_PASSWORD`; see "Internal registry authentication"). |
| registry-auth | none | One-shot before the registry: writes the htpasswd file (bcrypt) from `REGISTRY_USER`/`REGISTRY_PASSWORD` into the `registry_auth` volume. No network, no capabilities. |
| temporal-ui | `127.0.0.1:8233` | No authentication. SSH tunnel only (below). |
| postgres, redis, clickhouse, temporal | none | Compose network only. Temporal stores its data in the shared Postgres (`temporal`, `temporal_visibility` databases). |
| migrate | none | One-shot `migrate up`; the API and worker start only after it exits 0. |

Metrics: the API on `:9090` and the worker on `:9091` inside the compose network only (not published).

## First bring-up

1. `cp .env.production.example .env.production && chmod 600 .env.production`, then fill in every value (the secrets ship empty; `dcp config` refuses to run until the Postgres and ClickHouse passwords are set, and the API/worker refuse an empty `JWT_SECRET` or `ENV_ENCRYPTION_KEY`):
   - `POSTGRES_PASSWORD`, `CLICKHOUSE_PASSWORD`: `openssl rand -hex 24` (hex: the password goes into `DATABASE_URL` unescaped).
   - `JWT_SECRET`, `ENV_ENCRYPTION_KEY`: `openssl rand -base64 32`. Store `ENV_ENCRYPTION_KEY` in your password manager now; without it stored env vars and managed-DB passwords cannot be decrypted.
   - `REGISTRY_USER` (e.g. `infrapilot`) and `REGISTRY_PASSWORD`: `openssl rand -hex 24` (16 to 72 printable characters, no spaces). The worker refuses to start outside development without them.
   - `GITHUB_*`: optional, leave commented out for the first start. The stack runs without them; private repositories and deploy on push come later with `github-app.md` "Production App".
   - `API_HOST`, `APP_HOST`, `ACME_EMAIL`, `SERVICE_BASE_DOMAIN` as described in the file. `CORS_ORIGINS` and `TRUSTED_PROXIES` are set by the compose file; do not set them here.
2. `dcp config >/dev/null && echo CONFIG_OK` (a missing required value fails here, before anything starts).
3. `dcp up -d --build`. Order: postgres (healthy) -> migrate (exits 0) and temporal (auto-setup creates its databases and the `default` namespace, then healthy) -> api, worker, caddy.
4. Check:
   ```bash
   dcp ps -a migrate                               # Exited (0)
   curl -s https://$API_HOST/readyz                # {"ok":true} (valid Let's Encrypt certificate)
   curl -sI https://$APP_HOST/ | head -1           # HTTP/2 200
   dcp logs worker | grep -m1 '"msg":"worker up"'
   dcp logs worker | grep -E -m2 'internal registry (login ok|refuses anonymous requests)'   # both lines
   dcp exec temporal temporal operator namespace describe -n default
   dcp logs caddy | grep -i 'certificate obtained'  # one line per host on the first start
   ```
   If Caddy logs ACME errors, check the DNS records and that 80/443 reach the VM. Let's Encrypt rate-limits failed attempts, so fix the cause before restarting it repeatedly.

## Railpack toolchain

Repos without a Dockerfile are built with Railpack. The worker image pins both binaries in `cmd/worker/Dockerfile`:

- `railpack` at `ARG RAILPACK_VERSION` (0.46.2), installed by `scripts/install-railpack.sh`, which checks the asset against the release's `checksums.txt` and against `RAILPACK_SHA256_AMD64`/`RAILPACK_SHA256_ARM64` pinned in the Dockerfile (both must match). Both binaries take their arch from `TARGETARCH`. The BuildKit frontend `ghcr.io/railwayapp/railpack-frontend:v<same version>@sha256:<digest>` (tag plus the pinned `railpackFrontendDigest`) is pulled by the builder at build time; config refuses a `RAILPACK_VERSION` other than the built-in pin, so leave it unset. The worker refuses to start when `railpack --version` is not exactly `RAILPACK_VERSION`.
- mise at `ARG MISE_VERSION` (2026.12.12, the version Railpack pins), checked against `MISE_SHA256_AMD64`/`MISE_SHA256_ARM64` (from that mise release's `SHASUMS256.txt`). At startup the worker links `/tmp/railpack/mise/mise-<ver>` to `/opt/railpack/mise-<ver>` (`RAILPACK_MISE_BIN`), so Railpack never downloads mise and `/tmp` stays `noexec` (the compose file states `noexec,nosuid,nodev,size=1g` for the worker's `/tmp`). The link directories must be owned by the worker and not group/other writable, or the worker refuses to start. A worker outside development without `RAILPACK_MISE_BIN` logs a WARN: Railpack would then download mise unverified.

A wrong version or a missing binary stops the worker at startup with the fix in the message (`dcp logs worker`). Bumping Railpack: re-read its `core/mise/version.txt`, then change these together and rebuild with `dcp up -d --build`:

- `cmd/worker/Dockerfile`: `ARG RAILPACK_VERSION`, `RAILPACK_SHA256_AMD64`/`RAILPACK_SHA256_ARM64` (the `*-unknown-linux-musl.tar.gz` lines of the release's `checksums.txt`), `ARG MISE_VERSION` (both stages) and `MISE_SHA256_AMD64`/`MISE_SHA256_ARM64` (the `linux-{x64,arm64}-musl.tar.gz` lines of that mise release's `SHASUMS256.txt`);
- `defaultRailpackVersion` and `railpackFrontendDigest` (the index digest from `docker buildx imagetools inspect ghcr.io/railwayapp/railpack-frontend:v<ver>`) in `internal/config/config.go`, and `build.RailpackMiseVersion` in `internal/worker/build/toolchain.go`;
- `RAILPACK_MISE_BIN` in `docker-compose.prod.yml`;
- the docs that quote the versions: `.claude/CLAUDE.md` (env list and dev install command), `scripts/smoke-worker.sh` (hint), this runbook, and the record in `review/plan4/`;
- a security re-read of the new Railpack source: grep it for `os.Getenv`, `os.LookupEnv` and urfave `Sources:` and check every environment variable it reads is either denied for `prepare` (Plan 4 Task 6 `prepareDenied`) or harmless (v0.46.2: `RAILPACK_VERBOSE` turns on debug logs that print `GITHUB_TOKEN`); that mise still runs with a closed env (`core/mise/mise.go`) and `prepare` starts no other subprocess; that the `--env` name charset (`core/app/environment.go` `FromEnvs`) still matches `railpackEnvName`; and that the frontend still requires every plan secret (`buildkit/build_llb/build_graph.go`; the worker supplies exactly `plan.secrets`).

`go test ./internal/config/ ./cmd/worker/` checks that the Dockerfile, the Go constants and the compose value agree and that every hash is 64 hex digits; the image build fails on a wrong hash.

Optional `RAILPACK_GITHUB_TOKEN` in `.env.production`: a GitHub token with **no scopes** (a fine-grained token with public read-only access). It is meant for `railpack prepare` only, as `GITHUB_TOKEN` (Plan 4 Tasks 4/6 wire it in); mise's GitHub version lookups are rate limited without it (60 requests/hour per IP). It is never a build arg, a build secret or a container variable. Every command the worker runs gets an allow-listed environment (`PATH`, `HOME`, `TMPDIR`, locale, proxy, CA and Docker client variables; git its own list), so neither the token nor `DATABASE_URL`, `ENV_ENCRYPTION_KEY` or the other worker secrets reach `docker`, `docker buildx` or `railpack`; only `prepare` gets the token, as `GITHUB_TOKEN`. It is a secret: never logged, `LogValue` shows only `railpackGitHubTokenSet`.

### Build-time variables (what to tell users)

A service's variables reach Dockerfile and Railpack builds as BuildKit secrets, never as build args or image layers (legacy `nodejs`/`nextjs`/`react` services do not build at all since Plan 4 Task 13 step 5: a deploy answers 409 `builder_removed` until the service is converted, see "Upgrading to Plan 4" below). Railpack mounts them for its own steps (see below for which names). **Unlike Railway, variables are not build args: a Dockerfile's `ARG KEY` stays empty** (a Railway Dockerfile that does `ARG NEXT_PUBLIC_API_URL` then `RUN npm run build` builds without an error here and bakes in an empty value). A Dockerfile must ask for each one in the `RUN` step that needs it:

```dockerfile
# syntax=docker/dockerfile:1
# expose it as an env var for this step only (our BuildKit, v0.35.2, supports env=)
RUN --mount=type=secret,id=NPM_TOKEN,env=NPM_TOKEN npm ci
# or read the file
RUN --mount=type=secret,id=NPM_TOKEN \
    NPM_TOKEN="$(cat /run/secrets/NPM_TOKEN)" npm ci
```

A plain `ARG`/`ENV` never sees the value. Values a build bakes into its output (`NEXT_PUBLIC_*`, `VITE_*`) end up in the image and are visible to anyone who loads the app. BuildKit does not invalidate a cached `RUN` step when only a secret changes; a Dockerfile that needs that can declare `ARG secrets-hash` before the step (the worker passes `--build-arg secrets-hash=<HMAC of the values it supplies>`; checked on BuildKit v0.35.2 in the Task 6 Verifier run: the hyphenated ARG reruns the step when a value changes, and an undeclared `secrets-hash` prints no "build-arg not consumed" warning). Once declared, the HMAC (never a value) is recorded in the pushed image history (`ARG secrets-hash=…`, `RUN |1 secrets-hash=…`), so anyone who can read the image can tell whether a variable changed between two images. Variable names that would steer `railpack prepare` on the worker (`PATH`, `DOCKER_*`, `LD_*`, `GIT_*`, most `RAILPACK_*`, … see `prepareDenied`), and names with a character Railpack's `--env` parser cannot read (anything outside `[A-Za-z0-9_+-]`, such as `.`), are not given to Railpack (a worker warning names the key). Railpack mounts only the secrets in its plan, and a name never given to `prepare` is not in the plan, so **Railpack's build steps do not get it either** (unless the repo's `railpack.json` lists it under `secrets`); only a Dockerfile build and the running container do. Every name the plan lists (each `--env` name, the worker's `RAILPACK_BUILD_CMD`/`RAILPACK_START_CMD` included, and each `railpack.json` `secrets` entry) is a required secret: buildx gets exactly those, and a `railpack.json` secret the service has no variable for fails the deploy with `detect_failed` naming the key. Values written into build output that lands in a shared Dockerfile cache mount can be read by another tenant's Dockerfile build until the backlog "builder isolation" item lands, and so can the cached layers of a secret-using Dockerfile step (BuildKit does not key a secret mount on its value: another user building the same base, Dockerfile and context reuses them; Task 6 SEC-5); do not tell users cache mounts or build layers are private. Build, push and builder errors are scrubbed of variable values of 8 bytes or more and the token; shorter values are not masked.

### Worker egress (input to the FS-6 host firewall)

Builds need outbound HTTPS. The host egress firewall (FS-6, before the first VM deploy) is therefore a deny of private ranges and cloud metadata, not an allow-list. What the build path reaches:

- `railpack prepare` (worker container, through mise): `mise-versions.jdx.dev` (mise's versions host for `latest`/`ls-remote`), `mise.jdx.dev` (mise's own version check: expected and harmless, Railpack's env allows no self-update), `raw.githubusercontent.com` (aqua registry and plugin metadata), `github.com`, `api.github.com`, `objects.githubusercontent.com` / `release-assets.githubusercontent.com` (version lookups), and the language version indexes mise queries (`nodejs.org`, `go.dev`, `www.python.org`, `static.rust-lang.org`, `cache.ruby-lang.org`, `repo.maven.apache.org`, `dotnetcli.blob.core.windows.net` and similar, depending on the repo's languages).
- BuildKit (`cp-builder` container): `ghcr.io` and `pkg-containers.githubusercontent.com` (the Railpack frontend and base images), `mcr.microsoft.com`/`docker.io` when a plan uses those images, plus each language's package registry (`registry.npmjs.org`, `pypi.org`/`files.pythonhosted.org`, `proxy.golang.org`, `crates.io`/`static.crates.io`, `rubygems.org`, `repo.maven.apache.org`, `packagist.org`, `api.nuget.org`, `hex.pm`, ...) and the mise download hosts above.
- Clones: the repo hosts users enter (public HTTPS on any port). Task 6a: before every clone the worker resolves the host (5 s bound) and refuses it, non-retryable `repo_host_forbidden`, when any address is loopback, private, CGNAT, link-local/metadata, ULA, multicast or reserved (IPv4-mapped and embedded forms included), or is IPv6 outside `2000::/3`; git is then pinned to the checked address (`http.curloptResolve`), connects directly (`http.proxy=`) and does not follow HTTP redirects (`http.followRedirects=false`). A host that redirects its git endpoints (for example a moved self-hosted instance) must be entered under its final URL; GitHub and gitlab.com renames keep working (they serve the old path's git endpoints without a redirect). The pin needs git 2.37 or later: the worker refuses to start on an older git (worker image: Alpine git 2.52). The worker ignores proxy variables for git (a proxy would resolve the host itself and skip the pin); proxied egress, if ever needed, must go through a filtering proxy that refuses private and metadata ranges itself (FS-6 egress firewall).
- Image build of the worker itself: `github.com` (railpack and mise releases) and the Alpine mirrors.

**Full build logs stay off in production until this firewall exists** (Plan 4 Task 7, Task 6a SEC-5). BuildKit egress (`RUN curl http://169.254.169.254/...`, `ADD http://10.x/...`) is not covered by the clone guard, and a full build log would make the answers readable. The worker's `BUILD_LOGS` defaults to on only with `APP_ENV=development`, and config refuses `BUILD_LOGS=true` with any other `APP_ENV`: do not try to set it in `.env.production`. Production runs in **summary mode** instead (the worker logs `build logs: summary mode` at startup): each build attempt writes one `[info] Build output is turned off on this server; only hints and the failure reason are shown.` line, the hints Infra Pilot wrote or matched, and the `[error]` sentence (fixed text, code in brackets), so users see why a deployment failed. The API (with `APP_ENV=production`) also serves only build lines starting `[info] `, `[hint] ` or `[error] `. The full reason and stderr stay in the Temporal UI (`deploy-<deploymentId>`) and the worker log. Lifting the gate (`BUILD_LOGS_EGRESS_FIREWALL=confirmed` on worker and API) is a CTO decision at the FS-6 firewall task; the criteria (firewall live for buildkitd, prepare and tenants; SEC-Q1 closed; a smoke probe; the stream-cap fix; Security sign-off) are in decisions.md "Plan 4 Task 7 rulings", ruling 5.

## Internal registry authentication

Plan 4 P2-7 fix round (SEC-1). The registry holds every tenant's built images. An image service makes the host daemon pull a reference the tenant chose, and a public registry the tenant controls can answer with a redirect to `127.0.0.1:5001/<another service>/...`; the daemon follows it. So the registry requires a login and the worker uses three docker client configs (`DOCKER_CONFIG`, in a 0700 temp dir the worker creates at startup and removes on shutdown):

- **tenant**: a config with no credentials (`{"auths":{"cp-no-credentials.invalid":{}}}`; not `{}`, with which the docker CLI falls back to the platform credential store). Every image-service pull uses it (the deploy's pull, the run and the pre-deploy command), so a redirect to the registry is answered 401.
- **registry**: `config.json` (0600) with the registry login only; `docker push` and pulls of `REGISTRY_HOST` images.
- **operator**: the worker's own config; buildx, managed-database images and `PROBE_IMAGE` pulls.

The tenant and registry configs pin `DOCKER_HOST` to the current context's endpoint (unix, ssh or npipe; a tcp endpoint with TLS material is refused, so set `DOCKER_HOST` explicitly for one). Never put the registry login in the daemon's `daemon.json`, `/etc/docker/certs.d` or a containerd `hosts.toml`: daemon-wide credentials would be sent for the tenant's redirected pull too.

Before every image-service pull the worker checks that the registry refuses an anonymous request. If it answers one, the deployment fails without a retry (`image_services_unavailable`, build log: "Image services are turned off on this server until its internal registry requires authentication.") and the worker logs an ERROR. At startup the worker logs in (`internal registry login ok`; a refused login is fatal outside development, a WARN in development) and logs whether anonymous requests are refused.

**Upgrading an existing host** (before this release the registry had no login): add `REGISTRY_USER` and `REGISTRY_PASSWORD` to `.env.production`, then `dcp up -d --build`. registry-auth writes the file, the registry and the worker are recreated with it; images already in `registry_data` stay. Check the two worker lines above, and `curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:5001/v2/` on the host answers `401`.

**Changing the password**: edit it in `.env.production`, `dcp up -d` (registry-auth rewrites the file, the worker is recreated with the new value), then `dcp restart registry` (the registry reads the file at start).

**Never `docker login` into the worker's own docker config** (the operator config: `~/.docker` of the user running `go run ./cmd/worker`, or the prod `worker_docker_config` volume), not for Docker Hub's rate limit, not for ghcr.io (review RR-1). buildx runs in that context and BuildKit pulls a tenant Dockerfile's `FROM` images with its logins, so a tenant could build `FROM` your private images. The registry login lives only in the worker's own registry config; a login for base images waits for the backlog item "buildx with a no-login docker config".

**New development machine (fresh clone)**: the registry cannot start until its htpasswd file exists (the bind mount has `create_host_path: false`). Before the first `docker compose up -d` in `control-plane-go/`: put `REGISTRY_USER=infrapilot` and `REGISTRY_PASSWORD=<openssl rand -hex 24>` in `control-plane-go/.env` (next to `DATABASE_URL` and `ENV_ENCRYPTION_KEY`), run `go run ./cmd/migrate registry-htpasswd` (writes `infra/registry/auth/htpasswd`, 0600, git-ignored), then `docker compose up -d`. The rollout below is only for a stack that was started before registry authentication.

**Development stack rollout** (a separate, approved step; the dev `cp_registry` is recreated, its images stay in its volume):

> **Until this rollout is done, never run a bare `docker compose up -d` in `control-plane-go/`** (review RR-4). The base compose file now starts the registry with authentication and bind-mounts `infra/registry/auth/htpasswd` with `create_host_path: false`: without that file a bare `up` fails with `bind source path does not exist` and leaves the old `cp_registry` running; with the file but without the worker's credentials, the registry is recreated with auth and every build push and built-image pull fails. Name the services instead (`docker compose up -d postgres redis clickhouse nginx temporal`), and do not write the htpasswd file except in step 3 below. **Never `docker compose down -v`**: the `registry_data` volume holds every built image (and the database and logs volumes go with it).

1. Stop the dev worker (Ctrl-C on `go run ./cmd/worker`). Record what runs and what the registry holds (the registry is still open, so the catalog needs no login):

   ```bash
   cd control-plane-go
   test ! -e infra/registry/auth/htpasswd || echo "htpasswd already exists: check who wrote it"
   # Every cp-* app container and every cp_* infra container (cp_registry is the only one that may change).
   docker ps --filter name='^cp[-_]' --format '{{.Names}} {{.ID}} {{.Status}}' | sort > /tmp/cp-before-ps.txt
   curl -s 'http://127.0.0.1:5001/v2/_catalog?n=1000' > /tmp/cp-before-catalog.json
   # A bind mount has no .Name, so print the volume name or the bind source of each mount.
   docker inspect -f '{{range .Mounts}}{{.Type}}:{{if .Name}}{{.Name}}{{else}}{{.Source}}{{end}} {{end}}' cp_registry   # volume:control-plane_registry_data
   ```
2. Add `REGISTRY_USER=infrapilot` and `REGISTRY_PASSWORD=<openssl rand -hex 24>` to `control-plane-go/.env` (in development the worker only WARNs without them, and image services are then refused).
3. `go run ./cmd/migrate registry-htpasswd` (writes `infra/registry/auth/htpasswd`, mode 0600, git-ignored; the password is never printed). `test -s infra/registry/auth/htpasswd` must succeed.
4. `docker compose up -d --no-deps registry` (only the registry: recreates `cp_registry` with `REGISTRY_AUTH=htpasswd` and the same `registry_data` volume, and `--no-deps` starts or recreates nothing else); `curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:5001/v2/` answers `401`.
5. Check nothing else changed and the stored images are still served:

   ```bash
   docker ps --filter name='^cp[-_]' --format '{{.Names}} {{.ID}} {{.Status}}' | sort | diff /tmp/cp-before-ps.txt -   # only the cp_registry line differs (new ID); uptimes differ
   docker inspect -f '{{range .Mounts}}{{.Type}}:{{if .Name}}{{.Name}}{{else}}{{.Source}}{{end}} {{end}}' cp_registry   # volume:control-plane_registry_data plus bind:<…>/infra/registry/auth/htpasswd
   # The password is read without echo and passed to curl on stdin (-K -), never in argv.
   read -r -p 'registry user: ' RU; read -rs -p 'registry password: ' RP; echo
   printf 'user = "%s:%s"\n' "$RU" "$RP" | curl -s -K - 'http://127.0.0.1:5001/v2/_catalog?n=1000' > /tmp/cp-after-catalog.json
   unset RP
   diff /tmp/cp-before-catalog.json /tmp/cp-after-catalog.json && echo "catalog unchanged"
   ```

   The app containers (`cp-<deploymentId>`) and the other `cp_*` infra containers keep running: only `cp_registry` was recreated. Then start the worker again and check for `internal registry login ok` and `internal registry refuses anonymous requests`. If the API runs an older build than the worker (a `git pull` since it started), restart the API too (`go run ./cmd/api`), so both run the same build. Redeploy one app and one image service.

**Changing the dev password**: edit `.env`, rerun `go run ./cmd/migrate registry-htpasswd`, then `docker compose restart registry` (the file is bind-mounted; the registry reads it at start), then restart the worker.

**Rollback (development)**: stop the worker, remove the three `REGISTRY_AUTH*` lines and the htpasswd bind mount from a local copy of `docker-compose.yml` (or check out the previous revision), `docker compose -f <that copy> up -d registry`, start the worker (it WARNs and image services are refused while the registry is open). The rollback lasts only until the next `up` of the registry from the repo's `docker-compose.yml` (a bare `docker compose up -d` included), which applies authentication again; to stay rolled back, also move `infra/registry/auth/htpasswd` away, so that such an `up` fails loudly instead. Production has no rollback short of the previous release: the registry must not serve anonymous requests while image services exist.

## Migrations

`migrate` runs `migrate up` on every `dcp up`; goose skips applied versions. To run it by hand (for example `status`):

```bash
dcp run --rm migrate status
dcp run --rm migrate up
```

A database that came from the Node era must be baselined first: `dcp run --rm migrate status`, then `dcp run --rm migrate baseline` (it needs the `_prisma_migrations` table with every Prisma migration finished; `docs/superpowers/release-note-plan1.md`, operator note step 5). Until then `migrate up` fails in migration 00001 (`type "DeploymentStatus" already exists`, rolled back) and the API and worker do not start, which is the intended safe failure.

## Upgrades

`git pull && dcp up -d --build`. Compose recreates what changed; migrate runs before the new API and worker start.

Stop every old worker before starting the new one when a release adds a workflow `GetVersion` change (first one: Plan 4 Task 5, `"build-info"`). A new-version run whose activity lands on an old worker gets the old result shape and fails the deployment (Task 5 review STAFF-2). Compose's single `worker` service already stops the old container before it starts the new one; the risk is a second worker polling the same task queue (a `go run ./cmd/worker` next to the compose worker, or a future scaled deployment): stop it first.

### Upgrading to Plan 4 (convert legacy services)

Plan 4 removed the old Node/Next/React builder. After the upgrade every legacy `nodejs`/`nextjs`/`react` service **cannot deploy until it is converted** to auto-detect (a deploy answers 409 `builder_removed`; its running container keeps serving). A legacy `docker` service keeps building its Dockerfile with the old port rules, unconverted. Right after `dcp up -d --build`, with the `worker` service running (the conversion runs a detect on it and never redeploys):

1. **Backup.** `pg_dump` the `control_plane` database (see "Backups").
2. **Dry run** (the default; it writes only detect runs and their events, converts nothing). The `migrate` service has only `DATABASE_URL`, so pass the key from `.env.production`:

   ```bash
   export ENV_ENCRYPTION_KEY=...   # the value from .env.production
   dcp run --rm -e ENV_ENCRYPTION_KEY migrate convert-services
   ```

   It prints one row per legacy service (id, name, type, detected builder, providers, start command, proposed settings, problems) and each service's "What changes" lines. Services with a problem (repository unreachable, detect failed or timed out, invalid `PORT` variable, invalid settings, no repo URL) are listed and never converted. Each detect is waited for up to 5m15s; after the first `detect_timeout` the command stops ("Is a Go worker running?").
3. **Approve.** Send each owner the list and its "What changes" lines; get their approval.
4. **Apply** only the approved services (one transaction each; never redeploys):

   ```bash
   dcp run --rm -e ENV_ENCRYPTION_KEY migrate convert-services --apply --ids <id1>,<id2>
   ```

   It exits 3 when a named service was not converted (`--apply --all-clean` converts every service without a problem).
5. **Redeploy and compare.** Before, `curl -sI http://<serviceId>.<SERVICE_BASE_DOMAIN>/` and note the status and content type; redeploy each converted service from the UI; run the same `curl -sI` and compare. A converted service whose app ignores `PORT` is routed to the port it listens on, with a warning and a **Set Target port** button; owners click it to make that permanent.

Owners can also convert one service themselves from the **Switch to auto-detect** banner. Then `unset ENV_ENCRYPTION_KEY`.

## After recreating nginx, restart the worker

nginx joins each project's network only during a deploy. A recreated `cp_nginx` is on `cp_net` alone and every app answers 502 until its next deploy. The worker reattaches nginx to every running project's network at startup. When compose recreates nginx (`dcp up` after a config or image change) it restarts the worker itself (`depends_on ... restart: true`). After anything outside compose (`docker restart cp_nginx`, a manual `docker rm`), restart the worker by hand:

```bash
dcp restart worker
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

Also back up, off the host:
- `.env.production`, above all `ENV_ENCRYPTION_KEY`: without it the stored env vars (`"EnvVar"`), the projects' shared variables (`"ProjectVariable"`, always `enc:v1:`) and the generated managed-DB passwords in the dump cannot be decrypted. No key-rotation tool exists; any future rotation must re-encrypt both tables. Keep a copy in a password manager, separate from the dumps.
- the `caddy_data` volume (certificates and ACME account; Caddy can re-issue them, but Let's Encrypt rate limits apply);
- `REGISTRY_PASSWORD` lives in `.env.production`; the `registry_auth` volume is regenerated from it on every `up`.
- not the GitHub App's private key (`/etc/infrapilot/github-app-*.pem`): generate a new one on GitHub instead (`github-app.md`).
- if you need them: the `registry_data` volume (images can be rebuilt by redeploying), the managed services' `cp-vol-<serviceId>` volumes (`docker run --rm -v cp-vol-<id>:/v:ro -v "$PWD":/b alpine tar czf /b/cp-vol-<id>.tgz -C /v .`) and `clickhouse_data` (historical logs). Route files are regenerated by deploys.

### Restore

Restore all three databases from the **same** backup run: `control_plane` alone would leave Temporal with workflows for deployments the restored rows no longer match. Stop everything that uses them first; each database is then dropped and recreated empty before `pg_restore`:

```bash
dcp stop caddy api worker temporal temporal-ui
for db in control_plane temporal temporal_visibility; do
  dcp exec -T postgres sh -c "dropdb -U \"\$POSTGRES_USER\" --if-exists $db && createdb -U \"\$POSTGRES_USER\" $db"
  dcp exec -T postgres sh -c "pg_restore -U \"\$POSTGRES_USER\" -d $db --no-owner" < $db-<ts>.dump
done
dcp up -d
```

`pg_restore` reads the dump from stdin (`< file`). Recreating the database matters: `pg_restore --clean` drops only the objects that are in the dump, so restoring a backup taken before a goose migration would keep the newer tables and types while `goose_db_version` goes back, and the next `migrate up` fails with "already exists". `dropdb` fails while something is still connected: check that the services above are stopped. `dcp up -d` then runs `migrate up`, which reapplies any migration newer than the backup.

A restored managed MySQL volume (`cp-vol-<serviceId>`) must be owned by uid 999 (`mysql`): the container runs without `CHOWN`, so a root-owned copy fails its health check; fix it with a one-off container, e.g. `docker run --rm -v cp-vol-<serviceId>:/v busybox:1.36 chown -R 999:999 /v`.

## From an existing host (dev compose or a Node-era database)

The overlay keeps the compose project `control-plane` and its volumes (`cp_pgdata`, `clickhouse_data`, `registry_data`, `redis_data`), so it can take over a host that ran the dev compose. Some things do not carry over by themselves. In order: steps 1 to 3 before the first `dcp up`, step 4 is the up, step 5 after it:

1. **Drain Temporal and stop the dev processes.** The dev Temporal (SQLite in the `temporal_data` volume) is replaced by Temporal on Postgres; its workflows are not migrated, so an in-flight deploy or teardown would be lost. Stop the host-run API first (no new deploys), then wait until nothing runs:
   ```bash
   docker exec cp_temporal temporal workflow list --query 'ExecutionStatus="Running"'   # must print nothing
   ```
   Then stop the host-run worker. Pending outbox rows are fine: the new worker starts them on the new Temporal. Keep `control-plane_temporal_data` until you are satisfied, then remove it.
2. **Postgres password.** `cp_pgdata` keeps the password it was initialised with (`cp` for a dev or Node volume); a new `POSTGRES_PASSWORD` in the env file does not change it, and migrate, temporal and the API would fail authentication. Keep `POSTGRES_USER=cp` (the existing role) and set the new password in the database before switching, interactively so it stays out of shell history and `ps`:
   ```bash
   docker exec -it cp_postgres psql -U cp -d control_plane
   control_plane=# \password cp
   ```
   Put the same value into `POSTGRES_PASSWORD`. (ClickHouse needs nothing: the image rewrites its users from the env on every start.)
3. **Migrations.** A database already on goose (Go worker era) needs nothing; `migrate up` is a no-op. A Node-era database must be baselined first, see "Migrations" above and `docs/superpowers/release-note-plan1.md` (operator note, steps 3 to 5: take a `pg_dump -Fc` backup first).
4. **Start the stack:** `dcp up -d --build` as in "First bring-up" (the dev containers with the same names are recreated with the production settings). Do this before step 5: compose must create the `control-plane_nginx_routes` volume itself (a `docker run -v` before the first up creates an unlabelled volume and compose then warns "already exists but was not created by Docker Compose"), and step 5 reloads the running `cp_nginx`.
5. **Route files (same `SERVICE_BASE_DOMAIN` only).** Routes now live in the `nginx_routes` volume, which starts empty: every running app answers 404 until it is redeployed. A route file keeps the domain it was rendered with (`server_name <id>.<old SERVICE_BASE_DOMAIN>;`, e.g. `<id>.localhost` on a dev host), so copying helps only when `SERVICE_BASE_DOMAIN` is unchanged. **If the domain changed, do not copy: redeploy every service** (the worker renders the route with the new domain at deploy time). With the same domain, after step 4 copy the existing files in (as root-owned copies, so the worker can replace them) and reload nginx:
   ```bash
   docker run --rm -v control-plane_nginx_routes:/routes -v "$PWD/infra/nginx/conf.d/routes":/src:ro busybox:1.36 cp -R /src/. /routes/
   docker exec cp_nginx nginx -t && docker exec cp_nginx nginx -s reload
   ```
   Or redeploy every service anyway. The worker's startup reconcile reattaches nginx to the running projects' networks.

## Node-era managed-DB data (cutover only)

The worker reads `LEGACY_VOLUME_ROOT` itself but the HOST daemon bind-mounts the directory it names, so the path must be the same inside and outside the worker. The overlay sets `LEGACY_VOLUME_ROOT: "off"`, which disables the legacy copy and purge (an empty value is not "off": it means the default `/tmp/cp-volumes`). For a cutover from a Node host, add to the worker in a local override `LEGACY_VOLUME_ROOT: /tmp/cp-volumes` and the volume `- /tmp/cp-volumes:/tmp/cp-volumes`, and drop it again once every managed service has redeployed.

## Rules

- `.env.production` is never committed (`.gitignore` ignores `.env.*`; only `.env.production.example` is tracked). Check with `git check-ignore -v control-plane-go/.env.production`.
- `dcp restart` does not read a changed `.env.production`; `dcp up -d` does.
- Changing `POSTGRES_PASSWORD` after the first start does not change the database user's password: run `ALTER USER` in Postgres first, then update the file and `dcp up -d`.
- Do not run `down -v` on this project: it deletes the database, the registry and every log.
- Keep the global `log { format filter { request>uri query { replace ticket REDACTED } } }` block in the Caddyfile: without it Caddy's error log records stream tickets (`?ticket=`) in clear. A per-site `log` directive (access log) needs the same filter.
- Editing `infra/caddy/Caddyfile` needs `dcp restart caddy`; changing `API_HOST` needs `dcp up -d --build caddy` (the UI has the API origin built in).
- To test the overlay on a workstation that runs the dev stack, use `scripts/smoke-prod.sh`: it runs an isolated project (`cp-prodsmoke`) with its own names, loopback ports, networks and volumes, and Caddy with its local CA (`CADDY_TLS_ISSUER=internal`) instead of Let's Encrypt.
