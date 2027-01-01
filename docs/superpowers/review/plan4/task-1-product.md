# Plan 4 Task 1: Product review (commit `9dfdc1a` (squashed into `abe3b03`))

Reviewer: Product (`docs/superpowers/agents/product.md`). Scope: `feat(go): service settings, new service types and build info columns (00005)`. Read-only: no code changed, dev stack not touched.

## What a user can notice

- Service JSON (`POST/GET /services`, canvas, owner queries) gains `settings` (12 keys; unset ones are `null`, `builder: "auto"`, `restartPolicy: "on_failure"`, `restartMaxRetries: 10`).
- Deployment JSON (`GET /deployments?serviceId=`) gains `builder` (null), `buildInfo` (null), `warnings` (`[]`).
- `POST /services` accepts `serviceType` `app`, `image`, `postgres`, `mysql`.
- `DELETE /services/:id` of `postgres`/`mysql` without `purgeData` → 400 `purge_choice_required`.

## Check 1: UI contract

Holds. The changes are additive only.
- `cp-ui/src/lib/api.ts` `apiFetch` does `res.json()` with type casts and no schema check, so unknown fields are ignored. `grep -rn "buildInfo\|warnings\|settings\|builder" cp-ui/src` → no hits: nothing reads the new fields.
- No request body echoes a service or deployment object back (every `JSON.stringify` in `src/` builds its body from named fields: positions, connections, env key/value, `commitSha`). The canvas PUT and `POST /services/:id/position` are unaffected.
- No field, status code or error string the UI relies on changed. `purge_choice_required` was already mapped (`serviceActions.ts` `DELETE_MESSAGES`).
- `npm run lint`: 0 errors, 5 warnings (pre-existing; the commit touches no UI file). `npm run build`: ok (the usual chunk-size notice). `npm run check:logic`: `ok: 76 checks passed`.

## Check 2: reachability of the new types

The UI's type list is fixed. `CreateServiceModal.tsx:5` `type ServiceType = "docker" | "nodejs" | "nextjs" | "react" | "mongodb" | "redis"`, and the pickers (`:26`, `:39`) offer only those. A UI user cannot create `app`, `image`, `postgres` or `mysql`. Only someone calling `POST /services` directly can. A service created that way does show up in the UI (see PROD-1).

## Findings

```
[PROD-1] severity: low
where: POST /services (internal/api/services.go:84-104, store.ValidServiceType); the UI for such a service:
       ServiceNode.tsx:67, ServiceDetailsPanel.tsx:695/782/811, DeploymentStageTracker.tsx:100,
       serviceActions.ts:185 (isManagedDb), DeleteServiceDialog.tsx:82
problem: The four new types are accepted at create, but none works yet, and the UI shows them wrongly:
  - postgres/mysql: Deploy takes the managed path. EnsureCredentials is a no-op (no Managed entry).
    EnsureVolume still creates the named volume. RunContainer then fails non-retryable
    `image_not_built_yet`. The UI shows the Node.js icon, the "Env Vars" tab instead of the connection
    tab, and build stages in the stage tracker for a build that never happens. The deployment ends
    `failed` with no hint why.
    Delete: isManagedDb() is false, so the dialog offers no keep/erase choice and sends `purgeData=false`.
    The API accepts that, and the empty `VolumeName(serviceId)` volume is left behind. No user data is
    lost, because the database never started.
  - image: Without a repoUrl, Deploy fails `repoUrl_required_for_build` at build. With a repoUrl it
    quietly builds the repo like `docker`. There is no way to set `settings.image` until Task 11's PATCH.
  - app: Builds like `docker` (GenerateDockerfile returns ""). Without a Dockerfile, buildx fails with a
    raw docker error. This is acceptable: it matches `docker`.
evidence: Code reading. The deploy_test case `TestDeployPostgresMySQLFailsImageMissingUntilManagedEntry` pins the
  postgres/mysql failure. `curl -X POST /services -d '{"projectId":P,"name":"db","serviceType":"postgres"}'`
  → 200, then deploy → deployment `failed`.
fix (recommended, not blocking): Refuse `image`, `postgres` and `mysql` at create with 400
  `service_type_not_available` until the task that makes them work ships: P2-4 for postgres/mysql, and
  Task 11 + P2-7 for image (Task 11 stores the image, P2-7 deploys it). This is a small change to the
  `createService` switch, plus a test. `app` can stay open, since it behaves exactly like `docker`.
  Why it is not blocking: the UI cannot reach these types, the plan says the running API is restarted only
  after Task 12, and nothing a user had before regresses. It becomes blocking if this API binary goes onto
  the dev stack before Task 11 rewrites `createService`.
```

```
[PROD-2] severity: low (plan gap, for Task 12 / P2-5)
where: docs/superpowers/plans/2026-10-11-go-plan4-railway.md Task 12 "Files" and Task 0 notes
problem: Task 12 lists DeleteServiceDialog.tsx and ServiceNode.tsx for the new types. But the helpers that
  decide what a user sees for a database are hard-coded to redis/mongodb in three more places that the
  plan does not name:
  `serviceActions.ts:185 isManagedDb` (drives the tabs, the delete choice and the redeploy branches in
  ServiceDetailsPanel), `DeploymentStageTracker.tsx:100 isManagedDbService` (a separate copy), and
  `serviceActions.ts:164 passwordEnvKey` / `:97 buildConnectionUrl` (these fall back to Redis's key and
  URL form for postgres/mysql).
  If only DeleteServiceDialog is fixed, a Postgres service will show "Env Vars", build stages, and a Redis
  connection string.
evidence: `grep -rn "isManagedDb\|isManagedDbService\|passwordEnvKey" cp-ui/src`.
fix: Add these to Task 12's file list (isManagedDb + the tracker copy, one shared helper with check:logic
  cases for all four DB types), and to P2-5 (passwordEnvKey/buildConnectionUrl for postgres/mysql, or replace
  them with the server's `GET /services/:id/connect`).
```

```
[PROD-3] severity: low (visible only in raw JSON today; matters at Tasks 10 and 12)
where: settings.restartPolicy in every service response (store default 'on_failure'); internal/runtime/docker.go runArgs
problem: Every existing service now reports `"restartPolicy": "on_failure"`, `"restartMaxRetries": 10`, but its
  container runs `--restart unless-stopped` (i.e. `always`).
  - App services: the mismatch lasts until Task 10. After that, an app's next redeploy changes how it
    behaves: a crash-looping app stops after 10 restarts, and an app that exits 0 is not restarted. This is
    Railway's default but a change from today's behaviour.
  - Managed DBs: the mismatch is permanent. Task 10 says managed DBs keep `unless-stopped`, yet the column
    says `on_failure`.
  The UI shows no settings today, so no user sees this yet.
evidence: migrations/00005_railway.sql (`restartPolicy ... DEFAULT 'on_failure'`). Plan Task 1 note ("existing
  services keep unless-stopped until Task 10") and Task 10 restart mapping ("Managed DBs keep unless-stopped").
fix: (a) Task 12's Settings tab must not offer or show a restart policy for managed DBs (or show "Always,
  managed"). Alternatively, Task 11's API reports the effective policy for managed types.
  (b) Add a release note at Task 10, below.
  (c) Optional: decide at Task 10 or 13 whether converted legacy services get `always` to keep today's
  behaviour. This is a CTO question. Task 13's "keep today's behaviour where Railpack differs" principle
  suggests `always`.
```

```
[PROD-4] severity: low
where: internal/api/services.go:101-102
problem: The 400 text "repoUrl required for docker/nodejs/nextjs/react services" now also fires for `app`,
  which it doesn't name. It is also a sentence, not an error code, so `humanizeApiError` cannot map it.
  It is reachable only through the raw API, because the UI checks repoUrl before sending.
evidence: `store.NeedsRepo` now includes TypeApp; the message is unchanged.
fix: In Task 11 (which rewrites createService), use a code such as `repo_url_required` and add it to `lib/errors.ts`.
```

## Check 3: behaviour changes and notes

- Task 1 itself needs no user-facing note: the UI looks and behaves the same, and the new types cannot be reached from it.
- If the dev API is restarted with this commit before Task 11, add a one-line note: "API-only: service types app/image/postgres/mysql are accepted but not deployable yet". Or better, do PROD-1's fix.

Release-note lines to carry forward:
- (Task 10) "Apps now use Railway's restart policy: on failure, up to 10 restarts. Before, apps always restarted. Change it under Settings → Deploy → Restart policy. Databases still always restart."
- (Task 12) The Settings tab is where users first see `settings`. Check PROD-3(a) there.

## Check 4 / 5: errors, regressions

- No new error reaches the UI from any UI flow. `purge_choice_required` for postgres/mysql cannot be hit from the UI (PROD-1), and it already has text.
- No regression: create, deploy, redeploy, logs, env, canvas, delete and the connection tab for docker/nodejs/nextjs/react/mongodb/redis are unchanged. Their request and response contracts gained fields only.

RESULT: APPROVE

(PROD-1 is recommended before the dev API runs this code; PROD-2 and PROD-3(a) go into Task 12 / P2-5; PROD-4 into Task 11.)
