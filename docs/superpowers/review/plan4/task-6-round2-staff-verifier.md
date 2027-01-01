# Plan 4 Task 6: round 2, Staff + Verifier

Scope: fix round 1 (`481b392` (squashed into `e511293`), `71c00c1` (squashed into `e511293`), `e5ee1e4` (squashed into `e511293`), `d70ef68` (squashed into `e511293`), `0f5ff9e` (squashed into `e511293`), `cae332e` (squashed into `e511293`), `1a0a765` (squashed into `e511293`); record `task-6.md` "Fix round 1") against the round-1 findings in `task-6-staff.md` and `task-6-verifier.md`. Railpack behaviour below was checked against the v0.46.2 source (tarball via `gh api`, read in the scratchpad and then deleted).

## Staff

### Round-1 findings

| Finding | Verdict | Notes |
|---|---|---|
| STAFF-1 (high) | **Fixed** | `railpackPlan.Secrets` is parsed. `railpack()` sorts and dedupes it into `DetectResult.PlanSecrets` and refuses any id that `planSecretValue` cannot supply (`ErrDetectFailed`, one scrubbed hint per id). `secretValues` gives buildx exactly one `--secret` per plan id. I checked the source: plan secrets come only from `env.Variables` keys (`core/core.go:299`, the `--env` args) and `config.Secrets` (railpack.json; `core.go:218` keeps the env ones when the file replaces the list; `context.go:258` spreads `...`). No provider adds a top-level plan secret (`UseSecretsWithPrefixes` only filters step-level use). `GITHUB_TOKEN` in prepare's process env never becomes a plan secret, because `FromEnvs` only reads names given as `--env`. `planSecretValue` cannot pass a crafted id to the argv: an id is used only if it is a command name or appears in the sorted valid keys. The Engineer's real buildx run (record, "Real check") covers the case that failed before (start command plus build command plus a variable, and the sentinel's hash read back from the image). |
| STAFF-2 (medium) | **Fixed** | `railpackEnvName` `^[A-Za-z0-9_+-]+$` matches `FromEnvs`' `([A-Za-z0-9_+\-]*)`. `prepareEnv` skips any other name with a key-only WARN, and the Dockerfile path still passes `my.key`. Mutation M3 (allowing `.`) is caught. |
| STAFF-3 (medium) | **Fixed** | WARN text, the `prepareDenied` comment, `.claude/CLAUDE.md`, the runbook and the plan's Task 12 carry-forward now all say that a name withheld from prepare does not reach Railpack's build steps. Optional item done: denied keys are no longer passed to buildx on the Railpack path. |
| STAFF-4 (medium) | **Fixed** | `GIT_` prefix and `GOGC`, `BASH_ENV`, `ENV`, `SHELLOPTS`, `BASHOPTS`, `PS4`, `PROMPT_COMMAND`, `IFS` are denied, with table rows, and allowed look-alikes (`GIT`, `GITHUB_REPO`, `ENVIRONMENT`, `GOOGLE_API_KEY`) still pass. SEC-Q1 is backlogged with an owner ("before first VM deploy"). |
| STAFF-5 (low) | **Fixed** | Detect calls `secretKeys(env, b.Log)` once, before the Dockerfile/Railpack split, so both builders warn exactly once. `secretValues` passes `nil`. Tests count the warnings (`== 1`) for both builders. |
| STAFF-6 (low) | **Fixed** | `"build refused: worker misconfigured"`. A test asserts that the Dockerfile rows do not name railpack. |
| STAFF-7 (low) | **Backlogged** | Backlog entry with fix options, owner "next maintenance batch". Accepted. |
| STAFF-8 (low, docs) | **Fixed** | Runbook: `ARG secrets-hash` was checked on BuildKit v0.35.2 (round-1 Verifier). The HMAC shows up in image history, and that is documented. |

SEC-1 scrub (`d70ef68` (squashed into `e511293`)), reviewed for design: one scrubber per build. `sc.err` drops the cause, which costs nothing because `b.fail` already flattened the error to `%s`. The `ErrWorkerMisconfigured` early return keeps it typed for `buildError`. `buildArgs`' `failDetect` is returned before the scrubbed path, so it stays typed and non-retryable. SEC-2 (`481b392` (squashed into `e511293`)): `docker logs -f` gets `baseEnv`, and a test covers it.

### Faithfulness of the fakes

`copyPlan` (build package) and `realBuildRunner` (workflows) now put every `--env` name, plus `detectRunner.planSecrets` (standing in for railpack.json `secrets`), into the plan's top-level `secrets`. That matches v0.46.2 for every argv the worker can produce. Two differences, neither reachable:
- Railpack skips `--env NAME=` (empty value with `=`), and the fakes would add it. The worker only emits `RAILPACK_*_CMD=<cmd>` for a non-nil command, and `svcconfig` normalises empty or whitespace-only commands to nil (`settings.go:135-140`).
- Railpack adds a bare `--env K` only when `K` is in prepare's process env. The worker always puts it there (an empty value included: `LookupEnv` succeeds).

`realBuildRunner` uses `strings.Cut(…, "=")` rather than Railpack's charset. That is harmless because `prepareEnv` already filters the names. None of the golden plans has a top-level `secrets`, so `copyPlan` overwrites nothing real.

### Replay and stored data

`DetectResult.PlanSecrets` is `json:"-"`. It is set in `railpack()` and read only by `secretValues`, inside the same `BuildAndPush` call. `BuildOutput` carries `Builder`, `Info` (from `BuildInfo()`, which is JSON and therefore drops the field), `Settings` and `Providers`, never a raw `DetectResult`. No activity input or output, workflow code or stored build-info shape changed, so there is nothing to make compatible.

One behaviour change: the Railpack `secrets-hash` now covers the plan ids, the commands included. The first build of an existing Railpack service after the upgrade therefore gets a new hash and misses the secret-using steps' cache once. This is expected (same class as the key-rotation note in the backlog), and no action is needed.

### Docs

`.claude/CLAUDE.md` "Build-time variables", the runbook "Build-time variables" section and the Railpack-bump checklist, the plan carry-forwards (Task 7: SEC-2 `RunStream`, SEC-1 streamed-log scrubber, PROD-1, PROD-2, PROD-3; Task 12: corrected help text, PROD-4, the 8-byte residual; Task 13 gate: SEC-5, SEC-Q1) and the backlog (SEC-5 under builder isolation, SEC-Q1, STAFF-7, bump checklist) are accurate against the code.

### New findings

```
[STAFF-R2-1] severity: low
where: internal/worker/build/buildsecrets.go:59-68 (planSecretValue command branch)
problem: The record says the effective command "wins over a user variable of that name", and no test proves it. This is reachable: a service with a variable RAILPACK_START_CMD (denied for prepare) plus a start command in settings or railway.json gives a plan secret RAILPACK_START_CMD, which should carry the command, as `railpack build` would supply it.
evidence: Mutation M1 (key lookup moved before the command switch, so the user value wins): `go test ./internal/worker/build/` → ok.
fix: Add a row to TestBuildAndPushRailpackPlanSecrets: BuildEnv {"RAILPACK_START_CMD": sentinel} + Settings.StartCommand → CP_BUILD_SECRET for RAILPACK_START_CMD = the command, and the sentinel in no env record. Can be done in Task 7.

[STAFF-R2-2] severity: low
where: internal/worker/build/builder.go:603-606 (secretValues' defence-in-depth failDetect)
problem: The re-check in buildArgs is untested. Detect always refuses first, so the branch never runs in any test.
evidence: Mutation M2 (the failDetect replaced with `continue`): `go test ./internal/worker/build/` → ok.
fix: A direct test of buildArgs/secretValues with DetectResult{Builder: railpack, PlanSecrets: ["NOPE"]} asserting *ErrDetectFailed and no secret args. Can be done in Task 7.

[STAFF-R2-3] severity: low (docs)
where: docs/superpowers/plans/2026-10-11-go-plan4-railway.md, Task 6 "Build" and "Railpack prepare" bullets
problem: The task text still describes the pre-fix design. The hash input is "the sorted K=V pairs", which for Railpack is now the plan ids and supplied values, commands included. The deny list lacks GOGC, GIT_* and the shell names. The record has the current design, but the plan is what later tasks quote.
fix: A one-line "(fix round 1: …)" pointer in each bullet, like the one already added to the deny-list bullet for STAFF-3. Do it when the task is closed.
```

RESULT: APPROVE (0 critical, 0 high, 0 medium, 3 low; all three can be fixed in Task 7 or at task close)

## Verifier

```
RESULT: PASS
Suite:      go test -race -count=1, one package at a time (no -short; testcontainers included), 2026-12-30:
              internal/runtime       ok  66.596s
              internal/testutil      ok   3.218s
              internal/worker/build  ok   2.471s
              internal/workflows     ok   6.313s
              cmd/worker             ok   1.678s
              internal/config        ok   1.300s
            go vet ./...  → exit 0, no output
            gofmt -l internal/ cmd/ → empty
            golangci-lint run ./internal/worker/build/... ./internal/runtime/... ./internal/workflows/... ./cmd/worker/... → "0 issues."
Mutations:  (each reverted with git checkout; tree clean afterwards)
            M1 planSecretValue: user variable before the command          → survives (STAFF-R2-1)
            M2 secretValues: unsuppliable id → continue                   → survives (STAFF-R2-2)
            M3 railpackEnvName admits '.'                                  → caught: --- FAIL: TestBuildAndPushRailpackSecrets
            M4 push error not scrubbed (sc.err removed)                    → caught: --- FAIL: TestBuildAndPushScrubsValuesFromBuildErrors
Feature:    The Engineer's real STAFF-1/STAFF-2 build (record, "Real check") was not repeated.
            One cheap real check of an edge the fakes cannot see: an empty-valued variable
            (Railpack makes it a plan secret, and buildx gets CP_BUILD_SECRET_n=""). Throwaway builder
            t6r2builder (docker-container, BuildKit v0.35.2), base env only (env -i PATH HOME),
            RUN --mount=type=secret,id=E,env=E,required=true, --output type=cacheonly:
              CP_BUILD_SECRET_0= (empty)  → "#7 0.052 len=0 set=yes" (build OK)
              CP_BUILD_SECRET_0 unset     → "#7 0.045 len=0 set=yes" (build OK)
            So an empty value builds. Note: buildx also supplies an empty secret when the env
            variable is missing entirely, so a worker bug that dropped a value would build silently
            rather than fail. The exact buildx env assertions in TestBuildAndPushRailpackSecrets and
            TestBuildAndPushRailpackPlanSecrets are what guard that.
Cleanup:    docker buildx rm t6r2builder ("t6r2builder removed"); no t6r2 container, volume or builder left;
            the Railpack source tarball and the scratch Dockerfile deleted. cp-builder, cp_* containers and the dev DB untouched;
            no prune. Disk 27 GiB free before and after.
Regression: The Plan 4 cutover items for features built so far are covered by the package suites above (no API, UI or compose change in this round).
Failures:   none
```

Note: an untracked `control-plane-go/internal/worker/build/zz_secprobe_test.go` (the round-2 Security reviewer's throwaway probe, header "never committed") was in the tree while these runs ran, so the build-package run and the lint include it. It is not mine, so I neither modified nor committed it.
