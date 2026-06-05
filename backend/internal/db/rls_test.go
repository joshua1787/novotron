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

const (
	rlsOrgA           = "15000000-0000-0000-0000-000000000001"
	rlsOrgB           = "15000000-0000-0000-0000-000000000002"
	rlsOutletB        = "25000000-0000-0000-0000-000000000002"
	rlsStaffB         = "45000000-0000-0000-0000-000000000002"
	rlsMismatchedBill = "76000000-0000-0000-0000-000000000003"
)

const (
	stockRLSOrgA                 = "16000000-0000-0000-0000-000000000001"
	stockRLSOrgB                 = "16000000-0000-0000-0000-000000000002"
	stockRLSMismatchedIngredient = "86000000-0000-0000-0000-000000000003"
)

const (
	alertsRLSOrgA           = "18000000-0000-0000-0000-000000000001"
	alertsRLSOrgB           = "18000000-0000-0000-0000-000000000002"
	alertsRLSOutletB        = "28000000-0000-0000-0000-000000000002"
	alertsRLSStaffB         = "48000000-0000-0000-0000-000000000002"
	alertsRLSMismatchedTask = "9e000000-0000-0000-0000-000000000003"
)

func TestTenantRLSPolicies(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()

	if err := adminConn.PingContext(ctx); err != nil {
		t.Skipf("admin database unavailable: %v", err)
	}

	var migrated bool
	if err := adminConn.QueryRowContext(ctx, `
		SELECT to_regclass('public.bills') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check RLS migration state: %v", err)
	}
	if !migrated {
		t.Skip("RLS tenant policy migration is not applied")
	}

	assertAppRoleCannotBypassRLS(t, ctx, adminConn)

	cleanupRLSFixtures(t, ctx, adminConn)
	defer cleanupRLSFixtures(t, ctx, adminConn)
	seedRLSFixtures(t, ctx, adminConn)

	appConn, err := sql.Open("pgx", appDSN)
	if err != nil {
		t.Fatalf("open app database: %v", err)
	}
	defer func() {
		if err := appConn.Close(); err != nil {
			t.Fatalf("close app database: %v", err)
		}
	}()

	if err := appConn.PingContext(ctx); err != nil {
		t.Skipf("app database unavailable: %v", err)
	}

	appTx, err := appConn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin app transaction: %v", err)
	}
	defer rollbackTestTx(t, appTx)

	setCurrentOrg(t, ctx, appTx, rlsOrgA)
	assertBillVisibilityScopedToOrg(t, ctx, appTx)
	assertMismatchedOrgInsertRejected(t, ctx, appTx)
}

func TestStockTenantRLSPolicies(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()

	if err := adminConn.PingContext(ctx); err != nil {
		t.Skipf("admin database unavailable: %v", err)
	}

	var migrated bool
	if err := adminConn.QueryRowContext(ctx, `
		SELECT to_regclass('public.stock_events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check stock RLS migration state: %v", err)
	}
	if !migrated {
		t.Skip("stock RLS migration is not applied")
	}

	cleanupStockRLSFixtures(t, ctx, adminConn)
	defer cleanupStockRLSFixtures(t, ctx, adminConn)
	seedStockRLSFixtures(t, ctx, adminConn)

	appConn, err := sql.Open("pgx", appDSN)
	if err != nil {
		t.Fatalf("open app database: %v", err)
	}
	defer func() {
		if err := appConn.Close(); err != nil {
			t.Fatalf("close app database: %v", err)
		}
	}()

	if err := appConn.PingContext(ctx); err != nil {
		t.Skipf("app database unavailable: %v", err)
	}

	appTx, err := appConn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin app transaction: %v", err)
	}
	defer rollbackTestTx(t, appTx)

	setCurrentOrg(t, ctx, appTx, stockRLSOrgA)
	assertStockVisibilityScopedToOrg(t, ctx, appTx)
	assertMismatchedIngredientInsertRejected(t, ctx, appTx)
}

func TestAlertsTasksTenantRLSPolicies(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()

	if err := adminConn.PingContext(ctx); err != nil {
		t.Skipf("admin database unavailable: %v", err)
	}

	var migrated bool
	if err := adminConn.QueryRowContext(ctx, `
		SELECT to_regclass('public.tasks') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check alerts tasks RLS migration state: %v", err)
	}
	if !migrated {
		t.Skip("alerts tasks RLS migration is not applied")
	}

	cleanupAlertsTasksRLSFixtures(t, ctx, adminConn)
	defer cleanupAlertsTasksRLSFixtures(t, ctx, adminConn)
	seedAlertsTasksRLSFixtures(t, ctx, adminConn)

	appConn, err := sql.Open("pgx", appDSN)
	if err != nil {
		t.Fatalf("open app database: %v", err)
	}
	defer func() {
		if err := appConn.Close(); err != nil {
			t.Fatalf("close app database: %v", err)
		}
	}()

	if err := appConn.PingContext(ctx); err != nil {
		t.Skipf("app database unavailable: %v", err)
	}

	appTx, err := appConn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin app transaction: %v", err)
	}
	defer rollbackTestTx(t, appTx)

	setCurrentOrg(t, ctx, appTx, alertsRLSOrgA)
	assertAlertsTasksVisibilityScopedToOrg(t, ctx, appTx)
	assertMismatchedTaskInsertRejected(t, ctx, appTx)
}

func assertAppRoleCannotBypassRLS(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	var bypassesRLS bool
	if err := conn.QueryRowContext(ctx, `
		SELECT rolbypassrls
		FROM pg_roles
		WHERE rolname = 'novotron_app'
	`).Scan(&bypassesRLS); err != nil {
		t.Fatalf("check novotron_app BYPASSRLS: %v", err)
	}
	if bypassesRLS {
		t.Fatal("novotron_app has BYPASSRLS")
	}
}

func seedRLSFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES
			('15000000-0000-0000-0000-000000000001', 'RLS Org A', '29ABCDE1234F1Z5'),
			('15000000-0000-0000-0000-000000000002', 'RLS Org B', '29ABCDE1234F1Z6')
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES
			(
				'25000000-0000-0000-0000-000000000001',
				'15000000-0000-0000-0000-000000000001',
				'RLS Outlet A',
				'Bengaluru',
				'29ABCDE1234F1Z5',
				'KA'
			),
			(
				'25000000-0000-0000-0000-000000000002',
				'15000000-0000-0000-0000-000000000002',
				'RLS Outlet B',
				'Bengaluru',
				'29ABCDE1234F1Z6',
				'KA'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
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
		VALUES
			(
				'45000000-0000-0000-0000-000000000001',
				'15000000-0000-0000-0000-000000000001',
				'25000000-0000-0000-0000-000000000001',
				'CASHIER',
				'RLS Cashier A',
				'hashed-pin-a',
				'ACTIVE',
				now()
			),
			(
				'45000000-0000-0000-0000-000000000002',
				'15000000-0000-0000-0000-000000000002',
				'25000000-0000-0000-0000-000000000002',
				'CASHIER',
				'RLS Cashier B',
				'hashed-pin-b',
				'ACTIVE',
				now()
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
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
		VALUES
			(
				'76000000-0000-0000-0000-000000000001',
				'15000000-0000-0000-0000-000000000001',
				'25000000-0000-0000-0000-000000000001',
				'RLS-A-0001',
				'45000000-0000-0000-0000-000000000001',
				'DRAFT',
				1000,
				0,
				1000,
				1000,
				1000,
				'KA'
			),
			(
				'76000000-0000-0000-0000-000000000002',
				'15000000-0000-0000-0000-000000000002',
				'25000000-0000-0000-0000-000000000002',
				'RLS-B-0001',
				'45000000-0000-0000-0000-000000000002',
				'DRAFT',
				2000,
				0,
				2000,
				2000,
				2000,
				'KA'
			)
	`)
}

func seedStockRLSFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES
			('16000000-0000-0000-0000-000000000001', 'Stock RLS Org A', '29ABCDE1234F1Z5'),
			('16000000-0000-0000-0000-000000000002', 'Stock RLS Org B', '29ABCDE1234F1Z6')
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES
			(
				'26000000-0000-0000-0000-000000000001',
				'16000000-0000-0000-0000-000000000001',
				'Stock RLS Outlet A',
				'Bengaluru',
				'29ABCDE1234F1Z5',
				'KA'
			),
			(
				'26000000-0000-0000-0000-000000000002',
				'16000000-0000-0000-0000-000000000002',
				'Stock RLS Outlet B',
				'Bengaluru',
				'29ABCDE1234F1Z6',
				'KA'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO ingredients (id, org_id, name, unit)
		VALUES
			(
				'86000000-0000-0000-0000-000000000001',
				'16000000-0000-0000-0000-000000000001',
				'Rice A',
				'g'
			),
			(
				'86000000-0000-0000-0000-000000000002',
				'16000000-0000-0000-0000-000000000002',
				'Rice B',
				'g'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO menu_items (
			id,
			org_id,
			outlet_id,
			name,
			price_minor,
			category,
			hsn_sac_code,
			active
		)
		VALUES
			(
				'88000000-0000-0000-0000-000000000001',
				'16000000-0000-0000-0000-000000000001',
				'26000000-0000-0000-0000-000000000001',
				'Meal A',
				12000,
				'Meals',
				'996331',
				true
			),
			(
				'88000000-0000-0000-0000-000000000002',
				'16000000-0000-0000-0000-000000000002',
				'26000000-0000-0000-0000-000000000002',
				'Meal B',
				12000,
				'Meals',
				'996331',
				true
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO recipes (
			id,
			org_id,
			menu_item_id,
			ingredient_id,
			qty_per_unit
		)
		VALUES
			(
				'89000000-0000-0000-0000-000000000001',
				'16000000-0000-0000-0000-000000000001',
				'88000000-0000-0000-0000-000000000001',
				'86000000-0000-0000-0000-000000000001',
				150
			),
			(
				'89000000-0000-0000-0000-000000000002',
				'16000000-0000-0000-0000-000000000002',
				'88000000-0000-0000-0000-000000000002',
				'86000000-0000-0000-0000-000000000002',
				150
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO stock_events (
			id,
			org_id,
			outlet_id,
			ingredient_id,
			type,
			qty,
			ref
		)
		VALUES
			(
				'8b000000-0000-0000-0000-000000000001',
				'16000000-0000-0000-0000-000000000001',
				'26000000-0000-0000-0000-000000000001',
				'86000000-0000-0000-0000-000000000001',
				'PURCHASE_IN',
				5000,
				'stock-rls-a'
			),
			(
				'8b000000-0000-0000-0000-000000000002',
				'16000000-0000-0000-0000-000000000002',
				'26000000-0000-0000-0000-000000000002',
				'86000000-0000-0000-0000-000000000002',
				'PURCHASE_IN',
				5000,
				'stock-rls-b'
			)
	`)
}

func cleanupStockRLSFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM stock_events
		WHERE org_id IN (
			'16000000-0000-0000-0000-000000000001',
			'16000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM recipes
		WHERE org_id IN (
			'16000000-0000-0000-0000-000000000001',
			'16000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM menu_items
		WHERE org_id IN (
			'16000000-0000-0000-0000-000000000001',
			'16000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM ingredients
		WHERE org_id IN (
			'16000000-0000-0000-0000-000000000001',
			'16000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM outlets
		WHERE org_id IN (
			'16000000-0000-0000-0000-000000000001',
			'16000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM organizations
		WHERE id IN (
			'16000000-0000-0000-0000-000000000001',
			'16000000-0000-0000-0000-000000000002'
		)
	`)
}

func seedAlertsTasksRLSFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES
			('18000000-0000-0000-0000-000000000001', 'Alerts RLS Org A', '29ABCDE1234F1Z5'),
			('18000000-0000-0000-0000-000000000002', 'Alerts RLS Org B', '29ABCDE1234F1Z6')
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES
			(
				'28000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'Alerts RLS Outlet A',
				'Bengaluru',
				'29ABCDE1234F1Z5',
				'KA'
			),
			(
				'28000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'Alerts RLS Outlet B',
				'Bengaluru',
				'29ABCDE1234F1Z6',
				'KA'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES
			(
				'38000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'OWNER',
				'owner-alerts-rls-a@example.test',
				'hashed-password-a',
				'ACTIVE'
			),
			(
				'38000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'OWNER',
				'owner-alerts-rls-b@example.test',
				'hashed-password-b',
				'ACTIVE'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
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
		VALUES
			(
				'48000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'28000000-0000-0000-0000-000000000001',
				'MANAGER',
				'Alerts RLS Manager A',
				'hashed-pin-a',
				'ACTIVE',
				now()
			),
			(
				'48000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'28000000-0000-0000-0000-000000000002',
				'MANAGER',
				'Alerts RLS Manager B',
				'hashed-pin-b',
				'ACTIVE',
				now()
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status)
		VALUES
			(
				'68000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'28000000-0000-0000-0000-000000000001',
				'alerts-rls-public-key-a',
				'ACTIVE'
			),
			(
				'68000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'28000000-0000-0000-0000-000000000002',
				'alerts-rls-public-key-b',
				'ACTIVE'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO event_idempotency_keys (device_id, local_seq, event_id, org_id)
		VALUES
			(
				'68000000-0000-0000-0000-000000000001',
				1,
				'78000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001'
			),
			(
				'68000000-0000-0000-0000-000000000002',
				1,
				'78000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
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
			sample_size
		)
		VALUES
			(
				'8d000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'28000000-0000-0000-0000-000000000001',
				'48000000-0000-0000-0000-000000000001',
				'void_rate',
				'dinner',
				'last_28_days',
				0.02,
				0.005,
				28
			),
			(
				'8d000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'28000000-0000-0000-0000-000000000002',
				'48000000-0000-0000-0000-000000000002',
				'void_rate',
				'dinner',
				'last_28_days',
				0.02,
				0.005,
				28
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO alerts (
			id,
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			summary_text,
			evidence
		)
		VALUES
			(
				'9b000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'28000000-0000-0000-0000-000000000001',
				'void_spike',
				'critical',
				'48000000-0000-0000-0000-000000000001',
				'Void rate is above baseline.',
				'{"count":3}'::jsonb
			),
			(
				'9b000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'28000000-0000-0000-0000-000000000002',
				'void_spike',
				'critical',
				'48000000-0000-0000-0000-000000000002',
				'Void rate is above baseline.',
				'{"count":3}'::jsonb
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO alert_evidence_events (alert_id, org_id, event_id)
		VALUES
			(
				'9b000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'78000000-0000-0000-0000-000000000001'
			),
			(
				'9b000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'78000000-0000-0000-0000-000000000002'
			)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		INSERT INTO tasks (
			id,
			org_id,
			outlet_id,
			alert_id,
			assignee_staff_id,
			title,
			detail
		)
		VALUES
			(
				'9c000000-0000-0000-0000-000000000001',
				'18000000-0000-0000-0000-000000000001',
				'28000000-0000-0000-0000-000000000001',
				'9b000000-0000-0000-0000-000000000001',
				'48000000-0000-0000-0000-000000000001',
				'Review void spike',
				'Check suspicious voided bills from the dinner shift.'
			),
			(
				'9c000000-0000-0000-0000-000000000002',
				'18000000-0000-0000-0000-000000000002',
				'28000000-0000-0000-0000-000000000002',
				'9b000000-0000-0000-0000-000000000002',
				'48000000-0000-0000-0000-000000000002',
				'Review void spike',
				'Check suspicious voided bills from the dinner shift.'
			)
	`)
}

func cleanupAlertsTasksRLSFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM tasks
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM alert_evidence_events
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM baselines
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM alerts
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM event_idempotency_keys
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM devices
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM staff
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM users
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM outlets
		WHERE org_id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM organizations
		WHERE id IN (
			'18000000-0000-0000-0000-000000000001',
			'18000000-0000-0000-0000-000000000002'
		)
	`)
}

func cleanupRLSFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM payments
		WHERE org_id IN (
			'15000000-0000-0000-0000-000000000001',
			'15000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM bill_lines
		WHERE org_id IN (
			'15000000-0000-0000-0000-000000000001',
			'15000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM bills
		WHERE org_id IN (
			'15000000-0000-0000-0000-000000000001',
			'15000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM staff
		WHERE org_id IN (
			'15000000-0000-0000-0000-000000000001',
			'15000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM outlets
		WHERE org_id IN (
			'15000000-0000-0000-0000-000000000001',
			'15000000-0000-0000-0000-000000000002'
		)
	`)
	execDBSmokeSQL(t, ctx, conn, `
		DELETE FROM organizations
		WHERE id IN (
			'15000000-0000-0000-0000-000000000001',
			'15000000-0000-0000-0000-000000000002'
		)
	`)
}

func setCurrentOrg(t *testing.T, ctx context.Context, tx *sql.Tx, orgID string) {
	t.Helper()

	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.current_org', $1, true)`, orgID); err != nil {
		t.Fatalf("set current org: %v", err)
	}
}

func assertBillVisibilityScopedToOrg(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	var visibleBills int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM bills`).Scan(&visibleBills); err != nil {
		t.Fatalf("count visible bills: %v", err)
	}
	if visibleBills != 1 {
		t.Fatalf("visible bill count = %d, want 1", visibleBills)
	}

	var orgBBills int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM bills WHERE org_id = $1`, rlsOrgB).Scan(&orgBBills); err != nil {
		t.Fatalf("count org B bills from org A context: %v", err)
	}
	if orgBBills != 0 {
		t.Fatalf("org B bill count from org A context = %d, want 0", orgBBills)
	}
}

func assertStockVisibilityScopedToOrg(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	var visibleIngredients int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ingredients`).Scan(&visibleIngredients); err != nil {
		t.Fatalf("count visible ingredients: %v", err)
	}
	if visibleIngredients != 1 {
		t.Fatalf("visible ingredient count = %d, want 1", visibleIngredients)
	}

	var orgBIngredients int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ingredients WHERE org_id = $1`, stockRLSOrgB).Scan(&orgBIngredients); err != nil {
		t.Fatalf("count org B ingredients from org A context: %v", err)
	}
	if orgBIngredients != 0 {
		t.Fatalf("org B ingredient count from org A context = %d, want 0", orgBIngredients)
	}

	var visibleMenuItems int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM menu_items`).Scan(&visibleMenuItems); err != nil {
		t.Fatalf("count visible menu items: %v", err)
	}
	if visibleMenuItems != 1 {
		t.Fatalf("visible menu item count = %d, want 1", visibleMenuItems)
	}

	var orgBMenuItems int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM menu_items WHERE org_id = $1`, stockRLSOrgB).Scan(&orgBMenuItems); err != nil {
		t.Fatalf("count org B menu items from org A context: %v", err)
	}
	if orgBMenuItems != 0 {
		t.Fatalf("org B menu item count from org A context = %d, want 0", orgBMenuItems)
	}

	var visibleRecipes int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM recipes`).Scan(&visibleRecipes); err != nil {
		t.Fatalf("count visible recipes: %v", err)
	}
	if visibleRecipes != 1 {
		t.Fatalf("visible recipe count = %d, want 1", visibleRecipes)
	}

	var orgBRecipes int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM recipes WHERE org_id = $1`, stockRLSOrgB).Scan(&orgBRecipes); err != nil {
		t.Fatalf("count org B recipes from org A context: %v", err)
	}
	if orgBRecipes != 0 {
		t.Fatalf("org B recipe count from org A context = %d, want 0", orgBRecipes)
	}

	var visibleStockEvents int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM stock_events`).Scan(&visibleStockEvents); err != nil {
		t.Fatalf("count visible stock events: %v", err)
	}
	if visibleStockEvents != 1 {
		t.Fatalf("visible stock event count = %d, want 1", visibleStockEvents)
	}

	var orgBStockEvents int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM stock_events WHERE org_id = $1`, stockRLSOrgB).Scan(&orgBStockEvents); err != nil {
		t.Fatalf("count org B stock events from org A context: %v", err)
	}
	if orgBStockEvents != 0 {
		t.Fatalf("org B stock event count from org A context = %d, want 0", orgBStockEvents)
	}
}

func assertAlertsTasksVisibilityScopedToOrg(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	var visibleBaselines int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM baselines`).Scan(&visibleBaselines); err != nil {
		t.Fatalf("count visible baselines: %v", err)
	}
	if visibleBaselines != 1 {
		t.Fatalf("visible baseline count = %d, want 1", visibleBaselines)
	}

	var orgBBaselines int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM baselines WHERE org_id = $1`, alertsRLSOrgB).Scan(&orgBBaselines); err != nil {
		t.Fatalf("count org B baselines from org A context: %v", err)
	}
	if orgBBaselines != 0 {
		t.Fatalf("org B baseline count from org A context = %d, want 0", orgBBaselines)
	}

	var visibleAlerts int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM alerts`).Scan(&visibleAlerts); err != nil {
		t.Fatalf("count visible alerts: %v", err)
	}
	if visibleAlerts != 1 {
		t.Fatalf("visible alert count = %d, want 1", visibleAlerts)
	}

	var orgBAlerts int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM alerts WHERE org_id = $1`, alertsRLSOrgB).Scan(&orgBAlerts); err != nil {
		t.Fatalf("count org B alerts from org A context: %v", err)
	}
	if orgBAlerts != 0 {
		t.Fatalf("org B alert count from org A context = %d, want 0", orgBAlerts)
	}

	var visibleEvidence int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM alert_evidence_events`).Scan(&visibleEvidence); err != nil {
		t.Fatalf("count visible alert evidence events: %v", err)
	}
	if visibleEvidence != 1 {
		t.Fatalf("visible alert evidence event count = %d, want 1", visibleEvidence)
	}

	var orgBEvidence int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM alert_evidence_events WHERE org_id = $1`, alertsRLSOrgB).Scan(&orgBEvidence); err != nil {
		t.Fatalf("count org B alert evidence events from org A context: %v", err)
	}
	if orgBEvidence != 0 {
		t.Fatalf("org B alert evidence event count from org A context = %d, want 0", orgBEvidence)
	}

	var visibleTasks int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks`).Scan(&visibleTasks); err != nil {
		t.Fatalf("count visible tasks: %v", err)
	}
	if visibleTasks != 1 {
		t.Fatalf("visible task count = %d, want 1", visibleTasks)
	}

	var orgBTasks int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE org_id = $1`, alertsRLSOrgB).Scan(&orgBTasks); err != nil {
		t.Fatalf("count org B tasks from org A context: %v", err)
	}
	if orgBTasks != 0 {
		t.Fatalf("org B task count from org A context = %d, want 0", orgBTasks)
	}
}

func assertMismatchedOrgInsertRejected(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	_, err := tx.ExecContext(ctx, `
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
			$1,
			$2,
			$3,
			'RLS-B-MISMATCH',
			$4,
			'DRAFT',
			0,
			0,
			0,
			0,
			0,
			'KA'
		)
	`, rlsMismatchedBill, rlsOrgB, rlsOutletB, rlsStaffB)
	if err == nil {
		t.Fatal("mismatched org insert succeeded")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("mismatched org insert error type = %T, want *pgconn.PgError", err)
	}
	if pgErr.Code != "42501" {
		t.Fatalf("mismatched org insert SQLSTATE = %s, want 42501", pgErr.Code)
	}
}

func assertMismatchedIngredientInsertRejected(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	_, err := tx.ExecContext(ctx, `
		INSERT INTO ingredients (id, org_id, name, unit)
		VALUES ($1, $2, 'Blocked Ingredient', 'kg')
	`, stockRLSMismatchedIngredient, stockRLSOrgB)
	if err == nil {
		t.Fatal("mismatched ingredient insert succeeded")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("mismatched ingredient insert error type = %T, want *pgconn.PgError", err)
	}
	if pgErr.Code != "42501" {
		t.Fatalf("mismatched ingredient insert SQLSTATE = %s, want 42501", pgErr.Code)
	}
}

func assertMismatchedTaskInsertRejected(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()

	_, err := tx.ExecContext(ctx, `
		INSERT INTO tasks (
			id,
			org_id,
			outlet_id,
			assignee_staff_id,
			title,
			detail
		)
		VALUES ($1, $2, $3, $4, 'Blocked Task', 'This task belongs to another org.')
	`, alertsRLSMismatchedTask, alertsRLSOrgB, alertsRLSOutletB, alertsRLSStaffB)
	if err == nil {
		t.Fatal("mismatched task insert succeeded")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("mismatched task insert error type = %T, want *pgconn.PgError", err)
	}
	if pgErr.Code != "42501" {
		t.Fatalf("mismatched task insert SQLSTATE = %s, want 42501", pgErr.Code)
	}
}
