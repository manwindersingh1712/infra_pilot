# Infra Pilot

A minimal control plane for managing projects, services, and deployments with automated builds and container orchestration

![Canvas](public/assets/canvas.png)

## Why I Built This

Modern platforms like Railway, Render, and Heroku abstract away the complexity of infrastructure management, but building one from scratch exposes fascinating challenges around:

* **Distributed state management** - Coordinating state across API, workers, and database
* **Reliable job orchestration** - Ensuring builds and deployments complete exactly once
* **Idempotency and retries** - Handling failures without duplicate side effects
* **Observability in async systems** - Tracking progress across decoupled components
* **Service topology visualization** - Understanding relationships between services

This project explores these problems by implementing a simplified yet functional PaaS (Platform as a Service) that can build, deploy, and manage containerized applications.

## Architecture

The system follows an event-driven architecture with clear separation of concerns:

* **Control Plane API** - Go (net/http) API for user interactions (`control-plane-go/cmd/api`)
* **Worker** - Go Temporal worker that runs the deploy (build + run) and teardown workflows (`control-plane-go/cmd/worker`)
* **Workflow engine (Temporal)** - Durable deploy/teardown workflows with retries
* **Database (PostgreSQL)** - State persistence (pgx, goose migrations)
* **Container Runtime (Docker)** - Image builds (`docker buildx`) and container execution
* **Reverse Proxy (Nginx)** - Subdomain-based service routing
* **Hot logs (Redis)** - Live log streams, pub/sub and one-time stream tickets
* **Analytics (ClickHouse)** - Structured log history
* **Edge (Caddy, production)** - HTTPS for the API and the UI, plain HTTP to nginx for tenant apps

The original Node.js backend is kept, frozen, in `control-plane/` (see `control-plane/FROZEN.md`).

## Architecture diagram

![Infra Pilot diagram](public/assets/architecture.drawio.svg)

## Reverse Proxy

![Reverse Proxy diagram](public/assets/proxy.drawio.svg)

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
* Node.js 20.19+ or 22.12+ (UI only; Vite 7)
* Docker & Docker Compose
* Git

### Setup

```bash
git clone <repo>
cd infra-pilot
cd cp-ui && npm install
```

### Start infrastructure dependencies

```bash
cd control-plane-go
docker compose up -d

# Services started (every port bound to 127.0.0.1):
# - PostgreSQL on 5432
# - Docker Registry on 5001
# - Nginx on 80
# - Redis on 6380
# - ClickHouse on 8123/9009
# - Temporal on 7233 (Web UI on 8233)
```

### Environment Variables

**control-plane-go/.env** (read by the API, worker and migrate; full list in `.claude/CLAUDE.md` and `control-plane-go/internal/config/config.go`):
```
APP_ENV=development
API_PORT=8080
DATABASE_URL="postgresql://cp:cp@localhost:5432/control_plane?schema=public"
JWT_SECRET=<openssl rand -base64 32>
ENV_ENCRYPTION_KEY=<openssl rand -base64 32>
REDIS_URL=redis://localhost:6380
TEMPORAL_HOST_PORT=localhost:7233
REGISTRY_HOST=localhost:5001
BUILD_WORKDIR=/tmp/cp-builds
```

Back up `ENV_ENCRYPTION_KEY`: it decrypts stored env vars and generated managed-database passwords.

**cp-ui/.env:**
```
VITE_API_BASE=http://localhost:8080
```

### Run database migrations

```bash
cd control-plane-go
go run ./cmd/migrate up
```

### Start services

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

Terminal 3 - UI:
```bash
cd cp-ui
npm run dev
# UI available at http://localhost:5173 (open it as localhost, not 127.0.0.1)
```

### First run

1. Open http://localhost:5173 and sign up (the UI has no dev-login button; `POST /dev/login` exists only for curl when `APP_ENV=development`).
2. Create a project ("New Project") and open it.
3. Add a service: the add-service dialog opens by itself on an empty canvas (later, use the button at the top right). Give it a repo URL and branch, or pick MongoDB/Redis.
4. Click the service on the canvas and press "Deploy Latest"; the Logs tab streams the build and deploy logs.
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
* Runbook (DNS, requirements, first bring-up, upgrades): `docs/superpowers/runbook/prod-compose.md`.

## API

All routes except `/healthz`, `/readyz`, `/auth/*` and `/dev/login` need `Authorization: Bearer <access token>`. The full list is in `.claude/CLAUDE.md`.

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
{
  "projectId": "cl...",
  "name": "api",
  "serviceType": "nodejs",
  "repoUrl": "https://github.com/user/repo",
  "branch": "main"
}
```

Service types: `docker`, `nodejs`, `nextjs`, `react`, `mongodb`, `redis`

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
GET    /deployments?serviceId=    # List deployments (newest 50)
DELETE /services/:id?purgeData=true|false   # Delete a service (queues a teardown; purgeData is required for mongodb/redis)
```

### Environment Variables

```bash
GET    /services/:id/env          # List env vars (masked; ?reveal=true for plain values, &keys=A,B for only those keys)
POST   /services/:id/env          # Set env var {key, value} (stored encrypted)
DELETE /services/:id/env/:key     # Delete env var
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
