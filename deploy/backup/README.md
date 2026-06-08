# Backup and Restore Runbook

Novotron treats restore-tested backups as a launch gate. The worker records every
backup and restore-test run in `backup_runs`, alerts owners if the latest
successful backup is older than `BACKUP_MAX_AGE_HOURS`, and schedules a weekly
restore test through `backup.restore_test`.

## Local Verification

1. Start infrastructure and migrate:
   ```sh
   make up
   make migrate
   ```
2. Run a backup:
   ```sh
   make backup
   ```
3. Run the restore test:
   ```sh
   make restore-test
   ```

`make restore-test` creates a temporary Postgres container without publishing
host ports, dumps the configured `DATABASE_URL`, restores it, and runs
`scripts/restore-integrity-check.sql`.

## WAL-G Production Mode

Use `BACKUP_ENGINE=walg` for full backups plus WAL archiving. The backup runner
needs read access to `PGDATA` and these environment variables:

- `WALG_S3_PREFIX` for the primary MinIO target.
- `WALG_OFFSITE_S3_PREFIX` for the off-server target.
- `AWS_ENDPOINT`, `AWS_REGION`, `AWS_ACCESS_KEY_ID`, and `AWS_SECRET_ACCESS_KEY`.
- `AWS_S3_FORCE_PATH_STYLE=true` when MinIO is the S3-compatible endpoint.

Postgres must be configured with WAL archiving enabled:

```conf
wal_level = replica
archive_mode = on
archive_command = 'wal-g wal-push %p'
archive_timeout = 60s
```

Run an explicit full backup after enabling archiving:

```sh
BACKUP_ENGINE=walg ./scripts/backup-walg.sh
```

## Off-Server Replication

MinIO object data must replicate to a provider outside the primary VM account,
for example Backblaze B2, Cloudflare R2, or another S3-compatible bucket. Keep
the replication credentials in Docker secrets or a protected host env file.
Production deployments must set `BACKUP_DRY_RUN=false`,
`BACKUP_REQUIRE_OFFSITE=true`, and a non-placeholder `BACKUP_OFFSITE_TARGET`
before pilot traffic is accepted.

For `BACKUP_ENGINE=pg_dump`, the backup runner copies the dump and checksum to
`BACKUP_OFFSITE_TARGET` when `BACKUP_REQUIRE_OFFSITE=true`. If the target uses an
`s3://bucket/prefix` URL, set `OFFSITE_ENDPOINT`, `OFFSITE_ACCESS_KEY`,
`OFFSITE_SECRET_KEY`, and optionally `OFFSITE_ALIAS`.

Suggested MinIO replication setup with `mc`:

```sh
mc alias set primary "$MINIO_ENDPOINT" "$MINIO_ACCESS_KEY" "$MINIO_SECRET_KEY"
mc alias set offsite "$OFFSITE_ENDPOINT" "$OFFSITE_ACCESS_KEY" "$OFFSITE_SECRET_KEY"
mc mb --ignore-existing primary/novotron-prod
mc mb --ignore-existing offsite/novotron-prod
mc replicate add primary/novotron-prod --remote-bucket offsite/novotron-prod
```

Keep `deploy/backup/minio-replication.json` as the reviewed policy template for
production changes.

## Restore Evidence

A restore is considered green only when:

- the latest dump restores into a new database;
- row counts are readable for tenant, staff, bill, and event tables;
- bill totals, bill-line taxes, and paid-bill payments reconcile;
- the worker records a `RESTORE_TEST` run with status `SUCCEEDED`.

The weekly worker job provides ongoing evidence; the launch checklist must still
include the last manual `make restore-test` result before pilot onboarding.
