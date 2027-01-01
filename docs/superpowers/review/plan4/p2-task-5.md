# Plan 4 P2-5: published database variables and the Connect tab, Engineer record

Base: `02a160d` (squashed; pre-squash `31758b0`). Commit: `7310a3d` (squashed; pre-squash `57c8eca`) "feat(go): Plan 4 P2-5, Connect tab and published variables".

## What changed
- New package `internal/published` (depends only on `store`): `Vars(type, slug, password)`, `Masked(type, slug, hasPassword)`, `URL`/`MaskedURL`, `PrivateDomain`, `Port`/`PortNumber`/`User`/`Database`, `LocalHost = "127.0.0.1"`. Ordered `[]Var{Key, Value, Secret}`; passwords percent-escaped in URLs (every byte outside `A-Za-z0-9-._~`); without a password the URL and password variables are absent.
- `internal/workflows/vars.go`: `PublishedVars(svc store.Service, password) map[string]string` (the plan's name, for the P2-6 resolver), a thin wrapper over `published.Vars`. `names.go`: `PrivateDomain` delegates to `published.PrivateDomain`. Test: ports/users/databases of `published` equal `Managed` (image port, `MONGO_INITDB_ROOT_USERNAME`, `POSTGRES_USER`/`POSTGRES_DB`, `MYSQL_DATABASE`).
- `internal/api/connect.go`: `GET /services/{id}/connect` (owner only via `ownedService`, 404 otherwise; 400 `connect_not_applicable` for non-managed). Decrypts only the generated password key; masked (`********`) unless `?reveal=true`, which logs `connection revealed` with serviceId/userId/requestId, no keys or values. `local` (127.0.0.1 + `hostPort`) only with `Deps.ExposeManagedPorts` and a live `deployed` deployment that published a port. `cmd/api/main.go` passes `cfg.ExposeManagedPorts`.
- UI: new `cp-ui/src/components/ConnectTab.tsx` replaces `ConnectionSection` in `ServiceDetailsPanel.tsx`. Theme tokens only (`color`, `space`, `radius`, `fontSize`, `font.mono`, `buttonStyle`, `noticeStyle`): "Private network" card with `<slug>.internal:<port>` (+ `127.0.0.1:<port>` in dev) and copy, the P2-3 "Active once … deploy it again." line, a variables table (mono keys/values, copy per row, Reveal/Hide values), and a "Connect from a terminal" block. `serviceActions.ts`: `connectPath`, `parseConnectInfo`, `connectRows`, `cliCommand`, types `ConnectInfo`/`ConnectVar`/`ConnectRow`; removed `buildConnectionUrl`, `buildConnectionRows`, `connectionHost`, `passwordEnvKey`, `revealKeysPath`, `managedPort`, `MASK`, `PasswordState`, `shellQuote` (PROD-2: replaced by the API). `check:logic` cases per type.
- RR-1/RR-2 (P2-3 re-review, backlog): `privnet.go` runs `docker network disconnect` on a detached 30 s context (`Docker.disconnect`); an unexpected disconnect error is followed by a reconnect and the error is returned (joined with a reconnect error if any); `reconnect` counts "already exists" as done. Tests: `ctxRunner` (records `ctx.Err()` of each `docker network` run) pins the connect context in `TestReleaseAliasReconnect` (mutation check: removing `WithoutCancel` from `reconnect` fails it) and `TestReleaseAliasDisconnectDetached` (disconnect after a cancel, unexpected error → reconnect, "already exists"). Backlog item marked DONE.
- `.claude/CLAUDE.md`: packages list, private-networking disconnect sentence, the published-variables bullet, the endpoint, `EXPOSE_MANAGED_PORTS` note.

## P2-4 carry-ins
- RR-1: `ManagedImage.ReadyCmd` comment now says it runs argv-only and must not need a secret.
- RR-2: `managedEnvFor` takes the `store.Job`; the WARN names `serviceId` and `deploymentId` (test asserts both, and still no value).
- RR-5: every CLI command prompts for the password, none carries it: `psql -h <host> -p <port> -U postgres app`, `mysql -h … -P … -u root -p app`, `redis-cli -h … -p … --user default --askpass`, `mongosh --host … --port … -u admin --authenticationDatabase admin` (check:logic case, including "no password in any command").
- RR-4: backlog entry added (reserve `PGDATA`/`POSTGRES_USER`/`POSTGRES_DB`/`MYSQL_DATABASE`).

## Deviations
1. Code lives in `internal/published`, with `workflows.PublishedVars` as a wrapper: `internal/api` does not import `workflows` today (no Temporal SDK in the API's dependency graph), and importing it only for this function would link the whole workflow/build code into the API.
2. Redis also publishes `REDISUSER=default` (Railway does; the plan's list omits it).
3. Mongo URL follows the plan (`mongodb://admin:<pw>@host:27017`, no `/?authSource=admin` as the old UI had): without a path the default authSource is `admin`.
4. The local URL uses `127.0.0.1`, not `localhost` (ports are published on 127.0.0.1 only; `localhost` can resolve to `::1` first).
5. The tab loads the masked answer; plain values are fetched only on Reveal or on Copy of a secret row (the old tab revealed the password on every open). Copy after the fetch can fail in a browser that requires the click's user activation (Safari); the button then says "Copy failed" and Reveal + Copy works.
6. CLI commands prompt for the password for all four types (RR-5 taken further for consistency; redis-cli `--askpass` needs redis-cli 6.2+).

## Tests / checks (from `control-plane-go/` unless noted)
- `go build ./... && go vet ./...`: `BUILDVET_OK`
- `go test -race -count=1 -p 2 ./internal/published/ ./internal/api/ ./internal/workflows/ ./cmd/api/`: all `ok` (api 84 s, workflows 13.9 s)
- `go test -race -short -count=1 ./internal/runtime/`: `ok`
- `golangci-lint run`: `0 issues.`
- `gosec -quiet -exclude=G204 ./...`: exit 0, no output
- `cp-ui`: `npm run lint` 0 errors (4 pre-existing warnings, none in touched code), `npm run build` built, `npm run check:logic` `ok: 104 checks passed`
- No migration. No Docker objects created. The dev stack was not touched, so the new tab was not viewed in a browser (the running dev API predates the route).

## Open questions
- Should `connect_not_applicable` be a 404 instead of 400 for non-managed services? Chose 400 to match `detect_not_applicable`.
- P2-6 will need `PublishedVars` for a target service with its decrypted password inside the activity; the map form is ready for that.

## Fix round 1 (commit `7310a3d` (squashed; pre-squash `918d3ee`), 2027-01-01)

Findings addressed: STAFF-1, STAFF-2, STAFF-3, PROD-1, PROD-2, PROD-3, PROD-4, PROD-5. (STAFF-4 info, not in scope.)

- **STAFF-1:** `store.ManagedSetupEnvKey(type, key)`, part of `ReservedEnvKey`: postgres `POSTGRES_USER`, `POSTGRES_DB`, `PGDATA`, `PGPORT`; mysql `MYSQL_DATABASE`, `MYSQL_TCP_PORT`; mongodb `MONGO_INITDB_ROOT_USERNAME`. Set → 400 `reserved_env_var`; delete of an older row stays allowed (the delete path checks only `ManagedPasswordKey`). `managedEnvFor` drops such a row (the image's value holds) with a WARN "…would change its published connection settings" naming key, serviceType, serviceId, deploymentId, never the value.
  - Decisions: `MYSQL_USER`/`MYSQL_PASSWORD` stay settable: they create an additional user with rights on `MYSQL_DATABASE` and change neither root, the root password nor the database published (`MYSQL_USER=root` makes the entrypoint refuse to start: own database only). Added `PGPORT` and `MYSQL_TCP_PORT` beyond the list: the published port depends on them (postgres and mysqld both read them as their default port), and the health check and published `*PORT` would then be wrong. `MONGO_INITDB_DATABASE` stays settable (init scripts only, not in the published URL).
  - Tests: `TestReservedEnvKeyManagedTypes` (new rows), `TestManagedSetupEnvKey` (store); `TestManagedEnvDropsSetupVars` (workflows: dropped per type, image value kept, WARN with key/type/ids, no value logged, non-reserved kept, Redis unaffected); `TestManagedSetupKeysAreReserved` (api, testcontainers: 400 + nothing stored, older row deletable, `MYSQL_USER` allowed, names ordinary on `app`). Backlog RR-4 marked DONE (and names the Mongo key). CLAUDE.md managed-DB bullet updated.
- **STAFF-2:** carry-forward block (a) scrub the resolved env + sentinel test, (b) distinct `unresolved_reference` for a never-deployed database, (c) precedence system > published > target's user vars, added to "Task 6 (P2-6)" in the Plan 4 doc.
- **STAFF-3:** `getServiceEnv` comment now describes the `keys=` contract only.
- **PROD-1:** `monoValue` style (nowrap, `overflowX: auto`, `minWidth: 0`) for the address, variable values, local rows and the CLI command; keys keep `overflowWrap: anywhere`; monospace kept; `wordBreak: break-all` removed.
- **PROD-2:** `connectRows` returns variables only; new `localUrlRow` draws the 127.0.0.1 URL in the Private network card under "Local (dev)", same mask/reveal/copy rule, with "For use from your machine only (development). Other services cannot reach 127.0.0.1; they use the private address above."
- **PROD-3:** `cliHint(info)`: without a password "… Redeploy to generate a password first." instead of "copy it from the variables above".
- **PROD-4:** `noPasswordNotice(type)`: Redis keeps the old sentence; mongodb/postgres/mysql add "If it already holds data, the new password will not apply: the image sets it only when it creates the database."
- **PROD-5:** backlog entry in a new "Plan 4 P2-5" section, plus a PROD-4 follow-up (auth migration of an existing volume) for Product/CTO.
- check:logic: 104 → 106 (localUrlRow replaces the old local-URL case; new noPasswordNotice and cliHint cases).

Commands:
- `go build ./... && go vet ./...`: ok.
- `go test -race -count=1 -p 2 ./internal/store/ ./internal/api/ ./internal/workflows/ ./internal/published/`: all ok (api 73.8s).
- `golangci-lint run`: `0 issues.`
- `gosec -quiet -exclude=G204 ./...`: no output, exit 0.
- `cp-ui`: `npm run lint` 0 errors (4 pre-existing warnings in ServiceDetailsPanel.tsx/ProjectCanvasPage.tsx); `npm run build` ✓ built; `npm run check:logic` `ok: 106 checks passed`.
- `gitleaks git --log-opts="d4d6a8a..HEAD"`: 7 commits scanned, no leaks found.
- No dev stack, dev DB or `.env` touched; UI not walked in the browser (dev UI/API not restarted per the rules).
