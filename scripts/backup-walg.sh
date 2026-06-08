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

require_non_placeholder() {
  name="$1"
  value="$2"
  if [ -z "$value" ]; then
    log "$name is required"
    exit 2
  fi
  case "$value" in
    *replace-with*)
      log "$name must be a non-placeholder offsite target"
      exit 2
      ;;
  esac
}

join_path() {
  base="$(printf '%s' "$1" | sed 's:/*$::')"
  suffix="$(printf '%s' "$2" | sed 's:^/*::')"
  printf '%s/%s' "$base" "$suffix"
}

minio_client() {
  if command -v mc >/dev/null 2>&1; then
    command -v mc
    return 0
  fi
  if command -v mcli >/dev/null 2>&1; then
    command -v mcli
    return 0
  fi
  return 1
}

validate_pg_dump_offsite() {
  if [ "${BACKUP_REQUIRE_OFFSITE:-false}" != "true" ]; then
    return 0
  fi

  require_non_placeholder BACKUP_OFFSITE_TARGET "${BACKUP_OFFSITE_TARGET:-}"
  if ! minio_client >/dev/null 2>&1; then
    log "mc or mcli is required when BACKUP_REQUIRE_OFFSITE=true"
    exit 2
  fi
  case "${BACKUP_OFFSITE_TARGET:-}" in
    s3://*)
      require_env OFFSITE_ENDPOINT
      require_env OFFSITE_ACCESS_KEY
      require_env OFFSITE_SECRET_KEY
      ;;
  esac
}

offsite_destination() {
  target="$1"
  case "$target" in
    s3://*)
      mc_bin="$(minio_client)"
      alias_name="${OFFSITE_ALIAS:-novotron-offsite}"
      bucket_path="${target#s3://}"
      bucket="${bucket_path%%/*}"
      prefix=""
      if [ "$bucket_path" != "$bucket" ]; then
        prefix="${bucket_path#*/}"
      fi
      "$mc_bin" alias set "$alias_name" "$OFFSITE_ENDPOINT" "$OFFSITE_ACCESS_KEY" "$OFFSITE_SECRET_KEY" >/dev/null
      "$mc_bin" mb --ignore-existing "$alias_name/$bucket" >/dev/null
      destination="$alias_name/$bucket"
      if [ -n "$prefix" ]; then
        destination="$(join_path "$destination" "$prefix")"
      fi
      printf '%s' "$destination"
      ;;
    *)
      printf '%s' "$target"
      ;;
  esac
}

copy_pg_dump_offsite() {
  dump_path="$1"
  checksum_path="$2"
  if [ "${BACKUP_REQUIRE_OFFSITE:-false}" != "true" ]; then
    return 0
  fi

  destination="$(offsite_destination "$BACKUP_OFFSITE_TARGET")"
  postgres_destination="$(join_path "$destination" postgres)"
  mc_bin="$(minio_client)"
  "$mc_bin" cp "$dump_path" "$checksum_path" "$postgres_destination/"
}

run_pg_dump() {
  require_env DATABASE_URL
  validate_pg_dump_offsite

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

  if mc_bin="$(minio_client)" && [ -n "${MINIO_ENDPOINT:-}" ] && [ -n "${MINIO_BUCKET:-}" ]; then
    require_env MINIO_ACCESS_KEY
    require_env MINIO_SECRET_KEY
    alias_name="${MINIO_ALIAS:-novotron-backup}"
    "$mc_bin" alias set "$alias_name" "$MINIO_ENDPOINT" "${MINIO_ACCESS_KEY:-}" "${MINIO_SECRET_KEY:-}" >/dev/null
    "$mc_bin" mb --ignore-existing "$alias_name/$MINIO_BUCKET" >/dev/null
    "$mc_bin" cp "$dump_path" "$checksum_path" "$alias_name/$MINIO_BUCKET/postgres/"
  fi

  if [ "${BACKUP_REQUIRE_OFFSITE:-false}" = "true" ] && [ -z "${BACKUP_OFFSITE_TARGET:-}" ]; then
    log "BACKUP_REQUIRE_OFFSITE=true but BACKUP_OFFSITE_TARGET is empty"
    exit 2
  fi
  copy_pg_dump_offsite "$dump_path" "$checksum_path"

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
    require_non_placeholder WALG_OFFSITE_S3_PREFIX "$WALG_OFFSITE_S3_PREFIX"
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
