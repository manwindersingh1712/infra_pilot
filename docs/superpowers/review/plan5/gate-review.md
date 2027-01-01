# Plan 5 gate review (Security, Staff, CTO)

Date: 2027-01-01. Reviewed: `go-migration` at `636be60`, the whole plan, by seam. Test code: `/private/tmp/claude-501/s/560865580117/scratchpad/gate5rev/gate5_test.go.txt` (package `internal/api`).

## Verdict: GO WITH CONDITIONS

0 critical, 0 high, 2 medium, 5 low. No cross-user access and no token leak found. Conditions:

1. G-1: fix it, or the CTO confirms the behaviour and the release note is corrected.
2. G-2, G-4, G-7: the documentation changes below, in the gate's docs commit.
3. The live checks below pass.

GATE-SEC-2 (1) to (5) stay hard prerequisites before a second user or the first VM deploy. G-3, G-5 and G-6 can go to the backlog.

## Findings

### G-1 (medium, CONFIRMED): a manual deployment started before a push can replace it with the older commit
- Where: `control-plane-go/internal/store/deployments.go:307`, `supersededBy` (only `trigger='push'` rows can lose).
- Scenario: create a service and deploy it by hand; the first build clones commit A. During that build the owner pushes B with auto-deploy on. B goes live first. The manual deployment then wins the claim and replaces B with A. A stays live until the next push, and Settings still says "Last push B: deployed".
- Proof: `TestGateManualTipBeatsNewerPush`: manual `HEAD` row older, push row `deployed`, `ClaimDeploy` of the manual row returns `ClaimWon`.
- The Q1 ruling lets manual rows always win so that a rollback to an old commit works. The dashboard has no such rollback: it always sends `HEAD`, the tip of the branch. So the reason does not cover this case.
- Fix: a manual row whose ref is not a commit id (`HEAD` or the branch) also loses to a newer `push` row that is deployed or deploying. A manual row with a commit id still never loses. This changes Q1, so it is a CTO decision. Without it, correct `release-note-plan5.md:22` ("an older commit never goes live after a newer one").

### G-2 (medium, PLAUSIBLE; before the first VM deploy): open item SEC-Q1 now also exposes the GitHub App key
- Where: `docker-compose.prod.yml` (worker secret `github-app.pem`), `internal/worker/build/railpack.go` (`railpack prepare`), backlog SEC-Q1, `runbook/github-app.md:173`.
- Scenario: SEC-Q1 (never tested) says a repository's version or package strings may make mise run plugin code on the worker host during `prepare`. That process has the worker's user, so it could read `/run/secrets/github-app.pem`; on the dev Mac it could read the user's `.pem`. The key reads every repository of the installation from anywhere and can change the App's webhook. Deploy on push also starts `prepare` without a click by the owner.
- The prerequisites listed in the runbook and GATE-SEC-2 do not name SEC-Q1. I did not test mise.
- Fix now: add SEC-Q1 to both lists and add the key to its backlog text. Fix before the VM: refuse `:` in package and version strings, and run `prepare` in a sandbox that cannot read the key. Until then, build only repositories you trust on a machine that holds the key.

### G-3 (low, CONFIRMED): a waiting push still deploys after its settings changed
- Where: `control-plane-go/internal/api/githublink.go:102`, `applySource`. An account disconnect is not affected: that build fails closed.
- Scenario: a push is queued while the worker is busy or stopped. The owner turns auto-deploy off, changes the branch, unlinks the repository, or changes the repository URL. The pushed commit is built anyway: after a branch change it carries the new branch name, and after a URL change it is looked up in the new repository (a failure, or an old commit if that is a fork).
- Proof: `TestGateQueuedPushAfterSettingsChange`, all four cases reach the builder.
- Fix: in the settings transaction, mark the service's queued push deployments `failed` with a fixed warning when one of these four changes.

### G-4 (low, CONFIRMED): going back to the previous binaries can leave a wrong link
- Where: `release-note-plan5.md` (no rollback section); effect in `internal/worker/build/gitauth.go`, `openGitHub`.
- Scenario: after a rollback the old API changes a linked service's `repoUrl` and knows nothing of `githubRepoId`. After the next upgrade the service shows "connected" with the new name, but the worker clones the old repository by its id and then writes its URL over the owner's.
- Proof: `TestGateRollbackLeavesStaleLink`: URL `acme/other`, build of repository 4242.
- Fix (docs): "To go back, keep 00008 and start the previous binaries. Linked private services cannot build there. Before upgrading again, unlink every service whose repository URL was changed meanwhile (`githubRepoId`, `githubInstallationId` NULL, `autoDeploy` false)."

### G-5 (low, CONFIRMED): after a GitHub account is renamed, Settings offers no way to reconnect
- Where: `cp-ui/src/components/github/GitHubSourceCard.tsx:196` (state `lost`), `cp-ui/src/lib/github.ts:266`, `matchingInstallation`.
- Scenario: the user renames the GitHub account, disconnects and connects again. The account is stored under the new name, the service's URL has the old one, so nothing matches. The card shows only "Connect GitHub", and connecting again changes nothing. The same happens after a transfer to another connected account. The API would accept the link by repository id (T4-2).
- Proof: `sourceCardState` answers `lost`, `matchingInstallation` answers `null` (run with node).
- Workaround: disconnect the repository, enter the current URL, connect it. Fix: in `lost` without a match, try the connected accounts with the stored `repoId`.

### G-6 (low, CONFIRMED by reading): "Reconnect it in Settings > Source" has nothing to press when GitHub's event did not arrive
- Where: `GitHubSourceCard.tsx:183` (state `linked`), `internal/workflows/activities.go` `msgGithubRevoked`.
- Scenario: access is removed on GitHub but no webhook arrives: always in development, where the webhook is off, or when a delivery was lost. The deploy fails `github_access_revoked`, while the card still says "Connected through @x" and offers only "Disconnect repository". Related to backlog I-1, which covers the stored state, not this screen.
- Fix: after a last deployment that failed with this code, show the warning with "Manage on GitHub" and "Reconnect repository".

### G-7 (low, documentation, CONFIRMED)
- Pushes made while the App is suspended are not deployed, and unsuspending does not bring them back. The release note's known gaps and step 6 (`runbook/github-app.md:261`) of "A leaked production key or secret" should say: deploy the affected services by hand.
- `runbook/github-app.md:151` says "Push by @you"; the UI writes the name without "@".

## What held, per path

1. **Connect, create, deploy, push.** Commit `21855d7` (`autoDeploy` on create) is correct: stored in the same insert, default on, refused with any other source, and the follow-up PATCH is gone from the UI. Create checks the repository with a token narrowed to it, as the worker does. No deploy starts by itself.
2. **Two users.** After a disconnect and a handover, user A's list answers 404 although it was cached, A cannot link again, A's queued push and detect get no installation, even with a link left by a race, and B's push deploys only B's service (`TestGateHandover`). Every use checks the owner.
3. **Access lost.** Each build attempt reads access again. Queued and retried builds fail closed; a suspended installation counts as none (`TestGateSuspendUnsuspend`). A build past its clone finishes, as ruled. A rename follows the repository id; a transfer out of the installation is refused at the mint.
4. **Races.** Webhook, claim, settings and delete lock the service row; the delivery and its effects commit together; arrival time is kept across retries. Open: G-1 and G-3.
5. **Upgrade.** The store, API and workflow test suites of the last commit before Plan 5's code (`fd58a5d`) pass on a schema with 00008. New columns have defaults. No workflow shape changed and the replay tests pass. An old worker with a new API clones linked private services without a token and fails; the release note says to upgrade the worker first. Rollback: G-4.
6. **App off, incomplete, unreachable.** Off: routes 404, the UI hides GitHub, a linked service fails as `worker_misconfigured` and never clones anonymously. Incomplete: both binaries name the missing variable. Unreachable: 503 in the API, retries in the worker, startup is not blocked.
7. **Secrets.** The clone token is only in the environment of `git clone` and `git fetch`, and is revoked before any code of the repository runs. Temporal and Postgres hold ids only; Redis holds the state's nonce. The OAuth code stays in the request body and is removed from the address bar. The worker gets no client or webhook secret in production. Exception to watch: G-2.

CLAUDE.md agrees with the code where I compared it (create body, webhook order and outcomes, link rules, error codes, retention).

## Live checks with the user's GitHub App, in this order

1. `pg_dump`, migration 00008, restart API and worker. Both log `github app authenticated`.
2. Connect from the UI with one private and one public repository selected. The callback links the account and returns to the page.
3. Disconnect. "Finish connecting GitHub" lists the account as disconnected; "Connect @account again" links it.
4. Uninstall on GitHub, install from GitHub's own page: nothing is linked without a `state`; "Finish connecting GitHub" then links it. A changed `state` is refused.
5. The picker shows both repositories and their branches. Create the private one with auto-deploy **off**, deploy it, and check the commit and its link. This also settles that a token with `contents: read` may call `GET /repositories/{id}`.
6. During a slow build: no credential in `.git/config`. Afterwards search the Temporal history, build log, worker log and API log for `ghs_`, `ghu_`, `x-access-token` and `Authorization`: no match.
7. Signed replays: a push with auto-deploy off gives `auto_deploy_off`; turn it on; a new commit deploys; the same delivery again is `duplicate_delivery`; `[skip ci]` deploys nothing; two quick pushes supersede; a slow older push loses.
8. G-1: deploy by hand with a slow build, push during it, and see which commit stays live.
9. Rename the private repository, deploy: it builds and the stored URL changes. Rename it back.
10. Deselect the private repository **without** replaying the event, deploy: `github_access_revoked` (settles the 422 or 404 of the token call). Replay the `removed` event: the card says access is lost. Select it again and reconnect: it deploys.
11. Suspend the installation during a clone, and once before a deploy: both end as `github_access_revoked`. Unsuspend, connect again, deploy.
12. With separate approval: webhook on, tunnel to the webhook-only proxy, `/dev/login` through it answers 404, one real push deploys, one redelivery is `duplicate_delivery`. Webhook off, tunnel and proxy stopped.
13. Delete the throwaway services; look at the metric `cp_github_webhooks_total` and the worker log for WARN and ERROR lines.

## Not checked

- Anything against the real GitHub, and the UI in a browser.
- mise plugin execution (G-2), transfers and which events GitHub sends for them.
- `smoke-prod.sh`, `smoke-worker.sh`, `e2e-temporal.sh`, `-race`, linters and scanners (see `gate-automatic.md`).
- A mixed run of old and new binaries against one Temporal server; path 5 rests on the old test suites and on reading.
- I ran `internal/github`, `internal/worker/build` and `internal/workflows` (pass) and my own tests in `internal/api`, not the whole suite.
