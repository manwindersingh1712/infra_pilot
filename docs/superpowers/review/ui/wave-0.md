# UI redesign Wave 0 record (2027-01-01)

Commit `8df9717` "feat(ui): redesign foundation, aviation identity and app shell", branch `worktree-agent-a83f6e2c5394b36f1`, on `go-migration` `97b8779`.

## Built
Tokens (`theme.ts`, `--cp-*` in `index.css`), `components/ui/*`, `components/brand/*`, `AppShell`, `AccountMenu` on `Menu`, `TypeIcon` for every type, `AuthPages`/`NotFoundPage`, Wave 1 seams, `scripts/checks/*`, favicons. New assets replace `logo.svg` (unknown licence) and the empty `vite.svg`/`react.svg`; the unused `App.css` is gone.

## Deviations from the spec
1. Search and the ⌘K shortcut appear only when a page passes `commands`. No page does in Wave 0, so there is no dead button over the palette stub.
2. Small edits outside the owned files: `ProjectsPage` (New project moved from the removed header to the title row; dark ink on accent buttons; project-name field uses `Input` with `onEnter`), `ServiceSettingsTab` (composition guard on Rename). The last two are the coordinator's IME request.
3. `CanvasRoute` gives `ProjectCanvasPage` `key={projectId}`: the new project menu goes canvas to canvas, and the open panel would otherwise follow.
4. `AuthPages` moved as is, but with the `Logo` lockup in place of image plus text.
5. `Menu` items also take `current` and `separator`, `Menu` takes `header`, `width` and `onOpen`; `Dialog` takes `describedBy`, `closeButton`, `testId`; added `SkeletonGroup` and `buttonLinkProps`.
6. Runway scene: hangars, terminal and control tower replace the preview's hills (the spec forbids mountains).
7. `StatusBadge` pills are in sentence case ("Deployed", "Removed"); the API's words are unchanged.
8. The "Shared variables" button on the canvas stays next to the new rail item until worker B removes it.
9. `ConfirmDialog` passes its test id through `Dialog` (`testId="confirm-dialog"`), so a text search for `data-testid="confirm-dialog"` no longer finds it; the DOM attribute is the same.

## Verification
Own vite on 18173 with a mocked API on 18099, headless Chrome, StrictMode. No console errors or warnings on any screen.
- 53 scripted checks of the primitives passed: menu keys and type-ahead, nested menu/confirm/dialog with Escape and Tab, menu and confirm inside a transformed modal panel, toasts (limit, pause on hover, Escape in a toast leaves the panel), tabs, tooltip delay, composition Enter, reduced motion. One further assertion had a wrong expected count in the script (it ignored clicks on the trigger itself); the behaviour is right.
- App flows: composition Enter in the project-name and Rename fields sends nothing and plain Enter sends once; project switch; shared-variable delete confirm and focus return; sign-out.
- lint 0 errors (3 warnings that were there before), build ok, `check:logic` 140 passed, gitleaks clean.
- Screenshots were taken before the final rebase, which brought in no `cp-ui` change.

Not checked: a real screen reader, Firefox, Safari, 200 % zoom (at 200 % a 1440 px window is 720 px wide and gets the existing "Desktop required" screen).

## Left for Wave 1
Purple or old greys remain in landing (A), canvas edges, nodes and dots (B), Settings input edges below 3:1 and DetectCard/ConvertBanner (C), and the panel, Deploy button, stage tracker, logs and delete dialog (D).
