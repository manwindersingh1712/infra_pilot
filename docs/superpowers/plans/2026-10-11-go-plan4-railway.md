# Plan 4: Railway-style services (builds, settings, databases, variables, networking)

> **For agentic workers:** REQUIRED: execute this plan with the team orchestration in spec §13 (`docs/superpowers/specs/2026-10-07-go-temporal-design.md`). The Engineer follows `docs/superpowers/agents/engineer.md`, test first, then code, then commit. After every task, Security, Staff and Verifier review in parallel; **Product** also reviews every task that changes API responses or the UI. Records go in `docs/superpowers/review/plan4/task-<n>.md`. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move Infra Pilot from "pick a JS service type" to Railway's model. Give it a repo in any language and it deploys: Dockerfile if present, otherwise Railpack. It gets Railway's settings (root dir, build/start/pre-deploy commands, healthcheck, restart policy, target port), config as code, `PORT` injection, live build logs, managed Postgres/MySQL/Redis/Mongo with connection variables, reference and shared variables, private networking, and public-image services. Where cheap, it goes further than Railway: a detect preview before the first deploy, real listening-port discovery, plain-English build hints, `railway.json`/`railway.toml` compatibility, and canvas connections that offer reference variables.

**Architecture:** The worker's build step (`internal/worker/build`) gains `Detect` (builder choice and Railpack `prepare`) and builds either the repo Dockerfile or the Railpack plan in the existing isolated buildx builder (`cp-builder`). Service settings live in new `Service` columns, merged with an optional repo config file (repo wins, as on Railway). The deploy workflow gains a pre-deploy step, HTTP health checks and port discovery behind `workflow.GetVersion`. Variables are resolved inside the activities (`${{svc.VAR}}`, `${{shared.VAR}}`, `INFRAPILOT_*`), so plaintext never enters workflow history. The API and UI from Plan 2 get the new create flow, a Settings tab and the detect preview.

**Tech Stack:** Go 1.27, Temporal Go SDK, Railpack CLI **v0.46.2** (MIT; BuildKit frontend used by digest: `ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a`, the index digest; 2026-12-30 SEC-2 ruling), docker buildx, `github.com/BurntSushi/toml`, Postgres 16 (goose), React 19 + Vite UI.

**Refreshed 2026-12-29 (Task 0)** against `go-migration` after Plans 2 and 3: paths, migration numbers (`00005`/`00006`), names and the Railpack pin are current. Every deviation is in `review/plan4/task-0.md`. The seven design questions the refresh found (CTO-1..7) were ruled on the same day (`review/decisions.md`, "2026-12-29 Plan 4 Task 0 rulings (CTO)"); each ruling is written into the task it affects (tagged "CTO-n ruling"), and Task 6a (SSRF guard) was inserted before Task 7.

**Spec:** this document is the design record (no separate spec). Background: the 2026-10-11 discussion. Railway uses Railpack (successor of Nixpacks) when there is no Dockerfile, injects `PORT`, and supports config as code and reference variables. Sources: https://blog.railway.com/p/introducing-railpack, https://railpack.com/platforms/running-railpack-in-production, https://railpack.com/config/environment-variables, https://github.com/railwayapp/railpack.

---

## Prerequisites (do not start before all are true)

- Plans 1, 2 and 3 are executed and their gates passed (START-HERE §5 tracker). Met: Plan 3 final gate GO on 2026-12-23 (`review/decisions.md`), hand-off recorded in `db09e76`.
- The Plan 1 rollback window is closed, the Go API serves the UI, and Node is frozen (`control-plane/FROZEN.md`). Met (decisions 2026-10-15).
- A fresh DB backup exists (`pg_dump`), plus the `ENV_ENCRYPTION_KEY` backup. Take it right before Task 1 runs its migration on the dev DB.
- Railpack installed locally at the pinned version (Task 3 adds the script). Not yet: `railpack` is not on this Mac's PATH (2026-12-29), Task 3 installs it.

## Task 0: Refresh this plan against the code as it is at pickup time

This plan was written on 2026-10-11 while Plan 2 was at Task 3. Plans 2-3 will change files it touches.

- [x] Re-read: `control-plane-go/internal/api/services.go`, `internal/api/canvas.go` (or wherever Plan 2 put the canvas handlers), `internal/workflows/{activities.go,deploy.go,names.go}`, `internal/worker/build/builder.go`, `internal/runtime/{docker.go,exec.go}`, `internal/store/{models.go,services.go,deployments.go,envvars.go}`, `cp-ui/src/lib/api.ts`, `cp-ui/src/components/{CreateServiceModal.tsx,ServiceDetailsPanel.tsx}`, the worker Dockerfile and compose file Plan 3 created, and the latest migration number in `control-plane-go/migrations/`. (Worker image: `control-plane-go/cmd/worker/Dockerfile`; compose: `control-plane-go/docker-compose.yml` + `docker-compose.prod.yml`; latest migration `00004_refresh_family.sql`.)
- [x] Check the latest Railpack release (`gh api repos/railwayapp/railpack/releases/latest --jq .tag_name`). If it's newer than v0.40.1, pin the newer one everywhere this plan says v0.40.1 and record why in `review/plan4/task-0.md`. (v0.46.2.)
- [x] Update the file paths, migration numbers and function names in this plan to match, and record each deviation in `review/plan4/task-0.md`. A change of design goes to the CTO (`review/decisions.md`).
- [x] Commit the refreshed plan by explicit path.

## Global Constraints

- Never edit or delete `control-plane/` (frozen Node reference).
- Goose owns the schema. Never run `prisma migrate`.
- Every new `docker run` keeps `--cap-drop ALL`, `--security-opt no-new-privileges`, the `Limits` (memory, CPUs, pids) and a project network, just like `runtime.Docker.runArgs` (and `Docker.limitArgs`) today.
- Go code never runs a program through `sh`/`bash` (CI step "Forbid shell invocation" greps for `exec.Command*(…"sh"` and `.Run(ctx, dir, "sh"`; engineer brief rule 9). `sh -c` appears only as the command *inside* a container (`docker run … <image> sh -c …`), as the managed Redis `Cmd` already does. Run `gosec -quiet -exclude=G204 ./...` before every commit.
- Build-step bounds from Plan 3 stay: git steps 5 min each (`defaultGitStepTimeout`), `BUILD_TIMEOUT` (default 20 min, max 25, non-retryable `BuildTimeout`), `MAX_REPO_BYTES` (default 500 MiB, non-retryable `RepoTooLarge`), push 10 min, all inside the `BuildImage` StartToClose of 30 min (ScheduleToClose 45 min). Railpack `prepare` runs inside the same activity, so its timeout comes out of that budget.
- Plaintext secrets (env values, generated passwords, build secrets, repo tokens) never appear in workflow inputs/results/heartbeats, command arguments, logs or error messages. The existing rule: errors name keys, never values.
- Untrusted repo content is only read by `railpack prepare` (static analysis, no repo code runs) and the config-file parser, and only built inside `cp-builder`. Repo files are opened through `os.Root` (no symlink escape). Config files are capped at 64 KiB.
- The Railpack CLI version and frontend image tag are the same pinned version; the frontend is referenced by tag@digest (2026-12-30 SEC-2 ruling).
- API contract as in Plan 2: camelCase JSON, `[]` for empty lists, `{"error": "..."}`, foreign or missing ID → 404.
- UI: inline styles only, the `motion` library for animation, all calls through `cp-ui/src/lib/api.ts`.
- Tests run with `-race`. Docker, Railpack and DB tests run in the background with a log file (subagent watchdog rule).
- Stage by explicit path. Never stage `ruvector.db`, `agentdb.rvf*`, `README_NEW.md` or `.env`. Ask the user before pushing, before the Part 1 conversion, and before anything destructive.

## Review Focus (inputs no single task's happy path covers)

1. **App ignores `PORT`** (hard-coded 3000, or Vite preview on 4173): it must still route, through port discovery (Task 9), with a visible warning. It must not time out silently.
2. **Monorepo with a root directory**, including `rootDirectory` = `../x`, an absolute path, or a symlink out of the repo: reject with 400 / non-retryable `invalid_root_directory` (Tasks 2 and 4).
3. **Repo has both a Dockerfile and a `railway.json` with `builder: RAILPACK`**: the repo config wins, and the UI shows why (Tasks 2, 4 and 12).
4. **A secret value equal to a common word** ("production", "true"): scrubbing must not mangle build logs. Only values of 8+ characters are scrubbed, and the test pins this (Task 7).
5. **Reference to a renamed or deleted service** (`${{db.DATABASE_URL}}` after `db` is renamed): the deploy fails before the pull with `unknown_reference: DATABASE_URL -> db`. It never deploys with an empty value (Part 2 Task 6).

---

## Railway parity (target)

| Area | Railway | Infra Pilot after Plan 4 |
|---|---|---|
| Builder | Dockerfile if present, else Railpack | Same: explicit setting → Dockerfile at `dockerfilePath`/root → Railpack v0.46.2 |
| Languages | Node, Bun, Deno, Python, Go, PHP, Ruby, Java, .NET, Rust, Elixir, static/SPA, shell | Same set (Railpack) |
| Service kinds | Repo, Docker image, Database, Empty | `app`, `image`, `postgres`, `mysql`, `redis`, `mongodb` |
| Overrides | Root dir, build/start cmd, Dockerfile path, pre-deploy, healthcheck, restart policy, target port | Same, Settings tab |
| Config as code | `railway.json` / `railway.toml` | `infrapilot.json`, **plus `railway.json` / `railway.toml`** |
| Port | Injects `PORT`; manual target port | `PORT=8080` injected; **listening-port discovery** with a warning |
| Build logs | Live | Live (`source: "build"` in the Redis hot tier) |
| Detection | Visible in build logs | **Detect preview before the first deploy** |
| Failures | Raw logs | Raw logs **plus one-line hints** |
| Variables | Service, shared, reference, `RAILWAY_*`, available at build | Same, `INFRAPILOT_*`, build secrets |
| Canvas | No action on connect | **Connect app → DB offers the reference variable** |
| Private network | `<svc>.railway.internal` | `<slug>.internal` |
| Databases | Postgres, MySQL, Redis, Mongo | Same, generated passwords, published URLs |

**Out of scope (later plans):** GitHub OAuth, deploy on push and watch paths (roadmap Phase 3); custom domains, TCP proxy and HTTPS (Phase 1); replicas, cron services, app volumes, usage limits and billing (Phase 5); multi-VM (Phase 6). Nothing here blocks them: settings are per service, and builds still go through `ImageBuilder`.

## Existing code to reuse (do not rewrite)

- `internal/worker/build/builder.go`: `Builder{R, Name, Memory, CPUs, Log, BuildTimeout, MaxRepoBytes}`, `BuildAndPush` (clone → `checkoutRef` → `checkRepoSize` → generated Dockerfile for legacy types → `EnsureBuilder` → `docker buildx build --builder <b.Name> --load -t <image> .` under `BUILD_TIMEOUT` → `docker push` under `pushTimeout`), `git` (per-step timeout), `gitSafe`/`gitArgs`, `fail` (scrubbing), `writeDockerfile`'s `os.Root` pattern, `checkRepoSize` (an `os.Root` walk that never follows symlinks), `ErrBuildTimeout`, `RepoTooLargeError`. Legacy generators: `GenerateDockerfile` in `dockerfile.go`.
- `internal/workflows/activities.go`: `LoadJob` (nils `RepoURL`), `Claim`, `ClaimDeploy` (retryable `ServiceBusy`), `BuildImage` (returns the image string; maps `gitsrc.ErrInvalid` → `invalid_build_source`, `ErrBuildTimeout` → `BuildTimeout`, `RepoTooLargeError` → `RepoTooLarge`, all non-retryable), `MarkBuilt(MarkBuiltInput{DeploymentID, Image})`, `RunContainer`, `WaitHealthy`, `SwitchRoute`, `RevertRoute`, `RetirePrevious`, `EnsureCredentials`, `EnsureVolume`, `decryptedEnv`, `merge`, `keepAlive`; `ActivityConfig` (`DefaultContainerPort`, `HealthTimeout`, `HealthInterval`, `LegacyVolumeRoot`, …); interfaces `ContainerRuntime`, `Router`, `ImageBuilder`, `LogStarter`.
- `internal/workflows/deploy.go`: `DeployWorkflow` → `deploy()` with the `stage` struct and the activity option helpers (`shortOptions`, `buildOptions`, `claimDeployOptions`, `runOptions`, `routeOptions`, `commitOptions`, `healthOptions`, `healthStartToClose` = 11 min). `staleness_test.go` (`TestDeployingStaleWindowExceedsDeployPhase`) sums every deploy-phase activity's worst case and must stay below `store.DeployingStaleAfter` (4 h, STAFF-3). `replay_test.go` replays `testdata/deploy_history.json`.
- `internal/workflows/names.go`: `TaskQueue` (`"deployments"`), `DeployWorkflowID`, `ContainerName`, `ServiceAlias`, `NetworkName`, `VolumeName`, `TenantCaps`, `Managed`, `ManagedImage`.
- `internal/runtime/docker.go`: `RunSpec`, `runArgs` (hard-codes `--restart unless-stopped` today), `limitArgs`, `Probe` (busybox `ProbeImage`, `nc -z`), `DetectContainerPort` (kept as a hint), `checkImage`, `checkName`, `ValidEnvKey`, `validateEnv`, `writeEnvFile`. `internal/runtime/exec.go`: `Runner`, `ExecRunner` (git only gets `gitEnv`: allow-listed variables, an empty private `HOME`, `GIT_CONFIG_NOSYSTEM`, PROD-F2; every other command inherits the worker's environment), bounded `headBuffer`/`tailBuffer`, `firstArg`. `internal/runtime/logstream.go`: `runtime.LogSink` (`Write(ctx, logs.Entry)`, implemented by `*logs.Redis`), `maxLogLine` (16 KiB), `sinkTimeout`.
- `internal/store`: `Type*` consts, `IsManaged`, `NeedsRepo`, `ValidServiceType`, `ReservedEnvKey`, `Job`/`GetJob`, `MarkBuilt`, `ClaimDeploy`/`DeployingStaleAfter`, `InTx`, `CreateOutboxEvent`, `EnvMap`, `InsertEnvVarIfAbsent`, `ReplaceEnvVarIfEquals`.
- `internal/secrets`: `Box.Encrypt`, `Box.Decrypt`, `RandomPassword`. `internal/gitsrc`: `Validate`, `ValidRepoURL`, `ValidBranch`, `ValidRef`, `ValidImageTag`, `Scrub`, `RedactURL`, `ErrInvalid`.
- `internal/logs/redis.go`: `(*Redis).Write(ctx, logs.Entry{DeploymentID, Source, Message, Timestamp})`. `logs.Entry.Source` is `stdout | stderr | system` today; the API filters with `?sources=` against `validSources` in `internal/api/logs.go`.
- `internal/config/config.go`: the `num`, `duration`, `size`, `bytesIn` parsers with bounds; `RequireWorker`. `cmd/worker/startup.go`: `checkGitVersion` (pattern for `CheckRailpack`), `registerWorkflowsAndActivities`, `newActivities`.
- `testutil.FakeRunner` (`Handle func(Call) (string, error)`, `Commands()`), `testutil.Seed`, `testutil.RunWithPostgres`/`NeedDB`, the Plan 2 API harness (`newHarness`, `newHarnessWith`, `hs.do`, `hs.token`, `expectStatus`, `decode`).

## File structure (new or changed)

```
control-plane-go/
  migrations/00005_railway.sql               # Part 1 (00004 is refresh_family, Plan 2)
  migrations/00006_railway_data.sql          # Part 2
  internal/svcconfig/{settings.go, repoconfig.go, merge.go}      (+ _test.go)
  internal/worker/build/{detect.go, railpack.go, hints.go, logsink.go, builder.go (changed), dockerfile.go (deleted in Task 13)}
  internal/worker/build/testdata/repos/{express,nextjs,vite-spa,fastapi,gohttp,dockerfile,monorepo,ignores-port,no-start,empty}/
  internal/worker/build/testdata/railpack-{info,plan}-*.json     # golden files captured from the real CLI
  internal/runtime/{exec.go (RunEnv, RunStream), docker.go (ListeningPorts, HTTPProbe, RunOnce, restart)}
  internal/runtime/netstat.go                                     # /proc/net/tcp parser
  internal/workflows/{activities.go, deploy.go, detect.go, names.go, vars.go, staleness_test.go, testdata/*.json}
  internal/store/{models.go, services.go, deployments.go, detectruns.go, events.go, projectvars.go}
  internal/gitsrc/hostguard.go                                    # Task 6a SSRF guard
  internal/api/{services.go, settings.go, detect.go, variables.go, deployments.go, logs.go (validSources), server.go (routes)}
  internal/config/config.go                                       # RAILPACK_* settings
  cmd/worker/{main.go, startup.go, Dockerfile}                    # CheckRailpack, DetectWorkflow registration, Railpack in the image
  cmd/migrate/{main.go, convert.go}                               # convert-services
  docker-compose.prod.yml, .env.production.example                # worker: RAILPACK_* vars (mise baked in the image, no mount; CTO-1)
  scripts/install-railpack.sh
cp-ui/src/
  components/NewServiceMenu.tsx, DetectCard.tsx, ServiceSettingsTab.tsx, VariablesTab.tsx
  components/{CreateServiceModal.tsx, ServiceDetailsPanel.tsx, LogViewer.tsx, ServiceNode.tsx, DeleteServiceDialog.tsx, DeploymentStageTracker.tsx} (changed)
  lib/api.ts (new typed calls on top of apiFetch), lib/errors.ts (new error codes)
cp-ui/scripts/check-api-logic.ts                                  # `npm run check:logic` (CI): cover new pure helpers
```

---

# Part 1: Railway-style builds

### Task 1: Migration and store for service settings

**Files:**
- Create: `control-plane-go/migrations/00005_railway.sql`
- Modify: `internal/store/models.go`, `internal/store/services.go`, `internal/store/deployments.go`, `internal/api/services.go` (`deleteService`'s managed-type check), `internal/workflows/activities.go` (`MarkBuilt` caller)
- Test: `internal/store/services_test.go` (new file; services tests live in `owner_test.go`/`teardown_test.go` today), `internal/store/deployments_test.go`, `internal/db/migrate_integration_test.go` (next to `TestMigration00004RefreshFamily`; expected goose rows come from the embedded migrations, so nothing else to edit there)

**Interfaces:**
- Produces: `store.TypeApp = "app"`, `store.TypeImage = "image"`, `store.TypePostgres = "postgres"`, `store.TypeMySQL = "mysql"`; `store.IsLegacyBuildType(t) bool` (nodejs/nextjs/react/docker); `store.ServiceSettings{RootDirectory, Builder, DockerfilePath, BuildCommand, StartCommand, PreDeployCommand, HealthcheckPath *string; HealthcheckTimeout, RestartMaxRetries, TargetPort *int; RestartPolicy string; Image *string}`; `Service.Settings ServiceSettings` (JSON `settings`); `(*Store).UpdateServiceSettings(ctx, id string, s ServiceSettings) error`; `Job.Settings ServiceSettings`, `Job.Image` for image services as `Job.SourceImage *string`, and `Job.Providers []string` (from the deployment's `buildInfo`, read by Task 8 for `NODE_ENV`); `Deployment.Builder *string`, `Deployment.BuildInfo json.RawMessage`, `Deployment.Warnings []string` (JSON `[]` when empty, never `null`); `(*Store).MarkBuilt(ctx, id, image string, builder string, info json.RawMessage) error` (signature change); `(*Store).AddDeploymentWarning(ctx, id, msg string) error`.
- CTO-3 ruling (async detect): `00005` also creates `"DetectRun"("id" TEXT PK, "serviceId" FK → Service ON DELETE CASCADE, "status" TEXT NOT NULL DEFAULT 'queued' CHECK IN ('queued','running','done','failed'), "result" JSONB, "createdAt", "updatedAt")` with an index on `("serviceId","createdAt")`; Down drops it. Store: `CreateDetectRun(ctx, tx, serviceID) (id, error)` (deletes the service's older finished runs in the same tx), `PendingDetectRun(ctx, serviceID, maxAge)`, `GetDetectRunForOwner(ctx, userID, serviceID, runID)`, `StartDetectRun`, `FinishDetectRun(ctx, id, status, result json.RawMessage)`, and event `store.EventDetectRequested = "detect.requested"` in `store/events.go`. Tests: round trip, cascade on service delete, owner check.
  Fix round 1 (STAFF-6): the store call is `CreateDetectRun(ctx, serviceID) (id string, created bool, err error)`, a get-or-create. It deletes the service's finished runs and its unfinished runs older than `store.DetectRunStale` (5 min), and returns the one unfinished run when there is one (`created=false`). A partial unique index `"DetectRun_serviceId_unfinished_key"` on `("serviceId") WHERE "status" IN ('queued','running')` (in `00005`) keeps at most one unfinished run per service, so concurrent calls share it. Fix round 1 also: `POST /services` answers 400 `service_type_not_available` for `image`, `postgres` and `mysql` (STAFF-2 / PROD-1; `app` is accepted); the `00005` Down refuses while services of the new types exist (STAFF-3); `GetJob` keeps only string elements of `buildInfo.providers` (STAFF-5).
- `serviceCols`/`scanService` and `deploymentCols`/`scanDeployment` gain the new columns, so every list, owner and canvas query returns them (`publicService` still redacts the repo URL). `GetJob`'s join reads the settings, `image` and the deployment's `buildInfo` providers.
- `internal/api/services.go` `deleteService` hard-codes `TypeMongoDB || TypeRedis` for `purge_choice_required`: switch it to `store.IsManaged`, so Postgres and MySQL need the explicit data choice too (test in `services_test.go` of the api package).

Migration (`-- +goose NO TRANSACTION`, because `ALTER TYPE ... ADD VALUE` can't share a transaction with statements that use the new values):
```sql
-- +goose NO TRANSACTION
-- +goose Up
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'app';
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'image';
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'postgres';
ALTER TYPE "ServiceType" ADD VALUE IF NOT EXISTS 'mysql';
ALTER TABLE "Service"
  ADD COLUMN "rootDirectory" TEXT,
  ADD COLUMN "builder" TEXT NOT NULL DEFAULT 'auto' CHECK ("builder" IN ('auto','dockerfile','railpack')),
  ADD COLUMN "dockerfilePath" TEXT,
  ADD COLUMN "buildCommand" TEXT,
  ADD COLUMN "startCommand" TEXT,
  ADD COLUMN "preDeployCommand" TEXT,
  ADD COLUMN "healthcheckPath" TEXT,
  ADD COLUMN "healthcheckTimeout" INTEGER CHECK ("healthcheckTimeout" BETWEEN 1 AND 600),
  ADD COLUMN "restartPolicy" TEXT NOT NULL DEFAULT 'on_failure' CHECK ("restartPolicy" IN ('on_failure','always','never')),
  ADD COLUMN "restartMaxRetries" INTEGER NOT NULL DEFAULT 10 CHECK ("restartMaxRetries" BETWEEN 0 AND 100),
  ADD COLUMN "targetPort" INTEGER CHECK ("targetPort" BETWEEN 1 AND 65535),
  ADD COLUMN "image" TEXT;
ALTER TABLE "Deployment"
  ADD COLUMN "builder" TEXT,
  ADD COLUMN "buildInfo" JSONB,
  ADD COLUMN "warnings" JSONB NOT NULL DEFAULT '[]';
-- +goose Down
ALTER TABLE "Deployment" DROP COLUMN "warnings", DROP COLUMN "buildInfo", DROP COLUMN "builder";
ALTER TABLE "Service" DROP COLUMN "image", DROP COLUMN "targetPort", DROP COLUMN "restartMaxRetries",
  DROP COLUMN "restartPolicy", DROP COLUMN "healthcheckTimeout", DROP COLUMN "healthcheckPath",
  DROP COLUMN "preDeployCommand", DROP COLUMN "startCommand", DROP COLUMN "buildCommand",
  DROP COLUMN "dockerfilePath", DROP COLUMN "builder", DROP COLUMN "rootDirectory";
-- enum values cannot be dropped; they stay unused after Down.
```
Today's `restart unless-stopped` corresponds to `always`. The `on_failure` default is Railway's. Note it as a behaviour change for Product, since existing services keep `unless-stopped` until Task 10 reads the column.

- [ ] **Step 1: Failing tests.** `TestServiceSettingsRoundTrip`: create an `app` service, `UpdateServiceSettings` with every field set, and `GetService` returns them; JSON has `settings.rootDirectory` etc. and `null` for unset. `TestServiceSettingsCheckConstraints`: `targetPort` 0 / 70000, `healthcheckTimeout` 601, `builder` "nixpacks" → error. `TestMarkBuiltStoresBuildInfo`: `buildInfo` round-trips as JSON, `builder` set. `TestAddDeploymentWarning`: two warnings → `["a","b"]`. `TestEnumValuesAfterMigrate`: `INSERT ... 'app'`, `'image'`, `'postgres'`, `'mysql'` succeed. `TestMigration00005Railway` (in `internal/db/migrate_integration_test.go`): goose down one + up one leaves the schema identical (compare `information_schema.columns`), and existing `Service` rows get `builder='auto'`, `restartPolicy='on_failure'`, `restartMaxRetries=10`, `Deployment.warnings='[]'`. `deleteService` of a `postgres` service without `purgeData` → 400 `purge_choice_required`.
- [ ] **Step 2:** Run `go test -race ./internal/store/ ./internal/db/` in the background with a log. Expected: FAIL (unknown columns).
- [ ] **Step 3:** Write the migration, the struct fields, `serviceCols`/`scanService`, `deploymentCols`/`scanDeployment`, `GetJob` (join the settings, `image` and providers), `UpdateServiceSettings`, the new `MarkBuilt`, and `AddDeploymentWarning` (`jsonb` append, `"warnings" || to_jsonb($2::text)`). Update `IsManaged` to include postgres/mysql, `NeedsRepo` to include `app` (plus legacy types), and `ValidServiceType`. Note: with postgres/mysql in `IsManaged` a deploy skips the build, but `workflows.Managed` has no entry for them until Part 2 Task 4, so `RunContainer` fails such a deploy with the existing non-retryable `image_not_built_yet`. Add a deploy_test case pinning that (no container started) until Part 2 Task 4 replaces it.
- [ ] **Step 4:** Tests pass. Fix every `MarkBuilt` caller (`Activities.MarkBuilt` in `activities.go`, store tests): pass `""` and `nil` until Task 5.
- [ ] **Step 5:** Commit `feat(go): service settings, new service types and build info columns (00005)`.
- [ ] **Review gate.**

### Task 2: `internal/svcconfig`: settings validation, repo config files, merge

**Files:**
- Create: `internal/svcconfig/settings.go`, `repoconfig.go`, `merge.go` + tests
- Modify: `go.mod` (`github.com/BurntSushi/toml`; not a dependency yet). Run `govulncheck` with the brief's `perl alarm` wrapper after adding it.

**Interfaces:**
- Consumes: `store.ServiceSettings`.
- Produces: `svcconfig.Validate(s store.ServiceSettings) error` (errors wrap `svcconfig.ErrInvalid` and name the field); `svcconfig.RepoConfig` (same fields as pointers, plus `Source string`, the file name); `svcconfig.LoadRepoConfig(root *os.Root) (RepoConfig, error)`; `svcconfig.Effective{Settings store.ServiceSettings; Origin map[string]string}` (field name → `"dashboard"` | `"infrapilot.json"` | `"railway.json"` | `"railway.toml"` | `"default"`); `svcconfig.Merge(dash store.ServiceSettings, repo RepoConfig) Effective`.
- Added in the Task 2 fix round: `svcconfig.Normalize(s *store.ServiceSettings)` (`""` → nil for every optional string, blank commands → nil, `rootDirectory`/`dockerfilePath` `path.Clean`ed, root `"."` → nil, a path with a `..` element left as is for `Validate` to refuse); `svcconfig.FieldRootDirectory` (`"rootDirectory"`, the `FieldError.Field` of a bad root directory). `LoadRepoConfig` now normalizes and validates the file's values itself: a bad repo value is a file error naming the file and the Railway key (`railway.json: deploy.healthcheckTimeout must be between 1 and 600`, wraps `ErrInvalid`, never a `*FieldError`), so a `*FieldError` from `Validate` on merged settings always means a dashboard value. A `railway.toml` with more than 512 `.`, more than 512 `{` + `[`, or more than 512 `=` is refused before decoding (`config file too complex`; SEC-1: the TOML decoder is quadratic in nesting depth; SEC-4: its cost is depth × number of keys). Enum values from a file read `-` as `_` (`on-failure`).

Rules:
- `rootDirectory`: relative, `filepath.Clean`, no `..` element, no NUL, ≤ 255 bytes, `""` and `"."` mean the repo root. It's checked again against the real tree with `os.Root` in Task 4.
- Commands: ≤ 4096 bytes, no NUL, no newline in `startCommand`.
- `healthcheckPath`: starts with `/`, ≤ 512 bytes, printable ASCII.
- `dockerfilePath`: same rule as `rootDirectory`, relative to the root directory.
- Ports and timeouts are in the DB CHECK ranges. `restartPolicy` is one of the three values.
- File lookup order: `infrapilot.json`, then `railway.json`, then `railway.toml`. The first one present wins, and only one is read. Size cap 64 KiB (`ErrInvalid`: "config file too large"). Opened with `root.Open` (no symlink escape); a symlinked config file is rejected (`root.Lstat` first: `os.Root` still follows a symlink whose target stays inside the repo). Read through an `io.LimitReader` of 64 KiB + 1, never `root.ReadFile` on an unbounded file.
- Railpack itself also reads `railpack.json` (or `--config-file`, or the app variable `RAILPACK_CONFIG_FILE`) from the build context. This plan does not parse it, so its settings have no `Origin` entry. CTO-7 ruling: honour it (Railway parity) and surface it; Task 4 reports it in `DetectResult` and refuses a symlinked one, and Task 6 never passes `RAILPACK_CONFIG_FILE` to `prepare`.
- Railway mapping: `build.builder` (`DOCKERFILE`→dockerfile, `RAILPACK`→railpack, `NIXPACKS`→railpack, with a warning "NIXPACKS is treated as RAILPACK"), `build.buildCommand`, `build.dockerfilePath`, `deploy.startCommand`, `deploy.preDeployCommand` (string, or an array joined with ` && `, as Railway allows), `deploy.healthcheckPath`, `deploy.healthcheckTimeout`, `deploy.restartPolicyType` (`ON_FAILURE`/`ALWAYS`/`NEVER`), `deploy.restartPolicyMaxRetries`. Unknown keys are ignored but collected into `RepoConfig.Ignored []string`, so the UI can say "ignored: deploy.numReplicas". `infrapilot.json` uses the same shape (`build`, `deploy`), plus `rootDirectory` is *not* allowed in the file (Railway sets it outside the repo too).
- Merge: a repo value overrides the dashboard (Railway behaviour). Every field records its origin.
- Merge origins for the NOT NULL settings (Task 1 review STAFF-4): `builder`, `restartPolicy` and `restartMaxRetries` always have a dashboard value. A value equal to the column default (`auto`, `on_failure`, `10`), or nil, is labelled `"default"`; any other dashboard value `"dashboard"`; a repo file value its file name. So an untouched service shows `"default"`, and a user who sets the default explicitly also sees `"default"` (same value, acceptable). Test both, plus a repo file that sets the default value (origin is the file).
- Commands are not secrets in this design (Task 1 review STAFF-7 / SEC-2): `buildCommand`, `startCommand` and `preDeployCommand` are plain text at rest, returned verbatim to the owner, and travel in Temporal history (`store.Job` is the `LoadJob` result and part of `RunInput`). `Validate` does not try to detect secrets. The Settings tab (Task 12) and the API docs (Task 11, `.claude/CLAUDE.md`) tell users to keep secrets in Variables and reference them as `$VAR` in commands. No task logs a command string or puts it in an error outside the owner's build/deploy log. Security re-checks this at Tasks 10 and 11 (option: strip the commands in `LoadJob` and re-read them in `PreDeploy`/`RunContainer`, as `BuildImage` does for the repo URL).

- [ ] **Step 1: Failing tests (table-driven).** Validate: each bad input above → `ErrInvalid` naming the field; good inputs pass. LoadRepoConfig on `t.TempDir()` trees: none → zero `RepoConfig`, `Source == ""`; `railway.json` with all fields → mapped; `railway.toml` same content → identical result; `infrapilot.json` and `railway.json` both present → infrapilot wins; a 65 KiB file → error; invalid JSON → `ErrInvalid` "railway.json: invalid JSON" (no file content echoed); `railway.json` as a symlink to `/etc/passwd` → error; `preDeployCommand` as an array → joined; `NIXPACKS` → railpack plus warning; unknown keys → `Ignored`. Merge: dashboard `startCommand=a` + repo `b` → `b`, origin `railway.json`; dashboard only → origin `dashboard`; neither → origin `default`.
- [ ] **Step 2:** Run → FAIL. **Step 3:** Implement. **Step 4:** Pass (`go test -race ./internal/svcconfig/`). **Step 5:** Commit `feat(go): service settings validation and railway.json/railway.toml/infrapilot.json config`.
- [ ] **Review gate.**

### Task 3: Railpack toolchain (pinned CLI + frontend)

**Files:**
- Create: `control-plane-go/scripts/install-railpack.sh`
- Modify: `internal/config/config.go` (+ `config_test.go`), `cmd/worker/main.go` and `cmd/worker/startup.go` (+ `startup_test.go`; the check sits next to `checkGitVersion`), `cmd/worker/Dockerfile`, `docker-compose.prod.yml` (worker service: `RAILPACK_MISE_BIN`, optional `RAILPACK_GITHUB_TOKEN`; `/tmp` stays a `noexec` tmpfs, CTO-1 ruling), `.env.production.example` (commented `RAILPACK_*` lines with the defaults), `docs/superpowers/runbook/prod-compose.md`, `.claude/CLAUDE.md` env-var list

**Interfaces:**
- Produces: `config.Config.RailpackBin` (`RAILPACK_BIN` [railpack]), `config.Config.RailpackVersion` (`RAILPACK_VERSION` [0.46.2], `^\d+\.\d+\.\d+$`), `config.Config.RailpackFrontend()` → `"ghcr.io/railwayapp/railpack-frontend:v" + RailpackVersion + "@" + railpackFrontendDigest` (2026-12-30 SEC-2 ruling, built in the Task 5 fix round; `RAILPACK_VERSION` must equal the built-in pin `defaultRailpackVersion`, any other value is a config error, because only that version has a pinned frontend digest); `config.Config.RailpackPrepareTimeout` (`RAILPACK_PREPARE_TIMEOUT_SECONDS` [120, max 600], parsed with the existing `num` helper like `HEALTH_TIMEOUT_SECONDS`); `build.CheckRailpack(ctx, r runtime.Runner, bin, version string) error`. The `Config.LogValue` output gains the three settings (no secrets among them).

- `install-railpack.sh <version> <dest-dir>` downloads the release asset for the host OS/arch from `https://github.com/railwayapp/railpack/releases/download/v<version>/`, verifies its sha256 against the release's `checksums.txt` (aborts on mismatch or a missing line), and installs to `<dest-dir>/railpack`. No `curl | sh`. It uses `set -euo pipefail` and works on macOS (no `timeout`, no `sha256sum`: use `curl --max-time` and `shasum -a 256`, falling back to `sha256sum` on Linux). Asset names at v0.46.2: `railpack-v<version>-<arch>-<triple>.tar.gz` with `<arch>` = `arm64` | `x86_64` (map `uname -m` `aarch64`/`arm64` → `arm64`, `x86_64`/`amd64` → `x86_64`) and `<triple>` = `apple-darwin` | `unknown-linux-musl`. Any other OS/arch aborts. The script is an operator tool, run by hand or in the Dockerfile; Go code never calls it.
- `cmd/worker/Dockerfile` (alpine 3.23 + tini, Plan 3) installs Railpack in its own build stage so the final image gains only the binary: `FROM alpine:3.23 AS railpack`, `apk add --no-cache bash curl`, `COPY scripts/install-railpack.sh`, `ARG RAILPACK_VERSION=0.46.2`, run the script into `/out`, then `COPY --from=railpack /out/railpack /usr/local/bin/railpack` in the final stage. The script picks the musl asset for the build platform (`TARGETARCH` amd64/arm64), and the image build fails if the checksum fails. The `ARG` default and `RAILPACK_VERSION`'s config default must be the same value; a test in `config_test.go` reads the Dockerfile and compares them.
- `railpack prepare` downloads mise (the version Railpack pins, `2026.12.12` at v0.46.2) on first use into `/tmp/railpack/mise` and executes it to resolve versions (in mise safe mode; no repo code runs). In the prod compose the worker's `/tmp` is a tmpfs, and Docker mounts tmpfs `noexec` by default (checked on this Mac: `rw,nosuid,nodev,noexec`), so prepare would fail there. Railpack also does not verify the mise download against a checksum. CTO-1 ruling: Railpack uses an existing `/tmp/railpack/mise/mise-<ver>` (`os.Stat` in `core/mise/install.go`, so a symlink counts) and only downloads when it is missing. So:
  - The Dockerfile's railpack stage also downloads `mise-v<ver>-linux-<x64|arm64>-musl.tar.gz` for `ARG MISE_VERSION=2026.12.12` (Railpack v0.46.2's `core/mise/version.txt`) and verifies it against `ARG MISE_SHA256_AMD64`/`MISE_SHA256_ARM64`, pinned in the Dockerfile (copied once from that mise release's `SHASUMS256.txt`, recorded in `review/plan4/task-3.md`; a mismatch fails the image build). The final image gets `/opt/railpack/mise-<ver>` (root-owned, 0755) and `ENV RAILPACK_MISE_BIN=/opt/railpack/mise-<ver>`.
  - Config `RAILPACK_MISE_BIN` [empty]. When set, worker startup (`cmd/worker/startup.go`, next to `CheckRailpack`) requires the file to exist with basename `mise-<build.RailpackMiseVersion>`, creates `/tmp/railpack/mise` (0700) and symlinks `mise-<ver>` to it (an existing correct link is fine; anything else at that path is an error). Exec happens on the image's root fs, so `/tmp` stays a `noexec` tmpfs and no volume is added; anything else mise tried to fetch and run there fails closed.
  - Go constant `build.RailpackMiseVersion = "2026.12.12"`; `config_test.go` checks it equals the Dockerfile `ARG MISE_VERSION`. Bumping Railpack means re-reading its `core/mise/version.txt` and updating both plus the hashes.
  - Optional `RAILPACK_GITHUB_TOKEN` (a token with no scopes; secret, never logged, not in `LogValue`): passed as `GITHUB_TOKEN` to `railpack prepare` only (mise's GitHub version lookups are rate limited without it). Never passed to buildx.
  - The dev Mac (host worker, no `RAILPACK_MISE_BIN`) keeps Railpack's own mise download.
- Worker egress: `prepare` (mise) needs HTTPS to GitHub and the language version indexes; the BuildKit container needs `ghcr.io` for the frontend image and the package registries of each language. The prod worker already has default egress; document the list in `runbook/prod-compose.md`, as input to the FS-6 host egress firewall (a deny of private ranges and metadata, not an allow-list, "before first VM deploy").
- `CheckRailpack` runs `railpack --version` and requires the first `x.y.z` in its output (a leading `v` allowed) to equal the pinned version exactly (Task 3: stricter than "contains", which would accept 0.46.20). The worker exits at startup with a clear message otherwise ("railpack 0.39.0 found, 0.46.2 required: run scripts/install-railpack.sh 0.46.2 ~/bin"). Consequence: every place that starts the real worker needs Railpack on its `PATH` or `RAILPACK_BIN`: `scripts/smoke-worker.sh` (runs the worker with `env -i PATH="$PATH"`, so a `~/bin` install on the host PATH works), `scripts/smoke-prod.sh` (uses the image), and the dev runbook. `scripts/e2e-temporal.sh` and CI only run `go test`, so they are unaffected.

- [ ] **Step 1: Failing tests.** Config defaults and bounds; `RAILPACK_VERSION=latest` → config error; `RailpackFrontend()` value; Dockerfile `ARG RAILPACK_VERSION` equals the config default and `ARG MISE_VERSION` equals `build.RailpackMiseVersion`. Mise link (on `t.TempDir()` paths): creates the link, accepts an existing correct link, refuses a wrong basename or a regular file at the link path; `RAILPACK_GITHUB_TOKEN` absent from `LogValue`. `CheckRailpack` with `FakeRunner`: matching output → nil; other version → error naming both; binary missing → error naming `RAILPACK_BIN`.
- [ ] **Step 2-4:** FAIL → implement → pass. Run the script locally (`scripts/install-railpack.sh 0.46.2 "$HOME/bin"`), then `railpack --version`. Build the worker image (`docker build -f cmd/worker/Dockerfile .` with a throwaway tag, in the background with a log; never `compose up` on the dev stack) and run `docker run --rm --entrypoint railpack <tag> --version` and `docker run --rm --entrypoint /opt/railpack/mise-2026.12.12 <tag> --version`.
- [ ] **Step 5:** Commit `feat(go): pinned railpack CLI and frontend`.
- Task 5 review carry-forwards (2026-12-30): the frontend is referenced as tag@digest (`railpackFrontendDigest` next to `defaultRailpackVersion`), and config refuses a `RAILPACK_VERSION` other than the pin ("bump defaultRailpackVersion and railpackFrontendDigest together"; SEC-2). A Railpack bump therefore changes the CLI pin, the frontend digest (re-check with `docker buildx imagetools inspect`), the Dockerfile `ARG RAILPACK_VERSION` and the mise pins in one commit.
- [ ] **Review gate** (Security: the script's checksum handling, the Dockerfile stage, the mise hash pins and the startup link).

### Task 4: `build.Detect`: builder choice and Railpack prepare

**Files:**
- Create: `internal/worker/build/detect.go`, `railpack.go`, `hints.go` + tests; `testdata/repos/*` fixtures; `testdata/railpack-info-*.json` and `testdata/railpack-plan-*.json` golden files
- Test: `detect_test.go` (unit, FakeRunner), `detect_integration_test.go` (`//go:build integration`, real CLI, skipped when `railpack` is not on PATH)

**Interfaces:**
- Consumes: `svcconfig.LoadRepoConfig`, `svcconfig.Merge`, `svcconfig.Validate`, `store.ServiceSettings`.
- Produces:
```go
type DetectInput struct {
    RepoDir   string               // clone root
    WorkDir   string               // where plan.json / info.json go (outside RepoDir)
    Dashboard store.ServiceSettings
    BuildEnv  map[string]string    // decrypted service vars; passed to prepare via env only
}
type DetectResult struct {
    Builder     string            `json:"builder"`     // "dockerfile" | "railpack"
    ContextDir  string            `json:"-"`           // absolute build context (root dir applied)
    Dockerfile  string            `json:"dockerfile,omitempty"` // relative to ContextDir
    PlanPath    string            `json:"-"`
    Providers   []string          `json:"providers"`   // e.g. ["node"]
    Versions    map[string]string `json:"versions"`    // e.g. {"node":"22.11.0"}
    InstallCmd  string            `json:"installCommand,omitempty"`
    BuildCmd    string            `json:"buildCommand,omitempty"`
    StartCmd    string            `json:"startCommand,omitempty"`
    Hints       []string          `json:"hints"`
    Effective   svcconfig.Effective `json:"settings"`
    ConfigFile  string            `json:"configFile,omitempty"`
    RailpackConfig string         `json:"railpackConfig,omitempty"` // "railpack.json" when present (CTO-7)
    Ignored     []string          `json:"ignored"`     // RepoConfig.Ignored; [] not null (Task 2 review STAFF-4)
    Warnings    []string          `json:"warnings"`    // RepoConfig.Warnings; [] not null (Task 2 review STAFF-4)
}
func (b Builder) Detect(ctx context.Context, in DetectInput) (DetectResult, error)
```
- Task 3 review carry-forwards (STAFF-7, SEC-1, SEC-5):
  - `build.Builder` gains `RailpackBin string` and `PrepareTimeout time.Duration` **in this task** (Detect needs them; `cmd/worker/main.go` passes `cfg.RailpackBin` and `cfg.RailpackPrepareTimeout`). Task 5 adds only `RailpackFrontend`.
  - `RAILPACK_GITHUB_TOKEN` stays unused in this task: passing `GITHUB_TOKEN` to `prepare` needs `RunEnv`, which Task 6 adds. Never `os.Setenv` it. Until Task 6, prepare runs without it (mise's GitHub lookups are rate limited, nothing else changes).
  - Never pass `--verbose` (or any debug/log-level flag) to `railpack prepare`: Railpack v0.46.2 `core/mise/mise.go` logs the mise env, `GITHUB_TOKEN` included, at debug level. An argv test pins it. Railpack also turns debug logging on from the `RAILPACK_VERBOSE` env var (`cmd/cli/main.go`; Task 3 round 2 SEC-R2-1), so `prepare`'s env never holds `RAILPACK_VERBOSE` either (the same test asserts it; Task 6 denies it as a user var). A fake `prepare` that echoes the token sentinel on stdout and stderr proves it reaches no log line, error, `DetectRun` row, hint or Temporal payload. Every `prepare` output that reaches a hint, the detect card or the build log is scrubbed of the token value as well (Task 6 sets it; the scrub list is built here so Task 6 only adds the value).
  - `noexec` on `/tmp` blocks binaries only, not mise's in-process vfox/Lua plugins or a `sh <script>`; the guard there is Railpack's `MISE_SAFE`/paranoid settings. Add a fixture `mise-plugin` whose `mise.toml` declares a plugin-backed tool (`vfox:` or `asdf:` backend); the integration test checks prepare does not fetch or run it (fails or ignores it, no plugin dir appears under `/tmp/railpack/mise`).
- Errors: `ErrInvalidRoot` (wraps `gitsrc.ErrInvalid`, so `BuildImage` would map it to non-retryable `invalid_build_source`; Review Focus 2 names it `invalid_root_directory`, so `BuildImage` checks `ErrInvalidRoot` *before* its existing `gitsrc.ErrInvalid` branch and uses that message, still with no cause) and `ErrDetectFailed{Hints []string}` (non-retryable `detect_failed`, with hints as the message). Task 5 adds both mappings to `BuildImage` next to `BuildTimeout` and `RepoTooLarge`.

Logic:
0. (Task 2 review STAFF-1/STAFF-3) `svcconfig.Normalize(&in.Dashboard)`, then `svcconfig.Validate(in.Dashboard)`, *before* anything opens the root directory. `errors.As(err, &fe) && fe.Field == svcconfig.FieldRootDirectory` → `ErrInvalidRoot` (`invalid_root_directory`); any other `*FieldError` → `ErrDetectFailed{"<field>: <reason> (set in Settings)"}`. `os.Root` accepts `a/../b` or a 300-byte name that exists in the repo, which `Validate` refuses, so validating after `OpenRoot` would give those the wrong code. Normalizing here also covers Node-era rows and direct store writes.
1. `os.OpenRoot(RepoDir)`. Resolve `rootDirectory` (already normalized: nil means the repo root) with `root.OpenRoot(dir)`. A failure (missing, outside, symlink escape) → `ErrInvalidRoot`.
   Symlink guard (CTO-7 ruling): Railpack reads repo files with a plain `os.ReadFile` on the worker host, so it follows symlinks out of the repo (the worker's files, another tenant's clone under `BUILD_WORKDIR`) and can echo what it read into the plan, the detect card or the build log. Before `prepare` (and for both builders), refuse with non-retryable `invalid_build_source: symlink points outside the repository` (wraps `gitsrc.ErrInvalid`, no path in the message) when any symlink in the repo has an absolute target or a target that, joined to the link's directory and cleaned, leaves the repo root. Checked lexically per link **and** by resolving the link through `os.Root` (Task 4 review SEC-1: two in-repo links can combine to escape, so the lexical check alone is not enough) inside the existing `checkRepoSize` `os.Root` walk, which already sees every entry without following links.
   `railpack.json` (CTO-7 ruling): `Lstat` it in the context dir through `os.Root`. A regular file → `RailpackConfig = "railpack.json"` and the hint "railpack.json found: Railpack applies it on top of these settings." A symlink → `ErrDetectFailed{"railpack.json must be a regular file"}`.
2. `LoadRepoConfig` from the *root directory* (as Railway does), then `Merge` (of the normalized dashboard) and `Validate` on the `Merge` result (`eff.Settings`) before anything uses `Effective` (Task 2 Security note; a test pins it). Error mapping (Task 2 review STAFF-2): a `LoadRepoConfig` error that wraps `svcconfig.ErrInvalid` is a repo-file error whose text names only the file and the key (`railway.json: deploy.healthcheckTimeout must be between 1 and 600`): `ErrDetectFailed{<that text>}`. A `LoadRepoConfig` error that does not wrap `ErrInvalid` is an OS error (retryable); any user-facing text for it names the file only, never the cause. `RepoConfig.Ignored` and `Warnings` go into `DetectResult.Ignored`/`Warnings`, always `[]` (never null), and fall under the step 7 caps (at most 20 each, each ≤ 300 chars).
3. Builder: `Effective.Builder == "dockerfile"` → requires the Dockerfile (`dockerfilePath` or `Dockerfile`) to exist as a regular file (`Lstat`), else `ErrDetectFailed{"builder is dockerfile but <path> was not found"}`. `"railpack"` → Railpack. `"auto"` → Dockerfile if one is present, else Railpack.
4. Railpack: run `railpack prepare <ContextDir> --plan-out <WorkDir>/railpack-plan.json --info-out <WorkDir>/railpack-info.json` with `RAILPACK_BUILD_CMD` / `RAILPACK_START_CMD` from `Effective` passed as `--env K=V` (commands aren't secret; v0.46.2 also has `--build-cmd`/`--start-cmd` flags with the same effect, either is fine). User build vars: Railpack's `prepare` does not read its process environment by itself. A bare `--env NAME` (no `=`) makes it inherit `NAME`'s value from the process environment (`core/app/environment.go` `FromEnvs`, unchanged since v0.40.1), so the argv carries only names and the values go through `RunEnv` as process env (Task 6 adds `RunEnv`; until then, pass none). CTO-2 ruling: names that `railpack` itself would read from its process environment are not passed (Task 6 `prepareDenied`, skipped with a warning naming the key); with `RAILPACK_GITHUB_TOKEN` set, the worker adds `GITHUB_TOKEN` to `prepare`'s env (Task 3). Timeout `RailpackPrepareTimeout`, under the `BuildImage` budget (see Global Constraints).
   Exit codes (documented in "Running Railpack in Production", v0.46.2): `1` = the app cannot be planned (no provider, no start command, invalid config): non-retryable `ErrDetectFailed`. `75` = transient (for example a network error downloading mise): a plain retryable error. The info file is written even when `success` is false, so read it after a non-zero exit before deciding; a missing info file after exit 1 is `ErrDetectFailed` with the scrubbed stderr tail as the hint.
5. Parse `railpack-info.json` (cap 4 MiB): `success`, `detectedProviders`, `resolvedPackages` (name → resolved version), `metadata`, `logs` (level + msg), `railpackVersion`. The info file omits the plan (`prepare` nils it), so the start command comes from `railpack-plan.json` `deploy.startCommand` (same 4 MiB cap). Unknown fields are ignored (v0.44.0 added static-site output to `metadata`). `success == false` or an empty start command → `ErrDetectFailed` with hints.
6. `hints.go`: maps Railpack log messages and conditions to one-liners. Golden-test each rule:
   - no start command → "No start command found. Add a `start` script to package.json, a Procfile, or set Start Command in Settings."
   - no lockfile for node → "No lockfile found; installs are slower and not reproducible. Commit package-lock.json, pnpm-lock.yaml or yarn.lock."
   - unsupported or unknown version → "Requested <pkg> <ver> is not available; set a supported version."
   - nothing detected → "Could not detect a language. Add a Dockerfile, or see the supported languages: https://railpack.com."
   Unknown messages pass through unchanged (truncated to 300 chars).
7. Scrubbing (Task 1 review SEC-4): everything that reaches `DetectResult` (hints, commands, versions, `ConfigFile`) and so the detect card, `buildInfo` and the build log is scrubbed and bounded: no env values (the sentinel test), no generated passwords, no repo URL userinfo, no absolute worker paths (`RepoDir`, `WorkDir`, `BUILD_WORKDIR`); each hint ≤ 300 chars, at most 20 hints, each command ≤ 4096 bytes. A test feeds a Railpack log line holding the work dir and a sentinel value and checks neither appears.

- [ ] **Step 1: Capture golden files.** Run the real v0.46.2 CLI over each fixture (`railpack prepare testdata/repos/<x> --plan-out testdata/railpack-plan-<x>.json --info-out testdata/railpack-info-<x>.json`) and commit both files. Fixtures: `express` (package.json with a start script + lockfile), `nextjs`, `vite-spa`, `fastapi` (requirements.txt listing `fastapi[standard]` or `uvicorn` as a production dependency, + main.py: since v0.46.0 FastAPI start-command detection ignores comments and dev-only deps), `gohttp` (go.mod + main.go; as built, Railpack 0.46.2 resolves a bare `go 1.23` line to 1.23.12, recorded in the golden file; Task 4 Verifier OBS-1), `dockerfile` (Dockerfile only), `monorepo` (`apps/api/package.json`, `apps/web/...`), `ignores-port` (listens on 3000 regardless of PORT), `no-start` (package.json without a start script), `empty` (README only). No fixture ships `node_modules`/`.venv` (v0.43.0 excludes them by default anyway).
- [ ] **Step 2: Failing unit tests (FakeRunner returns the golden files).** `prepare` writes files, not stdout, so the `FakeRunner.Handle` for `railpack prepare` copies the golden plan/info files to the `--plan-out`/`--info-out` paths it finds in `c.Args`, and returns the exit behaviour under test (nil, an exit-1 error, an exit-75 error). Builder choice table: auto+Dockerfile → dockerfile; auto+none → railpack; dockerfile+missing → `ErrDetectFailed`; railpack+Dockerfile present → railpack; repo `railway.json` `builder: DOCKERFILE` overrides dashboard `railpack`. Root dir: `apps/api` → `ContextDir` ends in `apps/api`; `../x`, `/etc`, and a symlink `apps/evil -> /` → `ErrInvalidRoot`. Symlink guard: `.nvmrc -> /etc/hostname`, `a -> ../../x`, and a chain `a -> b`, `b -> ../..` → `invalid_build_source`, and `prepare` is never called; an in-repo link `docs -> ./README.md` is fine. `railpack.json` present → `railpackConfig` and the hint; symlinked → `ErrDetectFailed`. Parse: express → providers `["node"]`, a node version, a start cmd; `no-start` → `ErrDetectFailed` with the start hint; `empty` → the could-not-detect hint. Args: prepare is called with `--env RAILPACK_START_CMD=...` only when set, and no user var values appear in args (sentinel check). Info or plan file > 4 MiB → error. Exit 1 with `success:false` info → `ErrDetectFailed` with the info's hints; exit 75 → retryable, not `ErrDetectFailed`. Task 2 review carry-forwards: dashboard `rootDirectory` `a/../b` (exists in the fixture) and a 300-byte one → `ErrInvalidRoot`, and `OpenRoot`/`prepare` are never reached; dashboard `rootDirectory` `"./apps/api/"` → `ContextDir` ends in `apps/api`; dashboard `startCommand: ""` → no `--env RAILPACK_START_CMD` in the args; a repo `railway.json` with `healthcheckTimeout: 900` → `ErrDetectFailed` whose hint is `railway.json: deploy.healthcheckTimeout must be between 1 and 600`; a fixture with an ignored key → `ignored: ["deploy.numReplicas"]`, and one without → `"ignored": []` and `"warnings": []` in the JSON.
- [ ] **Step 3: Integration test** (`go test -tags integration -race ./internal/worker/build/ -run TestDetectReal`, background + log): every fixture gives the expected builder and provider with the real CLI.
- [ ] **Step 4:** Implement. **Step 5:** Unit and integration pass. **Step 6:** Commit `feat(go): build.Detect picks Dockerfile or Railpack and explains failures`.
- Task 4 as built (review 2026-12-30, `review/plan4/task-4*.md`): `DetectResult.Effective` is tagged `json:"effective"` (`effective.settings`, `effective.origin`; STAFF-1). `DetectInput.RepoURL` and `Builder.WorkRoot` exist for scrubbing only; prepare's argv adds `--hide-pretty-plan`; `railpack.json` is checked on the Railpack path only; unknown *warn/error* Railpack messages pass through, info/suggestion entries are dropped; `checkRepoTree` (renamed from `checkRepoSize`) runs inside `Detect` too. Symlink guard amended (SEC-1/VER-1 high: two in-repo links combined, e.g. `s -> .` + `.nvmrc -> s/s/../../victim/.nvmrc`, passed the lexical check and Railpack read another tenant's file): each link is checked lexically **and** resolved through `os.Root` (`root.Stat`; any error other than not-exist → `ErrSymlinkEscape`). The scrubber lives in `build/scrub.go` (STAFF-5) and also masks Go-quoted and JSON-escaped forms (SEC-3). `RAILPACK_VERBOSE` in the worker env is refused at worker startup and, per Detect, as a non-retryable neutral error (STAFF-2). `effective` holds the owner's own commands unscrubbed (Task 2 STAFF-7: commands are not secrets; STAFF-11).
- [ ] **Review gate** (Security, mandatory: os.Root use, the symlink guard, args, size caps).

### Task 5: Build with Railpack in the isolated builder; store build info

**Files:**
- Modify: `internal/worker/build/builder.go` (+ `builder_test.go`), `internal/workflows/activities.go` (`BuildImage`, `MarkBuilt`, `ImageBuilder` interface) (+ `activities_test.go`), `internal/workflows/deploy.go` (+ `deploy_test.go`, `replay_test.go`, `testdata/`), `cmd/worker/main.go` (pass `RailpackBin`, `RailpackFrontend()`, `RailpackPrepareTimeout` into `build.Builder`)

**Interfaces:**
- Consumes: `Detect`, `store.MarkBuilt(ctx, id, image, builder, info)`.
- Produces: `build.Builder` gains `RailpackFrontend string` and `CacheKeySecret []byte` (`RailpackBin` and `PrepareTimeout` came in Task 4, Task 3 review STAFF-7); `secrets.DeriveKey(master []byte, label string) ([]byte, error)` (HKDF-SHA256, stdlib `crypto/hkdf`, empty salt, 32 bytes; `cmd/worker/startup.go` `newImageBuilder` (called from `run` in `main.go`) derives `CacheKeySecret` once at startup with label `build-cache-key` and exits on error); `build.CacheKey(secret []byte, serviceID string) string` (first 32 lowercase hex characters of `HMAC-SHA256(secret, serviceID)`) (2026-12-30 SEC-1 ruling); `build.Spec` gains `Settings store.ServiceSettings`, `ServiceID string`, `BuildEnv map[string]string`; `func (b Builder) BuildAndPush(ctx context.Context, s Spec) (BuildResult, error)`; `type BuildResult struct { Detect DetectResult }`; `ImageBuilder.BuildAndPush` returns `(build.BuildResult, error)`; `BuildImage` returns `BuildOutput{Image string; Builder string; Info json.RawMessage; Providers []string; Settings store.ServiceSettings}` (`Providers` and `Settings`: see below), and the workflow passes it to `MarkBuilt` through `MarkBuiltInput{DeploymentID, Image, Builder, Info}` (the info holds only the public `DetectResult` JSON: no env, no paths).

Build commands (always `--builder <b.Name> --load -t <image>`, run under `BUILD_TIMEOUT` exactly as today, then the existing `docker push` under `pushTimeout`; the clone, `checkoutRef` and `checkRepoSize` steps stay in front):
- dockerfile: `docker buildx build --builder cp-builder --provenance=false --sbom=false -f <ContextDir>/<Dockerfile> --load -t <image> <ContextDir>` (no cache-key: the Dockerfile frontend ignores it)
- railpack: `docker buildx build --builder cp-builder --provenance=false --sbom=false --build-arg BUILDKIT_SYNTAX=<RailpackFrontend tag@digest> -f <PlanPath> --build-arg cache-key=<CacheKey(HKDF(ENV_ENCRYPTION_KEY,"build-cache-key"), serviceId)> --load -t <image> <ContextDir>`

Cache isolation (2026-12-30 SEC-1 ruling, `review/decisions.md` "Plan 4 Task 5 build cache isolation (CTO)"): the service ID is public (the tenant hostname), so a plain `cache-key=<serviceId>` let any build on the shared `cp-builder` mount another service's Railpack caches by ID. The cache-key is the HMAC prefix from `build.CacheKey`, which no tenant can compute or enumerate. The Railpack path fails closed with non-retryable `worker_misconfigured` (no detail), after clone and Detect and before `EnsureBuilder`/buildx (as built, Task 5 round 2 R2-1; unreachable in practice: the worker exits at startup without a key and `BuildImage` always sets the service ID), when `len(CacheKeySecret) != 32` or `ServiceID` is empty. `--provenance=false --sbom=false` on every build argv (Dockerfile, Railpack and legacy; R2-2) keeps attestations carrying build args (the cache-key, Task 6's `secrets-hash`) out of the registry. The key and every derived value are never logged. Dockerfile-to-Dockerfile cache sharing stays open until the backlog "builder isolation" item (before first VM deploy).

The Railpack frontend image is pulled by BuildKit inside `cp-builder` (needs `ghcr.io` egress, see Task 3). `ErrInvalidRoot` → non-retryable `invalid_root_directory` and `ErrDetectFailed` → non-retryable `detect_failed` join the existing `BuildImage` mappings (`invalid_build_source`, `BuildTimeout`, `RepoTooLarge`), all without a cause.

Legacy types (`nodejs`/`nextjs`/`react`) keep today's `GenerateDockerfile` path unchanged until Task 13 converts them. `docker` behaves like `app` with `builder=dockerfile`.

Task 2 review Security notes:
- The Dockerfile path reaches buildx only joined to the context dir (`-f <ContextDir>/<Dockerfile>`, an absolute path), never bare, so a value can never read as an option. (`Validate` also refuses a path element starting with `-`.)
- `GenerateDockerfile` (legacy) never takes a user command: `buildCommand`, `startCommand` and `preDeployCommand` may hold newlines or terminal escapes and are never pasted into a generated Dockerfile (a newline would add instructions). Commands reach Railpack only as one `--env RAILPACK_*_CMD=<v>` argv element.
- The worker never writes a command string into a log line (terminal escapes, fake log lines); the build log carries the build's own output only.

Workflow change: `BuildImage`'s result changes from `string` to `BuildOutput`, and `MarkBuilt` now takes the builder and info. An old history's `string` result cannot decode into the struct, so use `workflow.GetVersion(ctx, "build-info", workflow.DefaultVersion, 1)` in `deploy()` (the build block) and add a replay history recorded with the new code next to `testdata/deploy_history.json`. The existing replay test must still pass, and CI's `workflowcheck` step must stay clean.

Providers reach `RunContainer` through the build output (Task 1 review STAFF-1): `DeployWorkflow` loads the job once, before the build, so `Job.Providers` read by `GetJob` is `[]` for every build-then-deploy run. `BuildOutput` therefore also carries `Providers []string` (the `DetectResult` providers; `[]` for the dockerfile builder), and inside the same `GetVersion("build-info", …)` new branch the workflow sets `job.Providers = out.Providers` next to `job.Image` (deterministic: it comes from an activity result). The old branch keeps the loaded value. `GetJob`'s join stays for a workflow that starts on an already-built deployment. Task 8's `NODE_ENV` rule depends on this.

Effective settings travel with the build output too (Task 2 review STAFF-R2-1, orchestrator ruling, decisions 2026-12-29). Repo-file values (`deploy.preDeployCommand`, `healthcheckPath`/`Timeout`, `restartPolicyType`/`MaxRetries`, `startCommand`) are merged only in `Detect`, so a job loaded before the build holds the dashboard values alone. `BuildOutput.Settings` is `DetectResult.Effective.Settings` (normalized dashboard merged with the repo file, validated in Task 4 step 2), and in the same new `GetVersion("build-info", …)` branch the workflow sets `job.Settings = out.Settings` next to `job.Providers`. Legacy types (no `Detect`) return the job's settings unchanged. The old branch keeps the loaded value. `LoadJob` runs `svcconfig.Normalize(&job.Settings)` for every job, so a run with no build (managed and image services) uses normalized dashboard settings. Tasks 8 and 10 read deploy settings only from `job.Settings`, never from the repo. Commands therefore also sit in the `BuildImage` result in Temporal history; if Task 10's Security re-check strips commands from history, it strips them here too. Test: a `railway.json` with `deploy.healthcheckPath: "/health"` and an empty dashboard gives `RunContainer`/`WaitHealthy` a job with `HealthcheckPath == "/health"` (Temporal test env); a `LoadJob` of a managed job with `startCommand: "  "` returns nil.

`buildInfo` (Task 1 review SEC-4) holds only the scrubbed public `DetectResult` (Task 4 step 7), at most 64 KiB serialized (over that, drop `hints` and then `versions`, and say so in one hint); the test checks the cap.

- [ ] **Step 1: Failing tests.** FakeRunner sees the exact argv for both paths (frontend tag@digest from config, context = root dir, `--provenance=false` and `--sbom=false` on both). Railpack `cache-key=` matches `^[0-9a-f]{32}$`, equals `CacheKey(secret, id)`, and no argv element except the image tag holds the plain service ID; two services → two keys; same service and secret → same key; another secret → another key; a known-answer vector pins `CacheKey` and `DeriveKey` (both labels). Railpack path with a nil/short secret or an empty `ServiceID` → `ErrWorkerMisconfigured` and no `buildx` call; the Dockerfile argv has no `cache-key` and needs no secret. A worker log capture of a Railpack build holds neither the derived secret nor the cache-key. Config: `RailpackFrontend()` is the tag@digest string, `RAILPACK_VERSION=0.46.3` → error naming both constants. Legacy `react` still writes the generated Dockerfile. `BuildImage` stores the builder and info. The info JSON contains no `BuildEnv` sentinel and no absolute work-dir path. `BUILD_TIMEOUT` and `MAX_REPO_BYTES` behave as before on both paths. Replay test with the old and new histories.
- [ ] **Step 2-4:** FAIL → implement → pass (`go test -race ./internal/worker/build/ ./internal/workflows/`, background).
- [x] **Step 5:** Real run: `scripts/e2e-temporal.sh` plus a manual deploy of the `fastapi` fixture. Checked in Task 0: Plan 1's e2e has **no** local https git server (the hardened `gitSafe` flags refuse `file://`, and `realgit_test.go` only clones `file://` with an explicit override), so the fixture goes to a throwaway public repo. Creating that repo on GitHub is an external action: ask the user first. Expect `deployed`. Fix round (SEC-1 ruling item 7): `docker buildx du --builder <builder> --verbose` lists the fastapi build's cache mounts with the 32-hex prefix and none named with the service ID, and BuildKit accepts the `tag@digest` frontend reference.
  - Done 2026-12-30 by the Verifier in a throwaway compose stack (`t5rp`, own builder `t5rpbuilder`, registry on `127.0.0.1:35001`; dev stack untouched), fixture repo https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi (public, created with user approval 2026-12-30): the `app` fastapi service with `PORT=3080` and a `docker` service (`docker/welcome-to-docker`) reached `deployed` with HTTP 200 through nginx (`review/plan4/task-5-verifier.md`). Without `PORT` the fastapi app listens on 8000 and the 3080 probe fails, as expected until Task 8 (OBS-1). The `buildx du` and tag@digest checks were done in the fix round on a throwaway builder (recorded in `review/plan4/task-5.md`); the Part 1 gate repeats them on `cp-builder`.
- [ ] **Step 6:** Commit `feat(go): build any language with Railpack in the isolated builder`.
- Task 4 review carry-forwards (2026-12-30):
  - `BuildImage` maps `ErrSymlinkEscape` *before* the generic `gitsrc.ErrInvalid` branch, message `invalid_build_source: symlink points outside the repository` (non-retryable, test; STAFF-3: since Task 4 this applies to legacy types too). Map the per-Detect `RAILPACK_VERBOSE` sentinel to non-retryable `worker_misconfigured`.
  - `ErrDetectFailed` → non-retryable `detect_failed` whose message is `df.Hints` joined with `\n` (not `df.Error()` with its prefix).
  - `BuildAndPush` calls `checkRepoTree` only on the legacy `GenerateDockerfile` branch; the Detect branch relies on Detect's walk (STAFF-7). A test proves the guard fires on both branches.
  - Timeout budget (STAFF-6): config refuses `RAILPACK_PREPARE_TIMEOUT_SECONDS` + `BUILD_TIMEOUT` above 27 min (error names both; config_test row). Corrected by Task 5 review STAFF-3: the rule bounds the configurable steps (prepare + build) only; the git steps (5 min each) and push (10 min) sit in the same activity, so `BuildImage`'s 30-min StartToClose can still fire (a retryable timeout under the 45-min ScheduleToClose; backlog item).
  - `BuildAndPush` sets `DetectInput.ServiceID`/`DeploymentID` so Detect's log lines carry them (STAFF-13, built in the Task 4 fix round). `validateEffective` inside `Detect` is pinned by `TestDetectValidatesTheMergedSettings` (STAFF-8).
  - First step (Task 4 round 2, R2-1): on `railpack()`'s failure paths, keep the hints Detect already collected (e.g. "Dockerfile is not a regular file…; building with Railpack") in front of Railpack's own hints, with one test row; and add to `DetectResult.Effective`'s doc comment that it holds the owner's own commands unscrubbed (STAFF-11). Also (Task 4 round 2 SEC-R2-1): a dangling link whose target contains a `..` element is refused too (a later directory inside the clone would turn it into an escape); nothing may create files or directories in the clone between `checkRepoTree` and the end of the build. Test row.
- Task 5 as built (review 2026-12-30, `review/plan4/task-5-*.md`; Engineer deviations accepted by Staff, Security and Product):
  - `build.Spec` also gains `DeploymentID` (the STAFF-13 carry-forward needs it on `DetectInput`).
  - The service env is decrypted (`decryptedEnv`) and passed as `Spec.BuildEnv` only when `build.UsesDetect(type)`; legacy generator builds never get it.
  - `deploy()` wraps the build in a `buildStep` helper; the old `GetVersion("build-info")` branch decodes through `legacyBuildResult`, which accepts a JSON string or a `BuildOutput` object and reads only `Image` (covers a retry on a new worker). `replay_test.go` replays `replayedHistories` (`deploy_history.json`, `deploy_history_build_info.json`, recorded from a real server); `recordedHistory` names the file `scripts/e2e-temporal.sh --record` writes.
  - `buildInfo` has three forms: NULL (legacy and pre-Task 5 builds), the `DetectResult` JSON, or a third last-resort fallback `{builder, providers, hints}` when even the trimmed result exceeds 64 KiB (STAFF-8). `invalid_root_directory: <fixed reason>` carries a fixed `svcconfig`/Detect sentence, no path, no cause.
  - `docker` services build through Detect with the dashboard builder forced to `dockerfile`, and a repo config file's builder wins (`railway.json` `RAILPACK` builds with Railpack): accepted by Product as Railway parity, not pinned (STAFF-1, `review/decisions.md` 2026-12-30). Exposure on the dev DB was zero.
  - Fix round (CTO SEC-1/SEC-2 ruling): HMAC cache-key, `--provenance=false --sbom=false`, `Builder.CacheKeySecret`, frontend tag@digest, as above.
- [ ] **Review gate.**

### Task 6: Service variables at build time (BuildKit secrets)

**Files:**
- Modify: `internal/runtime/exec.go` (+ `exec_test.go`), `internal/worker/build/{builder.go,detect.go}`, `internal/workflows/activities.go` (`BuildImage` loads decrypted env through `decryptedEnv`), `internal/testutil/fakes.go` (`FakeRunner` records env per call: `Call.Env map[string]string`, so `Commands()` still never prints values)

**Interfaces:**
- Produces: `runtime.EnvRunner` interface `RunEnv(ctx, dir string, env map[string]string, name string, args ...string) (string, error)`; `ExecRunner.RunEnv` sets `cmd.Env = append(baseEnv(os.Environ()), K=V...)`, with the same bounded buffers, `WaitDelay` and error shape as `Run`. `RunEnv` refuses `name == "git"` (git keeps its allow-listed `gitEnv`, PROD-F2).
- CTO-2 ruling, base env: every non-git command (`Run`, `RunEnv`, Task 7's `RunStream`) gets `baseEnv`, an allow-list like `gitPassEnv`: `PATH`, `TMPDIR`, `LANG`, `LC_ALL`, the proxy variables, `SSL_CERT_FILE`, `SSL_CERT_DIR`, `HOME`, and the operator's `DOCKER_HOST`, `DOCKER_CONFIG`, `DOCKER_CONTEXT`, `DOCKER_CERT_PATH`, `DOCKER_TLS_VERIFY`, `BUILDX_CONFIG` (buildx keeps the `cp-builder` instance under the docker config dir, so check `EnsureBuilder` still finds it). Nothing else from the worker's environment (`DATABASE_URL`, `ENV_ENCRYPTION_KEY`, `JWT_SECRET`, `CLICKHOUSE_PASSWORD`, `RAILPACK_GITHUB_TOKEN`, …) reaches any exec'd command.
- Build (CTO-2 ruling, indirection): for each var `K` (keys validated by `runtime.ValidEnvKey`), in sorted key order `n = 0, 1, …`, add `--secret id=K,env=CP_BUILD_SECRET_<n>` and put the value only in `CP_BUILD_SECRET_<n>`; the user's key is only a secret id (Railpack mounts secrets by id), never a process variable of `docker`. Add `--build-arg secrets-hash=<hex HMAC-SHA256>` keyed by `HKDF(ENV_ENCRYPTION_KEY, "build-secrets-hash")` over the service ID and the sorted `K=V` pairs (Railpack's documented cache invalidation; the key stops offline guessing of short secrets from recorded build args; v0.46.1 made Railpack's own secret ordering stable).
- Railpack `prepare` (CTO-2 ruling, deny-list): gets the user values as process env plus the bare `--env K` names (Task 4), except names `prepareDenied(K)` reports, which are skipped with a warning naming the key (they still reach buildx as secrets and the container at run time): `PATH`, `HOME`, `TMPDIR`, `GITHUB_TOKEN`, `LD_*`, `DYLD_*`, `SSL_*`, `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`/`ALL_PROXY` in either case, `DOCKER_*`, `BUILDKIT_*`, `BUILDX_*`, `XDG_*`, `GODEBUG`, `GOMAXPROCS`, `GOMEMLIMIT`, `GOTRACEBACK`, `RAILPACK_CONFIG_FILE` (CTO-7), `RAILPACK_BUILD_CMD`/`RAILPACK_START_CMD` (the worker sets those from `Effective`), and every other `RAILPACK_*` name except Railpack's documented build-config names (railpack.com/config/environment-variables) — `RAILPACK_VERBOSE` in particular turns on debug logging, which prints the mise env including `GITHUB_TOKEN` (Task 3 round 2 SEC-R2-1; a table row pins it).
- Task 3 review carry-forwards (SEC-1, SEC-2, STAFF-7): `prepare` gets `GITHUB_TOKEN=<RAILPACK_GITHUB_TOKEN>` through `RunEnv` (only when set; `Builder` gains `GitHubToken string`, never logged); no other command gets it, and the token value joins the prepare-output scrub list from Task 4. Until this task lands, every non-git child inherits the worker env (token included); the runbook says so and this task removes the note.
- Dockerfile builds also get the secrets (Railway exposes variables to Dockerfile builds too). Document that a Dockerfile must use `RUN --mount=type=secret,id=K` to read one, and say so in the UI help text.

- [ ] **Step 1: Failing tests.** The sentinel value `s3ntinel-VALUE-9f` appears in `FakeRunner`'s env record only: not in any arg, error, log line or the stored build info. `secrets-hash` changes when a value changes, is stable across map orders, and differs between two services with the same vars. A key that is invalid for env → skipped with a warning naming the key. A user var `DOCKER_HOST` appears only as `--secret id=DOCKER_HOST,env=CP_BUILD_SECRET_<n>` and is absent from `prepare`'s env and args (warning); table test for every `prepareDenied` pattern. `baseEnv` with `DATABASE_URL`, `ENV_ENCRYPTION_KEY`, `JWT_SECRET`, `RAILPACK_GITHUB_TOKEN` in the parent keeps none of them (and the buildx argv/env for a run with the token set holds neither `RAILPACK_GITHUB_TOKEN` nor `GITHUB_TOKEN`, while `prepare`'s env holds `GITHUB_TOKEN`) and keeps `PATH` and `DOCKER_CONFIG` (`Run` included, real `ExecRunner` running `env`).
- [ ] **Step 2-4:** FAIL → implement → pass. **Step 5:** Commit `feat(go): pass service variables to builds as BuildKit secrets`.
- Task 4 review carry-forwards (2026-12-30): *rename* `Builder.githubToken` to `GitHubToken` and set it from `cfg.RailpackGitHubToken`; the scrubber already reads it (STAFF-10; do not add a second field). Once `baseEnv` stops passing the worker env to children, delete the per-Detect `RAILPACK_VERBOSE` check and its test; keep the startup refusal (STAFF-2). SEC-2: Railpack 0.46.2 also reads host paths from `RAILPACK_STATIC_FILE_ROOT`, `RAILPACK_SPA_OUTPUT_DIR` and `RAILPACK_PHP_ROOT_DIR`: `prepareDenied` refuses them (or they are validated like `rootDirectory`), table rows pin it. Backlog: run `prepare` in a sandbox (separate uid or container) before first VM deploy.
- Task 5 review carry-forwards (2026-12-30):
  - `secrets-hash` keys its HMAC with `secrets.DeriveKey(ENV_ENCRYPTION_KEY, "build-secrets-hash")` from Task 5 (no second HKDF helper; CTO SEC-1 ruling).
  - Build-time values can be inlined into build output that lands in cache mounts (e.g. `.next/cache`). Railpack caches are per service since Task 5 (HMAC cache-key); Dockerfile builds still share cache mounts by common or default IDs until the backlog "builder isolation" item, so the Part 1 gate lists it as open.
  - `BuildImage` already loads the decrypted env for Detect types and passes it as `Spec.BuildEnv`; the secrets are added on top of that, with no second load (STAFF).
  - Legacy rule: `nodejs`/`nextjs`/`react` builds get no build secrets until Task 13 converts them (the generated Dockerfile never mounts them).
- [ ] **Review gate** (Security, mandatory).

### Task 6a: SSRF guard for repo hosts (CTO-4 ruling; backlog FS-6, SSRF part)

Must land before Task 7 makes clone errors user-visible (final gate 2026-12-23: build output and failure reasons ship with or after this check).

**Files:**
- Create: `internal/gitsrc/hostguard.go` (+ test)
- Modify: `internal/worker/build/builder.go` (clone path, shared by build and detect), `internal/api/services.go` (create, and any route that sets `repoUrl`) (+ tests)

**Interfaces:**
- Produces: `gitsrc.ForbiddenAddr(ip netip.Addr) bool`; `gitsrc.ResolveRepoHost(ctx, r Resolver, rawURL string) (host string, port int, ip netip.Addr, err error)` with `ErrHostForbidden`; `gitsrc.LiteralHostForbidden(rawURL string) bool` (API side, no DNS).
- Forbidden: loopback, unspecified, `0.0.0.0/8`, RFC 1918, CGNAT `100.64.0.0/10`, link-local `169.254.0.0/16` (metadata included) and `fe80::/10`, ULA `fc00::/7`, multicast, broadcast, and the IPv4-mapped/compatible IPv6 forms of all of them (`Unmap` first).
- Worker: before every clone, resolve the host (bounded 5 s). If any returned address is forbidden, or none is returned, fail non-retryable `repo_host_forbidden` ("repository host is not allowed"; never the resolved address). Otherwise run git with `-c http.curloptResolve=<host>:<port>:<ip>` (the first allowed address; brackets for IPv6) and `-c http.followRedirects=false`, so git connects to the address that was checked (no DNS-rebinding window) and cannot be redirected elsewhere. A DNS failure is retryable.
- API: `POST /services` (and Task 11's create bodies) refuses a repo URL whose host is a literal IP or `localhost` (400 `invalid_repo_url`); no DNS lookups in the API.
- The host egress firewall (FS-6's other half: builder and tenant containers to private ranges and `169.254.169.254`) stays a VM provisioning item, "before first VM deploy".

- [ ] **Step 1: Failing tests.** Table for `ForbiddenAddr` (every range above, `::ffff:127.0.0.1`, `::ffff:169.254.169.254`, a public v4 and v6 → allowed). Fake resolver: `github.com` → public → git argv carries the pin and `followRedirects=false`; a host resolving to `10.0.0.5` or to one public plus one private address → `repo_host_forbidden`, git never called, the address not in the error; resolver error → retryable. API: `https://127.0.0.1/x.git`, `https://[::1]/x.git`, `https://localhost/x.git` → 400.
- [ ] **Step 2-4:** FAIL → implement → pass. Real run: a deploy of a public fixture repo still clones (the pin works with the installed git), and a repo URL on a host that resolves to `127.0.0.1` fails with `repo_host_forbidden`.
- [ ] **Step 5:** Commit `feat(go): refuse repo hosts that resolve to private or metadata addresses`. Mark FS-6 (SSRF part) done in `backlog.md` with the SHA.
- [ ] **Review gate** (Security, mandatory).

### Task 7: Live build logs

**Files:**
- Modify: `internal/runtime/exec.go` (`RunStream`), `internal/worker/build/builder.go`, `internal/workflows/activities.go` (pass a log sink), `cmd/worker/main.go`, `internal/logs/entry.go` (document the new sources), `internal/api/logs.go` (`validSources` gains `build`; Task 10 adds `predeploy`) (+ `logs_test.go`)
- Create: `internal/worker/build/logsink.go` + test

**Interfaces:**
- Produces: `runtime.StreamRunner` interface `RunStream(ctx, dir string, env map[string]string, out io.Writer, name string, args ...string) error`. The bounded stderr tail is still used for the error message. `build.LogSink` interface `Line(source, msg string)` (distinct from the existing `runtime.LogSink`, which is the `Write(ctx, logs.Entry)` side; `RedisSink` writes through a `runtime.LogSink`, so tests reuse a fake of it); `build.NewRedisSink(w runtime.LogSink, deploymentID string, scrub []string) *RedisSink` writes `logs.Entry{Source: "build"}` (`*logs.Redis` is passed in `cmd/worker/main.go`). It caps at 10,000 lines (then one "build log truncated" line), truncates each line at 8 KiB, and replaces every scrub value of 8+ bytes with `****`, including the repo URL credentials via `gitsrc.Scrub`. Writes are async through a buffered channel (1,024 slots); when it's full, lines are dropped and counted, and a "N lines dropped" line follows. Each Redis write is bounded like `runtime.sinkTimeout` (2 s). A Redis failure never fails the build.
- Clone, prepare and buildx output all go to the sink with prefixes `[clone]`, `[detect]`, `[build]`, `[push]`. buildx runs with `--progress plain` so its output is line-oriented. Detect hints are written as `[hint] ...` lines. CTO-4 ruling: this task takes the rest of backlog PROD-F1. On failure, the scrubbed error the activity returns is written as a last `[error] ...` line. git's "Repository not found", "Authentication failed" and "could not read Username" map to non-retryable `repo_unreachable` ("repository not found or not public"), so a missing or private repo no longer retries for ~6 min. (Task 12 adds the failed-deployment Logs empty state.)
- The API's log route filters with `?sources=` (plural) against `validSources` (`stdout`, `stderr`, `system` today), so `build` must be added there; ClickHouse stores `source` as `LowCardinality(String)`, so no schema change. The UI needs the `build` source in `LogViewer.tsx`'s colour/label maps (Task 12) and the build/deploy toggle.
- Showing clone errors to users would turn the backlog's SSRF-lite (FS-6) into a readable probe; Task 6a (CTO-4 ruling) closes it first. Do not start this task before Task 6a is committed.

- [ ] **Step 1: Failing tests.** 12,000 lines → 10,000 kept plus a truncation line. A secret of 8+ bytes is masked; the value `true` (4 bytes) is not masked and the word "true" survives (Review Focus 4). A repo token in a git error line is masked. A full channel drops lines and reports the count, and `Line` never blocks (test with a stalled fake Redis). A Redis error doesn't change the build result. `GET /logs/deployments/<id>?sources=build` → 200 (was 400). A failed build ends with one scrubbed `[error]` line; fake git stderr "remote: Repository not found." → non-retryable `repo_unreachable` (one attempt).
- [ ] **Step 2-4:** FAIL → implement → pass. **Step 5:** Real run: deploy a fixture and `GET /logs/deployments/<id>?sources=build` shows the build lines, and the SSE stream (`POST /logs/deployments/<id>/stream-ticket`, then `GET /logs/deployments/<id>/stream?ticket=`) shows them live.
- [ ] **Step 6:** Commit `feat(go): stream build output to the live logs`. Mark STAFF-4 done in `backlog.md` (PROD-F1 closes with Task 12's empty state).
- Task 4 review carry-forwards (2026-12-30): the log sink reuses the build scrubber from `build/scrub.go` (one mask, one secret list; URL-secret extraction moves to `gitsrc.URLSecrets`, used by `gitsrc.Scrub` and the build scrubber with their own length policies; STAFF-5). Expose the stderr tail structurally (`runtime.ExitError{Code, Stderr}` found with `errors.As`) and drop `stderrOf`'s string parsing (STAFF-12). `[detect]` lines carry Railpack's stderr only (`--hide-pretty-plan`); hints go out as `[hint]` lines. Scrubber gaps (Task 4 round 2 SEC-R2-2): also mask ASCII-escaped forms of non-ASCII secrets (Go `%+q`/`QuoteToASCII`, JSON `\uXXXX`), per line too; skip whitespace-only lines when splitting multi-line values.
- Task 5 review carry-forwards (2026-12-30):
  - Task 5 round 2 R2-6: BuildKit output can show cache mount IDs (`<cacheKey>-npm-install`); the scrubber treats `CacheKey` and the Task 6 `secrets-hash` as redaction values (test row) and one real `--progress plain` build is grepped for them. (Task 5 R2-5: the typed invalid-root error is already done.)
  - SEC-4: retryable buildx/push failures are today scrubbed of the repo URL only (`gitsrc.Scrub`), and buildx stderr can name worker paths (`-f <BUILD_WORKDIR>/<id>/repo/...`, `<id>/detect/railpack-plan.json`). Before any of it reaches the `[error]` line or another tenant-visible place, run it through the Detect scrubber (worker paths, env values, token); test row with `-f /w/<id>/detect/railpack-plan.json` in the runner's error.
  - PROD-2: the `[error]` line is a sentence with the code in brackets, one `[error]` line per hint: `worker_misconfigured` → "The build server is misconfigured; this is not a problem with your app. Contact the operator. [worker_misconfigured]"; `invalid_root_directory: <reason>` → "Root Directory <reason>. Fix it in Settings. [invalid_root_directory]"; `invalid_build_source: symlink…` → "The repository has a symlink that points outside it; remove or fix the link. [invalid_build_source]"; `detect_failed` → each hint on its own line. The Temporal error type and message stay as they are.
  - PROD-1: reword the missing-Dockerfile hint (here, or Task 12 at the latest), path relative to the root directory: "No Dockerfile found at <path>. Add one to the repository, or change Dockerfile Path or the builder in Settings."; when a repo file chose the builder: "railway.json sets the builder to DOCKERFILE, but no Dockerfile was found at <path>." One test row each.
  - PROD-3: Step 5's real run includes one `detect_failed` deploy (a repo whose `railway.json` has an unknown builder) to show the `[error]` line; until this task ships, the release note's "Known gaps" says where to find the reason (Temporal UI, `deploy-<deploymentId>`).
  - Staff nits: `BuildAndPush`'s own log lines ("cloning", "building image", "pushing image") gain `deploymentId`/`serviceId`. Optional (STAFF-5): make the invalid-root error typed (`*InvalidRootError{Reason}` with `Is(ErrInvalidRoot)`, read through `errors.As`) alongside STAFF-12's structured stderr, instead of the `CutPrefix` on `err.Error()`.
  - The build log shows BuildKit's own output only: never the cache-key, the derived key or `secrets-hash` (CTO SEC-1 ruling item 4).
- [ ] **Review gate.**

### Task 8: `PORT` injection and target port

**Files:**
- Modify: `internal/workflows/activities.go` (`RunContainer`) (+ tests)

**Interfaces:**
- Produces: `workflows.DefaultAppPort = 8080`. In `RunContainer`, non-managed services (settings from `job.Settings`, the effective settings after a build, Task 5): `port := targetPort ?? (user env PORT parsed 1-65535) ?? 8080`; env `PORT` is set to `port` unless the user set `PORT`; `spec.ContainerPort = port`. `DetectContainerPort` is still called, and when the image `EXPOSE`s a different single port and no target port is set, `AddDeploymentWarning` records "Image exposes 80 but the app was told PORT=8080." `NODE_ENV=production` (today merged into every non-managed service's env) is added only when `Job.Providers` (Task 1) include `node`, or for legacy JS types.
- Legacy types keep today's behaviour (EXPOSE, then `ActivityConfig.DefaultContainerPort` from `DEFAULT_CONTAINER_PORT` [3080]) until conversion, so existing services don't move. `DefaultAppPort` (8080) applies to `app`/`image` only; `DEFAULT_CONTAINER_PORT` keeps its meaning for legacy types.

- [ ] **Step 1: Failing tests (table).** app, no settings → `PORT=8080`, container port 8080. `targetPort` 3000 → `PORT=3000`, port 3000. User env `PORT=5000` → port 5000, env unchanged. User `PORT=abc` → non-retryable `invalid_port_variable`. python app → no `NODE_ENV`. Legacy react → EXPOSE 80 used, no `PORT` injected. Workflow level (Task 1 review STAFF-1, Temporal test env): `LoadJob` returns `Providers: []`, `BuildImage` returns `Providers: ["node"]`, and the `RunContainer` input has `Job.Providers == ["node"]`; with the real `RunContainer` and a fake runtime, the env file of a node build holds `NODE_ENV=production` and a python build's does not.
  Warnings (Task 1 review SEC-4): `AddDeploymentWarning` is first called here. It keeps at most 20 warnings per deployment (later ones are dropped in SQL: append only while `jsonb_array_length("warnings") < 20`) and truncates each to 500 chars; the text holds ports and fixed wording only, never env values or paths. Store test for the cap and the truncation.
- [ ] **Step 2-4:** FAIL → implement → pass. **Step 5:** Commit `feat(go): inject PORT and honour the target port`.
- Task 5 review carry-forwards (2026-12-30):
  - Any change to `DeployWorkflow`'s command sequence needs its own `workflow.GetVersion` change ID and a new history file: point `recordedHistory` at `testdata/deploy_history_<change>.json`, add it to `replayedHistories`, record with `scripts/e2e-temporal.sh --record`; never re-record an existing file (STAFF).
  - Runs that straddle the Task 5 upgrade keep `Providers: []` (no `NODE_ENV`): accepted (STAFF).
  - Verifier OBS-1: a Railpack image exposes no port, so the fastapi fixture without `PORT` listened on 8000 while the probe hit 3080 (`DEFAULT_CONTAINER_PORT`); this task's `PORT` injection closes it, and the real run should show the fastapi fixture `deployed` with no user `PORT`. OBS-2: the TCP probe's failure text is `docker run: exit status 1: ` (empty stderr); if this task touches the probe, say "nothing is listening on port <p>" instead (else Task 9).
- [ ] **Review gate** (Product: behaviour for new services).

### Task 9: Listening-port discovery (better than Railway)

**Files:**
- Create: `internal/runtime/netstat.go` + test
- Modify: `internal/runtime/docker.go` (`ListeningPorts`) (+ test, + integration test), `internal/workflows/activities.go` (`WaitHealthy`), `internal/workflows/deploy.go` (use the returned port for `SwitchRoute` and `MarkDeployed`; `GetVersion` "port-discovery")

**Interfaces:**
- Produces: `runtime.ParseProcNetTCP(content string) []int` (LISTEN state `0A`; v4 and v6; dedup; sorted); `(Docker) ListeningPorts(ctx, containerName string) ([]int, error)` = `docker run --rm --network container:<name> <limits> --cap-drop ALL --security-opt no-new-privileges <ProbeImage> cat /proc/net/tcp /proc/net/tcp6` (`tcp6` may be missing: run `sh -c 'cat /proc/net/tcp; cat /proc/net/tcp6 2>/dev/null; true'`); `ContainerRuntime` interface gains `ListeningPorts`; `WaitHealthy` returns `WaitResult{Port int; Warning string}`.
- Algorithm per poll: probe the expected port and return it on success. Otherwise, after 10 s of failures, call `ListeningPorts`. Exactly one listening port `p != expected` that also passes `Probe` → return `p` with the warning "App listens on <p>, not $PORT (<expected>); routed to <p>. Set a target port in Settings to silence this." No ports → keep waiting. At the timeout, the error includes "listening ports: [..]" (or "none").
- Only for `app`/`image` services without an explicit `targetPort`. An explicit target port means no discovery (the user asked for that port).
- The discovered port must reach `MarkDeployed` as `DeployedInput.ContainerPort`: `RevertRoute` re-points nginx from the stored `Deployment.containerPort` of the previous live deployment, so a wrong stored port would break a later rollback. `WaitHealthy` today returns only `error`; its result type changes, which is why the call sits behind `GetVersion("port-discovery", …)` (replay history added). `healthOptions()` (one attempt, `healthStartToClose` 11 min) is unchanged, so the staleness sum does not move.
- `ListeningPorts` passes `sh -c '…'` as the probe container's command (an argument to `docker run`), which the CI "Forbid shell invocation" grep allows; the Go code never runs `sh` itself.

- [ ] **Step 1: Failing tests.** Parser golden cases: a real `/proc/net/tcp` sample with LISTEN on `0BB8` (3000) and ESTABLISHED sockets → `[3000]`; tcp6 `:::8080` → 8080; garbage lines are ignored. `WaitHealthy` with a fake runtime: expected closed, one other open → port and warning; two others → timeout error listing both; explicit target port → no `ListeningPorts` call. Integration (`-tags integration`, real Docker, background): run `busybox nc -lk -p 3000` as the "app" and `ListeningPorts` → `[3000]`.
- [ ] **Step 2-4:** FAIL → implement → pass. **Step 5:** Real run: deploy the `ignores-port` fixture; it reaches `deployed`, the URL works, and the warning shows in the deployment.
- [ ] **Step 6:** Commit `feat(go): route to the port the app really listens on`.
- Task 5 review carry-forwards (2026-12-30): `GetVersion("port-discovery")` gets its own history file (`testdata/deploy_history_port_discovery.json` via `recordedHistory`/`replayedHistories`, `scripts/e2e-temporal.sh --record`; never re-record an existing file; STAFF). Verifier OBS-2: the health-probe failure message names the port and says nothing answered there (with the "listening ports: [..]" list from this task), not the bare `docker run: exit status 1: `.
- [ ] **Review gate.**

### Task 10: HTTP healthcheck, restart policy, pre-deploy command

**Files:**
- Modify: `internal/runtime/docker.go` (`HTTPProbe`, `RunOnce`, restart flag in `runArgs`, which hard-codes `--restart unless-stopped` today) (+ tests), `internal/workflows/{activities.go,deploy.go}` (+ tests, replay history), `internal/workflows/staleness_test.go` (add `PreDeploy`), `internal/api/logs.go` (`validSources` gains `predeploy`)

**Interfaces:**
- Produces: `(Docker) HTTPProbe(ctx, network, host string, port int, path string) error` = probe image `wget -q -T 2 --spider http://host:port/path`; `RunSpec.Restart string` (`"unless-stopped"`, `"on-failure:N"`, `"no"`; validated); `(Docker) RunOnce(ctx, spec RunSpec, cmd []string, timeout time.Duration) (exitCode int, err error)` (`--rm`, no `-d`, same limits/caps/network/env file; output goes to the log sink with source `predeploy`); a new activity `PreDeploy(ctx, PreDeployInput{Job store.Job; Network string}) error`; `WaitInput` gains `Path string`, `Timeout time.Duration`.
- Restart mapping: `always` → `unless-stopped` (today's), `on_failure` → `on-failure:<restartMaxRetries>`, `never` → `no`. Managed DBs keep `unless-stopped`.
- Behaviour change (Task 1 review PROD-3): existing app services move from `unless-stopped` to `on-failure:10` on their next deploy (the column default since `00005`). Release note for this task: "Apps now use Railway's restart policy: on failure, up to 10 restarts. Before, apps always restarted. Change it under Settings → Deploy → Restart policy. Databases still always restart." The real run (Step 5) also checks that an `on-failure` container comes back after a Docker daemon restart (on a throwaway Docker daemon, for example a `docker:dind` container; restarting the dev Mac's Docker would restart the dev stack, so ask the user before ever doing that). If it does not, take the question (backfill legacy services with `always`, or document) to Product/CTO before committing.
- Deploy settings (Task 2 review STAFF-R2-1): `preDeployCommand`, `healthcheckPath`/`healthcheckTimeout` and `restartPolicy`/`restartMaxRetries` come from `job.Settings`, which after a build is `BuildOutput.Settings` (repo file merged, Task 5) and otherwise the `LoadJob`-normalized dashboard settings. No deploy activity re-reads the repo.
- Commands (Task 1 review STAFF-7 / SEC-2): `preDeployCommand` reaches `RunOnce` from `job.Settings`; Security re-checks in this task's review whether commands stay in Temporal history or are re-read inside the activity. The command string is never logged by the worker (only its output, under source `predeploy`) and never put in an error.
- Health timeout: the service's `healthcheckTimeout` if set, else the global `HEALTH_TIMEOUT_SECONDS`, never above 600.
- Pre-deploy: runs after the image pull and before starting the new container. (Task 0: the workflow order below puts `PreDeploy` before `RunContainer`, which is where the pull happens today, so `PreDeploy` calls `Docker.Pull` itself first; `RunContainer`'s pull is then a cache hit.) It uses the new image and the same env (decrypted inside the activity), `sh -c <cmd>`, a 10-minute cap, and the same project network (so it can reach the DB). A non-zero exit is non-retryable `predeploy_failed: exit <n>`, logged. The old container keeps serving because nothing was switched yet. Workflow order: `Build → MarkBuilt → ClaimDeploy → EnsureNetwork → PreDeploy (if set) → RunContainer → WaitHealthy → SwitchRoute → …`, guarded by `GetVersion("predeploy", …)`. (Today's code claims `queued → deploying` with `ClaimDeploy` between `MarkBuilt` and `EnsureNetwork`; PreDeploy therefore runs while the row is `deploying` and holds the service's deploy lock.)
- CTO-6 ruling: `preDeployOptions()` = one attempt (`MaximumAttempts: 1`; a pre-deploy command is usually a migration and must not be re-run blindly, and Railway does not retry it either) and StartToClose 15 min (its own `Pull` plus the 10-min command cap `RunOnce` enforces). Add it to `TestDeployingStaleWindowExceedsDeployPhase`: 3h28m50s (measured 2026-12-29) + 15m = 3h43m50s < `DeployingStaleAfter` = 4 h, which stays unchanged. Any later deploy-phase addition that breaks the sum goes back to the CTO. A failed PreDeploy goes through the existing `default:` cleanup branch (MarkFailed, RemoveContainer); no route was attempted.
- `HTTPProbe` runs `wget` in the probe image as a `docker run` argument list (no `sh`); the busybox `PROBE_IMAGE` has `wget`.
- Task 2 review Security notes: the probe URL is built as `http://<host>:<port>` + path and passed to `wget` as one argv element, never through a shell; the fixed authority makes `//evil.com`, `/@evil.com` and `/\evil` plain paths. The probe container joins only the service's own project network, so a redirect the app chooses (busybox `wget` follows them) reaches nothing the app itself could not. `preDeployCommand` (it may hold newlines or terminal escapes) goes to `sh -c` as one argv element and is never written into a worker log line or a generated file.

- [ ] **Step 1: Failing tests.** `runArgs` restart flag per policy. HTTP probe argv; healthcheck path used when set, TCP otherwise. A service timeout of 30 s is honoured; 900 is clamped to 600. Repo-file deploy keys take effect (STAFF-R2-1): a fixture `railway.json` with `deploy.healthcheckPath: "/health"`, `restartPolicyType: "NEVER"` and `preDeployCommand: "true"` and an empty dashboard → the probe uses `/health`, `runArgs` has `--restart no`, and `PreDeploy` runs. PreDeploy: exit 0 → continue; exit 3 → deploy failed, `RevertRoute` not needed, old deployment untouched (deploy_test with the Temporal test env). Secrets are not in argv (sentinel). The staleness test includes PreDeploy and still passes. Replay test with the old histories plus a new one.
- [ ] **Step 2-4:** FAIL → implement → pass. **Step 5:** Real run: the express fixture with `healthcheckPath=/health` and `preDeployCommand="node migrate.js"`, where the fixture's migrate script exits 1 when `FAIL_MIGRATE` is set: verify both paths.
- [ ] **Step 6:** Commit `feat(go): http health checks, restart policies and pre-deploy commands`.
- Task 5 review carry-forwards (2026-12-30):
  - `GetVersion("predeploy")` gets its own history file (`testdata/deploy_history_predeploy.json`, added to `replayedHistories`, recorded with `scripts/e2e-temporal.sh --record`; never re-record an existing file; STAFF).
  - STAFF-7: if Security strips commands from Temporal history, strip them from every copy: `BuildOutput.Settings`, `Info.effective`, `Info.startCommand`/`buildCommand`/`installCommand` and `MarkBuiltInput.Info` (plus the `LoadJob` result). Re-check the history size (about 150-200 KiB per deploy today) if this task adds Job-carrying activities or larger fields.
  - SEC-3 (settled in the Task 5 fix round, R2-5: `effective` stays raw and owner-only; kept for reference): pick one rule for `buildInfo.effective` commands (scrubbed like `startCommand` next to it, or documented as raw and owner-only) and pin it with a sentinel row in a dashboard `startCommand`; take it with the commands-in-history re-check.
  - Verifier OBS-4: a Railpack-built image runs as root (`User=` empty); the container is still hardened (cap-drop ALL with a small add-back, `no-new-privileges`, limits). Record it for the Plan 4 security pass (backlog), not a change in this task.
- [ ] **Review gate.**

### Task 11: API: create by repo, settings, detect preview, build info

**Files:**
- Create: `internal/api/settings.go`, `internal/api/detect.go`, `internal/workflows/detect.go` (+ tests)
- Modify: `internal/api/services.go` (`createService`), `internal/api/server.go` (routes, `Deps`), `internal/api/deployments.go` (`listDeployments`; there is no single-deployment GET route today, only `GET /deployments?serviceId=`), `cmd/worker/startup.go` (`registerWorkflowsAndActivities` registers `DetectWorkflow` and its activities), `internal/workflows/starter.go` (`detect.requested`), `scripts/compare-api.sh`. No Temporal client in `cmd/api` (CTO-3 ruling).

Task 0 notes (current code):
- The API holds **no Temporal client** today (`services.go` `deleteService` comment; every workflow start goes through the outbox: `EventBuildRequested`/`EventDeployRequested`/`EventTeardownRequested`). The API server's `WriteTimeout` is 30 s (`NewHTTPServer`), and the UI's `apiFetch` gives up after `REQUEST_TIMEOUT_MS` = 30 s. CTO-3 ruling: detect is asynchronous through the outbox (the `DetectRun` table from Task 1); the API never gets a Temporal client and no timeout changes.
- Rate limiting: the Plan 2 limiter is `ipLimiter`, keyed by client IP (`TRUSTED_PROXIES`-aware). "6 per minute per user" means a new `ipLimiter` instance keyed by `userID(r)` (its `take(key)` takes any string key).
- `createService` today defaults a missing `serviceType` to `docker`, requires `name` (`cleanName`), and validates `branch` with `gitsrc.ValidBranch` (default `main`). The new bodies keep the branch rule; `name` becomes optional.
- Today's `CreateServiceModal.tsx` sends `serviceType` (`docker`/`nodejs`/`nextjs`/`react`/`mongodb`/`redis`). Once `service_type_retired` ships, the current UI can no longer create app services, so Tasks 11 and 12 reach the dev stack together (the running API is restarted only after Task 12 is committed).

**Interfaces:**
- `POST /services` bodies:
  - `{projectId, repoUrl, branch?, name?}` → `app`; `name` defaults to the repo's last path segment without `.git`, slugified.
  - `{projectId, image, name?}` → `image` (Part 2 Task 7 deploys it; Part 1 accepts and stores it).
  - `{projectId, database: "postgres"|"mysql"|"redis"|"mongodb", name?}` → that type.
  - Legacy `{serviceType: "nodejs"|…}` → 400 `service_type_retired` (new services only).
- `PATCH /services/:id/settings` body = a partial `ServiceSettings` (JSON null clears a field) → `svcconfig.Validate` → 200 with the service. Errors: 400 `invalid_settings` + `field`.
- `POST /services/:id/detect` (CTO-3 ruling) → in one transaction `CreateDetectRun` + a `detect.requested` outbox event (payload: run ID) → 202 `{id, status: "queued"}`. If the service has an unfinished run younger than 3 min, that run is returned instead (no new event). Rate limit: 6 per minute per user (a new `ipLimiter` keyed by `userID(r)`). The worker's outbox starter (`internal/workflows/starter.go`) maps the event to `DetectWorkflow(runID)` (ID `detect-<runId>`, task queue `deployments`, run timeout 3 min). The workflow runs activities `StartDetect` (status `running`), `Detect` (reads the service from the store, clones like `BuildAndPush` through the Task 6a guard into `<BUILD_WORKDIR>/detect-<runId>`, then `Builder.Detect`, removes the work dir) and `FinishDetect` (stores the public `DetectResult` JSON, or `{hints}` with status `failed`). The workflow input holds the run ID only.
- `GET /services/:id/detect/:runId` → 200 `{id, status, result?, hints?}` (owner check through the service, else 404). `done` carries the `DetectResult` (with `settings` origins, `configFile`, `railpackConfig`); `failed` carries `detect_failed` + `hints`; a run still `queued` after 5 min (dead outbox event, worker down) is answered as `failed` with code `detect_timeout`.
- Deployment JSON gains `builder`, `buildInfo` (`providers`, `versions`, `startCommand`, `hints`) and `warnings`.

Carry-forwards from the Task 1 review:
- STAFF-2 / PROD-1: `{projectId, image, name?}` and `{database: "postgres"|"mysql"}` keep answering 400 `service_type_not_available` (Task 1 fix round 1, `createAvailable` in `services.go`) until P2-7 (image) and P2-4 (postgres/mysql) remove their type from the gate. `app`, `redis` and `mongodb` are accepted.
- PROD-4: a repo-type create without `repoUrl` answers 400 `repo_url_required` (a code, not today's sentence "repoUrl required for …"), added to `cp-ui/src/lib/errors.ts` (with `service_type_not_available`) in Task 12.
- SEC-3: the detect handlers call `ownedService` (404 for another user's or a missing service) before `CreateDetectRun`/`PendingDetectRun`/`GetDetectRunForOwner`; Security checks the order.
- STAFF-6 (fixed in Task 1 fix round 1): `CreateDetectRun` is the get-or-create: the POST handler calls it in `InTx` and writes the `detect.requested` outbox event only when `created` is true, answering 202 with the returned id either way. "An unfinished run younger than 3 min" above becomes "the unfinished run" (younger than `store.DetectRunStale`, 5 min: older ones are deleted by the create). The `FinishDetect` activity treats `ErrNotFound` from `FinishDetectRun` as "superseded" (the run was deleted by a newer create) and succeeds. The GET answers a `queued` or `running` run older than 5 min as `failed` / `detect_timeout`.
- STAFF-4: `PATCH /services/:id/settings` reads, merges and writes in one `InTx` with `SELECT … FOR UPDATE` on the `Service` row (a store call such as `GetServiceSettingsForUpdate`), so two concurrent PATCHes (two tabs) cannot lose an update. Test with two concurrent PATCHes of different fields: both survive.
- SEC-4: the stored detect `result` is the scrubbed `DetectResult` (Task 4 step 7) or `{hints}` with the same caps; at most 64 KiB.
- STAFF-7 / SEC-2: the API docs say commands are visible to the owner and stored in plain text; secrets go in Variables, referenced as `$VAR`.
- Task 2 review STAFF-1: the PATCH handler merges the partial body into the stored settings, then runs `svcconfig.Normalize` before `svcconfig.Validate` and `UpdateServiceSettings`, so a cleared form field (`""`) is stored and returned as null, and `"./apps/api/"` as `apps/api`. Test: PATCH `startCommand: ""` → stored null; `rootDirectory: "./apps//api/"` → `apps/api`; `rootDirectory: "."` → null.
- Task 2 review STAFF-3: the 400 `field` is the `FieldError.Field`; compare against `svcconfig.FieldRootDirectory`, never a string literal.
- Task 2 review STAFF-4: the detect GET `result` carries `ignored` and `warnings` (always `[]`, never null) from `DetectResult`.
- NOTE-1 (Verifier): `GET /projects/:id/canvas` does not return `settings` (`ListCanvasServices` has its own `CanvasService` projection). Decision: not needed; the Settings tab reads the service from `GET /services`. Keep the canvas projection as is.

- [ ] **Step 1: Failing tests (harness).** Create by repo → `serviceType: "app"`, name `y` for `https://github.com/x/y.git`. Create by database → its type. Legacy type → 400 `service_type_retired`. Intruder project → 404. PATCH validates each bad field (table from Task 2) and clears with null. Detect: POST → 202, one `DetectRun` row and one `detect.requested` outbox row in the same tx; a second POST within 3 min returns the same id and no new event; GET of a `done` row → the result, of a `failed` row → `detect_failed` + hints, of a `queued` row older than 5 min → `detect_timeout`; `DetectWorkflow` in the Temporal test env writes the row (fake builder). Ownership (service or run of another user) → 404. Deployment responses include the new fields, and `buildInfo` has no absolute paths.
- [ ] **Step 2-4:** FAIL → implement → pass. **Step 5:** `scripts/compare-api.sh` (Plan 2) updated for the new fields. Real detect call against the `fastapi` fixture repo. `.claude/CLAUDE.md` "API Endpoints" lists the new routes.
- [ ] **Step 6:** Commit `feat(go): create services from a repo, edit settings and preview detection`.
- Task 5 review carry-forwards (2026-12-30): `Deployment.buildInfo` is NULL for legacy and pre-Task 5 builds; otherwise it is the `DetectResult` JSON or the trimmed last-resort `{builder, providers, hints}`. Only `builder` and `providers` are guaranteed: the API treats every other key as optional, or the last resort is changed to keep zero-valued lists and maps (`versions:{}`, `ignored:[]`, …); pick one before this task starts (STAFF-8). A failed deployment keeps its `builder` and `buildInfo` (`MarkBuilt` runs before the deploy phase; Verifier OBS-5): confirm that is what the API returns.
- Task 4 review carry-forwards (2026-12-30, STAFF-4): Detect error → DetectRun `{status: failed, code, hints}`: `ErrInvalidRoot` → `invalid_root_directory`; `ErrSymlinkEscape` → `invalid_build_source` (Task 5 message); other `gitsrc.ErrInvalid` → `invalid_build_source`; `RepoTooLarge` → `repo_too_large`; `ErrDetectFailed` → `detect_failed` + hints; a retryable error after the activity's retries → `detect_unavailable` (no cause); cancellation → `detect_timeout`. Every row tested in the Temporal test env. Timing: the detect activity's StartToClose ≥ clone bound + `RailpackPrepareTimeout` (+ a cold mise download); derive the workflow run timeout from it (or cap the detect clone, e.g. shallow + 60 s) and keep the API's stale/timeout window and the UI poll above it; or have config refuse a prepare timeout the detect budget can't hold. Origins come from `effective.origin` (STAFF-1). The `Detect` activity passes `DetectInput.ServiceID` and logs `detectRunId` on its own lines (adding a `DetectInput.DetectRunID` field is fine if Detect's own lines need it; STAFF-13).
- [ ] **Review gate** (Product; Security mandatory: detect run ownership, rate limit, outbox payload).

### Task 12: UI: New menu, detect card, Settings tab, build logs

**Files:**
- Create: `cp-ui/src/components/NewServiceMenu.tsx`, `DetectCard.tsx`, `ServiceSettingsTab.tsx`
- Modify: `cp-ui/src/components/CreateServiceModal.tsx` (replaced by the menu flow, or reduced to the repo form), `ServiceDetailsPanel.tsx` (tabs: Deployments, Variables, Settings, plus Connect for databases), `cp-ui/src/lib/api.ts` (`createService`, `updateSettings`, `detectService`), the deployment view (builder badge, warnings, hints, Build/Deploy log toggle), `LogViewer.tsx`, `ServiceNode.tsx`, `DeleteServiceDialog.tsx`, `lib/errors.ts`, `cp-ui/scripts/check-api-logic.ts`, `cp-ui/src/lib/serviceActions.ts` (`isManagedDb`), `DeploymentStageTracker.tsx` (`isManagedDbService`, a separate copy: replace both with one shared helper)

Task 0 notes (current UI):
- `ServiceDetailsPanel.tsx` already has four tabs, `activeTab: "deployments" | "logs" | "env" | "connection"`: "env" becomes Variables, and the existing "connection" tab (Plan 2 Task 17: the managed Redis/Mongo host and a filtered password reveal via `?reveal=true&keys=`) is the Connect tab. Settings is the new one; Logs stays.
- `lib/api.ts` exports only the generic `apiFetch` (plus session helpers); components call it directly. Add the typed wrappers there on top of `apiFetch` (`createService`, `updateSettings`, `startDetect`, `getDetect`). CTO-3 ruling: detect is async, so `apiFetch`'s 30 s `REQUEST_TIMEOUT_MS` stays; the DetectCard calls `startDetect`, then polls `getDetect` every 2 s, stops on `done`/`failed` or after 3 min (then shows `detect_timeout`), and stops polling on unmount. The polling loop is a pure helper with `check:logic` cases.
- Failed deployments (CTO-4 ruling, rest of PROD-F1): the Logs view of a `failed` deployment shows the last `[error]` line as its summary instead of an empty state, and `repo_unreachable`/`repo_host_forbidden` get texts in `lib/errors.ts`. Mark PROD-F1 done in `backlog.md` with the commit.
- `lib/errors.ts` maps API error codes to text (`humanizeApiError`): add `service_type_retired`, `invalid_settings`, `detect_failed`, `detect_timeout`, `invalid_root_directory`, `predeploy_failed`, `invalid_port_variable`. `LogViewer.tsx`'s `LogEntry["source"]` colour/label maps know only `stdout`/`stderr`/`system`: add `build` and `predeploy`. `ServiceNode.tsx` picks an icon by `serviceType` (falls back to the nodejs icon): add `app`, `image`, `postgres`, `mysql`. `DeleteServiceDialog.tsx` must treat every managed type (not just Redis/Mongo) as having data to keep or purge. `DeploymentStageTracker.tsx` is the existing deployment status view.
- Pure helpers (detect-card text, origin badges, settings diff) get cases in `cp-ui/scripts/check-api-logic.ts` (`npm run check:logic`, a CI step).
- Task 1 review carry-forwards:
  - PROD-2: `serviceActions.ts` `isManagedDb` (drives the tabs, the delete keep/erase choice and the redeploy branches in `ServiceDetailsPanel`) and `DeploymentStageTracker.tsx` `isManagedDbService` are hard-coded to Redis/Mongo. Replace both with one shared helper over all four DB types, with `check:logic` cases for each type. (`passwordEnvKey`/`buildConnectionUrl` are P2-5.)
  - PROD-3: the Settings tab does not offer a restart policy for managed DBs (they always run `unless-stopped`); it shows "Always (managed)" instead.
  - STAFF-2: the New menu offers *Docker image* and *Postgres*/*MySQL* only once the API accepts them (P2-7 / P2-4); until then they are hidden or disabled with "coming soon". `lib/errors.ts` gains `service_type_not_available` and `repo_url_required` (PROD-4).
  - STAFF-7 / SEC-2: the build, start and pre-deploy command fields carry the hint "Visible to project owners and stored in plain text. Keep secrets in Variables and use $VAR."
- Task 2 review carry-forwards:
  - STAFF-4: "Ignored keys are listed" and the config-file warnings ("NIXPACKS is treated as RAILPACK", the rootDirectory note) come from the detect result's `ignored` and `warnings` arrays (Task 4 `DetectResult`); show both on the detect card and in the Settings tab.
  - STAFF-1: clearing a text field sends `null` (the API also normalizes `""` to null).

Behaviour:
- **New** menu (Railway-like): *GitHub repo* (URL + branch), *Docker image* (Part 2), *Database* (Postgres, MySQL, Redis, MongoDB), *Empty service* (an app without a repo, deployable after a repo is set).
- Repo flow: after the URL is entered, call Detect and show the `DetectCard`: "Detected: Python 3.12 · FastAPI", install/build/start commands, the config file used, hints in amber, and a **Deploy** button. Failure: show the hints and a link to Settings.
- Settings tab sections:
  - *Source*: repo, branch, root directory.
  - *Build*: builder (Auto / Dockerfile / Railpack), build command, Dockerfile path.
  - *Deploy*: start command, pre-deploy command, healthcheck path + timeout, restart policy + retries, target port.
  - *Networking*: public URL, private domain (Part 2).
  - A field whose origin is a repo file is read-only, with a badge "set in railway.json". Ignored keys are listed. Save → `PATCH`, with the server's `field` errors shown inline.
- Deployment view: builder badge (Dockerfile / Railpack · node 22), warnings (port discovery, EXPOSE mismatch), live build logs by default while `building`, deploy logs after.
- Legacy services show a banner "Built with the old Node/Next/React builder. Switch to auto-detect" that calls `PATCH settings` + a type switch endpoint added in Task 13 (until then, hidden).

- [ ] **Step 1:** `npm run lint` and `npm run build` pass before the change (baseline).
- [ ] **Step 2:** Implement. **Step 3:** `npm run lint && npm run build && npm run check:logic` pass, and `npm audit --omit=dev --audit-level=high` reports 0 (CI's ui job).
- [ ] **Step 4: Product walk-through** (Verifier drives it in a browser): create from the `vite-spa` fixture, see the detect card, deploy, watch build logs, open the URL; change the start command, redeploy; add `railway.json` to a fixture and see the badge.
- [ ] **Step 5:** Commit `feat(ui): railway-style new-service flow, detect preview and settings`.
- Task 4 review carry-forward (2026-12-30): the DetectCard and the Settings origin badges read `effective.settings` / `effective.origin` (STAFF-1).
- Task 5 review carry-forwards (2026-12-30):
  - STAFF-8: the UI reads `buildInfo` with only `builder` and `providers` guaranteed (NULL for legacy and pre-Task 5 builds, the trimmed `{builder, providers, hints}` fallback otherwise possible); a failed deployment may still carry `builder`/`buildInfo` (OBS-5).
  - PROD-2: `humanizeApiError` matches the code prefix before `:` (`invalid_root_directory: …`), not the whole string; `worker_misconfigured` and `invalid_build_source` get texts.
  - PROD-1: if Task 7 did not reword the missing-Dockerfile hint, do it here (text in Task 7's carry-forwards).
  - Release note (Product, `docs/superpowers/release-note-plan4.md`, written at the Part 1 gate): the "Docker services now read config files in your repository, as Railway does" user text and the operator lines (dry run, stop old workers) are drafted in `review/plan4/task-5-product.md` ("Release-note text").
- [ ] **Review gate** (Product).

### Task 13: Convert existing services, remove the old generators, Part 1 gate

**Files:**
- Create: `cmd/migrate/convert.go` (+ test)
- Modify: `cmd/migrate/main.go` (its usage line lists `up|status|baseline` and `encrypt-env`; add `convert-services`), `internal/api/services.go` (`POST /services/:id/convert`), `internal/worker/build/builder.go`, `.claude/CLAUDE.md` ("Service Types" and "Auto-Generated Dockerfiles" describe the Node-era types)

Task 0 notes: `cmd/migrate` has no Temporal client and keeps none (CTO-3 ruling): `convert-services` creates a `DetectRun` + `detect.requested` outbox event per service (the same store calls as the API) and polls the rows, so it needs only Postgres plus a running Go worker. In the prod compose the `migrate` binary lives in the API image and runs as a one-shot service (`read_only`, `cap_drop: [ALL]`): `docker compose run --rm migrate convert-services …`; on the dev Mac `go run ./cmd/migrate convert-services`. `POST /services/:id/convert` takes `{detectRunId}`: a `done` run of that service, at most 1 h old (else 409 `detect_stale`), whose proposed settings are applied in one transaction; the UI banner runs a detect first and shows the card before Convert.
- Delete (after a successful conversion only): the JS generators in `internal/worker/build/dockerfile.go` and their tests, plus the legacy branches added in Tasks 5 and 8

**Interfaces:**
- `go run ./cmd/migrate convert-services --dry-run` (default) runs `DetectWorkflow` for every live service of type `nodejs`/`nextjs`/`react`/`docker` (sequentially, 3 min each) and prints a table: service id, name, old type, detected builder, providers, start command, proposed settings, problems. The proposed settings keep today's behaviour where Railpack differs:
  - `nodejs` / `nextjs` / `react` → `app` with `builder=auto`. Railpack serves SPAs itself and gets `PORT`, so `targetPort` stays unset. If detect fails, the service is **not converted** and is listed as a problem (generated Dockerfiles are never committed to user repos). The user fixes the repo or settings and runs the dry run again.
  - `docker` → `app` + `builder=dockerfile`.
- `--apply --ids a,b,c` (or `--all-clean`) converts only services whose dry run had no problems: sets `serviceType=app` plus the proposed settings, in one transaction per service. It prints what changed. No redeploy happens automatically.
- `POST /services/:id/convert` does the same for one owned service (the UI banner from Task 12).
- Task 2 review Security note: the proposed settings never put a user command (`buildCommand`, `startCommand`, `preDeployCommand`) into a generated Dockerfile, and the worker never writes a command string into a log line (commands may hold newlines or terminal escapes; the operator-run dry-run table may show them). Proposed settings go through `svcconfig.Normalize` and `svcconfig.Validate` before they are applied.

Runbook (needs the user's approval before `--apply`):
- [ ] **Step 1:** Unit tests for the proposal logic (table: react/vite → app; docker → app + dockerfile; detect failure → problem, not converted). Implement. Commit.
- [ ] **Step 2:** `pg_dump` backup to `~/cp-backups/pre-plan4-convert-<date>.dump`.
- [ ] **Step 3:** Dry run and paste the table into `review/plan4/task-13.md`. **Ask the user to approve the list.**
- [ ] **Step 4:** Apply the approved IDs. Redeploy each converted service through the API, and check its URL returns the same status and content type as before (record before/after with `curl -sI`).
- [ ] **Step 5:** Once every live service is converted (or the user accepts the leftovers), delete the generators and legacy branches. `go test -race ./...` passes. Commit `refactor(go): remove the old JS Dockerfile generators`.
- Task 4 review carry-forward (2026-12-30): the conversion dry run lists symlink-escape (`invalid_build_source`) failures as their own problem, so converted services are not silently blocked (STAFF-3).
- Task 5 review carry-forwards (2026-12-30):
  - Dry run (STAFF-1, PROD condition (e)): list `docker` services whose repo config file (a) selects Railpack/Nixpacks, (b) fails to parse or validate, or (c) sets a deploy key (`healthcheckPath`, `healthcheckTimeout`, `startCommand`, `preDeployCommand`, `restartPolicyType`/`restartPolicyMaxRetries`) that takes effect after Tasks 8 and 10, each with a problem-column note such as "railway.json sets deploy.healthcheckPath=/health: deploys now wait for it". A notice, not a block: the service is still convertible.
  - STAFF-6: move the legacy-branch builder tests (`gitSpec`, `TestBuildAndPushScrubsEveryReturnedError`, `TestBuildAndPushStopsOnBuildFailure`, `TestBuildAndPushHidesRepoCredentials`, …) to `app` (a Dockerfile in the fake clone) instead of deleting them with the legacy types: they are the only coverage of buildx-create, buildx-build and push failure scrubbing. Drop the legacy case from `UsesDetect`.
  - Never remove the `"build-info"` `GetVersion`, `legacyBuildResult` or `testdata/deploy_history.json` while the replay test covers Plan 1-era runs.
  - Release note: the Plan 4 release note (`docs/superpowers/release-note-plan4.md`, written at the Part 1 gate) takes the user and operator text drafted in `review/plan4/task-5-product.md`.
  - Part 1 gate (CTO SEC-1 ruling): the CTO's go/no-go confirms the "builder isolation" backlog item is still owned by "before first VM deploy", and the Verifier saw HMAC-prefixed cache IDs (32 hex, no service ID) in `docker buildx du --verbose`. The open Dockerfile-cache residual (Task 6 note) is listed.
- [ ] **Part 1 gate:** Security and Staff review the whole Part 1 diff. The Verifier deploys every fixture (express, nextjs, vite-spa, fastapi, gohttp, dockerfile, monorepo with `rootDirectory=apps/api`, ignores-port). Each reaches `deployed` with a working URL, live build logs and the right detect card, and ignores-port shows the warning. Then `go test -race ./...` (`internal/runtime` alone, in the background: it reports ok and then holds the run open for ~16 min, backlog OBS-1), `go vet`, golangci-lint, `gosec -quiet -exclude=G204 ./...`, govulncheck (brief's `perl alarm` wrapper), `scripts/e2e-temporal.sh` (with the new replay histories) and cp-ui lint/build/`check:logic`. A worker image build with Railpack plus `scripts/smoke-prod.sh` (isolated compose project, never the dev stack) proves the prod image, including a detect and a Railpack build inside the image with the baked mise and `/tmp` still `noexec` (CTO-1 ruling; the smoke reads the worker container's `/proc/mounts` and fails without `noexec` on `/tmp`, Task 3 review SEC-4). Product walks the checklist, and the CTO gives a go/no-go in `review/decisions.md`.

---

# Part 2: Railway-style data and networking

### Task 1 (P2-1): Shared variables and unique service slugs (migration `00006`)

**Files:** `migrations/00006_railway_data.sql`, `internal/store/projectvars.go` (+ test), `internal/store/services.go` (slug, rename), `internal/api/services.go` + `server.go` (`PATCH /services/{id}`), `cp-ui` Settings tab (name field), `internal/db/migrate_integration_test.go` (`TestMigration00006RailwayData`)

- `ProjectVariable("id", "projectId" FK cascade, "key", "value" encrypted, "createdAt", UNIQUE(projectId,key))`. Values use the `enc:v1:` format from `secrets.Box`; `cmd/migrate encrypt-env` only scans `EnvVar`, which is fine because project variables are encrypted from their first write.
- `Service."slug" TEXT`: backfilled from `name` (lowercase, `[a-z0-9-]`, ≤ 40, trimmed `-`, empty → `svc`). Duplicates in a project get `-2`, `-3`, and so on, ordered by `createdAt`. Then `NOT NULL` and a partial unique index `(projectId, slug) WHERE "deletedAt" IS NULL`. Renaming a service recomputes the slug, and a clash returns 409 `name_taken`. CTO-5 ruling: renames go through a new `PATCH /services/:id` with body `{name}` only (not the settings PATCH: a name is not a build setting and has its own 409), owner-checked (404), name validated by `cleanName`; the slug is recomputed in the same transaction; the Settings tab gets a name field that says the private domain changes on the next deploy (P2-3). Tests: rename → new slug; clash → 409 `name_taken`; intruder → 404. `CreateService` computes the slug for new services (and a clash on create also answers 409 `name_taken`).
- Store: `SetProjectVar`, `DeleteProjectVar`, `ProjectVarMap` (encrypted values), `ListProjectVarsForOwner` (masked).
- Tests: backfill with duplicates and unicode names; the unique index ignores soft-deleted services; encrypted round trip. Commit. **Review gate.**

### Task 2 (P2-2): System variables

**Files:** `internal/workflows/vars.go` (+ test), `activities.go`, `internal/api/services.go` (env key validation in `setServiceEnv`, next to the `ReservedEnvKey` check that answers `reserved_env_var`)

- `SystemVars(job, publicURL, privateDomain) map[string]string`: `INFRAPILOT_SERVICE_ID`, `INFRAPILOT_SERVICE_NAME`, `INFRAPILOT_PROJECT_ID`, `INFRAPILOT_DEPLOYMENT_ID`, `INFRAPILOT_GIT_COMMIT_SHA`, `INFRAPILOT_GIT_BRANCH`, `INFRAPILOT_PUBLIC_DOMAIN`, `INFRAPILOT_PRIVATE_DOMAIN`. They're set at run time and build time and override user values. The API rejects user keys with the `INFRAPILOT_` prefix (400 `reserved_variable`).
- Tests: every var present; a user `INFRAPILOT_X` is rejected by the API; a Node-era row with the prefix is overridden at run time. Commit. **Review gate.**

### Task 3 (P2-3): Private networking

**Files:** `internal/workflows/{names.go,activities.go}` (+ tests), `internal/runtime/docker.go` (alias validation)

- `PrivateDomain(slug) = slug + ".internal"`, added to `RunSpec.Aliases` next to `svc-<id>` for every service, managed DBs included. Validated as DNS labels (`checkName`-style). It takes effect on the next deploy after a rename (documented in the UI).
- Integration test (real Docker, background): two containers on one project network; `wget http://api.internal:8080` from the other succeeds; a different project's network can't resolve it. Commit. **Review gate.**

### Task 4 (P2-4): Managed Postgres and MySQL

**Files:** `internal/workflows/names.go` (`Managed`), `activities.go` (health by command), `internal/store/models.go` (`PostgresPasswordEnv`, `MySQLPasswordEnv` next to `RedisPasswordEnv`/`MongoPasswordEnv`, and `ReservedEnvKey` cases so the env API refuses to write or delete them), `internal/runtime/docker_managed_integration_test.go`

- Task 0: `EnsureCredentials` and `RunContainer`'s "never start a managed DB without auth" guard key off `Managed[job.ServiceType].PasswordEnv`, so they cover the new types once the map entries exist. `EnsureVolume`'s legacy copy is Redis-only and `LEGACY_VOLUME_ROOT=off` in prod; nothing to add there. Part 1 Task 1 already switched `deleteService`'s purge check to `IsManaged`.

- `postgres`: image `postgres:16`, port 5432, `PasswordEnv: "POSTGRES_PASSWORD"`, env `POSTGRES_USER=postgres`, `POSTGRES_DB=app`. `DataDir: "/var/lib/postgresql/data"`, `PGDATA=/var/lib/postgresql/data/pgdata` (so the volume root's lost+found doesn't break initdb), and caps verified against the real image (start from `CHOWN, SETUID, SETGID, DAC_READ_SEARCH, FOWNER` and remove what the test proves unneeded).
- `mysql`: image `mysql:8.4`, port 3306, `PasswordEnv: "MYSQL_ROOT_PASSWORD"`, env `MYSQL_DATABASE=app`, `DataDir: "/var/lib/mysql"`, caps verified the same way.
- Health: the TCP probe as today, plus `ManagedImage.ReadyCmd` (`pg_isready -U postgres`, `mysqladmin ping -h 127.0.0.1 -p"$MYSQL_ROOT_PASSWORD"` via `sh -c` so the password stays in-container) run with `docker exec` until it succeeds.
- Integration tests (the method Plan 1 Task 23 used for Mongo): start, write a row, restart the container, the row survives; no anonymous volumes (`docker volume ls` diff); the password is required (an unauthenticated connection is refused). Commit. **Review gate.**
- Task 1 review carry-forwards:
  - SEC-1: the `postgres`/`mysql` cases of `store.ReservedEnvKey` (`POSTGRES_PASSWORD`, `MYSQL_ROOT_PASSWORD`) land in the same commit as their `Managed` entries, so the env API never accepts a write to them while the worker would use it. `EnsureCredentials` keeps any non-empty existing password. Pre-existing owner-set value: `POST /services` refused these types until this task (STAFF-2), so the API could not create one, but a row written another way could hold one. Rule: for `postgres`/`mysql`, `EnsureCredentials` replaces a password key when the service has no deployment that ever reached `deployed` (the volume holds no data initialized with it yet), logging a WARN without the value; once a deployment has been `deployed` the stored value is kept (it initialized the data). Test both.
  - STAFF-2 / PROD-1: remove `postgres` and `mysql` from `createAvailable` (`internal/api/services.go`) in this task, with an API test that both are now created.

### Task 5 (P2-5): Published database variables and the Connect tab

**Files:** `internal/workflows/vars.go`, `internal/api/services.go` (`GET /services/:id/connect`), `cp-ui/src/components/ServiceDetailsPanel.tsx`

- `PublishedVars(svc, password) map[string]string`, computed (never stored), host = the private domain:
  - Postgres: `DATABASE_URL=postgresql://postgres:<pw>@<slug>.internal:5432/app`, `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`, `PGDATABASE`.
  - MySQL: `MYSQL_URL=mysql://root:<pw>@<slug>.internal:3306/app`, `MYSQLHOST`, `MYSQLPORT`, `MYSQLUSER`, `MYSQLPASSWORD`, `MYSQLDATABASE`.
  - Redis: `REDIS_URL=redis://default:<pw>@<slug>.internal:6379`, `REDISHOST`, `REDISPORT`, `REDISPASSWORD`.
  - Mongo: `MONGO_URL=mongodb://admin:<pw>@<slug>.internal:27017`, `MONGOHOST`, `MONGOPORT`, `MONGOUSER`, `MONGOPASSWORD`.
  - Passwords are URL-escaped in URLs.
- `GET /services/:id/connect` (owner only) returns them masked; `?reveal=true` returns plaintext (Plan 2's env reveal rule, including the audit log line `getServiceEnv` writes: no keys, no values). When `EXPOSE_MANAGED_PORTS` is on, it also returns a localhost URL with the published port.
- UI Connect tab: extends the existing "connection" tab of `ServiceDetailsPanel.tsx` (today: host plus a filtered password reveal through `GET /services/:id/env?reveal=true&keys=<passwordKey>`), with the variables, copy buttons and a `psql`/`mysql`/`redis-cli`/`mongosh` command. The Redis URL form `redis://default:<pw>@` is the one the Plan 2 cutover verification proved (`redis://:<pw>@` gives WRONGPASS on redis-cli 7.4).
- Tests: URL escaping of a password with `@:/?#`; masked vs revealed; 404 for intruders. Commit. **Review gate** (Product).
- Task 1 review PROD-2: `cp-ui/src/lib/serviceActions.ts` `passwordEnvKey` and `buildConnectionUrl` fall back to Redis's key and URL form for postgres/mysql. Extend them for the new types or replace them with `GET /services/:id/connect`; `check:logic` cases per type.

### Task 6 (P2-6): Reference variables and canvas suggestions

**Files:** `internal/workflows/vars.go` (resolver) (+ test), `activities.go` (`RunContainer`, `BuildImage`, `PreDeploy` use the resolved env), `internal/api/canvas.go` (suggestions), `cp-ui/src/components/VariablesTab.tsx`, the canvas connect handler in `cp-ui`

- Syntax: `${{<slug>.<VAR>}}` and `${{shared.<VAR>}}`, with optional spaces inside the braces. Multiple references per value and literal text around them are allowed (`postgres://${{db.PGUSER}}@...`).
- Resolution happens inside the activity: own vars → system vars → for each reference, the target service in the **same project** (by slug, live), whose value comes from its user vars, published vars or system vars, plus shared vars. One level only: a referenced value that itself contains `${{` is used literally, with a warning. An unknown service or variable → non-retryable `unknown_reference: <KEY> -> <slug>.<VAR>` before the image pull (Review Focus 5). Values never leave the activity.
- Canvas: `POST /services/connections` (the route Plan 2 kept; `createConnection` in `internal/api/canvas.go` returns the connection object today) from an app to a database responds with the connection plus `suggestions: [{key: "DATABASE_URL", value: "${{db.DATABASE_URL}}"}]` (an added field; `[]` when there is nothing to suggest). The UI (`ProjectCanvasPage.tsx`'s connect handler) shows "Add DATABASE_URL to api?" and one click sets it.
- Variables tab: a table plus a raw `.env` editor (Railway has one), `${{` autocomplete over slugs and their variable names, and a shared-variables screen at the project level.
- Tests: resolution table (simple, multiple, spaces, shared, unknown service, unknown var, cross-project slug → unknown, nested reference → literal + warning, a deleted service → unknown); the sentinel is never in errors; suggestions per DB type. Commit. **Review gate** (Product, Security).

### Task 7 (P2-7): Image services and the Part 2 gate

**Files:** `internal/workflows/{deploy.go,activities.go}`, `internal/runtime/docker.go`, UI New menu → Docker image

- `image` services skip the build. `RunContainer` uses `Service.image` (validated with `checkImage`, registry and tag allowed, digest allowed), with the same PORT, discovery, health, restart and pre-deploy handling. `GetVersion("image-service", …)`. A private registry is out of scope (later plan). Task 0: `deploy()` skips the build today when `IsManaged` or `job.Image != nil`, and `deployService` picks `EventBuildRequested` unless `IsManaged`; an `image` service needs `EventDeployRequested` and a `commitSha` that `gitsrc.ValidRef` accepts (managed services use `latest`). Running tag-addressed public images overlaps backlog "P3 Task 2 SEC-2 registry image swap (run by digest)", owner "before multi-host".
- Tests: the workflow skips the build activities for `image`; an invalid image → 400 at create and non-retryable at deploy; real run of `nginx:alpine` with `targetPort=80`, and `traefik/whoami` without a target port (discovery finds its port).
- Task 1 review STAFF-2 / PROD-1: remove `image` from `createAvailable` (`internal/api/services.go`) in this task, with an API test.
- **Part 2 gate:** an app with `DATABASE_URL=${{db.DATABASE_URL}}` connects to managed Postgres and reads a row; the same against MySQL; an image service; two apps where one calls the other at `http://<slug>.internal:<port>`; shared variables visible in both. Then `go test -race ./...`, gosec, govulncheck, `scripts/e2e-temporal.sh` with the new replay histories, and cp-ui lint/build/`check:logic`. Security and Staff review the whole Part 2 diff, Product walks the checklist, and the CTO gives a go/no-go. User approval before the dev stack runs it.

---

## Self-review notes (for the executor)

- Type names used across tasks: `store.ServiceSettings`, `svcconfig.Effective`, `svcconfig.RepoConfig`, `build.DetectInput`, `build.DetectResult`, `build.BuildResult`, `build.LogSink`, `runtime.EnvRunner`, `runtime.StreamRunner`, `Docker.ListeningPorts`, `Docker.HTTPProbe`, `Docker.RunOnce`, `workflows.WaitResult`, `workflows.SystemVars`, `workflows.PublishedVars`. Keep them; rename only through the CTO. Task 0 added only plumbing names, no new types: `store.Job.Providers`, `testutil.Call.Env`, `build.Builder.{RailpackBin, RailpackFrontend, PrepareTimeout}`, `MarkBuiltInput.{Builder, Info}`, `store.{PostgresPasswordEnv, MySQLPasswordEnv}`. The CTO rulings (2026-12-29) added: `store.DetectRun` and its store calls, `store.EventDetectRequested`, `build.RailpackMiseVersion`, `DetectResult.RailpackConfig`, `runtime.baseEnv`, `prepareDenied`, `gitsrc.{ForbiddenAddr, ResolveRepoHost, LiteralHostForbidden, ErrHostForbidden}`, `preDeployOptions`. The Task 2 review added `svcconfig.Normalize`, `svcconfig.FieldRootDirectory`, `DetectResult.{Ignored, Warnings}` and `BuildOutput.{Providers, Settings}` (STAFF-R2-1). The 2026-12-30 SEC-1 ruling added `secrets.DeriveKey`, `build.CacheKey` and `build.Builder.CacheKeySecret`.
- Every workflow-shape change uses `workflow.GetVersion` and adds a replay history. Plan 1's replay test must keep passing.
- One open choice is left to the integration tests: the final capability sets for Postgres and MySQL (Part 2 Task 4). The Engineer records the result in the task file.
