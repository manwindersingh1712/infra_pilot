# UI redesign: Security + Staff + Product review

2027-01-01. Range `d99027b^..111c62b`, `cp-ui/` only, read at `go-migration` `1d736a4`. Review only, nothing that ships was changed.

## Verdict

**Approve with fixes.** No critical or high finding, and no secret leak. No flow I ran on both builds got worse, apart from UI-1 and UI-3. Fix UI-1 to UI-3 before the work is called done: UI-1 and UI-3 are made worse or introduced by the redesign, and UI-2 is older but leaves a variable in place while the UI says it saved.

Method: production builds of the new code and of `d99027b^`, side by side, in headless Chrome against a mock API with injectable delays and errors (ports 5405, 5406, 8405). "Older" means the old build does the same.

## Findings

CONFIRMED = seen in the browser. PLAUSIBLE = from the code only.

### Medium

**UI-1. The Delete key removes a connection behind an open panel or dialog.** CONFIRMED. `src/pages/ProjectCanvasPage.tsx:655` (`deleteKeyCode="Delete"`).
- Reproduce: select a connection (click it, or focus it and press Enter). Press ⌘K, type "postgres", Enter. The panel opens with the focus on "Close panel" and the connection stays selected. Press Delete: `DELETE /services/connections/c1` is sent, with no question and no undo. The same happens with the Shared variables dialog open and the focus on a button.
- React Flow listens on the document and ignores only text fields. The dialog case is older; the palette route to the panel is new. Opening a service with Enter on its node clears the selection and is safe; a click on the node should do the same (not tested).
- Fix: `deleteKeyCode={modalOpen ? null : "Delete"}` (panel, shared variables, arrange, create menu, palette), and clear the edge selection when a panel opens.

**UI-2. Raw editor: after a partly failed save, Save again never deletes the removed variables, and reports success.** CONFIRMED, older. `src/components/VariablesTab.tsx:378`, `:381-404`, `:218`.
- Reproduce: in the Raw editor delete one line and add another; Save and confirm; let the `DELETE` answer 500. The editor stays open, and its summary changes from "1 added, 1 removed" to "5 added". Save again: five `POST`s, no `DELETE`, the editor closes as saved. The variable the user removed is still stored and reaches the next deploy.
- Cause: the `finally` calls `loadEnvVars()`, which sets `revealed` to null, so `before` is `{}` and the diff has nothing to remove.
- Fix: keep the editor's own baseline (`rawBase`), set when it opens; after a failure fetch all values again and set the baseline from them.

**UI-3. A dragged service jumps back while its position is being saved, or later if the save failed.** CONFIRMED. `src/pages/ProjectCanvasPage.tsx:378`, `:447`.
- Reproduce: drag a node with `POST /position` slow, and let any status change arrive. The node goes back to its old place, then forward when the save answers (800 → 855 → 800 → 855). With a failed save the toast says "It will reset when you reload", but the node jumps back at the next status change.
- Status changes now reach the canvas by polling while something deploys, which is when this shows.
- Fix: write the new position into `services` before the request (optimistic). On failure put the old position back and say so, or keep it and keep the sentence true.

**UI-4. Unsaved Settings are lost without a question on browser Back and on reload.** CONFIRMED. `src/components/ServiceDetailsPanel.tsx:93`; there is no `beforeunload` or route blocker in `src/`.
- Reproduce: Projects → project → service → Settings, edit a field, browser Back: `/projects` opens, no dialog. A `beforeunload` event is not prevented either. Close, Escape, backdrop, tab, other service and palette do ask.
- The old UI had no guard at all, so this is a gap in the new promise, not a regression.
- Fix: a `beforeunload` listener while dirty. For Back, `useBlocker` needs a data router; otherwise push a history entry while dirty, or accept it and record the decision.

**UI-5. Variable edits are not guarded.** CONFIRMED, older. `src/components/ServiceDetailsPanel.tsx:93` (looks at Settings only).
- Reproduce: type in the Raw editor (or in New variable or Edit), then click another tab: the text is gone, no question. A pasted `.env` is the most expensive text to lose in this UI, and Settings next to it does ask.
- Fix: `onDirtyChange` on `VariablesTab` (raw text differs from its baseline, or an add or edit form has text) into the same guard.

**UI-6. Live logs keep the main thread busy once 5,000 lines are loaded.** CONFIRMED, older. `src/components/LogViewer.tsx:195` and the list above it.
- Measured main-thread time in 5 s with the buffer full (`MAX_LINES` 5,000): 1 line per second 1.4 s (old 1.6); 5 lines per second 5.0 s (old 5.1); 20 per second 5.0 s (old 5.0). A chatty app freezes the panel.
- Fix: `memo` on `LogLine` (the entries keep their identity), collect new lines for about 200 ms before setting state, and `content-visibility: auto` on rows or a window of rows.

**UI-7. "Empty service" is never placed: each one lands at (0, 0), on top of the one before.** CONFIRMED, older. `src/pages/ProjectCanvasPage.tsx:230` and `:292`.
- Reproduce: create two empty services. Requests: `POST /services`, `GET canvas`, and no `POST /position`. Both nodes are at 0, 0 and only one can be seen.
- Cause: `onCreated` and `onOpenSettings` each call `loadCanvasData(true)`; the second makes the first return null, so `handleServiceCreated` stops before placing the node.
- Fix: open Settings after `handleServiceCreated` has finished, or let a superseded background load still return its services.

### Low

**UI-8. Enter twice sends a new variable twice.** CONFIRMED, older. `VariablesTab.tsx:294`, `SharedVariablesDialog.tsx:85` (shared: PLAUSIBLE, same code). The form has no busy state. The POST is an upsert, so no data is harmed, but text typed while the request runs is cleared when it answers. Fix: a `saving` flag as in the Raw editor; same for Edit and Delete.

**UI-9. Deployment progress is not announced.** CONFIRMED. After Deploy no live region says Queued, Building, Online or Failed; the panel's status and the flight track are plain text and `role="img"`. Fix: one `sr-only` `role="status"` in the panel with the service status, changed only when the word changes.

**UI-10. The bundle grew by 100 kB (33 kB gzip).** CONFIRMED. JS 695.39 → 795.59 kB, gzip 226.44 → 259.44 kB; CSS 16.98 → 21.62 kB. One chunk, so the landing page loads React Flow too. `motion/react` (new; before only the small `motion` `animate`) is used for one slide, `ServiceDetailsPanel.tsx:2`. Fix: a CSS keyframe like `cp-rise`, or `m` with `LazyMotion`; lazy-load `ProjectCanvasPage`.

**UI-11. "Desktop required" is shown above the page, not instead of it.** CONFIRMED, older. `src/App.tsx:37`. Under 768 px the canvas is still mounted below, can be scrolled to and reached with Tab, and keeps polling. Fix: render one or the other, when the open 768 px decision is taken.

## Taste (optional)
- A database whose first deploy failed shows "Persistent volume"; the volume may not exist yet.
- "GitHub repo" accepts any public https Git host. Task 7 renames it.
- The canvas rail has two icons and no labels; a first-time user finds "Shared variables" only by hovering.

## What held
- **Flows, same requests as before:** canvas drag, connect by drag and suggestion card; create from repo with detection, image (bad reference refused), database (failed deploy, then only the deploy is retried), empty; deploy; convert with dry run; rename with 409 and `referencedBy`; delete a database with "keep data" (`purgeData=false`); session expiry (notice, storage cleared) and refresh 503 (session kept, Retry).
- **Also checked in the new build only:** sign up, sign in, create project, a connection deleted by its button, shared variable added, auto-arrange with its question, arrow-key move saved, Settings fields of app, image, empty and database services, field error focused, ⌘S. F1 to F10 of the spec were not checked one by one.
- **Better than before:** a real double click on Deploy sent two deployments, now one. Nothing moves on an idle canvas of 30 services (before: 20 endless animations). Focus goes to Add after a delete (before: lost).
- **Secrets:** nothing in the DOM, attributes, field values, `localStorage` or URL before Show; Show sends one key (`?reveal=true&keys=STRIPE_KEY`); closing the panel removes it. Copy on a masked Connect row fetches once and puts nothing in the DOM. No console output. No unlabelled control; every panel field but the service name has autocomplete and spellcheck off. The palette holds names and ids only and does not open over the panel. Both `target="_blank"` links have `rel="noopener noreferrer"`. No `dangerouslySetInnerHTML`.
- **State:** a late answer for the previous service is dropped; one failing miniature does not affect the projects page; the log stream closes with the panel.
- **Accessibility:** Tab stays in the panel, Escape returns to the node, Cancel has the focus in "Discard changes?". With reduced motion the plane is parked and nothing animates. 960 x 540 (1920 at 200 %) is usable.
- **Performance:** idle for 5 s with 8 and 30 services: no script, layout, request or animation. 35 projects: 12 canvas requests, only for visible cards. 10,000 log lines sent: 5,000 kept, filter answers in 0.27 s.
- **Product:** the screens I looked at (canvas, panel tabs, projects, landing) read as one product in the spec's style. The landing page's claims are true, also with production's shortened build log.

## Checks
| Check | Result |
|---|---|
| `npm run lint` | 0 errors, 2 warnings (older `exhaustive-deps`) |
| `npm run build` | built in 4.44 s |
| `npm run check:logic` | ok: 168 checks passed |

## Not checked
- A real screen reader, Firefox, Safari, Windows, a real backend, real SSE reconnects.
- A pixel comparison with `preview.html`; I compared with the spec text.
- Contrast by eye or tool: only the repo's own contrast check ran.
- In the browser: Replace / Keep on the suggestion card, deleting a database with its data, the Set Target port button, the contents of a downloaded log, `${{` autocomplete by keyboard, IME input.
- Overlapping deployment polls in the panel have no sequence number (`ServiceDetailsPanel.tsx`, `loadDeployments`). Chrome did not reorder them in my test; other browsers might (PLAUSIBLE, older).
- Keyboard: services cannot be connected without a mouse, as far as I saw; I did not test React Flow's own way.
