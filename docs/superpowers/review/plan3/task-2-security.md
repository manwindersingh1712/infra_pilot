# Plan 3 Task 2: Security review

Range: `733124e..6636fab` (`bc4894e`, `12d5347`, `6636fab`). Reviewer: Security. Date: 2026-12-23.

## Scope and summary

The diff moves `docker-compose.yml` and `infra/nginx/{nginx.conf,conf.d/default.conf}` to `control-plane-go/`
(content unchanged apart from `name: control-plane` and the removal of the `rabbitmq` and `minio` services and
`minio_data`), adds `infra/nginx/conf.d/routes/*.conf` to `control-plane-go/.gitignore`, adds
`control-plane/FROZEN.md`, fixes a test path and updates two docs.

Net exposure went **down**: RabbitMQ (`5672`, `15672`, `cp/cp`) and MinIO (`9000`, `9001`,
`minioadmin/minioadmin`) were published on `0.0.0.0` and are now gone. Nothing new is published.
`cp_redis` and `cp_temporal` stay on loopback. No secret was committed.

What is left is infrastructure that is still published on all interfaces. This was already logged (backlog
SEC-4 at the P1 gate, and backlog line 373). It is not a regression, but Plan 3 Task 3 as written does not fix it
(SEC-1), so I raise it here so the plan gets amended before Task 3 starts.

Checks done:
- `docker ps` (read only) confirms the live bindings match the compose file.
- `git check-ignore -v` confirms that route files and `.env` are ignored.
- `control-plane-go/.env` is mode 0600. The plan's stale keys (`AMQP_URL`, `S3_*`, `AWS_*`, `LOGS_BUCKET`,
  `PRISMA_CLIENT_ENGINE_TYPE`, `NGINX_ROUTES_DIR`) are gone. I checked key names only and printed no values.
- `node-final` is an annotated tag on `733124e`, and its compose file still has RabbitMQ and MinIO.
- `FROZEN.md` is accurate.

## Tool output

Run from `control-plane-go/`, apart from gitleaks, which ran from the repo root.

```
$ govulncheck ./...            (perl alarm 240, full GOPATH path)
No vulnerabilities found.
exit=0

$ gosec -quiet ./...
internal/runtime/logstream.go:61 - G204 (CWE-78): Subprocess launched with variable
internal/runtime/exec.go:26      - G204 (CWE-78): Subprocess launched with variable
Files: 65  Lines: 10372  Nosec: 6  Issues: 2   exit=1

$ gitleaks git --redact --log-opts=733124e..6636fab
3 commits scanned. scanned ~9303 bytes (9.30 KB). no leaks found   exit=0
```

Both G204 hits were already there and are false positives. This diff does not touch either file, and both were
explained in `task-1-security.md`:
- `exec.go` is the single argument-list runner (`exec.CommandContext(ctx, name, args...)`) and never uses a
  shell.
- `logstream.go` passes a container ID we generate as a separate argv element.

`cp-ui/package.json` did not change, so `npm audit` was not needed.

## Findings

```
[SEC-1] severity: medium (carried forward, not introduced; must be resolved by Plan 3 Task 3)
where: control-plane-go/docker-compose.yml:11, :19, :47-48 (also :27)
problem: The base compose, now the only compose and the base that Task 3's prod overlay extends, publishes
  infrastructure on 0.0.0.0 and [::]:
    - Postgres 5432 with POSTGRES_PASSWORD=cp. That is the whole control-plane DB: bcrypt hashes,
      refresh-token hashes and enc:v1 env values.
    - ClickHouse 8123/9009 with an empty default password and CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1, which is
      admin with no password. It holds every tenant's logs.
    - Registry 5001 with no auth and REGISTRY_STORAGE_DELETE_ENABLED=true.
  Anyone on the LAN can reach all three, and so can tenant and builder containers through the host gateway.
  Backlog SEC-4 (P1 gate) says "prod compose binds infra to loopback or an internal network, Plan 3", but the
  Task 3 text (plan lines 197-256) has no `ports: !reset` for postgres, clickhouse or registry. Compose merges
  `ports:` additively, so an overlay cannot tighten these bindings without `!reset`. As planned, production
  would inherit 0.0.0.0:5432 (with the prod password) and a passwordless ClickHouse on 0.0.0.0:8123.
evidence: docker ps (live):
    cp_clickhouse 0.0.0.0:8123->8123/tcp, [::]:8123->8123/tcp, 0.0.0.0:9009->9000/tcp, ...
    cp_postgres   0.0.0.0:5432->5432/tcp, [::]:5432->5432/tcp
    cp_registry   0.0.0.0:5001->5000/tcp, [::]:5001->5000/tcp
    cp_nginx      0.0.0.0:80->80/tcp
    cp_redis      127.0.0.1:6380->6379/tcp
    cp_temporal   127.0.0.1:7233->7233/tcp, 127.0.0.1:8233->8233/tcp
fix: Preferred: bind them to loopback in the base file now, the same way redis and temporal already are:
  "127.0.0.1:5432:5432", "127.0.0.1:5001:5000", "127.0.0.1:8123:8123", "127.0.0.1:9009:9000". nginx :80 may
  stay public in dev. The dev workflow (go run on the host, UI on localhost) does not need LAN access. Do this
  when the dev stack is next recreated, with the user's go-ahead.
  Verify one build afterwards: BuildKit pushes to localhost:5001 from the docker-container builder. That
  builder uses host networking by default, so a loopback-bound registry should still be reachable, but
  confirm it.
  Whatever the dev choice, amend Task 3 so docker-compose.prod.yml sets `ports: !reset []` on postgres,
  clickhouse and registry. Also give ClickHouse a password from .env.production (and drop
  DEFAULT_ACCESS_MANAGEMENT=1 in prod). Add a compose test like TestComposeTemporalIsLoopbackOnly that covers
  every infra service.
```

```
[SEC-2] severity: medium (carried forward)
where: control-plane-go/docker-compose.yml:15-21; internal/worker (images are referenced by tag, never by digest)
problem: The registry has no authentication and accepts push and delete from any client that can reach :5001,
  which today means the LAN (SEC-1). The worker runs tenant images by tag (no `@sha256` anywhere in
  internal/). Someone who can reach the registry can overwrite `localhost:5001/<service>:<tag>` with their
  own image. The next deploy, restart or rollback of that tag then runs it on the tenant's project network
  with the tenant's decrypted env vars.
evidence: `grep -rn -i -e digest -e @sha256 internal` (non-test) returns nothing; REGISTRY_STORAGE_DELETE_ENABLED: "true".
fix: The SEC-1 loopback binding removes the LAN path. Then, in Plan 3 or roadmap Phase 2:
  - record the digest that `buildx --push` returns (`--metadata-file`) on the Deployment and run `image@digest`;
  - or put htpasswd auth on the registry.
```

```
[SEC-3] severity: medium (forward-looking; fix before Task 3)
where: control-plane-go/.gitignore:2
problem: Only the exact name `.env` is ignored. `.env.production`, `.env.local` and the like are not:
  `git check-ignore -v .env.local .env.production` prints nothing. Task 3 Step 2 creates
  `control-plane-go/.env.production` and copies the real ENV_ENCRYPTION_KEY into it, relying on a manual
  `rm` afterwards. Until then a `git add -A` or `git add .` would stage the key. The root .gitignore does not
  cover it either.
evidence: git check-ignore -v .env  ->  control-plane-go/.gitignore:2:.env
          git check-ignore -v .env.local .env.production  ->  (no match)
fix: Replace `.env` with `.env*` followed by `!.env.production.example`. Task 3 only plans to add the
  negation, which does not help unless the base pattern is widened.
```

```
[SEC-4] severity: low
where: control-plane-go/internal/config/config.go:189, control-plane-go/cmd/worker/startup.go:193-203
problem: Step 4 removed NGINX_ROUTES_DIR from .env, so the worker now relies on the relative default
  `infra/nginx/conf.d/routes`, resolved against the cwd. It only warns. Started from another directory (the
  repo root, a script, an IDE run config), it writes route files somewhere nginx does not mount. New routes
  then silently miss nginx (a 404 or a stale upstream). At the repo root that path is not gitignored either:
  only control-plane/ and control-plane-go/ ignore it. Route files hold service IDs and container names, not
  secrets, so the impact is integrity and availability rather than disclosure.
evidence: startup.go: `log.Warn("NGINX_ROUTES_DIR is relative; set an absolute path", ...)` and then the worker continues.
fix: Do one of the following:
  - set an absolute NGINX_ROUTES_DIR in control-plane-go/.env (CLAUDE.md already recommends this);
  - have the worker refuse to start when the resolved dir's parent has no `default.conf`, or when it does not
    exist and is relative;
  - resolve the default against the module root rather than the cwd.
```

```
[SEC-5] severity: low (carried forward)
where: control-plane-go/docker-compose.yml:30
problem: The internet-facing nginx container mounts `./infra/nginx/conf.d` read-write. If nginx were
  compromised, it could write server blocks into the host directory, and the worker's next `nginx -s reload`
  would load them. Nothing needs nginx to write there: the worker writes the files on the host.
evidence: `- ./infra/nginx/conf.d:/etc/nginx/conf.d` (no :ro), while nginx.conf on line 29 is :ro.
fix: Append `:ro`. Reload still works, because nginx only reads the files.
```

```
[SEC-6] severity: low
where: control-plane-go/.gitignore:3, control-plane-go/internal/runtime/nginx.go:135
problem: The route writer creates `.svc-*.tmp` in the routes dir before renaming. A crash between the two
  steps leaves a temp file that the `*.conf` pattern does not ignore, so it would appear in `git status` and
  could be swept into a commit. The content is not secret (see SEC-4), and nginx ignores it (it includes only
  *.conf).
evidence: git check-ignore -v control-plane-go/infra/nginx/conf.d/routes/foo.tmp  ->  (no match)
fix: Ignore the whole directory instead, `infra/nginx/conf.d/routes/`. The worker MkdirAlls it, and
  nginx.conf's glob include tolerates an empty or missing match.
```

```
[SEC-7] severity: info
where: Docker volumes (not in the repo)
problem: Orphaned data from the dropped services.
  - `control-plane_minio_data` (312 KB) still holds one archived tenant log batch,
    `container-logs/logs/cmnks2swa0003s33nl1vzffjv/2026-04-04/1775334116023.ndjson.gz`. Tenant stdout can
    contain secrets that apps print. The MinIO container is gone, so nothing serves it, but the data stays on
    disk indefinitely.
  - RabbitMQ never had a named volume. Its mnesia data, if it still exists, is among the 61 dangling anonymous
    volumes on the host. It holds only cp/cp and outbox payloads (IDs, no secrets).
evidence: read-only busybox mount (`--network none`, `:ro`) listing of the volume; `docker volume ls -q -f dangling=true | wc -l` -> 61.
fix: With the user's consent: export the one object if it is wanted, then
  `docker volume rm control-plane_minio_data`. Prune dangling volumes only after checking that none belong to
  managed DBs (`cp-vol-*` are named, so they are safe from `prune` without `-a`, but confirm).
```

```
[SEC-8] severity: info (engineer open questions)
where: control-plane-go/docker-compose.yml:23-32, :15-21
problem / assessment:
  (a) Recreating cp_nginx drops its `cp-proj-*` network attachments, so running apps answer 502 until their
      next deploy. This fails closed: no tenant becomes reachable by another. The risk is the tempting
      workaround of attaching nginx, or the tenants, back onto the shared `cp_net`, which would undo §5
      per-project isolation. Recommended: a worker startup reconcile that runs
      `docker network connect cp-proj-<projectId> cp_nginx` for each project with a live deployment. It would
      be idempotent, use the argument-list runner and take generated IDs only.
  (b) The registry has no named volume, so images are lost on recreate. That is an availability problem
      (restart and rollback of an old tag fail) and not a confidentiality one. Add `registry_data:/var/lib/registry`.
      Combined with SEC-2, digest pinning would also stop a re-pushed tag from silently differing from
      what was built.
  (c) The relative NGINX_ROUTES_DIR warning: see SEC-4.
  (d) Cosmetic: the comment on compose line 48 still says "mapped to avoid conflict with MinIO".
```

## FROZEN.md and the tag

`control-plane/FROZEN.md` is accurate:
- `node-final` is an annotated tag on `733124e`.
- `git show node-final:control-plane/docker-compose.yml` still contains the rabbitmq and minio services.
- The goose and Prisma warning matches CLAUDE.md.

The tag exists only locally (`git ls-remote --tags origin node-final` is empty). That is expected: pushing it
waits for the user.

`.claude/CLAUDE.md` still shows `npm run dev:api` / `dev:worker`, which contradicts "not run". That is Task 4's
rewrite and not a security issue.

RESULT: FINDINGS (medium 3, low 3, info 2; none introduced by this range)

**Verdict: APPROVE.** This range removes two publicly bound services and introduces no exposure or secret.
SEC-1 and SEC-3 must be fixed in, or before, Plan 3 Task 3. As written, the Task 3 plan would carry 0.0.0.0
Postgres, ClickHouse and registry bindings into production.
