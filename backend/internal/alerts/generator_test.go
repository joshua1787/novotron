package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/ai"
	"novotron/backend/internal/db"
	"novotron/backend/internal/rules"
)

func TestGeneratorDedupesOutboxSignalsAndLinksEvidence(t *testing.T) {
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
	if !alertGeneratorSchemaReady(t, ctx, adminConn) {
		t.Skip("alert generator schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)
	billID := randomAlertTestUUID(t)
	payload := mustAlertGeneratorJSON(t, map[string]any{
		"signal":             "post_payment_edit",
		"event_id":           fixture.EventIDB,
		"org_id":             fixture.OrgID,
		"outlet_id":          fixture.OutletID,
		"staff_id":           fixture.StaffID,
		"bill_id":            billID,
		"event_type":         "DISCOUNT_APPLIED",
		"server_seq":         2,
		"value_before_minor": 150000,
		"value_after_minor":  90000,
	})

	var outboxID int64
	if err := adminConn.QueryRowContext(ctx, `
		INSERT INTO outbox (org_id, topic, payload)
		VALUES ($1, $2, $3::jsonb)
		RETURNING id
	`, fixture.OrgID, "post_payment_edit", string(payload)).Scan(&outboxID); err != nil {
		t.Fatalf("insert alert signal outbox row: %v", err)
	}

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	generator := NewGenerator(appDB, nil)
	if err := generator.HandleJob(ctx, mustAlertGeneratorJSON(t, map[string]any{
		"org_id":    fixture.OrgID,
		"outbox_id": outboxID,
	})); err != nil {
		t.Fatalf("handle alert outbox signal first: %v", err)
	}
	if err := generator.HandleJob(ctx, mustAlertGeneratorJSON(t, map[string]any{
		"org_id":    fixture.OrgID,
		"outbox_id": outboxID,
	})); err != nil {
		t.Fatalf("handle alert outbox signal second: %v", err)
	}

	assertOneAlertWithEvidence(t, ctx, adminConn, fixture.OrgID, "post_payment_edit", "post_payment_edit:"+fixture.EventIDB, fixture.EventIDB)

	var published bool
	if err := adminConn.QueryRowContext(ctx, `
		SELECT published_at IS NOT NULL
		FROM outbox
		WHERE id = $1
	`, outboxID).Scan(&published); err != nil {
		t.Fatalf("load alert signal published_at: %v", err)
	}
	if !published {
		t.Fatal("outbox signal was not marked consumed")
	}
}

func TestGeneratorCreatesExactlyOneSignalAlert(t *testing.T) {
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
	if !alertGeneratorSchemaReady(t, ctx, adminConn) {
		t.Skip("alert generator schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)
	payload := mustAlertGeneratorJSON(t, map[string]any{
		"signal":              "cash_variance",
		"event_id":            fixture.EventIDB,
		"org_id":              fixture.OrgID,
		"outlet_id":           fixture.OutletID,
		"staff_id":            fixture.StaffID,
		"shift_session_id":    randomAlertTestUUID(t),
		"counted_cash_minor":  70000,
		"expected_cash_minor": 100000,
		"cash_variance_minor": -30000,
		"threshold_minor":     100,
	})

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	generator := NewGenerator(appDB, nil)
	first, err := generator.CreateAlertForSignal(ctx, fixture.OrgID, "cash_variance", payload)
	if err != nil {
		t.Fatalf("create signal alert first: %v", err)
	}
	second, err := generator.CreateAlertForSignal(ctx, fixture.OrgID, "cash_variance", payload)
	if err != nil {
		t.Fatalf("create signal alert second: %v", err)
	}
	if !first.Created {
		t.Fatal("first signal alert reused an existing alert")
	}
	if second.Created {
		t.Fatal("second signal alert created a duplicate")
	}
	if first.AlertID != second.AlertID {
		t.Fatalf("alert ids = %q, %q; want same deduped alert", first.AlertID, second.AlertID)
	}

	assertOneAlertWithEvidence(t, ctx, adminConn, fixture.OrgID, "cash_variance", first.LogicalKey, fixture.EventIDB)
}

func TestGeneratorDedupesRuleFindings(t *testing.T) {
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
	if !alertGeneratorSchemaReady(t, ctx, adminConn) {
		t.Skip("alert generator schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)
	finding := rules.Finding{
		RuleKey:  rules.RuleDiscountException,
		OrgID:    fixture.OrgID,
		OutletID: fixture.OutletID,
		StaffID:  fixture.StaffID,
		Counts: map[string]float64{
			"discount_minor": 30000,
			"gross_minor":    100000,
		},
		Baseline: map[string]float64{
			"peer_median_rate": 0.05,
		},
		EvidenceEventIDs: []string{fixture.EventIDA},
		Severity:         "high",
	}

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	generator := NewGenerator(appDB, nil)
	first, err := generator.CreateAlertsForFindings(ctx, []rules.Finding{finding})
	if err != nil {
		t.Fatalf("create rule finding alert first: %v", err)
	}
	second, err := generator.CreateAlertsForFindings(ctx, []rules.Finding{finding})
	if err != nil {
		t.Fatalf("create rule finding alert second: %v", err)
	}
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("generated alerts lengths = %d, %d; want 1, 1", len(first), len(second))
	}
	if !first[0].Created || second[0].Created {
		t.Fatalf("created flags = %v, %v; want first true and second false", first[0].Created, second[0].Created)
	}
	if first[0].AlertID != second[0].AlertID {
		t.Fatalf("alert ids = %q, %q; want same deduped alert", first[0].AlertID, second[0].AlertID)
	}

	assertOneAlertWithEvidence(t, ctx, adminConn, fixture.OrgID, rules.RuleDiscountException, first[0].LogicalKey, fixture.EventIDA)
}

func TestGeneratorAttachesValidAINarrationToFindingAlert(t *testing.T) {
	finding := rules.Finding{
		RuleKey:  rules.RuleDiscountException,
		OrgID:    randomAlertTestUUID(t),
		OutletID: randomAlertTestUUID(t),
		Severity: "high",
		Counts: map[string]float64{
			"discount_minor": 30000,
			"gross_minor":    100000,
		},
		Baseline: map[string]float64{
			"peer_median_rate": 0.05,
		},
	}
	expected := "The finding includes discount_minor 30000.00, gross_minor 100000.00, and peer_median_rate 0.05."

	generator := NewGeneratorWithNarrator(nil, nil, fixedAlertNarrator{text: expected})
	alert, _, _, err := generator.alertForFinding(context.Background(), finding)
	if err != nil {
		t.Fatalf("alert for finding: %v", err)
	}
	if alert.SummaryText != expected {
		t.Fatalf("summary_text = %q, want AI text %q", alert.SummaryText, expected)
	}

	evidence, ok := alert.Evidence.(map[string]any)
	if !ok {
		t.Fatalf("evidence type = %T, want map[string]any", alert.Evidence)
	}
	narration, ok := evidence["narration"].(map[string]any)
	if !ok {
		t.Fatalf("narration evidence = %#v, want map[string]any", evidence["narration"])
	}
	if narration["fallback"] != false {
		t.Fatalf("fallback = %#v, want false", narration["fallback"])
	}
}

func alertGeneratorSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.alert_evidence_events') IS NOT NULL
			AND to_regclass('public.outbox') IS NOT NULL
			AND to_regclass('public.events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check alert generator schema state: %v", err)
	}

	return migrated
}

func assertOneAlertWithEvidence(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, ruleKey string, logicalKey string, eventID string) {
	t.Helper()

	var alertID string
	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*), COALESCE(min(id::text), '')
		FROM alerts
		WHERE org_id = $1
		  AND rule_key = $2
		  AND evidence->>'logical_key' = $3
	`, orgID, ruleKey, logicalKey).Scan(&count, &alertID); err != nil {
		t.Fatalf("count generated alerts: %v", err)
	}
	if count != 1 {
		t.Fatalf("alert count = %d, want 1 for logical key %q", count, logicalKey)
	}

	var evidenceCount int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM alert_evidence_events
		WHERE org_id = $1
		  AND alert_id = $2
		  AND event_id = $3
	`, orgID, alertID, eventID).Scan(&evidenceCount); err != nil {
		t.Fatalf("count generated alert evidence: %v", err)
	}
	if evidenceCount != 1 {
		t.Fatalf("evidence count = %d, want 1", evidenceCount)
	}
}

func mustAlertGeneratorJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()

	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal alert generator JSON: %v", err)
	}

	return body
}

type fixedAlertNarrator struct {
	text string
}

func (n fixedAlertNarrator) Narrate(context.Context, ai.Finding) (ai.Narration, error) {
	return ai.Narration{
		Text:     n.text,
		Provider: "fixed",
		Model:    "fixed-test",
	}, nil
}
