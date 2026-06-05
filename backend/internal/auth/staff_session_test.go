package auth

import (
	"bytes"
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

const (
	staffSessionStaffID = "4c000000-0000-0000-0000-000000000001"
	staffSessionPIN     = "2468"
)

func TestStaffClockInIssuesActorSessionForPairedDevice(t *testing.T) {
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
	seedStaffSessionFixture(t, ctx, adminConn)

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
	router := staffSessionTestRouter(database, service, tokenService)
	ownerToken := issueTestAccessToken(t, tokenService, Principal{
		UserID: pairingUserID,
		OrgID:  pairingOrgID,
		Role:   RoleOwner,
	})

	pairCode := createPairCode(t, router, ownerToken)
	pairing := pairDevice(t, router, pairCode.Code, "ed25519-public-key-staff-session", http.StatusCreated)

	clockInStaff(t, router, pairing.DeviceToken, staffSessionStaffID, "0000", http.StatusUnauthorized)
	session := clockInStaff(t, router, pairing.DeviceToken, staffSessionStaffID, staffSessionPIN, http.StatusOK)
	if session.StaffID != staffSessionStaffID {
		t.Fatalf("StaffID = %q, want %q", session.StaffID, staffSessionStaffID)
	}
	if session.StaffSessionToken == "" {
		t.Fatal("staff session token is empty")
	}
	if session.TokenType != "Bearer" {
		t.Fatalf("TokenType = %q, want Bearer", session.TokenType)
	}
	if session.ExpiresIn != int64(StaffSessionTokenTTL.Seconds()) {
		t.Fatalf("ExpiresIn = %d, want %d", session.ExpiresIn, int64(StaffSessionTokenTTL.Seconds()))
	}

	claims, err := tokenService.ParseStaffSessionToken(session.StaffSessionToken)
	if err != nil {
		t.Fatalf("ParseStaffSessionToken: %v", err)
	}
	if claims.StaffID != staffSessionStaffID {
		t.Fatalf("token StaffID = %q, want %q", claims.StaffID, staffSessionStaffID)
	}
	if claims.DeviceID != pairing.DeviceID {
		t.Fatalf("token DeviceID = %q, want %q", claims.DeviceID, pairing.DeviceID)
	}
	if claims.OrgID != pairingOrgID {
		t.Fatalf("token OrgID = %q, want %q", claims.OrgID, pairingOrgID)
	}
	if claims.OutletID != pairingOutletID {
		t.Fatalf("token OutletID = %q, want %q", claims.OutletID, pairingOutletID)
	}

	stamp := assertEventActorStamp(t, router, pairing.DeviceToken, session.StaffSessionToken)
	if stamp.DeviceID != pairing.DeviceID {
		t.Fatalf("event DeviceID = %q, want %q", stamp.DeviceID, pairing.DeviceID)
	}
	if stamp.StaffID != staffSessionStaffID {
		t.Fatalf("event StaffID = %q, want %q", stamp.StaffID, staffSessionStaffID)
	}
}

func staffSessionTestRouter(database *db.DB, service *Service, tokenService *TokenService) http.Handler {
	router := chi.NewRouter()
	router.Post("/v1/devices/pair", service.HandlePairDevice)
	router.With(AuthMiddleware(tokenService), RequireOwner).Post("/v1/devices/pair-code", service.HandleCreateDevicePairCode)
	router.With(DeviceAuthMiddleware(database, tokenService)).Post("/v1/staff/clock-in", service.HandleStaffClockIn)
	router.With(DeviceAuthMiddleware(database, tokenService), StaffSessionMiddleware(tokenService)).Post("/v1/events/protected", func(w http.ResponseWriter, r *http.Request) {
		device, ok := DevicePrincipalFromContext(r.Context())
		if !ok {
			http.Error(w, "device principal missing", http.StatusUnauthorized)
			return
		}
		staff, ok := StaffPrincipalFromContext(r.Context())
		if !ok {
			http.Error(w, "staff principal missing", http.StatusUnauthorized)
			return
		}

		writeJSON(w, http.StatusOK, eventActorStamp{
			DeviceID: device.DeviceID,
			StaffID:  staff.StaffID,
		})
	})

	return router
}

type eventActorStamp struct {
	DeviceID string `json:"device_id"`
	StaffID  string `json:"staff_id"`
}

func seedStaffSessionFixture(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	pinHash, err := hashSecret(staffSessionPIN, HashParams{
		MemoryKiB:   64,
		Iterations:  1,
		Parallelism: 1,
		SaltLength:  16,
		KeyLength:   32,
	})
	if err != nil {
		t.Fatalf("hash fixture PIN: %v", err)
	}

	execDevicePairingSQL(t, ctx, conn, `
		INSERT INTO staff (id, org_id, current_outlet_id, role, display_name, pin_hash, status, consent_given_at)
		VALUES ($1, $2, $3, 'CASHIER', 'Clock In Cashier', $4, 'ACTIVE', $5)
	`, staffSessionStaffID, pairingOrgID, pairingOutletID, pinHash, time.Date(2026, time.June, 6, 9, 0, 0, 0, time.UTC))
}

func clockInStaff(t *testing.T, handler http.Handler, deviceToken, staffID, pin string, wantStatus int) staffSessionResponse {
	t.Helper()

	body, err := json.Marshal(staffClockInRequest{
		StaffID: staffID,
		PIN:     pin,
	})
	if err != nil {
		t.Fatalf("marshal clock-in request: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/staff/clock-in", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+deviceToken)
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("clock-in status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if wantStatus != http.StatusOK {
		return staffSessionResponse{}
	}

	var response staffSessionResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode clock-in response: %v", err)
	}

	return response
}

func assertEventActorStamp(t *testing.T, handler http.Handler, deviceToken, staffToken string) eventActorStamp {
	t.Helper()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/events/protected", nil)
	req.Header.Set("Authorization", "Bearer "+deviceToken)
	req.Header.Set(StaffSessionHeader, staffToken)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("event protected status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var response eventActorStamp
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode event actor stamp: %v", err)
	}

	return response
}
