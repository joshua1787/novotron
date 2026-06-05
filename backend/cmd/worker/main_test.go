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
	"novotron/backend/internal/digest"
	httplog "novotron/backend/internal/httpx/log"
	"novotron/backend/internal/notifications"
	"novotron/backend/internal/rules"
	"novotron/backend/internal/stock"
)

const (
	workerTestOrgNoop = "13000000-0000-0000-0000-000000000001"
	workerTestOrgFail = "13000000-0000-0000-0000-000000000002"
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
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_worker')
	`).Scan(&migrated); err != nil {
		pool.Close()
		t.Fatalf("check worker migration state: %v", err)
	}
	if !migrated {
		pool.Close()
		t.Skip("jobs table or novotron_worker role is not migrated")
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

func testLogger() *slog.Logger {
	return httplog.NewJSONLogger(io.Discard, slog.LevelError)
}
