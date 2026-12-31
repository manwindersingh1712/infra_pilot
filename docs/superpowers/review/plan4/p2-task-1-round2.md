# Plan 4 P2-1, fix round 1

Implemented by the orchestrator directly: the account's weekly usage limit stopped new subagents (the CTO agent wrote its rulings to `decisions.md` before it was cut off). Rules followed: "2026-12-31 Plan 4 P2-1 rulings (CTO)", fix-round list.

## Findings addressed

- **STAFF-1:** `scripts/smoke-worker.sh` seeds `"slug"` (`'smoke-redis'`). `bash -n` OK; one real run in its throwaway compose project (result below).
- **PROD-1 / STAFF-2 (ruling 1):** `NewService.AutoName` (set by `createService` when the body has no `name`). `CreateService` reads the project's live slugs, picks the first `SlugCandidate(base, n)` that is neither held nor reserved, and for `n >= 2` stores name = slug (`redis-2`). A unique violation from a concurrent create is retried (at most 5 attempts), then `ErrNameTaken`. Typed names keep 409.
- **SEC-1 / STAFF-3 (ruling 2):** `store.reservedSlugs = {"shared"}`, `SlugReserved`, `ErrNameReserved`. A typed create or rename whose base is reserved answers 400 `{error: "name_reserved", message: "This name is reserved."}`; a defaulted `shared` becomes `shared-2`. The 00006 backfill loop treats `shared` as taken (`WHILE cand = 'shared' OR EXISTS …`), so a live "Shared" gets `shared-2`; soft-deleted rows keep the base slug. UI mirror: `RESERVED_SLUGS`, `reservedProblem`.
- **PROD-3 / STAFF-4 (ruling 3):** `RenameService` runs in one transaction with the row `FOR UPDATE`: a stored slug that is `SlugCandidate(Slugify(name), n)` for some n is kept; else a reserved base is `ErrNameReserved`; else slug = base (409 on a clash, no suffix). `store.SlugCandidate` is the backfill expression; the UI mirrors it (`slugCandidate`, `nextSlug`). `models.go` and CLAUDE.md comments corrected.
- **PROD-2 / STAFF-5 (ruling 4):** typed-name 409 in Settings and the New menu: "Another service in this project already uses the private domain `<slug>.internal`. Choose a name with different letters or numbers."; generic `name_taken` fallback replaced; `name_reserved` text added; "This name has no letters a-z or digits, so the private domain will be `svc.internal`." in the rename note and the New menu name help.
- **PROD-4:** success "Renamed. The private domain stays `x.internal`." or "… becomes `y.internal` on the next deploy; until then the running service keeps `x.internal`."; the idle help no longer says "changes" when the draft equals the saved name.
- **PROD-6:** one wording (`NAME_TOO_SHORT` "Names need at least 2 characters.", `NAME_TOO_LONG` "Names can be at most 100 characters.") used by Settings and the New menu; the Settings name check shows after blur or a Rename attempt.
- **STAFF-6:** cost comment on the backfill loop: added (`00006_railway_data.sql`, "one scan of the project's live slugs per row").
- **Plan text:** ruling 1/2/3 sentence in "Task 1 (P2-1)"; ruling 2 resolver sentence and the shared-variable routes in "Task 6 (P2-6)"; SEC-2, digit-leading labels and the PROD-5 gate check in "Task 3 (P2-3)".
- **Backlog:** SEC-4.

## Tests

- New/changed: `TestSlugify` (Shared → base `shared`), `TestSlugCandidate`, `TestCreateServiceAutoName`, `TestCreateServiceAutoNameConcurrent` (8 concurrent defaulted creates: distinct slugs or `ErrNameTaken`, never another error), `TestRenameServiceKeepsCandidateSlug` (cosmetic, reserved, real rename, clash, `shared-2` → "Shared" kept, cut candidate kept), `TestMigration00006RailwayData` (+ "Shared" → `shared-2`, "SHARED!" → `shared-3`, soft-deleted "shared" → `shared`), `TestRenameService` (API: defaulted repo create → `api-server-2`, typed reserved create and rename → 400 `name_reserved`, defaulted `shared.git` → `shared-2`), `check:logic` (slugCandidate rows incl. 45 x's with n = 2 and 10, nextSlug, reservedProblem, texts).
- `go vet ./...`, `golangci-lint run` → 0 issues; `gosec -quiet -exclude=G204 ./...` → exit 0; cp-ui `npm run lint` (0 errors, the 4 old warnings), `npm run build` OK, `npm run check:logic` → ok.
- `go test -race` over every package except `internal/runtime` (untouched): all ok. `scripts/smoke-worker.sh` (throwaway compose project t26smoke): `smoke: PASS`, nothing left behind.

## Not done (deferred by ruling)

SEC-2 → P2-3; SEC-3 and the shared-variable routes → P2-6; PROD-5 → P2-3 gate; SEC-4 → backlog. Browser walk (Part 1 condition + rename) → next Verifier walk on a stack at 00006. Re-review by Staff/Product/Security is pending until subagents are available again (usage limit resets 2027-01-03).

## Re-review and fix round 2

Re-review of round 1: Security GO (no findings), Staff APPROVE (low: STAFF-R1-1..3), Product APPROVE (low: PROD-R1-1..4). Round 2 (orchestrator) fixed all seven:
- PROD-R1-1: idle help is the PROD-4 sentence "The private domain is `x.internal`. It follows the name: a rename changes it on the next deploy."
- PROD-R1-2: the New menu's too-short message waits for blur or submit (submit still blocked by the check).
- PROD-R1-3: in Settings only the too-short message waits for blur; reserved and too-long show at once.
- PROD-R1-4: a rename before the slug loaded says "Renamed. The private domain is `x.internal` from the next deploy."
- STAFF-R1-1: the concurrent test asserts at least 5 of 8 creates succeed (fails without the retry).
- STAFF-R1-2: API tests for the kept-slug path (`api-server-2` → "API Server", `shared-2` → "Shared"); store rows for a stored `web-1` and `web-02` (not candidates: the rename takes the base and gets 409).
- STAFF-R1-3: "one statement" comments → transaction; the STAFF-6 line of this record corrected.
Tests: store slug tests with -race, API `TestRenameService`, cp-ui `check:logic`/lint/build: all pass.
