# Plan 4 Task 12 Staff review: UI New menu, detect card, Settings tab, build logs

Reviewer: Staff. Commit `aaafcd6` (squashed into `695e935`) (18 files, cp-ui only). Read-only. Inputs: plan "### Task 12" with every carry-forward (Tasks 1, 2, 4-11), Engineer record `task-12.md` (deviations 1-6, needs-CTO), `.claude/CLAUDE.md` API section, `review/plan4/task-{8,10,11}-product.md` "Task 12" sections, backend `internal/api/{middleware,settings}.go`, `internal/svcconfig/merge.go`, `internal/workflows/{activities,predeploy}.go`, `internal/worker/build/builder.go`.

## Checks (run by me)
- `npm run lint`: 0 errors, 4 warnings (all pre-existing `react-hooks/exhaustive-deps` in `ServiceDetailsPanel.tsx` 115/597/614 and `ProjectCanvasPage.tsx` 73; none in new files).
- `npm run build`: `✓ built in 820ms` (only the existing >500 kB chunk notice).
- `npm run check:logic`: `ok: 91 checks passed`.
- `CreateServiceModal`: no reference left under `cp-ui/src` or `cp-ui/scripts`; mentions remain only in historical review docs and plans.
- `KNOWN_CODE_TAGS` (`lib/deployLogs.ts`) matches every `[code]` the worker appends in `activities.go`/`predeploy.go`; a retried line ends in ` Retrying.` after its tag, so it counts as untagged, which is right (only the final attempt's line is "tagged").
- Origin keys: `svcconfig.Merge` labels each field by its JSON name, the same names as `FIELD_LABELS`/`TEXT_FIELDS`, so `readOnly` and the badges line up.
- Raw hints outside development: filtered on the worker when the detect result / `buildInfo` is stored (decisions 2026-12-31; `workflows/detect_test.go` raw rows). The UI shows what the API returns, which is right.

## Carry-forward conformance (one by one)
| Item | Status |
|---|---|
| Task 0: tabs Deployments/Variables/Settings/Logs, Connect for DBs | done |
| Task 0: typed wrappers `createService`, `updateSettings`, `startDetect`, `getDetect` on `apiFetch` | done (+ `deployService`, `getService`) |
| CTO-3 poll (2 s, stop on done/failed, unmount; window amended to 5m15s) as a pure helper with cases | done (`nextPollStep`, `pollDetectRun`; fake-clock cases incl. abort and window) |
| CTO-4: failed deployment shows last `[error]` line; `repo_unreachable`/`repo_host_forbidden` texts; PROD-F1 marked in backlog | done (backlog edit uncommitted, as recorded) |
| errors.ts codes (`service_type_retired`, `invalid_settings`, `detect_failed`, `detect_timeout`, `invalid_root_directory`, `predeploy_failed`, `invalid_port_variable`) | done |
| LogViewer `build`/`predeploy` labels and colours | done (BLD, PRE teal) |
| ServiceNode icons app/image/postgres/mysql | done (`TypeIcon`) |
| DeleteServiceDialog: every managed type has keep/erase | done via shared `isManagedDb` (check covers postgres/mysql) |
| Pure helpers (detect texts, origin badges, settings diff) in check:logic | done |
| T1 PROD-2: one `isManagedDb` over four types, cases per type | done (`DeploymentStageTracker` copy removed) |
| T1 PROD-3: DBs show "Always (managed)" | done |
| T1 STAFF-2/PROD-4: image/Postgres/MySQL "coming soon"; `service_type_not_available`, `repo_url_required` | done |
| T1 STAFF-7/SEC-2: command-field hint | done (build, start, pre-deploy) |
| T2 STAFF-4: `ignored` and `warnings` on the detect card and in Settings | done |
| T2 STAFF-1: cleared text field sends `null` | done (`settingsDiff` cases) |
| T4 STAFF-1: card and Settings badges read `effective.settings` / `effective.origin` | **partial**: `effective.origin` drives the badges; `effective.settings` is never read (STAFF-2) |
| T5 STAFF-8: `buildInfo` with only builder/providers guaranteed; failed deployment keeps builder | done (`parseDetectResult` defaults; minimal-shape case) |
| T5 PROD-2: prefix before `:`; `worker_misconfigured`, `invalid_build_source` | done |
| T5 PROD-1: missing-Dockerfile hint reword | done earlier (`build/detect.go:332`) |
| T6 / T6 PROD-4: Variables help (corrected sentence, `ARG KEY` stays empty, `RUN --mount=…,env=KEY`, `# syntax`, `ARG secrets-hash`, <8 chars not masked), legacy text | done for app; **wrong for legacy `docker`** (STAFF-3) |
| T7 ruling 2: raw hints never reach a tenant outside dev | server-side, confirmed |
| T7: sentences, `build_failed` without exit code, attempt separator, fallback text | done; fallback text reworded (deviation 2, Product) |
| T7 ruling 6 / SEC-6: allowed `RAILPACK_*` names, <8 chars line | done |
| T8 PROD-4: Target port help (+ disabled on legacy), PORT/NODE_ENV lines, amber warnings as stored | done verbatim; the Variables lines sit inside a collapsed `<details>` (info, Product) |
| T9: warnings in order, amber; "Set Target port to <p>" with explicit PATCH; extra Target-port sentence; summary = last `[error]` | done |
| T10: help texts verbatim; summary rule (build/predeploy/system, by time, prefer known tag); PRE label; error texts | done |
| T11: CODE_MESSAGES list incl. `detect_run_not_found`; poll helper (429 on POST → `rateLimitMessage`, 5xx/network keep polling, 20 s timer); card fields; inline `invalid_settings` at `field`; Source editable; Branch `main` + help; deployment nulls | done |
| Legacy banner hidden until Task 13 | done (hidden) |

## Findings

```
[STAFF-1] severity: high (blocker for the gate; backend, Task 11 defect)
where: control-plane-go/internal/api/middleware.go:77
problem: CORS preflight answers "Access-Control-Allow-Methods: GET, POST, PUT, DELETE, OPTIONS". PATCH is missing, so every browser PATCH /services/:id/settings fails its preflight: the Settings tab Save and the "Set Target port" button cannot work in dev (5173 → 8080) or in production (APP_HOST → API_HOST are different origins too).
evidence: grep of middleware.go:77; Engineer's walk needed a patched scratch API binary.
fix: add PATCH to the list, plus a middleware_test.go assertion that a preflight for PATCH from an allowed origin succeeds. One backend commit in this task's fix round; do not defer.
```

```
[STAFF-2] severity: medium
where: cp-ui/src/components/ServiceSettingsTab.tsx:86-88, 143-176; cp-ui/src/lib/settings.ts formFromService
problem: a field whose origin is a repo file is shown read-only with "set in railway.json", but its input shows the dashboard value from GET /services (often empty, or an old value), not the value that will actually be used. effective.settings is parsed (detect.ts) and never read. The Task 4 STAFF-1 carry-forward and task-11-product.md ("effective.settings + effective.origin drive the Settings tab's origin badges") ask for it.
evidence: grep "effective" in cp-ui/src: only ServiceSettingsTab.tsx:87 reads .origin.
fix: for k in readOnly, render String(info.effective.settings[k] ?? "") in the disabled control (the form state keeps the dashboard value, so settingsDiff is unchanged). Add a check:logic case for a small pure helper (displayValue(form, effective, readOnly, k)).
```

```
[STAFF-3] severity: medium
where: cp-ui/src/components/ServiceDetailsPanel.tsx VariablesHelp; cp-ui/src/lib/serviceActions.ts isLegacyBuildType
problem: isLegacyBuildType includes "docker", so a legacy docker service gets "This service uses the old builder: its builds do not get your variables" and "built with the old Node/Next/React builder". Both are wrong for docker: UsesDetect("docker") is true (builder.go:67), so it builds through Detect with the Dockerfile builder and gets every variable as a build secret (CLAUDE.md: "Legacy nodejs/nextjs/react builds get none").
evidence: builder.go:63-73; Task 6 Product text is scoped to "Legacy Node/Next/React services".
fix: add a usesLegacyGenerator(type) (nodejs/nextjs/react) helper mirroring build.UsesDetect for the build-secrets line, with check:logic rows; keep isLegacyBuildType for the Target port rule (the API refuses targetPort on docker too). For docker show the normal Dockerfile help; the legacy port line (EXPOSE/3080, NODE_ENV) applies to docker but should not say "Node/Next/React builder" (Product to word).
```

```
[STAFF-4] severity: low
where: cp-ui/src/components/LogViewer.tsx (summary = failureSummary(logs)); hooks/useLogs.ts clearLogs
problem: the failure summary is computed from the visible buffer. After the user presses Clear, the [error] line is gone and the panel says "The failure reason is not shown in this log; the operator can find it in Temporal", which is false.
fix: keep the last non-null summary for the deployment (useRef/useState updated when failureSummary returns a value), or compute it before the clear cut.
```

```
[STAFF-5] severity: low
where: cp-ui/src/components/LogViewer.tsx empty state
problem: the "No build lines … Switch to Deploy" text is shown only when status === "live". When the stream has ended or is reconnecting and the selected view is empty but the other view has lines, the user gets "No logs to show." / "Waiting for the log stream…" although lines exist.
fix: branch on logs.length > 0 regardless of status (keep emptyStateText only when the buffer itself is empty).
```

```
[STAFF-6] severity: low
where: cp-ui/src/components/ServiceSettingsTab.tsx (Source/Build sections) for nodejs/nextjs/react
problem: build-side fields (root directory, builder, build command, Dockerfile path) are editable on legacy JS services and Save says "Changes apply to the next deployment", but those builds use the generated Dockerfile and skip Detect (UsesDetect false), so these values do nothing until Task 13 converts the service.
fix: disable the Build-side fields for usesLegacyGenerator types with HELP_TARGET_PORT_LEGACY ("Available after switching to auto-detect."), or record it as a Task 13 item. (Deploy-side settings do apply.)
```

```
[STAFF-7] severity: low
where: cp-ui/src/components/DeploymentStageTracker.tsx set-target-port button
problem: the button is rendered on every deployment card whose warnings contain the discovery sentence, including retired history entries and after targetPort has already been set; clicking an old card can set a stale port.
fix: show it only on the newest deployment (or the live one), and hide it once the service's targetPort equals p.
```

```
[STAFF-8] severity: low (a11y)
where: ServiceDetailsPanel tablist; NewServiceMenu dialog and DB radiogroup
problem: role="tab" buttons have no aria-controls/tabpanel and no arrow-key handling; the New dialog has no aria-modal and no focus trap; the role="radio" buttons do not move with arrow keys. Not a regression (the old modal had the same gaps), but the new roles promise behaviour they do not deliver.
fix: add aria-modal="true" and aria-controls/role="tabpanel"; arrow-key handling or drop the ARIA roles. Backlog is fine.
```

```
[STAFF-9] severity: info
where: cp-ui/src/components/DetectCard.tsx:120-122
problem: in React StrictMode (dev only) autoStart POSTs twice; the server returns the same run, but one rate-limit token (6/min) is spent. Production builds mount once.
fix: accept. Optionally guard with a ref "started for serviceId" and skip the abort on the simulated unmount; not worth the complexity now.
```

```
[STAFF-10] severity: info
where: cp-ui/src/lib/settings.ts settingsDiff (repoUrl/branch)
problem: clearing Repository URL or Branch sends null, which the API refuses (400 invalid_settings, field repoUrl/branch). The inline error shows, so the user is told; a client check ("Enter the repository URL.") would save a round trip.
fix: optional.
```

## Code quality and React notes (no finding)
- Inline styles only; no new CSS. Matches the existing components.
- Pure logic lives in `lib/` with no DOM/React/import.meta and is covered: `nextPollStep` (terminal, failed with hints, server-side timeout, queued/running/unknown, 404, transient 0/429/5xx/TypeError, 401 stop, window on both paths), `pollDetectRun` (cadence, abort, window count), `settingsDiff` (no-op, null on clear, whitespace, numbers, non-numeric sent as typed, choices, trimmed source, read-only skipped), `failureSummary` (stdout ignored, tagged over untagged, time order, unknown tag) and `defaultView` (all statuses).
- `ServiceSettingsTab`, `EnvVarSection`, `ConnectionSection` are keyed by `service.id`, and tabs unmount on switch, so a "Set Target port" save followed by opening Settings reloads the service; no stale form across services. Polling `latestBuildInfo` only changes origins, not the form.
- `DetectCard` aborts on unmount/service switch; `pollDetectRun` checks the signal after every await; `getDetect` passes the signal to fetch. The `onResult` ref avoids a stale closure.
- `NewServiceMenu` generation counter stops a late create/deploy from writing into a reopened dialog; the database path never creates twice on retry.
- `apiFetch` now keeps `field`/`message` (`parseErrorBody`); `codeOf` prefix match is covered.
- API contract matches `.claude/CLAUDE.md`: create bodies `{projectId, repoUrl, branch, name?}` / `{projectId, database, name?}`, PATCH partial with null clears, detect 202/poll statuses, deployment `builder` null / `buildInfo` null / `warnings` [] handled, log sources build/predeploy/system/stdout/stderr.

## Deviations (Engineer's list)
1. `repo_unreachable` code-level title covering not-found/private/host: reasonable, since the specific `[hint]`/`[error]` sentence follows; Product to confirm.
2. Fallback text for a failed deployment without an `[error]` line: the code is fine; I would not send tenants to "Temporal (workflow deploy-<id>)", which they cannot open. Suggest "…; contact the operator with deployment ID <id>." Product to decide. See also STAFF-4.
3. Self-written help texts (Root directory, Builder, Dockerfile path, the RAILPACK list sentence): accurate against the backend; Product to confirm.
4. `CreateServiceModal.tsx` deleted: allowed by the plan; no dead references.
5/6. Preview at the top of Settings; hints from `buildInfo.hints`: fine.

## Needs-CTO opinions
- **CORS PATCH**: fix now (STAFF-1), one word plus a test, as a backend commit in the Task 12 fix round. It is a Task 11 defect that makes two Task 12 features unusable in every browser, including production; not a deferral candidate.
- **Empty service**: accept "Coming soon" for Part 1 and backlog it with an owner. A repo-less `app` needs API work (create without `repoUrl`, deploy answering `repo_url_required` until a repo is set, detect `detect_not_applicable`); it fits Part 2 next to Docker image (P2-7).
- **No single-service GET**: acceptable now (`getService` filters the project list; small lists, one call per Settings mount). Backlog a `GET /services/:id` (owner-checked, 404 for others) for Part 2; it would also let the panel refresh one service after a PATCH.
- **StrictMode double POST**: accept (STAFF-9).

RESULT: CHANGES REQUESTED (1 high, 2 medium, 5 low, 2 info)
