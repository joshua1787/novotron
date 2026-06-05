package rules

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

func TestPrecisionReviewerMarksLowPrecisionRule(t *testing.T) {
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
	if !precisionSchemaReady(t, ctx, adminConn) {
		t.Skip("rule precision schema is not migrated")
	}

	fixture := seedPrecisionFixture(t, ctx, adminConn)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	reviewer := NewPrecisionReviewer(appDB)
	results, err := reviewer.ReviewOrg(ctx, fixture.OrgID, PrecisionReviewOptions{
		Threshold: 0.50,
		AsOf:      time.Date(2026, time.June, 6, 1, 30, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("ReviewOrg: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results length = %d, want 1", len(results))
	}
	if results[0].RuleKey != RuleDiscountException {
		t.Fatalf("rule key = %q, want %q", results[0].RuleKey, RuleDiscountException)
	}
	if !results[0].LowPrecision {
		t.Fatal("rule was not marked low precision")
	}
	if results[0].ReviewedCount != 4 || results[0].UsefulCount != 1 {
		t.Fatalf("counts = %d/%d, want reviewed=4 useful=1", results[0].ReviewedCount, results[0].UsefulCount)
	}
	if !near(results[0].Precision, 0.25) {
		t.Fatalf("precision = %.6f, want 0.25", results[0].Precision)
	}

	assertLowPrecisionPersisted(t, ctx, adminConn, fixture.OrgID, fixture.NewAlertID)
}

type precisionFixture struct {
	OrgID      string
	OutletID   string
	StaffID    string
	NewAlertID string
}

func precisionSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.rule_precision') IS NOT NULL
			AND to_regclass('public.rule_precision_decisions') IS NOT NULL
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'alerts'
				  AND column_name = 'visibility'
			)
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check rule precision schema state: %v", err)
	}

	return migrated
}

func seedPrecisionFixture(t *testing.T, ctx context.Context, conn *sql.DB) precisionFixture {
	t.Helper()

	fixture := precisionFixture{
		OrgID:      randomBaselineTestUUID(t),
		OutletID:   randomBaselineTestUUID(t),
		StaffID:    randomBaselineTestUUID(t),
		NewAlertID: randomBaselineTestUUID(t),
	}

	execPrecisionSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Precision Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execPrecisionSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Precision Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execPrecisionSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, 'CASHIER', 'Precision Cashier', 'hashed-pin', 'ACTIVE', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)

	insertPrecisionAlert(t, ctx, conn, fixture, randomBaselineTestUUID(t), RuleDiscountException, "USEFUL", "high")
	insertPrecisionAlert(t, ctx, conn, fixture, randomBaselineTestUUID(t), RuleDiscountException, "FALSE_ALARM", "high")
	insertPrecisionAlert(t, ctx, conn, fixture, randomBaselineTestUUID(t), RuleDiscountException, "FALSE_ALARM", "high")
	insertPrecisionAlert(t, ctx, conn, fixture, randomBaselineTestUUID(t), RuleDiscountException, "FALSE_ALARM", "medium")
	insertPrecisionAlert(t, ctx, conn, fixture, fixture.NewAlertID, RuleDiscountException, "NEW", "critical")
	insertPrecisionAlert(t, ctx, conn, fixture, randomBaselineTestUUID(t), RuleCashSkew, "NEW", "critical")

	return fixture
}

func insertPrecisionAlert(t *testing.T, ctx context.Context, conn *sql.DB, fixture precisionFixture, alertID, ruleKey, status, severity string) {
	t.Helper()

	execPrecisionSQL(t, ctx, conn, `
		INSERT INTO alerts (
			id,
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			summary_text,
			evidence,
			status,
			reviewed_at
		)
		VALUES (
			$1,
			$2,
			$3,
			$4,
			$5,
			$6,
			'Precision test alert.',
			'{"source":"precision-test"}'::jsonb,
			$7,
			CASE WHEN $7::text = 'NEW' THEN NULL ELSE now() END
		)
	`, alertID, fixture.OrgID, fixture.OutletID, ruleKey, severity, fixture.StaffID, status)
}

func assertLowPrecisionPersisted(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, alertID string) {
	t.Helper()

	var reviewedCount int
	var usefulCount int
	var precision float64
	var threshold float64
	var lowPrecision bool
	if err := conn.QueryRowContext(ctx, `
		SELECT reviewed_count, useful_count, precision::double precision, threshold::double precision, low_precision
		FROM rule_precision
		WHERE org_id = $1
		  AND rule_key = $2
	`, orgID, RuleDiscountException).Scan(&reviewedCount, &usefulCount, &precision, &threshold, &lowPrecision); err != nil {
		t.Fatalf("load persisted rule precision: %v", err)
	}
	if reviewedCount != 4 || usefulCount != 1 || !lowPrecision {
		t.Fatalf("persisted precision = reviewed %d useful %d low %v; want 4, 1, true", reviewedCount, usefulCount, lowPrecision)
	}
	if !near(precision, 0.25) || !near(threshold, 0.50) {
		t.Fatalf("persisted precision/threshold = %.6f/%.6f, want 0.25/0.50", precision, threshold)
	}

	var decisionCount int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM rule_precision_decisions
		WHERE org_id = $1
		  AND rule_key = $2
		  AND decision = 'LOW_PRECISION'
	`, orgID, RuleDiscountException).Scan(&decisionCount); err != nil {
		t.Fatalf("count precision decisions: %v", err)
	}
	if decisionCount != 1 {
		t.Fatalf("decision count = %d, want 1", decisionCount)
	}

	var visibility string
	var severity string
	if err := conn.QueryRowContext(ctx, `
		SELECT visibility, severity
		FROM alerts
		WHERE org_id = $1
		  AND id = $2
	`, orgID, alertID).Scan(&visibility, &severity); err != nil {
		t.Fatalf("load suppressed alert: %v", err)
	}
	if visibility != "low_precision" || severity != "high" {
		t.Fatalf("suppressed alert visibility/severity = %q/%q, want low_precision/high", visibility, severity)
	}
}

func execPrecisionSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec precision SQL: %v", err)
	}
}
