package notifications

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

func TestServiceEnqueuesAlertAndDeliversNtfy(t *testing.T) {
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

	adminConn := openNotificationsAdmin(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !notificationsSchemaReady(t, ctx, adminConn) {
		t.Skip("notification schema is not migrated")
	}

	fixture := seedNotificationFixture(t, ctx, adminConn)
	defer cleanupNotificationFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	var sent []Message
	service := NewService(appDB, Config{NtfyTopic: "test-alerts", DigestEmailTo: "fallback@example.com"}, map[string]Channel{
		ChannelNtfy: ChannelFunc(func(_ context.Context, message Message) error {
			sent = append(sent, message)
			return nil
		}),
	})

	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return service.EnqueueAlert(txCtx, tx, fixture.AlertID)
	})
	if err != nil {
		t.Fatalf("EnqueueAlert: %v", err)
	}

	deliveryID := assertNotificationDelivery(t, ctx, adminConn, notificationDeliveryAssert{
		OrgID:   fixture.OrgID,
		Channel: ChannelNtfy,
		Kind:    KindAlert,
		Target:  "test-alerts",
		Status:  "PENDING",
	})
	payload := loadNotificationJobPayload(t, ctx, adminConn, fixture.OrgID, deliveryID)
	if err := service.HandleDeliveryJob(ctx, payload); err != nil {
		t.Fatalf("HandleDeliveryJob: %v", err)
	}

	if len(sent) != 1 {
		t.Fatalf("sent notifications = %d, want 1", len(sent))
	}
	if sent[0].Target != "test-alerts" {
		t.Fatalf("target = %q, want ntfy topic", sent[0].Target)
	}
	if !strings.Contains(sent[0].Subject, "Post-payment edit detected") {
		t.Fatalf("subject = %q, want alert summary", sent[0].Subject)
	}
	assertNotificationDeliverySent(t, ctx, adminConn, fixture.OrgID, deliveryID)
}

func TestServiceEnqueuesDigestAndDeliversEmail(t *testing.T) {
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

	adminConn := openNotificationsAdmin(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !notificationsSchemaReady(t, ctx, adminConn) {
		t.Skip("notification schema is not migrated")
	}

	fixture := seedNotificationFixture(t, ctx, adminConn)
	defer cleanupNotificationFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	var sent []Message
	service := NewService(appDB, Config{NtfyTopic: "test-alerts", DigestEmailTo: "fallback@example.com"}, map[string]Channel{
		ChannelEmail: ChannelFunc(func(_ context.Context, message Message) error {
			sent = append(sent, message)
			return nil
		}),
	})

	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return service.EnqueueDigest(txCtx, tx, fixture.DigestID)
	})
	if err != nil {
		t.Fatalf("EnqueueDigest: %v", err)
	}

	deliveryID := assertNotificationDelivery(t, ctx, adminConn, notificationDeliveryAssert{
		OrgID:   fixture.OrgID,
		Channel: ChannelEmail,
		Kind:    KindDigest,
		Target:  "owner@example.com",
		Status:  "PENDING",
	})
	payload := loadNotificationJobPayload(t, ctx, adminConn, fixture.OrgID, deliveryID)
	if err := service.HandleDeliveryJob(ctx, payload); err != nil {
		t.Fatalf("HandleDeliveryJob: %v", err)
	}

	if len(sent) != 1 {
		t.Fatalf("sent notifications = %d, want 1", len(sent))
	}
	if sent[0].Target != "owner@example.com" {
		t.Fatalf("target = %q, want owner email", sent[0].Target)
	}
	if !strings.Contains(sent[0].Subject, "Novotron daily digest: Notify Outlet 2026-06-06") {
		t.Fatalf("subject = %q, want digest subject", sent[0].Subject)
	}
	assertNotificationDeliverySent(t, ctx, adminConn, fixture.OrgID, deliveryID)
}

func TestServiceDoesNotEnqueueWhatsAppForNonCriticalAlert(t *testing.T) {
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

	adminConn := openNotificationsAdmin(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !notificationsSchemaReady(t, ctx, adminConn) {
		t.Skip("notification schema is not migrated")
	}

	fixture := seedNotificationFixture(t, ctx, adminConn)
	defer cleanupNotificationFixture(t, ctx, adminConn, fixture.OrgID)
	upsertWhatsAppSettings(t, ctx, adminConn, fixture.OrgID, true, "+919999999999", 5, 5)
	nonCriticalAlertID := insertNotificationAlert(t, ctx, adminConn, fixture, "high")

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewService(appDB, Config{
		NtfyTopic:       "test-alerts",
		DigestEmailTo:   "fallback@example.com",
		WhatsAppEnabled: true,
	}, map[string]Channel{})

	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return service.EnqueueAlert(txCtx, tx, nonCriticalAlertID)
	})
	if err != nil {
		t.Fatalf("EnqueueAlert: %v", err)
	}

	assertNoNotificationDelivery(t, ctx, adminConn, fixture.OrgID, ChannelWhatsApp, nonCriticalAlertID)
}

func TestServiceEnqueuesCriticalWhatsAppWhenEnabledAndOptedIn(t *testing.T) {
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

	adminConn := openNotificationsAdmin(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !notificationsSchemaReady(t, ctx, adminConn) {
		t.Skip("notification schema is not migrated")
	}

	fixture := seedNotificationFixture(t, ctx, adminConn)
	defer cleanupNotificationFixture(t, ctx, adminConn, fixture.OrgID)
	upsertWhatsAppSettings(t, ctx, adminConn, fixture.OrgID, true, "+919999999999", 5, 5)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	var sent []Message
	service := NewService(appDB, Config{
		NtfyTopic:       "test-alerts",
		DigestEmailTo:   "fallback@example.com",
		WhatsAppEnabled: true,
	}, map[string]Channel{
		ChannelWhatsApp: ChannelFunc(func(_ context.Context, message Message) error {
			sent = append(sent, message)
			return nil
		}),
	})

	err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		return service.EnqueueAlert(txCtx, tx, fixture.AlertID)
	})
	if err != nil {
		t.Fatalf("EnqueueAlert: %v", err)
	}

	deliveryID := assertNotificationDelivery(t, ctx, adminConn, notificationDeliveryAssert{
		OrgID:   fixture.OrgID,
		Channel: ChannelWhatsApp,
		Kind:    KindAlert,
		Target:  "+919999999999",
		Status:  "PENDING",
	})
	payload := loadNotificationJobPayload(t, ctx, adminConn, fixture.OrgID, deliveryID)
	if err := service.HandleDeliveryJob(ctx, payload); err != nil {
		t.Fatalf("HandleDeliveryJob: %v", err)
	}

	if len(sent) != 1 {
		t.Fatalf("sent whatsapp notifications = %d, want 1", len(sent))
	}
	if sent[0].Target != "+919999999999" {
		t.Fatalf("target = %q, want opted-in phone", sent[0].Target)
	}
	if !strings.Contains(sent[0].Subject, "Critical Novotron alert") {
		t.Fatalf("subject = %q, want critical marker", sent[0].Subject)
	}
	assertNotificationDeliverySent(t, ctx, adminConn, fixture.OrgID, deliveryID)
}

func TestServiceCapsWhatsAppPerOrg(t *testing.T) {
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

	adminConn := openNotificationsAdmin(t, ctx, adminDSN)
	defer func() {
		if err := adminConn.Close(); err != nil {
			t.Fatalf("close admin database: %v", err)
		}
	}()
	if !notificationsSchemaReady(t, ctx, adminConn) {
		t.Skip("notification schema is not migrated")
	}

	fixture := seedNotificationFixture(t, ctx, adminConn)
	defer cleanupNotificationFixture(t, ctx, adminConn, fixture.OrgID)
	upsertWhatsAppSettings(t, ctx, adminConn, fixture.OrgID, true, "+919999999999", 1, 1)
	secondAlertID := insertNotificationAlert(t, ctx, adminConn, fixture, "critical")

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	service := NewService(appDB, Config{
		NtfyTopic:       "test-alerts",
		DigestEmailTo:   "fallback@example.com",
		WhatsAppEnabled: true,
	}, map[string]Channel{})

	for _, alertID := range []string{fixture.AlertID, secondAlertID} {
		err = appDB.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
			return service.EnqueueAlert(txCtx, tx, alertID)
		})
		if err != nil {
			t.Fatalf("EnqueueAlert %s: %v", alertID, err)
		}
	}

	if count := countNotificationDeliveries(t, ctx, adminConn, fixture.OrgID, ChannelWhatsApp); count != 1 {
		t.Fatalf("whatsapp deliveries = %d, want capped at 1", count)
	}
	assertNoNotificationDelivery(t, ctx, adminConn, fixture.OrgID, ChannelWhatsApp, secondAlertID)
}

type notificationFixture struct {
	OrgID    string
	OutletID string
	StaffID  string
	UserID   string
	AlertID  string
	DigestID string
}

type notificationDeliveryAssert struct {
	OrgID   string
	Channel string
	Kind    string
	Target  string
	Status  string
}

func openNotificationsAdmin(t *testing.T, ctx context.Context, dsn string) *sql.DB {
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

func notificationsSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.notification_deliveries') IS NOT NULL
			AND to_regclass('public.org_notification_settings') IS NOT NULL
			AND to_regclass('public.jobs') IS NOT NULL
			AND to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.daily_digests') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check notification schema state: %v", err)
	}

	return migrated
}

func seedNotificationFixture(t *testing.T, ctx context.Context, conn *sql.DB) notificationFixture {
	t.Helper()

	fixture := notificationFixture{
		OrgID:    randomNotificationUUID(t),
		OutletID: randomNotificationUUID(t),
		StaffID:  randomNotificationUUID(t),
		UserID:   randomNotificationUUID(t),
	}

	execNotificationSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Notification Org', '29ABCDE1234F1Z5')
	`, fixture.OrgID)
	execNotificationSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Notify Outlet', 'Bengaluru', '29ABCDE1234F1Z5', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execNotificationSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, password_hash, status)
		VALUES ($1, $2, 'OWNER', 'owner@example.com', 'hash', 'ACTIVE')
	`, fixture.UserID, fixture.OrgID)
	execNotificationSQL(t, ctx, conn, `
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
		VALUES ($1, $2, $3, 'CASHIER', 'Notify Cashier', 'pin-hash', 'ACTIVE', now())
	`, fixture.StaffID, fixture.OrgID, fixture.OutletID)
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO alerts (
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			summary_text,
			evidence
		)
		VALUES (
			$1,
			$2,
			'post_payment_edit',
			'critical',
			$3,
			'Post-payment edit detected',
			'{"value_at_risk_minor":123400}'::jsonb
		)
		RETURNING id::text
	`, fixture.OrgID, fixture.OutletID, fixture.StaffID).Scan(&fixture.AlertID); err != nil {
		t.Fatalf("insert notification alert: %v", err)
	}
	digestBody := mustNotificationJSON(t, map[string]any{
		"outlet_name":   "Notify Outlet",
		"business_date": "2026-06-06",
		"net_sales":     9360,
	})
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO daily_digests (org_id, outlet_id, business_date, digest)
		VALUES ($1, $2, '2026-06-06'::date, $3::jsonb)
		RETURNING id::text
	`, fixture.OrgID, fixture.OutletID, string(digestBody)).Scan(&fixture.DigestID); err != nil {
		t.Fatalf("insert notification digest: %v", err)
	}

	return fixture
}

func insertNotificationAlert(t *testing.T, ctx context.Context, conn *sql.DB, fixture notificationFixture, severity string) string {
	t.Helper()

	var alertID string
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO alerts (
			org_id,
			outlet_id,
			rule_key,
			severity,
			staff_id,
			summary_text,
			evidence
		)
		VALUES (
			$1,
			$2,
			'post_payment_edit',
			$4,
			$3,
			'Post-payment edit detected',
			'{"value_at_risk_minor":123400}'::jsonb
		)
		RETURNING id::text
	`, fixture.OrgID, fixture.OutletID, fixture.StaffID, severity).Scan(&alertID); err != nil {
		t.Fatalf("insert notification alert: %v", err)
	}

	return alertID
}

func upsertWhatsAppSettings(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, enabled bool, target string, dailyCap int, windowCap int) {
	t.Helper()

	execNotificationSQL(t, ctx, conn, `
		INSERT INTO org_notification_settings (
			org_id,
			whatsapp_enabled,
			whatsapp_target,
			whatsapp_daily_cap,
			whatsapp_window_cap,
			whatsapp_window_seconds
		)
		VALUES ($1, $2, $3, $4, $5, 3600)
		ON CONFLICT (org_id)
		DO UPDATE SET
			whatsapp_enabled = EXCLUDED.whatsapp_enabled,
			whatsapp_target = EXCLUDED.whatsapp_target,
			whatsapp_daily_cap = EXCLUDED.whatsapp_daily_cap,
			whatsapp_window_cap = EXCLUDED.whatsapp_window_cap,
			whatsapp_window_seconds = EXCLUDED.whatsapp_window_seconds,
			updated_at = now()
	`, orgID, enabled, target, dailyCap, windowCap)
}

func assertNotificationDelivery(t *testing.T, ctx context.Context, conn *sql.DB, want notificationDeliveryAssert) string {
	t.Helper()

	var id string
	var subject string
	var body string
	if err := conn.QueryRowContext(ctx, `
		SELECT id::text, subject, body
		FROM notification_deliveries
		WHERE org_id = $1
		  AND channel = $2
		  AND kind = $3
		  AND target = $4
		  AND status = $5
	`, want.OrgID, want.Channel, want.Kind, want.Target, want.Status).Scan(&id, &subject, &body); err != nil {
		t.Fatalf("load notification delivery: %v", err)
	}
	if strings.TrimSpace(subject) == "" {
		t.Fatal("notification subject is empty")
	}
	if strings.TrimSpace(body) == "" {
		t.Fatal("notification body is empty")
	}

	return id
}

func loadNotificationJobPayload(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, deliveryID string) []byte {
	t.Helper()

	var payload []byte
	if err := conn.QueryRowContext(ctx, `
		SELECT payload
		FROM jobs
		WHERE org_id = $1
		  AND kind = $2
		  AND payload->>'delivery_id' = $3
		  AND status = 'PENDING'
		ORDER BY id DESC
		LIMIT 1
	`, orgID, DeliverJobKind, deliveryID).Scan(&payload); err != nil {
		t.Fatalf("load notification delivery job: %v", err)
	}

	return payload
}

func assertNotificationDeliverySent(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, deliveryID string) {
	t.Helper()

	var status string
	var attempts int
	var sent bool
	if err := conn.QueryRowContext(ctx, `
		SELECT status, attempts, sent_at IS NOT NULL
		FROM notification_deliveries
		WHERE org_id = $1
		  AND id = $2
	`, orgID, deliveryID).Scan(&status, &attempts, &sent); err != nil {
		t.Fatalf("load sent notification delivery: %v", err)
	}
	if status != "SENT" {
		t.Fatalf("status = %q, want SENT", status)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
	if !sent {
		t.Fatal("sent_at was not recorded")
	}
}

func assertNoNotificationDelivery(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, channel string, alertID string) {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)::int
		FROM notification_deliveries
		WHERE org_id = $1
		  AND channel = $2
		  AND source_alert_id = $3
	`, orgID, channel, alertID).Scan(&count); err != nil {
		t.Fatalf("count notification delivery: %v", err)
	}
	if count != 0 {
		t.Fatalf("%s deliveries for alert %s = %d, want 0", channel, alertID, count)
	}
}

func countNotificationDeliveries(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, channel string) int {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)::int
		FROM notification_deliveries
		WHERE org_id = $1
		  AND channel = $2
	`, orgID, channel).Scan(&count); err != nil {
		t.Fatalf("count notification deliveries: %v", err)
	}

	return count
}

func cleanupNotificationFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM scheduled_job_runs WHERE org_id = $1`,
		`DELETE FROM jobs WHERE org_id = $1`,
		`DELETE FROM notification_deliveries WHERE org_id = $1`,
		`DELETE FROM org_notification_settings WHERE org_id = $1`,
		`DELETE FROM daily_digests WHERE org_id = $1`,
		`DELETE FROM alerts WHERE org_id = $1`,
		`DELETE FROM users WHERE org_id = $1`,
		`DELETE FROM staff WHERE org_id = $1`,
		`DELETE FROM outlets WHERE org_id = $1`,
		`DELETE FROM organizations WHERE id = $1`,
	} {
		if _, err := conn.ExecContext(ctx, query, orgID); err != nil {
			t.Fatalf("cleanup notification fixture: %v", err)
		}
	}
}

func execNotificationSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec notification SQL: %v", err)
	}
}

func mustNotificationJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()

	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal notification JSON: %v", err)
	}

	return body
}

func randomNotificationUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
