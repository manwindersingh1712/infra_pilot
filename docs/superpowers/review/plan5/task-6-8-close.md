# Plan 5 closing review: Task 6 fix round and Task 8 (Security + Staff)

Reviewed on `go-migration` at `b887b96` (`ad69fd5` Task 6 fixes, `75ce015` Task 8). No live GitHub call with credentials, no dev stack use.

- **A, Task 6 fix round: APPROVE.** T6-1 to T6-6, I-2 and both rulings are closed. No new code finding.
- **B, Task 8: APPROVE with two runbook corrections** (C-1, C-2; text only, before anyone follows the production section). Compose, Caddy and the example file are correct.

## Findings

### C-1 medium, CONFIRMED (GitHub docs): the leaked-key steps miss that the key can change the App's webhook
`docs/superpowers/runbook/github-app.md`, section 7 "Private key" and "A leaked production key or secret"

The text says a leaked key can read repositories. It also signs App JWTs, and `PATCH /app/hook/config` ("Update a webhook configuration for an app") takes one. Suspending the installation does not stop App-level calls; only deleting the key does.

Scenario: the holder points the webhook at their own server. The operator follows the runbook and the key is replaced, but pushes still go to the attacker (private commit messages and file names) and no longer deploy. Or they set a webhook secret they know and leave the URL; the API then answers 401 to every delivery.

Fix: in both places, after deleting the leaked key, check **General > Webhook**: Active, the URL, and SSL verification. Then set a new webhook secret, in the App and in the env file. Do not put the one-hour wait before deleting the key.

### C-2 low, CONFIRMED (GitHub docs fetched 2027-01-01): key page and "delete it first"
Same file: short version step 4, section 3 step 6, section 7, "Rotate the private key" steps 1 and 5

- GitHub's current page says: App settings, sidebar **Credentials**, "Key pairs", **New key**. The docs source keeps the runbook's wording ("Private keys", **Generate a private key**) only for versions without that change. A first-time reader will not find the button on **General**.
- Section 7 says "Delete it first if you believe it is being used". GitHub refuses to delete an App's only key; a new one must exist first.

Fix: name both places ("**Credentials** > **New key**; on older pages **General** > **Generate a private key**"). Replace "Delete it first" with: suspend the installation, generate a new key, delete the old one at once, then install the new one. The place of the client secret button could not be verified in the docs; check it when the dev App is made.

### Info
- **C-3** "Switch it on" step 3 uses `$API_HOST` in a shell where nothing sets it. Write `https://API_HOST/…` as elsewhere.
- **C-4** "Rotate the webhook secret": with the new limiter, deliveries during the gap can answer 429 as well as 401 (from the 11th of one address). Say "401 or 429" in step 4.

## Part A: closed or not

| Item | Closed | Evidence |
|---|---|---|
| T6-1 | yes | Shape (401), target headers (404) and length (413) come before the slot and cost nothing. `take` is called only after a failed `VerifySignature`, so a good signature never meets the bucket. `charge` is gone. Engineer's tests pass with `-race` |
| T6-2 | yes | 16 slots, 4 per address, taken before the first body byte. Memory test passes |
| T6-3 | yes | One `Store.Now` per delivery, outside the retry, used in all three places. `TestWebhookRetryKeepsArrivalOrder` is the first review's sequence |
| T6-4 | yes | The three closures hold only database writes that can be repeated; the cache invalidation, log and answer come after the commit. The sort is stable, so the last position of a repeated id still wins |
| T6-5 | yes | `suspendedAt IS NULL` in the join |
| T6-6 | yes | Partial index, dropped in Down; `internal/db` tests pass |
| I-2 | yes | Fixed WARN sentences; only the shape-checked delivery id and event are logged |
| `lastPush`, same sha | yes | Only `duplicate_commit` with the stored sha is kept; a rewind has another sha and is recorded |
| repositories `added` | yes | `accessChanged`, invalidated after the commit, no database change |

### New-bug checks
- **Slots:** every exit after `acquire` goes through `defer release()` (success, 400, 401, 408, 413, 429, panic). A failed `acquire` takes nothing. No lost wake-up: the `freed` channel is read under the lock that checked the counts. The slot is not held during database work.
- **Deadlines reach the connection:** `statusWriter` is the only wrapper and has `Unwrap`.
- **Deadline left on a kept-alive connection:** not a bug. Probe: a signed push whose database work (1.2 s) outlasts the read deadline (0.5 s), then three more requests on the same connection: all normal, contexts alive. Go 1.27.5 clears the read deadline when the body ends (`startBackgroundRead`), and resets both deadlines for the next request. Probe source: `/private/tmp/claude-501/s/560865580117/scratchpad/t6close/zz_close_test.go.txt`.
- **Caddy:** slots and buckets use `requestClientKey`, so clients behind the one Caddy address are kept apart; IPv6 counts per /64. After a 408 or 413 the server closes that upstream connection, and no other client shares it at that moment (HTTP/1.1).
- **Claim order with manual deploys:** both use the database clock. A retried push keeps its earlier time, so a manual deployment made meanwhile is newer: if it is deployed or deploying the push loses, if only queued it runs after. Two pushes in the same millisecond do not supersede each other at queueing; the claim settles it by id. Accepted.

## Part B: what was checked
- **Rendered compose** (dummy values, three cases). Off: both key paths empty, placeholder mounted. On: the API gets all values; the worker gets `GITHUB_APP_CLIENT_SECRET` and `GITHUB_WEBHOOK_SECRET` empty, and only its own key. Id without key files: path empty, so config names the missing variable. No other service gets a `GITHUB_*` value or a key. Both containers see the two host paths, which are not secret.
- **`docker inspect`:** the client and webhook secrets show in the API's environment, like the other secrets of the env file; the key only as a path. Nothing is in an argv or a build argument. `*.pem` and `.env.*` are in `.gitignore` and `.dockerignore`.
- **Modes:** two copies, 0400, as ruled. The record's Linux-volume test of who can read which was not repeated.
- **Caddy:** no body limit or rewrite, no trusted proxies of its own, so a client's `X-Forwarded-For` is replaced. Read, not run.
- **`.env.production.example`:** placeholders only, all commented out.
- **Runbook against GitHub's docs:** registration fields, their order, the 34 characters, the disabled Setup URL, **Permissions & events**, and the Configure, Suspend and Uninstall path match. An installation suspended by its owner must be unsuspended the same way, as the runbook does. The rotation order (new key, restart, check, delete) is safe.

## Checks (from `control-plane-go/`)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race -p 2`: exit 0 (`internal/api` 172.7s, `internal/store` 32.4s, `internal/db` 38.4s, `cmd/worker` 3.5s)
- `golangci-lint run --allow-parallel-runners`: 0 issues
- `gosec -quiet -exclude=G204 ./...`: exit 0, no output
- `gitleaks git --log-opts=1d736a4..b887b96`: no leaks found
- Not run: `smoke-prod.sh` (another agent), the first review's old probes (rewritten as the engineer's tests)

RESULT: A APPROVE; B APPROVE after C-1 and C-2 (1 medium, 1 low, 2 info; runbook text only)
