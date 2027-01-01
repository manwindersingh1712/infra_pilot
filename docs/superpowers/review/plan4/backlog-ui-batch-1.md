# Plan 4 Part 2 backlog: UI polish batch 1 (Engineer record)

Branch `ui-polish-batch-1` (from `2bee114`), commit `13d1067` "feat(ui): Plan 4 Part 2 backlog UI polish". UI only; no backend change.

## Done
- **UI-3 / PROD-2 rest:** a new service is moved to the free grid slot nearest the canvas viewport centre (`freeSlotNear` in `cp-ui/src/lib/canvasLayout.ts`: 260x140 grid, ring search closest first, never overlapping another node incl. off-grid dragged ones), saved with `POST /services/:id/position`, then the viewport is centred on it (`setCenter`, current zoom). Without a React Flow instance the old auto-layout-on-overlap fallback runs.
- **PROD-3 (UI half):** `cp-ui/src/lib/deploymentLabel.ts` `deploymentHeading`: repo builds show the service's branch instead of "HEAD", "<branch> · <sha7>" when the ref is a hex commit; image/managed DB titles unchanged. The branch comes from the `getService` call the panel already makes. Backend storing of the built commit (`BuildOutput.CommitSha`) is NOT done: `GET /deployments` has only the requested `commitSha`.
- **PROD-6:** a click on the panel backdrop over another canvas node switches the panel to that node (`canvasNodeIdAt` + `document.elementsFromPoint`; `onSwitchService` prop); elsewhere it still closes.
- **UI-2:** the Add menu opens anchored under "+ Add" (right-aligned, lighter backdrop; `anchor` prop on `NewServiceMenu`); the button got `type`, `aria-haspopup`, `aria-expanded`.
- **PROD-9:** rocket emoji removed from both "Deploy Latest" buttons.

## Skipped (for the next batch)
- PP-PROD-2 (`smallButton` minWidth): the button lives in `ConnectTab.tsx`, which this batch was told not to touch.
- PROD-7 (inline Edit on variable rows), PROD-8/UI-4 (Name help after rename), DeleteServiceDialog onto `useDialogFocus`, ui-polish next steps (StatusBadge, monospace ids, canvas empty state, AccountMenu): not done (agent context budget).
- Not browser-walked (no dev servers per instructions); the placement, anchor and backdrop switch need a Verifier walk.

## Commands
- `npm run check:logic` -> `ok: 127 checks passed` (new: freeSlotNear, canvasNodeIdAt, deploymentHeading)
- `npm run lint` -> `✖ 3 problems (0 errors, 3 warnings)` (pre-existing exhaustive-deps warnings)
- `npm run build` -> `✓ built in 803ms` (chunk-size notice only)
(The worktree had no node_modules; a temporary symlink to the main checkout's `cp-ui/node_modules` was used and removed.)
