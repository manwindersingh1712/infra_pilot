# Infra Pilot

A small deployment platform (PaaS) written in Go: give it a Git repository, a Docker image or a database choice, and it builds, deploys, routes and monitors the service.

![A project on the dashboard: services and their connections on the canvas, and the open service's deployment in progress](docs/screenshots/dashboard.png)

**Stack:** Go backend, Temporal workflows, PostgreSQL, Redis, ClickHouse, Docker BuildKit and nginx, with a React + TypeScript dashboard.

> The project started as a Node.js backend (Express, Prisma, RabbitMQ). That code has been replaced by the Go backend in `control-plane-go/` and is kept only as a frozen reference in `control-plane/` (see `control-plane/FROZEN.md`). Nothing below uses it.

## Features

* **Build from a repo:** uses the repository's Dockerfile, or [Railpack](https://github.com/railwayapp/railpack) to detect and build Node, Python, Go and other apps without one
* **Deploy a public Docker image**, pinned by digest
* **Managed databases:** PostgreSQL, MySQL, Redis and MongoDB with generated passwords and persistent volumes
* **Private networking:** services in a project reach each other at `<service>.internal`
* **Variables:** encrypted at rest, shared per project, and references such as `${{db.DATABASE_URL}}`
* **Safe releases:** health checks before traffic switches, pre-deploy commands, restart policies
* **Live build and deploy logs**, with 30 days of history
* **Canvas dashboard** showing a project's services and their connections

## Why I Built This

Modern platforms like Railway, Render, and Heroku abstract away the complexity of infrastructure management, but building one from scratch exposes fascinating challenges around:

* **Distributed state management** - Coordinating state across API, workers, and database
* **Reliable job orchestration** - Ensuring builds and deployments complete exactly once
* **Idempotency and retries** - Handling failures without duplicate side effects
* **Observability in async systems** - Tracking progress across decoupled components
* **Service topology visualization** - Understanding relationships between services

This project explores these problems by implementing a simplified yet functional PaaS (Platform as a Service) that can build, deploy, and manage containerized applications.

## Architecture

```mermaid
flowchart LR
    user([Browser]) --> ui[Dashboard<br/>React + Vite]
    ui -- REST + SSE --> api[Go API<br/>cmd/api]
    api -- state + outbox event<br/>in one transaction --> pg[(PostgreSQL)]
    worker[Go worker<br/>cmd/worker] -- claims outbox events --> pg
    worker <-- starts and runs<br/>workflows --> temporal[[Temporal]]
    worker -- build, run --> docker[[Docker + BuildKit]]
    docker <-- images --> registry[(Registry)]
    docker --> apps[Service containers]
    worker -- writes routes --> nginx[nginx]
    visitor([App visitor]) --> nginx --> apps
    worker -- live logs --> redis[(Redis)]
    worker -- log history --> ch[(ClickHouse)]
    api --> redis
    api --> ch
```

* **API** (`control-plane-go/cmd/api`) - Go `net/http` API for the dashboard
* **Worker** (`control-plane-go/cmd/worker`) - runs the deploy, teardown and detect workflows, and streams logs
* **Temporal** - durable workflows with retries and cancellation
* **PostgreSQL** - application state (pgx, goose migrations)
* **Docker** - image builds (`docker buildx`) and containers, with a local registry
* **nginx** - routes `<serviceId>.localhost` to the service's container
* **Redis** - recent logs, log pub/sub and one-time stream tickets
* **ClickHouse** - log history
* **Caddy** (production only) - HTTPS edge for the API and the dashboard, plain HTTP to nginx for apps

More diagrams (deploy sequence, states, log pipeline, networking, production): [`docs/architecture.md`](docs/architecture.md).

### Repository layout

```
control-plane-go/   Go backend: API, worker, migrations, compose files, scripts
cp-ui/              React + TypeScript dashboard
docs/               Architecture, plans and runbooks
control-plane/      Old Node.js backend (frozen, not used)
```

## Key Design Decisions

### Event-driven vs synchronous

* **Decouples API from execution** - API responds immediately, work happens async
* **Prevents timeouts** - Builds can take minutes without blocking requests
* **Enables retries and scaling** - Failed jobs can be retried; workers can scale independently

### Outbox Pattern

* Ensures at-least-once message delivery
* Events written to DB in same transaction as state changes
* The worker's outbox starter polls the table and starts a Temporal workflow per event, then marks it as published
* Survives crashes between DB write and workflow start

### Idempotent workers

* Temporal workflow IDs + conditional status updates (`deploy-<deploymentId>`, `UPDATE ... WHERE status = ...`)
* Safe retries without duplicate container deployments
* Only one workflow run wins the race to claim a deployment
* Each Temporal step is an activity that is retried or cancelled on its own

### State-driven system

* Every deployment has explicit status: `queued` → `building` → `deploying` → `deployed`/`failed`
* Enables observability and debugging
* Easy to identify stuck or failed deployments

### Canvas-based Service Visualization

* Interactive React Flow canvas showing service topology
* Drag-and-drop positioning with persistent coordinates
* Visual connections between dependent services
* Auto-layout for complex service graphs

## Running Locally

After cloning, each command block below starts from the repository root.

### Prerequisites

* Go 1.27.5+ (`control-plane-go/go.mod`; an older Go 1.21+ with the default `GOTOOLCHAIN=auto` downloads 1.27.5)
* Node.js 20.19+ or 22.12+ (only to build the dashboard; Vite 7)
* Docker & Docker Compose
* Git

### 1. Clone and install

```bash
git clone https://github.com/manwindersingh1712/infra_pilot.git infra-pilot
cd infra-pilot
(cd cp-ui && npm install)
# Railpack builds repos that have no Dockerfile; the worker needs this exact version
control-plane-go/scripts/install-railpack.sh 0.46.2 "$HOME/bin"
```

Put `$HOME/bin` on your `PATH`, or set `RAILPACK_BIN=$HOME/bin/railpack` for the worker.

### 2. Configure

**control-plane-go/.env** (read by the API, worker and migrate; full list in `control-plane-go/internal/config/config.go`):
```
APP_ENV=development
API_PORT=8080
DATABASE_URL="postgresql://cp:cp@localhost:5432/control_plane?schema=public"
JWT_SECRET=<openssl rand -base64 32>
ENV_ENCRYPTION_KEY=<openssl rand -base64 32>
REDIS_URL=redis://localhost:6380
TEMPORAL_HOST_PORT=localhost:7233
REGISTRY_HOST=localhost:5001
REGISTRY_USER=infrapilot
REGISTRY_PASSWORD=<openssl rand -hex 24>
BUILD_WORKDIR=/tmp/cp-builds
```

Back up `ENV_ENCRYPTION_KEY`: it decrypts stored variables and generated database passwords.

**cp-ui/.env:**
```
VITE_API_BASE=http://localhost:8080
```

### 3. Start the infrastructure and migrate

```bash
cd control-plane-go
go run ./cmd/migrate registry-htpasswd   # writes the registry's login file; needed before the first start
docker compose up -d
go run ./cmd/migrate up

# Started (every port bound to 127.0.0.1):
# - PostgreSQL on 5432
# - Docker Registry on 5001
# - nginx on 80
# - Redis on 6380
# - ClickHouse on 8123/9009
# - Temporal on 7233 (Web UI on 8233)
```

### 4. Start the API, worker and dashboard

Terminal 1 - API Server:
```bash
cd control-plane-go
go run ./cmd/api
# API available at http://localhost:8080
```

Terminal 2 - Worker:
```bash
cd control-plane-go
go run ./cmd/worker
# Temporal UI at http://localhost:8233
```

Terminal 3 - Dashboard:
```bash
cd cp-ui
npm run dev
# Dashboard at http://localhost:5173 (open it as localhost, not 127.0.0.1)
```

### First run

1. Open http://localhost:5173 and sign up (the UI has no dev-login button; `POST /dev/login` exists only for curl when `APP_ENV=development`).
2. Create a project ("New Project") and open it.
3. Click **+ Add** and choose a GitHub repo (public), a Docker image, a database or an empty service. Databases and images deploy right away.
4. For a repo, click the service on the canvas and press "Deploy Latest"; the Logs tab streams the build and deploy logs.
5. When the deployment is `deployed`, its row in the Deployments tab links to the app at `http://<serviceId>.localhost/`. Browsers resolve `*.localhost` to 127.0.0.1 without an `/etc/hosts` entry; other clients may need one.

Tests: `cd control-plane-go && go test -short ./...` (unit) or `go test ./...` (needs Docker).

## Running in Production (single VM)

```bash
cd control-plane-go
cp .env.production.example .env.production   # fill in every value; never commit it
docker compose -f docker-compose.yml -f docker-compose.prod.yml --env-file .env.production up -d --build
```

* **Caddy** is the only public listener (80/443, Let's Encrypt): `https://API_HOST` → the API, `https://APP_HOST` → the built UI, any other host over plain HTTP → nginx (tenant apps at `http://<serviceId>.<SERVICE_BASE_DOMAIN>/`).
* Temporal runs on the shared Postgres; a one-shot `migrate` service applies migrations before the API and worker start.
* `control-plane-go/scripts/smoke-prod.sh` tests the production overlay on a dev machine in an isolated compose project.
* Every setting is explained in `control-plane-go/.env.production.example`; the topology is in `docs/architecture.md`.

## GitHub App

Optional. It adds private repositories, a repository picker, deploy on push and "Continue with GitHub". Create one under GitHub > **Settings** > **Developer settings** > **GitHub Apps**:

* Callback URL `https://APP_HOST/github/callback` (`http://localhost:5173/github/callback` in development). Keep **Expire user authorization tokens** and **Request user authorization (OAuth) during installation** on, and "Only on this account".
* Permissions: **Contents** and **Metadata** read-only; **Email addresses** read-only is optional (new users whose GitHub email is private).
* Webhook: `https://API_HOST/webhooks/github` with a secret, event **Push**. Leave it off in development.
* Set `GITHUB_APP_ID`, `GITHUB_APP_SLUG`, `GITHUB_APP_CLIENT_ID`, `GITHUB_APP_CLIENT_SECRET`, `GITHUB_WEBHOOK_SECRET` and `GITHUB_APP_PRIVATE_KEY_FILE` (the `.pem`, outside the repository, readable by you only). In production the compose file reads two copies of the key, see `control-plane-go/.env.production.example`.

## API

All routes except `/healthz`, `/readyz`, `/auth/*` and `/dev/login` need `Authorization: Bearer <access token>`. The full list is in `control-plane-go/internal/api/server.go`.

### Authentication

```bash
POST /auth/register   # {email, password, name?} -> {token, refreshToken, user}
POST /auth/login      # {email, password} -> {token, refreshToken, user}
POST /auth/refresh    # {refreshToken} -> new pair (rotating)
POST /auth/logout     # {refreshToken} -> revoke the refresh token family
POST /dev/login       # development only (APP_ENV=development)
```

Access tokens last 15 minutes; refresh tokens 30 days. Auth, refresh/logout and log-stream routes are rate limited per client IP (429 with `Retry-After`).

### Create Project

```bash
POST /projects
{
  "name": "my-app"
}
```

### Create Service

```bash
POST /services
{"projectId": "cl...", "repoUrl": "https://github.com/user/repo", "branch": "main", "name": "api"}  # build from a repo
{"projectId": "cl...", "image": "nginx:alpine"}                                                    # run a public image
{"projectId": "cl...", "database": "postgres"}                                                     # postgres, mysql, redis or mongodb
{"projectId": "cl...", "name": "worker"}                                                           # empty; add a repo later
```

`name` is optional. The build method is detected, so there is no language type to choose; override it with `PATCH /services/:id/settings`.

### Trigger Deployment

```bash
POST /services/:id/deploy
{
  "commitSha": "abc123"
}
```

Response:
```json
{
  "deploymentId": "cl...",
  "status": "queued"
}
```

### List Resources

```bash
GET    /projects                  # List your projects
GET    /projects/:id              # Get one project
GET    /services?projectId=       # List services
GET    /services/:id              # Get one service
PATCH  /services/:id              # Rename {name}
PATCH  /services/:id/settings     # Build and deploy settings
POST   /services/:id/detect       # Preview how a repo will be built
GET    /services/:id/connect      # A managed database's connection details
GET    /deployments?serviceId=    # List deployments (newest 50)
DELETE /services/:id?purgeData=true|false   # Delete a service (queues a teardown; purgeData is required for databases)
```

### Environment Variables

```bash
GET    /services/:id/env          # List env vars (masked; ?reveal=true for plain values, &keys=A,B for only those keys)
POST   /services/:id/env          # Set env var {key, value} (stored encrypted)
DELETE /services/:id/env/:key     # Delete env var
GET    /projects/:id/variables    # Shared variables of a project (POST and DELETE as above)
```

### Canvas Operations

```bash
GET    /projects/:id/canvas              # Get services and connections
PUT    /projects/:id/canvas              # Save node positions {services: [{id, positionX, positionY}]}
POST   /projects/:id/canvas/auto-layout  # Compute and save a layout
POST   /services/:id/position            # Update position {positionX, positionY}
POST   /services/connections             # Create connection {sourceId, targetId}
DELETE /services/connections/:id         # Delete connection
```

### Logs

```bash
GET  /logs/deployments/:id                  # Logs (Redis for recent lines, ClickHouse for older)
POST /logs/deployments/:id/stream-ticket    # Single-use ticket (60 s)
GET  /logs/deployments/:id/stream?ticket=   # Server-Sent Events stream
```


## Inspiration

* **Railway** - Developer experience and deployment simplicity
* **Heroku** - Git-based deployments and buildpacks
* **Kubernetes** - Control plane patterns and reconciliation loops
* **Temporal** - Reliable workflow execution

---

## Notes

* This project is intentionally simplified for learning purposes
* Focus is on system design and reliability concepts, not production scale
* Nginx routes services via `<serviceId>.localhost` in development (browsers resolve `*.localhost`; other clients may need an `/etc/hosts` entry) and `<serviceId>.<SERVICE_BASE_DOMAIN>` behind Caddy in production
* Builds run in a resource-limited BuildKit builder on the host's Docker daemon (production at scale would use separate build nodes)
