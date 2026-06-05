package shifts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/billing"
	"novotron/backend/internal/billing/tax"
	"novotron/backend/internal/db"
)

func TestShiftSessionOpenBillsCloseAttributesBills(t *testing.T) {
	ctx, adminConn, appDB := openShiftTestDB(t)
	defer appDB.Close()
	defer closeShiftAdmin(t, adminConn)

	fixture := seedShiftFixture(t, ctx, adminConn)

	shiftService := NewService(appDB)
	opened, err := shiftService.Open(ctx, fixture.devicePrincipal(), fixture.staffPrincipal(), OpenCommand{
		CommandMeta: CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 1,
			ClientTS: time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC),
		},
		ShiftSessionID: fixture.ShiftSessionID,
		OpenedAt:       time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Open shift: %v", err)
	}
	if opened.ID != fixture.ShiftSessionID || opened.Status != "OPEN" || opened.ClosedAt != nil {
		t.Fatalf("opened shift = %+v, want open session %s", opened, fixture.ShiftSessionID)
	}

	billingService := billing.NewCommandService(appDB)
	billingActor := billing.CommandActor{
		OrgID:    fixture.OrgID,
		OutletID: fixture.OutletID,
		DeviceID: fixture.DeviceID,
		StaffID:  fixture.StaffID,
	}
	if _, err := billingService.Open(ctx, billingActor, billing.OpenCommand{
		CommandMeta: billing.CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 2,
			ClientTS: time.Date(2026, time.June, 6, 9, 1, 0, 0, time.UTC),
		},
		BillID:         fixture.BillID,
		BillNumber:     "SHIFT-001",
		ShiftSessionID: fixture.ShiftSessionID,
		PlaceOfSupply:  "KA",
	}); err != nil {
		t.Fatalf("Open bill: %v", err)
	}
	if _, err := billingService.AddLine(ctx, billingActor, billing.AddLineCommand{
		CommandMeta: billing.CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 3,
			ClientTS: time.Date(2026, time.June, 6, 9, 2, 0, 0, time.UTC),
		},
		BillID:     fixture.BillID,
		LineID:     fixture.LineID,
		MenuItemID: fixture.MenuItemID,
		QtyMillis:  1000,
		GSTRate:    tax.RateBPS(500),
	}); err != nil {
		t.Fatalf("Add line: %v", err)
	}
	if _, err := billingService.TakePayment(ctx, billingActor, billing.TakePaymentCommand{
		CommandMeta: billing.CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 4,
			ClientTS: time.Date(2026, time.June, 6, 9, 3, 0, 0, time.UTC),
		},
		BillID:      fixture.BillID,
		PaymentID:   fixture.PaymentID,
		Mode:        "cash",
		AmountMinor: 1050,
		Settled:     true,
	}); err != nil {
		t.Fatalf("Take payment: %v", err)
	}
	if err := billing.NewProjector(appDB).ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("Project bill: %v", err)
	}

	countedCashMinor := int64(1050)
	closed, err := shiftService.Close(ctx, fixture.devicePrincipal(), fixture.staffPrincipal(), CloseCommand{
		CommandMeta: CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 5,
			ClientTS: time.Date(2026, time.June, 6, 17, 0, 0, 0, time.UTC),
		},
		ShiftSessionID:   fixture.ShiftSessionID,
		ClosedAt:         time.Date(2026, time.June, 6, 17, 0, 0, 0, time.UTC),
		CountedCashMinor: &countedCashMinor,
	})
	if err != nil {
		t.Fatalf("Close shift: %v", err)
	}
	if closed.Status != "CLOSED" || closed.ClosedAt == nil {
		t.Fatalf("closed shift = %+v, want closed timestamp", closed)
	}
	assertShiftCashFields(t, closed, 1050, 1050, 0)

	assertShiftBillAttribution(t, ctx, adminConn, fixture)
	assertShiftEventTypes(t, ctx, adminConn, fixture, []string{
		EventShiftOpened,
		billing.EventBillOpened,
		billing.EventLineAdded,
		billing.EventPaymentTaken,
		EventShiftClosed,
	})
}

func TestShiftSessionCashShortfallEmitsVarianceSignal(t *testing.T) {
	ctx, adminConn, appDB := openShiftTestDB(t)
	defer appDB.Close()
	defer closeShiftAdmin(t, adminConn)

	fixture := seedShiftFixture(t, ctx, adminConn)
	openShiftAndProjectCashPayment(t, ctx, appDB, fixture, "SHIFT-CASH-001")

	countedCashMinor := int64(900)
	closed, err := NewService(appDB).Close(ctx, fixture.devicePrincipal(), fixture.staffPrincipal(), CloseCommand{
		CommandMeta: CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 5,
			ClientTS: time.Date(2026, time.June, 6, 17, 0, 0, 0, time.UTC),
		},
		ShiftSessionID:   fixture.ShiftSessionID,
		ClosedAt:         time.Date(2026, time.June, 6, 17, 0, 0, 0, time.UTC),
		CountedCashMinor: &countedCashMinor,
	})
	if err != nil {
		t.Fatalf("Close shift with shortfall: %v", err)
	}
	assertShiftCashFields(t, closed, 900, 1050, -150)
	assertCashVarianceSignal(t, ctx, adminConn, fixture, 900, 1050, -150)
}

type shiftFixture struct {
	OrgID          string
	OutletID       string
	StaffID        string
	DeviceID       string
	ShiftSessionID string
	BillID         string
	LineID         string
	PaymentID      string
	MenuItemID     string
}

func (f shiftFixture) devicePrincipal() auth.DevicePrincipal {
	return auth.DevicePrincipal{
		DeviceID:     f.DeviceID,
		OrgID:        f.OrgID,
		OutletID:     f.OutletID,
		TokenVersion: 1,
	}
}

func (f shiftFixture) staffPrincipal() auth.StaffPrincipal {
	return auth.StaffPrincipal{
		StaffID:  f.StaffID,
		OrgID:    f.OrgID,
		OutletID: f.OutletID,
		DeviceID: f.DeviceID,
		Role:     "WAITER",
	}
}

func openShiftTestDB(t *testing.T) (context.Context, *sql.DB, *db.DB) {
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
	if !shiftSchemaReady(t, ctx, adminConn) {
		_ = adminConn.Close()
		t.Skip("shift schema is not migrated")
	}

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		_ = adminConn.Close()
		t.Skipf("app database unavailable: %v", err)
	}

	return ctx, adminConn, appDB
}

func closeShiftAdmin(t *testing.T, conn *sql.DB) {
	t.Helper()

	if err := conn.Close(); err != nil {
		t.Fatalf("close admin database: %v", err)
	}
}

func shiftSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.shift_sessions') IS NOT NULL
			AND to_regclass('public.events') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.payments') IS NOT NULL
			AND to_regclass('public.menu_items') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check shift schema state: %v", err)
	}

	return migrated
}

func seedShiftFixture(t *testing.T, ctx context.Context, conn *sql.DB) shiftFixture {
	t.Helper()

	fixture := shiftFixture{
		OrgID:          randomShiftTestUUID(t),
		OutletID:       randomShiftTestUUID(t),
		StaffID:        randomShiftTestUUID(t),
		DeviceID:       randomShiftTestUUID(t),
		ShiftSessionID: randomShiftTestUUID(t),
		BillID:         randomShiftTestUUID(t),
		LineID:         randomShiftTestUUID(t),
		PaymentID:      randomShiftTestUUID(t),
		MenuItemID:     randomShiftTestUUID(t),
	}

	execShiftSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Shift Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execShiftSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Shift Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execShiftSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, consent_given_at)
		VALUES ($1, $2, $3, 'WAITER', 'Shift Staff', 'test-pin-hash', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)
	execShiftSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version)
		VALUES ($1, $2, $3, 'shift-public-key', 'ACTIVE', 1)
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID)
	execShiftSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, 'Filter Coffee', 1000, 'Beverage', '996331', true)
	`, fixture.MenuItemID, fixture.OrgID, fixture.OutletID)

	return fixture
}

func openShiftAndProjectCashPayment(t *testing.T, ctx context.Context, appDB *db.DB, fixture shiftFixture, billNumber string) {
	t.Helper()

	shiftService := NewService(appDB)
	if _, err := shiftService.Open(ctx, fixture.devicePrincipal(), fixture.staffPrincipal(), OpenCommand{
		CommandMeta: CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 1,
			ClientTS: time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC),
		},
		ShiftSessionID: fixture.ShiftSessionID,
		OpenedAt:       time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Open shift: %v", err)
	}

	billingService := billing.NewCommandService(appDB)
	billingActor := billing.CommandActor{
		OrgID:    fixture.OrgID,
		OutletID: fixture.OutletID,
		DeviceID: fixture.DeviceID,
		StaffID:  fixture.StaffID,
	}
	if _, err := billingService.Open(ctx, billingActor, billing.OpenCommand{
		CommandMeta: billing.CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 2,
			ClientTS: time.Date(2026, time.June, 6, 9, 1, 0, 0, time.UTC),
		},
		BillID:         fixture.BillID,
		BillNumber:     billNumber,
		ShiftSessionID: fixture.ShiftSessionID,
		PlaceOfSupply:  "KA",
	}); err != nil {
		t.Fatalf("Open bill: %v", err)
	}
	if _, err := billingService.AddLine(ctx, billingActor, billing.AddLineCommand{
		CommandMeta: billing.CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 3,
			ClientTS: time.Date(2026, time.June, 6, 9, 2, 0, 0, time.UTC),
		},
		BillID:     fixture.BillID,
		LineID:     fixture.LineID,
		MenuItemID: fixture.MenuItemID,
		QtyMillis:  1000,
		GSTRate:    tax.RateBPS(500),
	}); err != nil {
		t.Fatalf("Add line: %v", err)
	}
	if _, err := billingService.TakePayment(ctx, billingActor, billing.TakePaymentCommand{
		CommandMeta: billing.CommandMeta{
			EventID:  randomShiftTestUUID(t),
			LocalSeq: 4,
			ClientTS: time.Date(2026, time.June, 6, 9, 3, 0, 0, time.UTC),
		},
		BillID:      fixture.BillID,
		PaymentID:   fixture.PaymentID,
		Mode:        "cash",
		AmountMinor: 1050,
		Settled:     true,
	}); err != nil {
		t.Fatalf("Take payment: %v", err)
	}
	if err := billing.NewProjector(appDB).ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("Project bill: %v", err)
	}
}

func assertShiftBillAttribution(t *testing.T, ctx context.Context, conn *sql.DB, fixture shiftFixture) {
	t.Helper()

	var shiftSessionID string
	if err := conn.QueryRowContext(ctx, `
		SELECT shift_session_id::text
		FROM bills
		WHERE id = $1
	`, fixture.BillID).Scan(&shiftSessionID); err != nil {
		t.Fatalf("load projected bill shift session: %v", err)
	}
	if shiftSessionID != fixture.ShiftSessionID {
		t.Fatalf("bill shift_session_id = %q, want %q", shiftSessionID, fixture.ShiftSessionID)
	}

	var status string
	var closedAt sql.NullTime
	if err := conn.QueryRowContext(ctx, `
		SELECT status, closed_at
		FROM shift_sessions
		WHERE id = $1
	`, fixture.ShiftSessionID).Scan(&status, &closedAt); err != nil {
		t.Fatalf("load shift session: %v", err)
	}
	if status != "CLOSED" || !closedAt.Valid {
		t.Fatalf("shift status = %q closed_at valid = %v, want CLOSED/true", status, closedAt.Valid)
	}
}

func assertShiftCashFields(t *testing.T, shift ShiftSession, countedCashMinor int64, expectedCashMinor int64, cashVarianceMinor int64) {
	t.Helper()

	if shift.CountedCashMinor == nil || *shift.CountedCashMinor != countedCashMinor {
		t.Fatalf("counted cash = %v, want %d", shift.CountedCashMinor, countedCashMinor)
	}
	if shift.ExpectedCashMinor == nil || *shift.ExpectedCashMinor != expectedCashMinor {
		t.Fatalf("expected cash = %v, want %d", shift.ExpectedCashMinor, expectedCashMinor)
	}
	if shift.CashVarianceMinor == nil || *shift.CashVarianceMinor != cashVarianceMinor {
		t.Fatalf("cash variance = %v, want %d", shift.CashVarianceMinor, cashVarianceMinor)
	}
}

func assertCashVarianceSignal(t *testing.T, ctx context.Context, conn *sql.DB, fixture shiftFixture, countedCashMinor int64, expectedCashMinor int64, cashVarianceMinor int64) {
	t.Helper()

	var shiftSessionID string
	var counted int64
	var expected int64
	var variance int64
	if err := conn.QueryRowContext(ctx, `
		SELECT
			payload->>'shift_session_id',
			(payload->>'counted_cash_minor')::bigint,
			(payload->>'expected_cash_minor')::bigint,
			(payload->>'cash_variance_minor')::bigint
		FROM outbox
		WHERE org_id = $1
			AND topic = $2
		ORDER BY id DESC
		LIMIT 1
	`, fixture.OrgID, CashVarianceTopic).Scan(&shiftSessionID, &counted, &expected, &variance); err != nil {
		t.Fatalf("load cash variance signal: %v", err)
	}
	if shiftSessionID != fixture.ShiftSessionID || counted != countedCashMinor || expected != expectedCashMinor || variance != cashVarianceMinor {
		t.Fatalf("cash variance signal = shift %q counted %d expected %d variance %d, want shift %q counted %d expected %d variance %d",
			shiftSessionID,
			counted,
			expected,
			variance,
			fixture.ShiftSessionID,
			countedCashMinor,
			expectedCashMinor,
			cashVarianceMinor,
		)
	}
}

func assertShiftEventTypes(t *testing.T, ctx context.Context, conn *sql.DB, fixture shiftFixture, want []string) {
	t.Helper()

	rows, err := conn.QueryContext(ctx, `
		SELECT type
		FROM events
		WHERE org_id = $1
			AND device_id = $2
		ORDER BY local_seq
	`, fixture.OrgID, fixture.DeviceID)
	if err != nil {
		t.Fatalf("query shift event types: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Fatalf("close shift event rows: %v", err)
		}
	}()

	got := []string{}
	for rows.Next() {
		var eventType string
		if err := rows.Scan(&eventType); err != nil {
			t.Fatalf("scan shift event type: %v", err)
		}
		got = append(got, eventType)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate shift event types: %v", err)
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

func execShiftSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute shift SQL: %v", err)
	}
}

func randomShiftTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
