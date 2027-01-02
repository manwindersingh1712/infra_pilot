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
# hardening flags, the worker's /tmp mounted noexec (and a binary copied there
# refused), the baked mise linked into /tmp/railpack/mise (CTO-1), summary-mode
# build logs; then, through Caddy, an app service created with the Plan 4
# body (repoUrl + root directory, no type): a detect run that finishes with
# Railpack and the node provider, a real Railpack build and deploy inside the
# worker image (builder=railpack, no mise downloaded into /tmp), the tenant app
# through Caddy's plain-HTTP catch-all -> nginx; one failing build (a
# buildCommand that exits 1) whose build log holds only [info]/[hint]/[error]
# lines with no BuildKit output and no exit code, both in Redis (worker side)
# and through the API (?sources=build); the in-image git honouring the clone
# pin (http.curloptResolve to 127.0.0.1: curl tries only that address); a
# stream ticket plus the SSE `history` event; and rate-limit keying on the
# client rather than on Caddy; the internal registry's authentication (Plan 4
# P2-7 fix round, SEC-1): registry-auth wrote the htpasswd file, the worker's
# login check passed and it saw the registry refuse anonymous requests, the
# app's build pushed and its deploy pulled with the login (above), an
# anonymous pull of the deployed image (a client config with no credentials,
# like an image service's) is refused, and a throwaway redirector container
# (the smoke Caddy image) that 307s to the registry cannot make an anonymous
# pull read the image; and the GitHub App (Plan 5 Task 8): off,
# POST /webhooks/github is 404; on, with a throwaway key and secrets, both
# binaries read their 0400 copy of the key, the worker has no client or webhook
# secret, and through Caddy a signed ping is 200, an unsigned one 401, one for
# another App 404, 5 MiB of signed random bytes are accepted, one byte more is
# 413, and bad signatures are limited per client while signed deliveries pass.
# The App id does not exist, so the startup check of both
# binaries logs an error when GitHub answers; nothing here waits for that.
# On exit (trap) both services are deleted with
# purgeData=true (leftover app objects are then removed by their
# labels/names, this run's IDs only), the smoke buildx builder removed, and
# the project taken down with ITS OWN volumes after checking every volume
# name carries the project prefix.
#
# Needs roughly 10 GB of free disk (api, worker and caddy images, the
# Railpack frontend and node base images in the smoke builder) and outbound
# HTTPS (github.com, ghcr.io, registry.npmjs.org, mise version hosts).
#
# Environment (all optional):
#   SMOKE_PROJECT    compose project (default cp-prodsmoke; never control-plane)
#   SMOKE_HTTP_PORT 18880  SMOKE_HTTPS_PORT 18443  (Caddy 80/443 on loopback)
#   SMOKE_REGISTRY_PORT 15001  SMOKE_UI_PORT 18233  SMOKE_REDIR_PORT 15002
#   SMOKE_API_HOST api.prodsmoke.test  SMOKE_APP_HOST app.prodsmoke.test
#   SMOKE_EDGE_NET_PREFIX 10.253.153  (edge network <prefix>.0/28, Caddy <prefix>.2)
#   SMOKE_REPO       repo to deploy (default https://github.com/manwindersingh1712/infra-pilot-fixtures)
#   SMOKE_BRANCH     branch (default main)
#   SMOKE_ROOT_DIR   root directory in the repo (default express; "" for the repo root)
#   SMOKE_EXPECT     text the deployed app's / must contain (default "express ok")
#   SMOKE_DEADLINE_SECONDS 900   how long to wait for a deployment to finish
#   SMOKE_KEEP=1     keep the stack and temp dir on exit (debugging)
#   SMOKE_CONFIG_ONLY=1  stop after the isolation check (starts nothing)
set -euo pipefail

P="${SMOKE_PROJECT:-cp-prodsmoke}"
HTTP_PORT="${SMOKE_HTTP_PORT:-18880}"
HTTPS_PORT="${SMOKE_HTTPS_PORT:-18443}"
REG_PORT="${SMOKE_REGISTRY_PORT:-15001}"
REDIR_PORT="${SMOKE_REDIR_PORT:-15002}"
UI_PORT="${SMOKE_UI_PORT:-18233}"
API_HOST="${SMOKE_API_HOST:-api.prodsmoke.test}"
APP_HOST="${SMOKE_APP_HOST:-app.prodsmoke.test}"
EDGE_NET_PREFIX="${SMOKE_EDGE_NET_PREFIX:-10.253.153}"
REPO="${SMOKE_REPO:-https://github.com/manwindersingh1712/infra-pilot-fixtures}"
BRANCH="${SMOKE_BRANCH:-main}"
ROOT_DIR="${SMOKE_ROOT_DIR-express}"
EXPECT="${SMOKE_EXPECT:-express ok}"
DEADLINE="${SMOKE_DEADLINE_SECONDS:-900}"
DEV_PORTS=(80 443 5001 5173 5432 6380 7233 8080 8123 8233 9009 9090 9091)
BUILDER="${P}-builder"
NGINX="${P}-nginx"
REDIR="${P}-redirector"

die() { echo "smoke: FAIL: $*" >&2; exit 1; }
step() { echo "smoke: $*"; }

# --- guards -------------------------------------------------------------
[[ "$P" =~ ^[a-z][a-z0-9-]{2,30}$ ]] || die "SMOKE_PROJECT must match ^[a-z][a-z0-9-]{2,30}\$ (got '$P')"
case "$P" in control-plane|controlplane|cp) die "refusing to use the dev project name '$P'";; esac
[[ "$REPO" =~ ^https://[A-Za-z0-9.-]+/[A-Za-z0-9._/-]+$ ]] || die "SMOKE_REPO must be a plain https URL (got '$REPO')"
[[ "$BRANCH" =~ ^[A-Za-z0-9._/-]{1,100}$ ]] || die "bad SMOKE_BRANCH '$BRANCH'"
[[ "$ROOT_DIR" =~ ^[A-Za-z0-9._/-]{0,200}$ ]] || die "bad SMOKE_ROOT_DIR '$ROOT_DIR'"
[[ "$DEADLINE" =~ ^[0-9]+$ ]] || die "SMOKE_DEADLINE_SECONDS is not a number"
for h in "$API_HOST" "$APP_HOST"; do [[ "$h" =~ ^[a-z0-9][a-z0-9.-]{1,60}$ ]] || die "bad host name '$h'"; done
[[ "$EDGE_NET_PREFIX" =~ ^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]] || die "bad SMOKE_EDGE_NET_PREFIX '$EDGE_NET_PREFIX'"
for port in "$HTTP_PORT" "$HTTPS_PORT" "$REG_PORT" "$UI_PORT" "$REDIR_PORT"; do
  [[ "$port" =~ ^[0-9]+$ ]] || die "port '$port' is not a number"
  for d in "${DEV_PORTS[@]}"; do [[ "$port" != "$d" ]] || die "refusing dev port $port"; done
  if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then die "port $port is already in use"; fi
done
for c in docker curl jq openssl; do command -v "$c" >/dev/null || die "$c is required"; done
# A previous run that died hard can leave containers or volumes behind; a
# reused Postgres volume keeps the OLD random password and migrate then fails
# with an unhelpful auth error. Refuse, and say exactly how to clean up.
leftover="$(docker ps -aq --filter "label=com.docker.compose.project=$P")$(docker volume ls -q --filter "label=com.docker.compose.project=$P")$(docker ps -aq --filter "name=^buildx_buildkit_${BUILDER}-")$(docker volume ls -q --filter "name=^buildx_buildkit_${BUILDER}-")"
if [[ -n "$leftover" ]]; then
  echo "smoke: compose project '$P' (or its builder) has leftovers from an earlier run. Remove them with:" >&2
  echo "  docker ps -aq --filter label=com.docker.compose.project=$P | xargs docker rm -f" >&2
  echo "  docker ps -aq --filter name=^buildx_buildkit_${BUILDER}- | xargs docker rm -f; docker volume ls -q --filter name=^buildx_buildkit_${BUILDER}- | xargs docker volume rm" >&2
  echo "  docker volume ls -q --filter label=com.docker.compose.project=$P | xargs docker volume rm" >&2
  echo "  docker network ls -q --filter label=com.docker.compose.project=$P | xargs docker network rm" >&2
  die "leftovers from an earlier run (or pick another SMOKE_PROJECT)"
fi

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GO_DIR="$(cd "$HERE/.." && pwd)"

TMP=""; STACK_UP=0
SERVICE_ID=""; FAIL_SERVICE_ID=""; DEP_ID=""; PROJECT_ID=""; TOKEN=""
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
    local sid
    for sid in "$SERVICE_ID" "$FAIL_SERVICE_ID"; do
      [[ -z "$sid" ]] && continue
      if [[ -n "$TOKEN" ]]; then
        code="$(api -X DELETE "$API/services/$sid?purgeData=true" -o /dev/null -w '%{http_code}')"
        # Access token expired (15 min): rotate the refresh token saved at
        # register. Not /auth/login: the rate-limit check below drives this
        # client's login bucket to 429 on purpose; refresh has its own bucket.
        if [[ "$code" == 401 && -s "$TMP/refresh.json" ]]; then
          TOKEN="$(curl -sS --max-time 20 "${CURL_TLS[@]}" -H 'Content-Type: application/json' --data @"$TMP/refresh.json" "$API/auth/refresh" | jq -r .token)"
          [[ -n "$TOKEN" && "$TOKEN" != null ]] && printf 'Authorization: Bearer %s\n' "$TOKEN" >"$TMP/auth.hdr"
          code="$(api -X DELETE "$API/services/$sid?purgeData=true" -o /dev/null -w '%{http_code}')"
        fi
        echo "smoke: DELETE service $sid -> $code"
        # Wait for the teardown only when the API accepted it; otherwise go
        # straight to the label fallback below.
        if [[ "$code" == 202 ]]; then
          for _ in $(seq 1 60); do
            [[ -z "$(docker ps -aq --filter "label=cp.serviceId=$sid")" ]] && break
            sleep 2
          done
        fi
      fi
      # Fallback when the API could not delete (dead API, expired token): the
      # host daemon created these, so `down` would not remove them. Only this
      # run's IDs (validated when they were read).
      ids="$(docker ps -aq --filter "label=cp.serviceId=$sid")"
      if [[ -n "$ids" ]]; then echo "smoke: removing leftover app containers by label cp.serviceId=$sid"; docker rm -f $ids >/dev/null; fi
      docker volume inspect "cp-vol-$sid" >/dev/null 2>&1 && { echo "smoke: removing leftover volume cp-vol-$sid"; docker volume rm "cp-vol-$sid" >/dev/null; }
    done
    docker rm -f "$REDIR" >/dev/null 2>&1
    # The worker names its builders <BUILDER_NAME>-<stack>-<scope>: one per
    # project, or per service shared on its own.
    local bc bv
    bc="$(docker ps -aq --filter "name=^buildx_buildkit_${BUILDER}-")"
    [[ -n "$bc" ]] && docker rm -f $bc >/dev/null 2>&1
    bv="$(docker volume ls -q --filter "name=^buildx_buildkit_${BUILDER}-")"
    [[ -n "$bv" ]] && docker volume rm $bv >/dev/null 2>&1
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
    for sid in "$SERVICE_ID" "$FAIL_SERVICE_ID"; do
      [[ -n "$sid" ]] && docker images --format '{{.Repository}}:{{.Tag}}' | grep "^localhost:$REG_PORT/$sid:" | xargs -r docker rmi >/dev/null 2>&1
    done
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
REGISTRY_USER=smoke
REGISTRY_PASSWORD=$(openssl rand -hex 24)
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
[[ "$(docker inspect -f '{{.State.ExitCode}}' "$("${DC[@]}" ps -aq registry-auth)")" == 0 ]] || { "${DC[@]}" logs --no-log-prefix registry-auth | tail -5; die "registry-auth did not exit 0"; }
echo "registry-auth (one-shot htpasswd): exit 0"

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

gh_off="$(curl -s --max-time 5 "${CURL_TLS[@]}" -X POST -d '{}' -w ' %{http_code}' "$API/webhooks/github" | tr -d '\n' || true)"
echo "GitHub App off: POST /webhooks/github -> $gh_off"
[[ "$gh_off" == *github_not_configured*' 404' ]] || die "with the integration off /webhooks/github must be 404 github_not_configured"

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
# Read the log once: `grep -q` on a live pipe ends early and, with pipefail,
# fails the pipeline on the writer's SIGPIPE.
wlog="$("${DC[@]}" logs --no-log-prefix worker 2>&1)"
grep -q '"msg":"internal registry login ok"' <<<"$wlog" || { grep -i registry <<<"$wlog" | cut -c1-600; die "the worker did not log internal registry login ok"; }
grep -q '"msg":"internal registry refuses anonymous requests"' <<<"$wlog" || { grep -i registry <<<"$wlog" | cut -c1-600; die "the worker did not see the registry refuse anonymous requests"; }
echo "worker: internal registry login ok, anonymous requests refused"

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

# --- worker image: noexec /tmp, baked mise, summary mode ------------------
step "worker /tmp, baked mise, build-log mode"
tmp_mount="$("${DC[@]}" exec -T worker cat /proc/mounts | awk '$2 == "/tmp"')"
echo "worker /tmp mount: $tmp_mount"
[[ -n "$tmp_mount" ]] || die "the worker has no /tmp mount"
awk '{print $4}' <<<"$tmp_mount" | tr ',' '\n' | grep -qx noexec || die "the worker's /tmp is not mounted noexec"
# Prove it: a binary copied to /tmp must not run.
"${DC[@]}" exec -T worker cp /bin/busybox /tmp/smoke-noexec || die "could not copy a binary into the worker's /tmp"
if "${DC[@]}" exec -T worker /tmp/smoke-noexec true 2>/dev/null; then
  "${DC[@]}" exec -T worker rm -f /tmp/smoke-noexec; die "a binary in the worker's /tmp ran (noexec not enforced)"
fi
"${DC[@]}" exec -T worker rm -f /tmp/smoke-noexec
echo "worker /tmp noexec (a copied binary is refused): ok"
mise_bin="$(jq -r '.services.worker.environment.RAILPACK_MISE_BIN // empty' "$TMP/config.json")"
[[ "$mise_bin" =~ ^/opt/railpack/mise-[0-9.]+$ ]] || die "RAILPACK_MISE_BIN in the prod compose is '$mise_bin', expected /opt/railpack/mise-<version>"
mise_link="$("${DC[@]}" exec -T worker readlink "/tmp/railpack/mise/${mise_bin##*/}" || true)"
[[ "$mise_link" == "$mise_bin" ]] || die "/tmp/railpack/mise/${mise_bin##*/} does not link to $mise_bin (got '$mise_link')"
echo "baked mise: /tmp/railpack/mise/${mise_bin##*/} -> $mise_link (worker arch $("${DC[@]}" exec -T worker uname -m))"
wlog="$("${DC[@]}" logs --no-log-prefix worker 2>&1)" # not a pipe into grep -q, see above
grep -q '"msg":"build logs: summary mode"' <<<"$wlog" || die "the worker did not log build logs: summary mode"
echo "worker build logs: summary mode"

# --- the in-image git honours the clone pin (Task 6a) ---------------------
# The worker pins every clone to the address it checked with
# http.curloptResolve. Prove this image's git and libcurl honour the option:
# with github.com pinned to 127.0.0.1 (nothing listens on 443 in the worker's
# network namespace), curl must add the pin, try that address and no other,
# and fail at once. (192.0.2.1 would prove the same but waits for the TCP
# connect timeout, about 2 minutes, in git-remote-https, which a timeout on
# git alone does not stop.)
step "clone pin in the worker image"
PIN=127.0.0.1
pin_out=""
if pin_out="$("${DC[@]}" exec -T -e GIT_TRACE_CURL=1 -e GIT_TERMINAL_PROMPT=0 worker timeout 60 \
  git -c "http.curloptResolve=github.com:443:$PIN" -c http.followRedirects=false -c http.proxy= \
  ls-remote https://github.com/manwindersingh1712/infra-pilot-fixtures 2>&1)"; then
  die "git ls-remote succeeded although github.com was pinned to $PIN"
fi
tried="$(grep -o 'Trying [^ ]*' <<<"$pin_out" | sort -u | tr '\n' ' ' || true)"
echo "pinned ls-remote tried: ${tried:-nothing}"
grep -qiE "added github\.com:443:${PIN//./\\.} to (DNS )?cache" <<<"$pin_out" || { tail -5 <<<"$pin_out"; die "libcurl did not take the pin"; }
grep -qF "Trying $PIN:443" <<<"$pin_out" || { tail -5 <<<"$pin_out"; die "git did not try the pinned address $PIN"; }
if grep 'Trying ' <<<"$pin_out" | grep -vqF "Trying $PIN:443"; then die "git tried an address other than the pinned one: $tried"; fi
echo "in-image git honours http.curloptResolve: ok"

# --- a real Plan 4 deploy through Caddy -----------------------------------
step "register, project, app service (Plan 4 body), detect, deploy (through Caddy)"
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

# new_app NAME [EXTRA_SETTINGS_JSON]: creates an app service from $REPO with
# the Task 11 body (no serviceType), sets its root directory (plus any extra
# settings) and prints its id.
new_app() {
  local name="$1" extra="${2:-}" out id settings
  [[ -n "$extra" ]] || extra='{}'
  jq -n --arg p "$PROJECT_ID" --arg n "$name" --arg r "$REPO" --arg b "$BRANCH" \
    '{projectId: $p, name: $n, repoUrl: $r, branch: $b}' >"$TMP/svc.json"
  out="$(api --data @"$TMP/svc.json" "$API/services")"
  id="$(jq -r .id <<<"$out")"
  id_ok "$id" || { echo "$out" >&2; return 1; }
  [[ "$(jq -r .serviceType <<<"$out")" == app ]] || { echo "service type is not app: $out" >&2; return 1; }
  settings="$(jq -nc --arg rd "$ROOT_DIR" --argjson x "$extra" '(if $rd == "" then {} else {rootDirectory: $rd} end) + $x')"
  if [[ "$settings" != '{}' ]]; then
    printf '%s' "$settings" >"$TMP/settings.json"
    out="$(api -X PATCH --data @"$TMP/settings.json" -o "$TMP/settings.out" -w '%{http_code}' "$API/services/$id/settings")"
    [[ "$out" == 200 ]] || { cat "$TMP/settings.out" >&2; return 1; }
  fi
  echo "$id"
}

# wait_deployment SERVICE_ID: polls the newest deployment until deployed or
# failed and prints its JSON.
wait_deployment() {
  local sid="$1" d="" st="" start=$SECONDS
  while (( SECONDS - start < DEADLINE )); do
    d="$(api "$API/deployments?serviceId=$sid" | jq -c '.[0]')"
    st="$(jq -r .status <<<"$d")"
    [[ "$st" == deployed || "$st" == failed ]] && break
    sleep 5
  done
  echo "smoke: deployment of $sid: $st after $((SECONDS - start))s" >&2
  echo "$d"
}

v="$(new_app hello)" || die "create app service failed"; SERVICE_ID="$v"
step "service=$SERVICE_ID (app, $REPO@$BRANCH, root '${ROOT_DIR}')"

# A detect run (railpack prepare with the baked mise, on the noexec /tmp).
v="$(api -X POST -d '{}' "$API/services/$SERVICE_ID/detect" | jq -r .id)"; id_ok "$v" || die "POST detect failed"
run="$v"; det=""; start=$SECONDS
while (( SECONDS - start < 330 )); do
  det="$(api "$API/services/$SERVICE_ID/detect/$run")"
  [[ "$(jq -r .status <<<"$det")" == done || "$(jq -r .status <<<"$det")" == failed ]] && break
  sleep 2
done
echo "detect: $(jq -c '{status, code, builder: .result.builder, providers: .result.providers, versions: .result.versions, start: .result.startCommand}' <<<"$det") after $((SECONDS - start))s"
[[ "$(jq -r .status <<<"$det")" == done ]] || die "detect did not finish done"
if [[ -z "${SMOKE_REPO:-}" ]]; then
  [[ "$(jq -r .result.builder <<<"$det")" == railpack ]] || die "detect did not pick railpack for the express fixture"
  jq -e '.result.providers | index("node")' <<<"$det" >/dev/null || die "detect did not find the node provider"
fi

v="$(api -X POST -d '{}' "$API/services/$SERVICE_ID/deploy" | jq -r .deploymentId)"; id_ok "$v" || die "deploy failed"; DEP_ID="$v"
step "project=$PROJECT_ID service=$SERVICE_ID deployment=$DEP_ID"
dep="$(wait_deployment "$SERVICE_ID")"
echo "deployment: $(jq -c '{status, builder, warnings}' <<<"$dep")"
[[ "$(jq -r .status <<<"$dep")" == deployed ]] || { "${DC[@]}" logs --tail 40 worker; die "deployment did not reach deployed"; }
if [[ -z "${SMOKE_REPO:-}" ]]; then
  [[ "$(jq -r .builder <<<"$dep")" == railpack ]] || die "the deployment was not built by railpack"
fi
# Railpack found the baked mise: nothing downloaded a mise binary into /tmp.
dl="$("${DC[@]}" exec -T worker find /tmp -name 'mise-*' -type f 2>/dev/null || true)"
[[ -z "$dl" ]] || die "a mise binary was downloaded into the worker's /tmp: $dl"
echo "railpack build in the worker image with the baked mise (no download into /tmp): ok"

body=""
for _ in $(seq 1 20); do
  body="$(curl -s --max-time 5 -H "Host: $SERVICE_ID.localhost" "http://127.0.0.1:$HTTP_PORT/" || true)"
  [[ -n "$body" && "$body" != *not_found* && "$body" != *"Bad Gateway"* ]] && break; sleep 2
done
echo "app via Caddy http catch-all -> nginx: $(head -c 200 <<<"$body")"
[[ "$body" == *"$EXPECT"* ]] || die "app did not answer '$EXPECT' through Caddy and nginx"

# --- the internal registry requires a login (P2-7 fix round, SEC-1) ---------
# The build above pushed and the deploy pulled with the worker's login. Now
# the tenant's view: a client config with no credentials (the one image
# services pull with; not "{}", which would make the CLI ask the platform
# keychain) and this daemon's endpoint.
step "internal registry: anonymous pull and redirect probe"
image="$(jq -r .image <<<"$dep")"
[[ "$image" == "localhost:$REG_PORT/$SERVICE_ID"* ]] || die "unexpected deployed image '$image'"
mkdir -p "$TMP/tenant-docker"
printf '%s\n' '{"auths":{"cp-no-credentials.invalid":{}}}' >"$TMP/tenant-docker/config.json"
DHOST="${DOCKER_HOST:-$(docker context inspect --format '{{.Endpoints.docker.Host}}')}"
tenant_docker() { DOCKER_CONFIG="$TMP/tenant-docker" DOCKER_HOST="$DHOST" docker "$@"; }
auth_refused() { grep -Eqi 'no basic auth credentials|unauthorized|authentication required' <<<"$1"; }
if anon="$(tenant_docker pull "$image" 2>&1)"; then die "an anonymous pull of the deployed image succeeded"; fi
auth_refused "$anon" || die "the anonymous pull failed for another reason: $(tail -1 <<<"$anon")"
echo "anonymous pull of $image: refused ($(tail -1 <<<"$anon" | cut -c1-160))"
# Redirector: the smoke Caddy image answers /v2/ and 307s attacker/x's
# manifests and blobs to the deployed image's repository on the registry.
repo="${image#localhost:$REG_PORT/}"; repo="${repo%%[:@]*}"
cat >"$TMP/redir.Caddyfile" <<CADDY
{
	admin off
	auto_https off
}
:8080 {
	@ping path /v2/
	header @ping Docker-Distribution-API-Version registry/2.0
	respond @ping 200
	@m path_regexp m ^/v2/attacker/x/(manifests|blobs)/(.+)\$
	redir @m http://127.0.0.1:$REG_PORT/v2/$repo/{re.m.1}/{re.m.2} 307
}
CADDY
chmod 644 "$TMP/redir.Caddyfile"
caddy_image="$(docker inspect -f '{{.Config.Image}}' "$("${DC[@]}" ps -q caddy)")"
docker run -d --name "$REDIR" -p "127.0.0.1:$REDIR_PORT:8080" --read-only --tmpfs /data --tmpfs /config --cap-drop ALL --security-opt no-new-privileges \
  -v "$TMP/redir.Caddyfile:/etc/caddy/Caddyfile:ro" "$caddy_image" caddy run --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null \
  || die "could not start the redirector"
for _ in $(seq 1 30); do curl -s --max-time 2 -o /dev/null "http://127.0.0.1:$REDIR_PORT/v2/" && break; sleep 1; done
loc="$(curl -s --max-time 5 -o /dev/null -w '%{http_code} %{redirect_url}' "http://127.0.0.1:$REDIR_PORT/v2/attacker/x/manifests/${image##*:}")"
[[ "$loc" == "307 http://127.0.0.1:$REG_PORT/v2/$repo/manifests/"* ]] || die "the redirector does not redirect (got '$loc')"
ref="${image##*/}"; tag="${ref##*:}"; [[ "$ref" == *@* ]] && tag="${ref##*@}"
probe="127.0.0.1:$REDIR_PORT/attacker/x:$tag"
if [[ "$ref" == *@* ]]; then probe="127.0.0.1:$REDIR_PORT/attacker/x@$tag"; fi
if redir_out="$(tenant_docker pull "$probe" 2>&1)"; then die "the redirected anonymous pull read the image"; fi
auth_refused "$redir_out" || die "the redirected pull failed for another reason: $(tail -1 <<<"$redir_out")"
echo "redirect probe $probe -> registry: refused ($(tail -1 <<<"$redir_out" | cut -c1-160))"
docker rm -f "$REDIR" >/dev/null

# --- a failing build in summary mode (Task 7 ruling) -----------------------
# The build command prints a marker and exits 1 inside BuildKit. In
# production the tenant sees only Infra Pilot's own [info]/[hint]/[error]
# lines: no BuildKit output (the marker, "#5 RUN ...", "exit code: 1").
step "failing build in summary mode"
marker="smoke-leak-$(openssl rand -hex 6)"
v="$(new_app failing "{\"buildCommand\":\"echo $marker; exit 1\"}")" || die "create the failing service failed"; FAIL_SERVICE_ID="$v"
v="$(api -X POST -d '{}' "$API/services/$FAIL_SERVICE_ID/deploy" | jq -r .deploymentId)"; id_ok "$v" || die "deploy of the failing service failed"; fail_dep="$v"
dep="$(wait_deployment "$FAIL_SERVICE_ID")"
[[ "$(jq -r .status <<<"$dep")" == failed ]] || die "the failing build did not fail (status $(jq -r .status <<<"$dep"))"
# Worker side: the Redis stream holds what the summary sink wrote.
"${DC[@]}" exec -T redis redis-cli --json XRANGE "logs:stream:$fail_dep" - + >"$TMP/fail.redis.json" || die "could not read the failing deployment's Redis stream"
# Each entry is [id, [field, value, ...]] (or [id, {field: value}] in a map reply).
jq -r '.[] | .[1] | (if type == "object" then . else ([range(0; length; 2) as $i | {key: .[$i], value: .[$i + 1]}] | from_entries) end)
  | select(.source == "build") | .message' \
  "$TMP/fail.redis.json" >"$TMP/fail.redis.txt" || die "could not parse the Redis stream"
# API side: what a production API serves for ?sources=build.
api "$API/logs/deployments/$fail_dep?sources=build&limit=500" -o "$TMP/fail.api.json" || die "GET logs ?sources=build failed"
jq -r '.logs[] | .message' "$TMP/fail.api.json" >"$TMP/fail.api.txt" || die "could not parse the logs answer"
check_summary_lines() { # FILE LABEL
  local f="$1" label="$2"
  echo "$label build lines:"; sed 's/^/  | /' "$f"
  [[ -s "$f" ]] || die "$label: no build lines"
  if grep -Ev '^\[(info|hint|error)\] ' "$f" | grep -q .; then die "$label: a build line is not [info]/[hint]/[error]"; fi
  if grep -Eqi "$marker|exit code|did not complete successfully|^#[0-9]|\[build\]|\[clone\]|\[detect\]|\[push\]" "$f"; then
    die "$label: BuildKit or tool output reached the summary log"
  fi
  grep -qxF '[info] Build output is turned off on this server; only hints and the failure reason are shown.' "$f" || die "$label: no summary-mode [info] line"
  grep -qxF '[error] The build failed: a build step exited with an error. [build_failed]' "$f" || die "$label: no summary [error] ... [build_failed] line"
}
check_summary_lines "$TMP/fail.redis.txt" "Redis (worker)"
check_summary_lines "$TMP/fail.api.txt" "API ?sources=build"
echo "failing build in summary mode: only [info]/[hint]/[error], no BuildKit output, no exit code: ok"

step "log stream through Caddy"
ticket="$(api -X POST "$API/logs/deployments/$DEP_ID/stream-ticket" | jq -r .ticket)"
[[ -n "$ticket" && "$ticket" != null ]] || die "stream-ticket failed"
printf 'url = "%s/logs/deployments/%s/stream?ticket=%s"\n' "$API" "$DEP_ID" "$ticket" >"$TMP/sse.cfg"
t="$(curl -sN --max-time 8 "${CURL_TLS[@]}" --config "$TMP/sse.cfg" -D "$TMP/sse.hdr" -o "$TMP/sse.out" -w '%{http_code} first-byte=%{time_starttransfer}s' || true)"
echo "SSE: $t content-type=$(tr -d '\r' <"$TMP/sse.hdr" | grep -i '^content-type:' | cut -d' ' -f2-) events=$(grep '^event:' "$TMP/sse.out" | cut -d' ' -f2 | sort | uniq -c | tr -s ' \n' ' ')"
grep -q '^event: history' "$TMP/sse.out" || die "no SSE history event through Caddy"

# --- GitHub App on (Plan 5 Task 8) -----------------------------------------
step "GitHub App on, with a throwaway key"
mkdir "$TMP/gh"
openssl genrsa -out "$TMP/gh/key.pem" 2048 2>/dev/null || die "openssl genrsa failed"
# What the runbook has the operator do with sudo: one copy per container user.
docker run --rm --network none -v "$TMP/gh:/gh" busybox:1.36 sh -c \
  'install -o 65532 -g 65532 -m 0400 /gh/key.pem /gh/api.pem && install -o 0 -g 0 -m 0400 /gh/key.pem /gh/worker.pem' \
  || die "could not install the key copies"
GH_APP_ID=999999999999
GH_SECRET="$(openssl rand -hex 32)"
GH_CLIENT_SECRET="$(openssl rand -hex 20)"
cat >>"$ENVF" <<ENV
GITHUB_APP_ID=$GH_APP_ID
GITHUB_APP_SLUG=prodsmoke-no-such-app
GITHUB_APP_CLIENT_ID=Iv1.prodsmoke
GITHUB_APP_CLIENT_SECRET=$GH_CLIENT_SECRET
GITHUB_WEBHOOK_SECRET=$GH_SECRET
GITHUB_APP_API_KEY_FILE=$TMP/gh/api.pem
GITHUB_APP_WORKER_KEY_FILE=$TMP/gh/worker.pem
ENV
"${DC[@]}" up -d api worker >"$TMP/up2.log" 2>&1 || { tail -20 "$TMP/up2.log"; "${DC[@]}" logs --tail 5 api worker; die "compose up with the GitHub App failed"; }
fp="$(openssl rsa -in "$TMP/gh/key.pem" -pubout -outform DER 2>/dev/null | openssl dgst -sha256 | awk '{print $NF}' | cut -c1-12)"
for s in api worker; do
  want="set"; [[ "$s" == worker ]] && want="unset"
  line=""
  for _ in $(seq 1 60); do
    line="$("${DC[@]}" logs --no-log-prefix "$s" 2>/dev/null | grep '"githubApp":{' | head -1 | jq -c '.githubApp // .config.githubApp' || true)"
    [[ -n "$line" ]] && break; sleep 2
  done
  echo "$s githubApp: $line"
  jq -e --arg fp "$fp" --arg w "$want" '.keyFingerprint == $fp and .clientSecret == $w and .webhookSecret == $w' <<<"$line" >/dev/null \
    || { "${DC[@]}" logs --tail 10 "$s"; die "$s did not load the key, or has the wrong secrets (want them $want)"; }
  id="$("${DC[@]}" ps -q "$s")"
  [[ "$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/run/secrets/github-app.pem"}}{{.RW}}{{end}}{{end}}' "$id")" == false ]] \
    || die "$s: the key is not mounted read-only at /run/secrets/github-app.pem"
done
wenv="$(docker inspect -f '{{json .Config.Env}}' "$("${DC[@]}" ps -q worker)")"
if grep -qF -e "$GH_SECRET" -e "$GH_CLIENT_SECRET" <<<"$wenv"; then die "the worker's environment holds a GitHub secret of the API"; fi
for _ in $(seq 1 60); do [[ "$(curl -s --max-time 3 "${CURL_TLS[@]}" "$API/readyz" || true)" == '{"ok":true}' ]] && break; sleep 2; done

# The throwaway secret is in openssl's argv for a moment.
gh_sign() { printf 'sha256=%s' "$(openssl dgst -sha256 -hmac "$GH_SECRET" <"$1" | awk '{print $NF}')"; }
gh_delivery() { openssl rand -hex 16 | sed -E 's/^(.{8})(.{4})(.{4})(.{4})/\1-\2-\3-\4-/'; }
# hook EVENT FILE SIGNATURE [curl args]: sends the file as a delivery for the
# App $target, prints "<body> <code>".
target="$GH_APP_ID"
hook() {
  local event="$1" file="$2" sig="$3"; shift 3
  curl -s --max-time 40 "${CURL_TLS[@]}" -H 'Content-Type: application/json' -H "X-GitHub-Event: $event" \
    -H "X-GitHub-Delivery: $(gh_delivery)" -H "X-Hub-Signature-256: $sig" \
    -H 'X-GitHub-Hook-Installation-Target-Type: integration' -H "X-GitHub-Hook-Installation-Target-ID: $target" --data-binary @"$file" \
    -w ' %{http_code}' "$@" "$API/webhooks/github" | tr -d '\n' || true
}
printf '{"zen":"Keep it logically awesome.","hook_id":1}' >"$TMP/ping.json"
ping_sig="$(gh_sign "$TMP/ping.json")"
got="$(hook ping "$TMP/ping.json" "$ping_sig")"; echo "signed ping: $got"
[[ "$got" == *'"outcome":"pong"'*' 200' ]] || die "a signed ping must be 200 pong"
got="$(hook ping "$TMP/ping.json" "")"; echo "unsigned ping: $got"
[[ "$got" == *'invalid_signature'*' 401' ]] || die "an unsigned ping must be 401 invalid_signature"
target=1; got="$(hook ping "$TMP/ping.json" "$ping_sig")"; target="$GH_APP_ID"; echo "signed ping for another App: $got"
[[ "$got" == *'not_found'*' 404' ]] || die "a delivery for another App must be 404 not_found"
# Random bytes: any rewrite on the way would break the signature. The API does
# not decode the body of an event it ignores.
head -c 5242880 /dev/urandom >"$TMP/5m.bin"
got="$(hook star "$TMP/5m.bin" "$(gh_sign "$TMP/5m.bin")")"; echo "signed 5 MiB body: $got"
[[ "$got" == *'"outcome":"ignored_event"'*' 202' ]] || die "5 MiB of signed bytes did not reach the API unchanged"
printf x >>"$TMP/5m.bin"
got="$(hook star "$TMP/5m.bin" "$(gh_sign "$TMP/5m.bin")")"; echo "5 MiB and one byte: $got"
[[ "$got" == *' 413' ]] || die "a body over 5 MiB must be 413"
# Only bad signatures are limited, 10 in a burst per client. Another
# X-Forwarded-For per request must not help, a signed delivery from the same
# address must still pass, and Caddy's own address must have its own bucket.
bad_sig="sha256=$(printf '0%.0s' {1..64})"
codes=""
for i in $(seq 1 30); do
  got="$(hook ping "$TMP/ping.json" "$bad_sig" -H "X-Forwarded-For: 198.51.100.$i")"
  codes="$codes ${got##* }"; [[ "${got##* }" == 429 ]] && break
done
echo "bad signatures with a made-up X-Forwarded-For:$codes"
[[ "$codes" == " 401 401 401 401 401 401 401 401 401 401"*" 429" ]] || die "expected ten 401 and then a 429"
got="$(hook ping "$TMP/ping.json" "$ping_sig")"; echo "signed ping from the same address: $got"
[[ "$got" == *'"outcome":"pong"'*' 200' ]] || die "a signed ping must pass while bad signatures are limited"
direct="$("${DC[@]}" exec -T caddy wget -q -S -O /dev/null --header 'Content-Type: application/json' --header 'X-GitHub-Event: ping' \
  --header "X-GitHub-Delivery: $(gh_delivery)" --header 'X-GitHub-Hook-Installation-Target-Type: integration' \
  --header "X-GitHub-Hook-Installation-Target-ID: $GH_APP_ID" --header "X-Hub-Signature-256: $bad_sig" \
  --post-data '{}' http://api:8080/webhooks/github 2>&1 | grep 'HTTP/' | sed 's/^ *//' || true)"
echo "bad signature from Caddy's own address: $direct"
[[ "$direct" == *" 401 "* ]] || die "expected 401 from a separate (Caddy) bucket, got '$direct'"
"${DC[@]}" logs api worker caddy >"$TMP/gh.log" 2>&1 || die "could not read the logs"
if grep -qF -e "$GH_SECRET" -e "$GH_CLIENT_SECRET" -e 'PRIVATE KEY' "$TMP/gh.log"; then die "a GitHub secret reached a log"; fi
echo "startup check (throwaway App, not asserted): $(grep -o '"msg":"github app [^"]*"' "$TMP/gh.log" | sort | uniq -c | tr -s ' \n' ' ' || true)"
echo "GitHub App on: ok"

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
