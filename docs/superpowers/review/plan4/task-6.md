# Plan 4 Task 6: service variables at build time (BuildKit secrets)

**Gate: PASSED 2026-12-30.**
- Code: `bce105d` (squashed into `e511293`), `5f8c9b0` (squashed into `e511293`), then fix round 1 (`481b392` (squashed into `e511293`)..`453b247` (squashed into `e511293`)) and fix round 2 (`a756615` (squashed into `e511293`)..`4676a5f` (squashed into `e511293`)).
- Reviews:
  - Round 1: Security `090e7c6` (squashed into `e511293`), Staff `c4696cb` (squashed into `e511293`), Verifier `c52cd98` (squashed into `e511293`)/`60c1496` (squashed into `e511293`), Product `ab05fe7` (squashed into `e511293`). The Verifier failed the task; its real builds confirmed STAFF-1, STAFF-2 and SEC-1.
  - Round 2: Security `a7d8a53` (squashed into `e511293`) clean; Staff APPROVE and Verifier PASS `feec823` (squashed into `e511293`).
  - Round-2 lows (SEC-R2-1..3, STAFF-R2-1..3) were fixed in fix round 2. They are tests, comments, plan text and two defence-in-depth guards; the Engineer reports race tests passing and the M1/M2 mutations now caught, and no re-review was dispatched for them.
- Open, carried forward:
  - SEC-5: Dockerfile secrets and the shared layer cache. Added to the backlog "builder isolation" item and the Task 13 gate.
  - SEC-Q1: mise plugin specs in package names. Unverified; a real test was blocked by the permission classifier. Backlog item "before first VM deploy"; user decision pending.
  - PROD-1 and PROD-2 carried to Task 7; PROD-4 to Task 12.
  - STAFF-7 (env size) in the backlog.

Split into two parts after the first Engineer stalled three times on the 10-minute watchdog (compiling `internal/runtime` with `-race` took ~9 min on this Mac).

## Part A: allow-listed base env, `RunEnv`, `FakeRunner` env record

- `internal/runtime/exec.go`:
  - `EnvRunner` interface: `RunEnv(ctx, dir, env, name, args...)`.
  - `basePassEnv` / `baseEnv`: `PATH`, `TMPDIR`, `LANG`, `LC_ALL`, `HOME`, the proxy variables (both cases), `SSL_CERT_FILE`, `SSL_CERT_DIR`, `DOCKER_HOST`, `DOCKER_CONFIG`, `DOCKER_CONTEXT`, `DOCKER_CERT_PATH`, `DOCKER_TLS_VERIFY`, `BUILDX_CONFIG`.
  - `Run` now sets `cmd.Env = baseEnv(os.Environ())` for every non-git command. git keeps `gitEnv`, which now shares the `passEnv` helper.
  - `RunEnv` refuses `git`, refuses a variable name that is empty or contains `=`/NUL (the error names the key, never the value), and appends the sorted extras after the base env, so an extra overrides a base value. It shares the bounded buffers, `WaitDelay` and error shape with `Run` (the `run` helper).
- `internal/testutil/fakes.go`: `Call.Env` (nil for `Run`, a non-nil copy for `RunEnv`); `Call.String`/`Commands()` never print env; `Calls()` returns deep copies (`fakes_test.go`).
- Tests (`exec_test.go`): the real `ExecRunner` runs `env` with `DATABASE_URL`, `ENV_ENCRYPTION_KEY`, `JWT_SECRET` and `RAILPACK_GITHUB_TOKEN` in the parent environment. None of them reach the child, through either `Run` or `RunEnv`; `PATH` and `DOCKER_CONFIG` do. Also tested: `RunEnv` refuses git, rejects invalid names, and an extra overrides a base value.
- Evidence:
  - `go vet` is clean.
  - `go test -race -count=1 ./internal/runtime/` passes (70.5 s).
  - `./internal/testutil/` passes (5.2 s).
  - `env -i PATH=$PATH HOME=$HOME docker buildx inspect cp-builder` finds the builder, so `EnsureBuilder` keeps working with the base env (buildx keeps its instances under `$HOME/.docker`).

## Part B: build secrets, `prepareDenied`, token, `secrets-hash`

Code commit `5f8c9b0` (squashed into `e511293`) (`feat(go): pass service variables to builds as BuildKit secrets`).

### Changes

- `internal/worker/build/buildsecrets.go` (new):
  - `secretKeys(env, log)`: the keys valid per `runtime.ValidEnvKey`, sorted; an invalid key is skipped with a WARN naming the key (never the value).
  - `buildSecrets(keys, env)`: per key `n`, `--secret id=<K>,env=CP_BUILD_SECRET_<n>`; the values only in the returned process env.
  - `SecretsHash(key, serviceID, keys, env)`: hex HMAC-SHA256 over the service ID and each `K`, `V`, every field with an 8-byte big-endian length prefix (unambiguous).
  - `prepareDenied(k)`, `railpackDocumentedEnv`, `Builder.prepareEnv` (bare `--env K` names + values + `GITHUB_TOKEN` when set; WARN naming each denied key), `Builder.envRunner()` (`ErrWorkerMisconfigured` when `R` is not a `runtime.EnvRunner`).
- `builder.go`:
  - `Builder.githubToken` → `GitHubToken`; new `SecretsHashKey []byte`.
  - `buildArgs` returns `(args, procEnv, err)`; for both Detect builders, with at least one valid key, it adds the secrets and `--build-arg secrets-hash=…` before `--load` and refuses (`ErrWorkerMisconfigured`) a `SecretsHashKey` that is not 32 bytes. No variables: no secrets, no secrets-hash, no key needed.
  - `BuildAndPush` checks `envRunner()` before `EnsureBuilder` when there are secrets; `runBuild` uses `RunEnv` with values, `Run` without. Legacy generator types never reach `buildArgs`, so they get no secrets.
- `railpack.go`: `railpack()` takes the `BuildEnv`; `prepare` always runs through `RunEnv` (env = allowed user values + `GITHUB_TOKEN`), and a runner without `RunEnv` fails closed before `prepare`. The per-Detect `RAILPACK_VERBOSE` check and `TestDetectRefusesRailpackVerbose` are deleted (STAFF-2); the startup refusal (`checkRailpackVerbose`) stays. The token stays first on the scrub list.
- `cmd/worker/startup.go`: `newImageBuilder` derives `SecretsHashKey = secrets.DeriveKey(ENV_ENCRYPTION_KEY, "build-secrets-hash")` (the Task 5 helper) and sets `GitHubToken: cfg.RailpackGitHubToken`.
- `internal/workflows/activities.go`: comment only (what `worker_misconfigured` now covers). `BuildImage` is unchanged: it already decrypts the env once for Detect types and passes `Spec.BuildEnv` (no second load).

### `prepareDenied` (names compared upper-cased)

- Exact: `PATH`, `HOME`, `TMPDIR`, `GITHUB_TOKEN`, `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `ALL_PROXY`, `GODEBUG`, `GOMAXPROCS`, `GOMEMLIMIT`, `GOTRACEBACK`.
- Prefixes: `LD_`, `DYLD_`, `SSL_`, `DOCKER_`, `BUILDKIT_`, `BUILDX_`, `XDG_`, `MISE_` (added, see deviations).
- `RAILPACK_*`: everything except the allow-list below; that covers `RAILPACK_CONFIG_FILE`, `RAILPACK_BUILD_CMD`, `RAILPACK_START_CMD`, `RAILPACK_VERBOSE`, `RAILPACK_STATIC_FILE_ROOT`, `RAILPACK_SPA_OUTPUT_DIR`, `RAILPACK_PHP_ROOT_DIR` and any other name. The allow-list match is exact (case-sensitive), so `railpack_packages` is denied too.

RAILPACK_* allow-list. Source: https://railpack.com/config/environment-variables, read 2026-12-30 (WebFetch). The page documents `RAILPACK_BUILD_CMD`, `RAILPACK_INSTALL_CMD`, `RAILPACK_START_CMD`, `RAILPACK_PACKAGES`, `RAILPACK_BUILD_APT_PACKAGES`, `RAILPACK_DEPLOY_APT_PACKAGES`, `RAILPACK_DISABLE_CACHES` and `RAILPACK_VERBOSE`. It does not list per-provider names such as `RAILPACK_NODE_VERSION`, and it does not list `RAILPACK_CONFIG_FILE`. Minus the worker-set commands and `RAILPACK_VERBOSE`, the allowed names are:

- `RAILPACK_INSTALL_CMD`
- `RAILPACK_PACKAGES`
- `RAILPACK_BUILD_APT_PACKAGES`
- `RAILPACK_DEPLOY_APT_PACKAGES`
- `RAILPACK_DISABLE_CACHES`

### Deviations

1. `MISE_*` is denied too (not in the plan's list). `railpack prepare` runs mise, which reads `MISE_*` settings (data dir, config files, its own GitHub token) from the env it inherits from `prepare`. Security should confirm.
2. All patterns compare upper-cased, not only the proxy names, so `path` or `docker_host` is denied as well. This is stricter than the plan and costs nothing.
3. The secrets-hash is added for Dockerfile builds too, not only Railpack. A Dockerfile that declares `ARG secrets-hash` gets cache invalidation when a value changes. The cost: BuildKit warns that a build arg was not consumed when the Dockerfile does not declare it, and that warning shows in build output once Task 7 surfaces it. Product/Staff may prefer Railpack-only.
4. The plan suggested two code commits. This is one, because the secret args, the prepare env and the token share `buildsecrets.go`, `builder.go` and `railpack.go`.
5. An invalid key is warned about twice on a Railpack build, once by prepare and once by buildArgs. Both warnings name the key only.
6. Per-provider `RAILPACK_<LANG>_VERSION` names (for example `RAILPACK_NODE_VERSION` and `RAILPACK_PYTHON_VERSION`, documented on provider pages, not on the environment-variables page) are denied for `prepare`, per the plan's strict reading. Railpack reads them at prepare time, so a user who sets one sees no effect (a WARN on the worker; no user-visible text until Task 7/12). See carry-forward.

### Real check (railpack 0.46.2)

`env -i PATH HOME MY_VAR=s3ntinel… RAILPACK_PACKAGES=jq railpack prepare … --env MY_VAR --env RAILPACK_PACKAGES`: the plan's `secrets` is `["MY_VAR","RAILPACK_PACKAGES"]`, `jq` is installed, and no value is in the plan or info file. A bare `--env K` takes the value from the process env. This is pinned by `TestDetectRealPassesVariablesByName` (`-tags integration`, `DOCKER_HOST` denied and absent from the plan).

### Tests

- `buildsecrets_test.go`:
  - `TestBuildAndPushRailpackSecrets` uses the sentinel `s3ntinel-VALUE-9f`. The sentinel appears only in `Call.Env`: never in an argv, a log line (slog captured) or the build-info JSON.
  - Same test: the exact `--secret` sequence and `secrets-hash`, and the exact buildx env.
  - Same test, `DOCKER_HOST` and `RAILPACK_VERBOSE`: present only as `--secret id=…`, absent from prepare's argv and env, with a WARN naming each.
  - Same test, invalid key `bad key`: skipped with a WARN.
  - Same test, token set: prepare's env holds `GITHUB_TOKEN`, and the buildx argv and env hold neither `GITHUB_TOKEN`/`RAILPACK_GITHUB_TOKEN` nor the token value. No other call gets an env.
  - `TestBuildAndPushDockerfileSecrets`: a `docker`-type build gets the secrets and prepare does not run.
  - `TestBuildAndPushLegacyGetsNoSecrets`: `nodejs` gets no `--secret` and no `secrets-hash`, and buildx runs through `Run`.
  - `TestBuildSecretsFailClosed`: a run-only runner or a missing/short key gives `ErrWorkerMisconfigured`; buildx does not run and the value is never in an argv.
  - `TestBuildWithoutVariables`: no key needed; the token reaches prepare only when it is set.
  - `TestSecretsHash`: stable across map orders; changes with a value, the service, the HMAC key, a renamed key and moved boundaries.
  - `TestPrepareDenied`: a table with one row per pattern plus allowed names.
- `detect_test.go` `TestDetectPrepareArgs`: the expected argv now ends with the bare names, and prepare's env holds the values. `TestDetectRefusesRailpackVerbose` is deleted.
- `cmd/worker` `TestNewImageBuilderWiresTheConfig`: `SecretsHashKey` = `DeriveKey(key, "build-secrets-hash")` (≠ the cache-key secret), `GitHubToken` is wired, and nothing is logged.
- `internal/workflows` `TestBuildImageWithRealBuilderCarriesRepoFileSettings` (testcontainers Postgres): the stored encrypted variable reaches buildx as `id=API_KEY,env=CP_BUILD_SECRET_0` with the value only in the env record, and reaches prepare by name.

### Evidence

- `go build ./...`, `go vet` (build, cmd/worker, workflows) clean; `gofmt -l` empty; `golangci-lint run ./internal/worker/build/... ./cmd/worker/... ./internal/workflows/...`: 0 issues.
- `go test -count=1 ./internal/worker/build/` ok; `-tags integration -run TestDetectReal` ok with the real railpack 0.46.2; `go test -count=1 -run TestBuildImage ./internal/workflows/` ok (integration); `-short ./internal/workflows/ ./cmd/worker/` ok.
- `go test -race -count=1` per package (no `-short`, testcontainers included): `internal/worker/build` ok (2.4 s), `cmd/worker` ok (1.7 s), `internal/config` ok (1.3 s), `internal/workflows` ok (6.4 s).

### Docs

- `runbook/prod-compose.md`: removed the "until Task 6 every non-git child inherits the worker env/token" note (now: allow-listed env, only `prepare` gets the token). Added "Build-time variables (what to tell users)": `RUN --mount=type=secret,id=K` (file or `env=` form), `ARG secrets-hash`, denied names, and the shared Dockerfile cache-mount caveat (backlog "Builder isolation").
- `.claude/CLAUDE.md`: the `RAILPACK_GITHUB_TOKEN` entry no longer says children inherit it, and a "Build-time variables" paragraph is under Service types.
- Plan Task 12: a carry-forward for the Variables-tab help text.

### Carry-forwards

- Task 12 (in the plan): Variables-tab help text (Dockerfile `RUN --mount=type=secret,id=KEY`; legacy builds get none; some names are not given to detection).
- Task 7 (build logs): make the "not passing a variable to railpack prepare" and "name is not valid" WARNs user-visible in the build log (key only). Product should decide whether `RAILPACK_<LANG>_VERSION` names should be allowed for `prepare`: they are version strings mise reads, low risk, and Railway parity. The decision needs a Security read of how mise and Railpack consume them.
- Runbook Railpack-bump checklist (already there): re-check the documented `RAILPACK_*` list on every Railpack bump and update `railpackDocumentedEnv`.

What reviewers should look at hard:

- `prepareDenied` completeness. Are there other variables railpack or mise read, such as `GIT_*`, `GOPROXY` or `NODE_OPTIONS` (irrelevant to the Go binary)?
- Whether `secrets-hash` should go on Dockerfile builds at all.
- That no `RAILPACK_*` allowed name lets a user read a worker host path.
- The fail-closed ordering in `BuildAndPush`: `envRunner` is checked before `EnsureBuilder`.

## Fix round 1 (2026-12-30)

Inputs: `task-6-staff.md`, `task-6-security.md`, `task-6-verifier.md`, `task-6-product.md`. One commit per finding where practical; every code fix has a test that failed first.

| Finding | Commit | Change | Test (failed before the fix) |
|---|---|---|---|
| SEC-2 | `481b392` (squashed into `e511293`) | `Streamer.newCmd` (`docker logs -f`) sets `cmd.Env = baseEnv(os.Environ())`. Plan Task 7 note: `RunStream` must do the same. | `TestStreamerDefaultCommandUsesBaseEnv` (failed: `cmd.Env is nil`) |
| SEC-3, STAFF-4 | `71c00c1` (squashed into `e511293`) | `prepareDeniedExact` += `GOGC`, `BASH_ENV`, `ENV`, `SHELLOPTS`, `BASHOPTS`, `PS4`, `PROMPT_COMMAND`, `IFS`; prefix `GIT_`. `GOOGLE_*`, `GITHUB_REPO`, `ENVIRONMENT`, `APP_ENV`, `GIT` still pass. | `TestPrepareDenied` rows (13 failed) |
| STAFF-1, STAFF-2, STAFF-5 | `e5ee1e4` (squashed into `e511293`) | See below. | `TestBuildAndPushRailpackPlanSecrets`, `TestBuildAndPushRailpackUnsuppliedPlanSecret`, `TestBuildAndPushRailpackSecrets` (updated) |
| SEC-1 | `d70ef68` (squashed into `e511293`) | `BuildAndPush` builds one scrubber per build (`detectScrubber` inputs: every `BuildEnv` value in all `secretForms`, the token, repo URL credentials, worker paths) and runs the builder-create, buildx and push errors through it (`scrubber.err`) before `fail`. Plan Task 7 note: the streamed log needs the same scrubber; residual: values under 8 bytes. | `TestBuildAndPushScrubsValuesFromBuildErrors` (railpack build, dockerfile build, push, create builder: all leaked the sentinel and the token before) |
| STAFF-6 | `0f5ff9e` (squashed into `e511293`) | `ErrWorkerMisconfigured` text: "build refused: worker misconfigured". | `TestBuildSecretsFailClosed` (Dockerfile rows named railpack) |
| STAFF-3, SEC-4 | `cae332e` (squashed into `e511293`) | WARN text, `prepareDenied` comment, `.claude/CLAUDE.md`, runbook, plan Tasks 6/12: a name withheld from prepare does NOT reach Railpack build steps; only a Dockerfile build and the running container get it (unless `railpack.json` lists it under `secrets`). | `TestBuildAndPushRailpackSecrets` wording assertion |
| docs | `1a0a765` (squashed into `e511293`) | Runbook (PROD-1 Railway difference + `env=` form first, VER-OBS-1 history line, PROD-3 answers, SEC-5 layer-reuse line, scrub residual, Railpack-bump checks); backlog (SEC-5 in "builder isolation", STAFF-7 env size, SEC-Q1, bump checklist); plan Task 7 (PROD-1 hint, PROD-2 with Security ruling, PROD-3 answered), Task 12 (PROD-4 help text), Task 13 gate (SEC-5, SEC-Q1). | n/a |

### STAFF-1 / STAFF-2 / STAFF-5 design

- `railpackPlan.Secrets` is parsed; `railpack()` sorts and dedupes it into `DetectResult.PlanSecrets` (`json:"-"`: names only, never stored; the build info JSON is unchanged).
- `planSecretValue(id, effective settings, keys, env)` is the one rule, used by Detect and `buildArgs`: `RAILPACK_BUILD_CMD`/`RAILPACK_START_CMD` → the effective command prepare got (wins over a user variable of that name); otherwise the service variable of that name if its key is valid (`runtime.ValidEnvKey`); otherwise nobody can supply it. An id that is neither can never reach the `--secret` argv, so a crafted `railpack.json` id such as `X,src=/etc/shadow` cannot become a `src=`.
- Detect refuses a plan whose secrets cannot all be supplied: `ErrDetectFailed` (non-retryable `detect_failed`), one scrubbed hint per id: `the build needs the secret "NPM_TOKEN" (listed in railpack.json "secrets"?), but the service has no variable of that name; add it in Variables or remove it from railpack.json`. `buildArgs` re-checks (defence in depth, same error type).
- `buildArgs` → `secretValues`: Dockerfile builds get every valid variable (unchanged); Railpack builds get exactly one `--secret id=<id>,env=CP_BUILD_SECRET_<n>` per plan id (sorted), so denied keys are no longer passed to buildx on the Railpack path (STAFF-3/SEC-4 optional item). A railpack.json `secrets` entry naming a variable that `prepare` did not get (e.g. `DOCKER_HOST`) is supplied from the user's variables: it only reaches BuildKit steps, as on a Dockerfile build (`TestBuildAndPushRailpackUnsuppliedPlanSecret` pins it).
- `secrets-hash` = `SecretsHash(key, serviceID, ids, supplied)`: over exactly the values buildx gets, commands included (a changed command already changes the plan, so including it reruns nothing extra and keeps "hash = what was supplied" simple). It is passed whenever there is at least one secret, so a command-only Railpack build now needs `SecretsHashKey` (always set by `newImageBuilder`).
- STAFF-2: `railpackEnvName = ^[A-Za-z0-9_+-]+$`, checked against railpack v0.46.2 `core/app/environment.go` (`FromEnvs` regex `(?s)([A-Za-z0-9_+\-]*)(?:=?)(.*)`, read with `gh api`). Other valid names (`my.key`) are not passed to prepare (WARN, key only); Dockerfile builds still get them as secrets.
- STAFF-5: `secretKeys(env, log)` warns only with a logger. Detect calls it once with its logger (both builders); `secretValues` calls it with nil.
- Test fakes now behave like Railpack: `copyPlan` (build package) and `realBuildRunner` (workflows) add every `--env` name, plus `detectRunner.planSecrets` (a stand-in for railpack.json `secrets`), to the plan's top-level `secrets`.
- Record correction (STAFF-3/SEC-4): Part B above says `DOCKER_HOST` and `RAILPACK_VERBOSE` are "present only as `--secret id=…`" on a Railpack build; after this round they are not passed to buildx on the Railpack path at all.

### Evidence (fix round 1)

- `go build ./...`; `go vet ./internal/runtime/ ./internal/worker/build/ ./internal/workflows/ ./cmd/worker/` clean; `gofmt -l` empty; `golangci-lint run ./internal/worker/build/... ./internal/runtime/... ./internal/workflows/...`: 0 issues.
- `go test -race -count=1`, one package at a time (no `-short`, testcontainers included): `internal/worker/build` ok (2.6 s), `cmd/worker` ok (1.6 s), `internal/workflows` ok (6.8 s), `internal/runtime` ok (67.2 s).
- Real check of STAFF-1/STAFF-2 (the Verifier's method): a throwaway harness binary (source in `cmd/t6fix/` only for `go build`, deleted straight after, never committed) calling `BuildAndPush` with the real `ExecRunner` (git clone faked by a copy of a local Node fixture with `build`/`start` scripts and `railway.json` `deploy.startCommand`), railpack 0.46.2, the pinned frontend, a throwaway builder `t6builder` created by `EnsureBuilder` and a registry `t6reg` (`registry:2`) on `127.0.0.1:35501`. A random 39-byte sentinel; only its length and sha256 prefix were printed.
  - start command (railway.json) + `Settings.BuildCommand` + `MY_VAR`: prepare `--env RAILPACK_BUILD_CMD=… --env RAILPACK_START_CMD=… --env MY_VAR`; buildx `--secret id=MY_VAR,env=CP_BUILD_SECRET_0 --secret id=RAILPACK_BUILD_CMD,env=CP_BUILD_SECRET_1 --secret id=RAILPACK_START_CMD,env=CP_BUILD_SECRET_2`; **BUILD OK** (was "secret RAILPACK_START_CMD: not found"). `docker run … cat /app/secret-info` → `len=39 hash=b5c8cd5ecd6323ff` (= the sentinel), so the build step read the variable; image `Cmd` `["node index.js"]`. Sentinel count 0 in the error, the builder's slog, `docker history --no-trunc` and `docker image inspect`.
  - commands, no variables: buildx gets only the two command secrets; BUILD OK (was "secret RAILPACK_BUILD_CMD: not found").
  - `MY_VAR` + `my.key`: prepare gets `--env MY_VAR` only (WARN names `my.key`); plan secrets `["MY_VAR","RAILPACK_START_CMD"]`; BUILD OK (was "secret my: not found").
  - `railpack.json` `{"secrets":["MISSING_X"]}`: real prepare puts `MISSING_X` in the plan; Detect fails before buildx: `detect failed: the build needs the secret "MISSING_X" (listed in railpack.json "secrets"?), but the service has no variable of that name; add it in Variables or remove it from railpack.json`.
  - Cleanup: images `localhost:35501/t6fix-{ok,dot,novars}:main`, container `t6reg` with its volume, builder `t6builder` (and its state volume), harness binary and work dirs removed; nothing matching `t6` left (images, containers, builders, volumes); `cp-builder` and every `cp_*` container untouched; no prune. Disk 26 GiB free before, 24 GiB after.

### Deferred / open

- SEC-Q1 (mise `asdf:`/`vfox:` specs during prepare): backlog, before first VM deploy, user decision pending; not tested, as instructed.
- PROD-2 (provider `_VERSION` names): carried to Task 7, needs a Security ruling first.
- PROD-1 ARG hint: carried to Task 7. STAFF-7 (env size): backlog.
- `gosec` was not re-run in this round.

## Fix round 2 (2026-12-30)

Inputs: `task-6-round2-security.md`, `task-6-round2-staff-verifier.md` (all lows/info). Tests first; each new test failed before its fix, except the two regression tests for existing behaviour (STAFF-R2-1/2), which were proven by mutation.

| Finding | Commit | Change | Test |
|---|---|---|---|
| SEC-R2-1 | `a756615` (squashed into `e511293`) | `runtime.tail`: when the 2000-byte stderr window cuts, the partial first line is dropped and replaced by `[stderr truncated]` (only the note when the window has no newline). A value straddling the cut is now whole or gone. `TestExecRunnerKeepsStderrTail`'s fixture gained a newline before `LAST` (assertions unchanged). | `TestFirstArgAndTail` rows, `TestExecRunnerStderrTailDropsPartialFirstLine` (real `sh`; failed: fragment `6789` left) |
| STAFF-R2-1 | `9bcb97e` (squashed into `e511293`) | Test only: user variables `RAILPACK_START_CMD`/`RAILPACK_BUILD_CMD` + set commands → buildx gets the commands; the user values are in no env record. | `TestRailpackCommandSecretWinsOverUserVariable`; mutation M1 (key lookup before the command switch) → FAIL |
| STAFF-R2-2, SEC-R2-2(b) | `25aeb88` (squashed into `e511293`) | `secretValues`' backstop hint goes through a scrubber of the service's values. | `TestBuildArgsRefusesUnsuppliedPlanSecret` (direct `buildArgs`; failed: id equal to a value appeared raw); mutation M2 (backstop → `continue`) → FAIL |
| SEC-R2-2(a) | `5728053` | Detect formats at most 19 missing-secret hints, then one "and N more secrets the service has no variable for"; no formatting past the cap. | `TestDetectCapsMissingSecretHints` (25 ids → 20 hints, "and 6 more") |
| SEC-R2-3 | `5b757fe` (squashed into `e511293`) | Comments at the `sc.err` call site and on `scrubber.err`: test typed errors before scrubbing. | n/a |
| STAFF-R2-3 | `18e0096` (squashed into `e511293`) | Plan Task 6 "Build" and "Railpack prepare" bullets: plan-secret mapping, hash coverage (supplied ids and values, commands included), full deny list (`MISE_*`, `GIT_*`, `GOGC`, shell names), STAFF-2/5. | n/a |

Evidence: `go vet ./internal/runtime/ ./internal/worker/build/` clean; `gofmt -l` empty; `golangci-lint run ./internal/worker/build/... ./internal/runtime/...` 0 issues; `go test -race -count=1 ./internal/worker/build/` ok (2.5 s); `go test -race -count=1 ./internal/runtime/` ok (65.6 s). Mutations M1 and M2 applied from backups, each caught, files restored (`git status` clean).
