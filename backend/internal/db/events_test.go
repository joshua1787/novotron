package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestEventsPartitionedLogSmoke(t *testing.T) {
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
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.events') IS NOT NULL`).Scan(&migrated); err != nil {
		t.Fatalf("check migration state: %v", err)
	}
	if !migrated {
		t.Skip("partitioned events migration is not applied")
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

	seedEventSmokeDevice(t, ctx, tx)

	insertEventSmoke(t, ctx, tx, `
		INSERT INTO events (
			event_id,
			org_id,
			outlet_id,
			device_id,
			local_seq,
			client_ts,
			type,
			schema_version,
			payload
		)
		VALUES (
			'71000000-0000-0000-0000-000000000001',
			'11000000-0000-0000-0000-000000000001',
			'21000000-0000-0000-0000-000000000001',
			'61000000-0000-0000-0000-000000000001',
			1,
			now(),
			'bill.created',
			1,
			'{"source":"smoke"}'::jsonb
		)
	`)

	execSmokeSQL(t, ctx, tx, `SAVEPOINT duplicate_event`)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO events (
			event_id,
			org_id,
			outlet_id,
			device_id,
			local_seq,
			client_ts,
			type,
			schema_version,
			payload
		)
		VALUES (
			'71000000-0000-0000-0000-000000000002',
			'11000000-0000-0000-0000-000000000001',
			'21000000-0000-0000-0000-000000000001',
			'61000000-0000-0000-0000-000000000001',
			1,
			now(),
			'bill.created',
			1,
			'{"source":"duplicate"}'::jsonb
		)
	`)
	assertUniqueViolation(t, err)
	execSmokeSQL(t, ctx, tx, `ROLLBACK TO SAVEPOINT duplicate_event`)
	execSmokeSQL(t, ctx, tx, `RELEASE SAVEPOINT duplicate_event`)

	targetMonth := firstOfMonth(time.Now().UTC().AddDate(0, 2, 0))
	var partitionName string
	if err := tx.QueryRowContext(ctx, `SELECT ensure_event_partition($1::date)`, targetMonth.Format(time.DateOnly)).Scan(&partitionName); err != nil {
		t.Fatalf("ensure future event partition: %v", err)
	}

	var routedTable string
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO events (
			event_id,
			org_id,
			outlet_id,
			device_id,
			local_seq,
			client_ts,
			server_seq_ts,
			type,
			schema_version,
			payload
		)
		VALUES (
			'71000000-0000-0000-0000-000000000003',
			'11000000-0000-0000-0000-000000000001',
			'21000000-0000-0000-0000-000000000001',
			'61000000-0000-0000-0000-000000000001',
			2,
			now(),
			$1::timestamptz,
			'inventory.adjusted',
			1,
			'{"source":"future-partition"}'::jsonb
		)
		RETURNING tableoid::regclass::text
	`, targetMonth.Add(12*time.Hour).Format(time.RFC3339)).Scan(&routedTable); err != nil {
		t.Fatalf("insert event into ensured partition: %v", err)
	}
	if routedTable != partitionName {
		t.Fatalf("event routed to %q, want %q", routedTable, partitionName)
	}
}

func seedEventSmokeDevice(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	execSmokeSQL(t, ctx, tx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ('11000000-0000-0000-0000-000000000001', 'Events Smoke Org', '29ABCDE1234F1Z5')
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES (
			'21000000-0000-0000-0000-000000000001',
			'11000000-0000-0000-0000-000000000001',
			'Events Smoke Outlet',
			'Bengaluru',
			'29ABCDE1234F1Z5',
			'KA'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status)
		VALUES (
			'61000000-0000-0000-0000-000000000001',
			'11000000-0000-0000-0000-000000000001',
			'21000000-0000-0000-0000-000000000001',
			'events-smoke-public-key',
			'ACTIVE'
		)
	`)
}

func insertEventSmoke(t *testing.T, ctx context.Context, tx *sql.Tx, query string) {
	t.Helper()

	if _, err := tx.ExecContext(ctx, query); err != nil {
		t.Fatalf("insert event smoke row: %v", err)
	}
}

func assertUniqueViolation(t *testing.T, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("duplicate event insert succeeded")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("duplicate event error type = %T, want *pgconn.PgError", err)
	}
	if pgErr.Code != "23505" {
		t.Fatalf("duplicate event SQLSTATE = %s, want 23505", pgErr.Code)
	}
}

func firstOfMonth(ts time.Time) time.Time {
	return time.Date(ts.Year(), ts.Month(), 1, 0, 0, 0, 0, time.UTC)
}
