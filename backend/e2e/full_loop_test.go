package e2e

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	adminDatabaseRole = "novotron_admin"
	businessDate      = "2026-06-06"
)

type demoIDs struct {
	Org          string
	Outlet       string
	OwnerUser    string
	ManagerStaff string
	CashierStaff string
	PeerStaff    string
	Device       string
	ShiftCashier string
	ShiftPeer    string
	Digest       string
	PostEdit     string
	CancelSpike  string
	StockGap     string
	Task         string
	EventPost    string
	EventCancel  string
	EventStock   string
}

func TestSeededDemoFullLoopE2E(t *testing.T) {
	if strings.TrimSpace(os.Getenv("NOVOTRON_E2E")) != "true" {
		t.Skip("NOVOTRON_E2E=true is required for full-loop E2E")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	db, databaseURL := openE2EDB(t, ctx)
	defer func() {
		_ = db.Close()
	}()

	runSeedDemo(t, ctx, databaseURL)

	assertCount(t, ctx, db, "paired active device", 1, `
		SELECT count(*)
		FROM devices
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND id = $3
		  AND status = 'ACTIVE'
		  AND token_version = 1
		  AND last_seen_at IS NOT NULL
	`, ids.Org, ids.Outlet, ids.Device)
	assertCount(t, ctx, db, "active pilot staff", 3, `
		SELECT count(*)
		FROM staff
		WHERE org_id = $1
		  AND current_outlet_id = $2
		  AND status = 'ACTIVE'
		  AND id = ANY($3::uuid[])
	`, ids.Org, ids.Outlet, uuidArray(ids.ManagerStaff, ids.CashierStaff, ids.PeerStaff))
	assertCount(t, ctx, db, "open staff outlet history", 3, `
		SELECT count(*)
		FROM staff_outlet_history
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND to_ts IS NULL
		  AND staff_id = ANY($3::uuid[])
	`, ids.Org, ids.Outlet, uuidArray(ids.ManagerStaff, ids.CashierStaff, ids.PeerStaff))
	assertCount(t, ctx, db, "seeded menu items", 4, `
		SELECT count(*)
		FROM menu_items
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND active
	`, ids.Org, ids.Outlet)
	assertCount(t, ctx, db, "seeded recipes", 4, `
		SELECT count(*)
		FROM recipes
		WHERE org_id = $1
	`, ids.Org)
	assertCount(t, ctx, db, "closed staff shifts", 2, `
		SELECT count(*)
		FROM shift_sessions
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND status = 'CLOSED'
		  AND id = ANY($3::uuid[])
		  AND opened_at IS NOT NULL
		  AND closed_at IS NOT NULL
	`, ids.Org, ids.Outlet, uuidArray(ids.ShiftCashier, ids.ShiftPeer))
	assertCount(t, ctx, db, "offline bills projected", 11, `
		SELECT count(*)
		FROM bills
		WHERE org_id = $1
		  AND outlet_id = $2
	`, ids.Org, ids.Outlet)
	assertCount(t, ctx, db, "paid bills projected", 8, `
		SELECT count(*)
		FROM bills
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND status = 'PAID'
		  AND paid_at IS NOT NULL
	`, ids.Org, ids.Outlet)
	assertCount(t, ctx, db, "cancelled bills projected", 3, `
		SELECT count(*)
		FROM bills
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND status = 'CANCELLED'
		  AND cancelled_at IS NOT NULL
	`, ids.Org, ids.Outlet)
	assertCount(t, ctx, db, "post-payment edit projected", 1, `
		SELECT count(*)
		FROM bills
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND edited_after_payment
		  AND value_before_minor > value_after_minor
		  AND paid_at IS NOT NULL
		  AND edited_at IS NOT NULL
	`, ids.Org, ids.Outlet)
	assertCount(t, ctx, db, "settled payments", 8, `
		SELECT count(*)
		FROM payments
		WHERE org_id = $1
		  AND settled
	`, ids.Org)
	assertCount(t, ctx, db, "offline sync evidence keys", 3, `
		SELECT count(*)
		FROM event_idempotency_keys
		WHERE org_id = $1
		  AND device_id = $2
		  AND event_id = ANY($3::uuid[])
	`, ids.Org, ids.Device, uuidArray(ids.EventPost, ids.EventCancel, ids.EventStock))
	assertCount(t, ctx, db, "stock movement evidence", 5, `
		SELECT count(*)
		FROM stock_events
		WHERE org_id = $1
		  AND outlet_id = $2
	`, ids.Org, ids.Outlet)

	assertAlertLoop(t, ctx, db)
	assertOwnerReviewAndManagerTask(t, ctx, db)
	assertDigestAndNotification(t, ctx, db)
}

func openE2EDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("DATABASE_URL is not set")
	}
	if err := requireAdminDatabaseRole(databaseURL); err != nil {
		t.Skipf("DATABASE_URL is not an admin database URL: %v", err)
	}

	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		t.Skipf("database unavailable: %v", err)
	}
	if err := requireMigratedSchema(ctx, db); err != nil {
		_ = db.Close()
		t.Skip(err.Error())
	}

	return db, databaseURL
}

func requireAdminDatabaseRole(databaseURL string) error {
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	if cfg.User != adminDatabaseRole {
		return fmt.Errorf("want %s, got %q", adminDatabaseRole, cfg.User)
	}

	return nil
}

func requireMigratedSchema(ctx context.Context, db *sql.DB) error {
	for _, table := range []string{
		"organizations",
		"outlets",
		"users",
		"staff",
		"staff_outlet_history",
		"devices",
		"menu_items",
		"recipes",
		"shift_sessions",
		"bills",
		"payments",
		"event_idempotency_keys",
		"stock_events",
		"alerts",
		"alert_evidence_events",
		"tasks",
		"daily_digests",
		"notification_deliveries",
	} {
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", "public."+table).Scan(&exists); err != nil {
			return fmt.Errorf("cannot inspect database schema: %w", err)
		}
		if !exists {
			return fmt.Errorf("database schema is not migrated: missing %s", table)
		}
	}

	return nil
}

func runSeedDemo(t *testing.T, ctx context.Context, databaseURL string) {
	t.Helper()

	cmd := exec.CommandContext(ctx, "go", "run", "./backend/cmd/seed-demo",
		"-database-url", databaseURL,
		"-business-date", businessDate,
	)
	cmd.Dir = repoRoot(t)
	cmd.Env = os.Environ()

	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("seed demo: %v\n%s", err, string(output))
	}
	if !strings.Contains(string(output), "owner@demo.novotron.ai") {
		t.Fatalf("seed demo output = %q, want owner login", string(output))
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test file")
	}

	return filepath.Clean(filepath.Join(filepath.Dir(filename), "..", ".."))
}

func assertAlertLoop(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	assertCount(t, ctx, db, "generated alerts", 3, `
		SELECT count(*)
		FROM alerts
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND rule_key = ANY($3::text[])
	`, ids.Org, ids.Outlet, textArray("post_payment_edit", "cancellation_spike", "stock_gap"))
	assertCount(t, ctx, db, "alert evidence links", 3, `
		SELECT count(*)
		FROM alert_evidence_events
		WHERE org_id = $1
		  AND alert_id = ANY($2::uuid[])
		  AND event_id = ANY($3::uuid[])
	`, ids.Org, uuidArray(ids.PostEdit, ids.CancelSpike, ids.StockGap), uuidArray(ids.EventPost, ids.EventCancel, ids.EventStock))

	expected := map[string]string{
		"cancellation_spike": ids.EventCancel,
		"post_payment_edit":  ids.EventPost,
		"stock_gap":          ids.EventStock,
	}
	rows, err := db.QueryContext(ctx, `
		SELECT rule_key, evidence->>'linked_event_id'
		FROM alerts
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND rule_key = ANY($3::text[])
	`, ids.Org, ids.Outlet, textArray("post_payment_edit", "cancellation_spike", "stock_gap"))
	if err != nil {
		t.Fatalf("query alert evidence: %v", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	got := map[string]string{}
	for rows.Next() {
		var ruleKey string
		var linkedEventID string
		if err := rows.Scan(&ruleKey, &linkedEventID); err != nil {
			t.Fatalf("scan alert evidence: %v", err)
		}
		got[ruleKey] = linkedEventID
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate alert evidence: %v", err)
	}
	for ruleKey, eventID := range expected {
		if got[ruleKey] != eventID {
			t.Fatalf("alert %s linked_event_id = %q, want %q", ruleKey, got[ruleKey], eventID)
		}
	}
}

func assertOwnerReviewAndManagerTask(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	assertCount(t, ctx, db, "owner reviewed stock gap", 1, `
		SELECT count(*)
		FROM alerts
		WHERE org_id = $1
		  AND id = $2
		  AND rule_key = 'stock_gap'
		  AND status = 'USEFUL'
		  AND reviewed_by = $3
		  AND reviewed_at IS NOT NULL
		  AND review_note <> ''
	`, ids.Org, ids.StockGap, ids.OwnerUser)
	assertCount(t, ctx, db, "manager task completed", 1, `
		SELECT count(*)
		FROM tasks
		WHERE org_id = $1
		  AND id = $2
		  AND alert_id = $3
		  AND assignee_staff_id = $4
		  AND status = 'DONE'
		  AND completed_at IS NOT NULL
		  AND attachment_object_key IS NOT NULL
	`, ids.Org, ids.Task, ids.StockGap, ids.ManagerStaff)
}

func assertDigestAndNotification(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	var alertCount int
	var closedTasks int
	var valueAtRisk int64
	if err := db.QueryRowContext(ctx, `
		SELECT jsonb_array_length(digest->'alerts'),
		       (digest->>'manager_tasks_closed')::integer,
		       (digest->>'total_value_at_risk')::bigint
		FROM daily_digests
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND id = $3
		  AND business_date = $4::date
	`, ids.Org, ids.Outlet, ids.Digest, businessDate).Scan(&alertCount, &closedTasks, &valueAtRisk); err != nil {
		t.Fatalf("query digest: %v", err)
	}
	if alertCount != 3 {
		t.Fatalf("digest alert count = %d, want 3", alertCount)
	}
	if closedTasks != 1 {
		t.Fatalf("digest manager_tasks_closed = %d, want 1", closedTasks)
	}
	if valueAtRisk != 272000 {
		t.Fatalf("digest total_value_at_risk = %d, want 272000", valueAtRisk)
	}

	assertCount(t, ctx, db, "sent digest notification", 1, `
		SELECT count(*)
		FROM notification_deliveries
		WHERE org_id = $1
		  AND source_digest_id = $2
		  AND channel = 'EMAIL'
		  AND kind = 'DIGEST'
		  AND target = 'owner@demo.novotron.ai'
		  AND status = 'SENT'
		  AND sent_at IS NOT NULL
	`, ids.Org, ids.Digest)
}

func assertCount(t *testing.T, ctx context.Context, db *sql.DB, label string, want int, query string, args ...any) {
	t.Helper()

	var got int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&got); err != nil {
		t.Fatalf("%s count: %v", label, err)
	}
	if got != want {
		t.Fatalf("%s count = %d, want %d", label, got, want)
	}
}

func uuidArray(values ...string) string {
	return "{" + strings.Join(values, ",") + "}"
}

func textArray(values ...string) string {
	return "{" + strings.Join(values, ",") + "}"
}

var ids = demoIDs{
	Org:          "92000000-0000-4000-8000-000000000001",
	Outlet:       "92000000-0000-4000-8000-000000000002",
	OwnerUser:    "92000000-0000-4000-8000-000000000003",
	ManagerStaff: "92000000-0000-4000-8000-000000000005",
	CashierStaff: "92000000-0000-4000-8000-000000000006",
	PeerStaff:    "92000000-0000-4000-8000-000000000007",
	Device:       "92000000-0000-4000-8000-000000000008",
	ShiftCashier: "92000000-0000-4000-8000-000000000009",
	ShiftPeer:    "92000000-0000-4000-8000-000000000010",
	Digest:       "92000000-0000-4000-8000-000000000011",
	PostEdit:     "92000000-0000-4000-8000-000000000501",
	CancelSpike:  "92000000-0000-4000-8000-000000000502",
	StockGap:     "92000000-0000-4000-8000-000000000503",
	Task:         "92000000-0000-4000-8000-000000000501",
	EventPost:    "92000000-0000-4000-8000-000000000401",
	EventCancel:  "92000000-0000-4000-8000-000000000402",
	EventStock:   "92000000-0000-4000-8000-000000000403",
}
