package alerts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

func TestCreateLinksEvidenceEventsByServerSeq(t *testing.T) {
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
	if !alertEvidenceSchemaReady(t, ctx, adminConn) {
		t.Skip("alert evidence schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	var alertID string
	var linked []EvidenceEvent
	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		createdAlertID, createErr := Create(txCtx, tx, Alert{
			OrgID:       fixture.OrgID,
			OutletID:    fixture.OutletID,
			RuleKey:     "post_payment_edit",
			Severity:    "high",
			StaffID:     fixture.StaffID,
			SummaryText: "Bill was edited after payment.",
			Evidence: map[string]any{
				"source": "unit-test",
				"count":  2,
			},
		}, []string{fixture.EventIDB, fixture.EventIDA, fixture.EventIDA})
		if createErr != nil {
			return createErr
		}
		alertID = createdAlertID

		var listErr error
		linked, listErr = ListEvidenceEvents(txCtx, tx, fixture.OrgID, alertID)

		return listErr
	})
	if err != nil {
		t.Fatalf("create alert evidence: %v", err)
	}

	if alertID == "" {
		t.Fatal("alert id is empty")
	}
	if len(linked) != 2 {
		t.Fatalf("linked evidence count = %d, want 2", len(linked))
	}
	if linked[0].EventID != fixture.EventIDA || linked[1].EventID != fixture.EventIDB {
		t.Fatalf("linked evidence events = %+v, want [%s %s]", linked, fixture.EventIDA, fixture.EventIDB)
	}
	if linked[0].ServerSeq >= linked[1].ServerSeq {
		t.Fatalf("linked evidence server_seq = %d, %d; want ascending raw event order", linked[0].ServerSeq, linked[1].ServerSeq)
	}
}

func TestAttachEvidenceEventsRejectsUnknownRawEvent(t *testing.T) {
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
	if !alertEvidenceSchemaReady(t, ctx, adminConn) {
		t.Skip("alert evidence schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		alertID, createErr := Create(txCtx, tx, Alert{
			OrgID:    fixture.OrgID,
			OutletID: fixture.OutletID,
			RuleKey:  "post_payment_edit",
			Severity: "high",
			StaffID:  fixture.StaffID,
		}, nil)
		if createErr != nil {
			return createErr
		}

		return AttachEvidenceEvents(txCtx, tx, fixture.OrgID, alertID, []string{randomAlertTestUUID(t)})
	})
	if !errors.Is(err, ErrEvidenceEventNotFound) {
		t.Fatalf("AttachEvidenceEvents error = %v, want ErrEvidenceEventNotFound", err)
	}
}

type alertEvidenceFixture struct {
	OrgID    string
	OutletID string
	StaffID  string
	DeviceID string
	EventIDA string
	EventIDB string
}

func alertEvidenceSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.alert_evidence_events') IS NOT NULL
			AND to_regclass('public.events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check alert evidence schema state: %v", err)
	}

	return migrated
}

func seedAlertEvidenceFixture(t *testing.T, ctx context.Context, conn *sql.DB) alertEvidenceFixture {
	t.Helper()

	fixture := alertEvidenceFixture{
		OrgID:    randomAlertTestUUID(t),
		OutletID: randomAlertTestUUID(t),
		StaffID:  randomAlertTestUUID(t),
		DeviceID: randomAlertTestUUID(t),
		EventIDA: randomAlertTestUUID(t),
		EventIDB: randomAlertTestUUID(t),
	}

	execAlertEvidenceSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Alert Evidence Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execAlertEvidenceSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Alert Evidence Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execAlertEvidenceSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, 'CASHIER', 'Alert Evidence Cashier', 'hashed-pin', 'ACTIVE', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)
	execAlertEvidenceSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status)
		VALUES ($1, $2, $3, $4, 'ACTIVE')
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID, "alert-evidence-"+fixture.DeviceID)
	execAlertEvidenceSQL(t, ctx, conn, `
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
			payload
		)
		VALUES
			($1, $2, $3, $4, $5, 1, now(), 'bill.payment_recorded', 1, '{"phase":"payment"}'::jsonb),
			($6, $2, $3, $4, $5, 2, now(), 'bill.line_added', 1, '{"phase":"edit"}'::jsonb)
	`, fixture.EventIDA, fixture.OrgID, fixture.OutletID, fixture.DeviceID, fixture.StaffID, fixture.EventIDB)

	return fixture
}

func execAlertEvidenceSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec alert evidence SQL: %v", err)
	}
}

func randomAlertTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
