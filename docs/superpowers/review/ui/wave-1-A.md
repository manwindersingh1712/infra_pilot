# UI redesign Wave 1, worker A (pages) record (2027-01-01)

Commit `e0940e5` "feat(ui): redesign projects, auth and landing pages", branch `worktree-agent-a5f87a639cea4d241`, on `go-migration` `cb42acc`.

## Built
- Projects: cards with a miniature of the real canvas (lazy, at most 4 requests at once, no polling), count, filter (from 6 projects), sort, empty, loading (after 200 ms) and error states. Creating a project opens it.
- Login and sign-up over `RunwayScene`; landing on `HorizonScene` with a sample-data product picture and four feature blocks.
- 404: Wave 0's page already matches the spec; unchanged.
- Fixed: F8 (dialog name), F9 (false claims; a check guards the removed words).

## Decisions and deviations
1. `commands` is passed to `AppShell` as section 9 asks. Until worker B's palette merges, Search and the shortcut on the projects page open nothing. Merge B before release.
2. A service dot is red only when the deployments list has fewer than 50 rows; otherwise an older live deployment could be hidden, so it stays grey. Services without a known state are grey.
3. The plane's entrance is done in `LandingPage` by finding `PLANE_PATH` in the scene, because `HorizonScene` is frozen.
4. Landing product picture uses the real `StatusBadge`, `TypeIcon` and logo, but its own node and log boxes: `ServiceNode` belongs to B and needs React Flow.
5. `projectInitial` is now used only by its test in `check-api-logic.ts`.
6. One service dragged very far away still squeezes the others into overlapping boxes in the miniature; the text has the right count.

## Requests for Wave 0 files
- `ui/Input` (and `Textarea`, `Select`): `invalid` adds `borderColor` over the `border` shorthand. React warns and leaves a wrong edge colour when the error clears. Worked around in `CreateProjectDialog`.
- `HorizonScene`: an entrance prop would replace deviation 3.

## Verification
Own vite on 5201, mocked API on 8201, headless Chrome, StrictMode, at 1280, 1440 and 1920 px, 960x540 (200 % of 1920), 1280x560 and reduced motion. lint 0 errors (3 earlier warnings), build ok, `check:logic` 149 passed, gitleaks clean, no hard-coded colours, test ids unchanged. Scripted flow: 26 of 27 passed in the last run; the one failure was the script sampling the plane's animation at a fixed time. Polling showed it running once per load, then stopping.

Not checked: a screen reader, Firefox, Safari, the session-expired notice in the browser, modifier-click on a card.

## Follow-up: blank miniatures (commit `b6651d9`, on `b776ad3`)
The first `projects-30-1440.png` showed "billing" and "billing 6" blank with a known count. The screenshot caught the miniature's 180 ms fade at opacity 0; the data and positions were fine, and every reproduced load ended with both drawn. The fade is gone, so the picture appears with the count. An empty project now shows a dashed outline; loading and failed stay the plain chart (spec 8.2). Services without a position are drawn at (0, 0), stacked, as the canvas draws them. `check:logic` 150 passed.
