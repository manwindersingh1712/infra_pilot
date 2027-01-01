# Plan 4 Task 3: Staff review (`d8156c7` (squashed into `89d0642`) feat(go): pinned railpack CLI and frontend)

**Verdict: APPROVE.** No critical, high or medium findings against this commit. 6 low (fix now or batch them with Task 4), plus 1 medium forward item for the Task 4/5/6 plan text (STAFF-7), which does not block Task 3.

Checked: `go build ./... && go vet ./... && golangci-lint run ./...` (0 issues); `go test -race -short -p 2 ./internal/config/ ./internal/worker/build/ ./cmd/worker/` (all ok). Local `~/bin/railpack --version` prints `railpack version 0.46.2`, which the stricter parser accepts. Read Railpack v0.46.2 `core/mise/mise.go` (`runCmdWithEnv`) to check the CTO-1 link design: mise runs with `HOME`/`MISE_*_DIR` under `/tmp/railpack/mise` and `cmd.Dir` there, so a 0700 dir owned by the worker user is enough, and nothing needs exec on `/tmp` except the link target, which lives on the root fs. The design holds. Task 13's image smoke still has to prove it end to end.

## Fit with the task and the CTO-1 ruling

Everything the task lists is present: config fields and bounds (`num` like `HEALTH_TIMEOUT_SECONDS`), `RailpackFrontend()`, `build.CheckRailpack` on a `runtime.Runner`, `build.RailpackMiseVersion`, the Dockerfile railpack stage with mise sha256 `ARG`s, the final image's `/opt/railpack/mise-<ver>` + `ENV RAILPACK_MISE_BIN`, the startup link, compose (`RAILPACK_MISE_BIN`, optional token, `/tmp` still a default noexec tmpfs), `.env.production.example`, the runbook (toolchain plus the egress list for FS-6), CLAUDE.md, `smoke-worker.sh`, and the pins recorded in `task-3.md`. Nothing is out of scope.

Engineer deviations, all accepted:
- **Exact version match instead of "contains".** Correct: "contains" would accept `0.46.20` or `10.46.2`, and the CLI and frontend tag must be the same release. The test pins both cases. (See STAFF-4 for two edge cases.)
- **`toolchain.go` instead of putting the check in `railpack.go`.** Fine. Task 4 creates `railpack.go` for `prepare`; keeping the startup pin and check apart avoids a merge collision. Task 4 should keep all `prepare` exec code in `railpack.go` and leave `toolchain.go` alone.
- **Extra link checks** (absolute path, regular file, symlinked base or parent dir). Justified: `MkdirAll` follows symlinks, and the tests cover each refusal. Matches `checkLegacyVolumeRoot`'s style.
- **`railpackGitHubTokenSet` bool in `LogValue`.** Consistent with `clickHousePasswordSet`. The value never appears (the test uses the JSON and text handlers plus `%v/%+v/%s/%#v`).

Design: `CheckRailpack` takes a `Runner` (testable with `FakeRunner`; startup's git check still uses `exec.Command` directly, the documented exception). The link function sits in `startup.go` next to `checkLegacyVolumeRoot` with the same error style ("RAILPACK_MISE_BIN: …"). Startup order in `main.go` (git → railpack → mise link → key fingerprint) is sensible, and each error path calls `cancel()` like its neighbours.

Tests: meaningful overall. The Dockerfile pin test (`dockerfileArg`) catches a missing ARG and two ARGs with different defaults, which matters because `MISE_VERSION` is declared in two stages. It also checks the compose `RAILPACK_MISE_BIN` line and the hash format, so a one-place bump fails `go test`. The `linkRailpackMise` table covers every refusal the plan lists plus the extras, and asserts that the error names the setting.

## Findings

```
[STAFF-1] severity: low
where: control-plane-go/internal/worker/build/toolchain_test.go:56-63 (TestRailpackMiseVersionPin)
problem: Tautological test: it asserts the constant equals the same literal. It can't catch a wrong value (the real check is Dockerfile ARG == constant, done in config_test), and it adds one more place to edit on every Railpack bump.
evidence: `if RailpackMiseVersion != "2026.12.12"`.
fix: Delete it. The comment on the constant and TestDockerfilePinsMatchConfig already cover the bump procedure.
```

```
[STAFF-2] severity: low
where: control-plane-go/internal/config/config_test.go:15 (import "infrapilot/internal/worker/build"), TestDockerfilePinsMatchConfig
problem: config's in-package test imports the worker's build package (which pulls in runtime, gitsrc, etc.). If build ever imports config (for example, if a later task passes Config into Builder instead of fields), this becomes an import cycle in the test build. The pins also concern the worker image, not config parsing.
evidence: config_test.go imports build only for build.RailpackMiseVersion.
fix: Optional. Move the MISE_VERSION/compose half of the test to cmd/worker/startup_test.go (cmd/worker already imports both config and build), and keep the RAILPACK_VERSION half in config_test. If it stays as is, note in Task 5 that Builder must keep taking plain fields.
```

```
[STAFF-3] severity: low
where: control-plane-go/cmd/worker/Dockerfile:22-27 (railpack stage) and scripts/install-railpack.sh:28-32
problem: Two different arch sources in one stage. The railpack binary is chosen by `uname -m` inside the script, mise by `${TARGETARCH:-$(uname -m)}`. Today they agree (the stage has no --platform=$BUILDPLATFORM, so it runs as the target, emulated when needed). If someone later adds `FROM --platform=$BUILDPLATFORM` to speed up cross builds (a common edit), mise would follow the target while railpack follows the build host, giving a wrong-arch railpack in the image. The plan text says the script picks the asset by TARGETARCH.
evidence: install-railpack.sh `case "$(uname -m)"`; Dockerfile mise RUN `case "${TARGETARCH:-$(uname -m)}"`.
fix: Let the script honour an optional `RAILPACK_ARCH` (or `TARGETARCH`) env, mapped the same way, and pass `TARGETARCH` to it in the Dockerfile. Or add a one-line comment on the stage: "must not use --platform=$BUILDPLATFORM: the script uses uname -m".
```

```
[STAFF-4] severity: low
where: control-plane-go/internal/worker/build/toolchain.go:23,36
problem: The "exact" match has two edge cases. (a) A prerelease or build suffix passes: "railpack version 0.46.2-rc.1" extracts 0.46.2, because `\b` matches before `-`. (b) A `v`-prefixed output ("railpack v0.47.0") is not parsed at all, because there is no word boundary between `v` and `0`, so it reports "cannot read a version" instead of "0.47.0 found". (a) is the one that matters: the frontend tag v0.46.2 would then run against an rc CLI.
evidence: regexp `\b(\d+\.\d+\.\d+)\b`; the tests cover 0.46.20 and 10.46.2 but not a suffix or a v prefix.
fix: Use `(?:^|[^\w.])v?(\d+\.\d+\.\d+)(?:[^\w.+-]|$)` (or split the output on whitespace and compare the token after trimming a leading "v"), and add the cases "0.46.2-rc.1" (refused) and "v0.46.2" (accepted) to TestCheckRailpackRefusesAnotherVersion/AcceptsThePinnedVersion.
```

```
[STAFF-5] severity: low
where: control-plane-go/cmd/worker/main.go:85-92, internal/config/config.go RequireWorker
problem: When the worker runs outside the image (binary on a VM host, or a custom image) with APP_ENV=production and no RAILPACK_MISE_BIN, Railpack silently downloads an unverified mise. CTO-1 accepted that only for the single-user dev Mac. Today nothing says that a production worker is on the unverified path.
evidence: linkRailpackMise returns nil for an empty miseBin, and there is no log line in that branch.
fix: In main.go, `if cfg.RailpackMiseBin == "" && !cfg.IsDevelopment() { logger.Warn("RAILPACK_MISE_BIN is empty: railpack will download mise unverified at first prepare (use the worker image)") }`. A WARN, not a refusal, so non-compose dev setups keep working.
```

```
[STAFF-6] severity: low
where: .claude/CLAUDE.md:15 (Repository Structure, scripts line); docs/superpowers/runbook/prod-compose.md "Railpack toolchain" bump list; control-plane-go/.env.production.example:53-59
problem: Docs are accurate but incomplete in three places.
 (a) The CLAUDE.md repository tree still lists `scripts/` as "smoke-worker.sh, smoke-prod.sh, e2e-temporal.sh, compare-api.sh", without install-railpack.sh.
 (b) The runbook's bump list leaves out the docs and literals that repeat the version (CLAUDE.md env list and dev command, `.env.production.example`, the smoke-worker.sh hint, STAFF-1's test literal if kept). Only the ones listed are test-guarded, which is fine, but the list says "together".
 (c) `.env.production.example` shows `# RAILPACK_VERSION=0.46.2`. Because the compose file uses `env_file: .env.production`, an operator who uncomments it pins the old version, and the next image bump then stops the worker at startup. The comment says it "must match the image" but not "leave it unset".
fix: (a) Add install-railpack.sh to the tree line. (b) Add "and the docs that quote it (CLAUDE.md, .env.production.example)" to the bump sentence. (c) Change the example comment to "Leave these unset: the defaults match the worker image."
```

```
[STAFF-7] severity: medium (forward: plan text for Tasks 4/5/6, not this commit)
where: docs/superpowers/plans/2026-10-11-go-plan4-railway.md Task 4 (Detect is a Builder method; step 4 token/env), Task 5 (adds Builder.RailpackBin/PrepareTimeout)
problem: Task 4 as written can't consume what Task 3 produced without one of these being decided:
 (a) `func (b Builder) Detect` runs `railpack prepare` with RailpackPrepareTimeout, but Task 5 is the task that adds `Builder.RailpackBin`, `RailpackFrontend` and `PrepareTimeout`. Task 4 needs at least RailpackBin and PrepareTimeout (and the token), so it should add them, and Task 5 should only wire `RailpackFrontend` into buildx.
 (b) "with RAILPACK_GITHUB_TOKEN set, the worker adds GITHUB_TOKEN to prepare's env (Task 3)": Task 3 only parses the setting. Injecting it per command needs `RunEnv`, which is Task 6. Task 4 must not use os.Setenv("GITHUB_TOKEN") the way prepareEnv does for GIT_TERMINAL_PROMPT: every docker/buildx process would inherit it. So either Task 4 adds a minimal RunEnv, or the token stays unused until Task 6, and the runbook and CLAUDE.md sentence "passed only to railpack prepare" should say so until then.
 (c) Railpack v0.46.2 `core/mise/mise.go` runCmdWithEnv does `log.Debugf("Running mise command %s with env: %v", cmdStr, cmd.Env)`, and that env includes `GITHUB_TOKEN=<token>`. Task 4 must never run prepare with `--verbose` or a debug log level, because its stderr/stdout reaches hints and the build log. Pin it with an args test (no `--verbose`/`-v`).
 (d) Until Task 6's allow-listed base env (CTO-2c), ExecRunner passes the worker's whole environment to every non-git command, so `RAILPACK_GITHUB_TOKEN` (as well as DATABASE_URL and the rest) is in the docker/buildx process env today. It is not passed as a build arg or secret, so the runbook's "never to buildx" holds for build inputs, but Task 6's base-env test should also assert that RAILPACK_GITHUB_TOKEN is absent.
evidence: plan lines ~232-300 (Task 4 interfaces/step 4, Task 5 Produces); internal/runtime/exec.go (non-git commands inherit os.Environ); Railpack mise.go runCmdWithEnv.
fix: Orchestrator: amend Task 4 to (a) add Builder.RailpackBin/PrepareTimeout/GitHubToken and have main.go pass them, (b) state whether the token waits for Task 6's RunEnv, (c) add the no-verbose args assertion. Amend Task 6 to (d) add RAILPACK_GITHUB_TOKEN to the base-env absence test.
```

## What Task 4 needs from Task 3 (summary)

- `cfg.RailpackBin`, `cfg.RailpackPrepareTimeout`, `cfg.RailpackGitHubToken` passed into `build.Builder` (STAFF-7a). `cfg.RailpackFrontend()` is only needed by Task 5.
- On the prod image, `/tmp/railpack/mise/mise-2026.12.12` exists before the first `prepare` (startup link). On the dev Mac, Railpack downloads it on first use. `TestDetectReal` should skip when `railpack` is not on PATH (honouring `RAILPACK_BIN` is a nice extra).
- The `railpack-info.json` `railpackVersion` field could be cross-checked against `cfg.RailpackVersion` in Detect (cheap, optional): it catches a binary swapped after startup.
- Token handling rules from STAFF-7b/c.

RESULT: APPROVE (low: 6; forward medium for plan text: 1)
