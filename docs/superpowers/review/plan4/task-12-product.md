# Plan 4 Task 12: Product review (New menu, detect card, Settings tab, build logs)

Reviewer: Product. Commit `aaafcd6` (squashed into `695e935`). I made no code changes. Inputs:
- the plan's "### Task 12" and "### Task 13";
- my Task 6-11 reviews (`task-{6,7,8,9,10,11}-product.md`) and the Task 7 CTO rulings in `decisions.md`;
- the Engineer record `task-12.md` (uncommitted);
- the 15 screenshots in the session scratchpad `t12/shots/`;
- `cp-ui/src/lib/{errors,settings,deployLogs,detect}.ts`, `components/{DetectCard,ServiceSettingsTab,NewServiceMenu,DeploymentStageTracker}.tsx`;
- `control-plane-go/internal/workflows/detect.go` (which codes a tenant can see) and `internal/worker/build/detect.go` (builder choice).

I did not do my own browser walk. The Engineer's throwaway-stack walk and screenshots cover every flow in the brief except the `railway.json` badge and production summary mode, and the Verifier owns the plan's Step 4 walk.

## Railway comparison

| | Railway | Infra Pilot (aaafcd6 (squashed into 695e935)) |
|---|---|---|
| New | New → GitHub repo / Database / Docker image / Empty service | Same menu. Docker image, Postgres, MySQL and Empty service are greyed out and say "Coming soon" (01, 14). |
| After picking a repo | Builds at once; the plan shows up in the build log | Detect card first (~2 s): builder, versions, commands, hints, then **Deploy** / **Settings** / *Deploy later* (03). Better than Railway for a first deploy. |
| Settings | One page: Source, Build, Deploy, Networking; values from a config file are locked | Same sections and the same lock ("set in <file>"). Inline field errors (05). |
| Logs | Build / Deploy logs; a failed deployment opens on the failing step | Build/Deploy toggle that follows the deployment status. A failed deployment shows "Deployment failed" and the reason at the top (10, 11). |
| Port | "Application failed to respond"; the user finds the port | Discovery warning plus a one-click **Set Target port to 9000** (08, 09). Better than Railway. |

The flow reads as Railway with a preview step, which is what we wanted.

## Carry-forward texts: verbatim check

Every text the earlier reviews marked "verbatim" or "final" is in the code unchanged:

| Source | Text | Where | Verdict |
|---|---|---|---|
| Task 11 PROD-3 | `service_type_retired`, `service_type_not_available`, `repo_url_required`, `invalid_settings`, `settings_not_supported`, `detect_not_applicable`, `detect_run_not_found`, `detect_failed`, `invalid_root_directory`, `invalid_build_source`, `repo_too_large`, `worker_misconfigured`, `detect_unavailable`, `detect_timeout` | `lib/errors.ts` | verbatim |
| Task 11 PROD-2 | Branch "main" plus "The branch to deploy (often main or master)." | repo form, Settings | verbatim |
| Task 11 D1 | Name left empty, derived slug as the placeholder, 2-100 check only on a typed name | repo form (02, 13) | as ruled |
| Task 11 D3 | `invalid_settings` shown inline at `field`, with the JSON key replaced by the field label | Settings (05: "Healthcheck timeout must be between 1 and 600 seconds") | as ruled |
| Task 8 D6 | `invalid_port_variable` sentence | `lib/errors.ts` | verbatim |
| Task 8 PROD-4 + Task 9 | Target port help, including the discovery sentence; legacy "Available after switching to auto-detect." | `HELP_TARGET_PORT`, `HELP_TARGET_PORT_LEGACY` | verbatim |
| Task 8 PROD-4 | Variables `PORT`/`NODE_ENV` line and the legacy variant | `VARIABLES_HELP_PORT`, `VARIABLES_HELP_LEGACY_PORT` | verbatim |
| Task 10 | Pre-deploy, Healthcheck path, Healthcheck timeout and Restart policy help; "Always (managed)"; `predeploy_failed`, `health_check_failed` | `lib/settings.ts`, `lib/errors.ts`, DB Settings (15) | verbatim |
| Task 1 STAFF-7 / SEC-2 | "Visible to project owners and stored in plain text. Keep secrets in Variables and use $VAR." on the build, start and pre-deploy commands | Settings | verbatim |
| Task 6 PROD-4 (corrected) | Variables help: intro, Dockerfile paragraph (`ARG KEY` stays empty, `env=` form, `# syntax`, `ARG secrets-hash`), baked values, the legacy sentence | `VARIABLES_HELP_*` | verbatim, with the Railpack sentence corrected as required |
| Task 7 SEC-6 / Task 6 | "Variable values shorter than 8 characters are not masked in build errors and logs." | Variables help | verbatim |
| Task 7 PROD-1/PROD-4 | `build_failed` (no exit code), `push_failed`, `clone_failed`, `repo_too_large`; `build_timeout` written without a limit | `lib/errors.ts` | correct. The `[error]` log line still carries the limit. |
| Task 7 ruling 4 | Merged host sentence | `repo_host_forbidden` key | verbatim. A tenant never sees this code: detect and the build log both report `repo_unreachable` (`detect.go:231`). |
| Task 9 D2 / Task 8 D2 | Warnings amber, as stored, in insertion order | deployment card (08) | as ruled |
| Task 9 PROD-4 | "Set Target port to <p>" button, explicit PATCH, disabled once saved | deployment card (09) | as ruled |
| Task 10 D2 | Summary = last `[error]` line from build/predeploy/system; a line ending in a known `[code]` tag wins; never stdout/stderr | `failureSummary` | as ruled |
| Task 7 carry 1/4/7 | Build is the default while building and Deploy after; `[info] Attempt N of M` separator; `[hint]` amber; PRE label | `LogViewer`, `deployLogs.ts` (06, 07) | as ruled |
| Task 1 PROD-2 | One `isManagedDb` for all four database types; the delete dialog offers keep or erase for every database | `serviceActions.ts` (15) | as ruled |

## Rulings on the deviations

### D1 (record deviation 1): `repo_unreachable` title, rewritten
The Engineer is right that ruling 4's host sentence is too narrow for the code: `repo_unreachable` also covers not found, private, moved and branch not found.

The proposed title lists causes ("not found, private, or its host is not allowed"). Next to the specific hint that always follows, that list contradicts it. Screenshot 13 says "not found, private, or host not allowed" above "Branch not found". Every `repo_unreachable` detect failure carries one fixed hint (`detect_test.go` rows: not found, branch, host, NXDOMAIN), so the title only needs to say what failed and give the general rule. Final text for `CODE_MESSAGES.repo_unreachable`:

> The repository could not be reached. Check the repository URL and branch: Infra Pilot builds public repositories on public Git hosts such as GitHub or GitLab.

It names no cause, so it never contradicts the hint below it, and it does not tell a missing host apart from a forbidden one (ruling 4 holds). `repo_host_forbidden` keeps ruling 4's sentence (approved).

### D2 (record deviation 2): fallback when there is no `[error]` line, approved with new wording
The Engineer is right that "The build failed" is wrong for a deploy-phase failure. Since summary mode (ruling 2), production always writes the `[error]` line, so the fallback now covers three cases:
- a failure in a step that writes no line;
- log history that expired (ClickHouse keeps 30 days);
- a Redis/flush gap.

The red "Deployment failed" heading is already above the text, so the body must not repeat it. It should give the user something to do. Final text for `noSummaryText(id)`, with the full deployment id:

> This log does not show why it failed (older lines may have expired). Try deploying again; the operator can find the reason in Temporal (workflow deploy-<deploymentId>).

Our users are self-hosting solo developers, so "the operator" is usually the reader. That is fine, and it stays correct for a hosted setup.

### D3 (record deviation 3): self-written help texts
- **Root directory**: approved, with one sentence added (config files are read from the root directory, `detect.go` step 2):
  > The folder of the repository to build, for a monorepo (for example apps/api). Empty builds from the repository root. Config files (railway.json, railpack.json) and the Dockerfile are read from this folder.
- **Builder**: rewritten. Today's text explains only Auto, and a user who picks Dockerfile or Railpack does not learn what changes:
  > Auto: use the Dockerfile when there is one (see Dockerfile path), otherwise Railpack detects the language and builds without one. Dockerfile: always use the Dockerfile; the build fails if it is missing. Railpack: ignore any Dockerfile.
- **Dockerfile path**: rewritten slightly, with an example:
  > Path to the Dockerfile, relative to the root directory (for example docker/Dockerfile.prod). Empty uses Dockerfile.
- **Variables "Railpack settings you can use: …"**: approved. It matches ruling 6 exactly (12 version names, 5 booleans, `RAILPACK_ANGULAR_PROJECT`), and "other RAILPACK_* names" is the correct extension of the corrected sentence. Presentation fix in PROD-3.
- **Build command / Start command** (only the secret line today): add a first line, "Empty uses the detected command." The `(detected)` placeholder disappears once the user types.

### D4 (detect preview at the top of Settings, record deviation 5): approved, with two conditions
Putting it first is right: it explains the "set in railway.json" locks and the ignored keys before the user edits anything. It starts idle ("Preview detection") and spends no rate-limit token until clicked. Conditions (PROD-2):
1. The preview uses the **saved** settings. Say so, and disable the button while the form has unsaved changes: "Save your changes first; the preview uses the saved settings."
2. After a successful Save, clear the preview (and with it the origin badges and notes it fed) and return the card to idle. Otherwise the locks and warnings shown belong to the old settings.

### Record deviation 4 (CreateServiceModal deleted): approved, the plan allowed it.

## "Coming soon" items
Docker image, PostgreSQL, MySQL and Empty service in the menu, and Private domain in Networking: approved. They are greyed out and not clickable, which matches Task 1 STAFF-2 and the Task 11 deferral (Empty service: the API refuses an app without a repo; backlog, owner CTO). Two conditions:
- The release note's "Known gaps" lists them, so nobody reads them as broken.
- When Part 2 ships each one, the label goes away in that same task. Add a line to each P2 task.

## Findings

```
[PROD-1] severity: critical (blocks the Settings save flow; backend, one word)
where: internal/api/middleware.go:77 CORS preflight (Task 11 bug); Settings tab Save, "Set Target port" button
problem: browsers block every PATCH /services/:id/settings because the preflight allows only GET, POST, PUT, DELETE, OPTIONS. In the real UI, Save and the Set Target port button fail with "Cannot reach the server. Check your connection and try again." That sentence misleads (the network is fine) and nothing saves. Still unfixed in the tree (checked just now).
evidence: record "Needs CTO" blocker; screenshot 04 shows the red banner. The walk only passed because it used a scratch API binary with PATCH added.
fix: add PATCH to Access-Control-Allow-Methods, plus a middleware_test.go assertion. It ships with Task 12 (same review gate); Task 12 is not approved without it.
```

```
[PROD-2] severity: medium
where: ServiceSettingsTab.tsx: save() and the Detection card
problem: (a) After Save, the preview from before stays and keeps driving the "set in <file>" locks, warnings and ignored keys. Changing the root directory (to or from a folder with railway.json) leaves wrong locks until the next preview. (b) The preview runs against the saved settings, but nothing says so: a user who edits the root directory and clicks Preview gets the old answer. (c) The status banner ("Saved…", or the field-less error banner) sits at the top of a long scrolling tab, while Save is in the sticky bar at the bottom. After scrolling down to Save, the user sees nothing happen. The same goes for an inline error on a field above the fold (repoUrl, branch).
fix: (a) on a successful save, setPreview(null) and reset the DetectCard (key on a save counter). (b) D4 condition 1. (c) show the save result next to the Save/Discard buttons in the sticky bar (keep the top banner if you like), and on a field error scroll to that field and focus it.
```

```
[PROD-3] severity: low
where: Settings help texts (ServiceSettingsTab field help); Variables help
problem: Settings help prints backticks literally: "Runs as `sh -c "<command>"` … needs `sh`" (05), and the Target port help shows `PORT` and `0.0.0.0:$PORT` with backticks. The Variables help already renders them as <code> (12). In the Variables help, the Railpack paragraph is one 90-word block of names, and the "Auto-detected builds (Railpack):" / "Dockerfile builds:" lead-ins are not bold as the Task 6 layout had them.
fix: use the Variables-help inline-code renderer for Settings help too. Bold the two lead-ins, and render the RAILPACK_* names as code (a wrapped list is fine). Wording unchanged.
```

```
[PROD-4] severity: low
where: DetectCard done state (03); NewServiceMenu detect step (13)
problem: (a) the builder badge "Railpack · python 3.13.18" and "Detected: Python 3.13.18" say the same thing twice. (b) On a failed detect, the footer button still says "Deploy later", although nothing can be deployed.
fix: (a) on the detect card the badge shows the builder only ("Railpack", or "Dockerfile · <path>"), and versions stay in the Detected line. The deployment card keeps "Railpack · python 3.13.18", where there is no Detected line. (b) label the footer button "Close" when the card is in the failed or error state.
```

```
[PROD-5] severity: low (Verifier to confirm; may be pre-existing)
where: canvas ServiceNode status
problem: in 08-11 the canvas node still says "Offline" while the panel shows DEPLOYED, and in 13 the failed-detect service sits next to an "Online" node. The node status may not refresh after a deploy started from the panel.
fix: Verifier checks this against the pre-Task-12 UI. If it is new, refresh the canvas after deploy/settings actions. If it is old, add it to the backlog.
```

```
[PROD-6] severity: low
where: LogViewer header (06, 07)
problem: "Source: clickhouse (0 total)" is shown while lines stream live. It is internal and reads like "no logs".
fix: hide the source/total label, or show it only with ?debug. Backlog if it predates Task 12.
```

Checked and good: the repo form's SSH-URL message and Name rule (13: "Names need at least 2 characters.", Create disabled); detect polling (button disabled while running, elapsed timer, 404 text); "Saved. Changes apply to the next deployment."; the "Set Target port" success text; the managed-DB Settings (15); a failed health check shows its `[error]` sentence as the summary on both log views (10, 11); legacy services get a disabled Target port and the legacy Variables lines.

## What Task 13 must carry (conversion UI)

1. **Banner** on legacy services (shown once `POST /services/:id/convert` exists), one text per kind:
   - `nodejs`/`nextjs`/`react`: "Built with the old Node/Next/React builder. Switch to auto-detect to get Railpack builds, build-time variables and the new settings."
   - `docker`: "Built with the old Dockerfile builder. Switch to auto-detect to get build-time variables and the new settings; your Dockerfile is still used."
2. **Flow**: the banner button runs a detect and shows the DetectCard. Below the card, a "What changes" list and a **Convert** button. Convert never redeploys. Afterwards show "Converted. Deploy to build it with the new builder." with a Deploy button. Then the Target port field becomes enabled, the legacy Variables lines switch to the normal ones, and the badge stops saying "Legacy builder".
3. **"What changes" lines**, from the dry-run logic, each shown only when it applies:
   - `docker` with exactly one EXPOSE: "Target port will be set to <p>, the port your image declares."
   - `docker` without one EXPOSE: "Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it)."
   - `docker`: "NODE_ENV=production will no longer be set; add it under Variables if your app needs it." (Task 8 PROD-2)
   - `nodejs`/`nextjs`/`react`: "Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps."
   - Repo config notices (Task 5 STAFF-1), for example "railway.json sets deploy.healthcheckPath=/health: deploys now wait for it." and "railway.json selects Railpack: your Dockerfile will not be used."
   - A failed detect: no Convert button. Show the failure title and hints, plus "Fix the repository or Settings and try again; the service keeps building with the old builder until then."
4. **`lib/errors.ts`**: `detect_stale` → "This detection is more than an hour old. Run it again, then convert." Also check the convert endpoint's other codes (`invalid_port_variable` for an existing bad `PORT`, `service_type_not_available`, ownership 404) and give each one a sentence.
5. Remove `VARIABLES_HELP_LEGACY_*`, `HELP_TARGET_PORT_LEGACY` and the "Legacy builder" badge only when the last legacy type goes (Step 5).

## What the Part 1 release note must carry (`docs/superpowers/release-note-plan4.md`)

Take the lines already drafted in `task-5-product.md` (config files read from the repo, operator dry run, stop old workers), `task-6-product.md` (build-time variables as secrets, `env=` form), `task-7-product.md` (live build logs, fast repo failure, the production known gap, now "only hints and the failure reason are shown"), `task-8-product.md` (PORT 8080, NODE_ENV), `task-9-product.md` (port discovery), `task-10-product.md` (restart policy change: the honest line, pre-deploy, health check), and `task-11-product.md` (create from repo, Settings incl. repository and branch, detect preview). Add for Task 12:
- "A new **New** menu: deploy a GitHub repository or a database (Redis, MongoDB). Infra Pilot shows how it will build the repo (builder, language version, commands, warnings) before you deploy."
- "Each service has a **Settings** tab: source (repository, branch, root directory), build (builder, build command, Dockerfile path), deploy (start and pre-deploy commands, health check, restart policy, target port). A value set in railway.json / railway.toml is shown locked, with the file it comes from."
- "Logs have **Build** and **Deploy** views. A failed deployment shows the reason at the top of its logs."
- "When your app listens on a different port, the deployment offers a one-click **Set Target port** button."
- Known gaps: "Docker image, PostgreSQL, MySQL, Empty service and private domains are coming soon. Private repositories are not supported. A new service deploys the `main` branch unless you enter another one (not the repository's default branch). Build output on production servers shows only hints and the failure reason."
- Operator line: none beyond Task 11/13's. The CORS fix (PROD-1) needs only the new API image.

## Decisions (summary)
- Verbatim texts: all present and correct.
- D1: final `repo_unreachable` text above (short title; the specific hint carries the cause).
- D2: approved, with the new fallback wording above.
- D3: Root directory approved plus one sentence; Builder and Dockerfile path rewritten (texts above); Railpack sentence approved; add "Empty uses the detected command." to Build/Start command.
- D4: approved, with PROD-2 (a)/(b).
- "Coming soon" items: approved, listed in Known gaps.
- Blocking: PROD-1 (CORS PATCH) and PROD-2. The D1/D2/D3 texts are strings only and go in the same fix round. PROD-3 and PROD-4 are low and go in the same round if cheap, otherwise to the backlog. PROD-5 and PROD-6 go to the Verifier or the backlog.

RESULT: CHANGES REQUESTED (PROD-1 CORS one-word backend fix; PROD-2 Settings save/preview flow; D1-D3 strings)
