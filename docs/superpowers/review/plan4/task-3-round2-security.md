# Plan 4 Task 3: Security review, fix round (d905659 (squashed into 89d0642)..b8a6192 (squashed into 89d0642))

**Verdict: PASS WITH FIXES.** SEC-1 through SEC-8 are closed in code or carried into the plan. No code change is needed in Task 3. One new low finding (SEC-R2-1) is a plan-text fix for Tasks 4 and 6: Railpack also turns on debug logging from the `RAILPACK_VERBOSE` environment variable, not only from `--verbose`. The CTO-2 deny-list does not include that variable, so a tenant could set it as a service variable. Make that edit to the uncommitted plan before Task 4 starts. SEC-R2-2 is informational.

Scope:
- `git diff d8156c7..b8a6192` (squashed into 89d0642);
- the uncommitted plan edits (`git diff -- docs/superpowers/plans/`);
- Railpack v0.46.2 source: shallow clone of tag `v0.46.2`, files `cmd/cli/main.go`, `cli/common.go` and `core/mise/mise.go`, plus a grep for every `os.Getenv`, `os.LookupEnv` and `os.Environ` call.

## Tools

```
go test -race -count=1 ./internal/config/ ./internal/worker/build/ ./cmd/worker/
ok  infrapilot/internal/config        1.153s
ok  infrapilot/internal/worker/build  1.839s
ok  infrapilot/cmd/worker             1.686s
  (-v: TestLinkRailpackMiseRefuses, TestCheckPrivateDirForeignOwner, TestDockerfileMisePinMatchesBuild,
   TestProdWorkerTmpIsNoexec PASS; TestLinkRailpackMiseRefusesForeignOwner SKIP, not root)

gitleaks detect --log-opts="d8156c7..b8a6192"   no leaks found

bash -n scripts/install-railpack.sh             ok
install-railpack.sh 0.46.2 <dir> NOTHEX         exit 1 "sha256 must be 64 lowercase hex digits"
RAILPACK_TARGET_ARCH='x86_64;id' ...            exit 1 "unsupported architecture: x86_64;id"
install-railpack.sh 0.46.2 <dir> a b            exit 1 usage
install-railpack.sh 0.46.2 <dir> <linux arm64 pin>   (on darwin arm64: wrong pin for this asset)
                                                exit 1 "sha256 mismatch ... pinned ...", nothing installed
RAILPACK_TARGET_ARCH=amd64 ... <darwin x86_64 hash>  exit 0, "(x86_64-apple-darwin)", --version skipped
```

Railpack v0.46.2 `checksums.txt` was fetched again with curl. The values match the Dockerfile:
- `0b78b33a…c779984` for `arm64-unknown-linux-musl` matches `RAILPACK_SHA256_ARM64`;
- `95342c70…ebca6c` for `x86_64-unknown-linux-musl` matches `RAILPACK_SHA256_AMD64`.

## Round-1 findings

### SEC-1 (closed by carry-forward, with the gap in SEC-R2-1)

The Task 4 carry-forward covers:
- no `--verbose` or debug flag, pinned by an argv test;
- a prepare-output scrub list, built in Task 4 and filled by Task 6.

The Task 6 carry-forward adds the token value to that scrub list. Two pieces are still missing:
- the env-var route to debug logging (SEC-R2-1);
- the explicit test from round-1 fix (c): a fake `prepare` that echoes the token, then a check that the token appears in no log, error, DetectRun row or history.

### SEC-2 (closed by carry-forward plus documentation)

The Task 6 carry-forward does the following:
- sets `GITHUB_TOKEN` only on `prepare`, through `RunEnv`;
- adds `GitHubToken` to `Builder`;
- extends the Step 1 test: `RAILPACK_GITHUB_TOKEN` is dropped from `baseEnv`, and neither name is in the buildx argv or env while `prepare`'s env holds `GITHUB_TOKEN`.

Until Task 6, the runbook, `.env.production.example` and CLAUDE.md now state the inheritance honestly. That is correct. Task 4 says "Never `os.Setenv` it", which is right.

### SEC-3 (closed)

`checkPrivateDir` runs `Lstat` on `/tmp/railpack` and on `/tmp/railpack/mise`. It requires each of them to be:
- a directory that is not a symlink;
- owned by the euid;
- without group or other write (`&0o022`).

It runs after `MkdirAll` and before the link is created. Tests cover a 0777 base directory, a 0770 parent, a foreign owner (`/`, and a root-only chown case) and the earlier symlink cases.

TOCTOU analysis:
- **Before the check.** An attacker can pre-create either directory, but it is then owned by them and refused. The worker is not root on the shared hosts this guards against. In prod it is root, with no other local user.
- **Between `MkdirAll` and `checkPrivateDir`.** A directory the worker created cannot be renamed or removed by another user, because the sticky bit on `/tmp` prevents it. If an attacker won the race and created it first, the owner check refuses it.
- **Between `checkPrivateDir` and `os.Symlink`.** Both directories are now known to be worker-owned and not writable by others, so no other uid can create, rename or delete an entry in `baseDir`. `os.Symlink` fails with EEXIST instead of overwriting.
- **The link target.** `/opt/railpack/mise-<ver>` is root-owned on the read-only rootfs.

Residual: SEC-R2-2 below. POSIX ACLs on Linux surface through the group mode bits (the ACL mask), so `&0o022` covers them. macOS ACLs do not, but `RAILPACK_MISE_BIN` is unset on the dev Mac. Not a finding.

### SEC-4 (closed)

The tmpfs entry is now `/tmp:rw,noexec,nosuid,nodev,size=1g`. The worker has no memory limit, so 1g bounds growth against host RAM, which is reasonable.

`TestProdWorkerTmpIsNoexec` parses the worker block's `- /tmp:<opts>` entry. It requires `noexec`, `nosuid`, `nodev` and `size=`, and it refuses `exec`. A volume mounted over `/tmp` would not be caught by this test. The Task 13 `/proc/mounts` check (plan diff, Part 1 gate) catches that at runtime. The plan wording is right.

### SEC-5 (closed by carry-forward)

- Task 4 now has the `mise-plugin` fixture (`vfox:`/`asdf:`) and the "no plugin dir under `/tmp/railpack/mise`" assertion.
- The compose comment now says that noexec blocks binaries only.
- Confirmed in the source: Railpack builds the mise `cmd.Env` from scratch (`cmd.Env = append(cmd.Env, ...)` on a nil slice). So no user or worker process variable (such as `MISE_*` URL overrides) reaches mise. Only `PATH` and `GITHUB_TOKEN` are copied in from the process.

### SEC-6 (closed)

Changes in the fix round:
- The Dockerfile pins `RAILPACK_SHA256_AMD64` and `RAILPACK_SHA256_ARM64`, and the values were verified above.
- The script's third argument is validated as `^[0-9a-f]{64}$` before it is used.
- The pin is compared after the `checksums.txt` match and before extraction. Both sources must agree, and a mismatch installs nothing (tested).
- `TestDockerfileMisePinMatchesBuild` checks that all four ARGs are 64 lowercase hex characters.

### SEC-7 (closed)

The runbook egress list now has `mise-versions.jdx.dev`, `mise.jdx.dev` (with the note that its version check is harmless) and `raw.githubusercontent.com`.

### SEC-8 (closed)

The Dockerfile has one `case` on `${TARGETARCH:?...}`, which fails closed when BuildKit is absent. It feeds both `rp_sum` and the mise arch and sum, and passes `RAILPACK_TARGET_ARCH="$TARGETARCH"` to the script.

## New code checked (no finding)

- **`RAILPACK_TARGET_ARCH` in the script.**
  - It reads `${RAILPACK_TARGET_ARCH:-$(uname -m)}`, which is safe under `set -u`.
  - The value is matched against four fixed literals, and anything else aborts (tested with an injection-shaped value).
  - The OS still comes from `uname -s`.
- **Skipping `--version` when an arch is given.**
  - The image build no longer executes the downloaded binary. That is acceptable, because the binary is hash-verified twice.
  - The worker's `CheckRailpack` runs it at startup and refuses any other version.
  - Task 3 Step 2-4 runs `docker run ... railpack --version` against the image.
  - On a host, the binary was never executed before verification either.
- **`railpackReportedVersion` (STAFF-4).**
  - It takes the first whitespace field that starts with `v?\d` and compares it whole, so `-rc.1` and `+build` suffixes are refused (tested).
  - The error now quotes one field of the operator's own binary output with `%q`. That is bounded and not attacker data.
- **`logRailpackMise` (STAFF-5).** It logs a WARN outside development when `RAILPACK_MISE_BIN` is empty, and it logs no secret.
- **`TestCheckPrivateDirForeignOwner`.** It uses `/`, which is read-only. No filesystem side effect.

## New findings

```
[SEC-R2-1] severity: low (plan text, must land before Task 4)
where: plan Task 4 carry-forward "Never pass --verbose (or any debug/log-level flag)"; plan Task 6 CTO-2 prepareDenied list
problem: Railpack v0.46.2 also enables debug logging from the process environment:
  cmd/cli/main.go:  &urfave.BoolFlag{Name: "verbose", Sources: urfave.EnvVars("RAILPACK_VERBOSE"), ...}
  configureLogging(verbose) -> log.SetLevel(log.DebugLevel)
  core/mise/mise.go: log.Debugf("Running mise command %s with env: %v", cmdStr, cmd.Env)   // GITHUB_TOKEN included
  Task 6 gives `prepare` the user's service variables as process env, and the prepareDenied list does not contain
  RAILPACK_VERBOSE. A tenant who sets the service variable RAILPACK_VERBOSE=1 would therefore turn on debug logging,
  and prepare's stderr, which feeds their own build log, detect card or hints, would carry the operator's GITHUB_TOKEN.
  It also prints the mise command's stdout and stderr. The argv test from the SEC-1 carry-forward cannot catch this.
  Only the scrub catches it, and only if the scrub covers every output path. Impact is limited (the token has no
  scopes; a holder can spend its rate limit), but the exposure is under tenant control.
  Every other process-env read in Railpack v0.46.2 is already denied or harmless:
  - denied: BUILDKIT_HOST, DOCKER_DEFAULT_PLATFORM, GITHUB_TOKEN, PATH;
  - harmless: FORCE_COLOR, NO_COLOR.
fix (plan text only):
  - Task 4 carry-forward: "no `--verbose` flag and no `RAILPACK_VERBOSE` in prepare's env". The argv/env test
    asserts both.
  - Task 6 CTO-2 deny-list: add `RAILPACK_VERBOSE`. Better: deny `RAILPACK_*` except the names Railpack documents
    as build config. Those reach prepare through `--env` and are what Railway users set, so check that list against
    `core/app/environment.go` before choosing.
  - Add a prepareDenied table row for `RAILPACK_VERBOSE`.
  - Add SEC-1 test (c), missing from both carry-forwards: a fake prepare that echoes the token (to stdout and to
    stderr). Assert the token appears in no log line, error, DetectRun row, hint or Temporal payload.
  - Bumping Railpack: re-grep its source for os.Getenv/LookupEnv and urfave `Sources:`. Add that step to the
    runbook bump list.
```

```
[SEC-R2-2] severity: info
where: control-plane-go/cmd/worker/startup.go linkRailpackMise / checkPrivateDir
problem: The TOCTOU guarantee depends on /tmp (the parent of /tmp/railpack, which is not checked) having the
  sticky bit. Without it, any user with write access to /tmp could rename the verified /tmp/railpack away after
  the check and plant their own. Every standard /tmp is 1777, and so is Docker's tmpfs (the kernel default mode
  is 1777; the compose options do not change it). So this is not exploitable anywhere the worker runs.
fix (optional): in checkPrivateDir's caller, also Lstat filepath.Dir(filepath.Dir(baseDir)). Require that it is
  not writable by others, or that it has os.ModeSticky.
```

RESULT: PASS WITH FIXES (critical 0, high 0, medium 0, low 1 [SEC-R2-1, plan text], info 1 [SEC-R2-2]). SEC-1..SEC-8 closed or carried correctly.
