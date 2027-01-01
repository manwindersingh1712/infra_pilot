# Plan 4 P2-4: managed Postgres and MySQL, Engineer record

Base: `e673ec1`. Commit: "feat(go): Plan 4 P2-4, managed Postgres and MySQL" (see `git log`).

## What changed
- `internal/workflows/names.go`: `ManagedImage.ReadyCmd`; `Managed` entries for `postgres` (`postgres:16`, 5432, `POSTGRES_PASSWORD`, env `POSTGRES_USER=postgres`, `POSTGRES_DB=app`, `PGDATA=/var/lib/postgresql/data/pgdata`, volume at `/var/lib/postgresql/data`) and `mysql` (`mysql:8.4`, 3306, `MYSQL_ROOT_PASSWORD`, env `MYSQL_DATABASE=app`, volume at `/var/lib/mysql`). No `Tmpfs`: each image's only `VOLUME` is its `DataDir`.
- `internal/store/models.go`: `PostgresPasswordEnv`, `MySQLPasswordEnv`, `ManagedPasswordEnvs`; `ReservedEnvKey` cases for both (SEC-1, same commit as the `Managed` entries). `teardown.go` `ScrubDeletedService` keeps the generated password of all four types (it iterated Redis/Mongo only). `deployments.go`: `HasOtherStartedDeployment`.
- `internal/workflows/activities.go`: `EnsureCredentials` SEC-1 rule (`replaceUnusedPassword`); `WaitInput.ServiceType`; `WaitHealthy` runs `Managed[type].ReadyCmd` after a successful TCP probe (`errNotReady` until it exits 0; its own timeout sentence); `ContainerRuntime.Exec`. `deploy.go`: sets `wait.ServiceType` for managed types.
- `internal/runtime/docker.go`: `Docker.Exec` (`docker exec <container> <argv…>`, `checkName`, 10 s timeout, output discarded, the error carries only the exit code).
- `internal/api/services.go`: `createAvailable` refuses only `image` (STAFF-2 / PROD-1).
- UI: `NewServiceMenu.tsx` PostgreSQL and MySQL `available: true` (no "Coming soon"); `serviceActions.ts` `passwordEnvKey` for postgres/mysql (+ `check:logic`); no styling touched.
- `.claude/CLAUDE.md`: managed DB lists, the Postgres/MySQL bullet, create bodies.

## Final capability sets (Self-review notes: the open choice)
Method: `docker run` with the worker's flags (`--cap-drop ALL`, `no-new-privileges`, 512m, 256 pids), a fresh named volume, ready command until success, then a second container on the same volume; one capability removed at a time from the plan's start set `CHOWN SETUID SETGID DAC_READ_SEARCH FOWNER`.

| Removed | Postgres | MySQL |
|---|---|---|
| CHOWN | fails (`chown … pgdata: Operation not permitted`) | works |
| SETUID | fails (gosu `failed switching to 'postgres'`) | fails (mysqld `setuid: Operation not permitted`) |
| SETGID | fails (gosu) | fails (mysqld `setgid`) |
| DAC_READ_SEARCH | first start works, second fails (`find: …/pgdata: Permission denied`) | fails (`find: '/var/lib/mysql-files': Permission denied`) |
| FOWNER | works | works |

- **Postgres: `CHOWN SETUID SETGID DAC_READ_SEARCH`.**
- **MySQL: `SETUID SETGID DAC_READ_SEARCH`** (verified together, first start and redeploy). CHOWN is unneeded because a fresh named volume starts as a copy of the image's mysql-owned `/var/lib/mysql`; a volume whose files are not mysql-owned (e.g. restored by hand as root) would need CHOWN. Reviewers may prefer keeping CHOWN for robustness.

## Decisions / deviations
1. **SEC-1 rule, tightened.** The plan: replace an owner-set postgres/mysql password "when the service has no deployment that ever reached `deployed`". Taken literally it re-replaces the password on every deploy until one succeeds, so a first deploy that ran initdb and then failed its health check would leave the data initialized with a password the next deploy throws away. Implemented: replace a non-empty stored password only while **no other deployment of the service ever left `queued`** (`HasOtherStartedDeployment`); this implies "none reached deployed" and also covers failed attempts that may have run initdb. WARN names the key and ids, never the value. Within one deployment a retry of `EnsureCredentials` may replace its own fresh value again (nothing has run with it). Tests: replaced with no earlier deployment; kept after an earlier `deployed` and after an earlier `failed`; a generated password kept by the next deployment; Redis keeps an owner-set value.
2. **Ready commands:** `pg_isready -U postgres -h 127.0.0.1` (plan: `pg_isready -U postgres`; `-h 127.0.0.1` added because the entrypoint's init server listens on the Unix socket only, so the socket form reports ready before the real server). MySQL: `sh -c 'exec mysqladmin ping -h 127.0.0.1 -uroot -p"$MYSQL_ROOT_PASSWORD" --silent'` inside the container; the host argv holds only the variable name. The password is visible in the DB container's own process list for the ping's lifetime (same container that holds it in its env).
3. **No `GetVersion`:** no new activity or step; `WaitInput.ServiceType` is activity input data (Temporal does not compare activity inputs on replay), the ready command is inside `WaitHealthy`. Replay tests pass. Mixed workers: an old worker ignores the field (TCP probe only, today's behaviour).
4. **Ready timeout sentence** (tenant `system` line): "Health check failed: the database accepts connections on port <p> but did not report ready within <t>; check the deploy logs". The command's output never reaches a log or error.
5. **No-anonymous-volume check** reads the container's mounts (exactly one: the named volume at `DataDir`, first container and redeploy) instead of a host-wide `docker volume ls` diff, which races with the dev stack and other tests on the shared daemon.
6. Removed tests that asserted the pre-P2-4 state (`TestDeployPostgresMySQLFailsImageMissingUntilManagedEntry`, `TestRunContainerPostgresMySQLWithoutManagedEntryFailImageMissing`, the postgres/mysql rows of the create-refusal tests); replaced by `TestDeployPostgresMySQLManagedPath`, `TestRunContainerPostgresMySQLManagedSpec`, `TestCreateServicePostgresMySQL`.

## Tests
- `internal/store`: `TestReservedEnvKeyManagedTypes`, `TestHasOtherStartedDeployment`.
- `internal/workflows/managed_sql_test.go`: entries, SEC-1 rule, `WaitHealthy` ready command (retries until 0; never ready → sentence; no exec for Redis/Mongo/apps), deploy path + `WaitInput.ServiceType`; `TestRunContainerPostgresMySQLManagedSpec`.
- `internal/runtime`: `TestExec` (argv, refusals without docker, error without output); `docker_managed_sql_integration_test.go` `TestP24ManagedSQLPersistsAndRequiresPassword` (real Docker, per type: start, ready, create+insert over TCP with the password, one mount, no-password connection refused, `docker restart` → row, new container on the same volume → row, running after 5 s).
- `internal/api`: `TestCreateServicePostgresMySQL` (both bodies; `reserved_env_var` on set and delete).

## Open questions
- MySQL CHOWN (above).
- PROD-2 (P2-5 scope), partly done here because this task makes the types creatable: `passwordEnvKey` now returns `POSTGRES_PASSWORD`/`MYSQL_ROOT_PASSWORD` (`check:logic` cases), so the Connection tab reveals the right password. `buildConnectionUrl` still uses the Redis URL form for them until P2-5.

## Fix round 1

Folded into `02a160d` (squashed; pre-squash `31758b0`) (was a separate "fix(go): Plan 4 P2-4 review round 1 (SEC-1, SEC-2, STAFF-1, STAFF-2, STAFF-4, STAFF-5, VER-1)" commit before the squash).

- **SEC-1:** MySQL `ReadyCmd` is now `["mysqladmin","ping","-h","127.0.0.1","--silent"]` (no shell, no password). Proven against `mysql:8.4` (and `postgres:16`) by `TestP24ManagedSQLPersistsAndRequiresPassword`, which now also asserts the ready command exits non-zero right after the first start (still initialising) and 0 once the server is up (PASS, 26.3 s; containers, volumes and networks removed). Unit: `TestMySQLReadyCmdHasNoPassword`; the old sh/-p assertion in `TestManagedPostgresMySQLEntries` was removed (it asserted the replaced behaviour).
- **SEC-2:** `store.AuthDisablingEnvKey` (postgres: `POSTGRES_HOST_AUTH_METHOD`; mysql: `MYSQL_ALLOW_EMPTY_PASSWORD`, `MYSQL_RANDOM_ROOT_PASSWORD`); `ReservedEnvKey` = `ManagedPasswordKey` || `AuthDisablingEnvKey`, so setting one is 400 `reserved_env_var`. Deviation: the delete path and `ScrubDeletedService` use `ManagedPasswordKey` only, so an auth-disabling row written before this round can still be deleted (and is scrubbed on delete). `RunContainer` uses `managedEnvFor`, which drops such a row with a WARN naming the key and type, never the value (owner map not mutated). Tests: `TestReservedEnvKeyManagedTypes` cases, `TestManagedEnvDropsAuthDisablingVars`, API set-refused/delete-allowed in `TestCreateServicePostgresMySQL`.
- **STAFF-1:** postgres/mysql rows in `TestScrubDeletedServiceKeepsOnlyTheGeneratedPassword`.
- **STAFF-2:** names.go comment names `docker_managed_sql_integration_test.go`, "sufficient per the integration test; necessity per the removal runs in this record".
- **STAFF-4:** `HasOtherStartedDeployment` comment reworded (status not queued: started, or ended without starting; conservative).
- **STAFF-5:** `TestWaitHealthyManagedReadyCmd` asserts 3 probes (2 failed) before the first exec, and the never-ready case asserts the `system` line `[error] Health check failed: the database accepts connections on port 3306 but did not report ready within … [health_check_failed]`.
- **VER-1:** `serviceActions.ts`: `managedPort` per type; postgres `postgresql://postgres:<pw>@<host>:5432/app`, CLI `psql '<url>'`; mysql `mysql://root:<pw>@<host>:3306/app`, CLI `mysql -h <host> -P 3306 -u root -p app` (local: `-h 127.0.0.1 -P <hostPort>`, since the client reads `localhost` as its socket), a plain non-secret row (no password in it). Redis/Mongo unchanged. New check:logic case.
- Docs: CLAUDE.md (ready command, auth-disabling keys); runbook restore note (MySQL volume owned by uid 999, one-off `chown` container).

Commands: `go build ./... && go vet ./...` ok; `go test -race -short ./internal/workflows/ ./internal/store/` ok; `go test -race ./internal/store/ ./internal/api/` ok (api 42 s); `go test -count=1 ./internal/runtime/ -run TestP24ManagedSQLPersistsAndRequiresPassword` ok; `golangci-lint run` 0 issues; `gosec -quiet -exclude=G204 ./...` no findings; cp-ui `check:logic` 104 passed, `lint` 0 errors (4 pre-existing warnings), `build` ok; `gitleaks detect --log-opts=d4d6a8a..HEAD` no leaks.
