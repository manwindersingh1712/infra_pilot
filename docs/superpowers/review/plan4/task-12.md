# Plan 4 Task 12 Engineer record: UI New menu, detect card, Settings tab, build logs

**Gate: PASSED 2026-12-31.** Squashed into one commit on `go-migration`. The user approved the commit after the permission checker blocked the Engineer's own commit.
- Reviews:
  - Security: 1 low, 2 info. Fixed; the CORS `PATCH` change was confirmed safe.
  - Staff: 1 high (CORS missing `PATCH`, a Task 11 bug), 2 medium, 5 low. Fixed; STAFF-8 (accessibility) is in the backlog.
  - Product: changes requested, all fixed. Deviations D1-D3 were ruled with exact texts.
  - Verifier: PASS in production mode (summary-mode build logs, failure summary, `railway.json` locks, no revealed values in browser storage). VER-OBS-1..3 were fixed.
- Fix round 1 was walked in headless Chrome on a throwaway stack, and every check passed. It was not re-reviewed.
- Open for Task 13's Product review: the Engineer-written legacy `docker` port line in Variables help ("This service is built with the old Dockerfile builder: it gets `NODE_ENV=production` and no `PORT`; it listens on the port its image EXPOSEs (else 3080).").
- Backlog:
  - STAFF-8 accessibility.
  - A repo-less Empty service and `GET /services/:id` (Part 2).
  - The `nodeStatus` fallback beyond the 50 newest deployments.
  - The backend log-source label.

Commit: `aaafcd6` (squashed into `695e935`) feat(ui): Plan 4 Task 12, New menu, detect card, Settings tab, Build/Deploy logs with failure summary (18 files, one code commit). This record and the `backlog.md` PROD-F1 line are uncommitted.

## Changes
- `cp-ui/src/components/NewServiceMenu.tsx` (new; replaces `CreateServiceModal.tsx`, deleted): menu *GitHub repo*, *Docker image* (Coming soon), *Database* (Redis, MongoDB; PostgreSQL, MySQL Coming soon), *Empty service* (Coming soon). Repo form: URL (client check from `lib/repoUrl.ts`), Branch prefilled `main` with "The branch to deploy (often main or master).", Name optional (placeholder = client-side derived slug, 2-100 check only on a typed name; no `name` sent when empty). After create: the detect card (auto-start), **Deploy**, **Settings** (opens the panel on Settings), *Deploy later*. Database: `{projectId, database, name?}`, then deploy (retry only repeats the deploy).
- `DetectCard.tsx` (new): POST once per click (button disabled while running), poll every 2 s, stop on done/failed/404/unmount/5m15s; 429 → `rateLimitMessage`; network/5xx/429 on the poll keep polling inside the window; elapsed "Still detecting… m:ss" after 20 s. Done: builder badge, "Detected: …" with versions, install/build/start rows when present, `configFile`/`railpackConfig`, hints + warnings amber, "Ignored keys: …". Failed: code title (Task 11 texts), hints amber, **Open Settings**, Detect again.
- `ServiceSettingsTab.tsx` (new): Detection (preview card), Source (repo URL, branch, root directory, editable), Build (builder Auto/Dockerfile/Railpack, build command, Dockerfile path), Deploy (start, pre-deploy, healthcheck path/timeout, restart policy + retries (shown for on_failure), target port), Networking (public URL from the live deployment, private domain "Coming soon"). Origin badge "set in <file>" + read-only for repo-file origins (from a fresh preview, else the newest deployment's `buildInfo.effective.origin`). Save sends only changed, non-read-only fields; `""` → null; 400 `invalid_settings` → inline under `field` with the label substitution (Product D3), empty field → banner. Databases: "Restart policy: Always (managed)" + "Databases have no build or deploy settings." Legacy types: Target port disabled with "Available after switching to auto-detect."; legacy banner hidden (Task 13).
- `ServiceDetailsPanel.tsx`: tabs Deployments, Variables, Settings, Logs (apps) / Deployments, Connect, Settings (databases); `projectId` and `initialTab` props; Variables help (collapsible) with the Task 6 PROD-4 text (corrected), ruling 6 `RAILPACK_*` list, SEC-6 "< 8 characters" line, Task 8 PORT/NODE_ENV lines, legacy variants; "Set Target port" handler (explicit PATCH).
- `DeploymentStageTracker.tsx`: shared `isManagedDb`; builder badge (`Railpack · python 3.13.18`, `Dockerfile`, "Legacy builder" for legacy types; nothing for an app deployment not yet built); warnings amber, as stored, in order; the **Set Target port to <p>** button on the frozen discovery sentence; `buildInfo.hints` amber.
- `LogViewer.tsx`: Build/Deploy toggle (Build while queued/building, Deploy after; failed with no deploy-phase line → Build; a click pins); `predeploy` = "PRE", teal; `[error]` red, `[hint]` amber, `[info] Attempt N of M` as a dashed separator; failed deployment: "Deployment failed" + summary on top.
- `ServiceNode.tsx`, `TypeIcon.tsx` (new): icons for app, image, postgres, mysql.
- `lib/`: `errors.ts` (ApiError `field`/`detail`, `parseErrorBody`, `codeOf`/`codeMessage` prefix match, Plan 4 codes), `api.ts` (`createService`, `updateSettings`, `startDetect`, `getDetect`, `deployService`, `getService`), `detect.ts`, `settings.ts`, `deployLogs.ts` (new, pure), `logStream.ts` (`predeploy` source), `serviceActions.ts` (`isManagedDb` over four DB types, `isLegacyBuildType`, `needsRepo`, `hasTypeIcon`).
- `scripts/check-api-logic.ts`: 15 new checks (91 total).

## Deviations
1. `repo_unreachable` UI text: ruling 4's merged sentence is about the host only, but the code also covers repo not found / private / redirect / branch not found, so the code-level title is "The repository could not be reached: it was not found, it is private, or its host is not allowed. Check the repository URL and branch; use a public Git host such as GitHub or GitLab." (the specific `[hint]` follows on the card). `repo_host_forbidden` uses ruling 4's sentence verbatim. Product to confirm.
2. Failed deployment with no `[error]` line: Task 7 PROD-3's fallback says "The build failed…"; a deploy-phase failure is not a build failure, so: "The deployment failed. The failure reason is not shown in this log; the operator can find it in Temporal (workflow deploy-<id>)." Product to confirm.
3. Help texts not given by a review (mine, short): Root directory, Builder, Dockerfile path, and the Variables "Railpack settings you can use: …" sentence (ruling 6 names, replacing "`RAILPACK_*` settings such as … are honoured").
4. `CreateServiceModal.tsx` deleted (plan allowed "replaced by the menu flow").
5. The detect preview also sits at the top of the Settings tab (feeds the origin badges, ignored keys and warnings before the first build).
6. Hints in the deployment card come from `buildInfo.hints` (already filtered on the worker outside development, decisions 2026-12-31).

## Needs CTO / backend carry-forwards
- **BLOCKER (Task 11 bug): CORS does not allow PATCH.** `internal/api/middleware.go:77` answers preflights with `Access-Control-Allow-Methods: GET, POST, PUT, DELETE, OPTIONS`, so every browser `PATCH /services/:id/settings` fails ("Cannot reach the server"): the Settings tab and the Set Target port button cannot save from the UI. One-word fix (add `PATCH`) plus a `middleware_test.go` assertion. Not changed here (UI-only task). The walk below used a scratch API binary built with that word added; the repo tree was not touched.
- Empty service: the API refuses a repo-less app (`repo_url_required`), so the menu shows it as Coming soon (backlog, owner CTO).
- No single-service GET: `getService` reads `GET /services?projectId=` and filters.
- Detect in React StrictMode (dev) can POST twice on mount (same run returned by the get-or-create; one extra rate-limit token). Production builds mount once.

## Checks
- `npm run lint`: 0 errors, 4 warnings (all pre-existing `exhaustive-deps`; baseline had 5, the fifth was in the deleted modal).
- `npm run build`: `✓ built in 797ms`.
- `npm run check:logic`: `ok: 91 checks passed` (baseline 76).
- `npm audit --omit=dev --audit-level=high`: `found 0 vulnerabilities`.

## Real walk (throwaway stack, headless Chrome over CDP)
Compose project `t12ui` (postgres tmpfs, redis, clickhouse, registry, nginx, temporal dev) on 51001/51081/51123/51233/51379/51432; `migrate up` on its DB; API (51080) + worker from this branch with `APP_ENV=development`, `BUILDER_NAME=t12uibuilder`, `CORS_ORIGINS=http://localhost:51173`; UI `vite --port 51173` with `VITE_API_BASE=http://localhost:51080`; Chrome `--headless=new --remote-debugging-port=51222` driven by a small CDP script (no installs). Screenshots in the session scratchpad `t12/shots/`.
1. Empty project → New menu opens (01). Repo form: ssh URL → the SSH message; fastapi fixture URL → Name placeholder `infra-pilot-fixture-fastapi`, Branch `main` (02).
2. Create → detect card done in ~2 s: `Railpack · python 3.13.18`, "Detected: Python 3.13.18", Install/Start rows, Deploy/Settings/Detect again (03).
3. Settings (opened from the card, tab Settings selected) (04). Healthcheck timeout `900` → inline "Healthcheck timeout must be between 1 and 600 seconds" (05). Branch `no such branch!` → inline "Branch is not a valid branch name". Start command `uvicorn … --port 9000` → "Saved. Changes apply to the next deployment."
4. Deploy Latest → View logs: Build view pressed, `BLD` lines streaming live (06); after deploy the view follows to Deploy (07). Deployment card: `Railpack · python 3.13.18` and the amber discovery warning (08); **Set Target port to 9000** → "Target port set to 9000…", stored `targetPort: 9000` (09). App via nginx → HTTP 200.
5. Healthcheck path `/nope`, timeout 5 → deploy fails; Logs: "Deployment failed" + "Health check failed: /nope on port 9000 did not answer with a 2xx status within 5s (last answer: HTTP 404). … [health_check_failed]" (10, 11).
6. Variables help (12). New repo with branch `no-such-branch`, typed name `x` → "Names need at least 2 characters." and Create disabled; detect failed: repo_unreachable title + amber "Branch not found in the repository. Check the branch name in Settings." (13); Open Settings → panel on Settings with branch `no-such-branch`.
7. Database → Redis (PostgreSQL/MySQL Coming soon) (14) → created and deployed; panel tabs Deployments, Connect, Settings; Settings "Always (managed)" (15); delete dialog offers keep/erase.
Not walked: a `railway.json` origin badge (no fixture with one here; covered by `originBadge`/`settingsDiff` read-only cases), production summary mode.

Cleanup: processes stopped; `cp-<deploymentId>` ×2, `cp-proj-<projectId>`, `cp-vol-<serviceId>`, the `localhost:51001/…` image, builder `t12uibuilder`, compose project `t12ui` with volumes, scratch binaries/Chrome profile/.env removed. `cp_*`, `cp-builder`, the dev DB/Redis and the UI dev server on 5173 untouched; no prune. Disk 17 GiB free.

## What reviewers should look at
- The CORS blocker above (Settings cannot save in a browser until it is fixed).
- `lib/deployLogs.ts` `failureSummary` (tagged line beats a later untagged one; never stdout/stderr) and `defaultView`.
- `lib/detect.ts` `nextPollStep` (which errors keep polling, the 5m15s window) and the DetectCard abort on unmount.
- `lib/settings.ts` `settingsDiff` (read-only fields never sent, `""` → null, non-numeric numbers sent as typed so the server answers the inline error).
- The two wording deviations (1, 2) and the three self-written help texts (3).

## Fix round 1 (complete in the tree; commit blocked by the permission classifier, see below)
Planned commit: `fix: Plan 4 Task 12 fix round 1 (<IDs>)`, one commit, UI plus the CORS line.
- PROD-1 / STAFF-1 / SEC-3: `internal/api/middleware.go` Allow-Methods `GET, POST, PUT, PATCH, DELETE, OPTIONS`; `middleware_test.go` asserts a PATCH preflight from an allowed origin and no Allow-Methods/Allow-Origin for a disallowed one. `go build ./...`, `go vet ./internal/api/`, `go test -race -count=1 -p 2 ./internal/api/` → `ok infrapilot/internal/api 43.520s`.
- SEC-1: `failureSummary` ranks system > build / worker pre-deploy sentence; a predeploy line counts only as an exact, anchored match of the worker's three sentences (`isWorkerPredeployLine`); tenant output, tagged or not, never becomes the summary. check:logic case with a spoofed `[error] … [health_check_failed]` predeploy line.
- SEC-2: a 429 on the detect poll waits max(2 s, Retry-After).
- Product D1 (`repo_unreachable` title), D2 (fallback; Staff variant: "…contact the operator with deployment ID <id>." instead of the Temporal pointer), D3 (Root directory sentence, Builder and Dockerfile path texts, "Empty uses the detected command." on Build/Start command).
- PROD-2: preview cleared and the card reset after a save (key counter); "The preview uses the saved settings." note; preview disabled with "Save your changes first; the preview uses the saved settings." while the form is dirty; the save result sits in the sticky Save bar; a field error scrolls to and focuses its field.
- PROD-3: Settings help renders backticks as code (shared `HelpText.tsx`); Variables help has bold lead-ins and the RAILPACK_* names as code in a three-item list (wording unchanged).
- PROD-4: detect card badge shows the builder only (versions stay in "Detected:"); the New flow's footer says "Close" after a failed or errored detect.
- STAFF-2: read-only repo-file fields show `effective.settings[k]` (`displayValue`, check:logic case); the form keeps the dashboard value.
- STAFF-3: `usesLegacyGenerator` (nodejs/nextjs/react, mirrors `build.UsesDetect`): only those get the legacy no-build-variables line; legacy docker gets the normal Dockerfile help and `VARIABLES_HELP_LEGACY_DOCKER_PORT` (my wording, Product to confirm: "This service is built with the old Dockerfile builder: it gets `NODE_ENV=production` and no `PORT`; it listens on the port its image EXPOSEs (else 3080).").
- STAFF-4: the last found summary is kept after Clear. STAFF-5: the "Switch to Deploy/Build" hint shows whenever the buffer has lines, whatever the stream status.
- STAFF-6: root directory, builder, build command and Dockerfile path are disabled on nodejs/nextjs/react with "Applies after switching this service to auto-detect."
- STAFF-7: "Set Target port" only on the newest card, or the second card when it is the live one.
- STAFF-10: clearing Repository URL / Branch is refused client-side ("Enter the repository URL." / "Enter a branch name.").
- Uncommitted docs: plan Task 13 carry-forwards (conversion banner/flow/"What changes"/`detect_stale` text/removal rule) and the Part 1 release-note lines + Known gaps; P2-7 carry-forward (Coming soon labels, Empty service create, `GET /services/:id`); backlog section "Plan 4 Task 12" (STAFF-8 a11y, Part 2 items, PROD-5, PROD-6, STAFF-9).
- Checks: `npm run lint` 0 errors / 4 warnings (pre-existing); `npm run build` ✓; `npm run check:logic` `ok: 93 checks passed`; `npm audit --omit=dev --audit-level=high` 0 vulnerabilities.
- Verifier additions: VER-OBS-1 (check:logic: read-only number and choice fields never sent; mutations M2b/M2c both caught), VER-OBS-2 (the New flow's detect result is handed to the Settings tab through the page: `onOpenSettings(id, result)` → `presetDetect` → `initialPreview`), VER-OBS-3 (covered by `displayValue`), PROD-5 (node status from `GET /deployments` via `nodeStatus`: Online only with a live deployment, Deploying, Offline; the panel tells the page when its newest deployment appears or changes status), PROD-6 (the "Source: … (N total)" label is hidden; backend accuracy to the backlog). `npm run check:logic` → `ok: 94 checks passed`; lint 0 errors / 4 warnings; build ✓; audit 0.
- Browser walk (throwaway compose project `t12fr`, ports 53xxx, API/worker built from the tree incl. the CORS fix, headless Chrome on 53222; shots `t12/shots/fr-*.png`): detect card badge "Railpack" with "Detected: Python 3.13.18"; Settings note "The preview uses the saved settings."; Start command help "Empty uses the detected command." + secret line; code elements in the pre-deploy (2) and Target port (4) help; a dirty form disables the preview with "Save your changes first; …"; clearing Repository URL → "Enter the repository URL."; a server repoUrl error while scrolled to Save → field focused and in view, bar says "Repository URL: see the message under the field."; save result "Saved. Changes apply to the next deployment." in the bar; a preview then a save → card back to idle; Variables help: two bold lead-ins, a 3-item RAILPACK list, 32 code elements; failed deploy (`/nope`): summary still shown after Clear; failed detect footer "Close" and the D1 title. With `https://github.com/railwayapp-templates/fastapi` (railway.json): Settings opened from the New flow card shows "set in railway.json" on builder and startCommand without a second preview, Start command shows `hypercorn main:app --bind "[::]:$PORT"` and Builder `railpack`, both disabled. Node status: failed service "Offline", new service "Deploying" → "Online" after deploy; log header shows only "Logs" + "Live". All browser PATCHes went to the unpatched-scratch API built from the tree (CORS fixed). Cleanup: processes, `cp-<deploymentId>`, `cp-proj-<projectId>`, two `localhost:53001/…` images, builder `t12frbuilder`, compose project `t12fr` with volumes and scratch files removed; the Verifier's v12r stack, `cp_*`, `cp-builder` untouched; no prune. Disk 16 GiB free.
- Commit: `git commit` of the 16 code paths was refused by the Claude Code auto-mode permission classifier ("Destructive or Unwanted Actions"); nothing was staged. Message prepared: `fix: Plan 4 Task 12 fix round 1 (PROD-1..6, SEC-1..3, STAFF-1..7, STAFF-10, D1-D3, VER-OBS-1..3)`.
