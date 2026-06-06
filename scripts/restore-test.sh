#!/usr/bin/env sh
set -eu

image="${RESTORE_TEST_IMAGE:-postgres:16}"
container="novotron-restore-test-$$"
tmp_dir="${TMPDIR:-/tmp}/novotron-restore-test-$$"
dump_path="$tmp_dir/source.sql"
check_sql="scripts/restore-integrity-check.sql"

cleanup() {
  if command -v docker >/dev/null 2>&1; then
    docker rm -f "$container" >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp_dir"
}
trap cleanup EXIT INT TERM

log() {
  printf '%s\n' "$*" >&2
}

if [ -z "${DATABASE_URL:-}" ]; then
  log "DATABASE_URL is required"
  exit 2
fi
if ! command -v docker >/dev/null 2>&1; then
  log "docker is required for restore-test"
  exit 2
fi
if [ ! -f "$check_sql" ]; then
  log "$check_sql is missing"
  exit 2
fi

mkdir -p "$tmp_dir"

dump_url="$DATABASE_URL"
case "$dump_url" in
  *localhost*|*127.0.0.1*) dump_url="$(printf '%s' "$dump_url" | sed 's/@localhost:/@host.docker.internal:/g; s/@127\.0\.0\.1:/@host.docker.internal:/g')" ;;
esac

if command -v pg_dump >/dev/null 2>&1; then
  pg_dump --no-owner --no-privileges "$DATABASE_URL" > "$dump_path"
else
  docker run --rm --add-host=host.docker.internal:host-gateway -e DATABASE_URL="$dump_url" "$image" \
    sh -c 'pg_dump --no-owner --no-privileges "$DATABASE_URL"' > "$dump_path"
fi

docker run -d --rm \
  --name "$container" \
  -e POSTGRES_PASSWORD=restore-test \
  -e POSTGRES_DB=novotron_restore \
  "$image" >/dev/null

attempts=0
ready_count=0
while [ "$ready_count" -lt 3 ]; do
  if docker exec "$container" psql -v ON_ERROR_STOP=1 -U postgres -d postgres -c "SELECT 1" >/dev/null 2>&1; then
    ready_count=$((ready_count + 1))
  else
    ready_count=0
  fi
  attempts=$((attempts + 1))
  if [ "$attempts" -gt 30 ]; then
    log "restore-test postgres did not become ready"
    exit 1
  fi
  sleep 1
done

if ! docker exec "$container" psql -v ON_ERROR_STOP=1 -U postgres -d postgres -tAc \
  "SELECT 1 FROM pg_database WHERE datname = 'novotron_restore'" | grep -q 1; then
  docker exec "$container" psql -v ON_ERROR_STOP=1 -U postgres -d postgres \
    -c "CREATE DATABASE novotron_restore" >/dev/null
fi
docker exec "$container" psql -v ON_ERROR_STOP=1 -U postgres -d postgres \
  -c "CREATE ROLE novotron_app LOGIN PASSWORD 'restore-test-app' NOBYPASSRLS" \
  -c "CREATE ROLE novotron_worker LOGIN PASSWORD 'restore-test-worker' NOBYPASSRLS" >/dev/null

docker cp "$dump_path" "$container:/tmp/source.sql"
docker cp "$check_sql" "$container:/tmp/restore-integrity-check.sql"

docker exec "$container" psql -v ON_ERROR_STOP=1 -U postgres -d novotron_restore -f /tmp/source.sql >/dev/null
docker exec "$container" psql -v ON_ERROR_STOP=1 -v known_bill_number="${NOVOTRON_RESTORE_BILL_NUMBER:-}" \
  -U postgres -d novotron_restore -f /tmp/restore-integrity-check.sql

printf 'restore_test=passed image=%s\n' "$image"
