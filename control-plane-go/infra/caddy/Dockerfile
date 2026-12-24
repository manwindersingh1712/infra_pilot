# syntax=docker/dockerfile:1
# Caddy with the built cp-ui baked in (served for APP_HOST, see Caddyfile).
# Build context: cp-ui/ (docker-compose.prod.yml sets it; cp-ui/.dockerignore
# limits it to the sources). The Caddyfile is mounted at run time, so editing
# it needs only `docker compose restart caddy`, not a rebuild.

# Vite 7 needs Node ^20.19 or >=22.12.
FROM node:22.24.0-alpine AS ui
WORKDIR /ui
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY . .
# The API origin the UI calls, e.g. https://api.example.com. Vite inlines it.
ARG VITE_API_BASE
RUN test -n "$VITE_API_BASE" || { echo "VITE_API_BASE build arg is required" >&2; exit 1; }
RUN VITE_API_BASE="$VITE_API_BASE" npm run build

FROM caddy:2.11.9-alpine
COPY --from=ui /ui/dist /srv
