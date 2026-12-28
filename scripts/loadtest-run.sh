#!/usr/bin/env bash
# Runs a throughput load test against a temporary API instance tuned for speed:
# rate limits off, larger DB pool, slow outbox polling (so the notification
# consumer does not compete with writes during the measured window), in-memory PSP.
#
# Usage: scripts/loadtest-run.sh [target_tps] [duration] [workers] [senders]
# Example: scripts/loadtest-run.sh 500 10s 64 50
#          scripts/loadtest-run.sh 1000 10s 128 100
set -euo pipefail

cd "$(dirname "$0")/.."

TPS=${1:-500}
DURATION=${2:-10s}
WORKERS=${3:-64}
SENDERS=${4:-50}
PORT=${PORT:-8090}
DATABASE_URL=${DATABASE_URL:-postgres://payments:payments@127.0.0.1:55432/payments?sslmode=disable}

go build -trimpath -o bin/server ./cmd/server

echo "starting temporary API on :$PORT (tuned for load; main server untouched) ..."
DATABASE_URL="$DATABASE_URL" \
PSP_PROVIDER=memory \
KYC_PROVIDER=fake \
APP_ENV=development \
LOG_LEVEL=warn \
HTTP_ADDR=":$PORT" \
MIGRATE_ON_START=true \
RECON_ENABLED=false \
METRICS_ENABLED=false \
TRACING_ENABLED=false \
USER_RATE_LIMIT_PER_SEC=0 \
USER_RATE_LIMIT_BURST=0 \
AUTH_RATE_LIMIT_PER_SEC=0 \
AUTH_RATE_LIMIT_BURST=0 \
DB_MAX_OPEN_CONNS=100 \
OUTBOX_POLL_INTERVAL=10s \
OUTBOX_BATCH_SIZE=1000 \
./bin/server >/tmp/payments-loadtest-server.log 2>&1 &
PID=$!
trap 'kill "$PID" 2>/dev/null || true' EXIT

for _ in $(seq 1 40); do
  if curl -s -o /dev/null "http://127.0.0.1:$PORT/healthz"; then
    break
  fi
  sleep 0.5
done

go run ./cmd/loadtest \
  -base "http://127.0.0.1:$PORT" \
  -tps "$TPS" \
  -duration "$DURATION" \
  -workers "$WORKERS" \
  -senders "$SENDERS" \
  -amount 1
