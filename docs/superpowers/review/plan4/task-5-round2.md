# Plan 4 Task 5: round 2 review (Security + Staff + Verifier, 2026-12-30)

**Verdict: APPROVED.** Every item of the CTO ruling "2026-12-30: Plan 4 Task 5 build cache isolation" (items 1-7) and SEC-2 is in the code and tested. SEC-3, STAFF-3, STAFF-4 and STAFF-5 are closed. Nothing new above low severity. There are no code findings that block. The uncommitted plan text needs five small corrections (R2-1 to R2-5) and gets one carry-forward (R2-6), all doc-only.

Scope: `git diff 0f507bf..HEAD` (squashed into 07e267b) (47ba604 (squashed into 07e267b)..ed576ea (squashed into 07e267b), 8 commits) plus the uncommitted `plans/2026-10-11-go-plan4-railway.md`, `review/backlog.md`, `review/decisions.md` and `runbook/prod-compose.md`.

## Re-run (from `control-plane-go`, each package on its own, 2026-12-30)

| Command | Result |
|---|---|
| `go test -race -count=1 ./internal/secrets/` | ok |
| `go test -race -count=1 ./internal/worker/build/` | ok |
| `go test -race -count=1 ./internal/workflows/` | ok |
| `go test -race -count=1 ./internal/config/` | ok |
| `go test -race -count=1 ./cmd/worker/` | ok |
| `RAILPACK_BIN=$HOME/bin/railpack go test -tags integration -race -count=1 ./internal/worker/build/ -run TestDetectReal -v` | ok: `TestDetectReal` (13 fixtures) and `TestDetectRealRefusesSymlinkEscape` ran and passed, none skipped |
| `go vet ./...` | clean |
| `golangci-lint run ./...` | 0 issues |
| `gosec -quiet -exclude=G204 ./...` | no findings |
| `go run go.temporal.io/sdk/contrib/tools/workflowcheck@v0.6.0 ./internal/workflows/...` (as in `.github/workflows/ci.yml`) | exit 0 |

The dev stack was not touched.

## CTO ruling, item by item

1. **`secrets.DeriveKey`**: uses the stdlib `crypto/hkdf` (`hkdf.Key(sha256.New, master, nil, label, 32)`), with no new dependency, an empty salt, info = label and a 32-byte output. It refuses a master key that is not 32 bytes (the test covers nil, 16, 31 and 33) and an empty label. Tests check that different labels give different keys and that the output differs from the master key. **I recomputed the known-answer vectors independently** with a hand-written RFC 5869 in Python (`hmac`/`hashlib`, master `0x01..0x20`):
   - `build-cache-key` → `515eda8d05ae2373d76972697f63aa568cb138489cff910de77cb444ea3c3873`: matches the pinned value
   - `build-secrets-hash` → `11464670db944732731c85496138e8efb011bbe2660f619b90acef4d77e9b994`: matches
2. **`build.CacheKey`**: the first 32 lowercase hex characters of `HMAC-SHA256(secret, serviceID)`. I recomputed it in Python: `hmac(0x01..0x20, "cmy97kadg000d0l3nl1mu5hx3")[:32]` = `94bd047a71a0ddbee664ef8555131e24`, which matches `TestCacheKey`. The `cache-key` build-arg appears only in the Railpack branch of `buildArgs`. The Dockerfile branch has none (`TestBuildAndPushDockerfileNeedsNoCacheSecret`), and the legacy generated-Dockerfile argv has none either. On the Railpack path, a secret whose length is not 32 (nil, 16 or 33 bytes) or an empty `ServiceID` returns `ErrWorkerMisconfigured`. `buildError` maps that to a non-retryable `worker_misconfigured` with no detail, and the tests check that no `docker buildx build` call is made. Where the check runs: see R2-1.
3. **`--provenance=false --sbom=false`**: added through `buildPrefix()` to the Dockerfile, Railpack **and legacy** argvs. The legacy one is an Engineer extension that I accept, because the legacy path pushes images too. Exact-argv tests cover all three (`builder_test.go`, `TestBuildAndPushDockerfileArgv`, `TestBuildAndPushRailpackArgv`, `TestBuildAndPushLegacyReactKeepsGeneratedDockerfile`, the activities real-builder test).
4. **Derive once at startup**: `newImageBuilder` (`cmd/worker/startup.go`, called from `run` in `main.go`) derives the secret with the label `build-cache-key`. On error it returns, and the worker exits. `TestNewImageBuilderWiresTheConfig` checks every exported `Builder` field, checks that the secret equals `DeriveKey(key, "build-cache-key")`, checks that **nothing is logged**, and checks that a nil key is refused.
5. **SEC-2**: `railpackFrontendDigest` sits next to `defaultRailpackVersion`, and `RailpackFrontend()` returns `…:v0.46.2@sha256:89ecf01c…585a0a`. Config refuses any `RAILPACK_VERSION` other than the pin, with the exact text the ruling gives (test with `0.46.3`). The digest regex test is in place, and the override test now uses ` 0.46.2 ` (the value is trimmed). Neither `docker-compose*.yml` nor the dev `.env` sets `RAILPACK_VERSION`. `cmd/worker/Dockerfile` has only the build `ARG`, so the variable never reaches the runtime env. `.env.production.example` says to leave it unset. The `imagetools inspect` output is in `review/plan4/task-5.md`.
6. **Tests**: every row of item 6 exists, including the no-plain-ID check (`TestBuildAndPushRailpackArgvHidesTheServiceID`: two services, every argv element except the image tag) and the log capture (`TestBuildAndPushLogsNoCacheKey`: neither the hex secret nor the key appears in a debug-level log).
7. **Real check**: recorded in `review/plan4/task-5.md` (ed576ea (squashed into 07e267b)). BuildKit resolved the `tag@digest` frontend. `buildx du --verbose` lists three `exec.cachemount` records, all named `<32-hex>-apt`, `-npm-install` and `-apt-lists`, and the service ID appears nowhere in the output. This ran on the throwaway builder `t5fixcheck` with the `express` fixture, not on `cp-builder` with the fastapi build. I accept that, because the dev stack stays untouched. The Part 1 gate still repeats the check against the real builder (already in the plan).

## Where the derived key lives (new-leak check)

- It is held only in `build.Builder.CacheKeySecret`, a value inside `workflows.Activities`. It never appears in an activity input or output, in a Temporal payload, in `Config` (so `LogValue` is unaffected) or in `Spec`/`DetectInput`.
- No `%+v`/`%#v` formatting exists in non-test code under `internal/` or `cmd/`, so no Builder value is ever printed.
- Error texts for misconfiguration name only the condition ("railpack cache-key secret is not set"). `ExecRunner` errors carry `name firstArg` plus a stderr tail, never the argv, so a failed buildx does not echo `cache-key=` from our side. For BuildKit's own stderr, see R2-6.
- The startup log `railpack found` carries the version and the frontend only.

## Round-1 items

- **SEC-3, closed.** The rule picked is "raw and owner-only". It is documented on `DetectResult.Effective` and `BuildInfo`, and pinned by `TestBuildInfoEffectiveIsRawOtherFieldsScrubbed`: a sentinel stays raw in `effective.settings.startCommand` and becomes `[redacted]` in `startCommand` and the hints.
- **STAFF-3, closed** as a documentation fix: the `maxPrepareAndBuild` comment and the config error now say that the rule bounds only prepare + build. The backlog has the StartToClose item (next maintenance batch).
- **STAFF-4, closed**: the wiring goes through the tested `newImageBuilder` helper.
- **STAFF-5, closed**: the typed `*InvalidRootError{Reason}` has `Unwrap() == ErrInvalidRoot`, and `buildError` reads the reason with `errors.As`. Tests cover the bare, typed and wrapped forms, and `TestDetectInvalidRootDirectory` asserts that the reason never contains the path.

## Findings

### R2-1 (low, plan text): the fail-closed check runs after clone and Detect, not "before any command runs"
`buildArgs` runs after `git clone`/`checkoutRef` and after `Detect` (that is, after `railpack prepare`), because only Detect knows which builder the build uses. It still runs before `EnsureBuilder` and `buildx`, so no Railpack build ever starts without a valid key, and that is what the tests pin. In practice the path cannot be reached: the worker exits at startup without a key, and `BuildImage` always sets `ServiceID`. **Plan correction** (Task 5 "Cache isolation" paragraph): replace "before any command runs" with "after Detect and before `buildx` (no builder is created and no build starts)". `decisions.md` keeps the CTO's original wording. This file records the as-built deviation.

### R2-2 (info, plan text): attestation flags also go on the legacy argv
The plan says "on both paths". Correct it to "on every build (Dockerfile, Railpack and the legacy generated-Dockerfile argv `buildx build --builder <b> --provenance=false --sbom=false --load -t <image> .`)".

### R2-3 (info, plan text): where the key is derived
The plan (Task 5 Interfaces) says "`cmd/worker/main.go` derives `CacheKeySecret` once at startup". As built, `newImageBuilder` in `cmd/worker/startup.go`, called from `run` in `main.go`, builds the whole `build.Builder` (STAFF-4). Name that helper in the plan.

### R2-4 (info, plan text): Step 5 fix-round checks are done
"The `buildx du` and tag@digest checks run with the fix round." Replace this with: done 2026-12-30, record in `review/plan4/task-5.md`, throwaway builder `t5fixcheck` with the `express` fixture (32-hex `exec.cachemount` IDs, no service ID, frontend resolved by digest). The `cp-builder` check stays at the Part 1 gate.

### R2-5 (info, plan text): carry-forwards that are now settled
- Task 7 "Staff nits … Optional (STAFF-5): make the invalid-root error typed …": done in the fix round (fb24a8d (squashed into 07e267b)). Remove it or mark it done.
- Task 10 "SEC-3 (only if the Task 5 fix round did not settle it)": settled as "raw and owner-only", pinned by `TestBuildInfoEffectiveIsRawOtherFieldsScrubbed`. Keep only the commands-in-history re-check (STAFF-7).

### R2-6 (low, carry-forward to Task 7 with SEC-4): treat the cache-key as a secret when scrubbing BuildKit output
The worker never prints the key, but `buildx` stderr (the last 2000 characters, kept in the error of a retryable build failure) and Task 7's build log are BuildKit's own output. The real check showed that `buildx du` names cache mounts `"<key>-npm-install"`. Whether plain progress output ever prints a mount ID was not checked. CTO residual (3) treats the tenant's own key as harmless to the tenant, but the key must not reach anyone else, and worker logs are shared infrastructure. **Add to Task 7's SEC-4 carry-forward:** the scrubber that runs over buildx stderr and the build log gets `CacheKey(secret, serviceId)` (and Task 6's `secrets-hash`) as a redaction value, with a test row whose stderr holds `id "<key>-npm-install"`, plus a grep of one real `--progress plain` Railpack build for the key.

## Docs as built (uncommitted text checked against the code)

- **Runbook bump list** names `railpackFrontendDigest` with the `imagetools inspect` instruction and says "leave it unset": correct.
- **CLAUDE.md env line** (committed) gives the `tag@digest` frontend and "config refuses any other value": correct.
- **Backlog**: covers builder isolation (before first VM deploy), the sandbox-escape note, the key-rotation note, the re-homed `railpack prepare` sandbox item, the FS-6 digest line marked for the frontend, the STAFF-3 item and OBS-4. This matches the ruling.
- **Plan Tech Stack, Task 3 Interfaces, Task 5 argv/Step 1, Task 6 `build-secrets-hash`/cache note, and Part 1 gate line** match the code, apart from R2-1 to R2-5.
- **`decisions.md`**: the ruling text matches what was built, apart from the R2-1 wording, which is recorded here and not edited in the CTO's text.
