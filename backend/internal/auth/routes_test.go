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
	routesOrgID    = "1b000000-0000-0000-0000-000000000001"
	routesOutletID = "2b000000-0000-0000-0000-000000000001"
	routesUserID   = "3b000000-0000-0000-0000-000000000001"
	routesEmail    = "owner-auth@example.test"
	routesPassword = "correct horse battery staple"
)

func TestOwnerAuthEndpointsLifecycle(t *testing.T) {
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
	if !authRoutesSchemaReady(t, ctx, adminConn) {
		t.Skip("auth routes schema is not migrated")
	}

	cleanupAuthRoutesFixtures(t, ctx, adminConn)
	defer cleanupAuthRoutesFixtures(t, ctx, adminConn)
	seedAuthRoutesFixtures(t, ctx, adminConn)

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

	router := authRoutesTestRouter(service, tokenService)
	loginPair := postTokenRequest(t, router, "/v1/auth/login", http.StatusOK, map[string]string{
		"email":    routesEmail,
		"password": routesPassword,
	})

	rec := httptest.NewRecorder()
	protectedReq := httptest.NewRequest(http.MethodGet, "/v1/protected", nil)
	protectedReq.Header.Set("Authorization", "Bearer "+loginPair.AccessToken)
	router.ServeHTTP(rec, protectedReq)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("protected status = %d, want %d; body=%s", rec.Code, http.StatusNoContent, rec.Body.String())
	}

	refreshedPair := postTokenRequest(t, router, "/v1/auth/refresh", http.StatusOK, map[string]string{
		"refresh_token": loginPair.RefreshToken,
	})
	postRawRequest(t, router, "/v1/auth/refresh", http.StatusUnauthorized, map[string]string{
		"refresh_token": loginPair.RefreshToken,
	})

	postRawRequest(t, router, "/v1/auth/logout", http.StatusNoContent, map[string]string{
		"refresh_token": refreshedPair.RefreshToken,
	})
	postRawRequest(t, router, "/v1/auth/refresh", http.StatusUnauthorized, map[string]string{
		"refresh_token": refreshedPair.RefreshToken,
	})
}

func authRoutesTestRouter(service *Service, tokenService *TokenService) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/auth/login", service.HandleLogin)
	mux.HandleFunc("POST /v1/auth/refresh", service.HandleRefresh)
	mux.HandleFunc("POST /v1/auth/logout", service.HandleLogout)
	mux.Handle("GET /v1/protected", AuthMiddleware(tokenService)(RequireOwner(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := PrincipalFromContext(r.Context()); !ok {
			http.Error(w, "principal missing", http.StatusUnauthorized)
			return
		}
		if _, ok := db.TenantFromContext(r.Context()); !ok {
			http.Error(w, "tenant missing", http.StatusUnauthorized)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	}))))

	return mux
}

func postTokenRequest(t *testing.T, handler http.Handler, path string, wantStatus int, payload map[string]string) tokenResponse {
	t.Helper()

	rec := postRawRequest(t, handler, path, wantStatus, payload)
	var response tokenResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if response.TokenType != "Bearer" {
		t.Fatalf("TokenType = %q, want Bearer", response.TokenType)
	}
	if response.AccessToken == "" || response.RefreshToken == "" {
		t.Fatal("token response has empty access or refresh token")
	}

	return response
}

func postRawRequest(t *testing.T, handler http.Handler, path string, wantStatus int, payload map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request body: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s status = %d, want %d; body=%s", path, rec.Code, wantStatus, rec.Body.String())
	}

	return rec
}

func authRoutesSchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.auth_refresh_tokens') IS NOT NULL
			AND to_regprocedure('public.auth_lookup_user_by_email(text)') IS NOT NULL
	`).Scan(&migrated); err != nil {
		t.Fatalf("check auth routes schema state: %v", err)
	}

	return migrated
}

func seedAuthRoutesFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	passwordHash, err := hashSecret(routesPassword, HashParams{
		MemoryKiB:   64,
		Iterations:  1,
		Parallelism: 1,
		SaltLength:  16,
		KeyLength:   32,
	})
	if err != nil {
		t.Fatalf("hash fixture password: %v", err)
	}

	execAuthRoutesSQL(t, ctx, conn, `
		INSERT INTO organizations (id, name, gstin)
		VALUES ($1, 'Auth Routes Org', '29ABCDE1234F1Y1')
	`, routesOrgID)
	execAuthRoutesSQL(t, ctx, conn, `
		INSERT INTO outlets (id, org_id, name, address, gstin, place_of_supply)
		VALUES ($1, $2, 'Auth Routes Outlet', 'Bengaluru', '29ABCDE1234F1Y1', 'KA')
	`, routesOutletID, routesOrgID)
	execAuthRoutesSQL(t, ctx, conn, `
		INSERT INTO users (id, org_id, role, email, phone, password_hash, status)
		VALUES ($1, $2, $3, $4, '+919999999999', $5, 'ACTIVE')
	`, routesUserID, routesOrgID, RoleOwner, routesEmail, passwordHash)
}

func cleanupAuthRoutesFixtures(t *testing.T, ctx context.Context, conn *sql.DB) {
	t.Helper()

	for _, query := range []string{
		`DELETE FROM auth_refresh_tokens WHERE org_id = '1b000000-0000-0000-0000-000000000001'`,
		`DELETE FROM users WHERE org_id = '1b000000-0000-0000-0000-000000000001'`,
		`DELETE FROM outlets WHERE org_id = '1b000000-0000-0000-0000-000000000001'`,
		`DELETE FROM organizations WHERE id = '1b000000-0000-0000-0000-000000000001'`,
	} {
		execAuthRoutesSQL(t, ctx, conn, query)
	}
	execAuthRoutesSQL(t, ctx, conn, `
		DELETE FROM auth_login_buckets WHERE identifier_hash = $1
	`, loginIdentifierHash(routesEmail))
}

func execAuthRoutesSQL(t *testing.T, ctx context.Context, conn *sql.DB, query string, args ...any) {
	t.Helper()

	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("execute auth routes SQL: %v", err)
	}
}
