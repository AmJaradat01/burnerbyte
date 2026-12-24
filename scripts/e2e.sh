#!/usr/bin/env bash
# Brings up a throwaway BurnerByte stack, runs the Playwright suite in e2e/
# against it, and tears the stack down again.
#
#   scripts/e2e.sh [run] [playwright args]   up, test, down (the default)
#   scripts/e2e.sh up                        bring the stack up and leave it
#   scripts/e2e.sh test [playwright args]    run the suite against a stack
#   scripts/e2e.sh down                      remove the stack and its data
#
# Two ways to run the stack, chosen with E2E_MODE:
#
#   compose (default)  docker-compose.yml as shipped plus
#                      e2e/docker-compose.e2e.yml, built from this checkout.
#                      Needs only Docker. This is what CI runs.
#   local              api and smtpd built with `go build`, the web app with a
#                      production `next build`, run on this machine; Postgres,
#                      Redis, MinIO and Mailpit in containers. Faster to iterate
#                      on. Needs Go, pnpm, Docker and the migrate CLI. Point
#                      E2E_DATABASE_URL (a database the suite may wipe) and/or
#                      E2E_REDIS_URL at servers you already run to skip those
#                      containers.
#
# Host ports (override any of them): web E2E_WEB_PORT=3300, API
# E2E_API_PORT=8380, inbound SMTP E2E_SMTP_PORT=2625, Mailpit HTTP
# E2E_MAILPIT_PORT=8325, Postgres E2E_PG_PORT=5732; local mode also uses
# E2E_MAILPIT_SMTP_PORT=1325, E2E_REDIS_PORT=6732 and E2E_MINIO_PORT=9300.
# E2E_KEEP=1 leaves the stack up after `run`. Playwright's browsers must be
# installed once: (cd e2e && pnpm exec playwright install chromium).
#
# Every run starts from an empty database: the suite begins with the setup
# wizard.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
E2E="$ROOT/e2e"
STATE="$E2E/.stack"
MODE="${E2E_MODE:-compose}"
PROJECT="${E2E_PROJECT:-bbe2e}"

WEB_PORT="${E2E_WEB_PORT:-3300}"
API_PORT="${E2E_API_PORT:-8380}"
SMTP_PORT="${E2E_SMTP_PORT:-2625}"
MAILPIT_PORT="${E2E_MAILPIT_PORT:-8325}"
PG_PORT="${E2E_PG_PORT:-5732}"
MAILPIT_SMTP_PORT="${E2E_MAILPIT_SMTP_PORT:-1325}"
REDIS_PORT="${E2E_REDIS_PORT:-6732}"
MINIO_PORT="${E2E_MINIO_PORT:-9300}"

# The image docker-compose.yml builds (deploy/minio/Dockerfile).
MINIO_IMAGE=burnerbyte-minio:2026-02-12-7aac2a2c.1
PG_PASSWORD=burnerbyte-e2e
MINIO_USER=bbe2e-root
MINIO_PASSWORD=bbe2e-root-secret
# The second storage provider the suite adds through the settings UI is a
# bucket of its own on the stack's MinIO, reached at a private address that
# only these Docker ranges allow (security.storage_allowed_cidrs). Loopback
# can never be allowed, and 10.0.0.0/8 stays refused for the SSRF tests.
STORAGE_CIDRS="172.16.0.0/12,192.168.0.0/16"
# The second bucket the suite moves stored files to (storage-migration.spec.ts).
ARCHIVE_BUCKET=burnerbyte-archive
ARCHIVE_USER=bbe2e-archive
ARCHIVE_PASSWORD=bbe2e-archive-secret

log() { printf '\033[1me2e:\033[0m %s\n' "$*" >&2; }
die() { log "$*"; exit 1; }

compose() {
  docker compose -p "$PROJECT" -f "$ROOT/docker-compose.yml" -f "$E2E/docker-compose.e2e.yml" "$@"
}

# The address the stack dials to reach the webhook receiver the suite runs on
# this machine: the Docker bridge gateway, which is this host as seen from a
# container, and an address of this host for processes on it.
webhook_host() {
  if [ -n "${E2E_WEBHOOK_HOST:-}" ]; then
    echo "$E2E_WEBHOOK_HOST"
    return
  fi
  local gw
  gw="$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null || true)"
  [ -n "$gw" ] || die "cannot find the Docker bridge gateway; set E2E_WEBHOOK_HOST to an internal address of this host"
  echo "$gw"
}

# A CA, and a certificate from it for the webhook receiver's address. The API
# and smtpd trust the CA (SSL_CERT_FILE); the receiver serves the certificate.
make_tls() {
  local dir="$STATE/tls" host="$1"
  mkdir -p "$dir"
  if [ -f "$dir/receiver.pem" ] && [ "$(cat "$dir/host" 2>/dev/null)" = "$host" ]; then
    return
  fi
  rm -f "${dir:?}"/*
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=BurnerByte e2e CA" \
    -keyout "$dir/ca-key.pem" -out "$dir/ca.pem" 2>/dev/null
  openssl req -newkey rsa:2048 -nodes -subj "/CN=$host" \
    -keyout "$dir/receiver-key.pem" -out "$dir/receiver.csr" 2>/dev/null
  printf 'subjectAltName=IP:%s\nextendedKeyUsage=serverAuth\n' "$host" > "$dir/ext.cnf"
  openssl x509 -req -in "$dir/receiver.csr" -CA "$dir/ca.pem" -CAkey "$dir/ca-key.pem" \
    -CAcreateserial -days 30 -extfile "$dir/ext.cnf" -out "$dir/receiver.pem" 2>/dev/null
  # Readable by the containers' unprivileged users; the CA key is not mounted
  # anywhere that matters and expires with the run.
  chmod 644 "$dir"/*.pem
  echo "$host" > "$dir/host"
}

wait_http() {
  local url="$1" what="$2" tries="${3:-180}"
  for _ in $(seq "$tries"); do
    if curl -fsS -o /dev/null --max-time 2 "$url" 2>/dev/null; then return 0; fi
    sleep 1
  done
  die "$what did not come up at $url"
}

wait_tcp() {
  local port="$1" what="$2"
  for _ in $(seq 120); do
    if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then return 0; fi
    sleep 1
  done
  die "$what did not open port $port"
}

# Everything the suite reads (e2e/fixtures/env.ts).
suite_env() {
  local host
  host="$(cat "$STATE/tls/host")"
  export E2E_WEB_URL="http://localhost:$WEB_PORT"
  export E2E_API_URL="http://localhost:$API_PORT/api/v1"
  export E2E_SMTP_HOST=127.0.0.1 E2E_SMTP_PORT="$SMTP_PORT"
  export E2E_MAILPIT_URL="http://localhost:$MAILPIT_PORT"
  export E2E_WEBHOOK_HOST="$host"
  export E2E_WEBHOOK_TLS_CERT="$STATE/tls/receiver.pem" E2E_WEBHOOK_TLS_KEY="$STATE/tls/receiver-key.pem"
  export E2E_STORAGE_ACCESS_KEY="$MINIO_USER" E2E_STORAGE_SECRET_KEY="$MINIO_PASSWORD"
  export E2E_ARCHIVE_BUCKET="$ARCHIVE_BUCKET"
  if [ "$MODE" = compose ]; then
    # The bundled MinIO as the API reaches it, with the archive bucket's user.
    export E2E_ARCHIVE_ENDPOINT=minio:9000 E2E_ARCHIVE_ACCESS_KEY="$ARCHIVE_USER" E2E_ARCHIVE_SECRET_KEY="$ARCHIVE_PASSWORD"
    export E2E_MAILER_HOST=mailpit E2E_MAILER_PORT=1025
    export E2E_STORAGE_ENDPOINT=minio:9000
    export E2E_DATABASE_URL="postgres://burnerbyte:$PG_PASSWORD@127.0.0.1:$PG_PORT/burnerbyte?sslmode=disable"
  else
    export E2E_ARCHIVE_ENDPOINT="127.0.0.1:$MINIO_PORT" E2E_ARCHIVE_ACCESS_KEY="$MINIO_USER" E2E_ARCHIVE_SECRET_KEY="$MINIO_PASSWORD"
    export E2E_MAILER_HOST=127.0.0.1 E2E_MAILER_PORT="$MAILPIT_SMTP_PORT"
    E2E_STORAGE_ENDPOINT="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$PROJECT-minio"):9000"
    export E2E_STORAGE_ENDPOINT
    E2E_DATABASE_URL="$(cat "$STATE/database_url")"
    export E2E_DATABASE_URL
  fi
  export NO_PROXY="localhost,127.0.0.1,$host${NO_PROXY:+,$NO_PROXY}" no_proxy="localhost,127.0.0.1,$host${no_proxy:+,$no_proxy}"
}

# ── compose mode ──

compose_env() {
  export API_PORT FRONTEND_PORT="$WEB_PORT" SMTPD_PORT="$SMTP_PORT"
  export POSTGRES_PASSWORD="$PG_PASSWORD"
  export E2E_PG_PORT="$PG_PORT" E2E_MAILPIT_PORT="$MAILPIT_PORT"
  export E2E_DIR="$E2E" E2E_TLS_DIR="$STATE/tls" E2E_WEBHOOK_HOST
  export E2E_STORAGE_ALLOWED_CIDRS="$STORAGE_CIDRS"
  # Root credentials the suite's second provider signs in with.
  export MINIO_ROOT_USER="$MINIO_USER" MINIO_ROOT_PASSWORD="$MINIO_PASSWORD"
  export E2E_ARCHIVE_BUCKET="$ARCHIVE_BUCKET" E2E_ARCHIVE_ACCESS_KEY="$ARCHIVE_USER" E2E_ARCHIVE_SECRET_KEY="$ARCHIVE_PASSWORD"
  E2E_WEBHOOK_HOST="$(cat "$STATE/tls/host")"
}

compose_up() {
  compose_env
  log "building and starting the compose stack (project $PROJECT)"
  compose up -d --build
  wait_http "http://localhost:$API_PORT/readyz" "the API"
  wait_tcp "$SMTP_PORT" "smtpd"
  wait_http "http://localhost:$MAILPIT_PORT/readyz" "Mailpit"
  wait_http "http://localhost:$WEB_PORT/login" "the web app"
}

compose_down() {
  compose_env
  mkdir -p "$STATE/logs"
  compose logs --no-color --timestamps > "$STATE/logs/compose.log" 2>&1 || true
  compose down -v --remove-orphans
}

# ── local mode ──

local_container() {
  local name="$PROJECT-$1"
  shift
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" "$@" >/dev/null
}

local_up() {
  command -v go >/dev/null || die "local mode needs Go"
  command -v pnpm >/dev/null || die "local mode needs pnpm"
  command -v migrate >/dev/null || die "local mode needs the migrate CLI (github.com/golang-migrate/migrate)"
  local_down # whatever an earlier `up` left running
  mkdir -p "$STATE/bin" "$STATE/logs" "$STATE/spool"

  local db="${E2E_DATABASE_URL:-}" redis="${E2E_REDIS_URL:-}"
  if [ -z "$db" ]; then
    local_container postgres -e POSTGRES_USER=burnerbyte -e POSTGRES_PASSWORD="$PG_PASSWORD" -e POSTGRES_DB=burnerbyte \
      -p "127.0.0.1:$PG_PORT:5432" postgres:19-alpine
    db="postgres://burnerbyte:$PG_PASSWORD@127.0.0.1:$PG_PORT/burnerbyte?sslmode=disable"
    for _ in $(seq 60); do docker exec "$PROJECT-postgres" pg_isready -h 127.0.0.1 -U burnerbyte >/dev/null 2>&1 && break; sleep 1; done
  fi
  if [ -z "$redis" ]; then
    local_container redis -p "127.0.0.1:$REDIS_PORT:6379" redis:8-alpine redis-server --save ''
    redis="redis://127.0.0.1:$REDIS_PORT/0"
  fi
  # Throwaway data in memory: nothing is kept, and MinIO's free-space check
  # does not depend on the host disk.
  if ! docker image inspect "$MINIO_IMAGE" >/dev/null 2>&1; then
    log "building $MINIO_IMAGE from source (once)"
    docker build -q -t "$MINIO_IMAGE" "$ROOT/deploy/minio" >/dev/null
  fi
  local_container minio -e MINIO_ROOT_USER="$MINIO_USER" -e MINIO_ROOT_PASSWORD="$MINIO_PASSWORD" \
    --tmpfs /data:size=512m -p "127.0.0.1:$MINIO_PORT:9000" --entrypoint sh "$MINIO_IMAGE" \
    -c "mkdir -p /data/burnerbyte /data/$ARCHIVE_BUCKET && exec minio server /data"
  local_container mailpit -e MP_SMTP_AUTH_ACCEPT_ANY=1 -e MP_SMTP_AUTH_ALLOW_INSECURE=1 \
    -p "127.0.0.1:$MAILPIT_PORT:8025" -p "127.0.0.1:$MAILPIT_SMTP_PORT:1025" \
    axllent/mailpit:v1.35.1@sha256:1f1a10999bb1ff72519f4d2693b1e08d878dd90f3beeb6abb5ecf1889f960721
  echo "$db" > "$STATE/database_url"

  log "resetting the database and Redis"
  migrate -database "$db" -path "$ROOT/migrations" drop -f >/dev/null 2>&1
  migrate -database "$db" -path "$ROOT/migrations" up >/dev/null 2>&1
  if [ -n "${E2E_REDIS_URL:-}" ]; then
    command -v redis-cli >/dev/null || die "E2E_REDIS_URL needs redis-cli to empty it"
    redis-cli -u "$redis" flushall >/dev/null
  fi

  log "building api and smtpd"
  (cd "$ROOT" && go build -o "$STATE/bin/api" ./cmd/api && go build -o "$STATE/bin/smtpd" ./cmd/smtpd)

  log "building the web app"
  (
    cd "$ROOT/web"
    [ -d node_modules ] || pnpm install --frozen-lockfile
    NEXT_PUBLIC_API_URL="http://localhost:$API_PORT/api/v1" \
      NEXT_PUBLIC_WS_URL="ws://localhost:$API_PORT/api/v1/ws" \
      NEXT_PUBLIC_SITE_URL="http://localhost:$WEB_PORT" \
      pnpm exec next build > "$STATE/logs/web-build.log" 2>&1 || { tail -50 "$STATE/logs/web-build.log" >&2; exit 1; }
  )

  local host
  host="$(cat "$STATE/tls/host")"
  wait_http "http://localhost:$MINIO_PORT/minio/health/ready" "MinIO" 60
  (
    export DATABASE_URL="$db" REDIS_URL="$redis"
    JWT_SECRET="e2e-$(od -An -v -tx1 -N24 /dev/urandom | tr -d ' \n')"
    ENCRYPTION_KEY="$(od -An -v -tx1 -N32 /dev/urandom | tr -d ' \n')"
    export JWT_SECRET ENCRYPTION_KEY
    export API_PORT API_BASE_URL="http://localhost:$API_PORT" FRONTEND_URL="http://localhost:$WEB_PORT"
    export BB_CORS_ALLOWED_ORIGINS="http://localhost:$WEB_PORT"
    export BB_SMTP_LISTEN="127.0.0.1:$SMTP_PORT" BB_SMTP_SPOOL_DIR="$STATE/spool"
    export BB_MINIO_ENDPOINT="127.0.0.1:$MINIO_PORT" BB_MINIO_ACCESS_KEY="$MINIO_USER" BB_MINIO_SECRET_KEY="$MINIO_PASSWORD"
    export BB_MINIO_BUCKET=burnerbyte BB_MINIO_USE_SSL=false
    # The settings the compose overlay gives the containers.
    set -a
    # shellcheck source=e2e/stack.env
    . "$E2E/stack.env"
    set +a
    export BB_SECURITY_WEBHOOK_ALLOWED_CIDRS="$host/32" SSL_CERT_FILE="$STATE/tls/ca.pem"
    export BB_SECURITY_STORAGE_ALLOWED_CIDRS="$STORAGE_CIDRS"
    cd "$STATE"
    nohup "$STATE/bin/api" > "$STATE/logs/api.log" 2>&1 & echo $! > "$STATE/api.pid"
    nohup "$STATE/bin/smtpd" > "$STATE/logs/smtpd.log" 2>&1 & echo $! > "$STATE/smtpd.pid"
  )
  (
    cd "$ROOT/web"
    setsid nohup pnpm exec next start -p "$WEB_PORT" > "$STATE/logs/web.log" 2>&1 & echo $! > "$STATE/web.pid"
  )
  wait_http "http://localhost:$API_PORT/readyz" "the API" 60
  wait_tcp "$SMTP_PORT" "smtpd"
  wait_http "http://localhost:$MAILPIT_PORT/readyz" "Mailpit" 60
  wait_http "http://localhost:$WEB_PORT/login" "the web app" 60
}

local_down() {
  for p in api smtpd; do
    [ -f "$STATE/$p.pid" ] && kill "$(cat "$STATE/$p.pid")" 2>/dev/null || true
    rm -f "$STATE/$p.pid"
  done
  if [ -f "$STATE/web.pid" ]; then
    # next start runs in its own process group (setsid); stop all of it.
    kill -- "-$(cat "$STATE/web.pid")" 2>/dev/null || true
    rm -f "$STATE/web.pid"
  fi
  for c in postgres redis minio mailpit; do docker rm -f "$PROJECT-$c" >/dev/null 2>&1 || true; done
  rm -rf "$STATE/spool"
}

# ── commands ──

up() {
  mkdir -p "$STATE"
  make_tls "$(webhook_host)"
  rm -rf "$E2E/.auth"
  case "$MODE" in
    compose) compose_up ;;
    local) local_up ;;
    *) die "unknown E2E_MODE $MODE (compose or local)" ;;
  esac
  log "stack is up: web http://localhost:$WEB_PORT, API http://localhost:$API_PORT"
}

down() {
  case "$MODE" in
    compose) [ -d "$STATE/tls" ] && compose_down ;;
    local) local_down ;;
  esac
  rm -rf "$E2E/.auth"
  log "stack removed"
}

suite() {
  suite_env
  cd "$E2E"
  [ -d node_modules ] || pnpm install --frozen-lockfile
  pnpm exec playwright test "$@"
}

cmd="${1:-run}"
[ $# -gt 0 ] && shift
case "$cmd" in
  up) up ;;
  down) down ;;
  test) suite "$@" ;;
  run)
    status=0
    up || status=$?
    if [ "$status" -eq 0 ]; then
      suite "$@" || status=$?
    fi
    if [ "${E2E_KEEP:-}" = 1 ]; then
      log "E2E_KEEP=1: leaving the stack up; scripts/e2e.sh down removes it"
    else
      down || true
    fi
    exit "$status"
    ;;
  *) die "usage: scripts/e2e.sh [run|up|test|down] [playwright args]" ;;
esac
