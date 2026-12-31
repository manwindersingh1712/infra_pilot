# Plan 4 Part 1 gate: Staff review

Range: `git diff 0e485cd..HEAD` (Plan 4 Tasks 0-13; HEAD `9e379c6`, Task 13 Step 5, reviewed in full here, as it had no review of its own). Per-task Staff reviews already exist in `review/plan4/*staff*.md`; this review looks at how the tasks fit together.

## Checks run (from `control-plane-go/` unless noted; logs in the session scratchpad)

| Check | Result |
|---|---|
| `go build ./...` | ok |
| `go vet ./...` | ok |
| `golangci-lint run` | `0 issues.` |
| `go test -short -p 2 ./...` | ok, 21 packages, no failures |
| `go test -count=1 -run 'Replay\|TestBuildAndPush\|TestBuildImage\|TestDetect\|Staleness\|Timeouts\|TestDeploy' ./internal/workflows/ ./internal/worker/build/` (not short) | ok |
| `go test -race -short` on `workflows`, `worker/build`, `convert`, `svcconfig`, `api`, `cmd/migrate` | ok |
| `deadcode` (x/tools) with `-test` | nothing new; only the old `Aggregator.ActiveStreamCount` |
| `deadcode` without `-test` (code that only tests reach) | Plan 4 adds `build.hintTexts` and `runtime.ParseProcNetTCP` (STAFF-7) |
| cp-ui `npm run lint` | 0 errors, the 4 known `exhaustive-deps` warnings |
| cp-ui `npm run build` | built |
| cp-ui `npm run check:logic` | `ok: 97 checks passed` |

Not run here: the full `go test -race ./...`, `scripts/e2e-temporal.sh`, the worker image build and `scripts/smoke-prod.sh`. They belong to the Verifier's gate steps, and the last one cannot pass yet (STAFF-1).

## Cross-task coherence

**Workflow versioning.** `DeployWorkflow` calls `GetVersion` in this order: `"build-info"` (in `buildStep`, only for builds), `"predeploy"` (after `EnsureNetwork`, on every path), then `"port-discovery"` (in `waitHealthy`). Each one branches only on history data (the job from `LoadJob`, or the `BuildOutput` settings). I decoded the marker events of the four recorded histories:

| History | Markers |
|---|---|
| `deploy_history.json` | none (before Task 5) |
| `deploy_history_build_info.json` | build-info=1 |
| `deploy_history_port_discovery.json` | build-info=1, port-discovery=1 |
| `deploy_history_predeploy.json` | build-info=1, predeploy=1, port-discovery=1, and a `PreDeploy` activity |

A run that was already past `EnsureNetwork` when the worker was upgraded from Task 9 to Task 10 replays `"predeploy"` as `DefaultVersion` (no marker, later events present), and `"port-discovery"` still keeps its own marker. That is correct. Step 5 changes no workflow code: the refusal lives in `BuildAndPush`. `legacyBuildResult` and all the histories are kept, and `TestDeployWorkflowReplay` and `TestDetectWorkflowReplay` (both detect histories) pass. `DetectWorkflow` has no `GetVersion` yet; that is fine as its first version.

**Activity timeouts against the staleness windows.**
- Deploy: `TestDeployingStaleWindowExceedsDeployPhase` counts `PreDeploy` (15 min, one attempt), and the sum stays under `DeployingStaleAfter` (4 h).
- Detect: `DetectBudget` = 5 s + 60 s clone + 2 min prepare (prepare is capped by `min(config, DetectPrepareTimeout)`, so `RAILPACK_PREPARE_TIMEOUT_SECONDS=600` cannot break it) + 15 s. The rest of the chain is detectScheduleToClose (+10 s), then `DetectRunTimeout` (4m30s), then `store.DetectRunStale` (5 min). `detectStartMaxAge` is derived from these, and `TestDetectTimeoutsFitTheStaleWindow` pins the chain.
- The UI polls for 5m15s (`DETECT_WINDOW_MS`), which matches CLAUDE.md. The CLI waits 3 min; see STAFF-6.
- The heartbeats are consistent: `BuildImage` beats every 20 s against a 1 min timeout, `Detect` every 10 s against 30 s, and `PreDeploy` every 5 s against 60 s, with the throttle capped at 5 s.
- The known gap is unchanged: `BuildImage`'s 30 min StartToClose against the git and push step budgets (backlog Task 5 STAFF-3, next maintenance batch).

**Error codes.** Every non-retryable `buildError` type has a matching `failureLines` sentence with a `[code]` tag. Every tag the worker emits is in `KNOWN_CODE_TAGS` (`deployLogs.ts`) and has a message in `lib/errors.ts`; this includes `builder_removed`, added in Step 5. `detectCode` returns only codes that `errors.ts` knows. Every new API code from Plan 4 has a message: `service_type_retired`, `service_type_not_available`, `repo_url_required`, `invalid_settings`, `settings_not_supported`, `detect_*`, `convert_not_applicable` and `invalid_port_variable`. The only API codes without a message are pre-Plan-4 ones (`forbidden_host`, `method_not_allowed`, "Cannot connect service to itself"), and the UI falls back correctly for them. One tag is never emitted (STAFF-8).

**Config and docs.** Every variable read in `internal/config/config.go` is in `.claude/CLAUDE.md`, with defaults that match. The `BUILD_LOGS` gate, the `RAILPACK_*` pins, `DEFAULT_CONTAINER_PORT` (legacy only) and the `HEALTH_TIMEOUT_SECONDS` interplay are documented correctly. CLAUDE.md "Service types" matches Step 5. `runbook/prod-compose.md` has one stale sentence and no Plan 4 upgrade step (STAFF-3).

## Step 5 (`9e379c6`) in detail

- **Removal.** `dockerfile.go` and its tests are gone (the generators, `ReadPackageJSON`), along with `writeDockerfile`, the legacy `else` branch (its own `checkRepoTree`, the `.` build context, the repo as working dir) and `UsesDetect`. Every build now goes through `Detect`, which runs the size cap and the symlink guard. `stream(bctx, "", …)` is correct because the Detect argv carries `-f <repo>/Dockerfile … <repo>` (asserted in full in `TestBuildAndPushCreatesBuilder`). No identifier in the module refers to the removed symbols. `deadcode -test` finds nothing new.
- **The `ErrBuilderRemoved` refusal.** It is the first statement of `BuildAndPush`: no command runs, no work dir is created and nothing is cloned (`TestBuildAndPushRemovedJSTypes` checks all three, for all three types, plus `RemovedBuildType` returning false for app, docker, image, redis and ""). It returns before the `retErr` scrub defer is registered, which is fine because the text is fixed. `BuildImage` skips decryption only for the removed types. `buildError` maps the error to non-retryable `BuilderRemoved` and `failureLines` writes the `[builder_removed]` sentence; the table tests cover both, including summary mode. The `Detect` activity (convert preview) does not go through the refusal, so leftover JS rows can still be converted.
- **STAFF-6 scrubbing tests.** `gitSpec` is now an `app` build and `withClone` writes a Dockerfile. `TestBuildAndPushScrubsEveryReturnedError` still covers buildx inspect/create, build and push failures with the token-bearing URL and still asserts "no `ghp_`" plus "`boom` kept". `HidesRepoCredentials`, `StopsOnBuildFailure`, `LegacyDefaultRef` (`" ."` suffix → `" -t img:<ref> "`), `ScrubsFetchWarning` and the timeout tests keep their assertions. Two tests were removed on purpose:
  - `LegacyGetsNoSecrets`: the behaviour it pinned is gone.
  - The inside-the-repo dangling-symlink half of `DoesNotWriteThroughDanglingDockerfileSymlink`: nothing writes into the clone any more. The escaping-link half moved to `RefusesEscapingDockerfileSymlink` and now runs for both app and docker. It asserts that docker never ran and that nothing was created outside the repo.

  No assertion was lost silently.
- **Legacy docker path.** Kept and coherent: `detectInput` forces `dockerfile` (a repo config file still wins), and `appEnv` and `waitHealthy` keep the Node-era port rules (`IsLegacyBuildType` still includes docker). `repo_size_test` `guardTypes` = docker, app.

## Findings

```
[STAFF-1] severity: high
where: control-plane-go/scripts/smoke-prod.sh:309-322
problem: The gate's required prod-image smoke cannot pass, and it has none of the Plan 4 checks the plan assigns to it.
evidence: smoke-prod.sh is unchanged since Plan 3 (git log). It creates the test service with
  {"serviceType":"nodejs",…}, which the API has refused with 400 service_type_retired since Task 11
  (services.go:191). The script then dies at "create service failed". Even with that fixed, it would
  deploy a type whose builder Step 5 removed (builder_removed). The checks that plan line 680 and the
  backlog/decisions assign to it are missing (grep finds no noexec, /proc/mounts, sources=build,
  detect or 192.0.2.1):
  (a) a detect run and a Railpack build inside the worker image with the baked mise and /tmp noexec
      (CTO-1, Task 3 SEC-4/VER-4);
  (b) the in-image git clone pin (Task 6a STAFF-10, plan line 669);
  (c) one failing build in prod mode, whose ?sources=build holds only [info]/[hint]/[error] lines with
      no BuildKit output and no exit code (Task 7 ruling, plan line 670);
  (d) the amd64 mise path (Task 3 VER-3), if run on amd64.
fix: Create the smoke service with the Task 11 body ({projectId, repoUrl, branch}, i.e. app). Add
  (a)-(c): POST /services/:id/detect and poll to done, a Railpack build of a fixture without a
  Dockerfile, a /proc/mounts noexec check on the worker's /tmp, a failing build (a missing branch or a
  failing RUN) with the sources=build line filter assertion, and the clone-pin probe. Then run it in
  its isolated project. The gate cannot close before this; no Go change is needed.

[STAFF-2] severity: low
where: control-plane-go/internal/api/services.go:411-436 (setServiceEnv)
problem: A carry-forward owned by Step 5 did not land, and no one owns it now.
evidence: backlog "Plan 4 Task 13 Step 1" SEC-2 (owner Engineer, Task 13 Step 5): the PORT check reads
  svc.ServiceType outside a row lock, and UpsertEnvVar runs without one. Step 5 (9e379c6) does not
  touch internal/api, and task-13.md's Step 5 section does not mention it. The worker's deploy-time
  invalid_port_variable is the backstop, so the impact is a failed deploy, not a bad one.
fix: Land it now: run the type check and the upsert in InTx after GetServiceForUpdate. Or re-own it in
  backlog.md explicitly (next maintenance batch).

[STAFF-3] severity: low
where: docs/superpowers/runbook/prod-compose.md:71, :106-110
problem: The runbook is stale after Step 5 and has no Plan 4 upgrade step.
evidence: Line 71 says "legacy nodejs/nextjs/react builds get none [variables] until they are
  converted", but they do not build at all now (builder_removed). "Upgrades" says nothing about
  converting legacy services. The prod `convert-services` command (with `-e ENV_ENCRYPTION_KEY` and a
  running worker) is only in .claude/CLAUDE.md. An operator who upgrades a Node-era host will find
  every nodejs/nextjs/react service failing with builder_removed until conversion.
fix: Fix line 71. Add an "Upgrading to Plan 4" item under Upgrades: after `dcp up`, run
  convert-services --dry-run, review, then --apply (link or copy the CLAUDE.md command); legacy JS
  services cannot deploy until they are converted; a docker service keeps building.

[STAFF-4] severity: low (Product to decide)
where: cp-ui/src/lib/convert.ts:9; control-plane-go/internal/api (POST /services/:id/deploy)
problem: For a leftover JS row, the banner still reads "Built with the old Node/Next/React builder…",
  and Deploy still queues a deployment that is certain to fail in the worker.
evidence: The Engineer raised this in task-13.md "Reviewers, look hard at". No UI or API change was made.
fix: Product picks the banner text (e.g. "This service cannot deploy until you switch to auto-detect").
  Optionally, the API answers 409 builder_removed (errors.ts already has the message) instead of writing
  a Deployment and outbox row.

[STAFF-5] severity: info
where: control-plane-go/internal/workflows/e2e_fake_test.go:157
problem: The fake LoadJob behind the recorded histories says serviceType nodejs, so every recorded
  history (including predeploy, the newest) replays the legacy path (wait.Discover=false, no PORT).
evidence: Replay does not compare activity inputs, so determinism is still proven. But the next
  history recorded through this fake will again describe a type that can no longer deploy.
fix: Switch the fake to store.TypeApp before the next history is recorded (never re-record the
  existing files).

[STAFF-6] severity: info
where: control-plane-go/cmd/migrate/convert.go:37-42
problem: The convert-services CLI waits 3 min per detect run. The worker allows up to 4m30s
  (DetectRunTimeout) and the UI waits 5m15s.
evidence: A slow but valid detect (a long clone plus prepare, or a retry) is reported as
  "detect_timeout … is a Go worker running?", and the CLI stops for the remaining services. The
  comment states this on purpose (the plan's budget). Step 4 is done on the dev stack, so this
  matters only for prod.
fix: Optional: wait store.DetectRunStale + 15 s, like the UI.

[STAFF-7] severity: info
where: control-plane-go/internal/worker/build/hints.go:75 (hintTexts, Task 7);
       control-plane-go/internal/runtime/netstat.go:65 (ParseProcNetTCP, Task 9)
problem: These helpers are only reachable from tests but live in production files (deadcode without -test).
fix: Move them to _test.go files in a maintenance batch.

[STAFF-8] severity: info
where: cp-ui/src/lib/deployLogs.ts KNOWN_CODE_TAGS
problem: "repo_host_forbidden" is listed as a tag, but the worker never emits it: ruling 4 tags host
  failures as [repo_unreachable] so tenants cannot tell the two apart.
fix: None needed (harmless). Drop it the next time the file is touched, or note why it is there.
```

## Verdict

**NO-GO until STAFF-1 is fixed.** The fix is script-only.

The Go and UI diff itself is **GO WITH NOTES**. Build, vet, lint and tests are clean. The versioning is coherent and every history replays. The timeout chains are pinned by tests. Error codes match from the worker through the API to the UI. Step 5 removes the generators cleanly, the `builder_removed` refusal is correct, no STAFF-6 assertion was lost and the legacy docker path is intact.

But the gate's prod-image proof (`smoke-prod.sh`: in-image detect and Railpack build with baked mise and `noexec` `/tmp`, clone pin, summary-mode failing build) does not exist, and the current script fails at service creation. STAFF-2 and STAFF-3 are cheap to close in the same round. STAFF-4 needs a Product decision.

RESULT: CHANGES REQUESTED (1 high, 3 low, 4 info)
