# Plan 4 P2-4 (managed Postgres and MySQL): Security review

Commit: `02a160d` (squashed; pre-squash `b161c7e`). Engineer record: `p2-task-4.md`. Reviewer: Security. Read-only; nothing edited, committed or pushed.

## Tools
- `govulncheck ./...`: No vulnerabilities found.
- `gosec -quiet` (workflows, runtime, store, api): 4 issues, all G204 at the runner's pre-existing exec sites (`runtime/exec.go:95,123,166`, `runtime/logstream.go:65`); none in this commit. `Docker.Exec` goes through `d.R.Run` with an argv list.
- `gitleaks detect --log-opts="b161c7e^!"`: no leaks found. (Pre-squash commit ids; squashed into `02a160d`.)
- `go test -short ./internal/store/ ./internal/workflows/ ./internal/runtime/ ./internal/api/`: all ok.
- The real-Docker test `TestP24ManagedSQLPersistsAndRequiresPassword` was not re-run by this reviewer (reviewer context budget); the Verifier should run it and clean up its containers and volumes.

## Checks
- **Capability sets:** Postgres `CHOWN SETUID SETGID DAC_READ_SEARCH`, MySQL `SETUID SETGID DAC_READ_SEARCH`, on top of `--cap-drop ALL` and `no-new-privileges`. No FOWNER, DAC_OVERRIDE or NET_*. Each capability is justified by the one-at-a-time removal table. OK.
- **The password in argv, logs and errors:** Postgres's `pg_isready` takes no password. MySQL's ReadyCmd has only `$MYSQL_ROOT_PASSWORD` in the host `docker exec` argv, and `sh` expands it inside the container. `Docker.Exec` discards the output, and its error carries only the container name and the exit code. `errNotReady` and the health sentence carry no command output. The SEC-1 WARN names the key and ids, never the value. A residual exposure exists (SEC-1 below).
- **ReservedEnvKey:** postgres → `POSTGRES_PASSWORD`, mysql → `MYSQL_ROOT_PASSWORD`, each for its own type only (tested). Both the API set and delete paths use it.
- **Managed ports:** the only publish path is `-p 127.0.0.1:<p>:<port>`, gated by `ExposeManagedPorts`, which config refuses with `APP_ENV=production`. Unchanged and OK.
- **Anonymous volumes:** each image's only `VOLUME` is its `DataDir`, and the named volume `cp-vol-<id>` mounts there. Postgres `PGDATA` is a subdirectory of the same mount. The integration test asserts exactly one mount on the first container and on the redeploy. OK.
- **Auth and ownership:** `createAvailable` now refuses only `image`. Creating these types goes through the existing authenticated, `ownsProject` path. OK.
- **Scrub on delete:** `ScrubDeletedService` now iterates `ManagedPasswordEnvs` (all four types) and still checks `ReservedEnvKey(serviceType, k)`, so a service keeps only its own type's password. OK.
- **Never without auth:** `RunContainer` refuses an empty password (`managed_password_empty`), and `EnsureCredentials` replaces empty values. OK.

## Ruling: deviation 1 (tightened SEC-1 rule, `HasOtherStartedDeployment`)
**Accepted.** Taken literally, the plan's "no deployment ever reached `deployed`" rule would replace the password on every failed redeploy. After a first attempt that ran initdb and then failed its health check, the volume would hold the old password while the service variable held a new one. The tightened rule replaces a non-empty password only when no other deployment of the service has ever left `queued`, so it never discards a password a container might have used. The query is parameterised, and the deployment itself is excluded.

The only replacement the rule allows inside one deployment is a retry of its own `EnsureCredentials` replacing the value it generated itself. That is safe: `EnsureCredentials` runs before `RunContainer` in the workflow, so no container has used that value yet. A container started by an earlier, failed deployment makes that deployment count as started, so its password is kept.

The rule fails safe. If the status query errors, `EnsureCredentials` returns the error, and the stored value is never silently replaced.

## Ruling: MySQL CHOWN
**Keep it out (accept `SETUID SETGID DAC_READ_SEARCH`).** Least privilege wins. A volume normally starts as a copy of the image's mysql-owned directory. A hand-restored, root-owned volume is an operator recovery case: the operator can fix ownership with a one-off `chown` container. The failure is visible as a fail-closed health-check failure, and no data is exposed. Add one line to the managed-DB runbook or backlog: "a restored MySQL volume must be owned by uid 999".

## Findings

[SEC-1] severity: low
where: control-plane-go/internal/workflows/names.go (MySQL `ReadyCmd`)
problem: `mysqladmin ping ... -p"$MYSQL_ROOT_PASSWORD"` puts the expanded root password in the argv of a process that runs on the host kernel. On a Linux host without user namespaces, `/proc/<pid>/cmdline` is world-readable to host users while the process lives. MySQL clients overwrite the `-p` argument at startup, but a short window remains, and the probe runs every round until the database is ready. The record calls this "same container that holds it in its env". Host env (`/proc/<pid>/environ`) is root-only, though, and cmdline is not.
evidence: `ReadyCmd: []string{"sh", "-c", `exec mysqladmin ping -h 127.0.0.1 -uroot -p"$MYSQL_ROOT_PASSWORD" --silent`}`
fix: the password is not needed. `mysqladmin ping` exits 0 whenever the server answers, even with "Access denied" (MySQL manual, mysqladmin: "the return status ... is 0 even in case of an error such as Access denied"). Use argv `["mysqladmin", "ping", "-h", "127.0.0.1", "--silent"]` with no `sh` and no password. Alternatively, pass it through the `MYSQL_PWD` environment variable (`sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysqladmin ping -h 127.0.0.1 -uroot --silent'`). Verify the exit status against the real image with the existing integration test.

[SEC-2] severity: low (informational, owner-only)
where: control-plane-go/internal/workflows/activities.go:1011 `managedEnv` (pre-existing merge order, newly reachable for postgres/mysql)
problem: owner variables are merged over the image defaults, so the owner can set image switches that weaken auth on their own database. Examples: `POSTGRES_HOST_AUTH_METHOD=trust`, which lets any container on the project network connect without a password, or `MYSQL_RANDOM_ROOT_PASSWORD` / `MYSQL_ALLOW_EMPTY_PASSWORD`. The database is reachable only from the owner's own project network (and dev loopback), so no cross-tenant exposure exists. It is still a "never start a managed DB without auth" bypass that the owner chooses.
evidence: `return merge(merge(m.Env, env), sys)`
fix (backlog acceptable): add `POSTGRES_HOST_AUTH_METHOD`, `MYSQL_ALLOW_EMPTY_PASSWORD` and `MYSQL_RANDOM_ROOT_PASSWORD` to `ReservedEnvKey` for their types, or drop them in `managedEnv`.

RESULT: FINDINGS (2 low)
Verdict: PASS with low findings. Fixing SEC-1 is recommended before the gate (a small change). SEC-2 can go to the backlog.
