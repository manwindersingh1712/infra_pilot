# Plan 4 P2-1 Staff review (commit a55fc50 (squashed into 17ff5ee))

Reviewer: Staff. Scope: `git show a55fc50` (migration 00006, store slug/rename/project variables, `PATCH /services/{id}`, `ListCanvasServices` order, tests, cp-ui Name field and `lib/serviceName.ts`, CLAUDE.md), the task text "Task 1 (P2-1)" and the Self-review notes, and the Engineer record `p2-task-1.md`.

## What I ran

- `go build ./... && go vet ./... && golangci-lint run` (control-plane-go): OK, `0 issues.`
- `go test -count=1 ./internal/db/ -run 'TestMigration0000[56]'`: ok.
- `go test -count=1 ./internal/store/ ./internal/api/ -run 'TestSlugify|TestServiceSlug|TestProjectVars|TestRenameService|TestProjectAndServiceNames|TestAutoLayout|TestEnumValues'`: ok.
- cp-ui `npm run check:logic`: `ok: 99 checks passed`.
- A temporary probe test in `internal/store` (deleted after the run; the tree is clean):
  - Parity: the migration's SQL base-slug expression and `store.Slugify` agreed on 3,020 inputs, 20 hand-picked and 3,000 random strings of up to 70 runes. The hand-picked inputs covered NBSP, tab/newline, combining marks, `ǅ`, `İ`, fullwidth letters, Arabic-Indic digits, the Kelvin sign, emoji, `ß`, `ﬁ`, runs of 40+ characters and leading dashes. The database's collation was `en_US.utf8`, the postgres:16 default and the prod one, so the `[^a-z0-9]` ranges are code-point ranges there and `translate` is not affected by the locale.
  - Race: 8 concurrent `CreateService("Race")` calls and 8 concurrent `RenameService(seeded, "race!")` calls on one project. Every call ended in success or `ErrNameTaken` (8 and 8). None returned another error, so none would be a 500.
- I compared the TS `slugify` with the Go code by reading it. Both iterate code points, take only ASCII `[A-Za-z0-9]`, and apply the same trim, the same cut at 40 and the same `svc` fallback. The check:logic table matches `TestSlugify` and adds an emoji case. They agree.

## Correctness checks that passed

- Backfill. It walks rows per project in `createdAt, id` order. Unprocessed rows still have a NULL slug, so only earlier claims count. Soft-deleted rows get their base slug and are excluded from the `EXISTS`. The suffix base is cut to `40 - len("-n")` and right-trimmed of `-`, and it can never be empty, because the base never starts with `-`. Names that are empty or have no ASCII alphanumerics become `svc`. The NOT NULL constraint and the partial unique index are created after the loop, all in goose's single transaction. Down drops everything, and the test proves the schema is the same after down and up again.
- Unique violations are matched by index name (`Service_projectId_slug_key`; for a unique index Postgres reports it as `ConstraintName`). Both create and rename map them to `ErrNameTaken` and then to 409. Rename is a single `UPDATE … RETURNING`, so it is atomic. A rename to the service's own slug does not conflict with itself.
- `PATCH /services/{id}`: strict body (`{name}` only, the trailing-data check included), `cleanName`, ownership 404, then 404 on a race with a delete. This matches CTO-5 and the existing API style (`invalid_request` is what project and service create answer for a bad name).
- Project variables: the upsert keeps `createdAt`. A foreign-key violation maps to `ErrNotFound`. The owner listing masks values and tells a project with no variables (`[]`) apart from a missing or foreign project (`ErrNotFound`).
- The `ListCanvasServices` tie-break (deviation 3) is correct and harmless. Deviations 1, 2 and 5 are justified.

## Findings

[STAFF-1] severity: medium
where: control-plane-go/scripts/smoke-worker.sh:196
problem: The smoke script seeds a `Service` row without `slug`. After 00006 the column is NOT NULL with no default, so `scripts/smoke-worker.sh` (listed in CLAUDE.md "Tests and lint") now fails at "seeding a managed redis service". `psql` has `ON_ERROR_STOP=1`, so the whole transaction is rejected.
evidence: `INSERT INTO "Service" (id, "projectId", name, "serviceType") VALUES ('$SERVICE_ID', '$PROJECT_ID', 'smoke-redis', 'redis');`. `TestMigration00006RailwayData` asserts that exactly this kind of insert (`'noslug'`) is refused. I found no other non-test raw `Service` inserts (I grepped `cmd/`, `scripts/`, `internal/`).
fix: Add `"slug"` with the value `'smoke-redis'` to that insert. Run the script once (it uses a throwaway compose project) or at least `bash -n` it.

[STAFF-2] severity: medium
where: control-plane-go/internal/api/services.go:149-163 (default name) with store/services.go CreateService
problem: Default names now clash. A create without `name` uses `defaultServiceName` (`redis`, `mongodb`, or the repo segment). Before this commit a second Redis created from the New menu without a typed name worked. Now it answers 409 `name_taken`, and so does deploying the same repo twice in one project (for example a web and a worker service from one monorepo). The user never typed a name, yet the message says "Choose another name". Railway suffixes default names, and the backfill already uses the `-2`, `-3` rule.
evidence: NewServiceMenu.tsx:206 sends `name` only when the user typed one. `rename_test.go` itself shows `POST /services {repoUrl: …/api-server.git}` → 409.
fix: Use the first free `-2`, `-3`, … only when the name was defaulted (`body.Name == nil`), and keep 409 for explicit names. Do it in the store, in one statement or retried on `ErrNameTaken` (a bounded loop, for example 20 tries), so the race stays a 409 and never a 500. Cut the base the same way the backfill does. Add a test: two `{database:"redis"}` creates → names/slugs `redis` and `redis-2`. If Product prefers 409, the create dialog needs its own sentence for a defaulted name, telling the user to enter a name because one already exists.

[STAFF-3] severity: medium (fit for P2-6)
where: control-plane-go/internal/store/services.go Slugify / CreateService / RenameService; migration 00006 backfill
problem: The P2-6 reference syntax is `${{<slug>.VAR}}` and `${{shared.VAR}}`. A service named "Shared" gets slug `shared`, which makes `${{shared.X}}` ambiguous. Today nothing stops that slug. If it waits until P2-6, rows may already hold it.
fix: Reserve `shared` now, in `CreateService` and `RenameService`. A reserved slug answers `ErrNameTaken`, or a distinct `name_reserved` with its own UI sentence if Product prefers. This needs no migration change. Separately, the P2-6 resolver gives `shared.` precedence and its task text states that rule, so a slug `shared` that is already stored (dev only, unlikely) can never shadow shared variables. Add the P2-6 carry-forward to the plan.

[STAFF-4] severity: low
where: control-plane-go/internal/store/services.go:101-112 (RenameService); cp-ui/src/lib/serviceName.ts renameNote
problem: Backfilled duplicates have slug `web-2` while `Slugify(name)` is `web`. On such a service:
- A cosmetic rename ("web" → "Web") recomputes the slug to `web` and answers 409, because the older twin holds `web`. The user cannot fix the capitalisation.
- The Settings help text shows "Renaming changes the private domain from `web-2.internal` to `web.internal`" while the field still holds the unchanged name. In `renameNote`, `next !== currentSlug` is true for the unchanged draft.
The comments in `models.go` and CLAUDE.md ("Slug is Slugify(Name)") are also not true for these rows.
fix:
- Store: when `Slugify(newName) == Slugify(currentName)`, keep the stored slug. Read the name `FOR UPDATE` in one transaction, or compare in SQL. Add a test on a backfilled pair.
- UI: show the "changes from … to …" text only when the trimmed draft differs from the saved name.
- Docs: change the comment to "Slugify(Name) for every service created or renamed after 00006; backfilled duplicates carry a -N suffix".

[STAFF-5] severity: low
where: cp-ui/src/lib/errors.ts name_taken; Slugify's `svc` fallback
problem: Every name without ASCII letters or digits ("日本語", "Кэш", "---") gets the slug `svc`, and so does the default-seeded "svc". The second such service in a project answers 409 with "Names that differ only in capitals, spaces or punctuation count as the same", which does not describe "日本語" and "中文" clashing.
fix: At least extend the sentence, for example: "… only in capitals, spaces, punctuation or non-Latin letters …". Product's call. A different fallback, such as an id-derived `svc-xxxx`, would break the "slug from name" parity with the backfill, so I do not ask for it in this task.

[STAFF-6] severity: low
where: control-plane-go/migrations/00006_railway_data.sql:45-51
problem: Each live row's `WHILE EXISTS` does an unindexed scan of `"Service"` (the slug index is created after the loop). That is O(N²) across the table. It is fine at today's dev and prod sizes (tens of rows), but it is a step that silently gets slow inside the migrate transaction.
fix: Optional. Filter the scan to the project with an index on `"projectId"` if one exists, or keep claimed slugs in a temp table. Otherwise add a comment noting the cost. No change is needed for this release.

## Rulings on the Engineer's open questions

1. **Project-variable routes.** They are out of scope here and belong to P2-6, which owns the shared-variables screen. The suggested shapes are accepted:
   - `GET /projects/:id/variables` (masked; `?reveal=true[&keys=…]` with the same audit line as `getServiceEnv`).
   - `POST /projects/:id/variables` (same key rules as service env: charset, `ReservedEnvKey`, the P2-2 `INFRAPILOT_` prefix refusal, and the 32 KiB value cap; the value is encrypted with `secrets.Box` before `SetProjectVar`).
   - `DELETE /projects/:id/variables/:key`.
   All three check ownership (404). Add them to the P2-6 task text.
2. **Renaming backfilled duplicates.** A 409 on a rename that really clashes is correct. A cosmetic rename that keeps the base slug should not clash; see STAFF-4. Product words the UI explanation.
3. **Slug length 40.** Accepted. 40 plus `.internal` is far under the 63-byte label and 253-byte name limits, and P2-3 validates the label anyway. Slugs may start with a digit, which is valid for DNS and Docker aliases. P2-3's `checkName`-style validation must not refuse that.
4. **`DeleteProjectVar` semantics.** Keep `ErrNotFound` in the store, because it carries more information. The P2-6 DELETE route answers like `DELETE /services/:id/env/:key`, which is idempotent (200 `{deleted:true}` for a missing key), so the two variable APIs behave the same. A missing or foreign project is still 404. (The Engineer's record lists "Name rule" as question 4; that is fine as it stands: `cleanName`, the same rule as create.)

## Verdict

GO WITH NOTES. The core is sound:
- The backfill is correct and in parity with Go and TS (proven on 3,020 inputs).
- A concurrent create or rename gives 409, never 500.
- The rename and the migration are each atomic.
- The API contract fits the existing API.
- The tests are specific.

Before the next task, fix STAFF-1 (the smoke script is broken) and STAFF-2 (a regression for default names). Fix STAFF-3 now, because it is cheap and avoids stored `shared` slugs, or take it as a P2-6 carry-forward with the resolver-precedence rule. STAFF-4 to STAFF-6 are low and can go in the same fix round or the backlog.

RESULT: CHANGES REQUESTED (medium: 3, low: 3)

## Re-review (fix round 1)

Scope: `git diff a55fc50 04c8986` (pre-squash ids; squashed into `17ff5ee`) (fix round 1, pre-squash `04c8986`, now in `17ff5ee`), checked against decisions.md "2026-12-31 Plan 4 P2-1 rulings (CTO)" and the record `p2-task-1-round2.md`.

### What I ran

- `go build ./... && go vet ./... && golangci-lint run` (control-plane-go): OK, `0 issues.` `bash -n scripts/smoke-worker.sh`: OK (I did not rerun the smoke itself; the round record reports `smoke: PASS`).
- `go test -count=1 -race ./internal/store/ -run 'TestSlug|TestServiceSlug|TestCreateServiceAutoName|TestRenameService|TestProjectVars'`, `go test ./internal/api/ -run 'TestRenameService|TestCreateService'`, `go test ./internal/db/ -run 'TestMigration0000[56]'`: all ok. cp-ui `npm run check:logic`: `ok: 99 checks passed`.
- Temporary parity probe on a testcontainers Postgres. I deleted the probe files and their scratch outputs afterwards, and `git status` of control-plane-go is clean.
  - `store.SlugCandidate` against the 00006 SQL expression `rtrim(left(base, 40 - length('-' || n)), '-') || '-' || n`. I used 3,000 bases (from `Slugify` of random and hand-picked names: 45 x's, `x*38-2`, `a*37-bb`, `shared`, `web-02`, non-ASCII), each with n ∈ {2, 3, 9, 10, 11, 99, 100, 1000, 123456}. That is 27,000 pairs, and every pair agreed.
  - Loop parity: in 40 rounds of 30 names each (collision-heavy pool, `shared`/`Shared`/`shared-2`/`web-2`/`web 2` included), I compared sequential `CreateService{AutoName: true}` with the 00006 `DO` loop (the `cand = 'shared' OR EXISTS …` condition, run on a temp table). All 1,200 slugs agreed, 0 mismatches. Every created row satisfied ruling 1's name rule: name = slug for n ≥ 2, otherwise the given name with slug `Slugify(name)`.
  - Go/TS `isCandidateOf` parity through `nextSlug`: 4,000 (stored, draft) cases, generated in Go and checked under node against `cp-ui/src/lib/serviceName.ts`. They covered candidates n = 1..12, random other slugs, leading-zero suffixes (`web-02`) and candidates of unrelated bases up to n = 200. There were 0 mismatches, and 981 of the cases exercised the kept-non-base path.

### Rulings checked

- **SlugCandidate definition (Go / SQL / TS):** all three are the same expression. `TestSlugCandidate` and `check:logic` have the 45-x rows for n = 2 and n = 10, plus the dash-trimmed cut. The probe proves parity.
- **Ruling 1 (defaulted names):** `createService` sets `AutoName = body.Name == nil`. A JSON `null` name also counts as defaulted, which is acceptable. The store then reads the project's live slugs, picks the first candidate that is neither held nor reserved, inserts it, and retries on `ErrNameTaken` with at most 5 attempts. The final result is `ErrNameTaken`, so the API answers 409 and never 500. For n ≥ 2 the stored name equals the slug. A typed name keeps 409. Tests cover redis → redis-2 → redis-3, the repo twice (`api-server-2`, API), a typed duplicate, the 45-character cut, and the concurrent case.
- **Ruling 2 (`shared`):** there is one list, `store.reservedSlugs`, and `RESERVED_SLUGS` mirrors it. A typed create or rename answers 400 `{error:"name_reserved", message:"This name is reserved."}` (API-tested). A defaulted name gives `shared-2` (store and API). The backfill gives `Shared` → `shared-2` and `SHARED!` → `shared-3`, and a soft-deleted `shared` keeps `shared` (`TestMigration00006RailwayData`). The UI pre-check and the `errors.ts` text match the ruling.
- **Ruling 3 (rename):** the rename runs in one transaction. The row is read `FOR UPDATE` (a missing or soft-deleted row gives `ErrNotFound`). The order is as ruled: candidate-keep first, then the reserved check, then slug = base with a 409 on a clash and no suffix. `isCandidateOf` edge cases are correct:
  - a trailing `-` cannot index out of range (Atoi fails first);
  - n = 1 is not a candidate;
  - a leading zero is refused (redundant with the final equality check, which is harmless);
  - a value that overflows `Atoi` is refused;
  - cut bases are matched through the `SlugCandidate` equality.
  `TestRenameServiceKeepsCandidateSlug` covers the cosmetic, reserved, real-rename, clash, `shared-2` → "Shared" and cut-candidate cases. The UI `nextSlug`, `renameNote` and `renamedMessage` follow the same rule (TS parity is proven above).
- **API mapping:** `ErrNameTaken` → 409 `name_taken`, `ErrNameReserved` → 400 `name_reserved` (create and rename), `ErrNotFound` → 404.
- **Ruling 4 / PROD texts:** these are present, as `nameTakenMessage`, the generic `name_taken` text, `svcFallbackNote`, and `nameProblem` used by the New menu. The Settings name check now shows after blur or a Rename attempt. Product owns the wording review.
- **Docs and plan:** `models.go`, CLAUDE.md ("Service slugs", `POST /services`, `PATCH /services/:id`) and the plan text match the rulings: the Task 1 sentence, the Task 3 SEC-2/PROD-5 lines, and the Task 6 resolver sentence and variable routes.
- **STAFF-1:** the smoke insert seeds `slug`.

### New findings

[STAFF-R1-1] severity: low
where: control-plane-go/internal/store/services_test.go `TestCreateServiceAutoNameConcurrent` (the receive loop after the goroutines)
problem: The test cannot fail if the retry loop is removed. It accepts any mix of successes and `ErrNameTaken`, so with `maxAutoNameAttempts = 1` (or if every call failed) it still passes. Ruling 1's bounded retry has no test that fails when it breaks.
scenario: A later refactor drops the retry. Concurrent defaulted creates from two tabs then return 409 again (the PROD-1 regression), and the suite stays green.
fix: Count the successes and assert `len(seen) == n || len(seen) >= 5`. This bound is sound: a caller that fails 5 times lost each attempt to a different committed insert, because it re-reads the live slugs after each loss. One attempt would usually fail that assertion under 8-way contention. Optionally, also assert `len(seen) >= 1`.

[STAFF-R1-2] severity: low
where: control-plane-go/internal/api/rename_test.go `TestRenameService`
problem: Ruling 3 asks for "Tests (store and API)". The API test covers the reserved rename (400). It does not cover the kept-slug path: a backfilled or defaulted twin `x-2` renamed cosmetically answering 200 with the slug kept, or `shared-2` → "Shared" answering 200. The store test covers the logic, and the handler path is the same, so the risk is small.
fix: Add two rows. The `api-server-2` service created by the test can be renamed to "API Server" and then expect 200 with `slug == "api-server-2"`. The `shared-2` service can be renamed to "Shared" and then expect 200 with slug `shared-2`. A store row for a stored slug that only looks like a candidate (`web-1`, `web-02`, then a rename to "web" sets the base) would pin `isCandidateOf`'s n ≥ 2 and leading-zero rules. My probe showed they hold today, but no test guards them.

[STAFF-R1-3] severity: low (docs)
where: control-plane-go/internal/api/services.go:179 ("The store sets the name and recomputes the slug in one statement"); control-plane-go/internal/api/rename_test.go:14-15 ("the slug recomputed in the same statement"); docs/superpowers/review/plan4/p2-task-1-round2.md (STAFF-6 bullet)
problem:
- The rename is now a transaction with `FOR UPDATE`, not one statement, so both comments are stale.
- The round record says the STAFF-6 cost comment was "not added". In fact `00006_railway_data.sql:21-22` has it ("one scan of the project's live slugs per row: fine at today's table sizes, STAFF-6"), so the record contradicts the code.
fix: Change "in one statement" to "in one transaction (row locked)". Correct the round record's STAFF-6 bullet to "added (one line in the migration header)".

### Verdict

GO WITH NOTES. All rulings 1-4 are implemented as written, and the Go/SQL/TS parity is proven by probe, `shared` reservation included. The rename is atomic, and a race on a defaulted create is bounded, ending in a 409 and never a 500. Build, vet, lint, the targeted tests (`-race` on the store) and `check:logic` pass. The three findings are low: one test-strength gap on the retry bound, one missing API test row pair, and stale comments. They can go in the next commit that touches these files, or into the P2-2 Engineer's batch. None blocks the Verifier.

RESULT: APPROVE (low: 3)
