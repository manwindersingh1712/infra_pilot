# Plan 4 P2-5: combined re-review of fix round 1 (Security + Staff + Product)

Reviewed commit `7310a3d` (squashed; pre-squash `1d9e1a6`), which contains the squashed P2-5 work and fix round 1. I read the committed files (`git show 1d9e1a6:<path>` (pre-squash ids; squashed into `7310a3d`)), not the working tree, because the P2-6 Engineer is editing it. Role briefs: `docs/superpowers/agents/{security,staff,product}.md`. Findings under review: `p2-task-5-{staff,product,security,verifier}.md`. The fix list is in the "Fix round 1" section of `p2-task-5.md`.

## Commands (on `git archive 1d9e1a6` extracted to a scratch dir)
- `go test -race -count=1 -p 2 ./internal/store/ ./internal/workflows/ ./internal/api/ ./internal/published/`: all `ok` (store 5.7s, workflows 11.8s, api 73.9s, published 1.3s). The api tests use testcontainers Postgres, not the dev DB.
- `cp-ui npm run check:logic`: `ok: 106 checks passed`.
- I read the managed images' entrypoints for `mysql:8.4`, `postgres:16` and `mongo:7` in `--network none` throwaway containers. I also ran two throwaway containers (`--network none`, removed afterwards) to confirm RR-1 and RR-2. Nothing else was touched: no dev stack, no dev DB, no `.env`, no browser walk.

## Verification of the fix round

**STAFF-1: closed, with one ruling overturned (RR-1).**
- `store.ManagedSetupEnvKey` is part of `ReservedEnvKey`:
  - postgres: `POSTGRES_USER`, `POSTGRES_DB`, `PGDATA`, `PGPORT`;
  - mysql: `MYSQL_DATABASE`, `MYSQL_TCP_PORT`;
  - mongodb: `MONGO_INITDB_ROOT_USERNAME`.
- `POST /services/:id/env` refuses these keys through `ReservedEnvKey` (`services.go:491`). That handler is the only caller of `UpsertEnvVar` in the API. `DELETE` checks only `ManagedPasswordKey` (`:552`), so an older row can still be deleted.
- `managedEnvFor` drops such a row. The WARN names key, serviceType, serviceId and deploymentId, and never the value. The image's value then holds.
- Tests: `TestManagedEnvDropsSetupVars` asserts the image value is kept, the non-reserved keys are kept, Redis is unaffected, and no value is logged. `TestManagedSetupKeysAreReserved` asserts 400 with nothing stored, that the delete works, and that the names stay ordinary on `app`.
- `PGPORT` and `MYSQL_TCP_PORT` are correctly added. The postgres entrypoint's temp server uses `-p "${PGPORT:-5432}"`, and mysqld reads `MYSQL_TCP_PORT` as its default port.
- The `_FILE` variants of the reserved keys (`POSTGRES_USER_FILE`, `POSTGRES_DB_FILE`, `MYSQL_DATABASE_FILE`, `MONGO_INITDB_ROOT_USERNAME_FILE`, `*PASSWORD_FILE`) cannot silently change anything. The image or the worker always sets the plain variable, so `file_env` fails the start with "Both X and X_FILE are set (but are exclusive)".
- **Ruling on `MYSQL_USER`/`MYSQL_PASSWORD`: not accepted.** The rationale ("change neither root nor the root password") is wrong for `mysql:8.4`, see RR-1.
- **Ruling on `MONGO_INITDB_DATABASE`: accepted.** It is passed as an argument to the init-script runner, the root user is created with `_js_escape`, and the value is not in the published URL.

**STAFF-2: closed.** Carry-forwards (a), (b) and (c) are in "Task 6 (P2-6)" of `2026-10-11-go-plan4-railway.md`:
- (a) The scrub list is built from the resolved env, with a sentinel test.
- (b) `unresolved_reference` for a database that has not been deployed yet is a separate error from `unknown_reference` for a typo, and both are tested.
- (c) Precedence is system > published > the target's user variables, with table rows for each case.

The text is specific enough to implement and test.

**STAFF-3: closed.** The `getServiceEnv` comment now states only the `keys=` contract.

**PROD-1: closed (code).** `monoValue` (`nowrap`, `overflowX: auto`, `minWidth: 0`) is applied to the address, the variable values, the local rows and the CLI `<code>`. Keys keep `overflowWrap: anywhere`, and `wordBreak: break-all` is gone. The values sit in grid or flex items, so they are blockified, and with `minWidth: 0` the `1fr` track can shrink and scroll. See RR-3 for a small follow-up.

**PROD-2: closed.** `connectRows` returns only the variables. `localUrlRow` draws the 127.0.0.1 URL in the Private network card under "Local (dev)":
- It follows the same mask, reveal and copy rules. `copySecret` searches both lists, so Copy of `LOCAL_URL` fetches the reveal first.
- It is null without a password.
- The copy under it says "For use from your machine only (development)…".
- The "Copy these into another service's Variables" note now sits under variables only.

**PROD-3: closed.** `cliHint` without a password reads "… Redeploy to generate a password first." `check:logic` covers all four cases (with and without a password, with and without a local address).

**PROD-4: closed.** `noPasswordNotice`: Redis keeps the base sentence. The other types add "If it already holds data, the new password will not apply: the image sets it only when it creates the database." The entrypoints confirm this: mongo, postgres and mysql run their user and password setup only on an empty data dir. The follow-up for existing volumes is in the backlog for Product/CTO.

**PROD-5: closed.** It is in the backlog under "Plan 4 P2-5" as pre-existing, owned by the reconciler.

**CLAUDE.md** is accurate for the fix round, except the sentence "`MYSQL_USER`/`MYSQL_PASSWORD` stay settable (an extra user; root and the database stay as published)" (RR-1).

## Findings

[RR-1] severity: low (Security; same class as P2-4 SEC-2, owner-only)
where: control-plane-go/internal/store/models.go `ManagedSetupEnvKey` (mysql), `AuthDisablingEnvKey`; CLAUDE.md managed-DB bullet; `p2-task-5.md` fix-round decision
problem: The fix round leaves `MYSQL_USER` and `MYSQL_PASSWORD` settable on the grounds that they change neither root nor the root password. That is not true of `mysql:8.4`.
- The entrypoint pastes both values, unescaped, into SQL that runs as root during init: `CREATE USER '$MYSQL_USER'@'%' IDENTIFIED BY '$MYSQL_PASSWORD' ;` (docker-entrypoint.sh:317).
- The owner can therefore run any SQL as root at init, for example give `root@'%'` an empty password. That turns network authentication off, which SEC-2 reserved `MYSQL_ALLOW_EMPTY_PASSWORD`/`MYSQL_RANDOM_ROOT_PASSWORD` to prevent.
- Two more init-time keys break the published `root` connection without an error at deploy time:
  - `MYSQL_ROOT_HOST` (and `MYSQL_ROOT_HOST_FILE`): `localhost` means no `root@'%'`, and the value is also interpolated into SQL.
  - `MYSQL_ONETIME_PASSWORD`: `ALTER USER 'root'@'%' PASSWORD EXPIRE`.

Impact: own database only, reachable from the owner's project network (plus dev loopback). No cross-tenant effect.
evidence: A throwaway `mysql:8.4` (`--network none`) with `MYSQL_ROOT_PASSWORD=rootpw123 MYSQL_DATABASE=app MYSQL_USER=app MYSQL_PASSWORD="p'; ALTER USER 'root'@'%' IDENTIFIED BY ''; -- "` starts normally. `mysql -h127.0.0.1 -uroot` then connects without a password, and `mysql.user` shows `root % haspw=0`.
fix: Reserve the image's whole configuration namespace per type instead of a list, so the next image key cannot reopen this: for mysql, every `MYSQL_*` key (400 `reserved_env_var`; the worker drops a Node-era row with the existing WARN). Dropping the extra-user feature loses little: it is not published, and the owner can create users over SQL. Correct the CLAUDE.md sentence and the fix-round decision. Timing: with or before P2-6, as STAFF-1 required, because `${{db.MYSQL_URL}}` consumers rely on root working.

[RR-2] severity: low (Security; same class as P2-4 SEC-2, owner-only)
where: control-plane-go/internal/store/models.go (postgres keys); `postgres:16` docker-entrypoint.sh:92
problem: `POSTGRES_INITDB_ARGS` is not reserved, and the entrypoint runs it through `eval`: `eval 'initdb --username="$POSTGRES_USER" --pwfile=… '"$POSTGRES_INITDB_ARGS"' "$@"'`. The owner can run shell at init as the postgres user. That can append `host all all all trust` ahead of the entrypoint's `scram-sha-256` line, which is equivalent to the reserved `POSTGRES_HOST_AUTH_METHOD=trust`. It can also pass `--username` and change the superuser the published variables name.
- The shell itself gives nothing an app service does not already have: the same hardening applies and the container is on the owner's own network.
- `POSTGRES_INITDB_WALDIR` is the `PGDATA` case for the WAL: a directory outside the volume is lost on the next deploy, and the database is then broken.
evidence: A throwaway `postgres:16` (`--network none`) with `POSTGRES_INITDB_ARGS='; echo "host all all all trust" >> "$PGDATA/pg_hba.conf"; echo INJECTED-RAN'` logs `INJECTED-RAN`. Its `pg_hba.conf` ends `host all all all trust` / `host all all all scram-sha-256`, and the first match wins.
fix: As in RR-1, reserve the namespace: for postgres, every `POSTGRES_*` key and every `PG*` key (libpq and server defaults such as `PGPORT`, `PGDATA`, `PGHOST`, `PGUSER`, `PGDATABASE` already matter); for mongodb, every `MONGO_INITDB_*` key, which also covers `MONGO_INITDB_DATABASE` at no real cost. Keep the password keys' own rule for delete. Pre-existing since P2-4 and not introduced by P2-5. Same timing as RR-1.

[RR-3] severity: info (Product)
where: cp-ui/src/components/ConnectTab.tsx `monoValue`
problem: A value longer than the column is now clipped at the right edge. On macOS the overlay scrollbar shows only while scrolling, so a long `DATABASE_URL` looks complete when it is not. This is acceptable, because Copy is the main path and PROD-1's wrap inside a token is gone. I did not check it in a browser.
fix: Optional: `textOverflow: "ellipsis"` does not work together with `overflowX: auto`, so use a right-edge fade, or a `title` on non-secret values. Backlog or leave as is.

## Verdicts
- **Security: FINDINGS (2 low: RR-1, RR-2).** Both are owner-only ways around the P2-4 "no managed DB without auth" rule (SEC-2), reached through image init keys. Neither is cross-tenant. They do not block closing P2-5. Fix them before P2-6 consumes `PublishedVars` (the STAFF-1 timing), or at the latest at the Part 2 gate. Also correct the inaccurate CLAUDE.md sentence.
- **Staff: APPROVE.** STAFF-1, STAFF-2 and STAFF-3 are verified, and the tests prove the new branches. The `MYSQL_USER`/`MYSQL_PASSWORD` ruling is overturned (RR-1), and my recommendation for the key sets is namespace reservation per type rather than a list (RR-1, RR-2). The `MONGO_INITDB_DATABASE` ruling would be subsumed by that.
- **Product: APPROVE.** PROD-1 to PROD-5 are verified in code and `check:logic`. RR-3 is info only.
