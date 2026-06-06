package synchealth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/config"
	"novotron/backend/internal/db"
	"novotron/backend/internal/notifications"
)

func TestInOpenWindow(t *testing.T) {
	tests := []struct {
		name      string
		reference time.Time
		startHour int
		endHour   int
		want      bool
	}{
		{
			name:      "inside same day window",
			reference: time.Date(2026, time.June, 6, 18, 0, 0, 0, time.UTC),
			startHour: 10,
			endHour:   23,
			want:      true,
		},
		{
			name:      "outside same day window",
			reference: time.Date(2026, time.June, 6, 9, 59, 0, 0, time.UTC),
			startHour: 10,
			endHour:   23,
			want:      false,
		},
		{
			name:      "inside overnight window after midnight",
			reference: time.Date(2026, time.June, 6, 1, 0, 0, 0, time.UTC),
			startHour: 22,
			endHour:   3,
			want:      true,
		},
		{
			name:      "empty window disabled",
			reference: time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC),
			startHour: 10,
			endHour:   10,
			want:      false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := InOpenWindow(test.reference, test.startHour, test.endHour)
			if got != test.want {
				t.Fatalf("InOpenWindow = %t, want %t", got, test.want)
			}
		})
	}
}

func TestMonitorCreatesAlertAndNotificationForSilentDevice(t *testing.T) {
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
	if !syncHealthSchemaReady(t, ctx, adminConn) {
		t.Skip("sync health schema is not migrated")
	}

	fixture := seedSyncHealthFixture(t, ctx, adminConn)
	defer cleanupSyncHealthFixture(t, ctx, adminConn, fixture.OrgID)

	appDB, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer appDB.Close()

	notificationService := notifications.NewService(appDB, notifications.Config{
		NtfyTopic: "sync-health-test",
	}, nil)
	monitor := NewMonitor(appDB, config.SyncHealthConfig{
		StaleAfterMinutes: 30,
		OpenStartHour:     10,
		OpenEndHour:       23,
	}, notificationService)

	reference := time.Date(2026, time.June, 6, 18, 0, 0, 0, time.UTC)
	result, err := monitor.Check(ctx, CheckRequest{
		OrgID:     fixture.OrgID,
		OutletID:  fixture.OutletID,
		Reference: reference,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !result.Checked || result.StaleDevices != 1 || result.AlertsCreated != 1 {
		t.Fatalf("Check result = %+v, want checked one stale device and one alert", result)
	}
	assertSyncHealthAlertState(t, ctx, adminConn, fixture, 1, 1)

	result, err = monitor.Check(ctx, CheckRequest{
		OrgID:     fixture.OrgID,
		OutletID:  fixture.OutletID,
		Reference: reference.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("Check duplicate: %v", err)
	}
	if result.AlertsCreated != 0 {
		t.Fatalf("duplicate Check AlertsCreated = %d, want 0", result.AlertsCreated)
	}
	assertSyncHealthAlertState(t, ctx, adminConn, fixture, 1, 1)
}

type syncHealthFixture struct {
	OrgID    string
	OutletID string
	DeviceID string
}

func syncHealthSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.devices') IS NOT NULL
			AND to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.notification_deliveries') IS NOT NULL
			AND to_regclass('public.jobs') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check sync health schema state: %v", err)
	}

	return migrated
}

func seedSyncHealthFixture(t *testing.T, ctx context.Context, conn *sql.DB) syncHealthFixture {
	t.Helper()

	fixture := syncHealthFixture{
		OrgID:    randomSyncHealthUUID(t),
		OutletID: randomSyncHealthUUID(t),
		DeviceID: randomSyncHealthUUID(t),
	}
	execSyncHealthSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Sync Health Org', '29ABCDE1234F1H1')
	`, fixture.OrgID)
	execSyncHealthSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Dinner Counter', 'Bengaluru', '29ABCDE1234F1H1', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execSyncHealthSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version, last_seen_at)
		VALUES ($1, $2, $3, 'sync-health-public-key', 'ACTIVE', 1, $4)
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID, time.Date(2026, time.June, 6, 17, 0, 0, 0, time.UTC))

	return fixture
}

func assertSyncHealthAlertState(t *testing.T, ctx context.Context, conn *sql.DB, fixture syncHealthFixture, wantAlerts int, wantDeliveries int) {
	t.Helper()

	var alerts int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM alerts
		WHERE org_id = $1
		  AND outlet_id = $2
		  AND rule_key = $3
		  AND severity = 'warning'
		  AND evidence->>'signal' = $3
		  AND evidence->>'leakage_flag' = 'soft'
		  AND evidence->>'device_id' = $4
	`, fixture.OrgID, fixture.OutletID, RuleKey, fixture.DeviceID).Scan(&alerts); err != nil {
		t.Fatalf("count sync health alerts: %v", err)
	}
	if alerts != wantAlerts {
		t.Fatalf("sync health alerts = %d, want %d", alerts, wantAlerts)
	}

	var deliveries int
	if err := conn.QueryRowContext(ctx, `
		SELECT count(*)
		FROM notification_deliveries nd
		JOIN alerts a
		  ON a.org_id = nd.org_id
		 AND a.id = nd.source_alert_id
		WHERE nd.org_id = $1
		  AND nd.channel = 'NTFY'
		  AND nd.kind = 'ALERT'
		  AND a.rule_key = $2
	`, fixture.OrgID, RuleKey).Scan(&deliveries); err != nil {
		t.Fatalf("count sync health notification deliveries: %v", err)
	}
	if deliveries != wantDeliveries {
		t.Fatalf("sync health deliveries = %d, want %d", deliveries, wantDeliveries)
	}
}

func cleanupSyncHealthFixture(t *testing.T, ctx context.Context, conn *sql.DB, orgID string) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM jobs WHERE org_id = $1`,
		`DELETE FROM notification_deliveries WHERE org_id = $1`,
		`DELETE FROM alerts WHERE org_id = $1`,
		`DELETE FROM devices WHERE org_id = $1`,
		`DELETE FROM outlets WHERE org_id = $1`,
		`DELETE FROM organizations WHERE id = $1`,
	} {
		execSyncHealthSQL(t, ctx, conn, query, orgID)
	}
}

func execSyncHealthSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute sync health SQL: %v", err)
	}
}

func randomSyncHealthUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
