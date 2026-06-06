package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"novotron/backend/internal/alerts"
	"novotron/backend/internal/backup"
	"novotron/backend/internal/config"
	"novotron/backend/internal/digest"
	"novotron/backend/internal/dpdp"
	"novotron/backend/internal/gst"
	httplog "novotron/backend/internal/httpx/log"
	"novotron/backend/internal/notifications"
	"novotron/backend/internal/rules"
	"novotron/backend/internal/stock"
	"novotron/backend/internal/synchealth"
)

const (
	workerTestOrgNoop   = "13000000-0000-0000-0000-000000000001"
	workerTestOrgFail   = "13000000-0000-0000-0000-000000000002"
	workerTestOrgOutbox = "13000000-0000-0000-0000-000000000003"
)

func TestNewWorkerPoolRequiresWorkerRole(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := newWorkerPool(ctx, "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable")
	if err == nil {
		t.Fatal("newWorkerPool accepted a non-worker database role")
	}
}

func TestDefaultRegistryCanRegisterBaselineComputer(t *testing.T) {
	registry := registerBaselineComputer(defaultRegistry(), rules.NewBaselineComputer(nil))

	if _, ok := registry[rules.ComputeBaselinesJobKind]; !ok {
		t.Fatalf("registry missing %q handler", rules.ComputeBaselinesJobKind)
	}
}

func TestDefaultRegistryCanRegisterAlertGenerator(t *testing.T) {
	registry := registerAlertGenerator(defaultRegistry(), alerts.NewGenerator(nil, nil))

	if _, ok := registry[alerts.GenerateAlertsJobKind]; !ok {
		t.Fatalf("registry missing %q handler", alerts.GenerateAlertsJobKind)
	}
}

func TestDefaultRegistryCanRegisterAlertNarrationWorker(t *testing.T) {
	registry := registerAlertNarrationWorker(defaultRegistry(), alerts.NewNarrationWorker(nil, nil))

	if _, ok := registry[alerts.NarrateAlertsJobKind]; !ok {
		t.Fatalf("registry missing %q handler", alerts.NarrateAlertsJobKind)
	}
}

func TestDefaultRegistryCanRegisterPrecisionReviewer(t *testing.T) {
	registry := registerPrecisionReviewer(defaultRegistry(), rules.NewPrecisionReviewer(nil))

	if _, ok := registry[rules.ReviewPrecisionJobKind]; !ok {
		t.Fatalf("registry missing %q handler", rules.ReviewPrecisionJobKind)
	}
}

func TestDefaultRegistryCanRegisterStockVarianceReviewer(t *testing.T) {
	registry := registerStockVarianceReviewer(defaultRegistry(), stock.NewVarianceReviewer(nil))

	if _, ok := registry[stock.ReviewVarianceJobKind]; !ok {
		t.Fatalf("registry missing %q handler", stock.ReviewVarianceJobKind)
	}
}

func TestDefaultRegistryCanRegisterDigestSnapshotter(t *testing.T) {
	registry := registerDigestSnapshotter(defaultRegistry(), digest.NewService(nil))

	if _, ok := registry[digest.SnapshotJobKind]; !ok {
		t.Fatalf("registry missing %q handler", digest.SnapshotJobKind)
	}
}

func TestDefaultRegistryCanRegisterNotificationDelivery(t *testing.T) {
	registry := registerNotificationDelivery(defaultRegistry(), notifications.NewService(nil, notifications.Config{}, nil))

	if _, ok := registry[notifications.DeliverJobKind]; !ok {
		t.Fatalf("registry missing %q handler", notifications.DeliverJobKind)
	}
}

func TestDefaultRegistryCanRegisterGSTIRN(t *testing.T) {
	registry := registerGSTIRN(defaultRegistry(), gst.NewService(nil, config.GSTConfig{}))

	if _, ok := registry[gst.GenerateIRNJobKind]; !ok {
		t.Fatalf("registry missing %q handler", gst.GenerateIRNJobKind)
	}
}

func TestDefaultRegistryCanRegisterSyncHealthMonitor(t *testing.T) {
	registry := registerSyncHealthMonitor(defaultRegistry(), synchealth.NewMonitor(nil, config.SyncHealthConfig{}, nil))

	if _, ok := registry[synchealth.CheckJobKind]; !ok {
		t.Fatalf("registry missing %q handler", synchealth.CheckJobKind)
	}
}

func TestDefaultRegistryCanRegisterBackupService(t *testing.T) {
	registry := registerBackupService(defaultRegistry(), backup.NewService(nil, config.BackupConfig{}, nil))

	for _, kind := range []string{backup.TriggerJobKind, backup.CheckJobKind, backup.RestoreTestJobKind} {
		if _, ok := registry[kind]; !ok {
			t.Fatalf("registry missing %q handler", kind)
		}
	}
}

func TestDefaultRegistryCanRegisterDPDPService(t *testing.T) {
	registry := registerDPDPService(defaultRegistry(), dpdp.NewService(nil, 365))

	if _, ok := registry[dpdp.RetentionJobKind]; !ok {
		t.Fatalf("registry missing %q handler", dpdp.RetentionJobKind)
	}
}

func TestWorkerProcessesNoopJob(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool := openAdminPool(t, ctx)
	defer adminPool.Close()
	workerPool := openWorkerPool(t, ctx)
	defer workerPool.Close()

	cleanupWorkerFixtures(t, ctx, adminPool, workerTestOrgNoop)
	defer cleanupWorkerFixtures(t, ctx, adminPool, workerTestOrgNoop)
	jobID := seedWorkerJob(t, ctx, adminPool, workerTestOrgNoop, "noop", 3)

	worker := newWorker(workerPool, defaultRegistry(), testLogger())
	worker.workerID = "worker-test-noop"

	processed, err := worker.ProcessOne(ctx)
	if err != nil {
		t.Fatalf("ProcessOne noop: %v", err)
	}
	if !processed {
		t.Fatal("ProcessOne noop processed no job")
	}

	status, attempts, lastError := loadJobState(t, ctx, adminPool, jobID)
	if status != "DONE" {
		t.Fatalf("status = %q, want DONE", status)
	}
	if attempts != 0 {
		t.Fatalf("attempts = %d, want 0", attempts)
	}
	if lastError.Valid {
		t.Fatalf("last_error = %q, want null", lastError.String)
	}
}

func TestWorkerRetriesThenMarksJobDead(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool := openAdminPool(t, ctx)
	defer adminPool.Close()
	workerPool := openWorkerPool(t, ctx)
	defer workerPool.Close()

	cleanupWorkerFixtures(t, ctx, adminPool, workerTestOrgFail)
	defer cleanupWorkerFixtures(t, ctx, adminPool, workerTestOrgFail)
	jobID := seedWorkerJob(t, ctx, adminPool, workerTestOrgFail, "always_error", 2)

	worker := newWorker(workerPool, Registry{
		"always_error": func(context.Context, Job) error {
			return errors.New("handler failed")
		},
	}, testLogger())
	worker.workerID = "worker-test-fail"
	worker.backoff = func(int32) time.Duration {
		return 0
	}
	worker.now = func() time.Time {
		return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	processed, err := worker.ProcessOne(ctx)
	if err != nil {
		t.Fatalf("ProcessOne first failure: %v", err)
	}
	if !processed {
		t.Fatal("ProcessOne first failure processed no job")
	}

	status, attempts, lastError := loadJobState(t, ctx, adminPool, jobID)
	if status != "PENDING" {
		t.Fatalf("status after first failure = %q, want PENDING", status)
	}
	if attempts != 1 {
		t.Fatalf("attempts after first failure = %d, want 1", attempts)
	}
	if !lastError.Valid || lastError.String != "handler failed" {
		t.Fatalf("last_error after first failure = %#v, want handler failed", lastError)
	}

	processed, err = worker.ProcessOne(ctx)
	if err != nil {
		t.Fatalf("ProcessOne final failure: %v", err)
	}
	if !processed {
		t.Fatal("ProcessOne final failure processed no job")
	}

	status, attempts, lastError = loadJobState(t, ctx, adminPool, jobID)
	if status != "DEAD" {
		t.Fatalf("status after final failure = %q, want DEAD", status)
	}
	if attempts != 2 {
		t.Fatalf("attempts after final failure = %d, want 2", attempts)
	}
	if !lastError.Valid || lastError.String != "handler failed" {
		t.Fatalf("last_error after final failure = %#v, want handler failed", lastError)
	}
	kind, attempts, deadLetterError := loadDeadLetterState(t, ctx, adminPool, jobID)
	if kind != "always_error" {
		t.Fatalf("dead letter kind = %q, want always_error", kind)
	}
	if attempts != 2 {
		t.Fatalf("dead letter attempts = %d, want 2", attempts)
	}
	if deadLetterError != "handler failed" {
		t.Fatalf("dead letter last_error = %q, want handler failed", deadLetterError)
	}
}

func TestOutboxPublisherEnqueuesAlertSignalJobsOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminPool := openAdminPool(t, ctx)
	defer adminPool.Close()
	workerPool := openWorkerPool(t, ctx)
	defer workerPool.Close()

	cleanupWorkerFixtures(t, ctx, adminPool, workerTestOrgOutbox)
	defer cleanupWorkerFixtures(t, ctx, adminPool, workerTestOrgOutbox)
	outboxID := seedOutboxSignal(t, ctx, adminPool, workerTestOrgOutbox, "post_payment_edit")
	ignoredOutboxID := seedOutboxSignal(t, ctx, adminPool, workerTestOrgOutbox, "events.bill_opened")

	publisher := newOutboxPublisher(workerPool, testLogger())
	publisher.batchSize = 10000

	dispatches, err := publisher.EnqueueDue(ctx)
	if err != nil {
		t.Fatalf("EnqueueDue first: %v", err)
	}
	if !hasOutboxDispatch(dispatches, outboxID, "post_payment_edit") {
		t.Fatalf("first dispatches = %+v, want outbox %d post_payment_edit", dispatches, outboxID)
	}

	dispatches, err = publisher.EnqueueDue(ctx)
	if err != nil {
		t.Fatalf("EnqueueDue second: %v", err)
	}
	if hasOutboxDispatch(dispatches, outboxID, "post_payment_edit") {
		t.Fatalf("second dispatches = %+v, want no duplicate for outbox %d", dispatches, outboxID)
	}
	assertOutboxDispatchState(t, ctx, adminPool, workerTestOrgOutbox, outboxID, ignoredOutboxID)
}

func hasOutboxDispatch(dispatches []outboxDispatch, outboxID int64, topic string) bool {
	for _, dispatch := range dispatches {
		if dispatch.OutboxID == outboxID && dispatch.Topic == topic {
			return true
		}
	}

	return false
}

func openAdminPool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("admin database unavailable: %v", err)
	}

	var migrated bool
	if err := pool.QueryRow(ctx, `
		SELECT to_regclass('public.jobs') IS NOT NULL
			AND to_regclass('public.outbox_dispatches') IS NOT NULL
			AND to_regclass('public.job_dead_letters') IS NOT NULL
			AND to_regprocedure('public.enqueue_unpublished_alert_outbox(integer)') IS NOT NULL
			AND to_regprocedure('public.record_job_dead_letter(bigint, timestamp with time zone)') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_worker')
	`).Scan(&migrated); err != nil {
		pool.Close()
		t.Fatalf("check worker migration state: %v", err)
	}
	if !migrated {
		pool.Close()
		t.Skip("worker queue reliability schema is not migrated")
	}

	return pool
}

func openWorkerPool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("WORKER_DATABASE_URL")
	if dsn == "" {
		t.Skip("WORKER_DATABASE_URL is not set")
	}

	pool, err := newWorkerPool(ctx, dsn)
	if err != nil {
		t.Skipf("worker database unavailable: %v", err)
	}

	return pool
}

func seedWorkerJob(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orgID, kind string, maxAttempts int32) int64 {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Worker Test Org', '29ABCDE1234F1Z5')
	`, orgID); err != nil {
		t.Fatalf("insert worker test org: %v", err)
	}

	var jobID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO jobs (org_id, kind, payload, run_after, max_attempts)
		VALUES ($1, $2, '{}'::jsonb, TIMESTAMPTZ '2000-01-01 00:00:00+00', $3)
		RETURNING id
	`, orgID, kind, maxAttempts).Scan(&jobID); err != nil {
		t.Fatalf("insert worker test job: %v", err)
	}

	return jobID
}

func cleanupWorkerFixtures(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orgID string) {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		DELETE FROM job_dead_letters
		WHERE org_id = $1
		   OR job_id IN (SELECT id FROM jobs WHERE org_id = $1)
	`, orgID); err != nil {
		t.Fatalf("delete worker test dead letters: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		DELETE FROM outbox_dispatches
		WHERE org_id = $1
		   OR job_id IN (SELECT id FROM jobs WHERE org_id = $1)
		   OR outbox_id IN (SELECT id FROM outbox WHERE org_id = $1)
	`, orgID); err != nil {
		t.Fatalf("delete worker test outbox dispatches: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM outbox WHERE org_id = $1`, orgID); err != nil {
		t.Fatalf("delete worker test outbox rows: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE org_id = $1`, orgID); err != nil {
		t.Fatalf("delete worker test jobs: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, orgID); err != nil {
		t.Fatalf("delete worker test org: %v", err)
	}
}

func loadJobState(t *testing.T, ctx context.Context, pool *pgxpool.Pool, jobID int64) (string, int32, pgtype.Text) {
	t.Helper()

	var status string
	var attempts int32
	var lastError pgtype.Text
	if err := pool.QueryRow(ctx, `
		SELECT status, attempts, last_error
		FROM jobs
		WHERE id = $1
	`, jobID).Scan(&status, &attempts, &lastError); err != nil {
		t.Fatalf("load job state: %v", err)
	}

	return status, attempts, lastError
}

func seedOutboxSignal(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orgID string, topic string) int64 {
	t.Helper()

	if _, err := pool.Exec(ctx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Outbox Publisher Test Org', '29ABCDE1234F1Z5')
		ON CONFLICT (id) DO NOTHING
	`, orgID); err != nil {
		t.Fatalf("insert outbox test org: %v", err)
	}

	var outboxID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO outbox (org_id, topic, payload)
		VALUES ($1, $2, '{"signal":"post_payment_edit"}'::jsonb)
		RETURNING id
	`, orgID, topic).Scan(&outboxID); err != nil {
		t.Fatalf("insert outbox signal: %v", err)
	}

	return outboxID
}

func assertOutboxDispatchState(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orgID string, outboxID int64, ignoredOutboxID int64) {
	t.Helper()

	var dispatches int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM outbox_dispatches
		WHERE org_id = $1
		  AND outbox_id = $2
		  AND topic = 'post_payment_edit'
		  AND job_kind = $3
		  AND (job_payload->>'outbox_id')::bigint = $2
	`, orgID, outboxID, alerts.GenerateAlertsJobKind).Scan(&dispatches); err != nil {
		t.Fatalf("count outbox dispatches: %v", err)
	}
	if dispatches != 1 {
		t.Fatalf("outbox dispatches = %d, want 1", dispatches)
	}

	var jobs int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM jobs
		WHERE org_id = $1
		  AND kind = $2
		  AND payload->>'org_id' = $1::text
		  AND (payload->>'outbox_id')::bigint = $3
	`, orgID, alerts.GenerateAlertsJobKind, outboxID).Scan(&jobs); err != nil {
		t.Fatalf("count alert generation jobs: %v", err)
	}
	if jobs != 1 {
		t.Fatalf("alert generation jobs = %d, want 1", jobs)
	}

	var ignoredDispatches int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM outbox_dispatches
		WHERE outbox_id = $1
	`, ignoredOutboxID).Scan(&ignoredDispatches); err != nil {
		t.Fatalf("count ignored outbox dispatches: %v", err)
	}
	if ignoredDispatches != 0 {
		t.Fatalf("ignored outbox dispatches = %d, want 0", ignoredDispatches)
	}
}

func loadDeadLetterState(t *testing.T, ctx context.Context, pool *pgxpool.Pool, jobID int64) (string, int32, string) {
	t.Helper()

	var kind string
	var attempts int32
	var lastError string
	if err := pool.QueryRow(ctx, `
		SELECT kind, attempts, last_error
		FROM job_dead_letters
		WHERE job_id = $1
	`, jobID).Scan(&kind, &attempts, &lastError); err != nil {
		t.Fatalf("load dead letter state: %v", err)
	}

	return kind, attempts, lastError
}

func testLogger() *slog.Logger {
	return httplog.NewJSONLogger(io.Discard, slog.LevelError)
}
