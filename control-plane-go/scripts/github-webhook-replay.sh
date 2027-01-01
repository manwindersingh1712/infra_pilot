#!/usr/bin/env bash
# Signs a webhook payload and sends it to the local API as a new delivery
# (runbook github-app.md, CTO-6).
#
#   read -rs GITHUB_WEBHOOK_SECRET && export GITHUB_WEBHOOK_SECRET
#   export GITHUB_APP_ID=<the App id the API runs with>
#   scripts/github-webhook-replay.sh <payload.json> [--event push]
#
# Both come from the environment only. The secret is never printed, and this
# script never reads .env. The App id goes into the hook target headers GitHub
# sends; the API answers 404 when they do not name its App.
set -euo pipefail

usage() {
  echo "usage: $0 <payload.json> [--event push|installation|installation_repositories|ping]" >&2
  exit 2
}

fixture="" event="push"
while [ $# -gt 0 ]; do
  case "$1" in
    --event)
      [ $# -ge 2 ] || usage
      event="$2"
      shift 2
      ;;
    -*) usage ;;
    *)
      [ -z "$fixture" ] || usage
      fixture="$1"
      shift
      ;;
  esac
done
[ -n "$fixture" ] || usage
[[ "$event" =~ ^[a-z_]+$ ]] || usage
if [ ! -f "$fixture" ]; then
  echo "no such file: $fixture" >&2
  exit 2
fi
if [ -z "${GITHUB_WEBHOOK_SECRET:-}" ]; then
  echo "GITHUB_WEBHOOK_SECRET is not set; export it first (never put it on the command line)" >&2
  exit 2
fi
if [[ ! "${GITHUB_APP_ID:-}" =~ ^[0-9]+$ ]]; then
  echo "GITHUB_APP_ID is not set to a number; export the App id the API runs with" >&2
  exit 2
fi

signature=$(openssl dgst -sha256 -hmac "$GITHUB_WEBHOOK_SECRET" <"$fixture" | awk '{print $NF}')
delivery=$(uuidgen | tr '[:upper:]' '[:lower:]') # the API takes lower case only
echo "delivery $delivery ($event)"
curl --silent --show-error --noproxy '*' --max-time 40 \
  --write-out '\nHTTP %{http_code}\n' \
  -H 'Content-Type: application/json' \
  -H "X-GitHub-Event: $event" \
  -H "X-GitHub-Delivery: $delivery" \
  -H 'X-GitHub-Hook-Installation-Target-Type: integration' \
  -H "X-GitHub-Hook-Installation-Target-ID: $GITHUB_APP_ID" \
  -H "X-Hub-Signature-256: sha256=$signature" \
  --data-binary "@$fixture" \
  http://127.0.0.1:8080/webhooks/github
