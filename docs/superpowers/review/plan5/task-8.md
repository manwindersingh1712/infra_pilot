# Plan 5 Task 8, Step 1: Engineer record

Commit: `docs(go): Plan 5 Task 8, GitHub App runbook and prod wiring` on branch `p5-task8`, on go-migration `716403c`. This record is uncommitted. The plan gate was not started.

## Built
- `docker-compose.prod.yml`: the key as two compose file secrets, `GITHUB_*` from the env file, the client and webhook secrets blanked for the worker. Placeholder `infra/github/no-key` while off. `TestProdWorkerGetsNoAPIGitHubSecrets`.
- `infra/caddy/Caddyfile`: a comment only. Caddy already passes the body unchanged and uncapped and sets the client address.
- `.env.production.example`, `scripts/smoke-prod.sh`, `runbook/github-app.md` (short list for the dev App, GATE-SEC-2 (5), production App, rotations, leaks), `runbook/prod-compose.md` (pointers), `release-note-plan5.md`.
- `review/plan5/claude-md-task8.md` (committed): exact replacements, each checked to match once. `.claude/CLAUDE.md` is not edited.

## The key file
The API runs as uid 65532. The worker runs as root without capabilities, so it cannot read a 0400 file of 65532, and the API cannot read root's. One file with no group or other bits therefore cannot serve both. Each gets its own host copy (`GITHUB_APP_API_KEY_FILE` 65532:65532, `GITHUB_APP_WORKER_KEY_FILE` 0:0, both 0400).

Rejected: `CAP_DAC_READ_SEARCH` on the worker (one file, but it also allows reading host files by handle); a one-shot copying into volumes (the key at rest in two more places); running the API as root; a relaxed mode check.

Checked with the smoke images on a Linux volume, with the compose flags (read-only, no capabilities, no-new-privileges): each binary reads its own copy; each refuses the other's ("cannot be read"); a 0440 copy is refused ("must not be accessible to group or others"). Docker Desktop's bind mounts let every uid read every file, so the smoke test proves ownership only on a Linux host.

## Found on the way
- Compose does not recreate a container when only a secret's path changes; `restart` does pick up a new file at the same path. Both are in the runbook.
- An App has one webhook secret, so a rotation loses the deliveries in between until they are redelivered. Only the newest push should be redelivered: an older one would deploy the older commit.
- A leaked webhook secret can deploy any commit GitHub serves for a linked repository, for a public one possibly a fork's. In the runbook.

## Deviations
1. Two host key paths instead of one.
2. The smoke test also checks: the key's fingerprint in both logs, the read-only mount, no API secret in the worker's environment or in any log, 5 MiB of signed random bytes (202) and one byte more (413), and the webhook limiter behind Caddy.
3. CLAUDE.md text follows the code where a record was older (Task 3's fix round). Two Task 6 rulings (`lastPush` for the same commit again, `installation_repositories` `added`) are not in the code yet; their text is listed apart.
4. An older check in `smoke-prod.sh` ("build logs: summary mode") piped `docker compose logs` into `grep -q` under `pipefail` and failed one run by race. It now reads the log into a variable, like its neighbours.

## Checks
- `scripts/smoke-prod.sh`: `SMOKE_OK`, exit 0, on the committed script. Two full runs before it failed: a wrong jq path in the new section, then the race above.
- `go build ./... && go vet ./...`: exit 0. `go test -short ./...`: all ok. `golangci-lint run --allow-parallel-runners`: 0 issues
- `shellcheck smoke-prod.sh` (throwaway container, image removed): no finding in the new section; about 12 older ones remain, as before
- `gitleaks git --log-opts=HEAD~1..HEAD`: no leaks found
- No container, volume, network or image of these runs is left.

GitHub answered 404, not 401, to `GET /app` for an App id that does not exist (Task 3's open question). The self-check logs it as `github app authentication failed`.
