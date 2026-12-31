# Plan 4 Part 1 gate: Security review

Scope: the whole Part 1 diff `git diff 0e485cd..HEAD` (Plan 4 Tasks 0-13, HEAD `9e379c6` = Task 13 Step 5; the uncommitted `task-13.md` record was read too). Reviewer brief: `docs/superpowers/agents/security.md`. The per-task reviews (`review/plan4/*security*.md`) were not redone; this review looks for cross-task problems: Task 6 secrets plumbing, 6a SSRF guard, 7 build logs and summary mode, 8-9 PORT and discovery, 10 pre-deploy/health/restart, 11 API, 12 UI, 13 conversion and the generator removal.

## Tools

Run from `control-plane-go/` unless noted (logs in the session scratchpad, `gate-*.log`):

- `govulncheck ./...` (perl alarm wrapper, full path): `No vulnerabilities found.` exit 0.
- `gosec -quiet -exclude=G204 ./...`: exit 1, `Files: 88, Lines: 19178, Nosec: 6, Issues: 1`. The one issue is the known false positive G101 `internal/worker/build/buildsecrets.go:23` (the `CP_BUILD_SECRET_` env-name prefix, not a credential). The rest of the output is the known "export data version 5 is greater than maximum supported version 4" type-check noise of the old local gosec binary, so gosec's type-aware rules ran degraded on every package (see SEC-G7).
- `gitleaks detect --no-banner --log-opts="0e485cd..HEAD"`: 16 commits, 4 findings, all test fixtures (false positives):
  - `internal/worker/build/scrub_test.go:123`: a fake `https://u:tok-123456789@…?access_token=qtok-98765432` URL that tests the scrubber;
  - `internal/secrets/secrets_test.go:129-130`: known-answer HKDF outputs for the master key `0x01..0x20` (labels `build-cache-key`, `build-secrets-hash`), not derived from any real key;
  - `internal/worker/build/builder_detect_test.go:363`: a test service id passed to `CacheKey` with the test secret.
- `cd cp-ui && npm audit --omit=dev`: `found 0 vulnerabilities`. `package.json`/`package-lock.json` did not change in the range. A full `npm audit` (dev dependencies included) reports 18 (1 low, 4 moderate, 11 high, 2 critical): see SEC-G6.
- No tests were run. Nothing needed a test to confirm. No Docker stack was started and the dev stack was not touched.

## Cross-task paths checked (they hold)

**Tenant input to the worker host.** Every path was traced end to end.
- **git.** Clone, fetch, switch and rev-parse all go through `gitArgs`: https only, no credential helper or askpass, hooks off, no submodules, bundle-URI or promisor. The detect preview (`DetectRepo`, Task 11) uses the same `Builder.clone`, which resolves the host, refuses non-public addresses and pins git to the checked address with redirects and proxies off (Task 6a). `checkoutRef`'s fetch carries the same pin. Branch and ref are validated in both entry points (`gitsrc.Validate` in `BuildAndPush` and `DetectRepo`), and in the API on create, PATCH settings (`ValidRepoURL` + `LiteralHostForbidden`, `ValidBranch`) and deploy (`ValidRef`).
- **railpack prepare / mise.** The argv holds only paths and the two commands (`RAILPACK_BUILD_CMD`/`RAILPACK_START_CMD`). User variables pass as bare `--env K` with the values in the env, after the `prepareDenied` deny-list and the `prepareValueOK` checks. The base env is the allow-list. `RAILPACK_VERBOSE` is refused at startup and per build. Still open, and owned: `RAILPACK_PACKAGES`, `railpack.json` packages and the version values from repo files reach mise on the host (SEC-Q1). See SEC-G5 for what this review adds to it.
- **docker build.** The argv is built only from absolute paths, the pinned frontend `tag@digest`, the HMAC cache-key and secret ids. Values live only in `CP_BUILD_SECRET_<n>`. `--provenance=false --sbom=false` are set. Step 5 removed the generator branch, so every build now goes through Detect: size cap, symlink guard, `os.OpenRoot`.
- **docker run, pre-deploy and probes.** These run the tenant's own image, or busybox, inside containers. Pre-deploy is `sh -c <cmd>` inside the tenant image on its project network, with limits, `--cap-drop ALL` plus the allow-list and `no-new-privileges`. The HTTP probe builds one argv URL from a fixed authority and a `checkHealthPath` path, runs as nobody, read-only, with no capabilities and `timeout -s KILL`. `ListeningPorts` joins the tenant netns as nobody, read-only, running a constant command. `restartPolicy` maps an enum and clamps N to 100. Health path, timeout and retries from repo files go through the same `svcconfig` validation as dashboard values. No tenant string reaches a host shell.

**Tenant to tenant.**
- Every new route sits under `s.private` and starts with `ownedService` or `ownedDeployment`: PATCH settings, POST/GET detect, convert, and the logs routes with their summary filter.
- The detect run is re-scoped twice: `GetDetectRunForOwner` checks owner + service + run, and `GetServiceDetectRun` checks service + run under the row lock.
- Work dirs do not collide: `<BUILD_WORKDIR>/<deploymentId>` for builds and `detect-<runId>` for previews.
- `legacyImagePorts` pulls only `REGISTRY_HOST/<serviceId>:<ref>` of the same service.
- Container labels (`cp.serviceId` and the others) are passed explicitly, so they override any image `LABEL`. See SEC-G3 for the two labels they do not override.

**Secrets.**
- Temporal history:
  - `LoadJob` still nils `RepoURL`, and `BuildInput` holds only the ID.
  - `PreDeployInput`, `RunInput` and `BuildOutput.Settings` carry the owner's commands. That is accepted and documented in `activities.go`.
  - `DetectOutput.Result` and `MarkBuiltInput.Info` are the public build info: scrubbed, with no env values or worker paths, raw hints dropped in summary mode, and capped at 64 KiB.
  - Detect and pre-deploy decrypt variables inside the activity.
- Errors: every `BuildAndPush` error is typed with fixed text or scrubbed by `sc.untyped`. `ErrBuilderRemoved` returns before the scrub defer, but its text is fixed. `failureLines` holds fixed sentences only.
- API and UI: `publicService` masks the repo URL. The convert CLI prints `db.Target` (no password) and passes every tenant string through `printable`. The UI has no `dangerouslySetInnerHTML`; its two `href`s are the worker-made runtime URL and the public URL.
- Startup: `stackID` never echoes `DATABASE_URL`. The cache-key and secrets-hash keys are HKDF-derived and never logged.

**CORS.** Only `PATCH` was added to the allowed methods. `*` is still refused, and the headers did not change.

**Summary mode end to end.**
- The worker side: `BUILD_LOGS=true` is refused outside development in config. `BuildImage` picks exactly one sink, and `NewSummarySink` drops raw lines and raw hints. `BuildOutput` and `DetectOutput` drop raw hints in summary mode (`WithoutRawHints`). `failureLines` and `detectFailedLines` emit only Infra Pilot's sentences.
- The API side: `BuildLogsFull = cfg.IsDevelopment()`, and `servableEntries`/`servable` filter `source=build` to `[info] `, `[hint] ` and `[error] ` in `getLogs` (both tiers), in the SSE history and on the live channel.
- Tool output always carries a `[build]`, `[clone]`, `[detect]` or `[push]` prefix, so a tenant cannot forge an `[info]` line from a `RUN` step. One residual is in SEC-G4.

**Startup sweeps.**
- `SweepOneShots` filters on `cp.oneshot=true` and this installation's `cp.stack`. It validates every returned id and removes only those.
- `SweepEnvFiles` removes regular `cp-env-*` files older than 10 minutes in the worker's temp dir, and never follows a symlink.
- `sweepDetectDirs` removes only direct `detect-*` entries of `BUILD_WORKDIR`, and `RemoveAll` does not follow a symlink.
- HTTP and `ListeningPorts` probes are `--rm` and not swept, which is fine.
- One self-only scope issue is in SEC-G3.

**Step 5's refusal path.**
- `BuildAndPush` returns `ErrBuilderRemoved` for `nodejs`/`nextjs`/`react` first thing: before `gitsrc.Validate`, any work dir, clone or command.
- `BuildImage` does not decrypt variables for those types.
- `buildError` maps the error to non-retryable `BuilderRemoved` with fixed text, and the build log gets a fixed `[error]` sentence.
- New services of the legacy types still answer 400 `service_type_retired`.
- The detect preview still runs for JS types on purpose, because the conversion needs it. It goes through the same guarded clone and prepare as an `app` service, so it adds no new path.
- `docker` keeps the Detect path with the builder forced to `dockerfile`, and the Node-era port rules.

## "Before first VM deploy" items: ownership confirmed in `review/backlog.md`

| Item | Where | Owner |
|---|---|---|
| Builder isolation (per-owner builders), incl. Task 6 SEC-5 cross-user layer reuse of secret-using Dockerfile steps | backlog "Builder isolation (SEC-1 residual …)" | before first VM deploy; "The Plan 4 Part 1 gate (Task 13) confirms this owner": **confirmed** |
| Builder sandbox escape (privileged buildkitd) | next entry | roadmap Phase 6, with the per-owner-builder interim note |
| `railpack prepare` sandbox | "(2026-12-30, Plan 4 Task 4 review) Run `railpack prepare` in a sandbox …" | before first VM deploy (re-homed by the 2026-12-30 ruling) |
| FS-6 host egress firewall (builder, prepare, tenant containers) | FS-6 items | before first VM deploy |
| Build-log gate lift, criteria (a)-(e), + SEC-2 one writer per stream | "SEC-5 gate lift (Plan 4 Task 7 ruling 5 …)" | CTO, at the firewall task, before first VM deploy; `BUILD_LOGS_EGRESS_FIREWALL` check must not be deleted |
| SEC-Q1 mise backend specs, widened to repo-file version values | "(Plan 4 Task 6) SEC-Q1 …" | before first VM deploy (user decision pending) |
| Detect/activity concurrency cap (SEC-3 / STAFF-8) | Task 10 and Task 11 sections | CTO, before first VM deploy (the entry appears twice, word for word; cosmetic) |
| busybox `PROBE_IMAGE` digest pin | P1 T16 SEC-3 + "pinning images by digest …: next maintenance batch" | owned, but **not** "before first VM deploy": see SEC-G2 |

## Findings

```
[SEC-G1] severity: low
where: control-plane-go/internal/api/services.go:415-430 (setServiceEnv); docs/superpowers/review/backlog.md "Plan 4 Task 13 Step 1" section
problem: The Task 13 Step 1 SEC-2 item (PORT checked against a service type read outside the row lock, then upserted without it, so a PORT write racing a conversion can leave an app service with an invalid PORT) names "owner Engineer, Task 13 Step 5". Step 5 (9e379c6) did not touch it, and the backlog line still points at a step that is now done, so the item has no live owner.
evidence: setServiceEnv still does `if body.Key == "PORT" && (svc.ServiceType == store.TypeApp || ...)` on the svc read by ownedService, with no InTx/GetServiceForUpdate; the task-13.md Step 5 record lists no SEC-2 change.
fix: Re-home the backlog line (e.g. "owner Engineer, next API task" or Part 2 start). The backstop holds meanwhile: the worker's non-retryable invalid_port_variable fails the deploy and never runs a bad value. No security impact beyond a failed deploy of the caller's own service.
```

```
[SEC-G2] severity: low
where: control-plane-go/internal/config/config.go:290 (PROBE_IMAGE default busybox:1.36); internal/runtime/docker.go HTTPProbe and ListeningPorts
problem: The probe image is pinned by tag only, and its owner is "next maintenance batch". Since Task 9 and Task 10 it runs on every deploy: inside every tenant's network namespace (`--network container:<name>`, ListeningPorts) and on every project network (HTTP probe). If the tag were swapped upstream or in the local image store, one image would get a foothold in every tenant's netns on each deploy. It still runs as nobody, read-only, with no capabilities.
evidence: `ProbeImage: str("PROBE_IMAGE", "busybox:1.36")`; `args := append([]string{"run", "--rm", "--network", "container:" + containerName}, ...)`.
fix: Move the PROBE_IMAGE digest pin (only this image; the rest of the digest batch can wait) to "before first VM deploy". Set the default to `busybox:1.36@sha256:<digest>`, and have the worker's startup pull refuse an unpinned value outside development.
```

```
[SEC-G3] severity: info
where: control-plane-go/internal/runtime/oneshot.go:189-211 (SweepOneShots); internal/runtime/docker.go:727-731 (RemoveServiceContainers comment)
problem: A container inherits its image's LABELs unless the run command sets the same key. App containers set cp.deploymentId, cp.serviceId and cp.projectId explicitly, but not cp.oneshot or cp.stack. A tenant image with `LABEL cp.oneshot=true cp.stack=<id>` therefore makes the next worker startup sweep remove that tenant's own running app container. The stack id is sha256(host:port/db)[:6] of DATABASE_URL, which is guessable for a default install. The impact is self-only: a tenant labels only its own images, and the explicit cp.serviceId label stops anyone from reaching another tenant's containers. The comment "That label is set only on containers this worker created" is inaccurate for the same reason.
evidence: oneshot.go `labels := map[string]string{LabelOneShot: "true"}` is set only on one-shots; activities.go `containerLabels` has no cp.oneshot/cp.stack; the sweep filters `label=cp.oneshot=true` + `label=cp.stack=<stack>`.
fix: Optional. Set `--label cp.oneshot=false` (and cp.stack) explicitly on app and managed containers, or have the sweep also require the `cp-pre-` name prefix, and correct the comment. Record it in the backlog as a low hardening item.
```

```
[SEC-G4] severity: info
where: control-plane-go/internal/api/logs.go:152-168 (summaryPrefixes/servable); internal/worker/build (raw hints written as "[hint] " + text)
problem: The API's defence-in-depth filter cannot tell a raw hint (Railpack's own text) from Infra Pilot's own, because both start with "[hint] ". Outside development, only the worker's summary sink keeps raw hints out. A worker running in full mode against a production API (a mixed deployment, or rows written before a mode change) would have raw hints served by the production API. Same root cause as the Task 11 SEC-4 info item (rawHints in buildInfo).
evidence: `var summaryPrefixes = []string{"[info] ", "[hint] ", "[error] "}`; `sink.Notice(SourceBuild, "[hint] "+h.Text, h.Raw)`.
fix: Track with Task 11 SEC-4. When the gate lift is designed, either give raw hints a distinct prefix (e.g. "[railpack] ") or store the raw flag on the entry, so the API filter stays meaningful.
```

```
[SEC-G5] severity: info (input to the open SEC-Q1 item; not verified against the pinned mise)
where: backlog SEC-Q1; decisions.md CTO-1 ("/tmp stays noexec ... makes any other binary mise might fetch at prepare time fail closed")
problem: Three cross-task facts make SEC-Q1 worse than its backlog text says.
  (1) Railpack runs mise with an env of PATH and GITHUB_TOKEN (CTO-1/Task 6), so an asdf/vfox plugin run by a tenant's backend spec would see RAILPACK_GITHUB_TOKEN. The token has no scopes, but it is the operator's.
  (2) asdf plugins are shell scripts that mise runs through an interpreter, so the noexec /tmp does not make them fail closed. CTO-1's "fail closed" covers fetched binaries only.
  (3) mise's plugin and cache state under /tmp/railpack/mise is shared by every tenant's prepare on the worker host, so a plugin installed for one tenant could persist into another tenant's prepare.
fix: When closing SEC-Q1, make the fix cover all three. Refusing ':' in package specs and in version values (from repo files as well as env) closes the entry point. A prepare sandbox must be per run (or per owner) and must not receive GITHUB_TOKEN unless needed. Add these three lines to the SEC-Q1 backlog entry.
```

```
[SEC-G6] severity: low
where: cp-ui/package-lock.json (dev dependencies)
problem: `npm audit` without --omit=dev reports 18 advisories: 1 low, 4 moderate, 11 high and 2 critical. They include vite 7.0.0-7.3.7 (dev-server file read, fs.deny bypass, "network-exposed dev server permits RCE"), rollup 4.0-4.58 (arbitrary file write via path traversal), postcss, picomatch, minimatch, nanoid, semver, source-map-js and zod. Production dependencies are clean, and the package files did not change in this range. They matter in two places: developers running `npm run dev`, and the production Caddy image, which runs `vite build` (build time, trusted input). The backlog tracks only `--omit=dev` audits.
evidence: gate-npmaudit-all.log: "18 vulnerabilities (1 low, 4 moderate, 11 high, 2 critical)"; "vite 7.0.0 - 7.3.7 Severity: critical".
fix: Add a UI maintenance task to bump vite and rollup (review the diff, no blind `npm audit fix`), and add `npm audit --audit-level=critical` (dev dependencies included) to CI next to the existing --omit=dev check. Not a gate blocker: the dev server binds localhost by default and the prod image builds only our own source.
```

```
[SEC-G7] severity: info
where: local toolchain (gosec binary)
problem: The local gosec cannot read Go's export data version 5. Every package hits "could not import …", so type-aware rules (e.g. G115 overflow, taint-style checks) ran degraded across the whole module. This has been known since earlier tasks, but at a plan gate it means the gosec "1 issue" result is weaker than it looks.
evidence: gate-gosec.log: "internal error in importing "context" (cannot decode "context", export data version 5 is greater than maximum supported version 4)".
fix: Rebuild gosec with the current Go toolchain (`go install github.com/securego/gosec/v2/cmd/gosec@latest`) before the Part 2 gate, or rely on golangci-lint's gosec linter, which uses the right toolchain.
```

## Verdict

**GO WITH NOTES** for the Part 1 gate. Nothing found blocks the dev-stack gate:
- no tenant-to-host path outside the known, owned items;
- no secret in Temporal history, logs, API or UI;
- every new route checks ownership;
- summary mode holds end to end;
- the sweeps are scoped to this installation;
- Step 5's refusal is early, fixed-text and non-retryable.

The open items all stay **before first VM deploy** and are owned: builder isolation incl. SEC-5, prepare sandbox, FS-6 firewall + gate lift (a)-(e), SEC-Q1 and the concurrency cap. A VM deploy with open registration must not happen before they close.

Requested follow-ups (backlog edits for the orchestrator):
- re-home SEC-G1;
- move the PROBE_IMAGE pin to before first VM deploy (SEC-G2);
- add the SEC-G5 facts to SEC-Q1;
- add the dev-dependency bump (SEC-G6);
- optionally record SEC-G3 and SEC-G4;
- remove the duplicate concurrency-cap line.

RESULT: FINDINGS (critical 0, high 0, medium 0, low 3, info 4)
