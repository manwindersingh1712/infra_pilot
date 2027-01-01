# Plan 4 Part 2: dev stack registry authentication rollout

Date: 2027-01-01. Branch `go-migration`, HEAD `59ed08d`. User-approved operator step. Followed
`docs/superpowers/runbook/prod-compose.md` "Internal registry authentication" > "Development stack rollout".
No password or secret is recorded here.

## Steps

| Step | Result |
|---|---|
| 1. Record state: `docker ps` (cp- app containers: none running; all containers recorded), open registry catalog (9 repositories), `cp_registry` mounts (`control-plane_registry_data`), htpasswd absent, disk 48 GiB free | PASS |
| Stop dev worker (pid 74087, SIGTERM, stopped in 2 s; it was idle) | PASS |
| 2. Append `REGISTRY_USER=infrapilot` and `REGISTRY_PASSWORD` (`openssl rand -hex 24`, 48 hex chars) to `control-plane-go/.env`, without reading or printing the file | PASS |
| 3. `go run ./cmd/migrate registry-htpasswd`: file written, mode 0600, bcrypt, `test -s` ok, git-ignored (`.gitignore:7 infra/registry/auth/*`) | PASS |
| 4. `docker compose up -d --no-deps registry`: only `cp_registry` recreated (3df899abba33 -> 44f26b477662), same `control-plane_registry_data` volume, htpasswd bind-mounted read-only; anonymous `GET /v2/` and `/v2/_catalog` answer 401 | PASS |
| 5. API and worker rebuilt at HEAD into `~/cp-logs/bin/{api,worker}`, restarted from `control-plane-go/` with the same command lines and logs (appended), worker with `RAILPACK_BIN=$HOME/bin/railpack`; `/readyz` `{"ok":true}`; worker logged `internal registry login ok` and `internal registry refuses anonymous requests`, no WARN/ERROR | PASS |
| 6. Anonymous `docker pull localhost:5001/<repo>:master` with a credential-less docker config: refused ("no basic auth credentials"); authenticated catalog (password via `curl -K -` on stdin) identical to the recorded one; every other container has the same ID (only `cp_registry` changed) | PASS |

Nothing was deployed (the gate walk does that).

## Runbook notes (ambiguities / fixes for the runbook)

1. Step 5's check `docker inspect -f '{{range .Mounts}}{{.Name}} {{end}}' cp_registry` fails after the rollout
   (`map has no entry for key "Name"`): the new htpasswd bind mount has no `Name`. Use
   `{{range .Mounts}}{{if .Name}}{{.Name}}{{else}}{{.Source}}{{end}} {{end}}` or `{{json .Mounts}}`.
2. The `docker ps --filter name='^cp-'` record covers only app containers (`cp-<deploymentId>`), not the
   infrastructure containers (`cp_postgres` etc., underscore). The rollout also recorded `docker ps` of all
   containers to show they were untouched.
3. `docker compose up -d registry` was run with `--no-deps` (the registry has no dependencies, so it is the same;
   it only makes "nothing else" explicit).
4. The runbook's step 1 says stop the worker; the API was restarted too, only to run the new build.

## Stack state after

- API pid 99122, worker pid 99123 (`~/cp-logs/go-api.pid`, `~/cp-logs/go-worker.pid`), both from `~/cp-logs/bin`.
- Untouched: `cp_postgres`, `cp_redis`, `cp_clickhouse`, `cp_nginx`, `cp_temporal`, `buildx_buildkit_cp-builder0`, the UI dev server.
- Seen during the rollout but not from it: a testcontainers reaper and a `Created` container `elated_goldberg`
  appeared, and `internal/runtime/oneshot_test.go` / `internal/workflows/image_test.go` became modified: another
  session was editing and testing at the same time. The binaries were built before those edits (clean tree at build time).

## Rollback (not needed)

Stop the worker, `docker compose -f <copy of docker-compose.yml without REGISTRY_AUTH* and the bind> up -d registry`,
move `infra/registry/auth/htpasswd` away, start the worker.
