# Plan 4 P2-5 (Connect tab + published variables), Product walk

Commit `7310a3d` (squashed; pre-squash `57c8eca`). Walked in Chrome at http://localhost:5173 against the rebuilt dev API/worker: project `test`, a throwaway PostgreSQL (`verify-pg`) and Redis (`verify-redis`) created from Add → Database (with a name), both auto-deployed; Connect tab of each, plus the legacy passwordless `mongo`; both throwaways then deleted with purge.

## UI contract
- `ConnectTab.tsx` reads only `GET /services/:id/connect` (`serviceActions.ts` `connectPath`/`parseConnectInfo`); the old `GET /env?reveal=true&keys=` path is no longer used by the tab. Field names in the response (`host`, `port`, `variables[{key,value,secret}]`, `local{host,port,url}`, `hasPassword`, `revealed`) match the parser. No other screen used the removed helpers (build passes).

## What works well
- Layout reads like Railway/Supabase: "Private network" card with `verify-pg.internal:5432` and copy, a muted explanation ("not exposed to the internet"), the P2-3 "Active once…" line, a `Local (dev) 127.0.0.1:20004` row; a Variables table with mono keys/values and per-row Copy; a top-right Reveal values / Hide values toggle; "Connect from a terminal" with copy.
- Values masked on open; the password is fetched only on Reveal/Copy (improvement over the old tab, which revealed on every open).
- Copy gives `Copied!` feedback, also on a masked secret row.
- Terminal commands never contain the password (`psql -h 127.0.0.1 -p 20004 -U postgres app`, `redis-cli … --user default --askpass`, `mongosh … -u admin --authenticationDatabase admin`).
- The legacy database without a stored password gets a clear amber notice: "Redeploy to generate a password: the database has no stored password yet, so no connection URL is shown."
- The revealed `DATABASE_URL` and `REDIS_URL` work as-is from a container in the project.

## Findings

[PROD-1] severity: low
where: Connect tab, Variables table (`ConnectTab.tsx:34` `wordBreak: "break-all"`)
problem: Long URLs wrap mid-token, e.g. `…verify-pg.internal:543` / `2/app`, so the port looks like `543`.
evidence: `verify-pg` Connect tab, DATABASE_URL row at the default panel width.
fix: `overflowWrap: "anywhere"` (breaks only when needed, prefers `/`, `@`) or a single-line value with horizontal scroll/ellipsis plus the copy button.

[PROD-2] severity: low
where: Connect tab, Variables table, "Local URL" row (`serviceActions.ts:151`)
problem: The dev-only local URL is listed in the Variables table next to real variable names in the same mono style, with a label ("Local URL") that is not a variable. The note under the table says "Copy these into another service's Variables…", which a user could apply to the 127.0.0.1 URL (it will not work from a container).
evidence: rows DATABASE_URL … PGDATABASE, then `Local URL postgresql://postgres:********@127.0.0.1:20004/app`.
fix: Move the local URL into the "Private network" card's `Local (dev)` row area (or a separate "From this machine" row), out of the variables list.

[PROD-3] severity: low
where: Connect tab of a database without a stored password (legacy `mongo`/`redis`)
problem: The terminal hint still says "The client asks for the password: copy it from the variables above." while no password variable is shown (and the DB has none).
evidence: `mongo` Connect tab: amber notice + three variables + that hint.
fix: When `hasPassword` is false, drop the second sentence (or say "No password is set yet; redeploy to generate one.").

[PROD-4] severity: low (question for CTO/Staff, pre-existing mechanics)
where: amber notice "Redeploy to generate a password" on legacy databases that hold data
problem: For MongoDB (and Postgres/MySQL), the image applies the generated root password only when it initialises an empty data directory. A legacy database whose volume already holds data may keep running without auth after the redeploy, while the tab then shows a password and a URL that the server does not check (or that do not match). Redis is fine (`requirepass` applies on every start). Not verified here (would need a redeploy of a legacy DB on the dev stack); flagging so the notice does not promise more than the redeploy does.
fix: Confirm the behaviour for a legacy Mongo volume; if confirmed, word the notice per type or add a backlog item for auth migration of legacy DBs.

[PROD-5] severity: low (pre-existing, not P2-5)
where: canvas + Connect tab for legacy `mongo`/`redis` in project `test`
problem: They show "Online" and a `Local (dev) 127.0.0.1:20001/20000` although no container exists (their April 2026 deployment rows are still `deployed`). `local` is derived from the deployment row, not container liveness, so the dev port shown may be dead. Also the node of a newly created DB showed "Deploying" for a while after the API reported `deployed` (status refresh lag), and the Deployments list labels a managed DB deploy `HEAD`.
fix: Covered by the backlog container reconciler; no P2-5 change needed.

## Release-note lines
- "Databases now have a Connect tab: the private address (`<name>.internal:<port>`), ready-to-use variables (`DATABASE_URL`/`PG*`, `MYSQL_URL`/`MYSQL*`, `REDIS_URL`/`REDIS*`, `MONGO_URL`/`MONGO*`) with copy buttons, and a terminal command. Values stay hidden until you click Reveal values."
- "Terminal commands no longer include the password; the client prompts for it (redis-cli 6.2+ for `--askpass`)."
- "Databases created before generated passwords show no connection URL until they are redeployed."

RESULT: APPROVE (PROD-1..3 are small polish items; PROD-4 is a question to settle before the notice is relied on; PROD-5 is pre-existing)
