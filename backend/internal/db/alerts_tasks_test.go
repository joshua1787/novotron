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

func TestAlertsTasksBaselinesSchemaSmoke(t *testing.T) {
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

	if err := conn.PingContext(ctx); err != nil {
		t.Skipf("database unavailable: %v", err)
	}

	var migrated bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.tasks') IS NOT NULL`).Scan(&migrated); err != nil {
		t.Fatalf("check migration state: %v", err)
	}
	if !migrated {
		t.Skip("alerts tasks baselines migration is not applied")
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Fatalf("rollback transaction: %v", err)
		}
	}()

	seedAlertsTasksSmoke(t, ctx, tx)
	assertAlertTaskBaselinePersisted(t, ctx, tx)
}

func seedAlertsTasksSmoke(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	execSmokeSQL(t, ctx, tx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ('19000000-0000-0000-0000-000000000001', 'Alerts Tasks Smoke Org', '29ABCDE1234F1Z5')
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES (
			'29000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'Alerts Tasks Smoke Outlet',
			'Bengaluru',
			'29ABCDE1234F1Z5',
			'KA'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES (
			'39000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'OWNER',
			'owner-alerts-smoke@example.test',
			'hashed-password',
			'ACTIVE'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO staff (
			id,
			org_id,
			current_outlet_id,
			role,
			display_name,
			pin_hash,
			status,
			consent_given_at
		)
		VALUES (
			'49000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'29000000-0000-0000-0000-000000000001',
			'MANAGER',
			'Alerts Tasks Smoke Manager',
			'hashed-pin',
			'ACTIVE',
			now()
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status)
		VALUES (
			'69000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'29000000-0000-0000-0000-000000000001',
			'alerts-tasks-smoke-public-key',
			'ACTIVE'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO events (
			event_id,
			org_id,
			outlet_id,
			device_id,
			staff_id,
			local_seq,
			client_ts,
			type,
			schema_version,
			payload
		)
		VALUES (
			'79000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'29000000-0000-0000-0000-000000000001',
			'69000000-0000-0000-0000-000000000001',
			'49000000-0000-0000-0000-000000000001',
			1,
			now(),
			'bill.cancelled',
			1,
			'{"source":"alerts-smoke"}'::jsonb
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO baselines (
			id,
			org_id,
			outlet_id,
			staff_id,
			metric,
			shift_type,
			"window",
			mean,
			stddev,
			sample_size,
			computed_at
		)
		VALUES (
			'8c000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'29000000-0000-0000-0000-000000000001',
			'49000000-0000-0000-0000-000000000001',
			'cancellation_rate',
			'dinner',
			'last_28_days',
			0.015,
			0.004,
			28,
			now()
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO alerts (
			id,
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			summary_text,
			evidence,
			status,
			reviewed_at,
			reviewed_by
		)
		VALUES (
			'9a000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'29000000-0000-0000-0000-000000000001',
			'cancel_spike',
			'high',
			'49000000-0000-0000-0000-000000000001',
			'Cancellation rate is above baseline.',
			'{"count":4,"baseline":0.015}'::jsonb,
			'USEFUL',
			now(),
			'39000000-0000-0000-0000-000000000001'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO alert_evidence_events (alert_id, org_id, event_id)
		VALUES (
			'9a000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'79000000-0000-0000-0000-000000000001'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO tasks (
			id,
			org_id,
			outlet_id,
			alert_id,
			assignee_staff_id,
			title,
			detail,
			status,
			due_at
		)
		VALUES (
			'9d000000-0000-0000-0000-000000000001',
			'19000000-0000-0000-0000-000000000001',
			'29000000-0000-0000-0000-000000000001',
			'9a000000-0000-0000-0000-000000000001',
			'49000000-0000-0000-0000-000000000001',
			'Review cancellation spike',
			'Check the closing shift bills and staff notes.',
			'OPEN',
			now() + interval '1 day'
		)
	`)
}

func assertAlertTaskBaselinePersisted(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	var baselineCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*)
		FROM baselines b
		JOIN outlets o
			ON o.org_id = b.org_id
			AND o.id = b.outlet_id
		LEFT JOIN staff s
			ON s.org_id = b.org_id
			AND s.id = b.staff_id
		WHERE b.org_id = '19000000-0000-0000-0000-000000000001'
	`).Scan(&baselineCount); err != nil {
		t.Fatalf("count baseline joins: %v", err)
	}
	if baselineCount != 1 {
		t.Fatalf("baseline join count = %d, want 1", baselineCount)
	}

	var alertEvidenceCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*)
		FROM alerts a
		JOIN alert_evidence_events ae
			ON ae.org_id = a.org_id
			AND ae.alert_id = a.id
		JOIN event_idempotency_keys eik
			ON eik.org_id = ae.org_id
			AND eik.event_id = ae.event_id
		WHERE a.org_id = '19000000-0000-0000-0000-000000000001'
	`).Scan(&alertEvidenceCount); err != nil {
		t.Fatalf("count alert evidence joins: %v", err)
	}
	if alertEvidenceCount != 1 {
		t.Fatalf("alert evidence join count = %d, want 1", alertEvidenceCount)
	}

	var taskCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*)
		FROM tasks t
		JOIN alerts a
			ON a.org_id = t.org_id
			AND a.id = t.alert_id
		JOIN staff s
			ON s.org_id = t.org_id
			AND s.id = t.assignee_staff_id
		WHERE t.org_id = '19000000-0000-0000-0000-000000000001'
	`).Scan(&taskCount); err != nil {
		t.Fatalf("count task joins: %v", err)
	}
	if taskCount != 1 {
		t.Fatalf("task join count = %d, want 1", taskCount)
	}
}
