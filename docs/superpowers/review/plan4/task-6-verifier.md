# Plan 4 Task 6 Verifier

Scope: `bce105d` (squashed into `e511293`) (Part A: base env, `RunEnv`), `5f8c9b0` (squashed into `e511293`) (Part B: build secrets), `a9bc6d5` (squashed into `e511293`) (docs). Verified at `ab05fe7` (squashed into `e511293`) on `go-migration`; tree clean apart from the known untracked files. Disk before: 30 GiB free.

## 1. Per-package race suite

Each run `go test -race -count=1 ./<pkg>/` (no `-short`, testcontainers included), in the background, two chains of three.

| Package | Result |
|---|---|
| internal/config | `ok infrapilot/internal/config 1.170s` |
| cmd/worker | `ok infrapilot/cmd/worker 1.671s` |
| internal/workflows | `ok infrapilot/internal/workflows 9.144s` |
| internal/runtime | `ok infrapilot/internal/runtime 69.175s` |
| internal/testutil | `ok infrapilot/internal/testutil 3.188s` |
| internal/worker/build | `ok infrapilot/internal/worker/build 2.447s` |

All six exit 0. `TestDeployWorkflowReplay` is part of the `internal/workflows` run; alone: `go test -count=1 -run Replay ./internal/workflows/` → `--- PASS: TestDeployWorkflowReplay (0.07s)`, `ok`.

`go vet ./internal/runtime/ ./internal/testutil/ ./internal/worker/build/ ./internal/workflows/ ./cmd/worker/ ./internal/config/` → clean (no output).

Result: **PASS**.

## 2. Mutations (tests fail without the change)

Each mutation applied in the tree, the package tested without `-race`, then `git checkout` of the file; `git status` clean after each.

| # | Mutation | Result |
|---|---|---|
| M1 | `exec.go` `Run`: `cmd.Env = os.Environ()` (inherit the worker env) | FAIL `TestExecRunnerRunUsesBaseEnv` |
| M2 | `exec.go` `RunEnv`: extras before the base env (no override) | FAIL `TestExecRunnerRunEnvOverridesBase` |
| M3 | `prepareDenied` always `false` | FAIL `TestBuildAndPushRailpackSecrets`, `TestPrepareDenied` |
| M4 | drop the `--build-arg secrets-hash=` append | FAIL `TestBuildAndPushRailpackSecrets`, `TestBuildAndPushDockerfileSecrets` |
| M5 | drop the `envRunner()` check before `EnsureBuilder` | FAIL `TestBuildSecretsFailClosed/dockerfile,_run-only_runner` |
| M6 | put the value in the `--secret` argv (`…,v=<value>`) | FAIL `TestBuildAndPushBuildInfoIsScrubbed`, `TestBuildAndPushRailpackSecrets`, `TestBuildAndPushDockerfileSecrets` |
| M7 | `prepareEnv` drops `GITHUB_TOKEN` | FAIL `TestBuildAndPushRailpackSecrets`, `TestBuildWithoutVariables` |
| M8 | skip the 32-byte `SecretsHashKey` check | FAIL `TestBuildSecretsFailClosed/railpack,_no_hash_key`, `/dockerfile,_short_key` |
| M9 | `newImageBuilder`: `SecretsHashKey: secret` (the cache-key secret) | FAIL `TestNewImageBuilderWiresTheConfig` |
| M10 | `newImageBuilder`: `GitHubToken` not wired | FAIL `TestNewImageBuilderWiresTheConfig` |

Result: **PASS** (every mutation caught).

## 3. Real builds (throwaway builder and registry)

Setup, nothing shared with the dev stack:
- throwaway harness: a `main` package that imported `internal/worker/build`, built to the session scratchpad, its source deleted from the tree straight after `go build` (never committed). It calls `build.Builder.BuildAndPush` with the real `runtime.ExecRunner` wrapped in a recorder (argv and env KEYS only, never values). The only call the wrapper replaces is `git clone` of a fake `https://github.com/t6verify/fixture` URL, by a copy of a local fixture directory. `ServiceType` `docker` (Dockerfile) or `app` (Railpack 0.46.2, frontend `ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf0…`, the config pin). `SecretsHashKey`/`CacheKeySecret`: fixed 32-byte test keys.
- builder `t6builder`: created by `EnsureBuilder` itself through the new allow-listed base env (`creating buildx builder name=t6builder`), image `moby/buildkit:buildx-stable-1`, BuildKit **v0.35.2** (same as cp-builder).
- registry `t6reg` (`registry:2`) on `127.0.0.1:35501`.
- sentinels `t6-s3ntinel-ALPHA-1` (19 bytes, sha256 prefix `1a1a1d58ee061b21`), `t6-s3ntinel-BRAVO-22` (20 bytes, `d2a83dc3b4a16115`), `t6-s3ntinel-RAIL-333` (20 bytes, `1787aa4846f3fb2c`). Only lengths and hash prefixes were ever printed.

### 3a. Dockerfile build: the secret is readable, the value is nowhere else — PASS

Fixture A:
```dockerfile
# syntax=docker/dockerfile:1
FROM busybox:1.36
RUN --mount=type=secret,id=MY_SECRET,env=MY_SECRET sh -c 'printf %s "$MY_SECRET" | wc -c > /len && printf %s "$MY_SECRET" | sha256sum | cut -c1-16 > /hash && cat /proc/sys/kernel/random/uuid > /ran'
CMD ["sh","-c","echo len=$(cat /len) hash=$(cat /hash) ran=$(cat /ran)"]
```
`BuildEnv {"MY_SECRET": ALPHA}` → `BUILD OK builder= dockerfile`. Recorded calls:
```
docker buildx inspect t6builder
docker buildx create --name t6builder --driver docker-container --driver-opt memory=2g ... --bootstrap
docker buildx build --builder t6builder --provenance=false --sbom=false -f <work>/dep/repo/Dockerfile --secret id=MY_SECRET,env=CP_BUILD_SECRET_0 --build-arg secrets-hash=da5d4412…6c0f --load -t localhost:35501/t6a:main <work>/dep/repo | RunEnv keys: ['CP_BUILD_SECRET_0']
docker push localhost:35501/t6a:main
```
`docker run --rm localhost:35501/t6a:main` → `len=19 hash=1a1a1d58ee061b21` (= ALPHA). Sentinel count (`grep -ac s3ntinel`): `docker history --no-trunc` 0, `docker image inspect` 0, `docker save` tarball 0, registry config blob 0, recorded argv/env-keys 0, builder slog JSON 0.

### 3b. PROD-3 (a): no "build-arg not consumed" warning — ANSWER: NO WARNING

Fixture A does not declare `ARG secrets-hash`. Same build by hand on t6builder with `--progress=plain --no-cache --build-arg secrets-hash=abc123` (dummy secret): the only WARNING line is buildx's "No output specified with docker-container driver" (the hand run had no `--load`; the worker passes `--load`). Nothing mentions `secrets-hash`, "consumed" or "unused". `docker buildx build --call check` on fixture A with the same arg: `Check complete, no warnings found.` Also on fixture B (below, `ARG secrets-hash` with the hyphen): `Check complete, no warnings found.` BuildKit v0.35.2 does not print the legacy builder's "[Warning] One or more build-args … were not consumed", so Task 7 needs no rewrite of such a line.

### 3c. PROD-3 (b): `ARG secrets-hash` invalidates the step — ANSWER: YES (and without it the step stays stale)

Fixture B = fixture A plus `ARG secrets-hash` before the RUN. Four builds through `BuildAndPush`, `ran` is a UUID written by the RUN step:

| Build | Value | secrets-hash | Output |
|---|---|---|---|
| A1 (no ARG) | ALPHA | `da5d44…` | `len=19 hash=1a1a1d58ee061b21 ran=fc534b5b…` |
| A2 (no ARG) | BRAVO | `e9e38a…` | `len=19 hash=1a1a1d58ee061b21 ran=fc534b5b…` (cached: **stale ALPHA value**) |
| B1 (ARG) | ALPHA | `da5d44…` | `len=19 hash=1a1a1d58ee061b21 ran=28e4553d…` |
| B2 (ARG) | BRAVO | `e9e38a…` | `len=20 hash=d2a83dc3b4a16115 ran=736a748f…` (step re-ran, new value) |
| B3 (ARG) | BRAVO again | `e9e38a…` | `len=20 hash=d2a83dc3b4a16115 ran=736a748f…` (cached, as wanted) |

So the hyphenated `ARG secrets-hash` works and the runbook/help-text claim holds. Without it a changed value does not rerun a cached secret step, as PROD-3 predicted.

Observation [VER-OBS-1] (low, for Security/Product): once a Dockerfile declares `ARG secrets-hash`, BuildKit records it in the image history, which is pushed to the registry: `docker history --no-trunc` shows `ARG secrets-hash=e9e38a14…` and `RUN |1 secrets-hash=e9e38a14… /bin/sh -c …`. It is the keyed HMAC, never the value (sentinel count 0 in history, inspect, save), so offline guessing needs the key; what it gives an image reader is "did any variable change between these two images". Worth one line in the runbook. Without the ARG it is not in the image (A1: `secrets-hash` count 0 in history, inspect, save and registry config).

### 3d. Railpack build with a variable — PASS

Local Node fixture (`package.json` with `build: node build.js`, `start: node index.js`, a lockfile, no Dockerfile); `build.js` writes `len=… hash=…` of `process.env.MY_VAR` to `/app/secret-info`. `BuildEnv {"MY_VAR": RAIL}`, type `app` → `BUILD OK builder= railpack` (78 s). Recorded:
```
railpack prepare <ctx> --hide-pretty-plan --plan-out … --info-out … --env MY_VAR | RunEnv keys: ['MY_VAR']
docker buildx build … --build-arg BUILDKIT_SYNTAX=ghcr.io/railwayapp/railp… -f <plan> --build-arg cache-key=e6e2b0ff… --secret id=MY_VAR,env=CP_BUILD_SECRET_0 --build-arg secrets-hash=2ec451a4… --load -t localhost:35501/t6r1:main <ctx> | RunEnv keys: ['CP_BUILD_SECRET_0']
```
`docker run --rm --entrypoint sh localhost:35501/t6r1:main -c 'cat /app/secret-info'` → `len=20 hash=1787aa4846f3fb2c` (= RAIL): prepare put `MY_VAR` in the plan's secrets and the build step read it. Sentinel count 0 in history, inspect, save tarball, argv record and slog.

### 3e. STAFF-1 (start command → missing plan secret) — CONFIRMED

Fixture R2 = R1 plus `railway.json` `{"deploy":{"startCommand":"node index.js"}}`.
- With `MY_VAR`: prepare argv `--env 'RAILPACK_START_CMD=node index.js' --env MY_VAR`; buildx secrets only `['id=MY_VAR,env=CP_BUILD_SECRET_0']`. Result: `BUILD ERROR: docker buildx build: docker buildx: exit status 1: …` with `secret RAILPACK_START_CMD: not found`.
- With no variables at all: same failure, `secret RAILPACK_START_CMD: not found`.
- Hand `railpack prepare` of the same fixture with `--env "RAILPACK_START_CMD=node index.js" --env MY_VAR`: plan `secrets` = `['MY_VAR', 'RAILPACK_START_CMD']`.

- Build command: fixture R1, no variables, `Settings.BuildCommand = "node build.js"` → prepare `--env RAILPACK_BUILD_CMD=node build.js`; `BUILD ERROR: … secret RAILPACK_BUILD_CMD: not found`.

Any Railpack service with a start or build command, from the dashboard or a repo config file, cannot build. Blocks Task 6.

### 3f. STAFF-2 (dotted key) — CONFIRMED

`BuildEnv {"MY_VAR": RAIL, "my.key": DOT}`: prepare argv `--env MY_VAR --env my.key` (env keys `['MY_VAR','my.key']`); buildx secrets `id=MY_VAR,…`, `id=my.key,env=CP_BUILD_SECRET_1`. Result: `BUILD ERROR: … secret my: not found`. Hand prepare with `--env MY_VAR --env my.key`: plan `secrets` = `['MY_VAR', 'my']`, and neither value appears in the plan.

### 3g. SEC-1 (value in the build error) — CONFIRMED

Fixture S: `RUN --mount=type=secret,id=MY_SECRET,env=MY_SECRET sh -c 'echo "connecting with $MY_SECRET failed"; exit 1'`, `BuildEnv {"MY_SECRET": ALPHA}`. `BuildAndPush` returned `docker buildx build: docker buildx: exit status 1: …`, and the sentinel occurs **2 times** in `err.Error()` (redacted here):
```
#7 0.039 connecting with <SENTINEL> failed
0.039 connecting with <SENTINEL> failed
```
(The builder's own slog lines held 0.) In the worker this error becomes the activity failure (Temporal history) and the WARN line.

## Cleanup

Removed: images `localhost:35501/t6a|t6b|t6r1:main`, container `t6reg`, its anonymous volume (`eb00f385…`, content `docker/registry/v2/repositories/{t6a,t6b,t6r1}`), builder `t6builder` (`docker buildx rm`, which also removed `buildx_buildkit_t6builder0` and its state volume), the harness binary and work dirs. Afterwards: no container, volume, image or builder matching `t6`; running containers identical (`cp_nginx`, `cp_postgres`, `cp_clickhouse`, `cp_registry`, `buildx_buildkit_cp-builder0`, `cp_redis`, `cp_temporal`, … unchanged uptimes); `cp-builder` untouched; volumes 71 → 71; networks 11 → 11; dev registry `:5001` catalog unchanged (4 repositories). Images 11 → 13: `busybox:1.36` and `testcontainers/ryuk:0.14.0`, pulled at 03:03 UTC by the race suite's `internal/runtime`/testcontainers tests (not by the real check), left in place. `/tmp/railpack` predates this run, left. Disk after: 27 GiB free.

## Summary

```
RESULT: FAIL (Task 6 code as committed)
Suite:      per-package go test -race -count=1 (6 packages) → all ok; go vet clean; TestDeployWorkflowReplay PASS
Mutations:  M1–M10 all caught → PASS
Feature:    Dockerfile build with a secret → readable in RUN (len/hash match), absent from argv, slog, history, inspect, save, registry config → PASS
            Railpack build with MY_VAR, no commands → prepare saw it (plan secret), build step read it, absent everywhere → PASS
PROD-3 (a): no "build-arg not consumed" warning from BuildKit v0.35.2 (plain progress and --call check)
PROD-3 (b): ARG secrets-hash (hyphen) does rerun the secret step on a value change; without it the step stays cached with the old value
Failures:   [VER-1] STAFF-1 CONFIRMED: Railpack build with a start or build command fails: "secret RAILPACK_START_CMD: not found" / "secret RAILPACK_BUILD_CMD: not found" (with and without variables)
            [VER-2] STAFF-2 CONFIRMED: variable "my.key" → plan secret "my" → "secret my: not found"
            [VER-3] SEC-1 CONFIRMED: a failing RUN that prints the mounted secret puts the value (2 occurrences) into BuildAndPush's error
Observation: [VER-OBS-1] a declared ARG secrets-hash lands (as the HMAC) in the pushed image history
```
