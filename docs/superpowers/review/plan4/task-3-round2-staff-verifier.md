# Plan 4 Task 3, fix round 1: Staff + Verifier re-review

**RESULT: APPROVE / PASS.** STAFF-1 to STAFF-6 are closed and the fixes hold up. The uncommitted plan carry-forwards cover STAFF-7 (a) to (d). There are no new findings at critical, high, medium or low severity. Two informational notes follow at the end.

Reviewer: combined Staff + Verifier, 2026-12-30. HEAD = `b8a6192f830e553a5f3c22c8971d01775e342942` (squashed into `89d0642`) (`go-migration`). Fix commits `d905659..b8a6192` (squashed into 89d0642), reviewed as `git diff d8156c7..b8a6192` (squashed into 89d0642) plus `git diff -- docs/superpowers/plans/` (uncommitted). No code was changed and nothing was committed. The dev stack was not touched: no compose up/down and no prune. The only compose command was a read-only `docker compose -p verify3b ... config --no-interpolate`. `git status --short` is unchanged, apart from this file.

## Staff findings

| ID | Status | Evidence |
|---|---|---|
| STAFF-1 (tautological pin test) | Closed | `TestRailpackMiseVersionPin` was removed from `toolchain_test.go` in `5983a3a` (squashed into `89d0642`). The bump procedure now points to the runbook. |
| STAFF-2 (config test imports build) | Closed | `config_test.go` no longer imports `internal/worker/build`. `TestDockerfileRailpackVersionMatchesConfig` keeps only the RAILPACK_VERSION half. The MISE_VERSION, compose and hash checks moved to `cmd/worker/startup_test.go` (`TestDockerfileMisePinMatchesBuild`), which already imports both packages. The compose check is now scoped to the worker service block (`prodWorkerService`), which is stricter than the old whole-file `Contains`. |
| STAFF-3 (two arch sources) | Closed | The Dockerfile `case "${TARGETARCH:?...}"` picks both `rp_sum` and the mise arch, and passes `RAILPACK_TARGET_ARCH="$TARGETARCH"` to the script. The script uses `${RAILPACK_TARGET_ARCH:-$(uname -m)}`. A missing TARGETARCH (a non-BuildKit build) now fails loudly instead of falling back to `uname -m`. The Dockerfile comment says the layout is safe under `--platform=$BUILDPLATFORM`. |
| STAFF-4 (version parse edge cases) | Closed | `railpackReportedVersion` takes the first whitespace-separated word that matches `^v?\d`, strips a leading `v`, and compares the whole word. Tests: `v0.46.2`, `0.46.2` and `v0.46.2\n` are accepted. `0.46.2-rc.1`, `0.46.2+build.5`, `v0.46.2-rc.1`, `0.46.20` and `10.46.2` are refused, and the error quotes the version it found. Anything unexpected in the output gets a refusal, never an acceptance (fails closed). Config also refuses `0.46.2-rc.1` and a multi-line value. |
| STAFF-5 (silent unverified mise) | Closed | `logRailpackMise` logs INFO when the mise is linked and WARN when not in development without `RAILPACK_MISE_BIN`. In development it logs nothing. `TestLogRailpackMise` covers all three cases. `main.go` calls it right after the link step. |
| STAFF-6 (docs) | Closed | (a) The CLAUDE.md tree lists `install-railpack.sh`. (b) The runbook bump list names every place the version is pinned: the Dockerfile ARGs and hashes, both Go constants, the compose `RAILPACK_MISE_BIN`, and the docs that quote the versions. It also names the two test packages that guard them. (c) `.env.production.example` now says to leave `RAILPACK_BIN`, `RAILPACK_VERSION` and `RAILPACK_MISE_BIN` unset, and explains why. |
| STAFF-7 (plan text, forward) | Captured (uncommitted plan diff) | (a) Task 4 adds `Builder.RailpackBin` and `PrepareTimeout`, with `main.go` passing them, and Task 5's Produces now lists only `RailpackFrontend`. (b) The token stays unused in Task 4 (no `os.Setenv`) and Task 6 wires it through `RunEnv` with `Builder.GitHubToken`. (c) Task 4 never passes `--verbose` or a debug flag to prepare, an argv test pins that, and a token scrub list is built for prepare output. (d) Task 6 Step 1 puts `RAILPACK_GITHUB_TOKEN` in the base-env absence test and asserts buildx holds neither `RAILPACK_GITHUB_TOKEN` nor `GITHUB_TOKEN` while prepare holds `GITHUB_TOKEN`. The diff also updates the CheckRailpack sentence to "exact, `v` allowed", adds the noexec `/proc/mounts` smoke check to the Part 1 gate (SEC-4), and adds the mise-plugin fixture (SEC-5). |

Other fixes I checked as Staff (they are Security's findings, but they touch code I own):

- SEC-3 `checkPrivateDir`: Lstat, directory check, owner == euid, and no `0o022` bits on both `/tmp/railpack` and `/tmp/railpack/mise`. `/tmp` itself is not checked, so the dev Mac's `/tmp -> /private/tmp` symlink is not an issue. The check runs only when `RAILPACK_MISE_BIN` is set. The tests cover a world-writable base, a group-writable parent and a foreign owner (`/` when not root; a chown case when root).
- SEC-4 compose: `/tmp:rw,noexec,nosuid,nodev,size=1g`. Compose renders it as written (`config --no-interpolate`, worker service). `TestProdWorkerTmpIsNoexec` requires noexec, nosuid, nodev and a size option, and refuses `exec`.
- SEC-6: the script's optional third argument must be 64 lowercase hex digits, and the asset must match both that pin and `checksums.txt`. The Dockerfile pins both musl assets, and the values match `review/plan4/task-3.md`.

## Suite (from `control-plane-go/`, run in the background one after another, with logs and polling)

| Command | Result |
|---|---|
| `go test -race -count=1 ./internal/config/` | `ok  infrapilot/internal/config 1.200s` |
| `go test -race -count=1 ./internal/worker/build/` | `ok  infrapilot/internal/worker/build 1.820s` |
| `go test -race -count=1 ./cmd/worker/` | `ok  infrapilot/cmd/worker 1.664s` |
| `go vet ./...` | exit 0, no output |
| `golangci-lint run ./...` | `0 issues.` exit 0 |
| `gosec -quiet -exclude=G204 ./...` | exit 0, no output (the `#nosec G115` on the uid conversion has a reason) |

## Worker image

1. I built the railpack stage with no cache, so its checks ran again: `docker build --no-cache --progress=plain --target railpack -f cmd/worker/Dockerfile -t cp-worker-verify3b:rp .` returned EXIT 0.
   ```
   #10 install-railpack: downloading railpack-v0.46.2-arm64-unknown-linux-musl.tar.gz
   #10 install-railpack: sha256 ok (0b78b33ae8c3331a8442a0956959dea3b5febda0de1525d8c088c7544c779984)
   #10 install-railpack: installed /out/railpack (arm64-unknown-linux-musl)
   #10 /tmp/mise-v2026.12.12-linux-arm64-musl.tar.gz: OK
   ```
   The RUN line shows `case "arm64"`, so TARGETARCH was set, and `RAILPACK_TARGET_ARCH="arm64" install-railpack.sh "0.46.2" /out "<pinned arm64 sum>"`.
2. Full image: `docker build --progress=plain -f cmd/worker/Dockerfile -t cp-worker-verify3b:test .` returned EXIT 0. Its railpack stage reused the layer step 1 had just rebuilt.
3. Binaries in the image:
   ```
   $ docker run --rm --entrypoint railpack cp-worker-verify3b:test --version
   railpack version 0.46.2                                   (EXIT 0)
   $ docker run --rm --entrypoint /opt/railpack/mise-2026.12.12 cp-worker-verify3b:test --version
   2026.12.12 linux-arm64 (2026-12-18)
   mise WARN  mise version 2026.12.21 available             (EXIT 0; the update check is the mise.jdx.dev egress the runbook lists)
   ```
   Image arch `arm64`, env `RAILPACK_MISE_BIN=/opt/railpack/mise-2026.12.12`.
4. Both throwaway tags were removed (`docker rmi cp-worker-verify3b:test cp-worker-verify3b:rp`), and none are left.

## Installer on the host (macOS arm64, scratch dirs)

```
$ scripts/install-railpack.sh 0.46.2 <scratch>/rpbin
install-railpack: sha256 ok (e7247df2...aa5476) ; installed .../railpack (railpack version 0.46.2)   EXIT 0
$ <scratch>/rpbin/railpack --version  ->  railpack version 0.46.2
$ scripts/install-railpack.sh 0.46.2 <scratch>/rpbad 0000...0000
install-railpack: sha256 mismatch ...: got e7247df2..., pinned 0000...   EXIT 1, dest dir not created
$ scripts/install-railpack.sh 0.46.2 <scratch>/rpbad2 ABC
install-railpack: sha256 must be 64 lowercase hex digits, got 'ABC'      EXIT 1
$ scripts/install-railpack.sh 0.46.2 <scratch>/rpgood e7247df2...aa5476  EXIT 0 (local hash as the pin; darwin is not pinned anywhere)
$ RAILPACK_TARGET_ARCH=amd64 scripts/install-railpack.sh 0.46.2 <scratch>/rpx
downloading railpack-v0.46.2-x86_64-apple-darwin.tar.gz; sha256 ok (92bd4a80...); installed .../railpack (x86_64-apple-darwin)   EXIT 0
$ RAILPACK_TARGET_ARCH=sparc scripts/install-railpack.sh ...  ->  unsupported architecture: sparc   EXIT 1
```

## Notes (informational, not findings)

- **N1. Commit split.** The hash-format assertion for `RAILPACK_SHA256_AMD64/ARM64` in `TestDockerfileMisePinMatchesBuild` landed in `bd4830a` (squashed into `89d0642`) (STAFF-5), but the Dockerfile ARGs only arrived in `b1dd270` (squashed into `89d0642`) (SEC-6). At `bd4830a` (squashed into `89d0642`) alone, `go test ./cmd/worker/` would fail (`dockerfileArg` calls `t.Fatalf` on a missing ARG). Only bisect is affected, and the tip is green. As the orchestrator said, this is cosmetic. Don't rewrite pushed history for it.
- **N2. Build-time smoke run.** When `RAILPACK_TARGET_ARCH` is set, the script no longer runs `railpack --version` after installing, because a cross-arch binary might not run on the build host. So the image build no longer runs the binary once, as it did in round 1. The two sha256 checks plus the worker's startup `CheckRailpack` still cover it, and the Plan 4 Task 13 image smoke runs it too. An optional future tweak: also run `--version` when the target arch equals `uname -m`.
