# Plan 4 Task 7: Live build logs — Staff review

Reviewer: Staff. Scope: `c35b455` (squashed into `46d7bad`) (A), `3bf0b49` (squashed into `46d7bad`) (B), `3df47e5` (squashed into `46d7bad`) (C), `ea29f25` (squashed into `46d7bad`) (D), records `5c83a33` (squashed into `46d7bad`), `886120e` (squashed into `46d7bad`). Task text: plan "### Task 7" with every carry-forward; Engineer record `review/plan4/task-7.md`.

## Checks run (this review)

- `go build ./... && go vet ./...` (control-plane-go): clean.
- `golangci-lint run` on the touched packages (runtime, worker/build, workflows, config, api, gitsrc, cmd/worker, logs, testutil): `0 issues.`
- `go test -short -count=1 -p 2` on runtime, worker/build, workflows, config, gitsrc, cmd/worker, logs, testutil: all `ok`. `go test -short -run 'Log|Source' ./internal/api/`: `ok`. No `-race` (the Engineer's record has the race runs), no Docker, dev stack untouched.

## Summary

The design is sound and matches the plan. `ExitError` (STAFF-12) is clean. `RunStream` reuses `run`'s error tail and env rules (`envList`, base env, git keeps `gitEnv`). The per-build scrubber is shared by the `stepWriter`s and the deferred `sc.untyped` through `&sc`, so the post-Detect rebuild that adds the secrets-hash reaches the later writers. The sink is non-blocking and bounded. Error mapping is typed end to end.

Concurrency checks:
- `syncWriter.mu` is taken before `RedisSink.mu`, and nothing takes them in the other order.
- `os/exec` waits for the copy goroutines even after `WaitDelay` fires, because it closes the pipes first and then drains `goroutineErr`. So no `Write` races the deferred `stepWriter.Close`.
- `Line` and `Close` serialise on `mu`, and `close(ch)` happens under `mu`, so a send on a closed channel cannot happen.

Temporal:
- No activity payload changed: `BuildInput`, `BuildOutput` and `MarkBuiltInput` are as before.
- No workflow code changed, so no `GetVersion` is needed.
- The new `RepoUnreachable` type and the NXDOMAIN change only affect retry decisions, which the server makes. Replay is unaffected.

Two medium findings follow. Neither is a correctness defect in a dev-only feature, but STAFF-1 is user-visible today and costs little to fix.

## Findings

```
[STAFF-1] severity: medium
where: internal/workflows/activities.go:246-272 (BuildImage), deploy.go:15-31 (retry: 6 attempts)
problem: Every retryable attempt opens a new sink and ends with "[error] ..." lines, with no attempt context.
  A flaky push or buildx failure gives the user up to six "[clone] ... [build] ... [error] ..." sequences.
  Each one reads like the final failure, and nothing says "retrying".
  The 10,000-line cap is per sink, so per attempt: one deployment can write ~60,000 build lines.
  CLAUDE.md's "the log is capped at 10,000 lines" is per attempt.
evidence: rs := build.NewRedisSink(...) inside BuildImage. failureLines writes on any error while ctx.Err()==nil, whether the mapped error is retryable or not.
fix: Use activity.GetInfo(ctx).Attempt.
  For a retryable mapped error, write "[error] attempt N failed, will retry: <msg>".
  Keep the PROD-2 sentence for non-retryable errors and for the last attempt.
  Optionally start attempts > 1 with one "[build] attempt N" separator line.
  Fix the CLAUDE.md wording ("per build attempt").
  Product owns the exact text.
```

```
[STAFF-2] severity: medium (not blocking while build logs are dev-only; due before the SEC-5 gate lift)
where: internal/logs/redis.go:19 (streamMaxLen = 10000, approx), cmd/worker/main.go:33 (flushInterval 5 min)
problem: One build log may use the whole Redis stream cap. Any later line in the same deployment trims the head of the build log before the 5-minute flush copies it to ClickHouse.
  Later lines can be the app's own stdout after a successful deploy, or a retry attempt (STAFF-1).
  The trim loses clone, detect and hint lines for good, and nothing records the gap.
  This is backlog STAFF-7's silent loss, but one verbose `--progress plain` npm build now reaches it on its own.
  The record's needs-CTO item 4 names it; this sets its priority.
evidence: XAdd MaxLen: streamMaxLen, Approx: true. The build sink allows maxBuildLogLines = 10_000 per attempt.
fix (any one):
  (a) Raise streamMaxLen to 50k. Worst case about 10 MB per hot deployment, freed by the 10-minute TTL.
  (b) Cap the build log well under the stream cap (e.g. 5,000).
  (c) Flush that deployment's stream when BuildImage ends.
  (a) is one line.
  Add a line to backlog STAFF-7 saying build logs make the loss reachable by a single build.
```

```
[STAFF-3] severity: low (test design; answers the brief's FakeRunner question)
where: internal/worker/build/detect_integration_test.go:166-176 (countingRunner), hostguard_test.go:298-309 (recordingRunner), builder_test.go:583-600 (hangingBuildRunner), builder_detect_test.go:253-268 (hangOnBuild)
problem: Builder picks a path by type assertion: b.R.(runtime.StreamRunner) in stream, b.R.(runtime.EnvRunner) in envRunner.
  A test runner that embeds FakeRunner or ExecRunner and overrides only Run inherits the promoted RunEnv/RunStream, so its override is bypassed without any error.
  The Engineer fixed two hang runners. One instance is already vacuous:
    countingRunner counts railpack only in Run.
    Since Task 6 (5f8c9b0), prepare runs through RunEnv (ExecRunner's, promoted).
    So `r.railpack.Load() != 0` can never fail in TestDetectRealRefusesSymlinkEscape. Only the ErrSymlinkEscape assertion still guards that test.
  recordingRunner still works because its tests call b.clone directly (cloneOut nil, so Run is used).
    A future test through BuildAndPush would bypass it the same way.
evidence: grep of embedded runners above. railpack.go:205-214 (RunEnv / stream, never Run).
fix: No production change needed. StreamRunner as an optional interface is the right shape, and ExecRunner must keep all three methods.
  Test-side rule: never embed a runner and override a subset.
  Either intercept through FakeRunner.Handle, which already sees Run, RunEnv and RunStream (Call.Stream says which),
  or wrap without embedding and forward all three methods explicitly.
  Convert hangingBuildRunner and hangOnBuild to Handle.
  Make countingRunner count in RunEnv and RunStream too, or wrap it explicitly. That restores its assertion.
  Optionally add a one-line comment on FakeRunner documenting the trap.
```

```
[STAFF-4] severity: low
where: internal/worker/build/logsink.go:117-130 (drain)
problem: After a failed write, drain skips lines for 5 s (deviation 5) but does not count them.
  A Redis blip leaves a gap in the build log with no "dropped" note.
  Only full-channel drops are reported.
fix: Keep a skipped counter in drain. On the next successful write, first write "N build log lines lost (log store unavailable)".
  Add a test with a writer that fails once and then recovers.
```

```
[STAFF-5] severity: low
where: internal/worker/build/logsink.go:134-155 (Close)
problem: Three problems in Close:
  (1) It holds s.mu for up to 2 s (time.After(buildSinkTimeout)) while it queues the dropped note. A concurrent Line blocks, against "Line never blocks". Today no Line runs concurrently with Close, but nothing enforces that.
  (2) After the 10 s wait, Close returns while drain may still be writing. Up to 1,024 queued entries × 2 s each can run in a goroutine that outlives the activity attempt and overlaps the next attempt's sink.
  (3) A cancelled build (teardown) can take up to 12 s longer to return.
fix: Mark closed and take the note under the lock, then send outside it.
  Give drain a context that Close cancels when its wait expires, so drain stops writing (and counts what it skipped, STAFF-4).
```

```
[STAFF-6] severity: low
where: internal/worker/build/logsink.go:84-88
problem: The truncation line goes through enqueueLocked. If the channel is full at that moment, it is dropped and only counted.
  The log then ends with "N build log lines dropped" and never says it was truncated.
  After that, `truncated` stops every Line call, so the next enqueue that would carry the pending dropped note never happens. The note waits for Close.
fix: Keep a pendingTruncation flag and write it in Close next to the dropped note, or reserve a channel slot for it.
```

```
[STAFF-7] severity: low (tests)
where: activities_test.go, logsink_test.go, runtime/stream_test.go
problem: Some behaviour has no test.
  Deviation 6: a cancelled build writes no [error] line.
  Deviation 5: the 5 s backoff after a failed write.
  RunStream with a failing `out`: the command keeps running and the error comes from the command, not the writer.
  RunStream's WaitDelay when a grandchild keeps the pipes open. Run has this test, RunStream does not.
  TestCloneRepoUnreachable never checks the sink. The [clone] lines carry git's stderr, scrubbed of the URL credentials.
fix: One row or test each. The cancel row: cancel ctx inside fakeBuilder.BuildAndPush, return ctx.Err(), and assert that no "[error]" message is written.
```

```
[STAFF-8] severity: low (plan Step 5 / carry-forward evidence; for the Verifier)
where: review/plan4/task-7.md "Step 5"
problem: The plan requires each of these, and the record shows them only partly:
  Step 5 requires GET /logs/deployments/<id>?sources=build and the SSE stream over HTTP. The record left both to the Verifier.
  PROD-3 asks for the detect_failed [error] line in a real deploy. The harness called BuildAndPush, so no BuildImage [error] line was ever written for real.
  Task 5 R2-6 asks to grep one real --progress plain build for the cache mount ID. That build was cached, so the grep had nothing to find and proves nothing.
fix: Verifier checklist:
  (1) Run a full deploy through API, worker and Temporal, then check `?sources=build` and SSE (ticket, stream) during `building`.
  (2) Deploy a railway.json with builder HEROKU and see the `[error]` line over the API.
  (3) Run one uncached build (fresh builder, or `--no-cache` in a throwaway harness) and grep the BuildKit output for CacheKey(...). It must appear only as [redacted].
```

```
[STAFF-9] severity: nit
where: internal/worker/build/builder.go (BuildAndPush: sc built before RemoveAll/MkdirAll)
problem: newScrubber adds each path's EvalSymlinks form only when the path exists. The first scrubber is built before the work dir is created, so the clone lines and every error on the legacy branch (sc is rebuilt only on the Detect branch) lack the /private/... variants of <repo> and <workdir>.
  Real impact is negligible: git and docker print paths as given, the worker image has no symlinked BUILD_WORKDIR, and the BUILD_WORKDIR variant still masks the prefix.
fix: Rebuild sc once after MkdirAll (one line), or accept it.
```

```
[STAFF-10] severity: nit (docs)
where: .claude/CLAUDE.md "Logs"
problem: The text has two inaccuracies.
  "on failure [error] lines (a sentence with the code in brackets, or each detect hint)" is true only for the four PROD-2 codes. repo_unreachable, repo_host_forbidden, timeouts, repo too large and retryable errors write the Temporal message as is (deviation 7).
  "capped at 10,000 lines" is per attempt (STAFF-1).
fix: Fix both phrases. Optionally mention that Detect's Warnings and Ignored do not go to the build log (only Hints do). Product decides whether they should.
```

## Plan conformance (every bullet and carry-forward)

| Item | Status |
|---|---|
| `runtime.StreamRunner` signature; bounded stderr tail kept for the error | done |
| `build.LogSink` `Line`, `NewRedisSink(w, deploymentID, scrub)`, `Source: "build"`, `*logs.Redis` passed in main | done (nil unless `BUILD_LOGS`) |
| 10,000 lines + truncation line; 8 KiB per line; 8+ byte scrub, `true` kept; 1,024 async slots, drop + count + note; 2 s write bound; Redis never fails the build | done. Mask `[redacted]` instead of `****` (deviation 1, justified by the "one mask" carry-forward). Edge cases in STAFF-4/5/6 |
| Prefixes `[clone]`, `[detect]`, `[build]`, `[push]`; `--progress plain`; `[hint]`; final `[error]` | done |
| git "Repository not found / Authentication failed / could not read Username" mapped to non-retryable `repo_unreachable` | done, from `ExitError.Stderr`, with fixed text |
| `validSources` gains `build`; ClickHouse needs no change; UI colour and label | done (UI minimal, deviation 8; the toggle is Task 12) |
| Step 6: STAFF-4 marked done in backlog | done |
| T4 STAFF-5 `gitsrc.URLSecrets`, each caller with its own length policy | done |
| T4 STAFF-12 `ExitError` + `errors.As`, `stderrOf` removed | done |
| `[detect]` = Railpack stderr only (`--hide-pretty-plan`) | done |
| T4 SEC-R2-2 `%+q`, JSON `\uXXXX`, per line, whitespace-only lines skipped | done |
| T5 R2-6 cache-key and secrets-hash as scrub values (test row); real grep | test row done. The real grep proves nothing (STAFF-8) |
| T5 SEC-4 retryable errors through the Detect scrubber; `-f …/detect/railpack-plan.json` row | done (`sc.untyped`, buildlog test line `<workdir>/detect/railpack-plan.json`) |
| T5 PROD-2 sentences | done for the four listed codes |
| T5 PROD-1 missing-Dockerfile wording, repo-file variant | done |
| T5 PROD-3 real `detect_failed` `[error]` line | partly done (BuildAndPush only; STAFF-8) |
| T5 Staff nit: IDs on BuildAndPush log lines | done. The typed invalid-root error was already done |
| CTO SEC-1 item 4: never cache-key, derived key or secrets-hash | done |
| T6 SEC-2 `RunStream` base env, tested with the sentinels | done |
| T6 SEC-1 one scrubber per build, shared by the error path and the sink | done |
| T6 PROD-1 `ARG K` hint | done |
| T6 PROD-2 `RAILPACK_<PROVIDER>_VERSION` allow-list | **not done**. The plan says it "needs a Security ruling before this task closes": see the needs-CTO opinion |
| T6a STAFF-2 NXDOMAIN (`NotFound`, no `Unwrap`) and redirects 30x mapped to `repo_unreachable` | done |
| T6a SEC-5 build logs dev-only | done (config refusal, no override) |
| T6a STAFF-10 | moved to the Part 1 gate `smoke-prod.sh`; nothing due here |
| T6a SEC-R2-3 no worker log lines; a refused host or failed lookup writes nothing | done and tested |
| `repo_host_forbidden` fixed text as the `[error]` line | done |

Error mapping review: `untyped` keeps every type that `buildError` and `failureLines` read. `ErrSymlinkEscape` and `ErrInvalidRoot` wrap `gitsrc.ErrInvalid`, so the `ErrInvalid` arm keeps them. `failureLines` reads only BuildAndPush's errors, which are fixed or scrubbed text. The activity's own store and decryption errors never reach the log. On the regexes:
- `30[1-8]` also matches 304, 305 and 306, which are not redirects in practice. This is harmless.
- A tenant-run git server can print "Repository not found" to make its own build non-retryable. This is harmless.
- A 500 or a network error stays retryable (tested).

## Opinion on the needs-CTO items

1. **T6 PROD-2 (Railpack version names).** The plan makes a Security ruling a condition for closing *this* task, and nothing in Task 7 depends on it. I recommend that the CTO either gets the ruling now and has it implemented as a small follow-up commit (`prepareDenied` + `TestPrepareDenied` rows), or records in decisions.md that it moves to Task 9 or Task 12. It should not stay open with no owner.
2. **SEC-5 gate lift.** Keep the hard refusal; it is correct. To lift it, I prefer an explicit acknowledgement variable over deleting the check: `BUILD_LOGS_EGRESS_FIREWALL=confirmed`, refused without `BUILD_LOGS`. Pair it with a Task 13 gate probe: a throwaway build doing `RUN curl -m 3 http://169.254.169.254/` must fail to connect.
   One option for Security to rule on: the non-retryable `[error]` lines are fixed text (`repo_unreachable`, `repo_host_forbidden`, invalid root, symlink, worker_misconfigured). They carry no BuildKit output, so they could be written in production before FS-6. That would give PROD-F1 value in production now.
   That option must not cover `detect_failed` (it can hold Railpack's stderr tail), retryable buildx or push errors (they hold BuildKit stderr), or anything streamed.
3. **Long `[error]` line for a failed buildx step.** I agree with a short line: "docker buildx build failed (exit status N); see the [build] lines above." Use it only when the build log is on, and keep the Temporal message unchanged. Do it together with STAFF-1's attempt prefix; it is cheap now and Task 12 at the latest.
4. **Redis stream cap.** See STAFF-2: medium, due before the gate lift. Raising `streamMaxLen` is the cheapest fix.

RESULT: CHANGES REQUESTED (0 critical, 0 high, 2 medium, 6 low, 2 nit). The CTO may defer STAFF-2 to the SEC-5 gate lift. STAFF-1 is a small fix. The lows can go into one follow-up commit.
