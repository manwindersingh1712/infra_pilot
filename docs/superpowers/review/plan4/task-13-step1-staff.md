# Plan 4 Task 13 Step 1: Staff review

Scope: `50cf67e` (squashed into `aaebbf8`) (convert existing services: `internal/convert`, `cmd/migrate convert-services`, `POST /services/:id/convert`, the Detect activity's `legacyImagePorts`, UI `ConvertBanner`, `.claude/CLAUDE.md`). Record read: `review/plan4/task-13.md` (deviations 1-10, Needs CTO, look-hard list). Plan text: Task 13 with the Task 4, 5, 8, 11 and 12 carry-forwards.

## Checks run (non-race, focused; logs in the session scratchpad `t13s1-staff-*.log`)
- `go build ./...` ok; `go vet` on convert, cmd/migrate, api, workflows, store: clean.
- `golangci-lint run` on the same packages: 0 issues.
- `go test -count=1`: `internal/convert` ok, `internal/svcconfig` ok, `internal/store -run TestConvertStoreCalls` PASS, `internal/api -run TestConvertService*` (4 tests) PASS, `cmd/migrate -run Convert` ok, `internal/workflows -run TestDetectActivityLegacyImagePorts` PASS, `TestDetectWorkflowReplay` and `TestDeployWorkflowReplay` PASS (checked with `-v` that the integration tests ran and did not skip).
- `cp-ui npm run check:logic`: 97 checks passed.
- Dev stack untouched (testcontainers only).

## Plan conformance
- Dry-run table columns (id, name, old type, detected builder, providers, start command, proposed settings, problems): all present. The start command is `strconv.Quote`d, and every other tenant text goes through `printable`. OK.
- Sequential runs with a 3 min wait each, and the CLI has no Temporal client (CTO-3): it uses the API's store calls (`CreateDetectRun` plus a `detect.requested` event only when the run was created) and polls the rows. OK.
- JS types → app, builder auto, no targetPort, and a failed detect is a problem. OK. `docker` → app + dockerfile: changed by deviation 3, see STAFF-1.
- `--apply --ids` / `--all-clean`: one transaction per service, no redeploy, prints what changed. OK.
- Security note: settings go through Normalize + Validate. No command goes into a Dockerfile or a log line. The repo notices name the key only for commands and show only validated scalar values (with `printableASCII`). OK.
- Task 4 STAFF-3: `invalid_build_source` reaches the problems column as `detect failed: invalid_build_source` with its hints, under its own code. OK.
- Task 5 STAFF-1: (a) is covered, for docker only (correct: the builder notice means nothing for JS types). (c) deploy keys from a config file: covered for every legacy type, which is a superset and a good thing, because the JS generators ignore config files today. (b) a parse or validate error is a problem, not a notice (deviation 9): agree, because the converted build would fail the same detect.
- Task 8 PROD-2: targetPort = the single EXPOSE, "no single port" otherwise, and the NODE_ENV line. Both are in the dry run and in the banner. OK.
- Task 11 SEC-5: the type gates are re-checked on the row read under `FOR UPDATE`, an existing PORT is checked with `runtime.ParsePort`, and `ConvertServiceType` is also conditional on the old type, so there are two guards. OK.
- Task 12: banner texts, flow, the five change lines and the `errors.ts` sentences match the Product texts. The legacy texts and helpers are left for Step 5, as planned. OK.
- Step 5 items (generator removal, STAFF-6 test move, `UsesDetect` legacy case, release note) are correctly not started.

## Design notes
- The `internal/convert` package (deviation 1) is the right call: one place for the proposal and the transaction, shared by the CLI and the route. `Propose` is pure and `Run` takes a `*store.Store` (tx), so only `store` writes SQL.
- `convert.Run`:
  - It locks the row, gates the type under the lock, checks run ownership in SQL (`"serviceId" = $2`), and requires `done` plus freshness on `updatedAt` (DB clock; finish time ≈ clone time, the right anchor).
  - It decrypts PORT, then runs Propose, then the conditional update.
  - Dry-run rollback via `errDryRun` is fine: nothing is written with `apply=false`, and the rollback only frees the lock early.
  - A run deleted by a newer detect gives `detect_run_not_found`, which already has a UI sentence.
- Detect replay: the workflow code did not change. `legacyImagePorts` lives inside the activity's `Result` JSON (`omitempty`), so recorded histories replay unchanged. `TestDetectWorkflowReplay` passes. A build's `buildInfo` never sets the field.

## Findings

[STAFF-1] severity: medium
where: control-plane-go/internal/convert/convert.go:126-133 (Propose, docker branch); interacts with internal/worker/build/builder.go:787-792 (detectInput)
problem: The detect preview of a legacy `docker` service always forces dashboard `builder=dockerfile` (`detectInput`, the same as a legacy build; only a repo config file overrides it). The proposal ignores that and keeps any explicit stored builder. A legacy docker service whose stored builder is `railpack` is possible: PATCH allows `builder` on legacy types, and the UI says "Applies after switching this service to auto-detect."
- Such a service gets a dry run and a card that show a Dockerfile build.
- After Convert it builds with Railpack: its Dockerfile is silently dropped. No "What changes" line says so, and the banner says "your Dockerfile is still used". Railpack was never checked against the repo.

The rationale for deviation 3 is also wrong. A legacy docker repo without a Dockerfile does not "already build with Railpack": its detect fails with the missing-Dockerfile hint unless a repo config file selects Railpack. So `Detected.Builder == "railpack"` for a docker service means a config file chose it. The plan's rule (`builder=dockerfile`) gives the same result there, because the config file still wins over the dashboard value.
evidence: `TestPropose` rows "docker without a Dockerfile keeps auto (Railpack today)" and "docker with an explicit builder keeps it" use `Detected{Builder: "railpack", Providers: ["node"]}`, which the docker preview cannot produce without a config-file origin.
fix:
- For `docker`, follow the plan: set `builder=dockerfile` whenever the stored builder is auto, whatever the preview found (the config file still wins at build time, as today).
- When the stored builder is explicit and not `dockerfile`, add a change line such as "Builder will be Railpack (set in Settings): your Dockerfile will not be used." (Product to word it). Alternatively, make it a problem until the owner sets `dockerfile` or confirms.
- Make the test rows realistic: a docker run with `Effective.Origin["builder"]="railway.json"`.

[STAFF-2] severity: medium (the Needs CTO item: recommendation)
where: control-plane-go/internal/api/settings.go:250 (`DeleteUnfinishedDetectRuns`), internal/convert/convert.go Run
problem: A `done` run older than a settings PATCH can still convert within the hour. The UI reaches this easily: the banner is at "ready", the owner opens Settings, changes Root Directory, repo or branch and saves, then comes back and clicks Convert. The proposal mixes the current settings with the old run's `Detected.Builder` (used to force `dockerfile`, STAFF-1), its `legacyImagePorts` and its repo notices. The "What changes" list the user approved then describes a different source.
fix (recommended over comparing `effective`): in the PATCH transaction, delete all of the service's detect runs, not only unfinished ones. Done runs are disposable already, because `CreateDetectRun` deletes them on the next create. Convert then answers 404 `detect_run_not_found`, whose UI sentence ("This detection was replaced … Run it again.") fits. Add an API test: done run, then PATCH, then convert gives 404. Env var changes need nothing, because Run reads PORT live.

[STAFF-3] severity: low
where: control-plane-go/internal/workflows/detect.go:209-237 (legacyImagePorts)
problem: The inspect, pull and inspect run on the activity context, inside `StartToClose = DetectBudget`, after the clone. `ScheduleToClose` is the budget plus 10 s, so a timeout is effectively not retried. A slow pull of a pruned image (large image, busy registry) therefore turns a best-effort field into a failed detect run, so the service shows as a problem instead of "no single port". It also leaves the pulled image on the worker host. Logging is fine: no image name or tenant text.
fix: bound the lookup with its own context (for example 60 s, or the remaining deadline minus a margin, whichever is smaller). On timeout return nil.

[STAFF-4] severity: low (docs)
where: .claude/CLAUDE.md "Converting legacy services" (prod: `docker compose run --rm migrate convert-services …`)
problem: The prod `migrate` service has only `DATABASE_URL` (no `env_file`), so this command exits with "ENV_ENCRYPTION_KEY is required" (`RequireWorker`). It fails safe, but the documented command does not work.
fix: document `dcp run --rm -e ENV_ENCRYPTION_KEY migrate convert-services …` with the key exported from `.env.production` (as for `encrypt-env`), or add the key to the migrate service. Also mention that the prod worker must be up.

[STAFF-5] severity: low
where: control-plane-go/cmd/migrate/convert.go:150-157 (convertServices loop)
problem: A database or context error (including Ctrl-C) in service k returns at once without printing the table. With `--apply`, the services already converted in that run are never reported; only the `[i/n]` progress lines remain.
fix: print each row's outcome as soon as it is decided (at least "converted <id>"), or write the table of the rows collected so far before returning the error.

[STAFF-6] severity: low
where: cmd/migrate/convert.go (`--apply` path); runbook Step 4
problem:
- `--apply` re-runs detect, so the applied proposal can differ from the dry-run table the user approved (a new commit, a settings change).
- The `--apply` summary says only "converted N". It omits "M with problems".
- On exit codes: `--all-clean` exiting 0 with problem rows is right. Its contract is "convert the clean ones", the problems are expected and listed, and `--ids` (the runbook path) exits 3.
fix: add "M left unconverted (see problems)" to the apply summary. In Step 4, diff the apply table against the approved dry-run table and record both.

[STAFF-7] severity: low
where: cmd/migrate/convert.go convertOne / waitDetectRun
problem: With no Go worker running, the dry run waits the full 3 min for every service (N × 3 min) before it reports the same `detect_timeout` on each one.
fix: after the first `detect_timeout`, stop or skip the remaining waits and print "is a Go worker running?" once. Alternatively, before the loop, check that an earlier `detect.requested` event was dispatched.

[STAFF-8] severity: low (UI)
where: cp-ui/src/components/ConvertBanner.tsx check()/onOutcome
problem: The dry-run answer of an older run can arrive after "Detect again" has started a new run (`onStateChange("running")` → `detecting`). It overwrites the step with `ready` and the old runId. That run was deleted by the new `CreateDetectRun`, so Convert answers 404 until the new outcome replaces the step. The window is short and the result is visible and recoverable.
fix: keep the current runId in a ref, and ignore a `check`/`convert` answer for any other run.

[STAFF-9] severity: low (tests; deviation 10)
where: internal/convert/convert_test.go, cp-ui
problem: The tests are strong enough overall:
- branch-level rows for every change code, problem and gate;
- 404/409/400 mapping and ownership;
- dry run writes nothing;
- `--ids` exit 3 and the unknown id;
- timeout row;
- quoting of control characters;
- `legacyImagePorts` including pull-then-inspect.

The gaps:
- the two unrealistic docker rows (STAFF-1);
- no test of the stale run after a PATCH (STAFF-2);
- no test of the CLI's error-abort path (STAFF-5);
- the `ConvertBanner` state machine is untested: there is no component harness, only `check:logic` helpers, and no browser walk was done.

The order (tests after the code) is acceptable given this coverage.
fix: the rows and tests above. The Verifier should walk the banner in a browser during Step 4: detect, What changes, Convert, Deploy, and Detect again.

## Deviations
1. `internal/convert` and the route in `api/convert.go`: agree.
2. The worker reads EXPOSE in the Detect activity: agree. It is the only component with Docker, and the field is best effort. Bound the pull (STAFF-3).
3. docker without a Dockerfile keeps auto: disagree with the rationale and prefer the plan's rule. The outcome is equivalent only when a config file picks Railpack, and the explicit-builder case is a silent behaviour change (STAFF-1).
4. JS types keep a non-default stored builder: agree. The JS preview runs with the stored builder (no forcing), so the card and the result agree.
5. New codes `detect_not_done` and `convert_not_applicable`: agree. Both map to 409 with UI sentences.
7. "Nothing else changes." fallback: fine technically; Product to confirm the wording.
8. NODE_ENV line when no `node` provider: agree. It matches `appEnv` exactly (legacy always sets it; app only with the node provider).
9. Config parse or validate errors are problems: agree.
10. TDD order: see STAFF-9.

## Needs CTO (Staff recommendation)
- Stale run predating a PATCH: delete all detect runs of the service in the PATCH transaction (STAFF-2). This is simpler and stricter than comparing `effective` against the merged settings, and it reuses an existing code and UI sentence.
- Deviation 3: revert to the plan's rule plus the explicit-builder line (STAFF-1).

## .claude/CLAUDE.md accuracy
Accurate against the code: flags, the 3 min wait, exit 3 for `--ids`, no redeploy, codes, change codes, the route contract and the generators kept until Step 5. Two corrections:
- the prod invocation needs the key (STAFF-4);
- the sentence "a docker repo without one keeps `auto`, as it builds today" is wrong (STAFF-1): without a config file, such a repo fails detect today.

RESULT: CHANGES REQUESTED (0 critical, 0 high, 2 medium, 7 low)
