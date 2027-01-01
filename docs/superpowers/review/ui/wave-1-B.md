# UI redesign Wave 1, worker B: canvas, create menu, palette (2027-01-01)

Commit `c246cab` on branch `worktree-agent-a4caed63b133642ac`, rebased on `go-migration` `7e1b85d` (A, C and D merged).

## Built
- Canvas: dot and cross grid, compass, 240 px cards (host or type, status line, volume strip), `FlightPathEdge`, own controls with auto-arrange, off-screen note, skeleton, empty and error states, `SuggestionCard`, toasts through `useToast`.
- F5: `lib/canvasStatus.ts` `nodeView` (the spec's table). F6: statuses are read every 3 s only while a service of the project deploys and the tab is visible; once when the tab is shown again and when the create menu closes.
- New service menu: search, arrow keys, databases by name. Palette: `lib/commands.ts` `rankCommands`.
- Unsaved Settings: palette commands that leave the service or project go through the panel's "Discard changes?" guard.

## Also fixed
- StrictMode: a superseded load ended the loader early, so the canvas mounted empty and the first fit did nothing.
- The Delete key no longer removes a selected service from the screen. Arrow-key moves are saved. Enter opens a focused service.
- A service outside the newest 50 deployments is asked for on its own once, instead of showing a guessed status.

## Deviations
1. `NODE_WIDTH`/`NODE_HEIGHT` stay 200 x 90: assertions in the frozen `check-api-logic.ts` (`freeSlotNear`) contradict 240 x 142. The canvas uses `CARD_FOOTPRINT`.
2. `ServiceDetailsPanel.tsx` (D's file, allowed by the coordinator): optional `leaveRef`.
3. Paths attach to the facing sides of two cards, not always left and right.
4. Palette: also "Auto-arrange services…" (asks first); "Copy service ID of X" appears only in a search.
5. Hover and handle styles are in `canvas/CanvasStyles.tsx`, because `index.css` is frozen.
6. A queued deployment that already has an image reads "Deploying".

## Verification
Own vite (5202) and mocked API (8202), headless Chrome, StrictMode. The scripted walk and the guard script passed against the merged panel; idle for 5 s with nothing deploying: no script time, no layout, no style recalculation, no request, no animation. Viewed at 1280, 1440, 1920 and 960 x 540 (1920 at 200 %), and with reduced motion. lint 0 errors, build ok, `check:logic` 174 passed, gitleaks clean.

Open: before a fallback was added, the pan to an opened service was missed in 3 of about 40 automated runs on a heavily loaded machine; the cause was not found. The view is now checked after the animation and set if it is off; no miss since.

Not checked: a real screen reader, Firefox, Safari, a real API.
