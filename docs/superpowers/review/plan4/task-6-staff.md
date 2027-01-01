# Plan 4 Task 6: Staff review

Scope: `bce105d` (squashed into `e511293`) (base env, `RunEnv`, `FakeRunner.Env`), `5f8c9b0` (squashed into `e511293`) (build secrets, `prepareDenied`, token, `secrets-hash`), `a9bc6d5` (squashed into `e511293`) (docs). Task text: plan "### Task 6" with its carry-forwards; Engineer record `review/plan4/task-6.md`.

Railpack behaviour below comes from Railpack's source at tag `v0.46.2` (read with `gh api`) and its `docs/architecture/secrets.md`. I did not run anything against Docker (the coordinator forbids images and containers), so no buildx build confirms STAFF-1 and STAFF-2. The evidence is the source.

## Summary

The base env, `RunEnv`, the `CP_BUILD_SECRET_<n>` indirection, the HMAC `secrets-hash`, the token wiring and the fail-closed runner check are well built and well tested at the fake-runner level. The FakeRunner tests can't see one gap: Railpack's frontend requires every secret named in the plan, and the worker never compares the plan's secret list with what it gives buildx. As a result, any Railpack build with a build or start command fails at buildx (STAFF-1). A variable name containing `.` breaks the same way (STAFF-2).

No workflow code changed. `Spec`, `BuildResult` and `BuildOutput` are unchanged, so activity payloads and replay are unaffected.

## Findings

```
[STAFF-1] severity: high
where: internal/worker/build/railpack.go:181-185 (worker-set --env RAILPACK_BUILD_CMD / RAILPACK_START_CMD), builder.go:558-569 (secrets only for user keys), railpack.go:96 (railpackPlan ignores "secrets")
problem: Railpack turns every `--env` name into a plan secret. That includes the worker's own `--env RAILPACK_BUILD_CMD=<cmd>` and `--env RAILPACK_START_CMD=<cmd>`. Its frontend mounts every plan secret into every RUN step as a required secret. buildx is only given `--secret` for the user's variables, so a Railpack build whose effective settings carry a build or start command (dashboard field, or the common railway.json `deploy.startCommand`) fails in buildx with "secret RAILPACK_START_CMD: not found". This happens with or without user variables. A repo `railpack.json` "secrets": [...] naming a variable the service lacks fails the same way, with a BuildKit error the user cannot act on.
evidence: railpack v0.46.2 core/core.go:299 `config.Secrets = append(config.Secrets, slices.Sorted(maps.Keys(env.Variables))...)`. app/environment.go FromEnvs puts `NAME=value` args into env.Variables. core/generate/context.go:194 `buildPlan.Secrets = utils.RemoveDuplicates(c.Secrets)`. buildkit/build_llb/build_graph.go:267-268 `for _, secret := range g.Plan.Secrets { llb.AddSecret(secret, llb.SecretID(secret), llb.SecretAsEnv(true), llb.SecretAsEnvName(secret)) }`, with no SecretOptional. docs/architecture/secrets.md: "you must provide all secrets defined in the build plan". The Engineer's own real check shows that RAILPACK_ names do land in `secrets` (`["MY_VAR","RAILPACK_PACKAGES"]`). No review record shows a real buildx run of a Railpack plan made with a command. TestDetectReal stops at prepare, and the build tests use FakeRunner, which cannot see this. The bug dates from Task 4, but Task 6 is the task that owns the secret plumbing, so it should close it.
fix: Parse `secrets` from the plan (`railpackPlan.Secrets []string`) and carry it in DetectResult (not in the stored info; it holds names only). In buildArgs, give buildx one `--secret` per plan id:
  - a user key: CP_BUILD_SECRET_<n>, as now;
  - RAILPACK_BUILD_CMD / RAILPACK_START_CMD: the effective command (not secret) through another CP_BUILD_SECRET_<n>;
  - any other id (from railpack.json `secrets`): fail Detect non-retryably with a hint naming the id ("railpack.json lists secret X; add a variable X").
Test: the fake plan.json lists `RAILPACK_START_CMD` plus a user key, and the buildx argv must hold a `--secret id=` for each plan secret, plus the missing-id row. Then do one real buildx build of a fixture that has a start command before closing the task (the Verifier, on a throwaway builder).

[STAFF-2] severity: medium
where: internal/worker/build/buildsecrets.go:25-36 (secretKeys uses runtime.ValidEnvKey), railpack.go:186
problem: ValidEnvKey (`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`) accepts `.`. Railpack's FromEnvs parses `--env` with `([A-Za-z0-9_+\-]*)(?:=?)(.*)`, so the bare `--env my.key` becomes the variable `my` with the literal value `.key`. The plan then lists the secret `my`, which buildx does not have, and the build fails as in STAFF-1. If the service also has a variable `my`, prepare sees `.key` as its value. The variable's value is never exposed, but the build breaks for a name the API accepts.
evidence: railpack v0.46.2 core/app/environment.go FromEnvs regex. Code: runtime/docker.go:189.
fix: Before `prepareEnv` adds a key, check it against Railpack's own name charset, `^[A-Za-z0-9_+-]+$` (`+` never passes ValidEnvKey anyway). Skip any other name with the same WARN, naming the key; buildx keeps it as a secret for Dockerfile builds. Add a `my.key` test row.

[STAFF-3] severity: medium
where: internal/worker/build/buildsecrets.go:133 (WARN text), runbook/prod-compose.md "Build-time variables", .claude/CLAUDE.md "Build-time variables", plan Task 12 carry-forward
problem: The WARN says a denied variable is skipped for prepare but "the build and the container still get it". The runbook says denied names "still reach the build as secrets". For a Railpack build that is false. Railpack mounts only the secrets listed in the plan, and a name never given to prepare is not in the plan. buildx holds the secret, but no step mounts it. Only Dockerfile builds (on an explicit `--mount=type=secret`) and the running container see it. CLAUDE.md's "Railpack mounts them itself" has the same gap. Task 12's help text will copy this wording to users.
fix: Reword all three, for example "not given to Railpack (detection or its build steps); the container still gets it at run time, and a Dockerfile build can mount it". Optionally, stop sending `--secret` for denied keys on the Railpack path. They are dead weight there, though they are harmless.

[STAFF-4] severity: medium (Security to confirm)
where: internal/worker/build/buildsecrets.go:90-124 (prepareDenied)
problem: The deny-list covers what steers railpack, mise and Go, but not what steers processes that mise may spawn during `prepare`: `GIT_*` (`GIT_SSH_COMMAND`, `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_n=core.sshCommand`), `BASH_ENV`, `ENV`, `SHELLOPTS`, `BASHOPTS`, `PS4`, `PROMPT_COMMAND`, `IFS`. The user also controls `RAILPACK_PACKAGES` (allowed) and railpack.json `packages`. If mise resolves a non-core backend while `prepare` runs (an asdf or vfox plugin is a git clone plus shell scripts), these names reach that git or bash process on the worker host. `BASH_ENV` can even point into the clone under `BUILD_WORKDIR`. I have not confirmed that `railpack prepare` ever makes mise spawn git or bash; that question is Security's.
fix: Deny `GIT_*`, `BASH_ENV`, `ENV`, `BASHOPTS`, `SHELLOPTS`, `PS4`, `PROMPT_COMMAND` and `IFS` too (one table row each). They describe nothing about the app, and the cost is zero. Ask Security to confirm which mise backends `RAILPACK_PACKAGES` can name (the "run prepare in a sandbox" backlog item covers the rest).

[STAFF-5] severity: low
where: buildsecrets.go:25-36, called from railpack.go:186 and builder.go:561 (deviation 5)
problem: An invalid key is warned about twice on a Railpack build. Task 7 is about to show these WARNs in the user's build log, where the duplicates become visible.
fix: Compute `secretKeys` once in `BuildAndPush` (warn there) and pass the valid sorted keys to both Detect (through `DetectInput`) and buildArgs, or drop the warning in one of the two places. Do it before Task 7.

[STAFF-6] severity: low
where: internal/worker/build/railpack.go:135 (ErrWorkerMisconfigured text), builder.go:563 (secrets-hash key check)
problem: ErrWorkerMisconfigured's text is "railpack prepare refused: worker misconfigured". It now also wraps "secrets-hash key is not set" and "build runner cannot pass variables" on the Dockerfile path, so the worker log says "railpack prepare refused" for a Dockerfile build. The tenant still sees only `worker_misconfigured`.
fix: Neutral text, e.g. "build refused: worker misconfigured".

[STAFF-7] severity: low
where: internal/worker/build/buildsecrets.go:41-49, builder.go:476-485
problem: Values travel in one process env. A service with many large variables (values are capped at 32 KiB, the count is not capped) can exceed the kernel's argv+env limit (E2BIG). The build then fails with a generic exec error that the activity retries.
fix: Backlog it, or check the summed size in buildArgs and fail non-retryably with a message naming the limit. Alternatively, pass large values as `--secret id=K,src=<file>` in the work dir (0600), which also removes the env limit.

[STAFF-8] severity: low (docs)
where: runbook/prod-compose.md "Build-time variables" ("declare `ARG secrets-hash` before the step")
problem: Nobody has checked this against a real BuildKit build. It is unverified that an ARG name with a hyphen is accepted and invalidates the following RUN step. Also, the ARG value (the HMAC) is recorded in the image history of every RUN after it (`|1 secrets-hash=… /bin/sh -c …`). That is acceptable because the HMAC is keyed, but users may be surprised.
fix: Check it in the Verifier's real build (STAFF-1), or soften the sentence. Mention that the HMAC appears in image history.
```

## Deviations

1. `MISE_*` denied: agree (mise reads its data dir, config and token from them). See STAFF-4 for further names.
2. Upper-cased comparison: agree. The `RAILPACK_*` allow-list compares exactly, so `railpack_packages` is denied. That is fine because Railpack's names are case-sensitive.
3. `secrets-hash` on Dockerfile builds: **accept**. It costs nothing, the argv shape is the same for both builders, and a Dockerfile can opt in to cache invalidation. The worry was BuildKit's "build-args were not consumed" warning. That warning comes from the legacy (non-BuildKit) builder; I know of no equivalent from BuildKit's Dockerfile frontend, but have not checked a real build. If the Task 7 build log does show one, keep the arg and filter the line rather than dropping the arg. The runbook sentence still needs STAFF-8's check.
4. One code commit: fine. Part A was committed separately, and the split is clean.
5. Double warning: acceptable now, but fix it before Task 7 (STAFF-5).
6. `RAILPACK_<LANG>_VERSION` denied for prepare: correct under the plan as written. It is a real Railway-parity gap (Railway users set `RAILPACK_NODE_VERSION`-style names), so Product and Security should decide it in Task 7's carry-forward, as the record says. Note that after STAFF-1 such a name also never reaches the Railpack build steps (it is not in the plan).

## Other checks (no finding)

- `ExecRunner`: `Run` and `RunEnv` share `run` (bounded buffers, WaitDelay, error shape). `RunEnv` refuses git and bad names, and its errors name the key only. The extras come after the base env, so a name in env wins (os/exec keeps the last duplicate). `gitEnv` was refactored onto `passEnv` without a behaviour change.
- `FakeRunner`: `Call.Env` is nil for `Run` and non-nil for `RunEnv`. `String`/`Commands` never print env, and `Calls` deep-copies.
- Fail-closed order: `envRunner` is checked inside `railpack()` before prepare and in `BuildAndPush` before `EnsureBuilder`. `runBuild` never falls back to `Run` when there are values. The check in `BuildAndPush` duplicates the one in `runBuild`; it exists only to fail before `EnsureBuilder`, and the comment could say so.
- `SecretsHash`: length-prefixed fields with a keyed HMAC, derived through `secrets.DeriveKey(..., "build-secrets-hash")`, separate from the cache-key label (tested in `cmd/worker`). The hash covers denied keys too, which is consistent with the secrets buildx gets.
- Step 1 claims are covered by `TestBuildAndPushRailpackSecrets` (sentinel only in `Call.Env`, exact argv/env, WARNs, build info, token only in prepare), `TestSecretsHash`, `TestPrepareDenied`, `TestBuildSecretsFailClosed`, the legacy and Dockerfile tests, and the real-`env` tests in `exec_test.go`. Gaps: STAFF-1 (plan secret list vs buildx) and STAFF-2 (a key with `.`).
- Replay and determinism: no workflow change, and no change to activity inputs or outputs. `activities.go` changed only a comment.
- `.claude/CLAUDE.md` and runbook token text is accurate (only prepare gets `GITHUB_TOKEN`; the base env is listed correctly). The Build-time variables text needs STAFF-3.

## Verification run

`go build ./...`, `go vet` (build, runtime, testutil, cmd/worker) and `go test -short -count=1` of the same packages: all clean and `ok` (worker/build, runtime, testutil, cmd/worker; 2026-12-30). `-race` and the integration tests were not run (disk and time budget), and neither were `golangci-lint` or any Docker build.

RESULT: CHANGES REQUESTED (1 high, 3 medium, 4 low)
