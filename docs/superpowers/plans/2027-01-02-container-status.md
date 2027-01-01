# Container status: a stopped service must not say "Online"

**Problem.** The UI calls a service Online when its newest live deployment row is `deployed` with no `stoppedAt`. Nothing watches the container. An app that exited, crashed past its restart limit or was removed still shows Online (backlog: "Online although stopped", PROD-4, P2-5 PROD-5, OBS-1).

**Scope.** Observe and report only. This plan never restarts, stops or removes a container, never changes a route and never changes a deployment's `status`. The rest of the "Reconciler bundle" (orphans, stale `deploying` rows, dead outbox rows, garbage collection) stays in the backlog: those items delete or retry things and need their own review.

## Task 1: the worker records what the container does
- Migration 00009, additive: `Deployment."containerState"` (text, null = not observed yet), `"containerExitCode"` (int, null), `"containerStateAt"` (timestamp, null; when the state last changed).
- States: `running`, `restarting`, `exited`, `missing`. Anything else docker reports (`paused`, `created`, `dead`) maps to `exited`, except `created` younger than a minute, which is skipped.
- `internal/runtime`: one `docker inspect` for up to 100 container ids per call, with a timeout. "No such object" is `missing` only when the daemon answered; a daemon error observes nothing and changes nothing.
- A worker loop every 15 s over the live deployments (`deployed`, no `stoppedAt`, service not deleted). It writes only on a change, and only if the row is still live and still has that `containerId`. Two different rounds must agree before `exited` or `missing` is stored, so a restart policy or a redeploy in progress does not flicker.
- Metric `cp_services_not_running` (gauge). One INFO line per change; never a variable value.
- A worker that is down leaves old states. The worker stores the time of its last completed round; when that is older than 2 minutes (database clock) the API answers `containerState: null`. The UI needs no clock of its own.

## Task 2: API and UI
- `GET /deployments` and the canvas answer carry `containerState`, `containerExitCode` and `containerStateAt`.
- One wording, from `serviceStatus` and `cardStatus`: `running` or not observed: Online (as today). `restarting`: "Restarting" (pending tone). `exited`: "Stopped" (exit code 0) or "Crashed" (any other code, failed tone). `missing`: "Not running". A deployment in progress is still named first.
- The Deployments card says when it stopped, with the exit code and a next step: open the logs, or Redeploy. Exit code 137 adds that the container was killed, often for lack of memory (limit `CONTAINER_MEMORY`).
- The Connect tab hides the local address of a database that is not running.

## Task 3: review and check
- Tests: a real container that exits 0, exits 1, loops, is removed, and a stopped docker daemon (fake); a redeploy during a round; a deleted service; 200 live deployments in one round.
- Independent review (Security, Staff, Product), then the usual suite.
- Needs the user: migration 00009 on the dev database (can go together with 00008).

## Open question, default chosen
- Notify the owner when a service stops? Not in this plan; there is no notification channel yet.
