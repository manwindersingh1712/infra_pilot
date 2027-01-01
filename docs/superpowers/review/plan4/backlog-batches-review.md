# Plan 4 Part 2 backlog batches: combined Security + Staff + Product review (2027-01-01)

Commits: `e18d9fc` (backend maintenance batch), `6b90bc1` (UI polish batch 1), `802cd52` (UI polish batch 2 + migration 00007 `builtCommitSha`). Base `2bee114`. Records: `backlog-batch-1.md`, `backlog-ui-batch-1.md`, `backlog-ui-batch-2.md`. Code review only; not browser-walked (no dev servers).

## Commands (from `control-plane-go/` unless noted)

- `go test -race -p 2 ./internal/store/ ./internal/workflows/ ./internal/api/ ./internal/db/`: ok (store 4.8s, workflows 35.6s, api 48.9s, db 9.2s). Replay fixtures with pre-change `MarkBuilt` events (`deploy_history.json`, `deploy_history_build_info.json`, `deploy_history_image_service.json`) replay clean.
- `go build ./... && go vet ./...`: ok.
- `golangci-lint run ./...`: 0 issues.
- `~/go/bin/gosec -quiet -exclude=G204 ./...`: exit 0, no findings.
- `gitleaks git --log-opts="2bee114..802cd52"`: 4 commits, no leaks.
- `cp-ui`: `npm run lint` 0 errors, 3 pre-existing exhaustive-deps warnings (ServiceDetailsPanel.tsx:161,178, ProjectCanvasPage.tsx:138); `npm run build` ok; `npm run check:logic` ok, 128 checks passed.
- Not run: govulncheck, `npm audit` (no `go.mod`/`package.json` change in the range).

## Focus items checked (no finding)

- **Migration 00007**: `ADD COLUMN "builtCommitSha" TEXT` nullable, no default: metadata-only, no rewrite or long lock; Down is the exact inverse. Prod compose runs `migrate` before the API/worker, so the new `deploymentCols` never meets an old schema in the supported path. Exercised by the `latestVersion`-based tests and by the 00006 test's `MigrateDownTo(5)` (which runs 00007 Down); no dedicated test (BB-4).
- **`SetBuiltCommitSha`**: lower-cases, then accepts only a full 40 or 64 hex id; anything else stores nothing; missing row is `ErrNotFound`. Bound parameters. Tested (upper-case input, empty, branch name, 42-hex, missing row, list read-back).
- **`MarkBuilt` change is data-only**: new `omitempty` field on `MarkBuiltInput`; the Go SDK does not compare activity inputs on replay, and the three replay fixtures that hold `MarkBuilt` pass. A bad SHA or a store error (other than not-found or a cancelled context) is a WARN, never a failed deploy; correct for display data.
- **`ScanProjectEnvValues`**: streams ordered by service, excludes the renamed service in SQL, one decrypt per row, skips a matched service's remaining rows, caps rows and stored bytes (skipped rows counted too), returns `complete=false` past either cap; `referencedBy` is then omitted and the UI already handles `undefined`. The WARN for an undecryptable value is one per service and carries serviceId + key only (test asserts the value is absent). See BB-3 for what the cap does not bound.
- **`suggestKeys` leaks names only**: it reads `published.Masked(...)` key names only; the suggestion is in `line()` (tenant build log) and not in `Error()` (Temporal failure message), asserted by `TestResolveRefsSuggestsPublishedKeys`. Nothing is suggested for app/image targets, so no non-referenced user key names are loaded (GATE-SEC-1 holds). `editDistance` is bounded (64-byte guard).
- **`RemoveDeploymentWarning`**: exact match after the same `left(msg, MaxDeploymentWarningChars)` cut as `AddDeploymentWarning`, ordinality preserved, no-op when absent (the `@>` guard avoids an `updatedAt` bump), `ErrNotFound` for a missing row; idempotent under activity retry. The activity removes the EXPOSE text built by the same `exposedPortWarning(p, in.Port)` helper `warnExposedPort` uses (one call site, same port value). Test keeps an unrelated warning and an EXPOSE warning for another port.
- **AccountMenu email in `localStorage`** (`cp_user_email`): acceptable. Display only, never sent to the API, same origin store that already holds both tokens (an XSS that reads it already has the session), removed by `clearSession` on every exit path (`logout`, `expireSession`). Replaces the hard-coded `user@example.com` and the dead "Settings" item.
- **RR-4 reveal-all fallback**: acceptable. It fetches every plaintext value of the service only for a key the `?keys=` list cannot name (comma or outer spaces: Node-era rows only, the API's key charset refuses them now), the caller is the owner who may reveal all anyway, and only the one key is kept in React state. The full response is transient (visible in DevTools for that request only).
- **Inline Edit pre-fill**: a reference row uses the listed value (a reference holds no secret); any other row reveals exactly that one key (`?keys=`), no wider fetch. Generated managed-DB passwords get no Edit. See BB-1 for the input attributes.
- **Canvas placement** (`freeSlotNear`): ring search around the viewport centre, closest first, overlap test against every other node (dragged off-grid ones too) with the gap, bounded (30 rings) with a below-the-lowest fallback; a failed position POST leaves a toast; without a React Flow instance the old auto-layout-on-overlap path runs. **Switching** (`canvasNodeIdAt` through `elementsFromPoint`, backdrop excluded): clicks on another node switch, on the shown node or elsewhere close. No dirty-form guard existed before either (close loses unsaved Settings the same way).
- **a11y**: AccountMenu is a real `<button>` with `aria-haspopup="menu"`, `aria-expanded`, `aria-controls`, email in its `aria-label`; focus moves to the first `menuitem` on open, Escape returns focus to the button, Tab closes and continues, click outside closes. DeleteServiceDialog on `useDialogFocus` keeps the trap and focus return; the pending-phase effect focuses the dialog (`tabIndex=-1`) and returns focus to Cancel after an error, so moving the listeners from `document` to the dialog is safe. StatusBadge always shows text (colour never alone), dot is `aria-hidden`.

## Findings

[BB-1] severity: medium (Security)
where: `cp-ui/src/components/VariablesTab.tsx:468-481` (inline Edit input)
problem: the Edit input is pre-filled with the revealed plaintext of a secret but has no `spellCheck={false}` / `autoComplete="off"`, unlike the add form's value inputs in the same file (`:379`, `:413-414`). With Chrome/Edge enhanced spell check the field content is sent to the vendor's spelling service; autofill may also offer to store it.
evidence: `<input autoFocus aria-label={\`New value for ${v.key}\`} value={editing.value} ... style={...} />` (no spellCheck/autoComplete); add form: `autoComplete="off" spellCheck={false}`.
fix: add `spellCheck={false}`, `autoComplete="off"`, `autoCorrect="off"`, `autoCapitalize="off"` (and the password-manager ignore attributes the add form uses, if any) to the Edit input; add a check:logic or source assertion so a new value input cannot drop them again.

[BB-2] severity: low (Product)
where: `cp-ui/src/components/ServiceSettingsTab.tsx:57,138`; `cp-ui/src/lib/serviceName.ts` `renameNote`
problem: `runningSlug` is captured once when the panel opens and never updated. After rename then Deploy in the same panel session, the help still says "until then the running deployment answers at `<old>.internal`", which is now false. (The engineer record names the opposite limitation: an earlier-session rename is not detected.)
evidence: `const [runningSlug, setRunningSlug] = useState(slug); setRunningSlug((cur) => cur ?? slug);` no other setter.
fix: set `runningSlug` to the saved slug when a deployment of this service started after the rename reaches `deployed` (the panel already refreshes deployments), or drop the note once a newer deployment exists; longer term expose the deployed slug from the API.

[BB-3] severity: low (Security / Staff)
where: `control-plane-go/internal/store/envvars.go` `ScanProjectEnvValues`
problem: past the row/byte cap the function returns, but `defer rows.Close()` in pgx v5 reads and discards the rest of the result set, so Postgres still produces and sends every row of the project. The cap bounds API memory and decrypt CPU (the RC-SEC-1 point) but not database/network work per rename. The per-user rename rate limit is still open (record).
evidence: `if n++; n > maxRows { return false, nil }` with the query having no `LIMIT`.
fix: add `LIMIT $3` with `maxRows+1` to the query (the byte cap still stops early inside it); keep the rate-limit item in backlog.

[BB-4] severity: low (Staff, tests)
where: `control-plane-go/internal/db/migrate_integration_test.go`
problem: no migration test for 00007, unlike 00004/00005/00006: nothing asserts that existing rows read `NULL`, that `describeAll` after Down equals 00006, and that Up again reproduces the schema. Today it is only covered indirectly (full Up in several tests; 00006's `MigrateDownTo(5)` runs 00007 Down).
fix: add `TestMigration00007BuiltCommit`: `MigrateTo(6)`, insert a Deployment, `MigrateTo(7)`, assert the column exists and the row is NULL, Down to 6 and compare `describeAll`, Up again.

[BB-5] severity: low (Staff, docs)
where: `.claude/CLAUDE.md:234` (PATCH rename), Container port section, variable references section
problem: (a) the rename answer is documented as "`[]` otherwise", but since `e18d9fc` `referencedBy` is omitted when the scan hit its cap (5,000 rows / 8 MiB stored) or failed to read; (b) the Container port section does not say that the EXPOSE warning is removed when discovery routes to that same port (PROD-5); (c) the `[error]` line of an `unknown_reference` to a managed database now names its published keys ("Did you mean …?" / "It publishes …") (PROD-4). `e18d9fc` did not touch CLAUDE.md.
fix: update those three places.

[BB-6] severity: low (Product)
where: `cp-ui/src/pages/ProjectCanvasPage.tsx:735` (`onSwitchService`)
problem: when the node under the backdrop is not in `services` (list reloading, node just deleted), the handler returns without switching and the panel does not close either: the click does nothing.
evidence: `const next = services.find((s) => s.id === id); if (!next) return;`
fix: fall back to the normal close (call the panel's `onClose` logic) when `next` is missing.

[BB-7] severity: low (Staff, nit)
where: `control-plane-go/internal/workflows/activities.go` `MarkBuilt` (`"built commit not stored"`)
problem: the WARN uses the key `"err"`; every other log line in the file uses `"error"` (5 vs 1), which breaks log queries on `error`.
fix: `"error", err`, and add `"serviceId"` if it is at hand (it is not in `MarkBuiltInput`; deploymentId alone is acceptable).

Verifier walk still needed (not findings): new-node placement when "Open Settings" opens the panel right after create (the centred node may sit under the panel); Add menu anchor on narrow windows; empty state; AccountMenu keyboard flow; inline Edit Escape inside the panel; DeleteServiceDialog failure path focus.

## Verdicts

- **Security**: RESULT: FINDINGS (medium 1: BB-1; low 1: BB-3). No critical/high. Email in localStorage and the RR-4 full reveal are acceptable as built; suggestions and the decrypt WARN leak names/keys only.
- **Staff**: RESULT: APPROVE with low follow-ups (BB-3, BB-4, BB-5, BB-7). Migration safe, `SetBuiltCommitSha` validation correct, `MarkBuilt` change is data-only (replay passes), `RemoveDeploymentWarning` correct; tests specific.
- **Product**: RESULT: APPROVE with low follow-ups (BB-2, BB-6); BB-1 should be fixed before the next gate.

Release-note lines: "Deployments show the commit that was built (branch · short SHA)."; "Variables can be edited in place."; "A reference to a database variable that does not exist now suggests the right name."; "The account menu shows your email (after your next sign-in)."; "New services are placed near the centre of your view."
