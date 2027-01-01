# Plan 4 Part 2 backlog: UI polish batch 2 (Engineer record)

Branch `go-migration` (from `6b90bc1`), one commit "feat: UI polish batch 2 and built commit on deployments (migration 00007)".

## Done
- **PROD-3 backend:** migration `00007_deployment_built_commit.sql` adds nullable `"Deployment"."builtCommitSha"`. `store.SetBuiltCommitSha` (full 40/64 hex only, lower-cased; ErrNotFound for a missing row). `MarkBuiltInput.BuiltCommitSha` (activity input data, omitempty, no workflow version) is filled from `BuildOutput.CommitSha` in `deploy.go`; the `MarkBuilt` activity stores it after `MarkBuilt`, and a non-hex value is dropped with a WARN (display data never fails a deploy). `GET /deployments` returns `builtCommitSha`. UI: `deploymentHeading` prefers it ("<branch> · <sha7>").
- **PROD-7:** inline Edit on variable rows (reveals the one value, input + Save/Cancel, Escape cancels without closing the panel; POST of the same key overwrites). Not on generated managed-DB passwords.
- **PROD-8 / UI-4:** `renameNote(..., runningSlug)`: while the saved slug differs from the slug the panel opened with, the idle help says the new domain applies "after the next deploy; until then the running deployment answers at <old>.internal". Generic idle text now says "a rename that changes the domain takes effect on the next deploy". Limitation: the running slug is approximated by the slug at panel open (the API does not expose the deployed slug), so a rename made in an earlier session without a redeploy is not detected.
- **P2-6 RR-4:** `revealByKeys`: a key with a comma or outer spaces is revealed through the full `?reveal=true` list (only that key kept in memory), since the API splits `keys=` on commas and trims.
- **PP-PROD-2:** `smallButton` minWidth 64 in ConnectTab.
- **D3:** DeleteServiceDialog on `useDialogFocus` (Cancel has `data-autofocus`; Tab swallowed while pending; focus returns to the opener); its own document-level Tab/Escape listeners removed.
- **D5:** `components/StatusBadge.tsx` (pill and dot variants, theme tokens, text always visible) used by the deployment card, the panel history rows and canvas nodes.
- **D6 (partial):** deployment heading, deployment id and runtime URL in `font.mono`. No copy buttons added.
- **D7:** canvas empty state "Deploy your first service" with "Add a service" (shown when the project has no services and the Add menu is closed).
- **D4:** `components/AccountMenu.tsx` replaces both header dropdowns (initial + email + Sign out; menu button pattern, Escape/Tab/click-outside close). Email stored in `localStorage` `cp_user_email` at login/register, cleared by `clearSession`. Existing sessions show "?" / "Unknown account" until the next sign-in.

## Skipped
- ConfirmDialog patterns elsewhere beyond DeleteServiceDialog; NewServiceMenu focus (D3 other half); copy buttons on ids (D6 rest).
- Not browser-walked (no dev servers); needs a Verifier walk (empty state, account menu, inline edit, delete dialog focus).

## Commands
See the Engineer report (go build/vet, go test -race -p 2 on store/workflows/api/db, golangci-lint, gosec, npm lint/build/check:logic, gitleaks).
