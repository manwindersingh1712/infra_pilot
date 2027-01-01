# Plan 4 Task 7 (Live build logs): Security review

Reviewer: Security. Scope: `c35b455` (squashed into `46d7bad`), `3bf0b49` (squashed into `46d7bad`), `3df47e5` (squashed into `46d7bad`), `ea29f25` (squashed into `46d7bad`) (records `5c83a33` (squashed into `46d7bad`), `886120e` (squashed into `46d7bad`)). Brief: `docs/superpowers/agents/security.md`.

## Tools

- `govulncheck ./...` (180 s limit): `No vulnerabilities found.` exit 0.
- `gosec -quiet` on the touched packages (`internal/worker/build`, `internal/runtime`, `internal/workflows`, `internal/config`, `internal/api`, `cmd/worker`, `internal/gitsrc`): 5 issues, none new in kind:
  - G204 `internal/runtime/exec.go:95`, `:123`, `:166` (new: `RunStream`), `internal/runtime/logstream.go:65`: the runner package is the one allowed place to exec (CLAUDE.md conventions); argv lists, no shell; `name` is always a constant from callers. False positive by design.
  - G101 `internal/worker/build/buildsecrets.go:23`: the `CP_BUILD_SECRET_` env-name prefix, not a credential; pre-existing.
- `gitleaks detect --log-opts="c35b455^..886120e"` (squashed into 46d7bad): 1 hit, `generic-api-key` at `internal/worker/build/scrub_test.go:123` (`3bf0b49` (squashed into `46d7bad`)): the fake test values `tok-123456789` / `qtok-98765432` in `TestURLSecretsFromGitsrc`. False positive (test fixture, not a real token).
- `cp-ui/package.json` unchanged: no `npm audit` needed.

Throwaway probe tests (written into `internal/worker/build/`, run with `-run`, deleted straight after; none committed) confirmed SEC-1, SEC-2 and SEC-3 below.

## What was checked and holds

- **Gate (SEC-5).** `BUILD_LOGS` defaults to `appEnv == "development"` and `BUILD_LOGS=true` with any other mode is a config error (`config.go:286`, `:314`). `appEnv` is `oneOf(development, production)`, so no third value (staging, typo) can slip through; whitespace variants are refused, not treated as development. With the flag off, `buildLogSink` returns nil, `Activities.BuildLogs` is nil, `BuildImage` hands the builder a `NopSink` and writes no `[error]` line (`activities.go:250-270`). `NewRedisSink` has no other caller. The prod compose sets `APP_ENV=production` on the API and the worker. The NODE_ENV fallback can turn it on (`NODE_ENV=development`, no `APP_ENV`), with the existing WARN; same class as every other dev switch. See SEC-4 for the split-process case.
- **Worker env.** `RunStream` uses `baseEnv(os.Environ())` + `envList(env)` for non-git commands and `gitEnv` (refusing extra env) for git (`exec.go:165-189`), identical to `RunEnv`/`Run`. `RAILPACK_GITHUB_TOKEN` reaches only `railpack prepare` as `GITHUB_TOKEN`; `GITHUB_TOKEN`, `MISE_*`, `RAILPACK_VERBOSE`, `GIT_*` user variables stay denied for prepare.
- **One scrubber per build.** `BuildAndPush` builds `sc` before any output (`builder.go:612`), with the token, every variable value in all `secretForms`, the repo URL credentials, the cache-key and the worker paths; it is rebuilt with the secrets-hash before buildx (`:658`). The step writers hold `&sc`, so they see the rebuilt scrubber; the `[build]` writer is created after the rebuild. The secrets-hash cannot appear before it is computed. `RedisSink` scrubs every line again with the activity's list (defence in depth).
- **Chunking within one stream.** `stepWriter` buffers to EOL and scrubs whole lines, so pipe-chunk boundaries never split a value. A raw line over 64 KiB is dropped whole (`omittedLine`), never cut before scrubbing; the 8 KiB cut happens after scrubbing on a rune boundary. Control characters and ESC become spaces after replacement; invalid UTF-8 is repaired. Blank lines skipped.
- **Errors / typed-error loss.** The deferred `sc.untyped` (`builder.go:597-601`) scrubs every error except the typed ones; I compared its list with `buildError`: every pass-through type is either mapped to fixed text by `buildError` (`ErrInvalid` family, host forbidden, unreachable, detect failed with pre-scrubbed hints, worker misconfigured, timeout, too large) or has a fixed `Error()` with no `Unwrap` (`*gitsrc.ResolveError`: "could not resolve the repository host"; Temporal serialises no cause). Context errors pass through only when the activity's ctx is done, and then no `[error]` line is written. Every sub-context timeout (git step, prepare, buildx, push) is turned into fixed text before return, so a raw `ExitError` wrapping `DeadlineExceeded` never passes `untyped`. `ExitError.Stderr`/`msg` carry raw stderr, but every path to a tenant-visible place or to Temporal goes through `sc.err`/`sc.text` (buildx, push, builder create) or `gitFailure` → `b.fail` → `untyped` (git), or `prepareFailed` (`sc.text` before the cut).
- **gitUnreachableReason.** Output is one of three fixed reasons; git's words never reach the message. A hostile git server can only force a non-retryable failure of its own repo.
- **Worker log lines.** No `b.Log` line is copied to the sink; refused host / failed lookup / NXDOMAIN write no build line and the resolver error (DNS server) stays in the worker log (`builder.go:331`), test-covered.
- **API.** `?sources=build` only extends the whitelist; `getLogs` and `streamTicket` run `ownedDeployment` first (404 for foreign/soft-deleted); the SSE ticket flow is unchanged.
- **UI.** `LogViewer` renders `message` as React text; no `dangerouslySetInnerHTML`/`innerHTML` anywhere in `cp-ui/src`; no ANSI parsing (the scrubber already turns ESC into a space).
- **DoS.** Per build attempt at most 10,000 lines of at most 8 KiB, an async 1,024-slot queue, each write bounded by 2 s, 5 s backoff after a failure, `Close` bounded by 10 s; `Line` never blocks. This is tighter than the container log path (16 KiB lines, no line cap), and the Redis stream keeps `MaxLen 10000` approx with a 10-minute TTL. No new amplification.
- **ARG hints** read the Dockerfile through the `os.Root` (Lstat regular, 1 MiB scan) and name only keys that are the service's own variable names.

## Findings

```
[SEC-1] severity: low
where: control-plane-go/internal/worker/build/scrub.go:116-123 vs control-plane-go/internal/worker/build/logsink.go:199-206
problem: stepWriter ends a line at "\r" as well as "\n", but secretForms splits a
  multi-line value on "\n" only (then trims one trailing "\r"). A value with a bare
  CR ("abcdefghij\rklmnopqrst") gets no per-segment forms, so when a build step prints
  it, each segment lands on its own build-log line unmasked.
evidence: probe test, newScrubber([]{"abcdefghij\rklmnopqrst"}) + stepWriter, input
  "x abcdefghij\rklmnopqrst\n" -> ["[build] x abcdefghij" "[build] klmnopqrst"].
  (The error path is fine: there the whole value is matched before CR becomes a space.)
fix: split the value for per-line forms on the same EOL set as stepWriter
  (strings.FieldsFunc(v, func(r rune) bool { return r == '\n' || r == '\r' })), skip
  whitespace-only segments as today; one scrub_test row with a bare-CR value through a
  stepWriter.
```

```
[SEC-2] severity: low
where: control-plane-go/internal/runtime/exec.go:185-188 (RunStream: stdout and stderr into one syncWriter -> one stepWriter)
problem: stdout and stderr share one line buffer. If the process writes a partial line
  on one stream and then a line on the other, the two are glued: a value printed across
  that boundary is split over two build-log lines and neither part matches a form.
evidence: probe test: Write("#7 SUPERSEC"), Write("#8 progress\n"), Write("RETVALUE\n")
  with secret SUPERSECRETVALUE -> ["[build] #7 SUPERSEC#8 progress" "[build] RETVALUE"].
  Practical reach is small: tenant build output reaches us only through buildx's stderr
  (BuildKit writes whole lines there), git and railpack write to stderr only; docker push
  is the one step with both streams, and it prints no secret.
fix: give RunStream's caller one writer per stream (e.g. RunStream(ctx, dir, env, stdout,
  stderr io.Writer, ...) or have Builder.stream wrap `out` so stdout and stderr each get
  their own stepWriter with the same prefix). Not blocking.
```

```
[SEC-3] severity: low
where: control-plane-go/internal/worker/build/scrub.go:113, :133-168 (jsonASCII), strconv.QuoteToASCII
problem: the ASCII-escaped forms of a non-ASCII value are generated with lowercase hex
  only. Encoders that escape with uppercase hex (Jackson ESCAPE_NON_ASCII, several Java
  and .NET serializers, `printf '\u%04X'`) print a form no replacer pair matches.
evidence: probe test: secret "pässwörd-12345", text `pässwörd-12345` -> unchanged
  (lowercase `pässwörd-12345` is masked).
fix: add the uppercase-hex variant of jsonASCII (and of the QuoteToASCII form when it
  differs) to secretForms; one scrub_test row. Only non-ASCII values are affected.
```

```
[SEC-4] severity: low
where: control-plane-go/internal/config/config.go:286, :314; control-plane-go/cmd/worker/startup.go:283-290; control-plane-go/internal/api/logs.go:30
problem: the SEC-5 gate is enforced by the worker's own APP_ENV only. A deployment that
  runs the API with APP_ENV=production but the worker with APP_ENV=development (separate
  host, stale .env, or the NODE_ENV fallback on the worker alone) writes build logs and the
  production API serves them to tenants, which is exactly what SEC-5 forbids until FS-6.
  The prod compose sets both to production, so the shipped topology is safe.
evidence: the API accepts and returns source "build" regardless of its own AppEnv;
  nothing ties the two processes' modes together.
fix: defence in depth on the read side: when the API's AppEnv is not development, drop
  `build` from validSources and filter source=build entries out of getLogs and the SSE
  relay (or add a matching API flag that defaults off in production). Lift together with
  the worker gate (needs-CTO item). Alternatively a startup WARN in the worker when
  BuildLogs is on and SERVICE_BASE_DOMAIN is not localhost.
```

```
[SEC-5] severity: info (for the gate lift and Task 12)
where: control-plane-go/internal/workflows/activities.go:309-320 (repo_host_forbidden vs repo_unreachable: repository host not found)
problem: once the [error] line is tenant-visible, the two fixed texts tell a tenant whether
  a name exists in the worker's resolver: NXDOMAIN -> "repository host not found", a name
  that resolves to a private address -> "repository host is not allowed". With a
  split-horizon resolver this enumerates internal host names (no address is shown).
  Today it is readable only in development (gate) and in the Temporal UI; in production
  this task actually removes the old timing oracle (NXDOMAIN used to retry for minutes,
  now both fail at once).
fix: decide at the gate lift whether to merge the two user-facing texts (e.g. "repository
  host not found or not allowed") while keeping the distinct Temporal types for operators.
```

```
[SEC-6] severity: info (residuals, document in the Task 12 help text)
where: control-plane-go/internal/worker/build/scrub.go:28, :87-126
problem: accepted residuals of masking the tenant's own values in their own build log:
  values or multi-line segments under 8 bytes (e.g. a PEM's short last line), and forms
  the scrubber does not derive (base64, URL-encoding, hex of a value; a repo-URL query
  token under 8 bytes, which gitsrc.Scrub would mask at 3+). The threat is accidental
  exposure (screenshots, shared logs), not a cross-tenant leak: only the owner can read
  the log, and worker secrets (token, keys, worker env) never enter BuildKit, whose output
  is the only tenant-controlled text.
fix: none required now; say it in the Task 12 help text (as SEC-1 of Task 6 already asks
  for the 8-byte rule).
```

Note (not a security finding, for Product/Staff): `RedisSink.Line` returns early once `truncated` is set (`logsink.go:88`), and a full queue drops lines, so after a 10,000-line flood or a burst the final `[error]` line is lost. Consider reserving room for `[error]` lines (bypass the line cap for a small number of `[error]` lines, and send them with a bounded blocking enqueue).

## Carry-forwards

- SEC-1 and SEC-3: small, test-first fixes in `scrub.go`; can go into the Task 7 fix round or Task 12.
- SEC-2: optional refactor of `RunStream` to one writer per stream.
- SEC-4: read-side gate in the API before any deployment that splits the API and worker hosts; must be lifted together with the worker gate (CTO).
- SEC-5: decision at the FS-6 gate lift.
- PROD-2 (`RAILPACK_<PROVIDER>_VERSION` allow-list) still awaits a Security ruling; not reviewed here (no code in this task).

RESULT: FINDINGS (critical 0, high 0, medium 0, low 4, info 2)
