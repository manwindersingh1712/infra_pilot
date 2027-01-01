# UI redesign: Railway-style layout, aviation identity

Status: **approved by the user on 2027-01-01** (look as in the preview, logo A "Wing stack", Delete service moves to a danger zone at the bottom of Settings, dark theme only). Build in progress: Wave 0, then Wave 1. Preview: `docs/superpowers/plans/ui-assets/preview.html` (open it in a browser). Where the preview and this text disagree, this text wins. Base: `go-migration` at `b824d5a` (UI code as of `178be62`).

**Goal.** Railway's layout, density and interaction patterns, with Infra Pilot's own aviation identity. Only features the API supports today.

**Limits.** No Railway logo, name, illustration, icon, font file, copy or source. React 19, inline styles on `theme.ts` tokens (CLAUDE.md), no new runtime dependency. Existing behaviour, accessibility, secret masking, `check:logic` and every `data-testid` stay.

## 1. Theme concept: night flight

Infra Pilot is the flight deck for your infrastructure. The UI is a calm night sky: deep blue-black surfaces, one instrument-cyan accent, and a thin line of dawn that appears only in illustrations. The canvas is a navigation chart, connections are flight paths, and a small plane moves only while something is really deploying. Product screens stay quiet; large illustration is kept for pages where nobody is working on something urgent. If a detail looks like a toy, remove it.

| Place | Treatment | Motion |
|---|---|---|
| Canvas background | dots every 24 px, small crosses every 120 px, one faint compass ring bottom right | none |
| Connections | dashed curved flight paths | plane along the path while either end deploys |
| Deployment card | flight track: four waypoints, plane at the current one | plane moves once when the stage changes |
| Projects cards | miniature of the project's real canvas | none |
| Empty states, 404 | small line drawing with the plane | none |
| Login, sign-up | runway at dusk behind a plain card | none |
| Landing | horizon from altitude, wing in the foreground | one 1.2 s entrance of the plane |
| Full-page loading | the mark with a 2-stop cyan line under it, text "Loading project…" | line sweeps, only while loading |
| First successful deploy seen live | the track turns green, plane reaches "Live" | once, 600 ms |
| Logo, favicon, focus ring, active tab | mark and accent colour | none |

**Never** in: error text, destructive dialogs, form labels, log lines, settings help, status words, badges, API values, toasts about failures. No gauges or dials that imply a metric. No clouds, stars or planes behind text in the working screens. No sound. No emoji (remove today's 📁 🚀 💻 ⚡ 📦 ⚛️).

**Vocabulary rule.** Technical words stay primary: Deploy, Building, Failed, Logs, Variables, Delete. Aviation wording is a second sentence or a tagline only, and the screen must make sense with it removed. Allowed list (add to it only through the brand owner):

| Where | Text |
|---|---|
| Canvas empty | "Deploy your first service" / "Add a repository, a Docker image or a database. Clear skies so far." |
| Projects empty | "No projects yet" / "Create a project to plan your first flight." |
| 404 | "Page not found" / "This address is not on the chart." |
| Landing tagline | "Your infrastructure, on one flight deck." |

Not allowed: "Cleared for takeoff" for Deploy, "Landed" for Live, "Crashed", "Turbulence", "Mayday", "Grounded".

## 2. Logo

| | Concept | For | Against |
|---|---|---|---|
| **A** | **Wing stack (recommended)**: swept-wing aircraft in two stacked pieces | says "airplane" at once; clear at 16 px; doubles as the moving plane; the two pieces suggest stacked layers | planes are a common subject |
| B | Horizon: attitude indicator | solid app icon; means "control" | non-flyers may not see a plane |
| C | Flight path: plane leaving a node | tells the product story | breaks up at 16 px; near a common "send" icon |

Files in `ui-assets/`: for each concept `-mark.svg`, `-mark-light.svg` (light backgrounds), `-mono.svg` (`currentColor`), `-lockup.svg`, `-lockup-light.svg`, and favicons (A has separate 32 and 16 px drawings). The wordmark is original monoline lettering drawn as paths, so no font is needed. All are original drawings. No trademark search was done; do one before public launch.

Replace today's `src/assets/logo.svg` in any case: its element ids (`SVGRepo_iconCarrier`) show it came from a public icon site, so its licence is unknown. Today's favicon link points to `/vite.svg`, which is an empty file.

Clear space: a quarter of the mark's width. Minimum size: mark 16 px, lockup 84 px wide. Never rotate the mark in the header; rotation is for the moving plane glyph only.

## 3. Railway research

Seen in public images and videos only; nobody signed in to Railway. Dates matter because the dashboard changed in 2026.

| # | Observation | Source |
|---|---|---|
| R1 | Thin top bar: logo / project ▾ / environment ▾, then icons at right. Left icon rail. Canvas is an inset rounded rectangle with dots; "+ Add" top right; vertical zoom controls bottom left | changelog 2026-03-06, video `cms.railway.com/media/8d5efee5…mp4` at railway.com/changelog/2026-03-06-domains-ui-layout |
| R2 | Service panel slides over the right ~60 %, starts below the top bar, rounded, canvas stays visible and undimmed; big icon and name, close at right, text tabs with an underline | changelog 2026-12-18, video `cms.railway.com/media/1c07ebd5…new-database-overview.mp4` at railway.com/changelog/2026-12-18-railway-express |
| R3 | Node: icon and name, public domain under it, status dot and "Online" at the bottom; a volume is a strip attached under the node; the selected node has an accent border | same two videos |
| R4 | Databases now open on Overview (stats, query table), not Deployments | 2026-12-18 changelog |
| R5 | Deployment cards: filled status badge, title, "6 minutes ago via GitHub", "View logs", kebab; a tinted second row expands to Initialization, Build, Deploy, Post-deploy with times; "History" below with "REMOVED" | changelog 2024-07-05, video `cms.railway.com/media/a6d2d232…mp4` (older, 2024) |
| R6 | Deployment view: name / id / Active badge, tabs Details, Build Logs, Deploy Logs, Network Logs; filter field, histogram, timestamp + message rows with a coloured bar at the left, download and settings icons, jump buttons | docs.railway.com/observability/logs (`logs-deploy-tab.png`, `logs-build-tab.png`) |
| R7 | Variables: count, "Shared Variable", "Raw Editor", "New Variable"; rows with `{}`, name, masked value, kebab; a collapsed line for provided variables | docs.railway.com/deployments/staged-changes, docs.railway.com/variables (`seal_ky7w4s.png`) |
| R8 | Pending changes: a card on the canvas with a count, Details and Deploy | docs.railway.com/deployments/staged-changes |
| R9 | Settings sections have an icon circle on a vertical line, a title, then fields and grouped source cards | docs.railway.com/services (`deployment-source_sir4mo.png`, `source-image_gn52ff.png`) |
| R10 | Create menu: search field on top, rows with icon and chevron | docs.railway.com/quick-start (`select_docker_image_bdyltc.png`, `new_project_uyqqpx.png`) |
| R11 | Empty canvas: dashed card "Add a Service", with the ⌘K hint | docs.railway.com/quick-start (`add_a_service.png`) |
| R12 | ⌘K palette creates services and copies ids | docs.railway.com/services |
| R13 | Landing: full-width illustrated night scene, centred headline, two buttons | railway.com (seen 2027-01-01) |

**Assumptions (not seen):** the 2026 project list cards (only described as sorted by last opened), a section menu beside Settings, toasts, loading and error states, login, the palette's exact look, the dark version of the 2026 layout, all exact sizes and motion timings. R13 also sets a limit: our illustrations must not use mountains, a bridge, forest or a valley.

## 4. What our UI looks like today

Checked in the running dev UI (viewing only, already signed in) at 1470 px and in the code. Not viewed live: Logs, Connect, dialogs, login and landing; those come from code.

- Two different headers, text buttons in the canvas corner, no search, no way to switch project without going back.
- Nodes are 200 px wide. One far-away node makes Fit View shrink everything to about 75 px wide, unreadable.
- Edges are purple, animated all the time, and route as right angles with loops.
- The panel covers the full height, dims the canvas, and puts a red "Delete service" in the most prominent spot. Deploy is a full-width gradient bar.
- About 20 files hardcode colours outside the tokens (Landing 81 lines, panel 49, log viewer 37).

Faults found in the audit, to fix as part of this work:

| ID | Fault | Where | Owner |
|---|---|---|---|
| F1 | After a build, `MarkBuilt` sets the status back to `queued`, so the stage list jumps from Build back to Initialization. Use `queued` with a non-null `image` as "built, waiting to deploy" | `DeploymentStageTracker` `getStageStatus` | D |
| F2 | A failed deployment always shows Initialization and Build ticked, even when the build failed | same | D |
| F3 | Every history row says REMOVED, including failed ones | `ServiceDetailsPanel` history | D |
| F4 | A poll resets the log view to the newest deployment, so an older deployment's logs cannot stay open during a deploy | `ServiceDetailsPanel`, `latestDeploymentId` effect | D |
| F5 | A service that is live and redeploying shows only "Online"; a failed first deploy shows "Offline" | `nodeStatus` on the canvas | B |
| F6 | The canvas only refreshes status through the open panel, so a node can stay on "Deploying" | `ProjectCanvasPage` | B |
| F7 | The history toggle and card header are clickable `div`s, not reachable by keyboard | panel, tracker | D |
| F8 | The create-project dialog's `aria-labelledby` id is on the empty-state heading, not the dialog title | `ProjectsPage` | A |
| F9 | Landing makes false claims: WebSocket logs, metrics, deploys "automatically on creation" for every service | `LandingPage` | A |
| F10 | No route for unknown addresses: the page is blank | `App.tsx` | W0 |

## 5. Gap list (most visible first)

| Area | Railway | Ours today | Target |
|---|---|---|---|
| Shell | R1 | two headers | one 48 px top bar + 52 px rail on every signed-in page |
| Canvas | R1, R3 | dim dots, tiny nodes | inset chart canvas, 240 px nodes with URL, status, volume strip |
| Edges | R3 | always-animated purple steps | quiet flight paths; plane only while deploying |
| Panel | R2 | full height, dimmed | inset slide-over under the top bar, canvas visible |
| Deployments | R5 | gradient bar, plain list | compact Deploy button, active card with flight track, real history statuses |
| Logs | R6 | toggle, Clear | deployment picker, Build/Deploy tabs, filter, wrap, copy, download, jump to latest |
| Variables | R7 | always-open add row, 3 buttons per row | count + Raw editor + New variable, kebab per row, provided variables collapsed |
| Settings | R9 | one long form, permanent bar | section menu, grouped sections, bar only when something changed, danger zone last |
| Create | R10, R12 | popover | searchable menu, plus ⌘K palette |
| Projects | not seen | letter tiles | cards with a miniature of the real canvas, filter and sort |
| Empty, loading, error | R11 | mixed boxes, emoji | one `EmptyState`, skeletons shaped like content, one `ErrorState` with Retry |
| Dialogs, toasts | not seen | three styles | one `Dialog`, one toast stack bottom right |
| Login, sign-up | not seen | plain card | same form over the runway |
| Landing | R13 | purple gradients, false claims | horizon hero, product mock-up, true claims |

## 6. Design tokens (`cp-ui/src/lib/theme.ts`)

Keep every exported name that exists today so old code compiles during the change. Ratios were computed with the WCAG formula. Columns: `bg` / `surface` / `surfaceRaised` / `surfaceOverlay`.

```ts
export const color = {
  bg: "#0a101b", canvas: "#0c1420", surface: "#111a28", surfaceRaised: "#182334", surfaceOverlay: "#1c293c",
  border: "rgba(159,180,208,0.14)", borderStrong: "rgba(159,180,208,0.26)", borderInput: "#66788f",
  text: "#eef3f9", textMuted: "#a9b6c8", textSubtle: "#8696ab",
  accent: "#5fd0e8", accentHover: "#83dcef", accentText: "#8fe0f2", accentInk: "#06222b",
  accentSoft: "rgba(95,208,232,0.12)", accentBorder: "rgba(95,208,232,0.40)", focus: "#8fe0f2",
  success: "#3fc98a", successText: "#7fe0b4", successSoft: "rgba(63,201,138,0.12)", successBorder: "rgba(63,201,138,0.35)",
  danger: "#f2616b", dangerText: "#ffa3a8", dangerSoft: "rgba(242,97,107,0.12)", dangerBorder: "rgba(242,97,107,0.40)", dangerSolid: "#c93a46",
  warning: "#f0b03f", warningText: "#f7cf7d", warningSoft: "rgba(240,176,63,0.12)", warningBorder: "rgba(240,176,63,0.35)",
  info: "#5b9dff", infoText: "#a3c8ff", infoSoft: "rgba(91,157,255,0.14)", infoBorder: "rgba(91,157,255,0.40)",
  neutralSoft: "rgba(169,182,200,0.10)", scrim: "rgba(5,9,16,0.66)", edge: "#5f7f9c", chartDot: "#2a3a50", chartCross: "#3b4f6a",
  dawn: "#f0a27c", // illustrations only
} as const;
```

| Text token | bg | surface | raised | overlay |
|---|---|---|---|---|
| text | 17.1 | 15.7 | 14.2 | 13.2 |
| textMuted | 9.3 | 8.5 | 7.7 | 7.1 |
| textSubtle (dimmest allowed) | 6.3 | 5.8 | 5.2 | 4.9 |
| accentText, focus | 12.8 | 11.7 | 10.6 | 9.9 |
| dangerText | 10.0 | 9.2 | 8.3 | 7.7 |
| warningText | 12.9 | 11.8 | 10.7 | 9.9 |
| successText | 12.0 | 11.0 | 10.0 | 9.2 |
| infoText | 11.1 | 10.2 | 9.2 | 8.6 |
| borderInput (needs 3:1) | 4.2 | 3.9 | 3.5 | 3.3 |

Status text on its own soft fill over `surface`: success 8.9, danger 8.0, warning 9.4, info 8.2, accent 9.2, muted on neutral 7.0. `accentInk` on `accent` 9.2, on `accentHover` 10.6; **white text on accent is not allowed**. White on `dangerSolid` 5.0. `border` and `borderStrong` are decoration and never the only sign of a control's edge; inputs use `borderInput`.

Status colours, always with the word:

| State | Tone | Word |
|---|---|---|
| live | success | Online (node), Active (card) |
| queued, building, deploying | info | Queued, Building, Deploying |
| failed | danger | Failed, or "Deploy failed" on a node |
| replaced | neutral | Removed |
| nothing running | neutral | Offline |

Instrument cyan means "interactive or selected", never a status.

```ts
export const space  = { xs: 4, sm: 8, md: 12, lg: 16, xl: 24, xxl: 32, xxxl: 48 };
export const radius = { sm: 4, md: 6, lg: 8, xl: 12, pill: 999 };      // control 8, card 10..12, badge 6
export const fontSize = { xs: 11, sm: 12, md: 13, base: 14, lg: 16, xl: 20, xxl: 24, display: 48 };
export const lineHeight = { tight: 1.15, snug: 1.35, normal: 1.5, log: 1.65 };
export const weight = { regular: 400, medium: 500, semibold: 600 };
export const control = { sm: 28, md: 32, lg: 40 };                      // heights
export const layout = { topBar: 48, rail: 52, panelMax: 880, panelInset: 8, page: 1200 };
export const shadow = { card: "0 6px 20px rgba(0,0,0,.28)", menu: "0 14px 36px rgba(0,0,0,.45)", panel: "-18px 0 50px rgba(0,0,0,.45)", dialog: "0 30px 80px rgba(0,0,0,.5)" };
export const motion = { fast: 120, base: 180, slow: 260, ease: "cubic-bezier(.2,.8,.2,1)" };
export const z = { shell: 10, panel: 100, menu: 300, palette: 400, dialog: 500, toast: 600 };
```

`font.sans` and `font.mono` stay system stacks. Type use: page title 24/600, panel title 20/600, section title 16/600, card title 14/500, body 14, help 12. Sentence case everywhere; drop today's uppercase section labels. Mono only for code, ids, commits, commands, URLs, keys and logs. 11 px is allowed only for `Kbd`.

**Motion.** Animate only `transform` and `opacity`. Hover 120 ms; menu, toast 180 ms; panel 260 ms in, 180 ms out. `index.css` already reduces CSS animation for `prefers-reduced-motion`, but that rule does not stop SVG `animateMotion` or the `motion` library: both must check a shared `usePrefersReducedMotion()` hook. Reduced: the plane sits still at the path's midpoint and the panel just appears. Nothing may animate while no deployment is in progress, or while `document.hidden`.

## 7. Shared primitives (`src/components/ui/`, Wave 0)

Hover and active styles live in `index.css` under `cp-` classes driven by CSS variables set from tokens; everything else is inline. No component repeats `onMouseEnter` style code.

| Primitive | Props | Notes |
|---|---|---|
| `Button` | `variant: primary\|secondary\|ghost\|danger`, `size: sm\|md\|lg`, `loading`, `icon`, native button props | `loading` sets `aria-busy`, disables and keeps the width; the label text changes ("Saving…") |
| `IconButton` | `label` (required), `icon`, `size`, `variant` | `label` is the `aria-label` and the tooltip; 32 px |
| `Input`, `Textarea`, `Select` | native props + `invalid`, `mono` | 36 px high (40 on auth), `bg` fill, `borderInput` |
| `Field` | `id`, `label`, `help`, `error`, `badge`, `children` | wires `aria-describedby`; error replaces nothing, it sits above help |
| `Card` | `tone?: neutral\|info\|success\|danger`, `padding`, `as` | 1 px border, radius 10 |
| `Tabs`, `TabPanel` | `items: {id,label,badge?}[]`, `value`, `onChange`, `idPrefix`, `testIdPrefix` | uses `tabKeyTarget`; underline in accent |
| `Segmented` | `items`, `value`, `onChange`, `label` | `role="group"`, `aria-pressed` |
| `Badge` | `tone`, `icon`, `children` | `StatusBadge` becomes a thin wrapper and keeps its props and `data-tone` |
| `Menu` | `trigger`, `items: {id,label,icon?,hint?,danger?,disabled?,onSelect,testId?}[]`, `align`, `label` | WAI-ARIA menu button; arrows, Home/End, type-ahead, Escape returns focus; portal so the panel never clips it |
| `Tooltip` | `text`, `children` | hover and focus, 400 ms; never the only place for information |
| `Dialog` | `open`, `title`, `onClose`, `width`, `footer`, `role?`, `children` | built on `useDialogFocus`; `ConfirmDialog` uses it and keeps its test ids and Cancel focus |
| `ToastProvider`, `useToast()` | `toast({tone,title,detail?,action?,durationMs?})` | bottom right, at most 3; errors `role="alert"` and stay 10 s, others `role="status"` 6 s; pause on hover and focus; `Toast` stays exported until Wave 1 ends |
| `Skeleton` | `width`, `height`, `radius` | container gets `role="status"` and hidden text |
| `EmptyState` | `title`, `detail?`, `art?`, `action?`, `testId?` | art is decorative (`aria-hidden`) |
| `ErrorState` | `title`, `message`, `onRetry?`, `action?`, `testId?` | `role="alert"`, no theme wording |
| `Kbd` | `keys` | ⌘ on Apple, Ctrl elsewhere |
| `CopyButton` | `value` or `getValue`, `label` | "Copied" for 1.5 s, announced; never logs the value |

Brand (`src/components/brand/`): `Logo({variant: "mark"|"lockup", size, mono?})`, `PlaneGlyph({size, color})`, `HorizonScene`, `RunwayScene`, `EmptyArt({kind: "canvas"|"projects"|"notFound"|"logs"})`, and `icons.tsx` (one 24-grid, 1.7 stroke set). The scenes are plain SVG with no filters; take the drawings from `preview.html`.

`TypeIcon` takes over the Redis, MongoDB and legacy icons duplicated in `ServiceNode` and `ServiceDetailsPanel`, keeps recognisable service colours, and gets a neutral fallback. The `app` icon moves from purple to `#1f5f78`.

## 8. Screen specs

### 8.1 Shell (`AppShell`, Wave 0)
Props: `crumbs`, `railItems`, `status?` (muted text after the project name), `commands?: Command[]`, `children`. It mounts `CommandPalette` once and owns ⌘K and the Search button, so both pages get them. Top bar 48 px on `bg`, no bottom border: mark (link to `/projects`), then `/ project name ▾`. The project menu lists the caller's projects from `GET /projects`, plus "All projects". Right: Search button with `⌘K`, then `AccountMenu`. Below 1000 px, Search is an icon.

Rail 52 px, 36 px buttons with tooltips, `aria-current="page"` on the active one. Projects page: Projects. Project page: Canvas, Shared variables (opens the existing dialog). No other rail items until a feature exists. Content is an inset rounded area: 1 px border, radius 12, 8 px gap right and bottom. Headings: exactly one `h1` per page; on the canvas it is the project name.

Keep the "Desktop Required" screen under 768 px, without the emoji, using the mark.

### 8.2 Projects (Worker A)
Title "Projects", count, filter field (client side, shown from 6 projects), sort (Newest, Name), primary "New project". Cards `minmax(300px,1fr)`, gap 16: a 132 px miniature canvas, then name and "3 services · Created 17 Apr 2026". Whole card is one link; keep modifier-click.

Miniature: real positions from `GET /projects/:id/canvas`, drawn as small rectangles and dashed paths, `aria-hidden`. Load lazily (`IntersectionObserver`), at most 4 requests at a time, no polling. A failed or slow load shows the plain chart pattern, never an error. A dot is coloured only when the service's state is known from one `GET /deployments` call (it returns the newest 50 only); otherwise grey. Show "1 deploying" in text only when known.

Create dialog: `Dialog` + `Field`; fix F8. After creating, open the new project (today it only refreshes the list). This is the one deliberate behaviour change here.

### 8.3 Canvas (Worker B)
**Background:** two React Flow `Background` layers (Dots gap 24 size 1 `chartDot`; Cross gap 120 size 6 `chartCross`), each with its own `id`, and one static compass SVG fixed bottom right at opacity 0.5. Remove the second CSS dot layer.

**Node** 240 × 108, radius 12, `surface`, `borderStrong`: 26 px icon, name 15/600, second line 12 px `textSubtle` (public host for a live routed service, else the type name). Bottom row: status dot + word. A managed database with at least one deployment gets an attached strip "Persistent volume" (34 px); no size, we have none. Selected: 1 px accent border + 1 px accent ring. Hover: `surfaceRaised`. Handles are 8 px, visible on node hover, focus or while connecting.

Status line (pure helper `nodeView` in a new `lib/canvasStatus.ts`; leave `nodeStatus` and its tests alone):

| Live deployment | Newest deployment | Line | Tone |
|---|---|---|---|
| yes | in progress | Online · deploying | info |
| yes | failed | Online · last deploy failed | danger |
| yes | otherwise | Online | success |
| no | in progress | Queued, Building or Deploying | info |
| no | failed | Deploy failed | danger |
| no | none or other | Offline | neutral |

**Refresh (F6):** poll `GET /deployments` every 3 s only while a service of this project is in progress and the tab is visible. Stop otherwise.

**Edges** (`FlightPathEdge`, type `flight`): `getBezierPath`, 1.7 px `edge`, dash `6 6`, 16 px invisible hit area. Hover or selected: accent, and a small × button at the midpoint that calls the existing delete connection. Keep the Delete key. While an end is deploying: `info` colour and one `PlaneGlyph` with `animateMotion` (3.6 s, rotate auto) flying towards the deploying service. At most 6 planes at once; the other edges get the colour only. Edge `aria-label`: "Connection from api to postgres". Connections do not carry data about traffic, so never describe the plane as traffic.

**Controls:** custom 32 px vertical group bottom left: zoom in, zoom out, fit, auto-arrange. Auto-arrange calls `POST /projects/:id/canvas/auto-layout` after a `ConfirmDialog` ("Arrange all services? This replaces their current positions."). Keep the interaction lock if React Flow's `Controls` is still used. "+ Add" top right. "Shared variables" moves to the rail. Service count moves to the shell's `status` slot.

**Fit View:** `minZoom` stays 0.2, `maxZoom` 1 on load. If the fit would fall below 0.6, start at 0.6 centred on the densest group and show "Some services are off screen · Fit all" until used.

**Opening a panel** pans so the selected node sits in the free area on the left; do not change zoom. Closing the panel leaves the view where it is.

Update `NODE_WIDTH` 240 and `NODE_HEIGHT` 142 (node + strip) in `canvasLayout.ts`. Services already on a canvas keep their positions; the closest old grid step is 260 px, so they stay clear sideways. Databases placed one 140 px step above another node will touch: accept, or the user arranges them.

Keep the suggestion card's behaviour and focus rules; restyle it only.

### 8.4 New service menu and command palette (Worker B)
**Menu:** same component, anchor, steps, validation and test ids. Add a search field on top ("What do you need?") that filters the rows, and arrow-key movement. Rows 40 px: icon, label, hint at right, chevron when there is a next step. Databases are found by name ("postgres" shows PostgreSQL directly).

**Palette** (`CommandPalette`, mounted by `AppShell`): ⌘K or Ctrl+K on signed-in pages, not while a dialog is open. Each page passes its own `commands`; the projects page passes only Go to and Actions. 560 px, top at 14 vh, `role="dialog"` with a combobox and listbox. Groups: Services (open), Create (the four types), Go to (projects), Actions (Shared variables, Fit all, Copy service id, Copy project id, Sign out). Prefix matches first, then substring; pure function `rankCommands` with tests. No Deploy or Delete command: a mistyped Enter must not change anything running. Ids only, never a variable value.

### 8.5 Service panel (Worker D)
Right slide-over from 8 px below the top bar to 8 px above the bottom, right 8 px. Width `min(880px, 62vw)`, at least 560 px. `surface`, `borderStrong`, radius 12, `shadow.panel`. The backdrop stays as the click target (close, or switch to the node under it) but becomes transparent. Keep `role="dialog"`, `aria-modal`, `useDialogFocus`, and the rule that Escape in a field does not close the panel.

Header: 26 px icon, name 20/600, status dot and word, close. Type name as a tooltip and in Settings. "Delete service" leaves the header and moves to Settings > Danger zone.

Tabs: app and image services: Deployments, Variables, Settings, Logs. Databases: Deployments, Connect, Settings. Keep ids and `tab-*` test ids. Do not add Metrics or an Overview; we have no such data.

If Settings has unsaved changes, closing or switching service or tab asks "Discard changes?" with `ConfirmDialog`. Settings reports `onDirtyChange(boolean)`.

### 8.6 Deployments tab (Worker D)
Top row: public URL with an open-link icon at left (only when live and routed); right: "Deploy" (`primary`, `md`). Keep every blocked case and its text: `deploy-blocked`, `deploy-no-repo` with Open Settings. While a request is in flight, Deploy shows "Starting…" and is disabled.

Card: badge (min 82 px), title `deploymentHeading` 14/500, second line "3 minutes ago · Dockerfile" (exact time in `title`), "View logs", kebab with Copy deployment id, Copy URL. Databases have no logs button (as today). Order: newest card; then the live card when it is not the newest; then History.

**Flight track** under the newest card, and under any card when expanded. Waypoints by service:

| Service | 1 | 2 | 3 | 4 |
|---|---|---|---|---|
| repo build | Queued | Build | Deploy | Live |
| image | Queued | Pull image | Deploy | Live |
| database | Queued | Prepare | Start | Live |

Stage from data (`lib/deployStage.ts`, pure, tested): `queued` and no `image` → 1; `building` → 2; `queued` with `image` → 3, waiting (F1); `deploying` → 3; `deployed` → 4; `failed` and no `image` → failed at 2; `failed` with `image` → failed at 3 (F2). A deployment that failed while still queued also lands on 2, so label that waypoint "Failed" and never claim a build ran. `role="img"` with "Stage 3 of 4: Deploy". Elapsed time counts from `createdAt` while running. No per-stage times; the API has none.

Failure: one sentence above the track, "The deployment failed.", and "View logs". The precise reason stays in the log summary, which owns that text. Warnings and hints keep their text, order, test ids and the Set Target port button; more than two collapse behind "Show 3 more".

History (`<button aria-expanded>`): rows with Removed or Failed by real status (F3; the card words Active and Removed come from a new `cardStatus` in `lib/deployStage.ts`, while the tested `deploymentBadge` stays as it is), heading, relative time, "View logs", kebab. Opening an older log pins it: only default to the newest when nothing is chosen (F4).

### 8.7 Logs (Worker D)
Row 1: deployment `Select` (heading + relative time), status badge, connection state (`log-status`). Row 2: Build logs / Deploy logs (`log-view-*`), filter field, wrap toggle, copy, download, Clear. Retry appears as today.

The filter works on loaded lines, so its placeholder is "Filter loaded lines", with "12 of 480 lines". Copy and download take the lines shown, as `<deploymentId>-<view>.log`, built in the browser. Rows: 3 px level bar, time 74 px, message; source labels become a tooltip plus visible text for stderr and system lines, so colour is never alone. Selected text copies without the time column. "Jump to latest" appears when scrolled up. Keep `failure-summary` first, attempt dividers, `entryKey`, and auto-scroll within 50 px of the end. Build output off in production keeps its existing explanation. No histogram, log levels, network logs or query language.

### 8.8 Variables and shared variables (Worker C)
Header: "3 variables", Raw editor (ghost), New variable (secondary). New variable opens the existing add form as the first row and focuses the name; Escape closes it. Rows 44 px: name (mono), value, kebab with Show/Hide, Edit, Copy reference, Delete. **Delete now confirms** through `ConfirmDialog` (today it deletes at once). References stay highlighted in accent; unknown references keep the warning under the row.

"Variables Infra Pilot provides" is a collapsed list of names only, from the `system` entries of `GET /projects/:id/references`, excluding any not listed for this service.

Masking rules do not change: one key revealed at a time with `?reveal=true&keys=`; hidden values leave memory; only the Raw editor reveals all. `check:logic` reads these files as source: `VariablesTab` must keep exactly 3 native `<input>`/`<textarea>` tags, `SharedVariablesDialog` 2 and `ReferenceInput` 1, each with `{...SECRET_INPUT_PROPS}`, and no `title` may hold a revealed value. So these three files use native tags with `inputStyle`, not `Input`.

### 8.9 Connect (Worker C)
Same content, order and rules. Rows with `CopyButton`, one Reveal toggle, `clippedValue` kept. `ConnectTab` must keep `title={row.secret ? undefined …`.

### 8.10 Settings (Worker C)
At panel width ≥ 680 px, a 132 px sticky section menu; below that, a `Select`. Sections as `<section>` with anchors: Service, Source, Detection, Build, Deploy, Networking, Danger zone. Images skip Detection and Build; databases show Service, Deploy, Networking (private domain), Danger zone. Each section: title 16/600, one-line purpose, fields.

Change bar: appears at the bottom when there is at least one change, or to report a save: "2 unsaved changes", Discard, Save. Keep `settings-save` and `settings-banner`. Below 1 change the Save button is not rendered; any test that expects a disabled one must be updated. ⌘S saves. Name keeps its own Rename button and is not counted.

Danger zone: "Delete service" with what happens, `data-testid="delete-service"`, calls `onDelete`. It must render for every type and also when settings fail to load.

### 8.11 Auth (Worker A)
`RunwayScene` full page, card 392 px at 96 % opacity `surface`. Keep fields, ids, autocomplete, limits, notices and Enter to submit. Heading "Sign in" / "Create account". Under 700 px height the page scrolls and the card never clips. No social sign-in buttons.

### 8.12 Landing (Worker A)
Header, hero (`HorizonScene`, headline "Deploy services and see how they connect", the tagline, "Get started" to `/signup` and "Sign in"), a product mock-up built from real components with sample data, then four short blocks and a footer. Every claim must be true today: deploy a public repository with its Dockerfile or automatic detection; run a public image; Postgres, MySQL, Redis, MongoDB with a data volume; private network between services; encrypted variables with references; live build and deploy logs. In production, build output is limited, so say "live logs", not "full build output". No pricing, metrics, customers, numbers or testimonials. Delete the commented-out pricing block.

### 8.13 Loading, error, 404
First load uses skeletons shaped like the content after 200 ms. Refreshes never replace content. Errors use `ErrorState` with the `humanizeApiError` text unchanged. Unknown routes show `NotFoundPage` with a link to Projects.

## 9. Work split

One Wave 0 engineer, then four parallel Wave 1 engineers in separate git worktrees cut from the merged Wave 0 commit. **An engineer edits only the files they own.** For anything else they ask the coordinator; they do not patch it locally.

### Wave 0: foundation, shell and brand (one engineer, also the brand owner)
Sole owner of the **logo, illustrations and icons**, now and during Wave 1.

Owns: `src/lib/theme.ts`, `src/index.css`, `src/App.css`, `src/App.tsx`, `src/main.tsx`, `index.html`, `public/*`, `src/assets/*`, `src/components/ui/*` (new), `src/components/brand/*` (new), `src/components/AppShell.tsx` (new), `src/hooks/usePrefersReducedMotion.ts` (new), `src/hooks/useDialogFocus.ts`, `src/components/{AccountMenu,TypeIcon,StatusBadge,Toast,ConfirmDialog}.tsx`, `scripts/check-api-logic.ts`, `scripts/checks/*` (creates).

Also creates, then hands over, so Wave 1 starts without shared edits:
1. `pages/AuthPages.tsx`: moves login and sign-up out of `App.tsx` unchanged. `pages/NotFoundPage.tsx` with the `*` route (F10).
2. Wraps `ProjectsPage` and `ProjectCanvasPage` in `AppShell` and removes their headers. Only these minimal edits.
3. Adds typed seams with no visible change: `ServiceSettingsTab` props `onDelete?` and `onDirtyChange?`; `ServiceDetailsPanel` passes `onDelete` (the header button stays until D removes it).
4. Moves `check()` to `scripts/checks/harness.ts` and adds empty `scripts/checks/{pages,canvas,config,deployments}.ts`, imported by the main script. Wave 1 adds tests only in its own file.
5. Updates the `buttonStyle`/`noticeStyle` colour assertions to the new tokens; changes no other existing assertion. Adds a contrast test for every pair in section 6.
6. Creates `components/CommandPalette.tsx` as a stub that renders nothing, with its final props and the `Command` type, and mounts it in `AppShell`. B fills it in.
7. Extends `hasTypeIcon` coverage by making `TypeIcon` handle every type itself. `hasTypeIcon` stays exported for its tests.

Accept: the app works as before with new colours, shell, logo and favicon; no purple left in owned files; every primitive keyboard-checked; `Menu` and `Dialog` tested inside the panel.

### Wave 1

| Worker | Owns (and nothing else) |
|---|---|
| **A: Pages** | `pages/{ProjectsPage,AuthPages,LandingPage,NotFoundPage}.tsx`, `components/projects/*` (new), `lib/projectName.ts`, `lib/projectsView.ts` (new), `scripts/checks/pages.ts` |
| **B: Canvas and create** | `pages/ProjectCanvasPage.tsx`, `components/ServiceNode.tsx`, `components/canvas/*` (new), `components/NewServiceMenu.tsx`, `components/CommandPalette.tsx` (new), `lib/canvasLayout.ts`, `lib/canvasStatus.ts` (new), `lib/commands.ts` (new), `scripts/checks/canvas.ts` |
| **C: Configuration** | `components/{VariablesTab,SharedVariablesDialog,ReferenceInput,ConnectTab,ServiceSettingsTab,DetectCard,ConvertBanner,HelpText}.tsx`, `components/settings/*` (new), `scripts/checks/config.ts` |
| **D: Panel, deployments, logs** | `components/{ServiceDetailsPanel,DeploymentStageTracker,LogViewer,DeleteServiceDialog}.tsx`, `components/deployments/*` (new), `lib/deployStage.ts` (new), `lib/relativeTime.ts` (new), `scripts/checks/deployments.ts` |

**Frozen in Wave 1** (nobody edits): `hooks/useLogs.ts`, `lib/{api,refresh,errors,logStream,deployLogs,references,settings,serviceActions,serviceName,repoUrl,imageRef,detect,convert,deploymentLabel}.ts`, `package.json`, the lockfile, `eslint.config.js`, all Wave 0 files. Small Wave 0 fixes go through the brand owner and land on the base branch; workers then rebase.

Contracts between workers:
- B renders `ServiceDetailsPanel` and `SharedVariablesDialog` with today's props. D and C may add only optional props.
- D renders C's tabs and uses `onDelete` and `onDirtyChange`; C renders the danger zone. Until both merge, the header Delete button stays, so delete always exists. **D's removal of it merges after C.**
- `ProjectsPage` (A) and `ProjectCanvasPage` (B) each pass `commands` to `AppShell`; neither edits the shell.
- A must not import from `components/canvas/`; the miniature is its own small SVG.
- Merge order: A (any time), C, D, B. The coordinator merges one at a time and reruns all checks.

Acceptance, per worker:
- **A:** F8, F9 fixed; 0, 1 and 30 projects look right; one failing canvas request does not affect the page; auth error, notice and long-email cases; landing claims match section 8.12.
- **B:** F5, F6 fixed; 1, 10 and 30 services; drag, connect, delete edge by key and by button; suggestion card; no timer and no running animation when nothing deploys (check with the Performance panel); palette by keyboard only; empty project.
- **C:** masking unchanged (watch the Network tab: one key per Show); raw editor delete confirmation; each service type's Settings; repo-file locks; field errors scroll and focus; 409 rename; load failure still offers Delete.
- **D:** F1 to F4, F7 fixed; each status with and without `image`; switching services mid-deploy; older log stays open during a deploy; failed deployment summary; unsaved-changes prompt on close, tab and service switch; database without a Logs tab.

Checks, every worker and after every merge, from `cp-ui/`:
```bash
npm run lint && npm run build && npm run check:logic
git diff --name-only <base>...HEAD                       # only owned files
git grep -nE '#[0-9a-fA-F]{3,8}\b|rgba?\(' -- <owned tsx> # only TypeIcon and brand artwork may match
```
Compare `data-testid` values before and after: none may disappear. Then a manual walk at 1280, 1440 and 1920 px, keyboard only, at 200 % zoom, and with reduced motion on. Visual comparison is against `preview.html`. Use a throwaway stack or mocked API for anything that creates, deploys or deletes; never the dev database.

After Wave 1, the brand owner does one consistency pass (half-merged styles, leftover purple, unused `Toast`) and updates the UI section of CLAUDE.md. Commits: about 3 per worker, no Claude co-author line (user's rule).

## 10. Room for Plan 5 Task 7 (GitHub)

Task 7 lands after this work. Reserved places:

| Task 7 item | Where it goes | Left ready by |
|---|---|---|
| GitHub rows in the account menu | `AccountMenu` built on `Menu`, with a group between email and Sign out | W0 |
| `/github/callback` route | `App.tsx` stays a plain route list; `useToast` survives navigation | W0 |
| "GitHub repository" first, today's entry renamed "Public Git URL" | `NewServiceMenu` rows are a data array; the repo step is its own component, so a picker can sit beside it | B |
| `GitHubSourceCard` | Settings > Source is its own component in `components/settings/`, with a slot above the repository fields | C |
| `CommitRef` (branch, sha, title, author, Push/Manual) | the card title area takes a node, 2 lines, ellipsis; the history row uses the same component | D |
| lock icon, GitHub mark | `brand/icons.tsx` | W0 |

Show none of these, not even disabled, before Task 7 ships. Task 7's file list in its plan needs updating once these files move (`AuthPages`, `components/deployments/*`, `components/settings/*`).

## 11. Future items that need backend work

Nothing below may appear in the UI now, in any form.

| Railway feature | Missing here |
|---|---|
| Metrics, CPU/RAM on cards, volume size | no collection or API |
| Environments (production/staging switcher) | no model |
| Restart, redeploy an old image, rollback, cancel a deployment | no endpoints |
| Staged changes ("Apply 7 changes") | settings and variables apply at once; no staging model |
| Project rename, delete, settings, members, sharing | only create, list and get exist |
| Activity feed, notifications | no events API |
| Custom domains, generated domain choice | no endpoints; the host comes from the service id |
| Per-stage times, stage of failure | add stage timestamps and a failed stage to deployments |
| Project list summary | one endpoint with service count and status would replace a request per card |
| Status of every service beyond the newest 50 deployments | add status to the canvas response |
| Log histogram, levels, query across services, network logs | log API has search and source only |
| Database overview, data browser, backups | none |
| Replicas, regions, scaling, cron, templates, buckets | none |
| Seal a variable, variable history | none |
| Logs for databases in the UI | needs a product decision; the tab is hidden on purpose today |

## 12. Decisions for the user

1. **Logo:** A (recommended), B or C.
2. **Overall look:** approve the preview, or say what to change, before Wave 0 starts.
3. **Delete service** moves from the panel header to the bottom of Settings (recommended, like Railway).
4. **Dark only** for now (recommended). Railway's newest videos show a light theme; adding one later is a token change plus new illustrations.

## 13. Order with Plan 5

Wave 0 and Wave 1 only touch `cp-ui/`, so Plan 5 backend tasks can continue. Do not run Task 7 at the same time as Wave 1: it edits six of the same files.
