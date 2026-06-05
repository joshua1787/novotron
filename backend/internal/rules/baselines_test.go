package rules

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/billing"
	"novotron/backend/internal/db"
)

func TestComputeOrgBaselinesWritesRollingStats(t *testing.T) {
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
	if !baselineSchemaReady(t, ctx, adminConn) {
		t.Skip("baseline schema is not migrated")
	}

	asOf := time.Date(2026, time.June, 6, 12, 0, 0, 0, time.UTC)
	fixture := seedBaselineFixture(t, ctx, adminConn, asOf)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	if err := NewBaselineComputer(appDB).ComputeOrg(ctx, fixture.OrgID, asOf); err != nil {
		t.Fatalf("ComputeOrg: %v", err)
	}

	assertBaselineMetric(t, ctx, adminConn, fixture, MetricCancellationCount, 2, 1, 2)
	assertBaselineMetric(t, ctx, adminConn, fixture, MetricDiscountRate, 0.2, 0.1, 2)
	assertBaselineMetric(t, ctx, adminConn, fixture, MetricVoidRate, 0.375, 0.125, 2)
	assertBaselineMetric(t, ctx, adminConn, fixture, MetricCashShare, 0.5, 0.25, 2)
}

type baselineFixture struct {
	OrgID    string
	OutletID string
	StaffID  string
	DeviceID string
	nextSeq  int
}

func baselineSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.baselines') IS NOT NULL
			AND to_regclass('public.shift_sessions') IS NOT NULL
			AND to_regclass('public.bills') IS NOT NULL
			AND to_regclass('public.payments') IS NOT NULL
			AND to_regclass('public.events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check baseline schema state: %v", err)
	}

	return migrated
}

func seedBaselineFixture(t *testing.T, ctx context.Context, conn *sql.DB, asOf time.Time) baselineFixture {
	t.Helper()

	fixture := baselineFixture{
		OrgID:    randomBaselineTestUUID(t),
		OutletID: randomBaselineTestUUID(t),
		StaffID:  randomBaselineTestUUID(t),
		DeviceID: randomBaselineTestUUID(t),
		nextSeq:  1,
	}

	execBaselineSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Baseline Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Baseline Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execBaselineSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, 'CASHIER', 'Baseline Cashier', 'hashed-pin', 'ACTIVE', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status)
		VALUES ($1, $2, $3, $4, 'ACTIVE')
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID, "baseline-"+fixture.DeviceID)

	seedBaselineShiftHistory(t, ctx, conn, &fixture, asOf.AddDate(0, 0, -10), 1, 1000, 100, 4, 1, 100, 300)
	seedBaselineShiftHistory(t, ctx, conn, &fixture, asOf.AddDate(0, 0, -5), 3, 1000, 300, 4, 2, 300, 100)
	seedBaselineShiftHistory(t, ctx, conn, &fixture, asOf.AddDate(0, 0, -45), 9, 1000, 900, 10, 9, 900, 100)
	seedOpenBaselineShiftHistory(t, ctx, conn, &fixture, asOf.AddDate(0, 0, -1))

	return fixture
}

func seedBaselineShiftHistory(
	t *testing.T,
	ctx context.Context,
	conn *sql.DB,
	fixture *baselineFixture,
	openedAt time.Time,
	cancelledBills int,
	paidGrossMinor int64,
	paidDiscountMinor int64,
	lineAdds int,
	lineVoids int,
	cashMinor int64,
	nonCashMinor int64,
) {
	t.Helper()

	shiftID := randomBaselineTestUUID(t)
	closedAt := openedAt.Add(8 * time.Hour)
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO shift_sessions (id, org_id, outlet_id, staff_id, opened_at, closed_at, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'CLOSED')
	`, shiftID, fixture.OrgID, fixture.OutletID, fixture.StaffID, openedAt, closedAt)

	paidBillID := seedBaselineBill(t, ctx, conn, fixture, shiftID, "PAID", paidGrossMinor, paidDiscountMinor)
	seedBaselinePayment(t, ctx, conn, fixture, paidBillID, "CASH", cashMinor)
	seedBaselinePayment(t, ctx, conn, fixture, paidBillID, "CARD", nonCashMinor)
	seedBaselineLineEvents(t, ctx, conn, fixture, paidBillID, lineAdds, lineVoids, openedAt)

	for range cancelledBills {
		seedBaselineBill(t, ctx, conn, fixture, shiftID, "CANCELLED", 0, 0)
	}
}

func seedOpenBaselineShiftHistory(t *testing.T, ctx context.Context, conn *sql.DB, fixture *baselineFixture, openedAt time.Time) {
	t.Helper()

	shiftID := randomBaselineTestUUID(t)
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO shift_sessions (id, org_id, outlet_id, staff_id, opened_at, status)
		VALUES ($1, $2, $3, $4, $5, 'OPEN')
	`, shiftID, fixture.OrgID, fixture.OutletID, fixture.StaffID, openedAt)

	billID := seedBaselineBill(t, ctx, conn, fixture, shiftID, "PAID", 1000, 800)
	seedBaselinePayment(t, ctx, conn, fixture, billID, "CASH", 1000)
	seedBaselineLineEvents(t, ctx, conn, fixture, billID, 1, 1, openedAt)
}

func seedBaselineBill(t *testing.T, ctx context.Context, conn *sql.DB, fixture *baselineFixture, shiftID, status string, grossMinor, discountMinor int64) string {
	t.Helper()

	billID := randomBaselineTestUUID(t)
	netMinor := grossMinor - discountMinor
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO bills (
			id,
			org_id,
			outlet_id,
			bill_number,
			staff_id,
			shift_session_id,
			status,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			place_of_supply
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $8, $10, 'KA')
	`, billID, fixture.OrgID, fixture.OutletID, "BL-"+billID, fixture.StaffID, shiftID, status, grossMinor, discountMinor, netMinor)

	return billID
}

func seedBaselinePayment(t *testing.T, ctx context.Context, conn *sql.DB, fixture *baselineFixture, billID, mode string, amountMinor int64) {
	t.Helper()

	execBaselineSQL(t, ctx, conn, `
		INSERT INTO payments (id, bill_id, org_id, mode, amount_minor, settled)
		VALUES ($1, $2, $3, $4, $5, true)
	`, randomBaselineTestUUID(t), billID, fixture.OrgID, mode, amountMinor)
}

func seedBaselineLineEvents(t *testing.T, ctx context.Context, conn *sql.DB, fixture *baselineFixture, billID string, lineAdds, lineVoids int, clientTS time.Time) {
	t.Helper()

	for range lineAdds {
		seedBaselineEvent(t, ctx, conn, fixture, billID, billing.EventLineAdded, clientTS)
	}
	for range lineVoids {
		seedBaselineEvent(t, ctx, conn, fixture, billID, billing.EventLineVoided, clientTS)
	}
}

func seedBaselineEvent(t *testing.T, ctx context.Context, conn *sql.DB, fixture *baselineFixture, billID, eventType string, clientTS time.Time) {
	t.Helper()

	execBaselineSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, '{}'::jsonb, $9)
	`, randomBaselineTestUUID(t), fixture.OrgID, fixture.OutletID, fixture.DeviceID, fixture.StaffID, fixture.nextSeq, clientTS, eventType, billID)
	fixture.nextSeq++
}

func assertBaselineMetric(t *testing.T, ctx context.Context, conn *sql.DB, fixture baselineFixture, metric string, wantMean float64, wantStddev float64, wantSampleSize int) {
	t.Helper()

	var mean float64
	var stddev float64
	var sampleSize int
	if err := conn.QueryRowContext(ctx, `
		SELECT mean::double precision, stddev::double precision, sample_size
		FROM baselines
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND staff_id = $3
		  AND shift_type = 'lunch'
		  AND "window" = 'rolling_30d'
		  AND metric = $4
	`, fixture.OrgID, fixture.OutletID, fixture.StaffID, metric).Scan(&mean, &stddev, &sampleSize); err != nil {
		t.Fatalf("load %s baseline: %v", metric, err)
	}

	if !near(mean, wantMean) {
		t.Fatalf("%s mean = %.6f, want %.6f", metric, mean, wantMean)
	}
	if !near(stddev, wantStddev) {
		t.Fatalf("%s stddev = %.6f, want %.6f", metric, stddev, wantStddev)
	}
	if sampleSize != wantSampleSize {
		t.Fatalf("%s sample_size = %d, want %d", metric, sampleSize, wantSampleSize)
	}
}

func execBaselineSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec baseline SQL: %v", err)
	}
}

func near(got, want float64) bool {
	return math.Abs(got-want) < 0.000001
}

func randomBaselineTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
