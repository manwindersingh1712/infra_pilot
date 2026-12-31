# Plan 4 release note, Part 1: Railway-style builds

Plan 4 Part 1 (Tasks 1 to 13). Part 2 (shared and reference variables, private networking, PostgreSQL/MySQL, image services) gets its own section when it ships. Runbook: `docs/superpowers/runbook/prod-compose.md`. Earlier notes: `release-note-plan1.md`, `release-note-plan2.md`, `release-note-plan3.md`. Product review records: `review/plan4/task-{5..13}-product.md`, `review/plan4/part1-gate-product.md`.

## RELEASE NOTE (for users)

**Deploy any repository**
- New services are created from a GitHub repository (or as a database). Infra Pilot builds the repository's `Dockerfile` when there is one, and otherwise detects the language with Railpack (Node, Python, Go, PHP, Ruby, Java, .NET, Rust, Elixir, static sites and more), as Railway does. The old Node.js / Next.js / React / Docker choices are gone for new services.
- A new **New** menu: deploy a GitHub repository or a database (Redis, MongoDB). Infra Pilot shows how it will build the repository (builder, language version, commands, warnings) before you deploy.
- Each service has a **Settings** tab: source (repository, branch, root directory), build (builder, build command, Dockerfile path), deploy (start and pre-deploy commands, health check, restart policy, target port). A value set in `railway.json` / `railway.toml` is shown locked, with the file it comes from.

**Config files in your repository**
- `infrapilot.json`, `railway.json` and `railway.toml` are read from the repository (or its root directory), and their settings win over the dashboard, as on Railway. `build.builder: "RAILPACK"` (or `"NIXPACKS"`, treated as Railpack) builds with Railpack instead of your Dockerfile; `build.dockerfilePath` picks another Dockerfile; `deploy.healthcheckPath`, `healthcheckTimeout`, `startCommand`, `preDeployCommand` and `restartPolicyType` apply to your deployments.
- A value Infra Pilot does not accept stops the build at once with a message naming the file and the setting (for example `railway.json: build.builder must be DOCKERFILE, RAILPACK or NIXPACKS`). Fix the file, or remove it, and deploy again. Unknown keys (such as `deploy.numReplicas`) are ignored and listed.

**Variables during builds**
- Your service variables are now available during builds. Auto-detected builds see them automatically (a few names that would change how the build tool itself runs, such as `PATH` or `RAILPACK_*`, are held back from Railpack's steps). Dockerfiles read them with `RUN --mount=type=secret,id=KEY,env=KEY …`. Unlike Railway, a Dockerfile `ARG KEY` stays empty.
- Variables are passed to builds as secrets: they are never written into build arguments, the image history, or logs.

**Ports**
- New services get a `PORT` variable (8080 by default), as on Railway. Listen on `0.0.0.0:$PORT`, or set a Target port in Settings.
- If your app ignores `PORT` and listens on one other port, Infra Pilot finds that port and routes traffic to it, with a warning on the deployment, and offers a one-click **Set Target port** button to make it permanent. If the app listens only on localhost, the failed deployment tells you which address to change.
- Node apps built automatically get `NODE_ENV=production`. Apps built from your own Dockerfile do not: set it in the Dockerfile or under Variables.

**Deploy settings**
- Pre-deploy command (for example migrations): runs once in the new image, with your variables and your private network, before the new version starts. Its output is in the deploy log. If it fails or runs longer than 10 minutes, the deploy stops and the running version keeps serving. It runs as `sh -c` without the image's ENTRYPOINT.
- Health check path: the deploy waits for a 2xx answer on that path (default timeout 60 s, at most 600 s) before switching traffic. A failed check says why in the deploy log.
- **Restart policy changes.** Apps now use Railway's restart policy: after a crash they are restarted up to 10 times, counted over the life of the deployment; after that the app stays stopped until the next deploy. Before, apps always restarted. Pick **Always** under Settings → Deploy → Restart policy to keep the old behaviour. Databases still always restart. The new policy applies from each service's next deploy.

**Logs and failures**
- Logs have **Build** and **Deploy** views. Deployments show live build output (clone, detect, build, push) in development. A failed deployment shows the reason, and what to do, at the top of its logs.
- A missing or private repository, or a repository URL that redirects, now fails at once with a clear message instead of retrying for about 6 minutes. A Docker service whose repository has no Dockerfile also fails at once.

**Services created before this update**
- They show a **Switch to auto-detect** banner. It previews the build, lists what changes (port, `NODE_ENV`, settings read from `railway.json`) and converts the service without redeploying; deploy when you are ready.
- **Node.js / Next.js / React services must be switched before they can deploy again.** The old Node/Next/React builder has been removed: such a service has no Deploy button until it is switched, and a deploy request is refused with "This service uses the old Node/Next/React builder, which has been removed. Click Switch to auto-detect on the service, then deploy again." The running version keeps serving until you switch and deploy.
- **Docker services** keep building your Dockerfile and keep the old port rules (`NODE_ENV=production`, no `PORT`, traffic to the lowest port the image EXPOSEs, else 3080) until you switch them. After switching, a Dockerfile service gets a `PORT` variable and port discovery; `NODE_ENV=production` is no longer set (add it under Variables if your app needs it). When the image declares one port, Target port is set to it, so traffic keeps going where it goes today; otherwise port discovery finds the port and the deployment shows a warning with a **Set Target port** button.

**Known gaps**
- Docker image, PostgreSQL, MySQL, Empty service and private domains are shown as "Coming soon" (Part 2).
- Private repositories are not supported.
- A new service deploys the `main` branch unless you enter another one; it does not pick the repository's default branch.
- Build output on production servers shows only hints and the failure reason (full output stays off until the server's egress firewall exists).
- The restart limit (10 by default) counts every crash over the life of a deployment and never resets. There is no "crashed" state yet: a deployment whose app stopped after its last restart still shows `deployed`.
- A `railway.json` value above Infra Pilot's limits (for example `healthcheckTimeout` above 600 seconds) fails the build instead of being capped.

## OPERATOR NOTE (self-hosters)

1. **Migration `00005_railway`** adds the service settings columns, `Deployment.builder`/`buildInfo`/`warnings`, the `DetectRun` table and the `app`/`image`/`postgres`/`mysql` service types. Take a `pg_dump` first; in production the one-shot `migrate` service applies it before the API and worker start (dev: `go run ./cmd/migrate up`).
2. **Stop every old worker before starting the new one.** This release adds three workflow `GetVersion` changes (`build-info`, `port-discovery`, `predeploy`); a new run whose activity lands on an old worker fails the deployment. Compose's single `worker` service handles this; stop any extra `go run ./cmd/worker` first.
3. **One worker per `BUILD_WORKDIR` and per stack.** At startup the worker removes `detect-*` preview dirs in `BUILD_WORKDIR` and the one-shot (`cp.oneshot=true`) containers carrying its `cp.stack` label (a hash of the database host, port and name). Two workers sharing either would remove each other's work.
4. **Railpack toolchain.** The worker needs the Railpack CLI at exactly `RAILPACK_VERSION` 0.46.2 (it refuses to start otherwise). The worker image bakes it in with mise (`RAILPACK_MISE_BIN`, set by the prod compose); on a dev machine run `scripts/install-railpack.sh 0.46.2 "$HOME/bin"` and set `PATH` or `RAILPACK_BIN`. The BuildKit frontend is pinned by digest. `RAILPACK_PREPARE_TIMEOUT_SECONDS` [120, max 600]; optional `RAILPACK_GITHUB_TOKEN` (a token with no scopes; avoids mise's GitHub rate limit). Bumping Railpack means changing the image pins, the config default and digest, `build.RailpackMiseVersion` and the compose `RAILPACK_MISE_BIN` together (list in the runbook, "Railpack toolchain").
5. **`BUILD_LOGS`** is on only with `APP_ENV=development`, and config refuses `BUILD_LOGS=true` with any other `APP_ENV` until the host egress firewall exists (backlog FS-6). Production runs in summary mode (`build logs: summary mode` at startup): users see `[info]`/`[hint]`/`[error]` lines only; the full output stays in the Temporal UI and the worker log. Do not set it in `.env.production`.
6. **Convert legacy services right after the upgrade.** `nodejs`/`nextjs`/`react` services cannot deploy on this release until they are converted (their running containers keep serving). `docker` services keep working unconverted. `migrate convert-services` needs `DATABASE_URL`, `ENV_ENCRYPTION_KEY` and a running worker, and never redeploys (production: `docker compose … run --rm -e ENV_ENCRYPTION_KEY migrate convert-services …`, see `.claude/CLAUDE.md` "Converting legacy services"):
   1. `pg_dump` backup.
   2. `convert-services` (dry run, the default): runs a detect per legacy service and prints the proposal table and each service's "What changes" lines. Services with problems (repository unreachable, detect failed, invalid `PORT`, invalid settings) are listed and never converted.
   3. Get the owners' approval for the list.
   4. `convert-services --apply --ids a,b,c` (exits 3 if a named service was not converted) or `--apply --all-clean`.
   5. Redeploy each converted service and compare its URL before and after (`curl -sI`: status and content type). Owners can also convert one service from the banner.
7. **The CORS fix (PATCH allowed)** needs only the new API image.
8. **Exposure check on the dev stack (2026-12-31):** 6 legacy services; 5 converted (3 `docker`, 2 `react`) and redeployed, all answering HTTP 200 (port discovery routed each to port 80, with a warning); 1 `docker` service left unconverted (its repository is gone; accepted).
