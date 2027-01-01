# Plan 4 backlog batches, fix round: Security + Staff + Product re-review of `178be62` (2027-01-01)

Scope: `git show 178be62` against `backlog-batches-review.md` (BB-1..7) and `backlog-batches-walk.md` (PROD-1..6, VER-1). Read-only; the dev stack, dev DB and the server on 5173 were not touched.

## Checks run (on an exported copy of the commit)

- `go build ./...` ok; `go vet` on store, db and workflows ok; `go test` on store, db, workflows and api: ok. `TestMigration00007BuiltCommit` and `TestScanProjectEnvValuesLimitsTheQuery` PASS with `-v`.
- `gosec -exclude=G204` on store and workflows: exit 0. `gitleaks` on the commit: no leaks. Not run: golangci-lint, `-race`, govulncheck, `npm audit` (no dependency change).
- `cp-ui`: `check:logic` 132 passed; lint 0 errors, 3 old warnings; `tsc -b` ok. `vite build` not run.
- Browser: headless Chrome 159, own vite server (5199, StrictMode on) and a mocked API (8099). Keys sent through CDP, except IME (a synthetic `isComposing` keydown, not a real input method). All stopped and removed.

## useDialogFocus: what was checked

| Case | Result |
|---|---|
| StrictMode double effect (dialog mounted on open) | ok: pushed, popped, pushed; focus on Cancel, opener remembered |
| Panel + delete dialog: Tab and Shift+Tab; Escape and Tab from `<body>` | ok: stays in the dialog, closes the dialog only |
| Held Escape (repeat) | ok: closes one layer |
| Delete pending: Tab, Escape, also from `<body>` | ok: nothing closes; focus on Cancel after the error |
| Confirm inside Shared variables, and inside the panel (Raw editor) | ok, from inside and from `<body>` |
| Opener gone (shared variable deleted) | ok: focus back in the outer dialog |
| Panel switch through the backdrop, then Tab and Escape | ok: no stale stack entry |
| ReferenceInput suggestions: Escape | ok: closes only the list; a second Escape does not close the panel |
| NewServiceMenu step change, Escape | ok: focus returns to "+ Add" |
| AccountMenu | no conflict by code reading: it is not in the stack, and modals cover it |
| Service panel treated as modal | correct: it has `aria-modal` and a full-page backdrop |
| Tab after a click on panel text | **regressed**, FR-1 |
| Focus on a control behind the modal | not trapped, FR-3 |
| IME Escape | closes, FR-4 |

## Prior findings

| Id | Status | Note |
|---|---|---|
| BB-1 | closed | `SECRET_INPUT_PROPS` on all six variable-editor fields, the settings text fields and the repo URL; DOM of the Edit input confirmed; source assertion added |
| BB-2 | closed | note ends after a later deployed deployment; residual FR-5 |
| BB-3 | closed | `LIMIT maxRows+1`; exactly `maxRows` rows is complete, one more is not; byte cap unchanged; rows sent asserted |
| BB-4 | closed | NULL on old rows, Down equals 00006, Up again identical |
| BB-5 | closed | all three places in CLAUDE.md |
| BB-6 | closed | closes, reloads, opens the service if it exists (code reading only) |
| BB-7 | closed | `"error"` key |
| PROD-1 | closed | `branch` passed to the second card (code reading only) |
| PROD-2 | closed | Save, Cancel and Escape return focus to Edit; notice has a fixed line |
| PROD-3 | closed | "MySQL" seen in the panel |
| PROD-4 | **not closed** | the reported row is unchanged, FR-2 |
| PROD-5 | closed | empty-state copy; migrated-data clause on Redis only |
| PROD-6 | closed | every node icon has a type label |
| VER-1 | closed | the `<body>` paths no longer escape; residual FR-3 |

No revealed secret was found in any attribute other than the Edit input's own value, in Variables and Connect with values revealed (DOM scan). Shared variables: code reading.

## New findings

[FR-1] severity: medium (Product / Staff), regression
where: `cp-ui/src/hooks/useDialogFocus.ts` `onStrayKey` + `handleKey` (Tab with focus on `<body>`)
problem: in the service panel, clicking any text, or deleting a variable row, puts focus on `<body>`. The next Tab now always jumps to the panel's first control, which is the red "Delete service" button. Before, the browser went on from the click or the removed row.
evidence: Settings, click the help text under Name, Tab: parent commit "Preview detection", 178be62 "Delete service". Delete a variable row, Tab: parent "Show ZEE" (the next row), 178be62 "Delete service".
fix: for Tab from `<body>`, do not `preventDefault`; let the browser move, then (`setTimeout` 0) if focus is not inside the topmost modal, focus its first item (last for Shift+Tab). Prototyped: both cases above match the parent again, and Tab from `<body>` in the delete dialog stays in the dialog. Shift+Tab and leaving to the browser's own UI were not tried.

[FR-2] severity: low (Product), PROD-4 still open
where: `cp-ui/src/lib/theme.ts` `clippedValue(true)`; Connect `MYSQL_URL`, revealed values in Variables and Shared variables
problem: PROD-4 was about `MYSQL_URL`, a secret row. It still scrolls without an ellipsis, so it looks complete while cut. Revealed values in Variables and Shared variables had an ellipsis before and lost it.
evidence: `MYSQL_URL` scrollWidth 634, clientWidth 316, `text-overflow: clip`, no title.
fix: add `textOverflow: "ellipsis"` to the secret branch and keep `overflowX: "auto"`. Checked in Chrome: the ellipsis shows and no title is needed. Update the check that asserts `undefined`.

[FR-3] severity: low (Staff), existed before
where: `useDialogFocus.ts` `stray`
problem: with focus on a page control behind the modal (e.g. tabbing in from the address bar), Tab walks the page behind and Escape does nothing.
evidence: panel open, focus set by script on "Back to projects": Tab to "Projects", Tab to "Account menu", Escape ignored.
fix: make the page behind `inert` while a modal is open, or treat everything as stray except surfaces marked as allowed (toast, suggestion card).

[FR-4] severity: low (Product), existed before
where: `useDialogFocus.ts` `handleKey`; `VariablesTab.tsx` inline Edit `onKeyDown`; `ReferenceInput.tsx`
problem: Escape that cancels an IME composition also closes the dialog or the inline Edit and drops the typed text.
evidence: synthetic Escape with `isComposing: true` in the Edit input closed it. Dialogs: code reading.
fix: return early when `isComposing` or `keyCode === 229` (`e.nativeEvent` in React handlers).

[FR-5] severity: low (Product)
where: `ServiceDetailsPanel.tsx` `onSlugRenamed` / `serviceName.ts` `noteRename`
problem: if the deployment list has not loaded (or failed) at the time of the rename, `knownDeployments` is empty. The old deployment then counts as newer and the "until then … answers at `<old>.internal`" note disappears although nothing was deployed.
evidence: `/deployments` answering 500, rename `web` to `webnew`, reopen with the list working: the note is gone.
fix: store the rename time and compare it with `createdAt` (server time where possible), or record "unknown" and take the first loaded list as the known one.

[FR-6] severity: low (Product), existed before
where: `ReferenceInput.tsx` `onKeyDown`, case "Tab"
problem: Tab that accepts a suggestion still bubbles to the dialog. When the value input is the last control (no variables yet, empty name), the value is completed and focus also jumps to "Delete service".
evidence: `${{shared.T` + Tab gives `${{shared.TOK}}` with focus on "Delete service".
fix: `e.stopPropagation()` when the suggestion is accepted.

[FR-7] severity: low (Product), existed before
where: `ProjectsPage.tsx` create dialog
problem: the input's `autoFocus` runs before the hook notes the opener, so focus falls to `<body>` on close.
evidence: New Project, Escape: active element `BODY`.
fix: replace `autoFocus` with `data-autofocus`.

## Verdicts

- **Security**: RESULT: CLEAN. BB-1 and BB-3 closed; no secret in a title; no leak in logs or tests.
- **Staff**: RESULT: CHANGES REQUESTED (medium 1: FR-1; low: FR-3). Backend part approved as is.
- **Product**: RESULT: CHANGES REQUESTED (medium 1: FR-1; low: FR-2, FR-4..7). FR-1 and FR-2 should go in the next fix round; the others can go to the backlog.

## Fix round (Engineer, 2027-01-01)

Commit `e986ec3`, `cp-ui/` only. Checked in headless Chrome with StrictMode on, own vite (5197) and mocked API (8197), all stopped. The same script ran before the fix (FR-1 to FR-7 each failed as reported) and after it (0 failures, no page errors).

| Id | Result |
|---|---|
| FR-1 | fixed: Tab and Shift+Tab from `<body>` are left to the browser; focus that lands outside the topmost modal is moved to its first (last) control. Help text: Tab "Preview detection", Shift+Tab the Name field; deleted row: "Show ZEE" / "Delete AAA". Tab after the last text, 45 Tabs and 45 Shift+Tabs stay in the panel. VER-1 table rerun, except the ones listed below |
| FR-2 | fixed: ellipsis and sideways scroll in Variables, Shared variables and `MYSQL_URL`; no title; the check now expects the ellipsis |
| FR-3 | fixed with the finding's second option, not `inert` (the panel's backdrop is a sibling that must stay clickable and looks up canvas nodes with `elementsFromPoint`): Tab and Escape from any control behind go to the topmost modal, except in surfaces marked `data-beside-modal` (toasts, suggestion card). The page behind is still not `inert`, so a script or the address bar can put focus there until the next Tab |
| FR-4 | fixed: `lib/ime.ts` `isImeKey` in the hook, inline Edit and ReferenceInput. Checked with a CDP composition, keyCode 229 and synthetic `isComposing` keys; no real input method |
| FR-5 | fixed: with a loaded list the known ids still decide (no clock skew); without one, `createdAt` is compared with the rename time on the browser's clock (the API sends no rename time), so a wrong local clock can still mislead that case |
| FR-6 | fixed: `stopPropagation` when Tab accepts |
| FR-7 | fixed: `data-autofocus`; focus returns to New Project |

Not rerun: ReferenceInput's second Escape. The marked-surface rule was tested on an injected element, not on a real toast or suggestion card. Not in the findings and not changed: Enter in the project name and service Rename fields also acts during an IME composition.
