# Backlog UI batches 1 + 2: migration 00007 and browser walk (Verifier + Product)

Date 2027-01-01, branch `go-migration` at `802cd52` (a docs-only commit `c6c4073` landed on top during the walk). User approved: backup, migrate, restart, walk.

## Migration evidence

- Backup: `docker exec cp_postgres pg_dump -U cp -Fc control_plane > ~/cp-backups/pre-00007-20270101.dump` (user/db read from `docker inspect cp_postgres` env). 45,287 bytes; `pg_restore -l` → "dbname: control_plane", "TOC Entries: 74", "Format: CUSTOM", 12 TABLE DATA entries.
- `go run ./cmd/migrate status` before: `00007 00007_deployment_built_commit.sql pending` (00001-00006 applied).
- `go run ./cmd/migrate up` → status `00007 00007_deployment_built_commit.sql applied 2027-01-01T10:07:50Z`; `max(version_id)` = `7`; `information_schema.columns`: `builtCommitSha|text|YES`.
- No in-flight deployments or pending outbox events at restart (`0`/`0`).
- Rebuilt `~/cp-logs/bin/api` and `~/cp-logs/bin/worker` at 802cd52, stopped the old PIDs 6187/6188, started the new ones from `control-plane-go/` with the same command lines (worker with `RAILPACK_BIN=$HOME/bin/railpack`), logs appended to `~/cp-logs/go-{api,worker}.log` after a `=== restart … at 802cd52 ===` marker. New PIDs 30626 (api) / 30627 (worker) in the pid files.
- `/readyz` → `{"ok":true}`. Worker: `internal registry login ok registryHost=localhost:5001`, `internal registry refuses anonymous requests`, `railpack found version=0.46.2`, `reconciled nginx project networks attached=6 … failed=0`, `Started Worker … TaskQueue=deployments`.

## Walk (Chrome, new tab, project "test" of dev@local, services `walk-fastapi`, `walk-db` (MySQL), `walk-whoami` (traefik/whoami), `walk-redis`)

Sign-in: the login page has no dev-login button, so `POST /dev/login` was called from the page and `cp_token`/`cp_refresh` set, plus `cp_user_email=dev@local` (what a normal login stores; `/dev/login` returns no email). No password touched.

| Item | Result | Evidence |
|---|---|---|
| Canvas placement of a new service | PASS | walk-fastapi → (1560,140), walk-db → (1560,280), walk-whoami → (2080,420), walk-redis → (2080,280): all 260x140 grid slots, none overlapping. After walk-whoami creation the viewport transform went `translate(89.4,185.8) scale(0.3054)` → `translate(53.3,203.0) scale(0.3054)` (zoom kept), which puts the node centre (2180,465) exactly on the canvas centre (735,414). walk-redis likewise landed centred. One anomaly during walk-db creation (view briefly zoomed in, then ended ~120 px off centre) was not reproducible and coincided with rapid automated clicks through the Add menu; treated as a test artefact. |
| Clicking another node with a panel open switches panels | PASS | walk-fastapi panel open, click on cutover-broken-repo node → its panel (legacy banner) replaced it; click on empty backdrop closes. walk-fastapi → walk-db also switched. |
| Add menu anchored under "+ Add" | PASS | Menu opens right-aligned directly below the button (screenshot), lighter backdrop. In an empty project it auto-opens centred (the create-on-empty behaviour), which is fine. |
| Canvas empty state | PASS | New project `walk-empty`: "Deploy your first service" card with copy and "Add a service" (opens the menu). See PROD-5. Project left in place: the API has no `DELETE /projects` route. |
| AccountMenu | PASS | Button labelled "Account menu for dev@local"; menu "Signed in as dev@local" + Sign out; open moves focus to Sign out (`role=menuitem`); Escape closes and returns focus to the button; Enter opens, Enter on Sign out → `/`, `cp_token` and `cp_user_email` cleared. Before re-sign-in the stale session showed "?" (the documented "Unknown account" case). |
| StatusBadge on nodes/cards | PASS | Nodes: dot + "Online"/"Offline"/"Deploying"; cards: pills BUILDING (spinner), DEPLOYED, FAILED; text always visible. |
| Inline Edit on a variable row | PASS (PROD-2) | WALK_VAR: Edit reveals `hello-walk` in an input labelled "New value for WALK_VAR" (focused), Save/Cancel; Escape cancels and the panel stays open; edit + Enter saves; `GET …/env?reveal=true&keys=WALK_VAR` → `"value":"edited-walk"`. Focus falls to `BODY` after Cancel/Save. |
| DeleteServiceDialog focus | PASS (one unreproduced escape) | Open → focus on Cancel; Tab → Delete service, Shift+Tab → Cancel (wraps); Escape closes the dialog only and focus returns to the "Delete service" opener; Cancel click also returns focus there. On the very first open, Tab once moved focus to the header "←" button and Escape closed dialog and panel together; four later attempts (incl. a fresh page load, same path) all trapped correctly. Recorded as VER-1 (unconfirmed). MySQL purge: two-click arm ("Click again to erase the data permanently", 5 s window) then deleted. |
| Repo deploy shows "<branch> · <short sha>" from builtCommitSha | PASS (PROD-1) | walk-fastapi from `infra-pilot-fixture-fastapi` (main = `4144aa6a…`): card "main · 4144aa6", DEPLOYED, Railpack · python 3.13.18; app answers `{"ok":true}`. `GET /deployments?serviceId=…` → `"commitSha":"HEAD","builtCommitSha":"4144aa6a276d41e0d0ef6022dd733f89131df62c"`; DB row has the same; DB/image deployments have NULL. |
| Connect tab example sentence + button widths | PASS (PROD-4) | "Reference these in another service's Variables, for example ${{walk-db.MYSQL_URL}}; the value follows password changes and is resolved on that service's next deploy." Widths: every Copy 64 px, Copy value 86, Reveal values 100. |
| Bad `${{walk-db.DATABASE_URL}}` on MySQL | PASS | Variables row warns "walk-db has no variable DATABASE_URL. The deploy will fail with unknown_reference."; deploy failed at once; banner + SYS log line: "[error] Variable DB_URL references walk-db.DATABASE_URL, but the service walk-db has no variable DATABASE_URL. Did you mean MYSQL_URL? Fix the reference in Variables. [unknown_reference]". |
| Single port warning on an image service | PASS | walk-whoami (traefik/whoami): one warning "App listens on port 80, not on PORT=8080; traffic was routed to 80. Set Target port to 80 in Settings to make this permanent." + "Set Target port to 80" button. DB: `warnings` has exactly that one entry, `containerPort` 80. |

## PROD findings

[PROD-1] severity: medium
where: Deployments tab, second card (`cp-ui/src/components/ServiceDetailsPanel.tsx:636`, `DeploymentStageTracker` for `deployments[1]`)
problem: when the newest deployment is not deployed (failed/in progress), the live card below it loses the branch: "4144aa6" instead of "main · 4144aa6". The `deployments[0]` tracker (line 607) and history rows pass `branch={repoBranch}`; the `deployments[1]` tracker does not.
evidence: walk-fastapi after a failed redeploy: top card "main" (FAILED), live card "4144aa6" (DEPLOYED); before the failed deploy the same card read "main · 4144aa6".
fix: add `branch={repoBranch}` to the second `DeploymentStageTracker`.

[PROD-2] severity: low
where: Variables tab inline edit
problem: after Save or Cancel/Escape, focus drops to `<body>`; keyboard users lose their place. The "Saved X" banner also disappears when Edit opens, shifting the table up under the pointer.
fix: return focus to the row's Edit button on close; keep the banner until the next action.

[PROD-3] severity: low
where: service panel header for MySQL
problem: subtitle reads "Mysql" (canvas node and menu say "MySQL").
fix: use the display name map for the panel subtitle.

[PROD-4] severity: low
where: Connect tab, Variables rows
problem: `MYSQL_URL` value is clipped ("…@walk-db.internal:33") with no ellipsis or title; it scrolls horizontally but macOS hides the scrollbar, so the port/db look missing.
fix: `text-overflow: ellipsis` plus `title` with the masked value, or wrap.

[PROD-5] severity: low
where: canvas empty state copy; DeleteServiceDialog for new managed DBs
problem: empty state says "Add an app from a GitHub repository or a managed database" but the menu now also offers Docker image and Empty service. The purge option on a fresh MySQL says "including data migrated from the earlier Infra Pilot version", which only applies to legacy Redis.
fix: mention images in the empty state; show the migrated-data clause only for redis with a legacy volume (or drop it).

[PROD-6] severity: low
where: canvas node accessible names
problem: nodes are announced "Image walk-whoami Online", "MySQL walk-db Online" but Redis nodes just "walk-redis Online" / "redis Online" (no type word). Cosmetic for screen readers.
fix: add the Redis (and Mongo) type label.

Enterprise look: consistent dark theme, monospace ids/headings, pill badges and the anchored Add menu read as a coherent product; the delete dialog and Connect tab are clear. Remaining roughness is the copy/focus details above.

Release-note lines: "Deployment cards show the branch and the commit that was actually built." "Variables can be edited in place." "New account menu; existing sessions show 'Unknown account' until you sign in again."

## Failures

[VER-1] (unconfirmed) DeleteServiceDialog: on the first open in the session, Tab from Cancel went to the header "←" button ("Tab → '←', Tab → 'Projects'") and Escape closed dialog and panel. Not reproduced in four later tries (fresh load, same node-click path). Watch for a race between the panel's and the dialog's key handlers.

## Cleanup

walk-fastapi, walk-whoami (UI), walk-db (UI, delete with data), walk-redis (API, `purgeData=true`): all 202, all `deletedAt` set, teardowns started; per service 0 containers (by `cp.serviceId` label and by deployment id), 0 `cp-vol-<id>` volumes, 0 route files; the fastapi host answers 404. Project `walk-empty` remains (no project delete API). Nothing else touched; no prisma.

Stack state: API 30626 and worker 30627 running the 802cd52 build, UI dev server (pid 34258) unchanged, dev DB at goose 7. Browser tab closed.

## Verdicts

- Verifier: PASS (migration, restart, all 12 walk items work; VER-1 unconfirmed).
- Product: APPROVE with low/medium follow-ups (PROD-1 is a one-line fix worth doing in the next batch).
