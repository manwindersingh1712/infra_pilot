# UI redesign: consistency pass

2027-01-01. Commit `3d57a65` "refactor(ui): redesign consistency pass" on be79b0a (60 files, +489 −774), not pushed. This record is uncommitted.

## Known items
1. **Field borders**: `Input`, `Textarea`, `Select` always set the full `border`; the workers' workarounds are gone. Checked: blue on focus, red when invalid, back to normal after a discard, no React warning. `Select` takes `width`/`maxWidth` (the chevron of the 220 px Restart policy select sat at the far right).
2. **CopyButton** `ariaLabel`: Connect rows are "Copy reference to X" and "Copy value of X". The width does not change on "Copied"; a failure is announced. A secret is still fetched with one reveal per copy and stays masked.
3. **HorizonScene** `entrance`; `LandingPage` no longer looks for the plane by its path.
4. **freeSlotNear** uses `CARD_FOOTPRINT` only; `NODE_WIDTH`/`NODE_HEIGHT` are gone and the assertions follow the new grid.
5. **CanvasStyles.tsx** moved to `index.css`. Computed styles before and after are equal except the node cursor: it was "grab" because React Flow's rule won, now "pointer" as intended.
6. **One wording**: `serviceStatus` serves panel and canvas ("Online · deploying"); a test compares both for every state. Built and queued reads "Deploying" in the card too, as on the track.
7. **Removed**: old `Toast`, `CanvasStyles`, `Delayed`, `settings/styles.ts`, `logo.svg`, `buttonStyle`, and helpers nothing used (`deploymentBadge`, `nodeStatus`, `nextFocusIndex`, `hasTypeIcon`, `projectInitial`, `isPureReference`, `copyButtonLabel`). No purple was left. The React Flow attribution stays.
8. **Walk**: below.
9. **Room for Plan 5 Task 7** (nothing built): `NewServiceMenu` `ROWS` takes a new first item and its card is 440 px (520 for detection); `SourceSection` `card` slot; second line of `DeploymentTitle`; `AccountMenu` `extraItems`.

## Found while walking, fixed
- The panel itself could scroll and hide its header: the hidden status text in `CopyButton` escaped the tab body. Scrolling boxes are positioned now.
- Toasts covered "Delete service" and "Save" in the panel. They moved to the bottom left, beside the canvas controls. **This departs from the spec** ("bottom right", 7): CTO to confirm.
- After a delete the keyboard focus was lost (its node is gone): it goes to Add.
- `DeleteServiceDialog` is the shared `Dialog` now (same layout, backdrop and focus rules as the others); arming, choices and test ids are unchanged.
- One padding for all panel tabs, one dashed empty state, one mask (dots), one skeleton delay, one Cancel style per place, one radius per kind of surface, kebabs named "More actions for X", "Sign out" in the projects palette too.

## Checked
Own vite (5305) and mock API (8305), headless Chrome, StrictMode. All screens at 1280, 1440 and 1920 px and at 960 x 540 (1920 px at 200 %; its walk could not open the variables/settings error, empty variables and empty logs states, which were seen at 1440); 1440 px with reduced motion. The 1280, 1920 and reduced-motion walks ran before the last small fixes (toast place, panel scrolling); 1440 was walked again after them.
- Keyboard: node to panel, palette, menus, New service, Shared variables, Auto-arrange and delete all return the focus.
- Delete, normal and reduced motion: cancel, Escape with the edit kept, failure, success, database with arming; `purgeData` false for the app, true for the database. "Keep data volume" was not clicked.
- Unsaved changes: close, Escape, tab, another service, palette project, palette sign-out; cancel keeps the edit, discard goes on.
- Something moves only in the deploying mock; with reduced motion nothing moves.
- Every test id is kept. No console error or React warning.

| Check | Last line |
|---|---|
| `npm run lint` | 2 problems (0 errors, 2 warnings): the two older `exhaustive-deps` in `ServiceDetailsPanel` |
| `npm run build` | built in 14.94s (the older chunk-size note stays) |
| `npm run check:logic` | ok: 168 checks passed (174 before: 7 tested removed helpers or were merged, 1 new) |
| gitleaks, this commit | no leaks found |
| colour search | only the two fallbacks in `index.css` (first paint, before the script sets the variables) |

## Left
- A 1440 px window at 200 % zoom is 720 px wide and gets "Desktop required" (limit 768 px). That is an accessibility gap, and a product decision.
- "GitHub repo" keeps its name until Task 7 adds "GitHub repository".
- The two lint warnings and the chunk size: older, not visual.

## Not checked
A real screen reader, Firefox, Safari, a real backend, Windows or Linux fonts.

## Replacement for CLAUDE.md "UI Architecture"

`````markdown
## UI Architecture

- **React 19** with **Vite** (no CRA)
- **React Router v7** for routing
- **@xyflow/react** (React Flow) for the interactive canvas showing service topology
- **EventSource (SSE)** for real-time log streaming (`src/hooks/useLogs.ts`, pure helpers in `src/lib/logStream.ts`)
- **Look ("night flight", redesign spec `docs/superpowers/plans/2027-01-01-ui-railway-style.md`; built in Waves 0 and 1 and a consistency pass, records in `docs/superpowers/review/ui/`):** dark only, one cyan accent that means interactive or selected (never a status), status colours always with their word. Technical words stay primary; aviation wording only from the spec's section 1 list. Illustrations live in empty states, auth and landing; a plane moves only while something deploys (the landing page's flies to its place once). One wording per state, from `serviceStatus` and `cardStatus` in `src/lib/deployStage.ts`: the panel header, canvas nodes and cards never word a status themselves.
- **Inline styles only** — no Tailwind, no CSS-in-JS library. Components are styled via `style={{...}}` objects on the tokens of `src/lib/theme.ts` (colours, space, radius, type, `control` heights, `shadow`, `motion`, `z` layers); no hex or rgba outside `theme.ts`, `TypeIcon` and brand artwork. `src/index.css` has the global rules plus the `cp-*` classes for what inline styles cannot do (hover, pressed, media queries, keyframes); it reads the tokens as `--cp-*` variables (`cssVars()`, set by `main.tsx`). Text on accent is `accentInk`, never white; text on `dangerSolid` is `dangerInk`. Radii: controls `radius.lg` (8), cards `radius.card` (10), dialogs, panel and nodes `radius.xl` (12). Panel tab bodies use `layout.panelBody`, labels and help `labelStyle` and `helpStyle`. `scripts/checks/foundation.ts` checks the contrast of every pair.
- **Shared primitives** (`src/components/ui/`): `Button`, `IconButton` (required `label`, also the tooltip), `Input`/`Textarea`/`Select`, `Field`, `Card`, `Tabs`/`TabPanel`, `Segmented`, `Badge`, `Menu`, `Tooltip`, `Dialog`, `ToastProvider`/`useToast`, `Skeleton`, `EmptyState`/`ErrorState` (`states.tsx`), `Kbd`, `CopyButton`, `buttonLinkProps`. Use them instead of new styled tags, except fields that may hold a secret: those stay native tags with `inputStyle` and `SECRET_INPUT_PROPS`. `Input`'s `onEnter` ignores the Enter of an input method composition (`lib/ime.ts`); own key handlers check `isImeKey`. Modals use `useDialogFocus` (`Dialog` does); a surface shown beside a modal (menu, toast) carries `data-beside-modal`. Toasts sit bottom left, beside the canvas controls, so they never cover the panel's Save and Delete service buttons; no final period in a title. `Dialog busy` keeps it open and holds the focus during a request. `CopyButton ariaLabel` names a button whose visible label is only "Copy". `EmptyState boxed` is the dashed box inside a panel or dialog; `SkeletonGroup` appears after 200 ms. A scrolling box is `position: relative` (else an `.sr-only` text inside makes the clipped box around it scroll). Cancel is `secondary` in dialogs and menus, `ghost` in inline forms.
- **Brand** (`src/components/brand/`): `Logo` (Wing stack mark and lockup), `PlaneGlyph`/`PlaneShape`, `EmptyArt`, `HorizonScene` (`entrance`: the plane flies in once), `RunwayScene` and the icon set `icons.tsx`. All original drawings (GitHub's mark excepted); add icons there. Favicons are in `public/`.
- **`AppShell`** (`src/components/AppShell.tsx`) frames every signed-in page: top bar (mark, project menu, Search when the page passes `commands`, `AccountMenu`), icon rail, and the page inside its inset `<main>`. It owns sign-out, ⌘K / Ctrl+K and the one `CommandPalette`. ⌘K does not open over a modal or the service panel (unsaved edits).
- Motion: CSS transitions and keyframes on `transform` and `opacity` only (the `motion` library is used only by `ServiceDetailsPanel`, for its slide); SVG `animateMotion` and `motion` must check `usePrefersReducedMotion()`.
- Windows under 768 px are shown a "Desktop required" screen (also a 1440 px window at 200 % zoom)
- Unsaved Settings edits: whatever leaves them (close, Escape, backdrop, tab, another service, palette, sign-out) goes through the panel's "Discard changes?" guard (`leaveRef` for the page).
- Canvas: new services take the first free place by `freeSlotNear` (`src/lib/canvasLayout.ts`, `CARD_FOOTPRINT`); node, handle and edge hover rules are in `index.css`. Keep the React Flow attribution.
- UI logic checks (`npm run check:logic`): `scripts/check-api-logic.ts` and the files it imports from `scripts/checks/` (`harness.ts` has `check()`).
- Variables tab (`src/components/VariablesTab.tsx`, Plan 4 P2-6): a table (masked until Show, which reveals that one key with `?reveal=true&keys=KEY`; a pure reference is shown as written; every row warns about an unknown reference, from the `references` names while masked), an add row whose value input (`ReferenceInput`) completes `${{` over `shared` and the project's slugs, then their keys, (leaving out the service being edited; Tab accepts only a complete reference, else focus moves on) with hints for unknown and malformed references, and a Raw editor (the only full reveal) (`KEY=VALUE` lines; saving sets changed keys and deletes removed ones; a managed database's generated password is never shown or touched). Shared variables: `SharedVariablesDialog`, opened from the canvas.
- New service menu (`src/components/NewServiceMenu.tsx`, Plan 4 Task 12 and P2-7; design tokens from `src/lib/theme.ts`, `useDialogFocus`): GitHub repo (create, then the detect card), Docker image (client check in `src/lib/imageRef.ts`, then create and deploy), Database (create and deploy), Empty service (create, then its Settings open). An image service's Settings show the Image field instead of the repo, detection and build sections (no start command); an empty service's Settings show a "no source yet" note and may save without a repo. Confirmations use `src/components/ConfirmDialog.tsx` (never `window.confirm`); the canvas suggestion card asks Replace / Keep (focus on Keep) only when the key holds another value.

Routes:
- `/` → Landing page (or redirects to `/projects` if authenticated)
- `/login`, `/signup` → Auth pages
- `/projects` → Project list (protected)
- `/projects/:projectId` → Canvas view with service topology (protected)
- anything else → `NotFoundPage`

Auth: the access token (15 min) is in `localStorage` `cp_token`, the refresh token in `cp_refresh`. The signed-in email (display only, for the header `AccountMenu`) is in `cp_user_email`, set at login/register and removed with the session. Status colours come from one `StatusBadge` component (theme tokens). `src/lib/api.ts` refreshes once on a 401 (`src/lib/refresh.ts`; cross-tab Web Lock `cp-refresh`, with the localStorage lock `cp_refresh_lock` as the fallback). Only a rejected refresh ends the session; a 429, 5xx or network error keeps it and the request fails with 503 `refresh_unavailable`.
`````
