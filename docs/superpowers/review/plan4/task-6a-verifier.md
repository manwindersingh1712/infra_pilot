# Plan 4 Task 6a: Verifier report (SSRF guard for repo hosts)

Scope: `e218b73` (squashed into `3e3a32d`) (code), `222c981` (squashed into `3e3a32d`) (engineer record). Verified at `222c981` (squashed into `3e3a32d`) on `go-migration`, in detached scratch worktrees (one for the suite, one for mutations) so concurrent reviewers' runs in the main tree were not disturbed. HEAD moved to `2ed5aaa` (squashed into `3e3a32d`) during the run (docs only: `task-6a-staff.md`), no code change. Main tree clean apart from the known untracked files. Disk: 27 GiB free before, 26 GiB after.

## 1. Suite

- `go build ./...` clean. `go vet ./internal/gitsrc/ ./internal/worker/build/ ./internal/api/ ./internal/workflows/ ./internal/runtime/` clean.
- `go test -race -count=1 -p 2`, one package at a time:

| Package | Result |
|---|---|
| `internal/gitsrc` | ok 1.3 s |
| `internal/worker/build` | ok 3.3 s |
| `internal/api` | ok 42.6 s |
| `internal/workflows` | ok 6.0 s |
| `internal/runtime` | ok 63.9 s |

- `-v` of the replay and real-git tests (not skipped): `TestDeployWorkflowReplay` PASS; `TestRealGitHonoursPinAndRefusesRedirects`, `TestRealGitClonePublicFixtureThroughPin`, `TestRealResolverRefusesHostResolvingToLoopback`, `TestRealGitSwitchDetach`, `TestRealGitHardenedFlagsRefuseFileClone`, `TestRealGitLegacyDefaultRefKeepsBranchTip` PASS.

## 2. Mutations

Applied one at a time with `perl -pi`, tested without `-race`, reverted with `git checkout -- <file>`. The tree was clean at the end.

| # | Mutation | Caught by |
|---|---|---|
| M1 | `ForbiddenAddr`: drop `.Unmap()` | FAIL `TestForbiddenAddr` |
| M2 | clone argv without the pin | FAIL `TestBuildAndPushCreatesBuilderAndGeneratesDockerfile`, `TestBuildPinsIPv6InBrackets`, `TestRealGitClonePublicFixtureThroughPin` |
| M3 | commit `fetch` argv without the pin | FAIL `TestBuildAndPushCreatesBuilderAndGeneratesDockerfile` (exact argv) |
| M4 | `pinArgs` without `http.followRedirects=false` | FAIL `TestRealGitHonoursPinAndRefusesRedirects` (real git follows the 302), `TestBuildPinsIPv6InBrackets`, `TestRealGitClonePublicFixtureThroughPin`, `TestBuildAndPushCreatesBuilderAndGeneratesDockerfile` |
| M5 | lookup error returns `ErrHostForbidden` instead of `*ResolveError` | FAIL `TestResolveRepoHostLookupFailureIsRetryable`, `TestBuildLookupFailureIsRetryableAndRunsNoGit` |
| M6 | `buildError`: `*ResolveError` made non-retryable | FAIL `TestBuildImageRepoHostLookupFailureIsRetryable` |
| M7 | API: drop `\|\| gitsrc.LiteralHostForbidden(...)` | FAIL `TestCreateAndListServices` |

7/7 caught. Note: M3 is caught only by the exact-argv unit test (`TestBuildAndPushCreatesBuilderAndGeneratesDockerfile`); no real-git test covers the fetch. Section 3 covers that with real git.

## 3. Real checks (real git 2.39.5, real DNS, no dev stack)

A throwaway `_test.go` in `internal/worker/build` (deleted straight after) drove `Builder.clone` + `checkoutRef` with the real `ExecRunner` wrapped in an argv recorder, `CommitSha` = the fixture tip `4144aa6a…` (so `checkoutRef` runs a fetch):

```
git -c protocol.allow=never ... -c submodule.recurse=false -c http.curloptResolve=github.com:443:4.187.247.160 -c http.followRedirects=false clone --depth 1 --single-branch --no-tags --branch main -- https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi <tmp>/repo
git -c protocol.allow=never ... -c http.curloptResolve=github.com:443:4.187.247.160 -c http.followRedirects=false fetch --depth 50 --no-tags --end-of-options origin 4144aa6a276d41e0d0ef6022dd733f89131df62c
git -c protocol.allow=never ... switch --detach --end-of-options 4144aa6a…
git -c protocol.allow=never ... rev-parse HEAD
--- PASS: TestV6aRealCloneAndCommitFetch (1.58s)
```

- Fixture clones through the pin: PASS. The pin goes after the `gitSafe` flags and before the subcommand. Clone and fetch both carry the pin. The local `switch`/`rev-parse` steps don't carry it, which is correct.
- `https://localtest.me/x.git` (public DNS answers 127.0.0.1): `err=repository host is not allowed isForbidden=true gitCalls=0`. The error does not contain the address. PASS.
- NXDOMAIN (`this-host-does-not-exist-6a.invalid`): `err=could not resolve the repository host isResolveError=true gitCalls=0`. The resolver's own text (`lookup …: no such host`) appears only in the worker WARN line. PASS (retryable path).
- git honours the pin, checked by replaying the argv with `GIT_CURL_VERBOSE=1`: `Added github.com:443:4.187.247.160 to DNS cache` / `Hostname github.com was found in DNS cache` / `Connected to github.com (4.187.247.160) port 443`. The same clone pinned to `192.0.2.1` (TEST-NET) hung connecting to that address instead of falling back to DNS. I killed the stray `git-remote-https` process I had started.

### Full BuildAndPush (optional): PASS

A throwaway `main` harness, built from the scratch worktree and with its source deleted after `go build`, ran `build.Builder.BuildAndPush` with the real runner. Setup: builder `v6abuilder`, registry `v6areg` (`registry:2`, `127.0.0.1:35601`), type `app`, Railpack 0.46.2, the config frontend pin, and `CommitSha` = the fixture tip. Unlike Task 6's harness, it did a real network clone; no clone was swapped out.

```
CALL: git ... -c http.curloptResolve=github.com:443:4.186.157.192 -c http.followRedirects=false clone ...
CALL: git ... -c http.curloptResolve=github.com:443:4.186.157.192 -c http.followRedirects=false fetch --depth 50 --no-tags --end-of-options origin 4144aa6a…
CALL: railpack prepare ... ; docker buildx create --name v6abuilder ... ; docker buildx build --builder v6abuilder ... ; docker push localhost:35601/v6asvc:4144aa6a…
RESULT: err=<nil> builder="railpack" took=1m34s
registry: {"name":"v6asvc","tags":["4144aa6a276d41e0d0ef6022dd733f89131df62c"]}
```

## Cleanup

I removed everything I created:
- image `localhost:35601/v6asvc:4144aa6a…`
- container `v6areg` and its anonymous volume `98d7f99a…`
- builder `v6abuilder` (`docker buildx rm`)
- the harness binary, the work dir, both scratch worktrees (`git worktree list` now shows only the main tree) and the throwaway test file

Docker state after matched the snapshot taken before: containers identical with unchanged uptimes (`cp_*`, `buildx_buildkit_cp-builder0` untouched), volumes 71 → 71, networks 11 → 11, images 14 → 14. No prunes. I did not touch the dev DB or the dev stack.

Process note: the session scratchpad is shared with the concurrent reviewers. My first suite log was overwritten by another agent's run, and for about a minute that run picked up my throwaway test file in the main tree. I moved all my work to the scratch worktrees and reran the suite there; the results above come from the worktree run.

## Result

```
RESULT: PASS
Suite:      go build + go vet (5 pkgs) clean; go test -race -count=1 per package: gitsrc, worker/build, api, workflows, runtime → all ok; TestDeployWorkflowReplay PASS
Mutations:  M1-M7 (Unmap, clone pin, fetch pin, followRedirects, DNS failure→forbidden, DNS failure non-retryable, API check) → 7/7 caught
Feature:    real fixture clone via Builder.clone → PASS, argv carries http.curloptResolve=github.com:443:<ip> + followRedirects=false
            commit fetch (checkoutRef with commitSha) → PASS, fetch argv carries the same pin
            localtest.me → repository host is not allowed, git never ran, no address in error → PASS
            NXDOMAIN → ResolveError (retryable), git never ran → PASS
            curl trace: git connects to the pinned IP; a bogus pin is not bypassed → PASS
            full BuildAndPush (railpack, throwaway builder/registry) → PASS, pushed
Failures:   none
```
