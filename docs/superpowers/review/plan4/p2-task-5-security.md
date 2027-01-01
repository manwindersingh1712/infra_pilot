# Plan 4 P2-5 (Connect tab + published variables): Security review

Reviewer: Security (brief `docs/superpowers/agents/security.md`). Commit `7310a3d` (squashed; pre-squash `57c8eca`) (also carries P2-3 RR-1/RR-2 in `internal/runtime/privnet.go` and the P2-4 re-review carry-ins). Read-only review; no edits, no dev stack.

## Tools

Run from `control-plane-go/`:

- `govulncheck ./...` (180 s alarm): `No vulnerabilities found.` exit 0.
- `gosec -quiet ./internal/api/ ./internal/published/ ./internal/runtime/ ./internal/workflows/`: 4 issues, all G204 in `internal/runtime/exec.go:95,123,166` and `internal/runtime/logstream.go:65`. Pre-existing and not touched by this commit: the runner is the one place that execs, argv-only by design (CLAUDE.md conventions). False positives for this diff.
- `gitleaks detect --no-banner --log-opts="57c8eca^!"`: `no leaks found` (the test password `p@ss:w/rd?#x` carries `gitleaks:allow`). (Pre-squash commit ids; squashed into `7310a3d`.)
- `cp-ui/package.json` unchanged: no `npm audit` needed.

Targeted tests (all `ok`):

- `go test -count=1 ./internal/published/ ./internal/runtime/ -run 'Vars|Masked|Local|ReleaseAlias|RunSpecAlias'`
- `go test -count=1 ./internal/api/ -run Connect` (testcontainers Postgres)
- `go test -count=1 -short ./internal/workflows/ -run 'PublishedVars|Managed|SystemVars'`

## What was checked

`GET /services/{id}/connect` (`internal/api/connect.go`):

- Auth and ownership: registered through `s.private`; `ownedService` → `GetServiceForOwner` (owner join, `deletedAt IS NULL`, malformed id → 404). `TestConnectOwnershipAndType` pins 404 for another user (masked and `?reveal=true`, body does not carry the password), 404 for a malformed id, 401 without a token. A non-managed service is 400 `connect_not_applicable` only after the ownership check, so it is no oracle.
- Decryption: the loop decrypts only the row `store.ManagedPasswordKey(type, key)` accepts; every other variable of the service stays ciphertext. `secrets.Box.Decrypt` errors are fixed strings (never the value), and `internalError` logs only that error.
- Masking: without `reveal=true` the URL and the password carry `store.MaskedValue`; the response never holds the plaintext (test checks both the raw and the escaped form). Without a stored password the URL and password variables are absent, so no URL that cannot authenticate.
- Audit: `?reveal=true` writes `connection revealed` with serviceId, userId, requestId only; the test asserts neither the password (raw or escaped) nor the key names reach the log. The masked read writes no reveal line.
- Caching: `withSecurityHeaders` sets `Cache-Control: no-store` on every response, so the revealed answer is not kept by the browser or an intermediary.
- Escaping: `escapeUserinfo` percent-escapes every byte outside RFC 3986 unreserved (so `@ : / ? # %`, space, `+`, non-ASCII, control bytes), uppercase hex; `TestVarsEscapePassword` covers `@:/?#`. The host is `<slug>.internal` with the slug from `store.Slugify` (`[a-z0-9-]`), so no host injection into the URL or the CLI command.
- `local` URL: built only when `s.ExposeManagedPorts` (from `cfg.ExposeManagedPorts`, refused by config with `APP_ENV=production`) and a `deployed` live deployment has a `HostPort`; host is the constant `127.0.0.1` (ports are published on loopback only). Masked unless revealed; `""` without a password.

UI (`cp-ui/src/components/ConnectTab.tsx`, `cp-ui/src/lib/serviceActions.ts`):

- Masked first: the tab fetches `connect` without reveal; the plaintext is fetched only on Reveal or on Copy of a secret row (each such fetch is a server-audited reveal).
- The revealed answer lives only in component state; the effect cleanup drops it (and `show`) on unmount, service change (`key={service.id}`) and deployment change; a reveal that finishes after the generation changed is discarded. No `console.*`, no storage, no URL carries a value (`connectPath` has only `?reveal=true`).
- CLI commands (`cliCommand`) never contain the password: `psql -h … -U …`, `mysql … -p`, `redis-cli … --user default --askpass`, `mongosh … -u … --authenticationDatabase admin`; every client prompts. Values come from the API's host/port/user/database (slug-safe), not from the password. RR-5 closed.
- The old `/env?reveal=true&keys=<passwordKey>` path and `buildConnectionUrl`/`passwordEnvKey` are gone (PROD-2).

`internal/runtime/privnet.go` (P2-3 RR-1/RR-2):

- `disconnect` now runs on `context.WithoutCancel(ctx)` with its own `reconnectTimeout`, like `reconnect`: a teardown cancel or the activity deadline can no longer kill the CLI after the daemon applied the disconnect.
- An unexpected disconnect error (killed, timed out) is followed by a reconnect with the container's other aliases; `already exists` (still connected) counts as done and the original error is returned, so the attempt fails and retries; a container that really was disconnected is restored without the released alias. `no such` / `is not connected` still skip. Args are argv (no shell), every alias passes `checkAlias`, container ids `containerIDRE`. `TestReleaseAliasDisconnectDetached` pins both contexts and both error paths.
- Worst case added latency on a cancel: up to 30 s for the disconnect plus 30 s for the reconnect; bounded, acceptable.

P2-4 carry-ins: `managedEnvFor` WARN adds serviceId and deploymentId, still the key only, never the value (RR-2). `ReadyCmd` comment now matches the argv-only, secret-free ready commands (RR-1).

## Findings

None at critical, high, medium or low. Informational notes (no action required for this task):

- INFO-1: a masked read also decrypts the password (to compute `hasPassword` and the local URL's presence). The plaintext stays inside the handler and never leaves it; deriving `hasPassword` from a non-empty ciphertext would avoid the decrypt but would change the answer for an encrypted empty value. Keep as is.
- INFO-2: "Hide values" hides but keeps the revealed answer in component state until unmount or a deployment change (so a second Reveal is not a second audited fetch). Consistent with the brief ("reveal on demand, dropped on unmount"); mention it if Product wants Hide to forget.
- INFO-3: the reveal has no per-user rate limit, the same as `GET /services/:id/env?reveal=true`; both are owner-only and audited. If a reveal limit is added later, add it to both routes.
- INFO-4: `EXPOSE_MANAGED_PORTS` is refused only for `APP_ENV=production`; a `staging` API with it on would show the 127.0.0.1 URL, which matches what the worker publishes there. No new exposure from this commit.

RESULT: CLEAN
