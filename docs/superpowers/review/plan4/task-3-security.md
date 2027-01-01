# Plan 4 Task 3: Security review (commit d8156c7 (squashed into 89d0642))

**Verdict: PASS WITH FIXES.** No critical, high or medium finding. Before Task 4 starts, fix SEC-3 and SEC-4. Each is a few lines. SEC-1 and SEC-2 are obligations for Tasks 4 and 6, which pass the token to `railpack prepare` and add the base env. SEC-5 through SEC-8 are hardening and documentation.

Scope: `git show d8156c7` (squashed into 89d0642) against plan Task 3 (`plans/2026-10-11-go-plan4-railway.md`) and the CTO-1 ruling (`review/decisions.md`, 2026-12-29). Railpack v0.46.2 source read: `core/mise/mise.go`, `core/mise/install.go`, `core/generate/mise_step_builder.go`.

## Tools

```
go test -race ./internal/config/ ./internal/worker/build/ ./cmd/worker/
ok  infrapilot/internal/config        1.183s
ok  infrapilot/internal/worker/build  1.971s
ok  infrapilot/cmd/worker             1.643s

govulncheck ./...                     No vulnerabilities found. (exit 0)

gitleaks detect --log-opts="d8156c7^!"  1 commits scanned ... no leaks found (exit 0)

gosec -quiet ./...                    Issues: 2 (exit 1)
  internal/runtime/logstream.go:61  G204  pre-existing, the docker logs argv (not in this commit)
  internal/runtime/exec.go:64       G204  pre-existing, the Runner itself (by design: argv, no shell)
```

gosec 2.29.0 printed "export data version 5 is greater than maximum supported version 4" import errors for several packages. Its analysis is therefore partial: the gosec binary is older than the Go toolchain. I reviewed the new Go code (`startup.go`, `toolchain.go`, `config.go`) by hand. Neither G204 hit is in this commit, and both are the accepted runner pattern.

## Pins checked independently

- mise `SHASUMS256.txt` for v2026.12.12 (fetched with curl):
  `bbd0bebac1ebd8a21a2bdc6e6b2727bbcb8ccaae7a28962e5f10c7dcb70df05b  ./mise-v2026.12.12-linux-arm64-musl.tar.gz`
  `c5aa34194e0c71f0b6d405f7a1582dfac14026a53289a97757e10e670577411a  ./mise-v2026.12.12-linux-x64-musl.tar.gz`
  The GitHub asset `digest` fields from `gh api` match, and so does a local `shasum -a 256` of the downloaded arm64 tarball. The Dockerfile `MISE_SHA256_ARM64` and `MISE_SHA256_AMD64` values are **correct**.
- Railpack v0.46.2 `core/mise/version.txt` = `2026.12.12`. This matches `build.RailpackMiseVersion` and the Dockerfile `ARG MISE_VERSION`.
- Railpack v0.46.2 `checksums.txt`: the musl arm64 (`0b78b33a…c779984`), musl x86_64 (`95342c70…ebca6c`) and darwin arm64 (`e7247df2…aa5476`) values match `review/plan4/task-3.md`. A local hash of the arm64 musl tarball matches.
- `gh api .../releases/tags/...` `.immutable` returns `true` for both railpack v0.46.2 and mise v2026.12.12.
- Tarball contents: railpack contains `LICENSE`, `README.md` and `railpack` (regular file, 0755) at the root. mise contains `mise/bin/mise` (regular file, 0755), plus `mise/bin/mise.d`, man pages and shell files, which are not extracted.

## Verified correct (no finding)

- **`install-railpack.sh`.**
  - It uses `set -euo pipefail` and checks the version format before anything is interpolated.
  - OS and arch are mapped as the plan specifies. Anything else aborts.
  - curl runs with `--fail --proto '=https' --tlsv1.2`. libcurl's allowed protocols also apply to redirect targets, so a redirect cannot downgrade the transfer. `--connect-timeout` and `--max-time` are set.
  - The awk match on `checksums.txt` is an exact match on field 2, with only the `./` and `*` prefixes tolerated. The script requires exactly one matching line and 64 lowercase hex characters. It compares the hash before extraction.
  - `tar` extracts only the `railpack` member. A symlink, or a missing file, is refused.
  - The install is `install -m 0755` to `.new`, then `mv -f`, so a reader never sees a half-written binary.
  - The temp directory comes from `mktemp -d` with an `EXIT` trap. The binary is executed only after verification, and nothing is piped to `sh`.
- **Dockerfile `railpack` stage.**
  - The mise hash is pinned in the repo, and `sha256sum -c` fails the image build on a mismatch.
  - Only `mise/bin/mise` is extracted, and the `test ! -L` guard refuses a symlink. Under `set -e`, a failing first `test -f` does not stop the shell. The `install` that follows then fails, so the build still fails closed.
  - Both binaries are copied `--chown=root:root --chmod=0755` onto the read-only rootfs. bash and curl stay in the builder stage.
- **`linkRailpackMise`.**
  - It requires an absolute `RAILPACK_MISE_BIN`, the exact basename and a regular file.
  - It refuses a symlinked base directory or parent, a non-symlink at the link path, and a link to another target. An empty value disables it.
  - The tests cover each case.
  - The prod premise holds: the worker's `/tmp` is a private tmpfs that is empty at every container start, and nothing else runs in the container before startup. The startup check-then-symlink sequence has no attacker that could race it in prod (see SEC-3 for other hosts).
- **`CheckRailpack`.**
  - It runs through the Runner (argv only) with a 30 s timeout.
  - It takes the first `\b\d+\.\d+\.\d+\b` and requires exact equality, so `0.46.20` and `10.46.2` are refused (tested).
  - The error repeats only the parsed version, never raw output.
  - `RAILPACK_VERSION` is validated with `^\d+\.\d+\.\d+$` before it is used in the frontend image tag.
- **`RAILPACK_GITHUB_TOKEN` in config.**
  - It is trimmed, and `LogValue` shows only `railpackGitHubTokenSet`.
  - `Config.String()` goes through `LogValue`. The test covers JSON and text handlers and `%v`, `%+v`, `%s` and `%#v`.
  - Nothing in this commit uses the token beyond config. The `.env.production.example` and runbook wording says "no scopes".

## Findings

```
[SEC-1] severity: low (must-carry to Task 4/6)
where: Railpack v0.46.2 core/mise/mise.go runCmdWithEnv (upstream); consumer: Task 4/6 `railpack prepare` invocation
problem: Railpack logs the full mise environment at debug level, GITHUB_TOKEN included:
  log.Debugf("Running mise command %s with env: %v", cmdStr, cmd.Env)
  If `prepare` runs with `--verbose`, or Railpack's log level is otherwise debug, the operator's
  RAILPACK_GITHUB_TOKEN is written to prepare's stderr. Task 4/6 surfaces that output in the owner's build log
  and detect card, so one tenant would see the operator's token. Impact is limited because the token has no
  scopes: a holder can only spend its API rate limit.
evidence: upstream source quoted above; `cmd.Env = append(cmd.Env, fmt.Sprintf("GITHUB_TOKEN=%s", m.githubToken))` precedes it.
fix: Task 4/6:
  (a) never pass `--verbose` or a debug log level to `railpack prepare`, and add a FakeRunner test asserting the argv;
  (b) as defence in depth, replace the token value with `[REDACTED]` in prepare's stdout and stderr before any
      line reaches a log, an error, the DetectRun row or Temporal history;
  (c) test (b) with a fake prepare that echoes the token.
```

```
[SEC-2] severity: low (closed by Task 6 CTO-2 base env)
where: control-plane-go/internal/runtime/exec.go:64-71 (cmd.Env is set only for git); docs: runbook prod-compose.md "never to buildx", .claude/CLAUDE.md
problem: Today every non-git command the worker runs inherits os.Environ(). That includes RAILPACK_GITHUB_TOKEN
  (and DATABASE_URL and the other secrets, which predates this commit). So `docker` and `docker buildx` already
  receive the token in their process environment. buildx forwards an env var into BuildKit only when
  `--build-arg NAME` or `--secret ...,env=NAME` names it, so there is no leak today. But the documented
  guarantee, "passed only to `railpack prepare`... never to buildx", is not yet true at the process level.
fix: Task 6 (CTO-2):
  - leave RAILPACK_GITHUB_TOKEN and GITHUB_TOKEN out of the allow-listed base env;
  - set GITHUB_TOKEN explicitly from cfg.RailpackGitHubToken, and for `railpack prepare` only;
  - test that neither name reaches Run, RunEnv or RunStream for docker or buildx;
  - keep GITHUB_TOKEN on the user-variable deny-list for prepare, as CTO-2 already lists.
```

```
[SEC-3] severity: low
where: control-plane-go/cmd/worker/startup.go:103-125 (linkRailpackMise)
problem: os.MkdirAll(baseDir, 0o700) does not change the owner or mode of directories that already exist, and the
  Lstat loop checks only "is a directory, not a symlink". On a host where /tmp is shared, another local user can do
  either of the following:
  - pre-create /tmp/railpack, owned by them and mode 0777, then replace mise-<ver> after the startup check;
  - win the window between Lstat and Symlink.
  Either way, Railpack's os.Stat then accepts their file, and the worker runs it as mise with the worker's uid,
  GITHUB_TOKEN included. A host like that is any worker binary run with RAILPACK_MISE_BIN outside the prod image,
  or a future compose change that drops the tmpfs. In the prod compose /tmp is a private, fresh tmpfs, so this is
  not exploitable today. The Engineer's note ("existing /tmp/railpack/mise with other perms is not chmod'ed")
  is this gap.
fix: after MkdirAll, for both /tmp/railpack and /tmp/railpack/mise, Lstat and require:
  - the directory is owned by the worker (Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()));
  - mode&0o022 == 0, i.e. no group or other write.
  Refuse with a RAILPACK_MISE_BIN error otherwise. Optionally, chmod 0700 a directory the worker owns.
  Add a test for a 0777 directory and one for a directory owned by someone else (the second can be skipped
  when not running as root).
  Dev-Mac note for the runbook: without RAILPACK_MISE_BIN, Railpack itself installs into /tmp/railpack/mise
  (MkdirAll 0755). That is upstream behaviour on a shared /tmp and is accepted for the single-user dev machine.
```

```
[SEC-4] severity: low
where: control-plane-go/docker-compose.prod.yml:201-202 (worker `tmpfs: - /tmp`)
problem: CTO-1 depends on /tmp being noexec, but the compose file relies on Docker's `--tmpfs` defaults instead
  of stating the option. Two kinds of change would silently remove noexec:
  - a rewrite to the long syntax (`type: tmpfs`), whose defaults differ;
  - an added option list without `noexec`.
  Neither would break a test. The tmpfs also has no size limit. Railpack keeps mise's cache, data and state
  under /tmp/railpack/mise (HOME is set there), and build temp files land in /tmp too. Both grow in the
  worker's memory: a repo that makes mise list many versions, or concurrent builds, can push the worker toward
  OOM.
fix: write `- /tmp:rw,noexec,nosuid,nodev,size=512m` (choose the size). Extend TestDockerfilePinsMatchConfig,
  or add a compose test, asserting that the worker's /tmp entry contains `noexec`. Task 13's image smoke should
  read `/proc/mounts` in the worker container and assert `/tmp` shows noexec.
```

```
[SEC-5] severity: info (correction to the CTO-1 rationale; input to Task 4)
where: CTO-1 ruling ("anything else mise tried to fetch and run there fails closed"); docker-compose.prod.yml:199-200 comment
problem: noexec blocks only execve of files on /tmp. It does not stop code that is interpreted:
  - mise's vfox plugins are Lua that mise runs in-process;
  - a script run as `sh <file>` is read, not executed.
  So for anything mise fetches at prepare time, the real guard is Railpack's env:
  - MISE_SAFE=1 and MISE_PARANOID=1 for `list --current` (repo config);
  - MISE_NO_CONFIG=1 and MISE_PARANOID=1 for `latest` and `ls-remote`.
  noexec does not provide that guard.
fix: no code change in Task 3. Task 4: add a fixture repo whose mise.toml declares a plugin-backed tool (a
  `vfox:` or `asdf:` tool with a plugin URL). Assert that `railpack prepare` neither fetches nor runs it (the
  integration test with the real CLI), or that Detect refuses it. Reword the compose comment to say that noexec
  blocks binaries only.
```

```
[SEC-6] severity: low (defence in depth; plan-conformant)
where: control-plane-go/scripts/install-railpack.sh:54-62; control-plane-go/cmd/worker/Dockerfile:29
problem: The Railpack asset is checked against `checksums.txt` from the same release. The plan asks for exactly
  that, and the script does it correctly. But this protects only against corruption in transit. If someone
  could replace the release, nothing in the repo pins the expected hash. mise, in contrast, is pinned in the
  Dockerfile. GitHub immutable releases (verified `immutable: true` for v0.46.2) largely cover this today.
fix (optional): pin RAILPACK_SHA256_AMD64 and RAILPACK_SHA256_ARM64 as Dockerfile ARGs. They are already recorded
  in task-3.md. Let the script take an optional third argument, an expected sha256, that must also match the
  checksums.txt line. Then the image build fails if either source disagrees.
```

```
[SEC-7] severity: info
where: docs/superpowers/runbook/prod-compose.md:65 (Worker egress list)
problem: Hosts that mise and Railpack contact at prepare time are missing from the list:
  - `mise-versions.jdx.dev`: mise's default versions host for `latest` and `ls-remote`;
  - `mise.jdx.dev`: mise's own version and update check, which is the network check in the Engineer's note
    (harmless, with no self-update under Railpack's env);
  - `raw.githubusercontent.com`: aqua registry and plugin metadata.
  The firewall is a deny-list of private ranges and metadata, so nothing breaks. But the list is presented as
  the input for FS-6.
fix: add the three hosts. Note that mise's version check is expected and harmless.
```

```
[SEC-8] severity: info
where: control-plane-go/cmd/worker/Dockerfile:27-33
problem: The two binaries take their arch from different places:
  - mise: `TARGETARCH`;
  - railpack: install-railpack.sh's `uname -m` in the same stage.
  They agree today, because the stage runs on the target platform. A later `FROM --platform=$BUILDPLATFORM`
  (a common cross-build speed-up) would install a railpack for the wrong arch. This fails closed: exec fails,
  then CheckRailpack refuses to start the worker. So it is a robustness note, not a hole.
fix: either note "this stage must run on the target platform" next to `FROM alpine:3.23 AS railpack`, or let the
  script accept an arch override from TARGETARCH.
```

RESULT: FINDINGS (critical 0, high 0, medium 0, low 5 [SEC-1, SEC-2, SEC-3, SEC-4, SEC-6], info 3 [SEC-5, SEC-7, SEC-8])
