# Plan 5 Task 6: Engineer record

Commit: `e042091` `feat(go): Plan 5 Task 6, deploy on push`, rebased on go-migration `dbcc15d` (Task 3 and Task 5 fixes included, the Task 4 fix round not). This record is uncommitted.

## Built
- `internal/api/webhooks.go`: `POST /webhooks/github`. Order: integration off (404), per-address bucket, body up to 5 MiB, signature over the raw body, header shapes, parse, one transaction.
- The transaction holds the delivery row, everything it does and its outcome. `store.InTxRetry` runs it up to 5 times on 40P01/40001. A delivery that still fails answers 500 and is not recorded, so GitHub's "Redeliver" works.
- The work is detached from the request (20 s limit): GitHub hanging up does not undo a push, since GitHub never redelivers by itself.
- `store.SetLastPush`, `store.LastPush` and the five `store.Push*` outcomes.
- `webhookLimit`: 300/min, burst 100, its own bucket. A bad signature costs 10 and can leave a debt of up to 9 tokens (`ipLimiter.charge`).
- `s.githubTokens.Invalidate` after the commit for deleted, suspend, unsuspend and repositories removed.
- `cp_github_webhooks_total{event,outcome}`, bounded labels. Worker: deliveries older than 7 days purged at startup and hourly.
- `scripts/webhook-only-proxy.go` and `scripts/github-webhook-replay.sh`, as the runbook names them.

Outcomes: `deployed:<n>`, `duplicate_commit`, `rate_limited`, `auto_deploy_off`, `skipped_ci`, `no_service`, `ignored_ref`, `ignored_action`, `ignored_event`, `duplicate_delivery` (200), `pong` (200), `installation_removed`, `installation_suspended`, `installation_unsuspended`, `repos_removed`. When nothing deploys, the delivery carries the first service's reason.

## A revocation and a build already running
The webhook clears only the API's token cache; it cancels nothing. The worker mints its own token per build, narrowed to the repository, and revokes it right after the git steps.
- Before the clone: the next access check in the activity fails the build as `github_access_revoked`.
- During the clone: it depends on GitHub refusing the token. We expect it to, and the clone then fails as `github_access_revoked`. Not checked live.
- After the clone: the source is already on the worker, so the build finishes and deploys. The running container is never stopped by a revocation.

## Deviations
1. `SetLastPush` keeps a stored push that arrived later: two deliveries can take the service lock in the other order, and CTO-5 wants the newest push described.
2. `unsuspend` also invalidates the cached token (the plan's "each of these"; the brief names only deleted, suspend and repositories removed).
3. `X-GitHub-Event` must match `[a-z_]{1,64}`, and `after` must be 40 or 64 lower-case hex (otherwise `ignored_ref`).
4. A skip marker is recorded as `skipped_ci` even on a service with auto-deploy off.
5. The proxy and its `-upstream` take literal loopback addresses only, not `localhost`.
6. The proxy reads the whole body before it contacts the API, so an oversize one never reaches it.
7. The purge runs even with the integration off, so old rows go away.

## Tests
The API tests were seen failing on behaviour against a stub handler that answered 202 to everything. The store, metrics, purge and proxy tests were written beside their code. All 17 mutations of the handler, `SetLastPush` and the retry were killed (one needed rewriting because it did not compile). The workflow tests run the real `DeployWorkflow` with the real store activities and nil Docker and router, so any container or route call would fail them. The replay script was run against a fake `curl`; its signature matched an independent HMAC. Nothing was sent to the dev API or to GitHub.

## Residuals
- The installation cap counts committed rows. Simultaneous pushes to different services of one installation can pass 20 by a few.
- `openssl -hmac` puts the webhook secret in that process's argv for a moment, as the plan writes it. Acceptable on a developer's own machine only.
- A signed body can be replayed with another `X-GitHub-Event` header (unsigned). Each event needs its own `action`/`ref` fields, so this does nothing useful.

## Open questions
- GitHub gives a webhook 10 s. Should a delivery slower than that stop, instead of finishing within 20 s while GitHub shows it as failed? It finishes now; a redelivery is then `duplicate_delivery`.
- `lastPush` for a second delivery of the same commit changes `queued` to `duplicate_commit`, though the first one deploys. The plan asks for it; Task 7 may want softer wording when `sha` is the live commit.

## Proposed CLAUDE.md text (Task 8)
> - `POST /webhooks/github` - GitHub App webhook, no Bearer token: `X-Hub-Signature-256` over the raw body (at most 5 MiB) is checked before anything else (401 `invalid_signature`). 300/min per address, burst 100, its own bucket; a bad signature costs 10. Answers `{outcome, deployments}`: 202, or 200 for `duplicate_delivery` and `pong`. A push queues a `trigger='push'` deployment of `after` for every `app` service linked to that repository id and branch through the payload's installation, when the installation's user owns it and auto-deploy is on. Not deployed: tags, deleted branches, `[skip ci]`, `[ci skip]`, `[no ci]`, `[skip deploy]`, `[deploy skip]`, `***NO_CI***`, a commit that already had a push deployment (`duplicate_commit`), more than 20 pushes per installation in 10 minutes (`rate_limited`). The service's `lastPush` `{sha, outcome, deploymentId, at}` says what became of the newest push. Uninstalling, suspending or deselecting a repository removes access: the next build fails `github_access_revoked`; a build past its clone finishes. The delivery and its effects are one transaction, retried on deadlock; a 500 means nothing was recorded, so redeliver it. Deliveries are kept 7 days.
> - `scripts/github-webhook-replay.sh <payload.json> [--event push]` signs and sends a payload to the local API; `go run ./scripts/webhook-only-proxy.go` is the only thing a tunnel may point at (`runbook/github-app.md`).

## Checks (from control-plane-go/, on the rebased commit)
- `go build ./...`, `go vet ./...`: exit 0
- `go test -count=1 -race -p 2` on api, store, github, workflows, metrics, cmd/worker, cmd/api, scripts: all ok
- `go test -short ./...`: all ok
- `golangci-lint run`: 0 issues. `gosec -quiet -exclude=G204 ./...`: exit 0
- `shellcheck` (throwaway container; image removed): exit 0
- `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks

## Fix round

Commit `a170ae0` `fix(go): Plan 5 Task 6 review fixes` on `p5-t6fix`, on top of `716403c`. Answers `task-6-review.md` and both Task 6 sections of `decisions.md`.

| Item | Fix | Test |
|---|---|---|
| T6-1 | Order: signature shape (401), hook target headers `integration` + our App id (404 `not_found`), declared length (413), slot, read, signature. The bucket holds 10 bad signatures per address, refilled 30 a minute, never below zero: when empty, a bad one is 429 and a good one is handled. `ipLimiter.charge` is gone | `TestWebhookBadSignatureLimit`, `TestWebhookSignedDeliveriesUnlimited` |
| T6-2 | `bodyslots.go`: 16 slots in the process, at most 4 per client address, 5 s wait then 503 `webhook_busy`, 10 s to send the body (408 `request_timeout`). `defer` releases the slot; the body never outlives it, and the database work runs without one | `TestWebhookUnfinishedBodiesAreBounded` (100 unfinished bodies: +73 MiB from 100 addresses, +27 MiB from one; over +530 MiB without slots), `TestWebhookSlotIsReleased` (panic, read error, oversize, hang-up, deadline, success), `TestWebhookDeclaredLength`, `TestBodySlotsPerAddress` |
| T6-3 | `store.Now` (database clock) once per delivery; used for `QueueInput.CreatedAt`, `SupersedeQueuedPush(…, arrived)` and `lastPush.at` | `TestWebhookRetryKeepsArrivalOrder` |
| T6-4 | Disconnect, canvas save and auto-layout use `InTxRetry`; a canvas save also goes in id order | `TestUserRequestsRetryDeadlock`; the reviewer's stress test through the real disconnect route: 11 of 11 succeeded |
| T6-5 | `PushTargets` leaves out suspended installations: `no_service` | row in `TestWebhookNoDeployTable` |
| T6-6 | Partial index `Service_githubInstallationId_idx` in 00008, dropped in Down | `TestMigration00008Github` |
| I-2 | WARN for a signed body or header that cannot be read; WARN at most once a minute for bad signatures, and for a full endpoint | `TestWebhookWarnings` (not the "full" one) |
| Ruling | A duplicate of the stored push's own commit leaves `lastPush` alone | `TestDuplicateOfTheLastPushKeepsIt`; a rewind is still recorded (`TestForcePushRewindIsDuplicate`) |
| Ruling | `installation_repositories` `added` invalidates; outcome `repos_added` | `TestWebhookInvalidatesCachedToken/added` |

The tests were seen failing on behaviour first, except the slot tests, which need the new type. Removing both slot limits, or only the one per address, makes them fail.

### What slow senders can still do
- One address holds 4 slots, so a push from another address gets one at once.
- Four or more addresses (easy with IPv6, where each /64 counts as one) whose owner knows our App id can hold all 16. A signed push then waits 5 s and answers 503. GitHub does not send it again by itself; the operator sees the WARN and can redeliver. Memory stays bounded. Only a filter on GitHub's published address ranges would close this (backlog, or at Caddy).
- The same holds for a push from the attacker's own address, where 4 slots are enough. GitHub's addresses cannot be used for this (the header filter comes before the slots), but behind the development tunnel all callers are one address.

### Choices
1. The per-address limit of 4 is not in the ruling. Without it one address could take all 16 slots.
2. 10 tokens at one per bad signature replace 100 at 10 each: the same rate.
3. Slow bodies are not counted as bad signatures.
4. The write deadline is extended after the read, so waiting for a slot does not cut the answer off.

### For the runbook (Task 8)
> `scripts/github-webhook-replay.sh` also needs the App id, from the environment variable `GITHUB_APP_ID` (the value the API runs with; there is no flag): `export GITHUB_APP_ID=<app id>`. It sends the two hook target headers GitHub sends; without them, or with another id, the API answers 404.

Section 6's check `curl -X POST "$T/webhooks/github"` still prints 401.

### For the smoke test
Body `{}`, `POST /webhooks/github`.
- **Signed ping:** `X-GitHub-Event: ping`, `X-GitHub-Delivery: <lower-case UUID, new each time>`, `X-GitHub-Hook-Installation-Target-Type: integration`, `X-GitHub-Hook-Installation-Target-ID: <GITHUB_APP_ID>`, `X-Hub-Signature-256: sha256=<64 lower-case hex, HMAC-SHA256 of the body>`. Answer: 200 `{"deployments":0,"outcome":"pong"}`. The same delivery id again: 200 with outcome `duplicate_delivery`.
- **Unsigned ping:** the same without `X-Hub-Signature-256`. Answer: 401 `{"error":"invalid_signature"}`. A well-formed wrong signature also gives 401, until the 11th in a short time (429).
- **Without the two target headers**, signed or not by a well-formed signature: 404 `{"error":"not_found"}`.
- With `GITHUB_APP_ID` unset on the API: 404 `{"error":"github_not_configured"}`.

### CLAUDE.md text, replaces the proposal above
> - `POST /webhooks/github` - GitHub App webhook, no Bearer token. Checked in this order: a well-formed `X-Hub-Signature-256` (401 `invalid_signature`), `X-GitHub-Hook-Installation-Target-Type: integration` and `-ID: <GITHUB_APP_ID>` (404; only a filter, they are unsigned), at most 5 MiB (413), one of 16 body slots, at most 4 per client address (5 s wait, then 503 `webhook_busy`; 10 s to send the body, then 408), the signature over the raw body. Only bad signatures are rate limited (burst 10, 30/min per address, 429); a signed delivery never is. Answers `{outcome, deployments}`: 202, or 200 for `duplicate_delivery` and `pong`. A push queues a `trigger='push'` deployment of `after` for every `app` service linked to that repository id and branch through the payload's installation, when the installation is neither removed nor suspended, its user owns the service and auto-deploy is on. Not deployed: tags, deleted branches, `[skip ci]`, `[ci skip]`, `[no ci]`, `[skip deploy]`, `[deploy skip]`, `***NO_CI***`, a commit that already had a push deployment (`duplicate_commit`), more than 20 pushes per installation in 10 minutes (`rate_limited`). The service's `lastPush` `{sha, outcome, deploymentId, at}` says what became of the newest push; a duplicate of that same commit leaves it alone. Deployments of pushes are ordered by arrival (database clock, kept across retries). Uninstalling, suspending or deselecting a repository removes access: the next build fails `github_access_revoked`; a build past its clone finishes. The delivery and its effects are one transaction, retried on deadlock; a 500 or 503 means nothing was recorded, so redeliver it. Deliveries are kept 7 days.
> - `GITHUB_APP_ID=… scripts/github-webhook-replay.sh <payload.json> [--event push]` signs (`GITHUB_WEBHOOK_SECRET`, exported) and sends a payload to the local API; `go run ./scripts/webhook-only-proxy.go` is the only thing a tunnel may point at (`runbook/github-app.md`).

### Checks
- `go build ./...`, `go vet ./...`: exit 0. `go test -short ./...`: exit 0
- `go test -count=1 -race -p 2` on api, store, github, db, cmd/worker, cmd/api, metrics, workflows, scripts: all ok
- `golangci-lint run --allow-parallel-runners`: 0 issues. `gosec -quiet -exclude=G204 ./...`: exit 0
- `shellcheck` (throwaway container, image removed): exit 0. `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks
