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

func TestTenancyIdentitySmoke(t *testing.T) {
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
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.organizations') IS NOT NULL`).Scan(&migrated); err != nil {
		t.Fatalf("check migration state: %v", err)
	}
	if !migrated {
		t.Skip("tenancy identity migration is not applied")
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

	execSmokeSQL(t, ctx, tx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ('10000000-0000-0000-0000-000000000001', 'Smoke Org', '29ABCDE1234F1Z5')
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES (
			'20000000-0000-0000-0000-000000000001',
			'10000000-0000-0000-0000-000000000001',
			'Smoke Outlet',
			'Bengaluru',
			'29ABCDE1234F1Z5',
			'KA'
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO users (id, org_id, role, email, phone, password_hash, status)
		VALUES (
			'30000000-0000-0000-0000-000000000001',
			'10000000-0000-0000-0000-000000000001',
			'OWNER',
			'owner@example.test',
			'+910000000000',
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
			'40000000-0000-0000-0000-000000000001',
			'10000000-0000-0000-0000-000000000001',
			'20000000-0000-0000-0000-000000000001',
			'CASHIER',
			'Smoke Cashier',
			'hashed-pin',
			'ACTIVE',
			now()
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO staff_outlet_history (id, org_id, staff_id, outlet_id, from_ts)
		VALUES (
			'50000000-0000-0000-0000-000000000001',
			'10000000-0000-0000-0000-000000000001',
			'40000000-0000-0000-0000-000000000001',
			'20000000-0000-0000-0000-000000000001',
			now()
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status)
		VALUES (
			'60000000-0000-0000-0000-000000000001',
			'10000000-0000-0000-0000-000000000001',
			'20000000-0000-0000-0000-000000000001',
			'smoke-public-key',
			'ACTIVE'
		)
	`)
}

func execSmokeSQL(t *testing.T, ctx context.Context, tx *sql.Tx, query string) {
	t.Helper()

	if _, err := tx.ExecContext(ctx, query); err != nil {
		t.Fatalf("execute smoke SQL: %v", err)
	}
}
