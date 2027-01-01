# Plan 4 P2-4 (managed Postgres and MySQL): Verifier record

Commit: `02a160d` (squashed; pre-squash `b161c7e`) (branch `go-migration`). Tree clean apart from the known untracked files (and the Engineer record `p2-task-4.md`).

```
RESULT: FAIL (one item, VER-1, UI Connect tab; every backend check passes)
```

## Suite (control-plane-go/)
| Check | Result |
|---|---|
| `go build ./... && go vet ./...` | PASS (`BUILDVET_OK`) |
| `go test -race -count=1 -p 2 ./...` | PASS (`EXIT=0`, no `FAIL` lines, 21 packages `ok`) |
| `golangci-lint run` | PASS (`0 issues.`) |
| `gosec -quiet -exclude=G204 ./...` | PASS (exit 0, no findings) |
| `govulncheck ./...` (perl alarm 180) | PASS (`No vulnerabilities found.`) |
| cp-ui `npm run lint` | PASS (0 errors, 4 warnings, pre-existing) |
| cp-ui `npm run build` | PASS (`built in 780ms`) |
| cp-ui `npm run check:logic` | PASS (`ok: 103 checks passed`) |

## Acceptance points and proving tests
| Plan point | Test |
|---|---|
| `Managed` entries (image, port, env, PGDATA, DataDir) | `TestManagedPostgresMySQLEntries`, `TestRunContainerPostgresMySQLManagedSpec` |
| Health: TCP + `ReadyCmd` via `docker exec` | `TestWaitHealthyManagedReadyCmd`, `TestExec` |
| Integration: row survives restart, no anonymous volume, password required | `TestP24ManagedSQLPersistsAndRequiresPassword` (real Docker) |
| SEC-1 reserved env keys (same commit) | `TestReservedEnvKeyManagedTypes`, `TestCreateServicePostgresMySQL` (`reserved_env_var` on set/delete) |
| SEC-1 owner-set password rule | `TestEnsureCredentialsPostgresMySQLOwnerSetPassword`, `TestHasOtherStartedDeployment` |
| STAFF-2/PROD-1 create accepted | `TestCreateServicePostgresMySQL` |
| Deploy path (skips build, managed flow) | `TestDeployPostgresMySQLManagedPath` |

## End to end on the running dev stack
Rebuilt `~/cp-logs/bin/api` and `~/cp-logs/bin/worker` at `02a160d` (squashed; pre-squash `b161c7e`), restarted from `control-plane-go/` with the same log files (worker with `RAILPACK_BIN=$HOME/bin/railpack`), pids rewritten to `~/cp-logs/go-{api,worker}.pid`. `/readyz` → `{"ok":true}`; worker: `reconciled nginx project networks attached=6 failed=0`.

| Check | Result |
|---|---|
| New menu → Database: PostgreSQL and MySQL selectable, no "Coming soon" | PASS |
| Create `verify-p24-pg` and `verify-p24-my` from the UI (project `test`) | PASS (rows `postgres`, `mysql`; the UI deploys on create) |
| Deployments | PASS: both `deployed`; canvas shows Online |
| Container spec | PASS: pg caps `CHOWN DAC_READ_SEARCH SETGID SETUID`, mysql caps `DAC_READ_SEARCH SETGID SETUID`; `CapDrop ALL`, `no-new-privileges`, 512 MiB, pids 256, `unless-stopped`; exactly one mount each, the named volume `cp-vol-<serviceId>` at the DataDir; ports on 127.0.0.1 only (dev) |
| Query with the password (`docker exec`, value never printed) | PASS: psql `42|app`, mysql `7	app` |
| Unauthenticated access from the project network | PASS: pg `FATAL: password authentication failed for user "postgres"`; mysql `ERROR 1045 (28000): Access denied for user 'root'@'172.25.0.5' (using password: NO)`. (Inside the pg container loopback is `trust`, the official image's default; the network rule is `host all all all scram-sha-256`.) |
| Connect tab | **FAIL** (VER-1) |
| `DELETE` without `purgeData` | PASS: 400 for both |
| `DELETE ?purgeData=true` | PASS: 202 `{"deleted":true}`; after 25 s containers gone and both `cp-vol-*` volumes gone |

## Failures
**[VER-1] Connect tab shows Redis values for a Postgres service.** Postgres panel → Connect tab:
```
PORT   6379
URL    redis://default:••••••••••@svc-cmyc72s9s0001ya3n6v1oba73:6379
LOCAL URL  redis://default:••••••••••@localhost:20002
CLI    redis-cli -u 'redis://default:••••••••••@localhost:20002'
```
Cause: `cp-ui/src/lib/serviceActions.ts` treats every non-mongodb managed type as Redis (`REDIS_PORT = 6379`, `buildConnectionUrl` returns `redis://default:…` for anything but `mongodb`, CLI tool `redis-cli -u`). MySQL goes through the same code path. The Engineer record lists this as the PROD-2 carry-forward for P2-5, but P2-4 makes both types creatable, so a user now sees a wrong port, URL scheme and CLI. HOST and the revealed password are right (`passwordEnvKey` was fixed). Fix options: per-type port/URL/CLI in `serviceActions.ts` (`postgresql://postgres:<pw>@host:5432/app` + `psql`, `mysql://root:<pw>@host:3306/app` + `mysql`) with `check:logic` cases now, or a CTO ruling to accept it until P2-5.

## Stack state
API and worker running at `02a160d` (squashed; pre-squash `b161c7e`) from `~/cp-logs/bin` (pids in `~/cp-logs/go-{api,worker}.pid`); UI dev server untouched. Throwaway services soft-deleted, their containers and volumes removed; no other service touched; no migrations; `/tmp/verify-p24` removed.
