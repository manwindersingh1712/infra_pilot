# Plan 4 Task 7: Product review (live build logs)

Reviewer: Product. Inputs: the Task 7 text in `plans/2026-10-11-go-plan4-railway.md`, the record `review/plan4/task-7.md`, commits `3bf0b49` (squashed into `46d7bad`), `3df47e5` (squashed into `46d7bad`), `ea29f25` (squashed into `46d7bad`). Read-only. I did not run the UI: the UI change only adds a label and a colour, and the Verifier does the full deploy run. Never against the dev stack.

Files read for user-facing text: `internal/workflows/activities.go` (`failureLines`, `buildError`), `internal/worker/build/{builder.go,detect.go,arghints.go,railpack.go}`, `cp-ui/src/lib/logStream.ts`, `cp-ui/src/components/LogViewer.tsx`, `internal/workflows/deploy.go` (retry policy).

## UI contract

The contract holds. The only API change is that `?sources=build` now returns 200. `isLogEntry` used to drop unknown sources silently, so an older UI would just not show build lines and nothing breaks. The new UI accepts `build` and shows it as `BLD` in violet. No response shape changed.

## Findings

```
[PROD-1] severity: medium
where: [error] line of a failed buildx/push step (activities.go failureLines, fallback branch)
problem: a failed `RUN` step writes the whole 2,000-byte scrubbed stderr tail as one
  `[error]` line. The `[build]` lines just above already show that text, so the user
  gets a wall of text that repeats it. It is also the one `[error]` shape that carries
  BuildKit output: with --progress plain, buildx stderr IS the step output. That makes
  it the SEC-5 egress channel, and it is what keeps `[error]` lines out of production
  (see PROD-3).
evidence: record, "Needs CTO" item 3; Step 5 run 2 ("same, step exits 1").
fix: in failureLines, map the retryable errors to short fixed sentences in the PROD-2
  shape. The full scrubbed text stays in the Temporal failure (for the operator) and in
  the worker log:
  - buildx: "The build failed: a build step exited with an error. The [build] lines above show its output. [build_failed]"
  - push:   "Pushing the image to the registry failed; this is not a problem with your app. [push_failed]"
  - clone/fetch (network, 5xx): "Cloning the repository failed (network or host error). [clone_failed]"
  - anything else retryable: "The build failed on the build server. [build_failed]"
  If the activity will retry, add " Retrying (attempt N)." to the line
  (activity.GetInfo(ctx).Attempt). These codes are log text only; they add no
  Temporal error type.
```

```
[PROD-2] severity: medium
where: buildError: a buildx failure caused by the user's own step stays retryable (retry policy: 6 attempts, backoff 10 s to 160 s)
problem: a broken Dockerfile or a failing `npm run build` is rebuilt 6 times over about
  5 minutes plus 6 build times. Now that build logs are visible, the user watches the
  same clone, build and [error] block repeat 6 times with no separator, and the
  deployment stays "building" the whole time. Railway fails the build once and shows
  the log.
evidence: deploy.go `retry` (MaximumAttempts 6). buildError returns the buildx error
  unchanged, so it is retryable.
fix: read `ExitError.Stderr` with a fixed match, like gitUnreachableReason. BuildKit's
  "did not complete successfully: exit code:" (a step of the user's build failed) maps
  to a non-retryable `build_failed`. Daemon, network and push errors stay retryable.
  Until that change lands, write one `[build] attempt N` line at the start of every
  retry so the repeats can be told apart. CTO decides: Task 7 fix round (preferred,
  same pattern as repo_unreachable) or backlog "before first VM deploy".
```

```
[PROD-3] severity: medium (gating: before first VM deploy, = backlog PROD-F1)
where: production (APP_ENV=production). BUILD_LOGS refused, sink nil, NopSink
problem: a production user sees no build log, no [error] line and no hint. The
  deployment just says "Deployment failed" with an empty Logs view, so the failure
  reason is visible nowhere a user can reach (only in the Temporal UI, which is
  loopback/SSH only). This is exactly the PROD-F1 gap this task was meant to close,
  and Task 12's "show the last [error] line" empty state would have nothing to show
  in production.
evidence: record "Needs CTO" item 2; config.go BuildLogs gate; cmd/worker buildLogSink.
fix: a summary mode. When BUILD_LOGS is off, the worker still writes:
  - one line at the start of the build:
    "[build] Build output is turned off on this server; only hints and the failure reason are shown."
  - the `[hint]` lines and the `[error]` lines, but not the [clone]/[detect]/[build]/[push] lines.
  After PROD-1, every `[error]` line is fixed text, or a Detect hint built from the
  repo's files and the service settings. None of them carries BuildKit or RUN output,
  so none of them is the SEC-5 channel.
  Needs a Security ruling first: confirm that Detect hints (including the
  railpack prepare stderr in prepareFailed) are not a tenant-chosen egress readback.
  If Security says yes, do it in the Task 7 fix round (it is small: a filtering sink
  in front of logs.Redis). If Security says no, Task 12's empty state for a failed
  deployment without an [error] line reads: "The build failed. The failure reason is
  not shown on this server yet; the operator can find it in Temporal (workflow
  deploy-<deploymentId>)." The release note's Known gaps then says the same.
```

```
[PROD-4] severity: low
where: [error] lines for non-retryable codes outside the PROD-2 list (record, Deviation 7)
problem: they show the Temporal message as is (`repo_unreachable: repository not found
  or not public`, `repo_host_forbidden: repository host is not allowed`, `docker buildx
  build: timed out after 20m0s`, `repository checkout is larger than 500 MiB`). That is
  code-first and inconsistent with the PROD-2 shape, and some lines do not say what to
  do next.
fix (log text only; the Temporal messages stay):
  - repo not found:   "Repository not found, or it is private. Check the URL and branch; private repositories are not supported yet. [repo_unreachable]"
  - redirect:         "The repository URL redirects (the repository was moved or renamed). Enter its current URL in Settings. [repo_unreachable]"
  - host not found:   "The repository host was not found. Check the repository URL. [repo_unreachable]"
  - host forbidden:   "This repository host is not allowed. Use a public Git host such as GitHub or GitLab. [repo_host_forbidden]" (fixed text, no address)
  - build timeout:    "The build ran longer than <limit> and was stopped. [build_timeout]"
  - too large:        "The repository checkout is larger than <limit>. Remove large files from the repository or set a Root Directory. [repo_too_large]"
  One table row each in TestBuildImageWritesBuildLog. lib/errors.ts (Task 12) uses the same sentences.
```

```
[PROD-5] severity: low
where: detect_failed [error] lines; detect.go missingDockerfileHint (repo-file branch)
problem: (a) detect_failed hints go out without a code, unlike every other [error]
  line. (b) "railway.json sets the builder to DOCKERFILE, but no Dockerfile was found
  at <path>." says what is wrong but not how to fix it.
fix: (a) add " [detect_failed]" to the last hint line. (b) end it with " Add a
  Dockerfile there, or change build.builder in railway.json." (The same for
  railway.toml.) Task 7 fix round or Task 12.
```

```
[PROD-6] severity: low
where: Redis stream cap (streamMaxLen ~10,000) vs the 5-minute ClickHouse flush
problem: a long build (up to 10,000 lines) plus the first container lines can trim
  the head of the build log before the flush copies it. A user opening a failed
  deployment later can then miss the [clone]/[detect] lines.
fix: backlog, before first VM deploy: flush the deployment's stream at the end of the
  build (or raise the cap). Not blocking: the [error] tail survives.
```

Checked and good:
- `ARG K` hint (arghints.go): it names the key and never the value, explains why `ARG K` is empty, and gives the exact fix. The backticks show up as plain text in the log viewer, which still reads fine. Keep it.
- Missing-Dockerfile wording (dashboard branch), the root-directory, symlink and worker_misconfigured sentences: as ruled in Task 5 PROD-2. They are clear and say what to do.
- No worker log line, IP address or resolver error reaches the build log (SEC-R2-3). A refused host writes only fixed text.
- A cancelled build (teardown) writes no `[error]`. That is right: nothing failed.

## Railway comparison

Railway streams build logs by default while a deployment builds. On failure the log ends at the failing step's output, and the deployment card says "Build failed" next to a link to that log; it does not repeat the error text. A failed user build is not retried. With PROD-1 and PROD-2 in, Infra Pilot matches this in development. PROD-3 is the production gap.

## Task 12 must carry

1. Build/Deploy log toggle; Build is the default while `building`, Deploy after. The `predeploy` source (Task 10) gets a colour and label.
2. Failed-deployment Logs view: the last `[error]` line(s) as the summary at the top (PROD-F1). If there is no `[error]` line (build logs off and no summary mode, or the Redis head trimmed), use the PROD-3 fallback text, never an empty state.
3. `lib/errors.ts` texts for `repo_unreachable`, `repo_host_forbidden`, `build_failed`, `build_timeout`, `repo_too_large`, using the PROD-4 sentences.
4. Separate attempts visually (the `[build] attempt N` line) if PROD-2's non-retryable mapping is not in.
5. Help text (SEC-1 residual): "Variable values shorter than 8 characters are not masked in build logs."
6. PROD-5 if the Task 7 fix round does not take it.
7. Show `[hint]` lines in amber in the log view and on the detect card (the same strings).

## Release-note lines

- "Deployments now show live build output (clone, detect, build, push) in development. When a build fails, the last log line says why and what to do."
- "A missing or private repository, or a repository URL that redirects, now fails at once with a clear message instead of retrying for about 6 minutes."
- Known gaps: "Build output is turned off on production servers until the host egress firewall exists." Then, depending on PROD-3: "only hints and the failure reason are shown", or "the failure reason is in Temporal (workflow `deploy-<deploymentId>`)".

## Decisions

- PROD-1: replace the long `[error]` line with a short fixed sentence in the Task 7 fix round.
- PROD-4: rewrite the `[error]` wording in the Task 7 fix round (strings and test rows only).
- PROD-2: CTO picks the fix round (preferred) or the backlog gated "before first VM deploy".
- PROD-3: needs a Security ruling on summary mode. If yes, Task 7 fix round. If no, Task 12 adds the fallback text and the Task 13 gate keeps PROD-F1 open.
- PROD-5, PROD-6: low. PROD-5 goes to the fix round or Task 12; PROD-6 goes to the backlog.

RESULT: CHANGES REQUESTED (PROD-1, PROD-4: strings only; PROD-2 and PROD-3 are CTO/Security decisions)
