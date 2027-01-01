# Plan 4 P2-6 (reference and shared variables): Product walk

Commit `45df7f3` (squashed; pre-squash `51a46a7`). I walked it in the browser at http://localhost:5173 (project `test`, dev API and worker rebuilt at HEAD). The steps and evidence are in `p2-task-6-verifier.md` § Feature.

## UI contract
- `POST /services/connections` still returns the connection object. It now also carries `suggestions`, an added field. `cp-ui` reads it in `ProjectCanvasPage.tsx`.
- New routes (`/projects/:id/variables`, `/projects/:id/references`) are used only by the new components. No existing field, status code or error string changed. The `reserved_env_var` message in `lib/errors.ts` was updated together with the namespace change.
- `EnvVarSection` moved out into `VariablesTab.tsx`. Adding, showing and deleting variables work as before.

## Flows walked
- Create a managed PostgreSQL: it deploys and shows Online.
- Shared variables dialog: empty state, add, masked row, Show/Hide, Copy ref, then the saved banner.
- Create an app from a repo and choose "Deploy later".
- Connect app → db on the canvas: the suggestion card, one-click add, then the toast.
- Variables tab: `${{` autocomplete (slugs, then keys with their source, keyboard Enter works), the reference hint, highlighted references once shown, an unknown-service warning in the add row and in the Raw editor, and the Raw editor round trip (showed "No changes" with the current values).
- Deploy: succeeds with resolved values. A bad reference fails with a clear `[error]` line and a "Deployment failed" banner in Logs.
- Delete services and the shared variable (through the API).

Overall look: consistent with the P2-5 dashboard polish. Theme tokens, monospace values, quiet bordered tables and purple accents read as Railway/Supabase-like. The dialog and the side panel are keyboard-usable.

## Findings

[PROD-1] severity: medium
where: Variables tab table (`cp-ui/src/components/VariablesTab.tsx`)
problem: a saved variable with a broken reference is not flagged in the table. Only the add row and the Raw editor show "No service … The deploy will fail with unknown_reference." The user learns about it only when a deploy fails.
evidence: I added `BAD_REF=${{nope-svc.X}}` and returned to the table: the row shows `••••••••`, Show and Delete, with no warning. The Raw editor does show the warning for the same value.
fix: run the same reference check on saved rows and show a warning icon or line on the row. The check needs only the key names from `/references`, not the values, so it can run while the row is still masked.

[PROD-2] severity: low
where: Variables tab table
problem: reference values (`${{verify-db.DATABASE_URL}}`, `${{shared.X}}`) are masked like secrets. They are not secret, and hiding them makes a wired-up service opaque: you must click Show per row to see which service it depends on. Railway shows references as chips.
evidence: after "Add DATABASE_URL" the row reads `DATABASE_URL ••••••••`.
fix: the API could return whether a value is a pure reference (or the reference text itself) so the UI can show it unmasked and highlighted. Values that mix a reference with literal text stay masked.

[PROD-3] severity: low
where: Deployments tab, failed row
problem: a failed deployment shows only `FAILED`. The reason (`unknown_reference`, with the key) appears only after clicking View logs.
evidence: the failed `cmycdojuu…` row shows "FAILED HEAD 01/01/2027, 08:03:04" and nothing else.
fix: show the failure's system `[error]` sentence (or its code) under the row. This is the pattern from before the task, and it matters more now that variable errors fail deploys.

[PROD-4] severity: low
where: system log line for `unknown_reference` (`internal/workflows/refs.go`)
problem: the sentence covers two cases: "there is no service named nope-svc in this project, or that service has no variable X". The resolver knows which case it hit. The UI hint already tells them apart ("No service "nope-svc" in this project").
fix: use two sentences, one for an unknown service and one for an unknown variable on a known service. Keep the `[unknown_reference]` code.

[PROD-5] severity: low
where: `${{` autocomplete (`ReferenceInput.tsx`)
problem: the list includes the service being edited (`verify-app` inside verify-app), and the right-hand column repeats the slug (`mongo   mongo`), which adds nothing. A self-reference is legal (it resolves to the service's own published or system values), but offering it first among the others is noise.
fix: show the service type or name in the right column (e.g. "PostgreSQL", "App"), and sort the current service last or leave it out.

[PROD-6] severity: low (carried from the Engineer's open questions)
where: canvas suggestion → open Variables tab
problem: the Engineer reports that the tab does not refresh when the suggestion adds a variable to the service whose panel is already open. I did not hit it, because I opened the panel after adding.
fix: refetch the variables after a successful suggestion add, or send an event the tab listens to.

Notes, not findings:
- A per-row Show fetches `?reveal=true` for all the service's values, as the old `EnvVarSection` did. The audit line records `filtered=false`. This is not a regression; the Raw editor needs all the values anyway.
- Malformed `${{db}}` is silently literal (Engineer open question 2). A UI hint would help, but it did not come up in the walk.

## Release-note lines
- New: **Reference variables.** Set a variable to `${{service.VAR}}` (for example `DATABASE_URL=${{db.DATABASE_URL}}`) or `${{shared.VAR}}`. The value is resolved each time the service deploys. A reference to a missing service or variable fails the deploy with `unknown_reference`. A reference to a database that has never been deployed fails with `unresolved_reference`.
- New: **Shared variables** for each project (the "Shared variables" button on the canvas). They are stored encrypted and masked.
- New: connecting an app to a database on the canvas offers to add its connection URL.
- New: a **Raw editor** (`KEY=VALUE` lines) in the Variables tab.
- Change: for managed databases, whole image setup namespaces are now reserved (`POSTGRES*`/`PG*`, `MYSQL_*`, `MONGO_INITDB_*`, any letter case), for example `MYSQL_USER`. Older rows can still be deleted.

RESULT: APPROVE (PROD-1 is worth doing before the Part 2 gate; the rest can go to the backlog)
