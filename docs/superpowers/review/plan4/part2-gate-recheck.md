# Plan 4 Part 2 gate fix round: combined Security + Staff re-check (2027-01-01)

Commit `895d410` ("fix(go): Plan 4 Part 2 gate fixes (GATE-STAFF-1..6, GATE-SEC-1..4)"), base `59ed08d`. Inputs: `part2-gate-staff.md`, `part2-gate-security.md`, Engineer record `part2-gate-fixes.md`. Briefs: `agents/security.md`, `agents/staff.md`. Read-only: no edits to code, no commits or pushes. The dev stack, `cp_registry`, the dev DB and the `.env` files were not touched. A Verifier was walking the dev stack at the same time. The only containers started were testcontainers Postgres, removed by Ryuk.

## Commands (from `control-plane-go/`)

| Check | Result |
|---|---|
| `go build ./...`, `go vet` (api, workflows, runtime, store) | ok |
| `go test -race -p 2 ./internal/api/ ./internal/workflows/ ./internal/runtime/ ./internal/store/` | EXIT 0: api 89.9 s, workflows 44.1 s, runtime 160.2 s, store 5.5 s |
| `golangci-lint run` | `0 issues.` EXIT 0 |
| gosec, the rebuilt binary (`<scratchpad>/bin/gosec`, built 12:18 under the current toolchain), full non-quiet run | 0 lines with "could not import", "type errors" or "export data". `Files: 101, Lines: 23156, Nosec: 16, Issues: 4`. The 4 issues are G204 at the known runner sites `runtime/exec.go:95,123,166` and `runtime/logstream.go:65` (argv lists, no shell). |
| `gosec -quiet -exclude=G204 ./...` (the CI invocation) | exit 0 |
| `gitleaks detect --no-banner --log-opts="895d410^!"` | 1 commit scanned, `no leaks found` |

## Verification of each fix

- **GATE-STAFF-1 (rename of a referenced service): fixed (gate minimum plus the `referencedBy` option).**
  - (a) UI text:
    - `serviceName.ts` idle help names `${{<slug>.…}}` and says references must be updated by hand.
    - The slug-change note names the old and new `${{…}}` and `.internal` and says the new host works "only after it is redeployed".
    - `renamedMessage` handles three cases: field absent (generic hint), `[]`, and a list of names.
  - (b) CLAUDE.md has a "Renames (GATE-STAFF-1)" bullet, and the `PATCH /services/:id` line mentions `referencedBy`.
  - (c) The backlog has GATE-STAFF-1 (c) with an owner and both options.
  - `TestRenameListsReferencingServices` covers: another project, a deleted service, the look-alikes `dbx`, `shared.db`, bare `db.PGHOST` and `${{db}}`, a cosmetic rename (`[]`), an unreferenced service, and a case-insensitive sort (`api`, `Web`). The embedded `store.Service` in `renameAnswer` has no `MarshalJSON` (only `Timestamp` does), so `referencedBy` is actually serialized. The test asserts both `id` and `referencedBy`.
- **GATE-STAFF-2 (`-v` for pre-deploy containers): fixed.**
  - `RunOnce` removes the leftover container and does its deferred cleanup with `RemoveWithVolumes`.
  - `SweepOneShots` runs `rm -f -v`.
  - `Activities.RemoveContainer` uses `RemoveWithVolumes` for a `cp-pre-` name. This is the deploy's failure cleanup at `deploy.go:179`. It is inside the activity, so the workflow shape does not change.
  - `docker rm -v` never removes a named volume, so a `cp-vol-*` volume is safe even if a one-shot ever mounted one.
  - Deployment ids cannot make `ContainerName` start with `cp-pre-`.
  - Tests: `oneshot_test.go` expectations and `TestRemoveContainerPreDeployWithVolumes` (both names).
- **GATE-STAFF-3 / GATE-SEC-3 (gosec): fixed.**
  - The rebuilt binary type-checks every file (see Commands).
  - The G104 sites now use `_ =` with a reason.
  - The G115 sites (`Slugify` ASCII, the 16-bit port in `netstat.go`) and the G114 fixture each carry `#nosec` with a written reason.
  - The Homebrew binary is still the old one (Engineer deviation). Rebuild it, or point the brief at the rebuilt path, before the next local run.
- **GATE-STAFF-4 (records): fixed.** Every off-branch Part 2 id in `review/plan4/p2-*.md` is annotated "pre-squash"/"squashed into `<final>`", including the ids inside gitleaks commands and the walk's `b4b4e6f (squashed into e673ec1)`. `decisions.md`, `ui-polish-product.md`, the session log and the Part 1 records still cite unreachable ids. The Engineer flagged this and it is left to the orchestrator.
- **GATE-STAFF-5 (docs): fixed.**
  - The stale P2-3 parenthesis is gone.
  - CLAUDE.md and `prod-compose.md` have the fresh-clone `registry-htpasswd` step.
  - `errors.ts` drops `service_type_not_available` and adds `connect_not_applicable`, `unknown_reference`, `unresolved_reference`, `reference_too_large`, `image_services_unavailable` and `image_not_built_yet`. None of these texts echoes a value.
- **GATE-STAFF-6 (backlog): fixed.** UI-2, UI-4 and DeleteServiceDialog are in `backlog.md` under the UI polish list, each with an owner.
- **GATE-SEC-1 (key-filtered decrypt): fixed.**
  - `refKeys` collects the referenced keys per slug and the shared keys.
  - `refScope` reads them with `EnvMapKeys` / `ProjectVarMapKeys` (`"key" = ANY($2)`, bound parameters; no keys means no query).
  - The references route reads names only, in one query (`ProjectEnvKeys`, joined to live services of the project, which comes from `ownedProjectID`).
  - `TestRunContainerDecryptsOnlyReferencedKeys` proves two things: an undecryptable unreferenced row, whether a shared variable, a variable of the referenced app or a variable of the referenced DB, no longer fails the deploy; and an undecryptable referenced row still fails, with only the key named.
- **GATE-SEC-2 (prerequisites restated): done.** The backlog lists the four hard prerequisites before a second user or the first VM deploy.
- **GATE-SEC-4 (shared variables in the runbooks): done.** `encrypt-env.md`, the prod-compose Backups section and the `encrypt.go` comment each say a rotation must cover both `"EnvVar"` and `"ProjectVariable"`.

## Scrubbing after the GATE-SEC-1 narrowing (asked)

Scrubbing is still complete. What a reference can put into the consumer's env is:
- the target's *referenced* own variables, which are loaded and marked secret;
- published variables, which are computed only from the type, the slug and the password;
- system variables, which are not secret.

No value the consumer can see comes from a variable that is not loaded, so nothing unscrubbed can appear. For a managed target, `refScope` always appends `Managed[type].PasswordEnv` to the key list, whichever keys were referenced. So:
- `in.Password` is always set;
- `t.passwords` (raw and `EscapeUserinfo` form) joins the scrub list whenever the database is referenced at all (`${{db.PGHOST}}` included), as before;
- the `needsPassword` / `unresolved_reference` logic before the first deploy is unchanged.

Evidence:
- `TestPreDeployScrubsReferencedPassword` references only `${{db.DATABASE_URL}}` and passes with the raw password redacted in the pre-deploy log ("password is [redacted]").
- `TestBuildImageResolvesAndScrubsReferences` still finds `sentinelPW` in `ScrubValues` and never in the build log.
- `decryptEnv` is shared, so `INFRAPILOT_*` rows are still dropped on the target path.

## `referencedBy` (asked)

- **It leaks nothing beyond the names of the owner's own services.**
  - The rename handler is guarded by `ownedService` (404 for a foreign id).
  - `ProjectEnvValues` and `ListServices` take `old.ProjectID` from that owned row, and both are limited to live services.
  - `referencesSlug` decrypts in memory, runs `refs.Find`, and returns only a bool. Only `other.Name` leaves.
  - The WARN lines carry the request id, the service id and the store error, never a value.
  - Only `${{<slug>.` references count, and `shared.` never does.
- **It never fails a committed rename.** It runs only after `RenameService` returned the updated row, and only when the slug changed.
  - A store error on either query, a cancelled request context included, is logged and answers `[]`.
  - A decrypt failure skips that value.
  - `s.Secrets` is always set on the API server.
  - No error path writes a non-200.

## Open question: ruling

`referencedBy` decrypts every variable of the project's live services once per slug-changing rename, and it is bounded only by the quota backlog.

**Ruling: accepted for the gate, tracked in the backlog ("GATE-SEC-1 rest", which already names it). No change is required before the go/no-go.**

Reasons:
- It is owner-only and API-side.
- It runs only when the slug changes, and a cosmetic rename skips it.
- Each value is already capped at 32 KiB.
- AES-GCM decrypt is cheap next to the rows the same owner must first write one POST at a time.
- The system has a single user today.

It is, however, now the single request that loads the most tenant data into memory: every encrypted value of a project at once, while the deploy path no longer does. `PATCH /services/:id` is not rate limited, so a tenant could repeat it by alternating slugs. This is recorded as RC-SEC-1 so the quota work covers it.

## Findings

```
[RC-SEC-1] severity: low (joins the GATE-SEC-1 rest / quota backlog item; not a gate blocker)
where: internal/store/envvars.go ProjectEnvValues; internal/api/services.go referencingServices
problem: A slug-changing rename loads every encrypted variable of the project's live services into one
  map[string]map[string]string and decrypts them until a match is found per service. Without row quotas, and with
  PATCH /services/:id not rate limited, repeated renames (alternating between two slugs) make the shared API
  process allocate the whole project's ciphertext on each request. This is the largest single-request read
  left after GATE-SEC-1 narrowed the deploy path.
fix (with the quota task, or sooner if cheap): stream rows and decrypt one value at a time, skipping the
  remaining rows of a service once it has matched, instead of collecting the map first. Cap the rows or bytes
  scanned; past the cap, omit referencedBy (the UI already falls back to its generic "update other services'
  references" text when the field is absent). Optionally put the rename under a per-user rate limit.
```

```
[RC-STAFF-1] severity: info (doc accuracy)
where: internal/api/services.go referencesSlug; part2-gate-fixes.md ("a read or decrypt failure is logged
  without values and skipped")
problem: A read failure is logged (WARN). A decrypt failure is skipped silently, so a referencing service
  whose value does not decrypt is left out of referencedBy with no trace. The function's doc comment says
  "A value that does not decrypt is skipped", which is accurate. The Engineer record overstates it.
fix: either log one WARN per service (key and service id, no value) on a decrypt failure, or correct the
  record. Not blocking: the answer is documented as a best-effort hint.
```

```
[RC-STAFF-2] severity: info (scope note)
where: internal/api/services.go referencesSlug; cp-ui/src/lib/serviceName.ts renamedMessage
problem: referencedBy finds only ${{<old>.…}} references. A consumer that hard-codes `<old>.internal` in a
  plain value is not listed. For `[]`, the success text says "No other service's variables reference
  `${{old.…}}`", which is accurate, and the rename notice already tells the owner about `<old>.internal`.
fix: none needed now. Consider matching `<old>.internal` too when GATE-STAFF-1 (c) is done.
```

Carry-over, not a finding: `decisions.md`, `ui-polish-product.md`, the session log and the Part 1 `task-*.md` records still cite pre-squash ids (flagged by the Engineer, for the orchestrator's gate docs commit). The local Homebrew gosec is still the degraded binary.

## Verdicts

- **Security: GO WITH NOTES.**
  - GATE-SEC-1 to GATE-SEC-4 are closed or tracked.
  - The key-filtered decrypt keeps scrubbing complete: a referenced DB password is still scrubbed raw and URL-escaped.
  - `referencedBy` is owner-scoped, returns names only and is best effort.
  - Tools are clean: gosec fully type-checked, only the 4 known G204; gitleaks clean.
  - RC-SEC-1 joins the quota backlog.
- **Staff: APPROVE.**
  - GATE-STAFF-1 to GATE-STAFF-6 are fixed and tested.
  - Race tests, lint and vet are clean.
  - RC-STAFF-1 and RC-STAFF-2 are info only.
  - The Part 2 live checks (the Verifier walk) are still the open gate criterion, as in `part2-gate-staff.md`.

RESULT (Security): FINDINGS (0 critical, 0 high, 0 medium, 1 low)
RESULT (Staff): APPROVE (2 info)
