# Plan 4 Task 6a: Staff review

Scope: `e218b73` (squashed into `3e3a32d`) (guard, builder clone path, activity mapping, API check, CLAUDE.md, runbook), `222c981` (squashed into `3e3a32d`) (engineer record, backlog). Task text: plan "### Task 6a"; Engineer record `review/plan4/task-6a.md`.

What I ran (no Docker, no dev stack): `go build ./...`, `go vet` and `golangci-lint run` on `internal/gitsrc`, `internal/worker/build`, `internal/api`, `internal/workflows` (all clean, 0 issues). I also ran these tests without `-race`: `go test ./internal/gitsrc` (ok); the guard, real-git and `BuildAndPush` tests in `internal/worker/build` (all pass, real-git and real-DNS tests included); `TestBuildImage*` in `internal/workflows` (ok). `internal/api` needs Docker and was not run. An untracked throwaway file, `internal/worker/build/zz_verify6a_test.go` (another reviewer's), fails `TestV6aRealCloneAndCommitFetch` because `V6A_SHA` is not set. That is not this commit. I did not touch the file.

I also probed git directly from the scratchpad (git 2.39.5, macOS):
- A refused redirect: git says `fatal: unable to access '<url>': The requested URL returned error: 301`, exit 128. The `Location` is not printed.
- GitHub renamed repos: `git -c http.followRedirects=false ls-remote https://github.com/docker/docker` (now `moby/moby`) succeeds. `GET /docker/docker(.git)/info/refs?service=git-upload-pack` answers 200. Only the web page (`/docker/docker`) answers 301.
- `https://x@127.0.0.1@github.com/...` with a pin for `github.com`: curl says `URL rejected: Bad hostname` and never connects.

## Summary

The design is right and matches the task. The guard resolves once, checks every address, pins git to the checked address with `http.curloptResolve` and turns redirects off. That closes the rebinding window instead of only narrowing it. The host-shape rule is shared by the API and the worker, so a bad host fails at create, not at deploy. The error mapping is correct:
- `ErrHostForbidden` → non-retryable `RepoHostForbidden` with a fixed message and no cause, matched before `ErrInvalid`;
- `*ResolveError` → retryable, with a fixed message and deliberately no `Unwrap`. Deviation 6 is a good catch, backed by the workflows test.

The tests are strong. Highlights:
- `TestForbiddenAddr` covers each range plus the mapped, compatible, NAT64 and 6to4 forms.
- Every refused path asserts that git never ran.
- The real-git test proves the pin is honoured. Its control run shows that `followRedirects=false` is what blocks the redirect.

All five deviations are justified. The stricter host shape (3) and the pin written exactly as the host appears (4) follow from how curl keys its DNS cache. No workflow code changed, so replay is unaffected.

No critical or high findings. One medium (proxy env bypass, which answers open question c), the rest low.

## Findings

```
[STAFF-1] severity: medium
where: internal/runtime/exec.go:72-76 (gitPassEnv), internal/worker/build/builder.go pinArgs
problem: gitPassEnv passes HTTPS_PROXY/https_proxy/HTTP_PROXY/ALL_PROXY/all_proxy to git. With any of them set, curl sends CONNECT host:port to the proxy, the proxy does its own DNS, and http.curloptResolve no longer applies. The SSRF guard silently turns into a check-then-use race (and into no check at all if the proxy can reach internal ranges), with nothing in the logs. Production sets none and the runbook says not to, so this is a configuration trap, not a live bug.
evidence: runtime/exec.go gitPassEnv lists all eight proxy variables. git reads those variables itself (http.c) and also hands them to libcurl, so `-c http.proxy=` cannot override them. The Engineer's record notes the gap as a carry-forward.
fix: drop the proxy variables from gitPassEnv. git's only network peer is the user's repo host, and the guard is the security boundary for it. An operator who needs egress through a proxy has to filter there, which the egress-firewall item (FS-6 other half) owns. Extend the existing gitEnv test so HTTPS_PROXY/ALL_PROXY are not passed, and change the runbook line to "the worker ignores proxy variables for git". If keeping proxy support matters more, the minimum is a startup WARN in cmd/worker when any of them is set ("repo host pin is bypassed through the proxy"). I prefer dropping them: it is a one-line change.

[STAFF-2] severity: low
where: internal/gitsrc/hostguard.go:258 (ResolveError), internal/workflows/activities.go buildError (fall-through)
problem: Two user-caused failures retry 6 times (about 5 minutes of 10/20/40/80/160 s backoff) before failing with a message the user can't act on:
  (a) NXDOMAIN, e.g. a typo in the host: "could not resolve the repository host", retryable;
  (b) a refused redirect: "git clone: fatal: unable to access '...': The requested URL returned error: 301".
This is the same waste Task 7 removes for "Repository not found". Not a defect in 6a: the plan says a DNS failure is retryable.
evidence: deploy.go retry (MaximumAttempts 6); git output above.
fix (Task 7, carry-forward): add `NotFound bool` to ResolveError, set from `errors.As(err, &dnsErr) && dnsErr.IsNotFound && !dnsErr.IsTemporary && !dnsErr.IsTimeout`, still with no Unwrap. Map it to non-retryable `repo_unreachable: repository host not found`. Map git stderr matching `The requested URL returned error: 30[1-8]` to non-retryable `repo_unreachable: the repository URL redirects to another location; enter the repository's current URL`. SERVFAIL and timeouts stay retryable. See open questions (a) and (b) below.

[STAFF-3] severity: low (docs)
where: docs/superpowers/runbook/prod-compose.md:90 ("so a renamed GitHub repo (which redirects) must be re-entered under its new URL")
problem: For git this is wrong. GitHub serves smart HTTP for a renamed repo directly (200 on info/refs), so clones of renamed GitHub repos keep working with redirects off. Only the web page redirects. Hosts that do redirect git endpoints (some self-hosted Gitea/GitLab setups, path normalisation such as adding `.git`, moved instances) are the ones that break.
evidence: ls-remote and curl results above (docker/docker → moby/moby).
fix: reword: "git does not follow HTTP redirects; a host that redirects its git endpoints (e.g. a moved self-hosted instance) must be entered under its final URL. GitHub renames keep working (GitHub serves the old path without a redirect)."

[STAFF-4] severity: low (docs, plan conformance)
where: docs/superpowers/review/backlog.md:62; docs/superpowers/plans/2026-10-11-go-plan4-railway.md Tasks 7, 8, 11
problem: The P1 T8 SEC note on line 62 (the original SSRF report) is still listed as open. The FS-6 entry on line 450 is marked FIXED. The carry-forwards exist only in task-6a.md, which the later tasks' engineers won't read:
  - Task 8: detect clones through Builder.clone and reuses the pin;
  - Task 11: every create body checks LiteralHostForbidden;
  - Task 7: NXDOMAIN and redirect mapping;
  - proxy (if STAFF-1 is not fixed now).
fix: mark line 62 FIXED `e218b73` (pointing at FS-6). Add one line each to the plan's Task 7, Task 8 and Task 11 bullets (Task 8 already says "through the Task 6a guard"; add "reuse the returned pin for any later fetch").

[STAFF-5] severity: low (docs)
where: .claude/CLAUDE.md "POST /services" line
problem: The docs say "a literal-IP or `localhost` host is 400 `invalid_repo_url`", but the rule also refuses a leading or trailing dot, `..`, any character outside `[A-Za-z0-9._-]` (so an IDN host must be entered as punycode) and a numeric last label (`127.1`, `2130706433`). Someone reading the API docs can't explain a 400 for `https://bücher.example/` or `https://host.`.
fix: "(https only; the host must be a DNS name: IP literals, `localhost`, a trailing dot, a numeric last label and non-ASCII names (use punycode) are 400 `invalid_repo_url`)".

[STAFF-6] severity: low
where: internal/gitsrc/hostguard.go:160 hostIsLiteralOrLocal
problem: It returns the parsed `netip.Addr`, but both callers discard it (`_, bad :=`), and the doc comment still describes that return. Dead API.
fix: return only bool and drop the sentence from the comment.

[STAFF-7] severity: low (operability)
where: internal/worker/build/builder.go clone
problem: A refused host leaves no worker log line. The Temporal failure says only "repository host is not allowed", on purpose. An operator investigating a user report ("my GitLab instance is refused") has no way to see which address triggered the refusal, e.g. split-horizon DNS returning a private address to the worker.
fix: have ResolveRepoHost return a `*HostForbiddenError{Addr netip.Addr}` with `Is(ErrHostForbidden)` (fixed Error() text and no Unwrap of the address, same as ResolveError), and log `b.Log.Warn("repo host refused", "repo", RedactURL(url), "addr", fe.Addr)` in the worker log only. Optional; no tenant-visible change.

[STAFF-8] severity: low (hardening)
where: internal/gitsrc/gitsrc.go ValidRepoURL / hostguard.go repoHost
problem: A parser differential on userinfo containing '@'. For `https://x@10.0.0.5@github.com/`, Go takes the last '@' (host github.com, which is checked and pinned) while curl takes the first (host "10.0.0.5@github.com"). Today curl rejects that host ("URL rejected: Bad hostname", observed above), so nothing connects. The safety rests on curl's hostname check, not on our own rule.
fix: refuse more than one '@' in the authority (`strings.Count(u.User.String() ...)` or count '@' in the raw authority before the first '/') in ValidRepoURL, with an API test row. Cheap and removes the differential.

[STAFF-9] severity: low
where: internal/gitsrc/hostguard.go forbiddenPrefixes / ForbiddenAddr
problem: Two IPv6 non-global ranges pass:
  - `64:ff9b:1::/48`: RFC 8215 local-use NAT64, whose embedded IPv4 is not checked;
  - `::ffff:0:0/96`: SIIT IPv4-translated, e.g. `::ffff:0:a9fe:a9fe`.
On a NAT64 network either one can reach an internal IPv4 address. The real exposure is low: the pin prefers IPv4, and the worker's networks have no IPv6 route.
fix: for IPv6, allow only `2000::/3` (global unicast) plus `64:ff9b::/96` with a public embedded IPv4, and refuse everything else. The forbidden list then needs only the exceptions inside 2000::/3. Add the two addresses above as forbidden rows.

[STAFF-10] severity: low (verification)
where: Engineer record "Real run (Step 2-4)"
problem: The pin was proven with macOS git 2.39 (SecureTransport/LibreSSL curl). The worker image's Alpine git 2.52 with musl and its own libcurl never ran a pinned clone. The plan's real run was "a deploy of a public fixture repo still clones". A full deploy was not run.
fix: Task 7's real deploy (or scripts/smoke-worker.sh on the next Verifier run) should confirm a clone through the worker image, with `http.curloptResolve` in the argv. No code change.
```

Test-quality note (no finding): `TestRealGitClonePublicFixtureThroughPin` skips only when DNS fails, so a machine with DNS but no route to GitHub fails instead of skipping. `TestRealResolverRefusesHostResolvingToLoopback` depends on the third-party `localtest.me` still answering 127.0.0.1. Both are acceptable for opt-in real tests (`-short` skips them). If the second ever answers a public address, git would run against that host and the test would fail loudly, not pass silently.

## Engineer's open questions

**(a) NXDOMAIN: retry or non-retryable `repo_unreachable`?** Non-retryable, in Task 7 (STAFF-2). An NXDOMAIN answer is authoritative. Its realistic causes are a typo or a deleted domain, and six attempts over about 5 minutes only delay a message the user has to act on anyway. Keep SERVFAIL, timeouts and `IsTemporary` retryable, since they really are transient (Docker's embedded DNS forwarding to an upstream that is briefly down). Use a message distinct from git's "repository not found or not public": "repository host not found" tells the user to check the host, not the repo's visibility. The bool has to travel on ResolveError without restoring Unwrap, because the resolver error still names the DNS server.

**(b) Refused redirects and renamed GitHub repos.** The user impact is smaller than the record and runbook assume. GitHub (and gitlab.com, checked with the renamed `gitlab-org/gitlab-ce`) serve the old path's git endpoints without a redirect, so renamed repos keep cloning (STAFF-3). The users affected are those whose host redirects git traffic: a self-hosted instance that moved, or a host that normalises the path. For them the current experience is poor: about 5 minutes of retries, then `git clone: fatal: unable to access 'https://…': The requested URL returned error: 301`. A developer can decode that, but it doesn't say what to do. Product angle: map it non-retryably to "The repository URL redirects to another location. Enter the repository's current URL (the address your browser ends up on)." (STAFF-2). Keep the redirect refusal itself. Following redirects would need a re-resolve and re-check per hop, which git cannot do, and a redirect is exactly the move from a public host to an internal one.

**(c) Proxy env bypassing the pin.** Fix it now by dropping the proxy variables from `gitPassEnv` (STAFF-1). It is a one-line change, removes a silent off-switch for the guard, and costs nothing in production, which sets no proxy. If proxy support is wanted later, it belongs with the egress firewall, and the proxy itself must refuse private ranges. Document it that way and don't pass the variables through.

RESULT: APPROVE (0 critical, 0 high, 1 medium, 9 low). I recommend fixing STAFF-1 in a small follow-up before Task 7, along with the docs fixes STAFF-3/4/5. STAFF-2 is a Task 7 carry-forward. The rest are optional hardening.
