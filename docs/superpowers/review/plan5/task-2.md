# Plan 5 Task 2: Engineer record

Commit: `01ca0f1` `feat(go): Plan 5 Task 2, GitHub App client and webhook verification`. This record stays uncommitted (brief rule 11).

## Built
- `internal/github`: `app.go` (App JWT, installation tokens, revoke, `TokenCache`, key parsing and fingerprint), `client.go` (one request function, error mapping, repositories, branches), `oauth.go` (code exchange, user, user installations, signed state), `webhook.go` (signature, payload types, `Branch`), `skip.go`.
- `internal/config/github.go`: `Config.GitHub`, key file checks, `WarnIfGitHubKeyExposed`. Both binaries log `githubApp` with the key fingerprint.
- `*.pem` in `control-plane-go/.gitignore`; CLAUDE.md environment variables.
- Fixtures: reduced and anonymised from `octokit/webhooks` `payload-examples` (most `*_url` keys and `node_id` dropped). `push_delete.json` is GitHub's tag-delete example with a branch ref.

## Checks (from control-plane-go/)
Run on a clean export of HEAD (`b824d5a`) plus this task's files: the shared tree held another engineer's unfinished `internal/store` edits, which broke `go test -short ./...` and lint there.
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race ./internal/github ./internal/config ./cmd/...`: all ok
- `go test -short ./...`: all ok
- `golangci-lint run`: 0 issues (one staticcheck finding in a test fixed first; only lint and the github tests were rerun after it)
- `gosec -quiet -exclude=G204 ./...`: exit 0, no findings
- `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks found

## GitHub facts checked (docs.github.com, 2027-01-01)
- JWT: RS256, exp at most 10 min ahead, iat 60 s back advised, iss = client id (recommended) or app id.
- API version `2022-11-28` is supported until 2028-03-10 (then 410).
- Rate limits are 403 or 429; wait `Retry-After`, else the reset time when remaining is 0, else a minute.
- Webhook vector, key format (PKCS#1) and the DER public key fingerprint match the docs.
- Not in the docs: 422 on a token request naming a repository outside the installation (several public GitHub issues and PRs report it), and `GET /repositories/{id}` (seen only in the docs' pagination example URLs). Check both at the gate.

## Deviations and choices
1. All calls are methods on `App`; there is no separate `Client` type. Extra field `App.OAuthURL` so tests can fake the token endpoint.
2. A 403 that is a rate limit is `ErrUnavailable`, not `ErrAccessRevoked` (the plan maps every 403 to revoked).
3. A 422 on the token call is `ErrAccessRevoked` (the deselected-repository case of Review Focus 3).
4. A refused code exchange is `*OAuthError{Code}`, not `ErrAccessRevoked`. Only GitHub's documented codes are repeated.
5. `InstallationToken` refuses an empty non-nil repo list: GitHub would read it as every repository.
6. Redirects: followed for GET on the same host only, at most 3.
7. `Load` reads the key file; `RequireAPI`/`RequireWorker` report problems. `migrate encrypt-env` and `convert-services` call `RequireWorker`, so a broken `GITHUB_*` setup stops them too.
8. Config errors never repeat a `GITHUB_*` value or the key path (a PEM pasted into the wrong variable would be logged).

## Open questions
- Skip markers are the plan's list. GitHub Actions also documents `[skip actions]`, `[actions skip]` and the `skip-checks: true` trailer. Add them?
- A 401 on a JWT call (wrong key or App id, clock drift) is `ErrAccessRevoked` as planned, so a server misconfiguration would tell users to reconnect. Separate it in Task 5?
- `TokenCache` has no way to drop a token GitHub invalidated early; list calls could fail for up to 50 min. Does Task 4 need one?
- Branch names that fail `gitsrc.ValidBranch` are returned by `ListBranches`. Should the picker (Task 4) hide them?

# Fix round

Commit: `9a13082` `fix(go): Plan 5 Task 2 review round`. Ids are the review's (`task-2-review.md`); CTO ids are the plan's.

| Finding | Result |
|---|---|
| T2-1 | `TestTokenCacheKeepsInstallationsApart`: tokens named after the requested installation, 2 mints |
| T2-2 / CTO T2-3 | `InvalidateToken` (compare and drop) and `Invalidate` (unconditional), see below |
| T2-3 / CTO T2-2 | `github.ErrAppAuth` (`*AppAuthError`) for a 401 on `InstallationToken` and `Installation`. Error: `create installation token: 401 (the App's own credentials were refused)` |
| T2-4 | `Token` holds its value behind an unexported pointer |
| T2-5 | one test per guard, `TestRedirectPolicy` with the https to http case first |
| T2-6 / CTO T2-5 | `encrypt-env` and `convert-services` call `Config.RequireEncryptionKey`; `TestMigrateIgnoresGitHubSetup` |
| T2-7 | no positive `expires_in`: `github.ErrUserTokenNoExpiry`, which names the App setting; runbook updated |

## Signatures that differ from the plan
- `(*TokenCache).InvalidateToken(installationID int64, tok Token)`: new. Task 4 calls it after a 401, then `Get` again.
- `(*TokenCache).Invalidate(installationID int64)`: as ruled, for Task 6. It does not wait for a running mint; that mint serves its own caller only, and callers waiting for it mint again.
- `Token.Value` is now a method, `Value() string`, with `NewToken(value string, expiresAt time.Time) Token`. Task 5's `tok.Value` becomes `tok.Value()`.
- `Config.RequireEncryptionKey() error`: exported.

## Choices
- Malformed `GITHUB_*` values and `GITHUB_APP_PRIVATE_KEY` are refused by `RequireAPI`/`RequireWorker`, no longer by `Load`. The review would have kept them in `Load`; CTO T2-5 says a broken setup must not stop migrate.
- Refusing a user token without an expiry does not revoke it at GitHub: that one stays valid until the user revokes the App's authorization.
- No `GET /app` call was added: the startup self-check in Tasks 3 and 5 needs one. Its call must set `appJWT`.

## Mutations
20 mutants on a scratch copy, all killed: the review's surviving ones (shared entry, wrong installation, scheme, GET only, redirect limit, both id checks, 500 ids, transport URL, key file content) and ten for host check and the new code. The `==` HMAC mutant was not rerun (the review accepts it).

## Checks (shared tree, from control-plane-go/)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race ./internal/github ./internal/config ./cmd/...`: all ok
- `go test -short ./...`: all ok
- `golangci-lint run`: 0 issues
- `gosec -quiet -exclude=G204 ./...`: exit 0, no findings
- `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks found
