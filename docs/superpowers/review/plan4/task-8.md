# Plan 4 Task 8: `PORT` injection and target port

**Gate: PASSED 2026-12-30.**
- Code: `408200a` (squashed into `9b081a0`), `a1d4113` (squashed into `9b081a0`), then fix round 1 (`511cf88` (squashed into `9b081a0`)..`fd89de1` (squashed into `9b081a0`)).
- Reviews:
  - Security `0c576a4` (squashed into `9b081a0`): 2 low, both fixed.
  - Staff `2f889de` (squashed into `9b081a0`): APPROVE. Its medium STAFF-1 is carried to Tasks 10 and 11.
  - Verifier `2d98502` (squashed into `9b081a0`): PASS, 7/7 mutations caught. Real check comparing a worker built before Task 8 with one built after: legacy behaviour unchanged, owner `PORT=9000` honoured, `PORT=abc` fails non-retryable and the value is never echoed.
  - Product `47679b7` (squashed into `9b081a0`): changes requested (warning wording), done in `511cf88` (squashed into `9b081a0`).
- Fix round 1 holds only low-risk changes (wording, the port parse rule, a range check, a comment, tests) and was not re-reviewed. The Engineer reports race tests, vet, lint and gosec clean.
- Open:
  - A leading-zero port (`083`) is accepted as 83, as before this task.
  - STAFF-4: drop `DetectContainerPort` in Task 13.

Engineer record. Review gate: Product (behaviour for new services), plus Security/Staff/Verifier as usual.

## Sub-part 1: deployment warnings capped (Task 1 review SEC-4)

Commit `408200a` (squashed into `9b081a0`) `feat(go): cap, truncate and dedupe deployment warnings`.

- `store.MaxDeploymentWarnings = 20`, `store.MaxDeploymentWarningChars = 500`.
- `AddDeploymentWarning` is one statement: a data-modifying CTE appends `left(msg, 500)` only while `jsonb_array_length("warnings") < 20` **and the same text is not already present**, then `SELECT EXISTS` on the row. A missing deployment is `ErrNotFound`; a full or duplicate append is `nil` (nothing changes, `updatedAt` untouched). Postgres `left()` counts characters, so a multi-byte message is cut on a character boundary.
- Deviation (additive): the dedupe is not in the plan text. `RunContainer` (the first caller) has 3 attempts (`runOptions`); without it a retried run would store the same warning up to three times.
- Test: `TestAddDeploymentWarningCapTruncateDedupe` (600 x `é` → 500 characters; a repeat is dropped; 30 more → exactly 20, the 20th is `n17`; missing row → `ErrNotFound`). The existing `TestAddDeploymentWarning` (quotes/backslash, JSON `["a","b"]`) still passes.

## Sub-part 2: `PORT` injection and target port

Commit `a1d4113` (squashed into `9b081a0`) `feat(go): inject PORT and honour the target port`.

### Changes

- `internal/workflows/activities.go`, `RunContainer` non-managed branch:
  - `app`/`image` (everything that is not `store.IsLegacyBuildType`): `port = job.Settings.TargetPort ?? owner PORT ?? DefaultAppPort (8080)` (`appContainerPort`). The env gets `PORT=<port>` underneath the owner's env, so an owner `PORT` stays as set. `spec.ContainerPort = port`, so `WaitHealthy`, `SwitchRoute` and `MarkDeployed` (all fed from `RunResult.ContainerPort`) use it.
  - Owner `PORT` parsing (`parsePort`): ASCII digits only, at most 5, value 1..65535. Anything else (`abc`, `0`, `65536`, empty, ` 80`, `+80`, `80.0`, `-1`, 20 digits) is non-retryable `invalid_port_variable: the PORT variable must be a whole number from 1 to 65535` (type `InvalidPortVariable`), raised before the pull and without the value. It is checked only when no target port is set (the plan's `??` chain).
  - Exposed-port warning (`warnExposedPort`): only without a target port, after the pull; `ExposedPorts` lists the image's EXPOSE; exactly one port that differs from `port` → `AddDeploymentWarning("Image exposes <e> but the app was told PORT=<port>.")`. Inspect or store errors are logged (WARN, deployment ID only) and never fail the deploy.
  - `NODE_ENV=production` only for legacy types or when `job.Providers` contains `node`.
  - Legacy types (`docker`, `nodejs`, `nextjs`, `react`): unchanged (lowest EXPOSE via `DetectContainerPort`, else `DEFAULT_CONTAINER_PORT`; no `PORT`; `NODE_ENV=production`; `targetPort` ignored).
  - `workflows.DefaultAppPort = 8080`.
- `internal/runtime/docker.go`: `(Docker) ExposedPorts(ctx, image) ([]int, error)` (sorted, deduplicated, so `80/tcp`+`80/udp` is one port); `DetectContainerPort` now returns its first element (same result as before: the lowest). `ContainerRuntime` gains `ExposedPorts`.
- `.claude/CLAUDE.md`: container-port rule, warning cap, `DEFAULT_CONTAINER_PORT` scope.

### Determinism / replay

No workflow code changed. `RunInput`, `RunResult` and every other activity input/output are unchanged (the new behaviour reads `RunInput.Job.Settings`/`.Providers`, which Task 5 already carries). The warning is written inside the `RunContainer` activity. So no `GetVersion` change ID and no new history file; `TestDeployWorkflowReplay` (both existing histories) passes. A run that straddles the upgrade simply gets the new `RunContainer` behaviour on its next `RunContainer` attempt (activities are not replayed).

### Deviations

1. Dedupe in `AddDeploymentWarning` (sub-part 1).
2. "A different single port": implemented with a new `ExposedPorts` runtime method, because `DetectContainerPort` returns only the lowest port and cannot tell one EXPOSE from several. `DetectContainerPort` is still called for legacy types.
3. `NODE_ENV` for legacy types: kept for all four legacy types, `docker` included (the plan says "legacy JS types"). Conservative: existing services do not change on their next deploy ("Legacy types keep today's behaviour"). Needs CTO/Product (below).
4. Plan Step 1 asks for the env *file* of the real `RunContainer`; the test asserts `RunSpec.Env` from the fake runtime (what `Docker.Run` writes to the env file, `writeEnvFile(s.Env)`, covered by `runtime` tests). The real check below shows the container env.

### Tests

- `TestRunContainerPort` (15 rows): app default → `PORT=8080`/8080; target 3000 → 3000; owner `PORT=5000` → 5000, env unchanged; target beats owner PORT (port 3000, env keeps 5000); node build → `NODE_ENV`; python build → none; EXPOSE 80 → warning; EXPOSE 80 + owner PORT 5000 → warning names 5000; EXPOSE 8080 → none; EXPOSE 80+443 → none; target port silences the warning; legacy react EXPOSE 80 with a target port set → 80, no `PORT`, `NODE_ENV`; legacy nodejs no EXPOSE → 3080; legacy docker → `NODE_ENV` kept; legacy keeps `PORT=abc` untouched.
- `TestRunContainerPortWarningOnceOnRetry`: two `RunContainer` calls → one warning.
- `TestRunContainerInvalidPortVariable`: 9 bad values → `InvalidPortVariable`, non-retryable, message without the value, no docker call.
- `TestDeployNodeEnvFollowsBuildProviders` (Temporal test env, real `RunContainer` + fake runtime, real Postgres): `LoadJob` providers `[]`, `BuildImage` `["node"]`/`["python"]` → the `RunContainer` input carries them; node → `NODE_ENV=production`, python → none; both `PORT=8080`, port `DefaultAppPort`.
- `runtime`: `TestParseExposedPortsPicksLowest` (now the sorted, deduped list), `TestDetectContainerPortAndPull` (+ `ExposedPorts`), option-injection row `exposed ports` (`-f` refused).

Commands (from `control-plane-go/`, each in the background):
```
go test -race -count=1 ./internal/store/      ok  infrapilot/internal/store      4.059s
go test -race -count=1 ./internal/runtime/    ok  infrapilot/internal/runtime    71.839s
go test -race -count=1 ./internal/workflows/  ok  infrapilot/internal/workflows  6.922s
go test -count=1 ./cmd/worker/                ok  infrapilot/cmd/worker          0.588s
go vet ./...                                  exit 0
golangci-lint run ./internal/workflows/... ./internal/runtime/... ./internal/store/...   0 issues.
gosec -quiet -exclude=G204 (same packages)    exit 0, no output
```

### Real check (throwaway stack)

Scratch script modelled on `scripts/smoke-worker.sh` and `task-5-verifier.md`: compose project `t8pt` (postgres:16, redis, clickhouse, nginx, temporal dev, registry:2 on `127.0.0.1:43001`), loopback ports 43001–43510, tmpfs data, scratch `.env` (`APP_ENV=development`, `BUILDER_NAME=t8ptbuilder`, `REGISTRY_HOST=localhost:43001`, `HEALTH_TIMEOUT_SECONDS=60`), `migrate up` on the throwaway Postgres only, worker binary from `a1d4113` (squashed into `9b081a0`) under `env -i`. Three `app` services seeded by SQL, one deployment + `deploy.requested` outbox event each, no service env.

| | Service | Result |
|---|---|---|
| D1 | fastapi fixture (Railpack, python), no PORT, no target port | `deployed`, builder `railpack`, `containerPort` 8080, warnings `[]`; container env `PORT=8080`, no `NODE_ENV`, `ExposedPorts=null`; log `Uvicorn running on http://0.0.0.0:8080`; HTTP 200 through nginx. **Closes Task 5 OBS-1.** |
| D2 | `docker/welcome-to-docker` (Dockerfile, `EXPOSE 3000`, `serve`), no target port | `deployed`, builder `dockerfile`, port 8080, warnings `["Image exposes 3000 but the app was told PORT=8080."]`; env `PORT=8080`; `serve` honours `PORT` (`Accepting connections at http://localhost:8080`); HTTP 200 |
| D3 | same repo, `targetPort = 3000` | `deployed`, port 3000, warnings `[]`; env `PORT=3000`; HTTP 200 |

Secrets (Postgres password, encryption key) in the worker log: 0. Cleanup: the trap removed the worker, the app containers, the compose project with its volumes, `cp-proj-<id>`, `t8pt_default`, `t8ptbuilder` and its state volume, the `localhost:43001/*` images and the temp dir. `docker ps -a`, volume (71), network (11) and image counts and `docker buildx ls` before vs after: identical apart from a testcontainers reaper of this session's own test run, gone on its own; `cp_*` containers and `cp-builder` untouched.

Observations:
- OBS-A (Product): D2 shows the warning while the app works, because `serve` reads `PORT`. The text is accurate (it says what the image declares and what the app was told) but reads like an error. Task 9's discovery and Task 12's UI wording may want "…; if the app does not answer, set a target port in Settings."
- OBS-B (pre-existing, not Task 8): two first builds at once race on `docker buildx create` for the same new builder (`existing instance for "t8ptbuilder" but no append mode`); attempt 1 of one `BuildImage` failed and the retry succeeded. Only the first build on a fresh builder can hit it.
- OBS-C: Dockerfile builds of Node apps (providers `[]`) no longer get `NODE_ENV=production` (D2/D3). Plan-intended: the Dockerfile sets its own env.
- OBS-2 of Task 5 (probe failure text): not touched; Task 9 owns it.

## Needs CTO / Product

1. Legacy `docker` type keeps `NODE_ENV=production` (deviation 3). The alternative (plan wording "legacy JS types") would change existing `docker` services on their next deploy.
2. Legacy types ignore `targetPort`. Task 11 exposes the setting on every repo service; until Task 13 converts them, a legacy service's target port would silently do nothing. Either hide/refuse it for legacy types in Task 11 or honour it now.
3. With a target port set, an invalid owner `PORT` is passed through unchecked (plan's `??` chain). Refusing any invalid `PORT` for app/image would be stricter.
4. Warning wording when the app does honour `PORT` (OBS-A).

## Fix round 1

Reviews: Product `47679b7` (squashed into `9b081a0`) (CHANGES REQUESTED: PROD-1), Security `0c576a4` (squashed into `9b081a0`) (2 low), Staff `2f889de` (squashed into `9b081a0`) (APPROVE, 1 medium carry-forward, 5 low). Verifier still running at the time of this round.

| Finding | Commit | Change |
|---|---|---|
| PROD-1 + STAFF-5 | `511cf88` (squashed into `9b081a0`) | Warning text is now exactly Product's: `Image declares port <e> (EXPOSE); the app was given PORT=<p>. This is fine if the app reads PORT. If it does not answer, set Target port to <e> in Settings.` Changed in `warnExposedPort`, the `TestRunContainerPort` rows, `TestRunContainerPortWarningOnceOnRetry` and `.claude/CLAUDE.md` in one commit. Still ports and fixed words only (~150 characters). |
| SEC-1 | `d3f1e59` (squashed into `9b081a0`) | `parseExposedPorts` keeps only keys that pass the new shared `runtime.ParsePort` (ASCII digits, at most 5, 1..65535); the workflows package's private `parsePort` is gone and `appContainerPort` uses `runtime.ParsePort`, so EXPOSE keys and the `PORT` variable follow one rule. Tests: `TestParseExposedPortsPicksLowest` gains `-5`, `0`, `70000`, `+81`, ` 82` (ignored), `083` (83) and an all-bad map (error); new `TestParsePort`. |
| SEC-2 | `966e433` (squashed into `9b081a0`) | `appContainerPort` range-checks the target port at use: outside 1..65535 → non-retryable `invalid_target_port: the target port must be from 1 to 65535` (type `InvalidTargetPort`), before any docker call. Test `TestRunContainerInvalidTargetPort` (0, -1, 65536, 70000). |
| STAFF-2 | `97298e8` (squashed into `9b081a0`) | `warnExposedPort` comment now says an image without EXPOSE or a failed inspect records nothing and only a failed store write is logged; it takes the job, and the WARN carries `deploymentId` and `serviceId`. |
| STAFF-3 | `b3e854f` (squashed into `9b081a0`) | Each `TestRunContainerPort` row asserts `ExposedPorts` ran iff app/image without a target port, and `DetectContainerPort` ran iff legacy. Mutation check: forcing the warning path with a target port set fails the three target-port rows (`ExposedPorts called=true`); reverted. |
| STAFF-4 | (none) | Optional nit, left for Task 13 (which deletes the legacy branch and `DetectContainerPort` with it). |
| Carry-forwards | `e3e1bd3` (squashed into `9b081a0`) | Plan text: Task 10 gets STAFF-1 (b) (one fixed-text `[error]` line for non-retryable deploy-phase failures: `invalid_port_variable`, `invalid_target_port`, `InvalidSpec`, `predeploy_failed`) and STAFF-6 (PreDeploy shares RunContainer's env/port helper and fails `invalid_port_variable` before the command). Task 11 gets PROD-3/STAFF-1 (a) (`POST /services/:id/env` refuses a bad `PORT` for app/image with 400 `invalid_port_variable`, via `runtime.ParsePort`) and Product D4 (non-null `targetPort` on a legacy type → 400 `invalid_settings`, field `targetPort`; `null` always allowed). Task 12 gets PROD-4 by reference to `task-8-product.md`. Task 13 gets PROD-2 (dry run proposes `targetPort` from a `docker` service's single EXPOSE port, and says `NODE_ENV` is no longer set). |

Needs-CTO 1-4 from sub-part 2 are settled as Product and Staff agreed (Product D2-D5, Staff "Needs-CTO opinions"):
1. Legacy `docker` keeps `NODE_ENV=production`; the change comes with conversion (Task 13, PROD-2).
2. Legacy types ignore `targetPort` in the worker; Task 11 refuses a non-null value for them (D4).
3. An invalid owner `PORT` with a target port set is accepted as built (no security impact, per Security); Task 11's save-time check (PROD-3) covers new values.
4. Warning reworded in this round (PROD-1).

Checks after the round (from `control-plane-go/`, in the background):
```
go test -race -count=1 ./internal/runtime/    ok  infrapilot/internal/runtime    70.227s
go test -race -count=1 ./internal/workflows/  ok  infrapilot/internal/workflows  6.777s
go vet ./...                                  exit 0
golangci-lint run ./internal/workflows/... ./internal/runtime/...   0 issues.
gosec -quiet -exclude=G204 (same packages)    exit 0, no output
```
No workflow code or activity input/output changed in this round either (no replay impact).
