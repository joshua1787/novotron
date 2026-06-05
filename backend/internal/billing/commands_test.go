package billing

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/billing/tax"
	"novotron/backend/internal/db"
)

func TestBillingCommandsRejectWaiterDiscountOverMaxPercent(t *testing.T) {
	ctx, adminConn, appDB := openBillingCommandTestDB(t)
	defer appDB.Close()
	defer closeBillingCommandAdmin(t, adminConn)

	fixture := seedBillingProjectionFixture(t, ctx, adminConn)
	seedBillingCommandMenuItem(t, ctx, adminConn, fixture, 1000)

	service := NewCommandService(appDB)
	actor := billingCommandActor(fixture)
	if _, err := service.Open(ctx, actor, OpenCommand{
		CommandMeta:   billingCommandMeta(t, 1),
		BillID:        fixture.BillID,
		BillNumber:    "BC-OVER-001",
		PlaceOfSupply: "KA",
	}); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := service.AddLine(ctx, actor, AddLineCommand{
		CommandMeta: billingCommandMeta(t, 2),
		BillID:      fixture.BillID,
		LineID:      fixture.LineOneID,
		MenuItemID:  fixture.MenuItemID,
		QtyMillis:   1000,
		GSTRate:     500,
	}); err != nil {
		t.Fatalf("AddLine: %v", err)
	}

	_, err := service.ApplyDiscount(ctx, actor, ApplyDiscountCommand{
		CommandMeta:   billingCommandMeta(t, 3),
		BillID:        fixture.BillID,
		DiscountMinor: 100,
	})
	if !errors.Is(err, ErrDiscountNotPermitted) {
		t.Fatalf("ApplyDiscount error = %v, want ErrDiscountNotPermitted", err)
	}
}

func TestBillingCommandsEmitEventsThatProjectWithGST(t *testing.T) {
	ctx, adminConn, appDB := openBillingCommandTestDB(t)
	defer appDB.Close()
	defer closeBillingCommandAdmin(t, adminConn)

	fixture := seedBillingProjectionFixture(t, ctx, adminConn)
	seedBillingCommandMenuItem(t, ctx, adminConn, fixture, 500)

	service := NewCommandService(appDB)
	actor := billingCommandActor(fixture)
	if _, err := service.Open(ctx, actor, OpenCommand{
		CommandMeta:   billingCommandMeta(t, 1),
		BillID:        fixture.BillID,
		BillNumber:    "BC-FULL-001",
		PlaceOfSupply: "KA",
	}); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := service.AddLine(ctx, actor, AddLineCommand{
		CommandMeta: billingCommandMeta(t, 2),
		BillID:      fixture.BillID,
		LineID:      fixture.LineOneID,
		MenuItemID:  fixture.MenuItemID,
		QtyMillis:   2000,
		GSTRate:     tax.RateBPS(500),
	}); err != nil {
		t.Fatalf("AddLine: %v", err)
	}
	if _, err := service.ApplyDiscount(ctx, actor, ApplyDiscountCommand{
		CommandMeta:   billingCommandMeta(t, 3),
		BillID:        fixture.BillID,
		DiscountMinor: 50,
	}); err != nil {
		t.Fatalf("ApplyDiscount: %v", err)
	}
	if _, err := service.TakePayment(ctx, actor, TakePaymentCommand{
		CommandMeta: billingCommandMeta(t, 4),
		BillID:      fixture.BillID,
		PaymentID:   fixture.PaymentID,
		Mode:        "cash",
		AmountMinor: 1000,
		Settled:     true,
	}); err != nil {
		t.Fatalf("TakePayment: %v", err)
	}

	projector := NewProjector(appDB)
	if err := projector.ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("ProjectBill: %v", err)
	}

	assertBillingCommandProjection(t, ctx, adminConn, fixture)
	assertBillingCommandEventTypes(t, ctx, adminConn, fixture, []string{
		EventBillOpened,
		EventLineAdded,
		EventDiscountApplied,
		EventPaymentTaken,
	})
	if count := countBillingProjectionRows(t, ctx, adminConn, `
		SELECT count(*)
		FROM outbox
		WHERE org_id = $1
			AND topic IN ('events.bill_opened', 'events.line_added', 'events.discount_applied', 'events.payment_taken')
	`, fixture.OrgID); count != 4 {
		t.Fatalf("billing command outbox rows = %d, want 4", count)
	}
}

func openBillingCommandTestDB(t *testing.T) (context.Context, *sql.DB, *db.DB) {
	t.Helper()

	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	if err := adminConn.PingContext(ctx); err != nil {
		_ = adminConn.Close()
		t.Skipf("admin database unavailable: %v", err)
	}
	if !billingCommandSchemaReady(t, ctx, adminConn) {
		_ = adminConn.Close()
		t.Skip("billing command schema is not migrated")
	}

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		_ = adminConn.Close()
		t.Skipf("app database unavailable: %v", err)
	}

	return ctx, adminConn, appDB
}

func closeBillingCommandAdmin(t *testing.T, conn *sql.DB) {
	t.Helper()

	if err := conn.Close(); err != nil {
		t.Fatalf("close admin database: %v", err)
	}
}

func billingCommandSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.events') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.bill_lines') IS NOT NULL
			AND to_regclass('public.payments') IS NOT NULL
			AND to_regclass('public.outbox') IS NOT NULL
			AND to_regclass('public.jobs') IS NOT NULL
			AND to_regclass('public.menu_items') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check billing command schema state: %v", err)
	}

	return migrated
}

func seedBillingCommandMenuItem(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture, priceMinor int64) {
	t.Helper()

	execBillingProjectionSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, 'Filter Coffee', $4, 'Beverage', '996331', true)
	`, fixture.MenuItemID, fixture.OrgID, fixture.OutletID, priceMinor)
}

func billingCommandActor(fixture billingProjectionFixture) CommandActor {
	return CommandActor{
		OrgID:    fixture.OrgID,
		OutletID: fixture.OutletID,
		DeviceID: fixture.DeviceID,
		StaffID:  fixture.StaffID,
	}
}

func billingCommandMeta(t *testing.T, localSeq int64) CommandMeta {
	t.Helper()

	return CommandMeta{
		EventID:  randomBillingTestUUID(t),
		LocalSeq: localSeq,
		ClientTS: time.Date(2026, time.June, 6, 12, int(localSeq), 0, 0, time.UTC),
	}
}

func assertBillingCommandProjection(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture) {
	t.Helper()

	var status, paymentMode string
	var grossMinor, discountMinor, netMinor int64
	if err := conn.QueryRowContext(ctx, `
		SELECT status, payment_mode, gross_minor, discount_minor, net_minor
		FROM bills
		WHERE id = $1
	`, fixture.BillID).Scan(&status, &paymentMode, &grossMinor, &discountMinor, &netMinor); err != nil {
		t.Fatalf("load command projected bill: %v", err)
	}
	if status != "PAID" {
		t.Fatalf("bill status = %q, want PAID", status)
	}
	if paymentMode != "CASH" {
		t.Fatalf("payment mode = %q, want CASH", paymentMode)
	}
	if grossMinor != 1050 || discountMinor != 50 || netMinor != 1000 {
		t.Fatalf("totals = gross %d discount %d net %d, want 1050/50/1000", grossMinor, discountMinor, netMinor)
	}

	var taxableMinor, cgstMinor, sgstMinor, igstMinor, lineTotalMinor int64
	if err := conn.QueryRowContext(ctx, `
		SELECT taxable_minor, cgst_minor, sgst_minor, igst_minor, line_total_minor
		FROM bill_lines
		WHERE bill_id = $1
	`, fixture.BillID).Scan(&taxableMinor, &cgstMinor, &sgstMinor, &igstMinor, &lineTotalMinor); err != nil {
		t.Fatalf("load command projected line: %v", err)
	}
	if taxableMinor != 1000 || cgstMinor != 25 || sgstMinor != 25 || igstMinor != 0 || lineTotalMinor != 1050 {
		t.Fatalf("line tax = taxable %d cgst %d sgst %d igst %d total %d, want 1000/25/25/0/1050", taxableMinor, cgstMinor, sgstMinor, igstMinor, lineTotalMinor)
	}
}

func assertBillingCommandEventTypes(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture, want []string) {
	t.Helper()

	rows, err := conn.QueryContext(ctx, `
		SELECT type
		FROM events
		WHERE bill_id = $1
		ORDER BY server_seq
	`, fixture.BillID)
	if err != nil {
		t.Fatalf("query command event types: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Fatalf("close command event type rows: %v", err)
		}
	}()

	got := []string{}
	for rows.Next() {
		var eventType string
		if err := rows.Scan(&eventType); err != nil {
			t.Fatalf("scan command event type: %v", err)
		}
		got = append(got, eventType)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate command event types: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("event types = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("event types = %v, want %v", got, want)
		}
	}
}
