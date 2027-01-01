# Plan 4 Task 3 Verifier: Railpack toolchain (commit d8156c7 (squashed into 89d0642))

RESULT: **PASS** (no failures; four informational notes, none blocking)

Verifier, 2026-12-30. HEAD = `d8156c75f3c80554364bfddbba76d40fa5df4384` (squashed into `89d0642`) on `go-migration`; `git status --short` showed only the known untracked files (`README_NEW.md`, `SAAS_ROADMAP.md`, `agentdb.rvf*`, `ruvector.db`, `.DS_Store`, `architecture.drawio.png`) before and after. Nothing in the live dev stack was touched (no compose up/down, no prune). No repository code was modified.

## Suite (from `control-plane-go/`, each run in the background with a log, packages separately)

| Command | Result |
|---|---|
| `go test -race -count=1 ./internal/config/` | `ok  infrapilot/internal/config 1.191s` |
| `go test -race -count=1 ./internal/worker/build/` | `ok  infrapilot/internal/worker/build 1.803s` |
| `go test -race -count=1 ./cmd/worker/` | `ok  infrapilot/cmd/worker 1.648s` |
| `go vet ./...` | exit 0, no output |
| `golangci-lint run ./...` | `0 issues.` exit 0 |
| `gosec -quiet -exclude=G204 ./...` | exit 0, no output |

`cp-ui/` did not change in this commit.

## Feature

### Installer on the host (macOS arm64)

```
$ scripts/install-railpack.sh 0.46.2 <scratch>/rpbin
install-railpack: downloading railpack-v0.46.2-arm64-apple-darwin.tar.gz
install-railpack: sha256 ok (e7247df2e6dadcf6d9dd67be818158b1241df6d8d1c62c9d13f13e46fcaa5476)
install-railpack: installed <scratch>/rpbin/railpack (railpack version 0.46.2)
EXIT 0
$ <scratch>/rpbin/railpack --version
railpack version 0.46.2
```

The darwin arm64 hash matches the one recorded in `review/plan4/task-3.md` (`e7247df2…aa5476`).

Negative cases:

```
$ scripts/install-railpack.sh latest <scratch>/x
install-railpack: version must look like 0.46.2, got 'latest'          (exit 1)
$ scripts/install-railpack.sh
install-railpack: usage: scripts/install-railpack.sh <version> <dest-dir> ...  (exit 1)
```

Checksum handling, with a fake `curl` first on `PATH` that serves a tampered asset and a doctored `checksums.txt`:

```
MODE=mismatch → install-railpack: sha256 mismatch for railpack-v0.46.2-arm64-apple-darwin.tar.gz: got 92e78d0b…, want 0000…0000   (exit 1, dest dir not created)
MODE=missing  → install-railpack: checksums.txt has no line for railpack-v0.46.2-arm64-apple-darwin.tar.gz                    (exit 1, dest dir not created)
MODE=dup      → install-railpack: checksums.txt has more than one line for railpack-v0.46.2-arm64-apple-darwin.tar.gz         (exit 1, dest dir not created)
```

### Worker image

`docker build -f cmd/worker/Dockerfile -t cp-worker-verify3:test .` (context `control-plane-go/`, background + log): `EXIT 0`. The railpack stage came from the build cache in that run, so I rebuilt it without cache (`docker build --no-cache --progress=plain --target railpack ... -t cp-worker-verify3:rp .`, exit 0):

```
#10 install-railpack: downloading railpack-v0.46.2-arm64-unknown-linux-musl.tar.gz
#10 install-railpack: sha256 ok (0b78b33ae8c3331a8442a0956959dea3b5febda0de1525d8c088c7544c779984)
#10 install-railpack: installed /out/railpack (railpack version 0.46.2)
#11 /tmp/mise-v2026.12.12-linux-arm64-musl.tar.gz: OK
```

Inside the image:

```
$ docker run --rm --entrypoint railpack cp-worker-verify3:test --version
railpack version 0.46.2                                   (exit 0)
$ docker run --rm --entrypoint /opt/railpack/mise-2026.12.12 cp-worker-verify3:test --version
2026.12.12 linux-arm64 (2026-12-18)                       (exit 0; plus "mise WARN  mise version 2026.12.21 available")
$ docker run --rm --entrypoint sh cp-worker-verify3:test -c 'ls -l ...; echo $RAILPACK_MISE_BIN; command -v bash curl'
-rwxr-xr-x  root root  /usr/local/bin/railpack
-rwxr-xr-x  root root  /opt/railpack/mise-2026.12.12
RAILPACK_MISE_BIN=/opt/railpack/mise-2026.12.12
no bash/curl                                              (the final image gains only the two binaries)
```

The CTO-1 layout under prod-like mounts (read-only rootfs, Docker's default tmpfs on `/tmp`), linking by hand the way `linkRailpackMise` does:

```
$ docker run --rm --read-only --tmpfs /tmp --entrypoint sh cp-worker-verify3:test -c 'mount | grep " /tmp "; mkdir -p /tmp/railpack/mise && ln -s /opt/railpack/mise-2026.12.12 /tmp/railpack/mise/mise-2026.12.12 && /tmp/railpack/mise/mise-2026.12.12 --version'
tmpfs on /tmp type tmpfs (rw,nosuid,nodev,noexec,relatime)
2026.12.12 linux-arm64 (2026-12-18)                       (exit 0)
```

So a symlink on the `noexec` tmpfs to a binary on the root fs runs. That is the premise of CTO-1.

Both images (`cp-worker-verify3:test`, `cp-worker-verify3:rp`) were removed afterwards (`docker rmi`), and so were the scratch files.

### Pins cross-checked against upstream

```
$ curl -fsSL https://github.com/jdx/mise/releases/download/v2026.12.12/SHASUMS256.txt | grep linux-.*-musl.tar.gz
bbd0bebac1ebd8a21a2bdc6e6b2727bbcb8ccaae7a28962e5f10c7dcb70df05b  ./mise-v2026.12.12-linux-arm64-musl.tar.gz   (= MISE_SHA256_ARM64)
c5aa34194e0c71f0b6d405f7a1582dfac14026a53289a97757e10e670577411a  ./mise-v2026.12.12-linux-x64-musl.tar.gz     (= MISE_SHA256_AMD64)
$ curl -fsSL https://raw.githubusercontent.com/railwayapp/railpack/v0.46.2/core/mise/version.txt
2026.12.12                                                (= ARG MISE_VERSION = build.RailpackMiseVersion)
```

## Plan checklist (Task 3, plan lines ~207-230)

| Item | Status | Evidence |
|---|---|---|
| `scripts/install-railpack.sh` created; `set -euo pipefail`; URL `releases/download/v<ver>/`; asset `railpack-v<ver>-<arm64\|x86_64>-<apple-darwin\|unknown-linux-musl>.tar.gz`; `uname -m` mapping; other OS/arch abort; `curl --max-time`; `shasum -a 256` falling back to `sha256sum`; no `curl \| sh`; aborts on mismatch or missing line | Delivered | script diff; runs above (darwin on host, musl in Alpine, which has only `sha256sum`) |
| `Config.RailpackBin` [railpack], `RailpackVersion` [0.46.2, `^\d+\.\d+\.\d+$`], `RailpackFrontend()`, `RailpackPrepareTimeout` (`num`, [120, max 600]) | Delivered | `config.go`; `TestRailpackDefaults/Overrides/Errors` (latest, v0.46.2, 0.46, 0.46.2-rc1, 0, 601, 2m) |
| `LogValue` gains the three settings, token absent | Delivered (also `railpackMiseBin` and `railpackGitHubTokenSet` bool) | `TestRailpackLogValue` checks JSON/text handlers and `%v %+v %s %#v` |
| `build.CheckRailpack(ctx, r, bin, version)`; error names both versions plus the install hint; missing binary names `RAILPACK_BIN` | Delivered | `toolchain.go`; `toolchain_test.go` |
| `build.RailpackMiseVersion = "2026.12.12"` | Delivered | `toolchain.go`; upstream `version.txt` matches |
| Dockerfile: `FROM alpine:3.23 AS railpack`, `apk add bash curl`, COPY script, `ARG RAILPACK_VERSION=0.46.2`, install into `/out`, `COPY --from=railpack` into the final stage; mise download with `ARG MISE_VERSION` and the `MISE_SHA256_*` pins, failing on mismatch; `/opt/railpack/mise-<ver>` root:root 0755; `ENV RAILPACK_MISE_BIN` | Delivered | diff; no-cache build log; `ls -l` in the image |
| Dockerfile ARGs equal the config default and `build.RailpackMiseVersion` (test reads the Dockerfile) | Delivered, and goes further: also checks the compose `RAILPACK_MISE_BIN` value and that both hashes are 64 hex | `TestDockerfilePinsMatchConfig` |
| `RAILPACK_MISE_BIN` startup link (`cmd/worker/startup.go`, next to `CheckRailpack`): basename `mise-<ver>`, `/tmp/railpack/mise` 0700, symlink; an existing correct link is fine; anything else is an error | Delivered; also refuses a relative path, a non-regular binary, and a symlinked base or parent dir | `linkRailpackMise`; `TestLinkRailpackMise*` (8 refusal cases) |
| `main.go` calls `CheckRailpack` then the link, after the git check | Delivered | `cmd/worker/main.go` diff |
| `RAILPACK_GITHUB_TOKEN`: secret, not logged, only for `prepare` | Config and docs delivered; its use in `prepare` belongs to Task 4/6 | `config.go`, runbook, `.env.production.example` |
| `docker-compose.prod.yml` worker: `RAILPACK_MISE_BIN`, optional `RAILPACK_GITHUB_TOKEN`; `/tmp` stays a tmpfs (noexec) | Delivered | compose diff; `mount` output above |
| `.env.production.example` commented `RAILPACK_*` lines | Delivered | diff |
| `runbook/prod-compose.md`: toolchain plus the egress list for FS-6 | Delivered | diff ("Railpack toolchain", "Worker egress") |
| `.claude/CLAUDE.md` env-var list and the dev install note | Delivered | diff |
| `smoke-worker.sh` needs railpack on PATH; `smoke-prod.sh` uses the image | Delivered (smoke-worker refuses early with the install hint); smoke-prod needed no change (the image carries both binaries) | diff; image checks |
| Pins recorded in `review/plan4/task-3.md` | Delivered | file |
| Step 2-4 local install plus image checks | Re-run independently above | |
| Commit message `feat(go): pinned railpack CLI and frontend` | Matches | `git show --stat` |

## Notes (non-blocking)

- **[VER-1] info: stricter version check than the plan wording.** The plan says `CheckRailpack` "requires the version string to contain the pinned version". The code instead compares the first `x.y.z` in the output with the pin exactly, so `0.46.20` and `10.46.2` are refused (tested). This is a justified tightening: a plain substring match would accept `0.46.20`.
- **[VER-2] info: cosmetic noise from the installer on old versions.** The installer's final `echo` runs `"$dest/railpack" --version`. For a release without `--version` (I tried `0.0.1`, which exists upstream), this prints the CLI usage text and still exits 0. The install itself was checksum-verified, so nothing is wrong; the output is just noisy. It never happens for 0.46.2.
- **[VER-3] info: the amd64 path was not built here.** This host is arm64, so only that architecture was built. `MISE_SHA256_AMD64` and the `x86_64` installer mapping were checked only against upstream `SHASUMS256.txt` and by reading the code, not by an amd64 image build. An amd64 build (`--platform linux/amd64`) on the prod VM, or at the smoke-prod gate, covers it.
- **[VER-4] info: the real worker was not started.** The brief's step 3 (start the worker for real) was not done here, because the instructions forbid touching the dev stack. `linkRailpackMise` is covered by unit tests on temp dirs, and the image-level behaviour (a link on the `noexec` tmpfs executing the root-fs binary) was reproduced by hand above. A full worker start in the image is left to `scripts/smoke-prod.sh` at a later gate.
