# Plan 4 Task 6a: Security review, round 2 (SSRF guard fix round 1)

Reviewer: Security. Scope: `7b98682` (squashed into `3e3a32d`), `4f1033a` (squashed into `3e3a32d`), `38b1534` (squashed into `3e3a32d`), `450b1d0` (squashed into `3e3a32d`), `54fa7f9` (squashed into `3e3a32d`), `787fa8a` (squashed into `3e3a32d`), `733bf07` (squashed into `3e3a32d`) (code) and `0bbef26` (squashed into `3e3a32d`), `25e0015` (squashed into `3e3a32d`) (docs, record). Inputs: round 1 `task-6a-security.md` (SEC-1..5), `task-6a-staff.md` (STAFF-1..10), record "Fix round 1" in `task-6a.md`.

## Tools

- `gitleaks detect --log-opts="7b98682^..25e0015"` (squashed into 3e3a32d): 9 commits scanned, no leaks found.
- `govulncheck ./...` (180 s alarm): No vulnerabilities found (exit 0).
- `gosec -quiet` on `internal/gitsrc`, `internal/worker/build`, `internal/runtime`, `cmd/worker`: 4 issues, none new.
  - G101 `internal/worker/build/buildsecrets.go:23`: the env-name prefix `CP_BUILD_SECRET_`, not a credential (round 1, pre-existing).
  - G204 `internal/runtime/exec.go:94`, `:125` and `internal/runtime/logstream.go:65`: `exec.CommandContext(ctx, name, args...)`. `internal/runtime` is the one package allowed to shell out (CLAUDE.md conventions), commands are argument lists, never `sh -c`. These lines predate this diff, which touched only `gitPassEnv` in `exec.go`. False positives by design.
- Tests (no Docker, dev stack untouched):
  - `go test -short -count=1 ./internal/gitsrc/ ./cmd/worker/ ./internal/worker/build/ ./internal/runtime/`: all ok.
  - `go test -count=1 ./internal/gitsrc/ ./internal/worker/build/ ./cmd/worker/` (includes the real-git pin test, the GitHub fixture clone and the real-DNS `localtest.me` refusal): all ok.

## Probes (scratchpad only, deleted afterwards)

Installed git: `git version 2.39.5 (Apple Git-154)`. The git probes pin `example.invalid:443` to `127.0.0.1` (closed port). "Failed to connect to example.invalid port 443" means a direct, pinned connect; "Failed to connect to 127.0.0.1 port 9" means a proxy was used.

### Proxy (SEC-2 / STAFF-1)

Clean environment as `gitEnv` builds it, plus the variable under test, with the exact `pinArgs`:

| Environment / config | Result |
|---|---|
| `HTTPS_PROXY`, `https_proxy`, `ALL_PROXY`, `all_proxy` set | direct, pinned (each) |
| `HTTPS_PROXY` set, without `http.proxy=` (control) | through the proxy |
| `HTTPS_PROXY` + `NO_PROXY=*` | direct, pinned (NO_PROXY is irrelevant: no proxy is ever configured, and `gitPassEnv` drops it anyway) |
| `-c http.https://example.invalid.proxy=...` before the pin | **through the proxy**: git's URL-matched key beats the generic `http.proxy` whatever the order |
| `remote.origin.proxy` in the repo's `.git/config`, then `fetch origin` | **through the proxy**: the remote's proxy overrides `http.proxy` |

The last two rows are not reachable today; see SEC-R2-2. The empty `http.proxy` makes git set `CURLOPT_PROXY ""`, which turns off libcurl's own environment lookup. Git's own `HTTPS_PROXY`/`ALL_PROXY` fallback only runs when `http.proxy` is unset. `runtime.gitPassEnv` now passes no proxy variable (`TestGitEnvIsAllowListed` sets all eight). The exact-argv test, the IPv6 test (`hostguard_test.go:138`) and the pin-shape test (`:261`) all assert `http.proxy=`.

### IPv6 allow-list order (SEC-3 / STAFF-9)

`ForbiddenAddr` from a copy of `hostguard.go`:

- **Refused:**
  - 6to4 with a non-public embedded IPv4: `2002:0a00:1::1`, `2002:a9fe:a9fe::`, `2002:c0a8:101::1`, `2002:6440::1` (CGNAT), `2002:c058:6301::` (192.88.99.1), `2002::`, `2002:7f00:1::`, `2002:e000:1::1`, `2002:ffff:ffff::1`.
  - The whole `2001::/23` block: `2001::1`, Teredo `2001:0:a9fe:a9fe::`, `2001:1::1`, `2001:3::1`, `2001:4:112::1`, `2001:20::1`, `2001:30::1`, `2001:1ff:ffff:ffff::1`.
  - Well-known NAT64 with a non-public embedded IPv4: `64:ff9b::10.0.0.1`, `::169.254.169.254`, `::127.0.0.1`, `::100.64.0.1`, `::192.88.99.1`, `::0.0.0.0`.
  - Local-use NAT64 `64:ff9b:1::a9fe:a9fe` and `64:ff9b::1:0:0` (outside the /96).
  - Mapped forms: `64:ff9b::ffff:a9fe:a9fe`, `::ffff:10.0.0.1`, `::ffff:0:10.0.0.1` (SIIT), `::10.0.0.1`.
  - Special ranges: `3fff:fff::1`, `2001:db8::1`, `5f00::1`, `fd00::1`, `fe80::1%eth0`, `::`, `::1`, `::ffff:0.0.0.0`.
- **Allowed:** `2002:808:808::1` (6to4 of a public IPv4), `64:ff9b::8.8.8.8`, `2001:200::1`, `2600::1`, `2620:4f:8000::1`, `3fff:1000::1` (outside the /20), and `::8.8.8.8` (SEC-R2-1).

The order holds. `Unmap()` handles `::ffff:0:0/96`. The `::/96` check and the NAT64 /96 check recurse on the embedded IPv4, so every non-public IPv4 range applies to them. Everything else outside `2000::/3` is refused before any deny entry is looked at. Inside `2000::/3`, 6to4 recurses on bytes 2-5, and `2001::/23`, `2001:db8::/32` and `3fff::/20` cover the IANA special-purpose entries in that space (Teredo, PCP/TURN anycast, AMT, AS112, benchmarking, ORCHID v1/v2, DRIP, documentation). Teredo is refused as a block, so its obfuscated embedded client IPv4 does not matter. No hole found.

### `@` rule (STAFF-8)

`ValidRepoURL` cuts the authority at the first `/`, `?` or `#` after `://`. That is the same boundary Go's `url.Parse` uses (query and fragment are split off before the authority) and the one curl and git's `credential_from_url` (`strcspn(cp, "/?#")`) use.

- Refused: `https://a@b@github.com/x`, `https://@@github.com/x`, `HTTPS://a@b@github.com/x`.
- Accepted: `@` after the authority (`/x@y`, `?x@y@z`, `#a@b@c`), `%40` in the userinfo, and `https://github.com:443@evil.com/x`. Go and curl both read the host as `evil.com` there, which is what gets checked and pinned.

The API (`ValidRepoURL` + `LiteralHostForbidden`, which goes through `repoHost`) and the worker (`repoHost`, now calling `ValidRepoURL` first) share one function. A URL the API accepts can therefore fail in the worker only on DNS. A legacy row with two `@` fails as `invalid_build_source`, non-retryable.

### git 2.37 floor (SEC-1)

`gitVersionRE` is unanchored and needs `major.minor.patch` after `git version `:

- Apple `2.39.5 (Apple Git-154)`, Windows `2.37.0.windows.1`, rc builds `2.37.0.rc1` and `2.37.0-rc0`, and dev builds `2.36.0.123.gabc` all parse to the right major.minor.
- `2.36.x` is refused, `2.37.0` is accepted, and `3.x`/`2.100` pass.
- An `Atoi` overflow reads as 0, so it is refused.
- `2.37.0-rc0` already has `http.curloptResolve` (the feature was merged before rc0).
- The startup check runs the same `git` from `PATH` that `ExecRunner` runs, because `gitPassEnv` passes `PATH`.
- Residual: a git 2.37+ built against libcurl older than 7.21.3 (2010, no `CURLOPT_RESOLVE`) is not a realistic build. The optional self-test the record declined is not needed.

### Address only in the WARN log (STAFF-6 / STAFF-7)

- `HostForbiddenError.Error()` is the fixed `ErrHostForbidden` text. The type has no `Unwrap` (tested), and `Is` matches only `ErrHostForbidden`.
- `buildError` maps it, before `ErrInvalid`, to `NewNonRetryableApplicationError("repo_host_forbidden: ...", ..., nil)`. Temporal sees no cause, and the activity never returns the raw error.
- Even an unmapped return (a future caller) would serialise only the fixed message, since Temporal uses `Error()` plus `Unwrap`.
- `Addr` is read only in `Builder.clone`, into `b.Log.Warn("repo host refused", ...)`. `b.Log` is the worker's process logger (`cmd/worker/startup.go:228`), not a deployment log sink. `grep` finds no other reader.
- The API never resolves, so `Addr` never exists there.
- Task 7's sink (`build.LogSink`, `[clone]` lines) is planned to carry git's output and the activity's scrubbed error, not `b.Log`. See SEC-R2-3 so it stays that way.

### SEC-4

`gitSafe` carries `transfer.bundleURI=false`, `promisor.acceptFromServer=None` and `fetch.recurseSubmodules=false`, asserted by the exact-argv test (`builder_test.go:98`). git 2.39 ignores the unknown `promisor.*` key (real-git tests pass).

## Findings

[SEC-R2-1] severity: info
where: `control-plane-go/internal/gitsrc/hostguard.go:113-116` (IPv4-compatible branch) and the `ForbiddenAddr` doc comment
problem: An IPv4-compatible address with a public embedded IPv4 (`::8.8.8.8`) is allowed. The doc comment says only `2000::/3` and well-known NAT64 pass. This is not a hole: Linux sends `::a.b.c.d` (if at all, through an automatic `sit0` tunnel) to the embedded IPv4, which is public. But the code and the comment disagree, and the form is deprecated (RFC 4291) and never a real repo host.
fix: Refuse `::/96` outright (`if isZero(b[:12]) { return true }`, which keeps `::` and `::1` refused) and add `::8.8.8.8` as a forbidden row. Otherwise, add it to the comment's list of allowed forms. Either is fine. It can wait for the next touch of the file.

[SEC-R2-2] severity: info (carry-forward, Task 11)
where: `control-plane-go/internal/worker/build/builder.go:296-301` (`pinArgs`), `:428` (`checkoutRef` fetch); plan Task 11 detect clone
problem: The probes above show that `http.<url>.proxy` and `remote.origin.proxy` override the empty `http.proxy`, and git config can add `http.<url>.*` keys. Today none of these can be set: system and global config are off, `GIT_CONFIG_*` is not passed, only `git clone` writes the clone's `.git/config` (git never checks out a `.git` path), and the one later network step (the fetch) runs right after the clone. Task 11 reuses the pin for later network steps in detect. If anything that reads tenant content (Railpack prepare, a config writer) runs in the repo before such a step, a write to `.git/config` would bypass both the proxy-off and the redirect setting.
fix: Add to the Task 11 carry-forward: every network git step runs before any tool that reads or writes tenant content in the clone, or runs against a fresh clone. Optionally add a test that `.git/config` holds no `proxy`/`http.` keys before the fetch.

[SEC-R2-3] severity: info (carry-forward, Task 7)
where: `control-plane-go/internal/worker/build/builder.go:313-327`; plan Task 7 `build.LogSink`
problem: The refused address (`addr`) and the resolver error (DNS server) are safe only because `b.Log` is the worker's process log. If Task 7 tees `Builder.Log` into the tenant-visible build sink, or adds a "[clone] refused: <addr>" line, a tenant could read the probe result again (a readable internal resolver).
fix: Task 7 Step 1 adds a test: a refused host and a failed lookup each write only the fixed `repo_host_forbidden` / `could not resolve` text to the sink, never the address or the resolver error.

Doc nit (not a finding): `runbook/prod-compose.md:90` still lists refused ranges as a deny-list ("loopback, private, ... (IPv4-mapped forms included)"). Adding "and any IPv6 address outside global unicast `2000::/3`" would match the code.

## Round-1 items

| Item | Status |
|---|---|
| SEC-1 (git floor 2.37) | Fixed, `7b98682` (squashed into `3e3a32d`); parsing checked above |
| SEC-2 / STAFF-1 (proxy) | Fixed, `4f1033a` (squashed into `3e3a32d`); probes above; env list and argv asserted |
| SEC-3 / STAFF-9 (IPv6 allow-list) | Fixed, `38b1534` (squashed into `3e3a32d`); no hole; SEC-R2-1 info |
| SEC-4 (bundle URI, promisor, submodules) | Fixed, `450b1d0` (squashed into `3e3a32d`) |
| SEC-5 (carry-forwards) | Recorded in the plan (Task 7, Task 11, Task 13 gate, P2-7) and backlog FS-6 by `0bbef26` (squashed into `3e3a32d`) |
| STAFF-6 / STAFF-7 (bool host check, address to WARN log) | Fixed, `787fa8a` (squashed into `3e3a32d`), `733bf07` (squashed into `3e3a32d`); address reaches only the worker log |
| STAFF-8 (one `@`) | Fixed, `54fa7f9` (squashed into `3e3a32d`); API and worker share the rule |

RESULT: CLEAN (critical 0, high 0, medium 0, low 0; info 3: SEC-R2-1 code/comment mismatch, SEC-R2-2 and SEC-R2-3 carry-forwards)
