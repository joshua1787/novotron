#!/usr/bin/env sh
set -eu

log() {
  printf '%s\n' "$*" >&2
}

require_env() {
  name="$1"
  eval "value=\${$name:-}"
  if [ -z "$value" ]; then
    log "$name is required"
    exit 2
  fi
}

run_pg_dump() {
  require_env DATABASE_URL

  backup_dir="${BACKUP_LOCAL_DIR:-.cache/backups}"
  timestamp="$(date -u +%Y%m%dT%H%M%SZ)"
  mkdir -p "$backup_dir"

  dump_path="$backup_dir/novotron-${timestamp}.sql.gz"
  checksum_path="$dump_path.sha256"

  if command -v pg_dump >/dev/null 2>&1; then
    pg_dump --no-owner --no-privileges "$DATABASE_URL" | gzip -c > "$dump_path"
  elif command -v docker >/dev/null 2>&1; then
    dump_url="$DATABASE_URL"
    case "$dump_url" in
      *localhost*|*127.0.0.1*) dump_url="$(printf '%s' "$dump_url" | sed 's/@localhost:/@host.docker.internal:/g; s/@127\.0\.0\.1:/@host.docker.internal:/g')" ;;
    esac
    docker run --rm --add-host=host.docker.internal:host-gateway -e DATABASE_URL="$dump_url" postgres:16 \
      sh -c 'pg_dump --no-owner --no-privileges "$DATABASE_URL" | gzip -c' \
      > "$dump_path"
  else
    log "pg_dump or docker is required for BACKUP_ENGINE=pg_dump"
    exit 2
  fi

  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$dump_path" > "$checksum_path"
  else
    sha256sum "$dump_path" > "$checksum_path"
  fi

  if command -v mc >/dev/null 2>&1 && [ -n "${MINIO_ENDPOINT:-}" ] && [ -n "${MINIO_BUCKET:-}" ]; then
    require_env MINIO_ACCESS_KEY
    require_env MINIO_SECRET_KEY
    alias_name="${MINIO_ALIAS:-novotron-backup}"
    mc alias set "$alias_name" "$MINIO_ENDPOINT" "${MINIO_ACCESS_KEY:-}" "${MINIO_SECRET_KEY:-}" >/dev/null
    mc mb --ignore-existing "$alias_name/$MINIO_BUCKET" >/dev/null
    mc cp "$dump_path" "$checksum_path" "$alias_name/$MINIO_BUCKET/postgres/"
  fi

  if [ "${BACKUP_REQUIRE_OFFSITE:-false}" = "true" ] && [ -z "${BACKUP_OFFSITE_TARGET:-}" ]; then
    log "BACKUP_REQUIRE_OFFSITE=true but BACKUP_OFFSITE_TARGET is empty"
    exit 2
  fi

  printf 'backup_created=%s checksum=%s offsite_target=%s\n' "$dump_path" "$checksum_path" "${BACKUP_OFFSITE_TARGET:-}"
}

run_walg() {
  require_env PGDATA
  if ! command -v wal-g >/dev/null 2>&1; then
    log "wal-g is required for BACKUP_ENGINE=walg"
    exit 2
  fi
  if [ -z "${WALG_S3_PREFIX:-}" ]; then
    log "WALG_S3_PREFIX is required for BACKUP_ENGINE=walg"
    exit 2
  fi

  WALG_S3_PREFIX="$WALG_S3_PREFIX" wal-g backup-push "$PGDATA"

  if [ -n "${WALG_OFFSITE_S3_PREFIX:-}" ]; then
    WALG_S3_PREFIX="$WALG_OFFSITE_S3_PREFIX" wal-g backup-push "$PGDATA"
  elif [ "${BACKUP_REQUIRE_OFFSITE:-false}" = "true" ]; then
    log "BACKUP_REQUIRE_OFFSITE=true but WALG_OFFSITE_S3_PREFIX is empty"
    exit 2
  fi

  printf 'walg_backup_created primary=%s offsite=%s\n' "$WALG_S3_PREFIX" "${WALG_OFFSITE_S3_PREFIX:-}"
}

case "${BACKUP_ENGINE:-pg_dump}" in
  pg_dump)
    run_pg_dump
    ;;
  walg)
    run_walg
    ;;
  *)
    log "unsupported BACKUP_ENGINE=${BACKUP_ENGINE:-}"
    exit 2
    ;;
esac
