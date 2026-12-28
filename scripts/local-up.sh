#!/usr/bin/env bash
# Start the local stack for manual/Swagger testing:
#   - Postgres in a Podman container on :55432
#   - a mock Paystack on :9999
#   - the API on :8080, with the built-in Swagger UI at /docs
#
# Ctrl-C stops the API and the mock; the Postgres container is left running.
set -euo pipefail

cd "$(dirname "$0")/.."

CONTAINER=${CONTAINER:-payments-postgres-dev}
PG_PORT=${PG_PORT:-55432}
API_PORT=${API_PORT:-8080}
# Admin access is by user id. Register the admin user once, then rerun with
#   ADMIN_USER_IDS=usr_... scripts/local-up.sh
ADMIN_USER_IDS=${ADMIN_USER_IDS:-}

DATABASE_URL="postgres://payments:payments@127.0.0.1:${PG_PORT}/payments?sslmode=disable"

if ! podman inspect "$CONTAINER" >/dev/null 2>&1; then
  echo "starting postgres container on :${PG_PORT} ..."
  podman run -d --name "$CONTAINER" \
    -e POSTGRES_USER=payments -e POSTGRES_PASSWORD=payments -e POSTGRES_DB=payments \
    -p "${PG_PORT}:5432" postgres:16-alpine >/dev/null
else
  podman start "$CONTAINER" >/dev/null 2>&1 || true
fi

echo "waiting for postgres ..."
for _ in $(seq 1 30); do
  if podman exec "$CONTAINER" pg_isready -U payments -d payments >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

echo "applying migrations ..."
DATABASE_URL="$DATABASE_URL" go run ./cmd/migrate

echo "starting mock paystack on :9999 ..."
python3 scripts/mock-paystack.py &
MOCK_PID=$!
trap 'kill "$MOCK_PID" 2>/dev/null || true' EXIT

if [ -z "$ADMIN_USER_IDS" ]; then
  echo "note: ADMIN_USER_IDS is empty, so /v1/admin is disabled. Register an admin"
  echo "      user, then restart with ADMIN_USER_IDS=<its usr_ id>."
fi
echo "starting API on :${API_PORT} (Swagger UI: http://localhost:${API_PORT}/docs) ..."
DATABASE_URL="$DATABASE_URL" \
PAYSTACK_SECRET_KEY="sk_test_mock" \
PAYSTACK_BASE_URL="http://127.0.0.1:9999" \
KYC_PROVIDER=fake \
ADMIN_USER_IDS="$ADMIN_USER_IDS" \
APP_ENV=development \
LOG_LEVEL=info \
HTTP_ADDR=":${API_PORT}" \
MIGRATE_ON_START=true \
go run ./cmd/server