# Plan 4 Task 7: Live build logs

**Gate: PASSED 2026-12-30.**
- Code: `c35b455` (squashed into `46d7bad`)..`ea29f25` (squashed into `46d7bad`), then fix round 1 (`c3795ac` (squashed into `46d7bad`)..`6a506be` (squashed into `46d7bad`)), fix round 2 (`e4470c6` (squashed into `46d7bad`)..`bc2aad6` (squashed into `46d7bad`)) and fix round 3 (`cde9602` (squashed into `46d7bad`)..`08b9218` (squashed into `46d7bad`)).
- Reviews:
  - Round 1: Security `e359129` (squashed into `46d7bad`) (4 low), Staff `b57c929` (squashed into `46d7bad`) (2 medium), Product `a4953d3` (squashed into `46d7bad`) (changes requested), Verifier `c0ba69f` (squashed into `46d7bad`) (PASS; VER-1).
  - CTO rulings: `1815ace` (squashed into `46d7bad`).
  - Round 2: Security `8b6b89d` (squashed into `46d7bad`) (1 medium, 1 low); Staff approve with one fix and Verifier PASS (`dde7a3c` (squashed into `46d7bad`)). The Verifier's real production-mode run in a throwaway stack showed summary mode serving `[info]`/`[error]` lines only.
  - Round 3, focused: `c01621a` (squashed into `46d7bad`), Security APPROVE and Staff APPROVE WITH NOTES.
  - Fix round 3 (bounded pages, ClickHouse fallback, newest-first test) was not re-reviewed. The Engineer reports race tests passing in `internal/logs` and `internal/api`, and mutation M1 now caught. The Part 1 gate's whole-diff review covers `Aggregator.Query` and `completeFromWarm`.
- Open:
  - SEC-2 (one writer per stream), required before the gate lift.
  - The build-log gate lift: CTO criteria (a)-(e), FS-6, before first VM deploy.
  - STAFF-2 stream cap, at the gate lift.
  - Unflushed hot lines beyond the scan budget (closed by the build-end flush at the gate lift).
  - Task 12 carry-forwards are in the plan and the backlog.

Engineer record (written per sub-part). Review gate: Security (mandatory), Staff, Product, Verifier.

## Sub-part A: `runtime.ExitError` and `RunStream`

- `internal/runtime/exec.go`:
  - `ExitError{Code, Stderr}` (STAFF-12): every failed `Run`/`RunEnv`/`RunStream` returns it. `Code` is the exit status, `-1` when the command did not exit normally (never started, killed). `Stderr` is the trimmed, bounded tail (`tail(..., 2000)`, the partial-first-line rule of Task 6 SEC-R2-1 included). `Error()` keeps the old shape `<name> <sub>: <cause>: <tail>`; `Unwrap` gives the cause (ctx error first, so `errors.Is(err, context.Canceled)` still works). `ExitCode()` is kept for `interface{ ExitCode() int }` matchers. `NewExitError(code, stderr, msg)` is for fakes in other packages.
  - `StreamRunner` / `ExecRunner.RunStream(ctx, dir, env, out, name, args...)`: stdout and stderr go to `out` as they come (serialised by a mutex; a failing `out` never kills the command); the stderr tail is still kept for the error. Non-git commands get `baseEnv(os.Environ())` plus `env`, exactly like `RunEnv` (Task 6 SEC-2; the variable-name check is now one helper, `envList`). git gets `gitEnv` and refuses a non-empty `env` (`errRunEnvGit`), so clone output can stream too.
- `internal/worker/build/railpack.go`: `prepareFailed` reads `Code`/`Stderr` through `errors.As(err, &*runtime.ExitError)`; `stderrOf` (string parsing of the message) is gone.
- Tests: `internal/runtime/stream_test.go` (ExitError fields and message, start failure `-1`, cancel keeps `context.Canceled`, RunStream output + error, RunStream base env with the `setWorkerEnv` sentinels, RunStream refusals incl. git with env, git streams with gitEnv, interface assertion). `detect_test.go`'s `exitError` helper now builds a `runtime.ExitError`.

## Sub-part B: scrubber gaps, `gitsrc.URLSecrets`, `build.RedisSink`

- `internal/gitsrc/gitsrc.go`: `URLSecrets(rawURL) (userinfo, query []string)` (STAFF-5) holds the URL-secret extraction (userinfo text, user, password plain/path-/query-escaped and as written; every query value raw and decoded) with no length policy. `Scrub` uses it (its policies unchanged: userinfo any length, query values 3+ bytes, the whole URL first); the build scrubber's `urlSecrets` uses it with `minSecretLen` (8).
- `internal/worker/build/scrub.go` (Task 4 SEC-R2-2): `secretForms` adds Go `%+q` (`strconv.QuoteToASCII`) and JSON `\uXXXX` (`jsonASCII`, lowercase hex, surrogate pairs above U+FFFF), for the whole value and for each line of a multi-line value; whitespace-only lines are skipped. The mask stays `[redacted]` (one mask for the build package; the plan text says `****`, see Deviations).
- `internal/worker/build/logsink.go` (new):
  - `LogSink` interface `Line(source, msg)`, `NopSink`, `SourceBuild = "build"`.
  - `RedisSink` / `NewRedisSink(w runtime.LogSink, deploymentID, scrub []string)`: every line scrubbed with `newScrubber(scrub)` (defence in depth: the builder already scrubs with the full build scrubber), cut at 8 KiB on a rune boundary after scrubbing; 10,000 lines then one `build log truncated: more than 10000 lines`; async through a 1,024-slot channel, a full channel drops and counts, `N build log lines dropped` follows when there is room or at `Close`; each write bounded by 2 s; after a failed write lines are skipped for 5 s (so a dead Redis costs at most one 2 s wait per 5 s, not per line); `Close` flushes (bounded 10 s), idempotent; `Line` after `Close` is a no-op. Writes use a background context, so the last `[error]` line still lands when the activity's ctx is cancelled.
  - `stepWriter`: the `io.Writer` for one step's output; splits on `\n`/`\r`, scrubs each line with the build scrubber, sends `<prefix> <line>`, skips blank lines. A raw line over 64 KiB is replaced as a whole by `(line longer than 64 KiB omitted)`: a cut before scrubbing could leave part of a secret no form matches (same reasoning as `tail()`'s SEC-R2-1).
- Tests: `logsink_test.go` (12,000 → 10,000 + truncation line; 8+ byte value masked, `true` kept; repo token masked; stalled Redis: `Line` never blocks, kept + dropped = 100 and the note is last; Redis error ignored, double Close, Line after Close; stepWriter split/prefix/scrub/omit). `scrub_test.go` (`%+q`, JSON `\u` whole and per line, whitespace line not a value; URLSecrets policy).

## Sub-part C: builder streaming, error mapping, hints, `[error]` lines

- `internal/worker/build/builder.go`:
  - `Spec.Log LogSink` (nil discards). `BuildAndPush` builds one scrubber per build up front (token, variable values in every form, repo URL credentials, the cache-key, worker paths; the secrets-hash is added once `buildArgs` computed it: Task 5 R2-6, CTO SEC-1 item 4) and shares it between every streamed line and every error. A deferred `sc.untyped` runs on every error leaving `BuildAndPush`: typed errors that `buildError` maps keep their type (fixed or already-scrubbed text), anything else is scrubbed (Task 5 SEC-4; OS errors from `RemoveAll`/`MkdirAll` and git errors naming `<builds>/<id>/repo` included). `scrubber.text` is nil-safe (zero scrubber before the work dir is known).
  - Streams: `[clone]` (clone, fetch, switch; `rev-parse` stays `Run`, it needs stdout), `[detect]` (`railpack prepare` with `--hide-pretty-plan`: stderr only in practice), `[build]` (buildx with `--progress plain`), `[push]`. Hints of a successful Detect go out as `[hint] <hint>`. Through `runtime.StreamRunner` when the runner has it, else `Run`/`RunEnv` with the output written afterwards (`Builder.stream`). The writers are unexported fields on `BuildAndPush`'s copy of the Builder (`cloneOut`, `detectOut`), so `clone`/`checkoutRef`/`Detect` keep their signatures and Task 11's detect preview (no writers) runs exactly as before.
  - `RepoUnreachableError{Reason}` / `ErrRepoUnreachable` with fixed reasons, read from `ExitError.Stderr` (never git's words in the message): `repository not found or not public` for `Repository not found`, `repository '…' not found`, `Authentication failed`, `could not read Username` (case-insensitive); `repository URL redirects; enter its current URL` for `The requested URL returned error: 30[1-8]` (Task 6a STAFF-2). A 500 or network error stays retryable.
  - BuildAndPush's own worker log lines carry `deploymentId`/`serviceId` (Task 5 Staff nit).
- `internal/gitsrc/hostguard.go`: `ResolveError.NotFound` from `*net.DNSError` `IsNotFound && !IsTemporary && !IsTimeout` (still no `Unwrap`).
- `internal/worker/build/detect.go` + `arghints.go`: Task 5 PROD-1 wording for a missing Dockerfile ("No Dockerfile found at <path>. Add one …", or "<railway.json|railway.toml> sets the builder to DOCKERFILE, but no Dockerfile was found at <path>." when `Effective.Origin["builder"]` is the repo file). Task 6 PROD-1 `ARG K` hint: the Dockerfile builder reads the Dockerfile through the `os.Root` (Lstat regular, ≤ 1 MiB) and, for each `ARG` name that is a valid service variable name, adds the hint naming the key (never the value); it lands in `DetectResult.Hints` (card/buildInfo) and the `[hint]` lines.
- `internal/workflows/activities.go`:
  - `Activities.BuildLogs runtime.LogSink` (nil = build logs off). `BuildImage` makes one `build.NewRedisSink` per attempt with `buildLogScrub` (variable values, the repo URL's credentials via `gitsrc.URLSecrets`, and the raw URL only when it has credentials: a public URL is not masked), passes it as `Spec.Log`, and on failure writes `[error]` lines (unless the activity's ctx is done: a cancelled build is not explained) before the deferred `Close` flushes.
  - `failureLines` (Task 5 PROD-2): `worker_misconfigured`, `invalid_root_directory: <reason>` and the symlink case get the sentences from the plan; `detect_failed` writes each hint on its own line; everything else writes the mapped error's message (fixed text for non-retryable ones, the builder-scrubbed text for retryable ones). Only BuildAndPush's errors reach the log: store/decryption errors of the activity itself never do (SEC-R2-3 spirit).
  - `buildError`: `*RepoUnreachableError` → non-retryable `RepoUnreachable` with `repo_unreachable: <reason>`; `*ResolveError` with `NotFound` → non-retryable `repo_unreachable: repository host not found`. Other lookup failures stay retryable.
- `internal/testutil/fakes.go`: `FakeRunner.RunStream` (records `Stream: true`, `Env` a copy with nil kept nil, writes Handle's stdout to `out`).
- Tests: `buildlog_test.go` (full scrubbed log with all prefixes, cache-key/secrets-hash/value/work dir never in it, buildx streamed with `--progress plain`; nil Log; git stderr → `RepoUnreachableError` rows + a retryable 500; clone error naming the work dir scrubbed; refused host / failed lookup / NXDOMAIN write no build-log line and run no git: SEC-R2-3), `arghints_test.go` (repo-file wording, ARG hint rows, `argNames`), `hostguard_test.go` `TestResolveRepoHostNotFound`, `activities_test.go` (`TestBuildImageWritesBuildLog` for every `[error]` shape plus scrubbing of the repo token, `TestBuildImageBuildLogFailureIsIgnored`, three new `buildError` rows). Existing argv expectations gain `--progress plain`; missing-Dockerfile expectations use the new wording; two hanging test runners gained `RunStream` (an embedded FakeRunner's promoted `RunStream` would bypass their `Run` override).

## Sub-part D: the SEC-5 gate, worker wiring, API source, docs

- **SEC-5 gate, exactly how** (`internal/config/config.go`): new `Config.BuildLogs` from `BUILD_LOGS`, default `APP_ENV == "development"`. With any other `APP_ENV` (production, staging, unset = production) `BUILD_LOGS=true` is a config error: "BUILD_LOGS=true is allowed only with APP_ENV=development until the host egress firewall exists (backlog FS-6)". So outside development the worker cannot start with build logs on; there is no override variable. Logged in `Config.LogValue` as `buildLogs`. The prod compose sets `APP_ENV=production`, so nothing changes there. Lifting the gate is a code change (needs-CTO, below).
- `cmd/worker`: `buildLogSink(cfg, rdb, logger)` returns `*logs.Redis` only when `cfg.BuildLogs`, else nil, and logs `build logs on` / `build logs off` once at startup; `activityDeps.BuildLogs` (optional, nil allowed) goes to `Activities.BuildLogs`. With nil, `BuildImage` gives the builder a `NopSink`: no build line and no `[error]` line is written anywhere.
- `internal/api/logs.go`: `validSources` gains `build` (`?sources=build` → 200, was 400; `predeploy` still 400 until Task 10). The SSE stream relays every source already; nothing else changes (ClickHouse `source` is `LowCardinality(String)`; the flush loop copies any stream).
- `internal/logs/entry.go`: `Source` documents `build` and the prefixes.
- UI (minimal, so dev build logs are visible at all): `cp-ui/src/lib/logStream.ts` accepts `build` (`isLogEntry` used to drop unknown sources), `LogViewer.tsx` gets a colour and the `BLD` label. The build/deploy toggle and the failed-deployment empty state stay Task 12.
- Docs: `.claude/CLAUDE.md` (Logs, deploy flow, `BUILD_LOGS`, `sources=`), `runbook/prod-compose.md` (build logs stay off until the FS-6 firewall), `backlog.md` (STAFF-4 fixed; PROD-F1 partly).
- Tests: `config_test.go` (`TestBuildLogsDefault`; refused in production, staging, unset; non-boolean), `cmd/worker/startup_test.go` (`TestBuildLogSinkFollowsConfig`), `api/logs_test.go` (`sources=build` in `parseLogQuery` and over HTTP; `predeploy` still 400).

## Step 5: real run (throwaway)

Setup, nothing shared with the dev stack: a throwaway `main` harness inside the module (built to the session scratchpad, its source deleted straight after `go build`, never committed) calling `build.Builder.BuildAndPush` with the real `runtime.ExecRunner` (only `git clone` of a fake `https://github.com/t7verify/fixture` replaced by a copy of a local fixture, which also prints `Cloning into '<dst>'...`), a real `build.NewRedisSink` over a real `logs.Redis`, builder `t7builder` (created by `EnsureBuilder`), registry `t7reg` on `127.0.0.1:35701`, Redis `t7redis` on `127.0.0.1:35702`, Railpack 0.46.2 with the config's frontend pin. A `logs.Redis.Subscribe` on the deployment's channel stood in for the SSE stream (the API relays exactly that channel). Sentinel `t7-s3ntinel-VALUE-42` as `MY_SECRET`.

| run | result | Redis lines / live (pub/sub) lines | sentinel / cache-key / work dir in the log |
|---|---|---|---|
| Dockerfile, `RUN --mount=type=secret,id=MY_SECRET,env=MY_SECRET echo "connecting with $MY_SECRET"`, plus `ARG MY_SECRET` | OK | 61 / 61 | 0 / 0 / 0 |
| same, step exits 1 | retryable `docker buildx build: …` error, sentinel 0 times in it | 34 / 34 | 0 / 0 / 0 |
| Railpack (express fixture) | OK | 106 / 106 | 0 / 0 / 0 |
| Railpack, `railway.json` builder `HEROKU` | `detect failed: railway.json: build.builder must be DOCKERFILE, RAILPACK or NIXPACKS` (non-retryable `DetectFailed` in BuildImage) | live 1 (`[clone]` only, Detect refuses before prepare) | 0 |

Seen lines (excerpts): `[clone] Cloning into '<repo>'...`; `[hint] \`MY_SECRET\` is a service variable, but builds get variables as secrets, not build args, so \`ARG MY_SECRET\` is empty. Use …`; `[build] #7 0.031 connecting with [redacted]`; `[build] #3 load build definition from railpack-plan.json`; `[push] main: digest: sha256:…`. No worker slog line in the build log. Railpack's prepare printed nothing with `--hide-pretty-plan` (no `[detect]` line in the success run). This run's BuildKit output never showed a cache mount ID (steps were cached), so Task 5 R2-6's grep found nothing to mask; masking is by construction (scrub value) and unit-tested.

Not done here (left to the Verifier): the full deploy through API + worker + Temporal with `GET /logs/deployments/<id>?sources=build` and the SSE stream over HTTP, and the `[error]` line as written by `BuildImage` (unit-tested in `TestBuildImageWritesBuildLog`; the harness calls `BuildAndPush`, not the activity).

Cleanup: `t7reg`, `t7redis` and their two anonymous volumes removed, `docker buildx rm t7builder`, the pushed image `localhost:35701/t7svc:main` removed, harness binary, fixtures and work dir deleted. cp_* containers, cp-builder and the dev DB untouched.

## Deviations

1. **Mask text**: the plan says `****`; the build log uses the build scrubber's `[redacted]` (one scrubber, one mask: Task 4 STAFF-5 carry-forward "one mask, one secret list"). userinfo in a URL is still `https://****@`.
2. **`NewRedisSink(w, deploymentID, scrub)` scrubs with its own list as defence in depth**; the main scrubbing is the builder's per-build scrubber on every line (paths, token, cache-key, secrets-hash need the builder's knowledge). The activity's list: variable values, URL credentials, and the raw repo URL only when it has credentials.
3. **Dropped-line note** text: `N build log lines dropped`; truncation: `build log truncated: more than 10000 lines`.
4. **Over-long raw lines** (> 64 KiB) are replaced as a whole (`(line longer than 64 KiB omitted)`) instead of cut, so a secret is never split before scrubbing.
5. **A failed write skips lines for 5 s** (not specified): one dead Redis costs at most one 2 s timeout per 5 s.
6. **Cancelled builds** write no `[error]` line.
7. **`[error]` for non-retryable codes outside the PROD-2 list** (`repo_unreachable`, `repo_host_forbidden`, timeouts, repo too large) is the Temporal message as is (fixed text).
8. **Minimal UI change** (accept and label the `build` source) so a dev build log is visible; the plan leaves the UI to Task 12.
9. `runtime.NewExitError` exported for fakes (no other way to build an `ExitError` with a message from another package).

## Needs CTO / Security

- **PROD-2 (Task 6 carry-forward): not implemented.** The version-pinned `RAILPACK_<PROVIDER>_VERSION` allow-list for `prepare` needs a Security ruling first (the section says so); nothing in Task 7 depends on it. Record: needs Security ruling, then a small change in `buildsecrets.go` `prepareDenied` + `TestPrepareDenied` rows.
- **SEC-5 gate lift**: build logs are refused outside `APP_ENV=development` with no override. When the FS-6 host egress firewall exists, the CTO decides how to lift it (drop the check, or an explicit acknowledgement variable such as `BUILD_LOGS_EGRESS_FIREWALL=confirmed`). Until then a production user sees no build log and no `[error]` line (failure reason only in the Temporal UI).
- **Long `[error]` line for a failed buildx step**: the retryable buildx error carries the 2,000-byte stderr tail as one line (the `[build]` lines above already hold it). Product may want a short line (`docker buildx build failed (exit status 1); see the [build] lines above.`). Kept as is (it is the same scrubbed text as the Temporal failure).
- Redis stream cap: `streamMaxLen` is 10,000 (approx); a 10,000-line build log plus container lines can trim the head before the 5-minute flush copies it to ClickHouse. Raising the cap or flushing at build end is a follow-up.

## Checks run (final)

- `go test -race -count=1` one package at a time: `internal/runtime` ok 63.6s, `internal/gitsrc` ok, `internal/worker/build` ok, `internal/config` ok, `internal/testutil` ok, `internal/logs` ok, `cmd/worker` ok, `internal/api` ok 42.6s, `internal/workflows` ok 6.1s.
- `go vet` on every touched package: clean. `golangci-lint run` on the touched packages: `0 issues.`
- `gosec -quiet -exclude=G204` on the touched packages: the local gosec cannot load type info for this Go version (export data v5) and reports one pre-existing finding (`buildsecrets.go:23` G101, the `CP_BUILD_SECRET_` env prefix, unchanged by this task).
- UI: `npm run lint` 0 errors (5 pre-existing warnings in other files), `npm run build` ok.

# Fix round 1 (CTO rulings 2026-12-30, `decisions.md` "Plan 4 Task 7 rulings")

## F1: ruling 1 (PROD-2), non-retryable `build_failed`

- `internal/worker/build/builder.go`: when the buildx step fails (and the caller's ctx is not done), `buildStepExitCode(ExitError.Stderr)` looks only at the LAST line containing `failed to solve:`; when that line matches `did not complete successfully: exit code: (\d+)` (1..255), `BuildAndPush` returns `*BuildStepFailedError{Code}` with the fixed `Error()` `build_failed: a build step exited with an error` (no stderr, no code, no cause). Only the buildx step is matched; clone, fetch, prepare, builder create and push never are. `sc.untyped` keeps the type.
- `internal/workflows/activities.go` `buildError(err, attempt)` (attempt = `activity.GetInfo(ctx).Attempt`): code 137 on attempt 1 → retryable `BuildKilled`; 137 from attempt 2 → non-retryable `BuildFailed` "build_failed: a build step was killed (out of memory?) (exit code 137)"; any other code → non-retryable `BuildFailed` "build_failed: a build step exited with an error (exit code N)". The exit code is in the Temporal message only (operator); F2's tenant sentences never carry it.
- Tests: `buildstep_test.go` (`TestBuildStepExitCode`: exit 3, 137, pull, rpc, a stderr whose final error line is a pull failure after an earlier step line → not matched, no solve line, empty; `TestBuildAndPushBuildStepFailed`: step failure typed with fixed text, pull failure and push failure untyped), `activities_test.go` `TestBuildErrorBuildStepFailed` (exit 1, wrapped, 137 attempt 1 retryable / attempt 2 non-retryable, pull/rpc/push retryable).

## F5: sink (ruling 5 lost `[error]`, STAFF-4/5/6) and the summary-mode sink

- `build.LogSink` gains `Notice(source, msg, raw)`: Infra Pilot's own `[info]`/`[hint]`/`[error]` lines. Notices bypass the 10,000-line cap (at most `32 + maxHints` per sink) and wait at most 2 s for room, outside the lock (bounded blocking enqueue, not drop-on-full). `Line` stays non-blocking tool output under the cap. `NopSink` implements both.
- `NewSummarySink` (summary mode, ruling 2): `Line` and `Notice(raw=true)` are dropped; only Infra Pilot's own lines are written. `NewRedisSink` is the full mode. (F3 wires the mode.)
- STAFF-6: when the truncation line could not be queued, it is written at `Close` next to the dropped note.
- STAFF-4: lines skipped during the post-failure backoff (and after a cancelled Close) are counted; on recovery `N build log lines lost (log store unavailable)` is written first.
- STAFF-5: the channel is never closed (a send racing `Close` cannot panic); `Close` marks closed and takes the notes under the lock, sends them outside it, signals `stop`, waits at most 10 s for the queue, then cancels the writer's context (in-flight and queued writes end at once) and waits for `drain` to finish, so nothing outlives the attempt.
- The builder's `[hint]` lines and the activity's `[error]` lines use `Notice`.
- Tests (`logsink_test.go`): `TestRedisSinkNoticeBypassesCap`, `TestRedisSinkTruncationNoteAtClose`, `TestRedisSinkLostNoteOnRecovery` (also covers the backoff: STAFF-7 deviation 5), `TestRedisSinkCloseBounded`, `TestSummarySinkDropsToolOutputAndRawHints` (a raw "warn: http://169.254.169.254 says SECRET" never reaches a summary sink, does reach a full one). Backoff and close wait are constructor options for the tests.

## F2 + F3: tenant sentences, attempts, summary mode with hint origin (rulings 2, 4, 5; PROD-1/4/5; STAFF-1)

One commit: the sentences (F2) and the summary-mode filter (F3) are the same `failureLines` code.

- **Hint origin at the source** (`hints.go`, `detect.go`, `railpack.go`, `scrub.go`): `build.Hint{Text, Raw}`. `hintFor` marks the `hints.go` constants authored, a passed-through `warn`/`error` message raw, and `hintVersion` raw unless both captures match `^[A-Za-z0-9._+~^<>=*@-]{1,64}$`; prepare's stderr tail (`prepareFailed`, no info file) is raw. `scrubber.taggedHints` keeps the origin through scrub/dedupe/caps. `DetectResult.HintRaw []bool` (`json:"-"`, parallel to `Hints`; buildInfo JSON unchanged) and `ErrDetectFailed.Raw`, with `TaggedHints()`/`Tagged()`; `failDetect(...)` = authored, `failDetectHints` = tagged. Every other hint source (settings, missing/irregular Dockerfile, `ARG K`, railpack.json not regular, missing plan secrets, `hintRailpackConfig`, the file-size hint) is authored.
- The builder writes `[hint]` lines with `Notice(..., h.Raw)`.
- **Summary mode** (`activities.go`, `cmd/worker`): the worker always wires `*logs.Redis` as `Activities.BuildLogs`; `Activities.BuildLogsFull = cfg.BuildLogs` picks `NewRedisSink` (full) or `NewSummarySink`. Every summary attempt starts with `[info] Build output is turned off on this server; only hints and the failure reason are shown.` Startup logs `build logs: full output` or `build logs: summary mode`.
- **Attempts** (ruling 5): attempts > 1 start with `[info] Attempt N of M` (`M` from `activity.GetInfo(ctx).RetryPolicy.MaximumAttempts`, `[info] Attempt N` without it). `last` = the mapped error is non-retryable, or `attempt >= M`; otherwise the `[error]` line ends with ` Retrying.`.
- **`failureLines(err, mapped, summary, last) []build.Hint`**: fixed sentences only, never a stderr tail, exit code or resolver text (constants `msg*` in `activities.go`):
  - symlink, invalid root, worker_misconfigured: unchanged Task 5 PROD-2 sentences;
  - `repo_unreachable` not found / redirect: PROD-4 sentences; NXDOMAIN and forbidden host: the one ruling-4 sentence `The repository host was not found or is not allowed. … [repo_unreachable]` (Temporal types stay `RepoUnreachable` / `RepoHostForbidden`);
  - other `gitsrc.ErrInvalid`: `The repository or branch is not valid. … [invalid_build_source]`;
  - `detect_failed`: the hints, ` [detect_failed]` on the last (PROD-5); in summary mode raw hints are dropped, and with none left `Railpack could not create a build plan for this app. [detect_failed]`;
  - timeout `[build_timeout]` (generic "the build time limit": the activity does not know `BUILD_TIMEOUT`), too large `The repository checkout is larger than 500 MiB. … [repo_too_large]`;
  - `build_failed`: `The build failed: a build step exited with an error.` + ` The [build] lines above show its output.` in full mode only; 137: `… was killed (out of memory?). [build_failed]`;
  - retryable (PROD-1): `docker push…` → `[push_failed]`, `git …` and a retryable lookup → `[clone_failed]`, anything else `The build failed on the build server. [build_failed]`.
  - A build returning `context.Canceled` writes no `[error]` line (besides ctx done).
- PROD-5 (b) (railway.json missing-Dockerfile hint ending): changed in F7 (`33c295e` (squashed into `46d7bad`)), not here. (Wording corrected in fix round 2, STAFF-R2-6.)
- Tests: `TestBuildImageWritesBuildLog` (21 rows, full and summary: raw detect hint shown in full, dropped in summary, only-raw → fixed sentence, every sentence, ` Retrying.` on retryable rows, no `exit code` / stderr / DNS server in any line), `TestBuildImageRawHintsOnlyInFullMode`, `TestBuildImageCancelledWritesNoError` (STAFF-7), `TestAttemptLineAndLastAttempt`, `TestHintOrigin` (hints_test), stderr-tail raw (detect_test), `TestBuildLogModeFollowsConfig` (cmd/worker).

## F4: ruling 3 (SEC-4) API read-side gate, and VER-1

- `internal/api`: `Deps.BuildLogsFull` (`cmd/api`: `cfg.IsDevelopment()`). Otherwise `source=build` entries are served only when the message starts with `[info] `, `[hint] ` or `[error] ` (`Server.servable`); every other build line is dropped from `getLogs` (Redis and ClickHouse results alike, after the aggregator) and from the SSE stream (the `history` event and each live `log` event). Non-build sources are untouched. `meta.count` counts what is served; ClickHouse's `totalCount` still counts all rows (accepted; only in the warm tier).
- VER-1 (`internal/logs/aggregator.go`): `Query` now applies `q.Sources` on the Redis path: with a source filter it reads the whole stream (capped at `streamMaxLen`), keeps the matching sources, then applies `limit` (oldest first, newest for `Newest`). So `?sources=build` no longer mixes container lines while the logs are hot. `search` on the Redis path is still not applied (pre-existing; the API escapes it for ILIKE): left for Task 12's toggle work, noted here.
- Tests: `api/buildlines_test.go` `TestGetLogsBuildLineGate` (Redis and ClickHouse tiers, `meta.source` asserted; summary keeps exactly `[info]`/`[hint]`/`[error]` build lines plus a stdout line that starts with `[build]`; `[errorX]` refused; development serves all), `TestStreamBuildLineGate` (history and live, production-like and development); `logs/aggregator_test.go` `TestQueryRedisFiltersSources`.

## F6: ruling 6 (Task 6 PROD-2), Railpack version names and tier 2

- `internal/worker/build/buildsecrets.go`: `railpackVersionEnv` (the 12 tier-1 names of Railpack v0.46.2: NODE, BUN, DENO, PYTHON, GO, RUBY, RUST, ELIXIR, ERLANG, JDK, GRADLE, DOTNET; no PHP), `railpackToggleEnv` (NO_SPA, PRUNE_DEPS, NODE_PLAYWRIGHT_INSTALL, PYTHON_PLAYWRIGHT_INSTALL, GLEAM_INCLUDE_SOURCE) and `RAILPACK_ANGULAR_PROJECT` join `railpackDocumentedEnv` in `railpackAllowedEnv` (exact names; a lower-case spelling stays denied). `prepareDenied` stays a name check. New `prepareValueOK(k, v)`: version `^[0-9A-Za-z^~<>=*][0-9A-Za-z.+~^<>=*_ -]{0,63}$`, booleans `^(?i:0|1|true|false)$`, Angular project `^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`; other names unchecked.
- `prepareEnv` now also returns key-only hints: a refused value → WARN (key only) + "`K` has an unsupported value; set a plain version such as 22 or 3.12."; a denied `RAILPACK_*` name → "`K` is not used here (reserved name); Railpack's build steps do not see it, Dockerfile builds and the service do." Both are authored hints (shown in summary mode), put in front of Railpack's own hints (success and detect failure).
- Tests: `TestPrepareDenied` gains every still-denied name of the ruling (paths, commands, unreviewed names, `RAILPACK_PHP_VERSION`, a lower-case spelling) and the 18 allowed names; `TestPrepareValueOK` (plain versions incl. ranges, 64 bytes; `path:/etc`, `ref:main`, `prefix:1`, `sub-1:lts`, `22/x`, `-v`, leading space, 65 bytes, empty, `@`, `$`, `\`; booleans; Angular); `TestPrepareEnvValueHints` (refused value and denied name skipped, allowed ones passed, the two hints, no value in them).
- Residual (ruling 6, SEC-Q1): the same mise version strings reach `prepare` from repo files (`engines.node`, `.nvmrc`, `.python-version`, `railpack.json`) unchecked; backlog SEC-Q1 widened (F8).

## F7: SEC-1, SEC-3, STAFF-3, STAFF-7, STAFF-9, PROD-5 (b)

- SEC-1 (`scrub.go`): multi-line values are split on `\n` and `\r` (`strings.FieldsFunc`, the stepWriter's EOL set); whitespace-only segments still skipped. Test `TestScrubberBareCRSegments` (through a stepWriter).
- SEC-3: `secretForms` adds the uppercase-hex variants of the `\uXXXX` forms (`upperHexEscapes` of `jsonASCII` and of the `QuoteToASCII` body). Test `TestScrubberUppercaseHexEscapes`.
- **Correction to sub-part B**: the `json ascii` rows of `TestScrubberASCIIEscapedForms` held the literal characters, not `\u` escapes (the escapes were decoded on the way into the file), so that row proved only the literal form. The rows now hold real backslash escapes (checked byte-wise) and pass.
- STAFF-3: new `runners_test.go` `hookRunner` wraps a runner without embedding and forwards Run, RunEnv and RunStream through one hook. `hangOnBuild`, `hangingBuild` (was `hangingBuildRunner`), `countingRunner` and `recordingRunner` use it. `countingRunner` now counts prepare (RunEnv), and `TestDetectRealRefusesSymlinkEscape` gained a control run on a clean repo that must count exactly 1 (integration tag, real Railpack: PASS). `FakeRunner` documents the trap.
- STAFF-7: `TestExecRunnerRunStreamFailingOut`, `TestExecRunnerRunStreamCancelDoesNotHang` (WaitDelay with a grandchild), `TestCloneLinesScrubbed` (the `[clone]` lines carry git's output without the token or the work dir). The cancelled-build and backoff rows are in F2/F5.
- STAFF-9: `BuildAndPush` rebuilds the scrubber right after `MkdirAll`, so the work dir's EvalSymlinks form is masked from the first clone line. `TestCloneLinesMaskResolvedWorkDir` (fails with the rebuild removed: checked).
- PROD-5 (b): the repo-file missing-Dockerfile hint ends "Add a Dockerfile there, or change build.builder in <railway.json|railway.toml>."
- SEC-2 (one writer per stream) not done (optional here, required before the gate lift).

## F8: docs (STAFF-10, rulings 2 and 5)

- `.claude/CLAUDE.md`: the Logs paragraph describes full vs summary mode, the attempt lines, fixed `[error]` sentences (no stderr tail, no exit code), `build_failed`, the cap "per attempt" with `[info]`/`[error]` outside it (STAFF-10), and the API prefix filter; `BUILD_LOGS` says off = summary mode and names the gate-lift owner and mechanism.
- `runbook/prod-compose.md`: production runs in summary mode; what users see; the API filter; where the full reason is (Temporal, worker log); the gate-lift criteria pointer.
- `backlog.md`: STAFF-7 (silent loss) note that one build reaches it, with the deferred fix; FS-6 gains the gate-lift item with criteria (a)-(e) (SEC-2 also required before the lift); PROD-F1 production part closed by summary mode; SEC-Q1 widened to repo version files; the Railpack-bump checklist re-derives the allowed `RAILPACK_*` names from `GetConfigVariable` calls.

## Fix round 1: checks

- `go test -race -count=1`, one package at a time: `internal/runtime` ok 72.3s, `internal/worker/build` ok, `internal/logs` ok, `internal/testutil` ok, `cmd/worker` ok, `internal/api` ok 41.0s, `internal/workflows` ok. `-tags integration` `TestDetectReal*` with Railpack 0.46.2: ok (incl. the STAFF-3 control).
- `go vet` on the touched packages (plus `cmd/api`): clean. `golangci-lint run` on them: `0 issues.`
- UI not touched in this round.

# Fix round 2 (reviews `task-7-round2-security.md` 8b6b89d (squashed into 46d7bad), `task-7-round2-staff-verifier.md` dde7a3c (squashed into 46d7bad))

## STAFF-R2-1: one sink per attempt

- `BuildImage` built a full `RedisSink` first and replaced it in summary mode without closing it, so every summary attempt leaked a `drain` goroutine, its context and a 1,024-slot channel. It now creates exactly one sink (`if/else`).
- Test `TestBuildImageLeavesNoSinkGoroutine` (counts `(*RedisSink).drain` goroutines over 5 attempts, both modes): failed with 5 left in summary mode before the fix, passes after.

## SEC-R2-1: bounded `?sources=` scan of the Redis tier, and a getLogs rate limit

- Choice: (a) paged scan with a budget, not (b) a separate `logs:<id>:build` stream key. (b) would touch the writer, the flush loop and cursors, `ActiveStreams`, the SSE relay (two channels) and the TTL handling, and needs a migration story for hot streams; (a) is local to `Aggregator.Query` plus one Redis read method and keeps every other path as it is.
- `internal/logs/aggregator.go` `scanHotSources`: with a source filter, the Redis tier is read in pages of `min(limit, 200)` through `ReadAfter` (oldest first) or the new `ReadBefore` (newest first, for `Newest`), keeping matching sources. The scan stops at `limit` matches, or after 2,000 entries, or after 8 MiB of messages, whichever comes first, and returns what it found. The worst case per request is now about 8 MiB plus one page, down from a whole stream (~160 MiB). Without a filter the old bounded `Read`/`ReadLatest(limit)` path is unchanged.
- `internal/logs/redis.go` `ReadBefore(ctx, id, beforeID, count)` (`XREVRANGE` with an exclusive end, oldest first in the result); `HotStore` gains it.
- `internal/api`: `GET /logs/deployments/{id}` gets its own per-client bucket (`logsLimit`: burst 30, 1 token per 500 ms = 120/min; 429 with `Retry-After`), like the stream bucket and separate from it and from the auth buckets.
- Tests: `TestQueryRedisSourcesScanIsBounded` (10,000 non-matching entries: at most 2,000 read, both directions; 16 KiB entries stop at the byte budget; matches stop the scan at `limit` within one page), `TestQueryRedisFiltersSources` still passes, `TestReadAfterAndFlushCursor` covers the real `ReadBefore` (testcontainers Redis), `TestGetLogsRateLimited`.

## SEC-R2-2: version-hint rules anchored

- `hints.go`: the three `versionRules` are anchored at the message start and run against the first line only; rule 1 (`failed to resolve version A of B`) must be the whole line. A version phrase inside Railpack's wrapped mise error (or on a later line) no longer mints an authored hint; such a message falls through to the raw pass-through (summary mode drops it).
- Tests (`TestHintOrigin`): "framed tail" and "second line" rows are raw; the round-2 probe (`failed to get latest version … x.y: failed to run mise command … failed to resolve version <hex> of AKIA…`) yields exactly `hintVersion("node", "x.y")` with nothing from the tail.

## STAFF-R2-2: unsupported-value hint per kind

- `hintUnsupportedValue`: versions "set a plain version such as 22 or 3.12."; toggles "use true or false (or 1 or 0)."; `RAILPACK_ANGULAR_PROJECT` "use the project name from angular.json.". Key-only as before. Test `TestHintUnsupportedValueEndings`.

## STAFF-R2-4 / SEC-R2-3: the sink's own notes are `[info]` lines

- `logsink.go`: `[info] build log truncated: more than 10000 lines`, `[info] N build log lines dropped`, `[info] N build log lines lost (log store unavailable)`. They hold counts only (no tenant text), so summary mode and the API's prefix filter now show them (in summary mode they explain a missing `[error]` after a Redis failure). Tests: `TestSummarySinkWritesItsNotes`; the dropped-note test reads the new prefix.
- Residual for Task 12 (SEC-R2-3, info): outside development `meta.totalCount` (ClickHouse tier) counts build rows the prefix filter drops, and `hasMore` can stay true while later pages are filtered empty. If Task 12 pages on `hasMore`, count served rows or push the prefix filter into the ClickHouse `WHERE`. Recorded in backlog.md for Task 12.

## STAFF-R2-5, STAFF-R2-3, STAFF-R2-6: comment and record

- STAFF-R2-5: `buildError`'s doc comment moved back above `buildError` (it had merged into `attemptLine`'s).
- STAFF-R2-3, **deviation recorded**: ruling 2 says a `hintVersion` whose captures are not plain is replaced by `hintNoPlan`. The code instead marks that hint raw. Effect: in summary mode it is dropped (a successful build shows no hint for it; a detect failure with only raw hints shows the fixed `Railpack could not create a build plan for this app. [detect_failed]`, i.e. `hintNoPlan` plus the tag); in full mode (development) the raw text is shown, which is more useful there. Fail-closed and security-equivalent for every surface that summary mode governs. Kept as is.
- STAFF-R2-6: the F2 section's PROD-5 (b) sentence now says it changed in F7.
- Not acted on (Staff "no action"): `buildinfo.go`'s trimmed hints keep a stale `HintRaw` (fail-closed, stored form only, Task 11 filters); SEC-2 still open (required before the gate lift); `search` on the Redis tier (backlog, Task 12).

## Fix round 2: checks

- `go test -race -count=1`, one package at a time: `internal/worker/build` ok, `internal/logs` ok, `internal/api` ok 40.8s, `internal/workflows` ok. `go vet`: clean. `golangci-lint`: one staticcheck QF1008 (`e.Entry.Source` → `e.Source` in `scanHotSources`) fixed, then `0 issues.`

# Fix round 3 (review `task-7-round3.md` c01621a (squashed into 46d7bad))

## SEC-R3-1: fixed scan page

- `scanHotSources` pages by a fixed `hotScanPage` (200), no longer `min(limit, 200)`: `limit=1` with no match costs at most 10 Redis calls instead of 2,000. The over-read is at most one page; the byte budget still bounds it. Test: `TestQueryRedisSourcesScanIsBounded` asserts the call count for `limit=1`, both directions (failed before: 2,000 calls).

## STAFF-R3-2: newest-first scan across pages

- `TestQueryRedisSourcesNewestAcrossPages`: 700 entries, every other one `build`, `Newest`, `limit=250`: the result must be exactly the newest 250 build messages in stream order (spans three 200-entry pages). Mutation M1 (backward cursor `batch[len(batch)-1].ID`) applied: the test FAILS; reverted (no diff).

## STAFF-R3-1: a partial Redis source scan is completed from ClickHouse

- Choice (orchestrator decision, option ii): when `scanHotSources` did not fill `limit` (it stopped on its 2,000-entry / 8 MiB budget, or the hot stream ended), `Aggregator.Query` queries ClickHouse with the same `Query` (`source IN …` is a `WHERE` there) and merges with the Redis part through `mergeTiers` (dedupe on timestamp + message, newest `limit`), returning `source: "clickhouse"` with `totalCount`, exactly like the unfiltered path's merge. A scan that filled `limit` still answers from Redis with no ClickHouse call. An empty hot stream falls through to the existing ClickHouse path.
- When ClickHouse fails (query or count), the Redis part is returned with the new `Result.Truncated`, and the API sets `meta.hasMore=true`: never a false "complete" (a WARN goes to the API log).
- Residual: lines that are in Redis past the scan budget and not yet flushed (under 5 minutes old) are in neither part; the merge result then has fewer lines, and `totalCount` (all rows of the deployment in ClickHouse) usually makes `hasMore` true. Acceptable until the build-end flush (gate-lift criterion (d)).
- Tests: `TestQueryRedisSourcesFallsBackToClickHouse` ((a) 2,500 build lines then the app's stdout: `?sources=stdout,stderr` comes back from ClickHouse with the stdout line and the sources passed through; (b) a noisy app trimmed the build lines: `?sources=build` returns ClickHouse's build lines; a filled scan makes no ClickHouse query; ClickHouse down → Redis part with `Truncated`), `TestGetLogsPartialScanHasMore` (API `hasMore=true`). `TestQueryRedisSourcesScanIsBounded` now accepts the ClickHouse answer for its no-match case.

## STAFF-R3-3 and INFO-R3-1

- STAFF-R3-3: `mergeTiers`' doc comment is back above `func mergeTiers` (moved in `886f502` (squashed into `46d7bad`)); the `hotScan*` const block keeps its own comment.
- INFO-R3-1: `backlog.md` (Task 12 line): `after`/`before`/`search` are not applied on the Redis tier; a Task 12 prerequisite if the UI exposes them.

## Fix round 3: checks

- `go test -race -count=1`: `internal/logs` ok 13.5s (incl. the real-Redis test), `internal/api` ok 41.1s. `go vet` clean; `golangci-lint` `0 issues.`
