# Plan 4 P2-4 (managed Postgres and MySQL): Staff review

Commit `02a160d` (squashed; pre-squash `b161c7e`). Task text: plan `2026-10-11-go-plan4-railway.md`, "Task 4 (P2-4)" with its Task 1 carry-forwards (SEC-1, STAFF-2/PROD-1). Engineer record: `p2-task-4.md`.

## Checks run
- `go build ./... && go vet ./... && golangci-lint run`: clean (0 issues).
- `go test -short ./internal/workflows/ ./internal/runtime/`: ok.
- `go test ./internal/store/ -run 'TestHasOtherStartedDeployment|TestReservedEnvKeyManagedTypes|TestScrub'` (testcontainers, ran, not skipped): ok.
- `go test ./internal/api/ -run TestCreateService`: ok.
- `go test ./internal/runtime/ -run TestP24` (real Docker, `postgres:16`, `mysql:8.4`; throwaway containers and volumes, not the dev stack): PASS (postgres 13.5 s, mysql 24.0 s).
- `cp-ui npm run check:logic`: 103 checks passed.

## Focus areas
- **WaitHealthy ready loop.** `ready` runs only after a successful TCP probe; a failure becomes `errNotReady` and the loop continues on the usual interval until the deadline. `Exec` is bounded to 10 s; with `Probe`'s 10 s a round is at most ~20 s, under the 30 s `HeartbeatTimeout` (heartbeat at the top of each round). The deadline can be overrun by at most one round, same as before. `healthError` maps `errNotReady` to a fixed sentence (port + human duration, no command output). `Docker.Exec` uses `checkName`, argv only, discards output, error carries only the exit code; `ready` drops even that. Correct.
- **`pg_isready -h 127.0.0.1`.** Right call: the official entrypoint's temporary init server runs with `listen_addresses=''` (socket only), so the socket form reports ready during initdb. MySQL's init server runs with `--skip-networking`; the TCP `mysqladmin ping` is equivalent. `mysqladmin ping` exits 0 even on "access denied", which is what readiness wants (server up). The password is expanded by `sh` inside the DB container only; the host argv carries the variable name.
- **No `GetVersion`.** Agreed: `WaitInput.ServiceType` is activity input (`omitempty`), not workflow shape; command sequence unchanged; replay tests pass. Old worker running the activity ignores the field (TCP only). The pre-`port-discovery` branch does not set it, which only affects histories that predate postgres/mysql existing.
- **EnsureCredentials / `HasOtherStartedDeployment`.** CAS (`ReplaceEnvVarIfEquals`) kept; replacement only for postgres/mysql; WARN carries key and ids, never the value (test asserts). The current deployment is excluded by id and has already been claimed when `EnsureCredentials` runs, so concurrent deployments see each other as started and keep. See STAFF-4 for a wording nit.
- **Replaced tests.** The removed tests asserted the pre-P2-4 refusal/`image_not_built_yet`, which is now wrong behaviour; `TestDeployPostgresMySQLManagedPath`, `TestRunContainerPostgresMySQLManagedSpec`, `TestCreateServicePostgresMySQL` assert the new state. Not weakened.
- **`ScrubDeletedService`** now iterates `ManagedPasswordEnvs` with `ReservedEnvKey(serviceType, k)`: correct for all four types, but untested for the new two (STAFF-1).
- **`createAvailable`** refuses only `image`; API test covers both new bodies and `reserved_env_var` on set and delete.
- **UI.** `passwordEnvKey` correct for both types with `check:logic` cases; menu items enabled, no styling touched. `buildConnectionUrl` still renders a `redis://` URL for them (STAFF-3).
- **CLAUDE.md.** Managed lists, purge rule, password keys, the SEC-1 exception, images/ports/env/caps and create bodies match the code.

## Rulings on the Engineer's deviations
1. **SEC-1 tightened (no other deployment ever left queued):** approved. The literal plan rule would discard a password initdb already used after a failed first deploy; the implemented rule implies the plan's and protects the data. Wording nit in STAFF-4.
2. **Ready commands (`-h 127.0.0.1`, `sh -c` mysqladmin):** approved (reasons above).
3. **No `GetVersion`:** approved.
4. **Ready-timeout sentence:** approved; fixed text, no DB output.
5. **Mount check instead of a `docker volume ls` diff:** approved. Inspecting the container's mounts (exactly the named volume at `DataDir`) proves the same property for the container under test without racing other users of the shared daemon.
6. **Removed pre-P2-4 tests:** approved; replaced by tests of the new behaviour.

Open choice, **MySQL without CHOWN:** accepted (least privilege, verified on first start and redeploy). A volume restored by hand with non-mysql ownership needs `chown -R 999:999` by the operator; add that line to the backup/restore runbook when P2-5 or the gate touches it.

## Findings

[STAFF-1] severity: low
where: control-plane-go/internal/store/teardown_test.go:138
problem: `ScrubDeletedService` was changed to keep the generated password of postgres/mysql, but the keep-only-the-generated-password table still has only redis and mongodb rows.
evidence: `{store.TypeRedis, store.RedisPasswordEnv}, {store.TypeMongoDB, store.MongoPasswordEnv}` are the only cases.
fix: add `{store.TypePostgres, store.PostgresPasswordEnv}` and `{store.TypeMySQL, store.MySQLPasswordEnv}` rows.

[STAFF-2] severity: low
where: control-plane-go/internal/workflows/names.go (comment above the postgres entry and above `postgresCaps`)
problem: the comment cites `internal/runtime/docker_managed_integration_test.go` (the plan's name; the file is `docker_managed_sql_integration_test.go`) and says the tests "proved needed" the caps. The integration test proves the sets suffice; necessity comes from the one-at-a-time removal runs recorded in `p2-task-4.md`.
fix: name the real file and say "sufficient per the integration test; each cap's necessity per the P2-4 task record".

[STAFF-3] severity: low
where: cp-ui/src/lib/serviceActions.ts:110-114 (`buildConnectionUrl`)
problem: postgres/mysql services are creatable now, and their Connection tab shows a `redis://default:<pw>@host:port` URL until P2-5.
evidence: only the Mongo branch differs; everything else falls to the Redis form.
fix: already planned (P2-5 PROD-2); carry forward explicitly so P2-5 replaces it before the Part 2 gate. Not blocking a dev-only intermediate state.

[STAFF-4] severity: low
where: control-plane-go/internal/store/deployments.go `HasOtherStartedDeployment`; record deviation 1
problem: "ever left queued" is implemented as `status <> 'queued'`, so a deployment that went `queued → failed` without running (cancelled or dead before the claim) also counts as started and the stored password is kept. This is the conservative direction (never discards a possibly-used password), but the doc says something narrower.
fix: reword the comment to "a deployment other than exceptID whose status is not queued (started, or ended without starting)"; no code change.

[STAFF-5] severity: low
where: control-plane-go/internal/workflows/managed_sql_test.go `TestWaitHealthyManagedReadyCmd`
problem: no case shows the ready command is skipped while the TCP probe fails (the ordering in `waitForHealth`), and the never-ready case checks the error but not the tenant `system` line.
fix: add a probe-fails-then-succeeds case asserting no `exec` before the first successful probe, and assert the logged line carries the sentence.

RESULT: APPROVE (0 critical, 0 high, 0 medium, 5 low)
