# Plan 5 Task 4 review (Security + Staff + Product)

Commit `b78798c`, reviewed on `go-migration` at `7e1b85d`. Scratch tests: 9 tests against the engineer's fake GitHub and a throwaway Postgres, run with `-race`, not committed (`/private/tmp/claude-501/s/560865580117/scratchpad/t4rev/zz_rev_test.go.txt`). Live GitHub was only read without credentials, to measure the size and latency of public repository lists.

**Verdict: CHANGES REQUESTED.** 0 critical, 0 high, 1 medium, 7 low, 4 info. Security: no authorization hole, token leak or injection found. The medium is an availability problem of the repository list.

## Findings

### T4-1 medium, CONFIRMED (behaviour), PLAUSIBLE (on the real endpoint): the repository list is slow, and fails for large installations
`internal/api/githubrepos.go:139-151` (loop), `:30` (20 s), `internal/github/client.go:26` (1 MiB)

Every request, so every debounced search of Task 7, reads all pages one after the other.
- **Time.** Public org lists of 100 repositories took 1.5 to 2.45 s per page (6 pages, unauthenticated `GET /orgs/{org}/repos`, same repository objects; `/installation/repositories` itself was not measured). At 2.1 s per page a 1,000-repository installation answers 503 `github_unavailable` after 20.0 s, on every try (`TestRevSlowPages`). At those latencies anything above about 800 repositories never lists, and 200 repositories cost 3 to 5 s per search.
- **Size.** Real pages were 618 KB to 908 KB, against a cap of 1,048,576 bytes. A page above it is a permanent 503 with the ERROR `list repositories: response too large` (`TestRevBigPage`). Long names, topics or custom properties can get there.
- **Rate limit.** 1,000 repositories cost 11 calls per search including the mint (`TestRevManyCalls`). The user limit allows 1,800 searches an hour, about 18,000 calls, above GitHub's hourly limit for an installation (5,000 to 12,500). Builds read the repository with the same installation's limit, so they would fail too.

Fix:
1. Cache the merged list per installation in memory for about 60 s. Drop it wherever the token cache is invalidated, and on disconnect. Ownership is still checked on each request.
2. Read pages 2 to N with a small concurrency (4), N from `total_count`.
3. Raise the body cap for list calls to 4 MiB. The plan fixes 1 MiB, so this needs a CTO ruling.

Tests: 10 slow pages succeed; a second search makes no GitHub call; another user still gets 404 while the list is cached.

### T4-2 low, CONFIRMED: a renamed repository loses its link or auto-deploy
`internal/api/githublink.go:106-127`

`TestRevRename`, with a linked service whose repository was renamed on GitHub and not built since:
- (a) Linking again to its stored repo id is 400 "This service builds a different repository."
- (b) Typing the new name in Settings unlinks it and turns auto-deploy off. A private repository then clones anonymously and fails as `repo_unreachable`. The record's "typing the new name by hand also keeps the link" holds only after a build has stored the new URL.
- (c) `{repoUrl: <new name>, github: {same id}}` links, but turns auto-deploy off, against deviation 5: `repoID` was already cleared by `moved`.

Fix: accept a link whose `repo.ID` equals the stored id when `repoUrl` is not in the body, and store GitHub's current URL (see open question 1). For `auto`, compare with `cur.GithubRepoID`. Then Task 7 can repair (b) by sending both fields.

### T4-3 low, CONFIRMED: auto-deploy can be turned on for a legacy service, where it does nothing
`internal/api/githublink.go:43` (`NeedsRepo` includes legacy types)

`autoDeploy: true` on a linked `nodejs` service answers 200 with `autoDeploy: true` (`TestRevLegacyAuto`). Task 6 deploys only `app` services, so pushes are skipped silently, and converting later starts push deployments without a new choice. Fix: 400 `invalid_settings` field `autoDeploy`, "Switch this service to auto-detect first." Linking and `false` stay allowed.

### T4-4 low, CONFIRMED: a branch after the first 1,000 cannot be used
`internal/api/githubrepos.go:291-302`

It is refused as not existing, which is untrue, and checking a branch takes up to 10 calls. Fix: read the one branch with `GET /repos/{owner}/{repo}/branches/{branch}` (404 is "not found"). One call, exact, and the special case for the default branch goes away. The picker should allow typing a name.

### T4-5 low, CONFIRMED: an old deployment links to a commit of the wrong repository
`internal/api/deployments.go:30-46`

After `repoUrl` changed to `other/thing`, an older deployment answers `https://github.com/other/thing/commit/<old sha>` (`TestRevCommitURLAfterMove`). See open question 2.

### T4-6 low, CONFIRMED: commit text keeps invisible characters and can lose a title
`internal/store/deployments.go:54-78`
- `"\x00\nReal title"` becomes null: the first line is chosen before control characters are removed.
- A title of only zero-width spaces is stored and shows as blank. Unicode tag characters (U+E0000 block) are kept.

Control and bidi characters, invalid UTF-8 and the 200-character cut (at most 800 bytes) work. Fix: clean each line, then take the first that is not empty; also drop U+200B, U+2060, U+FEFF and the tag block. Keep U+200D, which emoji use.

### T4-7 low, CONFIRMED: the lists hide what the picker needs to explain
`internal/api/githubrepos.go:110-117, 152-169`
- Past 1,000 repositories the rest are missing even from a search, and nothing says so. Add `truncated: true`.
- An empty repository answers `defaultBranch: "main"` with `branches: []`. Creating from it is then 400 `branch`, while linking an empty service to it is 200 and its build fails. Task 7 must say "This repository has no commits yet."
- Archived repositories are not marked, and they never receive a push. Add `archived`, and leave out `disabled` ones.

### T4-8 low: CLAUDE.md
The routes, error codes and shapes match the code. To correct:
- "leaves auto-deploy off": not when the same repo id is linked again, or when `autoDeploy` is in the body.
- "needs a link with a live installation": a suspended installation is accepted.
- `installationId` is also null after the repository was removed from the installation.
- Not stated: the 1,000-branch limit, and that `repoUrl` with a renamed repository's new name unlinks.

### Info
- **I-1** `internal/store/services.go:319`: `UpdateRepoURLIfUnchanged` compares the URL only. If, during a build of repo 1, the service is linked to a new repo 2 that took the same name, the finished build writes repo 1's URL. The next build repairs it by id. Adding `AND "githubRepoId" = $4` closes it. PLAUSIBLE, not tested.
- **I-2** `disconnectGitHub` leaves the installation's token in the API's cache for up to an hour. It is not reachable through the API (ownership is checked first); calling `Invalidate` there is one line.
- **I-3** A create that races a disconnect answers 200 with `autoDeploy: true` and `connected: false`. Nothing deploys and no access is given; the UI should show the disconnected state at once.
- **I-4** Toggling `autoDeploy` deletes the service's detect runs, like every settings PATCH, so a preview open at that moment ends in 404.

## What was checked and held
1. **Authorization.** Foreign, malformed, removed and relinked installations are 404 before any GitHub call. With the installation unlinked, and with it handed to another user, between the check and the write: PATCH is 404 and writes nothing (settings included), create stores a null installation. A foreign private repo id and an unknown id give the same 409 on branches and on link, so existence is not revealed.
2. **Create and link.** The narrowed token is revoked after success and after the client cancels; a failed revoke logs the installation id only, and no token appears in the log or answer. No transaction is open during GitHub calls. The worst case is 20 s plus 5 s for the revoke, under the 30 s write timeout. An outage is 503 and writes nothing. Creating twice makes two services, as for other sources. Residual: a mint whose answer is lost cannot be revoked and lasts up to an hour.
3. **Claims about GitHub.** That an installation token reads public repositories, and the 422 for a repository outside the installation, are only simulated by the fake. Both stay on the gate's live list.
4. **Unlinking.** It agrees with the worker's `repoPath` for case, `.git`, slashes and credentials. Image and managed services are refused; `github: null` works with the integration off; sent together, `repoUrl`, `branch`, `github` and `autoDeploy` are checked again under the lock. Convert keeps the link and uses the same shape.
5. **Lists.** One retry after a 401, then 503. `hiddenBranches` and a null `defaultBranch` are right.
6. **Responses.** Create, list, get, rename, settings and convert share one shape. The canvas has its own small one without GitHub data. `commitUrl` accepts only `https://github.com/<owner>/<name>` and 40 hex characters.

## API for Task 7
The codes are enough, with these points for the UI:
- `github_access_revoked` covers an uninstalled app, a suspended one and a repository that is not selected. One sentence plus "Manage on GitHub" fits all three.
- Task 7's `errors.ts` list lacks `github_installation_not_found`, `github_repo_not_found` and the create error with `field: "branch"`, which carries no message.
- A settings PATCH can answer 404 for the installation, which must not read as "service not found".
- After a save that turns `github` to null, say that the service was disconnected and offer to connect again.

## Deviations
1. Read all pages, sort and filter here: **accept** the semantics, **with T4-1**.
2. Narrowed token for create and link: **accept**. It is stricter and matches what the worker can clone.
3. Check before and inside the transaction; create stores null after a race: **accept**.
4. Extra limits and codes: **accept**.
5. Linking the same id again keeps auto-deploy: **accept**; fix T4-2 (c).
6. `autoDeploy: true` needs an installation: **accept**; correct the text about suspended ones.
7. 1,000 branches: **reject**; use T4-4.
8. Null `installationId` and `accountLogin` after a disconnect: **accept**.

## Open questions (recommendations for the CTO)
1. **Renamed repository while unlinked:** accept the stored repo id, only when it equals the id GitHub returned and the body has no `repoUrl`, and store the current URL in the same transaction. The id identifies the repository more surely than its name, and the token already proves access. After `github: null` no id is stored, so the name rule stays.
2. **`commitUrl` after a repository change:** save the service's `repoUrl` on the deployment when it is queued (one nullable column, filled by the existing `INSERT … SELECT`) and build the link from it; null for older rows. A rename still works, since GitHub redirects. It needs a migration, so either add it in Task 6 or accept T4-5 in the backlog. It should not block this task.

## Required before approval
T4-1, T4-2 (a) and (c), T4-3, T4-4 and T4-8. T4-6 and T4-7 are cheap and best done in the same round. T4-5 waits for the ruling.

## Checks (from `control-plane-go/`, scratch tests removed)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race -p 2 ./internal/api ./internal/store ./internal/github`: exit 0. `ok infrapilot/internal/api 110.359s`, `ok infrapilot/internal/store 25.901s`, `ok infrapilot/internal/github 5.835s`
- `golangci-lint run`: `0 issues.`, exit 0
- `gosec -quiet -exclude=G204 ./...`: no output, exit 0
- `gitleaks git --log-opts="b78798c^!"`: `1 commits scanned.` `no leaks found`, exit 0

RESULT: CHANGES REQUESTED (1 medium, 7 low, 4 info)
