# Plan 4 Task 6: Security review

Scope: `bce105d` (squashed into `e511293`) (base env, `RunEnv`), `5f8c9b0` (squashed into `e511293`) (build secrets, `prepareDenied`, token, `secrets-hash`), `a9bc6d5` (squashed into `e511293`) (docs). Reviewer: Security, 2026-12-30.

## Tools and what was run

- `gitleaks detect --log-opts="bce105d^..a9bc6d5"` (squashed into e511293): 3 commits scanned, no leaks.
- `gosec -quiet ./internal/runtime/... ./internal/worker/build/...`: 4 issues, explained below.
  - G101 `buildsecrets.go:21` (`buildSecretEnvPrefix = "CP_BUILD_SECRET_"`): false positive. It is a variable-name prefix, not a credential.
  - G204 `exec.go:91`, `exec.go:122`: expected. This is the one runner, which takes argv lists and never uses a shell.
  - G204 `logstream.go:61`: the command is a fixed argv (`containerID` passes `checkName`). gosec is right to point here, though, because this exec path skips `baseEnv`. See SEC-2.
- Focused tests, without `-race`: `go test -count=1 -run 'Secrets|PrepareDenied|BuildWithoutVariables|LegacyGetsNo|DetectPrepareArgs' ./internal/worker/build/` ok; `go test -count=1 -run Env ./internal/runtime/` ok.
- Not run (disk limits during the review, and no Docker images or containers): `govulncheck` (no `go.mod` change in scope), `-race`, integration tests, and any real `railpack prepare` or `mise` run. The Railpack 0.46.2 behaviour below comes from reading its source at tag `v0.46.2` (`core/mise/mise.go`, `core/core.go`, `buildkit/build_llb/build_graph.go`) and the strings in the pinned binary. I did not execute it.

## Findings

[SEC-1] severity: medium
where: `internal/worker/build/builder.go:458` (`b.fail(ctx, "docker buildx build", err, s.RepoURL)`), with `internal/runtime/exec.go:143` (the last 2000 bytes of stderr go into the error)
problem: Before this task no service value was inside a build. Now Railpack mounts every plan secret as an env var on every step (`build_graph.go`: `llb.AddSecret(secret, …, SecretAsEnv(true))`), and Dockerfile builds can mount them too. When the build fails, the tail of buildx stderr goes into the returned error, and that error is scrubbed only for repo-URL credentials (`gitsrc.Scrub`). Any value the build prints is kept, for example:
- a step that echoes env,
- a tool that prints a connection string in its error (`Can't reach database server at postgres://u:PASS@…`),
- `npm --verbose`.

`buildError` returns that error unchanged ("already scrubbed by the builder"), so the value ends up:
- in Temporal history as the activity failure, once per retry attempt, kept for the namespace retention;
- in the worker's WARN lines;
- in the user-visible failure reason once Task 7 surfaces build output.

Spec §5 says secrets never appear in error messages or Temporal. The plan's Step 1 sentinel requirement ("not in any … error") is tested only on success paths. No test makes buildx fail with the sentinel in its stderr.
evidence: `fail()` = `fmt.Errorf("%s: %s", op, gitsrc.Scrub(err.Error(), repoURL))`. The scrubber with the values (`detectScrubber`) is used only by Detect.
fix: Build one scrubber per build with the `BuildEnv` values (all `secretForms`), the token, the repo-URL secrets and the work paths. In practice, reuse `newScrubber` with the `detectScrubber` inputs. Apply it to the buildx error (and to the push and EnsureBuilder errors, which cost nothing) before `fail`. Add a test where `FakeRunner` fails the `RunEnv` buildx call with stderr containing `s3ntinel-VALUE-9f` (raw, JSON-escaped and `%q` forms): assert that `err.Error()`, the `buildError` output and the captured logs hold no form of it. Residual risk to document: values shorter than `minSecretLen` (8) are not scrubbed. Task 7's streamed build log needs the same scrubber on every line (carry-forward).

[SEC-2] severity: low
where: `internal/runtime/logstream.go:61`
problem: `docker logs -f` is built with `exec.CommandContext` and no `cmd.Env`, so it inherits the whole worker environment: `DATABASE_URL`, `ENV_ENCRYPTION_KEY`, `CLICKHOUSE_PASSWORD`, `RAILPACK_GITHUB_TOKEN`, and so on. The CTO-2 ruling says nothing else from the worker's environment reaches any non-git exec'd command. `ExecRunner` now meets that rule; this path does not, and no test covers it. The docker CLI is trusted, so this is defence in depth: the env is still exposed through `/proc/<pid>/environ` and to docker CLI plugins under `DOCKER_CONFIG/cli-plugins`. Task 7's `RunStream` must not copy this pattern. The worker's startup `git --version` (`cmd/worker/main.go:70`) also inherits the full env. That call is the documented exception, but it could take `gitEnv` the same way.
evidence: `grep -rn exec.Command`: `logstream.go:61` is the only non-git runtime exec without `cmd.Env`.
fix: In `newCmd`, `c := exec.CommandContext(...); c.Env = baseEnv(os.Environ()); return c`. Add a test that the default `newCmd`'s `Env` holds none of the four sentinel variables and keeps `PATH` and `DOCKER_CONFIG`. Optionally give the `git --version` check a minimal env.

[SEC-3] severity: low
where: `internal/worker/build/buildsecrets.go:91-95` (`prepareDeniedExact`)
problem: `GOGC` is not denied. `railpack prepare` is a Go binary running unsandboxed on the worker host (backlog item), with a timeout but no memory limit. A user variable `GOGC=off` turns its garbage collector off, so a large repo can grow prepare's memory until the worker host OOMs. Every other Go runtime knob (`GODEBUG`, `GOMAXPROCS`, `GOMEMLIMIT`, `GOTRACEBACK`) is already denied. I found no other process-env variable that changes what prepare reads or runs (see "Confirmed" below). Glibc variables (`GCONV_PATH`, `HOSTALIASES`, `MALLOC_*`) do not matter: the binaries are static Go, the image is Alpine musl, and mise is the musl build.
fix: Add `GOGC` to `prepareDeniedExact`, with a table row. Do not deny a `GO` prefix: it would catch `GOOGLE_*` app variables.

[SEC-4] severity: low (correctness of a security-relevant statement)
where: `buildsecrets.go:105` (doc comment "A denied variable still reaches buildx as a secret and the container at run time"), `prepareEnv`'s WARN ("the build and the container still get it"), `runbook/prod-compose.md` "Build-time variables", `review/plan4/task-6.md`
problem: In a Railpack build, a denied variable is passed to buildx (`--secret id=K,…`), but Railpack mounts only `plan.Secrets` (`build_graph.go`: `for _, secret := range g.Plan.Secrets`). `plan.Secrets` is built from prepare's `--env` names, so a `prepareDenied` key never reaches any Railpack build step. Only Dockerfile builds (and the container at run time) get it. This fails safe: nothing leaks. But the operator text and the user text are wrong, and the WARN tells an operator that a value reached the build when it did not.
fix: Correct the WARN, the comment, the runbook and Task 12's help text: "Railpack builds do not see it; Dockerfile builds and the running container do." Optionally stop passing denied keys to buildx on the Railpack path. Railpack ignores them, so passing them only widens what buildkitd holds.

[SEC-5] severity: medium (tracked open item; this task widens it)
where: builder-wide, the shared `cp-builder`. Backlog "Builder isolation".
problem: This task gives Dockerfile builds secrets for the first time, and that adds a cross-tenant path through the layer cache, not only through cache mounts. BuildKit does not key a `RUN --mount=type=secret` step on the secret's value. `secrets-hash` changes the key only when the Dockerfile declares `ARG secrets-hash`. So a second user who builds the same base image, Dockerfile and context as a victim (a public repo, a fork, a template) gets the victim's cached layers on the shared builder. Those layers include everything a secret-using step produced: private packages fetched with the victim's `NPM_TOKEN`, or a value the step wrote to disk. Railpack builds are not affected, because their `secrets-hash` (per service, HMAC) goes into every secret-using step through the `/secrets-hash` mount.
fix: No code change before the existing owner. Add this vector ("layer reuse of secret-using Dockerfile steps across users") to the backlog "Builder isolation" item and to the Part 1 gate (Task 13) list next to cache mounts, and add a line to the runbook's "do not tell users cache mounts are private" note. If per-owner builders slip past first VM deploy, a stopgap is to build Dockerfile services that have variables with a per-service `--build-arg` that the frontend cannot ignore. That needs a frontend-level option, so per-owner builders remain the real fix.

## Open question (not introduced by Task 6; needs a real check)

[SEC-Q1] `RAILPACK_PACKAGES` (allowed) and the repo's `railpack.json` `packages` (Task 3/4) are resolved through `mise latest <spec>` on the worker host. mise accepts backend-qualified specs (`asdf:`, `vfox:`, `ubi:`, `go:`, `npm:`, …). `vfox:`/`asdf:` install a plugin (a git clone) and run its code (Lua or shell) to list versions. I did not run this. If mise in the image resolves such a spec, a tenant gets code execution on the worker host during prepare. That would be high, and it is already reachable through `railpack.json`, so it is not new in this task. The Engineer or Verifier should check it with the pinned mise in a throwaway environment, never the dev stack. If confirmed, before first VM deploy refuse package specs containing `:` (or allow only plain `name[@version]`) in both `RAILPACK_PACKAGES` and `railpack.json`, or land the prepare sandbox backlog item first.

## Confirmed (no finding)

- **Base env** (`exec.go:44-49`): the allow-list holds only operator-controlled names. Proxy URLs may carry operator credentials, and passing them to docker and railpack is intended. `HOME` and `DOCKER_CONFIG` keep `EnsureBuilder` working (Engineer evidence). Nothing needed is missing for docker, buildx or railpack. railpack reads only `GITHUB_TOKEN` and `PATH` from its env for mise. `Run` and `RunEnv` both use `baseEnv`. `RunEnv` refuses `git`. git keeps `gitEnv` (shared `passEnv`, same list as before).
- **mise env is closed**: Railpack 0.46.2 `core/mise/mise.go` runs mise with a fresh `cmd.Env`: `HOME=<cache>`, `MISE_{CACHE,DATA,STATE,SYSTEM_CONFIG}_DIR`, timeouts, `PATH=os.Getenv("PATH")` and `GITHUB_TOKEN` (read from railpack's own env). It never uses `os.Environ()`. So user variables in prepare's env never reach mise. The `MISE_*` deny (deviation 1) is defence in depth: keep it. `GIT_*`, `NODE_OPTIONS`, `BASH_ENV` and the like are irrelevant at 0.46.2, because prepare starts no other subprocess. Add "re-check that mise's env is still closed and that prepare starts no other subprocess" to the Railpack-bump checklist. Side effect for the runbook: mise does not get the proxy variables, so mise version lookups behind an egress proxy fail.
- **Token**: `GITHUB_TOKEN` is set only in `prepareEnv`. A user `GITHUB_TOKEN`/`github_token` is denied (upper-cased compare), so it cannot override or capture the worker token. buildx's argv and env never hold it (test). It is first on the prepare scrub list. A user `GITHUB_API_TOKEN` is not denied, but it never reaches mise (closed env), so it does not matter.
- **Argv and secret ids**: `ValidEnvKey` (`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`, at most 256 bytes) rules out `,`, `=`, quotes and a leading `-`. So `--secret id=K,env=CP_BUILD_SECRET_n` cannot be turned into `src=/host/path`, and a bare `--env K` cannot become a flag. Values never reach an argv. The user's key never becomes a docker process variable (indirection), so `DOCKER_HOST` cannot redirect the client.
- **`RAILPACK_*` allow-list**: `INSTALL_CMD` runs inside BuildKit, not on the host. `PACKAGES`: see SEC-Q1. `BUILD_APT_PACKAGES`/`DEPLOY_APT_PACKAGES` go into the plan only. `DISABLE_CACHES` is harmless. None of them names a host path. The host-path names (`STATIC_FILE_ROOT`, `SPA_OUTPUT_DIR`, `PHP_ROOT_DIR`), `CONFIG_FILE`, `VERBOSE`, the commands and per-provider names are all denied. The allow-list match is exact and case-sensitive, and any other casing is denied.
- **`secrets-hash`**: HMAC-SHA256 keyed by `DeriveKey(ENV_ENCRYPTION_KEY, "build-secrets-hash")`, a separate label from `build-cache-key`. Input is the service ID plus `K`,`V` with 8-byte length prefixes, which gives an unambiguous encoding and different hashes for different services. A recorded hash cannot be brute-forced offline without the key. It shows only whether the same service's values are unchanged, and only its owner can see it: inside their own build at `/secrets-hash` (Railpack), or in `docker history` when their Dockerfile uses the ARG. Deviation 3 (also on Dockerfile builds) is acceptable from a security view. The cost is only the unused-build-arg warning.
- **Fail closed**: `BuildAndPush` checks `envRunner()` before `EnsureBuilder` when values exist. `runBuild` uses `Run` only when there are no values. A key that is not 32 bytes, or a run-only runner, gives `ErrWorkerMisconfigured`, which maps to the fixed tenant-visible `worker_misconfigured`. `railpack()` checks `envRunner()` before prepare. There is no `os.Setenv`.
- **Temporal, DB, logs**: the decrypted env stays inside `BuildImage`. `BuildInput` carries only the deployment ID. `BuildOutput` (Image, Builder, scrubbed `Info`, Providers, Settings) has no values. Log lines name keys only. The sentinel test covers argv, slog and build info on the success path. The failure path is SEC-1.
- **Docs** (`a9bc6d5` (squashed into `e511293`)): the token and base-env statements in the runbook and CLAUDE.md now match the code, except the SEC-4 wording.

RESULT: FINDINGS (critical 0, high 0, medium 2 [SEC-1; SEC-5 tracked], low 3 [SEC-2, SEC-3, SEC-4]; 1 open question SEC-Q1 to verify)
