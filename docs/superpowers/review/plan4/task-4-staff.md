# Plan 4 Task 4: Staff review (`d6aa401` (squashed into `746db18`) fixtures + goldens, `c6e58a5` (squashed into `746db18`) feat(go): build.Detect)

**Verdict: APPROVE.** No critical or high findings. 4 medium findings, none of which blocks Task 4. STAFF-1 is a one-line JSON tag change that should land before Task 5 starts storing `buildInfo`: do it in a short fix round now or as Task 5's first step. STAFF-2, STAFF-3 and STAFF-4 are carry-forwards for Tasks 5, 6 and 11, with plan text below. There are also 10 low findings.

Checked:
- `go build ./...`, `go vet ./internal/worker/build/ ./cmd/worker/` and `golangci-lint run ./internal/worker/build/... ./cmd/worker/...` all pass (0 issues).
- `go test -race -count=1 ./internal/worker/build/` passes: `ok infrapilot/internal/worker/build 1.978s`.
- `RAILPACK_BIN=~/bin/railpack go test -tags integration -race -count=1 ./internal/worker/build/ -run TestDetectReal -v` passes all 13 fixtures (express, nextjs, vite-spa, fastapi, gohttp, dockerfile, monorepo, ignores-port, mise-plugin, no-lockfile, no-start, empty, bad-version) in 0.48 s against real railpack 0.46.2.
- I did not touch the dev stack. The integration test only uses `/tmp/railpack`.

## Fit with the task

Everything Task 4 lists is present:
- `DetectInput` and `DetectResult`, matching the plan's fields and tags. The lists are always `[]` and `versions` is always `{}`. Both are tested through `json.Marshal` on both builders.
- `ErrInvalidRoot` wraps `gitsrc.ErrInvalid`. `*ErrDetectFailed{Hints}` exists.
- Step 0 normalizes and validates before `OpenRoot`. A test uses a missing repo dir to prove the order.
- `os.Root` resolves the root directory.
- The symlink guard runs inside the single `checkRepoTree` walk.
- `railpack.json` is checked with `Lstat` and surfaced.
- `LoadRepoConfig` reads from the root directory, then Merge and Validate run, with STAFF-2's error mapping.
- The builder choice table.
- The prepare argv has no debug flag. The test pins it, and a command value of `-x --verbose` is allowed.
- Exit 1, exit 75 and other exit codes are handled.
- The info and plan files are capped at 4 MiB.
- `hints.go` maps railpack messages to hints, and the rules are golden-tested against the real CLI's output.
- The scrubber with its caps.
- The FakeRunner replays the golden files, and the integration test runs the real CLI.
- `Builder` gains `RailpackBin`, `PrepareTimeout` and `WorkRoot`, and `cmd/worker/main.go` wires them.

There is no extra scope and no placeholder code.

The code is well structured. `detect.go` (221 lines) reads top to bottom in the plan's step order. Error paths return scrubbed, fixed text and never wrap a cause that carries a path. The context passes through to `Run`, and cancel and timeout are told apart (`ctx.Err()` first, then `pctx.Err()`). Every `os.Root` and file is closed. `Builder` is a value receiver with no shared state, so there are no data races (`-race` is clean). Detect is not workflow code, so determinism does not apply.

## Engineer deviations

| Deviation | Ruling |
|---|---|
| `--hide-pretty-plan` | **Accept.** Stdout is never read, and the flag exists in 0.46.2 (the integration test runs it). Task 7 note: with the flag, the `[detect]` build-log lines carry only railpack's stderr, not the plan table. That is the right default, but Task 7 should state it. |
| `RAILPACK_VERBOSE` refused per Detect | **Accept for now, move it to startup.** See STAFF-2. |
| `Builder.WorkRoot` + `DetectInput.RepoURL` for scrubbing | **Accept.** Detect has to scrub `BUILD_WORKDIR` and the URL credentials, and both are plain fields, matching the Task 3 STAFF-2 advice ("Builder keeps taking plain fields"). |
| Unexported `githubToken` | **Accept.** It keeps an unwired secret off the public surface until Task 6. Task 6 must *rename* it to `GitHubToken` (the plan's name) and wire it from `cfg`, not add a second field (STAFF-10). |
| Hand-rolled URL scrubbing instead of `gitsrc.Scrub` | **Accept the reason, not the duplication.** `gitsrc.Scrub` masks the bare user name at any length, so a user `git` or `u` would mangle every hint. `urlSecrets` applies `minSecretLen`, and `userinfoRe` catches any `scheme://user@` form. But the repo now has two URL-secret extractors, and Task 7 plans a third (`RedisSink` "via gitsrc.Scrub"). See STAFF-5. |
| Extra fixtures `bad-version`, `no-lockfile` | **Accept.** They ground the version and lockfile hint rules in real 0.46.2 output instead of invented strings. |
| info and suggestion log levels dropped | **Accept.** The goldens hold 30 info entries and 22 suggestion entries, all chatty ("Using npm package manager", "Add a `.dockerignore`"). Warn and error still pass through, and the rule-mapped messages (the lockfile suggestion) match before the level filter. Update the plan's step 6 wording (below). |
| `railpack.json` checked only on the railpack path | **Accept.** It is irrelevant to a Dockerfile build, and a symlink out of the repo is already refused by the guard. Failing a Dockerfile build over an in-repo `railpack.json` link would be a false positive. |
| `checkRepoTree` inside Detect (double walk in Task 5) | **Accept, Task 5 removes the double walk.** Detect is the one choke point before `prepare`, and Task 11's detect activity clones on its own, so the guard belongs in Detect. See STAFF-7. |
| Symlink guard on Dockerfile builds, two old tests changed | **Accept.** The plan says "for both builders". `TestRepoSizeDoesNotFollowSymlinks` now uses in-repo links (out-of-repo ones are refused before counting, and `TestBuildAndPushRefusesEscapingSymlinks` covers them). The dangling-Dockerfile test now covers both the escape case and an in-repo dangling link, which is still not written through. Coverage is kept. The behaviour change is live for every service type now, though. See STAFF-3. |
| Merge-then-validate pinned on the helper | **Accept.** `Merge` of valid inputs is valid today, so there is no way to drive the branch through `Detect` without a test seam, and a seam would be needless abstraction. The weakness is that deleting the `validateEffective` call in `Detect` keeps every test green (STAFF-8). |
| Over 4 MiB is non-retryable, unknown exit codes are retryable | **Accept.** The same source gives the same oversized output. An unknown exit code (a panic, or exit 2) is bounded by `buildOptions` retries and logged at WARN with the code. Exit -1 (binary missing) cannot happen past `CheckRailpack` at startup. |

## Findings

```
[STAFF-1] severity: medium
where: control-plane-go/internal/worker/build/detect.go:51 (Effective svcconfig.Effective `json:"settings"`)
problem: The public JSON nests as settings.settings / settings.origin, because svcconfig.Effective itself has `settings` and `origin` tags. Task 11's detect GET, Task 5's stored buildInfo and Task 12's DetectCard and origin badges will all read `result.settings.settings.startCommand` and `result.settings.origin.startCommand`. The tag comes from the plan, but it is a shape mistake. Fixing it now is cheap. After Task 5 it means migrating stored buildInfo rows plus the UI.
evidence: merge.go:15-16 `Settings store.ServiceSettings json:"settings"`, `Origin map[string]string json:"origin"`.
fix: Tag the field `json:"effective"`, which gives `effective.settings` and `effective.origin`. Add one assertion to TestDetectIgnoredAndWarningsJSON (`"effective":{"settings":{`). Update the plan's Task 4 interface block and the Task 11/12 wording ("settings origins" → `effective.origin`). Do it before Task 5 writes buildInfo.
```

```
[STAFF-2] severity: medium
where: control-plane-go/internal/worker/build/railpack.go:133-138
problem: The RAILPACK_VERBOSE refusal is an operator misconfiguration, but it surfaces per deployment:
  (a) It is a plain error, so every build retries under buildOptions before it fails.
  (b) Once Task 7 writes the activity error as the last `[error]` line, the text "RAILPACK_VERBOSE is set in the worker environment… prints GITHUB_TOKEN" reaches every tenant's build log.
  (c) The worker starts and looks healthy while every Railpack build fails.
A startup check fails fast where the operator looks, next to CheckRailpack.
evidence: `return errors.New("railpack prepare: RAILPACK_VERBOSE is set in the worker environment; …")`. No NonRetryable wrapper, no startup counterpart in cmd/worker/startup.go.
fix:
  - Task 5, which touches cmd/worker: add a startup refusal in startup.go (`RAILPACK_VERBOSE is set: unset it, Railpack's debug log prints GITHUB_TOKEN`), with a startup_test row.
  - Keep the per-Detect check as defence in depth, but make it non-retryable with a neutral message that does not explain the token ("railpack prepare refused: worker misconfigured"). Use a new sentinel that Task 5 maps to a non-retryable `worker_misconfigured`.
  - Task 6: once baseEnv no longer passes the worker env to children, delete the per-Detect check and its test (RAILPACK_VERBOSE can no longer reach prepare). Keep the startup check.
```

```
[STAFF-3] severity: medium
where: control-plane-go/internal/worker/build/builder.go:149-152, 329-333; control-plane-go/internal/workflows/activities.go:208-211
problem: Since c6e58a5, BuildAndPush returns ErrSymlinkEscape for every service type (legacy nodejs/nextjs/react/docker included). BuildImage's existing gitsrc.ErrInvalid branch maps it to a bare `invalid_build_source` with no cause, so the plan's "invalid_build_source: symlink points outside the repository" never reaches the user. That is a live regression in clarity for existing services on go-migration until Task 5. The user also cannot find the link: the message names no path, and a big repo may hold many links.
evidence: activities.go:208 `if errors.Is(err, gitsrc.ErrInvalid) { return …NewNonRetryableApplicationError("invalid_build_source", "InvalidSource", nil) }`.
fix:
  - Task 5: map ErrSymlinkEscape *before* the gitsrc.ErrInvalid branch, with message `invalid_build_source: symlink points outside the repository` and a test.
  - Ask Security/CTO whether the message may name the link's own repo-relative path (never its target). The path is in the tenant's own repo, scrubbed, one line and capped. "symlink `config/secrets.json` points outside the repository" makes the error actionable.
  - Task 13's dry-run table should list symlink-escape failures as a distinct problem, so converted services aren't silently blocked.
```

```
[STAFF-4] severity: medium
where: plan Task 11 (DetectWorkflow / FinishDetect); detect.go error surface
problem: Task 11 only says "FinishDetect stores the DetectResult, or {hints} with status failed". Detect returns six error classes, and Task 11 has to map each one to a DetectRun code the UI can explain:
  - ErrInvalidRoot
  - ErrSymlinkEscape and other gitsrc.ErrInvalid
  - *RepoTooLargeError (from checkRepoTree inside Detect)
  - *ErrDetectFailed
  - retryable errors (exit 75, timeout, unknown exit, OS errors)
  - context cancellation
Timing is also inconsistent:
  - The DetectWorkflow run timeout is 3 min.
  - The clone alone may take a 5-min git step (defaultGitStepTimeout).
  - RAILPACK_PREPARE_TIMEOUT_SECONDS goes up to 600 s.
  - A cold mise download on first use is slow.
A legal config therefore always times out as `detect_timeout` with no hint.
evidence: plan line 461 "run timeout 3 min"; config max prepare 600 s; plan Global Constraints "git steps 5 min each".
fix (plan text, Task 11):
  - A table, Detect error → DetectRun `{status: failed, code, hints}`:
    - ErrInvalidRoot → `invalid_root_directory`
    - ErrSymlinkEscape → `invalid_build_source` (same message as STAFF-3)
    - other gitsrc.ErrInvalid → `invalid_build_source`
    - RepoTooLarge → `repo_too_large` with its message
    - ErrDetectFailed → `detect_failed` + Hints
    - a retryable error, once the activity's retries are exhausted → `detect_unavailable` (no cause)
    Test every row in the Temporal test env.
  - The detect activity's StartToClose is at least the clone bound plus PrepareTimeout. Derive the workflow run timeout from it (or cap the detect clone at e.g. 60 s with a shallow clone) and keep the UI's 3-min poll and the API's 5-min detect_timeout above it. Alternatively, have config refuse RAILPACK_PREPARE_TIMEOUT_SECONDS above what the detect budget allows.
```

```
[STAFF-5] severity: low
where: control-plane-go/internal/worker/build/railpack.go:290-439 (scrubber, urlSecrets) vs internal/gitsrc/gitsrc.go:130 (Scrub) vs plan Task 7 RedisSink
problem: Three scrubbers with different policies and masks:
  - Detect uses "[redacted]" with an 8-byte minimum and path labels.
  - gitsrc.Scrub uses "****", masks the user name at any length, and handles the raw userinfo form.
  - Task 7's RedisSink plans "****", an 8+ byte minimum, and gitsrc.Scrub.
The same secret would look different on the detect card and in the build log, and a fix to one would not reach the others. Task 4 step 7 says "the scrub list is built here so Task 6 only adds the value", which implies one list.
fix: When Task 6 or Task 7 next touches it:
  - Move `scrubber` to `internal/worker/build/scrub.go` and export a constructor taking (secrets, paths, repoURL).
  - Have NewRedisSink take that scrubber instead of `scrub []string` + gitsrc.Scrub.
  - Pick one mask.
  - Move the URL-secret extraction into gitsrc (`gitsrc.URLSecrets(raw) []string`), used by both gitsrc.Scrub and the build scrubber, each keeping its own length policy.
Update Task 7's interface text. This also brings railpack.go (439 lines) down to prepare + parse.
```

```
[STAFF-6] severity: low
where: plan Global Constraints / Task 5; config RAILPACK_PREPARE_TIMEOUT_SECONDS (max 600)
problem: Worst case inside BuildImage's 30-min StartToClose: git steps (5 min each) + prepare (up to 10 min) + BUILD_TIMEOUT (up to 25 min) + push (10 min). Prepare's max alone plus BUILD_TIMEOUT's max is 35 min. Hitting StartToClose re-runs the whole activity (clone and build again) instead of failing with a clear BuildTimeout.
fix: In Task 5, either have config refuse PrepareTimeout + BuildTimeout > 27 min (named in the error), or document the sum in the runbook and the env-var list. Add a config_test row.
```

```
[STAFF-7] severity: low
where: control-plane-go/internal/worker/build/detect.go:127; builder.go:329-333
problem: Once Task 5 calls Detect from BuildAndPush, the repo is walked twice (BuildAndPush's checkRepoTree, then Detect's). That is metadata only, but up to 500 MiB of entries.
fix (Task 5 plan text): BuildAndPush calls checkRepoTree only on the legacy GenerateDockerfile branch. The Detect branch relies on Detect's walk. Add a test that the symlink guard still fires on both branches (it should already be covered by TestDetectSymlinkGuard plus the existing BuildAndPush test).
```

```
[STAFF-8] severity: low
where: control-plane-go/internal/worker/build/detect_test.go:378 (TestValidateEffective); detect.go:142
problem: The test pins validateEffective's mapping, not that Detect calls it. Removing detect.go:142 keeps every test green.
fix: Accept as is, but add a comment at detect.go:142 that it is pinned only by review ("Task 2 Security note; do not remove"). Have Security re-check the call at the Part 1 gate.
```

```
[STAFF-9] severity: low
where: control-plane-go/internal/worker/build/detect_integration_test.go:87, 145
problem:
  (a) The mise-plugin check compares before and after counts, so if any earlier run (a manual prepare, an older railpack) ever fetched a `plugin-probe` plugin into /tmp/railpack/mise, before == after and the test passes while the plugin is present.
  (b) Nothing ties the committed goldens to the real CLI. TestDetectReal checks fixtures against hand-written expectations, not against testdata/railpack-*.json, so after a Railpack bump the unit tests keep replaying stale goldens.
fix:
  (a) Assert `len(after) == 0`. Or point Railpack at a fresh mise dir per run if 0.46.2 allows it, and otherwise skip with a message when `before` is not empty.
  (b) In the integration test, also parse the golden info/plan for each fixture and compare providers and start command with the real run (or add a `-update` flag that rewrites them). Note the regeneration command in the Task 3 bump procedure.
```

```
[STAFF-10] severity: low
where: control-plane-go/internal/worker/build/builder.go (githubToken); plan Task 6
problem: Task 6's plan text says "Builder gains GitHubToken string". Read literally, it would add a second field next to the unexported githubToken, and the scrub list (which reads githubToken) would silently miss the wired value.
fix (Task 6 plan text): "rename Builder.githubToken to GitHubToken, set it from cfg.RailpackGitHubToken in cmd/worker/main.go; the scrubber already reads it". Keep TestDetectScrubsPrepareOutput setting it.
```

```
[STAFF-11] severity: low
where: control-plane-go/internal/worker/build/detect.go:51 vs railpack.go:193-195
problem: StartCmd/BuildCmd are scrubbed, but Effective.Settings (dashboard and repo commands) is returned raw. If a user pasted a variable's value into their start command, the detect card shows `[redacted]` in one place and the value in another. Neither is a cross-tenant leak (both are the owner's data), but step 7 says "everything that reaches DetectResult" is scrubbed.
fix: Either scrub Effective's three command fields with sc.command, or state in the DetectResult doc comment that `effective` is the owner's own input and is intentionally not scrubbed (Task 2 STAFF-7: commands are not secrets). The second option is enough. Then update step 7's wording.
```

```
[STAFF-12] severity: low
where: control-plane-go/internal/worker/build/railpack.go:240-248 (stderrOf)
problem: It recovers stderr by parsing ExecRunner's error string format ("<name> <sub>: exit status N: <stderr>"). If the runtime changes that format, the exit-1-without-info hint silently becomes the whole wrapped error. The fake in detect_test.go copies the format, so the tests wouldn't notice.
fix: Task 7 adds RunStream and reworks stderr handling. Have it expose the stderr tail structurally (for example a `runtime.ExitError{Code int; Stderr string}` that errors.As finds) and drop stderrOf. Until then, add one test that runs a real ExecRunner on `sh -c 'echo boom >&2; exit 1'` and checks stderrOf returns "boom". That test lives in build, which is allowed to use ExecRunner in tests.
```

```
[STAFF-13] severity: low
where: control-plane-go/internal/worker/build/detect.go:138, 172, 179; railpack.go:159, 210
problem: Detect's log lines carry no deploymentId or serviceId (b.Log is the worker's global logger). With concurrent builds, "detect: railpack prepare failed exitCode=75" cannot be tied to a deployment. The brief asks for identifiers.
fix (Task 5 / Task 11): call Detect on a Builder copy whose Log is `b.Log.With("deploymentId", id, "serviceId", sid)` (or `"detectRunId"`). No API change to DetectInput is needed.
```

```
[STAFF-14] severity: low
where: control-plane-go/internal/worker/build/detect.go:161-168
problem: An in-repo symlinked Dockerfile (`Dockerfile -> docker/Dockerfile.prod`, which passes the guard) makes `auto` silently pick Railpack. With `builder=dockerfile` the user gets "Dockerfile was not found" although the file is there. Refusing links follows the plan's Lstat rule and is fine, but the message misleads.
fix: When Lstat succeeds but the file is not regular, say "builder is dockerfile but <path> is not a regular file (symlinks are not followed)". For `auto`, add the same text as a hint when a non-regular Dockerfile was skipped. Add one test row each.
```

Nits (no action required): `ErrDetectFailed` is a struct type with an `Err` prefix, while the package's own convention is `RepoTooLargeError`. The name comes from the plan and Task 5/11 will reference it, so leave it. `res.Providers = sc.hints(info.DetectedProviders)` reuses the hint caps (20, 300 runes, dedupe) for providers. It is harmless, but a one-word comment would help.

## Plan text changes for later tasks

- **Task 4 (as built), step 1:** "`railpack.json` is checked on the Railpack path only (irrelevant to a Dockerfile build)". **Step 6:** "unknown *warn/error* messages pass through; info and suggestion entries are dropped". **Interface:** `Effective … json:"effective"` (STAFF-1). Also record `DetectInput.RepoURL`, `Builder.WorkRoot` and `--hide-pretty-plan`.
- **Task 5:**
  - Map `ErrSymlinkEscape` before `gitsrc.ErrInvalid` (STAFF-3).
  - Message for `ErrDetectFailed`: build it from `df.Hints` (joined with "\n"), type `DetectFailed`, not `df.Error()` with its "detect failed: " prefix.
  - Add the startup RAILPACK_VERBOSE refusal plus the non-retryable per-Detect sentinel (STAFF-2).
  - Call `checkRepoTree` only on the legacy branch (STAFF-7).
  - The timeout sum check (STAFF-6).
  - Use a logger with IDs (STAFF-13).
- **Task 6:** Rename `githubToken` → `GitHubToken` (STAFF-10). Delete the per-Detect RAILPACK_VERBOSE check once `baseEnv` lands (STAFF-2).
- **Task 7:** Reuse the Detect scrubber, use one mask, and use `gitsrc.URLSecrets` (STAFF-5). Use structured stderr (STAFF-12). Note that `[detect]` lines are railpack's stderr only (`--hide-pretty-plan`). Hints go out as `[hint]` lines from `df.Hints` / `res.Hints`.
- **Task 11:** The Detect error → DetectRun code table and the detect timing budget (STAFF-4). Read origins from `effective.origin` (STAFF-1).
- **Task 12:** The DetectCard and Settings badges read `effective.settings` / `effective.origin`.
- **Task 13:** The dry run lists symlink-escape failures as their own problem (STAFF-3).

RESULT: APPROVE (0 critical, 0 high, 4 medium carried forward with named owners; STAFF-1 should land before Task 5 stores buildInfo; 10 low)
