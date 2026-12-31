# Plan 4 Part 2 Task 1 (P2-1): shared variables and unique service slugs (migration 00006)

Engineer record. Commit: see the report (`feat(go): Plan 4 P2-1, shared project variables and unique service slugs (migration 00006)`).

## What changed

- `migrations/00006_railway_data.sql` (goose transaction):
  - `ProjectVariable` (`id`, `projectId` FK → `Project` ON DELETE CASCADE, `key`, `value`, `createdAt` default now, unique index `ProjectVariable_projectId_key_key`). No `updatedAt` (the plan lists none).
  - `Service."slug"`: added, backfilled by a PL/pgSQL loop, then `NOT NULL` and the partial unique index `Service_projectId_slug_key (projectId, slug) WHERE "deletedAt" IS NULL`.
  - Down drops the index, the column and the table (no copy).
- `internal/store`:
  - `Slugify(name)` (`services.go`), the same base slug as the backfill.
  - `Service.Slug` (`json:"slug"`), in `serviceCols`.
  - `CreateService` stores the slug. `ErrNameTaken` is returned on a violation of `Service_projectId_slug_key` (matched by constraint name).
  - `RenameService(id, name)`: one `UPDATE … SET name, slug … RETURNING`. It returns `ErrNameTaken` or `ErrNotFound`.
  - `projectvars.go`: `SetProjectVar` (upsert; FK violation → `ErrNotFound`), `DeleteProjectVar` (`ErrNotFound` when absent), `ProjectVarMap` (key → stored ciphertext) and `ListProjectVarsForOwner` (by key, values `MaskedValue`; a missing or foreign project → `ErrNotFound`, an owned project without variables → `[]`).
  - `store.MaskedValue` (the API's `maskedValue` now aliases it).
  - `isUniqueViolationOf`.
- `internal/api`:
  - `PATCH /services/{id}` (`renameService`): body `{name}` only, decoded as a map. Any other key, a missing, null or non-string name, trailing data, or a name that fails `cleanName` → 400 `invalid_request`. The check order is body, then name, then `ownedService` (404 `service_not_found`), then `RenameService`; 409 `name_taken`; a race with a delete → 404.
  - `createService` answers 409 `name_taken`.
  - The route is registered with `s.private`.
- `cp-ui`:
  - `lib/serviceName.ts`: `slugify`, a preview mirror of `store.Slugify`. Also `privateDomain`, `nameProblem` and `renameNote`.
  - `api.renameService`.
  - `name_taken` text in `lib/errors.ts`.
  - `ServiceJSON.slug?`.
  - The Settings tab has a new "Service" section with Name and its own Rename button, on managed databases too. Its help text reads "Renaming changes the private domain from `a.internal` to `b.internal`. The new domain takes effect on the next deploy." (or "The private domain `a.internal` follows the name: after a rename, it changes on the next deploy."). The success message is "Renamed. The private domain changes on the next deploy."
  - `onRenamed` goes from the panel to the canvas page, which updates the node and panel name. The Networking "Private domain: Coming soon." row is left for P2-3.
- `.claude/CLAUDE.md`:
  - API Endpoints: the `PATCH /services/:id` entry, and 409 `name_taken` on `POST /services`.
  - A new section "Service slugs and shared variables".

## Backfill rule (pinned by `TestMigration00006RailwayData`)

The base slug is computed like this:
1. `translate` A-Z to a-z. `lower()` is not used, so the database locale cannot change the result, and Go lowercases ASCII only, so U+212A KELVIN SIGN does not become `k`.
2. `[^a-z0-9]+` → `-`.
3. Trim dashes, cut to 40, trim dashes again.
4. An empty result becomes `svc`.

Live services claim slugs per project in `createdAt, id` order. A later duplicate gets the first free `-N`, with the base cut so that the result stays within 40 characters (`x`×45 twice → `x`×40, `x`×38`-2`). A natural `web-2` created after a duplicate `web` that already took `web-2` becomes `web-2-2`. Soft-deleted rows get their base slug and never take part. `store.Slugify` gives the identical base slug (`TestSlugify`, same inputs). The UI `slugify` is checked against the same table in `check:logic`.

## Deviations

1. `internal/api/projects_test.go` `TestProjectAndServiceNamesAreTrimmed` created six services in one project, and several cases trim to the same name ("Shop"). These now clash by design (409). Each service is now created in the project that the same case just created. The trimming assertions are unchanged.
2. `internal/store/services_test.go` `TestEnumValuesAfterMigrate`: the raw `INSERT` now supplies a slug (the id), because the column is NOT NULL.
3. `ListCanvasServices` now orders by `createdAt, id` (it was `createdAt` only). `TestAutoLayout` failed reproducibly after the migration: its two services share a `createdAt` millisecond, and the new index changed the order the tie came back in. The cuid tie-break restores creation order. This is not a behaviour change for distinct timestamps.
4. `DeleteProjectVar` returns `ErrNotFound` for a missing key. `DeleteEnvVar` returns nil in that case. I chose the stricter answer for the future API (a 404). Reviewers may prefer parity.
5. The Settings tab now also calls `getService` for managed databases, to get the slug for the Name help text. The managed view does not wait for it.

## Tests run

- `go test ./internal/db/ -run TestMigration00006`: failed first ("column "slug" does not exist"), then `ok`.
- `go vet ./internal/store/`: failed first (`SetProjectVar undefined`), then `go test ./internal/store/` → `ok infrapilot/internal/store 4.350s`.
- `go test ./internal/api/ -run TestRenameService`: failed first, then `ok infrapilot/internal/api 2.150s`.
- `go build ./... && go vet ./...` → OK.
- `go test -race $(go list ./... | grep -v '/internal/runtime$')`: every package ok except two `internal/api` tests (deviations 1 and 3). After the fixes, `go test -race ./internal/api/ -count=1` → `ok infrapilot/internal/api 75.164s`, and `go test -race ./internal/store/ ./internal/db/ ./internal/testutil/ -count=1` → ok. `internal/runtime` was not run (backlog OBS-1; untouched).
- `golangci-lint run` → `0 issues.`
- `gosec -quiet -exclude=G204 ./...` → no findings, exit 0.
- cp-ui:
  - `npm run lint` → 0 errors (4 existing `exhaustive-deps` warnings, none in the changed lines).
  - `npm run build` → `✓ built`.
  - `npm run check:logic` → `ok: 99 checks passed`.

## Open questions

1. **Project-variable routes.** The task lists only store calls. No API route reads or writes `ProjectVariable` yet, and the worker does not use it. P2-6 ("a shared-variables screen at the project level", `${{shared.VAR}}`) needs owner-checked routes. Suggested shapes: `GET/POST /projects/:id/variables` and `DELETE /projects/:id/variables/:key`, with the same key/value checks as service env, values encrypted and masked, and `?reveal=true` audited. None were invented here.
2. **Rename and Node-era clashes.** Existing duplicate names in a project were backfilled to `-2`, `-3`, … but keep their display names. Renaming such a service to its own current name gives `Slugify(name)` = the base slug, which the older twin holds, so it answers 409. This is consistent ("a clash returns 409"), but Product may want the UI to explain it.
3. **Slug length.** Slugs are at most 40 characters including any backfill suffix. P2-3 validates `<slug>.internal` as DNS labels, and 40 is well within that.
4. **Name rule.** The rename uses `cleanName` (2-100 runes). Create's default names (`redis`, a repo segment) already satisfy it. An explicit one-character name is refused on both create and rename, as before.
