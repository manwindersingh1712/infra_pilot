# Plan 4 Task 5: Staff review (`c058e80` (squashed into `07e267b`) Task 4 round-2 fixes, `0f507bf` (squashed into `07e267b`) feat(go): build any language with Railpack)

**Verdict: APPROVE.** There are no critical or high findings and one medium finding. STAFF-1 is a Product-visible behaviour change for existing `docker` services. It follows the plan ("`docker` behaves like `app` with `builder=dockerfile`"), but it needs Product sign-off and a release note; no code change is required. The workflow versioning is sound: the `GetVersion` placement is right, both histories replay, and the old branch tolerates a retried build on the new worker. There are 8 low findings, and most become plan text for later tasks.

Checked:
- `go build ./...` passes. `go vet` on `./internal/workflows/ ./internal/worker/build/ ./internal/config/ ./cmd/worker/` passes. `golangci-lint run` on the same packages reports 0 issues.
- `go test -race -count=1 ./internal/workflows/ ./internal/worker/build/` passes:
  - `ok infrapilot/internal/workflows 6.680s`
  - `ok infrapilot/internal/worker/build 2.431s`
- CI's determinism step passes: `go run go.temporal.io/sdk/contrib/tools/workflowcheck@v0.6.0 ./internal/workflows/...` exits 0 with no output.
- I inspected both histories:
  - `testdata/deploy_history.json` has no marker, and BuildImage's result is a JSON string.
  - `testdata/deploy_history_build_info.json` has one `MARKER_RECORDED` plus the `UPSERT_WORKFLOW_SEARCH_ATTRIBUTES` that `GetVersion` emits. BuildImage's result is a `BuildOutput` object, and MarkBuilt's input carries `Builder` and `Info`.
  - Both were recorded from a real server, and the replay decodes each one's BuildImage payload through the matching branch.
- I did not touch the dev stack, and I did not run Step 5 (the real e2e run and the `fastapi` deploy). Neither commit message says whether it was done, so the Verifier should confirm it.

## Fit with the task

Everything Task 5 lists is present:
- Interfaces:
  - `Builder.RailpackFrontend`, wired in `cmd/worker/main.go` from `cfg.RailpackFrontend()`.
  - `Spec.{Settings, ServiceID, BuildEnv}`.
  - `BuildAndPush` returns `(BuildResult, error)`.
  - `BuildOutput{Image, Builder, Info, Providers, Settings}` and `MarkBuiltInput{DeploymentID, Image, Builder, Info}`.
- The argv for both paths matches the plan:
  - All paths are absolute, the context is the root dir, `cache-key=<serviceId>` is set and the frontend comes from config.
  - Pinned by `TestBuildAndPushRailpackArgv` and `TestBuildAndPushDockerfileArgv` (including the docker type).
- Error mapping:
  - `ErrSymlinkEscape` and `ErrInvalidRoot` are matched before `gitsrc.ErrInvalid`.
  - `ErrDetectFailed` maps to its hints joined with `\n`, and `ErrWorkerMisconfigured` maps to `worker_misconfigured`.
  - All of them are non-retryable with no cause (`TestBuildImageDetectErrors`, 7 rows).
- `GetVersion("build-info", DefaultVersion, 1)` sits in the build block, through the `buildStep` helper. In the new branch, `job.Image`, `job.Providers` and `job.Settings` come from the activity result. The old branch keeps the loaded values.
- `LoadJob` normalizes settings (`TestLoadJobNormalizesSettings`). A `railway.json` `healthcheckPath` reaches `RunContainer`:
  - in the Temporal test env (`TestDeployCarriesBuildOutputToTheDeployPhase`);
  - through the real builder (`TestBuildImageWithRealBuilderCarriesRepoFileSettings`).
- The build info is capped at 64 KiB and the cap is tested, including each drop step. It holds no `BuildEnv` sentinel and no work-dir path (`TestBuildAndPushBuildInfoIsScrubbed`). The activity result payload holds no variable value either.
- `BUILD_TIMEOUT` and `MAX_REPO_BYTES` apply on both paths:
  - `TestBuildAndPushRailpackBuildTimesOut`.
  - The `guardTypes` loop over `nodejs`, `docker` and `app` in `repo_size_test.go`, for both size and symlink escape (STAFF-7 carry-forward).
- Legacy `react` still writes the generated Dockerfile with today's argv, and Detect never runs for it.
- Task 4 carry-forwards:
  - R2-1: earlier hints are kept on Railpack failure, with a test of 2 rows.
  - SEC-R2-1: a dangling link with a `..` element is refused. There are 2 refuse rows, plus 2 allow rows (`sub/missing-but-inside`, `..foo/missing`).
  - STAFF-11 doc comment, STAFF-6 config rule, and STAFF-13 IDs on the Detect input.

Engineer deviations, all justified:
- **`Spec.DeploymentID`**: the STAFF-13 carry-forward requires it on `DetectInput`, so the plan's interface list was incomplete.
- **Env decrypted only for Detect types**: the legacy generator never reads it, so the plaintext stays out of builds that cannot use it. Task 6 must state the legacy rule (plan text below).
- **A third `buildInfo` fallback (`{builder, providers, hints}`)**: it is defensive and tested. Its shape matters to Task 11 (STAFF-8).
- **The `invalid_root_directory: <reason>` message**: the reasons are fixed strings from `detect.go:138` and `svcconfig.invalid(...)` (`must be a relative path inside the repository`, `must not contain ..`, …). They contain no path or value, and there is still no cause.

There is no extra scope and no placeholder code.

## Workflow versioning analysis

1. **Pre-upgrade history replayed on the new code.** No marker exists, so `GetVersion` returns `DefaultVersion` and the old branch issues the same commands (BuildImage, then MarkBuilt). `legacyBuildResult.UnmarshalJSON` decodes the recorded string. `deploy_history.json` replays clean. Sound.
2. **A run in flight across the upgrade, with BuildImage already scheduled by the old code.** Replay takes the old branch. The activity's retry runs on the new worker and returns a `BuildOutput` object. `UnmarshalJSON` tries a string first, then an object, and reads only `Image`. Decoding is a pure function of the payload, so it is deterministic.
   - The run marks the deployment with builder NULL and buildInfo NULL, even if the new worker ran Detect. That is acceptable for a transient case.
   - Providers and settings stay as loaded: `[]` and dashboard-only. That matters to Task 8's `NODE_ENV` only for runs that straddle the upgrade, which is acceptable.
   - `TestDeployDefaultVersionKeepsTheOldBuildPath` (via `OnGetVersion`) and `TestLegacyBuildResultDecodes` cover this case.
3. **A run in flight across the upgrade that has not reached the build.** The new worker executes `GetVersion` non-replaying, records version 1 and takes the new branch. Its job was loaded by the old `LoadJob` (not normalized), but the new branch overwrites `Settings` from BuildImage, which normalizes. Sound.
4. **The reverse mix: new code schedules BuildImage and an old worker runs it.** This is the only unsound case. The new branch decodes into `BuildOutput`, the old activity returns a string, so `Get` fails and the deployment fails. See STAFF-2.
5. **No build** (managed, image, already built): no marker is recorded. That is fine, because `GetVersion` in a branch that is not taken is allowed.

## Findings

```
[STAFF-1] severity: medium
where: control-plane-go/internal/worker/build/builder.go:466-477 (detectInput), builder.go:47-54 (UsesDetect)
problem: Existing `docker` services now build through Detect. Behaviour a user can see changes in five ways:
  (a) A repo without a Dockerfile now fails at once, non-retryable, with detect_failed
      "builder is dockerfile but Dockerfile was not found". Before, buildx failed and was retried 6 times.
      This is an improvement.
  (b) A repo whose railway.json or railway.toml sets build.builder RAILPACK or NIXPACKS now builds with
      Railpack instead of the user's Dockerfile, because the repo file wins
      (TestBuildAndPushRepoConfigBuilderWinsForDocker).
  (c) A repo whose config file fails our parser or validation (e.g. an unknown builder) now fails
      detect_failed where it used to build.
  (d) rootDirectory and dockerfilePath settings are now honoured.
  (e) Repo-file deploy settings (healthcheckPath, startCommand, restartPolicy, preDeployCommand) now flow
      into job.Settings. Tasks 8 and 10 will act on them, so a repo that also deploys on Railway gets
      Railway's healthcheck once Task 10 lands.
evidence: The plan says "docker behaves like app with builder=dockerfile", but it does not say that the repo
  file overrides the docker type, and neither (b), (c) nor (e) appears in the Product notes.
fix: Product signs off on (b), (c) and (e), or rules that the docker type pins builder=dockerfile over the repo
  file. Pinning it would be a one-line change in detectInput, plus flipping the test. Add a release-note or
  runbook line. Task 13's dry run should list docker services whose repo config selects Railpack or fails to
  parse (plan text below).
```

```
[STAFF-2] severity: low
where: control-plane-go/internal/workflows/deploy.go:298-301 (new branch decode)
problem: The new branch decodes BuildImage's result strictly into BuildOutput. If a pre-Task 5 worker process
  is still polling `deployments` when a new-version run schedules BuildImage, the old activity returns a bare
  string. The decode fails and the deployment fails. A failed decode is a workflow error, not a retry.
evidence: The old branch tolerates both shapes, but the new branch does not. In prod there is one worker
  container, and compose stops the old one before starting the new one, so this needs two workers at once:
  a dev running `go run ./cmd/worker` next to the compose worker, or a future scaled deployment.
fix: Either add one line to the upgrade runbook ("stop every old worker before starting the new one across
  Plan 4 Task 5"), or decode the new branch through a tolerant type as well (a string fills Image only,
  Providers [], loaded Settings). The runbook line is enough.
```

```
[STAFF-3] severity: low
where: control-plane-go/internal/config/config.go:93-97, 280-283
problem: The comment says the 27 min cap on prepare + build "must leave room for the git steps under its
  30 minute StartToClose". It does not. The git steps (clone, fetch, switch, rev-parse) each have a 5 min
  timeout (defaultGitStepTimeout), and push has its own 10 min (pushTimeout), all inside the same activity.
  So the worst case is well over 30 min, and STAFF-6's stated goal, "the StartToClose is never the one that
  fires", is not met.
evidence: builder.go:103-104. This predates Task 5 for build + push (25 + 10 > 30). The rule is still useful:
  it stops the configurable parts alone from eating the budget.
fix: Reword the comment and the Task 4/5 plan text to say the rule bounds the configurable steps only. A
  StartToClose expiry is a retryable timeout under the 45 min ScheduleToClose. Add a backlog item: derive
  buildOptions' StartToClose from the step budgets, or give the git steps a shared budget.
```

```
[STAFF-4] severity: low
where: control-plane-go/cmd/worker/main.go:174
problem: No test covers the wiring `RailpackFrontend: cfg.RailpackFrontend()`. If a later refactor drops the
  field, the problem shows up only at the first Railpack build. That build fails non-retryable with
  worker_misconfigured, which the tenant can see. Startup does not log the frontend either.
evidence: cfg.RailpackFrontend() can never be empty (constant + version), so only a wiring mistake can
  trigger it. TestBuildAndPushRailpackNeedsTheFrontend covers the builder side.
fix: Log `railpackFrontend` in the worker's startup line next to railpackBin. Optionally, move the Builder
  construction into a small function in startup.go with a test asserting that the frontend, bin and timeouts
  come from config.
```

```
[STAFF-5] severity: low
where: control-plane-go/internal/workflows/activities.go:274-280 (buildError, ErrInvalidRoot)
problem: The invalid-root reason is recovered by string-prefix parsing of err.Error()
  (`CutPrefix(err.Error(), ErrInvalidRoot.Error()+": ")`). This is the same fragility that Task 4 STAFF-12
  flagged for stderrOf. If the wrapping changes (another %w layer, different punctuation), the message
  silently loses its reason.
evidence: The bare and wrapped shapes are tested, so the current wrapping is pinned.
fix: (Optional, with Task 7's STAFF-12 work) make the invalid-root error a typed error,
  `*InvalidRootError{Reason string}` with `Is(ErrInvalidRoot)`, and read Reason through errors.As.
```

```
[STAFF-6] severity: low
where: control-plane-go/internal/worker/build/builder_test.go (gitSpec, TestBuildAndPushScrubsEveryReturnedError, TestBuildAndPushStopsOnBuildFailure, TestBuildAndPushHidesRepoCredentials, …)
problem: Switching these tests from `docker` to `nodejs` does not weaken them today. They are about git, refs
  and scrubbing, which both branches share. The Detect branch reaches the same b.fail and buildTimeout code
  and has its own argv, timeout, guard and scrub tests. But these tests are the only coverage of
  buildx-create, buildx-build and push failure scrubbing, and they now run only on the legacy branch.
  Task 13 deletes that branch.
fix: Plan text for Task 13 (below): move these tests to `app` (a Dockerfile in the fake clone, withClone)
  instead of deleting them with the legacy types.
```

```
[STAFF-7] severity: low
where: control-plane-go/internal/workflows/activities.go:252-262; deploy.go buildStep
problem: Temporal history size. Info (≤ 64 KiB) is in history twice per build, as BuildImage's result and as
  MarkBuilt's input. Settings (3 × 4 KiB commands max) sits in BuildOutput and again in every activity input
  that carries the Job. Info's own `effective` and the start, build and install commands repeat the
  commands once more. The worst case is about 150-200 KiB per deploy. That is well under Temporal's 2 MiB
  blob limit (512 KiB warning) and its 50 MiB history limit (10 MiB warning), so no action is needed now.
fix: None now. If Task 10 adds Job-carrying activities or larger fields, re-check the sum. If commands are
  ever stripped from history (Task 10 Security), strip them from all of: BuildOutput.Settings, Info.effective,
  Info.startCommand/buildCommand/installCommand, and MarkBuiltInput.Info.
```

```
[STAFF-8] severity: low
where: control-plane-go/internal/worker/build/buildinfo.go:42-49
problem: The last-resort buildInfo is `{builder, providers, hints}`. It has no versions, effective, ignored,
  warnings or configFile. That breaks DetectResult's documented promise that every list is [] and never
  absent, and the API and UI will read this column.
fix: Plan text for Tasks 11 and 12 (below): treat every buildInfo key except builder and providers as
  optional. Alternatively, have the last resort keep the zero-valued lists and maps
  (`versions:{}`, `ignored:[]`, …) so the shape stays stable. Either is fine; pick one before Task 11.
```

Nits (no action required):
- `BuildInfo()` runs after the push. A (practically unreachable) failure there fails the deployment after the image is pushed. Computing it right after Detect would fail before the expensive build.
- BuildAndPush's own log lines ("cloning", "building image", "pushing image") still carry no deploymentId or serviceId. Detect's lines now do. Task 7's sink work is the natural place to fix this.
- `hasDotDot` also splits on `\`. On Linux that is a filename character, so `a\..\b` is refused even though it has no `..` element. This is conservative, and fine.

## Plan text changes for later tasks

- **Task 5 (as built):**
  - Record `Spec.DeploymentID`, and that env is decrypted only when `build.UsesDetect(type)`.
  - Record the `buildStep` helper and `legacyBuildResult` (the old branch accepts a string or a `BuildOutput`).
  - Record the `recordedHistory` / `replayedHistories` pattern in `replay_test.go`.
  - Record the three buildInfo forms, and that `invalid_root_directory: <fixed reason>` carries no cause.
  - Record that for `docker`, the repo config file's builder wins (pending STAFF-1).
  - Correct the STAFF-6 wording: the 27 min rule bounds prepare + build only (STAFF-3).
- **Task 6:**
  - `BuildImage` already loads the decrypted env (`decryptedEnv`) for Detect types and passes it as `Spec.BuildEnv`. Task 6 adds the secrets on top of that, with no second load.
  - State the legacy rule: `nodejs`/`nextjs`/`react` builds get no build secrets until Task 13 converts them, because the generated Dockerfile never mounts them.
- **Task 7:** BuildAndPush's own log lines gain the IDs (nit). Optionally make the invalid-root error typed alongside STAFF-12's structured stderr (STAFF-5).
- **Tasks 8, 9 and 10:**
  - Any change to DeployWorkflow's command sequence needs its own `workflow.GetVersion` change ID. Task 10's pre-deploy activity certainly does, and so do Tasks 8 and 9 if they add activities.
  - Each such change also needs a new history file: point `recordedHistory` at `testdata/deploy_history_<change>.json`, add it to `replayedHistories`, and record with `scripts/e2e-temporal.sh --record`. Never re-record an existing file.
  - Task 8: runs that straddle the Task 5 upgrade keep `Providers: []` (no `NODE_ENV`). This is accepted.
- **Task 10:** If the Security re-check strips commands from history, the list in STAFF-7 is the full set of places.
- **Tasks 11 and 12:** `Deployment.buildInfo` is NULL for legacy and pre-Task 5 builds. Otherwise it is either the `DetectResult` JSON or the trimmed `{builder, providers, hints}`. Only `builder` and `providers` are guaranteed (STAFF-8).
- **Task 13:**
  - Move the legacy-branch builder tests to `app` instead of deleting them (STAFF-6), and drop the legacy case from `UsesDetect`.
  - Never remove the `"build-info"` `GetVersion`, `legacyBuildResult` or `testdata/deploy_history.json` while the replay test still covers Plan 1-era runs.
  - The dry run lists `docker` services whose repo config selects Railpack or fails to parse (STAFF-1).
- **Runbook (upgrade):** stop every old worker before starting the new one across this change (STAFF-2).

RESULT: APPROVE (0 critical, 0 high, 1 medium needing Product sign-off, 7 low)
