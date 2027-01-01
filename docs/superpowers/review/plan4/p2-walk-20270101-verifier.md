# Plan 4 Part 2 browser walk: Verifier, 2027-01-01 (HEAD b4b4e6f (squashed into e673ec1))

RESULT: PASS, with 5 minor UI issues (none blocking)

## Dev-stack actions (approved by the user 2027-01-01)

| Step | Result |
|---|---|
| Backup `pg_dump -U cp -Fc control_plane` into `~/cp-backups/pre-00006-20270101.dump` | PASS: 37,928 bytes. `pg_restore -l` shows "dbname: control_plane, TOC Entries: 68, Format: CUSTOM" |
| `migrate status` before | 00001 to 00005 applied, `00006 00006_railway_data.sql pending` |
| `migrate up` | PASS: `00006 00006_railway_data.sql applied 2026-12-31T22:54:17Z`. Every live service got a slug equal to its name (redis, mongo, port, cutover-broken-repo, portfolio, verify-redis, ...) |
| Rebuild into `~/cp-logs/bin/{api,worker}` | PASS |
| Stop the old API/worker through their pid files | Neither was running, so nothing was stopped |
| Start the API, worker (`RAILPACK_BIN=$HOME/bin/railpack`) and UI (`npm run dev`) | PASS: `/healthz` gives `{"ok":true}`. Worker log: `msg="worker up" taskQueue=deployments`, `reconciled nginx project networks attached=6`. UI at localhost:5173 answers 200 |

## Browser walk (Chrome, new tab, dev user from `POST /dev/login`)

The login page has no dev-login button. I called `/dev/login` from the page and put the tokens into `localStorage` `cp_token`/`cp_refresh`.

### (a) Enterprise look
- Login: centered card on a dark background, Infra Pilot mark, purple primary button. Clean. **PASS**
- Projects list: top bar (logo, Projects pill, "+ New Project", account menu), a "Projects" header with a subtitle, and the cards are real `<a href="/projects/:id">` links with an initial avatar and the created date. **PASS.** I did not see the skeleton: the list loads too fast on localhost.
- Canvas: the breadcrumb "← Projects / <name>", the "+ Add" button, the bottom-left zoom/fit/lock controls and the "N services • M connections" pill all render. **PASS**
- Service panel: `role=dialog`, `aria-modal=true`, `aria-labelledby=svc-panel-title`. Focus moves into the dialog on open (the × button). Escape closes it and focus returns to the canvas node ("Walk TestOnline" div). Tabs use `role=tab` with roving tabindex (0/-1/-1). ArrowRight×2 moves from Deployments to Settings with a visible focus ring. **PASS**

### (b) P2-1: names and slugs (throwaway redis services in project verify-p1t1a)
- I created a Redis "walk-test" from the UI (Add → Database → Redis, Name field marked "Optional"). It got the node "walk-test" and was deployed automatically. **PASS**
- The Settings tab shows the Name field with a Rename button and the helper text "Other services in this project reach this one at `walk-test.internal`". **PASS**
- Renaming it to "Walk Test" shows "Renamed. The private domain stays `walk-test.internal`." and the panel title updates. **PASS**
- Renaming it to "Shared" shows a red field and "The name "shared" is reserved for the project's shared variables. Choose another name." **PASS**
- Renaming it to "verify-redis" (a slug already used in the project) gives the 409 text: "Another service in this project already uses the private domain `verify-redis.internal`. Choose a name with different letters or numbers." The live preview reads "Renaming changes the private domain from walk-test.internal to verify-redis.internal…". **PASS**
- Two unnamed redis services created through the API (`POST /services {projectId, database:"redis"}`) were named `redis`/`redis` and then `redis-2`/`redis-2`. **PASS**

### (c) P2-3: private networking
- On the app service "port" (project test), Settings → Networking shows the Public URL `http://cmo1ujuuq00085j3nile889vw.localhost` and the Private domain `port.internal` ("Other services in this project reach it at this name…"). **PASS**
- `docker inspect` on the walk-test container: aliases on `cp-proj-cmuy2a1mw…` are `[svc-cmyc5x38m0002fk3nqvlfhl0n walk-test.internal]`. **PASS**

### (d) Part 1: a legacy nodejs service shows no Deploy button and the builder_removed sentence
The dev DB has no nodejs/nextjs/react rows, so this cannot be walked with real data without a DB write. Instead I patched `window.fetch` in the tab, client-side only (no DB write; I reloaded the tab afterwards), so the `docker` service cutover-broken-repo was reported as `nodejs`. The panel then showed the banner "This service uses the old Node/Next/React builder, which has been removed. It cannot deploy until you switch it to auto-detect…" with "Switch to auto-detect". The Deployments tab has **no Deploy button** and reads "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again." **PASS (mocked response)**. The real `docker` row keeps "Deploy Latest" and the Dockerfile-builder banner, which is correct.

## Issues (minor, not blocking)
1. **[UI-1] The browser tab title is "cp-ui"** on every page; for an enterprise look it should be "Infra Pilot" or "<project> · Infra Pilot". File: `cp-ui/index.html` (`<title>`).
2. **[UI-2] The Add menu opens at the top-center of the canvas, not anchored under the "+ Add" button** at the top right; it reads as detached. File: the canvas Add menu in `cp-ui/src/pages/` / `components` (popover position).
3. **[UI-3] A new service is placed off-screen**: after creating walk-test, the node appeared below the visible area and needed Fit View. Suggest fitView or centering on create.
4. **[UI-4] The Settings helper copy contradicts the rename result**: after a cosmetic rename ("Walk Test" → "Renamed. The private domain stays walk-test.internal."), the static helper under it still says "The private domain follows the name: a rename changes it on the next deploy." File: `cp-ui/src/components/ServiceSettingsTab.tsx` / `cp-ui/src/lib/serviceName.ts`.
5. **[UI-5] The Connect tab HOST for managed DBs shows the `svc-<id>` alias** (`svc-cmyc5x38m…`), not the friendlier `<slug>.internal` that P2-3 introduced. Both resolve, but the panel is inconsistent with Settings. Also the type label reads "Nodejs" (casing). Files: the Connect tab component for databases; the service type label map.
- Data, not code: in project "test", the stored positions of cutover-broken-repo and port overlap on the canvas, and connection edges run through the nodes. A pre-existing layout; Auto-layout would fix it.

## Cleanup
- Deleted walk-test (`cmyc5x38m0002fk3nqvlfhl0n`), redis (`cmyc5yqn70005fk3nikzrvy0l`) and redis-2 (`cmyc5yqnc0006fk3n0d3oi44m`) through `DELETE /services/:id?purgeData=true`. Each answered 202. 15 s later there was no container, volume or route file left for them.
- No other service was changed or deployed. The worker log shows no new ERROR lines (the last ERRORs date from 2026-12-31 15:42, a run before this one).

## State left
API (`~/cp-logs/bin/api`, pid in `~/cp-logs/go-api.pid`), worker (`~/cp-logs/bin/worker`, `go-worker.pid`) and UI (`npm run dev`, `cp-ui.pid`) are all running. The dev DB is at goose version 6. The backup is `~/cp-backups/pre-00006-20270101.dump`.
