# Infra Pilot architecture (Go + Temporal)

This document shows how data moves through the system. It covers the Go backend in `control-plane-go/` on the `go-migration` branch; `control-plane/` holds the old Node backend, kept frozen for reference.

The diagrams are Mermaid, so GitHub and most Markdown viewers render them.

Contents:
1. [System overview](#1-system-overview)
2. [Deploy flow](#2-deploy-flow-sequence)
3. [Deployment states](#3-deployment-states)
4. [Delete (teardown) flow](#4-delete-teardown-flow)
5. [Log pipeline](#5-log-pipeline)
6. [Auth and live log stream](#6-auth-and-live-log-stream)
7. [Networking and isolation](#7-networking-and-isolation)
8. [Production topology](#8-production-topology-one-vm)
9. [What each component is used for](#9-what-each-component-is-used-for)

---

## 1. System overview

```mermaid
flowchart LR
    user([User's browser])

    subgraph ui[cp-ui: React 19 + Vite]
        spa[Dashboard SPA<br/>canvas, panels, live logs]
    end

    subgraph api[Go API: cmd/api]
        http[HTTP handlers<br/>auth, projects, services,<br/>env vars, canvas, logs]
        sse[SSE log stream]
    end

    subgraph worker[Go worker: cmd/worker]
        outbox[Outbox starter]
        tw[Temporal worker<br/>DeployWorkflow / TeardownWorkflow]
        streamer[Log streamer<br/>docker logs -f]
        flush[Flush loop<br/>every 5 min]
        reconcile[Startup reconcile<br/>nginx networks, log streams]
    end

    pg[(Postgres<br/>state + OutboxEvent)]
    redis[(Redis<br/>hot logs, pub/sub,<br/>stream tickets)]
    ch[(ClickHouse<br/>log history, 30 days)]
    temporal[[Temporal server]]
    git[(Public git repos<br/>GitHub etc.)]
    reg[(Local registry<br/>:5001)]
    docker[[Docker engine<br/>+ buildx cp-builder]]
    nginx[nginx<br/>subdomain routing]
    apps[Tenant containers<br/>apps + managed DBs]

    user --> spa
    spa -- REST + JWT --> http
    spa -- SSE + ticket --> sse
    http -- one transaction:<br/>row + outbox event --> pg
    http -- tickets, recent logs --> redis
    http -- older logs --> ch
    sse -- subscribe --> redis

    outbox -- claim pending events --> pg
    outbox -- ExecuteWorkflow --> temporal
    temporal -- tasks --> tw
    tw -- state updates --> pg
    tw -- clone --> git
    tw -- build, run, inspect --> docker
    docker -- push / pull --> reg
    tw -- write route + reload --> nginx
    docker --> apps
    streamer -- container output --> redis
    flush -- copy old lines --> ch
    reconcile --> nginx

    user -- "http://serviceId.localhost" --> nginx
    nginx --> apps
```

**In one sentence:** the API records what the user wants (in Postgres, with an outbox event in the same transaction); the worker turns that event into a Temporal workflow that clones, builds, runs and routes the container; logs flow from Docker to Redis to ClickHouse and back to the browser over SSE.

---

## 2. Deploy flow (sequence)

`POST /services/:id/deploy` → `DeployWorkflow` (ID `deploy-<deploymentId>`, task queue `deployments`). Managed databases (`postgres`, `mysql`, `redis`, `mongodb`) skip the build, and an `image` service pulls its image instead of building.

```mermaid
sequenceDiagram
    autonumber
    actor U as User (UI)
    participant API as Go API
    participant PG as Postgres
    participant OB as Outbox starter (worker)
    participant T as Temporal
    participant W as Workflow + activities (worker)
    participant G as git
    participant D as Docker / buildx
    participant R as Registry
    participant N as nginx
    participant RD as Redis

    U->>API: POST /services/:id/deploy (JWT)
    API->>PG: BEGIN: insert Deployment(queued) + OutboxEvent(build.requested or deploy.requested), COMMIT
    API-->>U: 200 {deployment: queued}

    loop every second
        OB->>PG: claim pending events (FOR UPDATE SKIP LOCKED)
    end
    OB->>T: ExecuteWorkflow deploy-{deploymentId} (reject duplicates)
    OB->>PG: mark event published

    T->>W: run DeployWorkflow
    W->>PG: LoadJob, Claim (queued → building)

    alt app service (docker / nodejs / nextjs / react)
        W->>G: clone --depth 1 (hardened git env, size cap MAX_REPO_BYTES)
        W->>W: use the repo Dockerfile or generate one
        W->>D: buildx build --load (BUILD_TIMEOUT 20 min)
        W->>R: docker push image
        W->>PG: MarkBuilt
    end

    W->>PG: ClaimDeploy (building → deploying)
    W->>D: EnsureNetwork cp-proj-{projectId}
    opt managed database
        W->>PG: EnsureCredentials (generated password, stored encrypted)
        W->>D: EnsureVolume cp-vol-{serviceId}
        W->>D: RetirePrevious (only one DB process per volume)
    end
    W->>D: RunContainer cp-{deploymentId} (limits, cap-drop ALL, no-new-privileges, decrypted env)
    W->>D: WaitHealthy (probe the container port)
    opt app service
        W->>N: SwitchRoute: write svc-{serviceId}.conf, reload nginx
    end
    W->>PG: MarkDeployed (deploying → deployed, runtimeUrl)
    W->>D: RetirePrevious (old containers removed)
    W->>RD: StartLogStream (docker logs -f → Redis)
    U->>API: GET /deployments?serviceId=… (polling) → deployed
```

**On failure** the workflow marks the deployment `failed`. Before the route switch it removes the new container. If the route switch outcome is unknown, it reverts the route and removes the container only if the revert succeeds. After the route switched, the new container is kept and stays live.

---

## 3. Deployment states

```mermaid
stateDiagram-v2
    [*] --> queued: API inserts Deployment + OutboxEvent
    queued --> building: Claim (app services)
    queued --> deploying: ClaimDeploy (managed DBs skip the build)
    building --> deploying: MarkBuilt, then ClaimDeploy
    building --> failed: clone/build/push error, BUILD_TIMEOUT, repo too large
    deploying --> deployed: healthy, route switched, MarkDeployed
    deploying --> failed: run or health check failed
    deployed --> deployed: a newer deploy retires this one (stoppedAt set)
    failed --> [*]
    deployed --> [*]: service deleted (teardown)
```

---

## 4. Delete (teardown) flow

`DELETE /services/:id?purgeData=true|false` → `TeardownWorkflow` (ID `teardown-<serviceId>`). Managed databases must choose `purgeData`.

```mermaid
sequenceDiagram
    autonumber
    actor U as User (UI)
    participant API as Go API
    participant PG as Postgres
    participant OB as Outbox starter
    participant T as Temporal
    participant W as TeardownWorkflow
    participant D as Docker
    participant N as nginx

    U->>API: DELETE /services/:id?purgeData=…
    API->>PG: soft-delete Service, delete EnvVar rows, scrub repoUrl, remove connections, insert OutboxEvent(teardown.requested)
    API-->>U: 202 {deleted: true}
    OB->>T: ExecuteWorkflow teardown-{serviceId}
    T->>W: run
    W->>T: CancelServiceDeploys (cancel in-flight deploy-{id} workflows, wait until closed)
    W->>D: remove the service's containers
    W->>N: remove svc-{serviceId}.conf, reload
    opt purgeData=true
        W->>D: remove volume cp-vol-{serviceId}
    end
    W->>PG: mark deployments stopped
```

---

## 5. Log pipeline

Three places hold logs: Redis (hot, about 10 minutes), ClickHouse (warm, 30 days) and the browser.

```mermaid
flowchart LR
    c[Tenant container stdout/stderr] -- docker logs -f --> s[Worker log streamer]
    s -- XADD --> rs[(Redis Stream<br/>logs:deploymentId<br/>~10 min TTL)]
    s -- PUBLISH --> ps((Redis pub/sub))
    f[Worker flush loop<br/>every 5 min,<br/>cursor per deployment] -- read new entries --> rs
    f -- batch insert --> ch[(ClickHouse<br/>30-day TTL)]

    ps -- live lines --> sse[API SSE handler]
    rs -- history, last 100 lines --> sse
    sse -- events: history, log, end --> b[Browser Logs tab]

    q[API GET /logs/deployments/:id] -- recent --> rs
    q -- older --> ch
    q --> b
```

The log streams reattach when the worker restarts. Build output is not in this pipeline yet: Plan 4 Task 7 adds live build logs.

---

## 6. Auth and live log stream

```mermaid
sequenceDiagram
    autonumber
    actor B as Browser
    participant API as Go API
    participant PG as Postgres
    participant RD as Redis

    B->>API: POST /auth/login {email, password}
    API->>PG: check bcrypt hash, create refresh-token family
    API-->>B: {token (JWT, 15 min), refreshToken (30 days)}
    Note over B: stored in localStorage: cp_token, cp_refresh

    B->>API: any request with Authorization: Bearer {JWT}
    API-->>B: 401 when the JWT has expired
    B->>API: POST /auth/refresh {refreshToken} (Web Lock cp-refresh: one tab refreshes)
    API->>PG: rotate (old token used → new pair, reuse outside the grace window revokes the family)
    API-->>B: new {token, refreshToken}

    Note over B,RD: Live logs: EventSource can't send headers, so a one-time ticket is used
    B->>API: POST /logs/deployments/:id/stream-ticket (JWT)
    API->>RD: store ticket (single use, 60 s)
    API-->>B: {ticket}
    B->>API: GET /logs/deployments/:id/stream?ticket=…
    API->>RD: consume ticket (GETDEL), recheck ownership
    API-->>B: SSE: history, then log, log, …, end
```

Rate limits: login and register share a strict per-IP bucket; refresh and the stream routes each have their own. Behind a proxy, `TRUSTED_PROXIES` decides which `X-Forwarded-For` hop is the client.

---

## 7. Networking and isolation

```mermaid
flowchart TB
    browser([Browser]) -- "http://serviceId.localhost" --> nginx

    subgraph host[Docker host]
        nginx[cp_nginx<br/>route files svc-*.conf]

        subgraph pa[network cp-proj-A]
            a1[cp-deploymentId<br/>alias svc-serviceId<br/>app]
            a2[cp-deploymentId<br/>alias svc-serviceId<br/>redis + volume cp-vol-…]
        end
        subgraph pb[network cp-proj-B]
            b1[app of another project]
        end
    end

    nginx --- pa
    nginx --- pb
    a1 -- svc-redisServiceId:6379 --> a2
    a1 -. no route .-x b1
```

- **One network per project.** Containers reach each other by `svc-<serviceId>`, and never reach another project's network.
- **nginx joins every project network** to route traffic. The worker reattaches it at startup.
- **Every container gets limits:** memory, CPU and pids, plus `--cap-drop ALL` with a short allow-list and `no-new-privileges`.
- **No published ports** for apps. Managed DB ports are published on 127.0.0.1 in development only.

---

## 8. Production topology (one VM)

From `docker-compose.yml` + `docker-compose.prod.yml`; runbook `docs/superpowers/runbook/prod-compose.md`.

```mermaid
flowchart TB
    internet([Internet])

    subgraph vm[VM: Docker Engine 28+]
        caddy[Caddy :80 / :443<br/>Let's Encrypt]

        subgraph edge[edge network]
            api[api :8080<br/>read-only, cap_drop ALL]
        end

        uiStatic[UI static files<br/>baked into the Caddy image]
        nginx[nginx :80<br/>tenant routing]
        worker[worker<br/>Docker socket, read-only rootfs]
        migrate[migrate<br/>one-shot: migrate up]

        pg[(Postgres<br/>control_plane, temporal,<br/>temporal_visibility)]
        redis[(Redis)]
        ch[(ClickHouse)]
        temporal[[Temporal auto-setup]]
        tui[Temporal UI<br/>127.0.0.1:8233]
        reg[(Registry<br/>127.0.0.1:5001)]
        tenants[Tenant containers]
    end

    internet -- "https://API_HOST" --> caddy
    internet -- "https://APP_HOST" --> caddy
    internet -- "http://id.SERVICE_BASE_DOMAIN" --> caddy
    caddy --> api
    caddy --> uiStatic
    caddy --> nginx
    nginx --> tenants
    migrate --> pg
    api --> pg & redis & ch
    worker --> pg & redis & ch & temporal & reg
    worker -- docker.sock --> tenants
    temporal --> pg
    tui --> temporal
```

- **Public ports:** only Caddy's 80 and 443.
- **Loopback only:** the registry and the Temporal UI. Reach the Temporal UI through an SSH tunnel.
- **No published port:** the API, nginx, Postgres, Redis, ClickHouse and Temporal.

---

## 9. What each component is used for

| Component | Used for | Where |
|---|---|---|
| **Go API** (`cmd/api`) | REST API, auth (JWT + rotating refresh tokens), ownership checks, writing state + outbox events, the SSE log stream | `internal/api`, `internal/auth`, `internal/store` |
| **Go worker** (`cmd/worker`) | Outbox starter, Temporal worker (deploy/teardown), log streamer, Redis→ClickHouse flush, startup reconciles | `internal/worker`, `internal/workflows`, `internal/runtime`, `internal/logs` |
| **migrate** (`cmd/migrate`) | goose schema migrations, `encrypt-env` | `migrations/` |
| **Postgres** | All state: users, refresh tokens, projects, services, deployments, encrypted env vars, outbox; also Temporal's databases in prod | `internal/store` (only package writing app SQL) |
| **Temporal** | Durable deploy and teardown workflows: retries, timeouts, cancellation, survives worker restarts | dev: `cp_temporal`; prod: auto-setup on Postgres |
| **Redis** | Hot logs (Streams), live log fan-out (pub/sub), single-use stream tickets, flush cursors | `internal/logs`, `internal/tickets` |
| **ClickHouse** | Log history (30 days), search | `internal/logs` |
| **Docker + buildx** (`cp-builder`) | Building images in an isolated, resource-limited builder; running containers, networks, volumes | `internal/runtime`, `internal/worker/build` |
| **Registry** (:5001) | Stores built images | local only |
| **nginx** | Routes `<serviceId>.<domain>` to the right container | `infra/nginx/`, route files written by the worker |
| **Caddy** (prod) | TLS edge: API, UI, tenant traffic to nginx | `infra/caddy/` |
| **cp-ui** | React dashboard: canvas, service panels, env vars, logs, delete flow | `cp-ui/src`, all calls via `src/lib/api.ts` |
| **AES-GCM** (`ENV_ENCRYPTION_KEY`) | Encrypts env values and generated DB passwords at rest (`enc:v1:`) | `internal/secrets` |
