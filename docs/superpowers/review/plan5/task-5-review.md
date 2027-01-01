# Plan 5 Task 5: Security + Staff review

Commit: `2f549c0` `feat(go): Plan 5 Task 5, private GitHub clones`. The engineer's record names `957b4fa`, its worktree commit.

## Verdict

**FIX ROUND (small).** One medium finding to fix (R1) and one cheap low to fix with it (R2). No token leak, no anonymous clone of a linked service and no scope escape was found. R3 to R5 are low and may be deferred by the CTO.

- Security: `RESULT: FINDINGS (2 low: R2, R3)`
- Staff: `RESULT: CHANGES REQUESTED (1 medium: R1, 2 low: R4, R5)`

## Findings

### [STAFF-R1] medium, CONFIRMED (our handling); PLAUSIBLE (how often GitHub does it). A 401 on a just-minted token is a permanent "lost access"
- where: `control-plane-go/internal/worker/build/gitauth.go:43` (`AppTokens.CloneToken`), `gitauth.go:200` (`gitAuthStep`); classification from `internal/github/client.go` `statusError`.
- scenario: the mint answers 201, then `GET /repositories/{id}` or git's first request answers 401 because GitHub does not accept the new token yet. octokit/auth-app.js issue #65 and the Octokit handbook report such 401s right after creation. The build fails non-retryable `github_access_revoked` and tells the owner to reconnect a repository that is fine. A push deploy (Task 6) would stop with nobody watching.
- evidence: scratch tests `TestRevFreshToken401` (API 401) and `TestRevGit401` (git "could not read Username") both get `GithubAccessRevoked, retryable: false`. The commit's own subtest "refused token" pins this behaviour.
- why a retry is safe: access really gone answers 404, 403 or 422 on the next attempt's mint, or 404 "repository not found" from git, and those stay non-retryable. T2-3 already treats a repeated 401 on an installation token as `ErrUnavailable`.
- fix: in `CloneToken`, a 401 from `Repo` becomes `*github.UnavailableError{Op, Status: 401}` (the token is still returned and revoked). In `gitAuthStep`, split git's words: "repository not found" / "repository '...' not found" stays `ErrAccessRevoked`; "authentication failed" / "could not read username" becomes `ErrUnavailable`. Do not change `statusError` (the API relies on it). Tests: API 401 and git 401 retryable with the `github_unavailable` line, 403/404/422 unchanged, "refused token" updated. The last-attempt sentence "GitHub did not answer" is slightly off for a 401; acceptable.

### [SEC-R2] low, CONFIRMED. The renamed URL is stored without checking that the link is still the one that was built
- where: `control-plane-go/internal/store/services.go:310` (`UpdateRepoURLIfUnchanged`), called from `internal/workflows/activities.go` `storeRenamedRepo`.
- scenario: the condition is the old URL only. A build of repository 55 runs; meanwhile the owner unlinks, or links repository 77 under the same stored URL (the old name was reused after the rename). The build of 55 then writes 55's new URL over the service. After a relink the next build corrects it. After an unlink it stays, and the service then builds anonymously from a URL the owner did not choose.
- evidence: scratch test `TestRevRelinkDuringBuild`, both cases overwrite the URL. An owner's change of the URL itself is handled correctly.
- fix: add `repoID int64` and `AND "githubRepoId" = $4`; pass `job.GithubRepoID`; extend both tests.

### [SEC-R3] low, CONFIRMED. `gitAccess` prints the token when it is formatted directly
- where: `control-plane-go/internal/worker/build/gitauth.go:62`. `secrets []string` holds the plain forms.
- scenario: `%+v` on a `*gitAccess` or `gitAccess` shows the token (scratch test `TestRevAccessPrints`). Nothing in the commit does this, and `%+v`/`%#v` of a `Builder` is safe (pointer). It is the trap `Token` and `GitAuth` were built to avoid.
- fix: `Format` and `LogValue` on `gitAccess` returning `[REDACTED]`, plus one test line.

### [STAFF-R4] low, CONFIRMED (our mapping); PLAUSIBLE (occurrence). A 403 from git is called a network error and retried
- where: `gitauth.go:200`, `builder.go` `gitNotFoundRe`.
- scenario: git answers "The requested URL returned error: 403" (e.g. "Write access to repository not granted"). The build writes "Cloning the repository failed (network or host error). [clone_failed] Retrying." for up to 6 attempts. Rare, because `GET /repositories/{id}` normally refuses first.
- fix: in `gitAuthStep` only, a git 403 becomes `ErrAccessRevoked`. Not for unlinked services.

### [STAFF-R5] low, CONFIRMED (mapping). A rename between the lookup and the clone ends non-retryable
- where: `gitauth.go:200`.
- scenario: the repository is renamed in the second between `Repo` and `git clone`; git gets a refused redirect and the owner reads "Enter its current URL in Settings", although another attempt would fetch the current URL by id. The refused redirect itself is right.
- fix: for a linked service map `ReasonRepoRedirect` to a retryable error, or accept the window. Backlog is fine.

### Requirement for Task 4 (not a defect here)
Nothing in the API can link a service yet, so this is not reachable today. Once Task 4 lands, a linked service whose `repoUrl` was edited still builds the linked repository and writes its URL over the edit. Task 4 must unlink, or refuse, on a changed `repoUrl` in the same locked transaction, and must compare URLs as `repoPath` does (case, `.git`, trailing slash, credentials). A Settings form opened before a rename sends the old URL back; that must not silently unlink the service.

## What was checked and holds

1. **Leaks.** The token reaches git only through the three `GIT_CONFIG_*` variables of `clone` and `fetch`. Argv, clone URL, `.git/config`, build log, worker log, error chain, result JSON and the Temporal failure proto are covered by tests that fail when scrubbing is removed. Inherited `GIT_TRACE*`/`GIT_CONFIG_*` are dropped. Output split byte by byte is scrubbed (`TestRevChunked`), and `tail()` drops a cut first line, so no half token survives. GitHub's token alphabet cannot give `+` or `/` in the base64, so no percent-encoded form is missing. No file holds the token after a crash; it expires within the hour. Heartbeats are fixed words.
2. **Scope.** Mint body is exactly `repository_ids:[55]`, `contents: read`. git's own URL matching applies the header to `https://github.com/` only. The clone URL must have `Host == "github.com"`, so lookalike, userinfo, port, case, trailing dot and query fail. Linked clones still use `Builder.clone`: address pin, no redirect, no proxy. Submodules are not fetched.
3. **No anonymous clone.** Installation 0, no token source, a runner without `RunGit`, a mint error and a bad clone URL all stop before any command. Each attempt reads the ids again. Legacy `docker` services take the same path. If a service is unlinked between `GetService` and `ServiceGithubAccess` in `Detect`, it clones anonymously as an unlinked service, which is correct by then.
4. **Revocation.** Once on success, failure, cancel, git step timeout and activity deadline (`TestZTimeoutRevokes`), on a live detached 5 s context. Only local git commands (`switch`, `rev-parse`) follow. Each call mints its own token and never touches `TokenCache`, so no other build or the API can lose one. A mint whose answer is lost leaves an unrevoked token nobody holds.
5. **Rename/transfer.** Access is by numeric id and by an installation that is live and linked to the project's owner; a service cannot use another user's installation. After a transfer out of the installation the mint is refused and nothing is built or stored. See R2 for the store race.
6. **Classification.** With a real git: an empty repository and a missing branch on a linked service say "branch not found"; a missing repository says lost access. 403/404/422 on the mint, rate limits and 5xx map as ruled. See R1, R4, R5.
7. **Determinism.** No change to `deploy.go`, `DetectWorkflow`, `replay_test.go` or `testdata`; replay tests pass. GitHub down on all 3 detect attempts ends as `detect_unavailable` (`TestZDetectDown`).

## Rulings on the record's deviations

| # | Ruling |
|---|---|
| 1 `GitAuth` in `gitsrc`, hidden header | Accept |
| 2 `Revoke` returns an error; token may come with an error | Accept |
| 3 Revoke right after the git steps | Accept: shorter life, before any tenant code |
| 4 Real-git test | Accept: better than planned |
| 5 "Repository not found" is `github_access_revoked` | Accept for not-found; **reject** for authentication failures (R1) |
| 6 Installation 0 before the missing token source | Accept |
| 7 Stored URL form kept; case and `.git` are not a rename | Accept |
| 8 GitHub calls come out of the clone's 60 s | Accept: worst case fits `DetectBudget` |
| 9 `detect_unavailable` after every attempt | Accept: the UI has a fitting sentence, and no workflow change is needed |
| 10 Last-attempt sentence | Accept |
| 11 CLAUDE.md not edited | Accept; the controller applies the text, adjusted for R1 and R2 |

**Open question ("private repositories are not supported yet").** Reword it, in Task 7 together with the UI. No user can link a repository before Task 4, so it is not wrong yet, but it must not ship with Plan 5. Proposed, true with the integration on or off: "Repository not found, or it is private. Check the URL and branch; a private repository must be connected through GitHub. [repo_unreachable]". Change `msgRepoNotFound`, its test in `detect_test.go` and `repo_unreachable` in `errors.ts` in one commit. The sentence about private image registries stays.

## Check results (from `control-plane-go/`)

- `go build ./... && go vet ./...`: exit 0, no output.
- `go test -count=1 -race -p 2` on the touched packages:
  ```
  ok  infrapilot/internal/runtime        485.602s
  ok  infrapilot/internal/worker/build   11.482s
  ok  infrapilot/internal/worker/outbox  8.416s
  ok  infrapilot/internal/workflows      52.682s
  ok  infrapilot/internal/store          5.774s
  ok  infrapilot/internal/github         2.095s
  ok  infrapilot/cmd/worker              4.099s
  ok  infrapilot/internal/gitsrc         1.440s
  ok  infrapilot/internal/testutil       42.552s
  ```
- `golangci-lint run`: `0 issues.`
- `gosec -quiet -exclude=G204 ./...`: no output.
- `gitleaks git --log-opts="2f549c0^!"`: `no leaks found`.
- `govulncheck ./...`: `No vulnerabilities found.`
- Mutants: 7 compiled and all were killed (stored instead of checked installation id in `Detect`, detached revoke, exact host, scrub list, missing token source, header scope, installation id in `BuildImage`). The engineer's 17 were not repeated.
- Not checked: a live private clone (gate), the worker image's own git version, `go test ./...` over the untouched packages.

Scratch tests (not committed): `/private/tmp/claude-501/s/560865580117/scratchpad/t5rev/` (`wf_rev_test.go`, `b_rev_test.go`, `b2_test.go`, `w2_test.go`; run with `go test -overlay overlay.json` or `o2.json`). `TestRevFreshToken401`, `TestRevGit401`, `TestRevRelinkDuringBuild` and `TestRevAccessPrints` fail today and should pass after the fixes.
