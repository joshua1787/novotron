package dpdp

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

func TestEraseStaffPIIAnonymizesPersonalDataAndPreservesEvidence(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	adminConn := openDPDPAdmin(t, ctx, adminDSN)
	defer closeDPDPAdmin(t, adminConn)
	if !dpdpSchemaReady(t, ctx, adminConn) {
		t.Skip("DPDP schema is not migrated")
	}

	fixture := seedDPDPErasureFixture(t, ctx, adminConn)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	erasedAt := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	service := NewService(appDB, 365)
	service.now = func() time.Time {
		return erasedAt
	}

	after, err := service.EraseStaffPII(ctx, auth.Principal{
		UserID: fixture.OwnerID,
		OrgID:  fixture.OrgID,
		Role:   auth.RoleOwner,
	}, fixture.StaffID, "  owner requested DPDP erasure  ", "dpdp-test-request")
	if err != nil {
		t.Fatalf("EraseStaffPII: %v", err)
	}

	wantName := anonymizedDisplayName(fixture.StaffID)
	if after.ID != fixture.StaffID {
		t.Fatalf("erased staff ID = %q, want %q", after.ID, fixture.StaffID)
	}
	if after.DisplayName != wantName {
		t.Fatalf("DisplayName after erasure = %q, want %q", after.DisplayName, wantName)
	}
	if after.Status != inactiveStaffStatus {
		t.Fatalf("Status after erasure = %q, want %q", after.Status, inactiveStaffStatus)
	}
	if after.CurrentOutletID != nil {
		t.Fatalf("CurrentOutletID after erasure = %v, want nil", *after.CurrentOutletID)
	}
	if after.PIIErasedAt == nil || !after.PIIErasedAt.Equal(erasedAt) {
		t.Fatalf("PIIErasedAt = %v, want %s", after.PIIErasedAt, erasedAt)
	}
	if after.PIIErasureReason == nil || *after.PIIErasureReason != "owner requested DPDP erasure" {
		t.Fatalf("PIIErasureReason = %v", after.PIIErasureReason)
	}
	if len(after.OutletAssignments) != 1 || after.OutletAssignments[0].ToTS == nil {
		t.Fatalf("outlet assignments after erasure = %+v, want one closed assignment", after.OutletAssignments)
	}

	stored := loadDPDPStaffRow(t, ctx, adminConn, fixture.StaffID)
	if stored.DisplayName != wantName {
		t.Fatalf("stored display_name = %q, want %q", stored.DisplayName, wantName)
	}
	if stored.PINHash != "dpdp-erased:"+fixture.StaffID {
		t.Fatalf("stored pin_hash = %q", stored.PINHash)
	}
	if stored.CurrentOutletID.Valid {
		t.Fatalf("stored current_outlet_id = %q, want null", stored.CurrentOutletID.String)
	}
	if !stored.PIIErasedAt.Valid {
		t.Fatal("stored pii_erased_at is null")
	}

	if count := countDPDPRows(t, ctx, adminConn, `SELECT count(*) FROM bills WHERE org_id = $1 AND staff_id = $2`, fixture.OrgID, fixture.StaffID); count != 1 {
		t.Fatalf("bill staff references = %d, want 1", count)
	}
	if count := countDPDPRows(t, ctx, adminConn, `SELECT count(*) FROM events WHERE org_id = $1 AND staff_id = $2`, fixture.OrgID, fixture.StaffID); count != 1 {
		t.Fatalf("event staff references = %d, want 1", count)
	}
	assertDPDPAuditAction(t, ctx, adminConn, fixture.OrgID, fixture.OwnerID, fixture.StaffID, staffPIIErasedAuditAction, "dpdp-test-request")

	exported, err := service.ExportStaffPII(ctx, auth.Principal{
		UserID: fixture.OwnerID,
		OrgID:  fixture.OrgID,
		Role:   auth.RoleOwner,
	}, fixture.StaffID)
	if err != nil {
		t.Fatalf("ExportStaffPII after erasure: %v", err)
	}
	if exported.DisplayName != wantName || exported.PIIErasedAt == nil {
		t.Fatalf("exported erased staff = %+v", exported)
	}
}

func TestRetentionJobAnonymizesOnlyExpiredInactiveStaff(t *testing.T) {
	adminDSN := os.Getenv("DATABASE_URL")
	if adminDSN == "" {
		t.Skip("DATABASE_URL is not set")
	}
	appDSN := os.Getenv("APP_DATABASE_URL")
	if appDSN == "" {
		t.Skip("APP_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	adminConn := openDPDPAdmin(t, ctx, adminDSN)
	defer closeDPDPAdmin(t, adminConn)
	if !dpdpSchemaReady(t, ctx, adminConn) {
		t.Skip("DPDP schema is not migrated")
	}

	reference := time.Date(2026, time.June, 6, 12, 0, 0, 0, time.UTC)
	fixture := seedDPDPRetentionFixture(t, ctx, adminConn, reference)
	defer cleanupDPDPFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewService(appDB, 30)
	service.now = func() time.Time {
		return reference
	}

	payload, err := json.Marshal(map[string]string{
		"org_id":       fixture.OrgID,
		"reference_ts": reference.Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("marshal retention payload: %v", err)
	}
	result, err := service.runRetentionJob(ctx, payload)
	if err != nil {
		t.Fatalf("runRetentionJob: %v", err)
	}
	if result.Count != 1 || len(result.ErasedStaffIDs) != 1 || result.ErasedStaffIDs[0] != fixture.OldInactiveStaffID {
		t.Fatalf("retention result = %+v, want only old inactive staff", result)
	}

	oldInactive := loadDPDPStaffRow(t, ctx, adminConn, fixture.OldInactiveStaffID)
	if oldInactive.DisplayName != anonymizedDisplayName(fixture.OldInactiveStaffID) {
		t.Fatalf("old inactive display_name = %q", oldInactive.DisplayName)
	}
	if !oldInactive.PIIErasedAt.Valid || oldInactive.PIIErasureReason.String != retentionEraseReason {
		t.Fatalf("old inactive erasure fields = %#v %#v", oldInactive.PIIErasedAt, oldInactive.PIIErasureReason)
	}
	if oldInactive.PINHash != "dpdp-erased:"+fixture.OldInactiveStaffID {
		t.Fatalf("old inactive pin_hash = %q", oldInactive.PINHash)
	}

	recentInactive := loadDPDPStaffRow(t, ctx, adminConn, fixture.RecentInactiveStaffID)
	if recentInactive.PIIErasedAt.Valid || recentInactive.DisplayName != "Recent Inactive Cashier" {
		t.Fatalf("recent inactive staff changed unexpectedly: %+v", recentInactive)
	}

	active := loadDPDPStaffRow(t, ctx, adminConn, fixture.ActiveStaffID)
	if active.PIIErasedAt.Valid || active.DisplayName != "Active Cashier" {
		t.Fatalf("active staff changed unexpectedly: %+v", active)
	}

	assertDPDPAuditAction(t, ctx, adminConn, fixture.OrgID, "", fixture.OldInactiveStaffID, retentionStaffPIIErasedAuditAction, retentionRequestID)
}

type dpdpErasureFixture struct {
	OrgID    string
	OutletID string
	OwnerID  string
	StaffID  string
	DeviceID string
	BillID   string
}

type dpdpRetentionFixture struct {
	OrgID                 string
	OutletID              string
	OldInactiveStaffID    string
	RecentInactiveStaffID string
	ActiveStaffID         string
}

type dpdpStaffRow struct {
	DisplayName      string
	PINHash          string
	Status           string
	CurrentOutletID  sql.NullString
	PIIErasedAt      sql.NullTime
	PIIErasureReason sql.NullString
}

func openDPDPAdmin(t *testing.T, ctx context.Context, dsn string) *sql.DB {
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

func closeDPDPAdmin(t *testing.T, conn *sql.DB) {
	t.Helper()

	if err := conn.Close(); err != nil {
		t.Fatalf("close admin database: %v", err)
	}
}

func dpdpSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.staff') IS NOT NULL
			AND to_regclass('public.staff_outlet_history') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.events') IS NOT NULL
			AND to_regclass('public.audit_events') IS NOT NULL
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'staff'
				  AND column_name = 'pii_erased_at'
			)
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'staff'
				  AND column_name = 'pii_erasure_reason'
			)
			AND EXISTS (
				SELECT 1
				FROM pg_proc p
				JOIN pg_namespace n ON n.oid = p.pronamespace
				WHERE n.nspname = 'public'
				  AND p.proname = 'enqueue_due_dpdp_jobs'
			)
			AND EXISTS (
				SELECT 1
				FROM pg_proc p
				JOIN pg_namespace n ON n.oid = p.pronamespace
				WHERE n.nspname = 'public'
				  AND p.proname = 'enqueue_due_dpdp_jobs_for_org'
			)
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check DPDP schema state: %v", err)
	}

	return migrated
}

func seedDPDPErasureFixture(t *testing.T, ctx context.Context, conn *sql.DB) dpdpErasureFixture {
	t.Helper()

	fixture := dpdpErasureFixture{
		OrgID:    randomDPDPUUID(t),
		OutletID: randomDPDPUUID(t),
		OwnerID:  randomDPDPUUID(t),
		StaffID:  randomDPDPUUID(t),
		DeviceID: randomDPDPUUID(t),
		BillID:   randomDPDPUUID(t),
	}
	now := time.Date(2026, time.June, 1, 9, 0, 0, 0, time.UTC)

	seedDPDPOrgOutlet(t, ctx, conn, fixture.OrgID, fixture.OutletID, "DPDP Erasure Org")
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES ($1, $2, 'OWNER', $3, 'owner-password-hash', 'ACTIVE')
	`, fixture.OwnerID, fixture.OrgID, "dpdp-owner-"+randomDPDPHex(t, 4)+"@example.test")
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, status, consent_given_at, created_at)
		VALUES ($1, $2, $3, 'CASHIER', 'Sensitive Cashier', 'sensitive-pin-hash', 'ACTIVE', $4, $4)
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID, now)
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO staff_outlet_history (id, org_id, staff_id, outlet_id, from_ts)
		VALUES ($1, $2, $3, $4, $5)
	`, randomDPDPUUID(t), fixture.OrgID, fixture.StaffID, fixture.OutletID, now)
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version)
		VALUES ($1, $2, $3, 'dpdp-public-key', 'ACTIVE', 1)
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID)
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO bills (
			id, org_id, outlet_id, bill_number, staff_id, status, payment_mode,
			gross_minor, discount_minor, net_minor, value_before_minor, value_after_minor,
			place_of_supply, irn_status, paid_at, created_at
		)
		VALUES ($1, $2, $3, 'DPDP-ERASE-001', $4, 'PAID', 'CASH', 10000, 0, 10000, 10000, 10000, 'KA', 'NA', $5, $5)
	`, fixture.BillID, fixture.OrgID, fixture.OutletID, fixture.StaffID, now.Add(time.Hour))
	execDPDPSQL(t, ctx, conn, `SELECT ensure_event_partition($1::date)`, now)
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO events (
			event_id, org_id, outlet_id, device_id, staff_id, local_seq, client_ts,
			server_seq_ts, type, schema_version, payload, bill_id
		)
		VALUES ($1, $2, $3, $4, $5, 1, $6, $6, 'bill_paid', 1, '{"source":"dpdp_test"}'::jsonb, $7)
	`, randomDPDPUUID(t), fixture.OrgID, fixture.OutletID, fixture.DeviceID, fixture.StaffID, now.Add(2*time.Hour), fixture.BillID)

	return fixture
}

func seedDPDPRetentionFixture(t *testing.T, ctx context.Context, conn *sql.DB, reference time.Time) dpdpRetentionFixture {
	t.Helper()

	fixture := dpdpRetentionFixture{
		OrgID:                 randomDPDPUUID(t),
		OutletID:              randomDPDPUUID(t),
		OldInactiveStaffID:    randomDPDPUUID(t),
		RecentInactiveStaffID: randomDPDPUUID(t),
		ActiveStaffID:         randomDPDPUUID(t),
	}
	seedDPDPOrgOutlet(t, ctx, conn, fixture.OrgID, fixture.OutletID, "DPDP Retention Org")

	oldCreated := reference.AddDate(0, 0, -90)
	oldClosed := reference.AddDate(0, 0, -45)
	recentCreated := reference.AddDate(0, 0, -20)
	recentClosed := reference.AddDate(0, 0, -10)
	activeCreated := reference.AddDate(0, 0, -100)

	insertDPDPStaff(t, ctx, conn, fixture.OrgID, fixture.OutletID, fixture.OldInactiveStaffID, "Old Inactive Cashier", inactiveStaffStatus, oldCreated, oldClosed)
	insertDPDPStaff(t, ctx, conn, fixture.OrgID, fixture.OutletID, fixture.RecentInactiveStaffID, "Recent Inactive Cashier", inactiveStaffStatus, recentCreated, recentClosed)
	insertDPDPStaff(t, ctx, conn, fixture.OrgID, fixture.OutletID, fixture.ActiveStaffID, "Active Cashier", activeStaffStatus, activeCreated, time.Time{})

	return fixture
}

func seedDPDPOrgOutlet(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, outletID string, name string) {
	t.Helper()

	execDPDPSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, $2, '29ABCDE1234F1D1')
	`, orgID, name)
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, $3, 'Bengaluru', '29ABCDE1234F1D1', 'KA')
	`, outletID, orgID, name+" Outlet")
}

func insertDPDPStaff(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, outletID string, staffID string, name string, status string, createdAt time.Time, closedAt time.Time) {
	t.Helper()

	currentOutlet := sql.NullString{String: outletID, Valid: status == activeStaffStatus}
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, status, consent_given_at, created_at)
		VALUES ($1, $2, $3, 'CASHIER', $4, $5, $6, $7, $7)
	`, staffID, orgID, currentOutlet, name, "pin-"+staffID, status, createdAt)

	if closedAt.IsZero() {
		execDPDPSQL(t, ctx, conn, `
			INSERT INTO staff_outlet_history (id, org_id, staff_id, outlet_id, from_ts)
			VALUES ($1, $2, $3, $4, $5)
		`, randomDPDPUUID(t), orgID, staffID, outletID, createdAt)
		return
	}
	execDPDPSQL(t, ctx, conn, `
		INSERT INTO staff_outlet_history (id, org_id, staff_id, outlet_id, from_ts, to_ts)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, randomDPDPUUID(t), orgID, staffID, outletID, createdAt, closedAt)
}

func cleanupDPDPFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin DPDP cleanup: %v", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, `SET LOCAL app.audit_maintenance = 'on'`); err != nil {
		t.Fatalf("enable audit maintenance cleanup: %v", err)
	}
	for _, query := range []string{
		`DELETE FROM audit_events WHERE org_id = $1`,
		`DELETE FROM staff_outlet_history WHERE org_id = $1`,
		`DELETE FROM staff WHERE org_id = $1`,
		`DELETE FROM outlets WHERE org_id = $1`,
		`DELETE FROM organizations WHERE id = $1`,
	} {
		if _, err := tx.ExecContext(ctx, query, orgID); err != nil {
			t.Fatalf("execute DPDP cleanup SQL: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit DPDP cleanup: %v", err)
	}
}

func loadDPDPStaffRow(t *testing.T, ctx context.Context, conn *sql.DB, staffID string) dpdpStaffRow {
	t.Helper()

	var row dpdpStaffRow
	if err := conn.QueryRowContext(ctx, `
		SELECT display_name, pin_hash, status, current_outlet_id::text, pii_erased_at, pii_erasure_reason
		FROM staff
		WHERE id = $1
	`, staffID).Scan(&row.DisplayName, &row.PINHash, &row.Status, &row.CurrentOutletID, &row.PIIErasedAt, &row.PIIErasureReason); err != nil {
		t.Fatalf("load DPDP staff row: %v", err)
	}

	return row
}

func countDPDPRows(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) int {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		t.Fatalf("count DPDP rows: %v", err)
	}

	return count
}

func assertDPDPAuditAction(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, actorUserID string, staffID string, action string, requestID string) {
	t.Helper()

	query := `
		SELECT count(*)
		FROM audit_events
		WHERE org_id = $1
		  AND target_type = 'staff'
		  AND target_id = $2
		  AND action = $3
		  AND request_id = $4`
	args := []any{orgID, staffID, action, requestID}
	if strings.TrimSpace(actorUserID) == "" {
		query += ` AND actor_user_id IS NULL`
	} else {
		query += ` AND actor_user_id = $5`
		args = append(args, actorUserID)
	}
	if count := countDPDPRows(t, ctx, conn, query, args...); count != 1 {
		t.Fatalf("audit action %q count = %d, want 1", action, count)
	}
}

func execDPDPSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute DPDP SQL: %v", err)
	}
}

func randomDPDPUUID(t *testing.T) string {
	t.Helper()

	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80

	return hex.EncodeToString(bytes[0:4]) + "-" +
		hex.EncodeToString(bytes[4:6]) + "-" +
		hex.EncodeToString(bytes[6:8]) + "-" +
		hex.EncodeToString(bytes[8:10]) + "-" +
		hex.EncodeToString(bytes[10:16])
}

func randomDPDPHex(t *testing.T, bytes int) string {
	t.Helper()

	raw := make([]byte, bytes)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random hex bytes: %v", err)
	}

	return hex.EncodeToString(raw)
}
