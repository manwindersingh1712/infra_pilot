# Plan 5 release note: GitHub

Private repositories, a repository picker and deploy on push, through a GitHub App. Runbook: `docs/superpowers/runbook/github-app.md`. Earlier notes: `release-note-plan1.md` to `release-note-plan4.md`. Review records: `review/plan5/`.

## RELEASE NOTE (for users)

**Connect GitHub**
- Connect your GitHub account from the account menu and choose which repositories Infra Pilot may read. It gets read-only access to their code and nothing else. You can change the choice, or disconnect, at any time.
- Your GitHub password or a personal token is never asked for or stored.
- If you installed the App on GitHub's own page, come back to Infra Pilot and choose Finish connecting GitHub in the account menu.
- To connect a disconnected account again, choose Finish connecting GitHub, then Connect @account again.

**Create a service from a repository**
- Pick a repository and a branch instead of typing a URL. Private repositories work.
- A public repository can still be added by its URL, without GitHub connected.
- An existing service can be linked to its repository under Settings > Source. Renaming the repository on GitHub does not break a linked service.

**Deploy on push**
- A push to a service's branch deploys that commit. It is on for services created from the picker, unless you untick it there, and off for a service you link later; change it under Settings > Source. It works for services that Infra Pilot builds from a repository (older Docker services: switch them to auto-detect first).
- The deployment shows the commit, its message, who made it and a link to it on GitHub.
- Put `[skip ci]`, `[ci skip]`, `[no ci]`, `[skip deploy]`, `[deploy skip]` or `***NO_CI***` in the last commit's message to push without deploying. GitHub's `[skip actions]` and `skip-checks: true` do not count.
- When you push several times quickly, a push that is still waiting is replaced by the newer one, and an older commit never goes live after a newer one. The replaced deployment ends as failed with "Superseded by a newer push (…)". A deployment you start by hand is replaced only when a commit pushed after it is already live. A push that is still waiting is not deployed if you turn auto-deploy off, or change the branch or the repository, in the meantime.
- Pushing a commit that already had a deployment from an earlier push (for example a force push back to it) does not deploy it again, even when that deployment failed. Deploy it by hand.
- At most 20 pushes per connected account are deployed in 10 minutes.

**When access goes away**
- After you disconnect, uninstall the App, or remove a repository from it, the running version keeps serving. The next deploy fails with "Infra Pilot can no longer read this repository on GitHub. Reconnect it in Settings > Source." A build that already has the code finishes.
- Pushes made while the App is suspended or disconnected are not deployed later. Push again or deploy by hand.

**Known gaps**
- Git submodules are not fetched with your GitHub access, so private submodules do not work.
- Only github.com. No preview deployments for pull requests, no commit statuses on GitHub.
- At most 1,000 repositories and 1,000 branches are listed. A branch that is not listed can be set under Settings > Source.
- A GitHub account or organisation can be connected by one Infra Pilot user only.
- A push that arrives while this server is down is not deployed by itself. Push again or deploy by hand.

## OPERATOR NOTE (self-hosters)

1. **Nothing changes until you set `GITHUB_APP_ID`.** Without it `/github/*` and `/webhooks/github` answer 404 `github_not_configured`, and the production stack starts without any key file.
2. **Migration `00008_github`** adds `GithubInstallation`, `GithubDelivery`, four `Service` columns (`githubRepoId`, `githubInstallationId`, `autoDeploy`, `lastPush`) and four `Deployment` columns (`trigger`, `commitMessage`, `commitAuthor`, `sourceRepo`). Take a `pg_dump` first. In production the one-shot `migrate` service applies it; in development run `go run ./cmd/migrate up` before the new API and worker, which do not work without it. Existing services stay unlinked, and existing deployments count as manual.
3. **No workflow version changes.** The worker must still be the new build before services are linked: an old one clones without the GitHub token.
4. **The GitHub App:** one per environment, created by you with the runbook. Permissions are Contents and Metadata read-only, the event is Push, and it stays **"Only on this account"**: an organisation's installation can be linked by anyone who sees it (GATE-SEC-2 (5)). Create the production App only at the first VM deploy, when the other GATE-SEC-2 prerequisites are met.
5. **The key in production** is two files on the host, mode 0400: `GITHUB_APP_API_KEY_FILE` owned by 65532:65532 and `GITHUB_APP_WORKER_KEY_FILE` owned by root:root. The compose file mounts each at `/run/secrets/github-app.pem`. A key that group or others may read stops the API and the worker. The client secret and the webhook secret reach the API only.
6. **Outbound HTTPS** to `api.github.com` and `github.com` from the API and the worker. **Inbound:** GitHub posts to `https://API_HOST/webhooks/github`. Caddy needs no change; the API checks the signature and that the delivery is for your App, and limits the body (5 MiB), the bodies read at once (16, 4 per address) and bad signatures (30 per minute and address). Signed deliveries have no rate limit. When all places are taken a delivery answers 503 and the API logs a WARN: redeliver it on GitHub (the App > Advanced > Recent Deliveries).
7. **At startup** both binaries log `githubApp` (id, slug, key fingerprint, `set`/`unset` per secret) and then `github app authenticated`, or an ERROR with what to check. GitHub being down never stops them. Metric: `cp_github_webhooks_total{event,outcome}`.
8. **Webhook deliveries** are kept 7 days. If you ever purge old deployments, keep the commit ids of push deployments: the protection against replayed webhooks reads them.
9. **Rotation and leaks:** runbook, "Rotate the private key", "Rotate the webhook secret", "A leaked production key or secret".
10. **Going back:** keep migration 00008 and start the previous binaries. Linked private services cannot build there. Before you upgrade again, unlink every service whose repository URL was changed meanwhile (`githubRepoId` and `githubInstallationId` NULL, `autoDeploy` false): the new worker builds the repository the link names and writes its URL back.
11. **The App key and untrusted repositories:** `railpack prepare` runs as the worker's user, and whether a repository's version or package strings can make mise run plugin code there is an open item (SEC-Q1). Until it is closed, build only repositories you trust on a machine that holds the key.
