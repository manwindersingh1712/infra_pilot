# Plan 3 release note: production setup and cleanup

Plan 3 of the Go + Temporal migration. Runbook: `docs/superpowers/runbook/prod-compose.md`. Earlier notes: `release-note-plan1.md`, `release-note-plan2.md`.

## RELEASE NOTE (for users)

Nothing changes in the web app with this release. The API is unchanged: no routes, request bodies or responses were added, removed or changed.

**What is better**
- A build that hangs is stopped after `BUILD_TIMEOUT` (20 minutes by default) and the deployment fails at once, instead of staying `building` for over an hour.
- A repository whose checkout is larger than `MAX_REPO_BYTES` (500 MiB by default) fails the build with "repository checkout is larger than 500 MiB", so one large repository cannot fill the build disk for everyone.
- The worker no longer picks up the server operator's git credentials (an IDE's askpass helper, `~/.netrc` or git config) when it clones a repository. Private repositories that used to build only because of those credentials now fail; use a public repository or a URL that carries its own access token.

**Known gaps**
- A failed deployment still shows only `failed`. The reason is in the Temporal UI (http://localhost:8233, workflow `deploy-<deploymentId>`) and in the worker log. Showing it in the app is planned (backlog PROD-4). A deploy of a repository that does not exist or is private keeps retrying for about 6 minutes before it shows `failed`.
- The Logs tab shows your app's output, not the build output.
- In production, deployed apps are served over plain HTTP at `http://<serviceId>.<SERVICE_BASE_DOMAIN>/`; only the dashboard and the API use HTTPS. HTTPS for apps is in the backlog.

## OPERATOR NOTE (self-hosters)

1. **Everything runs from `control-plane-go/`.** The Docker Compose file and `infra/` (nginx) moved there: `docker compose up -d`, `go run ./cmd/migrate up`, `go run ./cmd/api` and `go run ./cmd/worker` are all run from `control-plane-go/`. RabbitMQ and MinIO are gone. The Node backend in `control-plane/` is frozen as a reference and is not run.
2. **Production runs behind Caddy with HTTPS.** `docker-compose.yml` plus `docker-compose.prod.yml` with your `.env.production` runs Postgres, Redis, ClickHouse, Temporal, the API, the worker, nginx and Caddy on one VM. Caddy is the only public listener and gets Let's Encrypt certificates for `API_HOST` and `APP_HOST`. Follow `docs/superpowers/runbook/prod-compose.md` (Docker Engine 28 or newer, A records only).
3. **New worker settings:** `BUILD_TIMEOUT` (Go duration, 1m to 25m, default 20m) and `MAX_REPO_BYTES` (bytes, 1 MiB to 1 TiB, default 524288000). The worker now runs git with a clean environment (only `PATH`, `TMPDIR`, locale, proxy and CA variables pass through; `HOME` is an empty directory). If your network needs a proxy for git, set the standard `HTTPS_PROXY`/`NO_PROXY` variables for the worker.
4. **No disk quota yet.** `MAX_REPO_BYTES` bounds one checkout, not the build volume. A size-limited filesystem for the build work directory is still recommended on shared hosts.
