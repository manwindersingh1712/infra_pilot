# Plan 5 Task 3: Engineer record

Commit: `97b8779` `feat(go): Plan 5 Task 3, connect GitHub`. This record stays uncommitted (brief rule 11).

## Built
- `internal/api/github.go`: `GET /github/status`, `POST /github/installations`, `DELETE /github/installations/{installationId}`; `Deps.GitHub *GitHub` (nil = off, 404 `github_not_configured`). `githubError` maps GitHub errors; Task 4 can reuse it.
- `internal/tickets`: `NewWithPrefix(url, ttl, prefix)`; `New` keeps `tickets:`.
- `internal/github/check.go`: `App.Check` (`GET /app`) and `App.LogCheck`, the startup self-check, started in the background by `cmd/api` (after the port is bound) and by `cmd/worker` (under the supervisor).
- `cmd/api`: `newGitHub` wires the App, the client secret, the state key and the `github-state:` store (10 min).
- CLAUDE.md: GitHub routes, self-check.

## Checks (from control-plane-go/)
- `go build ./... && go vet ./...`: exit 0
- `go test -count=1 -race -p 2` on api, tickets, store, github, config, cmd/...: all ok. After two lint-only edits in `github_test.go`, only api was rerun: ok 46.3s
- `go test -short ./...`: all ok
- `golangci-lint run`: 0 issues
- `gosec -quiet -exclude=G204 ./...`: exit 0, no findings
- `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks found
- 12 mutants of `github.go` on a scratch copy: all killed

## Deviations and choices
1. With `installationId` only that installation is linked. The plan's "for each returned installation id" can also be read as all of them; Q4 gives "all" to the call without it.
2. Every installation is read from GitHub before any is linked, so an outage links nothing. In link-all mode one that answers 403/404 is skipped.
3. Error codes the plan does not name: 400 `github_code_invalid` (used or expired code), 400 `github_email_unverified`, 404 `github_installation_not_found`, 409 `github_access_revoked` (Task 4's code). Task 7 needs sentences for them.
4. A wrong client secret, a user token without expiry and an unexpected answer are also 503 `github_unavailable` + ERROR, like `ErrAppAuth`. Outages log WARN.
5. A suspended installation is linked and stays marked suspended (`LinkInstallation` alone would clear it).
6. The self-check logs ERROR on any failure. A 403/404 on `GET /app` also gets `github app authentication failed`; an outage gets `github app check failed`.
7. All GitHub calls of one connect share 20 s, below the server's 30 s write timeout.
8. The state is spent even when the exchange then fails; the page must fetch `/github/status` again.
9. The 204 has no body, so `manageUrl` must be taken from the status read before the disconnect.
10. `TestRunLifecycle` now runs with the integration on; a transport in the test answers `api.github.com`, nothing leaves the machine. The worker's one `sup.Start` line in `main.go` has no test of its own (`githubCheckLoop` has).

## Open questions
- Link-all answers 409 `github_installation_linked` although the other installations were linked (as ruled). The UI must reload the status after that 409.
- GitHub may answer 404, not 401, when the App id does not exist. `GET /app` handles it; a token mint would still be `ErrAccessRevoked`. Check at the gate.
- The POST spends the login routes' per-IP bucket (burst 5), so repeated connect attempts can briefly block login from that address. As planned.
