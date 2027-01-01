# Plan 5 Task 3 and Task 2 fix round: combined Security + Staff + Product review (2027-01-01)

Commits `97b8779` (Task 3) and `9a13082` (Task 2 fixes), reviewed in an isolated worktree at `97b8779`. No commits, no dev stack, no `.env`. All mutations and probes were reverted. GitHub was contacted for public docs only.

## Commands (from `control-plane-go/`)
- `go build ./... && go vet ./...`: clean
- `go test -count=1 -race -p 2` on api, tickets, store, github, config, cmd/...: all ok
- `golangci-lint run`: 0 issues. `gosec -quiet -exclude=G204 ./...`: exit 0
- `go test -race -count=15 -run TokenCache ./internal/github`: ok
- Not run: govulncheck, gitleaks (not in this review's list; no dependency changed)
- Mutations and probes: see the last sections

## Part A: Task 2 findings in `9a13082`

| Finding | Closed | Checked |
|---|---|---|
| T2-1 cache keeps installations apart | yes | mutant with one shared entry killed by `TestTokenCacheKeepsInstallationsApart` |
| T2-2 / CTO T2-3 invalidation | yes | see "TokenCache" below. Nothing calls it yet: Tasks 4 and 6 |
| T2-3 / CTO T2-2 `ErrAppAuth` | yes | mutant killed; the API answers 503 + ERROR. Worker mapping is Task 5 |
| T2-4 Token printing | yes | see "Token" below |
| T2-5 guard tests | yes | 7 guards re-mutated, all killed: scheme, GET only, redirect limit, both id checks, 500 ids, transport URL. Key-file content: engineer's record only |
| T2-6 / CTO T2-5 migrate | yes | the test reaches the connection for both commands, partial and malformed setup |
| T2-7 token without expiry | yes | mutant killed |

- **TokenCache:** `Invalidate` removes the entry, so a mint already running cannot put its token back, and callers waiting for that mint start again on a new entry. `InvalidateToken` compares and clears under the same lock that stores a token, so a late 401 cannot drop a newer one. Three mutants of this logic were killed.
- **Token:** 13 fmt verbs, on a Token that was exported, unexported, in a pointer, slice, map and interface, plus slog text, slog JSON and `encoding/json`: the value never appeared.
- **Leaving malformed `GITHUB_*` to `RequireAPI`/`RequireWorker`** instead of `Load`: accepted, it is what CTO T2-5 asks.

## Part B findings

### [T3-1] severity: medium (Security). A collaborator on one repository can link someone else's whole personal installation
where: `control-plane-go/internal/api/github.go:241-264` (`visibleInstallations`)

problem: the proof of ownership is "the installation is in `GET /user/installations`". GitHub's docs say that list covers installations the user has "explicit permission (:read, :write, or :admin) to access", including through repositories where they are only a collaborator. CTO-2 accepted this for members of an organisation. It does not mention collaborators on a personal account.

failure scenario: Alice installs the App on her personal account for all repositories. Bob is a read-only collaborator on one of them. Bob connects first and holds Alice's installation. Alice gets 409 and cannot fix it in Infra Pilot. Task 4 then lists repositories with the installation's own token, so Bob sees and can build all of Alice's private repositories. Without `installationId` this happens even when Bob did not mean it: link-all takes every installation he can see.

fix: for a `User` account, link only when the account's id equals the GitHub user's id (`InstallationInfo` must carry `account.id`). Answer 403 `github_installation_forbidden` when it was asked for by id, skip it in link-all. Organisations stay as CTO-2 accepted, but the CTO should confirm that this also covers outside collaborators, and that link-all may claim them silently. Add a test for each. Needed before Task 4.

### [T3-2] severity: low (Product; CTO to rule). "Finish connecting" brings back installations the user disconnected
where: `control-plane-go/internal/api/github.go:200-217`

problem: disconnect leaves the App installed on GitHub, and link-all links everything visible, including rows this user removed on purpose.

evidence: probe: link 77 and 78, `DELETE` 78, connect without `installationId`: the list is `[77 78]` again.

failure scenario: a user disconnects their company's organisation, later installs the App from GitHub's page on a personal account, clicks "Finish connecting GitHub", and the company is connected again with no message. Services do not reconnect (T1-4 holds).

fix: in link-all, skip installations that this user has removed; linking by id still restores them. Or keep it and have Task 7 name every account it linked.

### [T3-3] severity: low (Security + Product). Connect attempts use up the login bucket
where: `control-plane-go/internal/api/server.go` (`strict(s.private(… s.connectGitHub …))`)

problem: the route shares the per-address bucket of login and register (burst 5, one every 6 s). That bucket exists to slow down password guessing. Connect needs a valid access token and already has its own per-user limit.

evidence: probe: 5 connect POSTs, then `POST /auth/login` from the same address: 429, `Retry-After: 6`. Requests without a token and requests while the integration is off count too, because the limiter runs first.

failure scenario: behind one office address, someone retrying a failed connect makes a colleague's login answer 429. The other way round, login traffic can block the callback. The effect is short (one slot every 6 s) and a 429 does not use up the state, so the page can retry. It gives an attacker nothing new, since `/auth/login` can be flooded directly.

fix: give it its own per-address bucket with the same numbers, and change the second half of `TestConnectRateLimited`. The plan asked for the `authLimit` class, so this needs a CTO ruling.

### [T3-4] severity: low (Staff). One slow or odd installation fails the whole link-all
where: `control-plane-go/internal/api/github.go:249-263`

problem: link-all calls `GET /app/installations/{id}` once per installation, one after the other, inside a shared 20 s. Any error other than revoked fails everything.

evidence: probe with 45 installations at 500 ms each: 503 after 20.0 s, nothing linked.

failure scenario: a consultant who can see many organisations can never finish connecting, and each try ends in "GitHub is not answering".

fix: `GET /user/installations` already returns `account`, `suspended_at` and `app_id` for each installation. Use those and drop the extra calls. This also supplies `account.id` for T3-1.

### [T3-5] severity: low (Staff, test gap). The 20 s limit on a connect has no test
where: `control-plane-go/internal/api/github.go:29,196`

evidence: replacing `context.WithTimeout(ctx, githubConnectTimeout)` with `WithCancel` passes the suite. My probe shows the limit works today.

failure scenario: without it, several calls of up to 10 s each can pass the server's 30 s write timeout, and the browser gets a dropped connection instead of 503 `github_unavailable`.

fix: make the limit a field or variable that a test can shorten, with a fake GitHub that waits: expect 503 and nothing linked.

### [T3-6] severity: low (Product, for Task 7). Two link-all answers do not tell the user what happened
where: `POST /github/installations` without `installationId`

problem: when GitHub shows no installation the answer is 200 with an unchanged list, the same as success. When one is taken the answer is 409 without saying which one, although others may have been linked.

failure scenario: a user who never installed the App clicks "Finish connecting GitHub", gets a success, and sees an empty list.

fix: Task 7 reloads the status after a 409 and, after a 200 with an empty list, shows "No GitHub installation found" with the install link. Optionally return `linked: [ids]` and `conflicts: [accountLogin]`; the GitHub user can already see those names.

## Checked, no finding
- **State:** signed, 10 minutes, bound to the user in the MAC and again in the nonce's value. Another user's state is refused before its nonce is touched. Redeem is `GETDEL`, so a replay or a concurrent second use loses. A missing state is 400 and GitHub is not called. An attacker's link opened by a victim ends in 400.
- **Stream tickets:** separate prefixes, both directions tested.
- **`installationId`:** never trusted alone, as GitHub's setup URL page warns. Not visible and not existing give the same 403.
- **Concurrent links by two users:** one conditional upsert. Probe, 5 rounds: always one 200, one 409, one owner.
- **Relink after removal:** the first owner's services keep `githubInstallationId` NULL and cannot use the installation.
- **Partial conflict:** the other installations stay linked, each in its own transaction; the taken one is unchanged. A retry is safe.
- **User token:** held in the handler only. It reaches no row, log or response; the refresh token is never read.
- **DELETE:** owner-checked; foreign, unknown, removed and non-canonical ids are the same 404. Services lose only `githubInstallationId`; containers and repo URLs are untouched.
- **Error codes:** 409 appears only after the caller proved access on GitHub, so it is no lookup for strangers.
- **Pagination:** 10 pages of 100, filtered by `app_id`. Enough here.
- **GitHub down:** 503, `Retry-After` when known, nothing linked, state used up (a new status call gives a new one).
- **Self-check:** in the background in both binaries, 10 s limit, only logs.
- **Feature off:** every route is 404 `github_not_configured` after authentication.
- **CLAUDE.md:** matches the code. Update it with T3-1 to T3-3.
- **PKCE:** optional in GitHub's docs. Not needed here: the state is bound to the user and the exchange needs the client secret.

## Notes for later tasks
- Task 4: call `TokenCache.Invalidate` in `DELETE` too; the cache does not exist in the API yet.
- Task 6: an uninstall webhook that arrives between reading GitHub and linking leaves a live row for an installation that is gone. It later shows as access revoked. Harmless, but known.
- Gate: an installation on a GitHub enterprise has no `login`, so it would be stored with an empty account name. Refuse or handle it if the App is ever offered there.

## Engineer's deviations
1 to 10 accepted. Deviation 2 changes with T3-4.

## Mutations
- Task 3 and cache code: 23 ran, 21 killed. Survivors: the connect timeout (T3-5), and skipping the redeem for an empty state, which cannot happen because the handler already refused it.
- Task 2 guards: 10 ran, all killed.
- One more did not compile and was not repeated.

## Verdicts
- Security: **RESULT: FINDINGS (1 medium, 1 low)**: T3-1, T3-3 (shared). Task 2 fixes: clean.
- Staff: **RESULT: CHANGES REQUESTED (2 low)**: T3-4, T3-5. Task 2 fixes: approved.
- Product: **RESULT: CHANGES REQUESTED (3 low)**: T3-2, T3-3 (shared), T3-6 (Task 7).

Before Task 4: T3-1, together with T3-4. T3-2 and T3-3 need a CTO ruling. T3-5 fits in the same round.
