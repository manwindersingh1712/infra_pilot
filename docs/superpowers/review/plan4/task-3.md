# Plan 4 Task 3: Railpack toolchain (pinned CLI + frontend)

## Pins (Engineer, 2026-12-30)

- Railpack `v0.46.2`. Release assets (`gh api repos/railwayapp/railpack/releases/tags/v0.46.2 --jq '.assets[].name'`): `checksums.txt`, `railpack-v0.46.2-{arm64,x86_64}-{apple-darwin,unknown-linux-musl}.tar.gz` (plus Windows zips and `metadata.json`). `checksums.txt` lines are `<sha256>  <asset>`; the musl hashes are `0b78b33a…c779984` (arm64) and `95342c70…ebca6c` (x86_64), the darwin arm64 one `e7247df2…aa5476`. `install-railpack.sh` reads them at install time, nothing is pinned in the repo for Railpack itself.
- mise `2026.12.12`: Railpack v0.46.2 `core/mise/version.txt` (`gh api 'repos/railwayapp/railpack/contents/core/mise/version.txt?ref=v0.46.2'`) = `2026.12.12`. Railpack's InstallDir is `/tmp/railpack/mise` (`core/mise/mise.go`), binary name `mise-<ver>`, `os.Stat` check in `core/mise/install.go`.
- mise sha256 pins in `cmd/worker/Dockerfile`, copied from `https://github.com/jdx/mise/releases/download/v2026.12.12/SHASUMS256.txt` and cross-checked against the GitHub release asset `digest` field (`gh api repos/jdx/mise/releases/tags/v2026.12.12 --jq '.assets[] | .name+" "+.digest'`), both identical:
  - `MISE_SHA256_AMD64=c5aa34194e0c71f0b6d405f7a1582dfac14026a53289a97757e10e670577411a` (`mise-v2026.12.12-linux-x64-musl.tar.gz`)
  - `MISE_SHA256_ARM64=bbd0bebac1ebd8a21a2bdc6e6b2727bbcb8ccaae7a28962e5f10c7dcb70df05b` (`mise-v2026.12.12-linux-arm64-musl.tar.gz`; also re-hashed locally with `shasum -a 256` after download)
- The tarball holds `mise/bin/mise`; the Dockerfile extracts only that member and installs it as `/out/mise-2026.12.12`.
- Fix round 1 (SEC-6): the Railpack musl assets are now pinned in `cmd/worker/Dockerfile` too, from the v0.46.2 `checksums.txt` (and matching local hashes of the downloads); `install-railpack.sh` takes the pin as an optional third argument and requires the asset to match both it and `checksums.txt`:
  - `RAILPACK_SHA256_AMD64=95342c705a29a0bed31108d03726dbdfb9d4e128464926e13430ce2cf3ebca6c` (`railpack-v0.46.2-x86_64-unknown-linux-musl.tar.gz`)
  - `RAILPACK_SHA256_ARM64=0b78b33ae8c3331a8442a0956959dea3b5febda0de1525d8c088c7544c779984` (`railpack-v0.46.2-arm64-unknown-linux-musl.tar.gz`)

## Review log

- Engineer `d8156c7` (squashed into `89d0642`): `install-railpack.sh` (checksums.txt verified, single-member extraction, symlink refused), config `RAILPACK_*` (`RailpackFrontend()`, token only as `railpackGitHubTokenSet` in `LogValue`), `build.CheckRailpack` (exact version, stricter than the plan's "contains"), `build.RailpackMiseVersion`, worker startup mise link, Dockerfile railpack stage + pinned mise, compose/runbook/CLAUDE.md. Image verified on arm64 (and amd64 stage under emulation); mise runs through the `/tmp` link with `/tmp` noexec, a copy in `/tmp` does not.
- Round 1: Security `task-3-security.md` PASS WITH FIXES (5 low, 3 info), Staff `task-3-staff.md` APPROVE (6 low + STAFF-7 medium plan gap), Verifier `task-3-verifier.md` PASS.
- Fix round 1 (`d905659` (squashed into `89d0642`)..`b8a6192` (squashed into `89d0642`)): SEC-3 link dirs worker-owned, no group/other write; SEC-4 explicit `noexec,nosuid,nodev,size=1g` tmpfs + test; SEC-6 Railpack hashes pinned in the Dockerfile; STAFF-3/SEC-8 one arch source (`TARGETARCH`); STAFF-4 prerelease refused, `v` prefix parsed; STAFF-5 WARN without `RAILPACK_MISE_BIN` outside development; STAFF-1/2 test moves; SEC-2/SEC-7/STAFF-6 docs. Orchestrator plan carry-forwards: Task 4 (Builder fields, token unused until Task 6, never `--verbose`, `mise-plugin` fixture for SEC-5), Task 6 (token to `prepare` only, base-env test), Task 13 (`/proc/mounts` noexec check), Task 3 text (exact version).
- Round 2: Security `task-3-round2-security.md` PASS WITH FIXES (SEC-R2-1 low, plan text: `RAILPACK_VERBOSE` env also enables debug logs that print `GITHUB_TOKEN`; SEC-R2-2 info), Staff+Verifier `task-3-round2-staff-verifier.md` APPROVE/PASS (full image rebuilt, checks re-ran; N1 bisect note: `bd4830a` (squashed into `89d0642`) alone fails `./cmd/worker` tests, tip green).
- SEC-R2-1 closed in plan text by the orchestrator: Task 4 keeps `RAILPACK_VERBOSE` out of `prepare`'s env and adds a fake-prepare token-echo test; Task 6 denies every undocumented `RAILPACK_*` user var (table row for `RAILPACK_VERBOSE`); runbook bump list gains the Railpack env-read re-check.
- Accepted: SEC-R2-2 (the link race guard relies on `/tmp` being sticky; every real `/tmp` and Docker tmpfs is 1777), N2 (cross-arch install skips `railpack --version`; startup `CheckRailpack` and the Task 13 smoke cover it).

**Result: Task 3 DONE** (one fix round).
