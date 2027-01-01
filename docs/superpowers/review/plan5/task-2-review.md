# Plan 5 Task 2: combined Security + Staff review (2027-01-01)

Commit `01ca0f1`, reviewed in an isolated worktree. No commits, no dev stack, no `.env`. All mutations and probes were reverted. GitHub was contacted only for public docs and two unauthenticated public API reads.

## Commands (from `control-plane-go/`)
- `go build ./... && go vet ./...`: clean
- `go test -count=1 -race ./internal/github ./internal/config ./cmd/...`: all ok
- `go test -short ./...`: all ok
- `golangci-lint run`: 0 issues. `gosec -quiet -exclude=G204 ./...`: exit 0, no findings
- `govulncheck ./...`: no vulnerabilities. `gitleaks` on the commit: no leaks
- 37 local mutations: 12 survived (listed in T2-1 and T2-5)

## Findings

### [T2-1] severity: medium (Security + Staff, test gap). Nothing proves the token cache keeps installations apart
where: `control-plane-go/internal/github/app_test.go` (`TestTokenCache`, last check); code `app.go:247-278`

problem: the code is correct, but the test for it cannot fail. Installation 78 is read at +50 min, when the fake's tokens (always expiring at +60 min) are already due for refresh. So 78 mints even if it shares 77's entry, and the fake never checks the path or the returned value.

evidence: both mutants pass the package's tests: `c.entry(installationID)` -> `c.entry(0)`, and `InstallationToken(ctx, installationID, …)` -> `InstallationToken(ctx, 77, …)`.

failure scenario: a later change to the key (or to the cache for T2-2) gives user B's repository list user A's installation token. B sees A's private repository names and the suite stays green.

fix: new test at a fixed `testNow`. The fake returns a token derived from the installation id in `r.URL.Path`. Get 77, 78, then 77 again: each gets its own token, with exactly 2 mints.

### [T2-2] severity: medium (Staff). The cache keeps serving a token GitHub has already invalidated
where: `control-plane-go/internal/github/app.go:261` (`TokenCache.Get`)

problem: an entry leaves the cache only by age. There is no way to drop it.

evidence: with a fake that mints normally and answers 401 to the list call, a second `Get` + `ListRepos` reuses the dead token and returns `ErrAccessRevoked` again.

failure scenario: GitHub invalidates the token early (for example the App is suspended, or uninstalled and reinstalled). For up to 50 minutes Task 4 answers 409 `github_access_revoked`, "reconnect", although access is fine and reconnecting does not help. Only an API restart does.

fix: add `Drop(installationID int64, tok Token)`, which removes the entry only if it still holds that token, so a late caller cannot drop a fresh one. Task 4 calls it on a 401 from a list call and retries once. It should also drop on unlink. Needed before Task 4 uses the cache.

### [T2-3] severity: low (Staff; CTO ruling needed before Task 5). A server-side key problem is reported as the user's access being revoked
where: `control-plane-go/internal/github/client.go:191`

problem: a 401 on a call signed with the App JWT means a wrong App id, a deleted or rotated key, or a clock more than about a minute off. It is never about the installation. It follows the plan's mapping, but all causes become `ErrAccessRevoked`.

failure scenario: the operator deletes the old key before restarting the worker. Every linked service then fails non-retryably with "Infra Pilot can no longer read this repository on GitHub. Reconnect it", and nothing points at the server.

fix: a 401 on `InstallationToken` and `Installation` becomes its own `ErrAppAuth` (not `ErrAccessRevoked`). Callers log ERROR naming the App id and key fingerprint, and tell the user it is a server problem. Keep 403/404/422 as they are.

### [T2-4] severity: low (Security). A `Token` in an unexported struct field prints in clear text
where: `control-plane-go/internal/github/app.go:72-82`

problem: the comment says every fmt verb and slog print `[REDACTED]`. fmt cannot call methods on unexported fields, so that is not true there. `TestTokenNeverFormats` only uses exported fields.

evidence: for `struct{ tok Token }`, `fmt.Sprintf("%v")` and slog's text handler (the default `LOG_FORMAT`) print the value. slog's JSON handler does not. `TokenCache` itself is safe because it has its own `Format`.

failure scenario: Task 5 keeps the token in an unexported field of a build struct and someone logs that struct with `%+v`.

fix: hold the value behind a pointer, for example `Token{v *string; ExpiresAt time.Time}` with `NewToken` and `Value()`. fmt prints a nested pointer as an address. Add the unexported case to the test. If the plan's `Value string` must stay, correct the comment and give every struct that holds a Token its own `Format`.

### [T2-5] severity: low (Staff, test gap). Guards that can be removed without a test failing
where: `control-plane-go/internal/github/client.go:100-101,228,325`; `app.go:100,170`; `internal/config/github.go:129`

Each of these survived removal:
- same-scheme check on redirects. Most important: `https://api.github.com` -> `http://api.github.com` has the same host, so without it the token goes out in plain text
- "only GET is redirected" (the test's POST redirects all go to another host)
- the redirect limit of 3
- the returned id must match the requested one (`Repo`, `Installation`)
- at most 500 repository ids
- transport errors without the URL (`oe.Error()` -> `err.Error()`)
- key-file parse errors without file content (the "not a key" case never checks for its content)

The plain `==` HMAC mutant also survives. That is expected: constant time is not testable this way, and the code uses `hmac.Equal`.

fix: call `client().CheckRedirect` directly with a table (http downgrade, other port, POST same host, 4th hop), and add one case for each of the others.

### [T2-6] severity: low (Staff). `migrate encrypt-env` and `convert-services` fail on a GitHub setup they do not use (deviation 7)
where: `control-plane-go/cmd/migrate/encrypt.go:445`, `cmd/migrate/convert.go:92`; `internal/config/config.go` (`RequireWorker`)

problem: both call `RequireWorker` only for the encryption key. CLAUDE.md says "the API and worker then refuse to start" and does not mention migrate.

failure scenario: on a host without the key file, or with a mode 0644 file outside development, an operator cannot run `encrypt-env`, and the error is about GitHub.

fix: export `RequireEncryptionKey` and call it from both commands. Malformed `GITHUB_*` values and `GITHUB_APP_PRIVATE_KEY` still stop every command in `Load`, which is right for the second one. Add that sentence to CLAUDE.md.

### [T2-7] severity: low (Security). A user token that never expires is accepted
where: `control-plane-go/internal/github/oauth.go:58-61`

problem: CTO-2 does not revoke the user token because "GitHub expires it after 8 h". GitHub's docs say `expires_in` is omitted when the App has opted out of expiring tokens. The code then returns a zero `ExpiresAt` and carries on.

failure scenario: "Expire user authorization tokens" is off in the App (the runbook says on, nothing checks it). Each connect leaves a valid, unlimited user token at GitHub that nobody revokes. Infra Pilot does not store it, so this matters only if it leaks in flight.

fix: refuse an answer without a positive `expires_in` with a fixed error that names the App setting, and add a test.

## Checked, no finding
- **Webhook signature:** HMAC-SHA256 over the raw bytes, `hmac.Equal`, `sha256=` only, empty secret refused. Missing, malformed, truncated and over-long headers are refused. The vector is the one on docs.github.com.
- **JWT:** RS256, `iat` -60 s, `exp` +9 min, `iss` = App id. All within the documented limits.
- **Token narrowing:** the body is exactly one repository plus `contents: read`. An empty list is refused. Only the cache asks for a whole-installation token, and it is read-only. Revoke uses the token itself.
- **Cache concurrency:** one mint per installation at a time, waiters respect their context, errors are not cached, race detector clean.
- **OAuth state:** every single-byte change is refused, expiry is inside the MAC, keys under 32 bytes are refused. One-time use is the caller's job and is documented.
- **HTTP client:** redirects to another host are not followed. 10 s timeout covers the body. The 1 MiB limit applies after decompression. Pagination URLs are never followed.
- **Injection:** ids are integers, `owner/name` is checked, queries are encoded, tokens are checked before they reach a header.
- **Errors and logs:** every call was tested against an answer echoing its own credentials. No header, body or URL reaches an error.
- **Key file:** the mode is checked on the opened file, and symlinks are followed to that file. A swap between the two stats needs write access to the operator's own directory. 2048-bit minimum, PKCS#1/PKCS#8, 64 KiB limit. `.dockerignore` already excludes `*.pem`.
- **Partial configuration:** API and worker name the missing variables; off when `GITHUB_APP_ID` is unset, even if others are set.
- **Push payloads:** tags, deletes, zero SHA and null `head_commit` decode correctly. Unused fields such as the commit list are skipped.
- **CLAUDE.md:** accurate except for T2-6.

## Deviations
1. Methods on `App`: accepted. 2. 403 rate limit is `ErrUnavailable`: accepted, GitHub documents 403 or 429 for it. 3. 422 on the token call is revoked: accepted; docs list 422 only as "validation failed", so check it live at the gate. 4. `OAuthError`: accepted. 5. Empty list refused: accepted. 6. Same-host GET redirects: accepted, needed for renames (see T2-5). 7. See T2-6. 8. No values in config errors: accepted.

`GET /repositories/{id}` is not in the REST reference, but it answers 200 for a public repository today, and GitHub's own 301 for a renamed repository points at it. With a one-repo token, the documented `GET /installation/repositories` returns the same data if it ever goes away.

## Engineer's open questions
- Skip markers: GitHub documents `[skip actions]`, `[actions skip]` and the `skip-checks: true` trailer as well. The plan says "as GitHub Actions" but lists neither. Recommend adding the two markers and leaving out the trailer. CTO/Product to rule.
- 401 on a JWT call: T2-3. Cache drop: T2-2.
- Invalid branch names: Task 4 should hide them, since creating a service with one is refused anyway.

## Notes for later tasks
- Task 6: `After` is not validated here. Require 40 hex characters before it becomes a deployment ref.
- Task 6: GitHub sends up to 2048 commits and 25 MB per push. A push over the 5 MiB cap gets 413 and never deploys; log it so the owner can find out.
- Task 8: the API image runs as `nonroot`. A file-based compose secret normally keeps the host file's owner and mode, so a 0600 key owned by the host user is likely unreadable in the container. Test it in `smoke-prod.sh`.

## Verdicts
- Security: **RESULT: FINDINGS (1 medium, 2 low)**: T2-1 (shared), T2-4, T2-7. No exploitable problem in the code as committed.
- Staff: **RESULT: CHANGES REQUESTED (2 medium, 3 low)**: T2-1 (shared), T2-2, T2-3, T2-5, T2-6.

Before Task 4: T2-1 and T2-2. Before Task 5: T2-3 and T2-4. The rest fit in the same fix round.
