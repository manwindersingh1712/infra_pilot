# Plan 4 Task 1: Security review

Commit: `9dfdc1a` (squashed into `abe3b03`) (feat(go): service settings, new service types and build info columns (00005))
Reviewer: Security (role brief `docs/superpowers/agents/security.md`)
Date: 2026-12-29

## Tools

| Tool | Command | Result |
|---|---|---|
| govulncheck | `perl -e 'alarm 180; exec @ARGV or exit 127' "$(go env GOPATH)/bin/govulncheck" ./...` (control-plane-go) | `No vulnerabilities found.` exit 0 |
| gosec | `perl -e 'alarm 300; ...' "$(go env GOPATH)/bin/gosec" -quiet -exclude=G204 ./...` (control-plane-go) | no output, exit 0 |
| gitleaks | `gitleaks git --redact --log-opts=9dfdc1a^!` (squashed into abe3b03) (repo root) | `1 commits scanned ... no leaks found` |
| npm audit | not run | `cp-ui/package.json` not changed |

## Checked and clean

- **SQL injection.** Every new query binds values as `$n`: `MarkBuilt`, `AddDeploymentWarning` (`to_jsonb($2::text)`), `UpdateServiceSettings`, `GetJob`, all five `DetectRun` functions. The only string concatenation is `settingsCols`/`settingsColsOf("s")`/`detectRunCols`, built from package constants and a literal alias. `PendingDetectRun` binds `maxAge` as `$2::bigint` milliseconds. JSON goes in as `$n::jsonb` (a malformed value is a Postgres error, not injection).
- **Ownership.** `GetDetectRunForOwner` (`internal/store/detectruns.go:75`) requires `id = $1 AND serviceId = $2` and that the service is live in a project with `ownerUserId = $3`; a foreign run, a run of another of the caller's services, and a run of a soft-deleted service all give `ErrNotFound`. The test file covers the foreign-user case. Settings reach the API only through `Service`, which every existing route already loads with `GetServiceForOwner`/`ListServicesForOwner`; the canvas query keeps its own struct without settings. `Deployment.BuildInfo`/`Warnings` are returned only via existing owner-checked deployment routes.
- **Secrets at rest / in responses.** None of the new columns holds an env value or a generated password. `publicService` still redacts repo URL userinfo; settings are returned verbatim to the owner only (see SEC-2).
- **Deletion of managed data.** `deleteService` now uses `store.IsManaged`, so `postgres`/`mysql` also need an explicit `purgeData` choice (`internal/api/services.go:359`). Teardown with `purgeData=true` removes `VolumeName(serviceId)` for any type.
- **Migration safety.** `NO TRANSACTION` is required for `ALTER TYPE ... ADD VALUE`; each `ADD VALUE IF NOT EXISTS` is idempotent, and the table changes are one `StatementBegin/End` block, sent without arguments (simple protocol), so Postgres runs it as one implicit transaction: a failure leaves no partial columns and a re-run of Up is safe. CHECK constraints bound `builder`, `restartPolicy`, `healthcheckTimeout` (1..600), `restartMaxRetries` (0..100), `targetPort` (1..65535), `DetectRun.status`. `DetectRun` cascades on service delete. Down drops the table and columns in one block (data loss in those columns is expected for a Down); the enum values stay, as the file states. No privilege, role or extension changes.
- **Temporal inputs.** `MarkBuilt` still passes only `DeploymentID`/`Image`; the new `""`/`nil` arguments carry nothing.

## Findings

[SEC-1] severity: low
where: control-plane-go/internal/store/models.go:64 (`ValidServiceType`), used by control-plane-go/internal/api/services.go:94
problem: Engineer's open question 1. The API accepts `app`, `image`, `postgres` and `mysql` at create before the worker supports them (Tasks 11 / P2-4). I traced each path; none gives a caller a capability they lack today, and the managed types fail closed:
- `app`: `NeedsRepo` is true, so a repo URL is required and validated by `gitsrc`; `GenerateDockerfile("app")` returns `""`, so it builds the repo's own Dockerfile in `cp-builder`, exactly like `docker` (same limits, caps, network).
- `image`: not managed and not `NeedsRepo`. Without a repo URL, deploy fails non-retryable `repoUrl_required_for_build`. With one, it builds like `docker`. The `image` setting cannot be written by any route yet (`UpdateServiceSettings` has no caller), and `RunContainer` still runs only `job.Image` (the built image), never `SourceImage`, so no arbitrary image pull is reachable in this commit.
- `postgres`/`mysql`: `IsManaged` is true, so the build is skipped; `EnsureCredentials` returns nil (no `Managed` entry); `EnsureVolume` creates an empty `cp-vol-<serviceId>`; `RunContainer` finds no `Managed` entry, falls to the app branch with `job.Image == nil` and fails non-retryable `image_not_built_yet`. No database starts, so none starts without auth. The leftover empty volume is one per service and removed by a `purgeData=true` delete.
The residual risk is ordering in later tasks: `ReservedEnvKey` (`models.go:177`) covers only Redis and Mongo, so today an owner can set `POSTGRES_PASSWORD`/`MYSQL_ROOT_PASSWORD` (or whatever `PasswordEnv` P2-4 picks) on a `postgres`/`mysql` service. When P2-4 adds the `Managed` entries, `EnsureCredentials` keeps any non-empty existing value (`activities.go`, "A non-empty password that already exists is never replaced"), so a pre-seeded weak password would be used instead of a generated one, and if `ReservedEnvKey` lands later than the `Managed` entry, the owner could also overwrite it.
evidence: `if m, ok := Managed[job.ServiceType]; ok { ... } else { if job.Image == nil { return ... "image_not_built_yet" ... } }` (activities.go:403-416); `case TypeRedis: ... case TypeMongoDB: ...` only (models.go:178-183).
fix: No change needed in this commit. Carry into P2-4 (and record in the Task 1 review record): add the `postgres`/`mysql` cases to `ReservedEnvKey` in the same commit as the `Managed` entries, and either reject or regenerate a pre-existing user-set password key for those types on first deploy (or decide explicitly that an owner-chosen password is acceptable). Task 11 must validate the `image` setting (no leading `-`, a valid reference, `--` before positionals for `docker pull`) before `RunContainer` uses `SourceImage`. Optionally, keep the API's create allow-list at the Plan 3 types until Tasks 11 / P2-4 if the Product reviewer prefers no user-visible dead types.

[SEC-2] severity: low (informational)
where: control-plane-go/internal/store/models.go:101-114 (`ServiceSettings`), control-plane-go/internal/store/deployments.go:313-333 (`GetJob`)
problem: Settings (`buildCommand`, `startCommand`, `preDeployCommand`, `healthcheckPath`, `image`) are plain text at rest, returned verbatim to the owner, and now part of `store.Job`, which the `LoadJob` activity returns and `RunInput{Job}` / `EnsureCredentials(job)` pass as activity inputs, so they are persisted in Temporal history. The plan treats commands as non-secret (Task 4: "commands aren't secret"), which is consistent with Railway, but users commonly paste `DATABASE_URL=postgres://u:p@... npm start` into a start command.
evidence: `dest := append([]any{... &j.Providers}, settingsDest(&j.Settings)...)` in `GetJob`; `workflow.ExecuteActivity(short, a.LoadJob, deploymentID).Get(ctx, &job)` (deploy.go:104).
fix: Accept for this task. Task 2 (settings PATCH) should document in the API/UI hint that secrets belong in variables and be referenced as `$VAR`, and no later task should log command strings or put them in error text outside the owner's build log. If the CTO wants a stronger line, pass only the deployment ID to activities and reload settings inside each activity (no history copy).

[SEC-3] severity: low (informational, for Task 11)
where: control-plane-go/internal/store/detectruns.go:48 (`CreateDetectRun`), :64 (`PendingDetectRun`)
problem: Neither function scopes by owner; the Task 11 handler must call `ownedService` before both. Also, the CTO-3 ruling says "the insert deletes the service's older runs", but the code deletes only finished ones; a run stuck `queued` (worker down, dead outbox event) is never deleted, so after each 3-minute idempotency window a new row accumulates. Bounded by the 6/min/user rate limit and the cascade on service delete, so a storage nuisance, not an exposure.
evidence: `DELETE FROM "DetectRun" WHERE "serviceId" IN (SELECT "id" FROM svc) AND "status" IN ('done', 'failed')`.
fix: Task 11 review checks `ownedService` precedes both calls. Optionally also delete `queued`/`running` rows older than the pending window in the same CTE (`OR "createdAt" < now() - interval '5 minutes'`), which matches the ruling's wording.

[SEC-4] severity: low (informational, for Tasks 4/5/8/11)
where: control-plane-go/internal/store/deployments.go:188 (`AddDeploymentWarning`), :172 (`MarkBuilt` `buildInfo`), control-plane-go/internal/store/detectruns.go:101 (`FinishDetectRun` `result`)
problem: These columns are returned verbatim to the owner and have no size bound; their content will come from Railpack output, repo files and port discovery. Today nothing writes them, so there is no exposure, but future writers must not put env values, generated passwords, repo URL userinfo or worker paths/files in them, and `warnings` is append-only.
evidence: `"warnings" = "warnings" || to_jsonb($2::text)` with no length or count cap.
fix: Writers (Tasks 4, 5, 8, 11) pass only scrubbed, truncated text (the plan's 300-char hint truncation and 4 MiB info cap) and cap the warning count per deployment; Security reviews those tasks for it (already mandatory for 4, 6, 6a, 11).

## Verdict

No critical, high or medium findings. All four findings are low/informational and forward-looking; none requires a change to `9dfdc1a` (squashed into `abe3b03`).

RESULT: FINDINGS (low: 4)

**APPROVE**
