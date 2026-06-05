package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

func TestAlertQueryEndpointsReturnEvidenceEventsAndRespectTenantRLS(t *testing.T) {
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
	if !alertQuerySchemaReady(t, ctx, adminConn) {
		t.Skip("alert query schema is not migrated")
	}

	fixture := seedAlertEvidenceFixture(t, ctx, adminConn)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	alertID := createAlertQueryFixtureAlert(t, ctx, database, fixture)
	lowerSeverityID := createAlertQueryFixtureLowAlert(t, ctx, database, fixture)

	tokenService := newAlertQueryTokenService(t)
	router := alertQueryTestRouter(database, tokenService)
	ownerToken := issueAlertQueryToken(t, tokenService, fixture.OrgID, auth.RoleOwner)

	list := getAlertList(t, router, ownerToken, "/v1/alerts?status=new&limit=10&outlet_id="+fixture.OutletID, http.StatusOK)
	if len(list.Alerts) != 2 {
		t.Fatalf("listed alerts = %d, want 2", len(list.Alerts))
	}
	if list.Alerts[0].ID != alertID {
		t.Fatalf("first listed alert ID = %q, want high-severity %q", list.Alerts[0].ID, alertID)
	}
	if list.Alerts[1].ID != lowerSeverityID {
		t.Fatalf("second listed alert ID = %q, want low-severity %q", list.Alerts[1].ID, lowerSeverityID)
	}
	if list.Alerts[0].Numbers.Counts["post_payment_edits"] != 2 {
		t.Fatalf("list counts = %+v, want post_payment_edits=2", list.Alerts[0].Numbers.Counts)
	}

	detail := getAlertDetail(t, router, ownerToken, alertID, http.StatusOK)
	if detail.ID != alertID {
		t.Fatalf("detail ID = %q, want %q", detail.ID, alertID)
	}
	if detail.SummaryText != "Two post-payment edits were detected." {
		t.Fatalf("summary_text = %q", detail.SummaryText)
	}
	if detail.Numbers.Counts["post_payment_edits"] != 2 || detail.Numbers.Baseline["post_payment_edits"] != 0.25 {
		t.Fatalf("numbers = %+v, want count 2 baseline 0.25", detail.Numbers)
	}
	if len(detail.EvidenceEvents) != 2 {
		t.Fatalf("evidence events = %d, want 2", len(detail.EvidenceEvents))
	}
	if detail.EvidenceEvents[0].EventID != fixture.EventIDA || detail.EvidenceEvents[1].EventID != fixture.EventIDB {
		t.Fatalf("evidence event order = %+v, want [%s %s]", detail.EvidenceEvents, fixture.EventIDA, fixture.EventIDB)
	}
	assertAlertEvidenceEventResolvable(t, ctx, adminConn, fixture.OrgID, detail.EvidenceEvents[0])

	managerToken := issueAlertQueryToken(t, tokenService, fixture.OrgID, auth.RoleManager)
	getAlertDetail(t, router, managerToken, alertID, http.StatusForbidden)

	otherOrgToken := issueAlertQueryToken(t, tokenService, randomAlertTestUUID(t), auth.RoleOwner)
	getAlertDetail(t, router, otherOrgToken, alertID, http.StatusNotFound)
}

func TestNormalizeListAlertsRequestValidatesFilters(t *testing.T) {
	request, err := normalizeListAlertsRequest(ListAlertsRequest{
		OutletID: randomAlertTestUUID(t),
		Status:   "useful",
		Limit:    25,
	})
	if err != nil {
		t.Fatalf("normalize valid request: %v", err)
	}
	if request.Status != "USEFUL" || request.Limit != 25 {
		t.Fatalf("normalized request = %+v", request)
	}

	if _, err := normalizeListAlertsRequest(ListAlertsRequest{Status: "maybe"}); err == nil {
		t.Fatal("invalid status accepted")
	}
	if _, err := normalizeListAlertsRequest(ListAlertsRequest{OutletID: "not-a-uuid"}); err == nil {
		t.Fatal("invalid outlet_id accepted")
	}
	if _, err := normalizeListAlertsRequest(ListAlertsRequest{Limit: maxAlertListLimit + 1}); err == nil {
		t.Fatal("excessive limit accepted")
	}
}

func TestExtractAlertNumbers(t *testing.T) {
	numbers := extractAlertNumbers(json.RawMessage(`{
		"counts": {"post_payment_edits": 2, "cash_share": 0.91},
		"baseline": {"post_payment_edits": 0.25}
	}`))

	if numbers.Counts["post_payment_edits"] != 2 || numbers.Counts["cash_share"] != 0.91 {
		t.Fatalf("counts = %+v", numbers.Counts)
	}
	if numbers.Baseline["post_payment_edits"] != 0.25 {
		t.Fatalf("baseline = %+v", numbers.Baseline)
	}
}

func alertQueryTestRouter(database *db.DB, tokenService *auth.TokenService) http.Handler {
	router := chi.NewRouter()
	service := NewQueryService(database)
	router.Group(func(r chi.Router) {
		r.Use(auth.AuthMiddleware(tokenService))
		r.Use(auth.RequireOwner)
		r.Get("/v1/alerts", service.HandleListAlerts)
		r.Get("/v1/alerts/{id}", service.HandleGetAlert)
		r.Post("/v1/alerts/{id}/review", service.HandleReviewAlert)
	})

	return router
}

func getAlertList(t *testing.T, handler http.Handler, token string, path string, wantStatus int) AlertListResponse {
	t.Helper()

	rec := getAlertQuery(t, handler, token, path, wantStatus)
	if wantStatus != http.StatusOK {
		return AlertListResponse{}
	}

	var response AlertListResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode alert list response: %v", err)
	}

	return response
}

func getAlertDetail(t *testing.T, handler http.Handler, token string, alertID string, wantStatus int) AlertDetail {
	t.Helper()

	rec := getAlertQuery(t, handler, token, "/v1/alerts/"+alertID, wantStatus)
	if wantStatus != http.StatusOK {
		return AlertDetail{}
	}

	var response AlertDetail
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode alert detail response: %v", err)
	}

	return response
}

func getAlertQuery(t *testing.T, handler http.Handler, token string, path string, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s status = %d, want %d; body=%s", path, rec.Code, wantStatus, rec.Body.String())
	}

	return rec
}

func newAlertQueryTokenService(t *testing.T) *auth.TokenService {
	t.Helper()

	service, err := auth.NewTokenService(strings.Repeat("a", 32))
	if err != nil {
		t.Fatalf("NewTokenService: %v", err)
	}

	return service
}

func issueAlertQueryToken(t *testing.T, service *auth.TokenService, orgID string, role string) string {
	t.Helper()

	token, err := service.IssueAccessToken(auth.Principal{
		UserID: randomAlertTestUUID(t),
		OrgID:  orgID,
		Role:   role,
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	return token
}

func createAlertQueryFixtureAlert(t *testing.T, ctx context.Context, database *db.DB, fixture alertEvidenceFixture) string {
	t.Helper()

	var alertID string
	err := database.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		createdAlertID, err := Create(txCtx, tx, Alert{
			OrgID:       fixture.OrgID,
			OutletID:    fixture.OutletID,
			RuleKey:     "post_payment_edit",
			Severity:    "high",
			StaffID:     fixture.StaffID,
			SummaryText: "Two post-payment edits were detected.",
			Evidence: map[string]any{
				"counts": map[string]any{
					"post_payment_edits": 2,
				},
				"baseline": map[string]any{
					"post_payment_edits": 0.25,
				},
			},
		}, []string{fixture.EventIDB, fixture.EventIDA})
		if err != nil {
			return err
		}
		alertID = createdAlertID

		return nil
	})
	if err != nil {
		t.Fatalf("create alert query fixture alert: %v", err)
	}

	return alertID
}

func createAlertQueryFixtureLowAlert(t *testing.T, ctx context.Context, database *db.DB, fixture alertEvidenceFixture) string {
	t.Helper()

	var alertID string
	err := database.Tx(db.ContextWithTenant(ctx, fixture.OrgID), func(txCtx context.Context, tx pgx.Tx) error {
		createdAlertID, err := Create(txCtx, tx, Alert{
			OrgID:       fixture.OrgID,
			OutletID:    fixture.OutletID,
			RuleKey:     "small_discount",
			Severity:    "low",
			StaffID:     fixture.StaffID,
			SummaryText: "Small discount anomaly.",
			Evidence: map[string]any{
				"counts": map[string]any{
					"discounts": 1,
				},
			},
		}, nil)
		if err != nil {
			return err
		}
		alertID = createdAlertID

		return nil
	})
	if err != nil {
		t.Fatalf("create low alert query fixture alert: %v", err)
	}

	return alertID
}

func alertQuerySchemaReady(t *testing.T, ctx context.Context, conn *sql.DB) bool {
	t.Helper()

	var migrated bool
	if err := conn.QueryRowContext(ctx, `
		SELECT to_regclass('public.alerts') IS NOT NULL
			AND to_regclass('public.alert_evidence_events') IS NOT NULL
			AND to_regclass('public.events') IS NOT NULL
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'alerts'
				  AND column_name = 'visibility'
			)
			AND EXISTS (
				SELECT 1
				FROM information_schema.columns
				WHERE table_schema = 'public'
				  AND table_name = 'alerts'
				  AND column_name = 'review_note'
			)
			AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app')
	`).Scan(&migrated); err != nil {
		t.Fatalf("check alert query schema state: %v", err)
	}

	return migrated
}

func assertAlertEvidenceEventResolvable(t *testing.T, ctx context.Context, conn *sql.DB, orgID string, event AlertEvidenceEventView) {
	t.Helper()

	var serverSeq int64
	if err := conn.QueryRowContext(ctx, `
		SELECT server_seq
		FROM events
		WHERE org_id = $1
		  AND event_id = $2
	`, orgID, event.EventID).Scan(&serverSeq); err != nil {
		t.Fatalf("resolve alert evidence event %s: %v", event.EventID, err)
	}
	if serverSeq != event.ServerSeq {
		t.Fatalf("resolved server_seq = %d, want %d", serverSeq, event.ServerSeq)
	}
}
