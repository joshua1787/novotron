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

	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/db"
)

const (
	pairingOrgID    = "1c000000-0000-0000-0000-000000000001"
	pairingOutletID = "2c000000-0000-0000-0000-000000000001"
	pairingUserID   = "3c000000-0000-0000-0000-000000000001"
)

func TestDevicePairingLifecycle(t *testing.T) {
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
	router := devicePairingTestRouter(service, tokenService)
	ownerToken := issueTestAccessToken(t, tokenService, Principal{
		UserID: pairingUserID,
		OrgID:  pairingOrgID,
		Role:   RoleOwner,
	})

	pairCode := createPairCode(t, router, ownerToken)
	pairing := pairDevice(t, router, pairCode.Code, "ed25519-public-key-1", http.StatusCreated)
	if pairing.DeviceID == "" {
		t.Fatal("pairing response has empty device ID")
	}
	if pairing.DeviceToken == "" {
		t.Fatal("pairing response has empty device token")
	}

	claims, err := tokenService.ParseDeviceToken(pairing.DeviceToken)
	if err != nil {
		t.Fatalf("ParseDeviceToken: %v", err)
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
	if claims.TokenVersion != 1 {
		t.Fatalf("token TokenVersion = %d, want 1", claims.TokenVersion)
	}

	pairDevice(t, router, pairCode.Code, "ed25519-public-key-reuse", http.StatusUnauthorized)

	expiredCode := createPairCode(t, router, ownerToken)
	expirePairCode(t, ctx, adminConn, expiredCode.Code, now.Add(-time.Minute))
	pairDevice(t, router, expiredCode.Code, "ed25519-public-key-expired", http.StatusGone)
}

func devicePairingTestRouter(service *Service, tokenService *TokenService) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /v1/devices/pair-code", AuthMiddleware(tokenService)(RequireOwner(http.HandlerFunc(service.HandleCreateDevicePairCode))))
	mux.HandleFunc("POST /v1/devices/pair", service.HandlePairDevice)

	return mux
}

func createPairCode(t *testing.T, handler http.Handler, ownerToken string) pairCodeResponse {
	t.Helper()

	body, err := json.Marshal(pairCodeRequest{OutletID: pairingOutletID})
	if err != nil {
		t.Fatalf("marshal pair-code request: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/devices/pair-code", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("pair-code status = %d, want %d; body=%s", rec.Code, http.StatusCreated, rec.Body.String())
	}

	var response pairCodeResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode pair-code response: %v", err)
	}
	if normalizeDevicePairCode(response.Code) == "" {
		t.Fatalf("pair code = %q, want 6 digits", response.Code)
	}
	if !response.ExpiresAt.After(time.Date(2026, time.June, 6, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("ExpiresAt = %s, want future", response.ExpiresAt)
	}

	return response
}

func pairDevice(t *testing.T, handler http.Handler, code, publicKey string, wantStatus int) pairDeviceResponse {
	t.Helper()

	body, err := json.Marshal(pairDeviceRequest{
		Code:      code,
		PublicKey: publicKey,
	})
	if err != nil {
		t.Fatalf("marshal pair request: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/devices/pair", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("pair status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if wantStatus != http.StatusCreated {
		return pairDeviceResponse{}
	}

	var response pairDeviceResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode pair response: %v", err)
	}
	if response.TokenType != "Bearer" {
		t.Fatalf("TokenType = %q, want Bearer", response.TokenType)
	}
	if response.ExpiresIn != int64(DeviceTokenTTL.Seconds()) {
		t.Fatalf("ExpiresIn = %d, want %d", response.ExpiresIn, int64(DeviceTokenTTL.Seconds()))
	}

	return response
}

func devicePairingSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.device_pair_codes') IS NOT NULL
			AND to_regprocedure('public.auth_lookup_device_pair_code(text)') IS NOT NULL
			AND to_regprocedure('public.auth_prune_expired_device_pair_codes(timestamp with time zone)') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check device pairing schema state: %v", err)
	}

	return migrated
}

func seedDevicePairingFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	execDevicePairingSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Device Pairing Org', '29ABCDE1234F1P1')
	`, pairingOrgID)
	execDevicePairingSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Device Pairing Outlet', 'Bengaluru', '29ABCDE1234F1P1', 'KA')
	`, pairingOutletID, pairingOrgID)
	execDevicePairingSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, phone, password_hash, status)
		VALUES ($1, $2, $3, 'pairing-owner@example.test', '+919999999998', 'unused-password-hash', 'ACTIVE')
	`, pairingUserID, pairingOrgID, RoleOwner)
}

func expirePairCode(t *testing.T, ctx context.Context, conn *sql.DB, code string, expiresAt time.Time) {
	t.Helper()

	execDevicePairingSQL(t, ctx, conn, `
		UPDATE device_pair_codes
		SET expires_at = $2
		WHERE code_hash = $1
	`, devicePairCodeHash(code), expiresAt)
}

func cleanupDevicePairingFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM device_pair_codes WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM devices WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM users WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM staff_outlet_history WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM staff WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM scheduled_job_runs WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM outbox_dispatches WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM job_dead_letters WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM jobs WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM outbox WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM outlets WHERE org_id = '1c000000-0000-0000-0000-000000000001'`,
		`DELETE FROM organizations WHERE id = '1c000000-0000-0000-0000-000000000001'`,
	} {
		execDevicePairingSQL(t, ctx, conn, query)
	}
}

func execDevicePairingSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute device pairing SQL: %v", err)
	}
}
