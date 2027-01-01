# Plan 4 Part 2 Task 1 (P2-1): Security review

Commit: `17ff5ee` (squashed; pre-squash `a55fc50`) (feat(go): Plan 4 P2-1, shared project variables and unique service slugs (migration 00006)).
Reviewer: Security. This was a read-only review. No code was edited, and no migration was run against the dev DB.

## Tools

Run from `control-plane-go/`:

- `govulncheck ./...` (with `alarm 180`): `No vulnerabilities found.` (exit 0)
- `gosec -quiet ./...`: 4 issues, all G204 in `internal/runtime/exec.go:95,123,166` and `internal/runtime/logstream.go:65`. They are pre-existing and not in this diff. `internal/runtime` is the single shell-out point and passes argv lists, never a shell (the accepted G204 false positive). The diff adds no new findings.
- `gitleaks detect --no-banner --log-opts="a55fc50^!"`: `1 commits scanned … no leaks found`. (Pre-squash commit ids; squashed into `17ff5ee`.)
- `npm audit`: not run, because `cp-ui/package.json` is unchanged.
- Tests (testcontainers):
  - `go test ./internal/db/ -run TestMigration00006` → ok
  - `go test ./internal/store/ -run 'TestSlugify|TestServiceSlug|TestProjectVars'` → ok
  - `go test ./internal/api/ -run TestRenameService` → ok

## What was checked (clean)

- **Ownership.**
  - `PATCH /services/{id}` is registered with `s.private` and goes through `ownedService` (`GetServiceForOwner`). Foreign, deleted, missing and malformed ids all answer 404 `service_not_found` (tested), and no token answers 401.
  - The body is validated before ownership is checked. That 400 does not depend on the id, so it is not an existence oracle.
  - `RenameService` has `WHERE "id" = $1 AND "deletedAt" IS NULL`. Ownership cannot change between the check and the update, and a concurrent delete answers 404.
  - `ListProjectVarsForOwner` joins on `ownerUserId`. A foreign or missing project gives `ErrNotFound`.
- **Mass assignment.**
  - The body is decoded into `map[string]json.RawMessage` and must have exactly one key, `name`. `Name`, extra keys, `null`, a non-string value, `[]` and trailing data are all 400 (tested).
  - A duplicate `name` key keeps the last value, which is harmless.
  - The body is limited by `maxBodyBytes` (413).
- **Name and slug injection.**
  - The name goes through `cleanName`/`validProjectName`: 2 to 100 runes, valid UTF-8, no `unicode.IsControl` characters, so no CR, LF or NUL.
  - The slug charset is `[a-z0-9-]`, at most 40 characters, with no leading or trailing dash. The backfill suffix `-N` always ends in a digit, and `rtrim(left(base, …))` can never empty a non-empty base. That makes every slug a valid DNS label (63 limit), safe as `<slug>.internal`.
  - Lowercasing is ASCII-only in both Go (`Slugify`) and SQL (`translate`, not `lower()`), so neither locale nor Unicode case folding (U+212A) changes a slug.
  - All SQL uses bound parameters.
  - The name feeds no command, nginx file or container name today (grep: no `svc.Name`/`job.Name` in workflows/worker). The future `INFRAPILOT_SERVICE_NAME` (P2-2) is safe in the env file: `validateEnv` refuses CR/LF in values.
  - The UI renders the name and domain as React text (no `dangerouslySetInnerHTML`).
- **Collisions with infra names.**
  - `<slug>.internal` contains a dot. The existing aliases `svc-<id>`, the container names `cp-<deploymentId>`/`cp-pre-*`/`cp-probe-*` and `cp_nginx` contain none, so the proposed alias cannot shadow them. This holds only as long as P2-3 never adds the bare slug as an alias (see SEC-2).
  - nginx routes use `cp-<deploymentId>`, not slugs.
- **Uniqueness.**
  - The partial unique index `(projectId, slug) WHERE "deletedAt" IS NULL` enforces uniqueness against concurrent creates and renames. `ErrNameTaken` is mapped only for the named constraint (`isUniqueViolationOf`), so other unique violations are not masked as 409.
  - Uniqueness is per project, and another project's slug never clashes (tested).
- **ProjectVariable encryption.**
  - `ProjectVarMap` returns stored ciphertext only, for the worker to decrypt.
  - `ListProjectVarsForOwner` never selects `value`; it returns `MaskedValue`.
  - No value reaches a log or error: the store errors carry no values, and `ErrNotFound` is returned on an FK violation.
  - The test uses a sentinel through `secrets.Box`, and the stored value has the `enc:v1:` prefix.
  - There is no API route yet, so nothing is exposed.
- **Migration on existing data (dev DB at goose 5).**
  - `Service.name` is `NOT NULL` since baseline, so the backfill can never produce a NULL slug, and `SET NOT NULL` cannot fail.
  - The suffix loop always terminates with a free slug.
  - The migration runs in goose's transaction (all or nothing).
  - Up, down to 5, then up again is pinned by `TestMigration00006RailwayData`, including soft-deleted rows, unicode and 45-char names.
  - The backfill is O(n²) per project (EXISTS without an index during the loop), which is fine at dev/prod sizes.
- **Down migration.** It drops the index, `Service.slug` and `ProjectVariable` with no copy. That deletes every shared variable (ciphertext only, so nothing is exposed). This is documented in the file and acceptable for a down migration.

## Findings

```
[SEC-1] severity: low
where: control-plane-go/internal/store/services.go:63 (Slugify), migrations/00006_railway_data.sql:30-55 (backfill)
problem: The slug "shared" is allowed, but P2-6's reference grammar uses
  ${{shared.VAR}} for project variables next to ${{<slug>.VAR}} for services
  (plan Task 6). A service named "Shared" (or "shared!", "SHARED") gets slug
  "shared", so ${{shared.DATABASE_URL}} becomes ambiguous. Depending on the
  resolver's order, a service's variable silently replaces a shared one, or
  the reverse. Impact stays inside one owner's project (no cross-tenant), but
  it is a confusing-resolution bug in a secret path. Fixing it is cheapest
  now: 00006 is not yet applied to the dev DB, and later every existing
  "shared" slug would need a re-backfill.
evidence: Slugify("Shared") == "shared"; plan line 742: "Syntax:
  `${{<slug>.<VAR>}}` and `${{shared.<VAR>}}`".
fix: Reserve "shared" now. Either Slugify maps it to "shared-svc"/"shared-2"
  and the backfill skips it the same way, or create/rename answers 409
  name_taken (or 400 reserved_name) for it and the backfill gives "shared-2".
  Add a test for both. If you prefer, keep a reserved list in one place (store)
  for later names too.
```

```
[SEC-2] severity: low (carry-forward to P2-3)
where: control-plane-go/internal/store/services.go:105 (RenameService); future P2-3 alias wiring
problem: Unique slugs in the DB do not make unique aliases on the project
  network.
  - After a rename, the running container keeps the old <slug>.internal alias
    until its next deploy (by design, the UI says so).
  - A soft-deleted service keeps its alias until its teardown removes the
    container, and the slug is freed at soft-delete time.
  Scenario: managed DB "db" is renamed to "old-db" and not redeployed. A new
  service "db" is created and deployed. Both containers now answer
  db.internal, and Docker DNS round-robins between them. Apps with
  DATABASE_URL=${{db.DATABASE_URL}} (P2-5/P2-6) send the new DB's password to
  the old container about half the time. The same happens during a teardown's
  window after "delete db, create db". Same owner, so no cross-tenant leak,
  but credentials and traffic go to the wrong container.
fix (P2-3):
  - Before RunContainer attaches <slug>.internal, find any other container on
    the project network that holds that alias, and drop it with
    `docker network disconnect` + `connect` (keeping svc-<id>), or fail the
    deploy with a clear message.
  - Alternatively, on rename, re-alias the running containers in an activity.
  - Never add the bare slug as an alias, only `<slug>.internal`: the dot is
    what keeps it from shadowing svc-<id>, cp-<id> and cp_nginx.
  - Add the rename and delete-then-recreate cases to the P2-3 integration test.
```

```
[SEC-3] severity: low (carry-forward to P2-6)
where: control-plane-go/internal/store/projectvars.go:24 (SetProjectVar)
problem: The store takes any string as the value and trusts the caller to
  encrypt it. The calls are also not owner-scoped (projectID only), like
  EnvVar. No route exists yet, so nothing is exploitable today. A future
  route that forgets secrets.Box would store plain text silently, and
  `migrate encrypt-env` explicitly never scans this table, so nothing would
  ever catch it.
fix:
  - Make SetProjectVar refuse a value without the `enc:v1:` prefix (an error,
    never echoing the value), as defense in depth.
  - The P2-6 routes (engineer open question 1) must:
    - use ownsProject (404)
    - check ValidEnvKey, the INFRAPILOT_ prefix (P2-2) and the 32 KiB value cap
    - mask values
    - reveal only with ?reveal=true, writing the audit line with no keys or
      values, as getServiceEnv does
  - Add a sentinel-never-in-response/log test.
```

```
[SEC-4] severity: info
where: control-plane-go/internal/api/projects.go:32 (validProjectName, reused by rename)
problem: unicode.IsControl does not cover format characters (Cf: U+202E RTL
  override, U+200B zero-width), so a name can be shown misleadingly in the UI
  (for example "cache" vs "cache\u200b"). The slug is unaffected (ASCII-only;
  both slug to "cache", so the second one is 409), so this is display-only and
  limited to the owner's own project. The rule predates this commit (project
  names).
fix: none required. Optionally refuse unicode.Is(unicode.Cf, r) in
  validProjectName (backlog).
```

## Notes (no finding)

- Rollout: after 00006, a pre-P2-1 API binary's `INSERT INTO "Service"` fails on `slug NOT NULL`. The prod compose runs `migrate` and then the new API, so prod is fine. On the dev stack, restart the API right after `migrate up`.
- Open question 2 (renaming a Node-era twin back to its own name gives 409): no security impact.
- Open question 3: 40 characters is well within a DNS label. Agreed.
- Open question 4: no security impact.
- Deviation 4 (`DeleteProjectVar` returns `ErrNotFound` for a missing key): fine for security. The future route must answer 404 only after ownsProject, so a foreign project and a missing key look the same.

RESULT: FINDINGS (3 low, 1 info)

Verdict: **GO WITH NOTES**. SEC-1 is best fixed before 00006 reaches the dev DB. SEC-2 is carried to P2-3 and SEC-3 to P2-6. SEC-4 is optional backlog.

## Re-review (fix round 1)

Range: `git diff a55fc50 04c8986` (pre-squash ids; squashed into `17ff5ee`). Scope per the CTO's 2026-12-31 P2-1 rulings: SEC-1 (reserved slug `shared`) only, plus the new `RenameService` transaction, the `AutoName` loop and the `name_reserved` response.

Tools (from `control-plane-go/`):
- `gosec -quiet ./internal/store/... ./internal/api/...`: no issues, exit 0.
- `gitleaks detect --log-opts="a55fc50..04c8986"`: 1 commit scanned, no leaks found. (Pre-squash commit ids; squashed into `17ff5ee`.)
- govulncheck / npm audit: not rerun; `go.mod` and `cp-ui/package.json` are unchanged in the range.
- Tests (throwaway testcontainers DB, never the dev DB): `TestSlugify`, `TestSlugCandidate`, `TestCreateServiceAutoName`, `TestCreateServiceAutoNameConcurrent`, `TestRenameServiceKeepsCandidateSlug` (store), the `Rename` API tests and `TestMigration00006RailwayData`: all PASS.

### SEC-1: can a live service end up holding slug `shared`?
Every write of `"slug"` in non-test code is in `internal/store/services.go` (`insertService`, `RenameService`); no other package or SQL statement writes it, and no production code clears `"deletedAt"` (the only `SET "deletedAt" = NULL` is in `migrate_integration_test.go`), so there is no restore path.
- Typed create: `CreateService` refuses with `ErrNameReserved` when `Slugify(name) == "shared"` before the insert. Every spelling goes through `Slugify` (`SHARED`, `_shared_`, `shared-`, `shared` + U+200B → `shared`), so the check covers them all. A homoglyph such as Cyrillic `ѕhared` slugifies to `hared`, which is a different slug and so cannot be confused with the namespace.
- Defaulted create: the loop skips any candidate that is held or reserved. For `n >= 2` a candidate always ends in `-<n>`, so it can never be `shared`. Only `n = 1` can be `shared`, and it is skipped (a `shared.git` repo becomes `shared-2`, as the test shows).
- Concurrent defaulted creates: every attempt picks the candidate again with the reserved check, so a retry cannot land on `shared`.
- Rename: the slug is kept only when `isCandidateOf(stored, base)`. That can keep `shared` only if the stored slug is already `shared`, and the `FOR UPDATE` select reads live rows only, which never hold it. Otherwise a reserved base is refused before the update.
- 00006 backfill: `WHILE cand = 'shared' OR EXISTS (...)` stops a live row from claiming `shared`; `-n` candidates cannot equal it. Soft-deleted rows keep their base slug (`s16` → `shared`). This is acceptable: there is no restore path, the partial unique index ignores those rows, and the P2-6 resolver reads `${{shared.VAR}}` as a project variable whatever the rows hold (plan line 743).
Conclusion: none of these paths gives a live service the slug `shared`. **SEC-1 closed.**

### RenameService transaction
- The handler runs `ownedService` (404 for a foreign or missing id) before the store call, and the store works by id only. The id's project cannot change, so the gap between the check and the update is not a TOCTOU across projects. A delete in that gap returns `ErrNotFound`, which becomes 404 `service_not_found`.
- `SELECT … FOR UPDATE` then `UPDATE` inside one `InTx`; a unique violation (concurrent rename/create onto the same slug) aborts the tx and maps to 409. Each tx inserts at most one index entry, so two renames cannot wait on each other (no deadlock cycle, no 40P01 → 500 in practice).
- 409 `name_taken` is decided by the index `(projectId, slug) WHERE deletedAt IS NULL`, so it only ever reflects the caller's own project. No other project's existence leaks.

### AutoName loop
- Bounded: 5 attempts. Inside one attempt the `k` scan stops after at most `len(held)+2` steps, because `held` is a finite snapshot. When the attempts run out the result is `ErrNameTaken` → 409, never a 500 (the concurrent test covers this).
- `liveSlugs` is scoped to the project by a bound parameter, and `ownsProject` runs before `CreateService`, so the names it adds (`redis-2`) reveal only the caller's own services.
- A suffixed name (`<= 40` chars, `[a-z0-9-]`, at least `svc`) stays within `cleanName`'s length limits.

### name_reserved response
`writeNameReserved` returns a fixed body `{error:"name_reserved", message:"This name is reserved."}`. The submitted name is never echoed, and the status is 400. The UI mirrors the rule (`RESERVED_SLUGS` in `cp-ui/src/lib/serviceName.ts`, `CODE_MESSAGES.name_reserved`). That mirror is for display only: the server is the authority.

### Findings
None new. (SEC-R1: none.) SEC-2 (→ P2-3), SEC-3 (→ P2-6) and SEC-4 (→ backlog) stay carried as ruled.

RESULT: CLEAN

Verdict: **GO**. SEC-1 is fixed in every path.
