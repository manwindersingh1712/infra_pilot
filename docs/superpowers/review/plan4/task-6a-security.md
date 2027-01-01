# Plan 4 Task 6a: Security review (SSRF guard for repo hosts)

Reviewer: Security (mandatory gate). Scope: `e218b73` (squashed into `3e3a32d`) (code), `222c981` (squashed into `3e3a32d`) (record, backlog). Inputs: plan "### Task 6a", decisions CTO-4, `review/plan4/task-6a.md` (deviations 1-7, carry-forwards).

## Tools

- `gitleaks detect --log-opts="e218b73^..222c981"` (squashed into 3e3a32d): 2 commits scanned, no leaks found (exit 0).
- `govulncheck ./...` (180 s alarm): No vulnerabilities found (exit 0).
- `gosec -quiet` on `internal/gitsrc`, `internal/worker/build`, `internal/api`, `internal/workflows`: 1 issue, G101 at `internal/worker/build/buildsecrets.go:23` (`buildSecretEnvPrefix = "CP_BUILD_SECRET_"`, an env-name prefix, not a credential; pre-existing, not in this diff). Type loading still fails on this toolchain ("export data version 5 is greater than maximum supported version 4", backlog FS-5), so gosec's type-aware rules did not run.
- `go test -short -count=1 ./internal/gitsrc/`: ok.

## Probes run (offline, scratchpad only, no Docker, dev stack untouched)

Installed git: `git version 2.39.5 (Apple Git-154)`. Every probe pinned `example.invalid:443` to a closed local port, so "Failed to connect to example.invalid port 443" means the pin was used and "Could not resolve host" means curl did its own DNS.

| Probe | Result |
|---|---|
| `https://example.invalid:0443/`, `:00000443`, `:443`, `:` (empty port) | pinned (curl reads the port as decimal 443, as Go's `Atoi` does) |
| `https://EXAMPLE.invalid/` | pinned (curl's DNS cache key is case-insensitive) |
| `https://u:p@example.invalid/` | pinned |
| pin `example.invalid:443:[::1]` (the `CurlResolve` IPv6 form) | pinned |
| `-c http.curloptResolve=<pin> -c http.curloptResolve=` | **Could not resolve host**: an empty value resets the list. Only entries read *before* it are cleared, and command-line `-c` is read after system/global/local config, so repo config cannot clear our pin (and nobody but git writes the clone's `.git/config`). OK. |
| `HTTPS_PROXY` / `https_proxy` / `ALL_PROXY=socks5h://...` set | **pin bypassed**: git connects to the proxy (`Failed to connect to 127.0.0.1 port 9`), the proxy resolves the host. See SEC-2. |
| same, plus `-c http.proxy=` | pinned again (git's empty `http.proxy` sets `CURLOPT_PROXY ""`, which disables every env proxy) |
| `git -c http.curloptResolveBogus=x version` | runs, no error: git ignores unknown config keys. See SEC-1. |

`ForbiddenAddr` / `LiteralHostForbidden` probed with a copy of `hostguard.go`:

- Forbidden as intended: `::ffff:169.254.169.254`, `::169.254.169.254`, `64:ff9b::169.254.169.254`, `2002:7f00:1::1`, `fe80::1%eth0`, `ff02::1`, `255.255.255.255`, `0.1.2.3`, `2001:db8::1`, `[::ffff:127.0.0.1]`, `0177.0.0.1`, `foo.0X7F`, `github.com.`.
- **Allowed** (SEC-3): `::ffff:0:7f00:1`, `::ffff:0:a9fe:a9fe` (IPv4-translated `::ffff:0:0:0/96`), `64:ff9b:1::7f00:1`, `64:ff9b:1:7f00:1::` (local-use NAT64 `64:ff9b:1::/48`), `5f00::1`, `3fff::1`, `2001:2::1`, `2001:10::1`, `2001:20::1`, `192.88.99.1`.
- `https://a.b%2ec/x` and `https://localhost%2e/x`: `LiteralHostForbidden` false, but `url.Parse` refuses an ASCII `%`-escape in a host, so `ValidRepoURL` returns 400 at the API and `repoHost` returns `ErrInvalid` in the worker. Consistent. `127.0.0.1.nip.io` passes the API shape check and is refused by the worker's resolve (as designed; the real-DNS test covers `localtest.me`).

## Findings

[SEC-1] severity: medium
where: `control-plane-go/cmd/worker/startup.go:32` (`minGitMinor = 30`); `control-plane-go/internal/worker/build/builder.go:291-293` (`pinArgs`)
problem: The pin fails open on git 2.30 to 2.36. `http.curloptResolve` exists only from git 2.37 (the record and `runbook/prod-compose.md:90` both say so), but the worker's startup floor is 2.30, and git silently ignores a config key it does not know. On such a git the clone runs with its own DNS lookup, so the DNS-rebinding window the task exists to close is open again (first answer public to our resolver, second answer `169.254.169.254` or `10.x` to curl). `http.followRedirects=false` (git 2.13+) still works, so only the rebinding half is lost. Realistic hosts: Debian 11 ships git 2.30.2, Ubuntu 22.04 ships 2.34.1; anyone running `go run ./cmd/worker` or a non-image deployment on those gets no pin and no warning. The prod image (Alpine git 2.52) and the dev Mac (2.39) are not affected today.
evidence: `git -c http.curloptResolveBogus=x version` exits 0 with no message; `checkGitVersion` accepts any 2.30+.
fix: Raise `minGitMinor` to 37 (comment: "http.curloptResolve, Task 6a SSRF pin") and extend the `checkGitVersion` test with 2.36.x refused / 2.37.0 accepted. Optional, stronger: a startup self-test that runs `git -c http.curloptResolve=cp-pin-check.invalid:443:127.0.0.1 ls-remote https://cp-pin-check.invalid/x` with a 5 s bound and requires the error to be a connect failure, not "Could not resolve host" (proves the installed git+libcurl honours the pin, including distro builds).

[SEC-2] severity: low
where: `control-plane-go/internal/runtime/exec.go:72-76` (`gitPassEnv` passes `HTTPS_PROXY`/`https_proxy`/`HTTP_PROXY`/`http_proxy`/`ALL_PROXY`/`all_proxy`/`NO_PROXY`); `control-plane-go/internal/worker/build/builder.go:291-293`
problem: With any proxy variable in the worker's environment, git sends `CONNECT host:port` to the proxy and the proxy resolves the host, so `curloptResolve` is never consulted: the rebinding guard is gone and the only guard is the proxy's own policy. A curl connect error through a proxy also names the proxy's address (`Failed to connect to 127.0.0.1 port 9`), which Task 7 would make tenant-visible. Today it needs operator configuration (prod compose sets no proxy; the runbook says not to), hence low, but the guard should not depend on a runbook sentence.
evidence: proxy probe table above: all three variables bypass the pin; adding `-c http.proxy=` restores it.
fix: Add `"-c", "http.proxy="` to `pinArgs` (a pinned clone always connects directly; verified to disable `HTTPS_PROXY`, `https_proxy` and `ALL_PROXY`) and assert it in the exact-argv test. Then drop the proxy variables from `gitPassEnv` too, so the two cannot drift. If proxied egress is ever a requirement, it needs a filtering proxy that refuses private/metadata destinations itself; record that as a decision rather than passing the variables through. Update `runbook/prod-compose.md:90` accordingly.

[SEC-3] severity: low
where: `control-plane-go/internal/gitsrc/hostguard.go:44-79,85-113` (`forbiddenPrefixes`, `ForbiddenAddr`)
problem: The list is a deny-list and misses non-global IPv6 ranges, two of which embed an IPv4 address that a translator would reach:
- `64:ff9b:1::/48` (RFC 8215 local-use NAT64): on a network with a local NAT64 prefix, `64:ff9b:1:a9fe:a9:fe00::` (or the /96 form `64:ff9b:1::a9fe:a9fe`) is translated to `169.254.169.254`/`10.x`. Only the well-known `64:ff9b::/96` gets the embedded check.
- `::ffff:0:0:0/96` (SIIT IPv4-translated): `Unmap()` does not touch it.
- Not globally routable and not refused: `5f00::/16` (SRv6 SIDs), `3fff::/20` (documentation, RFC 9637), `2001:2::/48` (benchmarking), `2001:10::/28`, `2001:20::/28` (ORCHID), IPv4 `192.88.99.0/24` (deprecated 6to4 relay anycast).
Exploit needs an IPv6 route from the worker (Docker bridges have none by default) plus a translator for the first two, and the pin prefers IPv4, but an attacker's DNS can answer AAAA only, so the address set is fully attacker-chosen.
evidence: probe list above (`forbidden=false` for each).
fix: Make IPv6 an allow-list: after the existing embedded checks (`::/96`, `64:ff9b::/96`, `2002::/16`), refuse any IPv6 address outside `2000::/3` except `64:ff9b::/96`; inside `2000::/3` keep the deny entries and replace `2001::/32` with `2001::/23` (IETF special-purpose block: Teredo, benchmarking, ORCHID), add `3fff::/20`; add IPv4 `192.88.99.0/24`. Add the probe addresses above to `TestForbiddenAddr`.

[SEC-4] severity: low (defence in depth; today's defaults are safe)
where: `control-plane-go/internal/worker/build/builder.go:276-277` (`gitSafe`)
problem: Three git features can make a clone or fetch contact a second, server-chosen URL that the pin does not cover: bundle URIs (`transfer.bundleURI`, default false), server-advertised promisor remotes (`promisor.acceptFromServer`, default None, git 2.49+), and submodule fetch (`fetch.recurseSubmodules`, default on-demand, inert while nothing is initialised). Each is off by default today, and system/global config is disabled, so nothing enables them; but the guard relies on defaults that git has changed before.
fix: Add `-c transfer.bundleURI=false -c promisor.acceptFromServer=None -c fetch.recurseSubmodules=false` to `gitSafe` (pinned by the exact-argv test). Also note for the record: `http.followRedirects=false` also stops dumb-HTTP `http-alternates` (git treats alternates as redirects since 2.11.1), so a dumb-protocol server cannot steer objects to another host.

[SEC-5] severity: info (carry-forwards; not regressions of this diff)
- **BuildKit egress is the bigger SSRF primitive, and Task 7 makes it readable.** A tenant Dockerfile `RUN curl http://169.254.169.254/...` or `ADD http://10.0.0.5/...` runs in the `cp-builder` BuildKit container with the VM's network, and Task 7's live build logs will show the response to the tenant. This guard does not and cannot cover it; FS-6's egress firewall (deny RFC 1918, CGNAT, link-local/metadata, ULA from builder and tenant containers) is the control. Recommend that Task 7's build logs are not enabled in any non-development deployment until that firewall exists (state it in the Task 7 gate and the runbook "before first VM deploy" list), since the CTO-4 premise "range check before build output" only holds for the clone step.
- **Image services (Plan 4 Part 2, P2-7).** `docker pull <user image>` makes the Docker daemon resolve and fetch from a registry host the tenant chooses (`10.0.0.5:5000/x`, `169.254.169.254/x`, `localhost:5001/<other tenant's image>`); no pin is possible there. P2-7 needs a registry-host shape check (same `hostIsLiteralOrLocal` rule, refuse `localhost`/the internal `REGISTRY_HOST`) plus a resolve-and-refuse before the pull, and the egress firewall for the rebinding residual.
- Task 8 detect must clone through `Builder.clone` and pass the pin to any later fetch; Task 11 create bodies must call `ValidRepoURL` + `LiteralHostForbidden` (record carry-forwards, agreed).
- NXDOMAIN is retryable (`ResolveError`): bounded by the activity retry policy, no security impact; product choice for Task 7.

## Checked and fine

- Every network git step carries the pin and `followRedirects=false`: `clone` (`builder.go:310-314`) and the `fetch` in `checkoutRef` (`builder.go:410-411`). `switch` and `rev-parse` are local. No `ls-remote`, no submodule update, no LFS anywhere (grep of `"git"` call sites: only `Builder.git` and the startup `git --version`). The worker image installs `git` without `git-lfs`, and with system/global config disabled no `filter.lfs` is configured even on a dev machine that has it.
- Pin ordering/override: `-c` values come after `gitSafe` and before the subcommand; command-line config is read last, so a repo config cannot reset or prepend to the resolve list; `http.<url>.*` overrides can only come from config we do not let anyone write.
- Host the pin keys on vs host curl uses: case, userinfo, leading-zero and empty ports all hit the pin (probes). Trailing dot, numeric last label (inet_aton/WHATWG forms), non-`[A-Za-z0-9._-]` characters, `%`-escapes (ASCII ones refused by `url.Parse`, others by `repoHost`), IP literals, zones and IDN (non-ASCII refused; punycode is plain ASCII and resolves normally) are all refused before any lookup. `ValidRepoURL` limits the URL to printable ASCII, and Go refuses `\` in host and userinfo, so the Go/curl parser differential for `\`, `#@`, `?@` and double `@` does not reach git.
- Mixed answers: any forbidden address refuses the whole host, so a public+private answer cannot be used to pin the public one and rebind; the pin is the checked address, unmapped.
- Protocols: `protocol.allow=never` + `protocol.https.allow=always`; `ResolveRepoHost` repeats the https check. `followRedirects=false` (not git's default `initial`) refuses every redirect, including the first `info/refs` one; the real-git test proves the control run follows and the flagged run does not.
- Error text: `ErrHostForbidden` is a fixed string and `buildError` maps it (before `ErrInvalid`) to non-retryable `repo_host_forbidden: repository host is not allowed` with no cause, so a wrapped "clone 10.0.0.5" never reaches Temporal. `ResolveError` has a fixed message and no `Unwrap`; the resolver error (DNS server address) goes only to the worker WARN log, with the URL redacted. Git's own connect errors name the host, and the address in them is the pinned public one.
- API/worker consistency: both use `repoHost` + `hostIsLiteralOrLocal`, so a URL the API accepts can fail in the worker only by DNS; legacy rows with a literal IP fail `repo_host_forbidden`. `POST /services` is the only route that sets `repoUrl` (grep of `internal/api`).
- Credentials in the URL (`https://token@host/...`): the pin and the shape check use the host only; `RedactURL`/`Scrub` keep the token out of logs and errors (unchanged).
- Other server-side fetches of user input: no `net/http` client in `internal/` or `cmd/` outside tests; `docker pull` pulls only our own registry image (`job.Image`) and `PROBE_IMAGE`. Railpack `prepare` talks to fixed mise/GitHub hosts (Task 3 list); its egress is covered by the FS-6 firewall item, not by this guard.

RESULT: FINDINGS (critical 0, high 0, medium 1, low 3, info 1)
