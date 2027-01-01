# UI redesign Wave 1, worker D record (2027-01-01)

Commit `77889bc` "feat(ui): redesign service panel, deployments and logs", branch `worktree-agent-a6cb7fb405fa51eb1`, on `go-migration` `cb42acc`.

**Merge after worker C.** The header "Delete service" button (`data-testid="delete-service"`) is gone; C's danger zone brings it back through `onDelete`. Merged first, no service could be deleted from the UI.

## Built
- Panel: inset slide-over, canvas not dimmed, status beside the name, `Tabs`, "Discard changes?" on close, Escape, backdrop, tab and service switch.
- `components/deployments/*`: Deployments tab, flight track, notes, kebab, Logs tab. `lib/deployStage.ts`, `lib/relativeTime.ts`.
- `DeploymentTitle` takes any node on two lines: the place for Plan 5 Task 7's `CommitRef`, used by cards and history rows.
- F1, F2, F3, F4, F7 fixed.

## Deviations
1. Status badges on cards are at least 96 px, not 82, so titles line up beside the spinner badge.
2. The live plane animation plays for every deploy seen going live, not only the first.
3. Copy takes messages only; the downloaded file has a timestamp before each message.
4. "View logs" is in the card header only; the failure sentence says "Open the logs for the reason."
5. Hints are neutral, warnings amber (both were amber).
6. Logs: pre-deploy lines carry a visible word too, beside stderr and system.

## Verification
Own vite (5204) and mocked API (8204), headless Chrome, StrictMode: 45 scripted assertions passed, no console errors (apart from the deliberate HTTP 500s). `onDelete` and `onDirtyChange` are not called by Settings before C merges, so the delete dialog and the discard prompt were tested with two temporary buttons in `ServiceSettingsTab`, reverted before the commit. Retest both with C's real Settings.
lint 0 errors (3 warnings, as before), build ok, check:logic 149 passed, gitleaks clean, no hard-coded colour, only owned files.

Not checked: a real screen reader, Firefox, Safari, pasting into other apps, a real backend. 200 % zoom was checked as a 960 x 540 viewport (1920 px at 200 %).

## Open
- A service switch that does not go through the panel (B's command palette) bypasses the discard prompt: the panel only sees its `service` prop change.
