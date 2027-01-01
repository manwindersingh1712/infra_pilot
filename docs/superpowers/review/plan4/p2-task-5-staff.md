# Plan 4 P2-5: Staff review

Commit: `7310a3d` (squashed; pre-squash `57c8eca`) "feat(go): Plan 4 P2-5, Connect tab and published variables" (parent `02a160d`). Engineer record: `p2-task-5.md`.

## Checks run
- `go build ./...` and `go vet` (published, api, workflows, runtime): clean.
- `golangci-lint run` (published, api, runtime, workflows): `0 issues.`
- `go test -count=1 ./internal/published/`: ok.
- `go test -count=1 -run 'TestPublishedVars|TestManagedEnvDropsAuthDisablingVars' ./internal/workflows/`: ok.
- `go test -short -race -count=1 -run TestReleaseAlias ./internal/runtime/`: ok (Reconnect, DisconnectDetached, Errors).
- `go test -count=1 -run TestConnect ./internal/api/` (testcontainers Postgres, not the dev DB): ok (4 new tests).
- `cp-ui npm run check:logic`: `ok: 104 checks passed`.
- Read-only: no dev stack or dev DB touched, no `.env` read.

## Task coverage
- `PublishedVars(svc, password) map[string]string` exists in `workflows/vars.go` under the plan's name and signature. It is computed and never stored, and it uses the private domain as host. The per-type key lists match the plan exactly, plus `REDISUSER` (deviation 2). Passwords are percent-escaped in URLs (RFC 3986 unreserved set, byte by byte). `TestVarsEscapePassword` round-trips `p@ss:w/o?r#d% +&=;$,!*'()~` through `url.Parse` for all four types.
- Values agree with `workflows.Managed`:
  - Postgres: port 5432, `POSTGRES_USER=postgres`, `POSTGRES_DB=app`.
  - MySQL: port 3306, user root (from `MYSQL_ROOT_PASSWORD`), `MYSQL_DATABASE=app`.
  - Redis: port 6379, user `default` (`--requirepass` sets the default user's password).
  - Mongo: port 27017, `MONGO_INITDB_ROOT_USERNAME=admin`, which is also the Node-era value.
  - `TestPublishedVars` iterates over `Managed`, so a new managed type missing from `published.dbs` fails on its port (0 != image port). MySQL `root` and Redis `default` are implicit in the image and not asserted. That is acceptable.
- Railway conventions: `DATABASE_URL` (`postgresql://`)/`PG*`, `MYSQL_URL`/`MYSQL*`, `REDIS_URL`/`REDIS*` incl. `REDISUSER`, `MONGO_URL`/`MONGO*` (no path). These are the Railway names.
- `GET /services/:id/connect` behaves as the plan requires:
  - It checks the owner through `ownedService`, so another user gets 404.
  - It decrypts only `ManagedPasswordKey`. A Node-era plaintext row passes through `Box.Decrypt`.
  - Values are masked unless `?reveal=true`, and a reveal writes the audit line with serviceId, userId and requestId and no keys or values. The test asserts that neither the password nor the key names reach the log.
  - The `local` URL appears only with `ExposeManagedPorts` and the newest `deployed` live row that has a `HostPort`, and is null in production.
  - Tests cover masked vs revealed, escaping, 404 for intruders and missing services, 401 without a token, no password, and local on/off.
- PROD-2 (P2-1 carry-forward): `buildConnectionUrl`/`passwordEnvKey` are removed and replaced by the API. `check:logic` has cases per type (parse, rows, mask, CLI without the password). No UI caller of `&keys=` remains.
- Package boundary: `internal/published` imports only `store` (plus strconv/strings). It writes no SQL and shells out to nothing. `api` imports `published`, not `workflows`. `workflows.PrivateDomain` delegates to `published.PrivateDomain`, so there is a single definition.
- Workflow determinism: no workflow code is touched, and `PublishedVars` is pure.

## P2-3 RR-1/RR-2 (privnet.go): closed
- RR-2: `Docker.disconnect` runs on `WithTimeout(WithoutCancel(ctx), reconnectTimeout)`. When the disconnect fails with something other than "no such"/"is not connected", `reconnect` runs and the disconnect error comes back (`errors.Join` when the reconnect fails as well). `reconnect` treats "already exists" as done.
  - The failure path is sound. After a successful reconnect, the failed attempt retries. On the retry the container is still on the network; if it still holds the domain it is released normally, and if the daemon had applied the disconnect it already lost the domain.
  - The error text holds only docker output and the fixed command, with no variable values.
- RR-1: `ctxRunner` records `ctx.Err()` per `docker network <verb>`.
  - `TestReleaseAliasReconnect` asserts that both connect runs get a live context after the cancel.
  - `TestReleaseAliasDisconnectDetached` cancels at `inspect`, just before the disconnect, and asserts that the disconnect and connect contexts are live.
  - Mutations I checked by reading the tests: removing `WithoutCancel` from `disconnect` fails `d[0] != nil`; dropping the reconnect on an unexpected error fails `connects != 1`.
- The CLAUDE.md private-networking sentence is accurate.

## P2-4 carry-ins
- RR-1: the ReadyCmd comment is now accurate (argv-only, no secret).
- RR-2: `managedEnvFor(log, job, …)`. The WARN names `serviceId` and `deploymentId`, and the test asserts both and that no value is logged.
- RR-5: no CLI command carries the password (`-p` with a separate database argument for mysql, `--askpass` for redis-cli, `-u` without `-p` for mongosh, and psql prompts on its own). A `check:logic` case covers it.
- RR-4: moved to the backlog. See STAFF-1.
- RR-3 (the record cites `02a160d` (squashed; pre-squash `d1be4c3`)): not in this commit. It is still due at the gate docs commit.

## Rulings on deviations
1. **`internal/published` + `workflows.PublishedVars` wrapper: accepted.** Keeping the Temporal SDK and build code out of the API binary is the right boundary. The wrapper keeps the plan's name for P2-6.
2. **`REDISUSER=default`: accepted.** Railway publishes it, and it matches the URL.
3. **Mongo URL without a path: accepted.** The MongoDB URI spec defaults authSource to the path database, or to `admin` when there is no path. Railway's `MONGO_URL` has no path either. Drivers then use their default database (`test`), which matches Railway.
4. **`127.0.0.1` for the local URL: accepted.** Ports are published on 127.0.0.1 only, and for mysql `localhost` means the Unix socket.
5. **Masked first load; plain values only on Reveal or Copy: accepted.** This is an improvement: the old tab revealed the password on every open. The Safari "Copy failed" fallback to Reveal + Copy is acceptable.
6. **Every CLI prompts for the password: accepted.** The `redis:7-alpine` image ships redis-cli 7.x, so `--askpass` (6.2+) works from a container on the network. A user's older local redis-cli in development is their own choice.

**Open question (400 `connect_not_applicable` vs 404): keep 400.** The service exists and belongs to the caller, because ownership is checked first and answers 404. A 404 here would say "not found" about a resource the owner can see. 400 matches the existing pattern: `detect_not_applicable` and `settings_not_supported` are 400 for a wrong service type. No existence oracle results, since another user's service still answers 404 before the type check.

## Findings

[STAFF-1] severity: low
where: control-plane-go/internal/workflows/activities.go `managedEnv` / internal/published/published.go `dbs`; docs/superpowers/review/backlog.md "P2-4 re-review RR-4"
problem: The published user and database are constants (`postgres`/`app`, `root`/`app`, `admin`). The owner can still override the image defaults that they describe through Variables, and then the published variables are wrong. The P2-4 re-review asked P2-5 to "read the effective user and database", but this was deferred to the backlog. The backlog entry also omits `MONGO_INITDB_ROOT_USERNAME`, which is overridable in the same way. Today this only affects the Connect tab. From P2-6 on, `${{db.DATABASE_URL}}` puts the wrong connection string into another service's env without any error.
evidence: `managedEnv` merges owner variables over `ManagedImage.Env`. `store.ReservedEnvKey` covers only the password keys and `AuthDisablingEnvKey`.
fix: Reserve the keys rather than reading them, so `published` stays pure and matches `Managed` by construction: per type `POSTGRES_USER`, `POSTGRES_DB`, `PGDATA` (postgres), `MYSQL_DATABASE` (mysql) and `MONGO_INITDB_ROOT_USERNAME` (mongodb). Use 400 `reserved_env_var`, with the worker dropping a Node-era row with a WARN as `AuthDisablingEnvKey` does. Do this in P2-6, before references consume `PublishedVars`, or at the latest by the Part 2 gate, and add the Mongo key to the backlog entry now.

[STAFF-2] severity: low (carry-forward to P2-6)
where: control-plane-go/internal/workflows/vars.go `PublishedVars`; plan "Task 6 (P2-6)"
problem: The way P2-6 consumes `PublishedVars` leaves three things unspecified:
  - (a) The map form drops `Var.Secret`. A resolved `${{db.PGPASSWORD}}` or `${{db.DATABASE_URL}}` becomes a value in the consuming service's env, so it must be in that deployment's scrub lists (build scrubber, pre-deploy log scrub) as much as its own variables are.
  - (b) Before the database's first deploy there is no password, so `DATABASE_URL`/`*PASSWORD` are absent and the resolver would report `unknown_reference`, as for a typo. The cause is really "db has not been deployed yet".
  - (c) The plan lists the target's "user vars, published vars or system vars" without an order. A database with a user variable named `DATABASE_URL` needs a defined winner.
evidence: `PublishedVars` returns `map[string]string`. `published.Vars` omits the URL/password when `password == ""`.
fix: P2-6 must:
  - (a) build the scrub list from the resolved env, not from the service's own rows only, and add a sentinel test with a referenced password;
  - (b) give a distinct non-retryable message for a published secret variable of a managed database without a password (e.g. `unresolved_reference: <KEY> -> db.DATABASE_URL (db has not been deployed yet)`);
  - (c) fix and test the precedence. Suggested: published wins for its own keys, or the names are reserved as in STAFF-1.
  Add these to the P2-6 task text as carry-forwards.

[STAFF-3] severity: low
where: control-plane-go/internal/api/services.go:425 (`getServiceEnv`)
problem: The comment says "the Connection tab asks for the password key only". The UI no longer calls `?reveal=true&keys=`, since `revealKeysPath` was removed and the Connect tab uses `/connect`.
evidence: `grep -rn "keys=" cp-ui/src` returns nothing.
fix: Reword the comment to describe the API contract only (`keys=A,B` narrows a reveal), or name no caller. The route stays, as it is documented in CLAUDE.md.

[STAFF-4] severity: info
where: control-plane-go/internal/api/connect_test.go
problem: No test covers a Node-era plaintext password row (the `Box.Decrypt` pass-through) or a decrypt failure (500 without the value). Both paths are trivial and shared with `getServiceEnv`, whose tests cover them.
fix: optional; a one-row case in `TestConnectMaskedAndRevealed`.

## CLAUDE.md
The package list, the private-networking sentence, the published-variables bullet (keys, URL forms, escaping, absence without a password, the boundary, the CLI commands), the `EXPOSE_MANAGED_PORTS` note and the endpoint entry are all accurate against the code.

RESULT: APPROVE (low: 3, info: 1; none blocking. STAFF-1 and STAFF-2 must land in or before P2-6; STAFF-3 can go in the gate docs commit.)
