# Plan 4 Task 5: Security review

**Verdict: FINDINGS (1 high, 0 medium, 3 low).** The code matches the Task 5 text and its Task 4 carry-forwards. The argv, the decrypted `BuildEnv`, `buildInfo` and the error mapping are sound. One design-level hole remains: the plan's `cache-key=<serviceId>` does not isolate tenants on the shared `cp-builder` (SEC-1). The plan specified that value and the engineer followed it, so the fix needs an orchestrator/CTO ruling. SEC-1 must be closed before more than one tenant builds on a worker. It does not block a single-user dev stack.

Range: `e2ed00e..0f507bf` (squashed into 746db18, 07e267b) (`c058e80` (squashed into `07e267b`) Task 4 R2 fixes, `0f507bf` (squashed into `07e267b`) Railpack build).

## Tool runs (from `control-plane-go/`)

- `go test -race -count=1 ./internal/worker/build/`: `ok infrapilot/internal/worker/build 2.442s`.
- `go test -race -count=1 -p 2 ./internal/workflows/`: `ok infrapilot/internal/workflows 6.128s`. With `-v`: no FAIL. The 9 `TestE2E*` tests skip because they are env-gated (real Temporal/Docker; `scripts/e2e-temporal.sh` is Step 5). `TestDeployWorkflowReplay`, `TestLegacyBuildResultDecodes` and `TestMarkBuiltLegacyStoresNull` pass.
- `govulncheck ./...`: `No vulnerabilities found.` (exit 0).
- `gosec -quiet ./internal/worker/build/... ./internal/workflows/... ./internal/config/... ./cmd/worker/...`: no output (clean).
- `gitleaks detect --log-opts=e2ed00e..0f507bf` (squashed into 746db18, 07e267b): `2 commits scanned ... no leaks found`.
- `cp-ui/package.json` is unchanged, so `npm audit` was not run.

## Checked and fine

- **buildx argv** (`builder.go:476-489`). Values never appear as standalone options. `-f` for the dockerfile builder is `filepath.Join(ContextDir, Dockerfile)`, and `ContextDir` is absolute (`filepath.Abs` in Detect). The Dockerfile path is refused when it contains `..`, a leading `/`, a `-` element or a control character (`svcconfig.relPath`). It is also `Lstat`ed as a regular file through `ctxRoot` (os.Root), so an escape becomes `fileMissing`. The plan path is `<WorkDir>/detect/railpack-plan.json`, outside the clone (Detect refuses a work dir inside the repo). The frontend comes from `cfg.RailpackFrontend()`, which is the constant image plus a `RAILPACK_VERSION` that matches `^\d+\.\d+\.\d+$`; nothing comes from the repo. `-t` is checked by `ValidImageTag`. `cache-key` is a generated ID. When the frontend is empty the build fails closed with `ErrWorkerMisconfigured`.
- **Decrypted `BuildEnv`**. It is decrypted only for Detect types (`activities.go:229-236`). It stays in activity memory, is used only by Detect's scrubber (`railpack.go:64-70`), and never reaches an argv, a log line, an activity input or result, or heartbeat details. `BuildInput` still carries only the deployment ID. The `decryptedEnv` error names the key, not the value (as before).
- **buildInfo** (`buildinfo.go`). It is the `DetectResult` JSON, and `ContextDir` and `PlanPath` are `json:"-"`. Hints, ignored and warnings are scrubbed of env values, worker paths, the token and URL credentials. The 64 KiB cap first drops hints, then versions, then keeps only the builder and providers; when even that is too large, it returns an error, never truncated JSON. The sentinel test (`builder_detect_test.go:252-290`) feeds a variable value and the work dir through Railpack's info file and checks both the info JSON and the runner calls. A legacy build returns nil, which is stored as NULL, and a JSON `null` also becomes NULL.
- **Error mapping** (`activities.go:266-303`). The order is correct (`ErrSymlinkEscape` → `ErrInvalidRoot` → `gitsrc.ErrInvalid`). Every non-retryable error has a nil cause. The `invalid_root_directory` detail is either Detect's fixed sentence or a `svcconfig` `FieldError.Reason`. Every `Reason` is a constant format string with no value, so no path is included. `detect_failed` carries the scrubbed hints joined with `\n`. `worker_misconfigured` carries no detail.
- **Dangling `..` link** (`builder.go:178-190`, `hasDotDot`). It is refused when `root.Stat` reports not-exist and the target has a `..` element, split on `/` or `\` (`..foo` is not refused). A link that resolves has every component present, so `..` cannot be re-pointed later. Only the legacy branch writes into the clone after the walk (`writeDockerfile`, `O_EXCL` through os.Root, a regular file). A regular file cannot act as a directory, and every dangling target with `..` is already refused, so that write cannot create an escape. The Detect branch writes nothing into the clone. BuildKit copies the context into the builder, so a build step cannot change the host clone.
- **`docker` type through Detect** (`detectInput`, `builder.go:456-467`). The dashboard builder is forced to `dockerfile`, but the repo config file still wins, so a `docker` repo with `railway.json` `builder: RAILPACK` runs `railpack prepare` on the worker. This matches the plan ("docker behaves like app with builder=dockerfile"). The same guards apply as for `app`: walk, symlink guard, CTO-2 env exclusions, scrubber. Behaviour change for users: a symlinked root `Dockerfile` that the old path built now fails with `detect_failed` ("not a regular file"). That change is safer. Docker builds now also decrypt env, so a bad `ENV_ENCRYPTION_KEY` now fails `docker` builds (retryable, with no value in the message).
- **Old-branch `legacyBuildResult`** (`deploy.go:316-332`). It decodes a JSON string or a `BuildOutput` object and reads only `Image`. JSON `null` gives `""` and then the non-retryable `BadBuildResult`. A malformed payload makes the decode fail and the workflow task retry, which loses no data. Nothing in it is security-relevant.
- **Commands in Temporal history.** The owner's commands now appear in the `LoadJob` result (already true before this task), in `BuildOutput.Settings`, in `BuildOutput.Info` (`effective` plus `installCommand`/`buildCommand`/`startCommand`), and again in `MarkBuiltInput.Info`. That is up to four copies, and the extra ones come from this task. This is within the 2026-12-29 ruling (commands are not secrets; the Task 10 re-check covers this result). The Temporal UI is loopback-only. No variable value is added to history. See SEC-3 for the one inconsistency.
- **Config** (`config.go`). The `RAILPACK_PREPARE_TIMEOUT_SECONDS + BUILD_TIMEOUT ≤ 27m` check names both values and is tested.

## Findings

```
[SEC-1] severity: high (multi-tenant); blocks multi-tenant builds, not this single-user stage
where: control-plane-go/internal/worker/build/builder.go:484-485 (cache-key=<serviceId>); shared builder from EnsureBuilder (builder.go:263)
problem: Railpack prefixes its BuildKit cache-mount IDs with the cache-key build arg. All tenants share one
  BuildKit instance (cp-builder), and a cache mount is addressable by ID from ANY build on that instance. The
  service ID is public: it is the tenant's hostname <serviceId>.<SERVICE_BASE_DOMAIN>. Tenant A's Dockerfile
  (or a "# syntax=" custom frontend, or A's own railpack.json) can therefore mount B's Railpack cache by ID.
failure scenario: A learns B's service ID from B's public URL. A deploys a Dockerfile service with
    RUN --mount=type=cache,id=<B-serviceId>-<railpack cache name>,target=/c  sh -c 'cp -r /c /out; plant trojan in /c'
  Read: B's caches can hold build output (.next/cache, node_modules/.cache, build dirs). After Task 6 that can
  include values B passed as build secrets and inlined at build time.
  Poison: A writes a tampered package into B's npm/pip cache. B's next build installs it into B's image, which
  runs with B's runtime variables, so A gets code execution as B. A can also pre-fill the mount and then run the
  same LLB step as B, which stores a poisoned layer under the cache key B's next build will hit.
  Before this task, Dockerfile-only builds already shared cache mounts by well-known IDs (a pre-existing gap with
  no backlog entry). Railpack builds always use cache mounts, so this task makes the shared path the default
  for every app.
evidence: buildArgs: `"--build-arg", "cache-key="+s.ServiceID`; EnsureBuilder creates one named builder for every
  build. The Task 0 record (task-0.md:13) confirms that frontend v0.46.2 honours `cache-key`.
fix (CTO ruling needed, since the plan dictates this value):
  (1) now, cheap: cache-key = hex(HMAC-SHA256(HKDF(ENV_ENCRYPTION_KEY, "build-cache-key"), serviceId)),
      truncated to 32 hex characters. The key cannot be guessed, so no other tenant can name the mount. It stays
      stable per service, so caching still works. Use the same HKDF pattern CTO-2 chose for secrets-hash. Test:
      the argv carries no plain serviceId.
  (2) backlog "before multi-tenant production": Dockerfile builds can still share cache mounts by common IDs
      and run arbitrary "# syntax=" frontends. Fix with a builder per tenant/project (a buildx instance per
      owner, or rootless BuildKit with a separate cache dir), or by refusing custom syntax/cache-mount IDs in
      tenant Dockerfiles. Record this next to the "run prepare in a sandbox" backlog item.
```

```
[SEC-2] severity: low
where: control-plane-go/internal/config/config.go:113,328 (RailpackFrontend = ghcr.io/railwayapp/railpack-frontend:v<ver>)
problem: The frontend is now actually used, and it is pinned by a mutable tag. A BuildKit gateway frontend can
  solve arbitrary LLB inside cp-builder, including mounting any cache ID (see SEC-1). A re-tagged or compromised
  upstream image would therefore see every tenant's build. The Railpack CLI is sha256-pinned in the image; the
  frontend is not.
evidence: `func (c Config) RailpackFrontend() string { return railpackFrontendImage + ":v" + c.RailpackVersion }`.
  The digest sha256:89ecf01c…0a was recorded in Task 0 and deferred to the "pin by digest" batch.
fix: Pin it as `ghcr.io/railwayapp/railpack-frontend:v0.46.2@sha256:89ecf01c32063c9b554e775e6dd47e35bc27f8645edb00350d6ed1caf0585a0a`
  (a constant next to defaultRailpackVersion, plus a config_test check that the version and digest change
  together). Move this up from the maintenance batch now that the frontend runs.
```

```
[SEC-3] severity: low
where: control-plane-go/internal/worker/build/detect.go:56-60 (Effective unscrubbed) → buildinfo.go → Deployment.buildInfo, history
problem: buildInfo is described as "the scrubbed public DetectResult" (SEC-4, buildinfo.go doc). But `effective`
  carries the dashboard and repo commands unscrubbed, while installCommand/buildCommand/startCommand next to it
  ARE scrubbed. When an owner pastes a variable value into a command, buildInfo shows it in `effective` and
  "[redacted]" in startCommand. The scrub gives a false impression, and the sentinel test passes only because
  no command holds the sentinel. Today only the owner sees it, and the owner typed it (ruling STAFF-7: commands
  are not secrets), so nothing new is disclosed.
fix: Pick one rule and pin it with a test. Either scrub `effective.settings` commands in BuildInfo() the same
  way (the deploy-phase `BuildOutput.Settings` stays raw), or change the buildinfo.go/detect.go doc to say
  `effective` is raw and the API's buildInfo is owner-only. Add a test row with the sentinel inside a dashboard
  startCommand that asserts the chosen behaviour.
```

```
[SEC-4] severity: low (carry-forward to Task 7)
where: control-plane-go/internal/workflows/activities.go:302 (`return err // already scrubbed by the builder`); builder.go:309-314 (`fail`)
problem: Retryable build errors are scrubbed only of the repo URL (`gitsrc.Scrub`), not by Detect's path
  scrubber. With this task, buildx stderr can name worker paths: the absolute `-f <BUILD_WORKDIR>/<id>/repo/...`
  or `<id>/detect/railpack-plan.json`. Today these messages reach only Temporal history and the worker log
  (MarkFailed stores no reason). Task 7 makes the final `[error]` line tenant-visible.
fix: In Task 7, run the buildx/push failure text through the same scrubber Detect uses (worker paths, env values,
  token) before it goes anywhere tenant-visible, and add a test row with `-f /w/<id>/detect/railpack-plan.json`
  in the runner's error.
```

## Notes (no action)

- E2E rows skip without `scripts/e2e-temporal.sh`. Step 5 (real run, `fastapi` fixture) is outside this review.
- The base env for `Run`/`RunEnv` (CTO-2 c) arrives in Task 6. Until then buildx inherits the worker's process env. No values are passed, but `DATABASE_URL`/`ENV_ENCRYPTION_KEY` are present in the docker CLI's environment, as before this task.

RESULT: FINDINGS (high 1, low 3)
