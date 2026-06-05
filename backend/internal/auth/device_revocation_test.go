package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

func TestDeviceRevocationRejectsPreviousTokenWithWipeLocal(t *testing.T) {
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
	if !devicePairingSchemaReady(t, ctx, adminConn) {
		t.Skip("device pairing schema is not migrated")
	}

	cleanupDevicePairingFixtures(t, ctx, adminConn)
	defer cleanupDevicePairingFixtures(t, ctx, adminConn)
	seedDevicePairingFixtures(t, ctx, adminConn)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	now := time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)
	tokenService := newTestTokenService(t, now)
	service := NewService(database, tokenService)
	service.now = func() time.Time {
		return now
	}
	router := deviceRevocationTestRouter(database, service, tokenService)
	ownerToken := issueTestAccessToken(t, tokenService, Principal{
		UserID: pairingUserID,
		OrgID:  pairingOrgID,
		Role:   RoleOwner,
	})

	pairCode := createPairCode(t, router, ownerToken)
	pairing := pairDevice(t, router, pairCode.Code, "ed25519-public-key-revoke", http.StatusCreated)

	assertDeviceProtected(t, router, pairing.DeviceToken, http.StatusNoContent, "")
	revokeDevice(t, router, ownerToken, pairing.DeviceID)
	assertDeviceProtected(t, router, pairing.DeviceToken, http.StatusUnauthorized, "WIPE_LOCAL")
}

func deviceRevocationTestRouter(database *db.DB, service *Service, tokenService *TokenService) http.Handler {
	router := chi.NewRouter()
	router.Post("/v1/devices/pair", service.HandlePairDevice)
	router.With(AuthMiddleware(tokenService), RequireOwner).Post("/v1/devices/pair-code", service.HandleCreateDevicePairCode)
	router.With(AuthMiddleware(tokenService), RequireOwner).Post("/v1/devices/{id}/revoke", service.HandleRevokeDevice)
	router.With(DeviceAuthMiddleware(database, tokenService)).Get("/v1/device/protected", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := DevicePrincipalFromContext(r.Context()); !ok {
			http.Error(w, "device principal missing", http.StatusUnauthorized)
			return
		}
		if _, ok := db.TenantFromContext(r.Context()); !ok {
			http.Error(w, "tenant missing", http.StatusUnauthorized)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	})

	return router
}

func revokeDevice(t *testing.T, handler http.Handler, ownerToken, deviceID string) {
	t.Helper()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/devices/"+deviceID+"/revoke", nil)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d, want %d; body=%s", rec.Code, http.StatusNoContent, rec.Body.String())
	}
}

func assertDeviceProtected(t *testing.T, handler http.Handler, deviceToken string, wantStatus int, wantSignal string) {
	t.Helper()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/device/protected", nil)
	req.Header.Set("Authorization", "Bearer "+deviceToken)
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("device protected status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if wantSignal == "" {
		return
	}

	var response struct {
		Signal string `json:"signal"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode device auth error: %v", err)
	}
	if response.Signal != wantSignal {
		t.Fatalf("signal = %q, want %q", response.Signal, wantSignal)
	}
}
