package gst

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
	"novotron/backend/internal/storage"
)

func TestReportServiceGeneratesGSTRExportsFromPaidBills(t *testing.T) {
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

	adminConn := openGSTAdmin(t, ctx, adminDSN)
	defer closeGSTAdmin(t, adminConn)
	if !gstReportSchemaReady(t, ctx, adminConn) {
		t.Skip("GST report schema is not migrated")
	}

	fixture := seedGSTReportFixture(t, ctx, adminConn)
	defer cleanupGSTReportFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	writer := &captureObjectWriter{objects: map[string]capturedObject{}}
	service := NewReportService(appDB, writer)
	service.now = func() time.Time {
		return time.Date(2026, 6, 30, 18, 0, 0, 0, time.UTC)
	}

	response, err := service.Generate(ctx, auth.Principal{
		UserID: fixture.UserID,
		OrgID:  fixture.OrgID,
		Role:   auth.RoleOwner,
	}, ReportRequest{
		OutletID: fixture.OutletID,
		Month:    "2026-06",
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !response.ReconcileOK {
		t.Fatalf("ReconcileOK = false, totals = %#v", response.Totals)
	}
	assertGSTReportTotals(t, response.Totals, ReportTotals{
		BillCount:             2,
		TaxableMinor:          35000,
		CGSTMinor:             375,
		SGSTMinor:             375,
		IGSTMinor:             1000,
		TaxMinor:              1750,
		GrossMinor:            36750,
		DiscountMinor:         750,
		NetMinor:              36000,
		LineTotalMinor:        36750,
		GrossLineDeltaMinor:   0,
		NetDiscountDeltaMinor: 0,
	})
	if len(response.Reports) != 2 {
		t.Fatalf("reports = %d, want 2", len(response.Reports))
	}
	if len(writer.objects) != 4 {
		t.Fatalf("captured objects = %d, want 4", len(writer.objects))
	}

	var gstr1 gstr1Export
	decodeCapturedJSON(t, writer, response.Reports[0].JSON.ObjectKey, &gstr1)
	if gstr1.ReportType != reportTypeGSTR1 {
		t.Fatalf("first report type = %q, want %q", gstr1.ReportType, reportTypeGSTR1)
	}
	assertGSTReportTotals(t, gstr1.Totals, response.Totals)
	if len(gstr1.Invoices) != 2 {
		t.Fatalf("GSTR-1 invoices = %d, want 2", len(gstr1.Invoices))
	}

	exportRows := countGSTReportExportRows(t, ctx, adminConn, fixture.OrgID, fixture.OutletID)
	if exportRows != 2 {
		t.Fatalf("gst_report_exports rows = %d, want 2", exportRows)
	}
}

type gstReportFixture struct {
	OrgID    string
	OutletID string
	UserID   string
	StaffID  string
}

type captureObjectWriter struct {
	objects map[string]capturedObject
}

type capturedObject struct {
	contentType string
	body        []byte
}

func (w *captureObjectWriter) PutObject(ctx context.Context, objectKey string, contentType string, body []byte) (storage.StoredObject, error) {
	if err := ctx.Err(); err != nil {
		return storage.StoredObject{}, err
	}
	if w.objects == nil {
		w.objects = map[string]capturedObject{}
	}
	w.objects[objectKey] = capturedObject{
		contentType: contentType,
		body:        append([]byte(nil), body...),
	}

	return storage.StoredObject{
		ObjectKey:   objectKey,
		ContentType: contentType,
		SizeBytes:   int64(len(body)),
		ETag:        "capture-etag",
	}, nil
}

func gstReportSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.gst_report_exports') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.bill_lines') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check GST report schema state: %v", err)
	}

	return migrated
}

func seedGSTReportFixture(t *testing.T, ctx context.Context, conn *sql.DB) gstReportFixture {
	t.Helper()

	fixture := gstReportFixture{
		OrgID:    randomGSTTestUUID(t),
		OutletID: randomGSTTestUUID(t),
		UserID:   randomGSTTestUUID(t),
		StaffID:  randomGSTTestUUID(t),
	}

	execGSTSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'GST Report Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execGSTSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'GST Report Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execGSTSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, email, password_hash, role)
		VALUES ($1, $2, 'owner-`+randomGSTTestHex(t, 4)+`@example.test', 'test-password-hash', 'OWNER')
	`, fixture.UserID, fixture.OrgID)
	execGSTSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, consent_given_at)
		VALUES ($1, $2, $3, 'CASHIER', 'GST Report Cashier', 'test-pin-hash', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)

	insertGSTReportBill(t, ctx, conn, fixture, "GST-RPT-001", time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC), 15750, 750, 15000, []gstReportLine{
		{TaxableMinor: 10000, CGSTMinor: 250, SGSTMinor: 250, IGSTMinor: 0, LineTotalMinor: 10500},
		{TaxableMinor: 5000, CGSTMinor: 125, SGSTMinor: 125, IGSTMinor: 0, LineTotalMinor: 5250},
	})
	insertGSTReportBill(t, ctx, conn, fixture, "GST-RPT-002", time.Date(2026, 6, 20, 14, 0, 0, 0, time.UTC), 21000, 0, 21000, []gstReportLine{
		{TaxableMinor: 20000, CGSTMinor: 0, SGSTMinor: 0, IGSTMinor: 1000, LineTotalMinor: 21000},
	})
	insertGSTReportBill(t, ctx, conn, fixture, "GST-RPT-JULY", time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC), 10500, 0, 10500, []gstReportLine{
		{TaxableMinor: 10000, CGSTMinor: 250, SGSTMinor: 250, IGSTMinor: 0, LineTotalMinor: 10500},
	})

	return fixture
}

type gstReportLine struct {
	TaxableMinor   int64
	CGSTMinor      int64
	SGSTMinor      int64
	IGSTMinor      int64
	LineTotalMinor int64
}

func insertGSTReportBill(t *testing.T, ctx context.Context, conn *sql.DB, fixture gstReportFixture, billNumber string, paidAt time.Time, grossMinor int64, discountMinor int64, netMinor int64, lines []gstReportLine) {
	t.Helper()

	billID := randomGSTTestUUID(t)
	execGSTSQL(t, ctx, conn, `
		INSERT INTO bills (
			id, org_id, outlet_id, bill_number, staff_id, status, payment_mode,
			gross_minor, discount_minor, net_minor, value_before_minor, value_after_minor,
			place_of_supply, irn_status, paid_at, created_at
		)
		VALUES (
			$1, $2, $3, $4, $5, 'PAID', 'UPI',
			$6, $7, $8, $6, $8,
			'KA', 'NA', $9, $9
		)
	`, billID, fixture.OrgID, fixture.OutletID, billNumber, fixture.StaffID, grossMinor, discountMinor, netMinor, paidAt)

	for index, line := range lines {
		execGSTSQL(t, ctx, conn, `
			INSERT INTO bill_lines (
				id, bill_id, org_id, menu_item_id, name, qty, rate_minor, hsn_sac_code,
				taxable_minor, cgst_rate, cgst_minor, sgst_rate, sgst_minor,
				igst_rate, igst_minor, line_total_minor
			)
			VALUES (
				$1, $2, $3, $4, $5, 1, $6, '996331',
				$7, 2.50, $8, 2.50, $9,
				5.00, $10, $11
			)
		`,
			randomGSTTestUUID(t),
			billID,
			fixture.OrgID,
			randomGSTTestUUID(t),
			billNumber+" line "+strconv.Itoa(index+1),
			line.TaxableMinor,
			line.TaxableMinor,
			line.CGSTMinor,
			line.SGSTMinor,
			line.IGSTMinor,
			line.LineTotalMinor,
		)
	}
	execGSTSQL(t, ctx, conn, `
		INSERT INTO payments (id, bill_id, org_id, mode, amount_minor, ref, settled, created_at)
		VALUES ($1, $2, $3, 'UPI', $4, $5, true, $6)
	`, randomGSTTestUUID(t), billID, fixture.OrgID, netMinor, billNumber+"-payment", paidAt)
}

func cleanupGSTReportFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM gst_report_exports WHERE org_id = $1`,
		`DELETE FROM jobs WHERE org_id = $1`,
		`DELETE FROM payments WHERE org_id = $1`,
		`DELETE FROM bill_lines WHERE org_id = $1`,
		`DELETE FROM bills WHERE org_id = $1`,
		`DELETE FROM staff WHERE org_id = $1`,
		`DELETE FROM users WHERE org_id = $1`,
		`DELETE FROM outlets WHERE org_id = $1`,
		`DELETE FROM organizations WHERE id = $1`,
	} {
		if _, err := conn.ExecContext(ctx, query, orgID); err != nil {
			t.Fatalf("cleanup GST report fixture with %q: %v", query, err)
		}
	}
}

func assertGSTReportTotals(t *testing.T, got ReportTotals, want ReportTotals) {
	t.Helper()

	if got != want {
		t.Fatalf("totals = %#v, want %#v", got, want)
	}
}

func decodeCapturedJSON(t *testing.T, writer *captureObjectWriter, objectKey string, target any) {
	t.Helper()

	object, ok := writer.objects[objectKey]
	if !ok {
		t.Fatalf("captured object %q not found", objectKey)
	}
	if object.contentType != gstReportJSONContentType {
		t.Fatalf("object %q content type = %q, want %q", objectKey, object.contentType, gstReportJSONContentType)
	}
	if err := json.Unmarshal(object.body, target); err != nil {
		t.Fatalf("decode captured JSON %q: %v", objectKey, err)
	}
}

func countGSTReportExportRows(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, outletID string) int {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM gst_report_exports
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND period_month = DATE '2026-06-01'
	`, orgID, outletID).Scan(&count); err != nil {
		t.Fatalf("count GST report exports: %v", err)
	}

	return count
}
