package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

func TestPullReturnsOutletEventsAfterCursor(t *testing.T) {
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
	deviceBID := randomTestUUID(t)
	execSyncPushSQL(t, ctx, adminConn, `
		INSERT INTO devices (id, org_id, outlet_id, public_key, status, token_version)
		VALUES ($1, $2, $3, 'sync-pull-public-key', 'ACTIVE', 1)
	`, deviceBID, fixture.OrgID, fixture.OutletID)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	tokenService, err := auth.NewTokenService("sync-pull-test-secret-with-32-bytes")
	if err != nil {
		t.Fatalf("NewTokenService: %v", err)
	}
	deviceAToken := issueSyncDeviceToken(t, tokenService, fixture.DeviceID, fixture.OrgID, fixture.OutletID)
	deviceBToken := issueSyncDeviceToken(t, tokenService, deviceBID, fixture.OrgID, fixture.OutletID)

	router := syncPullTestRouter(database, tokenService)
	push := PushRequest{
		Events: []Envelope{
			syncPushEnvelope(t, fixture.DeviceID, 1),
			syncPushEnvelope(t, fixture.DeviceID, 2),
		},
	}
	pushResponse := postPush(t, router, deviceAToken, mustMarshalPushRequest(t, push), http.StatusOK)

	pullResponse := getPull(t, router, deviceBToken, "/v1/sync/pull?since=0", http.StatusOK)
	if len(pullResponse.Events) != 2 {
		t.Fatalf("pull event count = %d, want 2", len(pullResponse.Events))
	}
	if pullResponse.NextCursor != pushResponse.Acks[1].ServerSeq {
		t.Fatalf("NextCursor = %d, want %d", pullResponse.NextCursor, pushResponse.Acks[1].ServerSeq)
	}
	if heartbeat := loadSyncDeviceLastSeen(t, ctx, adminConn, deviceBID); !heartbeat.Valid {
		t.Fatal("device last_seen_at was not updated by pull")
	}
	for index, event := range pullResponse.Events {
		if event.DeviceID != fixture.DeviceID {
			t.Fatalf("event[%d].DeviceID = %q, want %q", index, event.DeviceID, fixture.DeviceID)
		}
		if event.ServerSeq != pushResponse.Acks[index].ServerSeq {
			t.Fatalf("event[%d].ServerSeq = %d, want %d", index, event.ServerSeq, pushResponse.Acks[index].ServerSeq)
		}
	}

	emptyResponse := getPull(t, router, deviceBToken, "/v1/sync/pull?since="+itoa64(pullResponse.NextCursor), http.StatusOK)
	if len(emptyResponse.Events) != 0 {
		t.Fatalf("empty pull event count = %d, want 0", len(emptyResponse.Events))
	}
	if emptyResponse.NextCursor != pullResponse.NextCursor {
		t.Fatalf("empty pull NextCursor = %d, want %d", emptyResponse.NextCursor, pullResponse.NextCursor)
	}

	upgradeResponse := getPull(t, router, deviceBToken, "/v1/sync/pull?since="+itoa64(pullResponse.NextCursor)+"&protocol_version=1", http.StatusOK)
	if !upgradeResponse.ForceUpgrade || upgradeResponse.Signal != ForceUpgradeSignal {
		t.Fatalf("force upgrade response = %+v, want FORCE_UPGRADE signal", upgradeResponse)
	}
}

func syncPullTestRouter(database *db.DB, tokenService *auth.TokenService) http.Handler {
	router := chi.NewRouter()
	service := NewService(database)
	router.With(auth.DeviceAuthMiddleware(database, tokenService)).Post("/v1/sync/push", service.HandlePush)
	router.With(auth.DeviceAuthMiddleware(database, tokenService)).Get("/v1/sync/pull", service.HandlePull)

	return router
}

func issueSyncDeviceToken(t *testing.T, tokenService *auth.TokenService, deviceID string, orgID string, outletID string) string {
	t.Helper()

	token, err := tokenService.IssueDeviceToken(auth.DevicePrincipal{
		DeviceID:     deviceID,
		OrgID:        orgID,
		OutletID:     outletID,
		TokenVersion: 1,
	})
	if err != nil {
		t.Fatalf("IssueDeviceToken: %v", err)
	}

	return token
}

func getPull(t *testing.T, handler http.Handler, deviceToken string, path string, wantStatus int) PullResponse {
	t.Helper()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+deviceToken)
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("pull status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if wantStatus != http.StatusOK {
		return PullResponse{}
	}

	var response PullResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode pull response: %v", err)
	}

	return response
}

func itoa64(value int64) string {
	return strconv.FormatInt(value, 10)
}
