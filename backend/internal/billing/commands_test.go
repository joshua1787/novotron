package billing

import (
	"context"
	"database/sql"
	"encoding/json"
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

func TestBillingReverseRequiresManagerRole(t *testing.T) {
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
		BillNumber:    "BC-REV-WAITER-001",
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
		GSTRate:     tax.RateBPS(500),
	}); err != nil {
		t.Fatalf("AddLine: %v", err)
	}
	paymentEvent, err := service.TakePayment(ctx, actor, TakePaymentCommand{
		CommandMeta: billingCommandMeta(t, 3),
		BillID:      fixture.BillID,
		PaymentID:   fixture.PaymentID,
		Mode:        "cash",
		AmountMinor: 1050,
		Settled:     true,
	})
	if err != nil {
		t.Fatalf("TakePayment: %v", err)
	}

	_, err = service.Reverse(ctx, actor, ReverseCommand{
		CommandMeta:     billingCommandMeta(t, 4),
		BillID:          fixture.BillID,
		OriginalEventID: paymentEvent.EventID,
		Reason:          "customer refund",
	})
	if !errors.Is(err, ErrManagerRequired) {
		t.Fatalf("Reverse error = %v, want ErrManagerRequired", err)
	}
}

func TestBillingReverseProjectsNetZeroAndKeepsOriginalPaymentEvent(t *testing.T) {
	ctx, adminConn, appDB := openBillingCommandTestDB(t)
	defer appDB.Close()
	defer closeBillingCommandAdmin(t, adminConn)

	fixture := seedBillingProjectionFixture(t, ctx, adminConn)
	seedBillingCommandStaffRole(t, ctx, adminConn, fixture, "MANAGER")
	seedBillingCommandMenuItem(t, ctx, adminConn, fixture, 1000)

	service := NewCommandService(appDB)
	actor := billingCommandActor(fixture)
	if _, err := service.Open(ctx, actor, OpenCommand{
		CommandMeta:   billingCommandMeta(t, 1),
		BillID:        fixture.BillID,
		BillNumber:    "BC-REV-001",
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
		GSTRate:     tax.RateBPS(500),
	}); err != nil {
		t.Fatalf("AddLine: %v", err)
	}
	paymentEvent, err := service.TakePayment(ctx, actor, TakePaymentCommand{
		CommandMeta: billingCommandMeta(t, 3),
		BillID:      fixture.BillID,
		PaymentID:   fixture.PaymentID,
		Mode:        "cash",
		AmountMinor: 1050,
		Settled:     true,
	})
	if err != nil {
		t.Fatalf("TakePayment: %v", err)
	}
	reversalEvent, err := service.Reverse(ctx, actor, ReverseCommand{
		CommandMeta:     billingCommandMeta(t, 4),
		BillID:          fixture.BillID,
		OriginalEventID: paymentEvent.EventID,
		Reason:          "customer refund",
	})
	if err != nil {
		t.Fatalf("Reverse: %v", err)
	}

	projector := NewProjector(appDB)
	if err := projector.ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("ProjectBill: %v", err)
	}

	assertBillingReverseProjection(t, ctx, adminConn, fixture)
	assertBillingCommandEventTypes(t, ctx, adminConn, fixture, []string{
		EventBillOpened,
		EventLineAdded,
		EventPaymentTaken,
		EventBillReversed,
	})
	assertBillingOriginalPaymentEvent(t, ctx, adminConn, fixture, paymentEvent.EventID, 1050)
	assertBillingReversalEventLink(t, ctx, adminConn, reversalEvent.EventID, paymentEvent.EventID, fixture.BillID)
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

func seedBillingCommandStaffRole(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture, role string) {
	t.Helper()

	execBillingProjectionSQL(t, ctx, conn, `
		UPDATE staff
		SET role = $1
		WHERE org_id = $2
			AND id = $3
	`, role, fixture.OrgID, fixture.StaffID)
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

func assertBillingReverseProjection(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture) {
	t.Helper()

	var status string
	var paymentMode sql.NullString
	var grossMinor, discountMinor, netMinor int64
	if err := conn.QueryRowContext(ctx, `
		SELECT status, payment_mode, gross_minor, discount_minor, net_minor
		FROM bills
		WHERE id = $1
	`, fixture.BillID).Scan(&status, &paymentMode, &grossMinor, &discountMinor, &netMinor); err != nil {
		t.Fatalf("load reversed projected bill: %v", err)
	}
	if status != "CANCELLED" {
		t.Fatalf("bill status = %q, want CANCELLED", status)
	}
	if paymentMode.Valid {
		t.Fatalf("payment mode = %q, want NULL", paymentMode.String)
	}
	if grossMinor != 1050 || discountMinor != 1050 || netMinor != 0 {
		t.Fatalf("reversed totals = gross %d discount %d net %d, want 1050/1050/0", grossMinor, discountMinor, netMinor)
	}

	if count := countBillingProjectionRows(t, ctx, conn, `SELECT count(*) FROM bill_lines WHERE bill_id = $1`, fixture.BillID); count != 1 {
		t.Fatalf("reversed projected bill lines = %d, want 1", count)
	}
	if count := countBillingProjectionRows(t, ctx, conn, `SELECT count(*) FROM payments WHERE bill_id = $1`, fixture.BillID); count != 0 {
		t.Fatalf("reversed projected payments = %d, want 0", count)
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

func assertBillingOriginalPaymentEvent(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture, eventID string, amountMinor int64) {
	t.Helper()

	var eventType, billID string
	var payloadBytes []byte
	if err := conn.QueryRowContext(ctx, `
		SELECT type, bill_id::text, payload
		FROM events
		WHERE event_id = $1
	`, eventID).Scan(&eventType, &billID, &payloadBytes); err != nil {
		t.Fatalf("load original command payment event: %v", err)
	}
	if eventType != EventPaymentTaken {
		t.Fatalf("payment event type = %q, want %q", eventType, EventPaymentTaken)
	}
	if billID != fixture.BillID {
		t.Fatalf("payment event bill_id = %q, want %q", billID, fixture.BillID)
	}

	var payload paymentTakenPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		t.Fatalf("decode original command payment payload: %v", err)
	}
	if payload.BillID != fixture.BillID || payload.PaymentID != fixture.PaymentID || payload.Mode != "CASH" || payload.AmountMinor != amountMinor || !payload.Settled {
		t.Fatalf("payment payload changed: %+v", payload)
	}
}

func assertBillingReversalEventLink(t *testing.T, ctx context.Context, conn *sql.DB, reversalEventID string, originalEventID string, billID string) {
	t.Helper()

	var eventType string
	var payloadBytes []byte
	if err := conn.QueryRowContext(ctx, `
		SELECT type, payload
		FROM events
		WHERE event_id = $1
	`, reversalEventID).Scan(&eventType, &payloadBytes); err != nil {
		t.Fatalf("load reversal event: %v", err)
	}
	if eventType != EventBillReversed {
		t.Fatalf("reversal event type = %q, want %q", eventType, EventBillReversed)
	}

	var payload billReversedPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		t.Fatalf("decode reversal payload: %v", err)
	}
	if payload.BillID != billID || payload.OriginalEventID != originalEventID {
		t.Fatalf("reversal payload = %+v, want bill_id %s original_event_id %s", payload, billID, originalEventID)
	}
}
