# Plan 4 Task 6a: round 2, Staff review + Verifier (fix round 1)

Scope: fix commits `7b98682` (squashed into `3e3a32d`), `4f1033a` (squashed into `3e3a32d`), `38b1534` (squashed into `3e3a32d`), `450b1d0` (squashed into `3e3a32d`), `54fa7f9` (squashed into `3e3a32d`), `787fa8a` (squashed into `3e3a32d`), `733bf07` (squashed into `3e3a32d`) (code), `0bbef26` (squashed into `3e3a32d`) (CLAUDE.md, plan, backlog), `25e0015` (squashed into `3e3a32d`) (Engineer record). Round-1 records: `task-6a-staff.md`, `task-6a-security.md`, `task-6a-verifier.md`.

Everything ran in two detached scratch worktrees at `25e0015` (squashed into `3e3a32d`): one for the suite, one for the real check and the mutations. Both worktrees were removed at the end, the main tree was never edited apart from this file, and no Docker or dev stack was used. Tooling: git 2.39.5 (Apple Git-154), go 1.27.1.

## Staff: fix by fix

| Finding | Commit | Verdict | Notes |
|---|---|---|---|
| SEC-1 (git floor) | `7b98682` (squashed into `3e3a32d`) | OK | `minGitMinor = 37`. The comment explains why: git ignores an unknown key, so an older git would clone with its own DNS. Test rows: 2.37.0 accepted, 2.36.9 and 2.30.0 refused. Not adding the startup self-test is a reasonable call: it would shell out from outside `internal/runtime`, and the version floor already covers the failure mode. The runbook says 2.37. No stale "2.30" reference remains in the runbook, CLAUDE.md or `cmd/worker`. |
| SEC-2 / STAFF-1 (proxy) | `4f1033a` (squashed into `3e3a32d`) | OK | Two independent layers. (1) `pinArgs` adds `-c http.proxy=`. (2) `gitPassEnv` no longer passes any proxy variable (`NO_PROXY` dropped too, which is fine). The comment points proxied egress at FS-6. The test puts all eight variables in the parent environment and asserts that none reaches git. `baseEnv` (docker/buildx/railpack) still passes proxy variables. That is correct: those commands never talk to the tenant's repo host, and runbook line 67 describes it accurately. |
| STAFF-3 (runbook redirects) | `4f1033a` (squashed into `3e3a32d`) | OK | The wording matches what round 1 observed on GitHub and gitlab.com. |
| SEC-3 / STAFF-9 (IPv6 allow-list) | `38b1534` (squashed into `3e3a32d`) | OK | Order inside `ForbiddenAddr`: IPv4-compatible check, then well-known NAT64 (allowed exactly when the embedded IPv4 is), then refuse everything outside `2000::/3`, then 6to4 embedded, then the shared predicates and prefixes. All of that is correct. `::`/`::1` still fall into `0.0.0.0/8` through the compatible branch. `fc00::/7`, `fe80::/10`, `fec0::/10`, `100::/64` and multicast are now refused twice, which is harmless. `2001::/23` also refuses a few assigned, globally reachable blocks (`2001:1::1` PCP anycast, `2001:3::/32` AMT, `2001:4:112::/48` AS112, ORCHIDv2). That is conservative and acceptable, since no git host lives there. The 15 new forbidden rows and 4 new allowed rows are good boundary cases (`2001:1ff:ffff::1` and `2001:200::1` bracket the /23). |
| SEC-4 (second URLs) | `450b1d0` (squashed into `3e3a32d`) | OK | `transfer.bundleURI=false`, `promisor.acceptFromServer=None` and `fetch.recurseSubmodules=false` are in `gitSafe`, so the local `switch`/`rev-parse` get them too, which is harmless. The exact-argv test pins them. git 2.39 ignores the promisor key and the real-git tests pass. |
| STAFF-8 (double `@`) | `54fa7f9` (squashed into `3e3a32d`) | OK | The authority is cut at `://` and then at the first `/`, `?` or `#`. Sequential cuts on a prefix are equivalent to cutting at the first of the three. An `@` in the path or query stays allowed (`https://github.com/x@y`). `repoHost` now calls `ValidRepoURL` first, so a caller that skips the API check (Task 11 detect) is covered too. `LiteralHostForbidden` still returns false for anything `ValidRepoURL` refuses, which is consistent because the API checks `ValidRepoURL` first. There are test rows in gitsrc `TestRejected`, in `TestResolveRepoHostInvalidURL` (no lookup) and in the API test. |
| STAFF-6 / STAFF-7 (dead return, operator log) | `787fa8a` (squashed into `3e3a32d`), `733bf07` (squashed into `3e3a32d`) | OK | `hostIsLiteralOrLocal` returns a bool. `HostForbiddenError{Addr}` returns the fixed `Error()` text, has `Is(ErrHostForbidden)` and no `Unwrap`, and its methods are nil-safe. `buildError` matches with `errors.Is` and builds a new non-retryable error with a nil cause, so neither the type nor the address reaches Temporal. `Builder.clone` logs at WARN in three distinct forms: a lookup failure, a refused answer (`addr`, or "none (empty DNS answer)") and a shape refusal (`reason`). The URL is redacted in all three. The gitsrc test asserts `errors.As`, that `Addr` is a forbidden member of the answer, and that `errors.Unwrap == nil`. |
| STAFF-4 / STAFF-5 (docs, carry-forwards) | `0bbef26` (squashed into `3e3a32d`) | OK, one low (R2-STAFF-1) | The CLAUDE.md `POST /services` line now lists the full host rule, including "more than one `@`". In the backlog, the P1 T8 SEC note is marked FIXED and the FS-6 egress item carries the SEC-5 note (build logs off outside development until the firewall exists; P2-7 registry check). Plan bullets: Task 7 (STAFF-2, SEC-5, STAFF-10, `repo_host_forbidden` safe to show), Task 11 (detect via the guard's clone with the pin reused, create bodies call `LiteralHostForbidden`), Task 13 Part 1 gate (SEC-5) and P2-7 (registry host check plus resolve-and-refuse). |

**Moving the detect carry-forward from Task 8 to Task 11 is correct.** In the plan, Task 8 is "`PORT` injection and target port". The `Detect` activity, `DetectWorkflow` and `internal/workflows/detect.go` are all in Task 11 (plan line 500, "Create: … `internal/workflows/detect.go`"; line 516, "clones like `BuildAndPush` through the Task 6a guard"). The Task 11 bullet also correctly says that `Builder.clone` is unexported and has to be exported or wrapped, because the activity lives in `internal/workflows`. The record's original lines 16 and 64 still say "Task 8", but line 102 corrects them explicitly. That is acceptable for a historical record.

### Findings

```
[R2-STAFF-1] severity: low (docs, plan carry-forward)
where: docs/superpowers/plans/2026-10-11-go-plan4-railway.md, Task 7 bullet "STAFF-10"
problem: The bullet says Step 5's real deploy "(or scripts/smoke-worker.sh)" confirms a clone through the
  worker image's Alpine git. Neither of them runs the worker image. Task 7 Step 5 runs on the dev stack with
  `go run ./cmd/worker` (host git), and smoke-worker.sh builds a host binary (`go build -o "$TMP/bin/worker"
  ./cmd/worker`, line 175). Both use the dev Mac's git 2.39, which is exactly what has already been proven.
  Only scripts/smoke-prod.sh (Task 13 Part 1 gate) runs a clone inside the worker image.
fix: move STAFF-10 to the Task 13 Part 1 gate: during smoke-prod's in-image Railpack build, confirm that the
  clone argv carries `http.curloptResolve` (worker log or `GIT_CURL_VERBOSE`), or run
  `docker compose exec worker git -c http.curloptResolve=github.com:443:192.0.2.1 ls-remote https://github.com/...`
  and expect a connect failure to 192.0.2.1, not a successful DNS-resolved fetch. Non-blocking.

[R2-STAFF-2] severity: info (test robustness)
where: internal/worker/build/hostguard_test.go TestBuildRefusesForbiddenRepoHostBeforeGit (STAFF-7 assertion)
problem: The test asserts that the log names "the last answer in each case". That holds for today's rows
  (private; public+private; mapped metadata; none), but a future row such as "private, public" would fail
  even though the code is right (ResolveRepoHost reports the first forbidden address). The gitsrc test does
  this properly (ForbiddenAddr(fe.Addr) && slices.Contains).
fix: optional. Assert that the log contains some forbidden member of res.addrs, as the gitsrc test does.
```

Staff result: **APPROVE**. All 10 round-1 Staff findings and SEC-1..SEC-4 are fixed correctly, idiomatically and with tests. SEC-5 and STAFF-2/10 are carried forward. 0 critical, 0 high, 0 medium, 1 low (docs), 1 info.

## Verifier

### Suite (worktree at `25e0015` (squashed into `3e3a32d`))

- `go build ./...` clean. `go vet` on `internal/gitsrc`, `internal/worker/build`, `internal/api`, `internal/workflows`, `cmd/worker` and `internal/runtime`: clean (exit 0).
- `golangci-lint run` on `internal/gitsrc`, `internal/worker/build`, `internal/runtime` and `cmd/worker`: 0 issues.
- `go test -race -count=1 -p 2`, one package at a time, in the background:

| Package | Result |
|---|---|
| `internal/gitsrc` | ok 1.4 s |
| `internal/worker/build` | ok 3.4 s |
| `internal/api` | ok 40.9 s |
| `internal/workflows` | ok 6.0 s |
| `cmd/worker` | ok 1.7 s |
| `internal/runtime` | ok 63.4 s |

- A `-v` run showed that the real-git and real-DNS tests ran (not skipped) and passed: `TestRealGitHonoursPinAndRefusesRedirects`, `TestRealGitClonePublicFixtureThroughPin`, `TestRealResolverRefusesHostResolvingToLoopback`, `TestRealGitSwitchDetach`, `TestRealGitHardenedFlagsRefuseFileClone` and `TestRealGitLegacyDefaultRefKeepsBranchTip`.

### Mutations (second worktree, one at a time, reverted with `git checkout -- .`; tree clean after)

| # | Mutation | Caught by |
|---|---|---|
| M1 | `pinArgs` without `-c http.proxy=` | FAIL `TestBuildAndPushCreatesBuilderAndGeneratesDockerfile`, `TestBuildPinsIPv6InBrackets`, `TestRealGitClonePublicFixtureThroughPin` |
| M2 | drop the `!globalUnicast6.Contains(ip)` refusal (the 2000::/3 allow-list) | FAIL `TestForbiddenAddr` |
| M3 | `minGitMinor = 36` (accept git 2.36) | FAIL `TestCheckGitVersion` |
| M4 | one-`@` rule disabled (`> 99`) | FAIL `TestRejected`, `TestResolveRepoHostInvalidURL` |
| M5 | `HTTPS_PROXY` back in `gitPassEnv` | FAIL `TestGitEnvIsAllowListed` |
| M6 | `HostForbiddenError.Is` returns false | FAIL `TestResolveRepoHostForbidden`, `TestBuildRefusesForbiddenRepoHostBeforeGit`, `TestRealResolverRefusesHostResolvingToLoopback` |
| M7 | `repoHost` without the `ValidRepoURL` call | FAIL `TestResolveRepoHostInvalidURL` |

7/7 caught. M1 is caught only by argv assertions, not by behaviour. That is expected: the env drop (M5's layer) independently keeps the proxy away from git. The real check below shows that each layer works on its own.

### Real check: proxy in the parent environment is ignored

1. A throwaway test (`zz_r2sv_proxy_test.go`, in the scratch worktree only, deleted straight after) ran `Builder.clone` with the real `ExecRunner` (wrapped by `recordingRunner`). It used `t.Setenv` to set `HTTPS_PROXY`, `https_proxy`, `HTTP_PROXY`, `http_proxy`, `ALL_PROXY` and `all_proxy` to `http://127.0.0.1:9` (closed port), then cloned `https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi` with the real resolver:
   ```
   pin=[-c http.curloptResolve=github.com:443:20.207.73.82 -c http.followRedirects=false -c http.proxy=]
   argv=[-c protocol.allow=never ... -c transfer.bundleURI=false -c promisor.acceptFromServer=None -c fetch.recurseSubmodules=false -c http.curloptResolve=github.com:443:20.207.73.82 -c http.followRedirects=false -c http.proxy= clone --depth 1 --single-branch --no-tags --branch main -- https://github.com/... <tmp>/repo]
   --- PASS: TestR2SVProxyIgnored (0.87s)   (.git present)
   ```
2. Each layer on its own, with plain git (isolated `HOME`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `HTTPS_PROXY=ALL_PROXY=http://127.0.0.1:9` in the environment, the same pin):
   - without `-c http.proxy=`: `fatal: unable to access '…': Failed to connect to 127.0.0.1 port 9 … Couldn't connect to server`. The proxy bypasses the pin (round-1 SEC-2 reproduced).
   - with `-c http.proxy=`: `4144aa6a276d41e0d0ef6022dd733f89131df62c HEAD`, exit 0. git connected directly through the pin.

   Result: the env allow-list alone (test 1, since gitEnv strips the variables) and `http.proxy=` alone (test 2) each defeat the proxy.

### Cleanup

Both worktrees were removed (`git worktree remove --force`, then `git worktree prune`; `git worktree list` shows only the main tree). The throwaway test and the scratch git `HOME` were deleted. No Docker objects were created and the dev stack was not touched.

Verifier result: **PASS**. 6 packages race-clean, vet and lint clean, 7/7 mutations caught, and a real fixture clone succeeds with every proxy variable pointing at a closed port.

## Overall

```
Staff:    APPROVE (0 critical, 0 high, 0 medium, 1 low docs R2-STAFF-1, 1 info R2-STAFF-2)
Verifier: PASS
```
R2-STAFF-1 is a one-line plan edit and can ride along with the next docs commit. It does not block closing Task 6a.
