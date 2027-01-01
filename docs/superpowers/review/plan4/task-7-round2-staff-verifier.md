# Plan 4 Task 7 — round 2, Staff review + Verifier (live build logs, fix round 1)

Scope: fix commits `c3795ac` (squashed into `46d7bad`), `40b04ba` (squashed into `46d7bad`), `605b972` (squashed into `46d7bad`), `1bb491e` (squashed into `46d7bad`), `194dcd6` (squashed into `46d7bad`), `33c295e` (squashed into `46d7bad`), `b8a80b9` (squashed into `46d7bad`), `6a506be` (squashed into `46d7bad`) against the CTO rulings (`decisions.md` "2026-12-30 Plan 4 Task 7 rulings (CTO)") and the round-1 records (`task-7-{staff,security,product,verifier}.md`). Everything ran in a detached worktree of `6a506be` (squashed into `46d7bad`) in the session scratchpad (other agents share the main tree).

```
STAFF:    APPROVE WITH ONE FIX (STAFF-R2-1, medium: a leaked sink goroutine per summary-mode build attempt; one-line fix + test). Rulings 1-6 implemented as ruled; replay safe.
VERIFIER: PASS (suite, go vet, 4/4 mutations, real run in a throwaway stack: (a) and (b) in both development and production mode)
```

## Verifier

### 1. Suite (worktree of `6a506be` (squashed into `46d7bad`), `go test -race -count=1 -p 2 ./<pkg>/`, one package at a time, in the background)

| Package | Result |
|---|---|
| `internal/runtime` | `ok infrapilot/internal/runtime 71.367s` |
| `internal/worker/build` | `ok infrapilot/internal/worker/build 6.111s` |
| `internal/logs` | `ok infrapilot/internal/logs 12.875s` |
| `internal/testutil` | `ok infrapilot/internal/testutil 2.914s` |
| `internal/config` | `ok infrapilot/internal/config 1.305s` |
| `cmd/worker` | `ok infrapilot/cmd/worker 1.699s` |
| `internal/api` | `ok infrapilot/internal/api 41.500s` |
| `internal/workflows` | `ok infrapilot/internal/workflows 6.188s` |
| `go vet ./...` | exit 0, no output |

UI: the fix round changes nothing under `cp-ui/` (`git diff c0ba69f 6a506be --stat -- cp-ui` (squashed into 46d7bad) is empty), so lint/build were not rerun.

**Suite: PASS.**

### 2. Mutations (each reverted with `git checkout <file>`; worktree clean after each)

| # | Claim | Mutation | Caught by |
|---|---|---|---|
| M1 | a failed build step is non-retryable `build_failed` (ruling 1) | `activities.go` `buildError`: the non-137 `NewNonRetryableApplicationError(… "BuildFailed", nil)` → `NewApplicationError(…, "BuildFailed")` | `--- FAIL: TestBuildErrorBuildStepFailed` (`retryable: true … nonRetryable want true`), `--- FAIL: TestBuildImageWritesBuildLog` (both modes: the `[error]` line gains ` Retrying.`) |
| M2 | summary mode drops raw hints (ruling 2) | `logsink.go` `Notice`: `if raw && s.summary` → `if false && raw && s.summary` | `--- FAIL: TestSummarySinkDropsToolOutputAndRawHints` (`got ["[hint] warn: http://169.254.169.254 says SECRET" …]`), `--- FAIL: TestBuildImageRawHintsOnlyInFullMode` (`full=false: [… "[hint] warn: http://169.254.169.254 says SECRET" …]`) |
| M3 | the API serves only `[info]`/`[hint]`/`[error]` build lines outside development, Redis tier included (ruling 3) | `api/logs.go` `getLogs`: `capEntries(s.servableEntries(res.Logs))` → `capEntries(res.Logs)` | `--- FAIL: TestGetLogsBuildLineGate` (`redis summary: ["[build] #7 http://169.254.169.254 says SECRET" "[detect] raw stderr" … "[errorX] not a prefix" …]`); `TestStreamBuildLineGate` still passes (SSE has its own call, untouched by this mutation) |
| M4 | `Notice` lines bypass the 10,000-line cap (ruling 5) | `logsink.go` `Notice`: `if s.closed \|\| s.notices >= maxNotices` → `… \|\| s.lines >= maxBuildLogLines` | `--- FAIL: TestRedisSinkNoticeBypassesCap` (tail ends at the truncation line, no `[error]`), `--- FAIL: TestRedisSinkTruncationNoteAtClose` |

**Mutations: PASS (4/4 caught).**

### 3. Leak check (scratch test, deleted afterwards)

A scratch test in the worktree ran `BuildImage` 5 times per mode with a `buildLogWriter` and counted goroutines in `build.(*RedisSink).drain` afterwards: `full=true: before=0 after 5 attempts=0`, `full=false: before=0 after 5 attempts=5`. See STAFF-R2-1.

### 4. Real run (throwaway stack)

Script: scratch `t7r2-e2e.sh` (the t5rp pattern of `task-5-verifier.md`/`task-7-verifier.md`): compose project `t7r2` (postgres:16, redis:7-alpine, clickhouse, nginx:alpine, temporal dev server, registry:2) on loopback ports 43080-43808, tmpfs data, scratch `.env`, `migrate up` on the throwaway Postgres only, worker/API/migrate binaries built from the worktree and run under `env -i PATH=$HOME/bin:$PATH`, builder `t7r2builder` (new). Everything through the API (`/auth/register`, `/auth/login`, `POST /projects`, `POST /services`, `POST /services/:id/env PORT=3080`, `POST /services/:id/deploy` with `commitSha` `4144aa6a…`), fixture `https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi`. Only one service's `buildCommand` was set by SQL (no settings API yet): `echo t7r2-step-output; exit 3`. The first launch stopped before any deploy (my SQL set a non-existent `"updatedAt"` on `"Service"`); its trap removed everything, the script was fixed and rerun.

**Non-development mode was run for real**: after phase A, the worker and the API were stopped and restarted on the same stack with `APP_ENV=production` (no `BUILD_LOGS`; `CORS_ORIGINS` and a 64-hex `JWT_SECRET` set). Worker: `msg="build logs: summary mode" reason="BUILD_LOGS is false (full output only in development …)"`. API: `msg="api listening" addr=[::]:43808 devLogin=false … config.appEnv=production`. Note: a production API binds all interfaces, so the throwaway API was reachable from the LAN on port 43808 for about one minute (throwaway DB and user only).

**Phase A, `APP_ENV=development`, the `exit 3` service (deployment `…mgs0007…`)**: `failed` 71 s after the deploy call. Temporal: exactly one `BuildImage` `ACTIVITY_TASK_STARTED` (`attempt 1`), then `ACTIVITY_TASK_FAILED` `build_failed: a build step exited with an error (exit code 3)`, `{type: BuildFailed, nonRetryable: true}`. `GET /logs/deployments/<id>?sources=build&limit=1000` → `meta.source=redis`, 336 entries, all `build` (VER-1 fix visible: no container lines); the SSE stream (opened before the build) delivered the same 336. The end of the tenant log (the last `[build]` line and the one `[error]` line):
```
[build] ERROR: failed to build: failed to solve: process "sh -c echo t7r2-step-output; exit 3" did not complete successfully: exit code: 3
[error] The build failed: a build step exited with an error. The [build] lines above show its output. [build_failed]
```
The `[error]`/`[info]`/`[hint]` lines carry no exit code; in full mode BuildKit's own `[build]` lines do (tool output, development only, as ruled).

**Phase B, `APP_ENV=production` worker and API:**
- **B0, ruling 3 on real full-mode data**: phase A's 336-line full log, still in Redis (`XRANGE` 336 entries), read through the production API: `GET …?sources=build&limit=1000` → `count 1`, only `[error] The build failed: … [build_failed]`; an SSE stream on it → 1 `build` event, the same line. So every `[clone]`/`[build]` line was dropped by the API gate on both the Redis tier and SSE.
- **B1, fastapi fixture deploy (summary mode, (b))**: `deployed` in 54 s; `curl -H "Host: <svc>.localhost" 127.0.0.1:43080/` → `{"ok":true}` HTTP 200. The raw Redis stream (`XRANGE`) holds exactly one `build` entry, `[info] Build output is turned off on this server; only hints and the failure reason are shown.`, plus the 4 container `INFO:` lines; the API (`sources=build`) and the SSE stream serve that one `[info]` line and nothing else from the build (no `[clone]`/`[detect]`/`[build]`/`[push]`; Railpack wrote no hint for this repo). Unfiltered `GET` → 5 entries (`build` 1, `stderr` 4).
- **B2, the `exit 3` service again (summary mode, (a))**: `failed` 10 s after the deploy call (cached layers). Temporal: one `BuildImage` attempt (`attempt 1`), `BuildFailed`, `nonRetryable: true`, message with `(exit code 3)` (operator only). Raw Redis, API and SSE: exactly
```
[info] Build output is turned off on this server; only hints and the failure reason are shown.
[error] The build failed: a build step exited with an error. [build_failed]
```
- `exit code` (case-insensitive) hits on every tenant surface of phase B (B0/B1/B2 API bodies, SSE captures, B1/B2 raw Redis streams): 0.

**Real run: PASS.** Not exercised live: exit 137 (retry once), `[info] Attempt N of M` (no retryable failure was provoked), a raw Railpack hint in summary mode (no public fixture makes Railpack print one); those rest on the unit rows and M2.

### 5. Cleanup

The trap ran on both launches. Afterwards: no container, network, volume or image matching `t7r2`, `cp-cmya…`, `43501`; builder `t7r2builder` removed; no worker/API/curl process left; the run dir deleted. Dev-stack snapshot before vs after (container names and states, volume count, networks, image count, `docker buildx ls`): `diff` empty. `cp_*` containers, `cp-builder`, the dev DB and Redis were not touched; no prune. Disk free stayed at 23 GiB. The scratch leak test was deleted; the worktree is removed at the end of this review.

## Staff

### Ruling by ruling

- **Ruling 1** (`c3795ac` (squashed into `46d7bad`)): matches. Only the buildx step is matched; `buildStepExitCode` reads only the last `failed to solve:` line, codes 1-255; `*BuildStepFailedError` has fixed text and is kept by `sc.untyped`; 137 retryable on attempt 1 (`BuildKilled`), non-retryable from 2; the code only in the Temporal message. Test rows include the "pull failure as the final error line after an earlier step line → not matched" case. A tenant printing a fake `failed to solve: … exit code: N` line can only make its own build non-retryable when the real final error has no `failed to solve:` (e.g. an `rpc error`), as accepted in the ruling. Live: phase A/B2 above.
- **Ruling 2** (`605b972` (squashed into `46d7bad`), `40b04ba` (squashed into `46d7bad`)): origin is tagged at the source (`build.Hint{Text, Raw}`, `DetectResult.HintRaw`, `ErrDetectFailed.Raw`), the summary sink drops `Line` and raw `Notice`, `failureLines` drops raw detect hints and falls back to `Railpack could not create a build plan for this app. [detect_failed]`; prepare's stderr tail and `hintFor`'s pass-through are raw. `taggedHints` keeps the first origin on dedupe (fail-closed either way: a raw text equal to an authored one is that authored text). One undocumented deviation (STAFF-R2-3).
- **Ruling 3** (`1bb491e` (squashed into `46d7bad`)): matches (prefix allow-list in `getLogs` after the aggregator and in SSE history + live). VER-1 fixed in the aggregator with a test. Live: B0.
- **Ruling 4**: `msgRepoHost` is one sentence for NXDOMAIN and forbidden; Temporal types stay distinct. Matches.
- **Ruling 5**: Notices bypass the cap (≤ `32 + maxHints`), bounded 2 s wait outside the lock; truncation note at `Close`; lost-lines note on recovery (STAFF-4); `Close` never closes `ch`, waits ≤ 10 s, then cancels the writer context and waits for `drain` (STAFF-5). Attempt lines and ` Retrying.` as ruled. The PROD-1 sentences are Product's, verbatim; the retry suffix is the ruling's ` Retrying.` (attempt number on its own `[info]` line), and `[build_timeout]` uses "the build time limit" (noted in the record: the activity does not know `BUILD_TIMEOUT`). Accepted.
- **Ruling 6** (`194dcd6` (squashed into `46d7bad`)): the 12 version names, 5 toggles and `RAILPACK_ANGULAR_PROJECT` with the ruled regexes, exact names (no wildcard), key-only hints, WARN key only, `TestPrepareDenied`/`TestPrepareValueOK` rows as ruled. One wording issue (STAFF-R2-2).
- **Other** (`33c295e` (squashed into `46d7bad`)): SEC-1 (`FieldsFunc` on `\n`/`\r`), SEC-3 (uppercase-hex variants), STAFF-3 (`hookRunner` forwards all three methods, no embedding; `FakeRunner` doc), STAFF-7 rows, STAFF-9 (scrubber rebuilt after `MkdirAll`; step writers hold `&sc`, so they see the rebuilt one), PROD-5 (b). The "correction to sub-part B" (the `json ascii` rows held literal characters) is a good catch.

### Replay safety

No change to workflow code, `BuildInput`/`BuildOutput` or any other activity payload (`git diff c0ba69f 6a506be -- internal/workflows` (squashed into 46d7bad) touches only `activities.go` bodies and tests). `buildError(err, attempt)` runs inside the activity. `DetectResult.HintRaw` is `json:"-"` and `DetectResult` itself never crosses an activity boundary (`BuildOutput.Info` is built by `BuildInfo()`; the stored `buildInfo` JSON is unchanged). `ErrDetectFailed.Raw` never leaves the worker: an activity error crosses Temporal as the `ApplicationError` message only. Safe; the existing replay test still passes (`internal/workflows` suite).

### RedisSink concurrency

Sound: `summary`, `backoff`, `closeWait` are immutable after construction; `failedUntil`/`skipped` are local to `drain`; counters are under `mu`; `Notice` sends outside the lock; the channel is never closed, so a `Notice` racing `Close` cannot panic (it may be lost, documented). `Close` is idempotent. `-race` on the package and on `internal/workflows` is clean.

### Findings

**[STAFF-R2-1] medium, fix now: summary mode leaks one `RedisSink` (a `drain` goroutine and a context) per build attempt.** `activities.go` `BuildImage`:
```go
rs := build.NewRedisSink(a.BuildLogs, job.DeploymentID, scrub)
if summary {
	rs = build.NewSummarySink(a.BuildLogs, job.DeploymentID, scrub)
}
defer rs.Close()
```
`NewRedisSink` starts `drain` at once; in summary mode that first sink is replaced and never closed, so its goroutine waits on `ch`/`stop` forever. Summary mode is every non-development worker, so every production build attempt leaks one goroutine (plus its context and a 1,024-slot channel) for the worker's lifetime. Confirmed by a scratch test (section 3): 5 summary attempts leave 5 `drain` goroutines, full mode 0. Fix: pick the constructor with `if/else` (or one `newRedisSink(..., summary)`), and add a test that the number of `drain` goroutines is unchanged after summary-mode `BuildImage` runs (e.g. a `RedisSink` count hook, or `goleak`-style stack count as in the scratch test).

**[STAFF-R2-2] low (Product wording), fix now or Task 12: `hintUnsupportedValue` always says "set a plain version such as 22 or 3.12".** It is also used for the toggles (`RAILPACK_NO_SPA=yes`) and `RAILPACK_ANGULAR_PROJECT`, where that advice is wrong. Suggest per-kind endings: version → "set a plain version such as 22 or 3.12."; toggle → "use true or false."; Angular → "use the project name from angular.json." Key-only either way.

**[STAFF-R2-3] low, record: `hintVersion` with an unsafe capture is marked raw instead of being replaced by `hintNoPlan`** (ruling 2: "otherwise `hintNoPlan`"). In summary mode it is dropped, so on a successful build no hint appears, and on a detect failure the fixed `Railpack could not create a build plan…` sentence appears instead; in full mode the raw text is shown. Security-equivalent (fail-closed) and arguably better in full mode, but it is a deviation the record does not list. Record it in `task-7.md` (or replace as ruled).

**[STAFF-R2-4] info: the sink's own notes have no prefix.** `N build log lines dropped`, `N build log lines lost (log store unavailable)` and `build log truncated: …` are written as `build` lines without `[info] `, so outside development the API gate drops them. In summary mode they can only appear after a Redis failure (the note then is the one thing that explains a missing `[error]`). Optional: prefix them `[info] ` (they are Infra Pilot's text). Not blocking.

**[STAFF-R2-5] nit: misplaced doc comment.** In `activities.go` the `buildError` doc ("buildError maps BuildAndPush's errors … attempt is the activity attempt …") now sits above `attemptLine`, merged with its comment; `buildError` itself has none. Move it back.

**[STAFF-R2-6] nit (record): `task-7.md` F2 says "PROD-5 (b) … is not changed: see F7", while F7 says it was changed** (it was, in `33c295e` (squashed into `46d7bad`)). Reword F2 ("changed in F7").

Also noted, no action: `buildinfo.go` sets `d.Hints` to the trim hints without resetting `HintRaw` (a stale `true` at index 0 could only hide an authored hint, fail-closed, and only in the stored form that Task 11 filters anyway); SEC-2 (one writer per stream) still open, required before the gate lift as ruled; `search` on the Redis tier still unapplied (recorded for Task 12).

### Docs

`CLAUDE.md` (Logs paragraph, `BUILD_LOGS`), `runbook/prod-compose.md` (summary mode, API filter, where the full reason is) and `backlog.md` (STAFF-7 note, gate-lift criteria (a)-(e) under FS-6, PROD-F1 production part, SEC-Q1 widened, Railpack-bump checklist) match the code and the rulings. The runbook text matches what the production run showed (`build logs: summary mode`, the `[info]` sentence).

## Verdicts

- **Staff: APPROVE WITH ONE FIX.** STAFF-R2-1 (medium) must land before Task 7 closes: small, test-first. STAFF-R2-2 and R2-5 are cheap and can ride along; R2-3 and R2-6 are record updates; R2-4 optional.
- **Verifier: PASS.** Suite and `go vet` green, 4/4 mutations caught, and the real run showed (a) one non-retryable `build_failed` attempt with the fixed sentence and no exit code in tenant text, in both modes, and (b) a production-mode worker and API serving only `[info]`/`[hint]`/`[error]` build lines (Redis, API, SSE), including the API dropping a real full-mode log.
