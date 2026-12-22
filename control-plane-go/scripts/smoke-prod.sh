#!/usr/bin/env bash
# smoke-prod.sh - smoke test of docker-compose.prod.yml (Plan 3 Task 3) in an
# ISOLATED compose project. It never touches the dev stack (project
# control-plane, cp_* containers, 127.0.0.1:8080 API).
#
# Usage: control-plane-go/scripts/smoke-prod.sh
#
# How it stays isolated:
# - its own project name (-p, default cp-prodsmoke), so containers, volumes
#   and networks carry that prefix;
# - a generated override file (in a mktemp dir) that renames every fixed
#   container_name, renames the cp_net network, moves every published port
#   (Caddy's 80/443 included) to a free loopback port and gives the edge
#   network its own subnet; `docker compose config` is checked for cp_*
#   names, the cp_net network and dev host ports before anything starts;
# - a throwaway env file with freshly generated secrets (nothing is read from
#   control-plane*/.env*);
# - its own buildx builder name and registry port.
# Then: up --build (migrate runs as a one-shot service), and everything public
# goes through Caddy with its local CA (CADDY_TLS_ISSUER=internal; curl trusts
# that CA's root only): /readyz on the API host, the built UI on the APP host,
# CORS, HTTP->HTTPS redirect, HSTS/frame-ancestors/cache headers, "worker up", Temporal namespace `default`,
# hardening flags, a real nodejs deploy, a stream ticket plus the SSE `history`
# event, the tenant app through Caddy's plain-HTTP catch-all -> nginx, and
# rate-limit keying on the client rather than on Caddy. On exit (trap) the
# deployed service is deleted with purgeData=true (leftover app objects are
# then removed by their labels/names, this run's IDs only), the smoke buildx
# builder removed, and the project taken down with ITS OWN volumes after
# checking every volume name carries the project prefix.
#
# Environment (all optional):
#   SMOKE_PROJECT    compose project (default cp-prodsmoke; never control-plane)
#   SMOKE_HTTP_PORT 18880  SMOKE_HTTPS_PORT 18443  (Caddy 80/443 on loopback)
#   SMOKE_REGISTRY_PORT 15001  SMOKE_UI_PORT 18233
#   SMOKE_API_HOST api.prodsmoke.test  SMOKE_APP_HOST app.prodsmoke.test
#   SMOKE_EDGE_NET_PREFIX 10.253.153  (edge network <prefix>.0/28, Caddy <prefix>.2)
#   SMOKE_REPO       repo to deploy (default https://github.com/fishcharlie/HelloWorldExpressServer)
#   SMOKE_BRANCH     branch (default master)
#   SMOKE_DEADLINE_SECONDS 600   how long to wait for `deployed`
#   SMOKE_KEEP=1     keep the stack and temp dir on exit (debugging)
#   SMOKE_CONFIG_ONLY=1  stop after the isolation check (starts nothing)
set -euo pipefail

P="${SMOKE_PROJECT:-cp-prodsmoke}"
HTTP_PORT="${SMOKE_HTTP_PORT:-18880}"
HTTPS_PORT="${SMOKE_HTTPS_PORT:-18443}"
REG_PORT="${SMOKE_REGISTRY_PORT:-15001}"
UI_PORT="${SMOKE_UI_PORT:-18233}"
API_HOST="${SMOKE_API_HOST:-api.prodsmoke.test}"
APP_HOST="${SMOKE_APP_HOST:-app.prodsmoke.test}"
EDGE_NET_PREFIX="${SMOKE_EDGE_NET_PREFIX:-10.253.153}"
REPO="${SMOKE_REPO:-https://github.com/fishcharlie/HelloWorldExpressServer}"
BRANCH="${SMOKE_BRANCH:-master}"
DEADLINE="${SMOKE_DEADLINE_SECONDS:-600}"
DEV_PORTS=(80 443 5001 5173 5432 6380 7233 8080 8123 8233 9009 9090 9091)
BUILDER="${P}-builder"
NGINX="${P}-nginx"

die() { echo "smoke: FAIL: $*" >&2; exit 1; }
step() { echo "smoke: $*"; }

# --- guards -------------------------------------------------------------
[[ "$P" =~ ^[a-z][a-z0-9-]{2,30}$ ]] || die "SMOKE_PROJECT must match ^[a-z][a-z0-9-]{2,30}\$ (got '$P')"
case "$P" in control-plane|controlplane|cp) die "refusing to use the dev project name '$P'";; esac
for h in "$API_HOST" "$APP_HOST"; do [[ "$h" =~ ^[a-z0-9][a-z0-9.-]{1,60}$ ]] || die "bad host name '$h'"; done
[[ "$EDGE_NET_PREFIX" =~ ^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]] || die "bad SMOKE_EDGE_NET_PREFIX '$EDGE_NET_PREFIX'"
for port in "$HTTP_PORT" "$HTTPS_PORT" "$REG_PORT" "$UI_PORT"; do
  [[ "$port" =~ ^[0-9]+$ ]] || die "port '$port' is not a number"
  for d in "${DEV_PORTS[@]}"; do [[ "$port" != "$d" ]] || die "refusing dev port $port"; done
  if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then die "port $port is already in use"; fi
done
for c in docker curl jq openssl; do command -v "$c" >/dev/null || die "$c is required"; done
# A previous run that died hard can leave containers or volumes behind; a
# reused Postgres volume keeps the OLD random password and migrate then fails
# with an unhelpful auth error. Refuse, and say exactly how to clean up.
leftover="$(docker ps -aq --filter "label=com.docker.compose.project=$P")$(docker volume ls -q --filter "label=com.docker.compose.project=$P")$(docker ps -aq --filter "name=^buildx_buildkit_${BUILDER}0\$")"
if [[ -n "$leftover" ]]; then
  echo "smoke: compose project '$P' (or its builder) has leftovers from an earlier run. Remove them with:" >&2
  echo "  docker ps -aq --filter label=com.docker.compose.project=$P | xargs docker rm -f" >&2
  echo "  docker rm -f buildx_buildkit_${BUILDER}0; docker volume rm buildx_buildkit_${BUILDER}0_state" >&2
  echo "  docker volume ls -q --filter label=com.docker.compose.project=$P | xargs docker volume rm" >&2
  echo "  docker network ls -q --filter label=com.docker.compose.project=$P | xargs docker network rm" >&2
  die "leftovers from an earlier run (or pick another SMOKE_PROJECT)"
fi

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GO_DIR="$(cd "$HERE/.." && pwd)"

TMP=""; STACK_UP=0
SERVICE_ID=""; DEP_ID=""; PROJECT_ID=""; TOKEN=""
API="https://$API_HOST:$HTTPS_PORT"
APP="https://$APP_HOST:$HTTPS_PORT"

# The trap exists before the temp dir (it holds the generated secrets).
cleanup() {
  local rc=$?
  set +e
  [[ -z "$TMP" ]] && exit "$rc"
  if [[ "${SMOKE_KEEP:-}" == "1" ]]; then echo "smoke: SMOKE_KEEP=1, leaving $TMP and project $P"; exit "$rc"; fi
  if [[ "$STACK_UP" == 1 ]]; then
    step "tearing down"
    if [[ -n "$SERVICE_ID" && -n "$TOKEN" ]]; then
      code="$(api -X DELETE "$API/services/$SERVICE_ID?purgeData=true" -o /dev/null -w '%{http_code}')"
      # Access token expired (15 min): rotate the refresh token saved at
      # register. Not /auth/login: the rate-limit check below drives this
      # client's login bucket to 429 on purpose; refresh has its own bucket.
      if [[ "$code" == 401 && -s "$TMP/refresh.json" ]]; then
        TOKEN="$(curl -sS --max-time 20 "${CURL_TLS[@]}" -H 'Content-Type: application/json' --data @"$TMP/refresh.json" "$API/auth/refresh" | jq -r .token)"
        [[ -n "$TOKEN" && "$TOKEN" != null ]] && printf 'Authorization: Bearer %s\n' "$TOKEN" >"$TMP/auth.hdr"
        code="$(api -X DELETE "$API/services/$SERVICE_ID?purgeData=true" -o /dev/null -w '%{http_code}')"
      fi
      echo "smoke: DELETE service -> $code"
      # Wait for the teardown only when the API accepted it; otherwise go
      # straight to the label fallback below.
      if [[ "$code" == 202 ]]; then
        for _ in $(seq 1 60); do
          [[ -z "$(docker ps -aq --filter "label=cp.serviceId=$SERVICE_ID")" ]] && break
          sleep 2
        done
      fi
    fi
    # Fallback when the API could not delete (dead API, expired token): the
    # host daemon created these, so `down` would not remove them. Only this
    # run's IDs (validated when they were read).
    if [[ -n "$SERVICE_ID" ]]; then
      ids="$(docker ps -aq --filter "label=cp.serviceId=$SERVICE_ID")"
      if [[ -n "$ids" ]]; then echo "smoke: removing leftover app containers by label cp.serviceId=$SERVICE_ID"; docker rm -f $ids >/dev/null; fi
      docker volume inspect "cp-vol-$SERVICE_ID" >/dev/null 2>&1 && { echo "smoke: removing leftover volume cp-vol-$SERVICE_ID"; docker volume rm "cp-vol-$SERVICE_ID" >/dev/null; }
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
  fi
  rm -rf "$TMP"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

TMP="$(mktemp -d "${TMPDIR:-/tmp}/${P}.XXXXXX")"
ENVF="$TMP/env"
OVR="$TMP/smoke.override.yml"
CURL_TLS=(--cacert "$TMP/root.crt" --resolve "$API_HOST:$HTTPS_PORT:127.0.0.1" --resolve "$APP_HOST:$HTTPS_PORT:127.0.0.1")
# Bearer token and request bodies are read from files in the 0700 temp dir,
# never passed in curl's argv (visible in ps).
api() { curl -sS --max-time 20 "${CURL_TLS[@]}" -H @"$TMP/auth.hdr" -H 'Content-Type: application/json' "$@"; }

# --- throwaway env (fresh secrets) and isolating override -----------------
umask 077
cat >"$ENVF" <<ENV
POSTGRES_USER=cp
POSTGRES_PASSWORD=$(openssl rand -hex 24)
CLICKHOUSE_PASSWORD=$(openssl rand -hex 24)
JWT_SECRET=$(openssl rand -base64 32)
ENV_ENCRYPTION_KEY=$(openssl rand -base64 32)
API_HOST=$API_HOST
APP_HOST=$APP_HOST
ACME_EMAIL=smoke@example.invalid
CADDY_TLS_ISSUER=internal
EDGE_NET_PREFIX=$EDGE_NET_PREFIX
SERVICE_BASE_DOMAIN=localhost
REGISTRY_HOST=localhost:$REG_PORT
BUILDER_NAME=$BUILDER
ENV
: >"$TMP/auth.hdr"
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
  temporal-ui:
    ports: !override ["127.0.0.1:$UI_PORT:8080"]
  caddy:
    ports: !override ["127.0.0.1:$HTTP_PORT:80", "127.0.0.1:$HTTPS_PORT:443"]
  api:
    env_file: !override [$ENVF]
  worker:
    env_file: !override [$ENVF]
    environment:
      NGINX_CONTAINER: $NGINX
networks:
  cp_net:
    name: ${P}_net
YML

DC=(docker compose -p "$P" --project-directory "$GO_DIR" -f "$GO_DIR/docker-compose.yml" -f "$GO_DIR/docker-compose.prod.yml" -f "$OVR" --env-file "$ENVF")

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
for s in api nginx; do
  [[ "$(jq -r ".services.\"$s\".ports // [] | length" "$TMP/config.json")" == 0 ]] || die "$s must publish no port (Caddy fronts it)"
done
step "container names: $(tr '\n' ' ' <<<"$names")"
step "networks: $(tr '\n' ' ' <<<"$nets")"
step "volumes: $(tr '\n' ' ' <<<"$vols")"
step "published: $(tr '\n' ' ' <<<"$published")"
echo "CONFIG_OK"
if [[ "${SMOKE_CONFIG_ONLY:-}" == "1" ]]; then exit 0; fi

# --- bring-up -------------------------------------------------------------
step "up --build (this builds the api, worker and caddy images)"
STACK_UP=1
"${DC[@]}" up -d --build --quiet-pull >"$TMP/up.log" 2>&1 || { tail -30 "$TMP/up.log"; die "compose up failed"; }

[[ "$(docker inspect -f '{{.State.ExitCode}}' "$("${DC[@]}" ps -aq migrate)")" == 0 ]] || { "${DC[@]}" logs --no-log-prefix migrate | tail -5; die "migrate did not exit 0"; }
echo "migrate (one-shot): exit 0"

# Caddy's local CA root: curl trusts only this, so a passing request proves
# the certificate chain and the host name.
for _ in $(seq 1 30); do
  "${DC[@]}" exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >"$TMP/root.crt" 2>/dev/null && [[ -s "$TMP/root.crt" ]] && break
  sleep 2
done
[[ -s "$TMP/root.crt" ]] || { "${DC[@]}" logs --tail 30 caddy; die "Caddy local CA root not found"; }

ready=""
for _ in $(seq 1 90); do
  ready="$(curl -s --max-time 3 "${CURL_TLS[@]}" "$API/readyz" || true)"
  [[ "$ready" == '{"ok":true}' ]] && break; sleep 2
done
echo "readyz via Caddy ($API): $ready"
[[ "$ready" == '{"ok":true}' ]] || { "${DC[@]}" logs --tail 30 caddy api; die "API not ready through Caddy"; }
echo "TLS issuer: $(curl -sv --max-time 5 "${CURL_TLS[@]}" "$API/healthz" -o /dev/null 2>&1 | grep -m1 'issuer:' | sed 's/^[* ]*//')"

redirect="$(curl -s --max-time 5 -o /dev/null -w '%{http_code} %{redirect_url}' -H "Host: $API_HOST" "http://127.0.0.1:$HTTP_PORT/readyz")"
echo "http://$API_HOST/readyz -> $redirect"
[[ "$redirect" == "308 https://$API_HOST/readyz" ]] || die "plain HTTP on the API host must redirect to HTTPS"

cors="$(curl -s --max-time 5 "${CURL_TLS[@]}" -X OPTIONS -H "Origin: https://$APP_HOST" -H 'Access-Control-Request-Method: POST' -D - -o /dev/null "$API/projects" | tr -d '\r' | grep -i '^access-control-allow-origin:' || true)"
echo "CORS preflight: $cors"
grep -qi "^access-control-allow-origin: https://$APP_HOST\$" <<<"$cors" || die "CORS does not allow https://$APP_HOST"

ui="$(curl -s --max-time 10 "${CURL_TLS[@]}" "$APP/")"
js="$(grep -o 'src="/assets/[^"]*\.js"' <<<"$ui" | head -1 | cut -d'"' -f2 || true)"
[[ "$ui" == *'<div id="root">'* && -n "$js" ]] || die "UI index not served on $APP_HOST: $(head -c 200 <<<"$ui")"
echo "UI index via Caddy ($APP): bundle $js"
# To a file first: `curl | grep -q` fails under pipefail when grep exits early.
curl -s --max-time 10 "${CURL_TLS[@]}" -o "$TMP/bundle.js" "$APP$js" || die "could not fetch $js"
if grep -q "https://$API_HOST" "$TMP/bundle.js"; then echo "UI bundle calls https://$API_HOST: ok"; else die "UI bundle does not contain VITE_API_BASE=https://$API_HOST"; fi
spa="$(curl -s --max-time 10 "${CURL_TLS[@]}" -w ' %{http_code}' "$APP/projects/some-id")"
[[ "$spa" == *'<div id="root">'*' 200' ]] || die "SPA fallback for /projects/some-id failed"
echo "SPA fallback /projects/some-id -> index.html 200: ok"
# Edge headers (R2-SEC-3) and UI caching (STAFF-R2-4).
hdr() { curl -s --max-time 10 "${CURL_TLS[@]}" -D - -o /dev/null "$1" | tr -d '\r'; }
grep -qix 'strict-transport-security: max-age=31536000' <<<"$(hdr "$API/healthz")" || die "no HSTS (max-age=31536000, no includeSubDomains) on $API_HOST"
idx="$(hdr "$APP/")"
grep -qix 'cache-control: no-cache' <<<"$idx" || die "index.html is not served with Cache-Control: no-cache"
grep -qix "content-security-policy: frame-ancestors 'none'" <<<"$idx" || die "UI lacks frame-ancestors 'none'"
grep -qix 'strict-transport-security: max-age=31536000' <<<"$idx" || die "no HSTS on $APP_HOST"
grep -qix 'cache-control: public, max-age=31536000, immutable' <<<"$(hdr "$APP$js")" || die "$js is not served immutable"
miss="$(curl -s --max-time 10 "${CURL_TLS[@]}" -o /dev/null -w '%{http_code}' "$APP/assets/nope.js")"
[[ "$miss" == 404 ]] || die "a missing /assets/nope.js must be 404 (no SPA fallback), got $miss"
echo "edge headers: HSTS on both hosts, frame-ancestors 'none', index no-cache, $js immutable, /assets/nope.js 404: ok"

for _ in $(seq 1 90); do "${DC[@]}" logs --no-log-prefix worker 2>/dev/null | grep -q '"msg":"worker up"' && break; sleep 2; done
up_line="$("${DC[@]}" logs --no-log-prefix worker | grep -m1 '"msg":"worker up"' || true)"
[[ -n "$up_line" ]] || { "${DC[@]}" logs --tail 30 worker; die "worker did not log worker up"; }
echo "worker: $(jq -c '{level,msg,taskQueue,temporal,routesDir}' <<<"$up_line")"

step "Temporal namespace default:"
"${DC[@]}" exec -T temporal temporal operator namespace describe -n default -o json | jq -c '{name: .namespaceInfo.name, state: .namespaceInfo.state}' \
  || die "namespace default not found"

step "hardening flags:"
for s in api worker migrate caddy; do
  id="$("${DC[@]}" ps -aq "$s")"
  docker inspect -f "$s readonly={{.HostConfig.ReadonlyRootfs}} capdrop={{.HostConfig.CapDrop}} capadd={{.HostConfig.CapAdd}} secopt={{.HostConfig.SecurityOpt}} user={{.Config.User}}" "$id"
done
if "${DC[@]}" exec -T worker touch /usr/local/bin/x 2>/dev/null; then die "worker root filesystem is writable"; fi
echo "worker rootfs write refused: ok"
echo "api ports: $(docker inspect -f '{{json .NetworkSettings.Ports}}' "$("${DC[@]}" ps -q api)")  nginx ports: $(docker inspect -f '{{json .NetworkSettings.Ports}}' "$NGINX")"

# --- a real deploy through Caddy ------------------------------------------
step "register, project, nodejs service, deploy (through Caddy)"
email="smoke-$(openssl rand -hex 4)@smoke.invalid"
printf '{"email":"%s","password":"%s"}' "$email" "$(openssl rand -hex 16)" >"$TMP/login.json"
curl -sS --max-time 20 "${CURL_TLS[@]}" -H 'Content-Type: application/json' --data @"$TMP/login.json" -o "$TMP/register.out" "$API/auth/register" || true
TOKEN="$(jq -r .token "$TMP/register.out" 2>/dev/null || true)"
[[ -n "$TOKEN" && "$TOKEN" != null ]] || die "register failed"
# Kept for teardown after the access token expires (see cleanup).
jq -c '{refreshToken}' "$TMP/register.out" >"$TMP/refresh.json"
rm -f "$TMP/register.out"
printf 'Authorization: Bearer %s\n' "$TOKEN" >"$TMP/auth.hdr"
id_ok() { [[ "$1" =~ ^[a-z0-9]{10,40}$ ]]; }
v="$(api -d '{"name":"prodsmoke"}' "$API/projects" | jq -r .id)"; id_ok "$v" || die "create project failed"; PROJECT_ID="$v"
v="$(api -d "{\"projectId\":\"$PROJECT_ID\",\"name\":\"hello\",\"serviceType\":\"nodejs\",\"repoUrl\":\"$REPO\",\"branch\":\"$BRANCH\"}" \
  "$API/services" | jq -r .id)"; id_ok "$v" || die "create service failed"; SERVICE_ID="$v"
v="$(api -X POST -d '{}' "$API/services/$SERVICE_ID/deploy" | jq -r .deploymentId)"; id_ok "$v" || die "deploy failed"; DEP_ID="$v"
step "project=$PROJECT_ID service=$SERVICE_ID deployment=$DEP_ID"

status=""; start=$SECONDS
while (( SECONDS - start < DEADLINE )); do
  status="$(api "$API/deployments?serviceId=$SERVICE_ID" | jq -r '.[0].status')"
  [[ "$status" == deployed || "$status" == failed ]] && break
  sleep 5
done
echo "deployment status: $status after $((SECONDS - start))s"
[[ "$status" == deployed ]] || { "${DC[@]}" logs --tail 40 worker; die "deployment did not reach deployed"; }

body=""
for _ in $(seq 1 20); do
  body="$(curl -s --max-time 5 -H "Host: $SERVICE_ID.localhost" "http://127.0.0.1:$HTTP_PORT/" || true)"
  [[ -n "$body" && "$body" != *not_found* && "$body" != *"Bad Gateway"* ]] && break; sleep 2
done
echo "app via Caddy http catch-all -> nginx: $(head -c 200 <<<"$body")"
[[ "$body" == *"Hello World"* ]] || die "app did not answer through Caddy and nginx"

step "log stream through Caddy"
ticket="$(api -X POST "$API/logs/deployments/$DEP_ID/stream-ticket" | jq -r .ticket)"
[[ -n "$ticket" && "$ticket" != null ]] || die "stream-ticket failed"
printf 'url = "%s/logs/deployments/%s/stream?ticket=%s"\n' "$API" "$DEP_ID" "$ticket" >"$TMP/sse.cfg"
t="$(curl -sN --max-time 8 "${CURL_TLS[@]}" --config "$TMP/sse.cfg" -D "$TMP/sse.hdr" -o "$TMP/sse.out" -w '%{http_code} first-byte=%{time_starttransfer}s' || true)"
echo "SSE: $t content-type=$(tr -d '\r' <"$TMP/sse.hdr" | grep -i '^content-type:' | cut -d' ' -f2-) events=$(grep '^event:' "$TMP/sse.out" | cut -d' ' -f2 | sort | uniq -c | tr -s ' \n' ' ')"
grep -q '^event: history' "$TMP/sse.out" || die "no SSE history event through Caddy"

step "rate-limit keying (client, not Caddy)"
printf '{"email":"%s","password":"wrong-password-0000"}' "$email" >"$TMP/bad.json"
codes=""
for _ in $(seq 1 8); do
  c="$(curl -s --max-time 5 "${CURL_TLS[@]}" -H 'Content-Type: application/json' --data @"$TMP/bad.json" -o /dev/null -w '%{http_code}' "$API/auth/login")"
  codes="$codes $c"; [[ "$c" == 429 ]] && break
done
echo "login attempts through Caddy:$codes"
[[ "$codes" == *429 ]] || die "the auth limiter never answered 429"
# Caddy's own request carries no X-Forwarded-For, so the API keys it on Caddy's
# address. If the API keyed the requests above on Caddy too, this would be 429.
direct="$("${DC[@]}" exec -T caddy wget -q -S -O /dev/null --header 'Content-Type: application/json' \
  --post-data '{"email":"nobody@smoke.invalid","password":"wrong-password-0000"}' http://api:8080/auth/login 2>&1 | grep -m1 'HTTP/' | sed 's/^ *//' || true)"
echo "same request from Caddy's own address: $direct"
[[ "$direct" == *" 401 "* ]] || die "expected 401 from a separate (Caddy) bucket, got '$direct'"
echo "SMOKE_OK"
