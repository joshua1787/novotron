package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

func TestProjectorProjectsBillAndReplaysDeterministically(t *testing.T) {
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
	if !billingProjectionSchemaReady(t, ctx, adminConn) {
		t.Skip("billing projection schema is not migrated")
	}

	fixture := seedBillingProjectionFixture(t, ctx, adminConn)
	eventIDs := seedBillingProjectionEvents(t, ctx, adminConn, fixture)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	projector := NewProjector(appDB)
	outboxPayload := mustMarshalJSON(t, map[string]any{
		"event_id": eventIDs[len(eventIDs)-1],
		"org_id":   fixture.OrgID,
	})
	if err := projector.ProjectOutboxEvent(ctx, outboxPayload); err != nil {
		t.Fatalf("ProjectOutboxEvent: %v", err)
	}

	assertProjectedBill(t, ctx, adminConn, fixture)

	if err := projector.ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("ProjectBill replay: %v", err)
	}

	assertProjectedBill(t, ctx, adminConn, fixture)
}

func TestProjectorFlagsPostPaymentEditAndEmitsSignal(t *testing.T) {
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
	if !billingProjectionSchemaReady(t, ctx, adminConn) {
		t.Skip("billing projection schema is not migrated")
	}

	fixture := seedBillingProjectionFixture(t, ctx, adminConn)
	eventIDs := seedBillingProjectionEvents(t, ctx, adminConn, fixture)
	postPaymentEventID := seedPostPaymentLineAddedEvent(t, ctx, adminConn, fixture, len(eventIDs)+1)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	projector := NewProjector(appDB)
	outboxPayload := mustMarshalJSON(t, map[string]any{
		"event_id": postPaymentEventID,
		"org_id":   fixture.OrgID,
	})
	if err := projector.ProjectOutboxEvent(ctx, outboxPayload); err != nil {
		t.Fatalf("ProjectOutboxEvent: %v", err)
	}

	assertPostPaymentEditedBill(t, ctx, adminConn, fixture)
	assertPostPaymentEditSignal(t, ctx, adminConn, fixture, postPaymentEventID, 1)
	assertPaymentEventStillPresent(t, ctx, adminConn, eventIDs[len(eventIDs)-1], fixture)

	if err := projector.ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("ProjectBill replay: %v", err)
	}
	assertPostPaymentEditedBill(t, ctx, adminConn, fixture)
	assertPostPaymentEditSignal(t, ctx, adminConn, fixture, postPaymentEventID, 1)
}

func TestProjectorDerivesRecipeConsumedStockEvents(t *testing.T) {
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
	if !billingProjectionSchemaReady(t, ctx, adminConn) {
		t.Skip("billing projection schema is not migrated")
	}

	fixture := seedBillingProjectionFixture(t, ctx, adminConn)
	ingredientID := seedBillingProjectionRecipe(t, ctx, adminConn, fixture)
	eventIDs := seedBillingProjectionEvents(t, ctx, adminConn, fixture)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	projector := NewProjector(appDB)
	outboxPayload := mustMarshalJSON(t, map[string]any{
		"event_id": eventIDs[len(eventIDs)-1],
		"org_id":   fixture.OrgID,
	})
	if err := projector.ProjectOutboxEvent(ctx, outboxPayload); err != nil {
		t.Fatalf("ProjectOutboxEvent: %v", err)
	}

	assertRecipeConsumedStockEvent(t, ctx, adminConn, fixture, ingredientID, "37.5000", 1)

	if err := projector.ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("ProjectBill replay: %v", err)
	}
	assertRecipeConsumedStockEvent(t, ctx, adminConn, fixture, ingredientID, "37.5000", 1)
}

type billingProjectionFixture struct {
	OrgID      string
	OutletID   string
	StaffID    string
	DeviceID   string
	BillID     string
	LineOneID  string
	LineTwoID  string
	PaymentID  string
	MenuItemID string
}

func billingProjectionSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.events') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.bill_lines') IS NOT NULL
			AND to_regclass('public.payments') IS NOT NULL
			AND to_regclass('public.jobs') IS NOT NULL
			AND to_regclass('public.recipes') IS NOT NULL
			AND to_regclass('public.stock_events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'stock_events_unique_ref_idx')
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check billing projection schema state: %v", err)
	}

	return migrated
}

func seedBillingProjectionFixture(t *testing.T, ctx context.Context, conn *sql.DB) billingProjectionFixture {
	t.Helper()

	fixture := billingProjectionFixture{
		OrgID:      randomBillingTestUUID(t),
		OutletID:   randomBillingTestUUID(t),
		StaffID:    randomBillingTestUUID(t),
		DeviceID:   randomBillingTestUUID(t),
		BillID:     randomBillingTestUUID(t),
		LineOneID:  randomBillingTestUUID(t),
		LineTwoID:  randomBillingTestUUID(t),
		PaymentID:  randomBillingTestUUID(t),
		MenuItemID: randomBillingTestUUID(t),
	}

	execBillingProjectionSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Billing Projection Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execBillingProjectionSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Billing Projection Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execBillingProjectionSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, consent_given_at)
		VALUES ($1, $2, $3, 'WAITER', 'Billing Projection Staff', 'test-pin-hash', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)
	execBillingProjectionSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version)
		VALUES ($1, $2, $3, 'billing-projection-public-key', 'ACTIVE', 1)
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID)

	return fixture
}

func seedBillingProjectionRecipe(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture) string {
	t.Helper()

	ingredientID := randomBillingTestUUID(t)
	execBillingProjectionSQL(t, ctx, conn, `
		INSERT INTO ingredients (id, org_id, name, unit)
		VALUES ($1, $2, 'Billing Projection Coffee Beans', 'g')
	`, ingredientID, fixture.OrgID)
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
		VALUES ($1, $2, $3, 'Billing Projection Filter Coffee', 500, 'Beverages', '996331', true)
	`, fixture.MenuItemID, fixture.OrgID, fixture.OutletID)
	execBillingProjectionSQL(t, ctx, conn, `
		INSERT INTO recipes (org_id, menu_item_id, ingredient_id, qty_per_unit)
		VALUES ($1, $2, $3, 12.5)
	`, fixture.OrgID, fixture.MenuItemID, ingredientID)

	return ingredientID
}

func seedBillingProjectionEvents(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture) []string {
	t.Helper()

	events := []struct {
		eventType string
		payload   map[string]any
	}{
		{
			eventType: EventBillOpened,
			payload: map[string]any{
				"bill_id":         fixture.BillID,
				"bill_number":     "BP-001",
				"place_of_supply": "KA",
			},
		},
		{
			eventType: EventLineAdded,
			payload: map[string]any{
				"bill_id":          fixture.BillID,
				"line_id":          fixture.LineOneID,
				"menu_item_id":     fixture.MenuItemID,
				"name":             "Filter Coffee",
				"qty":              2,
				"rate_minor":       500,
				"hsn_sac_code":     "996331",
				"taxable_minor":    1000,
				"cgst_rate":        2.5,
				"cgst_minor":       25,
				"sgst_rate":        2.5,
				"sgst_minor":       25,
				"igst_rate":        0,
				"igst_minor":       0,
				"line_total_minor": 1050,
			},
		},
		{
			eventType: EventLineAdded,
			payload: map[string]any{
				"bill_id":          fixture.BillID,
				"line_id":          fixture.LineTwoID,
				"menu_item_id":     fixture.MenuItemID,
				"name":             "Masala Dosa",
				"qty":              1,
				"rate_minor":       500,
				"hsn_sac_code":     "996331",
				"taxable_minor":    500,
				"cgst_rate":        0,
				"cgst_minor":       0,
				"sgst_rate":        0,
				"sgst_minor":       0,
				"igst_rate":        0,
				"igst_minor":       0,
				"line_total_minor": 500,
			},
		},
		{
			eventType: EventPaymentTaken,
			payload: map[string]any{
				"bill_id":      fixture.BillID,
				"payment_id":   fixture.PaymentID,
				"mode":         "CASH",
				"amount_minor": 1550,
				"settled":      true,
			},
		},
	}

	eventIDs := make([]string, 0, len(events))
	for index, event := range events {
		eventID := randomBillingTestUUID(t)
		eventIDs = append(eventIDs, eventID)
		execBillingProjectionSQL(t, ctx, conn, `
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
				payload,
				bill_id
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, $9::jsonb, $10)
		`,
			eventID,
			fixture.OrgID,
			fixture.OutletID,
			fixture.DeviceID,
			fixture.StaffID,
			index+1,
			time.Date(2026, time.June, 6, 11, index, 0, 0, time.UTC),
			event.eventType,
			string(mustMarshalJSON(t, event.payload)),
			fixture.BillID,
		)
	}

	return eventIDs
}

func seedPostPaymentLineAddedEvent(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture, localSeq int) string {
	t.Helper()

	eventID := randomBillingTestUUID(t)
	lineID := randomBillingTestUUID(t)
	execBillingProjectionSQL(t, ctx, conn, `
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
			payload,
			bill_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, $9::jsonb, $10)
	`,
		eventID,
		fixture.OrgID,
		fixture.OutletID,
		fixture.DeviceID,
		fixture.StaffID,
		localSeq,
		time.Date(2026, time.June, 6, 11, localSeq, 0, 0, time.UTC),
		EventLineAdded,
		string(mustMarshalJSON(t, map[string]any{
			"bill_id":          fixture.BillID,
			"line_id":          lineID,
			"menu_item_id":     fixture.MenuItemID,
			"name":             "Paid Bill Add-On",
			"qty":              1,
			"rate_minor":       250,
			"hsn_sac_code":     "996331",
			"taxable_minor":    250,
			"cgst_rate":        0,
			"cgst_minor":       0,
			"sgst_rate":        0,
			"sgst_minor":       0,
			"igst_rate":        0,
			"igst_minor":       0,
			"line_total_minor": 250,
		})),
		fixture.BillID,
	)

	return eventID
}

func assertProjectedBill(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture) {
	t.Helper()

	var status, paymentMode string
	var grossMinor, discountMinor, netMinor int64
	var editedAfterPayment bool
	if err := conn.QueryRowContext(ctx, `
		SELECT status, payment_mode, gross_minor, discount_minor, net_minor, edited_after_payment
		FROM bills
		WHERE id = $1
	`, fixture.BillID).Scan(&status, &paymentMode, &grossMinor, &discountMinor, &netMinor, &editedAfterPayment); err != nil {
		t.Fatalf("load projected bill: %v", err)
	}
	if status != "PAID" {
		t.Fatalf("bill status = %q, want PAID", status)
	}
	if paymentMode != "CASH" {
		t.Fatalf("payment_mode = %q, want CASH", paymentMode)
	}
	if grossMinor != 1550 || discountMinor != 0 || netMinor != 1550 {
		t.Fatalf("totals = gross %d discount %d net %d, want 1550/0/1550", grossMinor, discountMinor, netMinor)
	}
	if editedAfterPayment {
		t.Fatal("edited_after_payment = true, want false")
	}

	if count := countBillingProjectionRows(t, ctx, conn, `SELECT count(*) FROM bill_lines WHERE bill_id = $1`, fixture.BillID); count != 2 {
		t.Fatalf("projected bill lines = %d, want 2", count)
	}
	if count := countBillingProjectionRows(t, ctx, conn, `SELECT count(*) FROM payments WHERE bill_id = $1`, fixture.BillID); count != 1 {
		t.Fatalf("projected payments = %d, want 1", count)
	}
}

func assertPostPaymentEditedBill(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture) {
	t.Helper()

	var status string
	var grossMinor, discountMinor, netMinor, valueBeforeMinor, valueAfterMinor int64
	var editedAfterPayment bool
	var editedAt sql.NullTime
	if err := conn.QueryRowContext(ctx, `
		SELECT
			status,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			edited_after_payment,
			edited_at
		FROM bills
		WHERE id = $1
	`, fixture.BillID).Scan(&status, &grossMinor, &discountMinor, &netMinor, &valueBeforeMinor, &valueAfterMinor, &editedAfterPayment, &editedAt); err != nil {
		t.Fatalf("load post-payment edited bill: %v", err)
	}
	if status != "PAID" {
		t.Fatalf("bill status = %q, want PAID", status)
	}
	if grossMinor != 1800 || discountMinor != 0 || netMinor != 1800 {
		t.Fatalf("totals = gross %d discount %d net %d, want 1800/0/1800", grossMinor, discountMinor, netMinor)
	}
	if !editedAfterPayment {
		t.Fatal("edited_after_payment = false, want true")
	}
	if valueBeforeMinor != 1550 || valueAfterMinor != 1800 {
		t.Fatalf("edit values = before %d after %d, want 1550/1800", valueBeforeMinor, valueAfterMinor)
	}
	if !editedAt.Valid {
		t.Fatal("edited_at is NULL, want timestamp")
	}
	if count := countBillingProjectionRows(t, ctx, conn, `SELECT count(*) FROM bill_lines WHERE bill_id = $1`, fixture.BillID); count != 3 {
		t.Fatalf("projected bill lines = %d, want 3", count)
	}
	if count := countBillingProjectionRows(t, ctx, conn, `SELECT count(*) FROM payments WHERE bill_id = $1`, fixture.BillID); count != 1 {
		t.Fatalf("projected payments = %d, want 1", count)
	}
}

func assertPostPaymentEditSignal(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture, eventID string, wantCount int) {
	t.Helper()

	if count := countBillingProjectionRows(t, ctx, conn, `
		SELECT count(*)
		FROM outbox
		WHERE org_id = $1
			AND topic = $2
			AND payload->>'event_id' = $3
			AND payload->>'bill_id' = $4
			AND payload->>'signal' = $2
			AND payload->>'value_before_minor' = '1550'
			AND payload->>'value_after_minor' = '1800'
	`, fixture.OrgID, PostPaymentEditTopic, eventID, fixture.BillID); count != wantCount {
		t.Fatalf("post-payment edit signals = %d, want %d", count, wantCount)
	}
}

func assertPaymentEventStillPresent(t *testing.T, ctx context.Context, conn *sql.DB, paymentEventID string, fixture billingProjectionFixture) {
	t.Helper()

	var eventType, billID string
	var payloadBytes []byte
	if err := conn.QueryRowContext(ctx, `
		SELECT type, bill_id::text, payload
		FROM events
		WHERE event_id = $1
	`, paymentEventID).Scan(&eventType, &billID, &payloadBytes); err != nil {
		t.Fatalf("load original payment event: %v", err)
	}
	if eventType != EventPaymentTaken {
		t.Fatalf("payment event type = %q, want %q", eventType, EventPaymentTaken)
	}
	if billID != fixture.BillID {
		t.Fatalf("payment event bill_id = %q, want %q", billID, fixture.BillID)
	}

	var payload paymentTakenPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		t.Fatalf("decode original payment payload: %v", err)
	}
	if payload.BillID != fixture.BillID || payload.PaymentID != fixture.PaymentID || payload.Mode != "CASH" || payload.AmountMinor != 1550 || !payload.Settled {
		t.Fatalf("payment payload changed: %+v", payload)
	}
}

func assertRecipeConsumedStockEvent(t *testing.T, ctx context.Context, conn *sql.DB, fixture billingProjectionFixture, ingredientID string, qty string, wantCount int) {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM stock_events
		WHERE org_id = $1
			AND outlet_id = $2
			AND ingredient_id = $3
			AND type = 'RECIPE_CONSUMED'
			AND qty::text = $4
			AND ref = $5
	`, fixture.OrgID, fixture.OutletID, ingredientID, qty, fmt.Sprintf("bill:%s:ingredient:%s", fixture.BillID, ingredientID)).Scan(&count); err != nil {
		t.Fatalf("count recipe consumed stock events: %v", err)
	}
	if count != wantCount {
		t.Fatalf("recipe consumed stock events = %d, want %d", count, wantCount)
	}
}

func mustMarshalJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()

	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}

	return encoded
}

func countBillingProjectionRows(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) int {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		t.Fatalf("count billing projection rows: %v", err)
	}

	return count
}

func execBillingProjectionSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute billing projection SQL: %v", err)
	}
}

func randomBillingTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
