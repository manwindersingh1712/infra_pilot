# UI polish audit (cp-ui), 2027-01-01

Scope: the logged-in dashboard (auth pages, project list, project canvas, service panel and its tabs, dialogs, logs). Landing page excluded. Visual direction (from the user): a calm, dark developer-platform console: neutral surfaces, 1px borders, one accent colour, clear type hierarchy, visible focus rings, polished loading/empty/error states. Line numbers refer to the tree before the polish commit (base `f76872a`).

Ranked by user impact. **Done** = fixed in the polish commit; **Deferred** = left, with the reason.

## High impact

| # | Problem | Where | Status |
|---|---|---|---|
| H1 | No shared design tokens: ~80 literal `#9ca3af`, 34 `#e5e7eb`, 32 `#8b5cf6`, gradients and `system-ui` stacks repeated per component; three different "dark" page backgrounds (`#0a0a0a`, `#111111`, `#1a1a2e` gradient). | all of `src/pages`, `src/components` | **Done (foundation)**: `src/lib/theme.ts` (colour, spacing, radii, font sizes, fonts, `inputStyle`, `labelStyle`, `buttonStyle(primary/secondary/danger)`, `noticeStyle(error/warning/info)`), adopted in the code touched here. Remaining components migrate as they are edited (see Deferred D1). |
| H2 | No visible keyboard focus anywhere; inputs set `outline: none` inline (`App.tsx:275,314,…`). | `App.tsx`, `ProjectsPage.tsx`, settings inputs | **Done**: global `:focus-visible` ring (`index.css`) that overrides inline `outline: none`; focused inputs get an accent border. |
| H3 | Service panel tabs: `role="tab"` without `aria-controls`, no `tabpanel`, every tab in the Tab order, no arrow keys. | `ServiceDetailsPanel.tsx:890-922` | **Done**: WAI-ARIA tabs (roving `tabIndex`, ArrowLeft/Right/Home/End via the pure `tabKeyTarget`, `aria-controls`/`aria-labelledby`, `role="tabpanel"`); quieter underline style instead of a tinted block. |
| H4 | Service panel is a modal surface (backdrop blocks the page) but is not a dialog: no Escape, focus stays on the canvas behind it, no focus return. | `ServiceDetailsPanel.tsx:781` | **Done**: `role="dialog" aria-modal aria-labelledby`, `useDialogFocus` (focus into the panel, Tab trap, Escape closes, focus returns to the opener; yields to a nested modal such as the delete dialog). |
| H5 | Create-project modal: no dialog role, no Escape, no focus trap or return. | `ProjectsPage.tsx:523-` | **Done** (same hook). |
| H6 | Project cards are clickable `div`s: unreachable by keyboard, no open-in-new-tab. | `ProjectsPage.tsx:372-436` | **Done**: real links (`<a href>`, client navigation on plain click, modifier clicks open a tab). |
| H7 | Account menu triggers are clickable `div`s (no keyboard, no `aria-expanded`). | `ProjectsPage.tsx:183`, `ProjectCanvasPage.tsx` | **Done**: `role="button"`, `tabIndex`, Enter/Space/Escape, `aria-haspopup`/`aria-expanded`. Deferred: the menu items have no menu roles or arrow keys (D4). |
| H8 | Sign-in/up forms: not `<form>`s, so Enter does not submit; labels not tied to inputs; no `autocomplete`; error not announced; a dead "Forgot password?" link (`href="#"`); clicking the logo on sign-in reloads the page. 700 lines of duplicated inline styles. | `App.tsx:106-758` | **Done**: shared `AuthLayout`/`AuthField`/`AuthNotice`/`AuthSubmit`, `<form onSubmit>`, `htmlFor`/`id`, `autocomplete`, `role="alert"`, dead link removed, logo links home. App.tsx 836 → 385 lines. Behaviour and API calls unchanged. |

## Medium impact

| # | Problem | Where | Status |
|---|---|---|---|
| M1 | Contrast: `#6b7280` secondary text on `#0a0a0a` is about 4.1:1 (below AA 4.5:1); accent `#8b5cf6` used as text is about 4.4:1. | ServiceNode, DeploymentStageTracker, LogViewer, ServiceDetailsPanel, canvas, projects | **Done** for `#6b7280` in those files (→ `#8b8b94`, 5.6:1); tokens add `accentText` (`#c4b5fd`) for accent-coloured text. Deferred in ServiceSettingsTab and NewServiceMenu (D2). |
| M2 | Loading states are bare text ("Loading projects...", "Loading canvas...") with no `role="status"`. | `ProjectsPage.tsx:87`, `ProjectCanvasPage.tsx:308` | **Done**: project list skeleton grid (pulsing, honours reduced motion) and canvas spinner, both `role="status"`. |
| M3 | Canvas load error is a red "Error: …" line with a gradient Retry and no way back. | `ProjectCanvasPage.tsx:324-351` | **Done**: error card with title, `role="alert"` notice, Retry + "Back to projects". |
| M4 | Heavy decoration unlike a console: radial purple glows + gradient canvas background, purple dot grid, blurred header, gradient buttons with glow hover, gradient emoji folder tiles, 32px page title. | `ProjectCanvasPage.tsx:358-385`, `ProjectsPage.tsx` | **Done**: flat `#0a0a0a` canvas with a neutral dot grid, bordered header, solid accent buttons, monogram project tiles, 24px title with a divider, cards with border-only hover (no lift). |
| M5 | No breadcrumb: the canvas header shows only "←" (no accessible name) and the project name. | `ProjectCanvasPage.tsx:394-421` | **Done**: "Projects / <name>" breadcrumb (`nav aria-label="Breadcrumb"`, `aria-current`), back button labelled. |
| M6 | Body background `#f3f4f6` (light) and dark text in `index.css` while every page is dark: white flash before paint, light native controls. | `index.css:16-17` | **Done**: dark base and `color-scheme: dark`. |
| M7 | No `prefers-reduced-motion` handling (panel slide, spinners, motion toasts). | global | **Done** (CSS rule; `motion` toasts still animate 0.2 s, acceptable). |

## Low impact / deferred

| # | Problem | Why deferred |
|---|---|---|
| D1 | The rest of the components still use literal colours and their own button/input styles (ServiceSettingsTab, NewServiceMenu, DetectCard, ConvertBanner, DeleteServiceDialog, LogViewer, DeploymentStageTracker, ServiceNode). | Plan 4 Part 2 is changing the Settings, Variables, Connect tabs, New menu and canvas nodes in parallel; migrating them now would conflict. Adopt `lib/theme.ts` when those land. |
| D2 | `#6b7280` contrast and literal hexes remain in ServiceSettingsTab and NewServiceMenu. | Same reason (parallel edits). One-line `sed` later. |
| D3 | NewServiceMenu dialog has Escape but no focus trap/return and no `aria-modal`; DeleteServiceDialog listens for Escape on `document` but has no Tab trap. | NewServiceMenu is under active change; `useDialogFocus` is ready to adopt there and in DeleteServiceDialog (its `onKeyDown` already yields to nested modals). |
| D4 | Account dropdowns: items lack `role="menu"`/`menuitem`, arrow keys and focus on open; the avatar shows a fixed "U". | Needs a small shared menu component; the two dropdowns are copies (ProjectsPage, ProjectCanvasPage) that should be merged into one `AccountMenu` first. |
| D5 | Status colours differ between ServiceNode, DeploymentStageTracker and the deployments list (several greens/reds/ambers); no single status-badge component. | Touches ServiceNode (canvas suggestions work in progress). Tokens (`success`, `warning`, `danger`, `info` + `*Soft`) are ready for a shared `StatusBadge`. |
| D6 | Ids, domains, env keys are not consistently monospace; no small-caps section labels in the panel. | Lives mostly in the Variables/Connect/Settings tabs being rebuilt; `font.mono` exists. |
| D7 | Canvas empty state (a project with no services) relies on the New button only. | Canvas suggestions (Part 2) are adding guidance there. |
| D8 | LogViewer: the line list has no `role="log"`; filter buttons in the "Log view" group do not expose `aria-pressed`. | Small, but LogViewer behaviour is covered by careful SSE logic; left for a follow-up with a browser check. |
| D9 | Mobile "Desktop Required" overlay renders on top of the routes instead of replacing them (both are in the DOM). | Behavioural; out of scope for a styling pass. |
| D10 | Bundle is 650 kB (one chunk; Vite warns). | Code-splitting the canvas (React Flow) is a build change, not polish. |

## Checks

- `npm run check:logic`: `tabKeyTarget`, `buttonStyle`, `noticeStyle` covered.
- `npm run lint` (0 errors), `npm run build`.
