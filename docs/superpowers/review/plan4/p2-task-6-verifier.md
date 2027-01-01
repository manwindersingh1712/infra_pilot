# Plan 4 P2-6 (reference and shared variables): Verifier

Commit `45df7f3` (squashed; pre-squash `51a46a7`) on `go-migration`. Tree clean apart from the known untracked files and the Engineer record `p2-task-6.md`.

RESULT: PASS

## Suite (from `control-plane-go/`)

| Command | Result |
|---|---|
| `go build ./... && go vet ./...` | `VET_OK` |
| `go test -race -count=1 -p 2 ./...` | 23 packages `ok`, no FAIL, `EXIT=0` |
| `golangci-lint run` | `0 issues.` |
| `gosec -quiet -exclude=G204 ./...` | no output, exit 0 |
| `govulncheck ./...` (180 s alarm) | `No vulnerabilities found.` exit 0 |
| `cp-ui`: `npm run lint` | `0 errors, 3 warnings` (the 3 pre-existing exhaustive-deps warnings) |
| `cp-ui`: `npm run build` | `✓ built in 1.91s` |
| `cp-ui`: `npm run check:logic` | `ok: 113 checks passed` |

## Acceptance points → proving tests

| P2-6 point | Test(s) |
|---|---|
| Grammar `${{ns.KEY}}`, optional spaces, several per value, literal text around | `refs.TestFind`, `refs.TestReplace`; `TestResolveRefsTable` rows simple/spaces/multiple/literal |
| `shared` is always the project's variables, never a service | `TestSharedNamespaceNeverAService`, table row `shared` |
| Target precedence system > published > own (STAFF-2 c) | table rows `published shadows a user var`, `published shadows a user DATABASE_URL`, `system shadows a user var`, `user-only key of a db` |
| Unknown service / var / cross-project slug / deleted service → non-retryable `unknown_reference` before the pull | table rows `unknown service`, `wrong case slug`, `unknown var`, `unknown shared`; `TestRunContainerReferenceErrors` (`another project's slug`, `deleted service`); `TestBuildImageUnknownReference` |
| DB not deployed yet → `unresolved_reference` (STAFF-2 b); a typo stays unknown | rows `db without password: url/password/host resolves/typo`; `TestResolveRefsMessages` |
| One level: nested reference literal + warning | `TestResolveRefsNestedIsLiteral`, `TestNestedReferenceWarning` |
| Resolved values reach RunContainer / BuildImage / PreDeploy | `TestRunContainerResolvesReferences`, `TestBuildImageResolvesAndScrubsReferences`, `TestPreDeployScrubsReferencedPassword` |
| Scrub lists from the resolved env, referenced DB password never in build log / pre-deploy log / errors (STAFF-2 a) | `TestResolveRefsScrubList`, `TestResolveRefsScrubsPasswordOfReferencedDB`, `TestBuildAndPushScrubsScrubValues`, `TestPreDeployScrubsReferencedPassword` |
| Shared-variable routes: masked, reveal + audit line, validation, `INFRAPILOT_` refusal, idempotent delete, ownership 404, sentinel never echoed | `TestProjectVariablesRoundTrip`, `TestProjectVariablesValidation`, `TestProjectVariablesOwnership` |
| `SetProjectVar` refuses plaintext | `TestSetProjectVarRefusesPlaintext`, `TestProjectVarsEncryptedRoundTrip` |
| Connection suggestions per DB type, either direction, `[]` when present / app↔app | `TestConnectionSuggestions` |
| Autocomplete names without values | `TestProjectReferences` |
| UI reference grammar mirrors Go | `check:logic` (113 checks) |
| P2-5 RR-1/RR-2 namespaces | `TestReservedEnvKey`, `TestManagedSetupEnvKey`, `TestManagedSetupKeysAreReserved` |

Not covered by a test, by design: the plan's "`ReservedEnvKey` on shared keys" (Engineer deviation 2, reasoned in the record).

## Feature, on the running dev stack

API and worker rebuilt at `45df7f3` (squashed; pre-squash `51a46a7`) into `~/cp-logs/bin/{api,worker}`, restarted from `control-plane-go/` with logs appended to `~/cp-logs/go-{api,worker}.log` (worker with `RAILPACK_BIN=$HOME/bin/railpack`). New pids: API 60328, worker 60329. `/readyz` → `{"ok":true}`; worker: `reconciled nginx project networks attached=6 skipped=0 failed=0`.

Walk in project `test` (UI at http://localhost:5173, then the API):

1. PostgreSQL `verify-db` created from the New menu → deployed automatically → Online.
2. Shared variables dialog: `X` = a sentinel → "Saved X. Services that reference ${{shared.X}} get it on their next deploy." Masked row, Show reveals it. API audit line: `msg="shared variables revealed" projectId=… userId=… filtered=false revealedKeys=0` (no keys or values).
3. App `verify-app` from `https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi` ("Deploy later").
4. Dragged app → db on the canvas: card "Add DATABASE_URL to verify-app? Sets DATABASE_URL to ${{verify-db.DATABASE_URL}}, resolved when verify-app deploys." → Add → toast "Added DATABASE_URL to verify-app. Deploy verify-app to use it."
5. Variables tab: typed `${{` → listbox (`shared`, every slug); Enter → `${{shared.`, list `X  shared`; Enter → `${{shared.X}}`, hint "→ shared.X resolves when this service deploys." Added `SHARED_X`.
6. Deploy `cmycdkyyn000cjs3n31oukgvn`: `building` → `deployed`, `warnings: []`.
   - `docker inspect cp-cmycdkyyn…` env (password replaced by `<DBPW>`): `DATABASE_URL = postgresql://postgres:<DBPW>@verify-db.internal:5432/app`, `SHARED_X = <the sentinel>`, the `INFRAPILOT_*` set, `PORT = 8080`. The substituted password is exactly the DB container's `POSTGRES_PASSWORD` (32 bytes). `docker exec … env` agrees; `docker exec … python -c "socket.create_connection(('verify-db.internal',5432))"` → `tcp ok`.
   - `GET /logs/deployments/cmycdkyyn…?sources=stdout,stderr,system,build,predeploy&limit=5000`: 408 lines (`build` 404, `stderr` 4); DB password `absent`, URL-escaped password `absent`, shared sentinel `absent`.
   - `~/cp-logs/go-worker.log`, `go-api.log`: 0 occurrences of the password and of the sentinel.
7. Added `BAD_REF=${{nope-svc.X}}` (the add row warned: "No service "nope-svc" in this project. The deploy will fail with unknown_reference.") and deployed `cmycdojuu000hjs3ngas5usu7` → `failed`.
   - Worker: `ActivityType=BuildImage Attempt=1 Error="unknown_reference: BAD_REF -> nope-svc.X (type: UnknownReference, retryable: false)"` (one attempt, before any clone or build; no `cp-cmycdojuu…` container).
   - Log (only line): `system | [error] Variable BAD_REF references nope-svc.X, but there is no service named nope-svc in this project, or that service has no variable X. Fix the reference in Variables. [unknown_reference]`; the UI Logs tab shows it in the "Deployment failed" banner.
8. API spot checks: no token → 401 `unauthorized`; unknown project → 404 `Project not found`; `INFRAPILOT_X` → 400 `reserved_variable`; `bad key` and a two-line value → 400 `invalid_env_var`; `DELETE …/variables/NOPE` → 200 `{"deleted":true}`; `?reveal=true&keys=X` → the value; `GET /projects/:id/references` → `{services, shared:["X"]}`, verify-db lists `DATABASE_URL`/`PG*` as `published`, `POSTGRES_PASSWORD` as `variable`, no values (password count in the body: 0).

Cleanup: `DELETE /services/<verify-app>` → 202, `DELETE /services/<verify-db>?purgeData=true` → 202, `DELETE /projects/<test>/variables/X` → 200. After 20 s: no `cp-cmycdkyyn…`/`cp-cmycdhgpr…` container, no `cp-vol-cmycdhgp10001js3n05tu9a9p`, no route file, shared list `[]`, services back to `cutover-broken-repo, port, mongo, redis`, 3 connections (the verify connection went with the services). Scratch files removed. No other service touched, no migration, no prisma.

## Regression

- Existing managed DB deploy (postgres) and app build (Railpack fastapi) → pass.
- nginx reattach on worker restart → pass (`attached=6 failed=0`).
- Teardown with purge → pass.
- Full Go suite and UI checks → pass.

## Failures

None.

## Stack state

API pid 60328 and worker pid 60329 at `45df7f3` (squashed; pre-squash `51a46a7`) (pids in `~/cp-logs/go-{api,worker}.pid`), UI dev server on :5173 not restarted. Browser tab closed.
