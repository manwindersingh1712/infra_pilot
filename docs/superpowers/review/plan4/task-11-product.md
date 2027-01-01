# Plan 4 Task 11 Product review: create by repo, settings, detect preview, build info

Reviewer: Product. Commit `4b05618` (squashed into `8e5d8d4`). Read-only: the plan's "### Task 11" and "### Task 12", the Engineer record `task-11.md` (deviations 1-7, needs-CTO), `.claude/CLAUDE.md` API Endpoints, `internal/api/{services,settings,detect,ratelimit}.go`, `internal/svcconfig/settings.go`, `internal/worker/build/{detect,builder}.go` (invalid root, git stderr classes), `internal/workflows/activities.go` (`failureLines`, the Task 7 sentences), `cp-ui/src/lib/errors.ts`, `cp-ui/src/components/CreateServiceModal.tsx`.

No UI file changes in this task. The current UI cannot create app services once this API runs (`service_type_retired`); Tasks 11 and 12 reach the dev stack together (Task 0 note), so that is expected, not a finding.

## Railway comparison

| | Railway | Infra Pilot (as built) |
|---|---|---|
| Create from repo | pick repo, name = repo name, default branch = repo's default | `{projectId, repoUrl, branch?, name?}`; name = slugified last segment (may be 1 char); branch defaults to `main`, not the repo's default |
| Empty service | yes, repo set later | no: a repo-less app answers `repo_url_required`, and no endpoint sets a repo later |
| Settings | one Settings page, Source (repo, branch, root dir) editable | `PATCH /services/:id/settings`: root dir, builder, commands, health, restart, target port. **Repo URL and branch are not editable** |
| Build preview | none (Railway builds directly; the plan shows in the build log) | async detect (`POST` + poll `GET`), up to 5 min |

## Decisions

### D1. Create bodies and name derivation: approve
The three bodies are clear and map 1:1 onto Task 12's New menu (*GitHub repo*, *Docker image*, *Database*). `invalid_request` for two sources or a contradicting `serviceType` is fine (only a buggy client hits it).

Deviation 2 (derived name may be 1 character, explicit name needs 2-100): accept. A repo named `y` gives a service named `y`; Railway does the same. Task 12 rule: the repo form leaves *Name* empty (placeholder = the derived slug, computed client-side the same way, shown as a hint only) and sends no `name` unless the user typed one; the client-side check (2-100) applies only to a typed name. No rename endpoint exists, so the 1-char name cannot later trip the 2-char rule.

### D2. Deviation 1 (`serviceType` still accepted for databases): approve
Keeps today's `CreateServiceModal` able to create Redis/MongoDB between the two commits and costs nothing. Task 12 switches to `{projectId, database}`. Keep the `serviceType` path afterwards (harmless, and old scripts keep working); no deprecation needed for Part 1.

### D3. PATCH semantics: approve, with a UI contract
Partial body, `null` clears, `""` normalised to `null`, unknown key `invalid_request`, wrong JSON type and range errors `invalid_settings` + `field` + `message`. The messages carry units (`healthcheckTimeout must be between 1 and 600 seconds`) as Task 10 asked. `restartMaxRetries` and `targetPort` have no unit, which is right.

Task 12 must know that `parseErrorCode` reads only `error`: `field` and `message` are dropped today. Task 12 extends `ApiError` (or `updateSettings` reads the body itself) to keep `field` and `message`, shows the error inline under that field, and renders the message with the JSON key replaced by the field label: if `message` starts with `field + " "`, show `<Label> <rest>` ("Healthcheck timeout must be between 1 and 600 seconds"), else `message` as is. A message with an empty `field` (the generic "invalid settings" fallback) goes to the form's top banner.

`settings_not_supported` for managed DBs (deviation 7): approve. The Settings tab is not shown for databases except the read-only "Restart: Always (managed)" (Task 1 PROD-3), so the UI never sends it; text for safety below.

### D4. Detect: approve the async shape, poll up to 5 min (needs-CTO 2)
Agree with the Engineer: the UI polls `GET` every 2 s and stops at `done`/`failed` or after **5 min** (not CTO-3's 3 min; the server can take 4m30s and answers `detect_timeout` itself after 5 min). After 5 min without an answer the UI shows the `detect_timeout` text. Polling stops on unmount. Show elapsed time after 20 s ("Still detecting… 0:45"), because the typical run is ~2 s and a long one looks hung.

Failed shape `{id, status: "failed", code, hints}` (deviation 5): approve; `hints: []` always present is good for the UI. `detect_timeout` and `detect_unavailable` have empty hints, so the card needs its own text for them (below).

### D5. needs-CTO 3 (a repeated POST spends a rate-limit token): accept as is
6 per minute per user with burst 6 is generous, and the UI POSTs once per click while polling uses the unlimited `GET`. Task 12 disables *Detect again* while a run is `queued`/`running`, so a normal user never repeats the POST. Refunding the token would need the limiter to run after the transaction; not worth it. The 429 text already exists (`rateLimitMessage` with `Retry-After`).

### D6. Invalid-root sentence (Task 7 observation): fix in this task's fix round
Today: `Root Directory it does not exist, is not a directory or is outside the repository. Fix it in Settings.` (detect hint, and the build `[error]` line with `[invalid_root_directory]`). The reason string in `internal/worker/build/detect.go:200` starts with "it". Corrected text:

> `Root Directory does not exist, is not a directory or is outside the repository. Fix it in Settings.`

Fix: `InvalidRootError{Reason: "does not exist, is not a directory or is outside the repository"}` (and the expectation in `internal/workflows/activities_test.go:498-499`). The other reasons that reach the same line come from `svcconfig` (`must not contain ..`, `must be a relative path inside the repository`) and already read correctly after "Root Directory".

## Findings

```
[PROD-1] severity: high
where: PATCH /services/:id/settings (settings.go stringFields); Task 12 Settings "Source" section; activities.go msgRepoRedirect / msgInvalidSource / msgRepoNotFound
problem: repoUrl and branch cannot be changed after creation, but the plan's Settings tab has an editable Source (repo, branch), the New menu has "Empty service (deployable after a repo is set)", and three tenant sentences send the user to Settings to fix them: "Enter its current URL in Settings", "Check the repository URL and branch in Settings", "Check the URL and branch". Today the only fix is delete and recreate (losing variables).
evidence: settings.go accepts only rootDirectory, builder, dockerfilePath, buildCommand, startCommand, preDeployCommand, healthcheckPath, healthcheckTimeout, restartMaxRetries, targetPort, restartPolicy; no other route writes Service.repoUrl/branch.
fix: add repoUrl and branch to the PATCH (app and legacy repo types only): repoUrl through gitsrc.ValidRepoURL + LiteralHostForbidden, branch through gitsrc.ValidBranch; errors as invalid_settings with field "repoUrl" ("repoUrl must be a public https:// repository URL") / "branch" ("branch is not a valid branch name"); repoUrl may not be null on a repo type. Response masks userinfo like GET /services. If the CTO defers it: Task 12 shows Source read-only, hides "Empty service", and the three sentences drop "in Settings" until it lands (backlog, owner CTO).
```

```
[PROD-2] severity: medium
where: worker clone (builder.go gitUnreachableReason), create default branch "main" (services.go:123)
problem: a repo whose default branch is master (or anything but main) fails its first detect/build. git says "Remote branch main not found in upstream origin", which matches neither class, so it is retried as a network error: the build shows "Cloning the repository failed (network or host error). [clone_failed]" three times, detect ends as detect_unavailable with no hint. Both tell the user to wait, not to fix the branch.
evidence: gitNotFoundRe/gitRedirectRe do not cover "Remote branch .* not found"; the create default is the literal "main" (Railway uses the repo's default branch).
fix (this fix round): classify `(?i)remote branch .* not found` as non-retryable repo_unreachable with a new fixed reason and sentence: "Branch not found in the repository. Check the branch name in Settings. [repo_unreachable]" (detect hint without the tag; never echo the branch). Backlog (medium): when the create body has no branch, store the remote default (`git ls-remote --symref <url> HEAD` in the worker on first detect/build) instead of "main". Task 12: the repo form shows Branch prefilled "main" with the help "The branch to deploy (often main or master)."
```

```
[PROD-3] severity: medium
where: Task 12 lib/errors.ts and DetectCard (UI contract for this API)
problem: the new codes have no UI text; invalid_settings needs field/message (D3).
fix: Task 12 carries the texts below verbatim.
```

```
[PROD-4] severity: low
where: Task 11 invalid-root sentence (detect.go:200)
problem/fix: D6.
```

```
[PROD-5] severity: low
where: GET /services/:id/detect/:runId with an unknown runId shape → 404 "detect_run_not_found"
problem: none for users; note for Task 12: a 404 on the poll (run superseded by a newer create, or the service deleted) must stop polling and show "This detection was replaced or the service was deleted. Run it again." instead of the generic not-found text.
fix: Task 12 override for detect_run_not_found on the poll call.
```

## What Task 12 must carry

### `lib/errors.ts` (CODE_MESSAGES additions; texts are final)
- `service_type_retired`: "This service type is no longer offered. Create the service from its GitHub repo: Infra Pilot detects a Dockerfile or the language automatically."
- `service_type_not_available`: "This service type is coming soon."
- `repo_url_required`: "Enter the repository URL." (also keep the old sentence key until the Node strings are gone)
- `invalid_settings` (fallback when no `message`): "One of the settings is not valid. Check the highlighted field."
- `settings_not_supported`: "Databases have no build or deploy settings."
- `detect_not_applicable`: "Detection needs a service built from a repository."
- `detect_run_not_found`: see PROD-5.
- `invalid_port_variable`: Task 8 Product text (unchanged).
- Detect failure codes (DetectCard title line; the `hints` follow as the body when present):
  - `detect_failed`: "Infra Pilot could not work out how to build this app." (hints say why)
  - `invalid_root_directory`: "The Root Directory is not valid." (hint has the reason)
  - `invalid_build_source`: "The repository or branch is not valid."
  - `repo_unreachable`: Task 7 ruling 4 merged sentence (repo not found / private / host not allowed).
  - `repo_too_large`: "The repository is too large to build. Remove large files or set a Root Directory."
  - `worker_misconfigured`: "The build server is misconfigured; this is not a problem with your app. Contact the operator."
  - `detect_unavailable`: "The build server could not run detection right now. Try again in a minute."
  - `detect_timeout`: "Detection took too long and was stopped. Try again; if it keeps happening, the build server may be down."

### Poll behaviour (pure helper with `check:logic` cases)
`startDetect` once per click (button disabled while `queued`/`running`) → poll `getDetect` every 2 s → stop on `done`, `failed`, a 404 (PROD-5), unmount, or 5 min (then the `detect_timeout` text). A 429 on the POST shows `rateLimitMessage(retryAfter)`. Transient poll errors (network, 5xx) keep polling inside the 5 min window. Elapsed timer after 20 s.

### Detect card fields (`result` on `done`)
- Builder badge: `builder` (`Dockerfile` with `dockerfile` path, or `Railpack`).
- "Detected:" `providers` joined, with `versions` (`Python 3.13.18`).
- Commands: `installCommand`, `buildCommand`, `startCommand` (each optional; omit empty rows).
- Config: `configFile` ("set in railway.json"), `railpackConfig` when present.
- `hints` (amber; outside development only Infra Pilot's own text, already filtered by the server), `warnings` (amber), `ignored` ("Ignored keys: …"). All three are arrays, possibly empty.
- `effective.settings` + `effective.origin` drive the Settings tab's origin badges (`default`, `dashboard`, or the file name → read-only with "set in <file>").
- **Deploy** button; on failure the title text above, the hints, and a link to Settings.

### Deployment view
`builder` (null = legacy, show nothing or "Legacy builder"), `buildInfo` (null for legacy; only `builder` and `providers` guaranteed), `warnings` (`[]` when none). A failed deployment keeps `builder`/`buildInfo`.

## Release-note lines
- "New services are created from a GitHub repository (or as a database). Infra Pilot finds a Dockerfile or detects the language; the old Node.js / Next.js / React / Docker choices are gone for new services. Existing services keep working."
- "Service Settings: root directory, builder, build/start/pre-deploy commands, health check, restart policy and target port." (+ "repository and branch" if PROD-1 lands)
- "Preview detection before the first deploy." 

RESULT: CHANGES REQUESTED (PROD-1 decision by CTO: implement or defer with the read-only fallback; PROD-2 classification and PROD-4 sentence in the fix round; PROD-3/5 are Task 12 carry-forwards)
