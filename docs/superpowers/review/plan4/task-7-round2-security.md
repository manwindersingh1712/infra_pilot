# Plan 4 Task 7 (Live build logs): Security review, round 2

Reviewer: Security. Scope: fix round 1, `c3795ac` (squashed into `46d7bad`), `40b04ba` (squashed into `46d7bad`), `605b972` (squashed into `46d7bad`), `1bb491e` (squashed into `46d7bad`), `194dcd6` (squashed into `46d7bad`), `33c295e` (squashed into `46d7bad`) (docs `b8a80b9` (squashed into `46d7bad`), `6a506be` (squashed into `46d7bad`)), against the CTO rulings "2026-12-30 Plan 4 Task 7 rulings (CTO)" in `decisions.md` and round 1 (`task-7-security.md`). Brief: `docs/superpowers/agents/security.md`.

## Tools

- `govulncheck ./...` (180 s limit): `No vulnerabilities found.` exit 0.
- `gosec -quiet` on `internal/worker/build`, `internal/api`, `internal/workflows`, `internal/logs`, `cmd/worker`, `cmd/api`: 1 issue, G101 `internal/worker/build/buildsecrets.go:23` (the `CP_BUILD_SECRET_` env-name prefix, not a credential; pre-existing, explained in round 1). `internal/runtime` changed only in tests this round.
- `gitleaks detect --log-opts="c3795ac^..6a506be"` (squashed into 46d7bad): 8 commits, no leaks found.
- `cp-ui/package.json` unchanged: no `npm audit`.
- Focused tests, `-short`, no Docker: `internal/worker/build` (Scrubber, Hint, RedisSink, SummarySink, PrepareDenied, PrepareValueOK, PrepareEnvValueHints, BuildStep), `internal/workflows` (`TestBuildImageWritesBuildLog`, `TestBuildErrorBuildStepFailed`, AttemptLine), `internal/logs` (`TestQueryRedisFiltersSources`): all ok. `TestGetLogsBuildLineGate`, `TestStreamBuildLineGate` and `TestBuildImageRawHintsOnlyInFullMode` skip under `-short` (they need Postgres); I relied on the Engineer's recorded `-race` run for them and read their code.
- One throwaway probe test in `internal/worker/build` (run with `-run`, deleted straight after, nothing committed) confirmed SEC-R2-2.

## Round-1 findings

- **SEC-1 fixed.** `secretForms` splits multi-line values with `strings.FieldsFunc` on `\n` and `\r` (the stepWriter's EOL set); `TestScrubberBareCRSegments` goes through a stepWriter. Passes.
- **SEC-3 fixed.** `upperHexEscapes` adds the upper-case `\uXXXX` / `\UXXXXXXXX` / `\xXX` variants of the `jsonASCII` and `QuoteToASCII` forms; `TestScrubberUppercaseHexEscapes` passes. The correction to the old `json ascii` rows (they held decoded characters) is real: the rows now hold backslash escapes.
- **SEC-4 fixed (ruling 3).** `Server.servable` / `servableEntries` (`internal/api/logs.go`), with `BuildLogsFull = cfg.IsDevelopment()` in `cmd/api`. It is applied after the aggregator in `getLogs` (so on both the Redis and the ClickHouse result), on the SSE `history` event and on every live `log` event (`stream.go`). There is no other API path that serves `logs.Entry` (grep: `Logs.Query` only in `getLogs` and `streamLogs`, `Live.Subscribe` only in `streamLogs`).
- **SEC-2** not done (one writer per stream): optional in this round per the rulings, required before the gate lift. It stays on the FS-6 gate-lift list.
- **SEC-5 fixed (ruling 4).** `failureLines` maps `gitsrc.ErrHostForbidden` and `ResolveError.NotFound` to the one sentence `msgRepoHost`; Temporal keeps `RepoUnreachable` / `RepoHostForbidden`. A retryable lookup (SERVFAIL, timeout) maps to `msgCloneFailed`, with no resolver text and no address. The timing residual is accepted in ruling 4.
- **SEC-6**: Task 12 help text, unchanged.

## Look-hard items

### Summary mode: can raw text reach a summary `[info]`/`[hint]`/`[error]` line?

I traced every `Notice` call (`builder.go:691`, `activities.go:272/275/292`) and every hint source:

- `[info]`: `attemptLine` (two integers from Temporal's `ActivityInfo`) and the fixed `msgSummaryMode`. Clean.
- `[error]`: `failureLines` returns only `msg*` constants, plus three formatted ones: `InvalidRootError.Reason` (a fixed string at `detect.go:200`, or `svcconfig.FieldError.Reason`, a validator sentence about the tenant's own setting), `RepoTooLargeError.Error()` (a number from config), and `detectFailedLines`. The retryable fallback only uses `strings.HasPrefix(err.Error(), "docker push" | "git ")` to *choose* a fixed sentence; the text itself is never copied. No stderr tail, no exit code, no resolver error or address reaches any of them. `outputError(... "info" ...)` (an unreadable info file) is not an `*ErrDetectFailed`, so it gets `msgBuildServer`.
- `[hint]` / `detect_failed`: the origin bit is set at the source and kept through `scrubber.taggedHints` (dedupe keeps the first occurrence's flag), `ErrDetectFailed.Raw`, `DetectResult.HintRaw`, the "prepend settings hints" merge in `Detect` and `prepareEnv`'s key-only hints. Raw: `hintFor`'s `warn`/`error` pass-through, a `hintVersion` whose captures are not plain, and `prepareFailed`'s stderr tail (with no info file). Dropped twice in summary mode: `detectFailedLines` filters them, and `RedisSink.Notice` drops `raw && summary` anyway. The authored hints that carry text from outside Infra Pilot carry only the tenant's own repo or settings content (Dockerfile path, `ARG` keys that are the service's own variable names, `railpack.json` secret ids, repo-config file/key names, `RAILPACK_*` keys restricted to `[A-Za-z0-9_+-]`). The rulings accept that, and none of it comes from the network.
- Line output (`[clone]`/`[detect]`/`[build]`/`[push]`): `RedisSink.Line` returns before the lock when `summary` is set. `summary` is immutable after construction.
- `hintFor`'s constant rules (`no start command` and the others) map any message containing the phrase to a fixed sentence. That is a choice among three constants per log entry, a few bits at most, and acceptable.
- **Exception: `hintVersion`, see SEC-R2-2.** The plain-charset check is applied to the captures, but the regexes are not anchored, so they match anywhere inside a longer Railpack message.

### API prefix filter: can tenant text forge the prefix?

No. Every tool-output line is built by `stepWriter.flush` as `w.prefix + " " + line` with a fixed prefix (`[clone]`, `[detect]`, `[build]`, `[push]`). The only other `Line` text is the sink's own truncation, dropped and lost notes, which have no bracket prefix. So a tenant step that prints `[error] ...` lands as `[build] ... [error] ...` and is refused. `[info] ` / `[hint] ` / `[error] ` are prepended only in `Notice` callers. The `RedisSink` scrubs the whole message, prefix included, with the activity's list. A tenant variable whose value is `[build] ` (8 bytes, so it is masked) turns the line into `[redacted] ...`, which is still refused. The mask is `[redacted]`, not an allowed prefix. The check is exact: `e.Source != "build"` and `strings.HasPrefix` with the trailing space, so `[errorX]` and `[ERROR] ` are refused (and tested). The source field is set by the worker only, never by tenant text. Container lines (`stdout`/`stderr`/`system`) are untouched.

### `totalCount`

ClickHouse's `totalCount` (and `hasMore`) still counts filtered-out build rows (SEC-R2-3, info). With the shipped topology (summary worker behind a production API) every build row in storage is either an Infra Pilot line, which is served, or a loss/dropped/truncated note, so the count reveals nothing the tenant could steer. With a misconfigured full-mode worker it becomes a line-count channel, but that is strictly smaller than ruling 3's accepted residual (raw `[hint]` lines pass the prefix filter in that topology).

### Exit code

`BuildStepFailedError{Code}` has a fixed `Error()` with no code and no cause. `sc.untyped` keeps the type. `buildError` puts the code only into the Temporal `ApplicationError` message. `MarkFailed` takes only the deployment ID, so no error text reaches the `Deployment` row or the API. `failureLines` uses the code only to choose between `msgBuildKilled` and `msgBuildStepFailed[Log]` (137 vs other, the one extra bit ruling 1 accepts). The 137 retry also shows as an `[info] Attempt 2 of N` line, which is the same bit. Only the buildx step is parsed (`builder.go:736`), and only the last `failed to solve:` line counts.

### `prepareValueOK` vs mise version specs (SEC-Q1)

The version regex `^[0-9A-Za-z^~<>=*][0-9A-Za-z.+~^<>=*_ -]{0,63}$` is anchored, refuses `:` (every mise `path:`/`ref:`/`prefix:`/`sub-N:` form and every backend spec `asdf:`/`vfox:`/`ubi:`), `/`, `@`, `\`, `$`, and a leading `-` or space. The boolean regex `^(?i:0|1|true|false)$` is anchored around the whole alternation (correct), and so is the Angular one. Names are exact and case-sensitive (`prepareDenied` refuses a lower-case `railpack_*` spelling). The value goes to `prepare` through the process env (argv carries `--env K` only), with no shell. Spaces, `<>` and `*` only matter inside a shell, and that shell is the BuildKit build that the tenant already controls. Hints are key-only (`TestPrepareEnvValueHints`). As ruling 6 records, this is parity only: the same strings arrive unchecked from `engines.node`, `.nvmrc`, `.python-version` and `railpack.json`. SEC-Q1 covers that, and it also covers SEC-R2-2's precondition.

### RedisSink Notice/Close races

- The channel is never closed, so a `send` racing `Close` cannot panic. The worst case is one line lost after a wait of up to 2 s, counted in `dropped`.
- `mu` guards every counter. `drain` touches only locals, `s.ctx` and `s.w`. `Close` takes its notes under the lock and sends them outside it, then waits for `done` for at most `closeWait`, then cancels and waits for `done` again, so `drain` cannot outlive `Close`. It is idempotent.
- In practice `Notice` and `Close` run on the activity goroutine (the builder runs synchronously inside the activity, and `Close` is deferred), and `RunStream` serialises the stepWriter. A Notice that passes the `closed` check just before `Close` can block for at most 2 s.
- `maxNotices = 32 + maxHints` bounds the bypass of the line cap.

No data race found by reading. The Engineer's `-race` run of the package passed.

## Findings

```
[SEC-R2-1] severity: medium
where: control-plane-go/internal/logs/aggregator.go:64-71 (VER-1), control-plane-go/internal/logs/redis.go:68-91
problem: with any ?sources= filter, the Redis tier now reads the whole stream
  (count = streamMaxLen = 10,000, and approximate trimming can keep more) on every
  GET /logs/deployments/:id, then filters and cuts to `limit`. A container line is
  up to 16 KiB (runtime maxLogLine), so one request can pull about 160 MiB from Redis
  and decode it into the API's memory. Before this commit the read was bounded by
  `limit` (at most 1000, about 16 MiB). getLogs is not rate limited (only auth,
  refresh and the stream routes are). One tenant whose app prints long lines can
  fill its stream in seconds and then send concurrent ?sources=stdout requests,
  exhausting the shared API's (and Redis's output buffers') memory for every tenant.
  The UI's build tab (Task 12) will send ?sources=build on every load or poll, so this
  is also the normal path.
evidence: aggregator.go: `count := int64(q.Limit); if len(q.Sources) > 0 { count = streamMaxLen }`
  -> readHot -> XRangeN/XRevRangeN(key, ..., 10000); logstream.go:22 `maxLogLine = 16 << 10`.
fix (any one): (a) scan in pages of `limit` (XRANGE/XREVRANGE with an exclusive
  cursor) until `limit` matches are found or a scan budget is used up (e.g. 2,000
  entries or 8 MiB), and return what was found; (b) write build lines to their own
  stream key (`logs:<id>:build`), so ?sources=build reads only build lines, and
  keep the old bounded read for the container sources; (c) at least a per-user rate
  limit on getLogs. Add a test that a ?sources= query never reads more than the budget.
```

```
[SEC-R2-2] severity: low
where: control-plane-go/internal/worker/build/hints.go:37-41 (versionRules), :97-104 (hintFor)
problem: the version rules are not anchored, and FindStringSubmatch runs on the whole
  Railpack message. Railpack wraps mise's error into the same message
  ("failed to get latest version for package `%s` after trying versions: %s: %w",
  with %w = "failed to run mise command '%s': %w"). If anything inside that tail
  contains "failed to resolve version A of B", rule 1 matches there first and mints
  an AUTHORED hint carrying A and B (each up to 64 chars of [A-Za-z0-9._+~^<>=*@-],
  enough for hex or base32 data) that summary mode shows. The plain-charset check
  limits the alphabet but not the origin. The precondition is attacker-framed text in
  mise's output, i.e. code running in `prepare` (a mise asdf:/vfox: plugin via a repo
  version file: SEC-Q1). With that, the attacker already has code on the worker host,
  so the marginal channel is small. But ruling 2's premise "only text Infra Pilot
  matched" does not hold for this rule as written.
evidence: probe: hintFor({Level:"error", Msg:"failed to get latest version for package `node`
  after trying versions: x.y: failed to run mise command '...': stderr: failed to resolve
  version 6d657461646174612d736563726574 of AKIAEXAMPLE0123456789"})
  -> raw=false, "Requested AKIAEXAMPLE0123456789 6d657461646174612d736563726574 is not available; ..."
fix: anchor each rule at the start of the message (`^failed to resolve version (\S+) of (\S+)$`
  or `...(\S+)(?::|$)`, `^package ...`, `^failed to get latest version ...`), and match only the
  first line. Alternatively, mark the hint raw when the match does not start at offset 0.
  Add a hints_test row with the embedded-tail message above (expect raw, or no version hint).
```

```
[SEC-R2-3] severity: info
where: control-plane-go/internal/api/logs.go:200-203 (meta.totalCount / hasMore), stream.go:253 (streamMeta.TotalCount)
problem: totalCount counts warm rows before the build-line filter. In the shipped
  topology it is harmless (see above); in the misconfigured split topology it is a
  log2(n)-bit line-count channel, inside ruling 3's accepted residual. Separately (for
  Product/Staff, not security): outside development hasMore can stay true while every
  further page is filtered empty, and the sink's own "N build log lines
  dropped/lost/truncated" notes have no [info] prefix, so production never shows them.
fix: none required before the gate lift; when it is lifted the filter goes away. If
  Task 12 pages on hasMore, count served rows (or push the prefix filter into the
  ClickHouse WHERE), and consider "[info] " on the sink's notes.
```

Note for Product (not a security finding): `hintUnsupportedValue` says "set a plain version such as 22 or 3.12" for the tier-2 booleans and `RAILPACK_ANGULAR_PROJECT` as well.

## Verdict

The rulings are implemented as written. Summary mode carries the hint origin from the source (not by guessing at prefixes) and drops raw text twice. The API's prefix filter cannot be forged by tenant output, because the sink adds the fixed tool prefix to every output line. The exit code stays operator-only. The tier-1/2 value checks refuse every mise spec form that needs `:`, `/` or `@`. SEC-1, SEC-3 and SEC-4 of round 1 are fixed, and SEC-5 is merged as ruled. SEC-2 stays open as ruled (required before the gate lift).

SEC-R2-1 (an unbounded Redis read on `?sources=`, which VER-1 introduced) should be fixed before Task 12 makes `?sources=build` the UI's normal path; it is a small change. SEC-R2-2 is a one-line anchoring fix with a test row and can go into the same fix round. Neither opens a cross-tenant read.

RESULT: FINDINGS (critical 0, high 0, medium 1, low 1, info 1)
