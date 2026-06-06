package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"novotron/backend/internal/dpdp"
)

const (
	schedulerTestOrg       = "15000000-0000-0000-0000-000000000001"
	schedulerTestOutlet    = "15000000-0000-0000-0000-000000000101"
	schedulerTestDevice    = "15000000-0000-0000-0000-000000000201"
	syncHealthCheckJobKind = "sync_health.check"
)

func TestSchedulerEnqueuesOnceAcrossWorkers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool := openAdminPool(t, ctx)
	defer adminPool.Close()
	workerPool := openWorkerPool(t, ctx)
	defer workerPool.Close()
	requireSchedulerMigration(t, ctx, adminPool)
	requireDPDPMigration(t, ctx, adminPool)

	reference := time.Date(2035, 6, 15, 12, 0, 0, 0, time.UTC)
	previousDay := time.Date(2035, 6, 14, 0, 0, 0, 0, time.UTC)
	quarterHour := time.Date(2035, 6, 15, 12, 0, 0, 0, time.UTC)
	nextMonth := time.Date(2035, 7, 1, 0, 0, 0, 0, time.UTC)
	cleanupScheduledWindow(t, ctx, adminPool, previousDay, nextMonth.AddDate(0, 1, 0))
	cleanupSchedulerFixtures(t, ctx, adminPool)
	seedSchedulerFixture(t, ctx, adminPool)
	defer cleanupScheduledWindow(t, ctx, adminPool, previousDay, nextMonth.AddDate(0, 1, 0))
	defer cleanupSchedulerFixtures(t, ctx, adminPool)

	schedulers := []*Scheduler{
		newScheduler(workerPool, testLogger()),
		newScheduler(workerPool, testLogger()),
	}
	for _, scheduler := range schedulers {
		scheduler.orgID = schedulerTestOrg
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(schedulers))
	for _, scheduler := range schedulers {
		wg.Add(1)
		go func(s *Scheduler) {
			defer wg.Done()
			_, err := s.EnqueueDue(ctx, reference)
			errs <- err
		}(scheduler)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("enqueue due scheduled jobs: %v", err)
		}
	}

	assertScheduledOnce(t, ctx, adminPool, "rules.compute_baselines.daily", "org:"+schedulerTestOrg, previousDay, "rules.compute_baselines")
	assertScheduledOnce(t, ctx, adminPool, "rules.review_precision.daily", "org:"+schedulerTestOrg, previousDay, "rules.review_precision")
	assertScheduledOnce(t, ctx, adminPool, "stock.review_variance.daily", "outlet:"+schedulerTestOutlet, previousDay, "stock.review_variance")
	assertScheduledOnce(t, ctx, adminPool, "digest.snapshot_daily.daily", "outlet:"+schedulerTestOutlet, previousDay, "digest.snapshot_daily")
	assertScheduledOnce(t, ctx, adminPool, "sync_health.check.quarter_hour", "outlet:"+schedulerTestOutlet, quarterHour, syncHealthCheckJobKind)
	assertScheduledOnce(t, ctx, adminPool, "dpdp.retention_anonymize.daily", "org:"+schedulerTestOrg, previousDay, dpdp.RetentionJobKind)
}

func TestSchedulerEnqueuesBackupMaintenance(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool := openAdminPool(t, ctx)
	defer adminPool.Close()
	workerPool := openWorkerPool(t, ctx)
	defer workerPool.Close()
	requireSchedulerMigration(t, ctx, adminPool)
	requireBackupMigration(t, ctx, adminPool)
	requireDPDPMigration(t, ctx, adminPool)

	reference := time.Date(2035, 6, 15, 12, 0, 0, 0, time.UTC)
	previousDay := time.Date(2035, 6, 14, 0, 0, 0, 0, time.UTC)
	weekStart := time.Date(2035, 6, 11, 0, 0, 0, 0, time.UTC)
	nextMonth := time.Date(2035, 7, 1, 0, 0, 0, 0, time.UTC)
	cleanupScheduledWindow(t, ctx, adminPool, previousDay, nextMonth.AddDate(0, 1, 0))
	defer cleanupScheduledWindow(t, ctx, adminPool, previousDay, nextMonth.AddDate(0, 1, 0))

	scheduler := newScheduler(workerPool, testLogger())
	if _, err := scheduler.EnqueueDue(ctx, reference); err != nil {
		t.Fatalf("enqueue global backup maintenance: %v", err)
	}

	assertScheduledOnce(t, ctx, adminPool, "backup.trigger.daily", "global", previousDay, "backup.trigger")
	assertScheduledOnce(t, ctx, adminPool, "backup.check.daily", "global", previousDay, "backup.check")
	assertScheduledOnce(t, ctx, adminPool, "backup.restore_test.weekly", "global", weekStart, "backup.restore_test")
}

func requireSchedulerMigration(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	var migrated bool
	if err := pool.QueryRow(ctx, `
		SELECT to_regclass('public.scheduled_job_runs') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check scheduler migration state: %v", err)
	}
	if !migrated {
		t.Skip("scheduled_job_runs table is not migrated")
	}
}

func requireBackupMigration(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	var migrated bool
	if err := pool.QueryRow(ctx, `
		SELECT to_regclass('public.backup_runs') IS NOT NULL
		  AND to_regprocedure('public.enqueue_due_backup_jobs(timestamptz)') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check backup migration state: %v", err)
	}
	if !migrated {
		t.Skip("backup restore migration is not migrated")
	}
}

func requireDPDPMigration(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	var migrated bool
	if err := pool.QueryRow(ctx, `
		SELECT to_regprocedure('public.enqueue_due_dpdp_jobs(timestamptz)') IS NOT NULL
		  AND to_regprocedure('public.enqueue_due_dpdp_jobs_for_org(timestamptz, uuid)') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check DPDP migration state: %v", err)
	}
	if !migrated {
		t.Skip("DPDP controls migration is not migrated")
	}
}

func seedSchedulerFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Scheduler Test Org', '29ABCDE1234F1Z5')
	`, schedulerTestOrg); err != nil {
		t.Fatalf("insert scheduler test org: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Scheduler Test Outlet', 'Scheduler Street', '29ABCDE1234F1Z5', 'KA')
	`, schedulerTestOutlet, schedulerTestOrg); err != nil {
		t.Fatalf("insert scheduler test outlet: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version)
		VALUES ($1, $2, $3, 'scheduler-sync-health-key', 'ACTIVE', 1)
	`, schedulerTestDevice, schedulerTestOrg, schedulerTestOutlet); err != nil {
		t.Fatalf("insert scheduler test device: %v", err)
	}
}

func cleanupSchedulerFixtures(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		WITH stale_runs AS (
			DELETE FROM scheduled_job_runs
			WHERE org_id = $1
			RETURNING job_id
		)
		DELETE FROM jobs
		WHERE id IN (SELECT job_id FROM stale_runs WHERE job_id IS NOT NULL)
	`, schedulerTestOrg); err != nil {
		t.Fatalf("delete scheduler fixture scheduled jobs: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE org_id = $1`, schedulerTestOrg); err != nil {
		t.Fatalf("delete scheduler fixture jobs: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM devices WHERE id = $1`, schedulerTestDevice); err != nil {
		t.Fatalf("delete scheduler test device: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM outlets WHERE id = $1`, schedulerTestOutlet); err != nil {
		t.Fatalf("delete scheduler test outlet: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, schedulerTestOrg); err != nil {
		t.Fatalf("delete scheduler test org: %v", err)
	}
}

func cleanupScheduledWindow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, from time.Time, to time.Time) {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		WITH stale_runs AS (
			DELETE FROM scheduled_job_runs
			WHERE window_start >= $1
			  AND window_start < $2
			RETURNING job_id
		)
		DELETE FROM jobs
		WHERE id IN (SELECT job_id FROM stale_runs WHERE job_id IS NOT NULL)
	`, from, to); err != nil {
		t.Fatalf("delete scheduled window: %v", err)
	}
}

func assertScheduledOnce(t *testing.T, ctx context.Context, pool *pgxpool.Pool, jobKey string, scopeKey string, windowStart time.Time, jobKind string) {
	t.Helper()

	var runCount int
	var jobCount int
	if err := pool.QueryRow(ctx, `
		SELECT
			COUNT(*)::integer,
			COUNT(j.id)::integer
		FROM scheduled_job_runs r
		LEFT JOIN jobs j
		  ON j.id = r.job_id
		 AND j.kind = $4
		WHERE r.job_key = $1
		  AND r.scope_key = $2
		  AND r.window_start = $3
	`, jobKey, scopeKey, windowStart, jobKind).Scan(&runCount, &jobCount); err != nil {
		t.Fatalf("count scheduled run %s/%s: %v", jobKey, scopeKey, err)
	}
	if runCount != 1 || jobCount != 1 {
		t.Fatalf("%s/%s run_count=%d job_count=%d, want exactly one of each", jobKey, scopeKey, runCount, jobCount)
	}
}
