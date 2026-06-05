package stock

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

func TestRecordManualStockEvent(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	adminConn := openStockAdminConn(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !stockSchemaReady(t, ctx, adminConn) {
		t.Skip("stock schema is not migrated")
	}

	fixture := seedStockFixture(t, ctx, adminConn)
	defer cleanupStockFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewService(appDB)
	event, err := service.RecordPurchaseIn(ctx, RecordCommand{
		OrgID:        fixture.OrgID,
		OutletID:     fixture.OutletID,
		IngredientID: fixture.BeansID,
		Qty:          "1000.2500",
		Ref:          "purchase-note-100",
		CreatedAt:    time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("RecordPurchaseIn: %v", err)
	}

	if event.Type != EventPurchaseIn || event.Qty != "1000.2500" || event.Ref != "purchase-note-100" || event.ServerSeq == 0 {
		t.Fatalf("event = %+v, want persisted PURCHASE_IN with sequence", event)
	}
	assertStockEvent(t, ctx, adminConn, fixture.OrgID, fixture.BeansID, EventPurchaseIn, "1000.2500", "purchase-note-100", 1)
}

func TestDeriveRecipeConsumedForPaidBill(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	adminConn := openStockAdminConn(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !stockSchemaReady(t, ctx, adminConn) {
		t.Skip("stock schema is not migrated")
	}

	fixture := seedStockFixture(t, ctx, adminConn)
	seedRecipeFixture(t, ctx, adminConn, fixture)
	defer cleanupStockFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewService(appDB)
	events, err := service.DeriveRecipeConsumedForPaidBill(ctx, fixture.OrgID, fixture.BillID)
	if err != nil {
		t.Fatalf("DeriveRecipeConsumedForPaidBill: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("derived events = %d, want 2", len(events))
	}

	assertStockEvent(t, ctx, adminConn, fixture.OrgID, fixture.BeansID, EventRecipeConsumed, "25.0000", recipeRef(fixture.BillID, fixture.BeansID), 1)
	assertStockEvent(t, ctx, adminConn, fixture.OrgID, fixture.MilkID, EventRecipeConsumed, "155.0000", recipeRef(fixture.BillID, fixture.MilkID), 1)

	events, err = service.DeriveRecipeConsumedForPaidBill(ctx, fixture.OrgID, fixture.BillID)
	if err != nil {
		t.Fatalf("DeriveRecipeConsumedForPaidBill replay: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("derived events on replay = %d, want 2", len(events))
	}
	assertStockEvent(t, ctx, adminConn, fixture.OrgID, fixture.BeansID, EventRecipeConsumed, "25.0000", recipeRef(fixture.BillID, fixture.BeansID), 1)
	assertStockEvent(t, ctx, adminConn, fixture.OrgID, fixture.MilkID, EventRecipeConsumed, "155.0000", recipeRef(fixture.BillID, fixture.MilkID), 1)
}

type stockFixture struct {
	OrgID        string
	OutletID     string
	StaffID      string
	BeansID      string
	MilkID       string
	CoffeeItemID string
	TeaItemID    string
	BillID       string
	LineOneID    string
	LineTwoID    string
}

func openStockAdminConn(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	if err := conn.PingContext(ctx); err != nil {
		if closeErr := conn.Close(); closeErr != nil {
			t.Fatalf("close unavailable admin database: %v", closeErr)
		}
		t.Skipf("admin database unavailable: %v", err)
	}

	return conn
}

func stockSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.stock_events') IS NOT NULL
			AND to_regclass('public.recipes') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.bill_lines') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'stock_events_unique_ref_idx')
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check stock schema state: %v", err)
	}

	return migrated
}

func seedStockFixture(t *testing.T, ctx context.Context, conn *sql.DB) stockFixture {
	t.Helper()

	fixture := stockFixture{
		OrgID:        randomStockTestUUID(t),
		OutletID:     randomStockTestUUID(t),
		StaffID:      randomStockTestUUID(t),
		BeansID:      randomStockTestUUID(t),
		MilkID:       randomStockTestUUID(t),
		CoffeeItemID: randomStockTestUUID(t),
		TeaItemID:    randomStockTestUUID(t),
		BillID:       randomStockTestUUID(t),
		LineOneID:    randomStockTestUUID(t),
		LineTwoID:    randomStockTestUUID(t),
	}

	execStockSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Stock Service Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execStockSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Stock Service Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execStockSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, consent_given_at)
		VALUES ($1, $2, $3, 'WAITER', 'Stock Service Staff', 'test-pin-hash', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)
	execStockSQL(t, ctx, conn, `
		INSERT INTO ingredients (id, org_id, name, unit)
		VALUES
			($1, $2, 'Coffee Beans', 'g'),
			($3, $2, 'Milk', 'ml')
	`, fixture.BeansID, fixture.OrgID, fixture.MilkID)

	return fixture
}

func seedRecipeFixture(t *testing.T, ctx context.Context, conn *sql.DB, fixture stockFixture) {
	t.Helper()

	execStockSQL(t, ctx, conn, `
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
			($1, $2, $3, 'Filter Coffee', 5000, 'Beverages', '996331', true),
			($4, $2, $3, 'Masala Tea', 4000, 'Beverages', '996331', true)
	`, fixture.CoffeeItemID, fixture.OrgID, fixture.OutletID, fixture.TeaItemID)
	execStockSQL(t, ctx, conn, `
		INSERT INTO recipes (org_id, menu_item_id, ingredient_id, qty_per_unit)
		VALUES
			($1, $2, $3, 12.5),
			($1, $2, $4, 40),
			($1, $5, $4, 25)
	`, fixture.OrgID, fixture.CoffeeItemID, fixture.BeansID, fixture.MilkID, fixture.TeaItemID)
	execStockSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, 'STOCK-001', $4, 'PAID', 'CASH', 22000, 0, 22000, 22000, 22000, 'KA', now())
	`, fixture.BillID, fixture.OrgID, fixture.OutletID, fixture.StaffID)
	execStockSQL(t, ctx, conn, `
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
			($1, $2, $3, $4, 'Filter Coffee', 2, 5000, '996331', 10000, 0, 0, 0, 0, 0, 0, 10000),
			($5, $2, $3, $6, 'Masala Tea', 3, 4000, '996331', 12000, 0, 0, 0, 0, 0, 0, 12000)
	`, fixture.LineOneID, fixture.BillID, fixture.OrgID, fixture.CoffeeItemID, fixture.LineTwoID, fixture.TeaItemID)
}

func assertStockEvent(t *testing.T, ctx context.Context, conn *sql.DB, orgID, ingredientID, eventType, qty, ref string, wantCount int) {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM stock_events
		WHERE org_id = $1
			AND ingredient_id = $2
			AND type = $3
			AND qty::text = $4
			AND COALESCE(ref, '') = $5
	`, orgID, ingredientID, eventType, qty, ref).Scan(&count); err != nil {
		t.Fatalf("count stock events: %v", err)
	}
	if count != wantCount {
		t.Fatalf("%s stock events for %s = %d, want %d", eventType, ingredientID, count, wantCount)
	}
}

func cleanupStockFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	execStockSQL(t, ctx, conn, `DELETE FROM stock_events WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM bill_lines WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM payments WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM bills WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM recipes WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM menu_items WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM ingredients WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM devices WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM staff WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM outlets WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM organizations WHERE id = $1`, orgID)
}

func execStockSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute stock SQL: %v", err)
	}
}

func recipeRef(billID string, ingredientID string) string {
	return fmt.Sprintf("bill:%s:ingredient:%s", billID, ingredientID)
}

func randomStockTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
