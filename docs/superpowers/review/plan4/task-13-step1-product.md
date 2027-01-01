# Plan 4 Task 13 Step 1: Product review (convert existing services)

Reviewer: Product. Commit `50cf67e` (squashed into `aaebbf8`). I made no code changes. Inputs:
- the plan's "### Task 13" and its Task 8/11/12 carry-forwards;
- my `task-12-product.md` ("What Task 13 must carry");
- the Engineer record `task-13.md` (uncommitted), including the CLI dry-run output;
- `cp-ui/src/components/ConvertBanner.tsx`, `cp-ui/src/lib/{convert,errors,settings}.ts`, `ServiceDetailsPanel.tsx` (Variables help);
- `control-plane-go/internal/convert/convert.go`, `internal/api/convert.go`, and, to check deviation 3, `internal/worker/build/builder.go` (`detectInput`, `UsesDetect`), `internal/workflows/detect.go`, `internal/workflows/activities.go` (`appEnv`), `internal/runtime/docker.go` (`DetectContainerPort`).

No browser walk: the record has none either. The Verifier walks the banner in Step 4 or at the Part 1 gate.

Numbering: the caller's "deviation 6" ("Nothing else changes.") and "deviation 7" (the NODE_ENV rule) are deviations **7** and **8** in the record. Record deviation 6 (the `dryRun` flag) is approved: it gives the "What changes" list a single source of truth.

## Task 12 texts: verbatim check

| Text | Where | Verdict |
|---|---|---|
| JS banner | `CONVERT_BANNER_JS` | verbatim |
| docker banner | `CONVERT_BANNER_DOCKER` | verbatim, but my Task 12 text is **wrong on the facts**. Rewritten below (PROD-1). |
| "Converted. Deploy to build it with the new builder." + Deploy | `CONVERTED_NOTE`, ConvertBanner | verbatim |
| Failed-detect note | `CONVERT_FAILED_NOTE` | verbatim (but see PROD-2 for docker) |
| The four fixed "What changes" lines and `Target port will be set to <p>, …` | `lib/convert.ts` and `convert.go` (same strings in both) | verbatim |
| Repo notice examples (`… sets deploy.healthcheckPath=/health: deploys now wait for it.`, `… selects Railpack: your Dockerfile will not be used.`) | `repoNotices` | verbatim. The other four notices follow the same pattern and are approved as written. Commands are never shown. |
| `detect_stale` | `lib/errors.ts` | verbatim |
| Flow: detect card → What changes → Convert, no redeploy; afterwards Target port enabled, normal Variables lines, no "Legacy builder" | ConvertBanner and panel `onConverted` | as ruled |

## Rulings

### Record deviation 7 ("Nothing else changes."): rewritten
When the dry run returns no lines (for example a JS service with its own `PORT` and a node provider), "Nothing else changes." has nothing before it, so "else" makes no sense, and it hides that the type itself changes. Final text, shown in grey under the "What changes" title:

> Your app keeps its port and variables. The new builder is used from the next deploy.

### Record deviation 8 (the NODE_ENV line): approved
Showing the line whenever the detect found no `node` provider is correct. It mirrors `appEnv`, where a legacy type always gets `NODE_ENV=production` and `app` gets it only for a Railpack node build, and it covers a JS-type repo that has its own Dockerfile. The same sentence fits both cases. No change.

### Record deviation 4 (JS types keep a non-default stored builder): approved
The detect for a JS type runs with the stored builder (`detectInput` forces only docker), so the proposal matches the card. In practice the value is `auto`.

### Record deviation 3 (a docker service without a Dockerfile keeps builder=auto): the premise does not hold; what the user sees
The record says such a service "already builds with Railpack today". The code says otherwise. `build.detectInput` (builder.go:787) forces the dashboard builder to `dockerfile` for every `docker` service, both for builds and for the detect preview (`detectrepo.go` uses the same `detectInput`). As a result:
- **docker, no Dockerfile, no repo config:** every build fails today, and so does the convert detect. The user sees the failed card with the hint "No Dockerfile found at Dockerfile. Add one to the repository, or change Dockerfile Path or the builder in Settings.", then `CONVERT_FAILED_NOTE`, and no Convert button. That is acceptable (the service never deployed in the Node era either; `docker` meant "own Dockerfile"), **except** that "or the builder in Settings" is false for a legacy docker service: the stored builder is ignored. A user who follows the hint loops forever (PROD-2).
- **docker whose `railway.json`/`railway.toml` selects Railpack:** the detect returns `railpack`. The proposal keeps `auto` and adds the notice "… selects Railpack: your Dockerfile will not be used." This is the only case where deviation 3's branch does anything, and here the proposal is right.
- **docker with a stored builder that is not auto** (possible since Task 12, because the docker Builder field is enabled): the old builder ignored it, but the proposal keeps it. Converting a service saved as `railpack` would switch it from its Dockerfile to Railpack with no "What changes" line. That is a silent build change (PROD-3).

### New error codes: final texts
- `detect_not_done` (409; queued, running, failed, or an unreadable result):
  > This detection has not finished or did not succeed. Run it again, then convert.
- `convert_not_applicable` (409; typically converted meanwhile in another tab or by the operator's `convert-services`):
  > This service already uses auto-detect, so there is nothing to convert. Reload the page to see its current settings.

  The "(or is a database)" in the Engineer's text goes: the banner never shows on a database.
- The other convert codes keep their existing sentences, which I checked and which fit here: `detect_run_not_found` ("This detection was replaced or the service was deleted. Run it again."), `service_not_found` ("That service no longer exists."), `invalid_port_variable` (Task 8 sentence; it already says "Fix it under Variables"). `service_type_not_available` is not emitted by convert: no text needed.
- `invalid_settings` from convert (a saved setting no longer validates): the generic text says "Check the highlighted field", but the banner highlights nothing (PROD-4).

### Legacy-docker Variables help line: rewritten
Proposed: "This service is built with the old Dockerfile builder: it gets `NODE_ENV=production` and no `PORT`; it listens on the port its image EXPOSEs (else 3080)."

Three problems:
- The legacy path routes to the **lowest** EXPOSEd port (`DetectContainerPort` returns `ports[0]` of the sorted list).
- "it gets" is ambiguous between the build and the running service. The build already gets variables as secrets, as the paragraphs above this line say.
- "listens on" is wrong: Infra Pilot cannot choose the port the app listens on; it chooses where traffic goes.

Final text for `VARIABLES_HELP_LEGACY_DOCKER_PORT`:

> This service still uses the old port rules: the running service gets `NODE_ENV=production` and no `PORT`, and traffic goes to the lowest port its image EXPOSEs (3080 if it EXPOSEs none). Switch to auto-detect to get `PORT` and Target port.

Optional, same round: fix "the port its image EXPOSEs (else 3080)" in `VARIABLES_HELP_LEGACY_PORT` the same way ("traffic goes to the lowest port its image EXPOSEs (3080 if it EXPOSEs none)"). Both texts go away in Step 5.

### CLI dry-run table: readable, three small fixes (PROD-5)
The columns are the plan's, quoting keeps tenant text safe, and the summary line is clear. Fixes:
- `changes for <id>:` should name the service, as in `changes for <id> (dock):`. The operator reads names, and the table is wide.
- PROPOSED should always print the builder (`serviceType=app builder=auto`). Today `auto` is omitted, so the `node` row hides what it will build with.
- The summary line should list the ids with problems after the count (`1 with problems: <id>`), so the operator can copy them without scrolling.

## Findings

```
[PROD-1] severity: medium (text; my own Task 12 text was wrong)
where: cp-ui/src/lib/convert.ts CONVERT_BANNER_DOCKER
problem: "Switch to auto-detect to get build-time variables and the new settings; your Dockerfile is still used." A legacy docker service already builds through Detect with variables as build secrets (STAFF-3; its Variables help shows the Dockerfile paragraph) and already has the new build settings. What it really gains is PORT, Target port and port discovery (deploy.go:330 turns discovery off for legacy types). "Your Dockerfile is still used" is also wrong when a repo config selects Railpack (then the notice right below the banner contradicts it).
fix: final text:
  "Built with the old Dockerfile builder. Switch to auto-detect to get a PORT variable, the Target port setting and port discovery. The image is still built the same way."
  (Plain text: the banner does not render backticks.) Update the Task 12 carry-forward in the plan to match.
```

```
[PROD-2] severity: medium
where: the failed convert detect of a legacy docker service; hint at internal/worker/build/detect.go:338; CONVERT_FAILED_NOTE
problem: for a docker service without a Dockerfile, the hint says "or change Dockerfile Path or the builder in Settings". The builder setting is ignored for docker (detectInput forces dockerfile), so changing it does nothing and the user loops forever. The note under it ("Fix the repository or Settings") makes the same promise.
fix: (a) for a legacy docker service (detectInput forced the builder), the hint drops "or the builder", i.e. "No Dockerfile found at <path>. Add one to the repository, or change Dockerfile Path in Settings." (b) Disable the Builder field on a legacy docker service with the existing HELP_LEGACY_BUILD_FIELD ("Applies after switching this service to auto-detect."), as already done for the JS types. CONVERT_FAILED_NOTE can then stay as it is. Owner: Engineer (string plus a one-line UI gate); Staff confirms that the hint can know it was forced.
```

```
[PROD-3] severity: medium (silent build change on convert)
where: internal/convert/convert.go Propose, docker branch (builderDefault)
problem: a docker service with a stored builder of railpack (settable in Task 12's Settings, but ignored by every legacy build) keeps it on conversion. The next deploy then ignores the Dockerfile, and no "What changes" line says so. The proposal must keep today's behaviour (plan: docker → dockerfile).
fix: when the detect used the Dockerfile (Detected.Builder == "dockerfile"), propose builder=dockerfile whatever is stored. If the stored value was something else, add a change line, final text:
  "Builder will be set to Dockerfile, which this service builds with today (the old builder ignored the saved Builder setting)."
  Add a TestPropose row. With PROD-2(b) this state can no longer arise for new edits, but existing rows may already hold it.
```

```
[PROD-4] severity: low
where: ConvertBanner error step for 400 invalid_settings
problem: the generic sentence "One of the settings is not valid. Check the highlighted field." shows in the banner, where nothing is highlighted, and the field is not named.
fix: in the banner, for invalid_settings use: "One of this service's saved settings is not valid (<field label>). Fix it in Settings, then try again." <field label> comes from the same label map the Settings tab uses (D3 of Task 11). Never show the server's message (it carries the JSON key).
```

```
[PROD-5] severity: low
where: cmd/migrate convert-services dry-run output
problem / fix: see "CLI dry-run table" above (name in "changes for", builder always printed, ids in the summary).
```

## Release-note lines (Part 1 note, Task 13)
- User: "Services created before this update show a **Switch to auto-detect** banner. It previews the build, lists what changes (port, `NODE_ENV`, settings read from railway.json) and converts the service without redeploying; deploy when you are ready."
- User (docker services): "After switching, a Dockerfile service gets a `PORT` variable and port discovery. When the image declares one port, Target port is set to it, so traffic keeps going where it goes today."
- Operator: "`migrate convert-services` (dry run by default; `--apply --ids …` or `--all-clean`) converts legacy services in bulk. It needs a running worker, and it never redeploys."

## Decisions (summary)
- Task 12 texts: used verbatim. The docker banner is now replaced by the PROD-1 text, because my Task 12 text was wrong.
- Deviation 7 ("Nothing else changes."): replaced with "Your app keeps its port and variables. The new builder is used from the next deploy."
- Deviation 8 (NODE_ENV rule): approved.
- Deviation 4: approved. Deviation 6 (`dryRun`): approved.
- Deviation 3: its premise is wrong. A docker service without a Dockerfile fails today and shows a failed detect (acceptable), but the hint misleads (PROD-2). A stored non-auto builder must not survive (PROD-3).
- `detect_not_done` and `convert_not_applicable`: final texts above.
- Legacy-docker Variables line: rewritten (lowest EXPOSE, "traffic goes to", "running service").
- Dry-run table: readable; three small fixes (PROD-5).

RESULT: CHANGES REQUESTED (PROD-1 to PROD-3: strings plus a small Propose change and a Builder-field gate; PROD-4 and PROD-5 are low and go in the same round if cheap)
