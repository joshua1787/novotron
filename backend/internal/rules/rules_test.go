package rules

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/billing"
	"novotron/backend/internal/db"
)

func TestEngineFlagsLegacySeedScenarios(t *testing.T) {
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
		t.Skip("rule schema is not migrated")
	}

	window := Window{
		From: time.Date(2026, time.June, 5, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, time.June, 6, 0, 0, 0, 0, time.UTC),
	}
	fixture := seedLegacyRuleFixture(t, ctx, adminConn, window)
	window.OrgID = fixture.OrgID
	window.OutletID = fixture.OutletID

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	findings, err := NewEngine(appDB).Evaluate(ctx, window)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}

	assertFindingStaff(t, findings, RuleDiscountException, fixture.Staff["ravi"])
	assertFindingStaff(t, findings, RulePostPaymentEdit, fixture.Staff["priya"])
	assertFindingStaff(t, findings, RuleCancellationSpike, fixture.Staff["sana"])
	assertFindingStaff(t, findings, RuleVoidAfterServed, fixture.Staff["void"])
	assertFindingStaff(t, findings, RuleCashSkew, fixture.Staff["cash"])
	assertFindingShift(t, findings, RuleCancellationSpike, fixture.Shifts["sana_dinner"])
	assertFindingShift(t, findings, RuleCashSkew, fixture.Shifts["cash_dinner"])
}

func TestEngineColdStartSuppressesStatisticalRules(t *testing.T) {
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
		t.Skip("rule schema is not migrated")
	}

	window := Window{
		From: time.Date(2026, time.June, 7, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, time.June, 8, 0, 0, 0, 0, time.UTC),
	}
	fixture := seedColdStartRuleFixture(t, ctx, adminConn, window)
	window.OrgID = fixture.OrgID
	window.OutletID = fixture.OutletID

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	findings, err := NewEngine(appDB).Evaluate(ctx, window)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}

	if hasFinding(findings, RuleCancellationSpike, fixture.Staff["new"]) {
		t.Fatalf("cold-start staff was statistically flagged for %s", RuleCancellationSpike)
	}
	if hasFinding(findings, RuleDiscountException, fixture.Staff["new"]) {
		t.Fatalf("cold-start staff was statistically flagged for %s", RuleDiscountException)
	}
	if hasFinding(findings, RuleCashSkew, fixture.Staff["new"]) {
		t.Fatalf("cold-start staff was statistically flagged for %s", RuleCashSkew)
	}
	assertFindingStaff(t, findings, RulePostPaymentEdit, fixture.Staff["new"])
}

type ruleFixture struct {
	OrgID    string
	OutletID string
	DeviceID string
	Staff    map[string]string
	Shifts   map[string]string
	nextSeq  int
}

func seedLegacyRuleFixture(t *testing.T, ctx context.Context, conn *sql.DB, window Window) ruleFixture {
	t.Helper()

	fixture := newRuleFixture(t, ctx, conn, "Legacy Seed")
	for key, display := range map[string]string{
		"ravi":      "Ravi",
		"priya":     "Priya",
		"sana":      "Sana",
		"amit":      "Amit",
		"cash":      "Cash Sentinel",
		"cash_peer": "Card Peer",
		"void":      "Void Sentinel",
	} {
		fixture.Staff[key] = seedRuleStaff(t, ctx, conn, fixture, display, "CASHIER")
	}

	lunch := window.From.Add(12 * time.Hour)
	dinner := window.From.Add(18 * time.Hour)

	fixture.Shifts["ravi_lunch"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["ravi"], lunch)
	fixture.Shifts["priya_lunch"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["priya"], lunch)
	fixture.Shifts["amit_lunch"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["amit"], lunch)
	fixture.Shifts["void_lunch"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["void"], lunch)
	fixture.Shifts["sana_dinner"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["sana"], dinner)
	fixture.Shifts["cash_dinner"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["cash"], dinner)
	fixture.Shifts["cash_peer_dinner"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["cash_peer"], dinner)

	seedRuleBaseline(t, ctx, conn, fixture, fixture.Staff["ravi"], MetricDiscountRate, "lunch", 0.04, 0.01, 5, window.From)
	seedRuleBaseline(t, ctx, conn, fixture, fixture.Staff["sana"], MetricCancellationCount, "dinner", 0.5, 0.5, 5, window.From)
	seedRuleBaseline(t, ctx, conn, fixture, fixture.Staff["cash"], MetricCashShare, "dinner", 0.25, 0.05, 5, window.From)

	raviBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["ravi"], fixture.Shifts["ravi_lunch"], "RAVI-1", "PAID", 200_000, 60_000, 200_000, 140_000, lunch.Add(30*time.Minute), sql.NullTime{Time: lunch.Add(45 * time.Minute), Valid: true}, sql.NullTime{}, false)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["ravi"], raviBill, billing.EventDiscountApplied, lunch.Add(35*time.Minute), map[string]any{"discount_minor": 60_000})

	amitBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["amit"], fixture.Shifts["amit_lunch"], "AMIT-1", "PAID", 200_000, 10_000, 200_000, 190_000, lunch.Add(20*time.Minute), sql.NullTime{Time: lunch.Add(30 * time.Minute), Valid: true}, sql.NullTime{}, false)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["amit"], amitBill, billing.EventDiscountApplied, lunch.Add(25*time.Minute), map[string]any{"discount_minor": 10_000})

	priyaBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["priya"], fixture.Shifts["priya_lunch"], "PRIYA-1030", "PAID", 100_000, 0, 100_000, 70_000, lunch.Add(10*time.Minute), sql.NullTime{Time: lunch.Add(20 * time.Minute), Valid: true}, sql.NullTime{}, true)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["priya"], priyaBill, billing.EventLineVoided, lunch.Add(30*time.Minute), map[string]any{"line_total_minor": 30_000})

	for i := 1; i <= 3; i++ {
		billID := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["sana"], fixture.Shifts["sana_dinner"], "SANA-CANCEL-"+randomBaselineTestUUID(t), "CANCELLED", 80_000, 0, 80_000, 0, dinner.Add(time.Duration(i)*10*time.Minute), sql.NullTime{}, sql.NullTime{Time: dinner.Add(time.Duration(i) * 15 * time.Minute), Valid: true}, false)
		seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["sana"], billID, billing.EventBillCancelled, dinner.Add(time.Duration(i)*15*time.Minute), map[string]any{"value_minor": 80_000})
	}

	cashBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["cash"], fixture.Shifts["cash_dinner"], "CASH-1", "PAID", 200_000, 0, 200_000, 200_000, dinner.Add(30*time.Minute), sql.NullTime{Time: dinner.Add(40 * time.Minute), Valid: true}, sql.NullTime{}, false)
	seedRulePayment(t, ctx, conn, fixture, cashBill, "CASH", 190_000)
	seedRulePayment(t, ctx, conn, fixture, cashBill, "CARD", 10_000)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["cash"], cashBill, billing.EventPaymentTaken, dinner.Add(40*time.Minute), map[string]any{"amount_minor": 200_000})

	cashPeerBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["cash_peer"], fixture.Shifts["cash_peer_dinner"], "CASH-PEER-1", "PAID", 200_000, 0, 200_000, 200_000, dinner.Add(35*time.Minute), sql.NullTime{Time: dinner.Add(45 * time.Minute), Valid: true}, sql.NullTime{}, false)
	seedRulePayment(t, ctx, conn, fixture, cashPeerBill, "CASH", 40_000)
	seedRulePayment(t, ctx, conn, fixture, cashPeerBill, "CARD", 160_000)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["cash_peer"], cashPeerBill, billing.EventPaymentTaken, dinner.Add(45*time.Minute), map[string]any{"amount_minor": 200_000})

	voidBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["void"], fixture.Shifts["void_lunch"], "VOID-1", "PAID", 90_000, 0, 90_000, 90_000, lunch.Add(50*time.Minute), sql.NullTime{Time: lunch.Add(55 * time.Minute), Valid: true}, sql.NullTime{}, false)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["void"], voidBill, billing.EventLineVoided, lunch.Add(56*time.Minute), map[string]any{"fired": true, "line_total_minor": 90_000})

	return fixture
}

func seedColdStartRuleFixture(t *testing.T, ctx context.Context, conn *sql.DB, window Window) ruleFixture {
	t.Helper()

	fixture := newRuleFixture(t, ctx, conn, "Cold Start")
	fixture.Staff["new"] = seedRuleStaff(t, ctx, conn, fixture, "Brand New", "CASHIER")
	fixture.Staff["peer"] = seedRuleStaff(t, ctx, conn, fixture, "Peer", "CASHIER")

	dinner := window.From.Add(18 * time.Hour)
	lunch := window.From.Add(12 * time.Hour)
	fixture.Shifts["new_dinner"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["new"], dinner)
	fixture.Shifts["peer_dinner"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["peer"], dinner)
	fixture.Shifts["new_lunch"] = seedRuleShift(t, ctx, conn, fixture, fixture.Staff["new"], lunch)

	seedRuleBaseline(t, ctx, conn, fixture, fixture.Staff["new"], MetricDiscountRate, "lunch", 0.01, 0.01, 1, window.From)
	seedRuleBaseline(t, ctx, conn, fixture, fixture.Staff["new"], MetricCancellationCount, "dinner", 0, 0, 1, window.From)
	seedRuleBaseline(t, ctx, conn, fixture, fixture.Staff["new"], MetricCashShare, "dinner", 0.1, 0, 1, window.From)

	discountBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["new"], fixture.Shifts["new_lunch"], "NEW-DISCOUNT-1", "PAID", 300_000, 150_000, 300_000, 150_000, lunch.Add(10*time.Minute), sql.NullTime{Time: lunch.Add(20 * time.Minute), Valid: true}, sql.NullTime{}, true)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["new"], discountBill, billing.EventDiscountApplied, lunch.Add(15*time.Minute), map[string]any{"discount_minor": 150_000})
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["new"], discountBill, billing.EventLineVoided, lunch.Add(30*time.Minute), map[string]any{"line_total_minor": 150_000})

	peerBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["peer"], fixture.Shifts["peer_dinner"], "PEER-1", "PAID", 200_000, 0, 200_000, 200_000, dinner.Add(15*time.Minute), sql.NullTime{Time: dinner.Add(25 * time.Minute), Valid: true}, sql.NullTime{}, false)
	seedRulePayment(t, ctx, conn, fixture, peerBill, "CASH", 20_000)
	seedRulePayment(t, ctx, conn, fixture, peerBill, "CARD", 180_000)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["peer"], peerBill, billing.EventPaymentTaken, dinner.Add(25*time.Minute), map[string]any{"amount_minor": 200_000})

	cashBill := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["new"], fixture.Shifts["new_dinner"], "NEW-CASH-1", "PAID", 200_000, 0, 200_000, 200_000, dinner.Add(30*time.Minute), sql.NullTime{Time: dinner.Add(40 * time.Minute), Valid: true}, sql.NullTime{}, false)
	seedRulePayment(t, ctx, conn, fixture, cashBill, "CASH", 200_000)
	seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["new"], cashBill, billing.EventPaymentTaken, dinner.Add(40*time.Minute), map[string]any{"amount_minor": 200_000})

	for i := 1; i <= 4; i++ {
		billID := seedRuleBill(t, ctx, conn, fixture, fixture.Staff["new"], fixture.Shifts["new_dinner"], "NEW-CANCEL-"+randomBaselineTestUUID(t), "CANCELLED", 90_000, 0, 90_000, 0, dinner.Add(time.Duration(i)*10*time.Minute), sql.NullTime{}, sql.NullTime{Time: dinner.Add(time.Duration(i) * 15 * time.Minute), Valid: true}, false)
		seedRuleEvent(t, ctx, conn, &fixture, fixture.Staff["new"], billID, billing.EventBillCancelled, dinner.Add(time.Duration(i)*15*time.Minute), map[string]any{"value_minor": 90_000})
	}

	return fixture
}

func newRuleFixture(t *testing.T, ctx context.Context, conn *sql.DB, name string) ruleFixture {
	t.Helper()

	fixture := ruleFixture{
		OrgID:    randomBaselineTestUUID(t),
		OutletID: randomBaselineTestUUID(t),
		DeviceID: randomBaselineTestUUID(t),
		Staff:    map[string]string{},
		Shifts:   map[string]string{},
		nextSeq:  1,
	}
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, $2, '29ABCDE1234F1Z5')
	`, fixture.OrgID, name+" Org")
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, $3, 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID, name+" Outlet")
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status)
		VALUES ($1, $2, $3, $4, 'ACTIVE')
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID, "rules-"+fixture.DeviceID)

	return fixture
}

func seedRuleStaff(t *testing.T, ctx context.Context, conn *sql.DB, fixture ruleFixture, displayName string, role string) string {
	t.Helper()

	staffID := randomBaselineTestUUID(t)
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
		VALUES ($1, $2, $3, $4, $5, 'hashed-pin', 'ACTIVE', now())
	`, staffID, fixture.OrgID, fixture.OutletID, role, displayName)

	return staffID
}

func seedRuleShift(t *testing.T, ctx context.Context, conn *sql.DB, fixture ruleFixture, staffID string, openedAt time.Time) string {
	t.Helper()

	shiftID := randomBaselineTestUUID(t)
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO shift_sessions (id, org_id, outlet_id, staff_id, opened_at, closed_at, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'CLOSED')
	`, shiftID, fixture.OrgID, fixture.OutletID, staffID, openedAt, openedAt.Add(8*time.Hour))

	return shiftID
}

func seedRuleBaseline(t *testing.T, ctx context.Context, conn *sql.DB, fixture ruleFixture, staffID string, metric string, shiftType string, mean float64, stddev float64, sampleSize int, computedAt time.Time) {
	t.Helper()

	execBaselineSQL(t, ctx, conn, `
		INSERT INTO baselines (
			org_id,
			outlet_id,
			staff_id,
			metric,
			shift_type,
			"window",
			mean,
			stddev,
			sample_size,
			computed_at
		)
		VALUES ($1, $2, $3, $4, $5, 'rolling_30d', $6, $7, $8, $9)
	`, fixture.OrgID, fixture.OutletID, staffID, metric, shiftType, mean, stddev, sampleSize, computedAt)
}

func seedRuleBill(
	t *testing.T,
	ctx context.Context,
	conn *sql.DB,
	fixture ruleFixture,
	staffID string,
	shiftID string,
	billNumber string,
	status string,
	grossMinor int64,
	discountMinor int64,
	valueBeforeMinor int64,
	valueAfterMinor int64,
	createdAt time.Time,
	paidAt sql.NullTime,
	cancelledAt sql.NullTime,
	editedAfterPayment bool,
) string {
	t.Helper()

	billID := randomBaselineTestUUID(t)
	netMinor := grossMinor - discountMinor
	var paymentMode any
	if paidAt.Valid {
		paymentMode = "CASH"
	}
	var editedAt sql.NullTime
	if editedAfterPayment {
		editedAt = sql.NullTime{Time: createdAt.Add(20 * time.Minute), Valid: true}
	}
	execBaselineSQL(t, ctx, conn, `
		INSERT INTO bills (
			id,
			org_id,
			outlet_id,
			bill_number,
			staff_id,
			shift_session_id,
			status,
			payment_mode,
			gross_minor,
			discount_minor,
			net_minor,
			value_before_minor,
			value_after_minor,
			edited_after_payment,
			place_of_supply,
			created_at,
			paid_at,
			cancelled_at,
			edited_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 'KA', $15, $16, $17, $18)
	`, billID, fixture.OrgID, fixture.OutletID, billNumber, staffID, shiftID, status, paymentMode, grossMinor, discountMinor, netMinor, valueBeforeMinor, valueAfterMinor, editedAfterPayment, createdAt, paidAt, cancelledAt, editedAt)

	return billID
}

func seedRulePayment(t *testing.T, ctx context.Context, conn *sql.DB, fixture ruleFixture, billID string, mode string, amountMinor int64) {
	t.Helper()

	execBaselineSQL(t, ctx, conn, `
		INSERT INTO payments (id, bill_id, org_id, mode, amount_minor, settled)
		VALUES ($1, $2, $3, $4, $5, true)
	`, randomBaselineTestUUID(t), billID, fixture.OrgID, mode, amountMinor)
}

func seedRuleEvent(t *testing.T, ctx context.Context, conn *sql.DB, fixture *ruleFixture, staffID string, billID string, eventType string, clientTS time.Time, payload map[string]any) string {
	t.Helper()

	eventID := randomBaselineTestUUID(t)
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal event payload: %v", err)
	}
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
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, $9::jsonb, $10)
	`, eventID, fixture.OrgID, fixture.OutletID, fixture.DeviceID, staffID, fixture.nextSeq, clientTS, eventType, string(payloadBytes), billID)
	fixture.nextSeq++

	return eventID
}

func assertFindingStaff(t *testing.T, findings []Finding, ruleKey string, staffID string) {
	t.Helper()

	if !hasFinding(findings, ruleKey, staffID) {
		t.Fatalf("missing %s finding for staff %s; got %#v", ruleKey, staffID, findings)
	}
}

func assertFindingShift(t *testing.T, findings []Finding, ruleKey string, shiftID string) {
	t.Helper()

	for _, finding := range findings {
		if finding.RuleKey == ruleKey && finding.ShiftSessionID == shiftID {
			return
		}
	}
	t.Fatalf("missing %s finding for shift %s; got %#v", ruleKey, shiftID, findings)
}

func hasFinding(findings []Finding, ruleKey string, staffID string) bool {
	for _, finding := range findings {
		if finding.RuleKey == ruleKey && finding.StaffID == staffID {
			return true
		}
	}

	return false
}
