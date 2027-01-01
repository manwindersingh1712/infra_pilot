# Container status: independent review (2d4d8b9, 3261106)

Verdict: APPROVE WITH FIXES (F1, F2 before merge; the rest can go to the backlog).

## Findings
F1 MEDIUM  internal/runtime/observe.go:34 (inspectFormat), :125. A crash loop whose app lives longer than ~10 s stays "running"/Online.
  Docker resets its restart backoff after 10 s of uptime, so the 15 s sample almost never sees "restarting"; RestartCount is not read.
  Live: app exits 1 every ~12 s, policy always: 32 samples in ~96 s, 8 restarts (count 0 to 7), docker and API always "running",
  nginx answered 502, UI "Online". Fix idea: read {{.RestartCount}} (the deploy probe does) and treat growth between rounds as restarting.
F2 MEDIUM (a11y)  cp-ui/src/lib/stageNews.ts:70 (and :52). After a crash, the redeploy is never announced as "live".
  The new row is first seen with containerState null; the key is added to `stages`, then `continue` drops the word; when "running"
  arrives, containerNews returns null because "a new deployment says live itself". Live: crashed, queued, building, deploying, (nothing).
  The check only covers a new row first seen as "running".
F3 LOW  cp-ui/src/lib/containerState.ts:24,59. Exit 143 (SIGTERM) is "Crashed"/"The app crashed". docker stop of an app without a
  SIGTERM handler is a stop, not a crash. (From the code and a module run, not live.) 137 after docker kill: "killed, often because it ran out of memory" is hedged, but guesses;
  State.OOMKilled would know. The plan's mention of the memory limit is missing.
F4 LOW  observe.go:31, worker/observe/observe.go:20. Several wedged containers can push every round past 60 s (10 s + ~7 x 3 s each),
  so no round completes and ALL states go null (Online). One alone is ~31 s. Estimate from the code, not tested.
  A skipped container also keeps its last stored state with no age limit while others are readable.
F5 LOW  ProjectCanvasPage.tsx:50,290. UI lag is up to ~60 s (30 s two-round rule + 30 s poll); 46 s measured. Services whose live row is
  outside the newest 50 are asked one by one on every idle poll.
F6 LOW  observe.go (fallthrough): paused shows as "stopped with exit code 0" (the plan chose this).
F7 INFO By contract, a crashed service reads Online again when the worker (or docker) is down over 2 min. Seen live.
F8 INFO The new API/worker need migration 00009 first: deploymentCols names the new columns in every deployment read.

## Checked, no problem found
Two-round rule; write guarded by containerId/status/stoppedAt/deletedAt; updatedAt not touched; missing only on the daemon's own words;
pending dropped on redeploy; managed DB retire-before-run; sessions pinned to UTC; EXISTS is one InitPlan (0.03 ms); shutdown 0 s, no ERROR;
canvas and panel do not loop (2 requests in 65 s idle with the panel open).

## Live results: see the final report. Screenshots 01 to 12 in this folder.
Not tested: daemon restart or outage, wedged container, 200 containers live, exit 143 live, more than 50 deployments, real screen reader,
app (repo) services, race suite and UI build (run elsewhere).

## Close (orchestrator, 2027-01-02)

- F1 fixed: a restart count that grew by 2 or more over 4 rounds is stored as `restarting` (`TestSlowCrashLoopIsRestarting`). Not repeated live.
- F2 fixed: "live" is dropped only when this same deployment is already down (`scripts/checks/containerState.ts`).
- F3 fixed: exit 143 reads Stopped; exit 137 says "it ran out of memory, or it was stopped from outside". `State.OOMKilled` and the memory limit: backlog.
- F4, F5, F6: backlog CS-1 to CS-4.
- Merged as `0a6d572` (Go) and `17a9818` (UI). The race suite (27 packages) ran before the fixes; after them: observe, runtime (real docker) and cmd/worker with -race, golangci-lint 0 issues, UI lint 0 errors, build, 206 checks, gitleaks clean.
