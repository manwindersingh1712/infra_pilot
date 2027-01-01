# Plan 4 Task 11: Security + Staff review, round 2 (fix commit 3beb675 (squashed into 8e5d8d4))

Reviewer: combined Security and Staff (briefs `agents/security.md`, `agents/staff.md`). Scope: `3beb675` (squashed into `8e5d8d4`) against the round-1 records `task-11-{security,staff,product,verifier}.md` and the Engineer's "Fix round 1" section in `task-11.md`. The reviewer did not edit any code. This file is uncommitted.

## Checks run (from `control-plane-go/`)

- `go build ./...` passed, and `go vet` on api, store, workflows, cmd/worker, worker/build and metrics was clean.
- `go test -p 2 -count=1`. Every one of these was `ok`:
  - `./internal/api/ -run 'Detect|Settings|PatchSettings|CreateService'`
  - `./internal/store/ -run 'Detect|ServiceSource|ForUpdate'` (testcontainers; with `-v` I confirmed that `TestDetectRunStaleRules` and `TestUpdateServiceSource` PASS and do not skip)
  - `./internal/workflows/ -run 'Detect|Replay|FailureLines|BuildImage'`
  - `./cmd/worker/ ./internal/worker/build/ ./internal/metrics/`
- Logs are in the scratchpad as `t11r2-*.log`. I ran no `-race`, no e2e and no real-Temporal tests, and did not touch the dev stack.
- `testdata/detect_history_failed.json` decoded: the payloads are the run ID `faildetectrecorded0001`, `true`, and `{"RunID":…,"Status":"failed","Code":"detect_unavailable"}`. The failure message is "detect run not found" (type NotFound). It holds no URL, path, token or host.

## Round-1 findings: verification

| ID | Status | Evidence |
|---|---|---|
| PROD-1 | Fixed | `takeSource` (settings.go). See "New surface" below. |
| PROD-2 | Fixed | `gitBranchRe` is checked first in `gitUnreachableReason` and gives `ReasonBranchNotFound`, a non-retryable `RepoUnreachableError`. `failureLines` and `detectCode` map it to `repo_unreachable` with a fixed sentence. Tests: `buildlog_test.go:113-114` and the detect/activities tables. |
| PROD-4 | Fixed | `detect.go:200` reason text; the test expectations were updated. |
| STAFF-1 | Fixed | `StartDetectRun(ctx, id, maxAge)` uses two mutually exclusive CTEs (`<=` / `>` on the same `now()`), so only one of them can touch the row. A run that is too old becomes `failed` + `DetectTimeoutResult` and returns false. `detectStartMaxAge` = 5m − 3m30s − 15s = 1m15s, so the worst case ends exactly at `DetectRunStale`. `FinishDetectRun` stores `detect_timeout` for `createdAt <= now() - 5m`, the same rule and clock as the API's `Stale`. Worker and API now agree. `TestDetectRunStaleRules` covers it. |
| STAFF-2 | Fixed (accepted residual documented) | `FinishDetect` always runs on a disconnected context. Activity options are unchanged, so it produces the same commands, and the recorded happy history still replays. A cancel or failure during `StartDetect`, or a `FinishDetect` that runs out of retries, falls back to the 5-minute answer. This is documented in code and in CLAUDE.md. |
| STAFF-3 | Fixed | A second history (Detect fails, then `FinishDetect detect_unavailable`) is replayed in the `TestDetectWorkflowReplay` loop. |
| STAFF-4 | Fixed (see R2-3) | POST answers the existing run's status. |
| STAFF-5 | Fixed | `detectRunCols` computes `Stale` in SQL with the database clock. `detectResponse` no longer reads `time.Now()`. |
| STAFF-6 | Fixed | `cp_detect_runs_total{outcome}`: values outside a fixed 9-entry allow-list map to `other`, so cardinality is bounded at 10. Only a successful `FinishDetectRun` counts. |
| STAFF-7 | Fixed | CLAUDE.md now has the overview line, the "Detect preview flow" section, the wrong-type `invalid_settings` case and the POST status. |
| SEC-1 | Fixed | `WithoutRawHints` drops a `versions` entry when its key or value fails `plainVersionRe`. Both the detect path (`detect.go:194`) and `BuildImage` (`activities.go:372`) use it. |
| SEC-2 | Fixed (see R2-4) | `sweepDetectDirs` runs at worker startup, before `worker.New`/`Start`. It removes only direct `detect-*` entries. `os.RemoveAll` unlinks a symlink itself and is openat/`O_NOFOLLOW` based, so it is race-safe. `TestSweepDetectDirs` checks that a symlink target is untouched. |
| SEC-3/STAFF-8, SEC-4, SEC-5, PROD-3, PROD-5 | Carried forward | Plan Task 12/13 notes and the backlog, as recorded. |

## New surface

### PATCH repoUrl / branch
- **Validation is the same as create.** `ValidRepoURL` (https, printable ASCII, at most 2048 bytes, a single `@`) plus `LiteralHostForbidden` (literal IP, localhost, a non-DNS host), and `ValidBranch` (rejects `--upload-pack=x`, `a..b` and an empty name). `null`, a number and `""` are refused. Errors name the field and never echo the value. Tests cover each of these.
- **Ownership and lock.** `ownedService` runs first, and a foreign service answers 404 with no write (tested). The write happens in the same `InTx` after `GetServiceForUpdate` (`FOR UPDATE`, `deletedAt IS NULL`). Read Committed re-checks a soft-delete that commits in between, so the result is 404. `UpdateServiceSource` also guards `deletedAt IS NULL`.
- **Types.** A managed database answers `settings_not_supported` for the whole PATCH. `image` answers `invalid_settings` "<field> applies only to services built from a repository". Legacy repo types may change their source (tested). The type gate (`NeedsRepo(svc.ServiceType)`) is read before the lock, the same pattern as SEC-5, and correct while nothing changes a service's type. The Task 13 carry-forward on SEC-5 should cover `takeSource` too.
- **Credential exposure.** The response goes through `publicService` (`****@`; tested). The other exits are also safe:
  - List services uses `publicService`.
  - Canvas (`CanvasService`) has no repoUrl.
  - Deployments carry no repoUrl.
  - Detect results go through the scrubber built from the URL being cloned.
  - Build logs go through `buildLogScrub(*job.RepoURL)`.
  - Temporal: the detect input is the run ID only. The deploy workflow nils `job.RepoURL` (`activities.go:250`, `deploy.go:133`). Both histories were checked.
  - API errors never echo the value, and the store error carries no parameters.

  Each in-flight build scrubs the URL it actually loaded, so a token change mid-build is still covered. No leak found.
- **In-flight work** is not superseded. See R2-1 and R2-2.

### Branch-not-found mapping
- **Pattern.** `(?i)remote branch .* not found|couldn't find remote ref`. `.` does not cross newlines. Neither phrase can come from the URL (no spaces allowed) or from the branch (`branchRe` has no spaces). Network, TLS, DNS and timeout errors never contain these words, so there are no false positives on retryable failures. The check runs before `gitNotFoundRe`, but a private or missing repo fails before the branch stage, so the order is harmless. A git server can print `remote: …` text, but only for the tenant's own repo, so it can only make its own build fail. Locale: git inherits `LANG`/`LC_ALL` (gitPassEnv), so a localised worker would miss this pattern like all the existing ones (pre-existing; the worker image runs with no locale set).
- **Never echoes the branch.** The reason, the build `[error]` sentence and the detect hint are fixed text in both summary and full mode. Only full mode's raw `[clone]` lines show git's own words, which name the owner's own branch.
- **Non-retryable for both build and detect.** `buildError`/`detectCode` map `RepoUnreachableError` to non-retryable `repo_unreachable`. A failing `checkoutRef` fetch (`couldn't find remote ref` for a commit) stays best-effort and is logged with the fixed reason, so a missing commit is never reported as a missing branch to the tenant.

### Stale cutoff, late finish, disconnected FinishDetect
See STAFF-1 and STAFF-2 above. All four boundaries use the DB clock:
- `<=` for GET stale, StartDetect expiry and FinishDetect;
- `<` for the `CreateDetectRun` delete.

At the exact microsecond of the boundary a POST can return a run that a GET calls stale. This has no practical effect. On cancel, the workflow returns `FinishDetect`'s nil and so shows COMPLETED, consistent with the STAFF-6 decision. The run timeout (4m30s from workflow start) is not extended by the disconnected context. If outbox lag kills the run by timeout, no `FinishDetect` runs and the API's 5-minute answer covers it.

### Replay
Making `FinishDetect` always disconnected changes no command, and both histories replay. The `BuildImage` versions filter is internal to the activity, and the deploy replay tests pass.

## Findings

```
[R2-1] severity: low (Staff/Product)
where: internal/api/settings.go updateSettings; store.CreateDetectRun get-or-create
problem: A PATCH (repoUrl, branch, rootDirectory, commands, ...) leaves the service's unfinished detect run alone. If the run has already read the service or cloned, a POST after the PATCH returns that same run, and the card shows a preview of the old source or settings for up to ~3.5 min, with no sign that it is stale. This existed for settings since 4b05618; repoUrl/branch editing makes it more visible.
fix: In the PATCH transaction, delete the service's queued/running DetectRun. The workflow already treats a deleted row as superseded (StartDetect false; FinishDetect ErrNotFound → nil), and the UI's 404 poll text (PROD-5, "This detection was replaced ...") covers the poll. Alternatively, record that Task 12 re-POSTs after a Settings save only once the previous run is terminal.

[R2-2] severity: low (Staff, backlog acceptable)
where: api/services.go deployService (commitSha defaults to svc.Branch at POST time); worker build checkoutRef
problem: A deployment queued before a branch PATCH and loaded after it clones the NEW branch (job.Branch is read at LoadJob) but keeps the OLD branch name as its ref.
  - Old branch "main" (legacyDefaultRef): treated as the tip of the new branch, so the image is tagged ":main" and built from the new branch.
  - Any other old branch: the fetch is best-effort and fails against the --single-branch clone, and `git switch --detach <old>` fails. The error is untyped, so the build is retried and then fails with a generic clone/build sentence that does not point at the branch change.
  A repoUrl change in the same window builds the new repo, which is acceptable ("deploy uses current settings").
fix: Backlog: give BuildImage a consistent source, either by recording the branch on the Deployment row at POST time or by treating a ref equal to neither the current branch nor a commit as "tip of the current branch". Alternatively, document it. Not a security issue.

[R2-3] severity: low
where: internal/api/detect.go startDetect (STAFF-4 change)
problem: The tx is Read Committed. Between CreateDetectRun's "existing run" read and the new tx.GetDetectRun, the worker can finish that run and a concurrent POST can delete it. GetDetectRun then returns ErrNotFound and the handler answers 404 `service_not_found` for a live service. It can also return `done`/`failed` (harmless). The race is narrow, but the answer is wrong.
fix: Treat ErrNotFound from that GetDetectRun as status "queued" (keep the id; the poll's 404 then follows PROD-5), or have CreateDetectRun return the status from the query it already runs.

[R2-4] severity: low (Security, ops)
where: cmd/worker/startup.go sweepDetectDirs; config BUILD_WORKDIR default /tmp/cp-builds
problem: The sweep assumes one worker per BUILD_WORKDIR, but CLAUDE.md does not say so, and the default /tmp/cp-builds is shared by every worker on a host that does not set it. Examples: the dev worker and a hand-run throwaway worker on the dev Mac (smoke-worker.sh sets its own dir; ad-hoc scripts may not), or several prod worker replicas sharing the /work/builds volume. Starting a second worker deletes the first worker's live detect dirs. The effect is a failed attempt that is retried (re-clone), or detect_unavailable on the last attempt. There is no escalation: only `detect-*` direct entries are removed, symlinks are never followed, and tenants cannot name entries there.
fix: State "one worker per BUILD_WORKDIR (the startup sweep removes detect-* dirs)" in the CLAUDE.md BUILD_WORKDIR entry and the runbook. Optional hardening: skip entries whose mtime is newer than DetectBudget + 1 min, which makes sharing safe.

[R2-5] severity: info
where: internal/workflows/detect.go FinishDetect metric; StartDetect expiry path
problem: The metric can drift from the stored outcome:
  - A FinishDetect retried after a committed-but-unacknowledged first attempt counts twice, because FinishDetectRun returns nil for an already-finished run.
  - A run expired by StartDetect (stored as detect_timeout) is never counted.
  - A late finish counts the activity's status (already noted by the Engineer).
fix: Optional: count the expiry path as detect_timeout in StartDetect, and/or have FinishDetectRun report whether it updated so that only the first write counts. Not needed for the gate.
```

## Verdict

All round-1 findings in scope are fixed and tested. The new surface introduces no security issue:
- PATCH source validation matches create, including `LiteralHostForbidden`.
- Ownership, lock, null and type handling are correct.
- Credentials are masked in every API exit and kept out of Temporal history and logs.
- Branch-not-found matching has no false positives, never echoes the branch, and is non-retryable in both build and detect.
- Stale rules agree on the DB clock between worker and API.
- The metric label set is bounded.
- The sweep never follows symlinks.

The five round-2 findings are low or info and none blocks. R2-1 and R2-3 are small fixes worth taking now or in Task 12. R2-2 and R2-5 can go to the backlog. R2-4 needs one documentation line.

RESULT: APPROVED WITH NOTES (critical 0, high 0, medium 0, low 4, info 1)
