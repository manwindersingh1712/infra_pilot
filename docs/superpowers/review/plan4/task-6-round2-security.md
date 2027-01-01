# Plan 4 Task 6: Security review, round 2

Scope: fix round 1, commits `481b392` (squashed into `e511293`), `71c00c1` (squashed into `e511293`), `e5ee1e4` (squashed into `e511293`), `d70ef68` (squashed into `e511293`), `0f5ff9e` (squashed into `e511293`), `cae332e` (squashed into `e511293`), `1a0a765` (squashed into `e511293`) (record: "Fix round 1" in `task-6.md`). Inputs: `task-6-security.md`, `task-6-staff.md`, `task-6-verifier.md`. Reviewer: Security, 2026-12-30.

## What was run

- `go test -count=1 -short -run 'Secrets|PrepareDenied|PlanSecret|Scrubs|FailClosed|Detect' ./internal/worker/build/`: ok. `go test -count=1 -short -run 'Streamer|Env' ./internal/runtime/`: ok. No `-race`, no Docker, no dev stack.
- A throwaway probe test (`internal/worker/build/zz_secprobe_test.go`, deleted straight after the run, never committed) drove `BuildAndPush` with the FakeRunner and a plan whose `secrets` named crafted ids. Each case was refused in Detect with `ErrDetectFailed`, buildx never ran, and neither the token nor a value appeared in the error or the logs:
  - `X,src=/etc/shadow`, with that exact key present in `BuildEnv`;
  - `GITHUB_TOKEN`, with the worker token set and no user variable;
  - `DATABASE_URL` and `ENV_ENCRYPTION_KEY`;
  - `RAILPACK_BUILD_CMD` with no build command;
  - `bad key`, present in `BuildEnv`;
  - `my_var` when only `MY_VAR` exists.
  A direct `secretValues` call with `PlanSecrets` `["A_KEY","GITHUB_TOKEN"]` also failed, and `["A_KEY"]` supplied only the user's value.
- Read: `exec.CommandContext` sites (`grep`). `logstream.go` now sets `Env`. `cmd/worker/main.go:70` (`git --version`) is still the documented exception.

## Round-1 findings

| Finding | Status | Notes |
|---|---|---|
| SEC-1 | fixed (residual below) | `BuildAndPush` builds one scrubber from the `detectScrubber` inputs: every `BuildEnv` value (invalid keys included) in all `secretForms`, the token, repo-URL secrets and worker paths. It runs the builder-create, buildx and push errors through it before `fail`. The other exits are safe as they are: clone and checkout carry no values, Detect has its own scrubber, the `buildArgs`/`secretValues` errors carry ids only, `ErrWorkerMisconfigured` is fixed text, and the timeouts name only the step. The test covers the raw, `%q` and JSON forms and the token on all four paths. The 8-byte residual is written in the runbook and in the plan's Task 7 and Task 12 carry-forwards. See SEC-R2-1 for a residual the round did not cover. |
| SEC-2 | fixed | `docker logs -f` gets `baseEnv(os.Environ())`. `TestStreamerDefaultCommandUsesBaseEnv` checks the worker sentinels with `checkChildEnv`. The optional `git --version` minimal env was not done. That is acceptable: it is the documented exception, and git there takes no tenant input. |
| SEC-3 | fixed | `GOGC` is in `prepareDeniedExact`, with a table row. No `GO` prefix is denied, so `GOOGLE_*` still passes (row). |
| SEC-4 | fixed | The WARN text, the `prepareDenied` comment, CLAUDE.md, the runbook and plan Tasks 6/12 now say that Railpack build steps do not get a withheld name unless `railpack.json` lists it. On the Railpack path, denied keys are no longer passed to buildx at all. |
| STAFF-1 | fixed | See "New surface" below. The real buildx check is in the Engineer record (start command, build command and variable: BUILD OK; sentinel count 0 in the error, the logs, the history and the inspect output). |
| STAFF-2 | fixed | `railpackEnvName` (`^[A-Za-z0-9_+-]+$`) keeps `my.key` out of prepare and logs one WARN with the key name. Dockerfile builds still get it as a secret (test). |
| STAFF-4 | fixed | `BASH_ENV`, `ENV`, `SHELLOPTS`, `BASHOPTS`, `PS4`, `PROMPT_COMMAND` and `IFS` are denied exactly, and `GIT_` is denied as a prefix. `GIT`, `GITHUB_REPO`, `ENVIRONMENT` and `APP_ENV` still pass (rows). This is defence in depth: at railpack 0.46.2, mise runs with a closed env (round 1). |

## New surface

**Plan `secrets` and the argv.** A plan id reaches `--secret id=<id>,env=CP_BUILD_SECRET_<n>` only through `planSecretValue`, which accepts only two kinds of id:
- the two command names `RAILPACK_BUILD_CMD` and `RAILPACK_START_CMD`, only when that command is set;
- an exact match in `keys`, the sorted `runtime.ValidEnvKey` keys of `BuildEnv`.

Ids from `ValidEnvKey` cannot hold `,`, `=` or quotes, and cannot start with `-`. So a crafted id cannot add `src=`/`type=` to the CSV or become a flag. The id itself is never interpolated otherwise: Detect refuses it first, and `buildArgs` re-checks.

**Value sources.** A supplied value comes from only two places:
- `BuildEnv`, which is `Store.EnvMap(job.ServiceID)` decrypted: that service's own variables and nothing else;
- the effective build or start command, which comes from the dashboard and the repo's `railway.json`/`railpack.json`, so it is user-controlled and not secret.

The worker token lives only in prepare's `procEnv` and is never in `BuildEnv`. Worker env is never read. A plan that names `GITHUB_TOKEN` gets the user's own `GITHUB_TOKEN` variable or a `detect_failed`, never the worker's (probe). A `railpack.json` that lists a prepare-denied name (`DOCKER_HOST`, `LD_PRELOAD`) gets the user's value mounted as that env name inside the user's own BuildKit steps, the same reach a Dockerfile build already has. The `CP_BUILD_SECRET_<n>` indirection still keeps it off the docker client's env.

**Temporal and storage.** `PlanSecrets` is `json:"-"`. `BuildInfo` marshals the `DetectResult` and is the only part that reaches `BuildOutput`. A test asserts that the build info holds neither the variable name nor its value. `PlanSecrets` holds names only anyway. If a `DetectResult` were ever round-tripped through JSON, `PlanSecrets` would come back empty, so buildx would get no secrets and the frontend would fail with "not found". That fails safe.

**Behaviour change.** On the Railpack path, buildx gets exactly the plan's ids. Denied names no longer sit in buildkitd as unused secrets, and `secrets-hash` now covers exactly what was supplied, commands included (keyed HMAC, no exposure). This narrows exposure and loses nothing, because Railpack never mounted those names.

**Detect hints.** The missing-id hints go through `sc.hints` (scrubbed, control characters removed, 300 runes, at most 20). The id comes from the repo, which the user controls, so it is not a disclosure.

## Findings

[SEC-R2-1] severity: low
where: `internal/runtime/exec.go:144` (`tail(strings.TrimSpace(stderr.String()), 2000)`) and `tailBuffer`, consumed by `BuildAndPush`'s `sc.err` and by Detect's prepare error
problem: The stderr tail is cut at a byte offset before the scrubber sees it. A value that straddles the cut keeps a suffix that no `secretForms` entry matches. For example, a 40-byte token cut after byte 6 leaves 34 raw bytes in the activity failure, and so in Temporal history on every retry. The cut can also split a multi-byte rune (it becomes `?` after `ToValidUTF8`, which does no harm). The chance is small: it needs a printed value exactly at the 2000-byte boundary. But this is exactly the error path SEC-1 hardened, and the runbook says build errors are scrubbed of values of 8 bytes or more.
fix: When `tail` truncates, drop everything up to and including the first `\n` of the kept window, since the first line is incomplete anyway. A single-line value is then either whole (and scrubbed) or gone. Multi-line values are already scrubbed line by line. Do the same in `tailBuffer.String()` when it has dropped bytes, or once in `tail`, which is enough because `tail` always runs. Add a test: a value placed across the cut does not appear partially in the error. Alternatively, add "a value cut at the 2000-byte error window may leave a fragment" to the residual note. The code fix is preferred: it is three lines. Task 7's line-based sink does not have this problem if it scrubs whole lines.

[SEC-R2-2] severity: info
where: `internal/worker/build/railpack.go` (the `missing` loop), `builder.go` `secretValues`
problem: (a) Detect formats one hint (about 200 bytes) for every missing id before `sc.hints` caps the list at 20. A `railpack.json` with hundreds of thousands of distinct short ids, within the 4 MiB plan cap, costs on the order of 100 MB of transient worker memory for one failing build. (b) The `buildArgs` re-check's `failDetect` hint is not passed through the scrubber. It cannot be reached today, because Detect refused the plan first.
fix: Stop collecting at `maxHints` (and say "and N more"). Route the re-check's hint through a scrubber, or drop the id from it. Neither is urgent.

[SEC-R2-3] severity: info (maintenance note)
where: `scrub.go` `scrubber.err`
problem: `sc.err` returns `errors.New(...)`, so the error chain is lost. That is correct today: `ErrBuildTimeout`, `ErrWorkerMisconfigured` and the ctx errors are all tested before `sc.err` runs (`fail` checks `ctx.Err()` first). A future typed error that wraps a runner error would silently lose its type, and with it its non-retryable mapping in `buildError`.
fix: A one-line comment at the `sc.err` call sites: check typed errors before scrubbing.

## Confirmed (no finding)

- The secret-id injection, worker-value and worker-token cases are all closed (see the probe above).
- No other runtime exec inherits the full worker env; `git --version` is the documented exception.
- Short values (under 8 bytes) are documented in the runbook, the Task 7 note and the Task 12 help-text carry-forward.
- SEC-5 (the layer-reuse vector) and SEC-Q1 (mise backend specs) are carried, unchanged, to the backlog and the Task 13 gate. Both stay open, as planned.

RESULT: CLEAN for SEC-1..SEC-4 and STAFF-1/2/4 (all fixed). New: low 1 (SEC-R2-1, a partial value at the stderr-tail cut), info 2 (SEC-R2-2, SEC-R2-3). No critical, high or medium.
