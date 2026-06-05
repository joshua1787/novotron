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

func TestBillingGSTSmoke(t *testing.T) {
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
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.bills') IS NOT NULL`).Scan(&migrated); err != nil {
		t.Fatalf("check migration state: %v", err)
	}
	if !migrated {
		t.Skip("billing GST migration is not applied")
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

	seedBillingSmokeStaff(t, ctx, tx)
	insertBillingSmokeBill(t, ctx, tx)
	assertBillingReconciles(t, ctx, tx)

	execSmokeSQL(t, ctx, tx, `SAVEPOINT duplicate_bill_number`)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO bills (
			id,
			org_id,
			outlet_id,
			bill_number,
			staff_id,
			status,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			place_of_supply
		)
		VALUES (
			'73000000-0000-0000-0000-000000000002',
			'13000000-0000-0000-0000-000000000001',
			'23000000-0000-0000-0000-000000000001',
			'BILL-0001',
			'43000000-0000-0000-0000-000000000001',
			'DRAFT',
			0,
			0,
			0,
			0,
			0,
			'KA'
		)
	`)
	assertUniqueViolation(t, err)
	execSmokeSQL(t, ctx, tx, `ROLLBACK TO SAVEPOINT duplicate_bill_number`)
	execSmokeSQL(t, ctx, tx, `RELEASE SAVEPOINT duplicate_bill_number`)
}

func seedBillingSmokeStaff(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	execSmokeSQL(t, ctx, tx, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ('13000000-0000-0000-0000-000000000001', 'Billing Smoke Org', '29ABCDE1234F1Z5')
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES (
			'23000000-0000-0000-0000-000000000001',
			'13000000-0000-0000-0000-000000000001',
			'Billing Smoke Outlet',
			'Bengaluru',
			'29ABCDE1234F1Z5',
			'KA'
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
			'43000000-0000-0000-0000-000000000001',
			'13000000-0000-0000-0000-000000000001',
			'23000000-0000-0000-0000-000000000001',
			'CASHIER',
			'Billing Smoke Cashier',
			'hashed-pin',
			'ACTIVE',
			now()
		)
	`)
}

func insertBillingSmokeBill(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	execSmokeSQL(t, ctx, tx, `
		INSERT INTO bills (
			id,
			org_id,
			outlet_id,
			bill_number,
			staff_id,
			status,
			payment_mode,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			place_of_supply,
			paid_at
		)
		VALUES (
			'73000000-0000-0000-0000-000000000001',
			'13000000-0000-0000-0000-000000000001',
			'23000000-0000-0000-0000-000000000001',
			'BILL-0001',
			'43000000-0000-0000-0000-000000000001',
			'PAID',
			'CASH',
			15750,
			750,
			15000,
			15000,
			14250,
			'KA',
			now()
		)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO bill_lines (
			id,
			bill_id,
			org_id,
			menu_item_id,
			name,
			qty,
			rate_minor,
			hsn_sac_code,
			taxable_minor,
			cgst_rate,
			cgst_minor,
			sgst_rate,
			sgst_minor,
			igst_rate,
			igst_minor,
			line_total_minor
		)
		VALUES
			(
				'74000000-0000-0000-0000-000000000001',
				'73000000-0000-0000-0000-000000000001',
				'13000000-0000-0000-0000-000000000001',
				'90000000-0000-0000-0000-000000000001',
				'Masala Dosa',
				1,
				10000,
				'996331',
				10000,
				2.50,
				250,
				2.50,
				250,
				0,
				0,
				10500
			),
			(
				'74000000-0000-0000-0000-000000000002',
				'73000000-0000-0000-0000-000000000001',
				'13000000-0000-0000-0000-000000000001',
				'90000000-0000-0000-0000-000000000002',
				'Filter Coffee',
				1,
				5000,
				'996331',
				5000,
				2.50,
				125,
				2.50,
				125,
				0,
				0,
				5250
			)
	`)
	execSmokeSQL(t, ctx, tx, `
		INSERT INTO payments (id, bill_id, org_id, mode, amount_minor, ref, settled)
		VALUES (
			'75000000-0000-0000-0000-000000000001',
			'73000000-0000-0000-0000-000000000001',
			'13000000-0000-0000-0000-000000000001',
			'CASH',
			15000,
			'smoke-payment',
			true
		)
	`)
}

func assertBillingReconciles(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	var lineGrossMatches bool
	var netMatchesDiscount bool
	var paymentsMatchNet bool
	if err := tx.QueryRowContext(ctx, `
		SELECT
			b.gross_minor = COALESCE(SUM(bl.line_total_minor), 0),
			b.net_minor = b.gross_minor - b.discount_minor,
			b.net_minor = (
				SELECT COALESCE(SUM(p.amount_minor), 0)
				FROM payments p
				WHERE p.org_id = b.org_id
					AND p.bill_id = b.id
			)
		FROM bills b
		LEFT JOIN bill_lines bl
			ON bl.org_id = b.org_id
			AND bl.bill_id = b.id
		WHERE b.org_id = '13000000-0000-0000-0000-000000000001'
			AND b.id = '73000000-0000-0000-0000-000000000001'
		GROUP BY b.org_id, b.id, b.gross_minor, b.discount_minor, b.net_minor
	`).Scan(&lineGrossMatches, &netMatchesDiscount, &paymentsMatchNet); err != nil {
		t.Fatalf("check billing reconciliation: %v", err)
	}

	if !lineGrossMatches {
		t.Fatal("bill gross does not equal summed line totals")
	}
	if !netMatchesDiscount {
		t.Fatal("bill net does not equal gross minus discount")
	}
	if !paymentsMatchNet {
		t.Fatal("settled payments do not equal bill net")
	}
}
