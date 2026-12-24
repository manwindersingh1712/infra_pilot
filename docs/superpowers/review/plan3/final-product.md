# Plan 3 Task 5 final gate: Product walkthrough

Role: Product reviewer (`docs/superpowers/agents/product.md`). Branch `go-migration` at 440394c. Date 2026-12-23.
Target: the live dev stack (Go API :8080 `APP_ENV=development`, Go worker, UI :5173 opened as `localhost`, `cp_*` infra). Nothing was restarted.
Method: headless Chrome 159 over CDP (driver in the session scratchpad `pf/cdp.mjs`; clicks and typing go through DOM events because CDP `Input.*` mouse events stalled for 10 to 900 s in headless mode on this Mac), plus curl against the API and `docker`/`psql` reads. Screenshots: session scratchpad `pf/shots/*.png` (not committed).
Throwaway data: users `vfy-final-1@example.com` (UI) and `vfy-final-2@example.com` (API only), project `vfy-final-proj` (`cmxzuqmge000smn3ng1xkpdzp`).

Status: complete. Verdict at the end: **GO** (product standpoint), with PROD-F1 carried as a tracked backlog item and the release-note fixes below.

## Results log

### 1. Auth - PASS
- Landing renders; "Get Started" (header and hero) goes to `/login`, not `/signup` (see PROD-F3).
- Sign up: "Password must be at least 8 characters." for a short password; "Passwords do not match" for a mismatch; success -> `POST /auth/register 200` -> `/projects` with `cp_token` and `cp_refresh` stored.
- Sign out (user menu): `POST /auth/logout 200`, both tokens cleared, lands on `/`. Visiting `/projects` signed out redirects to `/login`.
- Wrong password and unknown email both show "Invalid email or password." (no account enumeration).
- Login again: `POST /auth/login 200` -> `/projects`.
- Refresh: appended `x` to `cp_token`, reload `/projects`: `401 /projects` -> `200 /auth/refresh` -> `200 /projects`; the user stays on the page and the token changed.
- Dead refresh token: `401` -> `POST /auth/refresh 401` -> `/login` with "Your session expired, please sign in again."
- Rate limit: 5 quick wrong logins then `429` with `Retry-After: 6` and `{"error":"too_many_requests"}`; the login form shows "Too many requests. Wait about 6 seconds and try again."

### 2. Projects - PASS
- Name validation: 1 character keeps Create disabled; 101 characters shows "Names are 2 to 100 characters. This one is too long." and Create stays disabled. API: `""`, `"a"`, 101 chars -> `400 invalid_request` (UI maps it to "Project name must be 2-100 characters.").
- Create `vfy-final-proj` -> listed with "Created 23/12/2026"; open -> canvas renders (React Flow, zoom controls, "0 services", the create dialog auto-opens on an empty project).
- Another user's / unknown project id -> `404 {"error":"Project not found"}`.

### 3. Services - creation
- nodejs via the UI (GitHub Repository -> Node.js): repo hint "Public https:// URLs only"; `git@github.com:a/b.git` -> "SSH and git@ addresses are not supported. Use the public https:// address ..."; `http://...` -> "Use an https:// address; plain http:// is not supported."; Create Service disabled for each and for an empty URL. With `https://github.com/fishcharlie/HelloWorldExpressServer`, branch `master`: `POST /services 200` -> `POST /services/:id/deploy 200` -> canvas refresh; dialog closes.
- API: docker, react, nextjs, nodejs without `repoUrl` -> `400 {"error":"repoUrl required for docker/nodejs/nextjs/react services"}` (UI maps to "Enter the repository URL for this service type."); ssh URL -> `400 invalid_repo_url`; unknown type `postgres` -> `400 invalid_request`. No rows were created by the rejected calls.
- redis and mongodb (`mongo:7` is present locally) created and deployed via the API: both `deployed`.

### 4. Deploy, logs, redeploy - PASS (failure case below)
- First deploy: `deployed` in about 6 s; `http://<serviceId>.localhost/` -> `Hello World` 200 (both by name and with a `Host:` header on 127.0.0.1).
- Panel: badge DEPLOYED, commit `HEAD`, time, the URL as a link, "View logs". The canvas node said "Offline" until the page was reloaded, then "Online" (PROD-F4).
- Logs tab: `POST .../stream-ticket 200` (twice, StrictMode dev double effect) then one `GET .../stream?ticket=... 200`; badge "Live", "Source: clickhouse (0 total)", "No logs yet. Deploy a service to see logs here." (the hello-world app prints nothing; see PROD-F6 on the wording).
- Redeploy ("Deploy Latest"): the new row goes QUEUED (+0 s) -> BUILDING (+2 s) -> DEPLOYING (+6 s) -> DEPLOYED (+11 s), polling `GET /deployments` once a second. Afterwards only the new container `cp-<newDep>` exists, the URL still answers `Hello World`, and History lists the old one as STOPPED (DB: old row `deployed` with `stoppedAt` set). Stage tracker expanded: "Deployment successful", Initialization / Build / Deploy / Post-deploy all ticked.

### 5. Env vars - PASS
- Hints shown: "Names: letters, digits, _ . -.", "Values: a single line, up to 32 KiB ...", "Changes apply to the next deployment: redeploy to apply them."
- `bad key` -> 400, message "Invalid environment variable. Names use letters, digits, _ . - ; ...".
- Added `PORT`, `VFY_GREETING`, `VFY_TEMP`: list shows `••••••••••` for each; the plain value is not in the DOM. Eye on one row -> `GET /services/:id/env?reveal=true` -> only that row shows its value (other values not in the DOM); hide -> value gone from the DOM. Delete `VFY_TEMP` (no confirmation, see PROD-F7) -> `DELETE .../env/VFY_TEMP 200`.
- After the redeploy: `docker exec cp-<newDep> printenv VFY_GREETING` -> the value I set; `VFY_TEMP` absent.

### 4b. Failing deploy - FAIL (user sees no reason)
- Created a docker service through the UI with `https://github.com/fishcharlie/this-repo-does-not-exist-vfy` (valid https URL, repo missing). The dialog closed, the node appeared and said "Online" at once.
- The deployment stayed BUILDING for about 6 minutes (clone activity: 6 attempts, 10 s initial backoff, x2) and then turned FAILED. Temporal `deploy-<dep>` LastFailure: `git clone: ... remote: Repository not found. fatal: Authentication failed ...`.
- Panel after failure: badge FAILED, commit `HEAD`, time, "View logs". Logs tab: badge "Live", "Source: clickhouse (0 total)", "No logs yet. Deploy a service to see logs here." The canvas node still says "Online" (screenshot `pf/shots/18b-failed-logs.png`). Nothing anywhere tells the user why it failed or what to do.
- Side observation (operator/security, not user-facing): the clone error contains `/Applications/Cursor.app/.../askpass-main.js`: the dev worker inherited the IDE terminal's `GIT_ASKPASS`, so git asked the IDE for GitHub credentials. `credential.helper=` and `GIT_TERMINAL_PROMPT=0` do not stop `GIT_ASKPASS`. In the worker image this env var is absent; on a dev host the worker could clone a private repo with the developer's credentials. Routed to Security (PROD-F2).

### 3b. Canvas: positions, connections, auto-layout - PASS (API; browser drag not exercised)
- `POST /services/:id/position {"positionX":123,"positionY":456}` -> 200 `{"success":true}`, and `GET /projects/:id/canvas` returns 123/456 afterwards. `{"x":1,"y":2}` (the form CLAUDE.md documents) -> 400 `invalid_request` (PROD-F9, docs only; the UI sends positionX/positionY).
- `POST /services/connections` -> 200 with the row; again -> 409 "Connection already exists"; self -> 400 "Cannot connect service to itself" (both shown verbatim by the UI, which passes through server sentences). The canvas then reads "4 services • 1 connection".
- `POST /projects/:id/canvas/auto-layout` -> 200 with new positions. The UI has no auto-layout button; it runs it only when a new service would land on another (seen in the network log when the second service was created).
- Mouse drag and edge delete in the browser were not exercised: CDP `Input.dispatchMouseEvent` stalls for minutes in this headless Chrome. The code path (`onNodeDragStop` -> position POST, `onEdgesDelete` -> DELETE, rollback plus toast on failure) was read.

### 6. Managed DB Connection tab - PASS
- Redis and MongoDB panels have Deployments and Connection tabs (no Env Vars or Logs tab). Connection shows "Services in this project reach this database at the host below. It is not exposed to the internet; in development it is also available on localhost.", then Host `svc-<id>`, Port, (Mongo: User `admin`), Password, URL, Local URL, CLI, all secrets masked with `••••••••••` and a Copy button each.
- "Reveal secrets" -> `GET /services/:id/env?reveal=true&keys=REDIS_PASSWORD` (Mongo: `MONGO_INITDB_ROOT_PASSWORD`) only; "Hide secrets" masks again.
- Redis URL `redis://default:<pw>@svc-<id>:6379` from a container on `cp-proj-<projectId>`: `PONG`. Local URL `redis://default:<pw>@localhost:20022`: `PONG` (host redis-cli and a host-network container). Port bound to `127.0.0.1` only.
- Mongo Local URL `mongodb://admin:<pw>@localhost:20007/?authSource=admin` with `mongosh`: `ping` ok = 1.

### 7. Delete service - PASS
- Docker service (UI): dialog "Delete “vfy-final-broken”? Stops and removes the container and its URL. Removes env vars and connections. This cannot be undone. Services that use this one are not updated." with Delete service / Cancel -> `DELETE /services/:id?purgeData=false 202`; the node disappears at once and a toast says "Deleting… the service stops within a minute (a running build can take up to 3 minutes)."
- Redis (UI): the dialog adds "1 service is connected to this one and may break: vfy-final-node." and "Choose what happens to the stored data:" with "Delete database and its data" ("The data is erased for good, including data migrated from the earlier Infra Pilot version.") and "Delete service, keep data volume on disk" ("... Only the server administrator can recover or erase the data."). There is no plain Delete button for a managed DB. First click on purge arms it ("Click again to erase the data permanently"); after 6 s it went back to "Delete database and its data"; arm plus a second click -> `DELETE ...?purgeData=true 202`.
- API: managed delete without a choice -> 400 `purge_choice_required`; `purgeData=maybe` -> 400 `invalid_purge_data`; another user's service -> 404 `service_not_found`.
- Teardown result (all four services: docker, nodejs, redis purge, mongodb purge): no `cp-<dep>` containers left, both `cp-vol-<id>` volumes removed, no nginx route left, `http://<nodeServiceId>.localhost/` -> 404 `{"error":"not_found"}` (was `Hello World`); the connection disappeared with the Redis service. Service rows are soft-deleted (`deletedAt` set).

### 8. Errors, network failure, mobile
- Error sentences seen: "Invalid email or password.", "Too many requests. Wait about 6 seconds and try again.", "Your session expired, please sign in again.", "Password must be at least 8 characters.", the env-var and repo-URL sentences above, "Cannot reach the server. Check your connection and try again.". No raw `400: invalid_request` style text anywhere in the walkthrough.
- API blocked (CDP `Network.setBlockedURLs`): every screen shows "Cannot reach the server. Check your connection and try again.", but next to empty-state text that is false (PROD-F5).
- Mobile (390x844 emulation): full-screen "Desktop Required / Please access this website on a desktop computer for the best experience." PASS.

## Findings

[PROD-F1] severity: medium (open since the Plan 1 gate, backlog PROD-4; not a regression of this plan)
where: service panel for a failed deployment (`cp-ui/src/components/ServiceDetailsPanel.tsx`, `DeploymentStageTracker.tsx`); worker (`internal/workflows/deploy.go` retry policy)
problem: a failed deploy shows only the FAILED badge. The Logs tab says "Live", "No logs yet. Deploy a service to see logs here.", and the canvas node says "Online". The reason (here "Repository not found") is only in the Temporal UI. A clone of a missing repo is retried 6 times, so the user watches BUILDING for about 6 minutes first.
evidence: §4b; screenshot `pf/shots/18b-failed-logs.png`; Temporal `deploy-cmxzwa4p00014mn3nfbl01eoy` LastFailure.
fix: write the scrubbed failure message as a final `stderr` line in the deployment's logs (or a `lastError` field shown under the badge); make "repository not found / auth failed" a non-retryable error; Logs empty-state for a failed deployment: "This deployment failed before it produced logs." Keep it in the backlog with a roadmap phase if not fixed before merge.

[PROD-F2] severity: medium (Security to rate; dev host only)
where: worker git clone (`internal/worker/build/builder.go` `gitSafe`, `cmd/worker/startup.go` `prepareEnv`)
problem: the dev worker inherited the IDE terminal's `GIT_ASKPASS` (Cursor). `credential.helper=` and `GIT_TERMINAL_PROMPT=0` do not disable askpass, so git asked the IDE for the developer's GitHub credentials while cloning a user-supplied URL. A user of a dev-hosted instance could get a private repo of the operator cloned and built.
evidence: LastFailure text contains `/Applications/Cursor.app/Contents/Resources/app/extensions/git/dist/askpass-main.js` and `Missing or invalid credentials`.
fix: run git with `GIT_ASKPASS=` / `SSH_ASKPASS=` unset (or `GIT_ASKPASS=/bin/true`), `-c core.askPass=`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`; add a test.

[PROD-F3] severity: low (pre-existing UI)
where: landing page, `cp-ui/src/pages/LandingPage.tsx:191,208,341,951`
problem: every "Get Started" button opens Sign in, not Sign up; a new user must find "Don't have an account? Sign up".
fix: point Get Started to `/signup`.

[PROD-F4] severity: low (pre-existing UI)
where: canvas node, `cp-ui/src/components/ServiceNode.tsx:68,140`
problem: "Online" means "has at least one deployment". A failed or still-building service shows a green "Online"; a just-deployed one shows "Offline" until the canvas reloads.
fix: derive the node status from the latest deployment (Deploying / Online / Failed / Stopped) and refresh it with the panel's polling.

[PROD-F5] severity: low
where: projects page and service panel when the API is unreachable (`ProjectsPage.tsx`, `ServiceDetailsPanel.tsx`)
problem: the network error shows together with "No projects yet / Create your first project", "No deployments yet. Click Deploy Latest ..." and "No environment variables set." The user may think their data is gone.
fix: hide the empty states while the last load failed; show the error with a Retry button.

[PROD-F6] severity: low
where: Logs tab empty state (`components/LogViewer.tsx`)
problem: for a deployed app that writes nothing, and for a failed deploy, the text is "No logs yet. Deploy a service to see logs here." The service is already deployed. Build output is never shown (only container stdout/stderr).
fix: "No output from this deployment yet." (plus PROD-F1 for failures); release note: logs show the app's output, not the build.

[PROD-F7] severity: low (pre-existing)
where: Env Vars tab, Delete button
problem: deletes immediately, with no confirmation and no undo.
fix: confirm inline ("Delete VFY_TEMP?"), like the purge button.

[PROD-F8] severity: low (pre-existing placeholders)
where: user menu (`pages/ProjectsPage.tsx:258,267,296`, `pages/ProjectCanvasPage.tsx:473,482,510`); login page "Forgot password?" (`App.tsx:329`, `href="#"`)
problem: the menu shows a hard-coded `user@example.com`, "Free Plan", an inert Settings item and the avatar letter "U" for every user. "Forgot password?" does nothing, and password reset is an operator action.
fix: show the signed-in user's email and name initial (from `/auth/login`'s `user` or a `/me` call); hide Settings and Forgot password until they exist, or say "Ask your administrator to reset your password".

[PROD-F9] severity: low (docs)
where: `.claude/CLAUDE.md` API Endpoints ("`POST /services/:id/position` - Update node position `{x, y}`")
problem: the API takes `{positionX, positionY}`; `{x, y}` gets 400 `invalid_request`.
fix: correct the doc.

[PROD-F10] severity: low (release notes)
where: `docs/superpowers/release-note-plan1.md`, `release-note-plan2.md`; no Plan 3 note
problem: Plan 1 item 2 (Redis panel shows no password, "fixed in Plan 2") is now outdated: the Connection tab works. Item 3 says failure reasons are "planned for Plan 2", which did not happen (PROD-F1). Plan 2 says the rate-limit message is "Too many requests. Wait a moment and try again."; the UI now says "Wait about N seconds". There is no user-facing Plan 3 note. Plan 3 changes nothing users see (RabbitMQ/MinIO removal, prod compose behind Caddy, frozen Node), so a short note is enough.
fix: mark Plan 1 item 2 resolved; reword item 3 as "still open: see the Temporal UI (http://localhost:8233, workflow deploy-<id>); tracked in the backlog"; update the 429 sentence; add a release-note-plan3.md (or a section in the merge PR) with: "Nothing changes in the app. Self-hosters: run everything from control-plane-go (docker compose, migrate, api, worker); RabbitMQ and MinIO are gone; production runs behind Caddy with HTTPS (see runbook/prod-compose.md); the Node backend is frozen."

## Behaviour changes users notice since the Node backend
| Change | Visible and explained? |
|---|---|
| Forced re-login once at the API cutover; sessions now renew silently (15 min access, 30 day refresh) | Yes: login page says "Your session expired, please sign in again."; Plan 2 note explains. Verified refresh and expiry paths. |
| Env values masked, reveal per row, encrypted at rest; name/value rules; reserved names | Yes: hints on the tab, masked dots, eye icon; Plan 2 note. |
| Managed DBs: generated passwords, `default`/`admin` users, no public ports (dev: localhost only), Connection tab | Yes: Connection tab text says so; URLs verified working. Plan 1 note item 2 outdated (PROD-F10). |
| Delete is asynchronous; managed DB delete requires a purge/keep choice with a two-click purge | Yes: dialog wording is clear and verified; Plan 2 note matches. |
| Ownership: other users' resources are 404 | Invisible to normal use; Plan 2 note. |
| Redeploy retires the old container; History shows STOPPED | Yes, verified; Plan 1 note. |
| Stricter repo URLs (https only) and auth limits | Yes: field-level messages; 429 message with seconds (note wording outdated, PROD-F10). |
| Live logs over SSE with Live/Reconnecting badges | Yes; verified ticket flow. Build output not shown (PROD-F6). |
| Failure reasons not shown | Not explained in the UI; Plan 1 note says it was planned for Plan 2 (PROD-F1, PROD-F10). |
No feature present in the Node-era UI was found missing (project delete did not exist in Node either).

## Release-note lines users should see (Plan 3 / merge)
- "Nothing changes in the web app with this release."
- "A failed deployment still shows only 'failed'. The reason is in the Temporal UI (http://localhost:8233, workflow `deploy-<deploymentId>`). Showing it in the app is planned (backlog PROD-4)."
- "Deploys of a repository that does not exist or is private keep retrying for about 6 minutes before they show failed."

## Cleanup
- Deleted through the UI: `vfy-final-node`, `vfy-final-broken` (keep, no volume), `vfy-final-redis` (purge), `vfy-final-mongodb` (purge). No containers, volumes or routes are left.
- Left (no API to delete them): users `vfy-final-1@example.com`, `vfy-final-2@example.com`; project `vfy-final-proj` (`cmxzuqmge000smn3ng1xkpdzp`) and its Docker network `cp-proj-cmxzuqmge000smn3ng1xkpdzp`; four soft-deleted service rows; deployment rows; refresh-token rows.
- Headless Chrome stopped; scratch files in the session scratchpad `pf/`.

## Verdict
Every core flow works end to end on the live stack: sign up, login, logout, refresh, expiry and 429; projects; create, deploy, redeploy (old container retired), URL; env vars, including injection on redeploy; SSE logs; managed DB connection details that actually connect; delete with a purge choice and a complete teardown; humanized errors; the mobile screen. The open items are not regressions from Node. PROD-F1 (no failure reason) is the most painful for users and should be the first post-merge item. PROD-F2 goes to Security for rating before merge.

RESULT: APPROVE. **GO** from a product standpoint, on two conditions: PROD-F1 stays in the backlog with a roadmap phase, and the PROD-F10 release-note corrections ship with the merge PR.
