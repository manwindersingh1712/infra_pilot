# Plan 5 Task 4: Engineer record

Commit: `feat(go): Plan 5 Task 4, GitHub repo pickers and provenance` (on top of Task 5). This record stays uncommitted (brief rule 11).

## Built
- `internal/api/githubrepos.go`: `GET /github/repos`, `GET /github/repos/{repoId}/branches`, `withInstallationToken` (one retry after a 401, then 503), reading a repository for a create or link, `commitURL`, the `github` object (`serviceAnswer`, used by every answer that holds a service).
- `internal/api/githublink.go`: the `github` and `autoDeploy` settings; `applySource` writes them with `repoUrl`/`branch` under the service lock.
- `POST /services {github}`; `store.NewService` has the link fields.
- `Service.GithubRepoID`/`GithubInstallationID` are `json:"-"` (T1-3). `commitUrl` on deployments.
- `store.commitText`: `QueueDeployment` cleans title and author itself, so Task 6 cannot forget it.
- `Server.githubTokens` is the API's token cache: Task 6 calls `s.githubTokens.Invalidate(id)`.

Coordinator's request (Task 5): changing `repoUrl` to another repository clears both ids and auto-deploy in the same transaction. `TestRepoURLChangeUnlinks` checks the stored ids and `ServiceGithubAccess`. URLs are compared like the worker's `repoPath`: an unchanged URL, or one that differs in case, `.git`, trailing slashes or credentials, stays linked.

**Settings form opened before a rename, saved after a build stored the new URL:** the UI sends only the fields that differ from what it loaded (`settingsDiff` in `ServiceSettingsTab.tsx`), so the old URL is not sent; the link and the new URL stay (`TestRepoRenamedWhileEditing`). Typing the new name by hand also keeps the link. Not covered: a client that explicitly sends the old name (an API client sending every field, or a user re-spelling the old URL in that stale form). The API cannot tell it from a real change, so it unlinks; the answer then shows `github: null`. Task 7 should keep sending only changed fields and should say so when a save unlinks.

## Deviations and choices
1. **Repo list:** GitHub cannot sort or filter it, so all its pages (at most 10, 1,000 repositories) are read per request and the API cuts its own pages of 100. Otherwise "last pushed first" and `q` would only hold within one GitHub page.
2. **Create and link use a token narrowed to the one repository**, not the cached one, and revoke it afterwards. An installation token also reads every public repository, so a repository outside the installation would otherwise link and never deploy. It answers 409 `github_access_revoked`. This relies on the 422 behaviour the gate still has to check live.
3. **`InstallationForUser`** runs before the GitHub calls and, for settings, again in the transaction. Create does not call `SetServiceGithub`: a create inside a transaction would break the retry of defaulted names. The INSERT itself stores the installation only when it is live and the project owner's, else NULL (what a disconnect leaves).
4. Not in the plan: 10/min per user for creates and links that read GitHub; 404 `github_repo_not_found` for a malformed repo id; 400 field `branch` for a top-level `branch` beside `github` on an empty service.
5. Linking a service again to the repository id it already has keeps its auto-deploy; any other link starts with it off.
6. `autoDeploy: true` also needs a live installation, not only a repo id.
7. Only 1,000 branches are listed. Beyond that the default branch is accepted unseen; another one is refused as unknown.
8. `installationId` and `accountLogin` are null in `github` after a disconnect.

## Tests
All tests the plan lists, plus others for refusals, rate limit, `connected`, and the integration being off. `TestCommitMessageSanitised` is in `internal/store`, next to the code. The tests were written first but were only seen failing to compile, so 16 mutants were run on a scratch copy: 13 were killed at first and the other 3 after tests were added for them.

## Open questions
- A repository renamed on GitHub while the service is unlinked cannot be linked until its URL is changed (the names differ). Accept the stored repo id instead?
- `commitUrl` uses the service's current `repoUrl`: after a change of repository, older deployments link to commits the new one does not have.

## Checks (from control-plane-go/)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race -p 2 ./internal/api ./internal/store ./internal/github`: all ok
- `go test -short ./...`: all ok
- `golangci-lint run`: 0 issues
- `gosec -quiet -exclude=G204 ./...`: exit 0, no findings
- `gitleaks git --log-opts=HEAD~1..HEAD`: see the final report

# Fix round

Commit: `fix(go): Plan 5 Task 4 review fixes` on branch `p5-t4fix`, rebased onto `994caf5` (Task 5 fixes included). A second, test-only commit adds the 401 case to `TestGithubListsAreCached`: a mutation run after the first commit showed it was not covered, and commits are not amended. 22 mutants of the fixes: all killed with that test. The new tests first failed to compile (new names), so the mutants are the evidence that they fail without the fixes. Rulings: decisions.md "Plan 5 Task 4 review rulings".

| Finding | Fix | Tests |
|---|---|---|
| T4-1 | `internal/api/githubcache.go`: lists are cached for 60 s per installation (branches per repository and page), one read at a time per list, at most 200 lists, metadata only. `github.AllRepos` reads page 1, then the others 4 at a time. 4 MiB answer cap for the two list calls only | `TestGithubListsAreCached`, `TestGithubListSingleFlight`, `TestGithubListCacheIsBounded`, `TestListReposReadsPagesConcurrently`, `TestAllRepos`, `TestListBodyCap`, `TestConnectDropsCachedLists` |
| T4-2 | A link whose repo id equals the stored one is accepted after a rename and stores GitHub's current URL in the same transaction, unless the body has a `repoUrl`. Auto-deploy is compared with the stored id, so `{repoUrl: <new name>, github: {same id}}` keeps it. A typed other name alone still unlinks | `TestLinkRenamedRepository` |
| T4-3 | `autoDeploy: true` on any type but `app`: 400 field `autoDeploy`, "Switch this service to auto-detect first." | `TestAutoDeployNeedsAnApp` |
| T4-4 | `github.HasBranch` reads the one branch. The old name of a renamed branch (GitHub redirects it) counts as missing, since a clone of it fails | `TestHasBranch`, `TestCreateFromGithubUnknownBranch` |
| T4-5 | `Deployment."sourceRepo"` in migration 00008, filled in SQL by the insert behind `QueueDeployment` and `CreateDeployment`; not in any answer. `commitUrl` is built from it | `TestDeploymentSourceRepo`, `TestDeploymentCommitURL`, `TestMigration00008Github` (up, down, up) |
| T4-6 | The first line with something visible; zero-width and tag characters dropped, U+200D kept | `TestCommitMessageSanitised` |
| T4-7 | `truncated` on both lists; `archived` and `empty` on a repository; disabled ones left out; `empty` also on the branches answer | `TestGithubRepoFlags` |
| T4-8 | Text for Task 8 below | |
| I-1 | The Task 5 fix (`UpdateRepoURLIfUnchanged` compares `githubRepoId`) closes the race: a build of repo 1 no longer matches a service linked to repo 2, whatever its URL | Task 5's tests |
| I-2 | Disconnect drops the token and the lists | `TestGithubListsAreCached` |

I-3 (UI) and I-4 (every settings PATCH deletes detect runs) are unchanged. The review's race and revocation checks are now tests: `TestLinkRacesDisconnect`, `TestGithubTokenRevokedAfterCancel`.

## Task 6 must know
- `s.githubTokens.Invalidate(installationID)` keeps its name and signature and now drops the lists as well. No change is needed in `webhooks.go`. Call it for `installation_repositories` **added** too, or a repository added on GitHub appears only after up to a minute.
- `QueueDeployment` fills `sourceRepo` by itself. `RecentPushCount`, `PushTargets` and the `QueueInput` fields are unchanged.
- `Server.githubTokens` is now a `*githubCache` (it embeds `*github.TokenCache`).

## Choices
1. A successful connect also drops the token and lists: the user may come back from changing the installation's repositories.
2. `empty` in the repository list is a hint from GitHub's `size` (0), which GitHub updates with a delay. `empty` on page 1 of the branches is exact, and only that one should block the user. With it, `defaultBranch` is null.
3. Linking an empty service without a branch now checks that the default branch exists (400 field `branch`), so a repository without commits cannot be linked.
4. `sourceRepo` is null for a URL with credentials or a query, as the plan asks for `commitUrl`.
5. `App.ListRepos` was replaced by `AllRepos`; nothing else used it. `golang.org/x/sync` (errgroup) moved from an indirect to a direct dependency, same version.
6. `TestBodyOverOneMiB` now uses an ordinary call, because list calls have the larger cap.
7. A list read does not end with the client that started it, since others may wait for it; it is bounded by 20 s.
8. The cache is per API process. With several API instances a webhook drops the lists of one only; the others expire within a minute.

The first round's text above is out of date where it says: branch check by pages (deviation 7), `commitUrl` from the current `repoUrl` (open question 2), and the rename question (open question 1, now answered by T4-2).

## Text for CLAUDE.md (Task 8)

`GET /services`, after `github`:
> `github` is null for a service not linked to GitHub, else `{installationId, repoId, fullName, accountLogin, connected}`; `connected` is false while the installation is suspended, and when it was removed or no longer includes the repository (`installationId` and `accountLogin` are then null). Every answer with a service has it; the stored ids are never top-level.

`PATCH /services/:id/settings`, the Plan 5 part:
> Plan 5 Task 4, repo services only: `github` `{installationId, repoId}` links the service to the repository its `repoUrl` names (owner/name without regard to case, `.git`, trailing slashes or credentials; otherwise 400 field `github`). The id the service already has is also accepted after a rename on GitHub, when the body has no `repoUrl`; the current URL is then stored. A new link starts with auto-deploy off unless `autoDeploy` is in the body; linking the same repository id again keeps it. On an empty service it also sets `repoUrl` and the branch (`github.branch`, else the default branch; it must exist, 400 field `branch`). `github: null` unlinks and keeps `repoUrl`. `autoDeploy: true` needs an `app` service and a link whose installation was not removed (a suspended one is accepted), else 400 field `autoDeploy`. A `repoUrl` that names another owner/name, a renamed repository's new name included, unlinks the service in the same transaction unless `github` is sent with it. None of these deploys; link errors are those of `GET /github/repos`, 10/min per user.

`GET /github/repos` and branches:
> - `GET /github/repos?installationId=&q=&page=` - `{repos: [{id, fullName, private, defaultBranch, pushedAt, archived, empty}], hasNext, truncated}`, last pushed first, 100 per page (`page` 1 to 10), `q` filters `fullName` without regard to case. GitHub's whole list is read, 4 pages at a time, at most 1,000 repositories (`truncated` when there are more; a search does not find those), and kept in memory for a minute per installation; a connect, a disconnect, a webhook event or a refused token drops it. Repositories GitHub disabled are left out. `empty` is a hint (size 0). 404 `github_installation_not_found` (not the caller's), 409 `github_access_revoked`, 503 `github_unavailable` (as above), 400 `invalid_request`. A 401 to the cached installation token drops it and retries once. 30/min per user, shared with the branches
> - `GET /github/repos/:repoId/branches?installationId=&page=` - `{branches: [names], defaultBranch, hasNext, hiddenBranches, empty, truncated}`, cached like the repositories: names `gitsrc.ValidBranch` refuses are left out and counted for the page read; a default branch among them is null. `empty` (page 1): the repository has no commits. `truncated` (page 10): there are more than 1,000 branches; one that is not listed can still be used by name. Same errors, plus 404 `github_repo_not_found` for a malformed id

`POST /services` is right as it is; a branch is checked by name with one call, however many there are.

`GET /deployments`, `commitUrl`:
> `commitUrl` (the commit on GitHub, from `builtCommitSha`, else a 40-hex `commitSha`, in the repository the service was built from when the deployment was queued: `Deployment."sourceRepo"`, owner/name only; null for deployments before migration 00008 and for a service whose `repoUrl` was not a plain `https://github.com/owner/name`)

`commitMessage`: "one line of at most 200 characters, the first with visible text, cleaned by `QueueDeployment`".
