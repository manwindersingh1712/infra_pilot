# Dashboard polish (`b4b4e6f` (squashed into `e673ec1`)): Product review

Reviewer: Product (code review of the diff and `ui-polish-audit.md`; the browser walk is the Verifier's). Read-only. Reference style requested by the user: Supabase / Railway / Fly.io consoles ("look like enterprise software").

## Overall judgement
The direction is right and the commit moves the dashboard clearly toward a developer-platform console: one dark neutral base (`#0a0a0a` / `#111113` / `#18181b`), 1px borders, one accent, solid instead of gradient buttons, no glows or emoji tiles, a breadcrumb ("Projects / <name>"), skeleton and spinner loading states, an error card with Retry + "Back to projects". That is the Supabase/Railway vocabulary. The accessibility work (real forms, focus ring, WAI-ARIA tabs, dialog focus handling, links for project cards, reduced motion, AA contrast for secondary text) is what separates "enterprise" from "demo" and is the strongest part. The token module (`lib/theme.ts`) is small, sensible and tested.

What still reads as unfinished is inconsistency between the polished screens (auth, project list, canvas chrome, panel shell) and the un-migrated ones the user spends most time in (Settings, Variables, Connect, New menu, status colours). Until those adopt the tokens the console will look like two products. That is the main next step, not more restyling of the screens already done.

## UI contract / behaviour
No API calls or response handling changed (App.tsx auth handlers, `readSessionNotice`, `humanizeApiError` paths are the same). Sign-in/up texts are unchanged ("Sign in", "Enter your email and password to access your account", "Create account", "Don't have an account? Sign up", error strings).

## Findings

[PROD-1] severity: low (accepted)
where: Sign-in page, removed "Forgot password?" link
problem: none for users: the link was `href="#"` and did nothing (there is no reset flow in the API). A dead link is worse than none. Accepted.
fix: when a reset flow exists (backlog), add the link back. Release note not needed.

[PROD-2] severity: medium
where: `index.css` `input:focus, select:focus, textarea:focus { border-color: … !important }`
problem: the `!important` focus border overrides the red error border of an invalid field while it has focus. Settings focuses the field that failed (`fieldError` effect scrolls and focuses it) and the Name field focuses on typing, so exactly when the user is looking at an error, its red border turns purple. A regression from the pre-polish state (inline red border won).
fix: `input:not([aria-invalid="true"]):focus, …` (the Settings fields, the Name field and NewServiceMenu's repo field already set `aria-invalid`), or give `[aria-invalid="true"]` its own `!important` danger border.

[PROD-3] severity: medium
where: Service panel, `useDialogFocus` Escape (`ServiceDetailsPanel.tsx:584`)
problem: Escape now closes the whole panel from any control inside it, including a Settings input with unsaved changes; the edits are dropped without a word. Escape is a key users press in inputs to dismiss browser autocomplete or to "cancel" typing. Backdrop click already had this risk, but Escape makes it much easier to hit. Supabase/Railway either keep the side panel open on Escape inside a dirty form or ask "Discard changes?".
fix: when Settings is dirty, Escape (and the backdrop) first asks "Discard unsaved changes?" (or simply ignore Escape while focus is in a dirty form's input). Minimum: ignore Escape whose target is an `input`/`textarea`/`select` with a changed value.

[PROD-4] severity: low
where: `ProjectsPage.tsx:430` monogram tile
problem: `project.name.trim().charAt(0)` splits a surrogate pair: a project named with a leading emoji shows a broken glyph (). Non-Latin first letters are fine.
fix: `Array.from(project.name.trim())[0] ?? "P"` (uppercase is already done by `textTransform`).

[PROD-5] severity: low
where: Sign-in session notice, `AuthNotice tone="warning"`
problem: the "session ended" notice is now amber (warning). It is informational, not a problem the user caused; amber next to an empty form reads as an error. Fly/Supabase use a neutral/info banner for "You have been signed out".
fix: `tone="info"` (`noticeStyle("info")` exists; widen `AuthNotice`'s tone type).

[PROD-6] severity: low
where: two visual languages side by side (Settings / Variables / Connect / New menu / DetectCard / DeleteServiceDialog still on literal hexes, `#6b7280` and their own buttons)
problem: inside one panel the shell and tabs use the new tokens and the tab bodies the old palette (e.g. Settings section titles `#9ca3af`, sticky bar `#0a0a0a` vs panel `color.surface`); buttons differ in padding and radius between the panel header and the tab bodies. This is the deferred D1/D2 and is the biggest remaining "not enterprise" signal.
fix: see next steps 1-2.

## Prioritised next steps (deferred items)
1. **Tokens in the tab bodies (D1/D2)**: Settings, Variables, Connect, NewServiceMenu, DetectCard, ConvertBanner, DeleteServiceDialog adopt `color`/`inputStyle`/`buttonStyle`/`noticeStyle`; `#6b7280` → `color.textSubtle`. Do it right after P2-4/P2-6 land in those files (each P2 task that touches a tab migrates that tab, so there is no separate conflict-prone pass). Include PROD-2/PROD-3 fixes in the same UI round.
2. **One `StatusBadge` (D5)**: queued/building/deploying/deployed/failed/stopped with the token colours, used by ServiceNode, the deployments list and DeploymentStageTracker. Status is the most-read element of a deploy console; three greens today undercut trust more than any other visual detail.
3. **Monospace for machine values (D6)**: service ids, deployment ids, commit SHAs, `<slug>.internal`, public URLs, env keys, image names in `font.mono`, with a copy button on ids/domains/URLs (Railway/Fly pattern). Cheap and immediately "console-like".
4. **Dialog focus in NewServiceMenu and DeleteServiceDialog (D3)** with `useDialogFocus`: consistency with the panel (keyboard users hit these on every create/delete).
5. **Account menu (D4)**: merge the two copies into one `AccountMenu`, menu roles and arrow keys, and show the user's initial/email instead of the fixed "U" (visible on every page).
6. **Canvas empty state (D7)**: a centred "Deploy your first service" card with Repository / Database actions, coordinated with Part 2 canvas suggestions.
7. Later: LogViewer `role="log"`/`aria-pressed` (D8), code-split React Flow (D10), mobile overlay (D9).

## Release-note lines
- "Refreshed dashboard: calmer dark console style, keyboard navigation (visible focus, arrow keys in service tabs, Escape closes panels and dialogs), loading skeletons, and a breadcrumb on the project page."
- "Sign-in and sign-up now submit with Enter and work with password managers."

## Verdict
The commit is a clear improvement and matches the requested reference style for the screens it covers; nothing user-facing is lost (the removed link was dead). PROD-2 and PROD-3 are small regressions to fix in the next UI round (before the next push of UI work is shown to users), not blockers for the commit already on the branch.

RESULT: APPROVE (with PROD-2 and PROD-3 to fix in the next UI round; PROD-4/5 low; PROD-6 = next steps 1-2)

## Browser walk additions (Verifier, 2027-01-01, p2-walk-20270101-verifier.md)
- UI-2: the Add menu opens at the top centre of the canvas, not under "+ Add".
- UI-3: a newly created service is placed off-screen (needs Fit View).
- UI-4: after a cosmetic rename the idle Name help says "a rename changes it on the next deploy" (true in general; consider "stays" wording while the slug is unchanged).
- UI-5: Connect tab HOST shows `svc-<id>` (P2-5 moves it to `<slug>.internal`); the type label "Nodejs" is not properly cased.
- UI-1 (tab title "cp-ui") is fixed in the polish fix round.
