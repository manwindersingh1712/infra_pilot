# Plan 4 P2-6: reference variables and shared variables, Engineer record

Base: `7310a3d` (squashed; pre-squash `1d9e1a6`). Commit: `45df7f3` (squashed; pre-squash `51a46a7`) "feat(go): Plan 4 P2-6, reference and shared variables".

## What changed
- `internal/refs` (new, no deps): grammar `${{<ns>.<KEY>}}` with optional spaces; namespace `[A-Za-z0-9_-]+` (a wrongly cased slug is reported unknown instead of used as written), key as `runtime.ValidEnvKey` (first `.` ends the slug); `Find`, `Replace`, `Expr`, `Shared = "shared"`. Mirrored in `cp-ui/src/lib/references.ts` (check:logic rows match the Go table).
- `internal/workflows/refs.go`: `resolveRefs` (pure) + `Activities.deployEnv` (decryptedEnv, then resolution only when a value holds a reference) used by `BuildImage`, `PreDeploy` and `RunContainer` in place of `decryptedEnv`, before any build or pull. Scope: `shared` is always the project's shared variables (never a service, even a row holding slug `shared`); otherwise the live service of the same project by slug (`ListServices(projectID)`, guarded against `""`). Target precedence (STAFF-2 c): system > published > own. Target system vars: SERVICE_ID, SERVICE_NAME, PROJECT_ID, PRIVATE_DOMAIN, PUBLIC_DOMAIN (routed only); no deployment/git vars. One level: a referenced value holding `${{` is used as written + a deployment warning (keys only).
- Errors (non-retryable, keys only): `unknown_reference: <KEY> -> <ns>.<VAR>` (`UnknownReference`), `unresolved_reference: <KEY> -> db.DATABASE_URL (db has not been deployed yet; deploy it first)` (`UnresolvedReference`, STAFF-2 b: a managed DB's URL/password keys without a password; a user row of that name does not stand in). Each writes one `[error]` line to source `system` ("Variable X references …, but there is no service named … [unknown_reference]" / "… publishes only once it has been deployed. Deploy … first … [unresolved_reference]").
- Scrubbing (STAFF-2 a): the secret parts references substituted (shared values, target's own vars, published secrets) plus every referenced DB's password (plain and URL-escaped) join the scrub lists: `build.Spec.ScrubValues` / `DetectInput.ScrubValues` (in `detectScrubber`, hence build errors, the build log, detect output, and the plan-secret hint scrubber), `buildLogScrub`, the pre-deploy sink/writer.
- Store: `SetProjectVar` refuses a value without `enc:v1:` (`ErrNotEncrypted`, never echoes it).
- API (`internal/api/projectvars.go`): `GET/POST/DELETE /projects/{id}/variables` (ownsProject first → 404; set: ValidEnvKey, one line, 32 KiB, not the mask, `INFRAPILOT_*` → `reserved_variable`; encrypted; answered masked; reveal with `keys=` and audit line `shared variables revealed` without keys/values; delete idempotent), `GET /projects/{id}/references` (names + source only, for autocomplete), `POST /services/connections` adds `suggestions` (either direction, app ↔ managed DB: the DB's `*_URL` key as `${{slug.KEY}}`; `[]` when the app already has the key or for two apps).
- UI: `VariablesTab.tsx` (extracted from `ServiceDetailsPanel`, on theme tokens: table with Show/Hide (text, no emoji) and Delete, add row with `ReferenceInput` (ARIA combobox/listbox `${{` autocomplete over `shared` + slugs, then keys with their source), reference hints (unknown service/key), highlighted references in shown values, Raw editor (`KEY=VALUE`, parse errors per line, diff summary, confirm before deletes, generated DB password never shown or touched)); `SharedVariablesDialog.tsx` (modal, `useDialogFocus`, add/show/hide/delete/copy `${{shared.KEY}}`), opened by "Shared variables" on the canvas (top right); canvas suggestion card "Add DATABASE_URL to api?" with one-click add.
- CLAUDE.md: managed-DB reserved-key sentence, ProjectVariable bullet, new "Reference variables" section, project routes, connections route, Variables tab UI.

## P2-5 carry-ins (re-review `p2-task-5-rereview.md`)
- RR-1/RR-2: `store.ManagedSetupEnvKey` is now whole namespaces: postgres `POSTGRES*` and `PG*`, mysql `MYSQL_*`, mongodb `MONGO_INITDB_*`, minus `ManagedPasswordKey` and `AuthDisablingEnvKey` (they keep their own checks/messages). **Case decision: case-insensitive prefix** (like `IsSystemVarKey`): the images read upper case only, so refusing look-alikes costs nothing and avoids `mysql_user` sitting next to the real name. Same behaviour: set → 400 `reserved_env_var`, delete of an older row allowed (test), `managedEnvFor` drops with WARN (key, type, serviceId, deploymentId, no value; test now includes `MYSQL_PASSWORD`, `MYSQL_ROOT_HOST`, `POSTGRES_INITDB_ARGS`). Tests: `TestReservedEnvKey` rows (MYSQL_USER/PASSWORD/ROOT_HOST/ONETIME_PASSWORD, POSTGRES_INITDB_ARGS/WALDIR, PGHOST, lower-case, MONGO_INITDB_DATABASE, negatives MONGO_URL/MYSQLX_PORT/other types), `TestManagedSetupEnvKey`, API `TestManagedSetupKeysAreReserved` (MYSQL_USER is no longer settable). CLAUDE.md sentence about MYSQL_USER/MYSQL_PASSWORD replaced. UI `reserved_env_var` message names the namespaces.
- RR-3: `ConnectTab` non-secret mono values (host, local, local URL when not secret, variable rows) get a `title` with the full value.

## Deviations
1. TDD: refs grammar and the pure resolver were written with their tests in one step; activity/API/store tests were written first and seen failing (ScrubValues compile failure, plaintext SetProjectVar, reserved namespace rows, pre-deploy password leak before the referenced-password scrub was added).
2. `ReservedEnvKey` is not applied to shared-variable keys: it is per service type and a project has none; a shared value reaches a service only through the service's own variable, whose key is checked there. `INFRAPILOT_*` is refused.
3. Plan names `internal/api/canvas.go` for suggestions and `VariablesTab.tsx`: the helpers live in the new `projectvars.go`; `VariablesTab.tsx` is new (the tab was `EnvVarSection` inside `ServiceDetailsPanel.tsx`).
4. Added `GET /projects/{id}/references` (not in the plan text) so the autocomplete needs one request and no values.
5. Suggestions carry `serviceId`/`serviceName` (the app end) and work in either drag direction.
6. Scrub beyond the plan: a referenced DB's password (plain + URL-escaped) is scrubbed whenever any of its variables is referenced, because `${{db.DATABASE_URL}}` puts the password inside a larger value (found by the pre-deploy test).
7. No workflow-shape change (data inside existing activities): no GetVersion, no new replay history. No migration.
8. The detect preview does not resolve references (written values go to `railpack prepare`); documented.

## Tests / checks (from `control-plane-go/` unless noted)
- `go build ./... && go vet ./...`: `VET_OK`
- `go test -race -p 2 ./internal/refs/ ./internal/store/ ./internal/api/ ./internal/workflows/ ./internal/worker/build/ ./internal/published/`: all `ok` (api 81.7 s, workflows 11.8 s, build 10.2 s)
- `go test -race -p 2 ./cmd/...`: `ok` api, migrate, worker
- `golangci-lint run`: `0 issues.`
- `gosec -quiet -exclude=G204 ./...`: exit 0, no output
- `gitleaks detect --redact --no-banner --log-opts="--no-merges --first-parent d4d6a8a..HEAD" --exit-code 1`: `no leaks found`, exit 0
- `gofmt -l`: only `internal/api/buildlines_test.go` (pre-existing, untouched)
- `cp-ui`: `npm run lint` 0 errors (3 pre-existing exhaustive-deps warnings in files touched only elsewhere), `npm run build` built, `npm run check:logic` `ok: 113 checks passed`
- Docker: only testcontainers (reaped by ryuk); nothing else created. Free disk 55 GB. The dev stack was not touched; the new screens were not viewed in a browser (the running dev API predates the routes).

## Open questions
- Should a reference to a target's deployment-specific system variables (`INFRAPILOT_DEPLOYMENT_ID`, git vars) resolve from its latest deployed deployment? Today they are `unknown_reference`.
- Malformed `${{…}}` (e.g. `${{db}}`) is used as written, silently at deploy time (the UI does not flag it either). Worth a warning?
- P2-4 SEC-1 interplay: an app that resolves `${{db.PGPASSWORD}}` before the DB's first deploy finishes gets `unresolved_reference` only if no password row exists; if `EnsureCredentials` later replaces an unused password, an app deployed in between holds the old one until redeployed.
- The Variables tab does not refresh when the canvas suggestion adds a variable to the service whose panel is open.

## Fix round 1 (commit 8986fcb)
- **SEC-1:** `refs.ReplaceLimit` checks each literal part and each looked-up value against the remaining budget before writing it, and stops without further lookups (`ErrTooLarge`); `Replace` = no limit. `resolveRefs` walks keys in order with limit = min(`runtime.MaxEnvValueBytes` 32 KiB, 1 MiB − used − len(key) − 2), total = `runtime.MaxResolvedEnvBytes` (1 MiB, sum of len(key)+len(value)+2). Failure: non-retryable `reference_too_large: <KEY> (…)`, type `ReferenceTooLarge`, one system `[error]` line naming the key only (value cap and total cap have their own sentence). The API's `maxEnvValue` is now `runtime.MaxEnvValueBytes`. No separate per-value reference-count cap: the size check already bounds work to ~32 KiB per value. Tests: `TestReplaceLimit` (stops after 2 lookups of 4,096), `TestResolveRefsTooLarge` (4,096 × 32 KiB: error, < 8 MiB allocated, < 2 s; exactly 32 KiB ok, +1 byte fails; 40 × 32 KiB fails at `V31` as total), `TestRunContainerReferenceTooLarge` (no docker call, one `[error]` line without the value).
- **SEC-2:** VariablesTab `revealKey` and SharedVariablesDialog `toggle` fetch `?reveal=true&keys=<KEY>` and merge; Hide drops that value. The raw editor keeps the full reveal (`revealAll`); closing it keeps only the values still shown.
- **STAFF-1:** `fresh` in the fixture has user rows `DATABASE_URL`/`PGPASSWORD`; rows assert both stay `unresolved_reference`.
- **STAFF-2:** `published.EscapeUserinfo` exported and used; test row `a$b+c;d=e&f,g` checks the form is in the URL and in the scrub list.
- **STAFF-3:** both patterns use `[\t\n\f\r ]`; rows for NBSP (both sides), `\v`, U+3000, `\f…\r` in Go and TS, `$${{db.X}}` in TS.
- **STAFF-4:** CLAUDE.md grammar bullet and `REFERENCES_HELP`: any reference-shaped text is read as a reference, no escape.
- **STAFF-5:** Tab accepts only a `complete` item (`tabAccepts`), otherwise no `preventDefault` (focus moves, the list closes on blur); `aria-controls` only while open.
- **STAFF-6:** `acceptSuggestion` reads the masked env list first; if the key exists, `window.confirm("api already has DATABASE_URL. Replace it with ${{db.DATABASE_URL}}?")`, declining shows "Kept the existing DATABASE_URL on api."
- **Open Q2 / PROD-1:** `GET /services/:id/env` rows carry `references` (the `<ns>.<KEY>` names, also when masked); `savedRowChecks` flags unknown references on every saved row (from the shown value, a pure reference, or the names). `hasMalformedRef` adds "This holds ${{ but no valid reference …, so it is used as written." under the add row, the raw editor (per key) and shown values.
- **PROD-2:** `refs.IsPure` (references back to back, nothing else): the env list and the POST answer return such a value as written with `reference: true`; the table shows it highlighted with no Show button. Mixed values stay masked. The masked list now decrypts each row to classify it; a row that fails to decrypt is still just masked (no new 500).
- **PROD-4:** `[error]` sentences: "…but there is no service named nope in this project." / "…but the service db has no variable NOPE." (`refError.noService`).
- **PROD-5:** `completions(ctx, data, {excludeId})` leaves out the edited service; a service's detail is its name only when it differs from the slug (else empty, not rendered).
- **PROD-6:** the canvas dispatches `cp:env-changed` (`ENV_CHANGED_EVENT`) after adding; an open VariablesTab of that service reloads (while its raw editor is open it shows a notice instead, so the diff base is kept).
- **Backlog:** PROD-3 and open question 3 added to `review/backlog.md`; CLAUDE.md gains "deploy a referenced database first" and the stale-password window sentence.
- STAFF-8 (info): one comment sentence on `deployEnv` that resolved values never travel through workflow inputs.

### Checks (from `control-plane-go/` unless noted)
- `go build ./... && go vet ./...`: `VET_OK`
- `go test -race -count=1 -p 2 ./internal/refs/ ./internal/published/ ./internal/runtime/ ./internal/store/ ./internal/workflows/ ./internal/api/ ./cmd/...`: all `ok` (runtime 146.5 s, api 77.1 s, workflows 12.8 s)
- `golangci-lint run`: `0 issues.`
- `gosec -quiet -exclude=G204 ./...`: exit 0, no output
- `gitleaks detect --redact --no-banner --log-opts="--no-merges --first-parent d4d6a8a..HEAD" --exit-code 1`: `8 commits scanned`, `no leaks found`, exit 0
- `gofmt -l`: only `internal/api/buildlines_test.go` (pre-existing)
- `cp-ui`: `npm run lint` 0 errors (3 pre-existing warnings), `npm run build` `✓ built`, `npm run check:logic` `ok: 118 checks passed`
- Not viewed in a browser; dev stack not touched.
