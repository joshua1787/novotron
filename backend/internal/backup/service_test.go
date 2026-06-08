package backup

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
	"novotron/backend/internal/notifications"
)

const (
	backupTestOrg    = "24000000-0000-0000-0000-000000000001"
	backupTestOutlet = "24000000-0000-0000-0000-000000000101"
)

func TestShellCommandRunnerCapturesOutputAndExitCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result, err := shellCommandRunner(ctx, "printf backup-ok")
	if err != nil {
		t.Fatalf("shellCommandRunner success: %v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", result.ExitCode)
	}
	if result.Output != "backup-ok" {
		t.Fatalf("Output = %q, want backup-ok", result.Output)
	}

	result, err = shellCommandRunner(ctx, "printf backup-failed; exit 7")
	if err == nil {
		t.Fatal("shellCommandRunner accepted failing command")
	}
	if result.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7", result.ExitCode)
	}
	if result.Output != "backup-failed" {
		t.Fatalf("Output = %q, want backup-failed", result.Output)
	}
}

func TestRunBackupDryRunRecordsSuccessfulRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	adminPool := openBackupAdminPool(t, ctx)
	defer adminPool.Close()
	requireBackupSchema(t, ctx, adminPool)
	appDB := openBackupAppDB(t, ctx)
	defer appDB.Close()
	cleanupBackupRuns(t, ctx, adminPool)
	defer cleanupBackupRuns(t, ctx, adminPool)

	service := NewService(appDB, config.BackupConfig{
		DryRun:        true,
		MaxAgeHours:   24,
		OffsiteTarget: "s3://offsite/novotron",
	}, nil)
	service.now = fixedBackupNow

	result, err := service.RunBackup(ctx, map[string]any{"date": "2035-06-14"})
	if err != nil {
		t.Fatalf("RunBackup dry-run: %v", err)
	}
	if result.Status != statusSucceeded {
		t.Fatalf("Status = %q, want %q", result.Status, statusSucceeded)
	}

	var count int
	var dryRun bool
	if err := adminPool.QueryRow(ctx, `
		SELECT count(*)::int, bool_or((metadata->>'dry_run')::boolean)
		FROM backup_runs
		WHERE run_type = 'BACKUP'
		  AND status = 'SUCCEEDED'
		  AND target_offsite = 's3://offsite/novotron'
	`).Scan(&count, &dryRun); err != nil {
		t.Fatalf("load backup run: %v", err)
	}
	if count != 1 || !dryRun {
		t.Fatalf("count=%d dry_run=%v, want one dry-run success", count, dryRun)
	}
}

func TestCheckStalenessCreatesBackupAlert(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	adminPool := openBackupAdminPool(t, ctx)
	defer adminPool.Close()
	requireBackupSchema(t, ctx, adminPool)
	appDB := openBackupAppDB(t, ctx)
	defer appDB.Close()
	cleanupBackupAlertFixture(t, ctx, adminPool)
	cleanupBackupRuns(t, ctx, adminPool)
	seedBackupAlertFixture(t, ctx, adminPool)
	defer cleanupBackupAlertFixture(t, ctx, adminPool)
	defer cleanupBackupRuns(t, ctx, adminPool)

	service := NewService(appDB, config.BackupConfig{
		DryRun:        true,
		MaxAgeHours:   24,
		OffsiteTarget: "s3://offsite/novotron",
	}, notifications.NewService(appDB, notifications.Config{NtfyTopic: "backup-test"}, nil))
	service.now = fixedBackupNow

	result, err := service.CheckStaleness(ctx, fixedBackupNow())
	if err != nil {
		t.Fatalf("CheckStaleness: %v", err)
	}
	if !result.Stale {
		t.Fatal("Stale = false, want true")
	}

	var alerts int
	var deliveries int
	if err := adminPool.QueryRow(ctx, `
		SELECT count(*)::int
		FROM alerts
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND rule_key = $3
	`, backupTestOrg, backupTestOutlet, RuleKey).Scan(&alerts); err != nil {
		t.Fatalf("count backup stale alerts: %v", err)
	}
	if err := adminPool.QueryRow(ctx, `
		SELECT count(*)::int
		FROM notification_deliveries
		WHERE org_id = $1
		  AND kind = 'ALERT'
	`, backupTestOrg).Scan(&deliveries); err != nil {
		t.Fatalf("count backup stale deliveries: %v", err)
	}
	if alerts != 1 || deliveries != 1 {
		t.Fatalf("alerts=%d deliveries=%d, want one alert and delivery", alerts, deliveries)
	}
}

func TestAlertTargetSkipsDeletedFixture(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	adminPool := openBackupAdminPool(t, ctx)
	defer adminPool.Close()
	requireBackupSchema(t, ctx, adminPool)
	appDB := openBackupAppDB(t, ctx)
	defer appDB.Close()
	cleanupBackupAlertFixture(t, ctx, adminPool)
	defer cleanupBackupAlertFixture(t, ctx, adminPool)

	service := NewService(appDB, config.BackupConfig{
		DryRun:        true,
		MaxAgeHours:   24,
		OffsiteTarget: "s3://offsite/novotron",
	}, notifications.NewService(appDB, notifications.Config{NtfyTopic: "backup-test"}, nil))
	service.now = fixedBackupNow

	created, err := service.alertTarget(ctx, alertTarget{
		OrgID:      backupTestOrg,
		OutletID:   backupTestOutlet,
		OutletName: "deleted outlet",
	}, nil, fixedBackupNow(), service.config)
	if err != nil {
		t.Fatalf("alertTarget deleted fixture: %v", err)
	}
	if created {
		t.Fatal("created = true, want missing target skipped")
	}
}

func TestRunRestoreTestRecordsFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	adminPool := openBackupAdminPool(t, ctx)
	defer adminPool.Close()
	requireBackupSchema(t, ctx, adminPool)
	appDB := openBackupAppDB(t, ctx)
	defer appDB.Close()
	cleanupBackupRuns(t, ctx, adminPool)
	defer cleanupBackupRuns(t, ctx, adminPool)

	service := NewService(appDB, config.BackupConfig{
		RestoreTestCommand: "printf restore-failed; exit 2",
		MaxAgeHours:        24,
	}, nil)
	service.now = fixedBackupNow

	_, err := service.RunRestoreTest(ctx, nil)
	if err == nil {
		t.Fatal("RunRestoreTest accepted failing command")
	}

	var status string
	var output string
	if err := adminPool.QueryRow(ctx, `
		SELECT status, metadata->>'output'
		FROM backup_runs
		WHERE run_type = 'RESTORE_TEST'
		ORDER BY started_at DESC
		LIMIT 1
	`).Scan(&status, &output); err != nil {
		t.Fatalf("load restore-test run: %v", err)
	}
	if status != statusFailed {
		t.Fatalf("status = %q, want %q", status, statusFailed)
	}
	if !strings.Contains(output, "restore-failed") {
		t.Fatalf("output = %q, want restore-failed", output)
	}
}

func openBackupAdminPool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open admin pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping admin pool: %v", err)
	}
	return pool
}

func openBackupAppDB(t *testing.T, ctx context.Context) *db.DB {
	t.Helper()

	dsn := os.Getenv("APP_DATABASE_URL")
	if dsn == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}
	appDB, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open app db: %v", err)
	}
	return appDB
}

func requireBackupSchema(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	var migrated bool
	if err := pool.QueryRow(ctx, `
		SELECT to_regclass('public.backup_runs') IS NOT NULL
		  AND to_regprocedure('public.backup_alert_targets()') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check backup migration state: %v", err)
	}
	if !migrated {
		t.Skip("backup schema is not migrated")
	}
}

func seedBackupAlertFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Backup Test Org', '29ABCDE1234F1Z5')
	`, backupTestOrg); err != nil {
		t.Fatalf("insert backup test org: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Backup Test Outlet', 'Backup Street', '29ABCDE1234F1Z5', 'KA')
	`, backupTestOutlet, backupTestOrg); err != nil {
		t.Fatalf("insert backup test outlet: %v", err)
	}
}

func cleanupBackupAlertFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		DELETE FROM notification_deliveries
		WHERE org_id = $1
	`, backupTestOrg); err != nil && !isUndefinedTable(err) {
		t.Fatalf("delete backup notification deliveries: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		DELETE FROM job_dead_letters
		WHERE org_id = $1
		   OR job_id IN (SELECT id FROM jobs WHERE org_id = $1)
	`, backupTestOrg); err != nil && !isUndefinedTable(err) {
		t.Fatalf("delete backup job dead letters: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		DELETE FROM outbox_dispatches
		WHERE org_id = $1
		   OR job_id IN (SELECT id FROM jobs WHERE org_id = $1)
		   OR outbox_id IN (SELECT id FROM outbox WHERE org_id = $1)
	`, backupTestOrg); err != nil && !isUndefinedTable(err) {
		t.Fatalf("delete backup outbox dispatches: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM outbox WHERE org_id = $1`, backupTestOrg); err != nil && !isUndefinedTable(err) {
		t.Fatalf("delete backup outbox rows: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM scheduled_job_runs WHERE org_id = $1`, backupTestOrg); err != nil {
		t.Fatalf("delete backup scheduled job runs: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE org_id = $1`, backupTestOrg); err != nil {
		t.Fatalf("delete backup jobs: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM daily_digests WHERE org_id = $1`, backupTestOrg); err != nil && !isUndefinedTable(err) {
		t.Fatalf("delete backup daily digests: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM alerts WHERE org_id = $1`, backupTestOrg); err != nil {
		t.Fatalf("delete backup alerts: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM outlets WHERE id = $1`, backupTestOutlet); err != nil {
		t.Fatalf("delete backup test outlet: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, backupTestOrg); err != nil {
		t.Fatalf("delete backup test org: %v", err)
	}
}

func cleanupBackupRuns(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	if _, err := pool.Exec(ctx, `DELETE FROM backup_runs`); err != nil {
		t.Fatalf("delete backup runs: %v", err)
	}
}

func fixedBackupNow() time.Time {
	return time.Date(2035, 6, 15, 12, 0, 0, 0, time.UTC)
}

func isUndefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}
