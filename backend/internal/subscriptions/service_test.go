package subscriptions

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
)

func TestServiceAppliesStubWebhookTransitions(t *testing.T) {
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

	adminConn := openSubscriptionAdmin(t, ctx, adminDSN)
	defer closeSubscriptionAdmin(t, adminConn)
	if !subscriptionSchemaReady(t, ctx, adminConn) {
		t.Skip("subscription schema is not migrated")
	}

	fixture := seedSubscriptionFixture(t, ctx, adminConn)
	defer cleanupSubscriptionFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewService(appDB, config.SubscriptionConfig{
		Provider:  "stub",
		GraceDays: 7,
	})
	service.now = func() time.Time {
		return time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	}

	success := fixture.webhook("evt-subscription-success-1", "subscription.payment_succeeded")
	active, err := service.ApplyWebhook(ctx, success)
	if err != nil {
		t.Fatalf("apply success webhook: %v", err)
	}
	if active.Status != StatusActive {
		t.Fatalf("status after success = %q, want %q", active.Status, StatusActive)
	}
	if active.FailureCount != 0 {
		t.Fatalf("failure count after success = %d, want 0", active.FailureCount)
	}

	failure := fixture.webhook("evt-subscription-failure-1", "subscription.payment_failed")
	pastDue, err := service.ApplyWebhook(ctx, failure)
	if err != nil {
		t.Fatalf("apply failure webhook: %v", err)
	}
	if pastDue.Status != StatusPastDue {
		t.Fatalf("status after failure = %q, want %q", pastDue.Status, StatusPastDue)
	}
	if pastDue.FailureCount != 1 {
		t.Fatalf("failure count after failure = %d, want 1", pastDue.FailureCount)
	}
	if pastDue.GraceUntil == nil || !pastDue.GraceUntil.Equal(time.Date(2026, 6, 17, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("grace_until = %v, want 2026-06-17T12:00:00Z", pastDue.GraceUntil)
	}

	duplicate, err := service.ApplyWebhook(ctx, failure)
	if err != nil {
		t.Fatalf("reapply duplicate failure webhook: %v", err)
	}
	if !duplicate.Duplicate {
		t.Fatal("duplicate webhook was not reported as duplicate")
	}
	if duplicate.FailureCount != 1 {
		t.Fatalf("failure count after duplicate = %d, want 1", duplicate.FailureCount)
	}

	recovery := fixture.webhook("evt-subscription-success-2", "subscription.payment_succeeded")
	restored, err := service.ApplyWebhook(ctx, recovery)
	if err != nil {
		t.Fatalf("apply recovery webhook: %v", err)
	}
	if restored.Status != StatusActive {
		t.Fatalf("status after recovery = %q, want %q", restored.Status, StatusActive)
	}
	if restored.GraceUntil != nil {
		t.Fatalf("grace_until after recovery = %v, want nil", restored.GraceUntil)
	}
	if restored.FailureCount != 0 {
		t.Fatalf("failure count after recovery = %d, want 0", restored.FailureCount)
	}
}

type subscriptionFixture struct {
	OrgID    string
	OutletID string
	UserID   string
}

func (f subscriptionFixture) webhook(eventID string, eventType string) WebhookEvent {
	return WebhookEvent{
		EventID:                eventID,
		Type:                   eventType,
		OrgID:                  f.OrgID,
		OutletID:               f.OutletID,
		ProviderSubscriptionID: "sub_" + f.OutletID,
		PlanCode:               "growth",
		CurrentPeriodStart:     "2026-06-01T00:00:00Z",
		CurrentPeriodEnd:       "2026-07-01T00:00:00Z",
		OccurredAt:             "2026-06-10T12:00:00Z",
	}
}

func openSubscriptionAdmin(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	if err := conn.PingContext(ctx); err != nil {
		t.Skipf("admin database unavailable: %v", err)
	}

	return conn
}

func closeSubscriptionAdmin(t *testing.T, conn *sql.DB) {
	t.Helper()

	if err := conn.Close(); err != nil {
		t.Fatalf("close admin database: %v", err)
	}
}

func subscriptionSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	var rlsEnabled bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.platform_subscriptions') IS NOT NULL
			AND to_regclass('public.platform_subscription_events') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check subscription schema state: %v", err)
	}
	if !migrated {
		return false
	}
	if err := conn.QueryRowContext(ctx, `
		SELECT relrowsecurity
		FROM pg_class
		WHERE relname = 'platform_subscriptions'
	`).Scan(&rlsEnabled); err != nil {
		t.Fatalf("check platform subscription RLS state: %v", err)
	}
	if rlsEnabled {
		t.Fatalf("platform_subscriptions has RLS enabled; platform billing must not be tenant RLS data")
	}

	return true
}

func seedSubscriptionFixture(t *testing.T, ctx context.Context, conn *sql.DB) subscriptionFixture {
	t.Helper()

	fixture := subscriptionFixture{
		OrgID:    randomSubscriptionUUID(t),
		OutletID: randomSubscriptionUUID(t),
		UserID:   randomSubscriptionUUID(t),
	}
	execSubscriptionSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Subscription Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execSubscriptionSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Subscription Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execSubscriptionSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, email, password_hash, role)
		VALUES ($1, $2, $3, 'test-password-hash', 'OWNER')
	`, fixture.UserID, fixture.OrgID, "subscription-owner-"+randomSubscriptionHex(t, 4)+"@example.test")

	return fixture
}

func cleanupSubscriptionFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM platform_subscription_events WHERE org_id = $1`,
		`DELETE FROM platform_subscriptions WHERE org_id = $1`,
		`DELETE FROM users WHERE org_id = $1`,
		`DELETE FROM outlets WHERE org_id = $1`,
		`DELETE FROM organizations WHERE id = $1`,
	} {
		if _, err := conn.ExecContext(ctx, query, orgID); err != nil {
			t.Fatalf("cleanup subscription fixture with %q: %v", query, err)
		}
	}
}

func execSubscriptionSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec subscription SQL: %v\nquery: %s", err, query)
	}
}

func randomSubscriptionUUID(t *testing.T) string {
	t.Helper()

	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("random uuid: %v", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw)

	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

func randomSubscriptionHex(t *testing.T, bytesLen int) string {
	t.Helper()

	raw := make([]byte, bytesLen)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("random hex: %v", err)
	}

	return hex.EncodeToString(raw)
}
