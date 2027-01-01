# Plan 4 P2-5 (Connect tab + published variables), Verifier

Commit `7310a3d` (squashed; pre-squash `57c8eca`) on `go-migration`. Tree clean apart from the known untracked files and the Engineer record `p2-task-5.md`.

RESULT: PASS

## Suite (from `control-plane-go/` unless noted)
| Check | Result |
|---|---|
| `go build ./... && go vet ./...` | `BUILDVET_OK` |
| `go test -race -count=1 -p 2 ./...` | exit 0, 22 packages `ok` (api 107.3 s, published 1.4 s, runtime 182.3 s, workflows 17.4 s), no FAIL |
| `golangci-lint run` | `0 issues.` |
| `gosec -quiet -exclude=G204 ./...` | exit 0, no output |
| `govulncheck ./...` (180 s alarm) | `No vulnerabilities found.` exit 0 |
| `cp-ui npm run lint` | 0 errors, 4 warnings (the same pre-existing ones, none in touched files) |
| `cp-ui npm run build` | `✓ built` |
| `cp-ui npm run check:logic` | `ok: 104 checks passed` |

## Acceptance points → proving tests
| P2-5 point | Test |
|---|---|
| `PublishedVars(svc, pw)` per type (PG/MySQL/Redis/Mongo keys, host = `<slug>.internal`) | `published.TestVarsPerType`, `workflows.TestPublishedVars` (ports/users/DBs equal `Managed`) |
| Passwords URL-escaped (`@:/?#` and more) | `published.TestVarsEscapePassword` (round-trips through `url.Parse`), `api.TestConnectMaskedAndRevealed` (`p%40ss%3Aw%2Frd%3F%23x`) |
| Masked by default, plaintext with `?reveal=true` | `api.TestConnectMaskedAndRevealed`, `published.TestMaskedAndNoPassword` |
| Audit line on reveal, no keys or values | `api.TestConnectMaskedAndRevealed` (asserts serviceId/userId/requestId present; password, `PGPASSWORD`, `DATABASE_URL` absent; no line on a masked read) |
| 404 for intruders (and missing service), 401 unauthenticated, 400 non-managed | `api.TestConnectOwnershipAndType` |
| Local URL only with `EXPOSE_MANAGED_PORTS` and a live deployment with a port | `api.TestConnectLocalURL`, `published.TestLocalURL` |
| No password → no URL / password vars | `api.TestConnectPerTypeAndNoPassword` |
| PROD-2 (UI helpers for all four types) | `check:logic` per-type connect cases, incl. "no password in any command" |
| P2-3 RR-1/RR-2 (detached disconnect, reconnect on unexpected error) | `runtime.TestReleaseAliasReconnect`, `runtime.TestReleaseAliasDisconnectDetached` |

## Feature, on the running dev stack
API and worker rebuilt at `7310a3d` (squashed; pre-squash `57c8eca`) into `~/cp-logs/bin/{api,worker}` and restarted with the same command lines (cwd `control-plane-go/`, logs appended to `~/cp-logs/go-{api,worker}.log`, worker with `RAILPACK_BIN=$HOME/bin/railpack`). `/readyz` → `{"ok":true}`; worker: `reconciled nginx project networks attached=6 … failed=0`.

In project `test` (`cmo1u9u8x00015j3ncx50k7zg`), created through the UI: `verify-pg` (postgres, `cmyccc4i00004hw3nqdaiw410`) and `verify-redis` (redis, `cmyccbnji0001hw3n7vpbjvds`); both `deployed` within 15 s.

- `GET /services/:id/connect` (masked): pg → host `verify-pg.internal`, vars `DATABASE_URL PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE`, `local {127.0.0.1, 20004, postgresql://postgres:********@127.0.0.1:20004/app}`; redis → `verify-redis.internal`, `REDIS_URL REDISHOST REDISPORT REDISUSER REDISPASSWORD`, `local 127.0.0.1:20002`. App/legacy docker services → `400 connect_not_applicable`. Legacy Node-era `mongo`/`redis` (no env rows) → `hasPassword:false`, only HOST/PORT/USER. PASS
- Revealed `DATABASE_URL` used from a throwaway container on `cp-proj-cmo1u9u8x00015j3ncx50k7zg`: `psql "$U" -tAc "select 1, current_database(), current_user"` → `1|app|postgres`. PASS
- Revealed `REDIS_URL`: `redis-cli -u "$U" ping` → `PONG`. PASS
- Same URL with a wrong password → `FATAL:  password authentication failed for user "postgres"`. PASS
- From another project's network: `nslookup verify-pg.internal` → `NXDOMAIN`. PASS
- Dev local ports: `nc -z 127.0.0.1 20004` and `20002` succeed. PASS
- Audit: `connection revealed serviceId=… userId=… requestId=…` lines in `go-api.log`; grep of both passwords in the API and worker logs → 0 matches. PASS
- UI Connect tab (both types): `<slug>.internal:<port>` + `Local (dev) 127.0.0.1:<port>`, masked values, Reveal → 0 masks and `Hide values`; Hide → masks back; Copy → `Copied!` (revealed and masked secret rows); terminal `psql -h 127.0.0.1 -p 20004 -U postgres app` / `redis-cli -h 127.0.0.1 -p 20002 --user default --askpass`, no password. PASS
- Cleanup: `DELETE /services/:id?purgeData=true` → `202 {"deleted":true}` for both; teardown events started; containers `cp-cmyccc4iu0005hw3nt2j7ll5o`, `cp-cmyccbnkr0002hw3n8hh7uxc6` and volumes `cp-vol-cmyccc4i00004hw3nqdaiw410`, `cp-vol-cmyccbnji0001hw3n7vpbjvds` gone. PASS

## Regression
- Full race suite, lint, gosec, govulncheck, UI build/logic: pass (above).
- Managed deploy path (postgres, redis) with private alias and published dev port: pass.
- Teardown with purge: pass.
- Observation (not caused by P2-5): every other tenant container on this host exited 14-16 h before this session; the legacy `mongo`/`redis` of project `test` show Online and a `Local (dev)` port from their April 2026 deployment rows, but have no container. Left untouched.

## Failures
None.

Stack left running: API pid 52484, worker pid 52485 (HEAD `7310a3d` (squashed; pre-squash `57c8eca`)), UI dev server on :5173 (not restarted). Browser tab closed.
