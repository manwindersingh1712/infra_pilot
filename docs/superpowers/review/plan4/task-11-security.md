# Plan 4 Task 11 — Security review (create by repo, settings, detect preview, build info)

Scope: commit `4b05618` (squashed into `8e5d8d4`). Inputs: plan Task 11 (with carry-forwards), Engineer record `review/plan4/task-11.md`, decisions CTO-3 and Task 7 rulings 2/3/4. Reviewer did not edit code. This file is uncommitted.

## Tools

Run from `control-plane-go/`:

- `govulncheck ./...` (perl alarm 180): `No vulnerabilities found.` exit 0.
- `gosec -quiet ./...`: exit 1, 5 issues, all in files this commit does not touch and all known: G204 x4 (`internal/runtime/exec.go:95,123,166`, `internal/runtime/logstream.go:65`; the one `Runner`, argv only, never a shell, by design) and G101 (`internal/worker/build/buildsecrets.go:23`, the constant `CP_BUILD_SECRET_` prefix, not a credential). gosec printed "could not import ... export data version 5 is greater than maximum supported version 4" type-check errors: the installed gosec was built with an older Go than the toolchain, so its type-aware rules are degraded (same as earlier reviews). The new files were read by hand in full instead.
- `gitleaks detect --no-banner --log-opts="4b05618^!"` (squashed into 8e5d8d4): 1 commit scanned, `no leaks found`, exit 0.
- `cp-ui/package.json` unchanged: no npm audit.
- Focused tests: `go test -p 2 -count=1 ./internal/api/ -run 'Detect|Settings|CreateService|Env|Port'` ok; `go test -p 2 -count=1 -short ./internal/workflows/ ./internal/worker/build/` ok.
- `testdata/detect_history.json` decoded: payloads are the run ID `recordeddetect000001` and `{"builder":"railpack","providers":["node"]}`; no repo URL, path, token or host name.

## Checked and fine

- **Ownership.** `PATCH /services/{id}/settings`, `POST /services/{id}/detect`, `GET /services/{id}/detect/{runId}` all sit in `s.private` and call `ownedService` (`GetServiceForOwner`: owner join, `deletedAt IS NULL`) before any store call that touches the run (SEC-3 order holds: `ownedService` → `CreateDetectRun`/`GetDetectRunForOwner`). `GetDetectRunForOwner` binds run ID, service ID and owner in one query, so a run of another service of the same user, of another user, a malformed (`idShape`) or missing ID all answer 404 (`TestGetDetect` covers each). The PATCH runs the merge under `GetServiceForUpdate` (`FOR UPDATE`, `deletedAt IS NULL`; deleted between check and lock → 404). `createService` checks `ownsProject` after body validation (intruder project → 404). The worker-side `GetDetectRun` has no owner check by design: its run ID only comes from the API-written outbox event, validated as a cuid in the starter and again in every activity.
- **Input validation / mass assignment.** All bodies go through `decodeJSON` (1 MiB `MaxBytesReader`, trailing data refused). Create: explicit struct, exactly one of `repoUrl`/`image`/`database`, `serviceType` must agree, legacy build types → `service_type_retired`; every body with a repo URL runs `ValidRepoURL` + `LiteralHostForbidden` → `invalid_repo_url` before the name is derived; `ValidBranch` kept; derived name uses only the URL path (userinfo/query never reach the name), slugified to `[a-z0-9-]`, ≤ 63 bytes. Unknown create keys are ignored, not applied (no field can be mass-assigned). PATCH: whitelist of 11 keys (`image` not patchable), unknown key → `invalid_request` (key not echoed), wrong JSON type → `invalid_settings` + field (value not echoed), then `Normalize` → `Validate` (paths: printable, relative, no `..`, no `-` element, ≤ 255 B; commands ≤ cap, no NUL, start single-line; `healthcheckPath` printable ASCII without space, leading `/`; ints range-checked; DB CHECKs behind it). Messages are `<field> <reason>`, never the value. Managed DB → `settings_not_supported`; legacy + non-null `targetPort` → D4 message.
- **Env `PORT`.** `app`/`image` only, after the generic key/value checks and the ownership check; `runtime.ParsePort` (ASCII digits, ≤ 5 chars, 1..65535) → `invalid_port_variable`.
- **Rate limit.** `detectLimit` = burst 6, 1 token / 10 s, keyed by `userID(r)` inside `s.private` (authenticated, so never empty and independent of IP: IP rotation does not help, and one user cannot drain another's bucket; `TestStartDetectRateLimitPerUser`). Keys are bounded by the number of users (LRU `limiterMaxClients`). Counting idempotent POSTs (needs-CTO 3) is the conservative choice; no objection.
- **Outbox / Temporal history.** Payload `{"detectRunId": id}` only; starter refuses a non-cuid as `ErrOutboxPermanent`, ID `detect-<runId>`, `REJECT_DUPLICATE`, run timeout 4m30s. Workflow input is the run ID; the repo URL and variables are read and decrypted inside the `Detect` activity. History carries `DetectOutput`/`FinishDetectInput` = the stored public result (scrubbed; `effective` holds the owner's own commands, same as `BuildOutput.Settings` already) or `{code, hints}`; a retryable error is the builder-scrubbed text (operator only), and the final `detect_unavailable`/`detect_timeout` rows carry no cause.
- **DetectRepo network steps.** `gitsrc.Validate` first, then one `b.clone` (Task 6a guard: resolve, refuse, pin `curloptResolve`, no redirects, `--depth 1 --single-branch --no-tags`, 60 s step cap), into a fresh `<BUILD_WORKDIR>/detect-<runId>/repo` (removed first, removed on return). No fetch; the clone precedes `prepare`, so a tenant-written `.git/config` proxy cannot steer a later network git step (SEC-R2-2). Repo-size cap and symlink guard run in `Detect` before `prepare`, as for builds. `runId` is cuid-checked before it becomes a path.
- **Scrubbing / raw hints.** `DetectRepo` scrubs every untyped error (`sc.untyped`: GitHub token, URL userinfo/query, variable values, worker paths). Typed failures become Infra Pilot's fixed sentences (`failureLines`; NXDOMAIN and forbidden host share one sentence, ruling 4); `InvalidRootError.Reason` is authored text, never the path. In summary mode (`BUILD_LOGS` off, which config forces for every non-development worker) `detectFailedLines` drops raw hints and falls back to `msgDetectFailed`, and a successful result is stored `WithoutRawHints()`; `BuildImage` applies the same filter to `buildInfo`. Tests pin both directions with a `169.254.169.254 ... SECRET` raw hint. So a raw Railpack log message or `prepare` stderr tail cannot reach the database or the API in production. Result capped at 64 KiB (`BuildInfo`).
- **Stale / superseded runs.** Workflow run timeout 4m30s < `DetectRunStale` 5 min; a replaced run's workflow finds its row gone (`StartDetect` false / `FinishDetect` treats `ErrNotFound` as superseded); each run has its own work dir, so no two runs share a directory.
- **Error bodies.** No handler echoes a body value, repo URL, branch, key or variable in an error.

## Findings

```
[SEC-1] severity: low
where: control-plane-go/internal/worker/build/railpack.go:355-372 (scrubber.versions); buildinfo.go:24 (WithoutRawHints)
problem: Summary mode filters raw hints but not `versions`. Its values are whatever Railpack's info file reports as `resolvedVersion` (mise resolution on the worker host, or the tenant's version string passed through: Railpack 0.46.2 does not sanitise it, backlog SEC-Q1), scrubbed and capped at 20 x 100 bytes. Task 7 ruling 2 only lets a version into a tenant-visible hint when package and version match `plainVersionRe`; the `versions` map has no such rule. buildInfo already served it after a deploy (Task 5); Task 11 makes it a cheap, immediate read-back (detect preview, 6/min, no build) in production.
evidence: `out[k] = truncateBytes(oneLine(s.text(pkgs[name].ResolvedVersion)), maxVersionBytes)`; `WithoutRawHints` only touches Hints/HintRaw.
fix: In summary mode drop (or replace with "unknown") any `versions` entry whose key or value fails `plainVersionRe`, in `WithoutRawHints` so detect and buildInfo share it; or record it explicitly as part of the SEC-Q1 closure item. Not a blocker: without SEC-Q1's tenant plugin execution the value is the tenant's own input or a registry version string.

[SEC-2] severity: low
where: control-plane-go/internal/worker/build/detectrepo.go:420-426; cmd/worker/main.go (startup sweep)
problem: `<BUILD_WORKDIR>/detect-<runId>` is removed by a defer and at the start of a retry of the same run. If the worker process dies mid-clone/prepare and the run is not retried (ScheduleToClose spent, run timeout, or the row superseded), the directory (up to MAX_REPO_BYTES, more while the clone is still writing; FS-2) stays forever. The startup sweep covers one-shot containers and env files, not BUILD_WORKDIR. Detect makes this easier to hit than builds (no deploy lock, up to ~26 concurrent runs per user, see SEC-3).
evidence: no `RemoveAll`/`ReadDir` of `BuildWorkdir` in `cmd/worker`.
fix: At worker startup (before polling), remove `BUILD_WORKDIR/detect-*` entries (any age: no detect activity runs yet on this worker; with several workers, older than `DetectBudget`+margin). Keep FS-2 (disk quota) before first VM deploy.

[SEC-3] severity: info
where: cmd/worker/main.go:211 (worker.Options), internal/api/detect.go:18-21
problem: Detect activities share the `deployments` task queue with builds, and the worker sets no `MaxConcurrentActivityExecutionSize` (SDK default 1000). One user can keep about 6 + 20 = 26 detects (clone + `railpack prepare` each, up to 3m20s per attempt) in flight, and open registration multiplies that per account. Not a new class: `POST /services/{id}/deploy` has no rate limit at all; detect is the better-guarded of the two.
fix: Before first VM deploy, cap concurrent detect activities per worker (a semaphore in `DetectRepo`, or a separate task queue with its own small concurrency) and consider a global detect cap; track with FS-2.

[SEC-4] severity: info (needs-CTO answer)
where: control-plane-go/internal/workflows/detect.go:181-186; Engineer needs-CTO "raw-hint filter location"
problem: none in the shipped configuration. Filtering the stored form is sound: config refuses `BUILD_LOGS=true` unless the worker's `APP_ENV=development`, so raw hints are stored only by a development worker. Residual: a worker misconfigured with `APP_ENV=development` behind a production API would store raw hints that the API serves unfiltered (same residual ruling 3 accepted for build lines; the prod compose sets `APP_ENV=production` on both).
fix: Accept. If an API-side guard is wanted later, the worker can store `"rawHints": true` on results produced in full mode and the production API can then drop `hints`/answer `hintNoPlan`.

[SEC-5] severity: info (carry-forward to Task 13)
where: control-plane-go/internal/api/settings.go:132-150; services.go:423
problem: the PATCH type gates (`IsManaged`, legacy `targetPort`) read `svc.ServiceType` before the row lock, and the `PORT` check runs only when a variable is written. Today nothing changes a service's type, so both are correct.
fix: Task 13 (`POST /services/:id/convert`): re-check the type gates against `cur.ServiceType` inside the locked transaction, and validate an existing `PORT` value when converting a legacy service to `app` (the worker's deploy-time check stays the backstop).
```

## Answers to the look-hard list

- Ownership on every new route, foreign run ID, IDOR: correct (404 everywhere, tested).
- Unknown keys / types / nulls / content checks, repo URL checks on every create body: correct.
- Per-user detect limit: correctly keyed, not bypassable by IP, not exhaustible by others.
- DoS via runs/clones/disk: bounded per user and per service; SEC-2/SEC-3 are pre-VM hardening.
- DetectRepo: one guarded, pinned network git step, no fetch, errors scrubbed, raw hints dropped from the stored form in summary mode; no raw Railpack hint or `prepare` stderr reaches the production API. SEC-1 is the one non-hint field without the ruling-2 shape rule.
- Detect result / buildInfo: no env values, worker paths or tokens (scrubber); `effective` holds owner commands by design (owner-only).
- Repo URL never in Temporal history: confirmed (input = run ID; recorded history checked).
- `createType` precedence: one source only; `serviceType` must agree; legacy → retired; no path to a repo-less app or a repo-backed managed type.

RESULT: FINDINGS (critical 0, high 0, medium 0, low 2, info 3)
