# Plan 4 Task 6a: SSRF guard for repo hosts (CTO-4 ruling; backlog FS-6, SSRF part)

**Gate: PASSED 2026-12-30.**
- Code: `e218b73` (squashed into `3e3a32d`), then fix round 1 (`7b98682` (squashed into `3e3a32d`)..`25e0015` (squashed into `3e3a32d`)).
- Reviews:
  - Round 1: Security `5335c37` (squashed into `3e3a32d`) (1 medium, 3 low); Staff `2ed5aaa` (squashed into `3e3a32d`) APPROVE (1 medium, 9 low); Verifier `a945fb2` (squashed into `3e3a32d`) PASS, including a full real BuildAndPush on a throwaway builder.
  - Round 2: Security `170bb08` (squashed into `3e3a32d`) CLEAN; Staff APPROVE and Verifier PASS `49449b1` (squashed into `3e3a32d`). Both had 7 of 7 mutations caught, and a real clone succeeded with every proxy variable set to a dead port.
- Round-2 follow-ups, done when the task was closed:
  - R2-STAFF-1: the Alpine-git pin check moves to the Part 1 gate's `smoke-prod.sh`.
  - SEC-R2-2: carry-forward in Task 11 (git proxy config in the repo).
  - SEC-R2-3: carry-forward in Task 7 (no worker log lines in tenant build logs).
  - Runbook: the IPv6 allow-list wording.
- Left open, low:
  - SEC-R2-1: the doc comment says IPv6 is a strict allow-list, but `::a.b.c.d` with a public IPv4 is allowed. It cannot reach a private address. Fix the comment or refuse `::/96` with the next change to `hostguard.go`.
  - R2-STAFF-2: a brittle log assertion in `TestBuildRefusesForbiddenRepoHostBeforeGit`.

Engineer record. Review gate: Security (mandatory).

Code: `e218b73` (squashed into `3e3a32d`). Backlog FS-6 (SSRF part) marked FIXED with that SHA.

## Changes

- `internal/gitsrc/hostguard.go` (new):
  - `ForbiddenAddr(netip.Addr) bool`: zone stripped, `Unmap()` first; refuses loopback, unspecified, `0.0.0.0/8`, RFC 1918, CGNAT `100.64/10`, `169.254/16` (metadata), `fe80::/10`, ULA `fc00::/7`, multicast (v4 and v6), `240/4` (broadcast included), plus the other non-global ranges (`192.0.0.0/24`, the three TEST-NETs, `198.18/15`, `100::/64`, `2001:db8::/32`, Teredo `2001::/32`, deprecated site-local `fec0::/10`). IPv4-compatible `::a.b.c.d`, NAT64 `64:ff9b::/96` and 6to4 `2002::/16` are checked on their embedded IPv4. The zero `Addr` is forbidden.
  - `ResolveRepoHost(ctx, Resolver, rawURL) (host, port, ip, err)`: https only (else `ErrInvalid`), port from the URL or 443 (1..65535, else `ErrInvalid`). Hosts refused before any lookup (`ErrHostForbidden`): every IP literal (public too), `localhost` / `*.localhost` / `localhost.localdomain` in any case, a trailing or leading dot or `..`, any character outside `[A-Za-z0-9._-]`, and a host whose last label is numeric (`127.1`, `2130706433`, `0x7f.1`, `foo.0x7f000001`: the forms inet_aton and WHATWG URL read as IPv4). Otherwise one `LookupNetIP(ctx, "ip", host)` bounded by `ResolveTimeout` (5 s). Any forbidden address, or none, is `ErrHostForbidden` ("repository host is not allowed", no address). A lookup error is `*ResolveError` (retryable; fixed message "could not resolve the repository host"); the caller's own cancellation returns `ctx.Err()`. The pinned address is the first IPv4 one, else the first one, unmapped.
  - `LiteralHostForbidden(rawURL) bool`: the same host-shape rule, no DNS (API side). An unparseable or non-https URL returns false: `ValidRepoURL` reports those.
  - `CurlResolve(host, port, ip)`: `host:port:ip`, IPv6 in brackets.
- `internal/worker/build/builder.go`:
  - `Builder.Resolver gitsrc.Resolver` (nil = `net.DefaultResolver`; `cmd/worker` leaves it nil).
  - New `Builder.clone(ctx, repoURL, branch, dst) (pin, error)`: the one clone path for build and (Task 8) detect. Resolve and check first; git never runs for a refused host or a failed lookup. A failed lookup logs the resolver's own error at WARN in the worker log only.
  - `pinArgs`: `-c http.curloptResolve=<host>:<port>:<ip> -c http.followRedirects=false`, placed after `gitSafe` and before the subcommand.
  - `checkoutRef(ctx, repo, s, pin)`: the `git fetch` of a specific commit also carries the pin (it talks to the same remote). `switch`/`rev-parse` are local.
- `internal/workflows/activities.go` `buildError`: `gitsrc.ErrHostForbidden` → non-retryable `repo_host_forbidden: repository host is not allowed`, type `RepoHostForbidden`, no cause; matched before `ErrInvalid`. `*ResolveError` falls through as a retryable error.
- `internal/api/services.go` `createService`: `invalid_repo_url` also when `gitsrc.LiteralHostForbidden`. `POST /services` is the only route that sets `repoUrl` today (grep of `internal/api`); Task 11's create bodies must call the same check (carry-forward).
- Docs: `.claude/CLAUDE.md` (deploy flow, `POST /services`), `runbook/prod-compose.md` (worker egress: clone guard, redirects, git version, proxy caveat).

## Decisions and deviations

1. **URL schemes.** Only `https` exists today: `ValidRepoURL` refuses everything else at the API and in the worker (`gitsrc.Validate`), and `gitSafe` sets `protocol.allow=never` + `protocol.https.allow=always`. `ResolveRepoHost` repeats the https check (returns `ErrInvalid`), so there is no ssh/git:// to pin and no http default port; 443 is the only default.
2. **Literal IPs are refused in the worker too** (the plan only requires the API to refuse them; the worker rule is "any forbidden address"). Reason: the API never stores one, and a public IPv6 literal would make an ambiguous `curloptResolve` entry (`2606::1:443:[...]`). A legacy row with a literal IP fails `repo_host_forbidden`.
3. **Stricter host shape than asked** (trailing dot, numeric last label, non-DNS characters, `localhost.localdomain`). A trailing dot or an inet_aton form could make curl's lookup key differ from the name we checked, so the pin would not match and curl would do its own DNS (a rebinding window). Both sides use the same rule, so a refused host fails at create, not at deploy. `%`-escapes in the host are already refused by Go's `url.Parse` (`ErrInvalid`).
4. **The host is pinned exactly as written** (case kept), because curl matches the URL's host text. The real-git test shows a mixed-case host pinned as written reaches the pinned address.
5. **IPv4 preferred for the pin.** Every address is checked; the pin uses the first IPv4 one because the Docker bridge networks the worker runs on have no IPv6 route by default (backlog "IPv6 on the edge network").
6. **`ResolveError` has no `Unwrap`.** The first version wrapped the resolver error; the workflows test showed Temporal serialises the cause chain into the failure message (`... (type: ResolveError, retryable: true): lookup h on 10.9.8.7:53: ...`), which would name the worker's DNS server once Task 7 shows failure reasons. The cause is kept in `ResolveError.Err` for the worker log.
7. **DNS failure is retryable** as the plan says, so a typo'd host (NXDOMAIN) retries like other transient build errors. Not changed; Task 7's `repo_unreachable` mapping could take NXDOMAIN too if Product wants (open question).

## git version evidence

- Dev Mac: `git version 2.39.5 (Apple Git-154)`; `man git-config` documents `http.curloptResolve` (`[+]HOST:PORT:ADDRESS[,ADDRESS]`) and `http.followRedirects`. The option was added in git 2.37.
- Worker image base: `docker run --rm alpine:3.23 sh -c 'apk add git; git --version'` → `git version 2.52.1`.
- Behaviour, not just docs: `TestRealGitHonoursPinAndRefusesRedirects` (below) runs the installed git against a local TLS server.

## Tests

- `internal/gitsrc/hostguard_test.go`:
  - `TestForbiddenAddr`: every range above, `::ffff:127.0.0.1`, `::ffff:169.254.169.254`, mapped CGNAT/broadcast/benchmark, IPv4-compatible, NAT64, 6to4, `fe80::1%en0`; public v4/v6 (and their mapped/NAT64/6to4 forms) allowed. Mutation: without `Unmap()` four mapped rows fail (netip's own predicates unmap; the prefix list does not).
  - Fake resolver: public (IPv4 preferred, IPv6-only bracketed, explicit port, case kept, mapped → IPv4); `10.0.0.5`, public+private, private first, mapped metadata, `::1`, none → `ErrHostForbidden` with the fixed message and no address; literal/localhost/numeric/dotted hosts → forbidden with zero lookups and `LiteralHostForbidden` true; non-https/bad port → `ErrInvalid`, no lookup; lookup error → `*ResolveError`, not forbidden/invalid, no DNS server in the message, cause not in the chain; caller cancel → `context.Canceled`; lookup ctx deadline about 5 s.
  - `LiteralHostForbidden` allows `github.com`, userinfo, mixed case, punycode, ports, `_`, `localhost.example.com`, `1.2.3.4.example`, `123.io`.
- `internal/worker/build/hostguard_test.go`:
  - Fake runner: private, public+private, mapped metadata, no address → `ErrHostForbidden`, **no command ran**, address not in the error. Lookup failure → `ResolveError`, no command, no DNS server. IPv6 pin bracketed with the URL's port.
  - `builder_test.go` exact argv: clone and fetch now carry `-c http.curloptResolve=example.com:443:93.184.215.14 -c http.followRedirects=false`.
  - Real git, offline: `TestRealGitHonoursPinAndRefusesRedirects`. An `httptest` TLS server (its certificate covers `example.com`) answers `/x.git/info/refs` with a 302 to `/y.git`. git clones `https://example.com:<port>/x.git` with `http.sslCAInfo` and the pin to `127.0.0.1`: the server sees `/x.git/info/refs` (the pin works: DNS would have gone to the real example.com) and never `/y.git` (redirect refused); `Example.COM` pinned as written also reaches it; control run with the pin but without `followRedirects=false` does request `/y.git` (git's default follows), so the flag is what blocks it.
  - Real git + real DNS: `TestRealGitClonePublicFixtureThroughPin` clones `https://github.com/manwindersingh1712/infra-pilot-fixture-fastapi` through `Builder.clone` with `net.DefaultResolver`; git's argv carries `http.curloptResolve=github.com:443:<ip>`; the checkout has `.git`. `TestRealResolverRefusesHostResolvingToLoopback`: `https://localtest.me/x.git` (public DNS answers 127.0.0.1) → `ErrHostForbidden`, git never ran, `127.0.0.1` not in the error. Both skip with `-short` or without DNS.
- `internal/workflows/activities_test.go`: `TestBuildImageDetectErrors` rows for bare and wrapped `ErrHostForbidden` → non-retryable `RepoHostForbidden`, exact message, no cause (the wrapped row's text "clone 10.0.0.5" is not in it). `TestBuildImageRepoHostLookupFailureIsRetryable`. The real-builder test gets a fake resolver.
- `internal/api/services_test.go` `TestCreateAndListServices`: 400 `invalid_repo_url` for `https://127.0.0.1/x.git`, `https://[::1]/x.git`, `https://localhost/x.git`, `LocalHost`, `localhost.`, `a.localhost`, `169.254.169.254`, `[::ffff:169.254.169.254]`, a public literal, `127.1`, `2130706433`, `tok@127.0.0.1:8443`. Each passes `ValidRepoURL`, so before the change they were 200.

Real run (Step 2-4): done at the real-git level above (fixture clone through the pin with the real resolver; a host resolving to 127.0.0.1 refused), without the dev stack, as the task allows. A full deploy through Temporal was not run.

### Evidence

- `go build ./...` clean; `go vet` clean on `internal/gitsrc`, `internal/worker/build`, `internal/api`, `internal/workflows`.
- `go test -race -count=1` per package: `internal/gitsrc` ok 1.4 s, `internal/worker/build` ok 3.4 s (real-git and real-DNS tests ran, not skipped: `-v` showed PASS for `TestRealGitHonoursPinAndRefusesRedirects` 0.12 s, `TestRealGitClonePublicFixtureThroughPin` 0.91 s, `TestRealResolverRefusesHostResolvingToLoopback` 0.14 s), `internal/api` ok 40.5 s, `internal/workflows` ok 6.0 s.
- `golangci-lint run` on the four packages: 0 issues (two staticcheck QF1001 De Morgan nits fixed by small helpers).
- `gosec -quiet -exclude=G204` on the four packages: 1 issue, G101 at `internal/worker/build/buildsecrets.go:23`, pre-existing and not in this diff; gosec's type loading fails on this toolchain ("export data version 5"), the known backlog FS-5 tooling item, so its type-aware rules did not run.

## Carry-forwards

- Task 8 (detect): clone through `Builder.clone` (it returns the pin; pass it to any later fetch).
- Task 11: every create body that takes a repo URL must use `ValidRepoURL` + `LiteralHostForbidden` → 400 `invalid_repo_url`.
- Task 7: `repo_host_forbidden` is already scrubbed and safe to show; the `[error]` line can use the activity message as is. NXDOMAIN currently retries (`ResolveError`); decide whether `repo_unreachable` should take it.
- A worker `HTTPS_PROXY`/`ALL_PROXY` bypasses the pin (the proxy resolves). gitEnv passes those variables through (PROD-F2); prod sets none. Runbook says not to set them. Security may want `gitEnv` to drop them or the worker to refuse to start with them set.
- FS-6's other half (host egress firewall for builder and tenant containers) stays "before first VM deploy". BuildKit fetches (Dockerfile `ADD https://...`, package registries) are not covered by this guard.

## Fix round 1 (2026-12-30)

Reviews: Security `5335c37` (squashed into `3e3a32d`) (1 medium, 3 low, 1 info), Staff `2ed5aaa` (squashed into `3e3a32d`) (APPROVE, 1 medium, 9 low), Verifier `a945fb2` (squashed into `3e3a32d`) (PASS). Each fix had a failing test first, then one commit.

- **SEC-1** `7b98682` (squashed into `3e3a32d`): `cmd/worker/startup.go` `minGitMinor` goes from 30 to 37. git ignores a config key it does not know, so on 2.30 to 2.36 the pin would silently do nothing. `TestCheckGitVersion`: 2.36.9 and 2.30.0 are refused, 2.37.0 is accepted. The optional startup self-test (`ls-remote` against a pinned `.invalid` host) was not added. The version floor covers git, and curl has supported `CURLOPT_RESOLVE` since 7.21. A self-test would also add a startup shell-out outside `internal/runtime`.
- **SEC-2 / STAFF-1** `4f1033a` (squashed into `3e3a32d`):
  - `pinArgs` gains `-c http.proxy=`, asserted in the exact-argv test, the IPv6 test and the real fixture-clone test.
  - `runtime.gitPassEnv` drops every proxy variable. `TestGitEnvIsAllowListed` puts all eight in the parent environment and asserts that none reaches git.
  - Runbook: the worker ignores proxy variables for git. Proxied egress, if ever needed, must go through a filtering proxy (FS-6).
- **STAFF-3** (same commit): the runbook now says GitHub and gitlab.com renames keep cloning. Only hosts that redirect their git endpoints must be entered under their final URL.
- **SEC-3 / STAFF-9** `38b1534` (squashed into `3e3a32d`): IPv6 is now an allow-list.
  - The embedded IPv4-compatible check runs first. Well-known NAT64 `64:ff9b::/96` is allowed exactly when its embedded IPv4 is.
  - Everything outside `2000::/3` is refused. Inside it, `2001::/32` becomes `2001::/23`, and `3fff::/20` is added. IPv4 `192.88.99.0/24` is added.
  - New table rows: `::ffff:0:7f00:1`, `::ffff:0:a9fe:a9fe`, `64:ff9b:1::7f00:1`, `64:ff9b:1:7f00:1::`, `64:ff9b:1::808:808`, `5f00::1`, `4000::1`, `1fff:ffff::1`, `e000::1`, `3fff::1`, `2001:2::1`, `2001:10::1`, `2001:20::1`, `2001:1ff:ffff::1`, `192.88.99.1`. All 15 failed before the change.
  - Still allowed: `2001:200::1`, `2600::1`, `3ffe:ffff::1`, `2c0f:f248::1`.
- **SEC-4** `450b1d0` (squashed into `3e3a32d`): `gitSafe` gains `-c transfer.bundleURI=false -c promisor.acceptFromServer=None -c fetch.recurseSubmodules=false`, asserted by the exact-argv test. The real-git tests (git 2.39.5) pass with them: git 2.39 has no `promisor.*` key and ignores it. `http.followRedirects=false` also stops dumb-HTTP `http-alternates`.
- **STAFF-8** `54fa7f9` (squashed into `3e3a32d`): `ValidRepoURL` refuses more than one `@` in the authority (text between `://` and the first `/`, `?` or `#`). `repoHost` now calls `ValidRepoURL` first, so a `ResolveRepoHost` caller that skipped it (Task 11 detect) is still covered. Test rows were added in gitsrc `TestRejected`, in `TestResolveRepoHostInvalidURL` (no lookup) and in the API (`https://a:b@c@github.com/x.git` → 400).
- **STAFF-6 / STAFF-7** `787fa8a` (squashed into `3e3a32d`), `733bf07` (squashed into `3e3a32d`):
  - `hostIsLiteralOrLocal` returns only a bool.
  - New `gitsrc.HostForbiddenError{Addr}`: `Is(ErrHostForbidden)`, the fixed message, no `Unwrap`. It is returned for a forbidden or empty DNS answer.
  - `Builder.clone` logs `repo host refused` at WARN with the redacted URL and `addr` (or "none (empty DNS answer)"), and with a reason for shape refusals. The address goes to the worker log only.
  - Tests: `errors.As` finds the forbidden answer, the chain does not unwrap, the worker log names the address, and the token is not in the log.
  - `733bf07` (squashed into `3e3a32d`) fixes a staticcheck S1008 left behind by the simplification.
- **STAFF-4 / STAFF-5 / carry-forwards** `0bbef26` (squashed into `3e3a32d`):
  - `.claude/CLAUDE.md`: the `POST /services` host rule in full.
  - Backlog: the P1 T8 SSRF note is marked FIXED. The FS-6 egress item gains the SEC-5 note: build logs stay off outside development until the firewall exists, and P2-7 needs a registry check.
  - Plan bullets:
    - Task 7: STAFF-2 NXDOMAIN and redirect mapping, SEC-5, STAFF-10 (a worker-image clone with the pin).
    - Task 11: detect through the guard's clone, with the pin reused; create bodies call `LiteralHostForbidden`.
    - Task 13 gate: SEC-5.
    - P2-7: registry-host shape check plus resolve-and-refuse before `docker pull`.

Correction to the carry-forward list above: the detect clone belongs to **Task 11**, not Task 8. The `Detect` activity and `internal/workflows/detect.go` are in Task 11; Task 8 is PORT injection. `Builder.clone` is unexported, so Task 11 must export it or wrap it in a method. The proxy carry-forward is closed by SEC-2.

### Fix round 1 evidence

- `go build ./...` clean. `go vet` clean on `internal/gitsrc`, `internal/worker/build`, `internal/api`, `internal/workflows`, `internal/runtime` and `cmd/worker`.
- `go test -race -count=1`, one package at a time, all ok: `internal/gitsrc` 1.4 s, `internal/worker/build` 3.4 s, `internal/api` 40.7 s, `internal/workflows` 6.0 s, `cmd/worker` 1.7 s, `internal/runtime` 63.8 s. The `internal/worker/build` run includes the real-git and real-DNS tests (pin with a local TLS server, the GitHub fixture clone, `localtest.me` refused).
- `golangci-lint run` on the same six packages: 0 issues.
- No throwaway files were left in the tree. The plan-edit helper lived in the scratchpad and was deleted.
