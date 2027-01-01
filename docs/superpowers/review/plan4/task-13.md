# Plan 4 Task 13 Engineer record: Step 1, convert existing services

**Task 13 and Plan 4 Part 1 gate: GO (CTO, 2026-12-31; decisions.md "2026-12-31 Plan 4 Part 1 gate go/no-go (CTO)").** Squashed into one commit: Step 1, Step 5, the gate fix round, and the smoke-prod clone-pin grep fix (VER-G1) exactly as the Verifier ran it.
- Gate reviews:
  - Security: GO WITH NOTES.
  - Staff: NO-GO on STAFF-1 (smoke-prod), fixed.
  - Product: GO WITH NOTES.
  - Verifier: PASS. Full suite at 9e379c6 (squashed into aaebbf8), 8 fixtures, convert banner walk, and SMOKE_OK at 5896b6b (squashed into aaebbf8) with the one-line fix.
- Accepted gaps:
  - The full race suite and e2e ran at 9e379c6 (squashed into aaebbf8); the fix-round packages were race-tested again.
  - The fix round's UI change (no Deploy button for legacy JS services) has not been walked in a browser. The first Part 2 Verifier walk does that.
  - Rolling back dev needs `~/cp-backups/pre-plan4-convert-20261231.dump`.

**Step 1 (code) gate: PASSED 2026-12-31.** Squashed into one commit on `go-migration`.
- Reviews:
  - Security: 2 low, 2 info.
  - Staff: 2 medium (STAFF-1 docker builder, STAFF-2 stale run after a PATCH), 7 low.
  - Product: changes requested (banner and error texts, legacy-docker builder).
  - Verifier: PASS. Browser walk of the banner flow on a throwaway stack; the converted docker app serves a byte-identical response; the converted Node app deploys with Railpack.
- Fix round 1 covered every finding. It was not re-reviewed and not re-walked in a browser; the Engineer reports race tests, lint and check:logic clean.
- Steps 2-5 (backup, migration 00005 on the dev DB, dry run, apply, generator removal) need the user's approval and have not started.

Commit: `50cf67e` (squashed into `aaebbf8`) feat: Plan 4 Task 13 step 1, convert existing services (dry run, apply, convert route, UI banner) (27 files, one code commit, no attribution). This record and the plan tick are uncommitted. Steps 2-5 (backup, real dry run, apply, generator removal) were NOT started: they need the user's approval. Nothing ran against the dev DB.

## Changes
- `internal/convert` (new, pure logic + `Run`): `Propose` (the proposal table) and `Run` (inside `InTx`: `GetServiceForUpdate`, type gate under the lock, a `done` run of this service that finished < 1 h ago, the decrypted `PORT` checked with `runtime.ParsePort`, `Propose`, then with apply `UpdateServiceSettings` + `ConvertServiceType`). Shared by the CLI and the API.
  - `nodejs`/`nextjs`/`react`: builder kept (auto unless the owner chose one; the detect ran with it), no target port. Lines: PORT line (no PORT variable, no target port), NODE_ENV line when the detect found no `node` provider (e.g. the repo has a Dockerfile).
  - `docker`: `builder=dockerfile` when the stored builder is auto and the detect used the Dockerfile; `targetPort` = the single EXPOSEd port of the last deployed image; else "no single port" (only without a PORT variable); NODE_ENV line unless a node provider.
  - Repo config notices (Task 5 STAFF-1): deploy keys whose origin is a config file (`healthcheckPath`, `healthcheckTimeout`, `startCommand`, `preDeployCommand`, `restartPolicy`, `restartMaxRetries`), values shown only for the validated scalars, never commands; docker + config selects Railpack → "… selects Railpack: your Dockerfile will not be used.". Origins outside the three file names are ignored.
  - `svcconfig.Normalize` + `Validate` on the proposal (problem `invalid_settings` with the field, no value).
- Worker: the Detect activity of a legacy `docker` service adds `legacyImagePorts` to the stored result (`Store.LastDeployedImage`, then `docker image inspect`; one `Pull` and retry if the inspect fails; `[]` for no EXPOSE; absent when never deployed or unknown; WARN without the image name). `runtime.ErrNoExposedPorts` exported for that. `build.DetectResult.LegacyImagePorts` (`omitempty`, never set by a build).
- Store: `LastDeployedImage`, `ConvertServiceType` (conditional on the old type), `ListLegacyServices`, `GetServiceDetectRun` (run + freshness by `updatedAt`, DB clock).
- `svcconfig.RepoKey` (the config file key of a field).
- `cmd/migrate convert-services` (`cmd/migrate/convert.go`): flags `--dry-run` (default) | `--apply --ids a,b` | `--apply --all-clean`; config + key checked before connecting; prints `target:`; `--apply` refuses an unknown target (exit 2). Per service, sequentially: the API's store calls (`CreateDetectRun`, `detect.requested` event only when created), poll every 2 s up to 3 min; table (tabwriter) with id, name, type, builder, providers, start command (`strconv.Quote`), proposed (`serviceType=app builder=… targetPort=…`, `CONVERTED` prefix when applied), problems; then "changes for <id>:" lines. Every tenant text goes through `printable` (quoted when it has a control/invisible char or a tab). `--apply --ids` exits 3 when a named service was not converted (unknown id listed as a problem). No redeploy. Usage line and the unknown-command text updated.
- API `POST /services/{id}/convert` (`internal/api/convert.go`, route in `server.go`): `{detectRunId, dryRun?}`; ownership 404 first; malformed run id 404 `detect_run_not_found`; `convert.Run` in one transaction (a dry run rolls back). 200 `{service, proposal: {settings, changes}, applied}`; 409 `convert_not_applicable` / `detect_not_done` / `detect_stale`; 400 `invalid_port_variable` / `invalid_settings` (field + message). Audit log line `service converted` (ids and old type only).
- UI: `lib/convert.ts` (banner texts, the five change lines, `whatChangesLines`, `parseConvertAnswer`); `ConvertBanner.tsx` (banner → "Switch to auto-detect" → DetectCard autoStart → dry-run convert → "What changes" + **Convert**; failed detect: no Convert, the card's title and hints plus the CONVERT_FAILED_NOTE; after Convert: "Converted. Deploy to build it with the new builder." + Deploy); `DetectCard` `onOutcome(outcome, runId)`; panel renders the banner under the header for legacy types (and keeps it after conversion for Deploy); page `onConverted` flips the type to `app` (Target port enabled, normal Variables lines, no "Legacy builder", build fields unlocked, since all of those already key on `serviceType`); Settings tab reloads on a type change; `lib/errors.ts`: `detect_stale` (Product text), `detect_not_done`, `convert_not_applicable`. Legacy texts/helpers untouched (Step 5).
- `.claude/CLAUDE.md`: `cmd/migrate` line, a "Converting legacy services" paragraph under Service types (the generators are documented as still present), the convert route under Services.

## Deviations from the plan text
1. **Shared package `internal/convert`** instead of all logic in `cmd/migrate/convert.go`: the API route needs the same proposal and transaction. The route lives in `internal/api/convert.go`, not `services.go`.
2. **EXPOSE source.** The plan says "the last deployed image's EXPOSEd port"; neither `migrate` (API image) nor the API has Docker, so the worker's Detect activity reads it (`legacyImagePorts`) for legacy `docker` services only. Without a deployed image (or when the inspect fails after a pull) the proposal is "no single port".
3. **docker without a Dockerfile keeps `builder=auto`** (plan: docker → dockerfile). Such a service already builds with Railpack today (legacy docker goes through Detect); forcing `dockerfile` would make every build fail. An explicit dashboard builder is also kept.
4. **JS types keep a non-default stored builder** (plan: builder=auto). The detect preview ran with the stored builder, so the proposal matches what the card showed. The column default is auto, so in practice this is auto.
5. **Codes.** The plan names only `detect_stale`. Added `detect_not_done` (queued/running/failed run), `convert_not_applicable` (409, app/image/managed or already converted). `service_type_not_available` (from the Product list) is not emitted by convert.
6. **A dry-run flag on the route** (`dryRun: true`) so the UI can show "What changes" before Convert from the server's own proposal (one source of truth).
7. **UI fallback "Nothing else changes."** when the dry run has no lines (e.g. a JS service with its own PORT). Not a Product text: Product to confirm.
8. **NODE_ENV line rule**: shown when the detect found no `node` provider (also for a JS-type repo with a Dockerfile), not only for `docker`. Matches the worker's `appEnv` rule.
9. **Repo config (b) parse/validate errors** are problems (the detect fails with `detect_failed`), not notices: a failed run cannot be converted.
10. TDD order: the proposal code was written before its table test (both in the same session; the tests were run against it, not watched failing first).

## Tests
- `go test -race -count=1 -p 2` one package at a time: `internal/convert` ok 1.4s, `internal/svcconfig` ok, `internal/store` ok 4.4s, `internal/api` ok 41.3s, `cmd/migrate` ok 5.5s, `internal/workflows` ok 10.4s, `internal/worker/build` ok 6.5s, `internal/runtime` ok 97.7s.
- New tests: `TestPropose` (10 rows), `TestProposeTexts`, `TestProposeProblems`, `TestProposeNormalizes`, `TestProposeRepoNotices`; `TestConvertService`, `TestConvertServiceOwnership`, `TestConvertServiceGates` (app/redis/mongodb 409, queued/failed `detect_not_done`, 61 min `detect_stale`, 59 min ok), `TestConvertServicePortAndSettings`; `TestConvertStoreCalls`; `TestDetectActivityLegacyImagePorts` (6 rows incl. pull-then-inspect); `TestParseConvertArgs`, `TestConvertServices` (fake worker; dry run, `--apply --ids` exit 3, `--apply --all-clean`, control characters quoted), `TestRunConvertServicesChecksFirst`.
- `go vet ./...` clean; `golangci-lint run` 0 issues; `gosec -quiet -exclude=G204 ./...` exit 1 with the known G101 (`buildsecrets.go:23`) and the known "export data version" type-check noise only. `gofmt -l` lists only `internal/api/buildlines_test.go` (pre-existing, untouched).
- cp-ui: `npm run lint` 0 errors / 4 pre-existing warnings; `npm run build` ok; `npm run check:logic` 97 passed (3 new: banner texts and error sentences, "What changes" lines incl. bad port/unknown code/unsafe notice, `parseConvertAnswer`).

## Real check (throwaway stack)
Compose project `t13c` (postgres:16 tmpfs, redis, clickhouse, registry:2, nginx:alpine, temporal dev), loopback ports 54001/54081/54123/54233/54379/54432, API 54080, metrics 54090/54091; `migrate up` on that DB only; api/worker/migrate built from the working tree, run under `env -i` with a scratch env (`APP_ENV=production`, new `BUILDER_NAME=t13cbuilder`, `REGISTRY_HOST=localhost:54001`, `NGINX_CONTAINER=t13c_nginx`, `LEGACY_VOLUME_ROOT=off`). Services created through the API, then set to legacy types by SQL on the throwaway DB: `node` (nodejs, heroku/node-js-getting-started), `dock` (docker, docker/welcome-to-docker), `broken` (nodejs, octocat/Hello-World on `master`).
- `dock` deployed with the legacy path first: `deployed`, containerPort 3000; `curl -sI` via nginx: `HTTP/1.1 200 OK`, `Content-Type: text/html; charset=utf-8`, `Content-Length: 651`.
- `convert-services --dry-run`:

```
SERVICE                    NAME    TYPE    BUILDER     PROVIDERS  START COMMAND    PROPOSED                                            PROBLEMS
cmybc4d7b0003co3nx1625sb2  node    nodejs  railpack    node       "node index.js"  serviceType=app                                     -
cmybc4d7t0004co3n07o7gua4  dock    docker  dockerfile  -          -                serviceType=app builder=dockerfile targetPort=3000  -
cmybc4d8b0005co3nnu75e92x  broken  nodejs  -           -          -                -                                                   detect failed: detect_failed; Could not detect a language. Add a Dockerfile, or see the supported languages: https://railpack.com.
changes for cmybc4d7b0003co3nx1625sb2:
  - Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps.
changes for cmybc4d7t0004co3n07o7gua4:
  - Target port will be set to 3000, the port your image declares.
  - NODE_ENV=production will no longer be set; add it under Variables if your app needs it.
dry run: 2 clean, 1 with problems; nothing converted.
```
- API: `POST /detect` + poll + `POST /convert {dryRun:true}` on `node`: 200, `applied:false`, the PORT line, type still `nodejs`.
- `convert-services --apply --all-clean`: node → `app`/auto, dock → `app`/dockerfile/targetPort 3000, broken stays `nodejs`; exit 0; still 1 deployment (no redeploy).
- `POST /convert` on the converted node: 409 `convert_not_applicable`; on `broken` with its failed run: 409 `detect_not_done`.
- Redeploy of the converted `dock`: `deployed`, builder dockerfile, containerPort 3000, warnings `[]`, container env `PORT=3000` and no `NODE_ENV`; `curl -sI`: `HTTP/1.1 200 OK`, same content type and length as before.
- Logs: 0 `panic|nondetermin`; the start command never appears in worker/API logs.
- Not done: a browser walk of the banner (UI covered by build/lint/check:logic only); a redeploy of the converted Railpack service.
- Cleanup: worker/API stopped; `cp-<deploymentId>` removed (the first one was retired by the redeploy), nginx disconnected and `cp-proj-<projectId>` removed, the `localhost:54001/…` image, builder `t13cbuilder`, compose project `t13c` with volumes and network; scratch binaries/env/token deleted (kept: logs and the dry-run/apply text in the session scratchpad `t13c/`). `cp_*`, `cp-builder`, the dev DB/Redis and dev servers untouched; no prune. Disk free 16 GiB.

## Needs CTO
- Deviation 2 (EXPOSE read by the worker in the detect activity) and 3 (docker without a Dockerfile keeps auto).
- Deviation 5: the new codes `detect_not_done`, `convert_not_applicable`.
- `PATCH /settings` deletes only unfinished detect runs, so a done run older than a settings change can still be used to convert (within 1 h). The proposal uses the current stored settings, but the notices and the `builder=dockerfile` choice come from the run. Option: delete all of the service's runs on a settings PATCH, or compare the run's `effective` with the merged current settings.

## Reviewers, look hard at
- `convert.Run`: the type gate runs only under the row lock (the handler has no pre-gate); the dry run's rollback via `errDryRun`; `GetServiceDetectRun` freshness uses `updatedAt` (finish time).
- `legacyImagePorts` in the Detect activity: a Pull inside the detect budget; best effort; nothing tenant-controlled logged.
- `printable`/`strconv.Quote` in the CLI table, and that the repo-notice texts never carry a command or an unchecked value (`printableASCII` on the path and policy).
- `--apply --all-clean` exits 0 even when some services had problems (only `--ids` exits 3).
- UI: `ConvertBanner` step machine (Detect again resets; error after Convert keeps the lines and the button), and that the panel keeps the banner after conversion only for the converted service.

## Fix round 1 (reviews `task-13-step1-{security,staff,product}.md`; Verifier result pending)
Not committed yet: waiting for the coordinator's go (one commit `fix: Plan 4 Task 13 step 1 fix round 1 (<IDs>)`).
- STAFF-1 / PROD-3: `Propose` sets `builder=dockerfile` for every `docker` service (its builds and preview force it today; a repo config file still wins). A saved builder other than auto/dockerfile adds change `builder_dockerfile` with Product's line "Builder will be set to Dockerfile, which this service builds with today (the old builder ignored the saved Builder setting)." (only when the preview used the Dockerfile). The two unrealistic `TestPropose` docker rows are replaced by realistic ones (config file selects Railpack; saved railpack; saved dockerfile). Deviation 3 is withdrawn. CLAUDE.md sentence fixed.
- STAFF-2 / SEC-1: `Store.DeleteDetectRuns` (all runs of the service) replaces `DeleteUnfinishedDetectRuns` in the settings PATCH transaction. New `TestConvertServiceAfterSettingsPatch` (done run → PATCH → convert 404 `detect_run_not_found`); `TestDeleteDetectRuns` now expects the done run gone.
- PROD-2: (a) `DetectInput.BuilderForced` (set by `detectInput` for docker); the missing-Dockerfile hint then reads "No Dockerfile found at <path>. Add one to the repository, or change Dockerfile Path in Settings." (`TestBuildAndPushDockerTypeNeedsADockerfile` updated); (b) the Settings tab's Builder field is disabled on a legacy docker service with `HELP_LEGACY_BUILD_FIELD`.
- PROD-1: new `CONVERT_BANNER_DOCKER`; the plan's Task 12 carry-forward updated (doc, uncommitted).
- Deviation 7: `NOTHING_CHANGES_NOTE` = "Your app keeps its port and variables. The new builder is used from the next deploy."
- Error texts: `detect_not_done`, `convert_not_applicable` (Product's final texts).
- PROD-4: `convertErrorMessage` in the banner: invalid_settings → "One of this service's saved settings is not valid (<label>). Fix it in Settings, then try again." (label from `FIELD_LABELS`; field-less fallback without the parenthesis; never the server message).
- Variables help: `VARIABLES_HELP_LEGACY_DOCKER_PORT` = Product's text; `VARIABLES_HELP_LEGACY_PORT` ends "traffic goes to the lowest port its image EXPOSEs (3080 if it EXPOSEs none)."
- PROD-5: `changes for <id> (<name>):`; PROPOSED always shows `builder=`; the dry-run summary lists the ids with problems.
- STAFF-3: `legacyImagePorts` runs under its own 60 s context (`legacyPortsTimeout`); a timeout returns nil without a WARN. New test row (blocking pull).
- STAFF-4: CLAUDE.md prod command passes `-e ENV_ENCRYPTION_KEY` and says the worker must be up.
- STAFF-5: each service's outcome is printed on its progress line (`clean` / `converted` / `problem: …`); on a database or context error the table of the rows so far is printed before returning.
- STAFF-6: apply summary "converted N service(s), M left unconverted (M with problems: ids); …".
- STAFF-7: after the first `detect_timeout` the command stops ("stopping: … Is a Go worker running?") and lists the remaining services as "not detected: stopped after a detect_timeout".
- STAFF-8: `ConvertBanner` keeps the current run id in a ref; a dry-run/convert answer for another run is dropped; "Detect again" clears it.
- SEC-3: `printable` quotes `utf8.RuneError` (invalid bytes such as 0x9b); the SERVICE column and "changes for" go through `printable` (an `--ids` value included). `TestPrintable`.
- Backlog (uncommitted): SEC-2, SEC-4/STAFF-6 Step 4 note.
- Not covered by a test: STAFF-5's error-abort table (no cheap way to fail the DB mid-run in the test).
- VER-OBS-1: `TestConvertRunHoldsTheRowLock` (a dry-run `convert.Run` in an open transaction; a second `GetServiceForUpdate` with a 300 ms context must fail, then succeed after release). Mutation `GetServiceForUpdate` → `GetService` in `Run`: caught ("the row was not locked …"). The test releases the transaction before any Fatal (an earlier version hung the harness cleanup under the mutant).
- VER-OBS-2: the banner's Deploy runs once (a ref guards a second click before the re-render), and the panel removes the banner after the deploy is queued.
- Existing test renamed and updated: `TestPatchSettingsSupersedesDetectRuns` (a finished run is now deleted by a PATCH too).
- Checks: race ok on `internal/convert`, `store`, `api`, `cmd/migrate`, `workflows`, `worker/build`; `go vet` clean; golangci-lint 0 issues; gosec only the known G101; cp-ui lint 0 errors (4 old warnings), build ok, check:logic 97 passed.


## Steps 2-4 on the dev stack (2026-12-31, user-approved)

- **Step 2:** `pg_dump -Fc` to `~/cp-backups/pre-plan4-convert-20261231.dump` (10 tables of data, archive verified with `pg_restore -l`). Then `migrate up`: 00005 applied, so the dev DB is at goose 5.
- **Restart:** the dev API and worker were restarted on this branch. Binaries are in `~/cp-logs/bin/` and the worker runs with `RAILPACK_BIN=~/bin/railpack`. The old logs were moved to `~/cp-logs/go-{api,worker}.pre-plan4.log`.
- **Step 3, dry run** (`~/cp-logs/convert-dry-run-20261231.txt`). The user approved all 5 clean services; cutover-broken-repo stays legacy (repo not found).

```
loaded env file: /Users/manwindersingh/Desktop/infra-pilot/control-plane-go/.env (values not shown)
target: localhost:5432/control_plane
6 legacy service(s) to detect (each waits up to 3m0s for the worker)
[1/6] cmo1ujuuq00085j3nile889vw port ... clean
[2/6] cmo5s7i1k00051k3n0q914zvr manwinder ... clean
[3/6] cmo5znsen000h1k3nxu5r6xn8 portfolio ... clean
[4/6] cmp4hokl60003zp3nppnp0m3k portfolio ... clean
[5/6] cmpcptpti0001093nq13bc6l2 portfolio ... clean
[6/6] cmv33hhkg0008pu3n3tprzv2b cutover-broken-repo ... problem: detect failed: repo_unreachable
SERVICE                    NAME                 TYPE    BUILDER     PROVIDERS  START COMMAND  PROPOSED                            PROBLEMS
cmo1ujuuq00085j3nile889vw  port                 docker  dockerfile  -          -              serviceType=app builder=dockerfile  -
cmo5s7i1k00051k3n0q914zvr  manwinder            docker  dockerfile  -          -              serviceType=app builder=dockerfile  -
cmo5znsen000h1k3nxu5r6xn8  portfolio            docker  dockerfile  -          -              serviceType=app builder=dockerfile  -
cmp4hokl60003zp3nppnp0m3k  portfolio            react   dockerfile  -          -              serviceType=app builder=auto        -
cmpcptpti0001093nq13bc6l2  portfolio            react   dockerfile  -          -              serviceType=app builder=auto        -
cmv33hhkg0008pu3n3tprzv2b  cutover-broken-repo  docker  -           -          -              -                                   detect failed: repo_unreachable; Repository not found, or it is private. Check the URL and branch; private repositories are not supported yet.
changes for cmo1ujuuq00085j3nile889vw (port):
  - Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it).
  - NODE_ENV=production will no longer be set; add it under Variables if your app needs it.
changes for cmo5s7i1k00051k3n0q914zvr (manwinder):
  - Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it).
  - NODE_ENV=production will no longer be set; add it under Variables if your app needs it.
changes for cmo5znsen000h1k3nxu5r6xn8 (portfolio):
  - Your image declares no single port: the app will get PORT=8080 (Infra Pilot finds another port and warns if the app ignores it).
  - NODE_ENV=production will no longer be set; add it under Variables if your app needs it.
changes for cmp4hokl60003zp3nppnp0m3k (portfolio):
  - Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps.
  - NODE_ENV=production will no longer be set; add it under Variables if your app needs it.
changes for cmpcptpti0001093nq13bc6l2 (portfolio):
  - Your app will get a PORT variable (8080) and should listen on 0.0.0.0:$PORT; Railpack's start command does this for most apps.
  - NODE_ENV=production will no longer be set; add it under Variables if your app needs it.
dry run: 5 clean, 1 with problems: cmv33hhkg0008pu3n3tprzv2b; nothing converted. Convert with --apply --ids <ids> or --apply --all-clean.
```

- **Step 4, apply:** `--apply --ids <5 ids>` exited 0 and its proposals matched the approved table exactly (SEC-4). Output is in `~/cp-logs/convert-apply-20261231.txt`.
- **URLs before:** cmpcptpti... answered 200 text/html; the other four answered 404 (no route).
- **Redeploys:**
  - `port` (cmo1ujuuq..., owner dev@local): redeployed through the API, `deployed` with builder dockerfile, and port discovery routed to 80. It returned 404 before (no route) and returns HTTP 200 text/html now. Its two warnings: the image EXPOSEs 80, and the app listens on 80, not PORT=8080.
  - The other 4 were redeployed through `/auth/login` with the password the user supplied (owners manwinder@test.com, abc@test.com and manwindersingh@test.com).
    - All 4 are `deployed` with builder dockerfile, and port discovery routed each to 80 (nginx in the image).
    - All answer HTTP 200 text/html. The live cmpcptpti... answered 200 before; the other three answered 404 (no route).
    - Each records the same two warnings: the image EXPOSEs 80, and the app listens on 80.

## Step 5: remove the old JS Dockerfile generators (2026-12-31, user-approved)

Commit `9e379c6` (squashed into `aaebbf8`) `refactor(go): remove the old JS Dockerfile generators` (one commit, Go + UI + CLAUDE.md; no attribution; not pushed). The dev API/worker binaries in `~/cp-logs/bin`, the dev DB, the `cp_*` containers and `cp-builder` were not touched.

### Changes
- Deleted `internal/worker/build/dockerfile.go` (NodejsDockerfile, NextjsDockerfile, ReactDockerfile, ReactOutputDir, GenerateDockerfile, ReadPackageJSON, baseImage, cmdString) and `dockerfile_test.go`. The package doc comment moved to `builder.go`.
- `builder.go`: `UsesDetect` (and with it the STAFF-6 "legacy case"), `writeDockerfile` and the legacy `else` branch of `BuildAndPush` (its own `checkRepoTree` call, generated Dockerfile, `.` context, build dir = repo) are gone; every build goes through Detect (which runs the size cap and the symlink guard). New `ErrBuilderRemoved` and `RemovedBuildType(nodejs|nextjs|react)`: `BuildAndPush` returns `ErrBuilderRemoved` first thing, before any command, work dir or clone.
- `workflows/activities.go`: `BuildImage` decrypts variables for every type except a removed JS type; `buildError` maps `ErrBuilderRemoved` to non-retryable `BuilderRemoved` with the message `builder_removed: the old Node/Next/React builder was removed; switch this service to auto-detect`; `failureLines` writes `[error] This service uses the old Node/Next/React builder, which has been removed. Switch it to auto-detect (Switch to auto-detect on the service), then deploy again. [builder_removed]`.
- Kept, as required: the `"build-info"` `GetVersion`, `legacyBuildResult`, all `testdata/*history*.json`; also `legacyDefaultRef` (Plan 2 backlog, unrelated), `store.IsLegacyBuildType` (still docker + JS: convert, settings `targetPort` refusal, `appEnv`, port discovery off), `internal/convert` and `POST /services/:id/convert` for all four legacy types.
- Tests (Task 5 STAFF-6): `gitSpec` is now an `app` build and `withClone` writes a `Dockerfile` into the fake clone, so `TestBuildAndPushScrubsEveryReturnedError` (buildx-create, buildx-build, push), `StopsOnBuildFailure`, `HidesRepoCredentials`, `SwitchFailure*`, `VerifiesSha`, `GitStepTimesOut`, `ScrubsFetchWarning`, `LegacyDefaultRef`, `BuildTimesOut`, `RejectsBadImageTag` and the buildlog clone tests run through Detect's dockerfile path. `CreatesBuilderAndGeneratesDockerfile` → `CreatesBuilder` (full argv now `-f <repo>/Dockerfile … <repo>`), `ReusesBuilderAndKeepsDockerfile` → `ReusesBuilder`. `DoesNotWriteThroughDanglingDockerfileSymlink` (about `writeDockerfile`) → `RefusesEscapingDockerfileSymlink` (app and docker: `ErrSymlinkEscape`, no docker command, nothing created outside). `LegacyReactKeepsGeneratedDockerfile` and `LegacyGetsNoSecrets` → `TestBuildAndPushRemovedJSTypes` (all three types: `ErrBuilderRemoved` with its exact text, no command, work dir untouched; `RemovedBuildType` false for app/docker/image/redis/""). `repo_size_test` `guardTypes` drops `nodejs`. Workflows: `builder removed` cases in `TestBuildImageDetectErrors` and `TestBuildImageWritesBuildLog`; `TestBuildImage` keeps `nodejs` with the fake builder (comment says why `BuildEnv` is nil).
- UI: removed `usesLegacyGenerator`, `VARIABLES_HELP_LEGACY_BUILD`, `VARIABLES_HELP_LEGACY_PORT` and the generator branch of the Variables help; Root directory, Build command and Dockerfile path are no longer disabled for JS types (their values feed the conversion's detect); Builder stays locked for docker only. Kept because docker remains (Task 12 carry-forward "only when the last legacy type goes"): `VARIABLES_HELP_LEGACY_DOCKER_PORT`, `HELP_TARGET_PORT_LEGACY` (all four legacy types: the API refuses `targetPort` for them), `HELP_LEGACY_BUILD_FIELD` (docker's Builder), the "Legacy builder" badge (deployments with `builder` null: every pre-Task 5 deployment, docker's included), the convert banner for all four types. `builder_removed` added to `lib/errors.ts` and `KNOWN_CODE_TAGS`; `check:logic` updated (new failureSummary assertion, code list).
- `.claude/CLAUDE.md`: "Service types" rewritten (there is no separate "Auto-generated Dockerfiles" section any more); the container-port, build-time-variables and converting paragraphs no longer describe JS legacy builds.

### Decisions
- **Legacy `docker` path: kept.** One live docker service remains (`cmv33hhkg…` cutover-broken-repo; its repo is gone, user accepted it). It needs no generator code: since Task 5 it builds through Detect with the builder forced to `dockerfile` (`detectInput`, `BuilderForced`) and deploys with the Node-era port rules (`appEnv`, no discovery). Removing those would silently change a live service's port and `NODE_ENV`; they go only when the last docker row is converted or deleted.
- **Leftover `nodejs`/`nextjs`/`react` rows: fail clearly, non-retryable.** None are live, but rows (soft-deleted, restored, another database) could exist. A deploy fails in `BuildImage` with `builder_removed` (no retry), the deployment is `failed`, and the build log's top `[error]` line tells the owner to switch to auto-detect and deploy again. The refusal lives in `BuildAndPush` so it covers every caller and needs no workflow change (no replay risk). Not chosen: letting such a row fall through to Detect/Railpack (it would build as an app but `RunContainer` would still apply the legacy port rules: a silent half-conversion); refusing at `POST /services/:id/deploy` (possible follow-up, see below).

### Tests (all from `control-plane-go/` unless noted; logs in the session scratchpad)
- `go test -race -count=1 ./internal/worker/build/` → `ok infrapilot/internal/worker/build 6.507s`.
- `go test -race -count=1 ./internal/workflows/` → `ok infrapilot/internal/workflows 10.620s`.
- Replay: `go test -count=1 -run Replay -v ./internal/...` → `TestDeployWorkflowReplay` PASS (all four deploy histories), `TestDetectWorkflowReplay` PASS.
- `go build ./...`, `go vet ./...` → clean. `golangci-lint run` → `0 issues.`
- `gosec -quiet -exclude=G204 ./...` → 1 issue, the known pre-existing G101 on `buildsecrets.go:23` (`CP_BUILD_SECRET_` prefix; untouched), plus the known "export data version 5" type-check noise of the old local gosec binary.
- `cp-ui`: `npm run lint` → 0 errors, the 4 pre-existing exhaustive-deps warnings; `npm run check:logic` → `ok: 97 checks passed`; `npm run build` → built.
- Not run: the full `go test -race ./...` (only `internal/worker/build` and `internal/workflows` changed; `internal/runtime` holds the run open ~16 min, OBS-1) and `scripts/e2e-temporal.sh`; both belong to the Part 1 gate.

### Reviewers, look hard at
- `BuildAndPush` after the branch removal: `sc` is now set three times (before/after the work dir, after `buildArgs`), the build runs with dir `""` for every build, and the scrubber/typed-error ordering (`ErrWorkerMisconfigured`, `BuildStepFailedError`, timeouts) is unchanged. `ErrBuilderRemoved` returns before the `retErr` scrub defer is registered: its text is fixed.
- `BuildImage` skips variable decryption only for removed JS types; docker and app still get them.
- STAFF-6 coverage: the moved tests now exercise Detect's dockerfile path; check none silently lost an assertion (the old `" ."` suffix check in `LegacyDefaultRef` became `" -t img:<ref> "`).
- Product: the convert banner text for JS types still says "Built with the old Node/Next/React builder…" (Task 12 final text). Such a service now cannot deploy at all; Product may want a stronger banner ("This service cannot deploy until you switch to auto-detect"), and/or `POST /services/:id/deploy` could answer 409 `builder_removed` up front instead of queuing a deployment that fails in the worker.
- The `[error]` sentence says "Switch it to auto-detect (Switch to auto-detect on the service)" to name the banner button; Product may prefer other wording (the `lib/errors.ts` text omits the parenthesis).

## Part 1 gate fix round (2026-12-31)

Commit `5896b6b` (squashed into `aaebbf8`) `fix: Plan 4 Part 1 gate fix round (STAFF-1..4, STAFF-6, STAFF-8, SEC-G1, PROD-G1, PROD-G2, PROD-G3, PROD-G6)` (explicit paths, no attribution, not pushed). Inputs: `part1-gate-{staff,security,product}.md`.

### Changes
- **STAFF-1 (`scripts/smoke-prod.sh`).** Default repo `https://github.com/manwindersingh1712/infra-pilot-fixtures` @ `main`, root directory `express` (`SMOKE_ROOT_DIR`, `SMOKE_EXPECT` "express ok"), deadline 900 s, input shape checks on the SMOKE_* overrides. New checks, in order after the hardening flags:
  1. worker `/tmp` in `/proc/mounts` has `noexec`, and `/bin/busybox` copied to `/tmp` is refused when executed;
  2. `/tmp/railpack/mise/mise-<ver>` links to the compose `RAILPACK_MISE_BIN` (`/opt/railpack/mise-…`), worker arch printed (VER-3: the amd64 path is covered when run on amd64);
  3. the worker logged `build logs: summary mode`;
  4. clone pin: in the worker image, `GIT_TRACE_CURL=1 timeout 60 git -c http.curloptResolve=github.com:443:127.0.0.1 … ls-remote https://github.com/…` must fail, libcurl must log `Added github.com:443:127.0.0.1 to DNS cache` and `Trying 127.0.0.1:443`, and no other address. **Deviation:** 127.0.0.1 instead of 192.0.2.1 — with 192.0.2.1 the connect waits ~2 min for the TCP timeout in `git-remote-https`, and a `timeout` on git alone does not stop that child (tried locally: the trace prints `Trying 192.0.2.1:443...` and then hangs); nothing listens on 443 in the worker's netns, so the loopback pin fails at once and proves the same thing;
  5. register, project, then an **app service with the Task 11 body** (`{projectId, name, repoUrl, branch}`, answer must be `serviceType: app`), PATCH `rootDirectory`;
  6. a detect run (`POST /services/:id/detect`, poll up to 330 s) must be `done` with `builder: railpack` and the `node` provider (builder/provider checks only for the default repo);
  7. deploy → `deployed`, deployment `builder: railpack`, no `mise-*` regular file anywhere under the worker's `/tmp` (Railpack used the baked mise), app answers "express ok" through Caddy → nginx;
  8. a second app service with `buildCommand` `echo smoke-leak-<random>; exit 1` → `failed`; its build lines read from Redis (`redis-cli --json XRANGE logs:stream:<dep>`, worker side) and from `GET /logs/deployments/:id?sources=build` (API side) must all start `[info] `/`[hint] `/`[error] `, contain neither the marker, `exit code`, `did not complete successfully`, `#<n>` nor a `[build]`/`[clone]`/`[detect]`/`[push]` tag, and include the exact summary `[info]` line and `[error] The build failed: a build step exited with an error. [build_failed]`;
  9. then the old SSE and rate-limit checks. Cleanup deletes both services (purgeData=true) and removes both services' leftover containers, volumes and images.
  Checked here: `bash -n`; `SMOKE_CONFIG_ONLY=1` with an own project name (`cp-gfixcfg`, ports 28880/28443/25001/28233, edge 10.253.154) → `CONFIG_OK`, and the merged config's `.services.worker.environment.RAILPACK_MISE_BIN` = `/opt/railpack/mise-2026.12.12` (the jq path the script reads); the `redis-cli --json XRANGE` shape and the jq parse against a throwaway `redis:7-alpine` (removed); the `GIT_TRACE_CURL` line format with the host git. The full run (images, ~10 GB) is the Verifier's.
- **SEC-G1/STAFF-2.** `setServiceEnv` encrypts, then runs the PORT check on the type read by `GetServiceForUpdate` and `UpsertEnvVar` in one `InTx`; a service deleted in between answers 404 `service_not_found`. Test `TestSetEnvPortCheckWaitsForTheRowLock`: a transaction holds the row lock and converts nodejs → app; the env POST (PORT=abc) must still be waiting after 500 ms and then answer 400 `invalid_port_variable`, with no row stored. Against the old handler it fails (`PORT=abc after the conversion: 200`).
- **STAFF-4/PROD-G3.** `store.IsRemovedBuildType` (nodejs/nextjs/react; `build.RemovedBuildType` delegates to it). `deployService` answers 409 `builder_removed` after the ownership check, before any write. Test `TestDeployRemovedBuilderTypesIs409` (all three types, no deployment or outbox row; docker still 200; fails against the old handler). Existing deploy tests that seeded `nodejs` now seed `app` (fixture change only, assertions unchanged). UI: `isRemovedBuilderType`; the Deployments tab shows the `builder_removed` sentence (`codeMessage`) instead of "Deploy Latest" (and drops the "Click Deploy Latest" empty-state line) until the service is converted in the panel (`convertedId`); the banner's own Deploy after Convert is unchanged.
- **PROD-G1.** `CONVERT_BANNER_JS` and new `CONVERT_FAILED_NOTE_JS` with Product's final texts; `convertFailedNote(type)` (docker keeps `CONVERT_FAILED_NOTE`); `ConvertBanner` uses it.
- **PROD-G2.** One sentence in `activities.go msgBuilderRemoved` (+ ` [builder_removed]`) and `errors.ts`: "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again."; test row updated.
- **STAFF-3/PROD-G6.** Runbook: the build-time variables line now says JS services do not build at all (409 `builder_removed`); new "Upgrading to Plan 4 (convert legacy services)" under Upgrades: backup, dry run (`export ENV_ENCRYPTION_KEY`, `dcp run --rm -e ENV_ENCRYPTION_KEY migrate convert-services`, worker running), approve, `--apply --ids` (exit 3), redeploy and `curl -sI` compare, Set Target port.
- **STAFF-6.** `convertWait` = `store.DetectRunStale + 15s` (5m15s, the UI's window).
- **STAFF-8.** `repo_host_forbidden` dropped from `KNOWN_CODE_TAGS` with a comment (ruling 4); `errors.ts` keeps its message (the API/detect code still exists).
- check:logic: new assertions for the JS banner, both failed notes, the `builder_removed` sentence and `isRemovedBuilderType` (inside the existing banner check, so the count stays 97).
- Not edited (agent rule: no CLAUDE.md changes): `.claude/CLAUDE.md` still quotes the old `builder_removed` sentence, "up to 3 min" for the CLI and has no 409 on the deploy route; the exact edits are listed at the end of backlog.md "Plan 4 Part 1 gate".
- Docs left uncommitted: backlog.md (new "Plan 4 Part 1 gate" section: SEC-G2 PROBE_IMAGE digest pin → before first VM deploy, SEC-G3, SEC-G4, SEC-G5 facts into SEC-Q1, SEC-G6, SEC-G7, STAFF-5, STAFF-7, PROD-G4, PROD-G5; Task 13 Step 1 SEC-2 marked fixed; the "duplicate concurrency-cap line" exists only once, nothing removed) and the release note (the JS deploy sentence now describes the 409 / hidden Deploy).

### Tests (from `control-plane-go/` unless noted; logs in the session scratchpad, `gfix-*`)
- `go build ./...`, `go vet ./...` → clean. `golangci-lint run` → `0 issues.`
- `go test -race -count=1`, one package at a time: `internal/api` ok 43.2s, `internal/store` ok 4.2s, `internal/worker/build` ok 6.5s, `internal/workflows` ok 9.9s, `cmd/migrate` ok 5.5s.
- `gosec -quiet -exclude=G204` on the touched packages → only the known G101 `buildsecrets.go:23`.
- `cp-ui`: `npm run lint` → 0 errors (4 known warnings); `npm run build` → built; `npm run check:logic` → `ok: 97 checks passed`.
- `bash -n scripts/smoke-prod.sh` → ok; `SMOKE_CONFIG_ONLY=1` run → `CONFIG_OK`.
