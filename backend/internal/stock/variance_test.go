package stock

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	"novotron/backend/internal/db"
)

func TestVarianceReviewerCreatesStockGapAlertForAnalogShortfall(t *testing.T) {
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

	adminConn := openStockAdminConn(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !stockVarianceSchemaReady(t, ctx, adminConn) {
		t.Skip("stock variance schema is not migrated")
	}

	fixture := seedStockFixture(t, ctx, adminConn)
	defer func() {
		cleanupStockVarianceAlerts(t, ctx, adminConn, fixture.OrgID)
		cleanupStockFixture(t, ctx, adminConn, fixture.OrgID)
	}()

	from := time.Date(2026, time.June, 5, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	seedStockVarianceEvent(t, ctx, adminConn, fixture.OrgID, fixture.OutletID, fixture.BeansID, EventStocktake, "100.0000", "opening-count", from)
	seedStockVarianceEvent(t, ctx, adminConn, fixture.OrgID, fixture.OutletID, fixture.BeansID, EventRecipeConsumed, "10.0000", recipeRef(randomStockTestUUID(t), fixture.BeansID), from.Add(12*time.Hour))
	seedStockVarianceEvent(t, ctx, adminConn, fixture.OrgID, fixture.OutletID, fixture.BeansID, EventStocktake, "70.0000", "closing-count", to)

	var rawEventCount int
	if err := adminConn.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE org_id = $1`, fixture.OrgID).Scan(&rawEventCount); err != nil {
		t.Fatalf("count raw billing events: %v", err)
	}
	if rawEventCount != 0 {
		t.Fatalf("raw event count = %d, want zero suspicious billing events", rawEventCount)
	}

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	reviewer := NewVarianceReviewer(appDB)
	first, err := reviewer.Review(ctx, VarianceWindow{
		OrgID:            fixture.OrgID,
		OutletID:         fixture.OutletID,
		From:             from,
		To:               to,
		ThresholdPercent: 10,
	})
	if err != nil {
		t.Fatalf("Review first: %v", err)
	}
	if len(first) != 1 || !first[0].Created {
		t.Fatalf("first review generated = %+v, want one created alert", first)
	}

	second, err := reviewer.Review(ctx, VarianceWindow{
		OrgID:            fixture.OrgID,
		OutletID:         fixture.OutletID,
		From:             from,
		To:               to,
		ThresholdPercent: 10,
	})
	if err != nil {
		t.Fatalf("Review second: %v", err)
	}
	if len(second) != 1 || second[0].Created || second[0].AlertID != first[0].AlertID {
		t.Fatalf("second review generated = %+v, want same reused alert", second)
	}

	assertStockGapAlert(t, ctx, adminConn, fixture.OrgID, fixture.OutletID, fixture.BeansID)
}

func stockVarianceSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.stock_events') IS NOT NULL
			AND to_regclass('public.ingredients') IS NOT NULL
			AND to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.alert_evidence_events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check stock variance schema state: %v", err)
	}

	return migrated
}

func seedStockVarianceEvent(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, outletID string, ingredientID string, eventType string, qty string, ref string, createdAt time.Time) {
	t.Helper()

	execStockSQL(t, ctx, conn, `
		INSERT INTO stock_events (
			org_id,
			outlet_id,
			ingredient_id,
			type,
			qty,
			ref,
			created_at
		)
		VALUES ($1, $2, $3, $4, $5::numeric, $6, $7)
	`, orgID, outletID, ingredientID, eventType, qty, ref, createdAt)
}

func assertStockGapAlert(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, outletID string, ingredientID string) {
	t.Helper()

	var count int
	var alertID string
	var evidenceBody []byte
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*), COALESCE(min(id::text), ''), COALESCE(min(evidence::text), '{}')
		FROM alerts
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND rule_key = 'stock_gap'
		  AND evidence->>'ingredient_id' = $3
	`, orgID, outletID, ingredientID).Scan(&count, &alertID, &evidenceBody); err != nil {
		t.Fatalf("load stock gap alert: %v", err)
	}
	if count != 1 {
		t.Fatalf("stock_gap alert count = %d, want 1", count)
	}

	var evidence map[string]any
	if err := json.Unmarshal(evidenceBody, &evidence); err != nil {
		t.Fatalf("decode stock gap evidence: %v", err)
	}
	if evidence["analog_hole"] != true {
		t.Fatalf("analog_hole = %#v, want true", evidence["analog_hole"])
	}
	if evidence["expected_qty"] != float64(10) || evidence["actual_qty"] != float64(30) || evidence["variance_qty"] != float64(20) {
		t.Fatalf("evidence quantities = expected %#v actual %#v variance %#v, want 10/30/20", evidence["expected_qty"], evidence["actual_qty"], evidence["variance_qty"])
	}
	if evidence["deterministic_source"] != "stock_variance_job" {
		t.Fatalf("deterministic_source = %#v, want stock_variance_job", evidence["deterministic_source"])
	}

	var linkedEvidence int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM alert_evidence_events
		WHERE org_id = $1
		  AND alert_id = $2
	`, orgID, alertID).Scan(&linkedEvidence); err != nil {
		t.Fatalf("count stock gap linked evidence events: %v", err)
	}
	if linkedEvidence != 0 {
		t.Fatalf("linked raw evidence events = %d, want 0 for analog stock-only evidence", linkedEvidence)
	}
}

func cleanupStockVarianceAlerts(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	execStockSQL(t, ctx, conn, `DELETE FROM alert_evidence_events WHERE org_id = $1`, orgID)
	execStockSQL(t, ctx, conn, `DELETE FROM alerts WHERE org_id = $1`, orgID)
}
