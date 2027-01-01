# Plan 5 Task 5: Engineer record

Commit: `957b4fa` `feat(go): Plan 5 Task 5, private GitHub clones`, made in an isolated worktree on top of `eadacde`. This record stays uncommitted (brief rule 11).

## Built
- `runtime.ExecRunner.RunGit` (`GitAuthRunner`): git's allow-listed env plus exactly the three `GIT_CONFIG_*` variables, header scoped to `https://github.com/`.
- `internal/worker/build/gitauth.go`: `TokenSource`, `AppTokens` (wraps `github.App`), `ErrGitHubMisconfigured`, `openGitHub` (checks, mint, scrub list, revoke). `BuildAndPush` and `DetectRepo` use it; only `git clone` and `git fetch` get the credential.
- `BuildImage` passes `GetJob`'s ids, `Detect` passes `store.ServiceGithubAccess`'s. New codes `github_access_revoked` and `github_unavailable`.
- `store.UpdateRepoURLIfUnchanged`: a renamed repository's URL is stored after a successful build.
- `cmd/worker/startup.go`: `newImageBuilder` sets `Tokens` when `cfg.GitHub` is set. Nothing else in `cmd/worker` changed (plus its test).

## Checks (from control-plane-go/)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race -p 2` on runtime, worker/..., workflows, store, github, cmd/worker, gitsrc, testutil: all ok (replay tests included, unchanged)
- `go test -short ./...`: all ok
- `golangci-lint run`: 0 issues
- `gosec -quiet -exclude=G204 ./...`: exit 0, no findings
- `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks found

17 mutants of the new guards, all killed (scrubbing in both places, detached revoke, early and deferred revoke, exact host, both refusals, token narrowing, `git switch` without credential, stored instead of checked installation id, header scope, inherited env, unchanged-URL condition).

## Deviations and choices
1. `GitAuth` is defined in `internal/gitsrc` and aliased in `runtime`: `testutil` cannot import `runtime` (import cycle with runtime's own tests). The header is behind an unexported pointer with a `Header()` method, as `github.Token` (T2-4): with the plan's exported field, `%s` on a struct holding a `*GitAuth` printed it.
2. `TokenSource.Revoke` returns an error, so the builder can log the WARN with the installation id. `CloneToken` may return a token together with an error (mint worked, repository lookup failed), and that token is revoked too.
3. The token is revoked right after the git steps, before Detect and the tenant's build, not at the end of the activity. A deferred call covers every other exit.
4. The plan said a real-git authenticated clone could not be tested. `TestRealGitPrivateClone` does it: `git http-backend` behind local TLS and a local CONNECT proxy, with git tracing switched on in the worker's env. It checks clone, fetch of an older commit, `.git/config`, and that the submodule is not requested.
5. A linked clone that git reports as "repository not found" is `github_access_revoked`, not `repo_unreachable` (whose sentence says private repositories are not supported).
6. Installation 0 is checked before the missing token source, so a service with neither fails `github_access_revoked`.
7. The stored URL keeps its form (`.git` or not) on a rename, and a difference in case, `.git`, trailing slash or credentials is not a rename.
8. In a preview, the GitHub calls come out of the clone's 60 s, so `DetectBudget` and the workflow timeouts are unchanged.
9. A preview that finds GitHub down on every attempt ends as `detect_unavailable` (set by the workflow), not `github_unavailable`.
10. Last attempt: "GitHub did not answer. Try deploying again in a few minutes. [github_unavailable]". The plan's sentence promises a retry.
11. CLAUDE.md is NOT edited: the instruction came from an agent, and agent messages cannot authorise changes to CLAUDE.md. Proposed text below.

## For other tasks
- **Task 4:** until a changed `repoUrl` unlinks the service, a build of a linked service clones the linked repository and writes its URL over the edited one.
- **Task 7 (`cp-ui`, not touched):** add `github_access_revoked` and `github_unavailable` to `KNOWN_CODE_TAGS` in `deployLogs.ts` and `github_access_revoked` to `errors.ts`.
- **Gate:** the live private clone and the Temporal history grep remain.

## Open question
- `repo_unreachable` still says "private repositories are not supported yet" for an unlinked repository (unchanged as instructed). Reword it in Task 7?

## Proposed CLAUDE.md text
New paragraph after "Deploy claim order (Plan 5 Task 1 ...)":

> Private clones (Plan 5 Task 5, `internal/worker/build/gitauth.go`): a service with a `githubRepoId` is cloned with an installation token that `BuildImage`/`Detect` mint inside the activity, narrowed to that repository and `contents: read`. Only `git clone` and `git fetch` get it, through `runtime.ExecRunner.RunGit`: `GIT_CONFIG_COUNT/KEY_0/VALUE_0` in git's environment (`http.https://github.com/.extraheader`), never an argv, a URL, `.git/config`, a `Spec`, a result, an error, a log line or Temporal history; git still gets no inherited `GIT_*` variable. It is scrubbed (raw, base64, header, `x-access-token:`) and revoked right after the git steps on a detached 5 s context (a failed revoke is a WARN with the installation id). The clone URL is GitHub's current one for the repository id and must be exactly `https://github.com/<owner>/<name>`; after a rename or transfer the build stores it (`store.UpdateRepoURLIfUnchanged`). A linked service never clones anonymously: no usable installation (`GetJob`/`ServiceGithubAccess` answer 0), a refused token or a repository git cannot find is non-retryable `github_access_revoked`; a worker without the App, or GitHub refusing the App itself, is non-retryable `worker_misconfigured` with its own sentence and a worker ERROR; GitHub not answering is retried (`github_unavailable`). Services without a `githubRepoId` clone as before. Submodules are not fetched.

`GET /services/:id/detect/:runId`: add `github_access_revoked` to the `code` list.

## Fix round (R1 to R4), merged as `dbcc15d`

- R1: a 401 on a freshly minted token (from the repository lookup or from git) is retried as `github_unavailable`, each attempt with a new token.
- R2: a renamed repository's URL is stored only while the service keeps the same `githubRepoId`.
- R3: `gitAccess` prints `[REDACTED]` with every verb and in slog.
- R4: a git 403 is `github_access_revoked` only when GitHub says access is refused; otherwise (it can be a rate limit) it is retried. This differs from the review's proposal and is accepted.
- R5 (a rename between the lookup and the clone) is in the backlog.
- The merge also updated one Task 4 test for the new `UpdateRepoURLIfUnchanged` argument.

CLAUDE.md text to add with Task 8:

> A linked clone whose fresh token GitHub refuses (401 from `GET /repositories/{id}` or from git) is retried as `github_unavailable`, each attempt with its own token; "repository not found" is non-retryable `github_access_revoked`. A git 403 is `github_access_revoked` only when GitHub says access is refused, otherwise (it can be a rate limit) `github_unavailable`. Unlinked services keep `repo_unreachable`. A renamed repository's URL is stored only while the service still has the URL and the `githubRepoId` the build started with.
