# Plan 5 Task 6 review, with the Task 4 fix round (Security + Staff)

Commits `8f74a77` (Task 6) and `716403c` (Task 4 fixes), reviewed on `go-migration` at `716403c`. Scratch tests ran on a copy against throwaway Postgres containers and are not committed: `/private/tmp/claude-501/s/560865580117/scratchpad/t6rev/zz_rev_test.go.txt`, `zz_cache_test.go.txt` and `zz_raw_test.go.txt` in the same directory. No live GitHub call was made.

- **A, Task 6: CHANGES REQUESTED** (0 critical, 0 high, 2 medium, 4 low, 4 info). No way was found to deploy without a valid signature, or to deploy or write to another user's service.
- **B, Task 4 fix round: APPROVE.** T4-1 to T4-8 are closed. One new low (T6-7) is a leftover of T4-5 and can go to the backlog.

## Findings

### T6-1 medium: anyone with a GitHub account can make real pushes answer 429
`internal/api/webhooks.go:79-85`, `internal/api/ratelimit.go:104`, `internal/api/server.go:210`

The bucket is per client address and is taken before the signature is read. A bad signature costs 10 of 100 tokens. GitHub's sending addresses are shared by all its users.

Scenario: an attacker adds an ordinary repository webhook, with any secret, to their own repository and points it at `https://API_HOST/webhooks/github`. GitHub sends those deliveries from the addresses it also uses for our App. Ten of them empty that address's bucket, and 30 a minute keep it empty. One event can send several, one per webhook on the repository. Our App's next push from that address gets 429, GitHub does not send it again, and the deploy is lost. Nothing in Infra Pilot tells the owner.

- CONFIRMED: after 10 badly signed requests, a correctly signed push from the same address answers 429, with 0 deployments and no `lastPush` (`TestRevLockout`).
- CONFIRMED: the record's "debt of up to 9 tokens" holds only for requests sent one by one. 100 concurrent bad signatures locked the address out for about 2 min 55 s (`TestRevDebt`).
- PLAUSIBLE: the attack through GitHub itself. It follows from the shared addresses (the code comment at `webhooks.go:18` says the same) but was not run.
- Through the development tunnel every caller is 127.0.0.1, so anyone who finds its URL can do this too.

Fix: a valid signature must never be refused because of other senders.
1. Before the limiter, refuse without charging anything a request whose `X-Hub-Signature-256` is not `sha256=` plus 64 hex, or whose `X-GitHub-Hook-Installation-Target-Type` / `-ID` headers are not `integration` / our App id. GitHub sets these, so another person's webhook cannot carry our id. They are unsigned, so this is only a filter. The replay script must send them.
2. Let the address bucket count bad signatures only, and check the signature even when it is empty: 429 for a bad one, normal handling for a good one. T6-2's slots then bound the cost.

Test: a signed push succeeds after 100 bad ones from its address. CTO-9 fixed the present numbers, so this needs a ruling.

### T6-2 medium, CONFIRMED: unsigned bodies can fill the API's memory
`internal/api/webhooks.go:73`

Up to 5 MiB per request is read into memory before the signature is checked, and nothing limits how many are read at once. The extra 9 tokens are charged only after the body has arrived, so requests in progress cost 1 each. 100 unfinished requests from one address held **530 MiB** of live heap (`TestRevDebt`), for up to the 30 s read timeout. Refill allows about 150 more in that time, and each further address adds its own. The API has no memory limit in `docker-compose.prod.yml`, so on the single VM it also takes memory from Postgres and the tenants.

Fix: a fixed number of body slots for the whole process (for example 16, so about 80 MiB, or a byte budget). Refuse a `Content-Length` above the cap before reading, and apply T6-1's header checks first. When no slot is free, wait a few seconds, then 503. A slow sender should have a shorter read deadline (`http.ResponseController.SetReadDeadline`, for example 10 s), or 16 slow connections would block the endpoint. Test: 100 open bodies keep the heap under the budget and a signed push still succeeds.

### T6-3 low, CONFIRMED: a push retried after a deadlock can replace a newer one
`internal/api/webhooks.go:104` and `:158`, `internal/store/store.go:57`, `internal/store/deployments.go` (`SupersedeQueuedPush`)

`lastPush.at` is taken once, when the delivery is parsed. `createdAt` and the supersede check use the start of the transaction, which a retry moves forward. Push A arrives, is rolled back by a deadlock and waits; push B arrives and commits; A runs again and now counts as newer. Result in `TestRevRetryReorders`: B, the newer commit, is `failed` with "Superseded by a newer push (a1b2c3d)", A is queued and will deploy, and `lastPush` still says B is `queued` while pointing at the failed row. Nothing corrects it until the next push. It needs a deadlock and a second push within the retry pauses (750 ms in total), so it is rare.

Fix: one arrival time per delivery, kept across attempts, for `createdAt`, the supersede comparison and `lastPush.at`. Take it from the database clock, since manual deployments use that. Keep the sequence of `TestRevRetryReorders` as a test.

### T6-4 low: pushes can make a user's disconnect or canvas save fail with 500
`internal/store/github.go` (`UnlinkInstallation`), `internal/api/github.go:320`, `internal/api/canvas.go:97` and `:168`

`PushTargets` locks services in id order. `UnlinkInstallation` updates them in no fixed order, and a canvas save in the order the client sent. Only the webhook retries a deadlock. With 31 services on one repository and pushes in a loop, 13 of 19 disconnects failed with `deadlock detected`, which the handler answers as 500 (CONFIRMED, `TestRevUserDeadlock`; a stress case). The canvas save is PLAUSIBLE by the same lock order and was not run. Nothing is half written, and trying again works.

Fix: use `InTxRetry` in both handlers, or lock in id order first (`SELECT … ORDER BY "id" FOR NO KEY UPDATE`; sort the canvas ids).

### T6-5 low, CONFIRMED: a push for a suspended installation still queues a deployment
`internal/store/github.go` (`PushTargets` checks `removedAt` only), `internal/api/webhooks.go:212`

A push that arrives after the suspension (late, or redelivered by hand) answers `deployed:1`, although `ServiceGithubAccess` already gives no usable installation (`TestRevSuspended`). The build then fails as `github_access_revoked`, and the commit counts as seen: after the unsuspend, the same commit is `duplicate_commit`. Fix: add `AND i."suspendedAt" IS NULL` to the join, so the outcome is `no_service`, and correct the comment "nil without a live installation".

### T6-6 low, CONFIRMED: no index on `Service."githubInstallationId"`
`migrations/00008_github.sql:25-31`

`RecentPushCount` runs once per target while the service locks are held, and reads the whole `Service` table: 13 ms with 20,000 services. `UnlinkInstallation`, `MarkInstallation` and the foreign key's `ON DELETE SET NULL` need the same lookup. Fix: add a partial index (`WHERE "githubInstallationId" IS NOT NULL`) while 00008 is still unapplied, and drop it in Down. `PushTargets` does use its index.

### T6-7 low, CONFIRMED (Part B): `commitUrl` can name the wrong repository when the URL changes before the build starts
`internal/store/deployments.go` (`sourceRepoOf`), `GetJob`

`sourceRepo` is stored when the deployment is queued, but the build reads the service's URL when it starts. With `repoUrl` changed in between, the build used `other/thing` and the link pointed to `acme/web/commit/<sha of other/thing>` (`TestRevSourceRepoRace`). Only a dead link results. Fix: store the repository the build used together with `builtCommitSha`. Backlog is fine.

### Info
- **I-1** GitHub does not promise delivery order. `unsuspend` handled before a late `suspend` leaves the installation suspended until the user reconnects, and an uninstall whose event comes before the connect callback commits leaves a link that looks connected (both seen in `TestRevInstallationOrder`). Access fails closed. Backlog: after these events, and after a connect, read `GET /app/installations/{id}` and store what it says.
- **I-2** A wrong webhook secret, or a signed payload that cannot be decoded (form-encoded content type), shows only as a 401 or 400 request line and a metric. One WARN for a signed 400, and a rate-limited one for bad signatures, would save the operator time.
- **I-3** One push to a repository with more than 20 linked services always leaves the same ones (highest ids) `rate_limited`. This follows the ruled cap; the owner sees it in `lastPush`.
- **I-4** The proxy has T6-2's missing limit too. Acceptable for a short development run.

## What was checked and held (Part A)
1. **Authentication.** HMAC over the raw bytes, compared with `hmac.Equal`, before any parsing or database access. Missing, short, SHA-1 and unprefixed headers are refused; with duplicate headers only the first counts. An empty secret verifies nothing. Form-encoded or compressed bodies are 401 or 400 and record nothing; 5 MiB passes and one byte more is 413. An address cannot be forged with `X-Forwarded-For`, because only Caddy's `/32` is trusted.
2. **Authorization.** `app` type, the payload's installation, a live row and its owner being the project owner are all required, and `lastPush` is written after those checks. Relinked, removed, legacy, image and managed services and a second user's service on the same repository are skipped. The locked row is read again after a wait, so a delete, unlink or branch change that commits first wins.
3. **Replay and ordering.** A repeated delivery id waits for the first and answers `duplicate_delivery`; if the first rolled back, the second runs. The result is reset on every attempt; only the arrival time is carried over (T6-3). After 5 failed attempts the answer is 500 and nothing is left.
4. **Claim order.** Agrees with Task 1: manual rows never lose, and stale `deploying` rows do not count. A push during a teardown queues nothing once the service is deleted.
5. **Data.** Neither body, signature nor header text is logged, except the checked delivery id and event. Metric labels are fixed words. Commit text goes through `commitText`.
6. **Invalidation** runs after the commit.
7. **Purge.** One indexed `DELETE`, safe with several workers. Seven days is enough, because replay protection for pushes rests on `PushSeen`.
8. **Scripts.** Raw requests to the proxy (absolute URI, fragment, query, `Content-Length` with `Transfer-Encoding`, two lengths, trailers, `Upgrade`, `CONNECT`, forwarded headers) gave at most one upstream call, always `POST /webhooks/github` with its own length and host. The replay script handles spaces, quotes and `$(…)` in the file name and the secret, and its signature matches an independent HMAC (run with a fake `curl`). The secret is in `openssl`'s arguments for a moment, as the plan accepts.
9. **Migration 00008.** Up, down and up again pass. No table rewrite; the CHECK scans `Deployment` once. Index: T6-6.

## Part B: T4-1 to T4-8

| Finding | Closed | Evidence |
|---|---|---|
| T4-1 | yes | The first review's slow case (10 pages) now answers 200 in 8.7 s instead of failing at 20 s, and its oversize page is read. Cache checks below |
| T4-2 | yes | (a) linking by the stored id after a rename: 200 with the new URL; (c) new URL plus the same id keeps auto-deploy; a typed new name alone unlinks, as ruled |
| T4-3 | yes | The first review's test now gets 400 field `autoDeploy`, "Switch this service to auto-detect first."; linking and `false` are allowed |
| T4-4 | yes | One call to the single-branch endpoint; `ValidBranch` runs before the name enters the path; a redirected old name counts as missing |
| T4-5 | yes, except T6-7 | The older deployment keeps `example/app`. 19 URL spellings compared: SQL and Go agree on every plain URL. Credentials, ports, queries and look-alike hosts are null. `commitUrl` is always `https://github.com/<checked name>/commit/<40 hex>` |
| T4-6 | yes | `"\x00\nReal title"` gives "Real title"; zero-width-only text gives null; tag characters are dropped |
| T4-7 | yes | `truncated`, `archived` and `empty` are present; an empty repository has a null default branch and linking to it is 400 |
| T4-8 | yes (text) | The proposed text matches the code; it goes in with Task 8 |

**List cache, probed with `-race`:**
- Another user gets 404 while a list is cached. After a disconnect the old owner gets 404 and no entry is left; after a handover only the new owner is served.
- A read that was running during an invalidation is not kept, whether it succeeds or fails, and does not remove the newer entry.
- A panic releases the waiting callers and keeps nothing. When the first caller cancels, the read still finishes and is kept. A cancelled waiter leaves at once.
- At most 200 lists. Reads run in the caller's goroutine, so none leaked (0 extra after 19,200 mixed calls).

## The record's deviations
1. `SetLastPush` keeps a later push: **accept**, with T6-3.
2. `unsuspend` also invalidates: **accept**.
3. Event and `after` shapes: **accept**.
4. `skipped_ci` with auto-deploy off: **accept**.
5. Proxy takes literal loopback addresses only: **accept**; stricter.
6. Proxy reads the whole body first: **accept** for development use (I-4).
7. Purge runs with the integration off: **accept**.

Residuals: the cap overshoot, the `openssl` argument and the unsigned event header are **accepted**. The "debt of up to 9 tokens" is **rejected** as described (T6-1).

Task 4 fix-round choices 1 to 8: **accept**.

## Required before approval
T6-1 and T6-2, together. T6-3, T6-4, T6-5 and T6-6 are small and best done in the same round, T6-6 before 00008 is applied anywhere. T6-7 and the info items can go to the backlog.

## Checks (from `control-plane-go/`)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race -p 2`: exit 0. `ok infrapilot/internal/api 105.953s`, `ok infrapilot/internal/store 9.898s`, `ok infrapilot/internal/github 2.694s`, `ok infrapilot/internal/db 12.675s`, `ok infrapilot/cmd/worker 2.811s`, `ok infrapilot/scripts 1.512s`
- `golangci-lint run --allow-parallel-runners`: `0 issues.`, exit 0
- `gosec -quiet -exclude=G204 ./...`: no output, exit 0
- `gitleaks git --log-opts="994caf5..716403c"`: `2 commits scanned.` `no leaks found`, exit 0

RESULT: A CHANGES REQUESTED (2 medium, 4 low, 4 info); B APPROVE (1 low)
