# Plan 4 Task 4, round 2: Staff + Verifier (fix commits `c6e58a5..a2abb68` (squashed into 746db18))

Fix commits: `b2da882` (squashed into `746db18`) (SEC-1/VER-1), `f0c8ac1` (squashed into `746db18`) (STAFF-1), `315ce26` (squashed into `746db18`) (STAFF-2), `817fda8` (squashed into `746db18`) (STAFF-5, SEC-3), `8df4cb8` (squashed into `746db18`) (SEC-4), `6a8cb2b` (squashed into `746db18`) (VER-2), `3ce751f` (squashed into `746db18`) (STAFF-8, 13, 14), `a2abb68` (squashed into `746db18`) (STAFF-9). Also reviewed: the uncommitted plan and `decisions.md` carry-forwards.

```
RESULT: PASS / APPROVE (0 critical, 0 high, 0 medium; 1 new low (R2-1) and 3 doc nits, none blocking)
```

## Suite (re-run independently from `control-plane-go/`, in the background, with logs)

| Command | Result |
|---|---|
| `go test -race -count=1 ./internal/worker/build/` | `ok infrapilot/internal/worker/build 2.322s` |
| `go test -race -count=1 ./cmd/worker/` | `ok infrapilot/cmd/worker 1.667s` |
| `RAILPACK_BIN=$HOME/bin/railpack go test -tags integration -race -count=1 -v ./internal/worker/build/ -run TestDetectReal` | `TestDetectReal` PASS (all 13 fixtures), `TestDetectRealRefusesSymlinkEscape` PASS (`shallow_link`, `self_link`), `ok 3.601s` |
| `go vet ./...` | EXIT 0 |
| `golangci-lint run ./...` | `0 issues.` |
| `golangci-lint run --build-tags integration ./...` | `0 issues.` |
| `gosec -quiet -exclude=G204 ./...` | EXIT 0, no output |

## Bypass probe (Verifier round 1), re-run through `Detect` with the real CLI

This was a scratch `-overlay` test in the session scratchpad. Nothing was added to the repo. It used real `ExecRunner` and railpack 0.46.2, with outside files `<base>/outside-procfile` and `<base>/outside-pkg.json` next to the repo.

| Layout | Result |
|---|---|
| `a/b/c/s -> ../../..`, `Procfile -> a/b/c/s/../outside-procfile` (round-1 probe) | `invalid build source: symlink points outside the repository`, `errors.Is(ErrSymlinkEscape)` and `errors.Is(gitsrc.ErrInvalid)` both true, no `railpack-info.json` written (prepare never ran) |
| same shallow link, `package.json -> a/b/c/s/../outside-pkg.json` | ErrSymlinkEscape, prepare not run |
| `d -> a/b/c` + `a/b/c/s -> ../../..` + `Procfile -> d/s/../outside-procfile` | ErrSymlinkEscape |
| `up -> a/b/c/s/..` (directory reached through the shallow link) | ErrSymlinkEscape |

In round 1 the same layout returned `start="node OUTSIDE-PROCFILE-SECRET"`.

**Mutation checks** (overlay):
- Replace `root.Stat` in `checkRepoTree` with `if false`: `TestDetectSymlinkGuard` and `TestBuildAndPushRefusesEscapingSymlinks` fail.
- Disable the `validateEffective` call in `Detect`: `TestDetectValidatesTheMergedSettings` fails.

Both guards are now pinned by tests.

## Findings from round 1

| ID | Status | Evidence / judgement |
|---|---|---|
| VER-1 (high) / SEC-1 | **Closed, sound** | `checkRepoTree` keeps the lexical check and adds `root.Stat(p)`, so any error other than `fs.ErrNotExist` returns `ErrSymlinkEscape`. `os.Root` resolves each link component in user space and refuses "path escapes from parent". The same choke point covers ELOOP. A dangling link inside the repo stays allowed, which is correct because nothing writes to the clone between the walk and prepare/buildx. Six layouts were added to `TestDetectSymlinkGuard` (self link, shallow link, 20-deep self link to `/etc`, through a dir link, dangling-outside, loop) on both builders, two to `TestBuildAndPushRefusesEscapingSymlinks`, three positive in-repo cases to `TestDetectInRepoSymlinksAreFine` (`self -> .`, `self/self/README.md`, `sub/../README.md`), and a real-CLI test. One behaviour change: an in-repo loop (`l1 <-> l2`) is now refused. That is acceptable, since git repos with loops are pathological and Railpack would fail on them anyway. |
| VER-2 | **Closed** | `TestDetectRepoConfigOSError`: `railway.json` mode 000 gives a plain error (not ErrDetectFailed, not ErrInvalid) with the exact text `detect: cannot read the repo config file`. Prepare does not run. The worker log has `permission denied` and no repo path. The test is skipped as root. |
| STAFF-1 | **Closed** | `Effective … json:"effective"`. The JSON test asserts `"effective":{"settings":{` and `"origin":{`. The plan's as-built note and the Task 11/12 carry-forwards read `effective.*`. |
| STAFF-2 | **Closed for Task 4** | `checkRailpackVerbose(os.LookupEnv)` in `cmd/worker` runs before `CheckRailpack` and refuses any value, empty included (`TestCheckRailpackVerbose`). Per Detect, the check returns the exported sentinel `ErrWorkerMisconfigured` with the neutral text `railpack prepare refused: worker misconfigured`, which says nothing about the token. The sentinel is sound: `errors.Is`-able, exported for Task 5's `worker_misconfigured` non-retryable mapping (carried in Task 5), and the constant `RailpackVerboseEnv` is shared by both checks. Inside `build` it is still a plain error until Task 5 maps it, as the plan intends. Task 6 deletes the per-Detect check (carried). |
| STAFF-5 (+SEC-3) | **Closed as far as Task 4 goes** | The scrubber now lives in `scrub.go` with `newScrubber(secrets []string, paths []scrubPath)`, which takes no `Builder`/`DetectInput`, so Task 7 can reuse it. `detectScrubber` in railpack.go builds Detect's list. `secretForms` adds Go-quoted, JSON-escaped (with and without HTML escape) and per-line forms, each with the ≥ 8-byte floor, and dedupes them. Replacement goes longest first, so overlapping secrets and paths resolve correctly. Scrubbing runs before `oneLine`/truncation, so a secret is never cut in half before it is matched. `hints` dedupes with a map and stops at the cap. railpack.go drops by ~120 lines. One mask and `gitsrc.URLSecrets` are deferred to Task 7 (carried). |
| SEC-4 | Closed (Security's call) | `hintsFor` dedupes with a map, stops at `maxHints`, and the no-start hint takes the last slot when full. `scrubber.hints` re-caps after scrubbing. |
| STAFF-7 | **Carried (Task 5)** | This is Task 5 work by design. The plan text is present. |
| STAFF-8 | **Closed (better than asked)** | `var mergeSettings = svcconfig.Merge` is a package-level seam. `TestDetectValidatesTheMergedSettings` swaps it with `t.Cleanup` restore and proves Detect refuses an invalid merge result before prepare. **Judgement:** acceptable. No test in the package uses `t.Parallel`, so the global swap is race-free (and `-race` is clean). It is one line with a comment saying why. A Builder field would leak a test hook into the public type. If anyone ever adds `t.Parallel` to this package, this test must stay serial: a one-line comment on the test would make that explicit (nit). |
| STAFF-9 | **Closed** | (a) The mise check is absolute (`len(found) != 0`). (b) Each successful fixture's committed golden info/plan is parsed and compared with the real run (providers and start command), and the failure message names the regeneration step. **Judgement:** sound for its purpose. Limits: it covers the 9 successful fixtures. The 3 failing fixtures (`no-start`, `empty`, `bad-version`) are tied only indirectly, because the real run must produce the same hint strings the unit tests derive from those goldens. Versions are not compared, which is deliberate since they drift with the mise index. Good enough. |
| STAFF-11 | **Resolved as documentation** | The plan's as-built note states that `effective` holds the owner's own commands unscrubbed (Task 2 STAFF-7). Nit: the `DetectResult.Effective` doc comment in detect.go does not say this yet. Owner's input. |
| STAFF-12 | **Carried (Task 7)** | Structured `runtime.ExitError`. The interim real-ExecRunner `stderrOf` test was not added, which is acceptable given Task 7 replaces it. |
| STAFF-13 | **Closed** | `DetectInput.ServiceID` / `DeploymentID` (both optional). Detect adds them to `b.Log` on its value-receiver copy, so every line in detect.go and railpack.go carries them. `TestDetectLogsCarryIDs` checks every line. **Judgement:** this is a better API than the suggested "caller passes a Builder copy", because the caller can't forget it. The IDs are not in `DetectResult` and need no scrubbing. |
| STAFF-14 | **Closed** (see R2-1) | `fileState` (missing / regular / not regular). `builder=dockerfile` with a non-regular Dockerfile gives `Dockerfile is not a regular file (symlinks are not followed)`, and the directory and symlink rows were updated. `auto` picks Railpack and adds the hint `…; building with Railpack` (`TestDetectAutoSkipsASymlinkedDockerfile`). |
| STAFF-3, 4, 6, 10 | **Carried** | Tasks 5/13, 11, 5 and 6 respectively. Plan text checked below. |
| SEC-2 | **Carried (Task 6)** | `prepareDenied` covers `RAILPACK_STATIC_FILE_ROOT`, `RAILPACK_SPA_OUTPUT_DIR` and `RAILPACK_PHP_ROOT_DIR`, with table rows and a sandbox backlog note. |

## New findings

```
[R2-1] severity: low
where: control-plane-go/internal/worker/build/detect.go (auto + fileNotRegular sets res.Hints) vs railpack.go `failDetect(sc.hints(hints)...)` and prepareFailed
problem: STAFF-14's auto hint ("Dockerfile is not a regular file (symlinks are not followed); building with Railpack") only survives when Railpack succeeds. If Railpack then fails, the hint is dropped. With a symlinked Dockerfile in an otherwise undetectable repo, the user is told "Could not detect a language. Add a Dockerfile, ..." while they have one. That is the case where the hint matters most.
evidence: overlay probe, `empty` fixture + `Dockerfile -> docker/Dockerfile.prod`, fake exit 1:
  hints=["Could not detect a language. Add a Dockerfile, or see the supported languages: https://railpack.com."]
fix: in railpack(), prepend res.Hints on the failure paths too: `failDetect(sc.hints(append(slices.Clone(res.Hints), hints...))...)`, and likewise wherever prepareFailed builds ErrDetectFailed. Add one test row (auto + symlinked Dockerfile + `empty` → both hints). It can go in the next Task 4 touch or as Task 5's first step.
```

Doc nits in the uncommitted plan text (no code impact):
- **Task 5 bullets:**
  - "Detect is called on a Builder copy whose `Log` carries `deploymentId` and `serviceId`" is superseded by the shipped API. Reword it to "set `DetectInput.ServiceID`/`DeploymentID`".
  - "re-check that `validateEffective` is still called (pinned by review only; STAFF-8)" is stale, because `TestDetectValidatesTheMergedSettings` now pins it. Drop the bullet or reword it to "keep the test".
- **Task 11:** "uses a logger with `detectRunId`/`serviceId`". `DetectInput` has `ServiceID` but no `DetectRunID`. Either add the field in Task 11 or pass a `Builder` copy with `Log.With("detectRunId", …)`. Say which.
- **Verifier OBS-1** (still open): Task 4 step 1 still says unpinned Go defaults to 1.26. The 0.46.2 goldens resolve `go 1.23.12` from `go 1.23`. Correct the wording when convenient.

## Plan carry-forward coverage (`git diff -- docs/superpowers/plans/ docs/superpowers/review/decisions.md`)

Every deferred item has an owner and concrete text:

| Item | Where |
|---|---|
| STAFF-2 | Task 5 (`worker_misconfigured`) and Task 6 (delete the per-Detect check, keep startup) |
| STAFF-3 | Task 5 (map before `gitsrc.ErrInvalid`) and Task 13 (dry run lists symlink-escape failures) |
| STAFF-4 | Task 11 (error → code table incl. cancellation, timing budget) |
| STAFF-5 | Task 7 (one scrubber, one mask, `gitsrc.URLSecrets`) |
| STAFF-6 | Task 5 (27-min config refusal + config_test row) |
| STAFF-7 | Task 5 |
| STAFF-8 | Task 5 (stale, see the nit above) |
| STAFF-10 | Task 6 (rename, no second field) |
| STAFF-11 | Task 4 as-built note (documented, owner's input) |
| STAFF-12 | Task 7 |
| STAFF-13 | Task 5 / Task 11 (wording nit above) |
| Task 12 | `effective.*` (STAFF-1) |
| SEC-2 | Task 6 |

The Task 4 as-built paragraph records the JSON tag, `RepoURL`/`WorkRoot`, `--hide-pretty-plan`, the railpack.json scope, the warn/error pass-through, the `checkRepoTree` rename and the amended guard. The Task 4 step 1 guard text and `decisions.md` (CTO-7 amendment, sandbox backlog) match the shipped code.

## Clean-up

I made no repository changes apart from this file. The probes ran through `go test -overlay` from the session scratchpad. I did not touch the dev stack: no compose, no containers. The only shared path used was `/tmp/railpack` (Railpack's mise dir) via the integration test.
