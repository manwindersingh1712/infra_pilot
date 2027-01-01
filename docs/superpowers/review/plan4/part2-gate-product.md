# Plan 4 Part 2 gate walk: Product, 2027-01-01 (HEAD 895d410)

RESULT: APPROVE (no critical or high finding; 2 medium, 8 low)

Walked in Chrome (new tab, dev user, project "test") together with the Verifier walk
(`part2-gate-verifier.md`, same services). Users: solo developers and hobbyists.

## Checklist

| Flow | Result |
|---|---|
| New menu: GitHub repo / Docker image / Database / Empty service, one line of help each | PASS |
| Create PostgreSQL and MySQL with a name; created and deployed at once, node goes Deploying → Online | PASS |
| Docker image: helper ("A public image… Private registries are not supported yet", PORT 8080 note), "Create and deploy" | PASS |
| GitHub repo: create → "Service created" card detects (Railpack, Python 3.13.18, install/start commands) → Deploy later | PASS |
| Variables: reference autocomplete (`${{` → services → keys tagged published/system), live hint "gate-pg.DATABASE_URL resolves when this service deploys", unresolved hint while typing | PASS |
| Shared variables dialog: add, masked list, Copy ref / Show / Delete, saved notice explains when it applies | PASS |
| Bad reference (`${{gate-my.DATABASE_URL}}`): deploy fails fast with a fixed, readable sentence naming the variable, the service and the fix | PASS |
| Rename of a referenced service: success notice names the referencing service (gate-app-a) and the new syntax; the referencing service's Variables row then warns it will fail | PASS |
| Connect tab (Postgres): private address, dev-only local address, masked variables with Reveal, psql command | PASS (see PROD-1) |
| Deployment cards: DB "postgres:16", image "traefik/whoami@sha256:c4717a8d1f01", build "HEAD", builder chip "Railpack · python 3.13.18", step list, View logs | PASS (see PROD-3) |
| Image service warnings with a one-click "Set Target port to 80" | PASS (see PROD-5) |
| Delete (API) of all five services; canvas back to the original four | PASS |
| Look and feel | Dark, quiet, consistent tokens; panels and dialogs read as Railway/Supabase-like. Browser tab title is now "Infra Pilot" (walk UI-1 fixed) and the Connect host is `<slug>.internal` (walk UI-5 fixed) |

## Findings

[PROD-1] severity: medium
where: Connect tab, database services (`cp-ui/src/components/ConnectTab.tsx:212`, text at :303)
problem: The Variables list's Copy buttons copy the plain values (DATABASE_URL with the password) and the tab says "Copy these into another service's Variables to connect it to this database." Part 2's main feature is reference variables; following this advice hard-codes the password into the other service, which then breaks silently on a password change and is not flagged on a rename.
evidence: gate-pg Connect tab, Copy next to DATABASE_URL copies `postgresql://postgres:<password>@gate-pg.internal:5432/app` (the `copySecret` path reveals the value).
fix: Make the primary copy the reference (`${{gate-pg.DATABASE_URL}}`) per row, with the value copy secondary, and change the sentence to "Reference these in another service's Variables as ${{gate-pg.DATABASE_URL}}…" (Railway shows the reference).

[PROD-2] severity: medium
where: Canvas (`cp-ui/src/pages/ProjectCanvasPage.tsx`, new-node placement and Fit View)
problem: New services are stacked in one column at the far left; after five creates the original services were off-screen to the right and the new ones below the viewport. Fit View cannot show the nine nodes: the viewport stops at `scale(0.5)` (min zoom) with nodes at x=-75 and x=1445 of a 1438 px canvas, so nodes stay clipped on both sides. A user who adds a few services "loses" them. Walk UI-3 (placement) is still open.
evidence: after Fit View, `.react-flow__viewport` transform `translate(-91px, 57px) scale(0.5)`; node rects: cutover-broken-repo…gate-app-b at x=-75, port at x=1445.
fix: place a new node next to the visible ones (or centre the viewport on it after create), and lower `minZoom` for Fit View (e.g. 0.2) or run Auto-layout when nodes do not fit.

[PROD-3] severity: low
where: Deployments tab, repo builds (`cp-ui/src/lib/serviceActions.ts` `deploymentTitle`, `deployRequestBody`)
problem: A build's card title is "HEAD": neither the branch nor the commit that was built. The UI sends `commitSha: "HEAD"` while an API deploy without a body records `main`, so the same service shows "HEAD" or "main" depending on where it was deployed, and the image is tagged `:HEAD`. The worker knows the commit (the container had `INFRAPILOT_GIT_BRANCH=main`, `INFRAPILOT_GIT_COMMIT_SHA=4144aa6a…`).
evidence: gate-app-a card "HEAD" (UI deploy), gate-app-b deployment `commitSha: "main"` (API deploy).
fix: store the built commit on the deployment (e.g. from `BuildOutput.CommitSha`) and title the card "main · 4144aa6"; until then show the branch instead of "HEAD".

[PROD-4] severity: low
where: reference resolution error / published variables of MySQL
problem: Postgres publishes `DATABASE_URL`, MySQL publishes `MYSQL_URL` (Railway's names). A user copying the Postgres pattern (`${{db.DATABASE_URL}}`, also the wording of the gate itself) gets `unknown_reference`. The sentence is clear, but it does not say what the service does publish.
evidence: "Variable DATABASE_URL references gate-my.DATABASE_URL, but the service gate-my has no variable DATABASE_URL. Fix the reference in Variables. [unknown_reference]"
fix: when the referenced service is a managed DB, append "gate-my publishes MYSQL_URL, MYSQLHOST, …" (or "Did you mean MYSQL_URL?"). Autocomplete already lists the right keys.

[PROD-5] severity: low
where: Deployment card warnings, image services
problem: When discovery routed to the image's port, the card shows two warnings that say nearly the same thing ("Image declares port 80 (EXPOSE); the app was given PORT=8080… set Target port to 80" and "App listens on port 80, not on PORT=8080; traffic was routed to 80…").
evidence: gate-whoami deployment `warnings` (2 entries).
fix: drop the EXPOSE warning when discovery routed to that same port.

[PROD-6] severity: low
where: Canvas with the service panel open
problem: Clicking another node while a panel is open only closes the panel; a second click opens the other service.
evidence: with gate-pg (and later gate-app-a) open, a click on another node closed the panel.
fix: a node click should switch the panel to that node.

[PROD-7] severity: low
where: Variables tab rows
problem: Rows have only Delete, no Edit. Fixing a reference after a rename (the notice tells the user to) means deleting and re-adding the row, or using the Raw editor.
evidence: gate-app-a Variables after the gate-pg rename: `DATABASE_URL` row with the warning and a Delete button only.
fix: an inline Edit on each row (the API already overwrites on POST of the same key).

[PROD-8] severity: low (carry-over, backlog UI-4)
where: Settings > Name after a slug-changing rename
problem: Under "Renamed. The private domain becomes gate-db.internal on the next deploy; until then the running service keeps gate-pg.internal…", the static help reads "Other services in this project reach this one at gate-db.internal", which is not true until the redeploy.
fix: as UI-4 in the backlog.

[PROD-9] severity: low (polish)
where: Add menu and Deployments tab
problem: the New service menu still opens top-centre, detached from "+ Add" (backlog UI-2); the primary button "Deploy Latest" carries a rocket emoji, the only emoji in an otherwise enterprise UI.
fix: anchor the menu (UI-2); drop the emoji.

[PROD-10] severity: low (not reproducible)
where: "+ Add" right after "Deploy later" on the Service created card
problem: once, two clicks on "+ Add" right after dismissing the card opened nothing (no dialog in the DOM, no console error); later clicks worked.
fix: none until it reproduces; noted in case others see it.

## Release-note lines

- Reference another service's variables as `${{service.VARIABLE}}` (for example `${{db.DATABASE_URL}}` for PostgreSQL, `${{db.MYSQL_URL}}` for MySQL) and project-wide values as `${{shared.NAME}}`. References resolve when the service deploys; a wrong one fails the deploy with a sentence naming it.
- Renaming a service changes its private domain and its `${{name.…}}` references on the next deploy; Infra Pilot lists the services whose references you need to update.
- Services reach each other at `http://<name>.internal:<port>` inside a project; other projects cannot resolve these names.
- Docker image services run a public image pinned to the digest resolved at deploy time.
- Managed PostgreSQL 16 and MySQL 8.4 are available from New > Database.

RESULT: APPROVE
