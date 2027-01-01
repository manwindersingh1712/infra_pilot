# Plan 4 Task 0: refresh the plan against the code (2026-12-29)

Engineer record. Scope: `docs/superpowers/plans/2026-10-11-go-plan4-railway.md` only; no code changed. Base: `go-migration` at `0c0e42e` (Plans 1-3 done, Plan 3 final gate GO 2026-12-23).

Re-read: `control-plane-go/internal/api/{services.go,canvas.go,server.go,deployments.go,logs.go,ratelimit.go}`, `internal/workflows/{activities.go,deploy.go,names.go,staleness_test.go,replay_test.go}`, `internal/worker/build/{builder.go,realgit_test.go}`, `internal/runtime/{docker.go,exec.go,logstream.go}`, `internal/store/{models.go,services.go,deployments.go,envvars.go}`, `internal/logs/{entry.go,clickhouse.go,redis.go}`, `internal/config/config.go`, `internal/testutil/{fakes.go,fixtures.go}`, `cmd/worker/{main.go,startup.go,Dockerfile}`, `cmd/migrate/main.go`, `docker-compose.prod.yml`, `.dockerignore`, `migrations/` (latest `00004_refresh_family.sql`), `scripts/{smoke-worker.sh,e2e-temporal.sh,smoke-prod.sh}`, `.github/workflows/ci.yml`, `cp-ui/src/lib/{api.ts,errors.ts}`, `cp-ui/src/components/{CreateServiceModal.tsx,ServiceDetailsPanel.tsx,LogViewer.tsx,ServiceNode.tsx}`, `cp-ui/package.json`. Plus `decisions.md` (2026-12-23 entries) and `backlog.md` "Final gate owner assignments (2026-12-23)".

## Railpack version decision

- Latest release: **v0.46.2** (`gh api repos/railwayapp/railpack/releases/latest --jq .tag_name`, published 2026-12-22). Every `v0.40.1` / `0.40.1` in the plan is now `v0.46.2` / `0.46.2` (header, parity table, Task 3 config default, script example, error message).
- Frontend `ghcr.io/railwayapp/railpack-frontend:v0.46.2` exists (`docker manifest inspect`, read-only): OCI index for linux/amd64 + linux/arm64, index digest `sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a` (recorded in the plan header for a later digest pin; backlog "pinning images by digest" is a next-maintenance-batch item).
- Release assets: `railpack-v0.46.2-{arm64,x86_64}-{apple-darwin,unknown-linux-musl}.tar.gz` (plus Windows zips), `checksums.txt` (`<sha256>  <asset>` lines), `metadata.json`. The musl builds suit the alpine 3.23 worker image.
- Why the newer one: v0.40.1 is three months old; the releases since then carry hardening that matters for a multi-tenant builder (mise "untrusted configs hardened" in v0.41.0, "untrusted project settings ignored" in v0.43.0, fail-closed install verification in v0.46.0, PHP CVE default in v0.43.1) and the stable secret ordering fix (v0.46.1) that Task 6's cache hashing benefits from. The user approved v0.46.2 at Part 1 start (START-HERE §5, row "Plan 4").
- Checked unchanged between v0.40.1 and v0.46.2 (source diff of `cli/prepare.go`, `cli/common.go`, `core/app/environment.go`): `prepare` flags (`--plan-out`, `--info-out`, `--env`, `--build-cmd`, `--start-cmd`, `--config-file`, `--error-missing-start`, `--hide-pretty-plan`, `--show-plan`), the `FromEnvs` parsing, the info file shape (`railpackVersion`, `resolvedPackages`, `metadata`, `detectedProviders`, `logs`, `success`; the plan itself is nil'ed out of the info file), and the plan's `deploy.startCommand`. Frontend build args `cache-key`, `secrets-hash`, `github-token` are documented at v0.46.2.

### Changelog v0.40.1 → v0.46.2: what changes the plan

| Release | Change | Effect on the plan |
|---|---|---|
| v0.41.0 | PHP Symfony support; mise 2026.10.8 (Java → Temurin, Node GPG-verified, untrusted configs hardened, lockfile rev 3) | None (golden files are captured with v0.46.2 anyway). |
| v0.42.0 | Turborepo cache, Zig provider, Yarn Berry pnpm linker fix | None. |
| v0.43.0 | **Breaking:** default build excludes `node_modules`/`venv`/`.venv` when there is no `.dockerignore`; Procfile parsed line by line; Ruby version via mise | Task 4 fixture note: fixtures ship no `node_modules`/`.venv`. |
| v0.43.1 | PHP CVE default; mise: release-age cooldown for every backend, fail-closed verification, **a bare `go 1.21` in go.mod no longer selects a Go version** | Task 4 `gohttp` fixture: add a `toolchain` line or let the golden file record the default. |
| v0.44.0 | Frontend honours no-cache; static-site output reported in build metadata | Task 4: the info parser ignores unknown fields. |
| v0.45.0 | **Breaking:** unpinned builds default to Go 1.26, Rust 1.98, pnpm 12; Procfile start command logs a warning; `--platform` falls back to `DOCKER_DEFAULT_PLATFORM` | Task 4 golden versions; `DOCKER_DEFAULT_PLATFORM` is one of the env names in **[CTO-2]**. |
| v0.46.0 | **Breaking:** FastAPI server detection ignores comments and dev-only dependencies; `fastapi[standard]` alone now gets a uvicorn start command; start commands use the detected entry file; mise: `ubi:` removed, fail-closed install verification | Task 4 `fastapi` fixture lists `fastapi[standard]` or `uvicorn` as a production dependency. |
| v0.46.1 | Node pnpm node-gyp fix; Go root-library builds `cmd/`; **secrets hashed and ordered stably** | Task 6: Railpack's own plan is deterministic across secret map orders. |
| v0.46.2 | mise 2026.12.12 (Node release-age dating, locked Python builds, bun install scripts, Java 8) | None beyond the mise pin noted in **[CTO-1]**. |

Nothing in the range changes `prepare`'s CLI, the info/plan JSON fields the plan reads, the frontend build args, or `railpack.json`'s format in a way the plan depends on (`deployOutputs` now also takes plain strings, v0.45.0; the plan does not write `railpack.json`).

### Facts found in the v0.46.2 source and docs (not version changes, but the plan was wrong or silent)

1. `prepare` does **not** read user variables from its process environment by itself. `--env NAME=VALUE` sets a value; a bare `--env NAME` inherits `NAME` from the process environment (`FromEnvs`). The plan's "user build vars are passed through `RunEnv` as process env, never args" only works with the bare `--env K` names in argv. Fixed in Task 4 step 4 (names in argv, values in env).
2. Exit codes: `1` = cannot be planned (non-retryable), `75` = transient (retry). The info file is written even on failure. Added to Task 4.
3. The info file omits the plan, so the start command is read from `railpack-plan.json` `deploy.startCommand`. Task 4 now caps and parses both files; golden files are captured for both.
4. `prepare` downloads mise (pinned `2026.12.12`) into `/tmp/railpack/mise` on first use, without a checksum check, and executes it (with `MISE_SAFE=1`, `MISE_PARANOID=1`) against the app directory. **[CTO-1]**.
5. Railpack reads `railpack.json` from the build context on its own. **[CTO-7]**.

## Deviations (old → new, why)

Header / prerequisites / Task 0
- Railpack `v0.40.1` → `v0.46.2` everywhere; frontend digest recorded. Why: above.
- Added a "Refreshed 2026-12-29" paragraph and the `[CTO-n]` marker convention. Why: the plan keeps the original design where a design question is open.
- Prerequisites: status per bullet (Plans 1-3 gate met; rollback window closed; backup to take before Task 1; Railpack not installed on this Mac yet).
- Task 0 checkboxes ticked, with today's paths.

Global Constraints
- Added the CI "Forbid shell invocation" rule and gosec, and the Plan 3 build bounds (`BUILD_TIMEOUT`, `MAX_REPO_BYTES`, git step and push timeouts, `BuildImage` 30 min StartToClose) that Railpack `prepare` now shares. Why: Plan 3 final-gate fixes `41e631d` (squashed into `c96aaa5`), `9c8f23a` (squashed into `36ac306`); engineer brief rule 9.

Existing code to reuse
- Rewritten against today's names: `Builder` fields (`BuildTimeout`, `MaxRepoBytes`), `checkRepoSize`, `ErrBuildTimeout`, `RepoTooLargeError`, `gitArgs`; `LoadJob`, `Claim`, `ClaimDeploy` (`ServiceBusy`), `RetirePrevious`, `BuildImage`'s error mappings, `MarkBuiltInput`; the activity option helpers and the staleness/replay tests; `ContainerName`, `TaskQueue`; `limitArgs`, `ValidEnvKey`, `validateEnv`, `writeEnvFile`, `gitEnv` (PROD-F2 allow-listed env + empty HOME, `c2b36d4` (squashed into `ad19cff`)); `runtime.LogSink`; `ReservedEnvKey`, `ReplaceEnvVarIfEquals`; `ValidRepoURL`/`ValidBranch`/`ValidRef`; config parsers; `cmd/worker/startup.go` helpers; `FakeRunner.Handle`, `newHarnessWith`, `decode`. Why: Plans 2-3 added or renamed them.

File structure
- Migrations `00004_railway.sql` → `00005_railway.sql`, `00005_railway_data.sql` → `00006_railway_data.sql`. Why: `00004_refresh_family.sql` (Plan 2 Task 6) took 00004.
- Added `logsink.go`, the `no-start`/`empty` fixtures (already used by Task 4's text), plan golden files, `staleness_test.go`, `testdata/*.json`, `internal/api/{deployments.go,logs.go,server.go}`, `internal/config/config.go`, `cmd/worker/{startup.go,Dockerfile}`, `cmd/migrate/main.go`, `docker-compose.prod.yml`, `.env.production.example`, and the UI files that hard-code service types or log sources (`LogViewer.tsx`, `ServiceNode.tsx`, `DeleteServiceDialog.tsx`, `DeploymentStageTracker.tsx`, `lib/errors.ts`, `cp-ui/scripts/check-api-logic.ts`).

Task 1
- Migration `00005`, commit message `(00005)`, test `TestMigrateDownUp00004` → `TestMigration00005Railway` in `internal/db/migrate_integration_test.go` (the file and naming pattern of `TestMigration00004RefreshFamily`); it also checks the defaults on existing rows.
- `internal/store/services_test.go` does not exist yet (service tests are in `owner_test.go`/`teardown_test.go`): marked as new.
- `deploymentCols`/`scanDeployment` named (the deployment list/owner queries must carry the new columns); `Deployment.Warnings` JSON is `[]`, not `null` (API contract).
- `Job.Providers []string` added: Task 8 decides `NODE_ENV` from the build info providers, but `RunContainer` only sees `store.Job`. Plumbing, not design.
- `internal/api/services.go` `deleteService` hard-codes `TypeMongoDB || TypeRedis` for `purge_choice_required`; Task 1 switches it to `store.IsManaged` so Postgres/MySQL also need the explicit data choice. Why: otherwise a bare `DELETE` of a Postgres service would skip the safety the Plan 2 decision gave managed data.
- Note: with postgres/mysql in `IsManaged` before Part 2 Task 4 adds `Managed` entries, a deploy fails with the existing non-retryable `image_not_built_yet`; a test pins it.

Task 2
- `toml` is not yet in `go.mod`; govulncheck reminder.
- Symlink rule made precise: `os.Root` follows a symlink that stays inside the root, so `Lstat` first; reads bounded by `io.LimitReader`.

Task 3
- Files: the worker image is `cmd/worker/Dockerfile` (alpine 3.23 + tini, Plan 3); the check lives in `cmd/worker/startup.go` next to `checkGitVersion`; added `docker-compose.prod.yml`, `.env.production.example`, `runbook/prod-compose.md`.
- The Dockerfile installs Railpack in a separate `alpine:3.23` build stage (`bash`, `curl`, the script, `ARG RAILPACK_VERSION=0.46.2`) and copies only the binary. Why: the script is bash (`set -euo pipefail`) and alpine has no bash; the final image should not gain curl/bash. A `config_test.go` check compares the Dockerfile `ARG` with the config default (enforces Global Constraint "CLI version and frontend tag are the same pinned version").
- Script details: real asset names, `uname -m` mapping, `shasum -a 256` on macOS (no `sha256sum`).
- `RAILPACK_PREPARE_TIMEOUT_SECONDS` parsed with the existing `num` helper (same style as `HEALTH_TIMEOUT_SECONDS`).
- Consequences of the startup check listed: `smoke-worker.sh` and `smoke-prod.sh` need Railpack; `e2e-temporal.sh` and CI only run `go test`.
- Step 2-4: build the worker image with a throwaway tag (never `compose up` on the dev stack, decisions 2026-12-23) and run `railpack --version` in it.

Task 4
- Bare `--env K` mechanism, exit codes 1/75, info written on failure, start command from the plan file, 4 MiB cap on both files, unknown info fields ignored (see "Facts" above).
- `ErrInvalidRoot` must be matched before `BuildImage`'s existing `gitsrc.ErrInvalid` branch, or it would surface as `invalid_build_source` instead of Review Focus 2's `invalid_root_directory`. Why: inconsistency in the original plan, resolved in favour of Review Focus 2.
- Fixtures: `fastapi` lists `fastapi[standard]`/`uvicorn` (v0.46.0), `gohttp` Go version (v0.43.1/v0.45.0), no `node_modules`/`.venv` (v0.43.0).
- `FakeRunner.Handle` writes the golden files to the `--plan-out`/`--info-out` paths (prepare writes files, not stdout).

Task 5
- `build.Builder` gains `RailpackBin`, `RailpackFrontend`, `PrepareTimeout` (wired in `cmd/worker/main.go`); `MarkBuiltInput` gains `Builder`, `Info`.
- Build keeps `--load`, `BUILD_TIMEOUT`, then `docker push` under `pushTimeout`, behind the clone/`checkoutRef`/`checkRepoSize` steps (Plan 3).
- `ErrInvalidRoot`/`ErrDetectFailed` join the non-retryable mappings without a cause.
- GetVersion reason made explicit: `BuildImage`'s result type changes from `string` to a struct, which an old history cannot decode; replay file next to `testdata/deploy_history.json`; CI `workflowcheck` must stay clean.
- Step 5 answered ("check in Task 0"): Plan 1's e2e has **no** local https git server (`gitSafe` refuses `file://`; `realgit_test.go` overrides only for its own `file://` clone), so a throwaway public repo is needed, and creating it is an external action that needs the user.

Task 6
- `FakeRunner` records env as `Call.Env` (values never in `Commands()`); `RunEnv` mirrors `Run`'s buffers/timeouts and refuses `git` (git keeps `gitEnv`).
- The env-name collision question is marked **[CTO-2]**; implementation follows the plan text until then, with a mandatory Security gate.

Task 7
- `build.LogSink` (`Line`) is distinct from the existing `runtime.LogSink` (`Write(ctx, logs.Entry)`); `NewRedisSink` takes a `runtime.LogSink` (so `*logs.Redis` or a fake) instead of `*logs.Redis`. Each write bounded like `runtime.sinkTimeout`.
- `buildx` runs with `--progress plain` (line-oriented output for the sink; also what backlog STAFF-4 asks for).
- The API log filter is `?sources=` (plural) against `validSources` (`stdout`, `stderr`, `system`), so `build` must be added (and `predeploy` in Task 10), or `?sources=build` answers 400. ClickHouse `source` is `LowCardinality(String)`: no schema change. Step 5 uses the real route and the SSE ticket flow.
- PROD-F1's `[error]` line is conditional on **[CTO-4]**.

Task 8
- `NODE_ENV=production` is merged into every non-managed service today; it now follows `Job.Providers`. `DefaultAppPort` (8080) applies to `app`/`image`; `DEFAULT_CONTAINER_PORT` [3080] keeps its legacy meaning.

Task 9
- `MarkDeployed` must store the discovered port, because `RevertRoute` re-points nginx from the stored `containerPort`. `WaitHealthy` returns only `error` today; `healthOptions()` is unchanged so the staleness sum does not move. `sh -c` is only a container command (CI grep allows it).

Task 10
- `runArgs` hard-codes `--restart unless-stopped`; `validSources` gains `predeploy`.
- Workflow order now names `ClaimDeploy` (between `MarkBuilt` and `EnsureNetwork` in today's code), so PreDeploy runs while the row is `deploying` and holds the service lock.
- PreDeploy joins `TestDeployingStaleWindowExceedsDeployPhase` (sum ~3h29m vs 4 h). If it does not fit: **[CTO-6]**.
- PreDeploy pulls the image itself: the original text said "after RunContainer's pull" but its own order puts PreDeploy before RunContainer.

Task 11
- Files: `listDeployments` only (there is no single-deployment GET route); `DetectWorkflow` registers in `cmd/worker/startup.go` `registerWorkflowsAndActivities`; `cmd/api/main.go`.
- "Plan 2 limiter" is per IP (`ipLimiter`); per user means a new instance keyed by user ID.
- Tasks 11 and 12 reach the dev stack together (the current UI sends `serviceType`, which becomes `service_type_retired`).
- The synchronous detect is marked **[CTO-3]**.

Task 12
- Existing tabs mapped (`env` → Variables, existing `connection` → Connect, new Settings, Logs stays); `api.ts` has only `apiFetch` (typed wrappers are added on it); 30 s `REQUEST_TIMEOUT_MS`; new error codes in `lib/errors.ts`; `LogViewer` sources; `ServiceNode` icons; `DeleteServiceDialog` managed types; `check:logic` and `npm audit` added to the step (CI's ui job runs them).

Task 13
- `cmd/migrate` has no Temporal client today and its usage line lists `up|status|baseline`/`encrypt-env`; prod runs `migrate` from the API image as a one-shot compose service. `POST /services/:id/convert` depends on **[CTO-3]**. `.claude/CLAUDE.md` type docs to update.
- Gate: OBS-1 (`internal/runtime` holds `go test` open ~16 min) noted; gosec/govulncheck/golangci-lint/`check:logic`; image build + `smoke-prod.sh` (isolated project) subject to **[CTO-1]**.

Part 2
- P2-1: migration `00006`, `TestMigration00006RailwayData`; project variables use `enc:v1:` from the first write (`encrypt-env` scans only `EnvVar`); slug on create; rename route **[CTO-5]**.
- P2-2: key validation sits in `setServiceEnv` next to `ReservedEnvKey`.
- P2-4: `PostgresPasswordEnv`/`MySQLPasswordEnv` + `ReservedEnvKey` cases (the env API must refuse to overwrite generated passwords, like Redis/Mongo); `EnsureCredentials` and the empty-password guard already key off `Managed`.
- P2-5: extends the existing Connection tab (filtered reveal `?reveal=true&keys=`); `redis://default:<pw>@` confirmed by the Plan 2 cutover verification.
- P2-6: route is `POST /services/connections` (not `/canvas/connections`); `suggestions` is an added field, `[]` when empty.
- P2-7: `deploy()`/`deployService` event and `commitSha` handling for `image`; overlap with backlog P3 Task 2 SEC-2.
- Part 2 gate: gosec/govulncheck/`check:logic` added.

Self-review notes: lists the plumbing names Task 0 added (no new types).

## Overlap with the final-gate backlog (2026-12-23 owner assignments)

| Backlog item (owner) | Plan 4 task that absorbs it | Note |
|---|---|---|
| STAFF-4 build output (clone/buildx/push, `--progress plain`) into the deployment log (before first VM deploy) | **Task 7** (live build logs, `[clone]`/`[detect]`/`[build]`/`[push]` lines, `--progress plain`) | Fully covered once Task 7 lands; mark STAFF-4 done there. |
| PROD-F6 Logs empty-state; build output not shown (wording: next maintenance batch; build output with STAFF-4) | **Task 7** (build output) + **Task 12** (Build/Deploy log toggle, live build logs while `building`) | Wording part stays with the maintenance batch unless Task 12 takes it. |
| PROD-F1 failure reason invisible; missing/private repo retried ~6 min (before first VM deploy) | Partly **Task 7** (`[hint]` lines; optional `[error]` line) and **Task 11/12** (deployment `warnings`, `buildInfo.hints`, detect card failure hints) | Not covered: a `lastError` field or final `system` line for every failure, non-retryable "repository not found / authentication failed", the failed-deployment Logs empty state. **[CTO-4]** decides whether Task 7 takes the rest. |
| FS-6 SSRF-lite: repo hosts resolving to loopback/private/link-local incl. 169.254.169.254, plus host egress firewall (before first VM deploy) | None today | Backlog says PROD-F1/STAFF-4 ship with or after it. Task 7 (clone errors in user-visible logs) and Task 11 (detect returns clone/prepare hints to the caller) make the probe readable. **[CTO-4]**. The egress firewall part also interacts with Task 3's new egress needs (GitHub/mise for `prepare`, `ghcr.io` for the frontend). |
| FS-2 residual disk quota on `build_work` (before first VM deploy) | None | Railpack builds use the same `build_work` volume; `prepare` adds `/tmp/railpack/mise` (CTO-1). No change in scope. |
| STAFF-7 silent log loss past ~10,000 lines per flush interval (next maintenance batch) | Interacts with **Task 7** | A build can write up to 10,000 lines into the same hot tier within one flush interval; the gap metric from STAFF-7 should cover `source=build`. |
| "Pinning images by digest" (next maintenance batch) | **Task 3** (optional) | Frontend index digest recorded in the plan header; pinning `RailpackFrontend()` by digest is a small follow-up, left to that batch. |
| P3 Task 2 SEC-2 registry image swap (before multi-host) | **P2-7** image services | Tag-addressed public images; unchanged owner. |
| P1 gate SEC-3 / FS-5 gosec blind to type-aware rules (next maintenance batch) | None | New code must still pass `gosec -exclude=G204`; noted in Global Constraints. |
| OBS-1 runtime test child-process leak (next maintenance batch) | Task 13 / P2 gate | Noted: run `internal/runtime` alone in the background. |

## Needs CTO

1. **[CTO-1] Providing mise to `railpack prepare` in the prod worker (Task 3).** `prepare` downloads mise `2026.12.12` into `/tmp/railpack/mise` on first use, without checksum verification, and executes it. The prod worker has `read_only: true` and `tmpfs: /tmp`, and Docker mounts tmpfs `noexec` by default (verified here: `docker run --rm --pull never --tmpfs /tmp busybox:1.36 grep ' /tmp ' /proc/mounts` → `rw,nosuid,nodev,noexec`), so `prepare` cannot run mise there. Options: (a) pre-seed a checksum-verified mise at the pinned version in the image and mount a named volume (exec allowed) at `/tmp/railpack`; (b) `tmpfs: /tmp:exec` and let Railpack download mise at runtime (no checksum); (c) pre-seed mise into the image at a path outside `/tmp` if Railpack can be pointed there (it cannot today: `InstallDir` is a constant). Engineer's lean: (a), with the mise checksum in the Dockerfile stage like Railpack's. Also confirms the egress requirement (GitHub, mise version index, `ghcr.io`) against FS-6's planned egress firewall.
2. **[CTO-2] Build-time env-name collisions and the base environment (Tasks 4, 6).** User build variables go into the process environment of `docker buildx build` and `railpack prepare`, both of which read their own environment: a user key `DOCKER_HOST`, `DOCKER_CONFIG`, `BUILDX_BUILDER`, `DOCKER_DEFAULT_PLATFORM`, `PATH`, `LD_PRELOAD`, `HOME`, `GITHUB_TOKEN`, `SSL_CERT_FILE`, `HTTPS_PROXY` would change how the worker's own command runs (pointing the build at another daemon, swapping binaries, or leaking a token). `runtime.ValidEnvKey` only checks the charset. Also `ExecRunner` hands every non-git command the worker's full environment (`DATABASE_URL`, `ENV_ENCRYPTION_KEY`, `CLICKHOUSE_PASSWORD`), and mise reads `GITHUB_TOKEN` from it. Options: (a) deny-list those names for builds (warn and skip, as Task 6 does for invalid keys); (b) worker-chosen env names for buildx: `--secret id=K,env=CP_BUILD_SECRET_<n>` with the value in `CP_BUILD_SECRET_<n>`, so the user key never becomes a process variable. `prepare` has no such indirection (a bare `--env K` reads `K` itself, and `--env K=V` would put the value in argv), so colliding names would still need (a) there; (c) give `docker`/`railpack` an allow-listed base environment like `gitEnv` (PATH, DOCKER_* the operator set, proxies, CA certs) and put user values on top only for `--secret` ids. Engineer's lean: (b)+(c) together. Minor: `secrets-hash` is an unsalted sha256 of the values passed as a build arg; low-entropy secrets could be brute-forced from wherever BuildKit records build args (provenance/history). Consider an HMAC keyed per service.
3. **[CTO-3] Synchronous detect preview (Tasks 11, 12, 13).** The plan has the API start `DetectWorkflow` and wait up to 120 s. Today: the API holds no Temporal client by design (all workflow starts go through the outbox), `NewHTTPServer` sets `WriteTimeout` 30 s, and the UI's `apiFetch` gives up after 30 s. Options: (a) keep it synchronous: add a Temporal client to the API (+ `TEMPORAL_HOST_PORT` in the API config, compose `depends_on: temporal`), extend the write deadline per request with `http.ResponseController` as the log stream does, and give the UI call its own timeout; (b) asynchronous: `POST /services/:id/detect` writes an outbox event and returns 202 with a detect id, the worker stores the `DetectResult` (a small table or Redis with a TTL), and the UI polls `GET /services/:id/detect/<id>`; (c) API Temporal client but async (start, return the workflow id, poll via the API). `POST /services/:id/convert` (Task 13) has the same dependency. Engineer's lean: (b), it keeps the outbox as the only path into Temporal.
4. **[CTO-4] Sequencing with FS-6 / PROD-F1 (Tasks 7, 11).** The final gate says build output and failure reasons ship with or after the SSRF-lite range check, because readable clone errors turn it into a probe. Plan 4 Task 7 and Task 11 make clone/prepare errors user-visible. Decide: (a) add the FS-6 repo-host range check (resolve, refuse loopback/private/link-local/metadata, also at clone time) as a Plan 4 task before Task 7; (b) keep build output out of user-visible logs on any VM until FS-6 lands (dev Mac only); also whether Task 7 absorbs the rest of PROD-F1 (final `[error]`/`system` line, non-retryable repo-not-found/auth-failed, failed-deployment empty state).
5. **[CTO-5] Rename route for slugs (P2-1).** P2-1 says renaming a service recomputes the slug and answers 409 `name_taken`, but no route renames a service today and Task 11's settings PATCH does not carry `name`. Options: `PATCH /services/:id` `{name}`, or `name` inside the settings PATCH, or no rename in Plan 4 (slug fixed at create).
6. **[CTO-6] Deploy-phase stale window (Task 10).** PreDeploy (10-minute cap) runs while the deployment is `deploying`. `TestDeployingStaleWindowExceedsDeployPhase` must include it; today's sum is about 3h29m against `DeployingStaleAfter` = 4 h. With one attempt PreDeploy adds ~10 min and fits; with the `retry` policy (6 attempts) it would not. If the Engineer's options do not fit, raising the 4 h window (which also lengthens how long a killed run blocks its service) is a CTO decision.
7. **[CTO-7] `railpack.json` in the repo (Tasks 2, 4, 12).** Railpack reads `railpack.json` (or `--config-file`) from the build context and lets it override steps, commands, packages and deploy variables. The plan's config layer parses only `infrapilot.json`/`railway.json`/`railway.toml`, so a `railpack.json` silently changes the build without an `Origin` badge. Options: accept and document ("railpack.json is honoured by Railpack itself"), surface its presence in `DetectResult.ConfigFile`/hints, or point `--config-file` at a non-existent name to disable it. Engineer's lean: surface it (Railway honours it too).

## Not changed (checked and still right)

- Railway parity table, Review Focus 1-5, the Part 1/Part 2 split, type names in "Self-review notes".
- `os.Root` rules (engineer brief rule 10) already in Global Constraints.
- The plan's migration SQL (`-- +goose NO TRANSACTION`, `ALTER TYPE … ADD VALUE IF NOT EXISTS`) works on Postgres 16; only the file number changed.
- Nginx: routes are `UpsertRoute(serviceID, containerName, port)` by container name; the Plan 3 startup reconcile reattaches nginx to project networks and is unaffected by Plan 4 (port discovery feeds the same `port` argument). Caddy fronts prod and forwards tenant hosts to nginx:80, so tenant routing is unchanged; `INFRAPILOT_PUBLIC_DOMAIN` comes from `Router.RuntimeURL` as before.
- `ClaimDeploy`'s 4 h window (pinned by test) is untouched except for **[CTO-6]**; `LEGACY_VOLUME_ROOT=off` in prod needs nothing from Plan 4.
