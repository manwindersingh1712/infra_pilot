# Plan 4 P2-1 Verifier record (commit a55fc50 (squashed into 17ff5ee))

Verifier, 2026-12-31. Branch go-migration, HEAD a55fc50 (squashed into 17ff5ee), tree clean apart from the known untracked files (plus `docs/superpowers/review/plan4/p2-task-1.md`, untracked). No code edited, nothing committed. Live dev DB untouched (goose version still 5 at the end: `SELECT max(version_id) FROM goose_db_version` → `5`).

```
RESULT: PASS (with one carried item not walked; see "Browser walk")
```

## Suite

| Check | Command (in `control-plane-go/` unless noted) | Last output | Result |
|---|---|---|---|
| Build + vet | `go build ./... && go vet ./...` | `BUILD_VET_OK` | PASS |
| Tests | `go test -race ./...` | `ok infrapilot/internal/workflows 39.436s` … `EXIT=0` (no FAIL lines; 14 packages served from the test cache) | PASS |
| P2-1 tests, uncached | `go test -race -count=1 -v -run 'TestMigration00006RailwayData\|TestProjectVarsEncryptedRoundTrip\|TestSlugify\|TestServiceSlugCreateAndRename\|TestRenameService\|TestEnumValuesAfterMigrate' ./internal/db/ ./internal/store/ ./internal/api/` | `--- PASS: TestMigration00006RailwayData (0.38s)`, `--- PASS: TestProjectVarsEncryptedRoundTrip`, `--- PASS: TestEnumValuesAfterMigrate`, `--- PASS: TestSlugify`, `--- PASS: TestServiceSlugCreateAndRename`, `--- PASS: TestRenameService (0.08s)`; `ok` ×3 | PASS |
| Lint | `golangci-lint run` | `0 issues.` exit 0 | PASS |
| gosec | `gosec -quiet -exclude=G204 ./...` | no output, exit 0 | PASS |
| govulncheck | `perl -e 'alarm 180; exec @ARGV or exit 127' "$(go env GOPATH)/bin/govulncheck" ./...` | `No vulnerabilities found.` exit 0 | PASS |
| UI lint | `cd cp-ui && npm run lint` | `✖ 4 problems (0 errors, 4 warnings)` (the existing react-hooks/exhaustive-deps warnings), exit 0 | PASS |
| UI build | `npm run build` | `✓ built in 4.23s` (chunk-size notice only), exit 0 | PASS |
| UI logic | `npm run check:logic` | `ok: 99 checks passed`, exit 0 | PASS |

## Acceptance points: is there a test that proves each one?

| Point | Test | What it asserts | Result |
|---|---|---|---|
| Backfill with duplicates | `TestMigration00006RailwayData` | 13 seeded rows at goose 5: `web`/`web`/`web!!` → `web`, `web-2`, `web-3` in createdAt order; `web-2` whose natural slug went to an older row → `web-2-2`; 45 × `x` twice → 40 × `x`, then 38 × `x` + `-2` (stays ≤ 40); another project keeps `web` | PASS |
| Backfill with unicode names | same test + `TestSlugify` (same inputs, Go/SQL parity) | `Café Ünïcode` → `caf-n-code`, `日本語` → `svc`, `---` → `svc-2`, Kelvin sign U+212A not lowercased (`KELVIN K` → `kelvin`) | PASS |
| Unique index ignores soft-deleted | migration test, `TestServiceSlugCreateAndRename`, `TestRenameService` | a deleted `web` row keeps its base slug and does not count; a second live `web` is refused; a deleted duplicate is accepted; after soft-deleting the holder a live `web` is accepted; store and API rename onto a deleted service's slug succeed | PASS |
| `slug` NOT NULL | migration test | `is_nullable = NO`; insert without slug refused | PASS |
| Encrypted round trip | `TestProjectVarsEncryptedRoundTrip` | `secrets.Box` ciphertext stored as given (`enc:v1:` prefix), decrypts to the sentinel; second Set replaces; owner listing masked (`store.MaskedValue`), intruder/missing project `ErrNotFound`; delete, second delete `ErrNotFound`; per project; Set on a missing project `ErrNotFound` | PASS |
| Rename → new slug | `TestServiceSlugCreateAndRename`, `TestRenameService` | `"  API Server  "` → name `API Server`, slug `api-server`, stored; answer is the full service (has `settings`); rename to its own slug is 200 | PASS |
| Clash → 409 `name_taken` | `TestRenameService` | `cache!` vs live `Cache` → 409 `{"error":"name_taken"}`, row unchanged | PASS |
| Intruder → 404 | `TestRenameService` | foreign, deleted, missing, `%00` ids → 404 `service_not_found`; the foreign row unchanged; no token → 401 | PASS |
| Create clash → 409 | `TestRenameService`, `TestServiceSlugCreateAndRename` | `POST /services` with `database: mongodb, name: API-Server` and with repo `.../api-server.git` → 409 `name_taken`; store `ErrNameTaken`; same slug in another project allowed | PASS |
| Body is `{name}` only (CTO-5) | `TestRenameService` | `{}`, null, number, too short, blank, NUL, 101 chars, extra key, array, trailing JSON → 400 `invalid_request`, row unchanged | PASS |
| ProjectVariable schema | migration test | UNIQUE(projectId,key), `createdAt` default, cascade on project delete | PASS |
| Down/up round trip | migration test | schema after down equals 00005's (`describeAll`), schema after re-up equals the first up, slugs identical | PASS |

Code read: `renameService` validates the body before the ownership check, so an intruder with a malformed body gets 400, not 404. That does not reveal whether the service exists. Not a finding.

## Migration round trip on dev-DB-shaped data (throwaway Postgres)

The live dev DB was read only, for its shape: `SELECT "projectId","serviceType",("deletedAt" IS NOT NULL),count(*)… GROUP BY` and the service names. It has goose 5, 6 projects, 14 live services (`app`, `docker`, `redis`, `mongodb`), no soft-deleted rows and no `nodejs`/`nextjs`/`react` rows. The names are `redis` (6×, one per project), `portfolio` (3×, in different projects), `mongo`, `mongodb`, `port`, `manwinder`, `verify-redis`, `cutover-broken-repo`.

I wrote a throwaway Go program in `/tmp/verify-p2-1` that uses goose v3.28.0 with pgx and `os.DirFS(control-plane-go/migrations)`. It ran against a throwaway `postgres:16` container (`verify-p21-pg`, label `cp.verify=p2-1`, `127.0.0.1:55432`). The steps: UpTo 5, then seed the same 14 services across 6 projects plus extra shapes (`Redis` nodejs and a live dup in P1, a soft-deleted `redis` react, `Portfolio!` nextjs, `Ünïcødé ✓`, `ünïcødé`, `🚀`), each with an EnvVar and a Deployment. Then UpTo 6, insert a ProjectVariable, DownTo 5, UpTo 6.

```
P1 a1 "redis" -> redis del=false
P1 g1 "Redis" -> redis-2 del=false
P1 g2 "redis" -> redis del=true
P2 g3 "Portfolio!" -> portfolio-2 del=false
P6 g4 "Ünïcødé ✓" -> n-c-d del=false
P6 g5 "ünïcødé" -> n-c-d-2 del=false
P6 g6 "🚀" -> svc del=false
(every dev-shaped row -> its own name as slug)
live duplicate slugs: 0
after down: slug cols=0 ProjectVariable=false services=20 envvars=20 deployments=20
re-up identical slugs: true
final version 6
EXIT=0
```
PASS. The container and `/tmp/verify-p2-1` were removed afterwards (`docker ps -a --filter label=cp.verify` is empty).

## Browser walk (Part 1 carried condition and the Settings Name field): NOT WALKED

- The dev API (`:8080`) and the UI dev server (`:5173`) were not running (`lsof` shows no listener; `curl` exit 7). Starting the dev API would mean starting the pre-P2-1 binary from `~/cp-logs/bin` on the dev stack, which the brief rules out ("do NOT restart the dev API/worker"), so I started neither.
- The legacy JS banner walk needs a `nodejs`/`nextjs`/`react` row. The dev DB has none: its only legacy service is `docker`, which still deploys by design. Making one would mean writing to the dev DB, which is not read-only.
- The rename walk needs the P2-1 API and migration 00006 on the dev DB. The user has not approved that, and the pre-P2-1 API has no `PATCH /services/{id}`.

**Carry forward** to the next Verifier walk that runs with the dev stack migrated to 00006 (user approval needed): the builder_removed banner and the missing Deploy button on a legacy JS service (needs such a row, e.g. on a throwaway stack), and the Settings Name field: rename, the 409 `name_taken` message, and the private-domain note.

## Regression

Full `go test -race ./...`, lint, gosec, govulncheck and the UI lint/build/check:logic all pass (above). `TestEnumValuesAfterMigrate` was updated for the new NOT NULL slug and passes.

## Failures

None.

## Verdict

PASS for a55fc50 (squashed into 17ff5ee) (suite, every acceptance point backed by a test that asserts it, migration up/down/up on dev-shaped data). The Part 1 browser condition and the rename walk were not walked, for the reasons above, and carry forward.
