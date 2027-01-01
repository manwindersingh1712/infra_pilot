# Plan 5 Task 8: CLAUDE.md text

Exact replacements for `.claude/CLAUDE.md` as of go-migration `716403c`, merged from the records of Tasks 3 to 6 and checked against the code at that commit. Each "Find" text occurs exactly once; apply them in order. `.claude/CLAUDE.md` itself was not edited.

Where a record and the code differed, the text follows the code: a connect has its own per-IP bucket and reports `linked`/`skipped` instead of a 409 in link-all mode (Task 3 fix round).

## Apply now

### 1. Project Overview: what GitHub is for

Find:

````text
- **UI**: `cp-ui/`, React 19 + Vite.
````

Replace with:

````text
- **GitHub App** (optional, Plan 5): private repositories, a repository picker and deploy on push. Off without `GITHUB_APP_ID`; see "GitHub (Plan 5)".
- **UI**: `cp-ui/`, React 19 + Vite.
````

### 2. Repository Structure: placeholder and scripts

Find:

````text
├── scripts/                # install-railpack.sh, smoke-worker.sh, smoke-prod.sh, e2e-temporal.sh, compare-api.sh
````

Replace with:

````text
├── infra/github/no-key     # placeholder the prod compose mounts while the GitHub App is off; never a key
├── scripts/                # install-railpack.sh, smoke-worker.sh, smoke-prod.sh, e2e-temporal.sh, compare-api.sh,
│                           # github-webhook-replay.sh (signs and sends a payload to the local API), webhook-only-proxy.go
````

### 3. Production

Find:

````text
- A one-shot **`migrate`** service runs `migrate up` before the API and the worker start (a Node-era DB must be baselined first).
````

Replace with:

````text
- The **GitHub App** is optional; without `GITHUB_APP_ID` the stack starts with it off. Its private key is a compose file secret, mounted read-only at `/run/secrets/github-app.pem` from two host copies, both mode 0400: `GITHUB_APP_API_KEY_FILE` owned by 65532:65532 (the API's user) and `GITHUB_APP_WORKER_KEY_FILE` owned by root:root (the worker is root without capabilities, so it cannot read the API's copy). The compose file sets `GITHUB_APP_PRIVATE_KEY_FILE` itself and blanks `GITHUB_APP_CLIENT_SECRET` and `GITHUB_WEBHOOK_SECRET` for the worker. After swapping a key at the same path `restart api worker`; a changed path alone does not make compose recreate the containers. Runbook: `runbook/github-app.md` "Production App".
- A one-shot **`migrate`** service runs `migrate up` before the API and the worker start (a Node-era DB must be baselined first).
````

### 4. Deploy claim order: push deployments exist now

Find:

````text
 Nothing writes push deployments yet (Plan 5 Task 6).
````

Replace with:

````text
 Push deployments come from the webhook (see "GitHub (Plan 5)"). Any future purge of `Deployment` rows must keep the `commitSha` of push deployments: the webhook's replay protection reads them (CTO-9).
````

### 5. New architecture section, before "Containers and networks"

Find:

````text
### Containers and networks

````

Replace with:

````text
### GitHub (Plan 5)

One GitHub App per environment (Contents and Metadata read-only, event `push`; "Only on this account", GATE-SEC-2 (5)). `internal/github` is the only package that calls GitHub. No GitHub credential is stored: user tokens live in the connect handler only, installation tokens (1 hour) in the API's memory and inside one worker activity.

- **Data (migration 00008):** `GithubInstallation` (one row per installation, linked to one user: `userId`, `installationId` unique, `accountLogin`, `accountType`, `linkedByGithubUserId`, `linkedByLogin`, `suspendedAt`, `removedAt`); `Service."githubRepoId"`, `"githubInstallationId"` (FK, set null), `"autoDeploy"` (default false), `"lastPush"` (JSONB `{sha, outcome, deploymentId, at}`); `Deployment."trigger"` (`manual`|`push`), `"commitMessage"`, `"commitAuthor"`, `"sourceRepo"` (`owner/name` when queued, never a URL, in no answer); `GithubDelivery` (webhook deliveries, purged by the worker after 7 days). A `githubRepoId` without a `githubInstallationId` means access was removed; both null means not linked.
- **Linking:** a service created from the picker has auto-deploy on; linking an existing one leaves it off. A disconnect, an uninstall or a deselected repository nulls only `githubInstallationId`. Linking, unlinking and disconnecting never deploy and never stop a container.
- **Private clones** (`internal/worker/build/gitauth.go`): a service with a `githubRepoId` is cloned with an installation token that `BuildImage`/`Detect` mint inside the activity, narrowed to that repository and `contents: read`. Only `git clone` and `git fetch` get it, through `runtime.ExecRunner.RunGit`: `GIT_CONFIG_COUNT/KEY_0/VALUE_0` in git's environment (`http.https://github.com/.extraheader`), never an argv, a URL, `.git/config`, a `Spec`, a result, an error, a log line or Temporal history; git still gets no inherited `GIT_*` variable. It is scrubbed (raw, base64, header, `x-access-token:`) and revoked right after the git steps on a detached 5 s context (a failed revoke is a WARN with the installation id). The clone URL is GitHub's current one for the repository id and must be exactly `https://github.com/<owner>/<name>`; after a rename or transfer a successful build stores it, only while the service still has the URL and the `githubRepoId` the build started with (`store.UpdateRepoURLIfUnchanged`). Submodules are not fetched. Services without a `githubRepoId` clone anonymously as before (`repo_unreachable`).
- **Clone failures of a linked service** (it never clones anonymously): `github_access_revoked` (non-retryable): no usable installation (removed, suspended or another user's), a mint or lookup GitHub refuses with 403/404, "repository not found" from git, or a git 403 that says access is refused. `github_unavailable` (retried, each attempt with a new token): an outage, a rate limit, any other git 403, or a 401 on a token minted a moment ago. `worker_misconfigured` (non-retryable, worker ERROR): the worker has no App, or GitHub refuses the App itself. A detect preview ends with the same codes, except that an outage on every attempt is `detect_unavailable`.
- **Deploy on push:** `POST /webhooks/github` (see API Endpoints) queues a `trigger='push'` deployment of the pushed commit through the outbox and marks the service's still `queued` push deployments `failed` (superseded); the claim order above decides the rest. A revocation cancels nothing: a build past its clone finishes, and the running container stays.

### Containers and networks

````

### 6. Environment variables: GitHub App (production key)

Find:

````text
(absolute path of the `.pem`, kept outside the repo; RSA of 2048 bits or more, PKCS#1 or PKCS#8)
````

Replace with:

````text
(absolute path of the `.pem`, kept outside the repo; in production set by the compose file, which reads the two host paths `GITHUB_APP_API_KEY_FILE` and `GITHUB_APP_WORKER_KEY_FILE`; RSA of 2048 bits or more, PKCS#1 or PKCS#8)
````

### 7. API Endpoints: routes without a Bearer token

Find:

````text
All routes except `/healthz`, `/readyz`, `/auth/*` and `/dev/login` need
````

Replace with:

````text
All routes except `/healthz`, `/readyz`, `/auth/*`, `/webhooks/github` (signed) and `/dev/login` need
````

### 8. API Endpoints: per-address limits

Find:

````text
burst 30) routes are rate limited per client IP, each class in its own bucket
````

Replace with:

````text
burst 30), `POST /github/installations` and GitHub webhook routes are rate limited per client IP, each class in its own bucket
````

### 9. GET /services

Find:

````text
`connected` is false while the installation is suspended, and when it was removed (`installationId` and `accountLogin` are then null)
````

Replace with:

````text
`connected` is false while the installation is suspended, and when it was removed or no longer includes the repository (`installationId` and `accountLogin` are then null)
````

### 10. GET /services: lastPush

Find:

````text
Every answer with a service has it; the stored ids are never top-level
````

Replace with:

````text
Every answer with a service has it; the stored ids are never top-level. `lastPush` is null or `{sha, outcome, deploymentId, at}`, what became of the newest push (outcome `queued`, `skipped_ci`, `duplicate_commit`, `rate_limited` or `auto_deploy_off`)
````

### 11. PATCH /services/:id/settings: the GitHub part

Find:

````text
Plan 5 Task 4, repo services only: `github` `{installationId, repoId}` links the service to the repository its `repoUrl` names (owner/name without regard to case, optional `.git`; otherwise 400 field `github`) and leaves auto-deploy off; on an empty service it also sets `repoUrl` and the branch (`github.branch`, which must exist, else the repository's default branch; 400 field `branch`); `github: null` unlinks, keeping `repoUrl`; `autoDeploy` `true` needs a link with a live installation (400 field `autoDeploy`). Changing `repoUrl` to another repository unlinks the service in the same transaction. None of these deploys; link errors are those of `GET /github/repos`.
````

Replace with:

````text
Plan 5 Task 4, repo services only: `github` `{installationId, repoId}` links the service to the repository its `repoUrl` names (owner/name without regard to case, `.git`, trailing slashes or credentials; otherwise 400 field `github`). The id the service already has is also accepted after a rename on GitHub, when the body has no `repoUrl`; the current URL is then stored. A new link starts with auto-deploy off unless `autoDeploy` is in the body; linking the same repository id again keeps it. On an empty service it also sets `repoUrl` and the branch (`github.branch`, else the default branch; it must exist, 400 field `branch`). `github: null` unlinks and keeps `repoUrl`. `autoDeploy: true` needs an `app` service and a link whose installation was not removed (a suspended one is accepted), else 400 field `autoDeploy`. A `repoUrl` that names another owner/name, a renamed repository's new name included, unlinks the service in the same transaction unless `github` is sent with it. None of these deploys; link errors are those of `GET /github/repos`, 10/min per user.
````

### 12. GET /services/:id/detect/:runId: codes

Find:

````text
`repo_too_large`, `worker_misconfigured`, `detect_unavailable`, `detect_timeout`) and `hints`
````

Replace with:

````text
`repo_too_large`, `github_access_revoked`, `worker_misconfigured`, `detect_unavailable`, `detect_timeout`) and `hints`
````

### 13. GitHub routes: intro

Find:

````text
Every route answers 404 `github_not_configured` while `GITHUB_APP_ID` is unset.
````

Replace with:

````text
Every route, the webhook included, answers 404 `github_not_configured` while `GITHUB_APP_ID` is unset. A `github` link on `POST /services` or in the settings does too.
````

### 14. POST /github/installations

Find:

````text
- `POST /github/installations` - `{code, state, installationId?}` from the callback page: exchanges the code, checks which installations of this App the GitHub user can access, and links `installationId`, or all of them without it; answers 200 with a status body. The user token is used in this handler only and never stored. GitHub is read before anything is linked. 400 `github_state_invalid` (missing, expired, used, another user's), `github_code_invalid`, `github_email_unverified`, `invalid_request`; 403 `github_installation_forbidden` (the GitHub user cannot see it); 409 `github_installation_linked` (another Infra Pilot user holds one; the others are still linked), `github_access_revoked`; 503 `github_unavailable` (an outage, with `Retry-After` when GitHub names one, or a wrong App setup on this server, logged as ERROR `github call failed`). Shares the login routes' per-IP bucket, plus 10/min per user
````

Replace with:

````text
- `POST /github/installations` - `{code, state, installationId?}` from the callback page: exchanges the code, reads which installations of this App the GitHub user can see, and links `installationId`, or without it every one it may. Answers 200 with a status body plus `linked: [ids]` and `skipped: [{installationId, accountLogin, reason}]`: `linked_elsewhere` (another Infra Pilot user holds it), `disconnected` (this user removed it here or on GitHub; naming its id links it again), `not_account_owner` (someone else's personal account), `unsupported_account` (neither a user nor an organisation). A personal account links only for the GitHub user who owns it; an organisation's for anyone who sees it, which is safe only while the App is "Only on this account" (GATE-SEC-2 (5)). The user token is used in this handler only and never stored. GitHub is read before anything is linked; the `state` is used up either way. 400 `github_state_invalid` (missing, expired, used, another user's), `github_code_invalid`, `github_email_unverified`, `invalid_request`; with `installationId` also 403 `github_installation_forbidden` (not visible, or refused for the reasons above) and 409 `github_installation_linked`; 409 `github_access_revoked`; 503 `github_unavailable` (an outage, with `Retry-After` when GitHub names one, or a wrong App setup on this server, logged as ERROR `github call failed`). Its own per-IP bucket (burst 5, one per 6 s), plus 10/min per user
````

### 15. GET /github/repos

Find:

````text
- `GET /github/repos?installationId=&q=&page=` - `{repos: [{id, fullName, private, defaultBranch, pushedAt}], hasNext}`, last pushed first, 100 per page (`page` 1 to 10), `q` filters `fullName` without regard to case. Every page of GitHub's list is read (at most 1,000 repositories). 404 `github_installation_not_found` (not the caller's), 409 `github_access_revoked`, 503 `github_unavailable` (as above), 400 `invalid_request`. A 401 to the cached installation token drops it and retries once. 30/min per user, shared with the branches
````

Replace with:

````text
- `GET /github/repos?installationId=&q=&page=` - `{repos: [{id, fullName, private, defaultBranch, pushedAt, archived, empty}], hasNext, truncated}`, last pushed first, 100 per page (`page` 1 to 10), `q` filters `fullName` without regard to case. GitHub's whole list is read, 4 pages at a time, at most 1,000 repositories (`truncated` when there are more; a search does not find those), and kept in memory for a minute per installation; a connect, a disconnect, a webhook event that changes access or a refused token drops it. Repositories GitHub disabled are left out. `empty` is a hint (size 0). 404 `github_installation_not_found` (not the caller's), 409 `github_access_revoked`, 503 `github_unavailable` (as above), 400 `invalid_request`. A 401 to the cached installation token drops it and retries once. 30/min per user, shared with the branches
````

### 16. GET /github/repos/:repoId/branches

Find:

````text
- `GET /github/repos/:repoId/branches?installationId=&page=` - `{branches: [names], defaultBranch, hasNext, hiddenBranches}`: names `gitsrc.ValidBranch` refuses are left out and counted for the page read; a default branch among them is null. Same errors, plus 404 `github_repo_not_found` for a malformed id
````

Replace with:

````text
- `GET /github/repos/:repoId/branches?installationId=&page=` - `{branches: [names], defaultBranch, hasNext, hiddenBranches, empty, truncated}`, cached like the repositories: names `gitsrc.ValidBranch` refuses are left out and counted for the page read; a default branch among them is null. `empty` (page 1): the repository has no commits. `truncated` (page 10): there are more than 1,000 branches; one that is not listed can still be used by name. Same errors, plus 404 `github_repo_not_found` for a malformed id
- `POST /webhooks/github` - the App's webhook, no Bearer token: `X-Hub-Signature-256` over the raw body (at most 5 MiB, else 413 `request_too_large`) is checked before anything else (401 `invalid_signature`). 300/min per address, burst 100, its own bucket; a bad signature costs 10. Answers `{outcome, deployments}`: 202, or 200 for `duplicate_delivery` and `pong`; a body that does not parse is 400 `invalid_request`. A push queues a deployment of its head commit for every `app` service linked to that repository id and branch through the payload's installation, when the installation's user owns the service and auto-deploy is on. Not deployed: tags and deleted branches (`ignored_ref`); `[skip ci]`, `[ci skip]`, `[no ci]`, `[skip deploy]`, `[deploy skip]` or `***NO_CI***` in the head commit's message, in any letter case (`skipped_ci`; `[skip actions]`, `[actions skip]` and `skip-checks: true` do not count); a commit that already had a push deployment of the service (`duplicate_commit`, a force push back to it included); more than 20 push deployments per installation in 10 minutes (`rate_limited`). Otherwise `deployed:<n>`, or the first service's reason. `installation` (deleted, suspend, unsuspend) and `installation_repositories` (removed) change access: the next build fails `github_access_revoked`. The delivery and its effects are one transaction, retried on deadlock and limited to 20 s; a 500 means nothing was recorded, so it can be redelivered on GitHub, which never does that by itself. The body, the headers and the signature are never logged. Metric: `cp_github_webhooks_total{event,outcome}`
- For tests, `scripts/github-webhook-replay.sh <payload.json> [--event push]` sends a signed payload to the local API; `go run ./scripts/webhook-only-proxy.go` is the only thing a tunnel may point at (`runbook/github-app.md`)
````

### 17. GET /deployments: commitMessage and commitUrl

Find:

````text
one line of at most 200 characters, cleaned by `QueueDeployment`), `commitUrl` (the commit on GitHub, from `builtCommitSha`, else a 40-hex `commitSha`; null unless the service's `repoUrl` is a plain `https://github.com/owner/name`)
````

Replace with:

````text
one line of at most 200 characters, the first with visible text, cleaned by `QueueDeployment`), `commitUrl` (the commit on GitHub, from `builtCommitSha`, else a 40-hex `commitSha`, in the repository the service was built from when the deployment was queued: `Deployment."sourceRepo"`, owner/name only; null for deployments before migration 00008 and for a service whose `repoUrl` was not a plain `https://github.com/owner/name`)
````

## Apply only when the code has them

Two Task 6 rulings are not in the code at `716403c`. Apply these after the replacements above, once their fixes are merged. Task 7 (the UI) adds its own text.

### 18. After the fix for "`lastPush` for the same commit again" (decisions.md "Plan 5 Task 6 rulings")

Find:

````text
(`duplicate_commit`, a force push back to it included)
````

Replace with:

````text
(`duplicate_commit`, a force push back to it included; `lastPush` stays as it is when the sha is the one it already holds)
````

### 19. After the fix for "`installation_repositories` `added`"

Find:

````text
`installation_repositories` (removed) change access: the next build fails `github_access_revoked`.
````

Replace with:

````text
`installation_repositories` (removed) change access: the next build fails `github_access_revoked`; `added` only drops the cached repository list.
````
