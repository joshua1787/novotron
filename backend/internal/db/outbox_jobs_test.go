package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestJobsSkipLockedSmoke(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Fatalf("close database: %v", err)
		}
	}()
	conn.SetMaxOpenConns(4)

	if err := conn.PingContext(ctx); err != nil {
		t.Skipf("database unavailable: %v", err)
	}

	var migrated bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.jobs') IS NOT NULL`).Scan(&migrated); err != nil {
		t.Fatalf("check migration state: %v", err)
	}
	if !migrated {
		t.Skip("outbox jobs migration is not applied")
	}

	cleanupJobsSmoke(t, ctx, conn)
	defer cleanupJobsSmoke(t, ctx, conn)
	seedJobsSmoke(t, ctx, conn)

	workerA, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin worker A transaction: %v", err)
	}
	defer rollbackTestTx(t, workerA)

	workerB, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin worker B transaction: %v", err)
	}
	defer rollbackTestTx(t, workerB)

	firstJobID := pollOneJob(t, ctx, workerA)
	secondJobID := pollOneJob(t, ctx, workerB)
	if firstJobID == secondJobID {
		t.Fatalf("workers selected the same job id %d", firstJobID)
	}
}

func seedJobsSmoke(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ('12000000-0000-0000-0000-000000000001', 'Jobs Smoke Org', '29ABCDE1234F1Z5')
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO jobs (org_id, kind, payload, run_after)
		VALUES
			(
				'12000000-0000-0000-0000-000000000001',
				'digest.generate',
				'{"scope":"daily"}'::jsonb,
				now() - INTERVAL '1 minute'
			),
			(
				'12000000-0000-0000-0000-000000000001',
				'alert.evaluate',
				'{"scope":"outlet"}'::jsonb,
				now() - INTERVAL '1 minute'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO outbox (org_id, topic, payload)
		VALUES (
			'12000000-0000-0000-0000-000000000001',
			'jobs.smoke',
			'{"created":true}'::jsonb
		)
	`)
}

func cleanupJobsSmoke(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM outbox
		WHERE org_id = '12000000-0000-0000-0000-000000000001'
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM jobs
		WHERE org_id = '12000000-0000-0000-0000-000000000001'
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM organizations
		WHERE id = '12000000-0000-0000-0000-000000000001'
	`)
}

func pollOneJob(t *testing.T, ctx context.Context, tx *sql.Tx) int64 {
	t.Helper()

	var jobID int64
	if err := tx.QueryRowContext(ctx, `
		SELECT id
		FROM jobs
		WHERE status = 'PENDING'
			AND run_after <= now()
		ORDER BY run_after, id
		FOR UPDATE SKIP LOCKED
		LIMIT 1
	`).Scan(&jobID); err != nil {
		t.Fatalf("poll one job: %v", err)
	}

	return jobID
}

func execDBSmokeSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query); err != nil {
		t.Fatalf("execute smoke SQL: %v", err)
	}
}

func rollbackTestTx(t *testing.T, tx *sql.Tx) {
	t.Helper()

	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("rollback transaction: %v", err)
	}
}
