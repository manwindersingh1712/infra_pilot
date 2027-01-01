# Plan 4 P2-4 (managed Postgres and MySQL): Security + Staff re-review of fix round 1

Commit `02a160d` (squashed; pre-squash `31758b0`) (P2-4 squashed with fix round 1; the record's pre-squash `d1be4c3` is no longer on a branch). Inputs: `p2-task-4.md` "Fix round 1", `p2-task-4-{security,staff,verifier}.md`. Reviewer: Security + Staff, read-only; no code edited, nothing committed or pushed, the dev stack and DB not touched.

## Commands
- `go build ./... && go vet ./...`: ok.
- `go test -race -count=1 -p 2 ./internal/store/ ./internal/workflows/ ./internal/api/`: `ok` store 7.0 s, workflows 12.6 s, api 74.0 s (`EXIT=0`).
- `cp-ui npm run check:logic`: `ok: 104 checks passed`.
- The `TestP24…` real-Docker test was not re-run. Instead, one throwaway `mysql:8.4` container (unique name, default bridge, throwaway password) was used to time `mysqladmin ping` (below). The container and its anonymous volume were removed afterwards.

## MySQL ready command without a password (SEC-1)
- `names.go`: `ReadyCmd: ["mysqladmin","ping","-h","127.0.0.1","--silent"]`. It uses no `sh` and no password, and no secret appears in any argv. `Docker.Exec` passes argv only, discards the output, and its error carries only the exit code.
- The image's entrypoint (`mysql:8.4`, `/usr/local/bin/docker-entrypoint.sh:124`) starts its init server with `"$@" --daemonize --skip-networking --default-time-zone=SYSTEM --socket="${SOCKET}"`. The init server therefore never listens on TCP. `-h 127.0.0.1` is not `localhost`, so the client uses TCP and cannot reach the init server's socket.
- Empirical timing on the throwaway container:
  - init server: `ready for connections … port: 0` at 01:39:45.73;
  - `Temporary server stopped` at 01:39:49.08;
  - real server: `ready for connections … port: 3306` at 01:39:49.69;
  - first successful ping (polled every 0.5 s) at 01:39:50.11.

  After that, `mysqladmin ping -h 127.0.0.1` printed `Access denied for user 'root'@'127.0.0.1' (using password: NO)` and exited 0. So the ping succeeds without credentials, but only once the real server listens on 3306.
- Repeated failed logins cannot block the host: MySQL does not use the host cache for loopback TCP connections, and the probe stops at the first success.
- Verdict: **fixed correctly.** The integration test's "non-zero right after the first start" assertion runs before mysqld is up, so it proves little about the init-server window. The entrypoint flag and the timing above cover that window.

## SEC-2: auth-disabling variables
- `store.AuthDisablingEnvKey`: postgres `POSTGRES_HOST_AUTH_METHOD`; mysql `MYSQL_ALLOW_EMPTY_PASSWORD`, `MYSQL_RANDOM_ROOT_PASSWORD`. Each applies to its own type only.
- `ReservedEnvKey` is `ManagedPasswordKey || AuthDisablingEnvKey`, and the set path (`services.go:491`) uses it. The result is 400 `reserved_env_var`.
- `RunContainer` calls `managedEnvFor`. It clones the owner map before deleting anything (the original is not mutated), drops each matching key, and logs a WARN with the key and type, never the value. `TestManagedEnvDropsAuthDisablingVars` asserts that values never reach the log.
- The remaining image switches were checked and none of them turns network auth off:
  - `POSTGRES_INITDB_ARGS=--auth-host=trust` only affects initdb's loopback lines. The entrypoint still appends `host all all all scram-sha-256`.
  - `*_PASSWORD_FILE` next to the password makes the entrypoint refuse to start. This fails closed.
  - `MYSQL_ONETIME_PASSWORD` does not disable auth.
- **Ruling on the deviation (delete stays allowed; scrub keeps only `ManagedPasswordKey`): accepted.**
  - Deleting an auth-disabling row can only restore auth. Blocking the delete would leave an owner unable to remove a Node-era or pre-fix row that the worker already ignores.
  - The scrub keeps only the generated password, which is what an operator needs to read a kept volume. An auth-disabling row kept through a purge-less delete has no value and would be dropped at run time anyway.
  - The delete path still refuses the generated password itself (`ManagedPasswordKey`). The API test asserts set-refused and delete-allowed.

## Staff findings of the first round
- **STAFF-1 fixed:** `TestScrubDeletedServiceKeepsOnlyTheGeneratedPassword` now has postgres and mysql rows, and `ScrubDeletedService` iterates `ManagedPasswordEnvs` with `ManagedPasswordKey`.
- **STAFF-2 fixed:** the comment names `docker_managed_sql_integration_test.go` and states "sufficient … necessity per the removal runs".
- **STAFF-4 fixed:** the `HasOtherStartedDeployment` comment now says "not queued (started, or ended without starting)" and calls it conservative.
- **STAFF-5 fixed:** 3 probes (2 failed) happen before the first exec. The never-ready case asserts the `system` line `[error] Health check failed: the database accepts connections on port 3306 but did not report ready within … [health_check_failed]`.
- **VER-1 fixed:**
  - `managedPort` is set per type. postgres uses `postgresql://postgres:<pw>@host:5432/app` with `psql '<url>'`. mysql uses `mysql://root:<pw>@host:3306/app` with `mysql -h <host> -P <port> -u root -p app`, a plain row with no password; locally it uses `-h 127.0.0.1 -P <hostPort>`.
  - Redis and Mongo are unchanged.
  - A check:logic case covers each form and asserts that the mysql CLI never carries the password.
- **STAFF-3** is superseded by VER-1.

## Findings

[RR-1] severity: low (Staff)
where: control-plane-go/internal/workflows/names.go:47-49 (`ManagedImage.ReadyCmd` doc comment)
problem: the comment is stale after SEC-1. It still says "A secret it needs is expanded by sh inside the container, never written into the argv", but no ready command uses `sh` or a secret any more.
fix: reword it to "runs argv-only via docker exec; it must not need a secret (review SEC-1)".

[RR-2] severity: low (Staff, operability)
where: control-plane-go/internal/workflows/activities.go:1028 (`managedEnvFor` WARN)
problem: the WARN about a dropped auth-disabling variable carries `key` and `serviceType` but not `serviceId` or `deploymentId`. The staff brief asks for identifiers on worker logs, and an operator cannot tell which service holds the row.
fix: pass `job.ServiceID` and `job.DeploymentID` (or a logger already tagged with them) from `runContainer`.

[RR-3] severity: low (Staff, record)
where: docs/superpowers/review/plan4/p2-task-4.md "Fix round 1"
problem: the record cites commit `02a160d` (squashed; pre-squash `d1be4c3`), which the squash left off every branch (`git branch --contains d1be4c3` is empty).
fix: cite `02a160d` (squashed; pre-squash `31758b0`) at the gate docs commit.

[RR-4] severity: info (Security/Staff, backlog)
where: control-plane-go/internal/workflows/activities.go `managedEnv` (owner variables merged over `m.Env`)
problem: the owner can still override the image defaults `PGDATA`, `POSTGRES_USER`, `POSTGRES_DB` and `MYSQL_DATABASE`.
  - A `PGDATA` outside `/var/lib/postgresql/data` puts the data in the container layer, so it is lost on the next deploy.
  - A different user or database makes the Connect tab's `postgres`/`root` … `/app` URL wrong.

  Only the owner's own database is affected, auth stays on, and there is no cross-tenant effect.
fix: backlog. Consider making `PGDATA` reserved, or letting `m.Env` win for `PGDATA`. P2-5 (connection variables) should read the effective user and database.

[RR-5] severity: info (Staff)
where: cp-ui/src/lib/serviceActions.ts (postgres CLI)
problem: the mysql branch's comment justifies `-p` by saying the password "never goes in an argument". The postgres CLI row, like the existing Redis and Mongo rows, puts the URL with the password in `psql`'s argv on the user's machine. This is consistent with the existing pattern and it is the user's own machine, but the reasoning differs between the two types.
fix: optional. For consistency, `PGPASSWORD=… psql -h … -U postgres app`, or accept as is.

## Verdicts
- **Security: CLEAN.** SEC-1 and SEC-2 are fixed correctly. The SEC-2 deviation is accepted. `mysqladmin ping` without a password cannot report ready before the real server listens on TCP: the entrypoint uses `--skip-networking`, and the timing run confirmed it. RR-4 is informational only.
- **Staff: APPROVE.** STAFF-1/2/4/5 and VER-1 are fixed and tested. RR-1 to RR-3 are low and can be done at the gate docs commit or in the next task; none blocks.
