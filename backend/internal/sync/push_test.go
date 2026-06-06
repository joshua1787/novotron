package sync

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

func TestPushReplaysIdempotentlyAndOrdersServerSeq(t *testing.T) {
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
	if !syncIngestSchemaReady(t, ctx, adminConn) {
		t.Skip("sync ingest schema is not migrated")
	}

	fixture := seedSyncPushFixture(t, ctx, adminConn)
	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	tokenService, err := auth.NewTokenService("sync-push-test-secret-with-32-bytes")
	if err != nil {
		t.Fatalf("NewTokenService: %v", err)
	}
	deviceToken, err := tokenService.IssueDeviceToken(auth.DevicePrincipal{
		DeviceID:     fixture.DeviceID,
		OrgID:        fixture.OrgID,
		OutletID:     fixture.OutletID,
		TokenVersion: 1,
	})
	if err != nil {
		t.Fatalf("IssueDeviceToken: %v", err)
	}

	router := syncPushTestRouter(database, tokenService)
	request := PushRequest{
		Events: []Envelope{
			syncPushEnvelope(t, fixture.DeviceID, 1),
			syncPushEnvelope(t, fixture.DeviceID, 2),
		},
	}
	body := mustMarshalPushRequest(t, request)

	first := postPush(t, router, deviceToken, body, http.StatusOK)
	if len(first.Acks) != 2 {
		t.Fatalf("ack count = %d, want 2", len(first.Acks))
	}
	if first.LastAckedLocalSeq != 2 {
		t.Fatalf("LastAckedLocalSeq = %d, want 2", first.LastAckedLocalSeq)
	}
	if first.Acks[0].ServerSeq >= first.Acks[1].ServerSeq {
		t.Fatalf("server seqs not increasing in submission order: %+v", first.Acks)
	}

	second := postPush(t, router, deviceToken, body, http.StatusOK)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("replay response changed\nfirst:  %+v\nsecond: %+v", first, second)
	}

	if count := countSyncPushRows(t, ctx, adminConn, `SELECT count(*) FROM events WHERE org_id = $1`, fixture.OrgID); count != 2 {
		t.Fatalf("events count = %d, want 2", count)
	}
	if count := countSyncPushRows(t, ctx, adminConn, `SELECT count(*) FROM outbox WHERE org_id = $1`, fixture.OrgID); count != 2 {
		t.Fatalf("outbox count = %d, want 2", count)
	}

	heartbeat := loadSyncDeviceLastSeen(t, ctx, adminConn, fixture.DeviceID)
	if !heartbeat.Valid {
		t.Fatal("device last_seen_at was not updated by push")
	}

	oldHeartbeat := setSyncDeviceLastSeenToPast(t, ctx, adminConn, fixture.DeviceID)
	empty := postPush(t, router, deviceToken, mustMarshalPushRequest(t, PushRequest{}), http.StatusOK)
	if empty.LastAckedLocalSeq != 2 {
		t.Fatalf("empty push LastAckedLocalSeq = %d, want 2", empty.LastAckedLocalSeq)
	}
	heartbeat = loadSyncDeviceLastSeen(t, ctx, adminConn, fixture.DeviceID)
	if !heartbeat.Valid || !heartbeat.Time.After(oldHeartbeat) {
		t.Fatalf("device heartbeat after empty push = %#v, want after %s", heartbeat, oldHeartbeat)
	}
}

type syncPushFixture struct {
	OrgID    string
	OutletID string
	DeviceID string
}

func syncPushTestRouter(database *db.DB, tokenService *auth.TokenService) http.Handler {
	router := chi.NewRouter()
	service := NewService(database)
	router.With(auth.DeviceAuthMiddleware(database, tokenService)).Post("/v1/sync/push", service.HandlePush)

	return router
}

func syncIngestSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.events') IS NOT NULL
			AND to_regclass('public.outbox') IS NOT NULL
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check sync ingest schema state: %v", err)
	}

	return migrated
}

func seedSyncPushFixture(t *testing.T, ctx context.Context, conn *sql.DB) syncPushFixture {
	t.Helper()

	fixture := syncPushFixture{
		OrgID:    randomTestUUID(t),
		OutletID: randomTestUUID(t),
		DeviceID: randomTestUUID(t),
	}
	execSyncPushSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Sync Push Org', '29ABCDE1234F1S1')
	`, fixture.OrgID)
	execSyncPushSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Sync Push Outlet', 'Bengaluru', '29ABCDE1234F1S1', 'KA')
	`, fixture.OutletID, fixture.OrgID)
	execSyncPushSQL(t, ctx, conn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version)
		VALUES ($1, $2, $3, 'sync-push-public-key', 'ACTIVE', 1)
	`, fixture.DeviceID, fixture.OrgID, fixture.OutletID)

	return fixture
}

func syncPushEnvelope(t *testing.T, deviceID string, localSeq int64) Envelope {
	t.Helper()

	payload, err := json.Marshal(map[string]any{
		"bill_id": randomTestUUID(t),
		"source":  "sync_push_test",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	return Envelope{
		EventID:       randomTestUUID(t),
		DeviceID:      deviceID,
		LocalSeq:      localSeq,
		ClientTS:      time.Date(2026, time.June, 6, 10, int(localSeq), 0, 0, time.UTC),
		Type:          "bill_opened",
		SchemaVersion: 1,
		Payload:       payload,
	}
}

func mustMarshalPushRequest(t *testing.T, request PushRequest) []byte {
	t.Helper()

	body, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal push request: %v", err)
	}

	return body
}

func postPush(t *testing.T, handler http.Handler, deviceToken string, body []byte, wantStatus int) PushResponse {
	t.Helper()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/sync/push", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+deviceToken)
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("push status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if wantStatus != http.StatusOK {
		return PushResponse{}
	}

	var response PushResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode push response: %v", err)
	}

	return response
}

func countSyncPushRows(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) int {
	t.Helper()

	var count int
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		t.Fatalf("count sync push rows: %v", err)
	}

	return count
}

func loadSyncDeviceLastSeen(t *testing.T, ctx context.Context, conn *sql.DB, deviceID string) sql.NullTime {
	t.Helper()

	var lastSeen sql.NullTime
	if err := conn.QueryRowContext(ctx, `
		SELECT last_seen_at
		FROM devices
		WHERE id = $1
	`, deviceID).Scan(&lastSeen); err != nil {
		t.Fatalf("load sync device heartbeat: %v", err)
	}

	return lastSeen
}

func setSyncDeviceLastSeenToPast(t *testing.T, ctx context.Context, conn *sql.DB, deviceID string) time.Time {
	t.Helper()

	var lastSeen time.Time
	if err := conn.QueryRowContext(ctx, `
		UPDATE devices
		SET last_seen_at = now() - interval '1 hour'
		WHERE id = $1
		RETURNING last_seen_at
	`, deviceID).Scan(&lastSeen); err != nil {
		t.Fatalf("set sync device heartbeat to past: %v", err)
	}

	return lastSeen
}

func execSyncPushSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute sync push SQL: %v", err)
	}
}

func randomTestUUID(t *testing.T) string {
	t.Helper()

	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("read random uuid bytes: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
