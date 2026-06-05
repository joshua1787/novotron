package billing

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
	_ "github.com/jackc/pgx/v5/stdlib"

	"novotron/backend/internal/auth"
	"novotron/backend/internal/db"
)

func TestBillQueryEndpointsReturnDetailAndRespectTenantRLS(t *testing.T) {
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
	if !billingProjectionSchemaReady(t, ctx, adminConn) {
		t.Skip("billing query schema is not migrated")
	}

	fixture := seedBillingProjectionFixture(t, ctx, adminConn)
	eventIDs := seedBillingProjectionEvents(t, ctx, adminConn, fixture)

	database, err := db.Open(ctx, appDSN)
	if err != nil {
		t.Skipf("app database unavailable: %v", err)
	}
	defer database.Close()

	projector := NewProjector(database)
	if err := projector.ProjectBill(ctx, fixture.OrgID, fixture.BillID); err != nil {
		t.Fatalf("ProjectBill: %v", err)
	}

	tokenService := newBillingQueryTokenService(t)
	router := billQueryTestRouter(database, tokenService)
	ownerToken := issueBillingQueryToken(t, tokenService, fixture.OrgID)

	list := getBillList(t, router, ownerToken, "/v1/bills?status=paid&limit=10&outlet_id="+fixture.OutletID, http.StatusOK)
	if len(list.Bills) != 1 {
		t.Fatalf("listed bills = %d, want 1", len(list.Bills))
	}
	if list.Bills[0].ID != fixture.BillID {
		t.Fatalf("listed bill ID = %q, want %q", list.Bills[0].ID, fixture.BillID)
	}

	detail := getBillDetail(t, router, ownerToken, fixture.BillID, http.StatusOK)
	if detail.ID != fixture.BillID {
		t.Fatalf("detail ID = %q, want %q", detail.ID, fixture.BillID)
	}
	if detail.Status != "PAID" || detail.NetMinor != 1550 {
		t.Fatalf("detail status/net = %s/%d, want PAID/1550", detail.Status, detail.NetMinor)
	}
	if len(detail.Lines) != 2 {
		t.Fatalf("detail lines = %d, want 2", len(detail.Lines))
	}
	if len(detail.Payments) != 1 {
		t.Fatalf("detail payments = %d, want 1", len(detail.Payments))
	}
	if detail.Payments[0].AmountMinor != 1550 || detail.Payments[0].Mode != "CASH" {
		t.Fatalf("payment = %+v, want CASH 1550", detail.Payments[0])
	}
	if len(detail.Events) != len(eventIDs) {
		t.Fatalf("detail events = %d, want %d", len(detail.Events), len(eventIDs))
	}
	assertBillQueryTimelineTypes(t, detail.Events, []string{
		EventBillOpened,
		EventLineAdded,
		EventLineAdded,
		EventPaymentTaken,
	})
	assertBillQueryTimelinePayload(t, detail.Events[0], fixture.BillID)

	otherOrgToken := issueBillingQueryToken(t, tokenService, randomBillingTestUUID(t))
	getBillDetail(t, router, otherOrgToken, fixture.BillID, http.StatusNotFound)
}

func billQueryTestRouter(database *db.DB, tokenService *auth.TokenService) http.Handler {
	router := chi.NewRouter()
	service := NewQueryService(database)
	router.With(auth.AuthMiddleware(tokenService)).Get("/v1/bills", service.HandleListBills)
	router.With(auth.AuthMiddleware(tokenService)).Get("/v1/bills/{id}", service.HandleGetBill)

	return router
}

func getBillList(t *testing.T, handler http.Handler, token string, path string, wantStatus int) BillListResponse {
	t.Helper()

	rec := getBillingQuery(t, handler, token, path, wantStatus)
	if wantStatus != http.StatusOK {
		return BillListResponse{}
	}

	var response BillListResponse
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode bill list response: %v", err)
	}

	return response
}

func getBillDetail(t *testing.T, handler http.Handler, token string, billID string, wantStatus int) BillDetail {
	t.Helper()

	rec := getBillingQuery(t, handler, token, "/v1/bills/"+billID, wantStatus)
	if wantStatus != http.StatusOK {
		return BillDetail{}
	}

	var response BillDetail
	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode bill detail response: %v", err)
	}

	return response
}

func getBillingQuery(t *testing.T, handler http.Handler, token string, path string, wantStatus int) *httptest.ResponseRecorder {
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

func newBillingQueryTokenService(t *testing.T) *auth.TokenService {
	t.Helper()

	service, err := auth.NewTokenService(strings.Repeat("q", 32))
	if err != nil {
		t.Fatalf("NewTokenService: %v", err)
	}

	return service
}

func issueBillingQueryToken(t *testing.T, service *auth.TokenService, orgID string) string {
	t.Helper()

	token, err := service.IssueAccessToken(auth.Principal{
		UserID: randomBillingTestUUID(t),
		OrgID:  orgID,
		Role:   auth.RoleOwner,
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	return token
}

func assertBillQueryTimelineTypes(t *testing.T, events []BillEventView, want []string) {
	t.Helper()

	if len(events) != len(want) {
		t.Fatalf("timeline event count = %d, want %d", len(events), len(want))
	}
	for index, event := range events {
		if event.Type != want[index] {
			t.Fatalf("timeline event %d type = %q, want %q", index, event.Type, want[index])
		}
	}
}

func assertBillQueryTimelinePayload(t *testing.T, event BillEventView, billID string) {
	t.Helper()

	var payload struct {
		BillID string `json:"bill_id"`
	}
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatalf("decode timeline payload: %v", err)
	}
	if payload.BillID != billID {
		t.Fatalf("timeline payload bill_id = %q, want %q", payload.BillID, billID)
	}
}
