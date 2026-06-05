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
