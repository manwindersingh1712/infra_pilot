#!/usr/bin/env bash
# smoke-prod.sh - smoke test of docker-compose.prod.yml (Plan 3 Task 3) in an
# ISOLATED compose project. It never touches the dev stack (project
# control-plane, cp_* containers, 127.0.0.1:8080 API).
#
# Usage: control-plane-go/scripts/smoke-prod.sh
#
# How it stays isolated:
# - its own project name (-p, default cp-prodsmoke), so containers, volumes
#   and the default network carry that prefix;
# - a generated override file (in a mktemp dir) that renames every fixed
#   container_name, renames the cp_net network, and moves every published port
#   to a free loopback port; `docker compose config` is checked for cp_*
#   names, the cp_net network and dev host ports before anything starts;
# - a throwaway env file with freshly generated secrets (nothing is read from
#   control-plane*/.env*);
# - its own buildx builder name and registry port.
# Then: up --build (migrate runs as a one-shot service), /readyz, "worker up",
# Temporal namespace `default`, hardening flags, and a real nodejs deploy
# through the smoke API and the smoke nginx. On exit (trap) the deployed
# service is deleted with purgeData=true, the smoke buildx builder removed, and
# the project taken down with ITS OWN volumes after checking every volume name
# carries the project prefix.
#
# Environment (all optional):
#   SMOKE_PROJECT    compose project (default cp-prodsmoke; never control-plane)
#   SMOKE_API_PORT 18080  SMOKE_NGINX_PORT 18081  SMOKE_REGISTRY_PORT 15001  SMOKE_UI_PORT 18233
#   SMOKE_REPO       repo to deploy (default https://github.com/fishcharlie/HelloWorldExpressServer)
#   SMOKE_BRANCH     branch (default master)
#   SMOKE_DEADLINE_SECONDS 600   how long to wait for `deployed`
#   SMOKE_KEEP=1     keep the stack and temp dir on exit (debugging)
#   SMOKE_CONFIG_ONLY=1  stop after the isolation check (starts nothing)
set -euo pipefail

P="${SMOKE_PROJECT:-cp-prodsmoke}"
API_PORT="${SMOKE_API_PORT:-18080}"
NGINX_PORT="${SMOKE_NGINX_PORT:-18081}"
REG_PORT="${SMOKE_REGISTRY_PORT:-15001}"
UI_PORT="${SMOKE_UI_PORT:-18233}"
REPO="${SMOKE_REPO:-https://github.com/fishcharlie/HelloWorldExpressServer}"
BRANCH="${SMOKE_BRANCH:-master}"
DEADLINE="${SMOKE_DEADLINE_SECONDS:-600}"
DEV_PORTS=(80 5001 5432 6380 7233 8080 8123 8233 9009 9090 9091)

die() { echo "smoke: FAIL: $*" >&2; exit 1; }
step() { echo "smoke: $*"; }

# --- guards -------------------------------------------------------------
[[ "$P" =~ ^[a-z][a-z0-9-]{2,30}$ ]] || die "SMOKE_PROJECT must match ^[a-z][a-z0-9-]{2,30}\$ (got '$P')"
case "$P" in control-plane|controlplane|cp) die "refusing to use the dev project name '$P'";; esac
for port in "$API_PORT" "$NGINX_PORT" "$REG_PORT" "$UI_PORT"; do
  [[ "$port" =~ ^[0-9]+$ ]] || die "port '$port' is not a number"
  for d in "${DEV_PORTS[@]}"; do [[ "$port" != "$d" ]] || die "refusing dev port $port"; done
  if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then die "port $port is already in use"; fi
done
for c in docker curl jq openssl; do command -v "$c" >/dev/null || die "$c is required"; done
if [[ -n "$(docker ps -aq --filter "label=com.docker.compose.project=$P")" ]]; then
  die "compose project '$P' already has containers; pick another SMOKE_PROJECT or remove it"
fi

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GO_DIR="$(cd "$HERE/.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/${P}.XXXXXX")"
ENVF="$TMP/env"
OVR="$TMP/smoke.override.yml"
BUILDER="${P}-builder"
NGINX="${P}-nginx"

# --- throwaway env (fresh secrets) and isolating override -----------------
umask 077
cat >"$ENVF" <<ENV
POSTGRES_USER=cp
POSTGRES_PASSWORD=$(openssl rand -hex 24)
CLICKHOUSE_PASSWORD=$(openssl rand -hex 24)
JWT_SECRET=$(openssl rand -base64 32)
ENV_ENCRYPTION_KEY=$(openssl rand -base64 32)
CORS_ORIGINS=http://localhost:5173
SERVICE_BASE_DOMAIN=localhost
REGISTRY_HOST=localhost:$REG_PORT
BUILDER_NAME=$BUILDER
TRUSTED_PROXIES=
ENV
umask 022
cat >"$OVR" <<YML
services:
  postgres:   { container_name: ${P}-postgres }
  redis:      { container_name: ${P}-redis }
  clickhouse: { container_name: ${P}-clickhouse }
  temporal:   { container_name: ${P}-temporal }
  registry:
    container_name: ${P}-registry
    ports: !override ["127.0.0.1:$REG_PORT:5000"]
  nginx:
    container_name: $NGINX
    ports: !override ["127.0.0.1:$NGINX_PORT:80"]
  temporal-ui:
    ports: !override ["127.0.0.1:$UI_PORT:8080"]
  api:
    env_file: !override [$ENVF]
    ports: !override ["127.0.0.1:$API_PORT:8080"]
  worker:
    env_file: !override [$ENVF]
    environment:
      NGINX_CONTAINER: $NGINX
networks:
  cp_net:
    name: ${P}_net
YML

DC=(docker compose -p "$P" --project-directory "$GO_DIR" -f "$GO_DIR/docker-compose.yml" -f "$GO_DIR/docker-compose.prod.yml" -f "$OVR" --env-file "$ENVF")

SERVICE_ID=""; TOKEN=""; DEP_ID=""; PROJECT_ID=""
api() { curl -sS --max-time 20 -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; }

cleanup() {
  local rc=$?
  set +e
  if [[ "${SMOKE_KEEP:-}" == "1" ]]; then echo "smoke: SMOKE_KEEP=1, leaving $TMP and project $P"; exit "$rc"; fi
  step "tearing down"
  if [[ -n "$SERVICE_ID" && -n "$TOKEN" ]]; then
    api -X DELETE "http://127.0.0.1:$API_PORT/services/$SERVICE_ID?purgeData=true" -o /dev/null -w "smoke: DELETE service -> %{http_code}\n"
    for _ in $(seq 1 60); do
      docker ps -a --format '{{.Names}}' | grep -qx "cp-${DEP_ID:-none}" || break
      sleep 2
    done
    docker ps -a --format '{{.Names}}' | grep -qx "cp-${DEP_ID:-none}" && echo "smoke: WARN app container cp-$DEP_ID still present" >&2

  fi
  "${DC[@]}" exec -T worker docker buildx rm -f "$BUILDER" >/dev/null 2>&1
  docker rm -f "buildx_buildkit_${BUILDER}0" >/dev/null 2>&1
  docker volume rm "buildx_buildkit_${BUILDER}0_state" >/dev/null 2>&1
  # down -v only after proving every volume it would remove is the project's own.
  local bad=0 v
  while read -r v; do
    [[ -z "$v" ]] && continue
    [[ "$v" == "${P}_"* ]] || { echo "smoke: volume '$v' lacks the ${P}_ prefix; NOT running down -v" >&2; bad=1; }
  done < <(docker volume ls -q --filter "label=com.docker.compose.project=$P")
  if [[ "$bad" == 0 ]]; then
    "${DC[@]}" down -v --remove-orphans --rmi local >/dev/null 2>&1
  else
    "${DC[@]}" down --remove-orphans >/dev/null 2>&1
  fi
  # Deleting a service keeps its project's network (it belongs to the project);
  # this run created the project, so remove the network once the stack is gone.
  [[ -n "$PROJECT_ID" ]] && docker network rm "cp-proj-$PROJECT_ID" >/dev/null 2>&1
  [[ -n "$SERVICE_ID" ]] && docker images --format '{{.Repository}}:{{.Tag}}' | grep "^localhost:$REG_PORT/$SERVICE_ID:" | xargs -r docker rmi >/dev/null 2>&1
  rm -rf "$TMP"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# --- isolation proof ------------------------------------------------------
step "checking the merged config is isolated from the dev stack"
"${DC[@]}" config --format json >"$TMP/config.json" || die "docker compose config failed"
[[ "$(jq -r .name "$TMP/config.json")" == "$P" ]] || die "project name is not $P"
names="$(jq -r '.services[] | .container_name // empty' "$TMP/config.json")"
if grep -q '^cp_' <<<"$names"; then die "a container is still named cp_*: $(grep '^cp_' <<<"$names" | tr '\n' ' ')"; fi
nets="$(jq -r '.networks[] | .name' "$TMP/config.json")"
if grep -qx 'cp_net' <<<"$nets"; then die "the dev network cp_net is still referenced"; fi
vols="$(jq -r '.volumes // {} | .[] | .name' "$TMP/config.json")"
while read -r v; do [[ -z "$v" || "$v" == "${P}_"* ]] || die "volume $v lacks the ${P}_ prefix"; done <<<"$vols"
published="$(jq -r '.services[] | .ports // [] | .[] | "\(.host_ip // "0.0.0.0"):\(.published)"' "$TMP/config.json")"
while read -r hp; do
  [[ -z "$hp" ]] && continue
  [[ "$hp" == 127.0.0.1:* ]] || die "published port $hp is not loopback-only"
  for d in "${DEV_PORTS[@]}"; do [[ "${hp##*:}" != "$d" ]] || die "published port $hp is a dev-stack port"; done
done <<<"$published"
step "container names: $(tr '\n' ' ' <<<"$names")"
step "networks: $(tr '\n' ' ' <<<"$nets")"
step "volumes: $(tr '\n' ' ' <<<"$vols")"
step "published: $(tr '\n' ' ' <<<"$published")"
echo "CONFIG_OK"
if [[ "${SMOKE_CONFIG_ONLY:-}" == "1" ]]; then trap - EXIT; rm -rf "$TMP"; exit 0; fi

# --- bring-up -------------------------------------------------------------
step "up --build (this builds the api and worker images)"
"${DC[@]}" up -d --build --quiet-pull >"$TMP/up.log" 2>&1 || { tail -30 "$TMP/up.log"; die "compose up failed"; }

step "migrate (one-shot) output:"
"${DC[@]}" logs --no-log-prefix migrate | tail -5
[[ "$(docker inspect -f '{{.State.ExitCode}}' "$("${DC[@]}" ps -aq migrate)")" == 0 ]] || die "migrate did not exit 0"

for _ in $(seq 1 90); do
  ready="$(curl -s --max-time 3 "http://127.0.0.1:$API_PORT/readyz" || true)"
  [[ "$ready" == '{"ok":true}' ]] && break; sleep 2
done
echo "readyz: $ready"
[[ "$ready" == '{"ok":true}' ]] || { "${DC[@]}" logs --tail 30 api; die "API not ready"; }

for _ in $(seq 1 90); do "${DC[@]}" logs --no-log-prefix worker 2>/dev/null | grep -q '"msg":"worker up"' && break; sleep 2; done
up_line="$("${DC[@]}" logs --no-log-prefix worker | grep -m1 '"msg":"worker up"' || true)"
[[ -n "$up_line" ]] || { "${DC[@]}" logs --tail 30 worker; die "worker did not log worker up"; }
echo "worker: $(jq -c '{level,msg,taskQueue,temporal,routesDir}' <<<"$up_line")"

step "Temporal namespace default:"
"${DC[@]}" exec -T temporal temporal operator namespace describe -n default -o json | jq -c '{name: .namespaceInfo.name, state: .namespaceInfo.state}' \
  || die "namespace default not found"

step "hardening flags:"
for s in api worker migrate; do
  id="$("${DC[@]}" ps -aq "$s")"
  docker inspect -f "$s readonly={{.HostConfig.ReadonlyRootfs}} capdrop={{.HostConfig.CapDrop}} secopt={{.HostConfig.SecurityOpt}} user={{.Config.User}}" "$id"
done
if "${DC[@]}" exec -T worker touch /usr/local/bin/x 2>/dev/null; then die "worker root filesystem is writable"; fi
echo "worker rootfs write refused: ok"

# --- a real deploy through the smoke API ----------------------------------
step "register, project, nodejs service, deploy"
email="smoke-$(openssl rand -hex 4)@smoke.invalid"; pass="$(openssl rand -hex 16)"
TOKEN="$(curl -sS --max-time 20 -H 'Content-Type: application/json' -d "{\"email\":\"$email\",\"password\":\"$pass\"}" \
  "http://127.0.0.1:$API_PORT/auth/register" | jq -r .token)"
[[ -n "$TOKEN" && "$TOKEN" != null ]] || die "register failed"
PROJECT_ID="$(api -d '{"name":"prodsmoke"}' "http://127.0.0.1:$API_PORT/projects" | jq -r .id)"
[[ -n "$PROJECT_ID" && "$PROJECT_ID" != null ]] || die "create project failed"
SERVICE_ID="$(api -d "{\"projectId\":\"$PROJECT_ID\",\"name\":\"hello\",\"serviceType\":\"nodejs\",\"repoUrl\":\"$REPO\",\"branch\":\"$BRANCH\"}" \
  "http://127.0.0.1:$API_PORT/services" | jq -r .id)"
[[ -n "$SERVICE_ID" && "$SERVICE_ID" != null ]] || die "create service failed"
DEP_ID="$(api -X POST -d '{}' "http://127.0.0.1:$API_PORT/services/$SERVICE_ID/deploy" | jq -r .deploymentId)"
step "project=$PROJECT_ID service=$SERVICE_ID deployment=$DEP_ID"

status=""; start=$SECONDS
while (( SECONDS - start < DEADLINE )); do
  status="$(api "http://127.0.0.1:$API_PORT/deployments?serviceId=$SERVICE_ID" | jq -r '.[0].status')"
  [[ "$status" == deployed || "$status" == failed ]] && break
  sleep 5
done
echo "deployment status: $status after $((SECONDS - start))s"
[[ "$status" == deployed ]] || { "${DC[@]}" logs --tail 40 worker; die "deployment did not reach deployed"; }

body=""
for _ in $(seq 1 20); do
  body="$(curl -s --max-time 5 -H "Host: $SERVICE_ID.localhost" "http://127.0.0.1:$NGINX_PORT/" || true)"
  [[ -n "$body" && "$body" != *not_found* && "$body" != *"Bad Gateway"* ]] && break; sleep 2
done
echo "app via smoke nginx: $(head -c 200 <<<"$body")"
[[ -n "$body" && "$body" != *not_found* && "$body" != *"Bad Gateway"* ]] || die "app did not answer through nginx"
echo "SMOKE_OK"
