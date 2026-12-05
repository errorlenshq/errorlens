#!/usr/bin/env bash
# Install or update ErrorLens on the shared server.
#
#   ./deploy/server/deploy.sh <ssh-host>            # pull the published image
#   ./deploy/server/deploy.sh <ssh-host> --local    # build here, copy over SSH
#
# --local needs no registry access on the server: the image is built for
# linux/amd64 on this machine and streamed with `docker save | docker load`.
#
# Creates /srv/errorlens, generates secrets once (they never leave the server),
# starts the stack, installs the Caddy route and restarts the edge Caddy only if
# the route changed.
set -euo pipefail
HOST=${1:?usage: deploy.sh <ssh-host> [--local]}
MODE=${2:-}
DIR=$(cd "$(dirname "$0")" && pwd)
# Site-specific settings, kept out of git: deploy/server/.deploy.env
[ -f "$DIR/.deploy.env" ] && . "$DIR/.deploy.env"
EDGE_CADDY=${EDGE_CADDY:?set EDGE_CADDY (the edge Caddy container) in deploy/server/.deploy.env}
EDGE_CONFIG=${EDGE_CONFIG:?set EDGE_CONFIG (host dir the edge Caddy imports *.caddy from)}
EDGE_NETWORK=${EDGE_NETWORK:?set EDGE_NETWORK (the docker network the edge Caddy is on)}
ROOT=$(cd "$DIR/../.." && pwd)

IMAGE=${ERRORLENS_IMAGE:-errorlens/errorlens:latest}
PULL=always
if [ "$MODE" = "--local" ]; then
  REV=$(git -C "$ROOT" rev-parse --short HEAD)
  IMAGE="errorlens-local:$REV"
  PULL=never
  docker buildx build --platform linux/amd64 -f "$ROOT/deploy/Dockerfile" \
    --build-arg VERSION="$REV" --build-arg COMMIT="$REV" -t "$IMAGE" --load "$ROOT"
  docker save "$IMAGE" | gzip -1 | ssh "$HOST" 'gunzip | docker load'
fi

# The website and admin panel: built here, streamed over SSH like the server image.
SITE_REV=$(git -C "$ROOT" rev-parse --short HEAD)
SITE_IMAGE="errorlens-site:$SITE_REV"
docker buildx build --platform linux/amd64 -t "$SITE_IMAGE" --load "$ROOT/site"
docker save "$SITE_IMAGE" | gzip -1 | ssh "$HOST" 'gunzip | docker load'

ssh "$HOST" 'mkdir -p /srv/errorlens && chmod 700 /srv/errorlens && rm -rf /srv/errorlens/site /srv/errorlens/site.Caddyfile'
scp -q "$DIR/docker-compose.yml" "$HOST:/srv/errorlens/docker-compose.yml"
scp -q "$DIR/errorlens.caddy" "$HOST:/srv/errorlens/errorlens.caddy"
ssh "$HOST" EDGE_NETWORK="$EDGE_NETWORK" IMAGE="$IMAGE" SITE_IMAGE="$SITE_IMAGE" PULL="$PULL" EDGE_CADDY="$EDGE_CADDY" EDGE_CONFIG="$EDGE_CONFIG" 'bash -s' <<'REMOTE'
set -euo pipefail
cd /srv/errorlens
if [ ! -f .env ]; then
  umask 077
  {
    echo "POSTGRES_PASSWORD=$(openssl rand -hex 24)"
    echo "ERRORLENS_ENCRYPTION_KEY=$(openssl rand -base64 32)"
    echo "ERRORLENS_PUBLIC_URL=https://errorlens.io"
  } > .env
  echo "created /srv/errorlens/.env (back up ERRORLENS_ENCRYPTION_KEY)"
fi
# Record which image runs, so a plain `docker compose up -d` keeps it.
grep -vE '^(ERRORLENS_IMAGE|SITE_IMAGE|EDGE_NETWORK)=' .env > .env.tmp || true
echo "ERRORLENS_IMAGE=$IMAGE" >> .env.tmp
echo "SITE_IMAGE=$SITE_IMAGE" >> .env.tmp
# The admin panel's secret path and key: generated once, never leave the server (see admin.txt).
if ! grep -q '^ADMIN_PATH=' .env.tmp; then
  echo "ADMIN_PATH=ops-$(openssl rand -hex 12)" >> .env.tmp
  echo "ADMIN_SECRET=$(openssl rand -hex 32)" >> .env.tmp
fi
echo "EDGE_NETWORK=$EDGE_NETWORK" >> .env.tmp
mv .env.tmp .env && chmod 600 .env
docker compose up -d --pull "$PULL" errorlens-db errorlens
docker compose up -d --pull never errorlens-site
for i in $(seq 1 30); do
  docker exec errorlens /usr/local/bin/errorlens version >/dev/null 2>&1 && break; sleep 2
done
if ! cmp -s errorlens.caddy "$EDGE_CONFIG/errorlens.caddy"; then
  # The edge Caddy serves other sites too: never restart it with a config
  # that doesn't validate.
  EDGE_FILE=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/etc/caddy/Caddyfile"}}{{.Source}}{{end}}{{end}}' "$EDGE_CADDY")
  T=$(mktemp -d)
  cp -a "$EDGE_CONFIG/." "$T/" && cp errorlens.caddy "$T/errorlens.caddy"
  if ! docker run --rm -v "$EDGE_FILE:/etc/caddy/Caddyfile:ro" -v "$T:/config:ro" caddy:2-alpine \
      caddy validate --config /etc/caddy/Caddyfile >"$T.log" 2>&1; then
    tail -5 "$T.log"; rm -rf "$T" "$T.log"
    echo "edge config does not validate; route NOT installed" >&2
    exit 1
  fi
  rm -rf "$T" "$T.log"
  cp errorlens.caddy "$EDGE_CONFIG/errorlens.caddy"
  docker restart "$EDGE_CADDY" >/dev/null
  echo "route installed; restarted $EDGE_CADDY"
fi
docker compose ps
echo "admin panel: https://errorlens.io/$(grep '^ADMIN_PATH=' .env | cut -d= -f2)/  (create an account: docker exec -it errorlens-site node scripts/admin-account.ts create you@example.com)"
REMOTE
