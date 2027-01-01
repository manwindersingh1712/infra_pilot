# Plan 4 Part 2 gate: Security review

Scope: the whole Part 2 diff `git diff aaebbf8..59ed08d` (8 commits after the Part 1 gate: `d4d6a8a` CI-only, then P2-1 slugs and shared variables with migration 00006, P2-2 system variables, P2-3 private networking, the UI polish commit, P2-4 managed Postgres/MySQL, P2-5 Connect and published variables, P2-6 references and shared variables, P2-7 image and empty services with internal registry auth). Brief: `docs/superpowers/agents/security.md`. The per-task reviews (`p2-task-*-security.md`, `*-rereview.md`) were not redone. This review looks for problems that only show when the tasks are put together.

Read-only. No edits, commits or pushes. `cp_registry`, the dev stack, the dev DB and the `.env` files were not touched. The only containers started were testcontainers Postgres for the tests listed below, and Ryuk removed them.

## Tools

Run from `control-plane-go/`:

- `govulncheck ./...` (perl alarm, full path): `No vulnerabilities found.` exit 0.
- `gosec -quiet ./...`: `Files: 100, Lines: 22945, Nosec: 12, Issues: 4`. **G204 count: 4.** All four are the known runner sites (`internal/runtime/exec.go:95,123,166`, `internal/runtime/logstream.go:65`): argv lists passed to `exec.CommandContext`, never a shell.
  - The local gosec binary is built with go1.27.0 and cannot read go1.27.5 export data. 85 files report "export data version 5 is greater than maximum supported version 4", so gosec's type-aware rules ran degraded (Part 1 SEC-G7, still open; see GATE-SEC-3).
- To make up for that, I ran `golangci-lint run --enable-only gosec ./...` (golangci-lint 2.14.0, go1.27.1, full type information). It found 214 issues, most of them in `_test.go` files. The non-test issues:
  - the same 4 × G204;
  - G104 (an unchecked error from cleanup `os.Remove`/`Close`) at `cmd/migrate/registry.go:51,55` and `internal/runtime/docker.go:438,442`;
  - G115 at `internal/store/services.go:93`: `Slugify` only converts ASCII `A`-`Z`, so this is a false positive;
  - G115 at `internal/runtime/netstat.go:53` (pre-existing): the port comes from a 16-bit hex field, so this is a false positive;
  - G118 at `internal/metrics/metrics.go:164` (pre-existing).

  None of these is a vulnerability. Every new `#nosec` in the range has a written reason: G101 for env-var names, and G204/G306/G107/G304 in tests on fixed argv and temp files.
- `gitleaks detect --no-banner --log-opts="d4d6a8a..HEAD"`: 8 commits scanned, `no leaks found`. The `.gitleaksignore` additions in the range are the 5 triaged test vectors (HKDF known answers, a CacheKey HMAC, the fake scrub URL and the review that quotes it). None is a real key.
- `cp-ui/package.json` and `package-lock.json` did not change in the range, so `npm audit` was not needed.
- Targeted tests, all ok:
  - `go test -short -count=1 -p 2 ./internal/refs/ ./internal/published/ ./internal/imageref/ ./internal/workflows/ ./internal/runtime/ ./internal/config/ ./cmd/migrate/ ./cmd/worker/`.
  - `go test ./internal/db/ -run '00006|Slug|Railway' -v`: `TestMigration00005Railway` and `TestMigration00006RailwayData` PASS.
  - `go test ./internal/api/ -run 'ProjectVar|Reference|Connect|Rename|GetService|Shared|Suggest|Image'`: ok. These include the foreign-owner 404 tests for the variables, references, connect, rename and `GET /services/{id}` routes.

## Cross-task paths checked (they hold)

**Tenant isolation, end to end.**
- **References.** `Activities.refScope` loads target services with `Store.ListServices(job.ProjectID)`, where `ProjectID` comes from the store's `GetJob`, not from any tenant input. It also refuses an empty project id (no `ListServices("")`). So another project's slug, a deleted service and `shared` are never a service namespace. Shared variables come from `ProjectVarMap(job.ProjectID)`. A cross-project or cross-owner reference resolves to `unknown_reference`, and nothing is read.
- **Connections and suggestions.**
  - `CreateConnectionForOwner` joins both services on the same `projectId` and on the owner.
  - The P2-6 suggestion re-reads both ends with `GetServiceForOwner`.
  - A suggestion's value is only the expression `${{<slug>.<KEY>}}`, never a value.
- **Private DNS.**
  - `<slug>.internal` exists only as an alias on `cp-proj-<projectId>`.
  - `ReleaseAlias` lists only that network's containers. It skips the service's own containers by the worker-set `cp.serviceId` label, which overrides any image LABEL, and P2-7 SEC-6 now also overrides `cp.oneshot`/`cp.stack`.
  - It re-checks every alias before reconnecting, and `ownedDomain` stops a stale deploy from taking a domain.
  - nginx sits on every project network but holds no alias. Its routes point at worker-generated `cp-<deploymentId>`/`svc-<id>` names, and a tenant alias always ends in `.internal`, so a slug can never shadow a name nginx or a probe resolves.
  - Slugs are `[a-z0-9-]{1,40}` with no dots, so no slug can form `host.docker.internal` or any other multi-label name.
- **Registry.**
  - Image services pull, run and pre-deploy in the tenant client context: a placeholder config with no auths and no credential helper (re-review RR-8's helper test is in `registry_auth_docker_test.go`).
  - The internal registry requires htpasswd in both compose files. The worker refuses to start without credentials outside development (`RequireRegistryCredentials`, called in `cmd/worker/main.go`).
  - The open-registry check runs before every tenant pull, with a 30 s cap (RR-7 done), and fails closed. On the dev stack, until the registry rollout, image services are refused. They are not silently allowed.
  - `imageref.Check` refuses `REGISTRY_HOST` on any port, IP literals and single-label hosts. `Resolve` refuses non-public addresses.
- **Shared variables.**
  - Every route (`GET/POST/DELETE /projects/{id}/variables`, `GET /projects/{id}/references`) starts with `ownedProjectID`, which gives 404 for a foreign or malformed id.
  - `ListProjectVarsForOwner` also filters by owner.
  - Values are `enc:v1:` from their first write. Reveal writes an audit line without keys or values, and per-key reveal is used by Show (P2-6 SEC-2).

**Authorization on every new route.** There are 7 new routes: the four above, `GET /services/{id}`, `PATCH /services/{id}` and `GET /services/{id}/connect`. All are under `s.private` and start with `ownedService` or `ownedProjectID`, and tests cover the foreign-owner 404s.

**Secrets (logs, errors, Temporal).**
- Resolved values never leave the activity that uses them: `deployEnv` runs inside `BuildImage`, `PreDeploy` and `RunContainer`.
- The new workflow data carries only the name, the slug, the commit sha and the pinned public image ref: `BuildInput.ServiceName`/`Slug`, `BuildOutput.CommitSha` and the `PullImage` result.
- `refError.Error()`/`line()` give keys and `ns.KEY` only. Shared-variable decrypt errors give the key only.
- **Scrub sets.**
  - Build log: env values plus `refScrub`.
  - Pre-deploy: env values plus `refScrub`.
  - `refScrub` holds every secret value a reference pulled in. For any referenced managed database it also holds that database's password, raw and URL-escaped, because a URL reference carries it inside a larger value.
  - System and published non-secret values (host, port, user) are deliberately not scrubbed, and none of them is secret.
- `INFRAPILOT_*` rows are dropped by `decryptedEnv` before references see them, both on the consumer and on the target.
- Image pull errors are fixed sentences. Docker's text goes to the worker log only.
- `REGISTRY_PASSWORD` is not in `basePassEnv`. It exists only in a 0600 client config inside a 0700 directory, and never in argv, logs, errors or Temporal (P2-7 re-review).
- **CRLF and env-file injection.** A referenced value from a Node-era row could in theory hold a newline. `RunSpec.Validate` → `validateEnv` runs on the merged, resolved env before `writeEnvFile`, in both `RunContainer` and `PreDeploy`. Shared-variable writes refuse `\r\n\x00`.

**Managed databases and references.**
- The password keys, the auth-disabling keys (`AuthDisablingEnvKey`) and the setup keys are filtered by key. Reference resolution never changes keys, so a reference cannot bring them back.
- Before a database's first deploy, a reference to its URL or password is `unresolved_reference`. A user row of the same name is deleted from the target, so it never stands in for the password.

**DoS bounds.**
- References are one level deep.
- `ReplaceLimit` caps each value at 32 KiB and the whole env at 1 MiB, before the result grows (P2-6 SEC-1).
- The scrub set is deduplicated in linear time (RR-1).
- Image pulls are capped at 5 min and 3 attempts.
- The `ReleaseAlias` reconnect has 30 s and 3 tries.
- The remaining gaps are row-count quotas (GATE-SEC-1).

**Migration 00006.**
- It runs in goose's transaction.
- The backfill uses `translate`, not `lower()`, so the database locale cannot change the result. It matches `store.Slugify`, and `TestMigration00006RailwayData` passes.
- `shared` is skipped for live rows.
- The unique index is partial (`deletedAt IS NULL`).
- `ProjectVariable` cascades on project delete.
- `Down` drops every slug and shared variable and says so.
- No secret is written in plain text.

**UI.** The range adds no `dangerouslySetInnerHTML` and no `innerHTML`/`eval`, and does not change token storage. The one new external `href` is the worker-made public URL (`noopener noreferrer`).

**Per-task findings.** Everything the per-task reviews asked to fix before the gate is closed:
- P2-1 SEC-1;
- P2-3 SEC-1/2 and RR-1/2;
- P2-4 SEC-1/2;
- P2-6 SEC-1/2;
- P2-7 SEC-1/2/3/5/6 and RR-4/7/8.

What is left is in `backlog.md` with an owner.

## Findings

```
[GATE-SEC-1] severity: low
where: internal/workflows/refs.go refScope (ProjectVarMap + decrypt of every shared variable; decryptedEnv of every
  referenced service); internal/api/projectvars.go getProjectReferences (one EnvMap query per service)
problem: A deployment that holds one ${{shared.X}} decrypts all of the project's shared variables on the shared
  worker. A reference to one service decrypts all of that service's variables. The references route runs one
  query per live service. Nothing caps the number of shared variables, service variables or services (backlog
  "Plan 3 / hardening" quotas, P2-6 re-review RR-1). A tenant who first stores a very large number of rows (each
  up to 32 KiB, one POST each) can make every deploy that references them allocate and decrypt all of them:
  memory and CPU on the worker that every tenant shares. ReplaceLimit bounds the output, not this input.
evidence: refs.go refScope: `raw, err := a.Store.ProjectVarMap(ctx, projectID)`, then a Decrypt for each row.
  No key filter, although refNamespaces already knows which keys are referenced.
fix: Load only the referenced shared keys (`ProjectVarMap(ctx, projectID, keys)` with `"key" = ANY($2)`). Cap
  the row counts with the quota item before any second user. Not a gate blocker; it joins the existing quota
  backlog entry.
```

```
[GATE-SEC-2] severity: info
where: internal/workflows/activities.go BuildImage (references resolved into BuildKit secrets); backlog
  "Builder isolation (SEC-1 residual, high for multi-tenant)", FS-6, P2-7 re-review RR-1
problem: Part 2 raises the stakes of the open multi-tenant items without adding a new path. Builds now commonly
  receive other services' connection strings (${{db.DATABASE_URL}} with the database password) and shared
  variables as BuildKit secrets. A secret mount is not cached into layers, so the running build is still
  isolated. But anything a build tool writes into a Dockerfile cache mount with a common id is readable by
  another owner's build on the shared `cp-builder` until per-owner builders exist. The dockerd egress part of FS-6
  and the buildx operator-context login (RR-1) are also still open.
fix: No change for this gate (development, single user). Keep these items as hard prerequisites before a second
  user or the first VM deploy: per-owner BuildKit builders, the FS-6 firewall including dockerd's egress,
  "never `docker login` into the worker's docker config" (runbook) or buildx on an auth-free DOCKER_CONFIG, and
  write/resource quotas.
```

```
[GATE-SEC-3] severity: info (carry-forward of Part 1 SEC-G7)
where: local toolchain (/opt/homebrew/bin/gosec built with go1.27.0; module on go1.27.5)
problem: The Part 1 gate asked for the local gosec to be rebuilt before this gate. It was not. 85 files still
  fail gosec's type check, so the standalone "Issues: 4" comes from degraded rules. This review used
  golangci-lint's gosec linter with full type information instead, and it found nothing new of substance (see
  Tools).
fix: `go install github.com/securego/gosec/v2/cmd/gosec@latest` with the current toolchain, or change the
  security.md brief to `golangci-lint run --enable-only gosec ./...`.
```

```
[GATE-SEC-4] severity: info
where: docs/superpowers/runbook/encrypt-env.md, runbook/prod-compose.md (backups)
problem: `ProjectVariable` is a second table encrypted with ENV_ENCRYPTION_KEY, and `migrate encrypt-env` does
  not scan it (by design: it is never plain text). No key-rotation tool exists today. Any future rotation or
  re-encryption tool, and the backup/restore instructions ("back up ENV_ENCRYPTION_KEY: it decrypts env
  values and generated managed-DB passwords"), should name shared variables too, so a rotation does not leave
  them undecryptable.
fix: One line in both runbooks. Add a test (or a comment in encrypt.go) saying that a rotation must cover
  "EnvVar" and "ProjectVariable".
```

RESULT: FINDINGS (0 critical, 0 high, 0 medium, 1 low, 3 info)

## Verdict

**GO WITH NOTES.** I found no cross-task vulnerability:
- References, published and system variables, private aliases, image services and registry auth each stay scoped to one project and one owner.
- Secrets stay inside the activities and are scrubbed from every log that the new paths write.
- Every new route is owner-checked.
- Migration 00006 is safe.

GATE-SEC-1 joins the quota backlog. GATE-SEC-2 restates which backlog items must be closed before a second user or the first VM deploy: builder isolation, FS-6 including dockerd, the buildx operator login, and quotas. GATE-SEC-3 and GATE-SEC-4 are small tooling and docs follow-ups. The dev registry rollout (htpasswd and worker credentials) is still a separate, user-approved step. Until it happens, image services on the dev stack are refused (they fail closed).
