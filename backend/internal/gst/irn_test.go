package gst

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/billing"
	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
)

func TestServiceEnqueuesAndGeneratesStubIRN(t *testing.T) {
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
	if !gstIRNSchemaReady(t, ctx, adminConn) {
		t.Skip("GST IRN schema is not migrated")
	}

	fixture := seedGSTIRNFixture(t, ctx, adminConn, 150000)
	defer cleanupGSTIRNFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewServiceWithProvider(appDB, config.GSTConfig{
		EInvoiceEnabled:           true,
		GSPProvider:               "stub",
		IRNTurnoverThresholdMinor: 1,
		IRNMaxAttempts:            3,
	}, NewStubProvider(0, false))

	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return service.EnqueueForPaidBill(txCtx, tx, fixture.paidProjection())
	})
	if err != nil {
		t.Fatalf("EnqueueForPaidBill: %v", err)
	}

	payload := loadGSTIRNJobPayload(t, ctx, adminConn, fixture.OrgID, fixture.BillID)
	assertGSTIRNStatus(t, ctx, adminConn, fixture.BillID, irnStatusPending, "", "")

	if err := service.HandleGenerateIRNJob(ctx, payload, 0, 3); err != nil {
		t.Fatalf("HandleGenerateIRNJob: %v", err)
	}

	status, irn, signedQR := loadGSTIRNBillState(t, ctx, adminConn, fixture.BillID)
	if status != irnStatusGenerated {
		t.Fatalf("irn_status = %q, want %q", status, irnStatusGenerated)
	}
	if irn == "" || signedQR == "" {
		t.Fatalf("generated IRN/QR are empty: irn=%q qr=%q", irn, signedQR)
	}

	if err := service.HandleGenerateIRNJob(ctx, payload, 0, 3); err != nil {
		t.Fatalf("HandleGenerateIRNJob generated replay: %v", err)
	}
}

func TestServiceRetriesThenFailsStubIRN(t *testing.T) {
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
	if !gstIRNSchemaReady(t, ctx, adminConn) {
		t.Skip("GST IRN schema is not migrated")
	}

	fixture := seedGSTIRNFixture(t, ctx, adminConn, 175000)
	defer cleanupGSTIRNFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewServiceWithProvider(appDB, config.GSTConfig{
		EInvoiceEnabled:           true,
		GSPProvider:               "stub",
		IRNTurnoverThresholdMinor: 1,
		IRNMaxAttempts:            2,
	}, NewStubProvider(0, true))

	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return service.EnqueueForPaidBill(txCtx, tx, fixture.paidProjection())
	})
	if err != nil {
		t.Fatalf("EnqueueForPaidBill: %v", err)
	}
	payload := loadGSTIRNJobPayload(t, ctx, adminConn, fixture.OrgID, fixture.BillID)

	if err := service.HandleGenerateIRNJob(ctx, payload, 0, 2); err == nil {
		t.Fatal("HandleGenerateIRNJob first failure returned nil")
	}
	assertGSTIRNStatus(t, ctx, adminConn, fixture.BillID, irnStatusPending, "", "stub GSP rejected invoice")

	if err := service.HandleGenerateIRNJob(ctx, payload, 1, 2); err == nil {
		t.Fatal("HandleGenerateIRNJob final failure returned nil")
	}
	assertGSTIRNStatus(t, ctx, adminConn, fixture.BillID, irnStatusFailed, "", "stub GSP rejected invoice")
}

type gstIRNFixture struct {
	OrgID      string
	OutletID   string
	StaffID    string
	BillID     string
	BillNumber string
	NetMinor   int64
	PaidAt     time.Time
}

func (f gstIRNFixture) paidProjection() billing.PaidBillProjection {
	return billing.PaidBillProjection{
		BillID:     f.BillID,
		OrgID:      f.OrgID,
		OutletID:   f.OutletID,
		StaffID:    f.StaffID,
		BillNumber: f.BillNumber,
		NetMinor:   f.NetMinor,
		PaidAt:     f.PaidAt,
	}
}

func openGSTAdmin(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		t.Skipf("admin database unavailable: %v", err)
	}

	return conn
}

func closeGSTAdmin(t *testing.T, conn *sql.DB) {
	t.Helper()
	if err := conn.Close(); err != nil {
		t.Fatalf("close admin database: %v", err)
	}
}

func gstIRNSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.jobs') IS NOT NULL
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'bills'
				  AND column_name = 'irn_requested_at'
			)
			AND EXISTS (
				SELECT 1
				FROM pg_indexes
				WHERE schemaname = 'public'
				  AND indexname = 'jobs_gst_generate_irn_bill_active_idx'
			)
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check GST IRN schema state: %v", err)
	}

	return migrated
}

func seedGSTIRNFixture(t *testing.T, ctx context.Context, conn *sql.DB, netMinor int64) gstIRNFixture {
	t.Helper()

	fixture := gstIRNFixture{
		OrgID:      randomGSTTestUUID(t),
		OutletID:   randomGSTTestUUID(t),
		StaffID:    randomGSTTestUUID(t),
		BillID:     randomGSTTestUUID(t),
		BillNumber: "GST-IRN-" + randomGSTTestHex(t, 4),
		NetMinor:   netMinor,
		PaidAt:     time.Date(2026, 6, 6, 12, 30, 0, 0, time.UTC),
	}

	execGSTSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'GST IRN Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execGSTSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'GST IRN Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execGSTSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, consent_given_at)
		VALUES ($1, $2, $3, 'WAITER', 'GST IRN Staff', 'test-pin-hash', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)
	execGSTSQL(t, ctx, conn, `
		INSERT INTO bills (
			id, org_id, outlet_id, bill_number, staff_id, status, payment_mode,
			gross_minor, discount_minor, net_minor, value_before_minor, value_after_minor,
			place_of_supply, irn_status, paid_at, created_at
		)
		VALUES (
			$1, $2, $3, $4, $5, 'PAID', 'UPI',
			$6, 0, $6, $6, $6,
			'KA', 'NA', $7, $7
		)
	`, fixture.BillID, fixture.OrgID, fixture.OutletID, fixture.BillNumber, fixture.StaffID, fixture.NetMinor, fixture.PaidAt)

	return fixture
}

func cleanupGSTIRNFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM jobs WHERE org_id = $1`,
		`DELETE FROM payments WHERE org_id = $1`,
		`DELETE FROM bill_lines WHERE org_id = $1`,
		`DELETE FROM bills WHERE org_id = $1`,
		`DELETE FROM staff WHERE org_id = $1`,
		`DELETE FROM outlets WHERE org_id = $1`,
		`DELETE FROM organizations WHERE id = $1`,
	} {
		if _, err := conn.ExecContext(ctx, query, orgID); err != nil {
			t.Fatalf("cleanup GST IRN fixture with %q: %v", query, err)
		}
	}
}

func loadGSTIRNJobPayload(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, billID string) []byte {
	t.Helper()

	var rawPayload []byte
	if err := conn.QueryRowContext(ctx, `
		SELECT payload
		FROM jobs
		WHERE org_id = $1
		  AND kind = $2
		  AND payload->>'bill_id' = $3
		  AND status = 'PENDING'
	`, orgID, GenerateIRNJobKind, billID).Scan(&rawPayload); err != nil {
		t.Fatalf("load GST IRN job payload: %v", err)
	}

	var decoded map[string]string
	if err := json.Unmarshal(rawPayload, &decoded); err != nil {
		t.Fatalf("decode GST IRN job payload: %v", err)
	}
	if decoded["org_id"] != orgID || decoded["bill_id"] != billID {
		t.Fatalf("job payload = %#v, want org_id/bill_id", decoded)
	}

	return rawPayload
}

func loadGSTIRNBillState(t *testing.T, ctx context.Context, conn *sql.DB, billID string) (string, string, string) {
	t.Helper()

	var status string
	var irn sql.NullString
	var signedQR sql.NullString
	if err := conn.QueryRowContext(ctx, `
		SELECT irn_status, irn, irn_qr
		FROM bills
		WHERE id = $1
	`, billID).Scan(&status, &irn, &signedQR); err != nil {
		t.Fatalf("load GST IRN bill state: %v", err)
	}

	return status, irn.String, signedQR.String
}

func assertGSTIRNStatus(t *testing.T, ctx context.Context, conn *sql.DB, billID string, wantStatus string, wantIRN string, wantError string) {
	t.Helper()

	var status string
	var irn sql.NullString
	var lastError sql.NullString
	if err := conn.QueryRowContext(ctx, `
		SELECT irn_status, irn, irn_last_error
		FROM bills
		WHERE id = $1
	`, billID).Scan(&status, &irn, &lastError); err != nil {
		t.Fatalf("load GST IRN status: %v", err)
	}
	if status != wantStatus {
		t.Fatalf("irn_status = %q, want %q", status, wantStatus)
	}
	if irn.String != wantIRN {
		t.Fatalf("irn = %q, want %q", irn.String, wantIRN)
	}
	if wantError == "" && lastError.Valid {
		t.Fatalf("irn_last_error = %q, want null", lastError.String)
	}
	if wantError != "" && (!lastError.Valid || lastError.String != wantError) {
		t.Fatalf("irn_last_error = %#v, want %q", lastError, wantError)
	}
}

func execGSTSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec GST SQL: %v", err)
	}
}

func randomGSTTestUUID(t *testing.T) string {
	t.Helper()

	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80

	return hex.EncodeToString(bytes[0:4]) + "-" +
		hex.EncodeToString(bytes[4:6]) + "-" +
		hex.EncodeToString(bytes[6:8]) + "-" +
		hex.EncodeToString(bytes[8:10]) + "-" +
		hex.EncodeToString(bytes[10:16])
}

func randomGSTTestHex(t *testing.T, bytes int) string {
	t.Helper()

	raw := make([]byte, bytes)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}

	return hex.EncodeToString(raw)
}
