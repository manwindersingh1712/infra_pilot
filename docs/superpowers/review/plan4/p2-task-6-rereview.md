# Plan 4 P2-6 (reference and shared variables): fix round 1 re-review (Security + Staff + Product)

Commit reviewed: `45df7f3` (squashed; pre-squash `545cb44`) (P2-6 squashed, fix round 1 included; Engineer record `p2-task-6.md` "Fix round 1"). Findings re-checked: `p2-task-6-{security,staff,product}.md`. Read-only: the committed tree was extracted with `git archive 545cb44` into the scratchpad and tested there (removed afterwards); the working tree (P2-7 in progress) was not read for code, the dev stack and dev DB were not touched, no `.env` was printed.

## Checks (extracted tree, from `control-plane-go/` unless noted)

| Command | Result |
|---|---|
| `go build ./... && go vet ./...` | `VET_OK` |
| `go test -race -count=1 -p 2 ./internal/refs/ ./internal/published/ ./internal/store/ ./internal/workflows/ ./internal/api/` | all `ok` (refs 1.4 s, published 1.3 s, store 6.0 s, workflows 12.2 s, api 74.7 s), `EXIT=0` |
| `golangci-lint run` | `0 issues.` |
| `gosec -quiet -exclude=G204 ./...` | no output, exit 0 |
| `govulncheck ./...` (180 s alarm) | `No vulnerabilities found.` exit 0 |
| `gitleaks detect --redact --no-banner --log-opts="545cb44^!"` (repo, read-only) | `1 commits scanned`, `no leaks found` | (Pre-squash commit ids; squashed into `45df7f3`.)
| `cp-ui`: `npm run check:logic` | `ok: 118 checks passed` |
| `cp-ui`: `tsc -b` | exit 0 |
| `cp-ui`: `eslint src` | 0 errors, 3 warnings (the pre-existing exhaustive-deps ones) |

`cp-ui/package.json` unchanged: no `npm audit`. (Process note: the extracted `cp-ui` used a symlink to the repo's `node_modules`, so `tsc -b` refreshed the two ignored cache files `cp-ui/node_modules/.tmp/tsconfig.{app,node}.tsbuildinfo`; nothing tracked changed.)

Mutation probes (a second extracted copy, removed afterwards):

| Mutant | Result |
|---|---|
| `ReplaceLimit` checks the limit only after building the whole value | `TestReplaceLimit` fails ("after 4096 lookups"); `TestResolveRefsTooLarge` fails ("allocated 820640504 bytes"). The allocation bound is real. |
| `delete(t.vars, v.Key)` removed (STAFF-1) | `TestResolveRefsTable` fails (4 rows "err <nil>, want unresolved_reference") |
| referenced password escaped with `url.UserPassword` instead of `published.EscapeUserinfo` (STAFF-2) | `TestResolveRefsScrubsPasswordOfReferencedDB` fails (scrub lacks `a%24b%2Bc%3Bd%3De%26f%2Cg`) |
| masked env list: the "decrypt failed, still masked" branch removed (PROD-2) | `TestRevealKeyFilter` fails (corrupt `BROKEN` row) |

## Fix verification

- **SEC-1: fixed.** `refs.ReplaceLimit` checks every literal part and every looked-up value against the remaining budget *before* writing it and stops without further lookups (`ErrTooLarge`). `resolveRefs` walks keys in sorted order with limit `min(runtime.MaxEnvValueBytes, MaxResolvedEnvBytes − used − len(k) − 2)`; a value without references is returned unchecked but counted toward the 1 MiB total. Failure is non-retryable `reference_too_large: <KEY> (…)`, type `ReferenceTooLarge`, with one system `[error]` line naming the key only (two sentences: value cap vs total cap). The API's `maxEnvValue` is now `runtime.MaxEnvValueBytes` (one constant). Arithmetic checked: in the 40 × 32 KiB test, V00–V30 use 1,015,963 bytes, so V31's budget is 32,608 < 32 KiB → total error at `V31`, as asserted. Tests bound allocation (`< 8 MiB`, `< 2 s`; the mutant allocates 820 MB) and lookups (exactly 2 of 4,096). `TestRunContainerReferenceTooLarge`: no docker call, line without value. The downstream limits (docker env-file 64 KiB line, Linux `MAX_ARG_STRLEN` 128 KiB, exec env ~2 MiB) are now all above what resolution can produce. Residual: RR-1.
- **SEC-2: fixed.** VariablesTab `revealKey` and SharedVariablesDialog `toggle` request `?reveal=true&keys=<KEY>` and merge; Hide drops the value; only the Raw editor does a full reveal, and closing it keeps only the values still shown. Residual info: RR-3, RR-4.
- **STAFF-1: fixed** (rows for `fresh` with user `DATABASE_URL`/`PGPASSWORD`; mutant killed).
- **STAFF-2: fixed** (`published.EscapeUserinfo` exported and used; test row `a$b+c;d=e&f,g`; mutant killed).
- **STAFF-3: fixed.** Go and TS both spell `[\t\n\f\r ]`; rows for NBSP (both sides), `\v`, U+3000, `\f … \r` in both tables, `$${{db.X}}` added in TS.
- **STAFF-4: fixed.** CLAUDE.md grammar bullet and `REFERENCES_HELP` say any reference-shaped text is a reference, no escape.
- **STAFF-5: fixed.** Tab accepts only a `complete` item (`tabAccepts`, check:logic row), otherwise focus moves; `aria-controls` only while open.
- **STAFF-6: fixed** with `window.confirm` (ruling (c) below).
- **PROD-1: fixed.** `savedRowChecks` flags unknown references on every saved row: from the shown value, from a pure reference, or from the `references` names while masked (check:logic rows, including a malformed name that is ignored). `hasMalformedRef` adds the "used as written" warning to the add row, the raw editor (per key) and shown values.
- **PROD-2: fixed** (rulings (a), (b) below). API test `TestServiceEnvPureReferenceIsListed`: pure and back-to-back references listed as written with `reference: true`, mixed and plain values masked, `references` names present on masked rows, the literal secret absent from the masked body.
- **PROD-4: fixed.** `refError.line()` has three sentences: no shared variable / no service named X in this project / the service X has no variable Y (`noService` from `errRefNoService`).
- **PROD-5: fixed.** `completions(…, {excludeId})` leaves out the edited service (check:logic row); the detail is the name only when it differs from the slug.
- **PROD-6: fixed.** The canvas dispatches `cp:env-changed` after a successful add; an open VariablesTab of that service reloads, or, with the raw editor open, shows "Variables changed outside this editor…" so the diff base is kept.
- PROD-3 and open question 3 are in `backlog.md`; STAFF-8 comment present. CLAUDE.md sections (grammar, errors incl. `reference_too_large`, scrubbing, `GET /services/:id/env` fields, Variables tab) match the code.

## Rulings

**(a) `references` names on masked env rows: accepted.** The field holds only `<ns>.<KEY>` strings that match the reference grammar (namespace `[A-Za-z0-9_-]+`, key per the env-key charset), i.e. the same kind of data the API already returns unmasked (variable names, service slugs from `/references`). It tells the owner which services and keys a value depends on, not the value. The theoretical case of a real secret that happens to contain `${{a.b}}`-shaped text is not worth guarding: such a value already fails every deploy with `unknown_reference` (STAFF-4), so surfacing the name is the fix, not a leak. Only the owner can read the list (404 otherwise). Additive, `omitempty` field; no other UI consumer of the env list reads values.

**(b) PROD-2 unmasking pure references: accepted.** `refs.IsPure` is true only when the value is references back to back from the first byte to the last (no literal text, not even a space; tests cover leading space, suffix, separator, malformed `${{db}}`, `$${{…}}`). Every byte of such a value is therefore `${{`, `}}`, the grammar's whitespace class, a namespace and a key: there is no room for secret material other than names the owner deliberately typed as a reference (which, as in (a), already fail deploy unless they name a real variable). The resolved value, which *is* secret, is never computed by the API. The masked list now decrypts each row to classify it: a row that fails to decrypt stays masked and the list answers 200 as before (the branch is covered, mutant killed by `TestRevealKeyFilter`); the filtered reveal still 500s only for a requested broken key, as before. No new log line carries a value (decrypt errors are not logged per row in the masked path). Cost: one AES-GCM open and one regex scan per row per list request, bounded by the existing 32 KiB value cap; negligible, and the reveal path already did it. Not audited as a reveal, which is right: nothing secret is returned.

**(c) STAFF-6 `window.confirm`: acceptable for this task, follow-up recommended (RR-2).** It is a correct, accessible, rare-path guard (only when the key appeared after the connection was made), and it blocks the silent overwrite that STAFF-6 was about. But it is the one native browser dialog on a surface the polish round made consistent, and P2-6 adds two more (`SharedVariablesDialog` delete, Raw editor "Delete N variables"); the backlog already prefers an in-app dialog over `window.confirm` for destructive confirmations (Tasks 15/17 delete dialog). For the suggestion the cheapest in-app form is not a modal at all: turn the suggestion card itself into a second state ("api already has DATABASE_URL. Replace it with ${{db.DATABASE_URL}}?" with Replace / Keep, focus on Keep), reusing the existing card's focus handling. The two deletes can share a small confirm dialog on `useDialogFocus`. Not a gate blocker.

## Findings

[RR-1] severity: low (Security/Staff)
where: control-plane-go/internal/workflows/refs.go `resolveRefs` (`add` uses `slices.Contains(res.scrub, v)`)
problem: SEC-1 now bounds memory, but the number of reference *lookups* is bounded only by the number of variables (uncapped, backlog SEC-3 quotas): references to an empty value add nothing to the output, and the scrub dedupe is a linear scan per lookup, so with a very large number of stored variables (hundreds of thousands of shared or target variables, each added by its own POST) resolution is quadratic CPU on the shared worker. Memory stays bounded; this is a CPU-only residual that needs a tenant to store an extreme number of rows first.
evidence: `add := func(v string) { if !slices.Contains(res.scrub, v) { … } }` called on every lookup; the distinct-value list can hold up to ~1 MiB / len(value) entries.
fix: dedupe through a `map[string]struct{}` next to the slice (O(1)); add "shared variables per project" to the existing quota line (Plan 3 / hardening, SEC-3: "env vars per service"). Backlog; not blocking.

[RR-2] severity: low (Product/Staff)
where: cp-ui/src/pages/ProjectCanvasPage.tsx:93 (`acceptSuggestion`), cp-ui/src/components/SharedVariablesDialog.tsx:76, cp-ui/src/components/VariablesTab.tsx:284
problem: three native `window.confirm` dialogs, all new in P2-6, on a dashboard whose other confirmations are in-app (see ruling (c)). In the suggestion case the question is also asked when the existing value is already exactly the suggested reference (now visible, since pure references are listed as written).
fix: suggestion card second state (Replace / Keep) and skip the question when `current` has the key with `reference: true` and `value === s.value` ("api already uses ${{db.DATABASE_URL}}"); a shared `ConfirmDialog` on `useDialogFocus` for the two deletes. Backlog (UI round), not blocking.

[RR-3] severity: info (Security)
where: cp-ui/src/components/SharedVariablesDialog.tsx `toggle`
problem: a `?reveal=true&keys=KEY` response that arrives after the dialog was closed writes the plain value into `revealed` while the dialog is closed (the close effect already ran); it is dropped only on the next open (`load`) or unmount. VariablesTab guards the same race with `currentService`.
fix: keep an `openRef` and ignore the response when the dialog is closed (or the project changed).

[RR-4] severity: info (Product)
where: cp-ui/src/components/VariablesTab.tsx `revealKey` with `internal/api/services.go` `parseRevealKeys`
problem: per-key Show splits `keys` on `,` and trims spaces, so a Node-era key containing a comma or surrounding spaces (keys were unchecked before Go) can no longer be shown per key: the response lacks it and Show silently does nothing. Before SEC-2 the full reveal showed it. The Raw editor still shows it; new keys cannot contain either character (`ValidEnvKey`).
fix: when the key is not a `ValidEnvKey`, fall back to the full reveal for that click (or show "Open the Raw editor to see this value"). Backlog; affects Node-era rows only.

## Verdicts

- **Security: RESULT: CLEAN** (low: 1 (RR-1, backlog), info: 1 (RR-3)). SEC-1 and SEC-2 are fixed and their tests bite; rulings (a) and (b) accepted.
- **Staff: RESULT: APPROVE** (low: 2 (RR-1, RR-2), none blocking). STAFF-1..6 fixed; STAFF-1 and STAFF-2 mutants now killed; replay/determinism unaffected (resolution stays inside activities).
- **Product: RESULT: APPROVE** (low: 1 (RR-2), info: 1 (RR-4)). PROD-1, 2, 4, 5, 6 fixed; ruling (c): `window.confirm` acceptable for the gate, in-app version in the next UI round.

Release-note addition to the P2-6 lines: "A variable made only of references (for example `${{db.DATABASE_URL}}`) is shown as written, not masked; every variable warns when it references a missing service or variable. A value that grows past 32 KiB (or all variables past 1 MiB) once references are resolved fails the deploy with `reference_too_large`."
